// Package slick runs Slick plugins (https://github.com/3kh0/slick) natively
// in Clack: unmodified plugin files built with Slick's `build:plugin` (the
// .js Slick users share and install), on the same foundation as Taut
// plugins: one jsrt runtime, the Slack-shaped Redux mirror, Taut's thunk
// routing (taut.Dispatch), composer/message hooks and slackc's component
// patch points. Privileged halves (a plugin's main.ts) run in the same
// runtime against a MainCtx backed by Go.
//
// Slick is GPLv3; no Slick code is in this package. Its plugin contract
// (src/shared/Plugin.ts, src/plugins/README.md, the SlickAPI) is
// implemented independently. See docs/PLUGINS-slick.md.
//
//   - js/*.js: `$slick`, each plugin's SlickAPI, the renderer lifecycle and
//     the main-half host, over the TautAPI internals.
//   - slick.go, host.go: the taut.Extension and the host functions.
//   - manager.go: plugin files, install from file/URL (with updates),
//     enable/disable, settings changes (live or restart), workspaces.
//   - config.go, schema.go: Slick's settings.json and settings coercion.
//   - themes.go: Slick themes and custom CSS (pure Go, no JS).
//   - settings.go: the model for Preferences > Slick.
//
// Zero cost: New reads settings.json and the plugins' cached metadata.
// Without an enabled plugin no JS engine starts; a theme or custom CSS is
// one stylesheet handed to the UI.
package slick

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/some-du6e/clack/internal/applog"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/pluginconf"
	"github.com/some-du6e/clack/internal/taut"
)

//go:embed js/*.js
var jsFiles embed.FS

// prelude is every js/ file in name order inside one function scope.
var prelude = func() string {
	names, _ := fs.Glob(jsFiles, "js/*.js")
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("(function () {\n'use strict';\n")
	for _, n := range names {
		src, _ := jsFiles.ReadFile(n)
		fmt.Fprintf(&b, "// ---- %s ----\n", n)
		b.Write(src)
		b.WriteString("\n")
	}
	b.WriteString("})();\n")
	return b.String()
}()

var workspaceID = regexp.MustCompile(`^[TE][A-Z0-9]+$`)

// Options configures Slick. Taut is required: Slick plugins share its
// runtime and UI wiring.
type Options struct {
	Taut *taut.Taut
	// Dir holds settings.json, user.css, plugins/ and themes/.
	// Default: $CLACK_HOME/slick or ~/.config/clack/slick.
	Dir string
	// OpenURL opens a URL in the OS browser (MainCtx.shell.openExternal).
	OpenURL func(url string)
	// OpenFile is the native file picker for `file` settings and
	// MainCtx.dialog.openFile: accept is a comma-separated extension list;
	// "" means cancelled.
	OpenFile func(title, accept string) (string, error)
	// SlackCSS is Slack's own stylesheet for the parts Clack draws
	// natively (slackc.NativeTransitionsCSS), from SlackCSSHref: the page
	// gets it as a <link rel=stylesheet>, so plugins reading Slack's CSSOM
	// (Snappy collapses its transitions) see the rules the natives follow.
	SlackCSS, SlackCSSHref string
	// SpellChecker is Electron's session.setSpellCheckerEnabled for main
	// halves (Snappy's "Disable composer spellcheck"): false turns the
	// composer's spellcheck off whatever the webapp_spellcheck pref says,
	// true leaves it to the pref. nil: main halves' calls change nothing.
	SpellChecker func(enabled bool)
	// LifecycleTimeout bounds start/stop (Slick: 5 s; JS enforces it too).
	LifecycleTimeout time.Duration
	// NoAutoStart keeps New from starting enabled plugins (tests).
	NoAutoStart bool
	// DeferStart: New does everything but start the enabled plugins and
	// the update check: Start does, later. The theme and the user CSS are
	// installed by New either way (the UI's launch shows them from its
	// first frame, internal/ui/backend.go).
	DeferStart bool
	// Dark is the window's mode at start (SetDark later): New applies the
	// theme for it, once.
	Dark bool
	// NoUpdates turns off the URL-installed plugins' update checks.
	NoUpdates bool
	// SetAppIcon is Electron's app.dock.setIcon (macOS) and a window's
	// setIcon (Windows, Linux) for main halves (CustomAppIcon): Clack's
	// Dock or window icon becomes png, a PNG; nil puts Clack's own back.
	// nil: main halves' calls change nothing.
	SetAppIcon func(png []byte)
	// UserDefault is Electron's systemPreferences.getUserDefault (macOS):
	// key's value in the user's defaults as typ ("string", "boolean",
	// "integer", "float", "double", "url", "array", "dictionary"), nil
	// when unset or where there are none.
	UserDefault func(key, typ string) any
}

// Slick is the plugin system. All methods are safe for concurrent use.
type Slick struct {
	startDone     chan struct{} // closed when the start-up StartEnabled returned (StartDone)
	startDoneOnce sync.Once
	startOnce     sync.Once // Start's
	watchOnce     sync.Once // startWatch's
	opts          Options
	t             *taut.Taut
	dir           string
	// noteFilters counts the main halves' notifications.filter predicates
	// (js 30_main.js tells it): with none, a toast asks no JS
	noteFilters atomic.Int32

	mu      sync.Mutex
	cfg     *storedConfig
	conf    *pluginStore // plugins.json, shared with Taut (fixed after New)
	cfgErr  error
	plugins map[string]*plugin
	sources map[string]string // id → install URL
	prefs   map[string]string // user-plugin-prefs (autoUpdate)
	userCSS string
	themes  map[string]Theme
	queues  map[string]*sync.Mutex
	rt      *jsrt.Runtime   // the runtime the prelude is in (nil until a plugin needs JS)
	panels  map[string]bool // api.settings.panel: the plugins with a panel (slick_panels)
	route   [3]string       // team, channel, thread the UI shows
	tabView [2]string       // a channel and its header tab's view (SetTabView)
	dark    atomic.Bool
	styled  string // the theme CSS last handed to the UI

	mem       memStore    // storage of plugins that keep messages (messages.go)
	openLimit rateLimit   // shell.openExternal
	picking   atomic.Bool // a native file picker is open
	styleMu   sync.Mutex  // serializes applyStyles' UI calls (sheet order)
	switchMu  sync.Mutex  // switches.json (switches.go)
	spellOff  atomic.Bool // a main half turned the session's spellchecker off

	focused atomic.Bool // Clack's window has the focus (SetFocused)
	// pickedMu guards picked: the files the user picked through each main
	// half's dialog.openFile, which its nativeImage may read (imageFile)
	pickedMu  sync.Mutex
	picked    map[string]map[string]bool
	resources struct {
		once sync.Once
		path string // the installed Slack's resources (slackResources)
	}

	changeMu sync.Mutex
	changeCh map[chan struct{}]struct{}
	// pluginsGen counts changes to the installed plugins (PluginsGen)
	pluginsGen atomic.Uint64
	// settingsGen counts what changed tells of (SettingsGen)
	settingsGen atomic.Uint64

	updating  sync.Mutex
	stopTimer chan struct{}
	closed    atomic.Bool
}

// New reads plugins.json, settings.json, user.css, themes and the installed plugins'
// metadata, registers with Taut, applies the theme, and (unless
// NoAutoStart) starts the enabled plugins in the background.
func New(o Options) (*Slick, error) {
	if o.Taut == nil {
		return nil, errors.New("slick: Options.Taut is required")
	}
	if o.Dir == "" {
		o.Dir = filepath.Join(clackHome(), "slick")
	}
	if o.LifecycleTimeout <= 0 {
		o.LifecycleTimeout = 5 * time.Second
	}
	if err := os.MkdirAll(filepath.Join(o.Dir, "plugins"), 0o700); err != nil {
		return nil, fmt.Errorf("slick: %w", err)
	}
	s := &Slick{startDone: make(chan struct{}),
		opts:      o,
		t:         o.Taut,
		dir:       o.Dir,
		plugins:   map[string]*plugin{},
		sources:   map[string]string{},
		prefs:     map[string]string{},
		queues:    map[string]*sync.Mutex{},
		changeCh:  map[chan struct{}]struct{}{},
		stopTimer: make(chan struct{}),
	}
	s.conf = openPluginStore(s.dir)
	// cmd/clack migrated already; this is for a settings.json put there since
	if err := s.conf.MigrateSlick(s.dir); err != nil {
		log.Printf("slick: moving its plugins to %s: %v", pluginconf.FileName, err)
	}
	cfg, err := loadConfig(s.path("settings.json"))
	if err != nil {
		log.Printf("slick: settings.json: %v (changes won't be saved until it's fixed)", err)
		s.cfgErr = err
	}
	s.cfg = cfg
	s.dark.Store(o.Dark)
	if b, err := os.ReadFile(s.path("user.css")); err == nil {
		s.userCSS = string(b)
	}
	readJSONFile(s.path("plugins", "sources.json"), &s.sources)
	readJSONFile(s.path("plugins", "prefs.json"), &s.prefs)
	s.themes = bundledThemes(o.Dir)
	s.loadInstalled()
	// the theme and the user CSS first: Go only, and the UI's launch waits
	// for them (Extend may wait for a JS runtime already starting)
	s.applyStyles()
	if err := s.t.Extend(taut.Extension{
		Name:             "slick",
		Install:          s.installHost,
		Prelude:          prelude,
		Ready:            s.ready,
		LocalStorage:     s.localStorage,
		LocalStorageKeys: s.localStorageKeys,
	}); err != nil {
		s.conf.Close()
		return nil, err
	}
	switch {
	case o.NoAutoStart:
		s.markStartDone()
	case o.DeferStart: // Start, later
	default:
		s.Start()
	}
	return s, nil
}

// Start starts the plugins enabled at start and the update check in the
// background (once). New calls it unless Options.NoAutoStart or
// DeferStart; StartDone closes when they started.
func (s *Slick) Start() {
	s.startOnce.Do(func() {
		if s.closed.Load() {
			s.markStartDone()
			return
		}
		go func() {
			t0 := time.Now()
			s.StartEnabled(context.Background())
			applog.Mark("slick-started", "in "+time.Since(t0).Round(time.Millisecond).String())
			s.markStartDone()
		}()
		if !s.opts.NoUpdates {
			go s.autoUpdate()
		}
		s.mu.Lock()
		has := len(s.plugins) > 0
		s.mu.Unlock()
		if has {
			s.startWatch()
		}
	})
}

// startWatch follows edits of plugins.json made outside Clack, from the
// first installed plugin on (nothing runs while there are none).
func (s *Slick) startWatch() {
	s.watchOnce.Do(func() {
		s.conf.Watch(s.stopTimer, func() { s.ReloadConfig(context.Background()) })
	})
}

// ReloadConfig reads plugins.json again and applies it: each plugin whose
// switch or settings changed starts, stops, updates or restarts. While the
// file can't be read the settings stay as they were.
func (s *Slick) ReloadConfig(ctx context.Context) {
	if err := s.conf.Refresh(); err == nil {
		s.reconcileAll(ctx)
	}
	s.changed()
}

// Config is plugins.json, which Slick shares with Taut.
func (s *Slick) Config() *pluginconf.Store { return s.conf.Store }

// Installed reports whether plugin id is installed.
func (s *Slick) Installed(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.plugins[id] != nil
}

func (s *Slick) markStartDone() {
	s.startDoneOnce.Do(func() { close(s.startDone) })
}

// StartDone is closed once the plugins enabled at start have started (or
// failed to): the UI's reveal waits for it (internal/ui/reveal.go).
func (s *Slick) StartDone() <-chan struct{} { return s.startDone }

// Close stops every plugin (each bounded by the stop timeout). Taut keeps
// the runtime; close Slick before Taut.
func (s *Slick) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	defer s.conf.Close()
	defer s.closeSubscribers()
	s.markStartDone() // never started (DeferStart): nothing waits for it
	close(s.stopTimer)
	ctx, cancel := context.WithTimeout(context.Background(), 2*s.opts.LifecycleTimeout+time.Second)
	defer cancel()
	s.mu.Lock()
	ids := make([]string, 0, len(s.plugins))
	for id, p := range s.plugins {
		if p.running || p.mainRunning {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.stopPlugin(ctx, id)
	}
	if ui := s.t.UIHooks(); ui.RemoveStyle != nil {
		ui.RemoveStyle("slick:theme")
		ui.RemoveStyle("slick:user")
	}
	return nil
}

func (s *Slick) path(parts ...string) string {
	return filepath.Join(append([]string{s.dir}, parts...)...)
}

// Started reports whether Slick's JS is loaded (a plugin needed it).
func (s *Slick) Started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rt != nil
}

// js returns the runtime with the Slick prelude in it, starting Taut's
// runtime when needed.
func (s *Slick) js() (*jsrt.Runtime, error) {
	if s.closed.Load() {
		return nil, jsrt.ErrClosed
	}
	rt, err := s.t.JS()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.rt != rt {
		// a fresh runtime (the first, or after a crash): nothing is loaded in it
		s.rt = rt
		s.noteFilters.Store(0)
		for _, p := range s.plugins {
			p.inJS, p.mainInJS = false, false
		}
		team, ch, th := s.route[0], s.route[1], s.route[2]
		tab := s.tabViewLocked(ch)
		s.mu.Unlock()
		s.setPage(rt)
		if team != "" {
			s.post(rt, "setRoute", team, ch, th, tab)
		}
		return rt, nil
	}
	s.mu.Unlock()
	return rt, nil
}

// setPage gives a fresh runtime Slack's page around the plugins: Slack's
// linked stylesheet (Options.SlackCSS) and the client's shell elements
// Clack draws natively, mirrored for DOM queries (js/10_plugin.js).
func (s *Slick) setPage(rt *jsrt.Runtime) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.call(ctx, rt, "setPage", nil, s.opts.SlackCSSHref, s.opts.SlackCSS); err != nil {
		log.Printf("slick: setPage: %v", err)
	}
}

// ready is the extension's Ready: after a crash, bring back what ran.
func (s *Slick) ready(rt *jsrt.Runtime, restarted bool) {
	if !restarted {
		return
	}
	s.mu.Lock()
	var restart []string
	for id, p := range s.plugins {
		p.inJS, p.mainInJS = false, false
		if p.running || p.mainRunning {
			restart = append(restart, id)
		}
		p.running, p.mainRunning = false, false
	}
	s.rt = nil
	s.panels = nil // the panels were the old runtime's; restarted plugins set theirs again
	s.mu.Unlock()
	if len(restart) > 0 {
		log.Printf("slick: the JS runtime restarted; restarting %d plugins", len(restart))
	}
	for _, id := range restart {
		ctx, cancel := context.WithTimeout(context.Background(), 2*s.opts.LifecycleTimeout+5*time.Second)
		s.reconcile(ctx, id)
		cancel()
	}
}

// setPanels records which plugins have an api.settings.panel (slick_panels).
func (s *Slick) setPanels(m map[string]bool) {
	s.mu.Lock()
	same := len(m) == len(s.panels)
	for id := range m {
		if !s.panels[id] {
			same = false
		}
	}
	s.panels = m
	s.mu.Unlock()
	if !same {
		s.changed()
	}
}

// RenderPanel mounts plugin id's api.settings.panel into slackc root, once
// per plugin: its Preferences > Slick page draws it in a "Customize" card
// after its settings while PluginInfo.Panel says it has one, as Slick's
// settings.tsx does. The root follows the plugin setting a new panel and
// renders it again when plugins start, stop or change settings, as
// Slick's page does, keeping its React state.
func (s *Slick) RenderPanel(root uint64, id string) {
	s.t.Bridge().Mount(root, "slickPanelElement", id)
}

// call runs __slick.<fn>(args…) and decodes its result into out.
func (s *Slick) call(ctx context.Context, rt *jsrt.Runtime, fn string, out any, args ...any) error {
	raw, err := rt.Call(ctx, "__slick."+fn, args...)
	if err != nil {
		return err
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (s *Slick) post(rt *jsrt.Runtime, fn string, args ...any) {
	// queued now, on the caller's goroutine, in order with the user's
	// later input (jsrt.InOrder): a click in the conversation the user
	// just opened reads the new route, as a browser handles the
	// navigation before the input after it
	ctx, cancel := context.WithTimeout(jsrt.InOrder(context.Background()), 5*time.Second)
	rt.CallThen(ctx, "__slick."+fn, func(_ json.RawMessage, err error) {
		cancel()
		if err != nil {
			log.Printf("slick: %s: %v", fn, err)
		}
	}, args...)
}

// SetRoute tells plugins which workspace, conversation and thread the
// window shows (location.pathname /client/<team>/<channel>:
// channels.getCurrentChannelId, the active team; Slack's view state for
// the thread: Taut's setView). Cheap when no plugin runs.
func (s *Slick) SetRoute(team, channel, thread string) {
	s.mu.Lock()
	moved := s.route[0] != team || s.route[1] != channel
	changed := s.route != [3]string{team, channel, thread}
	s.route = [3]string{team, channel, thread}
	rt := s.rt
	tab := s.tabViewLocked(channel)
	s.mu.Unlock()
	if changed && rt != nil {
		s.post(rt, "setRoute", team, channel, thread, tab)
	}
	if moved {
		go s.reconcileAll(context.Background()) // workspace restrictions
	}
}

// SetTabView tells plugins which of channel's header tabs the window
// shows: Slack's primary view for it as JSON (a Canvas or List view in the
// channel's tab, inChannelTab; a Channel view with the tab's id,
// toChannelTab: ChatTabs comes back to it), "" for the channel as a plain
// navigation shows it. Cheap when no plugin runs.
func (s *Slick) SetTabView(channel, view string) {
	s.mu.Lock()
	// what the channel's view becomes: a channel's first "" (a plain
	// navigation, which SetRoute already told) posts nothing
	changed := s.tabViewLocked(channel) != view
	s.tabView = [2]string{channel, view}
	route, rt := s.route, s.rt
	s.mu.Unlock()
	if changed && rt != nil && route[0] != "" && route[1] == channel {
		s.post(rt, "setRoute", route[0], route[1], route[2], view)
	}
}

// tabViewLocked is SetTabView's view when it's channel's (mu).
func (s *Slick) tabViewLocked(channel string) string {
	if s.tabView[0] == channel {
		return s.tabView[1]
	}
	return ""
}

// SetDark tells Slick whether the UI is in dark mode (themes with a mode
// apply only in that mode). A change is nativeTheme's 'updated' for main
// halves.
func (s *Slick) SetDark(dark bool) {
	if s.dark.Swap(dark) != dark {
		s.applyStyles()
		s.mainEvent("theme")
	}
}

// SetFocused tells Slick whether Clack's window has the focus: taking it
// is Electron's 'browser-window-focus' for main halves. Cheap when no
// main half runs.
func (s *Slick) SetFocused(on bool) {
	if s.focused.Swap(on) != on && on {
		s.mainEvent("focus")
	}
}

// mainEvent posts one of the app's events to the main halves (S.mainEvent:
// "theme", "focus"), when a runtime is up.
func (s *Slick) mainEvent(what string) {
	s.mu.Lock()
	rt := s.rt
	s.mu.Unlock()
	if rt != nil {
		s.post(rt, "mainEvent", what)
	}
}

// Subscribe notifies about changes Preferences > Slick shows (plugins,
// enabled state, errors, settings, themes). Coalescing: one pending signal.
func (s *Slick) Subscribe() (<-chan struct{}, func()) {
	c := make(chan struct{}, 1)
	s.changeMu.Lock()
	s.changeCh[c] = struct{}{}
	s.changeMu.Unlock()
	return c, func() {
		// whoever takes c out closes it (changed sends under changeMu): its
		// range loop ends whether stop or Close comes first
		s.changeMu.Lock()
		if _, live := s.changeCh[c]; live {
			delete(s.changeCh, c)
			close(c)
		}
		s.changeMu.Unlock()
	}
}

// PluginsGen counts the changes to the installed plugins' files: one
// read from disk, installed, replaced or removed (not one started,
// stopped or set up). A reader that keeps what it read of them (the
// plugin library's install states) reads again when it moves.
func (s *Slick) PluginsGen() uint64 { return s.pluginsGen.Load() }

// closeSubscribers closes every Subscribe channel (their range loops
// end) and keeps no more: Close's, the Slick is done. Their goroutines
// kept it, and the App they repainted, reachable for good (ci-speed-3).
func (s *Slick) closeSubscribers() {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	for c := range s.changeCh {
		close(c)
	}
	clear(s.changeCh)
}

// SettingsGen moves whenever what Settings returns may have changed
// (plugins, switches, options, errors): a reader that keeps what it made of
// Settings makes it again when this moves.
func (s *Slick) SettingsGen() uint64 { return s.settingsGen.Load() }

func (s *Slick) changed() {
	s.settingsGen.Add(1)
	s.changeMu.Lock()
	for c := range s.changeCh {
		select {
		case c <- struct{}{}:
		default:
		}
	}
	s.changeMu.Unlock()
	if inv := s.t.UIHooks().Invalidate; inv != nil {
		inv()
	}
}

// workspace is the window's workspace id (route first, then the account's).
func (s *Slick) workspace() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workspaceLocked()
}

func (s *Slick) workspaceLocked() string {
	team := s.route[0]
	if team != "" {
		return team
	}
	app := s.t.App()
	if app == nil {
		return ""
	}
	if e := app.C.Creds.EnterpriseID; e != "" {
		return e
	}
	return app.C.Creds.Team
}

// ---- localStorage: Slack's localConfig_v2, served (never stored) ----

const localConfigKey = "localConfig_v2"

func (s *Slick) localStorageKeys() []string { return []string{localConfigKey} }

func (s *Slick) localStorage(key string) (string, bool) {
	if key != localConfigKey {
		return "", false
	}
	app := s.t.App()
	if app == nil {
		return "", false
	}
	c := app.C.Creds
	app.S.RLock()
	name, domain := app.S.TeamName, app.S.TeamDomain
	app.S.RUnlock()
	teamID := c.Team
	url := c.TeamURL
	if url == "" && domain != "" {
		url = "https://" + domain + ".slack.com/"
	}
	teams := map[string]any{}
	entry := func(id, u string) map[string]any {
		m := map[string]any{"id": id, "name": name, "domain": domain, "user_id": c.UserID, "token": c.Token, "url": u}
		if c.EnterpriseID != "" {
			m["enterprise_id"] = c.EnterpriseID
		}
		return m
	}
	order := []string{}
	if teamID != "" {
		teams[teamID] = entry(teamID, url)
		order = append(order, teamID)
	}
	if c.EnterpriseID != "" {
		eu := c.EnterpriseURL
		if eu == "" {
			eu = url
		}
		teams[c.EnterpriseID] = entry(c.EnterpriseID, eu)
	}
	last := s.workspace()
	if _, ok := teams[last]; !ok {
		last = teamID
	}
	b, _ := json.Marshal(map[string]any{"teams": teams, "lastActiveTeamId": last, "orderedTeamIds": order})
	return string(b), true
}

// ---- styles: theme and custom CSS (no JS) ----

// applyStyles hands the selected theme's CSS and user.css to the UI.
// The theme always comes
// first and user.css after it, so custom CSS wins over the theme as in
// Slick's bootstrap (installTheme, then setStyle(userCss, 'user')).
func (s *Slick) applyStyles() {
	ui := s.t.UIHooks()
	if ui.SetStyle == nil {
		return
	}
	s.styleMu.Lock()
	defer s.styleMu.Unlock()
	s.mu.Lock()
	css := ""
	if th, ok := s.themeLocked(s.cfg.theme()); ok && (th.Mode == "" || (th.Mode == "dark") == s.dark.Load()) {
		css = themeCSS(th)
	}
	user := s.userCSS
	prev := s.styled
	s.styled = css
	s.mu.Unlock()
	if css != prev {
		if css == "" {
			if ui.RemoveStyle != nil {
				ui.RemoveStyle("slick:theme")
			}
		} else {
			// a new sheet is appended: take user.css out first so it lands
			// after the theme again (a replaced sheet keeps its place)
			if prev == "" && ui.RemoveStyle != nil {
				ui.RemoveStyle("slick:user")
			}
			ui.SetStyle("slick:theme", css)
		}
	}
	if user == "" {
		if ui.RemoveStyle != nil {
			ui.RemoveStyle("slick:user")
		}
	} else {
		ui.SetStyle("slick:user", user)
	}
}

// ReloadThemes re-reads <Dir>/themes/*.json (Preferences > Slick >
// Themes downloads Slick's themes there) and re-applies the selected
// theme, so new theme files show without restarting Clack.
func (s *Slick) ReloadThemes() {
	th := bundledThemes(s.dir)
	s.mu.Lock()
	s.themes = th
	s.mu.Unlock()
	s.applyStyles()
	s.changed()
}

// ThemeApplies reports whether the selected theme's stylesheet is
// installed now: false for Slack's own and "Custom CSS only", and for a
// theme made for the other mode ("Only in dark mode"), as in Slick.
func (s *Slick) ThemeApplies() bool {
	s.styleMu.Lock()
	defer s.styleMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.styled != ""
}

func (s *Slick) themeLocked(id string) (Theme, bool) {
	if id == "" || id == "custom" {
		return Theme{}, false
	}
	if raw, ok := s.cfg.ImportedThemes[id]; ok {
		var t Theme
		if json.Unmarshal(raw, &t) == nil {
			return t, true
		}
	}
	t, ok := s.themes[id]
	return t, ok
}

func readJSONFile(path string, v any) {
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, v)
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
