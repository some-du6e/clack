package slick

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/pluginconf"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

func TestHost(t *testing.T) {
	t.Run("LifecycleSettingsAndAPIs", testLifecycleSettingsAndAPIs)
	t.Run("RequiredAPIsAreEnforced", testRequiredAPIsAreEnforced)
	t.Run("MainHalf", testMainHalf)
	t.Run("MainHalfSender", testMainHalfSender)
	t.Run("ThemesAndUserCSS", testThemesAndUserCSS)
	t.Run("ThemeBeforeUserCSS", testThemeBeforeUserCSS)
	t.Run("LocalConfigAndRoute", testLocalConfigAndRoute)
	t.Run("SchemaCoercion", testSchemaCoercion)
	t.Run("SelectAliases", testSelectAliases)
	t.Run("SettingWhenVisibility", testSettingWhenVisibility)
	t.Run("PatchExport", testPatchExport)
	t.Run("ElementsAndSettingsOpenTab", testElementsAndSettingsOpenTab)
	t.Run("MainHalfWithNativeAddon", testMainHalfWithNativeAddon)
	t.Run("MainHalfPR575Shims", testMainHalfPR575Shims)
	t.Run("TellPanelsRecovery", testTellPanelsRecovery)
	t.Run("ThemeValidation", testThemeValidation)
	t.Run("DispatchThunkTimesOutLikeSlick", testDispatchThunkTimesOutLikeSlick)
	t.Run("LateStartDoesNotStopReplacement", testLateStartDoesNotStopReplacement)
	t.Run("LateStopKeepsSlickReplacement", testLateStopKeepsSlickReplacement)
	t.Run("FailedSettingsEditDoesNotLeakIntoNextSave", testFailedSettingsEditDoesNotLeakIntoNextSave)
	t.Run("MainStopDuringReady", testMainStopDuringReady)
	t.Run("AppWideMatchesSlick", testAppWideMatchesSlick)
	t.Run("StartupSwitchesFollowSettings", testStartupSwitchesFollowSettings)
}

// A plugin in exactly the shape Slick's `build:plugin` writes (CommonJS in a
// factory queued on __slickPlugins, $slick left to the host, JSX as
// React.createElement), written by hand so these tests don't need Slick.
const helloPlugin = `// slick-plugin {"id":"HelloSlick","name":"Hello Slick","description":"test"}
(globalThis.__slickPlugins ??= []).push((require) => {
var module = { exports: {} }, exports = module.exports;
"use strict";
var __defProp = Object.defineProperty;
var __getOwnPropNames = Object.getOwnPropertyNames;
var __hasOwnProp = Object.prototype.hasOwnProperty;
var __export = (target, all) => { for (var name in all) __defProp(target, name, { get: all[name], enumerable: true }); };
var __copyProps = (to, from) => { if (from && typeof from === "object" || typeof from === "function") for (let key of __getOwnPropNames(from)) if (!__hasOwnProp.call(to, key)) __defProp(to, key, { get: () => from[key], enumerable: true }); return to; };
var __toCommonJS = (mod) => __copyProps(__defProp({}, "__esModule", { value: true }), mod);
var index_exports = {};
__export(index_exports, { default: () => HelloSlick });
module.exports = __toCommonJS(index_exports);
var import_slick = require("$slick");
const settings = {
  selectionColor: { type: "color", label: "Selection color", default: "#ec4899" },
  nickname: { type: "text", label: "Nickname", default: "Ally" },
  size: { type: "number", label: "Size", default: 3, min: 1, max: 10 },
  mode: { type: "select", label: "Mode", default: "a", options: [{ value: "a", label: "A" }, { value: "b", label: "B" }] },
};
class HelloSlick extends import_slick.SlickPlugin {
  static id = "HelloSlick";
  static pluginName = "Hello Slick";
  static description = "It changes the selection color.";
  static category = "appearance";
  static authors = "<@UALICE0001>";
  static settings = settings;
  static liveSettings = ["selectionColor"];
  static requiredAPIs = ["redux", "onMessageSendDelta", "addSendCheck"];
  starts = 0;
  start() {
    globalThis.__helloStarts = (globalThis.__helloStarts ?? 0) + 1;
    this.applyStyle();
    this.api.patchComponent("MessageSender", (Original) => (props) => React.createElement(Original, { ...props, hello: this.config.nickname }));
    this.api.redux.patchSlice("members", (id, member) => id !== "UALICE0001" || !member ? member : { ...member, profile: { ...member.profile, display_name: this.config.nickname } });
    this.api.onMessageSendDelta((delta) => {
      const ops = delta.ops.map((op) => typeof op.insert === "string" ? { ...op, insert: op.insert.replace(/teh/g, "the") } : op);
      return new delta.constructor(ops);
    });
    this.api.addSendCheck((blocks, ctx) => !JSON.stringify(blocks).includes("forbidden") && ctx.channelId !== "C0NOPE0001");
    void this.api.storage.set("started", { at: 1 });
    this.log("selection color acquired");
  }
  onSettingsChange(changed) {
    globalThis.__helloLive = changed;
    this.applyStyle();
  }
  applyStyle() {
    this.api.setStyle("::selection { background: " + this.config.selectionColor + "; }");
  }
  stop() { globalThis.__helloStopped = true; }
}
return module.exports.default;
});
`

// Its privileged half, in build.mjs's main format.
const helloMain = `// slick-main {"id":"HelloSlick"}
(globalThis.__slickMainPlugins ??= []).push((require) => {
var module = { exports: {} }, exports = module.exports;
const path = require("node:path");
module.exports = { default: {
  id: "HelloSlick",
  capabilities: ["net"],
  ready(ctx) { globalThis.__helloMainReady = true; return () => { globalThis.__helloMainReady = false; }; },
  rpc: {
    status(ctx, args) { return { enabled: ctx.settings.enabled, ext: path.extname("a/b.woff2"), echo: args[0] }; },
    async ping(ctx) { ctx.emit("pong", { n: 1 }); return true; },
  },
} };
return module.exports.default;
});
`

func TestZeroCostWithoutEnabledPlugins(t *testing.T) {
	h := newHarness(t)
	if err := os.WriteFile(filepath.Join(h.s.Dir(), "plugins", "HelloSlick.js"), []byte(helloPlugin), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Taut: h.tt, Dir: h.s.Dir(), NoUpdates: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.StartEnabled(h.ctx())
	time.Sleep(100 * time.Millisecond)
	if h.tt.Started() || s.Started() {
		t.Fatal("a disabled plugin started the JS runtime")
	}
	if got := s.Settings(); len(got.Plugins) != 1 || got.Plugins[0].Enabled {
		t.Fatalf("settings %+v", got.Plugins)
	}
}

func testLifecycleSettingsAndAPIs(t *testing.T) {
	h := newHarness(t)
	if name := mustImport(t, h, helloPlugin); name != "Hello Slick" {
		t.Fatalf("name %q", name)
	}
	if h.tt.Started() == false {
		t.Fatal("import should evaluate the plugin")
	}
	info := h.plugin("HelloSlick")
	if info.Enabled || info.Running || info.CategoryLabel != "Look & feel" || len(info.Options) != 4 || info.Options[0].Key != "selectionColor" {
		t.Fatalf("info %+v", info)
	}
	if err := h.s.SetEnabled(h.ctx(), "HelloSlick", true); err != nil {
		t.Fatal(err)
	}
	info = h.plugin("HelloSlick")
	if !info.Running || info.StartError != "" {
		t.Fatalf("not running: %+v", info)
	}
	if css := h.ui.style("plugin:HelloSlick:default"); !strings.Contains(css, "#ec4899") {
		t.Fatalf("style %q", css)
	}
	st := h.state()
	if !has(st.Components, "MessageSender") || !has(st.Slices, "members") || st.Delta != 1 || st.SendChecks != 1 {
		t.Fatalf("registrations %+v", st)
	}
	// the members patch reaches the UI's member view
	eventually(t, 3*time.Second, "patched member", func() bool {
		m, ok := h.tt.MemberView(aliceID)
		return ok && m.DisplayName == "Ally"
	})
	// the Delta transform runs on sends
	out := h.tt.TransformSendBlocks(h.ctx(), json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"teh cat"}]}]}]`))
	if !strings.Contains(string(out), `"the cat`) {
		t.Fatalf("delta transform: %s", out)
	}
	// send checks see the blocks
	if ok := h.tt.SendCheck(h.ctx(), composerCtx(chGen, `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"forbidden word"}]}]}]`)); ok {
		t.Fatal("send check let a forbidden message through")
	}
	if ok := h.tt.SendCheck(h.ctx(), composerCtx(chGen, `[{"type":"rich_text","elements":[]}]`)); !ok {
		t.Fatal("send check blocked a fine message")
	}
	// live setting: same instance, onSettingsChange, new style
	if err := h.s.SetOption(h.ctx(), "HelloSlick", "selectionColor", "#00aa88"); err != nil {
		t.Fatal(err)
	}
	var starts float64
	var live []string
	h.jsInto(`return globalThis.__helloStarts`, &starts)
	h.jsInto(`return globalThis.__helloLive`, &live)
	if starts != 1 || len(live) != 1 || live[0] != "selectionColor" {
		t.Fatalf("live change: starts=%v live=%v", starts, live)
	}
	if css := h.ui.style("plugin:HelloSlick:default"); !strings.Contains(css, "#00aa88") {
		t.Fatalf("live style %q", css)
	}
	// coercion: out of range and wrong types
	if err := h.s.SetOption(h.ctx(), "HelloSlick", "size", 99); err != nil {
		t.Fatal(err)
	}
	if err := h.s.SetOption(h.ctx(), "HelloSlick", "mode", "zzz"); err != nil {
		t.Fatal(err)
	}
	opts := map[string]any{}
	for _, o := range h.plugin("HelloSlick").Options {
		opts[o.Key] = o.Value
	}
	if opts["size"] != 10.0 || opts["mode"] != "a" {
		t.Fatalf("coerced %v", opts)
	}
	// non-live setting restarts it
	// size restarted it; mode coerced back to its default changed nothing
	h.jsInto(`return globalThis.__helloStarts`, &starts)
	if starts != 2 {
		t.Fatalf("restarts: %v", starts)
	}
	// storage landed in Taut's data store under the plugin's namespace
	if v, ok := h.tt.DataRead("slick:plugin:HelloSlick", "started"); !ok || v != `{"at":1}` {
		t.Fatalf("storage %q %v", v, ok)
	}
	// its settings are in plugins.json, under Slick's prefix
	b, _ := os.ReadFile(filepath.Join(h.s.Dir(), "..", pluginconf.FileName))
	var file struct {
		Plugins map[string]map[string]any `json:"plugins"`
	}
	if json.Unmarshal(b, &file) != nil || file.Plugins["slick/HelloSlick"]["enabled"] != true || file.Plugins["slick/HelloSlick"]["selectionColor"] != "#00aa88" {
		t.Fatalf("plugins.json %s", b)
	}
	// and a plugin asking for Slick's own settings text gets them in Slick's format
	var bare struct {
		Plugins map[string]map[string]any `json:"plugins"`
	}
	if txt := h.s.settingsText(); json.Unmarshal([]byte(txt), &bare) != nil || bare.Plugins["HelloSlick"]["selectionColor"] != "#00aa88" {
		t.Fatalf("settings text %s", txt)
	}
	// an edit made outside Clack applies: off, and on again
	conf := h.tt.Config()
	for _, on := range []bool{false, true} {
		text := strings.Replace(conf.Text(), fmt.Sprintf(`"enabled": %v`, !on), fmt.Sprintf(`"enabled": %v`, on), 1)
		if err := os.WriteFile(conf.Path(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		h.s.ReloadConfig(h.ctx())
		if pl := h.s.Settings().Plugins[0]; pl.Enabled != on || pl.Running != on {
			t.Fatalf("after setting enabled %v by hand: on %v, running %v (%s)", on, pl.Enabled, pl.Running, conf.Text())
		}
	}
	// disable: everything it registered is gone, stop() ran
	if err := h.s.SetEnabled(h.ctx(), "HelloSlick", false); err != nil {
		t.Fatal(err)
	}
	st = h.state()
	if has(st.Components, "MessageSender") || has(st.Slices, "members") || st.Delta != 0 || st.SendChecks != 0 || hasPrefix(st.Styles, "plugin:HelloSlick") {
		t.Fatalf("left behind %+v", st)
	}
	if css := h.ui.style("plugin:HelloSlick"); css != "" {
		t.Fatalf("style left: %q", css)
	}
	var stopped bool
	h.jsInto(`return globalThis.__helloStopped === true`, &stopped)
	if !stopped {
		t.Fatal("stop() didn't run")
	}
}

func testRequiredAPIsAreEnforced(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, strings.Replace(helloPlugin, `static requiredAPIs = ["redux", "onMessageSendDelta", "addSendCheck"];`, `static requiredAPIs = [];`, 1))
	_ = h.s.SetEnabled(h.ctx(), "HelloSlick", true)
	info := h.plugin("HelloSlick")
	if info.Running || !strings.Contains(info.StartError, "Plugin must declare requiredAPIs: redux") {
		t.Fatalf("%+v", info)
	}
	// it registered patchComponent before throwing: torn down
	if st := h.state(); has(st.Components, "MessageSender") {
		t.Fatal("a failed start left its patch")
	}
}

func testMainHalf(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, helloPlugin)
	if _, err := h.s.Import(h.ctx(), []byte(helloMain)); err != nil {
		t.Fatal(err)
	}
	info := h.plugin("HelloSlick")
	if !info.HasMain || len(info.Capabilities) != 1 || info.Capabilities[0] != "net" {
		t.Fatalf("%+v", info)
	}
	if err := h.s.SetEnabled(h.ctx(), "HelloSlick", true); err != nil {
		t.Fatal(err)
	}
	var r struct {
		Status struct {
			Enabled bool   `json:"enabled"`
			Ext     string `json:"ext"`
			Echo    string `json:"echo"`
		} `json:"status"`
		Pong   any    `json:"pong"`
		Ready  bool   `json:"ready"`
		Denied string `json:"denied"`
	}
	h.jsInto(`
		// what the renderer's api.main.call / api.main.on do
		const status = await S.callMain('HelloSlick', 'status', ['x'])
		let pong
		const off = S.onMain('HelloSlick', 'pong', (v) => (pong = v))
		await S.callMain('HelloSlick', 'ping', [])
		await new Promise((r) => setTimeout(r, 10))
		off()
		let denied = ''
		try { await S.callMain('HelloSlick', 'nope', []) } catch (e) { denied = e.message }
		return { status, pong, ready: globalThis.__helloMainReady === true, denied }`, &r)
	if !r.Status.Enabled || r.Status.Ext != ".woff2" || r.Status.Echo != "x" || r.Pong == nil || !r.Ready || !strings.Contains(r.Denied, "unknown method: HelloSlick.nope") {
		t.Fatalf("%+v", r)
	}
	_ = h.s.SetEnabled(h.ctx(), "HelloSlick", false)
	var ready bool
	h.jsInto(`return globalThis.__helloMainReady === true`, &ready)
	if ready {
		t.Fatal("main half not disposed")
	}
}

// A renderer and main half that use the rpc sender the way StreamerMode
// (once), ChatTabs (getURL, on/removeListener before-input-event) and
// InstalledApps (session.fetch) do.
const senderPlugin = `// slick-plugin {"id":"SenderProbe","name":"Sender Probe","description":"test"}
(globalThis.__slickPlugins ??= []).push((require) => {
const { SlickPlugin } = require("$slick");
class SenderProbe extends SlickPlugin {
  static id = "SenderProbe";
  static pluginName = "Sender Probe";
  static description = "test";
  start() {}
}
return SenderProbe;
});
`

const senderMain = `// slick-main {"id":"SenderProbe"}
(globalThis.__slickMainPlugins ??= []).push((require) => {
let hooked;
return {
  id: "SenderProbe",
  capabilities: [],
  rpc: {
    async probe(ctx, args, sender) {
      let gone = false;
      sender.once("destroyed", () => (gone = true));
      hooked = (event, input) => {
        if (input.type === "keyDown" && input.control && input.key === "w") { event.preventDefault(); ctx.emitTo(sender, "close-tab"); }
      };
      sender.on("before-input-event", hooked);
      const res = await sender.session.fetch("https://example.test/page?x=1", { credentials: "include", signal: AbortSignal.timeout(15000) });
      return { id: sender.id, url: sender.getURL(), ok: res.ok, status: res.status, body: await res.text(), gone, destroyed: sender.isDestroyed() };
    },
    unhook(ctx, args, sender) { sender.removeListener("before-input-event", hooked); },
  },
};
});
`

func testMainHalfSender(t *testing.T) {
	h := newHarness(t)
	h.answer("https://example.test/page", `{"page":1}`)
	mustImport(t, h, senderPlugin)
	if _, err := h.s.Import(h.ctx(), []byte(senderMain)); err != nil {
		t.Fatal(err)
	}
	if err := h.s.SetEnabled(h.ctx(), "SenderProbe", true); err != nil {
		t.Fatal(err)
	}
	h.s.SetRoute(teamID, chGen, "")
	eventually(t, 3*time.Second, "route", func() bool { return h.jsBool(`return location.pathname.endsWith('/` + chGen + `')`) })
	var r struct {
		Probe struct {
			ID        int    `json:"id"`
			URL       string `json:"url"`
			OK        bool   `json:"ok"`
			Status    int    `json:"status"`
			Body      string `json:"body"`
			Gone      bool   `json:"gone"`
			Destroyed bool   `json:"destroyed"`
		} `json:"probe"`
		Hooked   bool `json:"hooked"`
		Closed   int  `json:"closed"`
		Unhooked bool `json:"unhooked"`
		Other    bool `json:"other"`
	}
	h.jsInto(`
		const probe = await S.callMain('SenderProbe', 'probe', [])
		let closed = 0
		const off = S.onMain('SenderProbe', 'close-tab', () => closed++)
		const key = (k) => window.dispatchEvent(new KeyboardEvent('keydown', { key: k, ctrlKey: true, cancelable: true }))
		const hooked = !key('w')
		const other = !key('q')
		await new Promise((r) => setTimeout(r, 10))
		await S.callMain('SenderProbe', 'unhook', [])
		const unhooked = key('w')
		await new Promise((r) => setTimeout(r, 10))
		off()
		return { probe, hooked, closed, unhooked, other }`, &r)
	p := r.Probe
	if p.ID != 1 || p.URL != "https://app.slack.com/client/"+teamID+"/"+chGen || !p.OK || p.Status != 200 || p.Body != `{"page":1}` || p.Gone || p.Destroyed {
		t.Fatalf("probe %+v", p)
	}
	if !r.Hooked || r.Other || r.Closed != 1 || !r.Unhooked {
		t.Fatalf("before-input-event: %+v", r)
	}
	h.fetchMu.Lock()
	defer h.fetchMu.Unlock()
	if len(h.cookied) > 0 {
		t.Fatalf("session.fetch sent a cookie: %v", h.cookied)
	}
}

func testThemesAndUserCSS(t *testing.T) {
	h := newHarness(t)
	_ = os.MkdirAll(filepath.Join(h.s.Dir(), "themes"), 0o700)
	_ = os.WriteFile(filepath.Join(h.s.Dir(), "themes", "nord.json"), []byte(`{"name":"Nord","mode":"dark","palette":{"aubergine":{"0":"1,2,3"}},"vars":{"--dt_color-base-pry":"#2e3440"},"css":[".x{color:red}"]}`), 0o600)
	s, err := New(Options{Taut: h.tt, Dir: h.s.Dir(), NoAutoStart: true, NoUpdates: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetTheme("nord"); err != nil {
		t.Fatal(err)
	}
	if css := h.ui.style("slick:theme"); css != "" {
		t.Fatalf("dark-only theme applied in light mode: %q", css)
	}
	s.SetDark(true)
	css := h.ui.style("slick:theme")
	if !strings.Contains(css, "--dt_color-plt-aubergine-0:1,2,3 !important") || !strings.Contains(css, "--dt_color-base-pry:#2e3440 !important") || !strings.HasSuffix(css, ".x{color:red}") {
		t.Fatalf("theme css %q", css)
	}
	id, err := s.ImportTheme([]byte(`{"vars":{"--a":"b"}}`), "Mine.json")
	if err != nil || !strings.HasPrefix(id, "imported:") {
		t.Fatalf("import %q %v", id, err)
	}
	// importing selects it (Slick's configStore.importTheme sets config.theme)
	if css := h.ui.style("slick:theme"); !strings.Contains(css, "--a:b !important") {
		t.Fatalf("imported theme not applied: %q", css)
	}
	if sel := selectedTheme(s); sel != id {
		t.Fatalf("selected %q, want %q", sel, id)
	}
	_ = s.SetUserCSS("body{zoom:2}")
	if h.ui.style("slick:user") != "body{zoom:2}" {
		t.Fatal("user css")
	}
	cards := s.Settings().Themes
	if cards[0].ID != "" || cards[len(cards)-1].ID != "custom" || len(cards) != 4 {
		t.Fatalf("cards %+v", cards)
	}
	if h.tt.Started() {
		t.Fatal("themes started JS")
	}
	if _, err := s.ImportTheme([]byte(`{"name":"x"}`), "x.json"); err == nil {
		t.Fatal("a theme with no fields was accepted")
	}
}

// Slick installs the theme, then user.css, so custom CSS beats the theme's
// !important rules. In Clack a dark-only theme only appears once SetDark(true)
// comes, after New already installed user.css; it must still land first.
func testThemeBeforeUserCSS(t *testing.T) {
	h := newHarness(t)
	_ = os.MkdirAll(filepath.Join(h.s.Dir(), "themes"), 0o700)
	_ = os.WriteFile(filepath.Join(h.s.Dir(), "themes", "nord.json"), []byte(`{"mode":"dark","css":[".c-menu{background:#3b4252 !important}"]}`), 0o600)
	_ = os.WriteFile(filepath.Join(h.s.Dir(), "user.css"), []byte(".c-menu{background:red !important}"), 0o600)
	_ = os.WriteFile(filepath.Join(h.s.Dir(), "settings.json"), []byte(`{"theme":"nord","plugins":{}}`), 0o600)
	s, err := New(Options{Taut: h.tt, Dir: h.s.Dir(), NoAutoStart: true, NoUpdates: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if h.ui.style("slick:user") == "" || h.ui.style("slick:theme") != "" {
		t.Fatalf("light mode: theme %q user %q", h.ui.style("slick:theme"), h.ui.style("slick:user"))
	}
	s.SetDark(true)
	if !h.ui.before("slick:theme", "slick:user") {
		t.Fatalf("theme isn't before user.css: %v", h.ui.order)
	}
	// light → dark again, and switching themes, keep the order
	s.SetDark(false)
	s.SetDark(true)
	_ = s.SetTheme("custom")
	_ = s.SetTheme("nord")
	if !h.ui.before("slick:theme", "slick:user") {
		t.Fatalf("theme isn't before user.css after toggles: %v", h.ui.order)
	}
}

func testLocalConfigAndRoute(t *testing.T) {
	h := newHarness(t)
	h.s.SetRoute(teamID, chGen, "")
	var r struct {
		Team    string `json:"team"`
		User    string `json:"user"`
		Channel string `json:"channel"`
	}
	eventually(t, 3*time.Second, "route", func() bool {
		h.jsInto(`
			const lc = JSON.parse(localStorage.getItem('localConfig_v2') || '{}')
			const t = lc.teams?.[lc.lastActiveTeamId]
			return { team: t?.id, user: t?.user_id, channel: location.pathname.match(/^\/client\/[^/]+\/([CDG][A-Z0-9]+)/)?.[1] ?? '' }`, &r)
		return r.Channel == chGen
	})
	if r.Team != teamID || r.User != selfID {
		t.Fatalf("%+v", r)
	}
	localStorage := ""
	h.jsInto(`localStorage.setItem('localConfig_v2', 'x'); return localStorage.getItem('localConfig_v2')`, &localStorage)
	if localStorage == "x" {
		t.Fatal("localConfig_v2 is writable")
	}
}

func testSchemaCoercion(t *testing.T) {
	var sc Schema
	if err := json.Unmarshal([]byte(`{"b":{"type":"boolean","label":"B","default":true},"n":{"type":"number","label":"N","default":5,"min":0,"max":9},"names":{"type":"names","label":"x","default":{}},"sched":{"type":"schedule","label":"s","default":[],"statuses":[{"value":"away","label":"Away"}]},"enabled":{"type":"boolean","label":"no","default":true}}`), &sc); err != nil {
		t.Fatal(err)
	}
	if strings.Join(sc.Keys, ",") != "b,n,names,sched" {
		t.Fatalf("keys %v", sc.Keys)
	}
	got := sc.resolve(false, map[string]any{"b": "yes", "n": "12", "names": map[string]any{"UALICE0001": "Ally", "bad": "x"}, "sched": []any{map[string]any{"days": []any{5.0, 1.0, 1.0, 9.0}, "start": "09:00", "end": "17:00", "status": "nope"}}, "enabled": true})
	b, _ := json.Marshal(got)
	want := `{"b":false,"enabled":true,"n":9,"names":{"UALICE0001":"Ally"},"sched":[{"days":[1,5],"end":"17:00","start":"09:00","status":"away"}]}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}

// A select's retired value reads as the option that lists it in aliases
// (Slick #575), and an unknown one as the default.
func testSelectAliases(t *testing.T) {
	var sc Schema
	if err := json.Unmarshal([]byte(`{"layout":{"type":"select","label":"Layout","default":"a","options":[{"value":"a","label":"A"},{"value":"b","label":"B","aliases":["old-b","older-b"]}]}}`), &sc); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(sc) // as the metadata cache keeps it
	if err != nil {
		t.Fatal(err)
	}
	var cached Schema
	if err := json.Unmarshal(b, &cached); err != nil {
		t.Fatal(err)
	}
	for stored, want := range map[string]string{"a": "a", "b": "b", "old-b": "b", "older-b": "b", "gone": "a", "": "a"} {
		if got := cached.resolve(false, map[string]any{"layout": stored})["layout"]; got != want {
			t.Errorf("%q reads as %v, want %q", stored, got, want)
		}
	}
}

// api.patchExport (Slick's hookExport): it wraps Slack's function for
// callers that already hold it, the newest wrapper outermost, and stops
// with the plugin. A name Clack has no function for doesn't stop the start.
func testPatchExport(t *testing.T) {
	h := newHarness(t)
	for _, id := range []string{"ExportA", "ExportB"} {
		mustImport(t, h, probePlugin(id, `{}`, fmt.Sprintf(`
	this.api.patchExport("canEditMessage", (original) => (state, user, message) => {
		(globalThis.__order ??= []).push(%q);
		return message?.user === "UALT000001" || original(state, user, message);
	});
	this.api.patchExport("isBackDisabledForMainWindow", (original) => (state) => original(state));
	this.api.patchExport("someLaterSlackExport", (original) => original);`, id)))
	}
	h.jsString(`globalThis.__held = T.getExport((e) => e?.name === "canEditMessage"); return ""`)
	can := func(author string) bool {
		return h.jsBool(fmt.Sprintf(`return __held({}, "UME0000001", { ts: "1.0", user: %q })`, author))
	}
	if !can("UME0000001") || can("UALT000001") {
		t.Fatal("unpatched canEditMessage: want your own message only")
	}
	for _, id := range []string{"ExportA", "ExportB"} {
		if err := h.s.SetEnabled(h.ctx(), id, true); err != nil {
			t.Fatal(err)
		}
		if p := h.plugin(id); !p.Running || p.StartError != "" {
			t.Fatalf("%s: running %v, error %q", id, p.Running, p.StartError)
		}
	}
	if !can("UME0000001") || can("UBOB000001") {
		t.Error("the wrappers didn't pass through to Slack's function")
	}
	if got := h.jsString(`globalThis.__order = []; __held({}, "UME0000001", { ts: "1.0", user: "UBOB000001" }); return __order.join()`); got != "ExportB,ExportA" {
		t.Errorf("wrappers ran %q, want the newest first", got)
	}
	if !can("UALT000001") {
		t.Error("the patch doesn't reach a function taken before it")
	}
	for _, id := range []string{"ExportB", "ExportA"} {
		if err := h.s.SetEnabled(h.ctx(), id, false); err != nil {
			t.Fatal(err)
		}
	}
	if can("UALT000001") || len(h.state().ExportHooks) != 0 {
		t.Errorf("left behind after stop: %v", h.state().ExportHooks)
	}
}

// A main half in the shape of Slick #575's: it takes powerMonitor and
// globalShortcut from electron, createRequire from node:module for a native
// addon, finds its pop-outs by window name, and has a popup hook. It starts,
// and each part says what Clack doesn't have.
func testMainHalfWithNativeAddon(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, probePlugin("AddonProbe", `{}`, ""))
	mustImport(t, h, probeMain("AddonProbe", `["media"]`, `
  ready(ctx) {
    const { powerMonitor } = require("electron");
    const lock = () => ctx.emit("lock");
    powerMonitor.on("lock-screen", lock);
    globalThis.__locks = () => powerMonitor.listenerCount("lock-screen");
    return () => powerMonitor.off("lock-screen", lock);
  },
  window(ctx, window) { globalThis.__frame = window.webContents.mainFrame.name; },
  popup() { return { frame: false }; },
  rpc: {
    probe(ctx, args, sender) {
      const { BrowserWindow, globalShortcut } = require("electron");
      const { createRequire } = require("node:module");
      const popout = BrowserWindow.getAllWindows().find((w) => {
        const { mainFrame, opener } = w.webContents;
        return mainFrame.name === "slick-probe" && opener?.processId === sender.mainFrame.processId;
      });
      let addon = "loaded";
      try { createRequire("file:///slick/main.js")("/slick/Probe.node") } catch (e) { addon = e.message }
      return {
        addon, popout: !!popout, frame: globalThis.__frame,
        path: createRequire("file:///slick/main.js")("node:path").basename("/a/b.txt"),
        registered: globalShortcut.register("Alt+Shift+M", () => {}),
        major: Number(require("node:process").getSystemVersion().split(".")[0]),
      };
    },
  }`))
	if err := h.s.SetEnabled(h.ctx(), "AddonProbe", true); err != nil {
		t.Fatal(err)
	}
	if p := h.plugin("AddonProbe"); !p.Running || mainErrorOf(p) != "" {
		t.Fatalf("running %v, main error %q", p.Running, mainErrorOf(p))
	}
	var r struct {
		Addon      string  `json:"addon"`
		Popout     bool    `json:"popout"`
		Frame      *string `json:"frame"`
		Path       string  `json:"path"`
		Registered bool    `json:"registered"`
		Major      int     `json:"major"`
	}
	h.jsInto(`return await S.callMain("AddonProbe", "probe", [])`, &r)
	if !strings.Contains(r.Addon, "native addons can't load in Clack") || r.Popout || r.Frame == nil || *r.Frame != "" || r.Path != "b.txt" || r.Registered || r.Major != 0 {
		t.Errorf("probe %+v (frame %v)", r, r.Frame)
	}
	if !h.jsBool(`return __locks() === 1`) {
		t.Error("the lock listener wasn't kept")
	}
	if err := h.s.SetEnabled(h.ctx(), "AddonProbe", false); err != nil {
		t.Fatal(err)
	}
	if !h.jsBool(`return __locks() === 0`) {
		t.Error("the lock listener outlived the plugin")
	}
}

func composerCtx(ch, blocks string) taut.ComposerContext {
	return taut.ComposerContext{Kind: "channel", ChannelID: ch, Blocks: json.RawMessage(blocks)}
}

func mustImport(t *testing.T, h *harness, code string) string {
	t.Helper()
	name, err := h.s.Import(h.ctx(), []byte(code))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	return name
}

func selectedTheme(s *Slick) string {
	for _, c := range s.Settings().Themes {
		if c.Selected {
			return c.ID
		}
	}
	return ""
}

// Slick's isThemeJson / parseThemeJson / themeToCss on the edge cases:
// a present-but-null field is rejected, numbers print like String(n), and
// the file name loses .json in any case.
func testThemeValidation(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"vars":{"--a":"b"}}`:                     true,
		`{"vars":{"--a":1}}`:                       true,
		`{"palette":{}}`:                           true,
		`{"css":"x{}"}`:                            true,
		`{"css":["x{}","y{}"]}`:                    true,
		`{"palette":null}`:                         false,
		`{"palette":{"aubergine":null}}`:           false,
		`{"sidebar":null}`:                         false,
		`{"vars":null}`:                            false,
		`{"vars":[]}`:                              false,
		`{"css":null}`:                             false,
		`{"css":["x{}",1]}`:                        false,
		`{"vars":{"--a":"b"},"mode":null}`:         false,
		`{"vars":{"--a":"b"},"mode":"dim"}`:        false,
		`{"vars":{"--a":"b"},"name":null}`:         false,
		`{"vars":{"--a":"b"},"description":false}`: false,
		`{"name":"only a name"}`:                   false,
		`null`:                                     false,
		`[]`:                                       false,
	} {
		if got := validTheme(json.RawMessage(raw)); got != want {
			t.Errorf("validTheme(%s) = %v, want %v", raw, got, want)
		}
	}
	var th Theme
	_ = json.Unmarshal([]byte(`{"vars":{"--n":1000000,"--f":0.5,"--big":1e21,"--tiny":1.5e-7,"--neg":-12.25}}`), &th)
	css := themeCSS(th)
	for _, d := range []string{"--n:1000000 !important", "--f:0.5 !important", "--big:1e+21 !important", "--tiny:1.5e-7 !important", "--neg:-12.25 !important"} {
		if !strings.Contains(css, d) {
			t.Errorf("no %q in %q", d, css)
		}
	}
	for file, want := range map[string]string{"Mine.Json": "Mine", "a.JSON": "a", "b.json": "b", "c.txt": "c.txt", ".json": "Imported theme"} {
		raw, err := ParseTheme([]byte(`{"vars":{"--a":"b"}}`), file)
		var m struct {
			Name string `json:"name"`
		}
		if err != nil || json.Unmarshal(raw, &m) != nil || m.Name != want {
			t.Errorf("ParseTheme(%q) name %q, want %q (%v)", file, m.Name, want, err)
		}
	}
}

// reduxPlugin hands its scoped this.api.redux to the test.
const reduxPlugin = `// slick-plugin {"id":"ReduxProbe","name":"Redux Probe","description":"test"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class ReduxProbe extends import_slick.SlickPlugin {
  static id = "ReduxProbe";
  static pluginName = "Redux Probe";
  static description = "test";
  static requiredAPIs = ["redux"];
  start() { globalThis.__probeRedux = this.api.redux; }
  stop() {}
}
return ReduxProbe;
});
`

// Slick's redux.ts (THUNK_WAIT_MS): dispatching a thunk Slack never defines
// rejects after 30 s instead of hanging. Clack defines every thunk it has
// when its runtime starts, so one it doesn't have rejects at once, with
// Slick's error (ChatTabs' tab bar sat locked for the 30 s; QuickJoin's
// joinCodeChannel fallback stuck on "Joining…"). navigate is Clack's now.
func testDispatchThunkTimesOutLikeSlick(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, reduxPlugin)
	if err := h.s.SetEnabled(h.ctx(), "ReduxProbe", true); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Default  int
		Dispatch string
		Wait     string
		Ms       int
		Known    string
		Navigate string
	}
	h.jsInto(`
		const r = globalThis.__probeRedux
		const out = { Default: S.thunkWaitMs }
		const t0 = Date.now()
		try { await r.dispatchThunk('joinCodeChannel', { channelId: 'C1' }); out.Dispatch = 'resolved' } catch (e) { out.Dispatch = e.message }
		try { await r.waitForThunkCreator('openInSlackbotView'); out.Wait = 'resolved' } catch (e) { out.Wait = e.message }
		out.Ms = Date.now() - t0
		out.Known = typeof (await r.waitForThunkCreator('joinChannel'))
		out.Navigate = typeof (await r.waitForThunkCreator('navigate'))
		return out`, &got)
	if got.Default != 30000 {
		t.Errorf("default wait %d ms, Slick's is 30000", got.Default)
	}
	// a thunk Clack doesn't define fails at once, saying so (Slick's
	// "timed out" is for a wait that ran out)
	if got.Dispatch != "[slick] Clack has no Slack thunk joinCodeChannel" {
		t.Errorf("dispatchThunk: %q", got.Dispatch)
	}
	if got.Wait != "[slick] Clack has no Slack thunk openInSlackbotView" {
		t.Errorf("waitForThunkCreator: %q", got.Wait)
	}
	if got.Ms > 2000 {
		t.Errorf("an unknown thunk took %d ms to reject: it waited", got.Ms)
	}
	if got.Known != "function" || got.Navigate != "function" {
		t.Errorf("known %q, navigate %q", got.Known, got.Navigate)
	}
}

// A delayed start may settle after a disable and re-enable. The first
// instance must stop exactly once, and its replacement must remain stoppable.
func testLateStartDoesNotStopReplacement(t *testing.T) {
	h := newHarness(t)
	var got []string
	h.jsInto(`
 const results = []
 for (const host of [T, S]) {
   for (const fail of [false, true]) {
     const id = 'LateStart'
     const code = "class extends Base { static id = 'LateStart'; static defaultConfig = {enabled:false}; start(){ return globalThis.onLateStart(this) } stop(){ globalThis.onLateStop(this) } }"
     if (host === T) T.load(code.replace('extends Base', 'extends globalThis.TautPlugin'))
     else S.load("globalThis.__slickPlugins.push(require => { const Base = require('$slick').SlickPlugin; return " + code + " })")
     let release, entered
     const started = new Promise(resolve => entered = resolve)
     const gate = new Promise(resolve => release = resolve)
     let first
     globalThis.onLateStart = async instance => {
       if (first) return
       first = instance
       entered()
       await gate
       if (fail) throw Error('late failure')
     }
     globalThis.onLateStop = instance => results.push(instance === first ? 'first' : 'second')
     const pending = host.start(id, {})
     await Promise.race([started, pending.then(err => { throw Error(err || 'missing start') })])
     await host.stop(id)
     const err = await host.start(id, {})
     if (err) throw Error(err)
     release()
     await pending
     results.push('settled')
     await host.unload(id)
     delete globalThis.onLateStart
     delete globalThis.onLateStop
   }
 }
 return results`, &got)
	if len(got) != 12 {
		t.Fatalf("unexpected lifecycle events %v", got)
	}
	for i, event := range got {
		if event != []string{"first", "settled", "second"}[i%3] {
			t.Fatalf("unexpected lifecycle events %v", got)
		}
	}
}

func testLateStopKeepsSlickReplacement(t *testing.T) {
	h := newHarness(t)
	var got int
	h.jsInto(`
 const id = 'LateStop'
 let count = 0
 const load = () => S.load("globalThis.__slickPlugins.push(require => { const Base = require('$slick').SlickPlugin; return class extends Base {static id='LateStop'; static defaultConfig={enabled:false}; start(){globalThis.onStartLate()} stop(){return globalThis.onStopLate()} } })")
 for (const reload of [false,true]) {
   for (const unload of [false,true]) {
     let release
     const gate = new Promise(resolve => release = resolve)
     let starts = 0, stops = 0
     globalThis.onStartLate = () => starts++
     globalThis.onStopLate = () => ++stops === 1 ? gate : null
     const start = async () => { const err = await S.start(id, {}); if (err) throw Error(err) }
     load()
     await start()
     const pending = unload ? S.unload(id) : start()
     if (reload) load()
     await start()
     release()
     await pending
     await S.unload(id)
     if (starts !== 2 || stops !== 2) throw Error('unexpected lifecycle ' + starts + '/' + stops)
     count++
   }
 }
 delete globalThis.onStartLate
 delete globalThis.onStopLate
 return count`, &got)
	if got != 4 {
		t.Fatalf("completed %d replacement cases", got)
	}
}

func testFailedSettingsEditDoesNotLeakIntoNextSave(t *testing.T) {
	dir := t.TempDir()
	path, confPath := filepath.Join(dir, "settings.json"), filepath.Join(dir, pluginconf.FileName)
	c, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	s := &Slick{dir: dir, cfg: c, conf: openPluginStore(dir), plugins: map[string]*plugin{"p": {}}}
	defer s.conf.Close()
	if err := s.store("p", "enabled", true); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(confPath); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, confPath} { // a folder can't be replaced by a file
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if s.store("p", "enabled", false) == nil || s.SetTheme("nord") == nil || s.SetWorkspaces(t.Context(), "p", []string{}) == nil {
		t.Fatal("expected write failures")
	}
	s.mu.Lock()
	on := s.storedLocked("p")["enabled"]
	s.mu.Unlock()
	if s.cfg.Theme != "" || on != true || s.cfg.workspaces("p") != nil {
		t.Fatal("failed edits changed active settings")
	}
	for _, p := range []string{path, confPath} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(confPath, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.store("p", "another", true); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(confPath)
	if err != nil || !strings.Contains(string(b), `"another": true`) || !strings.Contains(string(b), `"enabled": true`) {
		t.Fatalf("saved %s (%v)", b, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatalf("temporary settings files left behind: %v (%v)", files, err)
	}
}

// SelfCare's main half (Slick main), in its shape: during a break it
// clears the app badge (app.getBadgeCount / setBadgeCount) and mutes the
// Slack window (webContents isAudioMuted / setAudioMuted). Clack's
// electron shim had neither, so its ready threw after it had added its
// notification filter, which then outlived the plugin. A main half's
// filters go with it however it ends: a ready that throws, a stop, a
// disposer that forgot them.
func TestMainHalfBreakHooks(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, probePlugin("BreakProbe", `{}`, ""))
	mustImport(t, h, probeMain("BreakProbe", `["notifications"]`, `
  async ready(ctx) {
    const { app } = require("electron");
    const remove = ctx.notifications.filter(() => true);
    app.setBadgeCount(app.getBadgeCount()); // SelfCare's silenceAttention as it starts
    if (globalThis.__breakFails) throw new Error("ready failed after adding its filter");
    return globalThis.__breakForgets ? undefined : remove;
  },
  window(ctx, window) { globalThis.__breakWindow = window.webContents; },
  rpc: {
    begin() {
      const { app } = require("electron");
      const c = globalThis.__breakWindow;
      app.setBadgeCount(5);
      const count = app.getBadgeCount();
      app.setBadgeCount(0);
      const was = c.isAudioMuted();
      c.setAudioMuted(true);
      return { count, cleared: app.getBadgeCount(), was, muted: c.isAudioMuted() };
    },
  }`))
	enable := func(on bool) {
		t.Helper()
		if err := h.s.SetEnabled(h.ctx(), "BreakProbe", on); err != nil {
			t.Fatal(err)
		}
	}
	info := func() PluginInfo {
		t.Helper()
		for _, p := range h.s.Settings().Plugins {
			if p.ID == "BreakProbe" {
				return p
			}
		}
		t.Fatal("BreakProbe isn't installed")
		return PluginInfo{}
	}

	// a ready that throws after adding its filter leaves none behind, and
	// Preferences says the privileged half didn't start
	h.jsString(`globalThis.__breakFails = true; return ""`)
	enable(true)
	if p := info(); !p.Running || mainErrorOf(p) == "" {
		t.Errorf("a failed ready: running %v, main error %q", p.Running, mainErrorOf(p))
	}
	if st := h.state(); st.NotifyFilters != 0 || slices.Contains(st.Mains, "BreakProbe") {
		t.Errorf("a failed ready left %d notification filters (mains %v)", st.NotifyFilters, st.Mains)
	}
	enable(false)

	// a break: the badge and the window's mute answer as Electron's do
	h.jsString(`globalThis.__breakFails = false; return ""`)
	enable(true)
	if p := info(); mainErrorOf(p) != "" {
		t.Fatalf("main error %q", mainErrorOf(p))
	}
	if st := h.state(); st.NotifyFilters != 1 || !slices.Contains(st.Mains, "BreakProbe") {
		t.Fatalf("running: %d notification filters, mains %v", st.NotifyFilters, st.Mains)
	}
	var r struct {
		Count   int  `json:"count"`
		Cleared int  `json:"cleared"`
		Was     bool `json:"was"`
		Muted   bool `json:"muted"`
	}
	h.jsInto(`return await S.callMain("BreakProbe", "begin", [])`, &r)
	if r.Count != 5 || r.Cleared != 0 || r.Was || !r.Muted {
		t.Errorf("break %+v: want the count kept and cleared, the window muted", r)
	}
	enable(false)
	if st := h.state(); st.NotifyFilters != 0 {
		t.Errorf("stopped: %d notification filters", st.NotifyFilters)
	}

	// a disposer that doesn't remove its filter: stopping drops it anyway
	h.jsString(`globalThis.__breakForgets = true; return ""`)
	enable(true)
	if st := h.state(); st.NotifyFilters != 1 {
		t.Fatalf("running: %d notification filters", st.NotifyFilters)
	}
	enable(false)
	if st := h.state(); st.NotifyFilters != 0 {
		t.Errorf("stopped with a forgetful disposer: %d notification filters", st.NotifyFilters)
	}
}

// A ready callback can finish after a stop. Its hooks must be removed
// immediately and its late registrations must not affect the next run.
func testMainStopDuringReady(t *testing.T) {
	h := newHarness(t)
	var got []int
	h.jsInto(`
 S.loadMain('globalThis.__slickMainPlugins.push(() => ({ id: "Pending", capabilities: ["notifications"], ready: ctx => globalThis.startPending(ctx) }))')
 let release, entered, stale
 let disposed = 0
 const started = new Promise(resolve => entered = resolve)
 const gate = new Promise(resolve => release = resolve)
 globalThis.startPending = async ctx => {
   ctx.notifications.filter(() => true)
   if (!stale) {
     stale = ctx
     entered()
     await gate
     ctx.notifications.filter(() => false)
   }
   return () => { disposed++ }
 }
 const count = () => S.introspect().notificationFilters
 const pending = S.startMain('Pending', {})
 await Promise.race([started, pending.then(err => { throw Error(err || 'missing ready') })])
 const results = [count()]
 await S.stopMain('Pending')
 results.push(count())
 await S.startMain('Pending', {})
 release()
 await pending
 results.push(count(), disposed)
 await S.stopMain('Pending')
 stale.notifications.filter(() => false)
 results.push(count(), disposed)
 return results`, &got)
	if !slices.Equal(got, []int{1, 0, 1, 1, 0, 2}) {
		t.Fatalf("filters and disposer counts %v", got)
	}
}

// Per-plugin behaviour checks for the acceptance suite: each proves the
// plugin does its thing through the same Go API the UI uses (patched
// renders, Redux views, thunk routing, send transforms and checks, styles).

func richText(text string) json.RawMessage {
	b, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "elements": []any{
		map[string]any{"type": "rich_text_section", "elements": []any{map[string]any{"type": "text", "text": text}}},
	}}})
	return b
}

func init() {
	enableWith["Nicknames"] = map[string]any{"names": map[string]any{aliceID: "Ally Nick"}}
	enableWith["Censorship"] = map[string]any{"terms": "job, employment"}

	before["ClearURLs"] = func(h *harness) {
		h.answer("https://raw.githubusercontent.com/ClearURLs/Rules/", `{"providers":{"globalRules":{"urlPattern":".*","rules":["utm_[a-z]+"],"rawRules":[],"exceptions":[],"redirections":[]}}}`)
	}

	checks["IgnoreTime"] = func(t *testing.T, h *harness) {
		if h.ui.style("plugin:IgnoreTime:ignore-time") == "" {
			t.Fatal("no stylesheet")
		}
	}
	// the header's count is users/counts' (Slack's membershipCounts holds
	// nothing until it answers)
	before["HumanCount"] = func(h *harness) {
		h.app.C.EdgeURL = h.api.srv.URL + "/api/edge/"
		h.api.set("edge/"+entID+"/users/counts", map[string]any{"ok": true, "counts": map[string]any{"people": 1300, "guests": 0}})
	}
	checks["HumanCount"] = func(t *testing.T, h *harness) {
		if _, err := h.app.History(h.ctx(), chGen, ""); err != nil {
			t.Fatal(err)
		}
		eventually(t, 5*time.Second, "#general's users/counts", func() bool { _, ok := h.app.MemberCountCached(chGen); return ok })
		n := findNative(h.render(1, "BaseAvatarStack", map[string]any{"channelId": chGen, "memberCount": 5}), "BaseAvatarStack")
		if n == nil {
			t.Fatal("no native BaseAvatarStack")
		}
		if p, _ := n["p"].(map[string]any); p["memberCount"] == float64(5) {
			t.Errorf("memberCount unchanged: %v", p)
		}
	}
	checks["Censorship"] = func(t *testing.T, h *harness) {
		var text string
		eventually(t, 3*time.Second, "censored view", func() bool {
			m, ok := h.tt.MessageView(chGen, "1700000001.000100")
			text = m.Text
			return ok
		})
		if strings.Contains(text, "job") || !strings.Contains(text, "fair") {
			t.Errorf("censored text %q", text)
		}
	}
	checks["Nicknames"] = func(t *testing.T, h *harness) {
		eventually(t, 3*time.Second, "nickname", func() bool {
			m, ok := h.tt.MemberView(aliceID)
			return ok && m.DisplayName == "Ally Nick"
		})
	}
	checks["SilentTyping"] = func(t *testing.T, h *harness) {
		type args struct {
			ChannelID string `json:"channelId"`
		}
		calls := 0
		native := func(ctx context.Context, a args) (any, error) { calls++; return nil, nil }
		if _, err := taut.Dispatch(h.ctx(), h.tt, "currentUserStartedTyping", args{chGen}, native); err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Errorf("typing went out while silenced")
		}
	}
	checks["NotShitMarkdown"] = func(t *testing.T, h *harness) {
		out := h.tt.TransformSendBlocks(h.ctx(), richText("say **hi** now"))
		if !strings.Contains(string(out), `"bold":true`) || strings.Contains(string(out), "**") {
			t.Errorf("not bolded: %s", out)
		}
	}
	// NeutralPronouns (in the Library since slick f6be3bd): he/she in a sent
	// message become they, and the verb after them agrees
	checks["NeutralPronouns"] = func(t *testing.T, h *harness) {
		out := string(h.tt.TransformSendBlocks(h.ctx(), richText("she is late and he was here")))
		if !strings.Contains(out, "they are late and they were here") {
			t.Errorf("not rewritten to they/them: %s", out)
		}
	}
	checks["ClearURLs"] = func(t *testing.T, h *harness) {
		in := richText("see https://example.com/page?utm_source=news&id=7")
		var out json.RawMessage
		eventually(t, 5*time.Second, "rules loaded", func() bool {
			out = h.tt.TransformSendBlocks(h.ctx(), in)
			return !strings.Contains(string(out), "utm_source")
		})
		if !strings.Contains(string(out), "id=7") {
			t.Errorf("cleaned too much: %s", out)
		}
		if !h.wasFetched("https://raw.githubusercontent.com/ClearURLs/Rules/") {
			t.Errorf("the main half didn't fetch the rules")
		}
		// a paste: the plugin patches Slack's composer clipboard when a
		// composer takes the focus (focusin), and the native paste goes
		// through it
		composerFocus(h.tt, "channel", true)
		eventually(t, 5*time.Second, "the composer clipboard patched", func() bool { return pasteClipboardOn(h.tt) })
		// the ops as the composer hands them over: Go's JSON (& < > escaped)
		goOps := func(ops ...map[string]any) json.RawMessage {
			b, err := json.Marshal(ops)
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		pasted := goOps(map[string]any{"insert": "see "},
			map[string]any{"insert": "https://example.com/page?utm_source=news&id=7", "attributes": map[string]any{"link": "https://example.com/page?utm_source=news&id=7"}},
			map[string]any{"insert": " or https://example.com/a?utm_medium=x&b=2\n"})
		got, changed := preparePaste(h.ctx(), h.tt, "channel", pasted, nil)
		if !changed || strings.Contains(string(got), "utm_") || !strings.Contains(string(got), "id=7") || !strings.Contains(string(got), "b=2") {
			t.Errorf("pasted %s (changed %v), want the links' tracking parameters gone", got, changed)
		}
		// a paste with nothing to clean comes back unchanged, & < > and all
		// (QuickJS writes them as they are: its bytes never equal Go's)
		left := goOps(map[string]any{"insert": "R&D: a<b> -> c && d, see https://example.com/?a=1&b=2\n"})
		if got, changed := preparePaste(h.ctx(), h.tt, "channel", left, nil); changed {
			t.Errorf("a paste with nothing to clean changed: %s", got)
		}
		// pasted into code, as it is (its isCode check)
		if got, changed := preparePaste(h.ctx(), h.tt, "channel", pasted, map[string]any{"code": true}); changed {
			t.Errorf("a paste into code changed: %s", got)
		}
	}
	checks["UserPronouns"] = func(t *testing.T, h *harness) {
		text := h.renderText(2, "ThreadSenderAndTimestampGeneric", map[string]any{"msg": map[string]any{"user": aliceID, "ts": "1700000001.000100", "channel": chGen}})
		if !strings.Contains(text, "she/her") {
			t.Errorf("no pronouns in %q", text)
		}
	}

	enableWith["OfficeHours"] = map[string]any{"schedule": []any{map[string]any{"days": []any{0, 1, 2, 3, 4, 5, 6}, "start": "00:00", "end": "23:59", "status": "invisible"}}}
	quiet["OfficeHours"] = "acts on a timer through userAPI"
	checks["OfficeHours"] = func(t *testing.T, h *harness) {
		eventually(t, 5*time.Second, "users.setPresence away", func() bool {
			for _, f := range h.api.called("users.setPresence") {
				if f.Get("presence") == "away" {
					return true
				}
			}
			return false
		})
	}
	quiet["oneko"] = "a DOM element and a document listener"
	checks["oneko"] = func(t *testing.T, h *harness) {
		if !h.jsBool(`return !!document.getElementById('oneko') && document.body.contains(document.getElementById('oneko'))`) {
			t.Fatal("no cat in the document")
		}
		if !h.tt.Bridge().WantsEvent("mousemove") {
			t.Error("the UI won't forward mousemove")
		}
	}
	checks["NoTrack"] = func(t *testing.T, h *harness) {
		var r struct {
			Blocked bool `json:"blocked"`
			Other   int  `json:"other"`
		}
		h.jsInto(`
			const blocked = await fetch('https://slackb.com/beacon/x').then(() => false, () => true)
			const other = await fetch('https://example.org/x').then((r) => r.status, () => -1)
			return { blocked, other }`, &r)
		if !r.Blocked || r.Other != 404 {
			t.Errorf("%+v", r)
		}
	}
	checks["ShutUpSlackbot"] = func(t *testing.T, h *harness) {
		type args struct {
			Title   string `json:"title"`
			Message string `json:"message"`
		}
		shown := 0
		native := func(ctx context.Context, a args) (any, error) { shown++; return nil, nil }
		_, _ = taut.Dispatch(h.ctx(), h.tt, "showNotification", args{"Slackbot", "A new slash command /deploy was added to this workspace by Bob."}, native)
		if shown != 0 {
			t.Errorf("a slash-command notice was shown")
		}
		_, _ = taut.Dispatch(h.ctx(), h.tt, "showNotification", args{"alice", "lunch?"}, native)
		if shown == 0 {
			t.Errorf("an ordinary notification was dropped")
		}
	}

	before["Experiments"] = func(h *harness) {
		h.tt.DataWrite("slick:plugin:Experiments", "overrides", `{"clack_test_experiment":"treatment"}`)
	}
	checks["Experiments"] = func(t *testing.T, h *harness) {
		g := h.jsString(`return T.redux.getStore().getState().experiments?.clack_test_experiment?.group ?? ''`)
		if g != "treatment" {
			t.Errorf("override group %q", g)
		}
		h.ui.mu.Lock()
		tabs := len(h.ui.tabs)
		h.ui.mu.Unlock()
		if tabs == 0 {
			t.Error("no Preferences tab")
		}
	}
	checks["HaikuWarning"] = func(t *testing.T, h *harness) {
		if !h.tt.SendCheck(h.ctx(), composerCtx(chGen, string(richText("just a normal message")))) {
			t.Fatal("blocked a normal message")
		}
		bodyKids := func() int {
			var n int
			h.jsInto(`return document.body.children.length`, &n)
			return n
		}
		n0 := bodyKids()
		done := make(chan bool, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			done <- h.tt.SendCheck(ctx, composerCtx(chGen, string(richText("an old silent pond a frog jumps into the pond splash silence again"))))
		}()
		eventually(t, 3*time.Second, "the haiku dialog", func() bool { return bodyKids() > n0 })
		select {
		case ok := <-done:
			t.Errorf("the haiku went out without asking (%v)", ok)
		default:
		}
	}

	before["HcaStatus"] = func(h *harness) {
		h.answer("https://auth.hackclub.com/api/external/check", `{"result":"verified_but_over_18"}`)
	}
	checks["HcaStatus"] = func(t *testing.T, h *harness) {
		h.render(3, "BaseMessageSender", map[string]any{"userId": aliceID})
		h.waitTree(t, 3, "a status class on the sender", func(nodes []any) bool {
			n := findNative(nodes, "BaseMessageSender")
			p, _ := n["p"].(map[string]any)
			c, _ := p["className"].(string)
			return strings.Contains(c, "slick-hca-over-18")
		})
		if !h.wasFetched("https://auth.hackclub.com/api/external/check?slack_id=" + aliceID) {
			t.Error("the main half didn't ask auth.hackclub.com")
		}
	}

	enableWith["CustomFonts"] = map[string]any{"fontFamily": "Comic Neue"}
	checks["CustomFonts"] = func(t *testing.T, h *harness) {
		eventually(t, 3*time.Second, "font style", func() bool {
			return strings.Contains(h.ui.style("plugin:CustomFonts"), "Comic Neue")
		})
	}
	enableWith["StreamerMode"] = map[string]any{"activation": "always"}
	checks["StreamerMode"] = func(t *testing.T, h *harness) {
		type args struct {
			Title   string `json:"title"`
			Message string `json:"message"`
		}
		shown := 0
		native := func(ctx context.Context, a args) (any, error) { shown++; return nil, nil }
		eventually(t, 3*time.Second, "notifications silenced", func() bool {
			before := shown
			_, _ = taut.Dispatch(h.ctx(), h.tt, "showNotification", args{"alice", "secret dm"}, native)
			return shown == before
		})
		if h.ui.style("plugin:StreamerMode:redaction") == "" {
			t.Error("no redaction stylesheet")
		}
		// its main half keeps a window muted until sender 'destroyed'
		if !h.jsBool(`return await S.callMain('StreamerMode', 'setActive', [true])`) {
			t.Error("setActive(true) didn't report the window active")
		}
	}
	// main half: getURL, before-input-event on the rpc sender (Ctrl+W closes a tab)
	checks["ChatTabs"] = func(t *testing.T, h *harness) {
		h.s.SetRoute(teamID, chGen, "")
		eventually(t, 3*time.Second, "route", func() bool { return h.jsBool(`return location.pathname.endsWith('/` + chGen + `')`) })
		var r struct {
			Prevented bool `json:"prevented"`
			Closed    int  `json:"closed"`
			After     bool `json:"after"`
		}
		h.jsInto(`
			let closed = 0
			const off = S.onMain('ChatTabs', 'close-tab', () => closed++)
			const ctrlW = () => !window.dispatchEvent(new KeyboardEvent('keydown', { key: 'w', ctrlKey: true, cancelable: true }))
			await S.callMain('ChatTabs', 'closeShortcut', [true])
			const prevented = ctrlW()
			await new Promise((r) => setTimeout(r, 10))
			await S.callMain('ChatTabs', 'closeShortcut', [false])
			const after = ctrlW()
			off()
			return { prevented, closed, after }`, &r)
		if !r.Prevented || r.Closed != 1 || r.After {
			t.Errorf("close-tab shortcut: %+v", r)
		}
	}
	// main half: sender.session.fetch of the app's marketplace page
	before["InstalledApps"] = func(h *harness) {
		h.answer("https://slack.com/marketplace/A0APP00001?team="+teamID, `<div data-automount-component="AppDirectoryBotUser" data-automount-props="{&quot;memberships&quot;:[&quot;`+chGen+`&quot;],&quot;otherGroups&quot;:2}"></div>`)
	}
	checks["InstalledApps"] = func(t *testing.T, h *harness) {
		var r struct {
			Memberships []string `json:"memberships"`
			OtherGroups int      `json:"otherGroups"`
		}
		h.jsInto(`return await S.callMain('InstalledApps', 'marketplace', ['A0APP00001', '`+teamID+`'])`, &r)
		if len(r.Memberships) != 1 || r.Memberships[0] != chGen || r.OtherGroups != 2 {
			t.Errorf("marketplace %+v", r)
		}
		h.fetchMu.Lock()
		defer h.fetchMu.Unlock()
		if len(h.cookied) > 0 {
			t.Errorf("session.fetch sent a cookie: %v", h.cookied)
		}
	}
	// an admin-only channel the viewer may post in only because they're an admin
	before["RestrictedChannelWarning"] = func(h *harness) {
		self, _ := h.app.S.User(selfID)
		admin := *self
		admin.IsAdmin = true
		h.app.S.PutUsers([]slack.User{admin})
		h.app.S.Self = admin
		props, _ := json.Marshal(map[string]any{"posting_restricted_to": map[string]any{"type": []string{"admin"}}})
		h.app.S.PutConv(slack.Conversation{ID: "C0ADMINS01", Name: "admins-post", IsChannel: true, IsMember: true, NumMembers: 50, Properties: props})
	}
	checks["RestrictedChannelWarning"] = func(t *testing.T, h *harness) {
		text := h.renderText(4, "MessageInputRoadblock", map[string]any{"channelId": "C0ADMINS01"})
		if !strings.Contains(text, "Post anyway") {
			t.Errorf("no way to post anyway: %q", text)
		}
	}

	// Snappy collapses the transitions of Slack's stylesheet in the page
	// (TestSnappyInClack follows them into the natives, its spellcheck and
	// its switches)
	checks["Snappy"] = func(t *testing.T, h *harness) {
		eventually(t, 15*time.Second, "transition overrides", func() bool {
			return strings.Contains(h.ui.style("plugin:Snappy:transitions:"), ".block__G68co")
		})
	}

	enableWith["BetterBlock"] = map[string]any{"blockedUsers": map[string]any{aliceID: "alice"}}
	checks["BetterBlock"] = func(t *testing.T, h *harness) {
		var r struct {
			Message []string `json:"message"`
			Slice   []string `json:"slice"`
			Raw     []string `json:"raw"`
		}
		h.jsInto(`
			const st = T.redux.getStore().getState()
			const key = 'message-1700000002.000200-C0GENERAL1'
			return {
				message: st.messages['C0GENERAL1']['1700000002.000200'].reactions[0].users,
				slice: st.reactions[key]?.[0]?.users ?? [],
				raw: T.getRawState().reactions[key]?.[0]?.users ?? [],
			}`, &r)
		if has(r.Message, aliceID) || has(r.Slice, aliceID) || !has(r.Raw, aliceID) || !has(r.Message, selfID) {
			t.Errorf("blocked reactor still shown: %+v", r)
		}
	}
}

// waitTree waits until root's latest tree satisfies cond.
func (h *harness) waitTree(t *testing.T, root uint64, what string, cond func([]any) bool) []any {
	t.Helper()
	var nodes []any
	eventually(t, 5*time.Second, what, func() bool {
		h.ui.mu.Lock()
		tree := h.ui.trees[root]
		h.ui.mu.Unlock()
		nodes = nil
		if json.Unmarshal(tree, &nodes) != nil {
			return false
		}
		return cond(nodes)
	})
	return nodes
}

// testAppWideMatchesSlick: Clack's appWide is Slick's APP_WIDE
// (src/shared/pluginWorkspaces.ts at the slick workflow's ref): the same
// plugins with the same reasons, which Preferences shows where workspace
// restrictions would go. The copy had gone stale: SelfCare and SlickMCP
// were missing, so Clack offered workspace restrictions Slick doesn't.
func testAppWideMatchesSlick(t *testing.T) {
	src := os.Getenv("SLICK_SRC")
	if src == "" {
		t.Skip("SLICK_SRC not set: the slick workflow checks Slick out and runs this")
	}
	b, err := os.ReadFile(filepath.Join(src, "src", "shared", "pluginWorkspaces.ts"))
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)const APP_WIDE[^{]*\{(.*?)\n\};`).FindSubmatch(b)
	if block == nil {
		t.Fatal("no APP_WIDE table in pluginWorkspaces.ts")
	}
	want := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\s*(\w+): '((?:[^'\\]|\\.)*)',?$`).FindAllSubmatch(block[1], -1) {
		want[string(m[1])] = string(m[2])
	}
	if len(want) < 5 {
		t.Fatalf("read only %d APP_WIDE rows: %q", len(want), block[1])
	}
	for id, reason := range want {
		if got := appWide[id]; got != reason {
			t.Errorf("%s: Clack's reason %q, Slick's %q", id, got, reason)
		}
	}
	for id := range appWide {
		if _, ok := want[id]; !ok {
			t.Errorf("%s is app-wide in Clack, not in Slick", id)
		}
	}
}

// Australian: the message and its images go upside down, a custom emoji with
// an Australian version is swapped for it, and the composer gets its button.
func init() {
	enableWith["Australian"] = map[string]any{"active": true}
	before["Australian"] = func(h *harness) {
		h.api.set("emoji.list", map[string]any{"ok": true, "emoji": map[string]any{"probe_aussie": "https://emoji.invalid/probe.png"}})
	}
	checks["Australian"] = func(t *testing.T, h *harness) {
		eventually(t, 3*time.Second, "flipped text", func() bool {
			return strings.Contains(string(h.tt.TransformSendBlocks(h.ctx(), richText("hello"))), "oꞁꞁǝɥ")
		})

		// an edit keeps its text the right way up (Slick passes {edit: true})
		type editArgs struct {
			Blocks json.RawMessage `json:"blocks"`
		}
		var edited string
		if _, err := taut.Dispatch(h.ctx(), h.tt, "commitMessageEdit", editArgs{richText("hello")},
			func(ctx context.Context, a editArgs) (any, error) {
				edited = string(h.tt.TransformSendBlocks(ctx, a.Blocks))
				return nil, nil
			}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(edited, "hello") {
			t.Errorf("an edit was flipped: %s", edited)
		}

		emoji, err := json.Marshal([]any{map[string]any{"type": "rich_text", "elements": []any{
			map[string]any{"type": "rich_text_section", "elements": []any{map[string]any{"type": "emoji", "name": "probe"}}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, 3*time.Second, "the Australian emoji", func() bool {
			return strings.Contains(string(h.tt.TransformSendBlocks(h.ctx(), emoji)), "probe_aussie")
		})

		img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
		red, blue := color.NRGBA{R: 255, A: 255}, color.NRGBA{B: 255, A: 255}
		img.SetNRGBA(0, 0, red)
		img.SetNRGBA(1, 0, blue)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		type args struct {
			File taut.File `json:"file"`
		}
		var sent taut.File
		eventually(t, 3*time.Second, "a flipped upload", func() bool {
			_, err := taut.Dispatch(h.ctx(), h.tt, "addAndUploadPendingFile", args{taut.File{Name: "probe.png", Type: "image/png", Data: buf.Bytes()}},
				func(_ context.Context, a args) (any, error) { sent = a.File; return nil, nil })
			if err != nil {
				t.Fatal(err)
			}
			return !bytes.Equal(sent.Data, buf.Bytes())
		})
		got, err := png.Decode(bytes.NewReader(sent.Data))
		if err != nil {
			t.Fatal(err)
		}
		if c := color.NRGBAModel.Convert(got.At(0, 0)); c != blue || sent.Name != "probe.png" {
			t.Errorf("uploaded %q with %v on the left, want probe.png with blue", sent.Name, c)
		}

		tree, err := json.Marshal(h.render(1, "TextyButtonOverflow", map[string]any{}))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"slick-australian-button", "Stop sending upside down", "M1.3 11.2"} {
			if !strings.Contains(string(tree), want) {
				t.Errorf("the composer button's tree lacks %q: %s", want, tree)
			}
		}
	}
}

// Slick's Snappy (src/plugins/Snappy), unmodified, does in Clack what it
// does in Slack:
//
//   - its transitions scan finds Slack's stylesheet in the page (the rules
//     Clack's natives animate by, slackc.NativeTransitionsCSS) and
//     collapses every transition in it; in Clack's CSS engine that makes
//     the natives' own transitions instant;
//   - its main half's spellcheck setting turns Clack's composer
//     spellcheck off, live, and back on when it's off or Snappy stops;
//   - its boot's Chromium switches are kept for the next start, follow its
//     settings, and go when it's turned off;
//   - Preferences says what each setting does in Clack.
func TestSnappyInClack(t *testing.T) {
	dir := pluginsDir(t)
	h := newHarness(t)
	h.importFile(filepath.Join(dir, "Snappy.js"))
	h.importFile(filepath.Join(dir, "Snappy.main.js"))
	if err := h.s.SetOption(h.ctx(), "Snappy", "disableSpellcheck", true); err != nil {
		t.Fatal(err)
	}
	if err := h.s.SetOption(h.ctx(), "Snappy", "ignoreGpuBlocklist", true); err != nil {
		t.Fatal(err)
	}
	if err := h.s.SetEnabled(h.ctx(), "Snappy", true); err != nil {
		t.Fatal(err)
	}
	if info := h.plugin("Snappy"); !info.Running || info.StartError != "" {
		t.Fatalf("didn't start: %+v", info)
	}

	// transitions: Snappy waits for .p-client_workspace, then reads
	// document.styleSheets in idle time
	var css string
	eventually(t, 15*time.Second, "Snappy's transition overrides", func() bool {
		css = h.ui.style("plugin:Snappy:transitions:")
		return css != ""
	})
	for _, sel := range []string{
		".p-thread_separator_row_generic.p-thread_separator_row_generic--ghost .p-threads_flexpane__separator_line__read",
		".c-message_list__unread_divider--ghost .c-message_list__unread_divider__separator",
		".channelJoinBannerOuterWrapper__TpBQA",
		".block__G68co",
	} {
		if !strings.Contains(css, sel) {
			t.Errorf("Snappy didn't collapse %s's transition:\n%s", sel, css)
		}
	}
	if !strings.Contains(css, "transition-duration: .01ms !important") || !strings.Contains(css, "transition-delay: 0s !important") {
		t.Errorf("not Snappy's override:\n%s", css)
	}
	// the natives' timing through Clack's CSS engine, as the UI installs
	// the sheet (UIHooks.SetStyle → slackc.SetStyle)
	block := slackc.Class("block__G68co")
	before, _ := slackc.CurrentScope().Child(block, 0).Transition("height", time.Second, 0)
	slackc.SetStyle("plugin:Snappy:transitions:0", css)
	after, delay := slackc.CurrentScope().Child(block, 0).Transition("height", time.Second, 0)
	slackc.RemoveStyle("plugin:Snappy:transitions:0")
	if before != time.Second || after > time.Millisecond || delay != 0 {
		t.Errorf("agent block height: %v without Snappy (want the native's own 1s with no CSS), %v %v with it (want .01ms, no delay)", before, after, delay)
	}

	// spellcheck: Electron's session spellchecker is Clack's composer spellcheck
	eventually(t, 5*time.Second, "the composer spellcheck off", func() bool { return !h.spellOn() })
	if err := h.s.SetOption(h.ctx(), "Snappy", "disableSpellcheck", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the composer spellcheck back on (live setting)", h.spellOn)
	if err := h.s.SetOption(h.ctx(), "Snappy", "disableSpellcheck", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the composer spellcheck off again", func() bool { return !h.spellOn() })

	// switches for the next start
	slickDir := filepath.Join(h.dir, "slick")
	want := []string{SwitchDisableCrashReporter, SwitchDisableCrashpad, SwitchIgnoreGPUBlocklist} // sorted
	if got := StartupSwitches(slickDir); !slices.Equal(got, want) {
		t.Errorf("startup switches %v, want %v", got, want)
	}
	if err := h.s.SetOption(h.ctx(), "Snappy", "disableCrashReporter", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the crash reporter switches gone", func() bool {
		return slices.Equal(StartupSwitches(slickDir), []string{SwitchIgnoreGPUBlocklist})
	})

	// Preferences: Slick's own descriptions, with what each does in Clack
	info := h.plugin("Snappy")
	if !strings.Contains(info.Description, "In Clack:") {
		t.Errorf("plugin description %q", info.Description)
	}
	for _, o := range info.Options {
		if !strings.Contains(o.Description, "In Clack") {
			t.Errorf("%s: no Clack note in %q", o.Key, o.Description)
		}
	}

	// off: the spellchecker comes back, the switches go, the styles go
	if err := h.s.SetEnabled(h.ctx(), "Snappy", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the composer spellcheck on after Snappy stopped", h.spellOn)
	if got := StartupSwitches(slickDir); len(got) != 0 {
		t.Errorf("switches after Snappy was turned off: %v", got)
	}
	if h.ui.style("plugin:Snappy:transitions:") != "" {
		t.Error("transition overrides left after stop")
	}
}

// A plugin with a switch gets nothing at start once it is off, whether in
// plugins.json or, before that file existed, by itself or with all of
// Slick in settings.json: the migration runs before the switches are read.
func testStartupSwitchesFollowSettings(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "slick")
	write := func(name, body string) {
		t.Helper()
		if err := writeFileAtomic(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(switchesFile, `{"Snappy": ["disable-crashpad", "ignore-gpu-blocklist"], "Other": ["ignore-gpu-blocklist"]}`)
	if got := StartupSwitches(dir); !slices.Equal(got, []string{"disable-crashpad", "ignore-gpu-blocklist"}) {
		t.Errorf("no plugins.json: %v", got)
	}
	migrate := func() {
		t.Helper()
		if err := pluginconf.Migrate(home); err != nil {
			t.Fatal(err)
		}
	}
	write("settings.json", `{"plugins": {"Snappy": {"enabled": false}}}`)
	migrate()
	if got := StartupSwitches(dir); !slices.Equal(got, []string{"ignore-gpu-blocklist"}) {
		t.Errorf("Snappy off: %v", got)
	}
	write("settings.json", `{"enabled": false, "plugins": {"Other": {"enabled": true}}}`)
	migrate()
	if got := StartupSwitches(dir); len(got) != 0 {
		t.Errorf("Slick off: %v", got)
	}
}

func TestMenuToolbarActions(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, `// slick-plugin {"id":"ToolbarProbe","name":"ToolbarProbe","description":"probe"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class ToolbarProbe extends import_slick.SlickPlugin {
  static id = "ToolbarProbe";
  static pluginName = "ToolbarProbe";
  static requiredAPIs = ["menu"];
  async start() {
    this.api.menu.addToolbarActions(({ channelId, ts }) =>
      channelId && ts ? [{ id: 'probe_act', name: 'Probe', icon: 'quote', onSelect() {} }] : []
    );
    globalThis.__probeMenu = this.api.menu;
  }
}
return ToolbarProbe;
});
`)
	if err := h.s.SetEnabled(h.ctx(), "ToolbarProbe", true); err != nil {
		t.Fatal(err)
	}
	got := h.jsString(`return JSON.stringify(__probeMenu.withToolbarActions({
		channelId: 'C1', ts: '1.0',
		actionsForButtons: [{ id: 'reply' }, { id: 'more_message_actions' }]
	}).map(a => a.id))`)
	if got != `["reply","probe_act","more_message_actions"]` {
		t.Fatalf("withToolbarActions = %s", got)
	}
	if err := h.s.SetEnabled(h.ctx(), "ToolbarProbe", false); err != nil {
		t.Fatal(err)
	}
	after := h.jsString(`return JSON.stringify(__probeMenu.withToolbarActions({
		channelId: 'C1', ts: '1.0',
		actionsForButtons: [{ id: 'reply' }, { id: 'more_message_actions' }]
	}).map(a => a.id))`)
	if after != `["reply","more_message_actions"]` {
		t.Fatalf("after disable = %s", after)
	}
}

// Conditional setting visibility (`when` rules, including chained parents)
// matches Slick's src/shared/settings.ts settingShown, surviving metadata
// cache round-trips and updating OptionInfo.Hidden in Preferences.
func testSettingWhenVisibility(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, probePlugin("WhenProbe", `{
		parent: { type: "boolean", label: "Parent", default: true },
		mode: { type: "select", label: "Mode", default: "auto", when: { setting: "parent", is: true }, options: [{ value: "auto", label: "Auto" }, { value: "custom", label: "Custom" }] },
		custom: { type: "text", label: "Custom", default: "", when: { setting: "mode", is: "custom" } },
		secret: { type: "boolean", label: "Secret", default: false, hidden: true }
	}`, ``))
	shown := func() map[string]bool {
		out := map[string]bool{}
		for _, o := range h.plugin("WhenProbe").Options {
			out[o.Key] = !o.Hidden
		}
		return out
	}
	if s := shown(); !s["parent"] || !s["mode"] || s["custom"] || s["secret"] {
		t.Fatalf("default visibility = %v, want parent=true mode=true custom=false secret=false", s)
	}
	if err := h.s.SetOption(h.ctx(), "WhenProbe", "mode", "custom"); err != nil {
		t.Fatal(err)
	}
	if s := shown(); !s["parent"] || !s["mode"] || !s["custom"] || s["secret"] {
		t.Fatalf("mode=custom visibility = %v, want parent=true mode=true custom=true secret=false", s)
	}
	// Chained when: turning parent off hides both mode and custom.
	if err := h.s.SetOption(h.ctx(), "WhenProbe", "parent", false); err != nil {
		t.Fatal(err)
	}
	if s := shown(); !s["parent"] || s["mode"] || s["custom"] || s["secret"] {
		t.Fatalf("parent=false visibility = %v, want parent=true mode=false custom=false secret=false", s)
	}
}

// api.elements exposes Slick's Emoji, Popover and Menu* components alongside
// the Taut set, and api.settings.openTab / api.isStartup match SlickAPI.
func testElementsAndSettingsOpenTab(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, `// slick-plugin {"id":"ElementsProbe","name":"ElementsProbe","description":"probe"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class ElementsProbe extends import_slick.SlickPlugin {
  static id = "ElementsProbe";
  static pluginName = "ElementsProbe";
  static requiredAPIs = ["elements"];
  async start() {
    const e = this.api.elements;
    const names = ["Emoji", "Popover", "Menu", "MenuItem", "MenuItemHeader", "MenuSeparator", "MemberLink", "Button"];
    globalThis.__elemCheck = {
      missing: names.filter((n) => typeof e[n] !== "function"),
      isStartupType: typeof this.api.isStartup,
      openTab: await this.api.settings.openTab(),
    };
  }
}
return ElementsProbe;
});
`)
	if err := h.s.SetEnabled(h.ctx(), "ElementsProbe", true); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Missing       []string `json:"missing"`
		IsStartupType string   `json:"isStartupType"`
		OpenTab       bool     `json:"openTab"`
	}
	h.jsInto(`return globalThis.__elemCheck`, &got)
	if len(got.Missing) != 0 || got.IsStartupType != "boolean" || got.OpenTab {
		t.Fatalf("elements/openTab probe = %+v", got)
	}
}

// Main-half shims added for Slick #575's screen picker and audio helpers:
// electron's app.getAppMetrics, app.commandLine, screen, desktopCapturer,
// shell.showItemInFolder, BrowserWindow focus/bounds helpers, webContents
// getZoomFactor, node:path parse, Buffer.alloc/concat, process.pid/execPath,
// and async ctx.media.onDisplayMediaRequest handlers.
func testMainHalfPR575Shims(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, probePlugin("PR575MainProbe", `{}`, ""))
	mustImport(t, h, probeMain("PR575MainProbe", `["media"]`, `
  rpc: {
    check(ctx, _args, sender) {
      const { app, BrowserWindow, screen, desktopCapturer, shell } = require("electron");
      const path = require("node:path");
      const { Buffer } = require("node:buffer");
      const proc = require("node:process");
      const win = BrowserWindow.fromWebContents(sender);
      win.restore();
      win.show();
      win.showInactive();
      win.focus();
      win.setAlwaysOnTop(true);
      shell.showItemInFolder("/tmp/synthetic.txt");
      const offMedia = ctx.media.onDisplayMediaRequest(async () => null);
      offMedia();
      const parsed = path.parse("/synthetic/dir/notes.txt");
      const alloc = Buffer.alloc(3, 7);
      const joined = Buffer.concat([Buffer.from([1, 2]), Buffer.from([3, 4])]);
      return desktopCapturer.getSources({ types: ["screen"] }).then((sources) => ({
        metrics: Array.isArray(app.getAppMetrics()),
        ozone: app.commandLine.getSwitchValue("ozone-platform"),
        hasSwitch: app.commandLine.hasSwitch("ozone-platform"),
        displayW: screen.getDisplayMatching({ x: 0, y: 0, width: 100, height: 100 }).workArea.width,
        nearestW: screen.getDisplayNearestPoint({ x: 10, y: 10 }).workArea.width,
        sources: Array.isArray(sources) && sources.length === 0,
        minimized: win.isMinimized(),
        contentW: win.getContentBounds().width,
        zoom: sender.getZoomFactor(),
        parsed,
        alloc: Array.from(alloc),
        joined: Array.from(joined),
        pid: proc.pid,
        execPathType: typeof proc.execPath,
      }));
    },
  }`))
	if err := h.s.SetEnabled(h.ctx(), "PR575MainProbe", true); err != nil {
		t.Fatal(err)
	}
	if p := h.plugin("PR575MainProbe"); !p.Running || mainErrorOf(p) != "" {
		t.Fatalf("running %v, main error %q", p.Running, mainErrorOf(p))
	}
	var r struct {
		Metrics   bool   `json:"metrics"`
		Ozone     string `json:"ozone"`
		HasSwitch bool   `json:"hasSwitch"`
		DisplayW  int    `json:"displayW"`
		NearestW  int    `json:"nearestW"`
		Sources   bool   `json:"sources"`
		Minimized bool   `json:"minimized"`
		ContentW  int    `json:"contentW"`
		Zoom      int    `json:"zoom"`
		Parsed    struct {
			Root string `json:"root"`
			Dir  string `json:"dir"`
			Base string `json:"base"`
			Ext  string `json:"ext"`
			Name string `json:"name"`
		} `json:"parsed"`
		Alloc        []int  `json:"alloc"`
		Joined       []int  `json:"joined"`
		PID          int    `json:"pid"`
		ExecPathType string `json:"execPathType"`
	}
	h.jsInto(`return await S.callMain("PR575MainProbe", "check", [])`, &r)
	if !r.Metrics || r.Ozone != "" || r.HasSwitch || r.DisplayW <= 0 || r.NearestW <= 0 || !r.Sources ||
		r.Minimized || r.ContentW <= 0 || r.Zoom != 1 ||
		r.Parsed.Root != "/" || r.Parsed.Dir != "/synthetic/dir" || r.Parsed.Base != "notes.txt" || r.Parsed.Ext != ".txt" || r.Parsed.Name != "notes" ||
		!slices.Equal(r.Alloc, []int{7, 7, 7}) || !slices.Equal(r.Joined, []int{1, 2, 3, 4}) ||
		r.PID <= 0 || r.ExecPathType != "string" {
		t.Fatalf("PR575 shims probe = %+v", r)
	}
}

// tellPanels must never leave panelsQueued stuck true: neither after a QuickJS
// timeout interrupt cuts off its queued microtask nor after a synchronous throw
// during queueing, and factoryFrom must not leak globalThis.__slickPlugins on
// an interrupted plugin evaluation.
func testTellPanelsRecovery(t *testing.T) {
	h := newHarnessWithTimeout(t, 400*time.Millisecond)
	mustImport(t, h, probePlugin("PanelHangA", `{}`, `
		globalThis.__hangAfterPanel = () => {
			this.api.settings.panel(() => React.createElement("div", null, "panel A"));
			for (;;) {}
		};
		globalThis.__throwOncePanel = () => {
			const orig = globalThis.queueMicrotask;
			globalThis.queueMicrotask = () => { throw new Error("synthetic queueMicrotask failure"); };
			try {
				this.api.settings.panel(() => React.createElement("div", null, "panel A throw"));
			} finally {
				globalThis.queueMicrotask = orig;
			}
		};
	`))
	mustImport(t, h, probePlugin("PanelAfterB", `{}`, `
		this.api.settings.panel(() => React.createElement("div", null, "panel B"));
	`))

	if err := h.s.SetEnabled(h.ctx(), "PanelHangA", true); err != nil {
		t.Fatal(err)
	}

	// 1. Throw during tellPanels queueing must reset panelsQueued so later updates succeed.
	if got := h.jsString(`try { globalThis.__throwOncePanel(); return "ok"; } catch (e) { return e.message; }`); !strings.Contains(got, "synthetic queueMicrotask failure") {
		t.Fatalf("expected queueMicrotask failure, got %q", got)
	}
	if h.plugin("PanelHangA").Panel {
		t.Fatal("PanelHangA panel should not be delivered when queueMicrotask threw")
	}

	// 2. QuickJS timeout interrupt after tellPanels() queues its microtask must
	// re-queue flushPanels via host.onInterrupt instead of wedging panelsQueued.
	rt := h.rt()
	if _, err := rt.Eval("hang-panel.js", `globalThis.__hangAfterPanel()`); err == nil {
		t.Fatal("expected JS timeout interrupt from __hangAfterPanel")
	}
	eventually(t, 5*time.Second, "PanelHangA panel delivered after interrupt", func() bool {
		return h.plugin("PanelHangA").Panel
	})

	// 3. Subsequent plugins registering and removing panels continue to update Go.
	if err := h.s.SetEnabled(h.ctx(), "PanelAfterB", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "PanelAfterB panel delivered", func() bool {
		return h.plugin("PanelAfterB").Panel
	})
	if err := h.s.SetEnabled(h.ctx(), "PanelAfterB", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "PanelAfterB panel cleared", func() bool {
		return !h.plugin("PanelAfterB").Panel
	})

	// 4. An interrupted factoryFrom evaluation must not leak globalThis.__slickPlugins.
	if _, err := rt.Eval("hang-describe.js", `__slick.describe("for (;;) {}")`); err == nil {
		t.Fatal("expected JS timeout interrupt from __slick.describe")
	}
	if leaked := h.jsBool(`return "__slickPlugins" in globalThis`); leaked {
		t.Fatal("globalThis.__slickPlugins leaked after interrupted factoryFrom")
	}
}
