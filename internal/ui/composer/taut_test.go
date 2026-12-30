package composer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Synthetic state only: a made-up workspace and a fake Slack API that
// records calls. No real Slack, no real message contents.

const (
	tSelf  = "USELF"
	tTeam  = "T0266FRGM"   // the Hack Club team id, so hackClubOnly plugins run
	tEnt   = "E09V59WQY1E" // and its grid
	tChGen = "C0GENERAL"
)

type fakeSlack struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls []fakeCall
	reply map[string]any // method → answer, overriding the defaults
}

type fakeCall struct {
	Method string
	Form   url.Values
}

func newFakeSlack(t testing.TB) *fakeSlack {
	f := &fakeSlack{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := strings.TrimPrefix(r.URL.Path, "/api/")
		if rest, ok := strings.CutPrefix(r.URL.Path, "/edge/"); ok { // edge/<enterprise>/<path>, JSON body
			_, p, _ := strings.Cut(rest, "/")
			method = "edge/" + p
			body, _ := io.ReadAll(r.Body)
			r.Form = url.Values{"body": {string(body)}}
		} else {
			_ = r.ParseMultipartForm(8 << 20)
		}
		f.mu.Lock()
		f.calls = append(f.calls, fakeCall{method, r.Form})
		n := len(f.calls)
		f.mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/upload/") {
			_, _ = w.Write([]byte("OK - 4"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		rep := map[string]any{"ok": true}
		switch method {
		case "chat.postMessage":
			ts := "1700000100." + strings.Repeat("0", 5) + string(rune('0'+n%10))
			rep = map[string]any{"ok": true, "channel": r.Form.Get("channel"), "ts": ts,
				"message": map[string]any{"type": "message", "ts": ts, "user": tSelf, "text": r.Form.Get("text")}}
		case "files.getUploadURL":
			rep = map[string]any{"ok": true, "file": "F0TEST", "upload_url": f.srv.URL + "/upload/F0TEST"}
		case "files.info": // processed at once: the eager upload's PROCESSING wait ends on the first poll
			rep = map[string]any{"ok": true, "file": map[string]any{"id": r.Form.Get("file"), "name": "upload.png", "title": "upload.png",
				"mimetype": "image/png", "filetype": "png", "mode": "hosted", "url_private": f.srv.URL + "/files-pri/T0-" + r.Form.Get("file") + "/upload.png"}}
		case "edge/permissions/info": // a regular member of a small workspace may @channel and @everyone, and set a channel's topic
			rep = map[string]any{"ok": true, "allowed": []string{"CAN_AT_CHANNEL", "CAN_AT_EVERYONE", "SET_CHANNEL_TOPIC"}, "allowed_per_team": map[string]any{}}
		case "drafts.create", "drafts.update":
			rep = map[string]any{"ok": true, "draft": map[string]any{"id": "Dr0TEST", "client_draft_id": "x"}}
		}
		f.mu.Lock()
		if r, ok := f.reply[method].(map[string]any); ok {
			rep = r
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(rep)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSlack) called(method string) []url.Values {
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

// syntheticApp is a core.App over a seeded store and the fake API.
// seed adds to the store before the app starts.
func syntheticApp(t testing.TB, seed ...func(s *store.Store)) (*core.App, *fakeSlack) {
	t.Helper()
	f := newFakeSlack(t)
	c := slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test", UserID: tSelf, Team: tTeam, EnterpriseID: tEnt,
		TeamURL: f.srv.URL + "/", EnterpriseURL: f.srv.URL + "/"})
	c.EdgeURL = f.srv.URL + "/edge/" // never the real edgeapi.slack.com
	s := store.New("")
	s.Lock()
	s.TeamID, s.TeamName, s.TeamDomain = tTeam, "Synthetic Club", "hackclub"
	s.Unlock()
	s.PutUsers([]slack.User{
		{ID: tSelf, Name: "me", RealName: "Test Self", Profile: slack.Profile{DisplayName: "self", RealName: "Test Self"}},
		{ID: "UALICE", Name: "alice", RealName: "Alice Example", Profile: slack.Profile{DisplayName: "alice", RealName: "Alice Example"}},
	})
	s.PutConv(slack.Conversation{ID: tChGen, Name: "general", IsChannel: true, IsMember: true, IsGeneral: true, NumMembers: 12})
	for _, f := range seed {
		f(s)
	}
	app := core.New(c, s)
	if u, ok := s.User(tSelf); ok {
		app.S.Self = *u
	}
	app.ServeOffline()
	return app, f
}

// noPluginTaut is a real plugin system with nothing installed (no JS engine
// starts).
func noPluginTaut(t testing.TB, app *core.App) *taut.Taut {
	t.Helper()
	dir := t.TempDir()
	tt, err := taut.New(taut.Options{App: app, Dir: dir, CredsPath: dir + "/creds.json", CacheDir: t.TempDir(), NoAutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tt.Close() })
	return tt
}

// stubTyping counts typing natives instead of using a socket.
func stubTyping(t testing.TB) *int {
	n := new(int)
	old := typingNative
	typingNative = func(coreAPI, string, string) error { *n++; return nil }
	t.Cleanup(func() { typingNative = old })
	return n
}

func withTaut(t testing.TB, tt *taut.Taut) {
	old := currentTaut()
	SetTaut(tt)
	t.Cleanup(func() { SetTaut(old) })
}

func TestRoutingAndHooks(t *testing.T) {
	t.Run("RoutingNoPluginsNoAllocs", subRoutingNoPluginsNoAllocs)
	t.Run("SyncHooksLeavesForeignHooks", subSyncHooksLeavesForeignHooks)
	t.Run("DraftIDsSlackShaped", subDraftIDsSlackShaped)
	t.Run("AutocompleteRowsRoundTrip", subAutocompleteRowsRoundTrip)
}

// subRoutingNoPluginsNoAllocs: with no plugin, the routed call sites are
// direct calls; deciding costs atomic loads and zero allocations.
func subRoutingNoPluginsNoAllocs(t *testing.T) {
	app, _ := syntheticApp(t)
	n := stubTyping(t)
	api := coreAPI{app}
	blocks := json.RawMessage(`[{"type":"rich_text","elements":[]}]`)
	for _, tc := range []struct {
		name string
		tt   *taut.Taut
	}{{"nil taut", nil}, {"no plugins", noPluginTaut(t, app)}} {
		t.Run(tc.name, func(t *testing.T) {
			withTaut(t, tc.tt)
			*n = 0
			ctx := context.Background()
			names := []string{thPrepareAndSend, thSendMessage, thDraftCreate, thDraftUpdate, thDraftDelete,
				thPendingFile, thUploadFiles, thACChannels, thACMembers}
			patched := ""
			allocs := testing.AllocsPerRun(1000, func() {
				syncHooks()
				sendTyping(api, tChGen, "")
				_, _ = transformBlocks(ctx, "hi", blocks)
				for _, name := range names {
					if currentTaut().ThunkPatched(name) {
						patched = name
					}
				}
			})
			if patched != "" {
				t.Fatalf("%s patched with no plugins", patched)
			}
			if allocs != 0 {
				t.Errorf("allocs per call = %v, want 0", allocs)
			}
			if *n < 1000 {
				t.Errorf("typing native ran %d times, want every call", *n)
			}
			if SendChecks != nil || LinkTransforms != nil || InlineMarkup != nil {
				t.Error("hooks installed with no plugins")
			}
		})
	}
}

func BenchmarkThunkGuard(b *testing.B) {
	app, _ := syntheticApp(b)
	for _, tc := range []struct {
		name string
		tt   *taut.Taut
	}{{"nil", nil}, {"noPlugins", noPluginTaut(b, app)}} {
		b.Run(tc.name, func(b *testing.B) {
			withTaut(b, tc.tt)
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if currentTaut().ThunkPatched(thTyping) {
					b.Fatal("patched")
				}
			}
		})
	}
}

// BenchmarkSendTyping compares the routed typing call with the direct
// native: with no plugins they must cost the same.
func BenchmarkSendTyping(b *testing.B) {
	app, _ := syntheticApp(b)
	stubTyping(b)
	api := coreAPI{app}
	b.Run("direct", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = typingNative(api, tChGen, "")
		}
	})
	b.Run("routedNoPlugins", func(b *testing.B) {
		withTaut(b, noPluginTaut(b, app))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			sendTyping(api, tChGen, "")
		}
	})
}

// BenchmarkSyncHooks is the per-frame hook check.
func BenchmarkSyncHooks(b *testing.B) {
	app, _ := syntheticApp(b)
	withTaut(b, noPluginTaut(b, app))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		syncHooks()
	}
}

func subSyncHooksLeavesForeignHooks(t *testing.T) {
	withTaut(t, nil)
	mine := func(u string) string { return u + "#x" }
	LinkTransforms = mine
	t.Cleanup(func() { LinkTransforms = nil })
	syncHooks()
	if LinkTransforms == nil || LinkTransforms("a") != "a#x" {
		t.Fatal("syncHooks cleared a hook it didn't install")
	}
}

func subDraftIDsSlackShaped(t *testing.T) {
	re := regexp.MustCompile(`^([A-Z0-9]+)-(\d+\.\d+)$`) // OwlMode's DRAFT_ID_RE
	c := &Composer{ch: tChGen, ts: "1700000000.000100"}
	c.initIDs()
	if m := re.FindStringSubmatch(c.draftID()); m == nil || m[1] != tChGen || m[2] != c.ts {
		t.Errorf("thread draftId %q", c.draftID())
	}
	c = &Composer{ch: tChGen}
	c.initIDs()
	if c.draftID() != tChGen {
		t.Errorf("channel draftId %q", c.draftID())
	}
	c = &Composer{edit: &core.Message{Channel: tChGen, TS: "1700000000.000100"}}
	c.initIDs()
	if !strings.HasPrefix(c.draftID(), "edit-") {
		t.Errorf("edit draftId %q", c.draftID())
	}
}

// subAutocompleteRowsRoundTrip: a plugin's answer (filtered, reordered,
// one row added) maps back to full composer rows.
func subAutocompleteRowsRoundTrip(t *testing.T) {
	items := []acItem{
		{Kind: acUser, ID: "UALICE", Name: "alice", Secondary: "Alice Example", Avatar: "https://a/x.png", Atom: &Atom{Kind: AtomUser, ID: "UALICE", Text: "@alice"}},
		{Kind: acUser, ID: "here", Name: "here", Atom: &Atom{Kind: AtomBroadcast, ID: "here", Text: "@here"}},
		{Kind: acUser, ID: "channel", Name: "channel", Atom: &Atom{Kind: AtomBroadcast, ID: "channel", Text: "@channel"}},
	}
	rows := toRows(items)
	if rows[1].ID != "BKhere" || rows[1].Item["is_broadcast_keyword"] != true {
		t.Fatalf("broadcast row %+v", rows[1])
	}
	b, _ := json.Marshal(rows)
	var back []acRow
	_ = json.Unmarshal(b, &back)
	// NativeAtChannel-style: drop @channel, keep the rest, plus a new user.
	plugin := []acRow{back[1], back[0], {ID: "UBOB", Item: map[string]any{"id": "UBOB", "name": "bob", "real_name": "Bob Example"}}}
	known := map[string]acItem{}
	for i := range items {
		known[rowKey(&items[i])] = items[i]
	}
	out := fromRows(acUser, plugin, known)
	if len(out) != 3 || out[0].ID != "here" || out[1].Avatar != "https://a/x.png" || out[2].Atom == nil || out[2].Atom.Text != "@bob" {
		t.Fatalf("mapped %+v", out)
	}
	ch := fromRows(acChannel, []acRow{{ID: "G0PRIV", Item: map[string]any{"name": "secret", "is_private": true}}}, nil)
	if len(ch) != 1 || !ch[0].Private || ch[0].Atom.Text != "#secret" {
		t.Fatalf("channel %+v", ch)
	}
}

// Taut plugins, unmodified (built by the composer-taut workflow with Taut's
// own build:user-plugin), driven through the composer's real call sites:
// typing, the send path (prepareAndSendMessage → sendMessage → the fake
// chat.postMessage), pasting and live markup in the editor. Synthetic state
// only. Skipped unless TAUT_PLUGINS_DIR is set.

type pluginEnv struct {
	t     *testing.T
	app   *core.App
	slack *fakeSlack
	tt    *taut.Taut
	id    string

	mu    sync.Mutex
	trees map[uint64][]byte
}

// fetchStubs answer plugin fetches by URL prefix; everything else is a 404.
var fetchStubs = map[string]string{
	"https://raw.githubusercontent.com/ClearURLs/Rules/": `{"providers":{"globalRules":{"urlPattern":".*","rules":["utm_[a-z]+"],"rawRules":[],"exceptions":[]}}}`,
}

// startPlugin installs Taut plugin name; before sets fake API answers
// first.
func startPlugin(t *testing.T, name string, before ...func(fs *fakeSlack)) *pluginEnv {
	t.Helper()
	dir := os.Getenv("TAUT_PLUGINS_DIR")
	if dir == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the composer-taut workflow builds Taut's plugins and runs this")
	}
	code, err := os.ReadFile(filepath.Join(dir, name+".js"))
	if err != nil {
		t.Fatal(err)
	}
	app, fs := syntheticApp(t)
	for _, f := range before {
		f(fs)
	}
	e := &pluginEnv{t: t, app: app, slack: fs, trees: map[uint64][]byte{}}
	tdir := t.TempDir()
	tt, err := taut.New(taut.Options{
		App: app, Dir: tdir, CredsPath: tdir + "/creds.json", CacheDir: t.TempDir(), NoAutoStart: true,
		UI: taut.UIHooks{Deliver: func(root uint64, tree []byte) {
			e.mu.Lock()
			e.trees[root] = append([]byte(nil), tree...)
			e.mu.Unlock()
		}},
		Fetch: func(ctx context.Context, req *http.Request) (*http.Response, error) {
			u := req.URL.String()
			if strings.HasPrefix(u, fs.srv.URL) {
				return http.DefaultClient.Do(req.WithContext(ctx))
			}
			for p, body := range fetchStubs {
				if strings.HasPrefix(u, p) {
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
				}
			}
			return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil)), Request: req}, nil
		},
		Log: func(level, msg string) {
			if level == "error" || level == "warn" {
				t.Logf("js %s: %s", level, msg)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tt.Close() })
	e.tt = tt
	ctx := e.ctx()
	id, err := tt.Import(ctx, code, "")
	if err != nil {
		t.Fatalf("import %s: %v", name, err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatalf("enable %s: %v", id, err)
	}
	e.id = id
	withTaut(t, tt)
	t.Cleanup(func() {
		// back to the native path for later tests
		SetTaut(nil)
		syncHooks()
	})
	return e
}

func (e *pluginEnv) ctx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	e.t.Cleanup(cancel)
	return ctx
}

func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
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

// sendDoc sends d from a channel composer the way submit does and returns
// the chat.postMessage form.
func (e *pluginEnv) sendDoc(d *Doc) map[string][]string {
	e.t.Helper()
	before := len(e.slack.called("chat.postMessage"))
	o := &outgoing{doc: d, text: d.Mrkdwn(), blocks: d.RichTextBlocks()}
	j := &sendJob{api: coreAPI{e.app}, ch: tChGen, o: o, draftID: tChGen, view: ViewContextMessagePane}
	if err := j.run(e.ctx()); err != nil {
		e.t.Fatalf("send: %v", err)
	}
	posts := e.slack.called("chat.postMessage")
	if len(posts) != before+1 {
		e.t.Fatalf("%d chat.postMessage calls, want 1", len(posts)-before)
	}
	return posts[len(posts)-1]
}

func TestTautPluginsAccept(t *testing.T) {
	t.Run("TautSilentTyping", subTautSilentTyping)
	t.Run("TautInvisibleForward", subTautInvisibleForward)
	t.Run("TautClearURLs", subTautClearURLs)
	t.Run("TautRealMarkdown", subTautRealMarkdown)
	t.Run("TautAnonymizeFilenames", subTautAnonymizeFilenames)
	t.Run("TautPluginsOffNativeAgain", subTautPluginsOffNativeAgain)
}

// subTautSilentTyping: after its composer button silences the channel,
// the composer's typing reports stop (currentUserStartedTyping).
func subTautSilentTyping(t *testing.T) {
	e := startPlugin(t, "SilentTyping")
	n := stubTyping(t)
	api := coreAPI{e.app}
	if !currentTaut().ThunkPatched(thTyping) {
		t.Fatal("currentUserStartedTyping not patched")
	}
	sendTyping(api, tChGen, "")
	if *n != 1 {
		t.Fatalf("typing before silencing: %d natives, want 1", *n)
	}
	// The composer renders the plugin's button through slackc; render it
	// the same way and click it.
	props, _ := json.Marshal(map[string]any{"placement": "end", "context": map[string]any{"kind": "channel", "channelId": tChGen}})
	e.tt.Bridge().Render(9, "TautComposerButtons", props)
	var fn float64
	waitFor(t, 5*time.Second, "the SilentTyping button", func() bool {
		e.mu.Lock()
		tree := e.trees[9]
		e.mu.Unlock()
		var nodes []any
		if json.Unmarshal(tree, &nodes) != nil {
			return false
		}
		btn := findNode(nodes, "ComposerButton")
		if btn == nil {
			return false
		}
		p, _ := btn["p"].(map[string]any)
		click, _ := p["onClick"].(map[string]any)
		fn, _ = click["$fn"].(float64)
		return fn != 0
	})
	e.tt.Bridge().Call(int64(fn), []byte("[]"), nil)
	waitFor(t, 3*time.Second, "typing silenced", func() bool {
		before := *n
		sendTyping(api, tChGen, "")
		return *n == before
	})
	// Other channels still report typing.
	before := *n
	sendTyping(api, "C0OTHER", "")
	if *n != before+1 {
		t.Error("typing in another channel was silenced too")
	}
}

func findNode(nodes []any, name string) map[string]any {
	for _, x := range nodes {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		if m["t"] == "@" && m["n"] == name {
			return m
		}
		if kids, ok := m["c"].([]any); ok {
			if f := findNode(kids, name); f != nil {
				return f
			}
		}
	}
	return nil
}

// subTautInvisibleForward: a send whose blocks start with a Slack message
// link goes out with the link hidden (onMessageSendBlocks).
func subTautInvisibleForward(t *testing.T) {
	e := startPlugin(t, "InvisibleForward")
	in := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"link","url":"https://hackclub.slack.com/archives/C1/p1700000000000100"},{"type":"text","text":" look at this"}]}]}]`)
	d, err := DocFromBlocksJSON(in, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "send transforms registered", func() bool { return currentTaut().HasSendTransforms() })
	form := e.sendDoc(d)
	blocks := form["blocks"]
	if len(blocks) != 1 {
		t.Fatalf("no blocks posted: %v", form)
	}
	if !strings.Contains(blocks[0], "⁠") && !strings.Contains(blocks[0], `⁠`) {
		t.Errorf("link not hidden in the sent blocks: %s", blocks[0])
	}
	if !strings.Contains(blocks[0], `"look at this"`) {
		t.Errorf("text not trimmed in the sent blocks: %s", blocks[0])
	}
}

// subTautClearURLs: a tracking URL pasted into the composer is cleaned
// (addLinkTransform), and the message carries the clean URL.
func subTautClearURLs(t *testing.T) {
	e := startPlugin(t, "ClearURLs")
	const dirty, clean = "https://example.com/page?utm_source=news&id=7", "https://example.com/page?id=7"
	var ed *Editor
	waitFor(t, 5*time.Second, "rules loaded", func() bool {
		syncHooks() // what every composer frame does
		if LinkTransforms == nil {
			return false
		}
		ed = NewEditor()
		ed.paste(dirty)
		return ed.Doc().Text() != dirty
	})
	if got := ed.Doc().Text(); got != clean {
		t.Fatalf("pasted %q, want %q", got, clean)
	}
	form := e.sendDoc(ed.Doc())
	if b := strings.Join(form["blocks"], ""); !strings.Contains(b, clean) || strings.Contains(b, "utm_source") {
		t.Errorf("sent blocks %s", b)
	}
	// The link dialog's save goes through the same transform.
	linkSource = "link-dialog"
	got := transformLink(dirty)
	linkSource = "paste"
	if got != clean {
		t.Errorf("link dialog URL %q", got)
	}
}

// subTautRealMarkdown: typing **hi** applies bold live (patchInlineMarkup
// replaces Slack's *bold*), and the send carries bold "hi".
func subTautRealMarkdown(t *testing.T) {
	e := startPlugin(t, "RealMarkdown")
	waitFor(t, 3*time.Second, "inline markup registered", func() bool {
		syncHooks()
		return InlineMarkup != nil
	})
	ed := NewEditor()
	edType(ed, "say **hi** now")
	d := ed.Doc()
	if got := d.Text(); got != "say hi now" {
		t.Fatalf("text %q, want the markers removed", got)
	}
	if !d.HasStyle(4, 6, Bold) || d.HasStyle(0, 3, Bold) {
		t.Fatalf("styles: bold on hi only (%v)", edStyles(d))
	}
	// Slack's *bold* shortcut now means italic, as in Markdown.
	ed2 := NewEditor()
	edType(ed2, "a *b* c")
	if d2 := ed2.Doc(); d2.Text() != "a b c" || d2.HasStyle(2, 3, Bold) || !d2.HasStyle(2, 3, Italic) {
		t.Errorf("*b* with RealMarkdown: %q %v, want italic b", d2.Text(), edStyles(d2))
	}
	form := e.sendDoc(d)
	b := strings.Join(form["blocks"], "")
	if !strings.Contains(b, `"text":"hi","style":{"bold":true}`) {
		t.Errorf("sent blocks %s", b)
	}
}

// subTautPluginsOffNativeAgain: disabling a plugin returns every call
// site to the native path (no hooks, no patched thunks).
func subTautPluginsOffNativeAgain(t *testing.T) {
	e := startPlugin(t, "SilentTyping")
	if err := e.tt.SetEnabled(e.ctx(), e.id, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "unpatched", func() bool { return !currentTaut().ThunkPatched(thTyping) })
	syncHooks()
	if SendChecks != nil || LinkTransforms != nil || InlineMarkup != nil {
		t.Error("hooks left installed")
	}
}

// subTautAnonymizeFilenames: a file attached to the composer (upload at
// attach: addAndUploadPendingFile) and one shared on send (uploadFiles)
// reach Slack under a random name with the extension kept.
func subTautAnonymizeFilenames(t *testing.T) {
	e := startPlugin(t, "AnonymizeFilenames")
	api := coreAPI{e.app}
	ctx := e.ctx()
	waitFor(t, 3*time.Second, "upload thunks patched", func() bool {
		return currentTaut().ThunkPatched(thPendingFile) && currentTaut().ThunkPatched(thUploadFiles)
	})
	check := func(what string, n int) {
		t.Helper()
		calls := e.slack.called("files.getUploadURL")
		if len(calls) != n {
			t.Fatalf("%s: %d upload slots, want %d", what, len(calls), n)
		}
		name := calls[n-1].Get("filename")
		if name == "" || strings.Contains(name, "vacation") || !strings.HasSuffix(name, ".png") {
			t.Errorf("%s: uploaded as %q, want a random name ending .png", what, name)
		}
	}
	up, err := prepareFile(ctx, api, core.UploadFile{Name: "vacation-at-home.png", Data: []byte("\x89PNG synthetic")}, nil)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if up.ID != "F0TEST" {
		t.Errorf("prepared %+v", up)
	}
	check("attach", 1)
	err = sendFiles(ctx, api, tChGen, "", "", nil, false, nil, nil, []core.UploadFile{{Name: "vacation-at-home.png", Data: []byte("\x89PNG synthetic")}})
	if err != nil {
		t.Fatalf("share: %v", err)
	}
	check("send", 2)
}

// startTautUI is startSlick for a Taut plugin (TAUT_PLUGINS_DIR, the
// composer-taut workflow): the runtime wired to slackc like the ui root
// (styles, patches, trees), the plugin imported unmodified with opts set
// before it starts.
func startTautUI(t *testing.T, name string, opts map[string]any) *slickEnv {
	t.Helper()
	dir := os.Getenv("TAUT_PLUGINS_DIR")
	if dir == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the composer-taut workflow builds Taut's plugins and runs this")
	}
	code, err := os.ReadFile(filepath.Join(dir, name+".js"))
	if err != nil {
		t.Fatal(err)
	}
	return startTautCode(t, code, opts, nil)
}

// startTautCode is startTautUI for a plugin's code itself; jsLog, when
// set, also gets the runtime's error and warning lines.
func startTautCode(t *testing.T, code []byte, opts map[string]any, jsLog func(level, msg string)) *slickEnv {
	t.Helper()
	app, fs := syntheticApp(t)
	e := &slickEnv{t: t, app: app, slack: fs, trees: map[uint64][]byte{}, h: &slickHost{app: app, th: theme.New(false)}}
	tdir := t.TempDir()
	tt, err := taut.New(taut.Options{
		App: app, Dir: filepath.Join(tdir, "taut"), CredsPath: filepath.Join(tdir, "creds.json"), CacheDir: t.TempDir(), NoAutoStart: true,
		UI: taut.UIHooks{
			Attached: func(b *taut.Bridge) { slackc.SetBridge(b) },
			Deliver: func(root uint64, tree []byte) {
				e.mu.Lock()
				e.trees[root] = append([]byte(nil), tree...)
				e.mu.Unlock()
				_ = slackc.Deliver(root, tree)
			},
			SetPatched:  slackc.SetPatched,
			CallGo:      slackc.CallGo,
			SetStyle:    slackc.SetStyle,
			RemoveStyle: slackc.RemoveStyle,
		},
		Fetch: func(ctx context.Context, req *http.Request) (*http.Response, error) {
			if strings.HasPrefix(req.URL.String(), fs.srv.URL) {
				return http.DefaultClient.Do(req.WithContext(ctx))
			}
			return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil)), Request: req}, nil
		},
		Log: func(level, msg string) {
			if level == "error" || level == "warn" {
				t.Logf("js %s: %s", level, msg)
				if jsLog != nil {
					jsLog(level, msg)
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tt.Close() })
	e.tt = tt
	SetTaut(tt)
	slackc.Init(slackc.Env{Theme: e.h.th, Core: app, Invalidate: func() {}})
	slackc.SetBridge(tt.Bridge())
	t.Cleanup(func() {
		slackc.Init(slackc.Env{})
		SetTaut(nil)
		syncHooks()
		slackc.SetBridge(nil)
		slackc.Reset()
		slackc.SetPatched(nil)
	})
	ctx := e.ctx()
	id, err := tt.Import(ctx, code, "")
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	for k, v := range opts {
		if err := tt.SetOption(ctx, id, k, v); err != nil {
			t.Fatalf("set %s.%s: %v", id, k, err)
		}
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatalf("enable %s: %v", id, err)
	}
	return e
}

// Taut's SlimMessageBox one-line layout (on by default): its CSS makes
// Slack's .c-basic_container__body a wrapping row (flex order 3 for the
// editor, 6 for the footer, as Clack draws them), so the footer sits
// beside the editor while the editor keeps its 450px; a narrow composer
// stacks; and attached files keep Slack's stacked layout (its
// :not(:has(… .c-pending_files …)), which the box's declared pending
// files row answers).
func TestTautSlimMessageBoxOneLine(t *testing.T) {
	e := startTautUI(t, "SlimMessageBox", nil)
	e.until(10*time.Second, "SlimMessageBox's TextyButtons patch", nil, func() bool { return slackc.Patched("TextyButtons") })
	c, frame := e.composer(tChGen)
	e.why = func() string {
		f := &c.ui.f
		return fmt.Sprintf("oneLine %v box %v send %v footNat %d row %d text %d att %d", f.oneLine, f.box, c.ui.rect[crSend], c.ui.footNat, f.rowH, f.textH, f.attH)
	}
	e.until(8*time.Second, "the footer beside the editor, in its row", frame, func() bool {
		f, send := &c.ui.f, c.ui.rect[crSend]
		return f.oneLine && !send.Empty() && f.rowH < f.textH+30 && send.Min.Y >= f.box.Max.Y-f.rowH-1
	})
	oneLineH := c.ui.f.box.Dy()

	ops := new(op.Ops)
	narrow := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(500, 600)}, Now: time.Now()}
		slackc.Frame(gtx)
		c.Layout(gtx)
	}
	e.until(5*time.Second, "the footer on its own row in a narrow composer", narrow, func() bool {
		return !c.ui.f.oneLine && c.ui.f.box.Dy() >= oneLineH+c.ui.f.textH
	})

	// a pending file: Slack's stacked layout again, at full width
	c.att.Add("synthetic.txt", []byte("synthetic file"))
	e.until(5*time.Second, "the footer on its own row with a file attached", frame, func() bool {
		return c.att.Len() == 1 && !c.ui.f.oneLine && c.ui.f.attH > 0
	})
	c.att.Clear()
	e.until(5*time.Second, "one line again once the file is gone", frame, func() bool { return c.ui.f.oneLine })
}

// A send-block transform that emits non-rich_text Block Kit blocks (such as
// RichBlocks turning fenced blocks into section/context blocks) must keep the
// message's fallback text rather than wiping it to empty.
func TestTransformBlocksKeepsFallbackTextForNonRichText(t *testing.T) {
	app, _ := syntheticApp(t)
	tt := pluginTaut(t, app, `
		start() {
			this.off = this.api.onMessageSendBlocks(() => [{ type: 'section', text: { type: 'mrkdwn', text: '*synthetic*' } }])
		}
		stop() { this.off?.() }
	`)
	waitFor(t, 5*time.Second, "send transforms registered", func() bool { return tt.HasSendTransforms() })
	in := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"synthetic fallback"}]}]}]`)
	text, out := transformBlocks(context.Background(), "synthetic fallback", in)
	if text != "synthetic fallback" {
		t.Errorf("fallback text = %q, want %q", text, "synthetic fallback")
	}
	if !strings.Contains(string(out), `"type":"section"`) {
		t.Errorf("transformed blocks = %s", out)
	}
}
