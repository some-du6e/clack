package slick

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hajimehoshi/go-mp3"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/taut"
)

func TestPluginAPI(t *testing.T) {
	t.Run("MessageActionsNeedTheMenuAPI", testMessageActionsNeedTheMenuAPI)
	t.Run("MessageActionsPlacedByAnotherPatch", testMessageActionsPlacedByAnotherPatch)
	t.Run("IconFilesLikeTheirThumbnails", testIconFilesLikeTheirThumbnails)
}

// A Slick plugin's apiCall settles the way Slack's API request does (Slack
// web client build 35b42de8b870: apiCall client-boot 0hZc, SlackApiRequest
// QCxN, BaseRequest Umoo, SlackError 9BpC): over internal/fakeslack, the
// plugin's catch gets Slack's error, err.data the answer's JSON whole.
// internal/taut's TestAPICall* cover every way a request ends; this is the
// same thunk through Slick's api.redux.dispatchThunk.

const apiProbeSlick = `// slick-plugin {"id":"APIProbe","name":"API probe","description":"test"}
(globalThis.__slickPlugins ??= []).push((require) => {
const { SlickPlugin } = require("$slick");
class APIProbe extends SlickPlugin {
  static id = "APIProbe";
  static pluginName = "API probe";
  static description = "test";
  start() {
    const api = this.api;
    globalThis.__userAPIProbe = (method, params) => this.userAPIProbe(method, params);
    globalThis.__thunkNames = () => {
      try {
        const names = api.redux.thunkNames();
        return { names, defined: names.every((name) => typeof api.redux.getThunkCreator(name) === "function") };
      } catch (err) {
        return { error: String(err) };
      }
    };
    globalThis.__apiProbe = async (thunk, options) => {
      try {
        const res = await api.redux.dispatchThunk(thunk, options);
        return { settled: "resolved", keys: res && typeof res === "object" ? Object.keys(res) : [], res };
      } catch (err) {
        const own = {};
        for (const k of Object.keys(err)) own[k] = err[k] === undefined ? "<undefined>" : err[k];
        return { settled: "rejected", ctor: err?.constructor?.name, name: err?.name, message: err?.message, keys: Object.keys(err), own };
      }
    };
  }
  stop() {
    delete globalThis.__apiProbe;
  }
  async userAPIProbe(method, params) {
    try {
      return { settled: "resolved", res: await this.api.userAPI(method, params) };
    } catch (err) {
      return { settled: "rejected", ctor: err?.constructor?.name, message: err?.message };
    }
  }
}
return APIProbe;
});
`

type slickSettled struct {
	Settled string         `json:"settled"`
	Keys    []string       `json:"keys"`
	Res     map[string]any `json:"res"`
	Ctor    string         `json:"ctor"`
	Name    any            `json:"name"`
	Message string         `json:"message"`
	Own     map[string]any `json:"own"`
}

func TestSlickAPICallErrorsLikeSlack(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	var answer atomic.Pointer[func(form url.Values) any]
	var posts atomic.Int64
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		f := answer.Load()
		if method != "chat.postMessage" || f == nil {
			return nil, false
		}
		posts.Add(1)
		return (*f)(form), true
	})
	answerWith := func(f func(form url.Values) any) { answer.Store(&f) }
	h := newHarnessOn(t, newFakeAPI(t), slack.New(fs.Creds()))
	mustImport(t, h, apiProbeSlick)
	if err := h.s.SetEnabled(h.ctx(), "APIProbe", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "the probe plugin", func() bool { return h.jsBool(`return typeof globalThis.__apiProbe === 'function'`) })
	probe := func(text string) slickSettled {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"method": "chat.postMessage", "args": map[string]any{"channel": "C0FAKE00001", "text": text}})
		var out slickSettled
		h.jsInto(fmt.Sprintf("return await globalThis.__apiProbe('apiCall', %s)", b), &out)
		return out
	}
	same := func(what string, got any, want []byte) {
		t.Helper()
		var w, g any
		_ = json.Unmarshal(want, &w)
		b, _ := json.Marshal(got)
		_ = json.Unmarshal(b, &g)
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%s = %s, want the server's answer %s", what, b, want)
		}
	}
	idRE := regexp.MustCompile(`^clack-\d+\.\d{3}$`)

	// chat.postMessage refusing a block: which one is in err.data
	body := []byte(`{"ok":false,"error":"invalid_blocks","errors":["downloading image failed [json-pointer:/blocks/2/accessory/image_url]"],` +
		`"response_metadata":{"messages":["[ERROR] downloading image failed [json-pointer:/blocks/2/accessory/image_url]"]}}`)
	answerWith(func(url.Values) any { return body })
	got := probe("not ok")
	if got.Settled != "rejected" || got.Ctor != "SlackError" || got.Name != "invalid_blocks" {
		t.Fatalf("apiCall %s with %s %v, want a SlackError named invalid_blocks: %+v", got.Settled, got.Ctor, got.Name, got)
	}
	same("err.data", got.Own["data"], body)
	id, _ := got.Own["id"].(string)
	if want := id + " chat.postMessage not ok: invalid_blocks"; !idRE.MatchString(id) || got.Message != want {
		t.Errorf("err.message %q, want %q", got.Message, want)
	}
	if got.Own["apiErrorCode"] != "invalid_blocks" || got.Own["status"] != 200.0 || got.Own["attempts"] != 1.0 || got.Own["method"] != "chat.postMessage" {
		t.Errorf("err %v", got.Own)
	}

	// rate limited: fails at once, status RATELIMITED, the answer kept
	limited := []byte(`{"ok":false,"error":"ratelimited"}`)
	answerWith(func(url.Values) any { return limited })
	posts.Store(0)
	got = probe("rate limited")
	if got.Settled != "rejected" || got.Ctor != "Error" || got.Name != "ratelimited" || got.Own["status"] != "RATELIMITED" || got.Own["response"] != string(limited) {
		t.Errorf("rate limited: %+v", got)
	}
	same("rate limited err.data", got.Own["data"], limited)
	if n := posts.Load(); n != 1 {
		t.Errorf("rate limited: %d requests, want 1", n)
	}

	// an HTTP error: BaseRequest's own error, the page as response, no data
	page := "<html>Bad Gateway</html>"
	answerWith(func(url.Values) any { return fakeslack.Reply{Status: http.StatusBadGateway, Body: []byte(page)} })
	got = probe("502")
	if got.Settled != "rejected" || got.Message != "Request completed but is not OK" || got.Own["status"] != 502.0 || got.Own["response"] != page {
		t.Errorf("502: %+v", got)
	}
	if want := []string{"method", "status", "response", "retryAfter", "attempts"}; !reflect.DeepEqual(got.Keys, want) {
		t.Errorf("502: err keys %q, want %q", got.Keys, want)
	}

	// this.api.userAPI is Slick's own (src/app/api/userAPI.ts): its
	// messages say [slick], with the answer's JSON whole
	answerWith(func(url.Values) any { return body })
	var u struct {
		Settled string `json:"settled"`
		Ctor    string `json:"ctor"`
		Message string `json:"message"`
	}
	h.jsInto(`return await globalThis.__userAPIProbe('chat.postMessage', {channel: 'C0FAKE00001', text: 'userAPI'})`, &u)
	if want := "[slick] userAPI chat.postMessage failed: " + string(body); u.Settled != "rejected" || u.Message != want {
		t.Errorf("userAPI: %s %q, want rejected with %q", u.Settled, u.Message, want)
	}
	answerWith(func(url.Values) any { return fakeslack.Reply{Status: http.StatusTooManyRequests} })
	h.jsInto(`return await globalThis.__userAPIProbe('chat.postMessage', {channel: 'C0FAKE00001', text: 'userAPI 429'})`, &u)
	if want := "[slick] userAPI chat.postMessage rate limited"; u.Message != want {
		t.Errorf("userAPI 429: %q, want %q", u.Message, want)
	}
}

// TestSlickReduxThunkNames: Slick's redux.thunkNames (src/app/slack/redux.ts,
// SlickMCP's find_actions) lists the thunk creators there are, each one
// getThunkCreator finds: in Clack the ones it defines.
func TestSlickReduxThunkNames(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, apiProbeSlick)
	if err := h.s.SetEnabled(h.ctx(), "APIProbe", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "the probe plugin", func() bool { return h.jsBool(`return typeof globalThis.__thunkNames === 'function'`) })
	var got struct {
		Names   []string `json:"names"`
		Defined bool     `json:"defined"`
		Error   string   `json:"error"`
	}
	h.jsInto(`return globalThis.__thunkNames()`, &got)
	if got.Error != "" || !got.Defined {
		t.Fatalf("redux.thunkNames(): %+v", got)
	}
	for _, want := range []string{"apiCall", "apiCallExpedited", "markLastRead", "navigate", "handleDeepLink"} {
		if !slices.Contains(got.Names, want) {
			t.Errorf("redux.thunkNames() has no %s: %v", want, got.Names)
		}
	}
}

// TestSlickPresenceThunks: OnlineCount's and LastSeen's
// addMemberToPresenceSubscription and removeMemberFromPresenceSubscription
// are thunks Clack defines (Slack's presence manager, client-boot 4hlf),
// so Slick's dispatchThunk resolves them, with undefined as Slack's do.
func TestSlickPresenceThunks(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, apiProbeSlick)
	if err := h.s.SetEnabled(h.ctx(), "APIProbe", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "the probe plugin", func() bool { return h.jsBool(`return typeof globalThis.__apiProbe === 'function'`) })
	for _, thunk := range []string{"addMemberToPresenceSubscription", "removeMemberFromPresenceSubscription"} {
		var got slickSettled
		h.jsInto(fmt.Sprintf(`return await globalThis.__apiProbe(%q, 'U0FAKE00077')`, thunk), &got)
		if got.Settled != "resolved" || got.Res != nil {
			t.Errorf("%s: %+v, want it resolved with undefined", thunk, got)
		}
	}
}

// withPageAudio gives the plugins' page an audio host (taut.Options.Audio)
// for decodeAudioData: harnessAudio.
func withPageAudio(o *taut.Options) { o.Audio = harnessAudio{} }

// harnessAudio is the harness's decodeAudioData: MP3s only (what Slick's
// CustomNameRecording reads), decoded with go-mp3 and taken to the
// context's rate linearly; no MediaRecorder. The client's host
// (internal/webaudio, tested there and in ui) brings the players' codecs,
// which need cgo this package's workflows don't build.
type harnessAudio struct{}

func (harnessAudio) Decode(ctx context.Context, data []byte, rate int) ([][]float32, error) {
	d, err := mp3.NewDecoder(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	pcm, err := io.ReadAll(io.LimitReader(d, 64<<20))
	if err != nil {
		return nil, err
	}
	in := d.SampleRate()
	n := len(pcm) / 4 // 16-bit stereo frames
	if n == 0 || in <= 0 || rate <= 0 {
		return nil, errors.New("harness audio: no frames")
	}
	out := n * rate / in
	chans := [][]float32{make([]float32, out), make([]float32, out)}
	at := func(f, c int) float32 {
		if f >= n {
			f = n - 1
		}
		return float32(int16(binary.LittleEndian.Uint16(pcm[4*f+2*c:]))) / 32768
	}
	for i := 0; i < out; i++ {
		pos := float64(i) * float64(in) / float64(rate)
		f := int(pos)
		w := float32(pos - float64(f))
		for c := range chans {
			chans[c][i] = at(f, c) + w*(at(f+1, c)-at(f, c))
		}
	}
	return chans, nil
}

func (harnessAudio) Supports(string) bool { return false }

func (harnessAudio) Encode([]float32, int, int, int, string) ([]byte, error) {
	return nil, errors.New("harness audio: no MediaRecorder")
}

// The page's media host in the harness (taut.Options.Media): it records
// what the page's <audio> elements open, and its players play at once. A
// red run proving the tests fail on code without page media swaps this
// file for a stand-in.

type harnessMedia struct {
	mu     sync.Mutex
	opened []mediaOpened
}

type mediaOpened struct {
	src  string
	data []byte
}

func (m *harnessMedia) Open(src string, data []byte) (jsrt.MediaPlayer, error) {
	m.mu.Lock()
	m.opened = append(m.opened, mediaOpened{src, append([]byte(nil), data...)})
	m.mu.Unlock()
	return &harnessPlayer{ch: make(chan jsrt.MediaEvent, 16), done: make(chan struct{})}, nil
}

// opens is what the page's elements opened so far, oldest first.
func (m *harnessMedia) opens() []mediaOpened {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mediaOpened(nil), m.opened...)
}

type harnessPlayer struct {
	mu     sync.Mutex
	ch     chan jsrt.MediaEvent
	done   chan struct{}
	closed bool
}

func (p *harnessPlayer) Play() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.ch <- jsrt.MediaEvent{Type: "playing", Duration: time.Second, Ready: 4}
	}
}
func (p *harnessPlayer) Pause()               {}
func (p *harnessPlayer) Seek(t time.Duration) {}
func (p *harnessPlayer) SetVolume(v float64)  {}
func (p *harnessPlayer) SetMuted(m bool)      {}
func (p *harnessPlayer) SetLoop(l bool)       {}
func (p *harnessPlayer) Next() (jsrt.MediaEvent, bool) {
	select {
	case ev := <-p.ch:
		return ev, true
	case <-p.done:
		return jsrt.MediaEvent{}, false
	}
}
func (p *harnessPlayer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		close(p.done)
	}
}

// withPageMedia gives the harness's runtime its media host.
func withPageMedia(o *taut.Options, m *harnessMedia) { o.Media = m }

// playSound plays url through Slack's sound playback on the page
// (Taut.PlaySound), as Clack's notification sounds do.
func playSound(h *harness, url string) bool { return h.tt.PlaySound(url) }

// Slick #473's api.menu.addMessageActions and api.settings.panel, and
// the MAMenu patch Slick installs for them (src/app/api/menu.tsx,
// settingsTabs.ts, pluginManager.ts), against plugins in build:plugin's
// shape.

// pluginSource is a plugin file as Slick's build:plugin writes one (a
// factory queued on __slickPlugins, $slick from the host) with body as
// its class body; required "" leaves requiredAPIs at Slick's default
// (every API).
func pluginSource(id, required, body string) string {
	req := ""
	if required != "" {
		req = "  static requiredAPIs = " + required + ";\n"
	}
	return `// slick-plugin {"id":"` + id + `"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class P extends import_slick.SlickPlugin {
  static id = "` + id + `";
  static pluginName = "` + id + `";
  static description = "test";
` + req + body + `
}
return P;
});
`
}

// actsPlugin adds two actions to message 1700000002.000200's menu
// (plus one whose id the menu already has), and has two providers that
// give nothing: one returns undefined, one throws.
var actsPlugin = pluginSource("ActsSlick", `["menu"]`, `
  start() {
    globalThis.__actsPicked = [];
    this.api.menu.addMessageActions(({ channelId, ts }) => channelId === "C0GENERAL1" && ts === "1700000002.000200" ? [
      { id: "acts_one", name: "Act one", onSelect: () => globalThis.__actsPicked.push("one") },
      { id: "acts_two", name: "Act two", "data-qa": "acts-two", icon: "threads", onSelect: () => globalThis.__actsPicked.push("two") },
      { id: "copy_link", name: "Their copy link", onSelect: () => globalThis.__actsPicked.push("dup") },
      { id: "acts_boom", name: "Act boom", onSelect: () => { globalThis.__actsPicked.push("boom"); throw new Error("boom"); } },
    ] : []);
    this.api.menu.addMessageActions(() => undefined);
    this.api.menu.addMessageActions(() => { throw new Error("no actions here"); });
    globalThis.__actsMenuKeys = Object.keys(this.api.menu).sort();
  }`)

// maProps are MAMenu's props for a message the way Clack's More actions
// menu passes them (popups' MessageActionsProps), two native groups.
func maProps(ts string, root bool) map[string]any {
	p := map[string]any{
		"channelId": chGen, "ts": ts, "messageContainerType": "message_pane",
		// Go's menu close (a Go func crossing into JS), counted by the harness
		"onTriggerClose": map[string]any{"$gofn": triggerCloseFn},
		"actions": []any{
			[]any{map[string]any{"id": "mark_unread", "name": "Mark unread", "data-qa": "mark_unread"}},
			[]any{map[string]any{"id": "copy_link", "name": "Copy link", "data-qa": "copy_link"},
				map[string]any{"id": "organize_actions_menu", "name": "Organize", "data-qa": "organize_actions_menu",
					"submenuActions": []any{map[string]any{"id": "pin", "name": "Pin to channel", "data-qa": "pin_message"}}}},
		},
	}
	if root {
		p["autoClogProps"] = map[string]any{"uiComponentName": "message_actions_menu", "uiComponentVariant": "message_actions_menu_overflow_menu"}
	}
	return p
}

// triggerCloseFn is the id of the Go func maProps passes as onTriggerClose.
const triggerCloseFn = 424242

// maRendered renders MAMenu with props and returns the props its native
// (Clack's menu) got.
func (h *harness) maRendered(root uint64, props map[string]any) map[string]any {
	h.t.Helper()
	n := findNative(h.render(root, "MAMenu", props), "MAMenu")
	if n == nil {
		h.t.Fatal("no MAMenu native in the tree")
	}
	p, _ := n["p"].(map[string]any)
	return p
}

// actionIDs lists each group's action ids.
func actionIDs(p map[string]any) [][]string {
	var out [][]string
	groups, _ := p["actions"].([]any)
	for _, g := range groups {
		var ids []string
		list, _ := g.([]any)
		for _, a := range list {
			m, _ := a.(map[string]any)
			id, _ := m["id"].(string)
			ids = append(ids, id)
		}
		out = append(out, ids)
	}
	return out
}

func (h *harness) patched(name string) bool {
	return slices.Contains(h.state().Components, name)
}

// callFn calls a function prop of a host tree with JSON args as Go's
// natives do (slackc.JSFunc.CallResult) and returns its JSON result
// ("null" for undefined).
func (h *harness) callFn(fn any, args string) string {
	h.t.Helper()
	m, _ := fn.(map[string]any)
	id, ok := m["$fn"].(float64)
	if !ok {
		h.t.Fatalf("not a function prop: %v", fn)
	}
	ch := make(chan string, 1)
	h.tt.Bridge().Call(int64(id), []byte(args), func(res []byte, err error) {
		switch {
		case err != nil:
			ch <- "error: " + err.Error()
		case len(res) == 0:
			ch <- "null"
		default:
			ch <- string(res)
		}
	})
	select {
	case s := <-ch:
		return s
	case <-time.After(5 * time.Second):
		h.t.Fatal("the function never answered")
	}
	return ""
}

func TestMessageActions(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, actsPlugin)
	if h.patched("MAMenu") {
		t.Fatal("MAMenu patched before a plugin added a message action provider")
	}
	if err := h.s.SetEnabled(h.ctx(), "ActsSlick", true); err != nil {
		t.Fatal(err)
	}
	if info := h.plugin("ActsSlick"); !info.Running || info.StartError != "" {
		t.Fatalf("didn't start: %q", info.StartError)
	}
	if keys := h.jsString(`return globalThis.__actsMenuKeys.join(",")`); keys != "Menu,addMessageActions,addToolbarActions,getMessageActions,withToolbarActions" {
		t.Errorf("api.menu has %s", keys)
	}
	if !h.patched("MAMenu") || !h.state().MessageMenu {
		t.Fatal("Slick's MAMenu patch isn't installed with the providers")
	}
	if n := h.state().MessageActions; n != 3 {
		t.Errorf("%d providers registered, want 3", n)
	}

	// the root menu: one more group, its actions after the menu's, the
	// one whose id the menu has left out, data-qa defaulting to the id
	p := h.maRendered(1, maProps("1700000002.000200", true))
	ids := actionIDs(p)
	if len(ids) != 3 || !slices.Equal(ids[2], []string{"acts_one", "acts_two", "acts_boom"}) || !slices.Equal(ids[0], []string{"mark_unread"}) {
		t.Fatalf("groups %v", ids)
	}
	added := p["actions"].([]any)[2].([]any)
	one, two := added[0].(map[string]any), added[1].(map[string]any)
	if one["name"] != "Act one" || one["data-qa"] != "acts_one" || two["data-qa"] != "acts-two" || two["icon"] != "threads" {
		t.Errorf("added actions %v %v", one, two)
	}
	// selecting one runs its onSelect, then the menu's onTriggerClose, and
	// answers true; the menu's own actions go on to Slack's onSelectAction
	// (none here: undefined) and don't close it
	sel := p["onSelectAction"]
	if got := h.callFn(sel, `[{"type":"click"},{"id":"acts_two"},{}]`); got != "true" {
		t.Errorf("onSelectAction(acts_two) = %s, want true", got)
	}
	eventually(t, 3*time.Second, "onTriggerClose after acts_two", func() bool { return h.ui.called(triggerCloseFn) == 1 })
	if got := h.callFn(sel, `[{"type":"click"},{"id":"mark_unread"},{}]`); got != "null" {
		t.Errorf("onSelectAction(mark_unread) = %s, want Slack's (none)", got)
	}
	if got := h.callFn(sel, `[{"type":"click"},{"id":"copy_link"},{}]`); got != "true" {
		t.Errorf("onSelectAction(copy_link) = %s: a provider's action with the menu's id still selects (custom.find)", got)
	}
	// an onSelect that throws still closes the menu (try/finally), and the
	// throw reaches the caller
	if got := h.callFn(sel, `[{"type":"click"},{"id":"acts_boom"},{}]`); !strings.Contains(got, "boom") {
		t.Errorf("onSelectAction(acts_boom) = %s, want its throw", got)
	}
	eventually(t, 3*time.Second, "onTriggerClose after copy_link and acts_boom", func() bool { return h.ui.called(triggerCloseFn) == 3 })
	if picked := h.jsString(`return globalThis.__actsPicked.join(",")`); picked != "two,dup,boom" {
		t.Errorf("picked %q", picked)
	}

	// a submenu's MAMenu (no autoClogProps): nothing added, selections
	// still go to the providers
	sp := h.maRendered(2, maProps("1700000002.000200", false))
	if ids := actionIDs(sp); len(ids) != 2 {
		t.Errorf("a submenu got actions: %v", ids)
	}
	if got := h.callFn(sp["onSelectAction"], `[{"type":"click"},{"id":"acts_one"},{}]`); got != "true" {
		t.Errorf("submenu onSelectAction(acts_one) = %s", got)
	}
	// an outer patch that placed them itself says so: nothing added, the
	// flag gone from what the menu gets
	hp := maProps("1700000002.000200", true)
	hp["slickMessageActionsHandled"] = true
	handled := h.maRendered(3, hp)
	if ids := actionIDs(handled); len(ids) != 2 {
		t.Errorf("handled menu got actions: %v", ids)
	}
	if _, ok := handled["slickMessageActionsHandled"]; ok {
		t.Error("slickMessageActionsHandled reached the menu")
	}
	// another message: every provider gives nothing (the throwing one and
	// the one returning undefined are logged and skipped): the menu as it was
	other := h.maRendered(4, maProps("1700000001.000100", true))
	if ids := actionIDs(other); len(ids) != 2 {
		t.Errorf("a message with no actions got %v", ids)
	}
	if _, ok := other["onSelectAction"]; ok {
		t.Error("onSelectAction replaced for a message without actions")
	}

	// stopping the plugin removes its providers, and with the last one
	// Slick's patch: message menus are Clack's own again
	if err := h.s.SetEnabled(h.ctx(), "ActsSlick", false); err != nil {
		t.Fatal(err)
	}
	if n := h.state().MessageActions; n != 0 {
		t.Errorf("%d providers left after stop", n)
	}
	if ids := actionIDs(h.maRendered(5, maProps("1700000002.000200", true))); len(ids) != 2 {
		t.Errorf("actions after stop: %v", ids)
	}
	if h.patched("MAMenu") || h.state().MessageMenu {
		t.Error("Slick's MAMenu patch outlived its last provider")
	}
}

// A plugin that doesn't declare the menu API can't reach it; one that
// starts without it doesn't make Slick patch MAMenu, so Clack's message
// menus stay native with no plugin runtime in them (Slick loads the menu
// integration only for plugins that declare it).
func testMessageActionsNeedTheMenuAPI(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, pluginSource("NoMenuSlick", `["redux"]`, `
  start() { globalThis.__noMenuStarted = true; }`))
	if err := h.s.SetEnabled(h.ctx(), "NoMenuSlick", true); err != nil {
		t.Fatal(err)
	}
	if info := h.plugin("NoMenuSlick"); !info.Running {
		t.Fatalf("didn't start: %q", info.StartError)
	}
	if h.patched("MAMenu") {
		t.Error("MAMenu patched for a plugin without the menu API")
	}
	// touching api.menu without declaring it throws Slick's error, and
	// still patches nothing
	mustImport(t, h, pluginSource("TouchMenuSlick", `["redux"]`, `
  start() { this.api.menu.addMessageActions(() => []); }`))
	_ = h.s.SetEnabled(h.ctx(), "TouchMenuSlick", true)
	if info := h.plugin("TouchMenuSlick"); info.Running || !strings.Contains(info.StartError, "Plugin must declare requiredAPIs: menu") {
		t.Fatalf("running=%v error=%q", info.Running, info.StartError)
	}
	if h.patched("MAMenu") {
		t.Error("MAMenu patched by a plugin that only touched api.menu")
	}
	// declaring it gives the plugin the menu API (getMessageActions,
	// addMessageActions); Slick's MAMenu patch comes with the first
	// provider and goes with the last (in Slick it loads with the API and
	// stays: with no provider it changes nothing but drop
	// slickMessageActionsHandled, so message menus stay Clack's own)
	mustImport(t, h, pluginSource("MenuOnlySlick", `["menu"]`, `
  start() {
    globalThis.__menuOnly = typeof this.api.menu.getMessageActions + " " + typeof this.api.menu.addMessageActions;
    globalThis.__menuOnlyAPI = this.api.menu;
  }`))
	if err := h.s.SetEnabled(h.ctx(), "MenuOnlySlick", true); err != nil {
		t.Fatal(err)
	}
	if info := h.plugin("MenuOnlySlick"); !info.Running {
		t.Fatalf("MenuOnlySlick didn't start: %q", info.StartError)
	}
	if got := h.jsString(`return globalThis.__menuOnly`); got != "function function" {
		t.Errorf("api.menu: %s", got)
	}
	if h.patched("MAMenu") || h.state().MessageMenu {
		t.Error("MAMenu patched with no message action provider")
	}
	h.jsString(`globalThis.__menuOnlyOff = globalThis.__menuOnlyAPI.addMessageActions(() => []); return ""`)
	eventually(t, 3*time.Second, "Slick's MAMenu patch with a provider", func() bool { return h.patched("MAMenu") && h.state().MessageMenu })
	h.jsString(`globalThis.__menuOnlyOff(); return ""`)
	eventually(t, 3*time.Second, "Slick's MAMenu patch gone with the last provider", func() bool { return !h.patched("MAMenu") && !h.state().MessageMenu })
	// a stop takes a provider the plugin forgot to remove, and the patch
	h.jsString(`globalThis.__menuOnlyAPI.addMessageActions(() => []); return ""`)
	eventually(t, 3*time.Second, "the patch with a provider again", func() bool { return h.patched("MAMenu") })
	if err := h.s.SetEnabled(h.ctx(), "MenuOnlySlick", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "the patch gone with the plugin", func() bool { return !h.patched("MAMenu") && !h.state().MessageMenu })
}

// BetterMessageMenu's way: an outer MAMenu patch reads the providers'
// actions (api.menu.getMessageActions), places them itself and passes
// slickMessageActionsHandled; the selection still reaches the provider
// through Slick's patch.
func testMessageActionsPlacedByAnotherPatch(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, actsPlugin)
	mustImport(t, h, pluginSource("PlacerSlick", `["menu"]`, `
  start() {
    this.api.patchComponent("MAMenu", (Original) => (props) => {
      if (props.autoClogProps?.uiComponentName !== "message_actions_menu" || !Array.isArray(props.actions)) return React.createElement(Original, props);
      const custom = this.api.menu.getMessageActions(props).filter((a) => a.id.startsWith("acts_"));
      return React.createElement(Original, { ...props, actions: [custom, ...props.actions], slickMessageActionsHandled: true });
    });
  }`))
	for _, id := range []string{"ActsSlick", "PlacerSlick"} {
		if err := h.s.SetEnabled(h.ctx(), id, true); err != nil {
			t.Fatal(err)
		}
	}
	p := h.maRendered(1, maProps("1700000002.000200", true))
	ids := actionIDs(p)
	if len(ids) != 3 || !slices.Equal(ids[0], []string{"acts_one", "acts_two", "acts_boom"}) {
		t.Fatalf("groups %v: the placed actions first, none added at the end", ids)
	}
	if got := h.callFn(p["onSelectAction"], `[{"type":"click"},{"id":"acts_one"},{}]`); got != "true" {
		t.Errorf("onSelectAction(acts_one) = %s", got)
	}
	if picked := h.jsString(`return globalThis.__actsPicked.join(",")`); picked != "one" {
		t.Errorf("picked %q", picked)
	}
}

// Plugin files built before Slick #473 (ChatTabs) patched the message
// menu's renderer by a filter on its source: Clack's MAMenu matches it.
func TestOldMessageMenuPatch(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, pluginSource("OldTabsSlick", `["redux", "elements"]`, `
  start() {
    globalThis.__oldPicked = [];
    this.api.patchComponent({
      filter: (candidate) => {
        const render = candidate?.render ?? candidate;
        return typeof render === "function" && String(render).includes("renderActionGroup") && String(render).includes("dispatchMessageAction");
      },
    }, (Original) => (props) => {
      if (props.autoClogProps?.uiComponentName !== "message_actions_menu" || !Array.isArray(props.actions)) return React.createElement(Original, props);
      return React.createElement(Original, {
        ...props,
        actions: [[{ id: "old-tabs-open-thread", name: "Open in new Slick tab", icon: "threads", "data-qa": "old-tabs-open-thread" }], ...props.actions],
        onSelectAction: (event, action, context) => {
          if (action?.id === "old-tabs-open-thread") { globalThis.__oldPicked.push(context?.ts ?? "?"); return true; }
          return props.onSelectAction?.(event, action, context);
        },
      });
    });
  }`))
	if err := h.s.SetEnabled(h.ctx(), "OldTabsSlick", true); err != nil {
		t.Fatal(err)
	}
	if !h.patched("MAMenu") {
		t.Fatal("the filter on renderActionGroup / dispatchMessageAction matched no component")
	}
	p := h.maRendered(1, maProps("1700000002.000200", true))
	if ids := actionIDs(p); len(ids) != 3 || !slices.Equal(ids[0], []string{"old-tabs-open-thread"}) {
		t.Fatalf("groups %v", ids)
	}
	if got := h.callFn(p["onSelectAction"], `[{"type":"click"},{"id":"old-tabs-open-thread"},{"ts":"1700000002.000200"}]`); got != "true" {
		t.Errorf("onSelectAction = %s", got)
	}
	if picked := h.jsString(`return globalThis.__oldPicked.join(",")`); picked != "1700000002.000200" {
		t.Errorf("picked %q", picked)
	}
	if err := h.s.SetEnabled(h.ctx(), "OldTabsSlick", false); err != nil {
		t.Fatal(err)
	}
	if h.patched("MAMenu") {
		t.Error("the old patch outlived its plugin")
	}
}

// api.settings.panel: the plugin's own React for its Preferences page,
// mounted through Slick.RenderPanel once per plugin. As Slick's
// PluginDetail calls `panels[id]()` while it renders, the panel renders
// again in the same root when a live setting changes (no remount: its
// React state stays) and when the plugin sets another panel; it's gone
// when the plugin stops.
func TestSettingsPanel(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, pluginSource("PanelSlick", `[]`, `
  static liveSettings = ["word"];
  static settings = { word: { type: "text", label: "Word", default: "Pick" } };
  start() {
    globalThis.__panelMounts = globalThis.__panelMounts ?? 0;
    const plugin = this;
    function Panel() {
      React.useEffect(() => { globalThis.__panelMounts++; }, []);
      return React.createElement("div", { className: "panel-slick" }, plugin.config.word + " your actions");
    }
    this.api.settings.panel(() => React.createElement(Panel));
  }
  onSettingsChange() {
    if (this.config.word === "Swap") this.api.settings.panel(() => React.createElement("div", null, "a second panel"));
  }`))
	if panelOf(h.plugin("PanelSlick")) {
		t.Fatal("a panel before the plugin ran")
	}
	if err := h.s.SetEnabled(h.ctx(), "PanelSlick", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the plugin's panel in its info", func() bool { return panelOf(h.plugin("PanelSlick")) })
	const root = 7
	renderPanel(h.s, root, "PanelSlick")
	eventually(t, 5*time.Second, "the panel", func() bool { return h.rootText(root) == "Pick your actions" })
	// a live setting (this.config changes in place): the same root renders
	// it, without mounting the panel again
	if err := h.s.SetOption(h.ctx(), "PanelSlick", "word", "Sort"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the panel after the live setting", func() bool { return h.rootText(root) == "Sort your actions" })
	if n := h.jsString(`return String(globalThis.__panelMounts)`); n != "1" {
		t.Errorf("the panel mounted %s times, want once", n)
	}
	// a second settings.panel call (from onSettingsChange): the same root
	// shows the new panel, as Slick's PluginDetail calls the plugin's
	// current panels[id]() as it renders
	if err := h.s.SetOption(h.ctx(), "PanelSlick", "word", "Swap"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the plugin's second panel", func() bool { return h.rootText(root) == "a second panel" })
	if err := h.s.SetEnabled(h.ctx(), "PanelSlick", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "no panel after stop", func() bool { return !panelOf(h.plugin("PanelSlick")) && h.rootText(root) == "" })
	if left := h.state().Panels; len(left) != 0 {
		t.Errorf("panels left: %v", left)
	}
	// on again: the same root shows the new instance's panel
	if err := h.s.SetEnabled(h.ctx(), "PanelSlick", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the panel after a restart", func() bool { return h.rootText(root) == "Swap your actions" })
}

// rootText is the text of the tree last delivered for root ("" before).
func (h *harness) rootText(root uint64) string {
	h.ui.mu.Lock()
	tree := h.ui.trees[root]
	h.ui.mu.Unlock()
	if tree == nil {
		return ""
	}
	var nodes []any
	if err := json.Unmarshal(tree, &nodes); err != nil {
		return ""
	}
	return treeText(nodes)
}

// What menu_test.go reaches of Slick #473's API in Go, in one place (a
// branch proving the tests fail on the code before it stands these in).

func panelOf(p PluginInfo) bool { return p.Panel }

func renderPanel(s *Slick, root uint64, id string) { s.RenderPanel(root, id) }

// mainErrorOf is why a plugin's privileged half didn't start ("" when it
// did, or has none).
func mainErrorOf(p PluginInfo) string { return p.MainError }

// Taut's stand-in Quill for the native composers (taut/ui.go), for the
// ClearURLs check.

func composerFocus(tt *taut.Taut, kind string, on bool) { tt.ComposerFocus(kind, on) }

func pasteClipboardOn(tt *taut.Taut) bool { return tt.HasPasteClipboard() }

func preparePaste(ctx context.Context, tt *taut.Taut, kind string, ops json.RawMessage, formats map[string]any) (json.RawMessage, bool) {
	return tt.PreparePastedDelta(ctx, kind, ops, formats)
}

// TestHideResolvedLikeSlack: Slick's HideResolved, built from Slick's
// source, in a help channel (#ysws-help: its default "help, *-help" names
// it). As in Slack:
//
//   - its channelHistory patch takes the resolved tickets out of the
//     channel's history: a root with ✅ and no 🤔 (🤔 wins), and a reply
//     sent to the channel with its root; an open ticket, one with both and
//     a message with neither stay, and #general (no help channel) loses
//     nothing. Clack's list hides what the patch took out
//     (Taut.HistoryHidden);
//   - its ViewHeaderSearch patch draws its toggle before the header's
//     search button (ViewHeaderSearch, Clack's native, after it):
//     "Show 3 resolved" with the count; clicking it shows them ("Hide
//     resolved messages", nothing hidden), clicking again hides them; no
//     toggle in #general's header;
//   - a ✅ landing on a message (reaction_added) hides it too, the count
//     following;
//   - a jump to a resolved ticket keeps it shown while the view highlights
//     it (viewUiState's highlightTs), and a plain navigation hides it
//     again;
//   - stopped, nothing is hidden.
func TestHideResolvedLikeSlack(t *testing.T) {
	dir := pluginsDir(t)
	h := newHarness(t)
	const chHelp = "C0YSWSHELP"
	const (
		tOpen  = "1700000101.000100" // 🤔: open
		tDone  = "1700000102.000200" // ✅: resolved
		tBoth  = "1700000103.000300" // ✅ and 🤔: open
		tPlain = "1700000104.000400" // neither
		tDone2 = "1700000105.000500" // ✅, with a reply sent to the channel
		tCast  = "1700000106.000600" // that reply: resolved with its root
	)
	check := slack.Reaction{Name: "white_check_mark", Count: 1, Users: []string{bobID}}
	open := slack.Reaction{Name: "thinking_face", Count: 1, Users: []string{bobID}}
	h.app.S.PutConv(slack.Conversation{ID: chHelp, Name: "ysws-help", IsChannel: true, IsMember: true, NumMembers: 40})
	h.app.S.SetLatest(chHelp, []slack.Message{
		{Type: "message", TS: tOpen, User: aliceID, Text: "how do I submit?", Reactions: []slack.Reaction{open}},
		{Type: "message", TS: tDone, User: bobID, Text: "my build fails", Reactions: []slack.Reaction{check}},
		{Type: "message", TS: tBoth, User: aliceID, Text: "it broke again", Reactions: []slack.Reaction{check, open}},
		{Type: "message", TS: tPlain, User: bobID, Text: "thanks all"},
		{Type: "message", TS: tDone2, User: aliceID, Text: "where is the form?", Reactions: []slack.Reaction{check}, ThreadTS: tDone2, ReplyCount: 1},
		{Type: "message", TS: tCast, User: bobID, Text: "in the canvas", ThreadTS: tDone2, Subtype: "thread_broadcast"},
	}, false)
	// a ✅ in #general, which is no help channel
	h.app.S.Mutate(chGen, "1700000003.000300", func(m *slack.Message) { m.Reactions = append(m.Reactions, check) })

	h.importFile(filepath.Join(dir, "HideResolved.js"))
	if err := h.s.SetEnabled(h.ctx(), "HideResolved", true); err != nil {
		t.Fatal(err)
	}
	if info := h.plugin("HideResolved"); !info.Running || info.StartError != "" {
		t.Fatalf("HideResolved didn't start: %+v", info)
	}
	hidden := func(what, ch string, want ...string) {
		t.Helper()
		var got []string
		eventually(t, 5*time.Second, what, func() bool {
			has, n, ok := historyHidden(h, ch)
			got = got[:0]
			for _, ts := range []string{tOpen, tDone, tBoth, tPlain, tDone2, tCast, "1700000001.000100", "1700000002.000200", "1700000003.000300"} {
				if has(ts) {
					got = append(got, ts)
				}
			}
			return ok && n == len(want) && slices.Equal(got, want)
		})
	}
	hidden("the resolved tickets hidden", chHelp, tDone, tDone2, tCast)
	hidden("nothing hidden in #general", chGen)

	// the header's search button, and the toggle the plugin puts before it
	help := map[string]any{"channel": map[string]any{"id": chHelp, "name": "ysws-help", "is_channel": true}}
	h.render(1, "ViewHeaderSearch", help)
	shows := func(tip, count string, revealed bool) func([]any) bool {
		return func(nodes []any) bool {
			tg := hideToggleOf(nodes)
			return tg.btn != nil && tg.tip == tip && tg.count == count && tg.revealed == revealed && tg.searchAfter()
		}
	}
	tg := hideToggleOf(h.waitTree(t, 1, `the toggle saying "Show 3 resolved" before the search button`, shows("Show 3 resolved", "3", false)))
	// aria-pressed={!revealed}: the attribute React writes for a boolean
	// aria-*, its string
	if tg.pressed != "true" || tg.label != "Show 3 resolved" {
		t.Errorf("the toggle: aria-pressed %#v, aria-label %q; want \"true\" and its tip", tg.pressed, tg.label)
	}
	click := func(tg hideToggle) {
		t.Helper()
		k, _ := tg.btn["k"].(float64)
		if k == 0 {
			t.Fatal("the toggle has no node id to click")
		}
		h.tt.Bridge().Dispatch(int64(k), []byte(`{"type":"click","button":0,"buttons":0,"clientX":0,"clientY":0}`))
	}
	click(tg)
	hidden("nothing hidden once they're shown", chHelp)
	tg = hideToggleOf(h.waitTree(t, 1, `the toggle saying "Hide resolved messages"`, shows("Hide resolved messages", "", true)))
	click(tg)
	hidden("the resolved tickets hidden again", chHelp, tDone, tDone2, tCast)
	h.waitTree(t, 1, `the toggle saying "Show 3 resolved" again`, shows("Show 3 resolved", "3", false))

	// a ✅ lands on the plain message
	raw, _ := json.Marshal(map[string]any{"type": "reaction_added", "user": aliceID, "reaction": "white_check_mark", "event_ts": "1700000200.000100",
		"item": map[string]any{"type": "message", "channel": chHelp, "ts": tPlain}})
	h.app.Inject(slack.Event{Type: "reaction_added", Raw: raw})
	hidden("the message the ✅ landed on hidden", chHelp, tDone, tPlain, tDone2, tCast)
	h.waitTree(t, 1, `the toggle saying "Show 4 resolved"`, shows("Show 4 resolved", "4", false))

	// a jump to a resolved ticket: shown while the view highlights it
	setViewHighlight(h, chHelp, tDone)
	hidden("the highlighted ticket shown", chHelp, tPlain, tDone2, tCast)
	setViewHighlight(h, chHelp, "")
	hidden("hidden again after a plain navigation", chHelp, tDone, tPlain, tDone2, tCast)

	// #general's header has no toggle
	h.render(2, "ViewHeaderSearch", map[string]any{"channel": map[string]any{"id": chGen, "name": "general", "is_channel": true}})
	time.Sleep(200 * time.Millisecond) // what the store's changes would re-render
	gen := h.waitTree(t, 2, "#general's header", func([]any) bool { return true })
	if g := hideToggleOf(gen); g.btn != nil || !g.searchAfter() {
		t.Errorf("#general's header: toggle %v, the search button drawn %v; want no toggle and the button", g.btn != nil, g.searchAfter())
	}

	// stopped: nothing hidden
	if err := h.s.SetEnabled(h.ctx(), "HideResolved", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "nothing hidden once it stopped", func() bool {
		_, n, ok := historyHidden(h, chHelp)
		return ok && n == 0
	})
}

// hideToggle is HideResolved's toggle in a ViewHeaderSearch tree.
type hideToggle struct {
	btn        map[string]any
	tip, label string
	count      string
	pressed    any
	revealed   bool
	// pre-order positions of the toggle and of the native search button
	// (-1: not in the tree)
	toggleAt, searchAt int
}

// searchAfter reports whether the native search button is drawn, after
// the toggle when there is one.
func (tg hideToggle) searchAfter() bool { return tg.searchAt >= 0 && tg.searchAt > tg.toggleAt }

// hideToggleOf finds the toggle (button.slick-hide-resolved, data-qa
// slick-hide-resolved) in nodes: the Tooltip's tip round it, its label,
// pressed state and count, and where the native search button is.
func hideToggleOf(nodes []any) hideToggle {
	tg := hideToggle{toggleAt: -1, searchAt: -1}
	n := 0
	var walk func(ns []any, tip string)
	walk = func(ns []any, tip string) {
		for _, x := range ns {
			m, ok := x.(map[string]any)
			if !ok {
				continue
			}
			n++
			p, _ := m["p"].(map[string]any)
			in := tip
			if m["t"] == "@" && m["n"] == "Tooltip" {
				in, _ = p["tip"].(string)
			}
			if m["t"] == "@" && m["n"] == "ViewHeaderSearch" && tg.searchAt < 0 {
				tg.searchAt = n
			}
			kids, _ := m["c"].([]any)
			if c, _ := p["className"].(string); m["t"] == "button" && strings.Contains(" "+c+" ", " slick-hide-resolved ") && p["data-qa"] == "slick-hide-resolved" {
				tg.btn, tg.tip, tg.toggleAt = m, in, n
				tg.label, _ = p["aria-label"].(string)
				tg.pressed = p["aria-pressed"]
				tg.revealed = strings.Contains(" "+c+" ", " slick-hide-resolved--revealed ")
				tg.count = strings.TrimSpace(treeText(kids))
				continue
			}
			walk(kids, in)
		}
	}
	walk(nodes, "")
	return tg
}

// HideResolved's hooks into Taut (hide_resolved_test.go).

// historyHidden is what plugins' patches took out of channelHistory[ch]
// (Taut.HistoryHidden): whether a timestamp is one of them, how many, and
// whether Taut's answer is as of the latest change.
func historyHidden(h *harness, ch string) (has func(string) bool, n int, ok bool) {
	hid, ok := h.tt.HistoryHidden(ch)
	return hid.Has, hid.Len(), ok
}

// setViewHighlight is a navigation to ch's view highlighting ts ("" for
// none): viewUiState's highlightTs (Taut.SetViewHighlight).
func setViewHighlight(h *harness, ch, ts string) { h.tt.SetViewHighlight(ch, ts) }

// The channel's header tab reaches Slack's view state, where ChatTabs
// reads it to restore each channel's last tab: SetTabView's view goes
// through setRoute to T.setView, and the primary view becomes the tab's
// (toChannelTab's {id, viewType: Channel, params: {tabId, parentTab}}). A
// plain navigation's view is the channel's own again.
func TestSetTabViewReachesTheStore(t *testing.T) {
	h := newHarness(t)
	h.s.SetRoute(teamID, chGen, "")
	primary := func() map[string]any {
		var v map[string]any
		h.jsInto(`return globalThis.__taut.getState().view?.['v2::main::home::primary'] ?? null`, &v)
		return v
	}
	tab := func(v map[string]any) string {
		p, _ := v["params"].(map[string]any)
		id, _ := p["tabId"].(string)
		if parent, _ := p["parentTab"].(string); id != "" && parent != chGen {
			return "?"
		}
		return id
	}
	eventually(t, 5*time.Second, "the channel's own view", func() bool {
		v := primary()
		return v["id"] == chGen && v["viewType"] == "Channel" && tab(v) == ""
	})
	h.s.SetTabView(chGen, `{"id":"`+chGen+`","viewType":"Channel","params":{"tabId":"files","parentTab":"`+chGen+`"}}`)
	eventually(t, 5*time.Second, "the Files tab's view", func() bool {
		v := primary()
		return v["id"] == chGen && tab(v) == "files"
	})
	h.s.SetTabView(chGen, "")
	eventually(t, 5*time.Second, "the channel's own view again", func() bool {
		v := primary()
		return v["id"] == chGen && tab(v) == ""
	})
}

func testImage(w, h int, alpha byte) *image.NRGBA {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.SetNRGBA(x, y, color.NRGBA{R: byte(x * 7), G: byte(y * 5), B: 120, A: alpha})
		}
	}
	return m
}

func pngOf(t *testing.T, m image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, m); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestNativeImageLikeElectron: main halves' nativeImage does what
// Electron's does: PNG and JPEG data URLs (anything else is the empty
// image), resize keeping the aspect for a side left out, toBitmap as
// Skia's N32 (BGRA, premultiplied) and createFromBitmap back, a bitmap of
// the wrong size refused, thumbnails fitted within the size asked.
func TestNativeImageLikeElectron(t *testing.T) {
	p := pngOf(t, testImage(40, 20, 255))
	img := nativeFromDataURL("data:image/png;base64," + base64.StdEncoding.EncodeToString(p))
	if img == nil || img.W != 40 || img.H != 20 {
		t.Fatalf("a PNG data URL: %+v", img)
	}
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, testImage(16, 8, 255), nil); err != nil {
		t.Fatal(err)
	}
	if j := nativeFromDataURL("data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jb.Bytes())); j == nil || j.W != 16 || j.H != 8 {
		t.Errorf("a JPEG data URL: %+v", j)
	}
	for _, u := range []string{"data:image/svg+xml;base64,PHN2Zy8+", "data:text/plain,hello", "https://example.com/a.png", "data:image/png;base64,!!"} {
		if n := nativeFromDataURL(u); n != nil {
			t.Errorf("%q made an image: %+v", u, n)
		}
	}
	for _, c := range []struct{ w, h, ww, wh int }{{20, 0, 20, 10}, {0, 5, 10, 5}, {8, 8, 8, 8}, {0, 0, 40, 20}} {
		r, err := nativeResize(img, c.w, c.h, "best")
		if err != nil || r.W != c.ww || r.H != c.wh {
			t.Errorf("resize(%d, %d): %+v %v, want %d × %d", c.w, c.h, r, err, c.ww, c.wh)
		}
	}
	// toBitmap and back: opaque pixels exactly, translucent ones within the
	// premultiplication's rounding
	half := &nativeImg{}
	if n, err := encodeNative(testImage(6, 4, 128)); err == nil {
		half = n
	}
	for _, in := range []*nativeImg{img, half} {
		bgra, err := nativeBitmap(in)
		if err != nil || len(bgra) != in.W*in.H*4 {
			t.Fatalf("toBitmap: %d bytes, %v", len(bgra), err)
		}
		back, err := nativeFromBitmap(bgra, in.W, in.H)
		if err != nil {
			t.Fatal(err)
		}
		a, _ := decodeNative(in.PNG)
		b, _ := decodeNative(back.PNG)
		for i := range a.Pix {
			if d := int(a.Pix[i]) - int(b.Pix[i]); d > 2 || d < -2 {
				t.Fatalf("pixel byte %d: %d before toBitmap, %d after createFromBitmap", i, a.Pix[i], b.Pix[i])
			}
		}
	}
	if _, err := nativeFromBitmap(make([]byte, 10), 2, 2); err == nil {
		t.Error("createFromBitmap took a buffer of the wrong size")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "big.png")
	if err := os.WriteFile(file, pngOf(t, testImage(300, 150, 255)), 0o644); err != nil {
		t.Fatal(err)
	}
	if th, err := nativeThumbnail(file, 100, 100); err != nil || th.W != 100 || th.H != 50 {
		t.Errorf("a 300 × 150 PNG's thumbnail at 100: %+v %v, want 100 × 50", th, err)
	}
	if _, err := nativeThumbnail(dir, 64, 64); err == nil {
		t.Error("a folder (an .app bundle) had a thumbnail")
	}
}

// testIconFilesLikeTheirThumbnails: an .icns file's thumbnail is its
// largest PNG icon; an .exe's is its first icon group's largest icon, a
// PNG entry (Vista's 256 px icons) or a 32-bit DIB.
func testIconFilesLikeTheirThumbnails(t *testing.T) {
	small, big := pngOf(t, testImage(32, 32, 255)), pngOf(t, testImage(64, 64, 255))
	var icns bytes.Buffer
	entry := func(typ string, data []byte) {
		icns.WriteString(typ)
		_ = binary.Write(&icns, binary.BigEndian, uint32(8+len(data)))
		icns.Write(data)
	}
	icns.WriteString("icns")
	_ = binary.Write(&icns, binary.BigEndian, uint32(0)) // patched below
	entry("ic11", small)
	entry("info", []byte("not an image"))
	entry("ic12", big)
	b := icns.Bytes()
	binary.BigEndian.PutUint32(b[4:], uint32(len(b)))
	m, err := largestICNS(b)
	if err != nil || m.Bounds().Dx() != 64 {
		t.Errorf("the .icns: %v, %v; want its 64 px icon", m, err)
	}

	const va = 0x4000
	for _, c := range []struct {
		name string
		icon []byte
		w    int
	}{{"a PNG icon", big, 64}, {"a 32-bit DIB", iconDIB(16), 16}} {
		img, err := iconFromResources(resourceSection(va, c.icon), va)
		if err != nil || img.Bounds().Dx() != c.w {
			t.Errorf("%s: %v, %v; want %d px", c.name, img, err, c.w)
		}
	}
}

// iconDIB is a w × w 32-bit icon resource: its BITMAPINFOHEADER (height
// counting the AND mask), the pixels bottom up, then the mask.
func iconDIB(w int) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, struct {
		Size                 uint32
		W, H                 int32
		Planes, BitCount     uint16
		Compression, ImgSize uint32
		XPPM, YPPM           int32
		Used, Important      uint32
	}{40, int32(w), int32(2 * w), 1, 32, 0, 0, 0, 0, 0, 0})
	for i := 0; i < w*w; i++ {
		b.Write([]byte{200, 100, 50, 255})
	}
	b.Write(make([]byte, w*w/8))
	return b.Bytes()
}

// resourceSection is a PE .rsrc section (at RVA va) with one icon group
// of one icon (id 1), each under language 0x409.
func resourceSection(va uint32, icon []byte) []byte {
	group := []byte{0, 0, 1, 0, 1, 0} // GRPICONDIR: an icon group of 1
	g := make([]byte, 14)
	g[4], g[6] = 1, 32                                      // planes, bit count (width 0: 256)
	binary.LittleEndian.PutUint32(g[8:], uint32(len(icon))) // bytes in res
	binary.LittleEndian.PutUint16(g[12:], 1)                // the icon's id
	group = append(group, g...)

	dir := func(entries ...[2]uint32) []byte {
		out := make([]byte, 16, 16+8*len(entries))
		binary.LittleEndian.PutUint16(out[14:], uint16(len(entries)))
		for _, e := range entries {
			var x [8]byte
			binary.LittleEndian.PutUint32(x[:], e[0])
			binary.LittleEndian.PutUint32(x[4:], e[1])
			out = append(out, x[:]...)
		}
		return out
	}
	const sub = 0x80000000
	// the layout: the root, the two type dirs, the two name dirs (each to
	// its language), the two data entries, then the data, each part's
	// offset the sum of the lengths before it
	dirLen := func(n int) uint32 { return uint32(16 + 8*n) }
	offIconType := dirLen(2)
	offGroupType := offIconType + dirLen(1)
	offIconLang := offGroupType + dirLen(1)
	offGroupLang := offIconLang + dirLen(1)
	offIconEntry := offGroupLang + dirLen(1)
	offGroupEntry := offIconEntry + 16
	offData := offGroupEntry + 16
	root := dir([2]uint32{rtIcon, sub | offIconType}, [2]uint32{rtGroupIcon, sub | offGroupType})
	iconType := dir([2]uint32{1, sub | offIconLang})
	groupType := dir([2]uint32{1, sub | offGroupLang})
	iconLang := dir([2]uint32{0x409, offIconEntry})
	groupLang := dir([2]uint32{0x409, offGroupEntry})
	iconEntry := make([]byte, 16)
	binary.LittleEndian.PutUint32(iconEntry, va+offData)
	binary.LittleEndian.PutUint32(iconEntry[4:], uint32(len(icon)))
	groupEntry := make([]byte, 16)
	binary.LittleEndian.PutUint32(groupEntry, va+offData+uint32(len(icon)))
	binary.LittleEndian.PutUint32(groupEntry[4:], uint32(len(group)))
	var out []byte
	for _, part := range [][]byte{root, iconType, groupType, iconLang, groupLang, iconEntry, groupEntry, icon, group} {
		out = append(out, part...)
	}
	if uint32(len(out)) != offData+uint32(len(icon)+len(group)) {
		panic("the resource section's parts aren't where their offsets say")
	}
	return out
}

// TestImageFilePolicy: a main half's nativeImage decodes a file the user
// picked for it (dialog.openFile), not one another plugin's pick, nor
// anything in Clack's own folders.
func TestImageFilePolicy(t *testing.T) {
	h := newHarness(t)
	pic := filepath.Join(t.TempDir(), "mine.png")
	if err := os.WriteFile(pic, pngOf(t, testImage(4, 4, 255)), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := h.s.imageFile("CustomAppIcon", pic); got != "" {
		t.Errorf("an unpicked file was readable: %q", got)
	}
	h.s.notePick("CustomAppIcon", pic) // its dialog.openFile answered with it
	if got := h.s.imageFile("CustomAppIcon", pic); got == "" {
		t.Error("the file picked for CustomAppIcon isn't its to decode")
	}
	if got := h.s.imageFile("OtherPlugin", pic); got != "" {
		t.Errorf("another plugin may decode CustomAppIcon's pick: %q", got)
	}
	inside := filepath.Join(h.s.dir, "plugins", "x.png")
	if err := os.WriteFile(inside, pngOf(t, testImage(4, 4, 255)), 0o644); err != nil {
		t.Fatal(err)
	}
	h.s.notePick("CustomAppIcon", inside)
	if got := h.s.imageFile("CustomAppIcon", inside); got != "" {
		t.Errorf("a file in Clack's own folders was readable: %q", got)
	}
}

// pngWithSize is a small PNG whose header gives w × h: its IHDR's width
// and height, and the chunk's CRC to match.
func pngWithSize(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if string(b[12:16]) != "IHDR" {
		t.Fatalf("no IHDR first: %q", b[12:16])
	}
	binary.BigEndian.PutUint32(b[16:], uint32(w))
	binary.BigEndian.PutUint32(b[20:], uint32(h))
	binary.BigEndian.PutUint32(b[29:], crc32.ChecksumIEEE(b[12:29]))
	return b
}

// jpegWithSize is a small JPEG whose header gives w × h: its frame
// header's (SOF0: length, precision, height, width).
func jpegWithSize(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	i := bytes.Index(b, []byte{0xff, 0xc0})
	if i < 0 {
		t.Fatal("no frame header")
	}
	binary.BigEndian.PutUint16(b[i+5:], uint16(h))
	binary.BigEndian.PutUint16(b[i+7:], uint16(w))
	return b
}

// allocated is how many bytes f allocates.
func allocated(f func()) uint64 {
	runtime.GC()
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

// TestNativeImageSizeLimits: an image's size is read from its header and
// checked against nativeImage's limits (8192 px a side, a 64 MiB pixel
// buffer) before it's decoded, since Go's decoders make the whole pixel
// buffer from the header's size. A PNG or a JPEG whose header gives a size
// past them is the empty image whichever way a main half hands it in (a
// buffer, a data URL, an image's own PNG for resize and toBitmap, an app
// icon), and reading it allocates next to nothing. A bitmap or a resize
// past them is refused before its buffer is made. Within the limits the
// same images decode, and an app icon wider than 1024 px goes to the OS
// fit to it.
func TestNativeImageSizeLimits(t *testing.T) {
	const budget = 1 << 20 // bytes: the header's read, never its pixels
	for _, c := range []struct {
		what string
		b    []byte
	}{
		{"a PNG 20000 px a side", pngWithSize(t, 20000, 20000)},
		{"a PNG of 6000 × 6000 (144 MB of pixels)", pngWithSize(t, 6000, 6000)},
		{"a PNG 9000 × 1", pngWithSize(t, 9000, 1)},
		{"a JPEG 20000 px a side", jpegWithSize(t, 20000, 20000)},
		{"a JPEG of 6000 × 6000", jpegWithSize(t, 6000, 6000)},
	} {
		b64 := base64.StdEncoding.EncodeToString(c.b)
		var err error
		if n := allocated(func() { _, err = decodeImageBytes(c.b) }); err == nil || n > budget {
			t.Errorf("%s: decoded (err %v), %d bytes allocated, want refused within %d", c.what, err, n, budget)
		}
		if n := allocated(func() {
			if img := nativeFromDataURL("data:image/png;base64," + b64); img != nil {
				t.Errorf("%s: a data URL of it is %d × %d, want the empty image", c.what, img.W, img.H)
			}
		}); n > budget+uint64(len(b64))*4 {
			t.Errorf("%s: its data URL allocated %d bytes", c.what, n)
		}
		if n := allocated(func() { _, err = appIconPNG(c.b) }); err == nil || n > budget {
			t.Errorf("%s: as an app icon: err %v, %d bytes allocated", c.what, err, n)
		}
		if bytes.HasPrefix(c.b, pngMagic) {
			own := &nativeImg{PNG: b64, W: 1, H: 1}
			if n := allocated(func() {
				if _, err := decodeNative(b64); err == nil {
					t.Errorf("%s: decodeNative took it", c.what)
				}
				if _, err := nativeResize(own, 16, 16, "best"); err == nil {
					t.Errorf("%s: resize took it", c.what)
				}
				if _, err := nativeBitmap(own); err == nil {
					t.Errorf("%s: toBitmap took it", c.what)
				}
			}); n > 3*budget {
				t.Errorf("%s: resize and toBitmap allocated %d bytes", c.what, n)
			}
		}
	}
	// a bitmap or a resize past the limits, refused before its buffer
	if n := allocated(func() {
		if _, err := nativeFromBitmap(make([]byte, 16), 5000, 5000); err == nil {
			t.Error("a 5000 × 5000 bitmap of 16 bytes was taken")
		}
	}); n > budget {
		t.Errorf("a bitmap past the limits allocated %d bytes", n)
	}
	small, err := encodeNative(image.NewNRGBA(image.Rect(0, 0, 4, 4)))
	if err != nil {
		t.Fatal(err)
	}
	if n := allocated(func() {
		if _, err := nativeResize(small, 9000, 9000, "best"); err == nil {
			t.Error("a resize to 9000 × 9000 was taken")
		}
	}); n > budget {
		t.Errorf("a resize past the limits allocated %d bytes", n)
	}

	// within the limits
	for _, b := range [][]byte{pngWithSize(t, 2, 2), jpegWithSize(t, 8, 8)} {
		if m, err := decodeImageBytes(b); err != nil || m.Bounds().Dx() == 0 {
			t.Errorf("an image within the limits: %v", err)
		}
	}
	wide := image.NewNRGBA(image.Rect(0, 0, 1500, 30))
	var buf bytes.Buffer
	if err := png.Encode(&buf, wide); err != nil {
		t.Fatal(err)
	}
	icon, err := appIconPNG(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	m, err := png.Decode(bytes.NewReader(icon))
	if err != nil {
		t.Fatal(err)
	}
	if s := m.Bounds().Size(); s != image.Pt(maxAppIcon, 20) {
		t.Errorf("a 1500 × 30 app icon went to the OS as %v, want 1024 × 20", s)
	}
}
