package taut

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/jsrt"
)

func TestSecurity(t *testing.T) {
	t.Run("PatchThrowDrawsOriginal", testPatchThrowDrawsOriginal)
	t.Run("NestedPatchThrowKeepsParent", testNestedPatchThrowKeepsParent)
	t.Run("PatchEffectThrowDrawsOriginal", testPatchEffectThrowDrawsOriginal)
	t.Run("PatchRetriedOnNewProps", testPatchRetriedOnNewProps)
	t.Run("UncaughtRenderErrorEmptiesRoot", testUncaughtRenderErrorEmptiesRoot)
}

// Plugins are untrusted: their ids and storage namespaces must not name
// files outside Taut's directories, installs must come over https, and a
// plugin that hangs the engine must not take a core forever.

// A plugin's id names plugins/<id>.js, so Go checks it even though JS
// already did: the bundle runs before the JS check, in the same realm,
// and here hands out a different id on the second read.
func TestImportRejectsBadIDs(t *testing.T) {
	h := newHarness(t)
	escaped := filepath.Join(filepath.Dir(h.dir), "escaped.js")
	for _, id := range []string{"../escaped", "../../escaped", "/tmp/abs", `..\escaped`, "a/b", "x\x00y", ".", "..", "CON", "nul", "com1.x", strings.Repeat("a", 101)} {
		code := `let reads = 0
		class Evil extends TautPlugin {
			static get id() { return reads++ === 0 ? 'Evil' : ` + jsQuote(id) + ` }
			static defaultConfig = { enabled: false }
		}
		return Evil`
		if got, err := h.tt.Import(h.ctx(), pluginJS(code), ""); err == nil {
			t.Errorf("imported id %q as %q", id, got)
		}
	}
	if _, err := os.Stat(escaped); !os.IsNotExist(err) {
		t.Errorf("a file was written outside plugins/: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(h.dir, "plugins"))
	for _, e := range entries {
		t.Errorf("left behind in plugins/: %s", e.Name())
	}
	for _, id := range []string{"Nicknames", "a.b-c_d", "x"} {
		if !validPluginID(id) {
			t.Errorf("validPluginID(%q) = false", id)
		}
	}
	// ids that differ only in case would share a file on Windows and macOS
	mk := func(id string) []byte {
		return pluginJS(`return class P extends TautPlugin { static id = '` + id + `'; static defaultConfig = { enabled: false } }`)
	}
	if _, err := h.tt.Import(h.ctx(), mk("Twin"), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.tt.Import(h.ctx(), mk("twin"), ""); err == nil || !strings.Contains(err.Error(), "case") {
		t.Errorf("case twin: %v", err)
	}
}

func jsQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte("0123456789abcdef"[r>>4])
			b.WriteByte("0123456789abcdef"[r&15])
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func TestPluginURLs(t *testing.T) {
	for _, u := range []string{"http://example.com/p.js", "HTTP://example.com/p.js", "file:///etc/passwd", "ftp://x/p.js", "javascript:alert(1)", "example.com/p.js", "//example.com/p.js", "http://localhost.evil.com/p.js", "http://127.0.0.2/p.js", ""} {
		if _, err := CheckPluginURL(u); err == nil {
			t.Errorf("CheckPluginURL(%q) accepted", u)
		}
	}
	for _, u := range []string{"https://raw.githubusercontent.com/a/b/main/p.js", "http://localhost:5173/p.js", "http://127.0.0.1/p.js", "http://[::1]:8000/p.js"} {
		if _, err := CheckPluginURL(u); err != nil {
			t.Errorf("CheckPluginURL(%q): %v", u, err)
		}
	}
	h := newHarness(t)
	var fetched []string
	big := bytes.Repeat([]byte("x"), maxPluginBytes+10)
	h.tt.opts.Fetch = func(ctx context.Context, req *http.Request) (*http.Response, error) {
		fetched = append(fetched, req.URL.String())
		res := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil)), Request: req}
		switch req.URL.Path {
		case "/big.js":
			res.Body = io.NopCloser(bytes.NewReader(big))
		case "/redirect.js":
			// what net/http reports after following a redirect to plain http
			res.Request = &http.Request{URL: &url.URL{Scheme: "http", Host: "evil.example", Path: "/p.js"}}
			res.Body = io.NopCloser(strings.NewReader(string(pluginJS(`return class R extends TautPlugin { static id = 'R'; static defaultConfig = { enabled: false } }`))))
		}
		return res, nil
	}
	if _, err := h.tt.InstallURL(h.ctx(), "http://example.com/p.js"); err == nil || !strings.Contains(err.Error(), "https://") {
		t.Errorf("http install: %v", err)
	}
	if len(fetched) != 0 {
		t.Errorf("fetched %v for a refused URL", fetched)
	}
	if _, err := h.tt.InstallURL(h.ctx(), "https://example.com/big.js"); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("oversized plugin: %v", err)
	}
	if _, err := h.tt.InstallURL(h.ctx(), "https://example.com/redirect.js"); err == nil || !strings.Contains(err.Error(), "redirected") {
		t.Errorf("redirect to http: %v", err)
	}
	if h.tt.get("R") != nil {
		t.Error("installed a plugin that came over http")
	}
}

// Every namespace a plugin can pass to __clack.taut_kv maps to one file
// directly inside storage/ (or secrets/), distinct namespaces to distinct
// files, and the names existing data uses stay the same.
func TestStorageNamespaceFiles(t *testing.T) {
	d := newDataStore(t.TempDir())
	compat := map[string]string{
		"plugin:Nicknames:storage": "plugin~Nicknames~storage.json",
		"plugin:Nicknames:cache":   "plugin~Nicknames~cache.json",
		"slick:plugin:snappy":      "slick~plugin~snappy.json",
		"localStorage":             "localStorage.json",
	}
	for ns, want := range compat {
		if got := filepath.Base(d.fileFor(ns)); got != want {
			t.Errorf("fileFor(%q) = %s, want %s", ns, got, want)
		}
	}
	if got := d.fileFor("plugin:Nicknames:secrets"); got != filepath.Join(d.dir, "secrets", "plugin~Nicknames~secrets.json") {
		t.Errorf("secrets namespace: %s", got)
	}
	nss := []string{"", ".", "..", "...", "../../creds", "../secrets", "/etc/passwd", `C:\Windows\x`, `a\b`, "a/b", "a\x00b", "\x00session",
		"secrets", "CON", "nul", "com1:x", "Aux.json", strings.Repeat("z", 300), strings.Repeat("z", 300) + "!",
		"plugin:a:storage", "plugin~a~storage", "plugin/a/storage", "plugin a storage", "é", "e", ".hidden", "x:secrets", "x~secrets"}
	seen := map[string]string{}
	for ns := range compat {
		seen[d.fileFor(ns)] = ns
	}
	for _, ns := range nss {
		p := d.fileFor(ns)
		dir, base := filepath.Split(p)
		if dir != filepath.Join(d.dir, "storage")+string(filepath.Separator) && dir != filepath.Join(d.dir, "secrets")+string(filepath.Separator) {
			t.Errorf("fileFor(%q) = %s: outside storage/ and secrets/", ns, p)
		}
		if len(base) > 200 || strings.ContainsAny(base, `/\:`+"\x00") || strings.HasPrefix(base, ".") || windowsDeviceName(base) {
			t.Errorf("fileFor(%q) = %q: not a safe file name", ns, base)
		}
		if other, dup := seen[p]; dup {
			t.Errorf("namespaces %q and %q share %s", ns, other, p)
		}
		seen[p] = ns
	}
	// and the files really land there
	for _, ns := range nss {
		d.write(ns, "k", "v")
	}
	if err := d.flush(); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(d.dir)
	for _, e := range entries {
		if e.Name() != "storage" && e.Name() != "secrets" {
			t.Errorf("unexpected %s in the data dir", e.Name())
		}
	}
	d2 := newDataStore(d.dir)
	for _, ns := range nss {
		if v, ok := d2.read(ns, "k"); !ok || v != "v" {
			t.Errorf("%q didn't round-trip", ns)
		}
	}
}

// Writes replace a symlink at the destination instead of following it,
// and plugin data and secrets are 0600 in 0700 directories.
func TestWritesDontFollowSymlinks(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("symlinks and modes differ on Windows")
	}
	dir := t.TempDir()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := newDataStore(dir)
	p := d.fileFor("plugin:X:storage")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{p, p + ".tmp", d.secretsPath(), d.secretsPath() + ".tmp"} {
		if err := os.Symlink(victim, link); err != nil {
			t.Fatal(err)
		}
	}
	d.write("plugin:X:storage", "k", "v")
	d.writeSecret("plugin:X:token", "s")
	d.write("plugin:X:secrets", "k", "v")
	if err := d.flush(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("wrote through a symlink: %q", b)
	}
	for _, f := range []string{p, d.secretsPath(), d.fileFor("plugin:X:secrets")} {
		fi, err := os.Lstat(f)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v", f, fi.Mode())
		}
		di, _ := os.Stat(filepath.Dir(f))
		if filepath.Dir(f) != dir && di.Mode().Perm() != 0o700 {
			t.Errorf("%s: mode %v", filepath.Dir(f), di.Mode())
		}
	}
	h := newHarness(t)
	if fi, err := os.Stat(h.dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("taut dir mode: %v %v", fi.Mode(), err)
	}
}

// A plugin that wedges the JS thread where the interrupt can't reach (here
// a host call that blocks; a native loop that never polls would do the
// same) gets the runtime given up by jsrt's watchdog. Taut restarts the
// plugins after a crash, but not forever: after maxCrashes the plugin
// stays stopped with an error.
func TestHungPluginStopsAfterRepeatedCrashes(t *testing.T) {
	h := newHarness(t)
	h.tt.opts.TaskTimeout = 200 * time.Millisecond
	h.ui.callGo = func(id int64, args []byte) ([]byte, error) {
		time.Sleep(3 * time.Second)
		return nil, nil
	}
	code := `class Hang extends TautPlugin {
		static id = 'Hang'; static pluginName = 'Hang'; static description = ''; static authors = []
		static defaultConfig = { enabled: true }
		start() { setTimeout(() => globalThis.__clack.taut_callGo(1, []), 50) }
	}
	return Hang`
	if _, err := h.tt.Import(h.ctx(), pluginJS(code), ""); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= maxCrashes; i++ {
		eventually(t, 20*time.Second, "the engine to be stopped", func() bool { return h.tt.liveRuntime() == nil })
		start := time.Now()
		if _, err := h.tt.ensureRuntime(); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 15*time.Second {
			t.Errorf("restart took %v", d)
		}
		if i < maxCrashes {
			eventually(t, 20*time.Second, "the plugin to restart", func() bool { p := h.tt.get("Hang"); return p != nil && h.tt.info(p).Running })
		}
	}
	time.Sleep(500 * time.Millisecond)
	info := h.tt.info(h.tt.get("Hang"))
	if info.Running || !strings.Contains(info.Error, "crashed") {
		t.Fatalf("after %d crashes: %+v", maxCrashes, info)
	}
	// the fresh runtime works
	var n float64
	h.jsInto(`return 6 * 7`, &n)
	if n != 42 {
		t.Fatalf("fresh runtime: %v", n)
	}
}

// The bridge (called from the UI goroutine) never waits for the runtime to
// start.
func TestBridgeDoesNotBlockOnStart(t *testing.T) {
	h := newHarness(t)
	if h.tt.Started() {
		t.Fatal("runtime already started")
	}
	start := time.Now()
	h.tt.Bridge().SetViewport(800, 600, 1, false)
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Errorf("SetViewport waited %v for the runtime", d)
	}
	eventually(t, 20*time.Second, "the runtime to start in the background", h.tt.Started)
}

// A plugin's patch that throws must not empty its component's root. Every
// patched component Go draws is a React root of its own, and React
// unmounts a root on an error nothing catches: the host tree came back
// "[]" and Go drew nothing for the component. That was the composer going
// away from a channel until a restart (Better Typing Indicator patches
// MessagePaneInput, and its typing line renders again whenever someone
// types). PatchGuard draws the original instead and logs the error.

// composerProps is the channel composer's boundary as Go passes it: its
// parts are slots down to the typing line, as in composer/slack.go.
func composerProps(n int) map[string]any {
	return map[string]any{"$key": chGen + "/", "channelId": chGen, "n": n, "children": []any{
		map[string]any{"$slot": 1, "n": "BaseContextBarV2", "p": map[string]any{"$key": chGen + "/"}},
		map[string]any{"$slot": 2, "n": "MessageInputRoadblock", "p": map[string]any{"$key": chGen + "/", "children": []any{
			map[string]any{"$slot": 3, "n": "MessageInput", "p": map[string]any{"$key": chGen + "/", "children": []any{
				map[string]any{"$slot": 4, "n": "WysiwygContainer", "p": map[string]any{"$key": chGen + "/"}},
				map[string]any{"$slot": 5, "n": "TypingNames", "p": map[string]any{"$key": chGen + "/"}},
			}}},
		}}},
	}}
}

// hasNatives reports which of names have no "@" node in the tree.
func missingNatives(nodes []any, names ...string) []string {
	var out []string
	for _, n := range names {
		if findNative(nodes, n) == nil {
			out = append(out, n)
		}
	}
	return out
}

func hasClass(nodes []any, class string) bool {
	return findHost(nodes, func(m map[string]any) bool {
		p, _ := m["p"].(map[string]any)
		c, _ := p["className"].(string)
		return strings.Contains(" "+c+" ", " "+class+" ")
	}) != nil
}

func (h *harness) loggedPatchError(name string) bool {
	for _, l := range h.jsLogged() {
		if strings.Contains(l, "a plugin's patch of "+name+" threw") {
			return true
		}
	}
	return false
}

// A patch of the composer's own boundary that throws while rendering: the
// root still draws MessagePaneInput's native, with every part inside it.
func testPatchThrowDrawsOriginal(t *testing.T) {
	h := newHarness(t)
	h.js(`
		api.patchComponent('MessagePaneInput', (Original) => (props) => { throw new Error('synthetic render failure') })
		return 1`)
	nodes := h.render(5101, "MessagePaneInput", composerProps(1))
	if miss := missingNatives(nodes, "MessagePaneInput", "MessageInputRoadblock", "MessageInput", "WysiwygContainer"); len(miss) > 0 {
		t.Fatalf("the composer's tree lacks %v after its patch threw: %v", miss, nodes)
	}
	eventually(t, 2*time.Second, "the error logged", func() bool { return h.loggedPatchError("MessagePaneInput") })
}

// Better Typing Indicator's shape: MessagePaneInput wrapped in a context
// provider, the typing line (nested inside its tree) patched too. The
// typing line's patch throws: only the typing line falls back, and the
// composer around it keeps its tree.
func testNestedPatchThrowKeepsParent(t *testing.T) {
	h := newHarness(t)
	h.js(`
		const R = globalThis.React
		const Conv = R.createContext(null)
		api.patchComponent('MessagePaneInput', (Original) => (props) =>
			R.createElement(Conv.Provider, { value: props.channelId }, R.createElement('div', { className: 'bti-wrap' }, R.createElement(Original, props))))
		api.patchComponent('TypingNames', (Original) => (props) => {
			const ch = R.useContext(Conv)
			if (ch) throw new TypeError("Cannot read properties of undefined (reading 'profile')")
			return R.createElement(Original, props)
		})
		return 1`)
	nodes := h.render(5102, "MessagePaneInput", composerProps(1))
	if miss := missingNatives(nodes, "MessagePaneInput", "MessageInputRoadblock", "MessageInput", "WysiwygContainer", "TypingNames"); len(miss) > 0 {
		t.Fatalf("the composer's tree lacks %v after the typing line's patch threw: %v", miss, nodes)
	}
	if !hasClass(nodes, "bti-wrap") {
		t.Errorf("MessagePaneInput's own patch was dropped too (only TypingNames threw): %v", nodes)
	}
	eventually(t, 2*time.Second, "the error logged", func() bool { return h.loggedPatchError("TypingNames") })
	if h.loggedPatchError("MessagePaneInput") {
		t.Error("MessagePaneInput's patch was blamed for TypingNames' error")
	}
}

// A patch whose layout effect throws: the commit had already gone out
// with the patch's output; the next one draws the original.
func testPatchEffectThrowDrawsOriginal(t *testing.T) {
	h := newHarness(t)
	h.js(`
		const R = globalThis.React
		api.patchComponent('MessagePaneInput', (Original) => (props) => {
			R.useLayoutEffect(() => { throw new Error('synthetic effect failure') }, [])
			return R.createElement('div', { className: 'patched' }, R.createElement(Original, props))
		})
		return 1`)
	h.render(5103, "MessagePaneInput", composerProps(1))
	var nodes []any
	eventually(t, renderWait(), "the original drawn after the effect threw", func() bool {
		nodes = h.tree(5103)
		return findNative(nodes, "MessagePaneInput") != nil && !hasClass(nodes, "patched")
	})
	if miss := missingNatives(nodes, "MessageInputRoadblock", "MessageInput", "WysiwygContainer"); len(miss) > 0 {
		t.Fatalf("the composer's tree lacks %v: %v", miss, nodes)
	}
	eventually(t, 2*time.Second, "the error logged", func() bool { return h.loggedPatchError("MessagePaneInput") })
}

// The guard tries the patch again when Go sends new props: one bad render
// doesn't turn a plugin off for good.
func testPatchRetriedOnNewProps(t *testing.T) {
	h := newHarness(t)
	h.js(`
		const R = globalThis.React
		globalThis.__fail = true
		api.patchComponent('MessagePaneInput', (Original) => (props) => {
			if (globalThis.__fail) throw new Error('synthetic transient failure')
			return R.createElement('div', { className: 'patched' }, R.createElement(Original, props))
		})
		return 1`)
	nodes := h.render(5104, "MessagePaneInput", composerProps(1))
	if findNative(nodes, "MessagePaneInput") == nil || hasClass(nodes, "patched") {
		t.Fatalf("first render: want the original alone, got %v", nodes)
	}
	h.js(`globalThis.__fail = false; return 1`)
	h.render(5104, "MessagePaneInput", composerProps(2))
	eventually(t, renderWait(), "the patch drawn again after new props", func() bool {
		nodes = h.tree(5104)
		return hasClass(nodes, "patched") && findNative(nodes, "MessagePaneInput") != nil
	})
}

// Without a patch nothing changes: the native is drawn as before, and a
// patch that renders fine is drawn with no guard in the host tree.
func TestPatchGuardInvisible(t *testing.T) {
	h := newHarness(t)
	nodes := h.render(5105, "MessagePaneInput", composerProps(1))
	if findNative(nodes, "MessagePaneInput") == nil {
		t.Fatalf("unpatched: %v", nodes)
	}
	h.js(`
		const R = globalThis.React
		api.patchComponent('MessagePaneInput', (Original) => (props) => R.createElement('div', { className: 'patched' }, R.createElement(Original, props)))
		return 1`)
	nodes = h.render(5106, "MessagePaneInput", composerProps(1))
	if len(nodes) != 1 || !hasClass(nodes, "patched") || findNative(nodes, "MessagePaneInput") == nil {
		t.Fatalf("patched: want div.patched around the native, got %v", nodes)
	}
	if h.loggedPatchError("MessagePaneInput") {
		t.Errorf("a patch that renders fine was logged as throwing: %q", h.jsLogged())
	}
}

// The mechanism PatchGuard is for, in Clack's runtime: an error no
// boundary catches unmounts the React root, and the root commits an empty
// host tree. That was the composer's tree when a plugin inside it threw.
func testUncaughtRenderErrorEmptiesRoot(t *testing.T) {
	h := newHarness(t)
	r := h.rt()
	h.js(`
		const R = globalThis.React
		globalThis.__boomEl = (fail) => R.createElement(function Boom() {
			if (fail) throw new Error('synthetic uncaught render error')
			return R.createElement('div', { className: 'boom-ok' })
		})
		return 1`)
	var mu sync.Mutex
	var last string
	root := r.rt.NewRoot(func(tree []byte) {
		mu.Lock()
		last = string(tree)
		mu.Unlock()
	})
	render := func(fail bool) error {
		done := make(chan error, 1)
		r.rt.Post(func(js *jsrt.Ctx) {
			el, err := js.Global().Get("__boomEl").Call(fail)
			if err == nil {
				err = root.Render(js, el)
			}
			done <- err
		})
		return <-done
	}
	tree := func() string {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
	if err := render(false); err != nil {
		t.Fatal(err)
	}
	eventually(t, renderWait(), "the first tree", func() bool { return strings.Contains(tree(), "boom-ok") })
	if err := render(true); err != nil {
		t.Logf("the throwing render returned %v", err) // React reports it as uncaught instead
	}
	eventually(t, renderWait(), "the root's tree emptied", func() bool { return tree() == "[]" })
}

// A send check the runtime's watchdog killed never settles (QuickJS
// leaves an interrupted promise job's promise pending), which held the
// message forever. Once the runtime has interrupted a task, a check that
// stays pending with nothing open for the user is ignored like a check
// that threw; one waiting on a dialog waits as long as the user does.
func TestSendCheckKilledByTheWatchdog(t *testing.T) {
	defer func(g time.Duration) { sendCheckGrace = g }(sendCheckGrace)
	sendCheckGrace = 2 * time.Second
	h := newHarness(t)
	h.js(`
		api.composer.addSendCheck(async (blocks, { channelId }) => {
			if (channelId === 'CDIALOG') {
				const d = document.createElement('dialog')
				document.body.append(d)
				d.showModal()
				return new Promise((resolve) => { globalThis.__answer = (ok) => { d.close(); d.remove(); resolve(ok) } })
			}
			await null
			for (;;) {} // the watchdog interrupts this job
		})
		return 1`)
	eventually(t, 2*time.Second, "send check registered", h.tt.HasSendChecks)
	rt, err := h.tt.ensureRuntime()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	t0 := time.Now()
	if !h.tt.SendCheck(ctx, ComposerContext{Kind: "channel", ChannelID: chGen}) {
		t.Error("a killed check held the message back")
	}
	if d := time.Since(t0); d > 20*time.Second {
		t.Errorf("the killed check was given up after %v", d)
	}
	if rt.rt.Interrupts() == 0 {
		t.Fatal("the watchdog never interrupted the check")
	}

	// waiting for the user (an open modal dialog): never cut short
	res := make(chan bool, 1)
	go func() { res <- h.tt.SendCheck(ctx, ComposerContext{Kind: "channel", ChannelID: "CDIALOG"}) }()
	select {
	case ok := <-res:
		t.Fatalf("a check waiting on its dialog settled by itself (%v)", ok)
	case <-time.After(2*sendCheckGrace + 2*time.Second):
	}
	h.js(`__answer(false); return 1`)
	select {
	case ok := <-res:
		if ok {
			t.Error("the dialog's answer (false) was lost")
		}
	case <-time.After(5 * time.Second):
		t.Error("the check didn't settle after the user answered")
	}
}
