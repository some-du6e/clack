package slick

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

// The harness: a core.App over a synthetic store (made-up people,
// channels and messages; no real Slack), a fake Slack Web API that records
// calls, Taut with UI hooks that capture what plugins ask the UI for, and
// Slick on top. Nothing reaches the network: fetches outside the fake API
// answer from h.fetches or 404.

const (
	selfID  = "USELF00001"
	aliceID = "UALICE0001"
	bobID   = "UBOB000001"
	teamID  = "T0266FRGM"
	entID   = "E09V59WQY1E"
	chGen   = "C0GENERAL1"
	chAnn   = "C0ANNOUNC1"
	chPriv  = "G0PRIVATE1"
	dmAlice = "D0ALICE001"
	sbID    = "USLACKBOT"
)

type fakeAPI struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls []apiCall
	reply map[string]any
}

type apiCall struct {
	Method string
	Form   url.Values
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{reply: map[string]any{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(8 << 20)
		method := strings.TrimPrefix(r.URL.Path, "/api/")
		f.mu.Lock()
		f.calls = append(f.calls, apiCall{method, r.Form})
		rep, ok := f.reply[method]
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			rep = map[string]any{"ok": true}
		}
		_ = json.NewEncoder(w).Encode(rep)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) called(method string) []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []url.Values
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c.Form)
		}
	}
	return out
}

func (f *fakeAPI) set(method string, reply any) {
	f.mu.Lock()
	f.reply[method] = reply
	f.mu.Unlock()
}

type testUI struct {
	mu       sync.Mutex
	trees    map[uint64][]byte
	patched  []string
	styles   map[string]string
	order    []string // style keys in cascade order (a new key is appended, a replaced one keeps its place)
	overlays []taut.Overlay
	tabs     []taut.PreferencesTab
	toasts   []string
	goCalls  []int64  // the {"$gofn"} ids JS called (UIHooks.CallGo)
	goArgs   [][]byte // each call's arguments (JSON), as goCalls
}

// argsOf is the arguments (JSON) of each call JS made to Go func id.
func (u *testUI) argsOf(id int64) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []string
	for i, c := range u.goCalls {
		if c == id {
			out = append(out, string(u.goArgs[i]))
		}
	}
	return out
}

// callOrder is the Go funcs among ids JS called, in call order.
func (u *testUI) callOrder(ids ...int64) []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []int64
	for _, c := range u.goCalls {
		if slices.Contains(ids, c) {
			out = append(out, c)
		}
	}
	return out
}

// called reports how many times JS called Go func id.
func (u *testUI) called(id int64) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	n := 0
	for _, c := range u.goCalls {
		if c == id {
			n++
		}
	}
	return n
}

func (u *testUI) hooks() taut.UIHooks {
	return taut.UIHooks{
		Deliver: func(root uint64, tree []byte) {
			u.mu.Lock()
			u.trees[root] = append([]byte(nil), tree...)
			u.mu.Unlock()
		},
		SetPatched: func(names []string) { u.mu.Lock(); u.patched = names; u.mu.Unlock() },
		CallGo: func(id int64, args []byte) ([]byte, error) {
			u.mu.Lock()
			u.goCalls = append(u.goCalls, id)
			u.goArgs = append(u.goArgs, append([]byte(nil), args...))
			u.mu.Unlock()
			return []byte("null"), nil
		},
		SetStyle: func(k, css string) {
			u.mu.Lock()
			if _, ok := u.styles[k]; !ok {
				u.order = append(u.order, k)
			}
			u.styles[k] = css
			u.mu.Unlock()
		},
		RemoveStyle: func(k string) {
			u.mu.Lock()
			if _, ok := u.styles[k]; ok {
				for i, x := range u.order {
					if x == k {
						u.order = append(u.order[:i:i], u.order[i+1:]...)
						break
					}
				}
			}
			delete(u.styles, k)
			u.mu.Unlock()
		},
		Overlays:        func(o []taut.Overlay) { u.mu.Lock(); u.overlays = o; u.mu.Unlock() },
		PreferencesTabs: func(tabs []taut.PreferencesTab) { u.mu.Lock(); u.tabs = tabs; u.mu.Unlock() },
		Toast: func(text, icon string, d time.Duration) {
			u.mu.Lock()
			u.toasts = append(u.toasts, text)
			u.mu.Unlock()
		},
		Input: func(op string, w taut.InputWhere, arg json.RawMessage) any {
			if op == "getContents" {
				return []map[string]string{{"insert": "\n"}}
			}
			return nil
		},
	}
}

// before reports whether style key a comes before key b in the cascade.
func (u *testUI) before(a, b string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	ia, ib := -1, -1
	for i, k := range u.order {
		switch k {
		case a:
			ia = i
		case b:
			ib = i
		}
	}
	return ia >= 0 && ib >= 0 && ia < ib
}

func (u *testUI) style(substr string) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	for k, v := range u.styles {
		if strings.Contains(k, substr) {
			return v
		}
	}
	return ""
}

type harness struct {
	media *harnessMedia // what the page's <audio> elements open (media_api_test.go)
	t     *testing.T
	tt    *taut.Taut
	s     *Slick
	app   *core.App
	api   *fakeAPI
	ui    *testUI
	dir   string

	pickMu  sync.Mutex
	picks   [][]jsrt.PickedFile // what the next choosers give (willPick), oldest first
	accepts []string            // each chooser's accept attribute

	fetchMu sync.Mutex
	fetches map[string]string // URL prefix → JSON body
	fetched []string
	cookied []string // fetched URLs that carried a Cookie header

	spellMu sync.Mutex
	spell   []bool // Options.SpellChecker calls (Electron's session spellchecker)

	iconMu sync.Mutex
	icons  [][]byte // Options.SetAppIcon calls (nil: Clack's own icon)
	pick   string   // what Options.OpenFile answers ("" cancelled)
}

func (h *harness) setAppIcon(png []byte) {
	h.iconMu.Lock()
	h.icons = append(h.icons, png)
	h.iconMu.Unlock()
}

// appIcons is the SetAppIcon calls so far.
func (h *harness) appIcons() [][]byte {
	h.iconMu.Lock()
	defer h.iconMu.Unlock()
	return append([][]byte(nil), h.icons...)
}

func (h *harness) openFile(title, accept string) (string, error) {
	h.iconMu.Lock()
	defer h.iconMu.Unlock()
	return h.pick, nil
}

func (h *harness) spellChecker(on bool) {
	h.spellMu.Lock()
	h.spell = append(h.spell, on)
	h.spellMu.Unlock()
}

// spellOn is the session spellchecker's last state (true: never set).
func (h *harness) spellOn() bool {
	h.spellMu.Lock()
	defer h.spellMu.Unlock()
	return len(h.spell) == 0 || h.spell[len(h.spell)-1]
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	api := newFakeAPI(t)
	return newHarnessOn(t, api, slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test%2Fcookie", UserID: selfID, Team: teamID, EnterpriseID: entID,
		TeamURL: api.srv.URL + "/", EnterpriseURL: api.srv.URL + "/"}))
}

// newHarnessOn is newHarness with Clack's client c (on another fake
// Slack, e.g. internal/fakeslack's); api still answers fetches of its own
// URL.
func newHarnessOn(t *testing.T, api *fakeAPI, c *slack.Client) *harness {
	t.Helper()
	st := store.New("")
	seed(st)
	app := core.New(c, st)
	if u, ok := st.User(selfID); ok {
		app.S.Self = *u
	}
	app.ServeOffline()
	return newHarnessApp(t, api, app)
}

// newBootedHarness is the harness over fakeslack's own workspace, booted
// as Clack boots, with the realtime socket up: presence_sub goes out and
// the gateway's answers (presence_change) come in.
func newBootedHarness(t *testing.T, fs *fakeslack.Server) *harness {
	t.Helper()
	app := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(app.Shutdown)
	evs, stop := app.Subscribe()
	if err := app.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	app.SetRealtime(true)
	deadline := time.After(15 * time.Second)
	for connected := false; !connected; {
		select {
		case ev := <-evs:
			connected = ev.Type == "connection" && ev.Connected
		case <-deadline:
			t.Fatal("timed out waiting for the realtime socket")
		}
	}
	stop()
	return newHarnessApp(t, newFakeAPI(t), app)
}

// newHarnessWithTimeout is newHarness with a custom JS task timeout (for
// interrupt-recovery tests).
func newHarnessWithTimeout(t *testing.T, taskTimeout time.Duration) *harness {
	t.Helper()
	api := newFakeAPI(t)
	c := slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test%2Fcookie", UserID: selfID, Team: teamID, EnterpriseID: entID,
		TeamURL: api.srv.URL + "/", EnterpriseURL: api.srv.URL + "/"})
	st := store.New("")
	seed(st)
	app := core.New(c, st)
	if u, ok := st.User(selfID); ok {
		app.S.Self = *u
	}
	app.ServeOffline()
	return newHarnessAppOpts(t, api, app, func(o *taut.Options) { o.TaskTimeout = taskTimeout })
}

// newHarnessApp is the harness's Taut, Slick and UI over app.
func newHarnessApp(t *testing.T, api *fakeAPI, app *core.App) *harness {
	return newHarnessAppOpts(t, api, app, nil)
}

func newHarnessAppOpts(t *testing.T, api *fakeAPI, app *core.App, tweak func(*taut.Options)) *harness {
	t.Helper()
	h := &harness{t: t, app: app, api: api, dir: t.TempDir(), fetches: map[string]string{},
		ui: &testUI{trees: map[uint64][]byte{}, styles: map[string]string{}}, media: &harnessMedia{}}
	opts := taut.Options{
		App: app, Dir: filepath.Join(h.dir, "taut"), CredsPath: filepath.Join(h.dir, "creds.json"), UI: h.ui.hooks(), NoAutoStart: true,
		CacheDir: filepath.Join(os.TempDir(), "clack-slick-test-cache"), Fetch: h.fetch,
		Log: func(level, msg string) {
			if level == "error" || level == "warn" {
				t.Logf("js %s: %s", level, msg)
			}
		},
	}
	withPageMedia(&opts, h.media) // media_api_test.go
	withPageAudio(&opts)          // audio_api_test.go: decodeAudioData and MediaRecorder, as the client has them
	opts.PickFiles = h.pickFiles  // what a file input's chooser gives (willPick)
	if tweak != nil {
		tweak(&opts)
	}
	tt, err := taut.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	h.tt = tt
	s, err := New(Options{Taut: tt, Dir: filepath.Join(h.dir, "slick"), NoAutoStart: true, NoUpdates: true,
		SlackCSS: slackc.NativeTransitionsCSS, SlackCSSHref: slackc.SlackCSSHref, SpellChecker: h.spellChecker,
		SetAppIcon: h.setAppIcon, OpenFile: h.openFile})
	if err != nil {
		t.Fatal(err)
	}
	h.s = s
	t.Cleanup(func() {
		_ = s.Close()
		_ = tt.Close()
	})
	return h
}

func (h *harness) fetch(ctx context.Context, req *http.Request) (*http.Response, error) {
	u := req.URL.String()
	if strings.HasPrefix(u, h.api.srv.URL) {
		return http.DefaultClient.Do(req.WithContext(ctx))
	}
	h.fetchMu.Lock()
	defer h.fetchMu.Unlock()
	h.fetched = append(h.fetched, u)
	if req.Header.Get("Cookie") != "" {
		h.cookied = append(h.cookied, u)
	}
	best := ""
	for prefix := range h.fetches {
		if strings.HasPrefix(u, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	if best != "" {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(h.fetches[best])), Request: req}, nil
	}
	return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil)), Request: req}, nil
}

func (h *harness) answer(prefix, body string) {
	h.fetchMu.Lock()
	h.fetches[prefix] = body
	h.fetchMu.Unlock()
}

func (h *harness) wasFetched(prefix string) bool {
	h.fetchMu.Lock()
	defer h.fetchMu.Unlock()
	for _, u := range h.fetched {
		if strings.HasPrefix(u, prefix) {
			return true
		}
	}
	return false
}

// seed fills the store with a small synthetic workspace.
func seed(s *store.Store) {
	s.Lock()
	s.TeamID, s.TeamName, s.TeamDomain = teamID, "Synthetic Club", "hackclub"
	s.Unlock()
	s.PutUsers([]slack.User{
		{ID: selfID, Name: "me", RealName: "Test Self", TZ: "America/New_York", Profile: slack.Profile{DisplayName: "self", RealName: "Test Self", Pronouns: "they/them"}},
		{ID: aliceID, Name: "alice", RealName: "Alice Example", TZ: "Europe/London", Profile: slack.Profile{DisplayName: "alice", RealName: "Alice Example", Pronouns: "she/her"}},
		{ID: bobID, Name: "bob", RealName: "Bob Example", Profile: slack.Profile{DisplayName: "bob", RealName: "Bob Example"}},
		{ID: sbID, Name: "slackbot", RealName: "Slackbot", IsBot: true, Profile: slack.Profile{DisplayName: "Slackbot"}},
	})
	posting, _ := json.Marshal(map[string]any{"posting_restricted_to": map[string]any{"type": []string{"admin"}, "user": []string{aliceID}}})
	s.PutConv(slack.Conversation{ID: chGen, Name: "general", IsChannel: true, IsMember: true, IsGeneral: true, NumMembers: 1234})
	s.PutConv(slack.Conversation{ID: chAnn, Name: "announcements", IsChannel: true, IsMember: true, NumMembers: 99, Properties: posting})
	s.PutConv(slack.Conversation{ID: chPriv, Name: "secret-club", IsChannel: false, IsGroup: true, IsPrivate: true, IsMember: true, NumMembers: 3})
	s.PutConv(slack.Conversation{ID: dmAlice, IsIM: true, User: aliceID, IsMember: true})
	s.PutConv(slack.Conversation{ID: "D0SLACKBO1", IsIM: true, User: sbID, IsMember: true})
	s.SetLatest(chGen, []slack.Message{
		{Type: "message", TS: "1700000001.000100", User: aliceID, Text: "the job fair is today, damn"},
		{Type: "message", TS: "1700000002.000200", User: bobID, Text: "see https://example.com/?utm_source=x", Reactions: []slack.Reaction{{Name: "tada", Count: 2, Users: []string{aliceID, selfID}}}},
		{Type: "message", TS: "1700000003.000300", User: selfID, Text: "hello there"},
		{Type: "message", TS: "1700000004.000400", BotID: "B0BOT00001", Username: "Relay", Text: "relayed hi", Subtype: "bot_message"},
	}, false)
	s.SetLatest(dmAlice, []slack.Message{{Type: "message", TS: "1700000010.000100", User: aliceID, Text: "hi"}}, false)
	s.PutBot("B0BOT00001", store.BotInfo{Name: "Helper Bot"})
}

// willPick makes the next file chooser a page opens give files (none:
// the user cancels it).
func (h *harness) willPick(files ...jsrt.PickedFile) {
	h.pickMu.Lock()
	h.picks = append(h.picks, files)
	h.pickMu.Unlock()
}

// pickFiles is the harness's file chooser (taut.Options.PickFiles).
func (h *harness) pickFiles(accept string, multiple bool) ([]jsrt.PickedFile, error) {
	h.pickMu.Lock()
	defer h.pickMu.Unlock()
	h.accepts = append(h.accepts, accept)
	if len(h.picks) == 0 {
		return nil, nil
	}
	files := h.picks[0]
	h.picks = h.picks[1:]
	return files, nil
}

// choosers is the accept attribute of each file chooser a page opened.
func (h *harness) choosers() []string {
	h.pickMu.Lock()
	defer h.pickMu.Unlock()
	return append([]string(nil), h.accepts...)
}

func (h *harness) ctx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	h.t.Cleanup(cancel)
	return ctx
}

func (h *harness) rt() *jsrt.Runtime {
	rt, err := h.s.js()
	if err != nil {
		h.t.Fatal(err)
	}
	return rt
}

var jsN int
var jsMu sync.Mutex

// js evaluates an async function body with S = __slick, T = __taut, TA =
// the base TautAPI, and returns its JSON result.
func (h *harness) js(body string) json.RawMessage {
	h.t.Helper()
	rt := h.rt()
	jsMu.Lock()
	jsN++
	name := fmt.Sprintf("__slickTest%d", jsN)
	jsMu.Unlock()
	src := fmt.Sprintf("globalThis.%s = async () => { const S = globalThis.__slick; const T = globalThis.__taut; const TA = globalThis.TautAPI; %s }", name, body)
	if _, err := rt.Eval(name+".js", src); err != nil {
		h.t.Fatalf("js: %v\n%s", err, body)
	}
	out, err := rt.Call(h.ctx(), name)
	if err != nil {
		h.t.Fatalf("js: %v\n%s", err, body)
	}
	return out
}

func (h *harness) jsInto(body string, v any) {
	h.t.Helper()
	if err := json.Unmarshal(h.js(body), v); err != nil {
		h.t.Fatalf("js result: %v", err)
	}
}

func eventually(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// render mounts a Slack component through Taut's bridge and returns its tree.
func (h *harness) render(root uint64, name string, props any) []any {
	h.t.Helper()
	b, _ := json.Marshal(props)
	h.ui.mu.Lock()
	delete(h.ui.trees, root)
	h.ui.mu.Unlock()
	h.tt.Bridge().Render(root, name, b)
	var tree []byte
	eventually(h.t, 5*time.Second, "a tree for "+name, func() bool {
		h.ui.mu.Lock()
		defer h.ui.mu.Unlock()
		tree = h.ui.trees[root]
		return tree != nil
	})
	var nodes []any
	if err := json.Unmarshal(tree, &nodes); err != nil {
		h.t.Fatalf("tree: %v: %s", err, tree)
	}
	return nodes
}

func findNative(nodes []any, n string) map[string]any {
	for _, x := range nodes {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		if m["t"] == "@" && m["n"] == n {
			return m
		}
		if kids, ok := m["c"].([]any); ok {
			if f := findNative(kids, n); f != nil {
				return f
			}
		}
	}
	return nil
}

func treeText(nodes []any) string {
	var b strings.Builder
	var walk func([]any)
	walk = func(ns []any) {
		for _, x := range ns {
			if m, ok := x.(map[string]any); ok {
				if m["t"] == "#" {
					fmt.Fprint(&b, m["v"])
				}
				if kids, ok := m["c"].([]any); ok {
					walk(kids)
				}
				if p, ok := m["p"].(map[string]any); ok {
					for _, v := range p {
						if el, ok := v.(map[string]any); ok {
							if sub, ok := el["$el"].([]any); ok {
								walk(sub)
							}
						}
					}
				}
			}
		}
	}
	walk(nodes)
	return b.String()
}

// state is what Taut's and Slick's runtimes have registered.
type state struct {
	Running    []string `json:"running"`
	Mains      []string `json:"mains"`
	Components []string `json:"components"`
	// ComponentPatches: how many patches match each component (Taut's
	// matchers), so a plugin's own patch on a name Slick also patches
	// still shows when it's left behind
	ComponentPatches map[string]int `json:"componentPatches"`
	Thunks           []string       `json:"thunks"`
	RTM              []string       `json:"rtm"`
	SendChecks       int            `json:"sendChecks"`
	SendTransforms   int            `json:"sendTransforms"`
	Styles           []string       `json:"styles"`
	Slices           []string       `json:"slices"`
	StatePatches     int            `json:"statePatches"`
	Tabs             []string       `json:"tabs"`
	Overlays         []string       `json:"overlays"`
	Resize           int            `json:"resize"`
	Delta            int            `json:"deltaTransforms"`
	Documents        int            `json:"documentListeners"`
	MainListeners    int            `json:"mainListeners"`
	Protocols        []string       `json:"protocols"`
	NetRules         int            `json:"netRules"`
	NotifyFilters    int            `json:"notificationFilters"`
	Switches         []string       `json:"switches"`
	MessageActions   int            `json:"messageActions"`
	ExportHooks      []string       `json:"exportHooks"`
	Panels           []string       `json:"panels"`
	// MessageMenu: Slick's own MAMenu patch is installed (with the first
	// message action provider, until the last goes)
	MessageMenu bool `json:"messageMenu"`
}

func (h *harness) state() state {
	var st state
	h.jsInto(`return { ...T.introspect ? globalThis.__taut.introspect() : {}, ...S.introspect() }`, &st)
	return st
}

// registrations lists what a plugin added, as comparable strings.
func (st state) registrations() []string {
	var out []string
	add := func(kind string, xs []string) {
		for _, x := range xs {
			out = append(out, kind+":"+x)
		}
	}
	// one entry per patch, less Slick's own MAMenu patch while it's
	// installed (with the providers): a plugin's own MAMenu patch left
	// behind after a stop still counts
	names := make([]string, 0, len(st.ComponentPatches))
	for name := range st.ComponentPatches {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		k := st.ComponentPatches[name]
		if name == "MAMenu" && st.MessageMenu {
			k--
		}
		for i := 0; i < k; i++ {
			out = append(out, "component:"+name)
		}
	}
	add("panel", st.Panels)
	add("export", st.ExportHooks)
	add("thunk", st.Thunks)
	add("rtm", st.RTM)
	add("style", st.Styles)
	add("slice", st.Slices)
	add("tab", st.Tabs)
	add("overlay", st.Overlays)
	add("protocol", st.Protocols)
	n := func(kind string, k int) {
		for i := 0; i < k; i++ {
			out = append(out, fmt.Sprintf("%s#%d", kind, i))
		}
	}
	n("sendCheck", st.SendChecks)
	n("sendTransform", st.SendTransforms)
	n("statePatch", st.StatePatches)
	n("resize", st.Resize)
	n("delta", st.Delta)
	n("document", st.Documents)
	n("mainListener", st.MainListeners)
	n("netRule", st.NetRules)
	n("notifyFilter", st.NotifyFilters)
	n("messageActions", st.MessageActions)
	return out
}

func has(list []string, x string) bool {
	for _, y := range list {
		if y == x {
			return true
		}
	}
	return false
}

func hasPrefix(list []string, p string) bool {
	for _, y := range list {
		if strings.HasPrefix(y, p) {
			return true
		}
	}
	return false
}

// importFile installs a built plugin file the way a user does.
func (h *harness) importFile(path string) string {
	h.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		h.t.Fatal(err)
	}
	name, err := h.s.Import(h.ctx(), b)
	if err != nil {
		h.t.Fatalf("import %s: %v", filepath.Base(path), err)
	}
	return name
}

func (h *harness) plugin(id string) PluginInfo {
	for _, p := range h.s.Settings().Plugins {
		if p.ID == id {
			return p
		}
	}
	h.t.Fatalf("%s isn't installed", id)
	return PluginInfo{}
}
