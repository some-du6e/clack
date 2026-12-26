// Package taut runs Taut plugins (https://github.com/jeremy46231/taut)
// natively in Clack: unmodified plugin bundles built with Taut's
// `build:user-plugin`, on the jsrt JS runtime, against Clack's own
// implementation of the TautAPI over internal/core.
//
// Taut is GPLv3; no Taut code is in this package. The contract (what
// plugins import and call) is implemented independently from its
// documentation and behaviour. See docs/PLUGINS.md.
//
// Layout of the pieces:
//   - js/*.js: the TautAPI itself (the `$taut` exports, redux mirror and
//     patches, thunks, patchComponent registry, elements, storage, …).
//   - runtime.go, host.go: jsrt wiring and the host functions JS calls.
//   - manager.go, config.go, data.go: plugin files, plugins.json,
//     secrets, plugin storage, lifecycle (enable/disable, restart on config
//     change, 5 s start/stop timeout, errors), Hack Club gating.
//   - mirror.go: the Slack-shaped Redux slices, built from core snapshots
//     and kept current from core events.
//   - thunks.go: Dispatch, the native path UI owners route Slack's named
//     thunks through (zero overhead when unpatched).
//   - ui.go: the slackc bridge (patched components, overlays, CSS) and the
//     composer / message hooks UI owners call.
//   - settings.go: the Preferences > Taut model.
//
// Without an enabled plugin nothing here starts a JS engine or does
// per-frame work: Taut.New only reads plugins.json and the plugin metadata
// cache.
package taut

import (
	"context"
	"errors"
	"fmt"
	"github.com/some-du6e/clack/internal/applog"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/pluginconf"
	"github.com/some-du6e/clack/internal/slack"

	"github.com/some-du6e/clack/internal/slack/tlsfp"
)

// honestFetch makes plugin and account requests to Slack say they are
// Clack, like every other request Clack makes there: no browser User-Agent,
// client hints, Origin or Referer, whatever a plugin set. Plugins are
// trusted code (docs/SECURITY.md P-13) and may load Slack's pages with a
// cookie they set, except the ones that end the session: a request with a
// Cookie or Authorization header to a Slack host is refused before it is
// sent when its path is the sign-out redirect page (slack.BannedPage) or a
// Web API method that signs you out (slack.SignOutURL), however the path
// is encoded. Redirect hops are fetchRedirect's.
func honestFetch(fetch func(context.Context, *http.Request) (*http.Response, error)) func(context.Context, *http.Request) (*http.Response, error) {
	return func(ctx context.Context, req *http.Request) (*http.Response, error) {
		if endsSession(req) {
			return nil, errEndsSession
		}
		honestToSlack(req)
		return fetch(ctx, req)
	}
}

var errEndsSession = errors.New("taut: refusing to send Slack credentials to a page or method that ends the session")

// endsSession reports whether req carries credentials (a Cookie or
// Authorization header) to a Slack host's sign-out page or method.
func endsSession(req *http.Request) bool {
	if req == nil || req.URL == nil || (req.Header.Get("Cookie") == "" && req.Header.Get("Authorization") == "") {
		return false
	}
	return slack.CookieHost(req.URL.Hostname()) && (slack.BannedPage(req.URL) || slack.SignOutURL(req.URL))
}

// fetchRedirect is the default fetch client's redirect policy. Go copies a
// hand-set Cookie or Authorization header (checkAuth's d cookie, a
// plugin's own) to a hop whose host name is the same or a subdomain,
// whatever its scheme, port or userinfo, and turns a POST into a GET on
// 301-303. So a hop that would carry them to a Slack host keeps them only
// as slack.Client's own redirects do (credentialedHop): an https URL on
// the default port, and a file path for a GET, another Web API method or
// the same path for a 307 or 308 that keeps a POST. Any other such hop (a
// page such as /ssb/redirect, whose load with the cookie can end the
// session; plain http; another port; userinfo) has them removed and isn't
// followed. A hop to a host that isn't Slack's keeps what Go copied.
func fetchRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if (req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "") &&
		slack.CookieHost(req.URL.Hostname()) && !credentialedHop(req, via) {
		req.Header.Del("Cookie")
		req.Header.Del("Authorization")
		return errors.New("taut: refusing to follow a redirect to a Slack page with credentials")
	}
	honestToSlack(req) // a hop onto Slack carries the hop's copied headers
	return nil
}

// credentialedHop is slack.Client.checkRedirect's rule for a hop that
// keeps the cookie: https on the default port (slack.CookieURL), then a
// file path for a GET (slack.FileURL), or for any other method an
// endpoint (slack.EndpointHop: a Web API method or the first request's
// path).
func credentialedHop(req *http.Request, via []*http.Request) bool {
	if !slack.CookieURL(req.URL.String()) {
		return false
	}
	if req.Method == "" || req.Method == http.MethodGet {
		return slack.FileURL(req.URL)
	}
	return slack.EndpointHop(req.URL, via)
}

// honestToSlack gives a request to one of Slack's hosts Clack's own
// headers (slack.HonestHeaders). Other hosts get what the plugin set.
func honestToSlack(req *http.Request) {
	if req != nil && req.URL != nil && slack.SlackOwnedHost(req.URL.Hostname()) {
		if req.Header == nil {
			req.Header = http.Header{}
		}
		slack.HonestHeaders(req.Header)
	}
}

// HackClubIDs are the Hack Club enterprise grid and its workspace;
// hackClubOnly plugins run only there.
var HackClubIDs = map[string]bool{"E09V59WQY1E": true, "T0266FRGM": true}

// Options configures Taut. App is required; everything else is optional.
type Options struct {
	App *core.App
	// Dir holds user.css, plugins/, storage/ and secrets.json; plugins.json is
	// beside it (pluginconf.PathFor).
	// Default: $CLACK_HOME/taut or ~/.config/clack/taut.
	Dir string
	// CredsPath is Clack's creds.json (accounts, cookies). Default
	// $CLACK_HOME/creds.json or ~/.config/clack/creds.json.
	CredsPath string
	// UI connects plugins to the native UI (set by the ui root).
	UI UIHooks
	// Fetch backs fetch() and api.fetch; nil uses an HTTP client.
	Fetch func(ctx context.Context, req *http.Request) (*http.Response, error)
	// CacheDir for jsrt's compiled engine. Default <Dir>/cache.
	CacheDir string
	// OpenURL, ClipboardWrite and ClipboardRead go to jsrt.
	OpenURL        func(url string)
	ClipboardWrite func(text string) error
	ClipboardRead  func() (string, error)
	// Log receives plugin console output (level, message). nil logs warnings
	// and errors with the log package. Message contents are never logged by
	// Clack itself; what a plugin prints is the plugin's business.
	Log func(level, msg string)
	// PickFiles shows the native file picker for <input type=file> (nil:
	// file inputs do nothing). Return nil, nil on cancel.
	PickFiles func(accept string, multiple bool) ([]jsrt.PickedFile, error)
	// Media plays the page's <audio> and <video> elements (jsrt's
	// Options.Media): Slack's sound playback (PlaySound) and whatever a
	// plugin plays. nil: play() rejects, and PlaySound reports false.
	Media jsrt.MediaHost
	// SoundFailed is called (on its own goroutine) with a sound PlaySound
	// asked for that the page's sound playback couldn't play (a plugin
	// swapped in a file Clack can't decode): the caller plays it itself.
	SoundFailed func(url string)
	// Audio decodes and encodes the page's audio (jsrt's Options.Audio):
	// decodeAudioData and MediaRecorder, which CustomNameRecording reads
	// and converts the file it uploads with. nil: neither works.
	Audio jsrt.AudioHost
	// TaskTimeout bounds one JS task (jsrt's Options.Timeout).
	TaskTimeout time.Duration
	// LifecycleTimeout is the start/stop limit (Taut: 5 s).
	LifecycleTimeout time.Duration
	// NoAutoStart keeps New from starting enabled plugins (tests).
	NoAutoStart bool
	// DeferStart: New does everything but start the enabled plugins (and
	// so the JS engine): Start does, later. The user CSS is installed by
	// New either way (the UI's launch shows it from its first frame and
	// starts the plugins after it, internal/ui/backend.go).
	DeferStart bool
}

// Taut is the plugin system. All methods are safe for concurrent use.
type Taut struct {
	startDone chan struct{} // closed when the start-up StartEnabled returned (StartDone)
	startOnce sync.Once     // Start's (and Close's, for a Taut never started)
	opts      Options
	app       *core.App
	dir       string

	mu      sync.Mutex
	startMu sync.Mutex // held while a runtime starts (ensureRuntime)
	// dirMu: a write into dir that a plugin's register makes after its JS
	// call (its cached metadata, a migrated config) holds it for reading
	// and checks closed first (whileOpen); Close takes it once after
	// setting closed, so nothing a register wrote lands after Close returns
	// (a register past ensureRuntime when Close came wrote its meta.json
	// after: the flakes-1122d review)
	dirMu   sync.RWMutex
	rt      *runtime
	rtErr   error
	plugins map[string]*plugin
	cfg     tautConfig // plugins.json, shared with Slick (fixed after New)
	userCSS string
	queues  map[string]*sync.Mutex // per-plugin lifecycle lock

	data   *dataStore
	mirror *mirror
	exp    pluginExperiments // experiments.go
	thunks *thunkTable
	ui     *uiState
	fns    *goFns
	exts   extensions

	changeMu sync.Mutex
	changeCh map[chan struct{}]struct{}
	// pluginsGen counts changes to the installed plugins (PluginsGen)
	pluginsGen atomic.Uint64
	// settingsGen counts what changed tells of (SettingsGen)
	settingsGen atomic.Uint64

	running   atomic.Int32 // plugins with a live instance
	crashes   []time.Time  // recent runtime crashes (restartAfterCrash; under mu)
	stopWatch chan struct{}
	watchOnce sync.Once
	closed    atomic.Bool
	// composerFocused is the kind of the native composer that has the
	// keyboard focus (ComposerFocus), nil for none: a new runtime is told,
	// so its plugins see the stand-in Quill focused (ui.go)
	composerFocused atomic.Pointer[string]
	detached        atomic.Bool // Detach: the UI let go of it
}

// New loads plugins.json, user.css and the installed plugins' metadata. If
// any plugin is enabled (and runs in this workspace) it starts the runtime
// and the plugins in the background.
func New(o Options) (*Taut, error) {
	if o.App == nil {
		return nil, errors.New("taut: Options.App is required")
	}
	if o.Dir == "" {
		o.Dir = filepath.Join(clackHome(), "taut")
	}
	if o.CredsPath == "" {
		o.CredsPath = filepath.Join(clackHome(), "creds.json")
	}
	if o.CacheDir == "" {
		o.CacheDir = filepath.Join(o.Dir, "cache")
	}
	if o.LifecycleTimeout <= 0 {
		o.LifecycleTimeout = 5 * time.Second
	}
	if o.Fetch == nil {
		client := &http.Client{Transport: tlsfp.Mixed, Timeout: 60 * time.Second, CheckRedirect: fetchRedirect}
		o.Fetch = func(ctx context.Context, req *http.Request) (*http.Response, error) {
			return client.Do(req.WithContext(ctx))
		}
	}
	o.Fetch = honestFetch(o.Fetch)
	if err := os.MkdirAll(filepath.Join(o.Dir, "plugins"), 0o700); err != nil {
		return nil, fmt.Errorf("taut: %w", err)
	}
	// plugin code, storage and secrets: the user's only (older builds or a
	// hand-made Dir may have left it group/world readable)
	_ = os.Chmod(o.Dir, 0o700)
	t := &Taut{startDone: make(chan struct{}),
		opts:     o,
		app:      o.App,
		dir:      o.Dir,
		plugins:  map[string]*plugin{},
		queues:   map[string]*sync.Mutex{},
		changeCh: map[chan struct{}]struct{}{},
		fns:      newGoFns(),
	}
	t.data = newDataStore(o.Dir)
	t.mirror = newMirror(t)
	t.thunks = newThunkTable(t)
	t.ui = newUIState(t)
	t.cfg = tautConfig{pluginconf.Open(pluginconf.PathFor(o.Dir))}
	// cmd/clack migrated already; this is for a config.json put there since
	if err := t.cfg.MigrateTaut(o.Dir); err != nil {
		t.logf("taut: moving its settings to %s: %v", pluginconf.FileName, err)
	}
	if err := t.cfg.Err(); err != nil {
		t.logf("taut: %s: %v (using defaults until it's fixed)", pluginconf.FileName, err)
	}
	if b, err := os.ReadFile(filepath.Join(o.Dir, "user.css")); err == nil {
		t.userCSS = string(b)
	}
	t.loadInstalled()
	if t.userCSS != "" && o.UI.SetStyle != nil {
		o.UI.SetStyle("user", t.userCSS)
	}
	t.stopWatch = make(chan struct{})
	switch {
	case o.NoAutoStart:
		t.startOnce.Do(func() { close(t.startDone) })
	case o.DeferStart: // Start, later
	default:
		t.Start()
	}
	return t, nil
}

// Start starts the plugins enabled at start in the background and
// watches the plugin folder (once). New calls it unless
// Options.NoAutoStart or DeferStart; StartDone closes when they started.
func (t *Taut) Start() {
	t.startOnce.Do(func() {
		if t.closed.Load() {
			close(t.startDone)
			return
		}
		go func() {
			t0 := time.Now()
			t.StartEnabled(context.Background())
			applog.Mark("taut-started", fmt.Sprintf("%d running, in %s", t.running.Load(), time.Since(t0).Round(time.Millisecond)))
			// which ones, so a bug report's log says what plugins it ran
			// (ids only, as Copy Diagnostics lists them)
			log.Printf("taut: running %s", strings.Join(t.Running(), ", "))
			close(t.startDone)
		}()
		t.mu.Lock()
		has := len(t.plugins) > 0
		t.mu.Unlock()
		if has {
			t.startWatch()
		}
	})
}

// StartDone is closed once the plugins enabled at start have started (or
// failed to): the UI's reveal waits for it (internal/ui/reveal.go).
func (t *Taut) StartDone() <-chan struct{} { return t.startDone }

// Close stops every plugin (each bounded by the stop timeout) and the
// runtime, and flushes plugin storage.
func (t *Taut) Close() error {
	if !t.closed.CompareAndSwap(false, true) {
		return nil
	}
	defer t.cfg.Close()
	defer huddles.Delete(t) // its huddle state beside it (huddle.go)
	defer t.closeSubscribers()
	// a start already under way finishes first: it holds startMu, and t.rt
	// is nil until it ends, so this read none and returned while the boot
	// went on writing its bytecode into CacheDir and then kept a live
	// runtime on a closed Taut (TestPatchedReactionPillLikeNative's skip
	// closed one mid-start: "TempDir RemoveAll cleanup: directory not
	// empty", invalidate-relatives' full-test 45057092647). Started after
	// closed is set, it sees it and closes what it made.
	t.startMu.Lock()
	t.startMu.Unlock()
	t.dirMu.Lock() // a register's write in progress ends; later ones see closed (whileOpen)
	t.dirMu.Unlock()
	t.startOnce.Do(func() { close(t.startDone) }) // never started (DeferStart): nothing waits for it
	ctx, cancel := context.WithTimeout(context.Background(), t.opts.LifecycleTimeout+time.Second)
	defer cancel()
	t.mu.Lock()
	ids := make([]string, 0, len(t.plugins))
	for id, p := range t.plugins {
		if p.running {
			ids = append(ids, id)
		}
	}
	rt := t.rt
	t.mu.Unlock()
	for _, id := range ids {
		_ = t.stopPlugin(ctx, id)
	}
	close(t.stopWatch)
	t.mirror.stop()
	if rt != nil {
		rt.close()
		// Wait for the JS thread to stop, so nothing it was running
		// (interrupted by the close) calls Log, Deliver or a host func
		// after Close returns. jsrt's watchdog bounds a task that ignores
		// the interrupt; the timer is a backstop.
		if !rt.rt.OnJSThread() {
			select {
			case <-rt.rt.Done():
			case <-time.After(10 * time.Second):
			}
		}
	}
	t.setPluginExperiments(nil) // no runtime, no patches: core reads the server's groups again
	return t.data.flush()
}

// whileOpen runs f, a write into dir, unless Close came first (dirMu); it
// reports whether f ran.
func (t *Taut) whileOpen(f func()) bool {
	t.dirMu.RLock()
	defer t.dirMu.RUnlock()
	if t.closed.Load() {
		return false
	}
	f()
	return true
}

// Runtime returns the JS runtime, starting it if needed (the ui root uses
// it for slackc's DOM events, rects and viewport).
func (t *Taut) Runtime() (*runtime, error) { return t.ensureRuntime() }

// PlaySound plays url as Slack's sound playback does (client-boot Ofe8's
// play: its <audio> element for the url, cached, restarted from 0 at
// volume 1), on the page, so a plugin that patches
// HTMLMediaElement.prototype.play sees it: Slick's CustomSounds swaps a
// notification sound's source for the user's own. The element plays
// through Options.Media. False, and nothing plays, while the runtime isn't
// up or there is no media host: the caller plays the sound itself.
func (t *Taut) PlaySound(url string) bool {
	r := t.liveRuntime()
	if r == nil || t.opts.Media == nil || url == "" {
		return false
	}
	r.post("playSound", url)
	return true
}

// StopSound stops what PlaySound started for url (Ofe8's stop).
func (t *Taut) StopSound(url string) {
	if r := t.liveRuntime(); r != nil && url != "" {
		r.post("stopSound", url)
	}
}

// Started reports whether the JS runtime is up, without starting it.
func (t *Taut) Started() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rt != nil
}

// liveRuntime is the running runtime, or nil (none yet, or it crashed),
// without starting anything.
func (t *Taut) liveRuntime() *runtime {
	t.mu.Lock()
	r := t.rt
	t.mu.Unlock()
	if r == nil {
		return nil
	}
	select {
	case <-r.rt.Done():
		return nil
	default:
		return r
	}
}

// ensureRuntime returns the runtime, starting it (or a fresh one after a
// crash) if needed. One start at a time: callers that arrive meanwhile
// wait for it instead of starting their own.
func (t *Taut) ensureRuntime() (*runtime, error) {
	if t.closed.Load() {
		return nil, jsrt.ErrClosed
	}
	if r := t.liveRuntime(); r != nil {
		return r, nil
	}
	t.startMu.Lock()
	defer t.startMu.Unlock()
	return t.ensureRuntimeLocked()
}

func (t *Taut) ensureRuntimeLocked() (*runtime, error) {
	if t.closed.Load() {
		return nil, jsrt.ErrClosed
	}
	t.mu.Lock()
	if t.rt != nil {
		r := t.rt
		select {
		case <-r.rt.Done():
			// the engine trapped and closed: start over below, then bring
			// back the plugins that were running
			t.rt = nil
		default:
			t.mu.Unlock()
			return r, nil
		}
		t.mu.Unlock()
		t.restartAfterCrash(r)
		return t.ensureRuntimeLocked()
	}
	t.mu.Unlock()
	t0 := time.Now()
	r, err := t.startRuntime()
	applog.Mark("js-runtime", fmt.Sprintf("in %s, err=%v", time.Since(t0).Round(time.Millisecond), err))
	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil {
		t.rtErr = err
		return nil, err
	}
	if t.rt != nil { // lost a race: keep the first
		r.close()
		return t.rt, nil
	}
	if t.closed.Load() { // Close came while it started: nothing keeps it
		t.mu.Unlock()
		r.close()
		select {
		case <-r.rt.Done():
		case <-time.After(10 * time.Second):
		}
		t.mu.Lock()
		return nil, jsrt.ErrClosed
	}
	t.rt = r
	t.rtErr = nil
	t.mirror.start()
	if k := t.composerFocused.Load(); k != nil {
		r.post("composerFocus", *k, true) // focused before the runtime was up
	}
	if t.opts.UI.Attached != nil {
		t.opts.UI.Attached(t.Bridge())
	}
	t.readyExtensions(r.rt)
	return r, nil
}

// After maxCrashes runtime crashes within crashWindow the running plugins
// are stopped instead of restarted.
const (
	maxCrashes  = 3
	crashWindow = 5 * time.Minute
)

// restartAfterCrash forgets everything the dead runtime held and restarts
// the plugins that were running in a fresh one (in the background).
func (t *Taut) restartAfterCrash(dead *runtime) {
	t.logf("taut: the JS runtime closed unexpectedly; restarting plugins")
	dead.close()
	t.ui.rootsMu.Lock()
	t.ui.roots = map[uint64]*jsrt.Root{}
	t.ui.rootsMu.Unlock()
	t.thunks.setPatched(nil)
	t.ui.setPatchedComponents(nil)
	t.ui.setComposerHooks(composerHooks{})
	t.ui.setStatePatched(statePatchInfo{})
	t.ui.history.reset()
	t.ui.setOverlays(nil)
	t.setPluginExperiments(nil) // the dead runtime's patches are gone
	t.mu.Lock()
	now := time.Now()
	recent := t.crashes[:0]
	for _, c := range t.crashes {
		if now.Sub(c) < crashWindow {
			recent = append(recent, c)
		}
	}
	t.crashes = append(recent, now)
	// a plugin that hangs or exhausts memory again right after each restart
	// would otherwise burn a core forever: after a few crashes in a row
	// the plugins stay stopped, with an error saying why
	giveUp := len(t.crashes) >= maxCrashes
	var restart []string
	for id, p := range t.plugins {
		p.inJS = false
		if p.running {
			p.running = false
			t.running.Add(-1)
			if giveUp {
				p.err = fmt.Sprintf("Stopped: the plugin runtime crashed %d times in %v (a plugin hung or ran out of memory). Turn plugins back on one at a time to find which.", len(t.crashes), crashWindow)
			} else {
				restart = append(restart, id)
			}
		}
	}
	if giveUp {
		t.crashes = nil
	}
	t.mu.Unlock()
	if giveUp {
		t.logf("taut: the JS runtime crashed %d times in %v; not restarting plugins", maxCrashes, crashWindow)
		t.changed()
		return
	}
	go func() {
		for _, id := range restart {
			ctx, cancel := context.WithTimeout(context.Background(), t.opts.LifecycleTimeout+5*time.Second)
			if err := t.register(ctx, id); err != nil {
				t.logf("taut: restarting %s: %v", id, err)
			}
			cancel()
		}
	}()
}

// startWatch follows hand edits of plugins.json and user.css, from the first
// installed plugin on (nothing runs while there are none).
func (t *Taut) startWatch() {
	t.watchOnce.Do(func() {
		t.cfg.Watch(t.stopWatch, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := t.ReloadConfig(ctx); err != nil {
				t.logf("taut: %s: %v", pluginconf.FileName, err)
			}
		})
		go t.watchUserCSS(t.stopWatch)
	})
}

// Config is plugins.json, which Taut shares with Slick.
func (t *Taut) Config() *pluginconf.Store { return t.cfg.Store }

// Installed reports whether plugin id is installed.
func (t *Taut) Installed(id string) bool { return t.get(id) != nil }

func (t *Taut) logf(format string, args ...any) { log.Printf(format, args...) }

// IsHackClub reports whether Clack is signed in to the Hack Club Slack.
func (t *Taut) IsHackClub() bool {
	s := t.app.S
	s.RLock()
	team := s.TeamID
	self := s.Self.TeamID
	s.RUnlock()
	ent := t.app.C.Creds.EnterpriseID
	return HackClubIDs[team] || HackClubIDs[ent] || HackClubIDs[self] || HackClubIDs[t.app.C.Creds.Team]
}

// Subscribe notifies about changes the settings view shows (plugin list,
// enabled state, errors, config). Coalescing: one pending signal at most.
func (t *Taut) Subscribe() (<-chan struct{}, func()) {
	c := make(chan struct{}, 1)
	t.changeMu.Lock()
	t.changeCh[c] = struct{}{}
	t.changeMu.Unlock()
	return c, func() {
		// whoever takes c out closes it (changed sends under changeMu): its
		// range loop ends whether stop or Close comes first
		t.changeMu.Lock()
		if _, live := t.changeCh[c]; live {
			delete(t.changeCh, c)
			close(c)
		}
		t.changeMu.Unlock()
	}
}

// PluginsGen counts the changes to the installed plugins' files: one
// read from disk, installed, replaced or removed (not one started,
// stopped or set up). A reader that keeps what it read of them (the
// plugin library's install states) reads again when it moves.
func (t *Taut) PluginsGen() uint64 { return t.pluginsGen.Load() }

// closeSubscribers closes every Subscribe channel (their range loops
// end) and keeps no more: Close's, the Taut is done. Their goroutines kept
// it, and the App they repainted, reachable for good (ci-speed-3).
func (t *Taut) closeSubscribers() {
	t.changeMu.Lock()
	defer t.changeMu.Unlock()
	for c := range t.changeCh {
		close(c)
	}
	clear(t.changeCh)
}

// SettingsGen moves whenever what Settings returns may have changed
// (plugins, switches, options, errors): a reader that keeps what it made of
// Settings makes it again when this moves.
func (t *Taut) SettingsGen() uint64 { return t.settingsGen.Load() }

func (t *Taut) changed() {
	t.settingsGen.Add(1)
	t.changeMu.Lock()
	for c := range t.changeCh {
		select {
		case c <- struct{}{}:
		default:
		}
	}
	t.changeMu.Unlock()
	if inv := t.opts.UI.Invalidate; inv != nil {
		inv()
	}
}

func clackHome() string {
	if h := os.Getenv("CLACK_HOME"); h != "" {
		return h
	}
	if h := os.Getenv("YOLOSLACK_HOME"); h != "" {
		return h
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(dir, "clack")
}
