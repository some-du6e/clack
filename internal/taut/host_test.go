package taut

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/pluginconf"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

func TestHost(t *testing.T) {
	t.Run("TautExports", testTautExports)
	t.Run("ConfigSemantics", testConfigSemantics)
	t.Run("LifecycleTimeoutAndErrors", testLifecycleTimeoutAndErrors)
	t.Run("PatchesAndViews", testPatchesAndViews)
	t.Run("Dispatch", testDispatch)
	t.Run("MembershipCountsGuests", testMembershipCountsGuests)
	t.Run("MemberStatusTextCanonical", testMemberStatusTextCanonical)
	t.Run("DispatchKeepsTieredPromise", testDispatchKeepsTieredPromise)
	t.Run("StorageAndShared", testStorageAndShared)
	t.Run("HackClubGating", testHackClubGating)
	t.Run("RTMAndEvents", testRTMAndEvents)
	t.Run("ScheduleEnd", testScheduleEnd)
	t.Run("MirrorOmitsUnset", testMirrorOmitsUnset)
	t.Run("RealSourceMarkers", testRealSourceMarkers)
	t.Run("StopReleasesWithinAndStyles", testStopReleasesWithinAndStyles)
	t.Run("LateStopKeepsReplacement", testLateStopKeepsReplacement)
	t.Run("StoppedScopeCannotOverwriteReplacementStyle", testStoppedScopeCannotOverwriteReplacementStyle)
	t.Run("ConfigFile", testConfigFile)
	t.Run("FlushRetriesFailedDataAndSecrets", testFlushRetriesFailedDataAndSecrets)
	t.Run("DataFlushWaitsForOneWriting", testDataFlushWaitsForOneWriting)
}

// pluginJS wraps a class body in build:user-plugin's format (an IIFE
// returning the class, `$taut` read from the globals).
func pluginJS(src string) []byte {
	return []byte("(() => {\nconst TautPlugin = globalThis.TautPlugin, opt = globalThis.TautOpt;\n" + src + "\n})()")
}

func (h *harness) install(code []byte, enabled bool) string {
	h.t.Helper()
	var meta Meta
	if err := h.rt().call(h.ctx(), "load", &meta, string(code)); err != nil {
		h.t.Fatalf("load: %v", err)
	}
	if enabled {
		if err := h.tt.cfg.edit(meta.ID, func(b map[string]json.RawMessage) { b["enabled"] = json.RawMessage("true") }); err != nil {
			h.t.Fatal(err)
		}
	}
	id, err := h.tt.Import(h.ctx(), code, "")
	if err != nil {
		h.t.Fatalf("import %s: %v", meta.ID, err)
	}
	return id
}

func testTautExports(t *testing.T) {
	h := newHarness(t)
	var got struct {
		Labels  []string
		Select  any
		Cats    map[string]string
		Days    []string
		Default bool
		Number  any
		Secret  any
	}
	h.jsInto(`
		const $ = T.$taut
		return {
			Labels: ['keepFirstLetter', 'max2Lines', 'snake_case-key', 'URLThing'].map($.labelFromKey),
			Select: $.opt.select(['dense', {value: 'x', label: 'X!'}], 'dense', 'c').kind,
			Cats: $.PLUGIN_CATEGORIES, Days: $.WEEKDAYS,
			Default: $.default === $.TautPlugin && globalThis.TautPlugin === $.TautPlugin && globalThis.TautOpt === $.opt,
			Number: $.opt.number(3, 'n', {min: 1, max: 9}).kind,
			Secret: $.opt.secret('s'),
		}`, &got)
	want := []string{"Keep first letter", "Max 2 lines", "Snake case key", "Urlthing"}
	for i, w := range want {
		if got.Labels[i] != w {
			t.Errorf("labelFromKey %d = %q, want %q", i, got.Labels[i], w)
		}
	}
	if got.Cats["messageBox"] != "Message Box" || len(got.Days) != 7 || got.Days[0] != "sun" || !got.Default {
		t.Errorf("exports: %+v", got)
	}
	b, _ := json.Marshal(got.Select)
	if string(b) != `{"options":[{"label":"Dense","value":"dense"},{"label":"X!","value":"x"}],"type":"select"}` {
		t.Errorf("select kind %s", b)
	}
}

const configPlugin = `
class Cfg extends TautPlugin {
  static id = 'Cfg'
  static pluginName = 'Config Test'
  static description = 'tests config'
  static authors = ['jeremy', {name: 'Someone', slackId: 'U123'}]
  static category = 'fun'
  static defaultConfig = {
    enabled: false,
    word: opt('hi', 'a word', {check: (v) => v.includes(' ') ? 'one word only' : null}),
    count: opt.number(2, 'a count', {min: 0, max: 10}),
    style: opt.select(['a', 'b'], 'a', 'a style'),
    tags: opt.list(['x'], 'tags'),
    color: opt.color('#ff0000', 'a color'),
    token: opt.secret('an API token'),
    nested: {a: 1},
  }
  static migrateConfig(saved) { if ('old' in saved) { saved.word = saved.old; delete saved.old } }
  start() { globalThis.__cfgSeen = this.config }
}
return Cfg`

func testConfigSemantics(t *testing.T) {
	h := newHarness(t)
	// a saved block with an old key (migrated), a bad value (problem) and a secret typed into plugins.json (moved)
	if err := h.tt.cfg.edit("Cfg", func(b map[string]json.RawMessage) {
		b["enabled"] = json.RawMessage("true")
		b["old"] = json.RawMessage(`"migrated"`)
		b["count"] = json.RawMessage(`"seven"`)
		b["token"] = json.RawMessage(`"sekrit"`)
	}); err != nil {
		t.Fatal(err)
	}
	h.install(pluginJS(configPlugin), false)
	var seen map[string]any
	h.jsInto(`return globalThis.__cfgSeen`, &seen)
	if seen["word"] != "migrated" || seen["count"] != float64(2) || seen["token"] != "sekrit" || seen["style"] != "a" {
		t.Errorf("config the plugin got: %v", seen)
	}
	block := h.tt.cfg.block("Cfg")
	if _, ok := block["old"]; ok {
		t.Error("migrateConfig result not saved")
	}
	if _, ok := block["token"]; ok {
		t.Error("secret left in plugins.json")
	}
	if v, _ := h.tt.data.readSecret("plugin:Cfg:token"); v != "sekrit" {
		t.Errorf("secret store has %q", v)
	}
	// only set options are stored: setting the default removes the key
	if err := h.tt.SetOption(h.ctx(), "Cfg", "style", "b"); err != nil {
		t.Fatal(err)
	}
	if string(h.tt.cfg.block("Cfg")["style"]) != `"b"` {
		t.Error("style not saved")
	}
	if err := h.tt.SetOption(h.ctx(), "Cfg", "style", "a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.tt.cfg.block("Cfg")["style"]; ok {
		t.Error("default value stored")
	}
	// checks: kind check in Go, the option's own check in JS
	if err := h.tt.SetOption(h.ctx(), "Cfg", "word", "two words"); err == nil || !strings.Contains(err.Error(), "one word only") {
		t.Errorf("custom check: %v", err)
	}
	if err := h.tt.SetOption(h.ctx(), "Cfg", "style", "zzz"); err == nil {
		t.Error("select accepted a non-choice")
	}
	if err := h.tt.SetOption(h.ctx(), "Cfg", "color", "notacolor"); err == nil {
		t.Error("color accepted a non-color")
	}
	if err := h.tt.SetOption(h.ctx(), "Cfg", "color", "rgb(1 2 3 / 50%)"); err != nil {
		t.Errorf("color: %v", err)
	}
	// a config change restarts the plugin as a fresh instance
	h.jsInto(`globalThis.__cfgSeen = null; return 1`, new(int))
	if err := h.tt.SetOption(h.ctx(), "Cfg", "count", 5); err != nil {
		t.Fatal(err)
	}
	h.jsInto(`return globalThis.__cfgSeen`, &seen)
	if seen["count"] != float64(5) {
		t.Errorf("restart with new config: %v", seen)
	}
	// on disk it's in plugins.json, under Taut's prefix
	b, _ := os.ReadFile(filepath.Join(h.dir, pluginconf.FileName))
	var file struct {
		Plugins map[string]map[string]any `json:"plugins"`
	}
	if err := json.Unmarshal(b, &file); err != nil || file.Plugins["taut/Cfg"]["count"] != float64(5) || !strings.HasSuffix(string(b), "}\n") {
		t.Errorf("plugins.json: %s", b)
	}
	// the settings model
	s := h.tt.Settings()
	var info *PluginInfo
	for _, c := range s.Categories {
		for i := range c.Plugins {
			if c.Plugins[i].ID == "Cfg" {
				info = &c.Plugins[i]
				if c.Key != "fun" {
					t.Errorf("category %s", c.Key)
				}
			}
		}
	}
	if info == nil || !info.Running || len(info.Authors) != 2 || info.Authors[0].Name != "Jeremy" || info.Authors[1].SlackID != "U123" {
		t.Fatalf("settings: %+v", info)
	}
	kinds := map[string]string{}
	for _, o := range info.Options {
		kinds[o.Key] = o.Kind.Type
		if o.Key == "token" && !o.SecretSet {
			t.Error("secret not reported as set")
		}
		if o.Key == "word" && !o.HasCheck {
			t.Error("check not reported")
		}
	}
	for k, want := range map[string]string{"word": "string", "count": "number", "style": "select", "tags": "list", "color": "color", "token": "secret", "nested": "json"} {
		if kinds[k] != want {
			t.Errorf("kind %s = %s, want %s", k, kinds[k], want)
		}
	}
	// disabling stops it; metadata is cached so a new Taut lists it without JS
	if err := h.tt.SetEnabled(h.ctx(), "Cfg", false); err != nil {
		t.Fatal(err)
	}
	if h.tt.get("Cfg").running {
		t.Error("still running after disable")
	}
	if readMeta(h.dir, "Cfg", h.tt.get("Cfg").hash) == nil {
		t.Error("metadata not cached")
	}
}

func testLifecycleTimeoutAndErrors(t *testing.T) {
	h := newHarness(t)
	h.tt.opts.LifecycleTimeout = 5 * time.Second
	slow := `class Slow extends TautPlugin {
		static id = 'Slow'; static pluginName = 'Slow'; static description = ''; static authors = []
		static defaultConfig = { enabled: true }
		start() { return new Promise(() => {}) }
	}
	return Slow`
	start := time.Now()
	_, err := h.tt.Import(h.ctx(), pluginJS(slow), "")
	if err == nil || !strings.Contains(err.Error(), "timed out after 5 seconds") {
		t.Fatalf("slow start: %v", err)
	}
	hi := 9 * time.Second
	if raceOn {
		hi = 20 * time.Second
	}
	if d := time.Since(start); d < 4*time.Second || d > hi {
		t.Errorf("timeout took %s", d)
	}
	// a plugin that fails to start isn't installed (Taut rolls back)
	if h.tt.get("Slow") != nil {
		t.Error("failed plugin stayed installed")
	}
	bad := `class Bad extends TautPlugin {
		static id = 'Bad'; static pluginName = 'Bad'; static description = ''; static authors = []
		static defaultConfig = { enabled: false }
		start() { throw new Error('boom') }
	}
	return Bad`
	id, err := h.tt.Import(h.ctx(), pluginJS(bad), "")
	if err != nil || id != "Bad" {
		t.Fatalf("disabled plugin import: %v", err)
	}
	if err := h.tt.SetEnabled(h.ctx(), "Bad", true); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("start error: %v", err)
	}
	info := h.tt.info(h.tt.get("Bad"))
	if !strings.Contains(info.Error, "Failed to start: boom") || info.Running {
		t.Errorf("error capture: %+v", info)
	}
	// invalid ids and non-plugins are refused
	for _, code := range []string{
		`return class X extends TautPlugin { static id = '../x'; static defaultConfig = {enabled: false} }`,
		`return class Y { static id = 'Y' }`,
		`return class Z extends TautPlugin { static id = 'Z'; static defaultConfig = {enabled: 'yes'} }`,
	} {
		if _, err := h.tt.Import(h.ctx(), pluginJS(code), ""); err == nil {
			t.Errorf("accepted %s", code)
		}
	}
	// the same id twice needs "Update code"
	if _, err := h.tt.Import(h.ctx(), pluginJS(bad), ""); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := h.tt.Import(h.ctx(), pluginJS(bad), "Bad"); err == nil {
		// enabled, and still throws: refused and the old code stays
		t.Error("update with a failing start was accepted")
	}
	if err := h.tt.Remove(h.ctx(), "Bad"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "plugins", "Bad.js")); !os.IsNotExist(err) {
		t.Error("plugin file left behind")
	}
}

func TestMirrorShapes(t *testing.T) {
	h := newHarness(t)
	var got map[string]any
	h.jsInto(`
		const s = T.redux.getRawState()
		return {
			general: s.channels['`+chGen+`'].name, lc: s.channels['`+chGen+`']._name_lc, member: s.channels['`+chGen+`'].is_member,
			alice: s.members.UALICE.profile.display_name, aliceLc: s.members.UALICE._display_name_lc,
			unknown: s.members.UNOPE === undefined,
			msgs: Object.keys(s.messages['`+chGen+`']).length,
			msgChannel: s.messages['`+chGen+`']['1700000001.000100'].channel,
			rxn: s.messages['`+chGen+`']['1700000002.000200']._rxn_key,
			count: s.membershipCounts['`+chGen+`']?.counts.member_count ?? null, // none until users/counts answers
			threadOnly: s.threadOnlyChannels['`+chAnn+`']?.isThreadOnly ?? false,
			readOnly: !!s.readOnlyChannels['`+chAnn+`'],
			self: s.bootData.user_id, team: s.selfTeamIds.enterpriseId,
			hc: api.workspace.isHackClub(),
			bot: s.bots.B0BOT.name,
			inKeys: 'UALICE' in s.members,
			hist: s.channelHistory['`+chGen+`'].slices[0].timestamps.length,
			cached: api.members.getCachedMember('UBOB').real_name,
			current: api.members.getCurrentMemberId(),
			sameIdentity: s.channels === T.redux.getRawState().channels,
		}`, &got)
	want := map[string]any{"general": "general", "lc": "general", "member": true, "alice": "alice", "aliceLc": "alice", "unknown": true,
		"msgs": float64(3), "msgChannel": chGen, "rxn": "message-1700000001.000100-" + chGen, "count": nil,
		"threadOnly": true, "readOnly": false, "self": selfID, "team": entID, "hc": true, "bot": "Helper Bot", "inKeys": true,
		"hist": float64(3), "cached": "Bob Example", "current": selfID, "sameIdentity": true}
	want["rxn"] = "message-1700000002.000200-" + chGen
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %v, want %v", k, got[k], w)
		}
	}
	// an event invalidates the cached entry and the slice identity
	h.app.S.Mutate(chGen, "1700000003.000300", func(m *slack.Message) { m.Text = "edited text" })
	h.tt.mirror.invalidate("messages", chGen)
	time.Sleep(50 * time.Millisecond)
	var text string
	h.jsInto(`return T.redux.getRawState().messages['`+chGen+`']['1700000003.000300'].text`, &text)
	if text != "edited text" {
		t.Errorf("after invalidate: %q", text)
	}
}

func testPatchesAndViews(t *testing.T) {
	h := newHarness(t)
	h.js(`
		globalThis.__unpatch = T.redux.patchSlice('members', (id, m) => id === 'UALICE' ? api.members.modifyMemberObject(m, {name: 'Ally'}) : m)
		globalThis.__unpatchText = api.messages.patchMessageText((t) => t.replace(/job/g, '***'))
		return 1`)
	eventually(t, 2*time.Second, "members patched", func() bool { return h.tt.SlicePatched("members") })
	var mf MemberFields
	eventually(t, 3*time.Second, "member view", func() bool {
		var ok bool
		mf, ok = h.tt.MemberView("UALICE")
		return ok
	})
	if mf.Name != "Ally" || mf.RealName != "Ally" {
		t.Errorf("member view %+v", mf)
	}
	var msgText string
	eventually(t, 3*time.Second, "message view", func() bool {
		m, ok := h.tt.MessageView(chGen, "1700000001.000100")
		msgText = m.Text
		return ok
	})
	if msgText != "the *** fair is today" {
		t.Errorf("message view %q", msgText)
	}
	h.js(`globalThis.__unpatch(); globalThis.__unpatchText(); return 1`)
	eventually(t, 2*time.Second, "unpatched", func() bool { return !h.tt.SlicePatched("members") && !h.tt.SlicePatched("messages") })
	// a throwing patch is switched off instead of breaking reads
	var after string
	h.jsInto(`
		T.redux.patchState(() => { throw new Error('bad patch') })
		return T.redux.getStore().getState().channels['`+chGen+`'].name`, &after)
	if after != "general" {
		t.Errorf("state after a bad patch: %q", after)
	}
}

func testDispatch(t *testing.T) {
	h := newHarness(t)
	type typing struct {
		ChannelID string `json:"channelId"`
	}
	calls := 0
	native := func(ctx context.Context, a typing) (any, error) { calls++; return nil, nil }
	// unpatched: straight to native, no JS
	if _, err := Dispatch(h.ctx(), h.tt, "currentUserStartedTyping", typing{chGen}, native); err != nil || calls != 1 {
		t.Fatalf("unpatched: %v %d", err, calls)
	}
	if h.tt.Started() {
		t.Error("an unpatched dispatch started JS")
	}
	h.js(`
		T.redux.patchThunk('currentUserStartedTyping', (original) => (args, ...rest) => args?.channelId === '` + dmAlice + `' ? () => {} : original({...args, channelId: args.channelId + '-x'}, ...rest))
		return 1`)
	eventually(t, 2*time.Second, "thunk patched", func() bool { return h.tt.ThunkPatched("currentUserStartedTyping") })
	var seen string
	native2 := func(ctx context.Context, a typing) (any, error) { calls++; seen = a.ChannelID; return "done", nil }
	r, err := Dispatch(h.ctx(), h.tt, "currentUserStartedTyping", typing{chGen}, native2)
	if err != nil || seen != chGen+"-x" || r != "done" {
		t.Errorf("patched: %v %q %v", err, seen, r)
	}
	before := calls
	if _, err := Dispatch(h.ctx(), h.tt, "currentUserStartedTyping", typing{dmAlice}, native2); err != nil || calls != before {
		t.Errorf("suppressed: %v calls %d→%d", err, before, calls)
	}
	// plugins dispatching a native thunk themselves reach core
	h.js(`await T.redux.dispatchThunk('setUserPrefByApi', {pref: 'messages_theme', value: 'dense'}); return 1`)
	if len(h.api.called("users.prefs.set")) != 1 {
		t.Error("setUserPrefByApi didn't call users.prefs.set")
	}
}

// Slack's autocomplete results are tiered: the local rows, and the complete
// tier as `.promise`. PrivateChannelMapper (index.tsx:304-317) puts its rows
// in that tier; Go's Dispatch has to get it, not just the local array.
// membershipCounts carries the header count's guests as Slack's
// restricted_member_count (HumanCount's "exclude guests", count.ts:10).
func testMembershipCountsGuests(t *testing.T) {
	h := newHarness(t)
	h.app.C.EdgeURL = h.api.srv.URL + "/api/edge/"
	h.api.set("edge/"+entID+"/users/counts", map[string]any{"ok": true, "counts": map[string]any{"people": 1300, "guests": 42}})
	if _, err := h.app.History(h.ctx(), chGen, ""); err != nil {
		t.Fatal(err)
	}
	var got struct{ Members, Guests int }
	h.jsInto(`
		const c = T.redux.getRawState().membershipCounts['`+chGen+`'].counts
		return { Members: c.member_count, Guests: c.restricted_member_count }`, &got)
	if got.Members != 1300 || got.Guests != 42 {
		t.Errorf("membershipCounts %+v, want 1300 people of whom 42 guests", got)
	}
}

// A profile's status_text_canonical (the preset a status came from) reaches
// plugins: Slick's OfficeHours tells its own "Out of office" from one set by
// hand by it, and TautAPI's profile.getStatus().canonical reads it.
func testMemberStatusTextCanonical(t *testing.T) {
	h := newHarness(t)
	var self, alice slack.User
	if err := json.Unmarshal([]byte(`{"id":"`+selfID+`","name":"me","profile":{"status_text":"Away until Monday","status_emoji":":palm_tree:","status_text_canonical":"Out of office"}}`), &self); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"id":"UALICE","name":"alice","profile":{"status_text":"Out of office","status_emoji":":palm_tree:"}}`), &alice); err != nil {
		t.Fatal(err)
	}
	h.app.S.PutUsers([]slack.User{self, alice})
	var got struct{ Self, Alice, Status string }
	h.jsInto(`const s = T.redux.getRawState().members
		return { Self: s['`+selfID+`'].profile.status_text_canonical, Alice: s.UALICE.profile.status_text_canonical ?? '',
			Status: T.profile.getStatus().canonical }`, &got)
	if got.Self != "Out of office" || got.Alice != "" || got.Status != "Out of office" {
		t.Errorf("status_text_canonical %+v", got)
	}
}

func testDispatchKeepsTieredPromise(t *testing.T) {
	h := newHarness(t)
	type row struct {
		ID string `json:"id"`
	}
	type acArgs struct {
		Query string `json:"query"`
	}
	native := func(ctx context.Context, a acArgs) ([]row, error) { return []row{{"C0LOCAL001"}}, nil }
	h.js(`
		T.redux.patchThunk('autocompleteChannels', (original) => (params) => (...rest) =>
			Promise.resolve(original(params)(...rest)).then((local) => {
				if (params.query === '#plain') return local
				const fresh = local.slice()
				fresh.promise = params.query === '#broken'
					? Promise.reject(new Error('flaron down'))
					: Promise.resolve(local.promise).then(async (remote) => {
						await new Promise((r) => setTimeout(r, 10))
						return [...(Array.isArray(remote) ? remote : local), { id: 'G0SHADOW01' }]
					})
				return fresh
			}))
		return 1`)
	eventually(t, 2*time.Second, "thunk patched", func() bool { return h.tt.ThunkPatched("autocompleteChannels") })
	ids := func(q string) string {
		rows, err := Dispatch(h.ctx(), h.tt, "autocompleteChannels", acArgs{q}, native)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return strings.Join(out, ",")
	}
	if got := ids("#secret"); got != "C0LOCAL001,G0SHADOW01" {
		t.Errorf("complete tier: %q", got)
	}
	if got := ids("#broken"); got != "C0LOCAL001" {
		t.Errorf("failed tier falls back to the local rows: %q", got)
	}
	if got := ids("#plain"); got != "C0LOCAL001" {
		t.Errorf("untiered: %q", got)
	}
}

func testStorageAndShared(t *testing.T) {
	h := newHarness(t)
	code := `class Store1 extends TautPlugin {
		static id = 'Store1'; static pluginName = 'S'; static description = ''; static authors = []
		static defaultConfig = { enabled: true }
		async start() {
			this.s = this.api.storage.store('k', {n: 0})
			await this.s.ready
			await this.s.update((v) => ({n: v.n + 1}))
			await this.api.secrets.store('key', '').set('hidden')
			this.shared = new this.api.SharedStore('state', 'on')
			const c = new this.api.Cache('c', {ttl: 1000})
			c.set('a', 1)
			globalThis.__store1 = {n: this.s.get().n, shared: this.api.sharedFrom('Store1', 'state').get(), cache: c.get('a')}
		}
	}
	return Store1`
	h.install(pluginJS(code), false)
	var got map[string]any
	h.jsInto(`return globalThis.__store1`, &got)
	if got["n"] != float64(1) || got["shared"] != "on" || got["cache"] != float64(1) {
		t.Errorf("storage: %v", got)
	}
	if err := h.tt.data.flush(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(h.tt.data.fileFor("plugin:Store1:storage"))
	if err != nil || !strings.Contains(string(b), `{\"n\":1}`) {
		t.Errorf("storage file: %s %v", b, err)
	}
	if _, err := os.Stat(h.tt.data.fileFor("plugin:Store1:secrets")); err != nil || !strings.Contains(h.tt.data.fileFor("plugin:Store1:secrets"), string(filepath.Separator)+"secrets"+string(filepath.Separator)) {
		t.Errorf("secrets not in the secret store: %v", err)
	}
	// a restart keeps storage; stopping disposes the shared store
	if err := h.tt.SetEnabled(h.ctx(), "Store1", false); err != nil {
		t.Fatal(err)
	}
	var shared any
	h.jsInto(`return api.sharedFrom('Store1', 'state').get() ?? null`, &shared)
	if shared != nil {
		t.Errorf("shared store survived stop: %v", shared)
	}
	if err := h.tt.SetEnabled(h.ctx(), "Store1", true); err != nil {
		t.Fatal(err)
	}
	h.jsInto(`return globalThis.__store1`, &got)
	if got["n"] != float64(2) {
		t.Errorf("storage after restart: %v", got)
	}
}

func testHackClubGating(t *testing.T) {
	h := newHarness(t)
	h.app.C.Creds.Team, h.app.C.Creds.EnterpriseID = "T0OTHER", ""
	h.app.S.Lock()
	h.app.S.TeamID = "T0OTHER"
	h.app.S.Self.TeamID = "T0OTHER"
	h.app.S.Unlock()
	code := `class HC extends TautPlugin {
		static id = 'HC'; static pluginName = 'HC'; static description = ''; static authors = []
		static hackClubOnly = true
		static defaultConfig = { enabled: true }
		start() { globalThis.__hc = true }
	}
	return HC`
	if _, err := h.tt.Import(h.ctx(), pluginJS(code), ""); err != nil {
		t.Fatal(err)
	}
	if h.tt.get("HC").running {
		t.Error("hackClubOnly plugin ran outside Hack Club")
	}
	for _, c := range h.tt.Settings().Categories {
		for _, p := range c.Plugins {
			if p.ID == "HC" {
				t.Error("hackClubOnly plugin listed outside Hack Club")
			}
		}
	}
}

func testRTMAndEvents(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__rtm = []; api.rtm.on('message', (e) => globalThis.__rtm.push(e.text)); return 1`)
	h.tt.mirror.start()
	eventually(t, 2*time.Second, "rtm types reach Go", func() bool {
		h.tt.ui.mu.Lock()
		defer h.tt.ui.mu.Unlock()
		return h.tt.ui.rtmTypes["message"]
	})
	// the raw tap itself
	raws, stop := h.app.SubscribeRaw()
	defer stop()
	raw := json.RawMessage(`{"type":"message","channel":"` + chGen + `","user":"UBOB","text":"realtime words","ts":"1700000099.000100"}`)
	h.app.Inject(slack.Event{Type: "message", Channel: json.RawMessage(`"` + chGen + `"`), Raw: raw})
	select {
	case ev := <-raws:
		if ev.Type != "message" {
			t.Errorf("raw tap got %q", ev.Type)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the raw tap delivered nothing")
	}
	var got []string
	delivered := func() bool {
		h.jsInto(`return globalThis.__rtm`, &got)
		return len(got) >= 1
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !delivered() {
		time.Sleep(20 * time.Millisecond)
	}
	if len(got) == 0 {
		// tell apart the mirror's pump from the post into JS
		h.tt.onRaw(slack.Event{Type: "message", Raw: raw})
		time.Sleep(300 * time.Millisecond)
		if delivered() {
			t.Fatal("onRaw delivers, but the mirror's pump never handed the raw event over")
		}
		h.rt().post("rtmEvent", raw)
		time.Sleep(300 * time.Millisecond)
		if delivered() {
			t.Fatal("post delivers, but onRaw dropped the event")
		}
		t.Fatal("nothing reaches rtm listeners, even a direct post")
	}
	if got[0] != "realtime words" {
		t.Errorf("rtm: %v", got)
	}
}

func testScheduleEnd(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	mon9 := time.Date(2026, 11, 2, 9, 30, 0, 0, ny) // a Monday
	w := []ScheduleWindow{{Days: []string{"mon", "tue"}, Start: "09:00", End: "17:00"}}
	end, ok := ScheduleEnd(w, "America/New_York", mon9)
	if !ok || !end.Equal(time.Date(2026, 11, 2, 17, 0, 0, 0, ny)) {
		t.Errorf("simple: %v %v", end, ok)
	}
	if _, ok := ScheduleEnd(w, "America/New_York", time.Date(2026, 11, 2, 18, 0, 0, 0, ny)); ok {
		t.Error("outside the window")
	}
	// overnight and back-to-back windows merge
	w2 := []ScheduleWindow{{Days: []string{"mon"}, Start: "22:00", End: "02:00"}, {Days: []string{"tue"}, Start: "02:00", End: "06:00"}}
	end, ok = ScheduleEnd(w2, "America/New_York", time.Date(2026, 11, 2, 23, 0, 0, 0, ny))
	if !ok || !end.Equal(time.Date(2026, 11, 3, 6, 0, 0, 0, ny)) {
		t.Errorf("chained: %v", end)
	}
	// every day all day stops a week out
	all := []ScheduleWindow{{Days: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}, Start: "00:00", End: "00:00"}}
	end, ok = ScheduleEnd(all, "America/New_York", mon9)
	if !ok || end.Sub(mon9) != 7*24*time.Hour {
		t.Errorf("capped: %v", end.Sub(mon9))
	}
}

func TestUTF16ToRune(t *testing.T) {
	f := utf16ToRune("a😀**b**")
	// UTF-16: a=0, 😀=1..2, *=3, *=4, b=5; runes: a=0, 😀=1, *=2, *=3, b=4
	for u, want := range map[int]int{0: 0, 1: 1, 3: 2, 5: 4, 8: 7, 99: 7} {
		if got := f(u); got != want {
			t.Errorf("utf16 %d → rune %d, want %d", u, got, want)
		}
	}
}

// Absent optional fields stay absent in every mirrored slice (Go zero
// values would defeat plugins' `??` fallbacks, e.g. WhoReacted's avatar),
// and messages carry Slack's own blocks, attachments, bot_profile and
// metadata.
func testMirrorOmitsUnset(t *testing.T) {
	h := newHarness(t)
	var sm slack.Message
	raw := `{"type":"message","ts":"1700000700.000100","bot_id":"B0BOT","text":"",
		"bot_profile":{"id":"B0BOT","name":"Relay","app_id":"A0APP","icons":{"image_48":"https://avatars.example/48.png"},"deleted":false},
		"blocks":[{"type":"section","block_id":"x1","text":{"type":"mrkdwn","text":"synthetic"},"accessory":{"type":"image","image_url":"https://example.com/i.png","alt_text":"i"}}],
		"attachments":[{"id":1,"fallback":"f","author_subname":"Sub","custom_field":{"kept":true}}],
		"files":[{"id":"F1","name":"a.txt","mimetype":"text/plain"}],
		"metadata":{"event_type":"relay","event_payload":{"from":"UALICE"}}}`
	if err := json.Unmarshal([]byte(raw), &sm); err != nil {
		t.Fatal(err)
	}
	h.app.S.SetLatest("C0BOTS", []slack.Message{sm}, false)
	h.app.S.PutBot("B0NOICON", store.BotInfo{Name: "No Icon"})
	var got map[string]any
	h.jsInto(`
		const s = T.redux.getRawState()
		const p = s.members.UALICE.profile
		const m = s.messages.C0BOTS['1700000700.000100']
		return {
			images: Object.keys(p).filter((k) => k.startsWith('image_')),
			avatarFallback: p.image_24 ?? 'fallback',
			displayName: p.display_name, statusText: p.status_text,
			botIcons: 'icons' in s.bots.B0NOICON,
			bpUser: 'user_id' in m.bot_profile, bpTeam: 'team_id' in m.bot_profile, bpIcon: m.bot_profile.icons.image_48,
			bpIcon36: 'image_36' in m.bot_profile.icons,
			accessory: m.blocks[0].accessory.image_url,
			attKept: m.attachments[0].custom_field.kept, attSub: m.attachments[0].author_subname,
			attColor: 'color' in m.attachments[0], attTitle: 'title' in m.attachments[0],
			fileThumb: 'thumb_360' in m.files[0], fileW: 'thumb_360_w' in m.files[0], fileName: m.files[0].name,
			metaSync: api.messages.getMessageMetadata('C0BOTS', '1700000700.000100')?.event_payload?.from ?? null,
			metaAsync: (await api.messages.fetchMessageMetadata('C0BOTS', '1700000700.000100'))?.event_type ?? null,
			noMeta: api.messages.getMessageMetadata('`+chGen+`', '1700000001.000100'),
			emptyStrings: (() => {
				const bad = []
				const walk = (v, path) => {
					if (!v || typeof v !== 'object') return
					for (const k of Object.keys(v)) {
						// Slack's derived _*_lc names are always there, "" when the source is empty
						if (v[k] === '' && !/^_\w+_lc$/.test(k) && !['text', 'display_name', 'real_name', 'status_text', 'status_emoji', 'first_name', 'last_name', 'title', 'value', 'creator', 'name'].includes(k)) bad.push(path + '.' + k)
						walk(v[k], path + '.' + k)
					}
				}
				walk(m, 'message'); walk(s.members.UALICE, 'member'); walk(s.bots.B0NOICON, 'bot')
				walk(s.channels['`+chGen+`'], 'channel'); walk(s.teams['`+teamID+`'], 'team')
				walk(s.bootData, 'bootData'); walk(s.selfTeamIds, 'selfTeamIds')
				return bad
			})(),
		}`, &got)
	want := map[string]any{
		"avatarFallback": "fallback", "displayName": "alice", "statusText": "", "botIcons": false,
		"bpUser": false, "bpTeam": false, "bpIcon": "https://avatars.example/48.png", "bpIcon36": false,
		"accessory": "https://example.com/i.png", "attKept": true, "attSub": "Sub", "attColor": false, "attTitle": false,
		"fileThumb": false, "fileW": false, "fileName": "a.txt",
		"metaSync": "UALICE", "metaAsync": "relay", "noMeta": nil,
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %v, want %v", k, got[k], w)
		}
	}
	if imgs, _ := got["images"].([]any); len(imgs) != 0 {
		t.Errorf("profile has unset avatar fields: %v", imgs)
	}
	if bad, _ := got["emptyStrings"].([]any); len(bad) != 0 {
		t.Errorf("zero-value strings in mirrored slices: %v", bad)
	}
	if n := len(h.api.called("conversations.replies")); n != 0 {
		t.Errorf("metadata cost %d conversations.replies calls", n)
	}
	// a message core never loaded still gets its metadata, with one call
	h.api.set("conversations.replies", map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "1700000800.000100", "metadata": map[string]any{"event_type": "remote"}}}})
	var remote any
	h.jsInto(`return (await api.messages.fetchMessageMetadata('C0ELSEWHERE', '1700000800.000100'))?.event_type ?? null`, &remote)
	if remote != "remote" || len(h.api.called("conversations.replies")) != 1 {
		t.Errorf("remote metadata %v, calls %d", remote, len(h.api.called("conversations.replies")))
	}
}

// testRealSourceMarkers: Slick's BetterGifs finds Slack's GIF picker with
// {filter: isGifPicker}, which reads Function.prototype.toString (not a
// toString override) and wants a one-argument function mentioning
// "gif-picker-host", onGifSelected and emojiSearchQuery.
func testRealSourceMarkers(t *testing.T) {
	h := newHarness(t)
	var got struct {
		Fn, Len          bool
		Host, Sel, Query bool
		Name             string
	}
	h.jsInto(`const c = T.nativeFor('GifPicker'); const src = Function.prototype.toString.call(c)
	return { Fn: typeof c === 'function', Len: c.length === 1, Host: src.includes('"gif-picker-host"'),
	  Sel: src.includes('onGifSelected'), Query: src.includes('emojiSearchQuery'), Name: T.componentName(c) }`, &got)
	if !got.Fn || !got.Len || !got.Host || !got.Sel || !got.Query || got.Name != "GifPicker" {
		t.Fatalf("GifPicker native: %+v", got)
	}
	// Slick's ChannelListTyping matches the sidebar row by its real source
	var ch struct{ Fn, Marker bool }
	h.jsInto(`const c = T.nativeFor('Channel')
	return { Fn: typeof c === 'function', Marker: Function.prototype.toString.call(c).includes('getSidebarChannelUiInfo') }`, &ch)
	if !ch.Fn || !ch.Marker {
		t.Fatalf("Channel native: %+v", ch)
	}
	// both toString paths and getComponentSource show one source, as in Slack
	var same struct {
		Same                      []string
		Button, Gif, Native, Mine bool
	}
	h.jsInto(`const out = { Same: [] }
	for (const n of ['GifPicker', 'Channel', 'Button', 'MessageKitGutter', 'MessageSender']) {
	  const c = T.nativeFor(n), f = c.$$typeof ? c.type : c
	  const a = f.toString(), b = Function.prototype.toString.call(f), g = T.getComponentSource(c)
	  if (a === b && b === g && b === String(f)) out.Same.push(n)
	}
	out.Button = Function.prototype.toString.call(T.nativeFor('Button')).includes('"c-button"')
	out.Gif = T.nativeFor('GifPicker').toString().includes('"gif-picker-host"')
	out.Native = Function.prototype.toString.call(Function.prototype.toString).includes('[native code]')
	out.Mine = (function mine(x) { return x + 1 }).toString() === 'function mine(x) { return x + 1 }'
	return out`, &same)
	if strings.Join(same.Same, ",") != "GifPicker,Channel,Button,MessageKitGutter,MessageSender" || !same.Button || !same.Gif || !same.Native || !same.Mine {
		t.Fatalf("shown sources: %+v", same)
	}
}

// hasSlackbotCustomResponseInThread is Slack's selector (state, channelId,
// threadTs, userId), found by name: core answers from the cached thread,
// and once a plugin patches the state the patched messages decide.
// Synthetic messages only.
func TestSlackbotCustomResponseExport(t *testing.T) {
	h := newHarness(t)
	h.app.S.SetThread("C0FAQ", "1700000900.000100", []slack.Message{
		{Type: "message", TS: "1700000900.000100", ThreadTS: "1700000900.000100", User: "UALICE", Text: "where is the synthetic wiki?"},
		{Type: "message", TS: "1700000900.000200", ThreadTS: "1700000900.000100", User: "USLACKBOT", Subtype: "slackbot_response", Text: "a synthetic custom response"},
	})
	h.app.S.SetThread("C0FAQ", "1700000901.000100", []slack.Message{
		{Type: "message", TS: "1700000901.000100", ThreadTS: "1700000901.000100", User: "UALICE", Text: "hi"},
		{Type: "message", TS: "1700000901.000200", ThreadTS: "1700000901.000100", User: "USLACKBOT", Text: "a plain Slackbot reply"},
	})
	var got map[string]any
	h.jsInto(`
		const f = T.getExport((v) => typeof v === 'function' && v.name === 'hasSlackbotCustomResponseInThread')
		if (!f) return { found: false }
		const s = () => T.redux.getStore().getState()
		const out = { found: true,
			custom: f(s(), 'C0FAQ', '1700000900.000100', 'USLACKBOT'),
			other: f(s(), 'C0FAQ', '1700000900.000100', 'UALICE'),
			plain: f(s(), 'C0FAQ', '1700000901.000100', 'USLACKBOT'),
			missing: f(s(), 'C0FAQ', '1700000999.000100', 'USLACKBOT'),
			noThread: f(s(), 'C0FAQ', undefined, 'USLACKBOT') }
		// a plugin that rewrites the subtype away: the patched state decides
		const un = T.redux.patchSlice('messages', (ch, bucket) => {
			if (ch !== 'C0FAQ' || !bucket) return bucket
			const o = {}
			for (const ts of Object.keys(bucket)) o[ts] = { ...bucket[ts], subtype: undefined }
			return o
		})
		out.patched = f(s(), 'C0FAQ', '1700000900.000100', 'USLACKBOT')
		un()
		out.unpatched = f(s(), 'C0FAQ', '1700000900.000100', 'USLACKBOT')
		return out`, &got)
	want := map[string]any{"found": true, "custom": true, "other": false, "plain": false, "missing": false, "noThread": false, "patched": false, "unpatched": true}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %v, want %v", k, got[k], w)
		}
	}
}

// The harness: a core.App over a synthetic store (no real Slack, no real
// message contents: everything here is made up), a fake Slack API that
// records calls, and UI hooks that capture what plugins ask the UI for.

const (
	selfID   = "USELF"
	teamID   = "T0266FRGM"   // Hack Club, so hackClubOnly plugins run
	entID    = "E09V59WQY1E" // Hack Club's grid
	chGen    = "C0GENERAL"
	chAnn    = "C0ANNOUNCE"
	chOther  = "C0NOTMEMBER"
	dmAlice  = "D0ALICE"
	slackbot = "USLACKBOT"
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
	mu        sync.Mutex
	trees     map[uint64][]byte
	treeCh    chan uint64
	patched   []string
	styles    map[string]string
	overlays  []Overlay
	tabs      []PreferencesTab
	toasts    []string
	callGo    func(id int64, args []byte) ([]byte, error)
	inputs    map[string]string
	drafts    []json.RawMessage
	switched  []slack.Creds
	panes     []string
	attached  *Bridge
	prefsOpen []string
	links     []string // slack:// links UIHooks.DeepLink opened
	// invalidations counts UIHooks.Invalidate calls (a redraw asked for)
	invalidations atomic.Int64
	// recoveries counts UIHooks.ReconcilerRecovered calls
	recoveries atomic.Int64
}

func (u *testUI) hooks() UIHooks {
	return UIHooks{
		Attached:   func(b *Bridge) { u.mu.Lock(); u.attached = b; u.mu.Unlock() },
		Invalidate: func() { u.invalidations.Add(1) },

		ReconcilerRecovered: func(time.Duration) { u.recoveries.Add(1) },
		Deliver: func(root uint64, tree []byte) {
			u.mu.Lock()
			u.trees[root] = append([]byte(nil), tree...)
			u.mu.Unlock()
			select {
			case u.treeCh <- root:
			default:
			}
		},
		SetPatched: func(names []string) { u.mu.Lock(); u.patched = names; u.mu.Unlock() },
		CallGo: func(id int64, args []byte) ([]byte, error) {
			if u.callGo != nil {
				return u.callGo(id, args)
			}
			return nil, nil
		},
		SetStyle:        func(k, css string) { u.mu.Lock(); u.styles[k] = css; u.mu.Unlock() },
		RemoveStyle:     func(k string) { u.mu.Lock(); delete(u.styles, k); u.mu.Unlock() },
		Overlays:        func(o []Overlay) { u.mu.Lock(); u.overlays = o; u.mu.Unlock() },
		PreferencesTabs: func(tabs []PreferencesTab) { u.mu.Lock(); u.tabs = tabs; u.mu.Unlock() },
		Toast: func(text, icon string, d time.Duration) {
			u.mu.Lock()
			u.toasts = append(u.toasts, text)
			u.mu.Unlock()
		},
		OpenPreferences: func(tab string) { u.mu.Lock(); u.prefsOpen = append(u.prefsOpen, tab); u.mu.Unlock() },
		DeepLink:        func(uri string) bool { u.mu.Lock(); u.links = append(u.links, uri); u.mu.Unlock(); return true },
		ThreadPane: func(op, ch, ts, arg string) any {
			u.mu.Lock()
			u.panes = append(u.panes, op+":"+ch+"/"+ts+":"+arg)
			u.mu.Unlock()
			if op == "jumpToReply" {
				return true
			}
			if op == "loaded" {
				return []string{ts}
			}
			return nil
		},
		Input: func(op string, w InputWhere, arg json.RawMessage) any {
			u.mu.Lock()
			defer u.mu.Unlock()
			k := w.ViewContext + "|" + w.ChannelID
			switch op {
			case "isEmpty":
				return u.inputs[k] == ""
			case "setContents":
				u.inputs[k] = string(arg)
			case "getContents":
				return []map[string]string{{"insert": u.inputs[k] + "\n"}}
			}
			return nil
		},
		SetLocalDraft: func(d json.RawMessage) { u.mu.Lock(); u.drafts = append(u.drafts, d); u.mu.Unlock() },
		SwitchAccount: func(c slack.Creds) { u.mu.Lock(); u.switched = append(u.switched, c); u.mu.Unlock() },
	}
}

type harness struct {
	t   *testing.T
	tt  *Taut
	app *core.App
	api *fakeAPI
	ui  *testUI
	dir string
	// fetches answers fetch() by URL prefix; anything else is a 404, so no
	// plugin reaches the internet from tests.
	fetchMu sync.Mutex
	fetches map[string]string
	nativeT []string // native thunk calls the test recorded
	// jsErrors are the runtime's error and warning lines ("level: msg")
	logMu    sync.Mutex
	jsErrors []string
}

// jsLogged returns the runtime's error and warning lines so far.
func (h *harness) jsLogged() []string {
	h.logMu.Lock()
	defer h.logMu.Unlock()
	return append([]string(nil), h.jsErrors...)
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	api := newFakeAPI(t)
	return newHarnessOn(t, api, slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test%2Fcookie", UserID: selfID, Team: teamID, EnterpriseID: entID,
		TeamURL: api.srv.URL + "/", EnterpriseURL: api.srv.URL + "/"}))
}

// newHarnessOn is newHarness with Clack's client c (on another fake
// Slack, e.g. internal/fakeslack's); api still answers plugin fetches of
// its own URL.
func newHarnessOn(t *testing.T, api *fakeAPI, c *slack.Client) *harness {
	t.Helper()
	s := store.New("")
	seed(s)
	app := core.New(c, s)
	app.S.Self = *mustUser(s, selfID)
	app.ServeOffline()
	return newHarnessApp(t, api, app)
}

// newBootedHarness is the harness with core booted over fs (its own
// workspace, not seed's) and the realtime socket open, so what the client
// sends the gateway can be checked (fs.SocketFrames).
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

// newHarnessApp is the harness's Taut and UI over app.
func newHarnessApp(t *testing.T, api *fakeAPI, app *core.App) *harness {
	t.Helper()
	h := &harness{t: t, app: app, api: api, dir: t.TempDir(), fetches: map[string]string{},
		ui: &testUI{trees: map[uint64][]byte{}, treeCh: make(chan uint64, 64), styles: map[string]string{}, inputs: map[string]string{}}}
	tt, err := New(Options{
		App: app, Dir: h.dir, CredsPath: h.dir + "/creds.json", UI: h.ui.hooks(), NoAutoStart: true,
		CacheDir: t.TempDir(), Fetch: h.fetch, Log: func(level, msg string) {
			if level == "error" || level == "warn" {
				t.Logf("js %s: %s", level, msg)
				h.logMu.Lock()
				h.jsErrors = append(h.jsErrors, level+": "+msg)
				h.logMu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.tt = tt
	t.Cleanup(func() { _ = tt.Close() })
	return h
}

func (h *harness) fetch(ctx context.Context, req *http.Request) (*http.Response, error) {
	u := req.URL.String()
	if strings.HasPrefix(u, h.api.srv.URL) {
		return http.DefaultClient.Do(req.WithContext(ctx))
	}
	h.fetchMu.Lock()
	defer h.fetchMu.Unlock()
	for prefix, body := range h.fetches {
		if strings.HasPrefix(u, prefix) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		}
	}
	return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil)), Request: req}, nil
}

func mustUser(s *store.Store, id string) *slack.User {
	u, _ := s.User(id)
	return u
}

// seed fills the store with a small synthetic workspace.
func seed(s *store.Store) {
	s.Lock()
	s.TeamID, s.TeamName, s.TeamDomain = teamID, "Synthetic Club", "hackclub"
	s.Unlock()
	s.PutUsers([]slack.User{
		{ID: selfID, Name: "me", RealName: "Test Self", TZ: "America/New_York", Profile: slack.Profile{DisplayName: "self", RealName: "Test Self", Pronouns: "they/them"}},
		{ID: "UALICE", Name: "alice", RealName: "Alice Example", Profile: slack.Profile{DisplayName: "alice", RealName: "Alice Example", Pronouns: "she/her"}},
		{ID: "UBOB", Name: "bob", RealName: "Bob Example", Profile: slack.Profile{DisplayName: "bob", RealName: "Bob Example"}},
		{ID: slackbot, Name: "slackbot", RealName: "Slackbot", IsBot: true, Profile: slack.Profile{DisplayName: "Slackbot"}},
	})
	posting, _ := json.Marshal(map[string]any{"posting_restricted_to": map[string]any{"type": []string{"admin"}, "user": []string{"UALICE"}}, "threads_restricted_to": map[string]any{"type": []string{"ra"}, "user": []string{}}})
	s.PutConv(slack.Conversation{ID: chGen, Name: "general", IsChannel: true, IsMember: true, IsGeneral: true, NumMembers: 1234})
	s.PutConv(slack.Conversation{ID: chAnn, Name: "announcements", IsChannel: true, IsMember: true, NumMembers: 99, Properties: posting})
	s.PutConv(slack.Conversation{ID: dmAlice, IsIM: true, User: "UALICE", IsMember: true})
	s.PutConv(slack.Conversation{ID: "D0SLACKBOT", IsIM: true, User: slackbot, IsMember: true})
	s.PutExtConv(slack.Conversation{ID: chOther, Name: "elsewhere", IsChannel: true, IsMember: false, NumMembers: 7})
	s.SetLatest(chGen, []slack.Message{
		{Type: "message", TS: "1700000001.000100", User: "UALICE", Text: "the job fair is today"},
		{Type: "message", TS: "1700000002.000200", User: "UBOB", Text: "see https://example.com/?utm_source=x", Reactions: []slack.Reaction{{Name: "tada", Count: 2, Users: []string{"UALICE", selfID}}}},
		{Type: "message", TS: "1700000003.000300", User: selfID, Text: "hello there"},
	}, false)
	s.SetLatest(dmAlice, []slack.Message{{Type: "message", TS: "1700000010.000100", User: "UALICE", Text: "hi"}}, false)
	s.PutBot("B0BOT", store.BotInfo{Name: "Helper Bot"})
}

// ---- helpers ----

func (h *harness) ctx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	h.t.Cleanup(cancel)
	return ctx
}

func (h *harness) rt() *runtime {
	r, err := h.tt.ensureRuntime()
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

// js evaluates an async JS function body with `T` = the runtime internals,
// `api` = the base TautAPI, and returns its JSON result.
func (h *harness) js(body string) json.RawMessage {
	h.t.Helper()
	r := h.rt()
	name := fmt.Sprintf("__test%d", time.Now().UnixNano())
	src := fmt.Sprintf("globalThis.%s = async () => { const T = globalThis.__taut; const api = globalThis.TautAPI; %s }", name, body)
	if _, err := r.rt.Eval(name+".js", src); err != nil {
		h.t.Fatalf("js: %v\n%s", err, body)
	}
	out, err := r.rt.Call(h.ctx(), name)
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

// eventually polls cond until it holds or d passes.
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

// render mounts a Slack component through the bridge and returns its first tree.
func (h *harness) render(root uint64, name string, props any) []any {
	h.t.Helper()
	b, _ := json.Marshal(props)
	h.ui.mu.Lock()
	delete(h.ui.trees, root)
	h.ui.mu.Unlock()
	h.tt.Bridge().Render(root, name, b)
	var tree []byte
	eventually(h.t, renderWait(), "a tree for "+name, func() bool {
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

// tree is root's latest host tree.
func (h *harness) tree(root uint64) []any {
	var nodes []any
	_ = json.Unmarshal(h.rawTree(root), &nodes)
	return nodes
}

func (h *harness) rawTree(root uint64) []byte {
	h.ui.mu.Lock()
	defer h.ui.mu.Unlock()
	return h.ui.trees[root]
}

// findHost finds the first node (host or "@") in a tree that ok accepts.
func findHost(nodes []any, ok func(map[string]any) bool) map[string]any {
	for _, x := range nodes {
		m, isMap := x.(map[string]any)
		if !isMap {
			continue
		}
		if ok(m) {
			return m
		}
		if kids, has := m["c"].([]any); has {
			if f := findHost(kids, ok); f != nil {
				return f
			}
		}
	}
	return nil
}

// findNative finds the first "@" node named n in a host tree.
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

// treeText is all text in a host tree.
func treeText(nodes []any) string {
	var b strings.Builder
	var walk func([]any)
	walk = func(ns []any) {
		for _, x := range ns {
			switch m := x.(type) {
			case string:
				b.WriteString(m)
			case map[string]any:
				if m["t"] == "#" {
					fmt.Fprint(&b, m["v"])
				}
				if kids, ok := m["c"].([]any); ok {
					walk(kids)
				}
			}
		}
	}
	walk(nodes)
	return b.String()
}

type introspection struct {
	Running        []string          `json:"running"`
	Components     []string          `json:"components"`
	Thunks         []string          `json:"thunks"`
	RTM            []string          `json:"rtm"`
	Buttons        []string          `json:"buttons"`
	SendChecks     int               `json:"sendChecks"`
	LinkTransforms int               `json:"linkTransforms"`
	InlineMarkup   bool              `json:"inlineMarkup"`
	SendTransforms int               `json:"sendTransforms"`
	Actionable     int               `json:"actionable"`
	Styles         []string          `json:"styles"`
	Slices         []string          `json:"slices"`
	StatePatches   int               `json:"statePatches"`
	Tabs           []string          `json:"tabs"`
	Overlays       []string          `json:"overlays"`
	Experiments    map[string]any    `json:"experiments"`
	Resize         int               `json:"resize"`
	Peers          int               `json:"peers"`
	Extra          map[string]string `json:"-"`
}

func (h *harness) introspect() introspection {
	var in introspection
	out, err := h.rt().rt.Call(h.ctx(), "__taut.introspect")
	if err != nil {
		h.t.Fatal(err)
	}
	if err := json.Unmarshal(out, &in); err != nil {
		h.t.Fatal(err)
	}
	return in
}

func has(list []string, x string) bool {
	for _, y := range list {
		if y == x {
			return true
		}
	}
	return false
}

// renderWait is how long a test waits for a plugin's tree: the race
// detector slows QuickJS and React several times over.
func renderWait() time.Duration {
	if raceOn {
		return 20 * time.Second
	}
	return 5 * time.Second
}

// Enabled plugins start while core is still booting (in parallel with the
// network), and reading state that comes from boot doesn't wait for it:
// the plugin's start() reads the sidebar sections through the redux
// mirror, which used to block on core.Snapshot until Boot finished.
func TestPluginsStartBeforeBoot(t *testing.T) {
	dir := t.TempDir()
	early := `class Early extends TautPlugin {
		static id = 'Early'; static pluginName = 'Early'; static description = ''; static authors = []
		static defaultConfig = { enabled: true }
		start() { globalThis.__early = Object.keys(globalThis.__taut.redux.getRawState().channelSections || {}).length + 1 }
	}
	return Early`
	if err := os.MkdirAll(filepath.Join(dir, "plugins"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugins", "Early.js"), pluginJS(early), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"plugins":{"Early":{"enabled":true}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	api := newFakeAPI(t)
	c := slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test%2Fcookie", UserID: selfID, Team: teamID, EnterpriseID: entID,
		TeamURL: api.srv.URL + "/", EnterpriseURL: api.srv.URL + "/"})
	app := core.New(c, store.New("")) // never booted: Ready stays open
	t.Cleanup(app.Shutdown)
	ui := &testUI{trees: map[uint64][]byte{}, treeCh: make(chan uint64, 64), styles: map[string]string{}, inputs: map[string]string{}}
	tt, err := New(Options{App: app, Dir: dir, CredsPath: dir + "/creds.json", UI: ui.hooks(), CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tt.Close() })
	select {
	case <-tt.StartDone():
	case <-time.After(20 * time.Second):
		t.Fatal("StartEnabled didn't finish while core was booting")
	}
	select {
	case <-app.Ready():
		t.Fatal("core booted (the test needs it not to)")
	default:
	}
	running := false
	for _, id := range tt.Running() {
		running = running || id == "Early"
	}
	if !running {
		t.Fatalf("Early isn't running before boot (running %v)", tt.Running())
	}
}

// Close while a runtime is starting waits for the start, which then
// closes what it made: nothing runs, nor writes into the Dir, after
// Close. Close read no runtime and returned while the start went on
// (its boot writing the bytecode cache into CacheDir, then keeping a live
// runtime on the closed Taut): TestPatchedReactionPillLikeNative's GPU
// skip closed one mid-start, and its TempDir's cleanup found a file the
// boot wrote ("directory not empty", invalidate-relatives' full-test
// 45057092647). The start is held at its beginning (startHook) until
// Close has been called.
func TestCloseWaitsForAStartingRuntime(t *testing.T) {
	api := newFakeAPI(t)
	c := slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test%2Fcookie", UserID: selfID, Team: teamID, EnterpriseID: entID,
		TeamURL: api.srv.URL + "/", EnterpriseURL: api.srv.URL + "/"})
	app := core.New(c, store.New(""))
	t.Cleanup(app.Shutdown)
	dir := t.TempDir()
	tt, err := New(Options{App: app, Dir: dir, CredsPath: filepath.Join(dir, "creds.json"), NoAutoStart: true, CacheDir: filepath.Join(dir, "cache")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tt.Close() })
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	startHook = func(x *Taut) {
		if x == tt {
			once.Do(func() { close(entered); <-release })
		}
	}
	t.Cleanup(func() { startHook = nil })
	started := make(chan error, 1)
	go func() {
		_, err := tt.Runtime()
		started <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the start never began")
	}
	closed := make(chan struct{})
	go func() {
		_ = tt.Close()
		close(closed)
	}()
	early := false
	select {
	case <-closed:
		early = true
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	select {
	case err = <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("the start never ended")
	}
	select {
	case <-closed:
	case <-time.After(30 * time.Second):
		t.Fatal("Close never returned")
	}
	if early {
		t.Error("Close returned while the runtime was still starting")
	}
	if r := tt.liveRuntime(); r != nil {
		t.Error("a runtime runs on after Close")
	}
	if !errors.Is(err, jsrt.ErrClosed) {
		t.Errorf("the start that Close overtook gave %v, want jsrt.ErrClosed", err)
	}
}

// A register past its JS load when Close comes writes nothing into the
// Dir after Close: its cached metadata (meta.json) is dropped (whileOpen).
// It was written after Close returned, the same "TempDir RemoveAll
// cleanup: directory not empty" as a start overtaken by Close (the
// flakes-1122d review). The register is held between its load and the
// write (loadedHook) until Close has returned.
func TestCloseDropsARegistersLateWrite(t *testing.T) {
	dir := t.TempDir()
	src := `class Late extends TautPlugin {
		static id = 'Late'; static pluginName = 'Late'; static description = ''; static authors = []
		static defaultConfig = { enabled: false }
		start() {}
	}
	return Late`
	if err := os.MkdirAll(filepath.Join(dir, "plugins"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugins", "Late.js"), pluginJS(src), 0o600); err != nil {
		t.Fatal(err)
	}
	tt := closeTestTaut(t, dir)
	_ = os.Remove(metaPath(dir, "Late")) // only what the held register writes counts
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	loadedHook = func(x *Taut, id string) {
		if x == tt && id == "Late" {
			once.Do(func() { close(entered); <-release })
		}
	}
	t.Cleanup(func() { loadedHook = nil })
	done := make(chan error, 1)
	go func() { done <- tt.register(context.Background(), "Late") }()
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the register never loaded the plugin")
	}
	if err := tt.Close(); err != nil {
		t.Logf("Close: %v", err)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the register never ended")
	}
	if _, err := os.Stat(metaPath(dir, "Late")); err == nil {
		t.Error("the register wrote its meta.json into the Dir after Close returned")
	}
}

// Detach and Close each mark the bridge detached: the UI's post of
// Attached binds nothing after them.
func TestBridgeDetached(t *testing.T) {
	tt := closeTestTaut(t, t.TempDir())
	br := tt.Bridge()
	if br.Detached() || !br.Of(tt) {
		t.Fatalf("a fresh bridge: detached %v, of its Taut %v", br.Detached(), br.Of(tt))
	}
	tt.Detach()
	if !br.Detached() {
		t.Error("Detach left the bridge attached")
	}
	t2 := closeTestTaut(t, t.TempDir())
	b2 := t2.Bridge()
	_ = t2.Close()
	if !b2.Detached() {
		t.Error("Close left the bridge attached")
	}
	if b2.Of(tt) || (*Bridge)(nil).Of(tt) {
		t.Error("a bridge is another Taut's")
	}
}

// closeTestTaut is a Taut on dir against the fake API, plugins not started.
func closeTestTaut(t *testing.T, dir string) *Taut {
	t.Helper()
	api := newFakeAPI(t)
	c := slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test%2Fcookie", UserID: selfID, Team: teamID, EnterpriseID: entID,
		TeamURL: api.srv.URL + "/", EnterpriseURL: api.srv.URL + "/"})
	app := core.New(c, store.New(""))
	t.Cleanup(app.Shutdown)
	tt, err := New(Options{App: app, Dir: dir, CredsPath: filepath.Join(dir, "creds.json"), NoAutoStart: true, CacheDir: filepath.Join(dir, "cache")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tt.Close() })
	return tt
}

func testStopReleasesWithinAndStyles(t *testing.T) {
	h := newHarness(t)
	var got struct {
		Kept, Removed, Settled, Restarted bool
	}
	h.jsInto(`
		T.load("class extends globalThis.TautPlugin { static id = 'Teardown'; static defaultConfig = {enabled:false}; start(){ globalThis.teardownAPI = this.api } }")
		const err = await T.start('Teardown', {})
		if (err) throw Error(err)
		const a = globalThis.teardownAPI
		const old = a.setStyle('body{}', 'theme')
		a.setStyle('body{}', 'theme')
		old()
		const present = () => T.introspect().styles.includes('plugin:Teardown:theme')
		const kept = present()
		let settled = false, restarted = false
		a.within(() => new Promise(() => {}), 60000).then(() => settled = true)
		await T.stop('Teardown')
		await a.within(() => { restarted = true }, 100)
		return {kept, removed: !present(), settled, restarted}
	`, &got)
	if !got.Kept || !got.Removed || !got.Settled || got.Restarted {
		t.Fatalf("teardown state %+v", got)
	}
}

func testLateStopKeepsReplacement(t *testing.T) {
	h := newHarness(t)
	var count int
	h.jsInto(`
		const id = 'LateStop'
		let count = 0
		for (const reload of [false, true]) {
			for (const unload of [false, true]) {
				let release
				const gate = new Promise(resolve => release = resolve)
				let starts = 0, stops = 0
				const load = () => T.loadFn(() => class extends globalThis.TautPlugin {
					static id = 'LateStop'
					static defaultConfig = {enabled:false}
					start() { starts++ }
					stop() { if (++stops === 1) return gate }
				})
				load()
				const start = async () => {
					const err = await T.start(id, {})
					if (err) throw Error(err)
				}
				await start()
				const pending = unload ? T.unload(id) : start()
				if (reload) load()
				await start()
				release()
				await pending
				if (!T.running().includes(id)) throw Error('replacement missing')
				await T.unload(id)
				if (starts !== 2 || stops !== 2) throw Error('unexpected lifecycle ' + starts + '/' + stops)
				count++
			}
		}
		return count
	`, &count)
	if count != 4 {
		t.Fatalf("completed %d replacement cases", count)
	}
}

func testStoppedScopeCannotOverwriteReplacementStyle(t *testing.T) {
	h := newHarness(t)
	var ok bool
	h.jsInto(`
 const id='LateStyle'
 T.load("class extends globalThis.TautPlugin { static id = 'LateStyle'; static defaultConfig = {enabled:false}; start(){ globalThis.lateStyleAPI = this.api; this.api.setStyle('body{}','theme') } }")
 const start=async()=>{const err=await T.start(id,{}); if(err) throw Error(err)}
 await start()
 const stale=globalThis.lateStyleAPI
 await T.stop(id)
 await start()
 stale.setStyle('div{}','theme')()
 stale.setStyle(null,'theme')()
 const present=()=>T.introspect().styles.includes('plugin:LateStyle:theme')
 const kept=present()
 await T.unload(id)
 delete globalThis.lateStyleAPI
 return kept && !present()
 `, &ok)
	if !ok {
		t.Fatal("stopped plugin changed the replacement's style")
	}
}

// A config.json from before plugins.json (or dropped in since) is taken
// over as Taut starts, and an edit made outside Clack applies.
func testConfigFile(t *testing.T) {
	h := newHarness(t)
	h.install(pluginJS(configPlugin), false)
	conf := h.tt.Config()
	running := func() bool { return len(h.tt.Running()) == 1 }
	if running() || !h.tt.Installed("Cfg") || h.tt.Installed("Nope") {
		t.Fatal("Cfg should be installed and off")
	}
	if err := os.WriteFile(conf.Path(), []byte(`{"plugins":{"taut/Cfg":{"enabled":true,"count":7}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ReloadConfig(h.ctx()); err != nil || !running() {
		t.Fatalf("turned on by hand: %v, running %v", err, h.tt.Running())
	}
	if err := os.WriteFile(conf.Path(), []byte(`{"plugins":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.ReloadConfig(h.ctx()); err == nil || !running() || h.tt.Settings().ConfigError == "" {
		t.Errorf("a broken file: %v, running %v, shown error %q", err, h.tt.Running(), h.tt.Settings().ConfigError)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"plugins":{"Old":{"enabled":true}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tt, err := New(Options{App: h.app, Dir: dir, CredsPath: filepath.Join(dir, "creds.json"), NoAutoStart: true, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer tt.Close()
	if string(tt.cfg.block("Old")["enabled"]) != "true" {
		t.Errorf("config.json wasn't taken over: %s", tt.Config().Text())
	}
}

func testFlushRetriesFailedDataAndSecrets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	d := newDataStore(dir)
	d.write("plugin:p:storage", "key", "val")
	d.writeSecret("secret", "saved")
	if d.flush() == nil {
		t.Fatal("expected flush to fail")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := d.flush(); err != nil {
		t.Fatal(err)
	}
	fresh := newDataStore(dir)
	if v, ok := fresh.read("plugin:p:storage", "key"); !ok || v != "val" {
		t.Fatalf("retry lost data %q", v)
	}
	if v, ok := fresh.readSecret("secret"); !ok || v != "saved" {
		t.Fatalf("retry lost secret %q", v)
	}
}

// A flush that finds nothing to write, because the debounce timer's flush
// took the dirty data first, returns only once that flush is on disk:
// Close ends with a flush, and nothing of the Taut's may land in its
// directory after Close returns. Before, the second flush returned at
// once while the first was still writing, and a test's TempDir cleanup
// failed "unlinkat .../001: directory not empty" (train-138, run
// 44960329088: TestPatchedReactionPillLikeNative/dark/cls, whose skip
// reached the cleanup while a flush was writing storage/).
func testDataFlushWaitsForOneWriting(t *testing.T) {
	d := newDataStore(t.TempDir())
	writing, release := make(chan struct{}), make(chan struct{})
	// the first flush to get here is held; any other passes (a sync.Once
	// would hold them all: its Do waits for the first call)
	var held atomic.Bool
	hold := func() {
		if held.CompareAndSwap(false, true) {
			close(writing)
			<-release
		}
	}
	dataFlushHook.Store(&hold)
	t.Cleanup(func() { dataFlushHook.Store(nil) })
	d.write("plugin:p:storage", "k", "v")
	first := make(chan error, 1)
	go func() { first <- d.flush() }() // as the debounce timer's, held in its writes
	<-writing
	second := make(chan error, 1)
	go func() { second <- d.flush() }() // as Close's
	select {
	case err := <-second:
		close(release)
		<-first
		t.Fatalf("a flush returned (%v) while another was still writing: Close would return before its files are on disk", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.fileFor("plugin:p:storage")); err != nil {
		t.Fatalf("after both flushes: %v", err)
	}
}

// A dispatch queued behind a busy runtime keeps its native until its JS
// has run, whatever the caller's deadline: a notification that waited
// past its 30 s context behind the backlog never showed.
func TestDispatchSeqOutlivesItsContext(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__un = api.redux.patchThunk('showNotification', (orig) => (...a) => orig(...a)); return 1`)
	eventually(t, 2*time.Second, "showNotification patched", func() bool { return h.tt.ThunkPatched("showNotification") })
	r := h.rt()
	for i := 0; i < 60; i++ {
		r.rt.Post(func(*jsrt.Ctx) { time.Sleep(10 * time.Millisecond) })
	}
	ran := make(chan struct{}, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	DispatchSeq(ctx, h.tt, "showNotification", map[string]any{"title": "a DM"}, func(context.Context, map[string]any) (any, error) {
		ran <- struct{}{}
		return nil, nil
	}, nil)
	select {
	case <-ran:
	case <-time.After(10 * time.Second):
		t.Error("the native never ran: its dispatch's context ended while the JS was behind")
	}
}

// A component a plugin mounts hangs until the watchdog interrupts it: the
// UI hears that React's roots are gone, and store changes still reach
// plugins.
func TestReconcilerRecoveredReachesTheUI(t *testing.T) {
	h := newHarness(t)
	h.tt.opts.TaskTimeout = 500 * time.Millisecond // before the runtime starts
	h.js(`const box = document.createElement('div')
		ReactDOM.createRoot(box).render(React.createElement(() => { for (;;) {} }))
		return 1`)
	eventually(t, 30*time.Second, "the recovery", func() bool { return h.ui.recoveries.Load() > 0 })
	h.js(`globalThis.__heard = 0
		api.redux.getStore().subscribe(() => { globalThis.__heard++ })
		return 1`)
	h.rt().post("invalidate", []map[string]any{{"slice": "messages"}})
	eventually(t, 10*time.Second, "a store change", func() bool {
		var n int
		h.jsInto(`return globalThis.__heard`, &n)
		return n > 0
	})
}

// The send checks' grace (a check an interrupted task left pending
// forever) covers the checks only: a patched send that takes its time
// after them (an Owl reply waiting for its modal) isn't dispatched a
// second time.
func TestCheckThenDispatchGraceCoversTheChecksOnly(t *testing.T) {
	defer func(g time.Duration) { sendCheckGrace = g }(sendCheckGrace)
	sendCheckGrace = 2 * time.Second
	h := newHarness(t)
	// a task the watchdog interrupted earlier in the session
	h.js(`setTimeout(() => { for (;;) {} }, 0); return 1`)
	r := h.rt()
	eventually(t, 30*time.Second, "an interrupted task", func() bool { return r.rt.Interrupts() > 0 })
	h.js(`globalThis.__runs = 0
		api.composer.addSendCheck(() => true)
		globalThis.__un = api.redux.patchThunk('prepareAndSendMessage', (orig) => (...a) => async () => {
			globalThis.__runs++
			await new Promise((r) => setTimeout(r, 4500))
			return 'sent as Owl'
		})
		return 1`)
	eventually(t, 2*time.Second, "the check and the patch", func() bool {
		return h.tt.HasSendChecks() && h.tt.ThunkPatched("prepareAndSendMessage")
	})
	var natives atomic.Int32
	done := make(chan bool, 1)
	CheckThenDispatch(context.Background(), h.tt, ComposerContext{Kind: "channel", ChannelID: chGen}, "prepareAndSendMessage",
		map[string]any{"channelId": chGen, "text": "anonymously"},
		func(context.Context, map[string]any) (any, error) { natives.Add(1); return nil, nil },
		func(sent bool, _ any, err error) { done <- sent && err == nil })
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the send never finished")
	}
	raw := h.js(`return globalThis.__runs`)
	var runs int
	_ = json.Unmarshal(raw, &runs)
	if runs != 1 {
		t.Errorf("the patched send ran %d times, want once: the grace dispatched it again while it was running", runs)
	}
	if n := natives.Load(); n != 0 {
		t.Errorf("the native ran %d times; the patch never calls it", n)
	}
}

// A plugin's fetch to one of Slack's hosts goes out as Clack: its own
// User-Agent, no client hints, fetch metadata, Origin or Referer, whatever
// the plugin set. Other hosts get the plugin's headers unchanged.
func TestPluginFetchToSlackIsHonest(t *testing.T) {
	var got []*http.Request
	fetch := honestFetch(func(ctx context.Context, req *http.Request) (*http.Response, error) {
		got = append(got, req)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`)), Request: req}, nil
	})
	browser := "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/157.0.0.0 Safari/537.36"
	for _, u := range []string{"https://hackclub.slack.com/api/users.info", "https://edgeapi.slack.com/cache/E1/users/info", "https://a.slack-edge.com/x.png", "https://example.com/x"} {
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		req.Header.Set("User-Agent", browser)
		req.Header.Set("sec-ch-ua", `"Chromium";v="157"`)
		req.Header.Set("Sec-Fetch-Site", "same-site")
		req.Header.Set("Origin", "https://app.slack.com")
		req.Header.Set("Referer", "https://app.slack.com/client/T1")
		res, err := fetch(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	for _, r := range got[:3] {
		if ua := r.Header.Get("User-Agent"); ua != slack.UserAgent() {
			t.Errorf("%s: User-Agent %q, want %q", r.URL.Host, ua, slack.UserAgent())
		}
		for k := range r.Header {
			if slack.BrowserOnlyHeader(k) {
				t.Errorf("%s: sent %s", r.URL.Host, k)
			}
		}
	}
	if o := got[3]; o.Header.Get("User-Agent") != browser || o.Header.Get("Origin") == "" {
		t.Errorf("a non-Slack host's headers changed: %v", o.Header)
	}
}

// Background traffic on a busy workspace (messages in channels opened
// earlier, profile changes of people no row draws, badge and thread
// events) used to cost a frame and JS work each: Karim's window drew at
// 10% GPU on Windows while nothing on it changed.

// patchedViews patches the messages slice and reads the general channel's
// first message's view and the DM's, so both have conversions.
func patchedViews(t *testing.T, h *harness) (genTS, dmTS string) {
	t.Helper()
	h.js(`globalThis.__un = api.messages.patchMessageText((t) => t.replace(/job/g, '***')); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	genTS, dmTS = "1700000001.000100", "1700000010.000100"
	eventually(t, 3*time.Second, "the views", func() bool {
		_, a := h.tt.MessageView(chGen, genTS)
		_, b := h.tt.MessageView(dmAlice, dmTS)
		return a && b
	})
	return genTS, dmTS
}

// A change to a view the UI hasn't read lately (a channel left, so no row
// reads it) marks it stale and draws nothing; one the UI reads still
// redraws. Every message, update or delete in any channel opened this
// session redrew the main window.
func TestOffScreenViewsDrawNothing(t *testing.T) {
	h := newHarness(t)
	v := &h.tt.ui.views
	v.mu.Lock()
	v.onScreen = int64(100 * time.Millisecond) // the window in short, for the test
	v.mu.Unlock()
	genTS, dmTS := patchedViews(t, h)
	// the UI moves on to the DM: only its views are read from now on
	time.Sleep(150 * time.Millisecond)
	for i := 0; i < 3; i++ {
		h.tt.MessageView(dmAlice, dmTS)
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // the worker done with them
	n0, ep0 := h.ui.invalidations.Load(), h.tt.ViewEpoch()
	h.tt.mirror.onEvent(core.Event{Type: "update", Channel: chGen, TS: genTS})
	h.tt.mirror.onEvent(core.Event{Type: "message", Channel: chGen, TS: "1700000099.000100"})
	h.tt.mirror.onEvent(core.Event{Type: "delete", Channel: chGen, TS: "1700000003.000300"})
	time.Sleep(80 * time.Millisecond) // past send's 8 ms flush
	if n := h.ui.invalidations.Load() - n0; n != 0 {
		t.Errorf("events in a channel no row reads now redrew the window %d times", n)
	}
	// nor do the rows on screen read their views again for them
	// (ViewEpoch): every event in any channel had every row read all its
	// views again in the next frame
	if ep := h.tt.ViewEpoch(); ep != ep0 {
		t.Errorf("events in a channel no row reads now moved the view epoch %d times", ep-ep0)
	}
	// the DM, on screen: its change redraws, and its rows read again
	h.tt.mirror.onEvent(core.Event{Type: "update", Channel: dmAlice, TS: dmTS})
	eventually(t, 2*time.Second, "a redraw for the DM the UI reads", func() bool { return h.ui.invalidations.Load() > n0 })
	if h.tt.ViewEpoch() == ep0 {
		t.Error("a change to the DM on screen left the view epoch: its rows would wait out their 250 ms")
	}
	// the left channel's view is stale all the same: read again, it's
	// fetched again
	f0 := h.tt.ui.views.fetches.Load()
	h.tt.MessageView(chGen, genTS)
	eventually(t, 2*time.Second, "the left channel's view fetched again", func() bool { return h.tt.ui.views.fetches.Load() > f0 })
}

// api.redux.refresh (Message Logger's, on every edit and delete it logs,
// in any channel) asks JS again for the views on screen; only one that
// comes back changed moves the epoch and redraws. It asked for a frame
// every time, which the rows on screen then skipped (inside their 250 ms,
// the epoch where it was): the window drew for nothing, and a view the
// refresh did change stayed as it was until something else redrew.
func TestRefreshRedrawsOnlyChanges(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__mark = ''; globalThis.__un = api.messages.patchMessageText((t) => t + globalThis.__mark); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	const ts = "1700000001.000100"
	eventually(t, 3*time.Second, "the view", func() bool { _, ok := h.tt.MessageView(chGen, ts); return ok })
	time.Sleep(100 * time.Millisecond) // the worker done
	v := &h.tt.ui.views
	n0, ep0, f0 := h.ui.invalidations.Load(), h.tt.ViewEpoch(), v.fetches.Load()
	h.js(`api.redux.refresh(); return 1`)
	eventually(t, 2*time.Second, "the refresh asking JS again", func() bool { return v.fetches.Load() > f0 })
	time.Sleep(80 * time.Millisecond)
	if n := h.ui.invalidations.Load() - n0; n != 0 {
		t.Errorf("a refresh that changed nothing on screen redrew the window %d times", n)
	}
	if h.tt.ViewEpoch() != ep0 {
		t.Error("a refresh that changed nothing on screen moved the view epoch")
	}
	// one that changes what the view says: a redraw, and the epoch moves
	h.js(`globalThis.__mark = ' (refreshed)'; api.redux.refresh(); return 1`)
	eventually(t, 3*time.Second, "the refreshed view, a redraw and the epoch moved", func() bool {
		m, ok := h.tt.MessageView(chGen, ts)
		return ok && strings.HasSuffix(m.Text, " (refreshed)") && h.ui.invalidations.Load() > n0 && h.tt.ViewEpoch() != ep0
	})
}

// jsInvalidations wraps __taut.invalidate to record, in JS, each call's
// changes.
func jsInvalidations(t *testing.T, h *harness) func() [][]change {
	t.Helper()
	h.js(`globalThis.__inv = []; const inv = __taut.invalidate
		__taut.invalidate = (changes) => { __inv.push(changes); return inv(changes) }; return 1`)
	return func() [][]change {
		var out [][]change
		h.jsInto(`return globalThis.__inv`, &out)
		return out
	}
}

// A profile change goes to JS only for a member it read (since its last
// change): JS reads the store as it is when it first reads one. Every
// status change of anyone posted JS a task that re-ran every store
// listener; a busy workspace's flood swamped the runtime, Go's renders
// waiting behind it.
func TestMemberChangesOnlyForWhatJSHolds(t *testing.T) {
	h := newHarness(t)
	calls := jsInvalidations(t, h)
	var id string
	h.jsInto(`return api.redux.getRawState().members['UBOB']?.id ?? ''`, &id)
	if id != "UBOB" {
		t.Fatalf("JS read members.UBOB as %q", id)
	}
	members := func() []string {
		var out []string
		for _, cs := range calls() {
			for _, c := range cs {
				if c.Slice == "members" {
					out = append(out, c.Keys...)
				}
			}
		}
		return out
	}
	for i := 0; i < 20; i++ {
		h.tt.mirror.onEvent(core.Event{Type: "user", UserID: "UALICE"}) // never read by JS
	}
	time.Sleep(150 * time.Millisecond)
	if got := members(); len(got) != 0 {
		t.Errorf("JS got member changes %v for members it never read", got)
	}
	h.tt.mirror.onEvent(core.Event{Type: "user", UserID: "UBOB"})
	eventually(t, 2*time.Second, "Bob's change in JS", func() bool { return slices.Contains(members(), "UBOB") })
	// JS dropped Bob then: until it reads him again, his changes are no news
	n := len(members())
	h.tt.mirror.onEvent(core.Event{Type: "user", UserID: "UBOB"})
	time.Sleep(150 * time.Millisecond)
	if got := members(); len(got) != n {
		t.Errorf("Bob's second change, before JS read him again, went to JS: %v", got)
	}
	// JS reads him again: his next change is news again
	h.jsInto(`return api.redux.getRawState().members['UBOB']?.id ?? ''`, &id)
	h.tt.mirror.onEvent(core.Event{Type: "user", UserID: "UBOB"})
	eventually(t, 2*time.Second, "Bob's change after JS read him again", func() bool { return len(members()) > n })
	// JS lists the members: it may hold any of them, so every change goes
	var keys int
	h.jsInto(`return Object.keys(api.redux.getRawState().members).length`, &keys)
	h.tt.mirror.onEvent(core.Event{Type: "user", UserID: "UALICE"})
	eventually(t, 2*time.Second, "Alice's change once JS listed the members", func() bool { return slices.Contains(members(), "UALICE") })
}

// While an invalidate task waits behind a busy runtime, later batches join
// it: one task for the burst, not one per 8 ms batch.
func TestInvalidationsJoinTheQueuedTask(t *testing.T) {
	h := newHarness(t)
	calls := jsInvalidations(t, h)
	busy := make(chan struct{})
	h.rt().rt.Post(func(*jsrt.Ctx) { <-busy }) // the runtime busy for a while
	for i := 0; i < 10; i++ {
		h.tt.mirror.invalidate("typing")
		time.Sleep(20 * time.Millisecond) // a batch each (8 ms flush)
	}
	close(busy)
	var n int
	eventually(t, 2*time.Second, "the typing changes in JS", func() bool {
		n = 0
		for _, cs := range calls() {
			for _, c := range cs {
				if c.Slice == "typing" {
					n++
				}
			}
		}
		return n > 0
	})
	time.Sleep(100 * time.Millisecond)
	tasks := 0
	for _, cs := range calls() {
		for _, c := range cs {
			if c.Slice == "typing" {
				tasks++
				break
			}
		}
	}
	if tasks > 2 {
		t.Errorf("10 batches while the runtime was busy ran %d invalidate tasks; want them joined into 1 (2 at most)", tasks)
	}
}

// Raw passthrough events (badge counts, a thread marked read, Slack's
// pref_change before the prefs are fetched, a followed thread's
// notification) change nothing a conversion reads: they re-converted every
// message and redrew the window. A names event converts again only what
// read its ids, an emoji change only what used the emoji.
func TestRawEventsConvertNothing(t *testing.T) {
	h := newHarness(t)
	genTS, _ := patchedViews(t, h)
	const reactedTS = "1700000002.000200" // a :tada: reaction
	eventually(t, 3*time.Second, "the reacted message's view", func() bool { _, ok := h.tt.MessageView(chGen, reactedTS); return ok })
	time.Sleep(100 * time.Millisecond)
	v := &h.tt.ui.views
	g0, r0 := v.convGen(chGen, genTS), v.convGen(chGen, reactedTS)
	n0 := h.ui.invalidations.Load()
	for _, ev := range []core.Event{
		{Type: "badge_counts_updated"}, {Type: "thread_marked"}, {Type: "update_thread_state"}, {Type: "pref_change"},
		{Type: "desktop_notification", Channel: chGen}, {Type: "file_trash"}, {Type: "team"}, {Type: "team_prefs"},
		{Type: "prefs"}, // a pref no conversion reads (core marks neither NamePrefs nor DocPrefs)
		{Type: "names", Users: []string{"UCAROL"}}, // a member no conversion read
		{Type: "emoji_changed", Name: "partyparrot"},
		// a mark of the open channel's newest message (core.Mark, then
		// Slack's channel_marked echo): nothing a conversion reads
		{Type: "marked", Channel: chGen, TS: genTS}, {Type: "marked", Channel: chGen, TS: reactedTS},
		{Type: "draft", Channel: chGen, TS: genTS}, {Type: "typing", Channel: chGen, TS: genTS},
	} {
		h.tt.mirror.onEvent(ev)
	}
	time.Sleep(80 * time.Millisecond)
	if g, r := v.convGen(chGen, genTS), v.convGen(chGen, reactedTS); g != g0 || r != r0 {
		t.Errorf("events no conversion reads moved the generations (%d → %d, %d → %d)", g0, g, r0, r)
	}
	if n := h.ui.invalidations.Load() - n0; n != 0 {
		t.Errorf("they redrew %d times", n)
	}
	// an emoji one message used (its :tada: reaction): that message only
	h.tt.mirror.onEvent(core.Event{Type: "emoji_changed", Name: "tada"})
	if g, r := v.convGen(chGen, genTS), v.convGen(chGen, reactedTS); g != g0 || r == r0 {
		t.Errorf(":tada: changed: generations %d → %d (a message without it), %d → %d (the one with it)", g0, g, r0, r)
	}
	// what every conversion reads: every message
	h.tt.mirror.onEvent(core.Event{Type: "experiments"})
	if v.convGen(chGen, genTS) == g0 {
		t.Error("the experiment groups changed and a conversion kept its generation")
	}
}

// A message event for a message no view converted keeps no generation:
// every message, update and delete workspace-wide added one, and at
// maxConvKeys all conversions started over.
func TestUnconvertedMessagesKeepNoGeneration(t *testing.T) {
	h := newHarness(t)
	genTS, _ := patchedViews(t, h)
	v := &h.tt.ui.views
	for i := 0; i < 50; i++ {
		v.bumpConv(chOther, strings.Repeat("1", 10)+".0"+string(rune('0'+i%10))+"0000")
	}
	v.bumpConv(chGen, "1700000099.000100") // in the channel, never converted
	v.gmu.Lock()
	n := 0
	for k := range v.msgGen {
		if k.slice == chOther {
			n++
		}
	}
	_, kept := v.msgGen[viewSK{chGen, "1700000099.000100"}]
	v.gmu.Unlock()
	if n != 0 || kept {
		t.Errorf("generations kept for messages with no conversion: %d of another channel's, the channel's own: %v", n, kept)
	}
	g := v.convGen(chGen, genTS)
	v.bumpConv(chGen, genTS) // converted: its generation moves
	if v.convGen(chGen, genTS) == g {
		t.Error("a converted message's event left its generation")
	}
}

// A refetch of a bucket whose bytes didn't change decodes nothing, and one
// where one message changed decodes that message.
func TestRefetchDecodesOnlyWhatChanged(t *testing.T) {
	h := newHarness(t)
	genTS, _ := patchedViews(t, h)
	const ts2 = "1700000002.000200"
	eventually(t, 3*time.Second, "a second view", func() bool { _, ok := h.tt.MessageView(chGen, ts2); return ok })
	v := &h.tt.ui.views
	refetch := func() {
		t.Helper()
		f0 := v.fetches.Load()
		h.tt.mirror.invalidate("messages", chGen)
		time.Sleep(30 * time.Millisecond) // the mirror's post
		eventually(t, 3*time.Second, "the refetch", func() bool {
			h.tt.MessageView(chGen, genTS)
			h.tt.MessageView(chGen, ts2)
			return v.fetches.Load() > f0
		})
		time.Sleep(50 * time.Millisecond)
	}
	before, _ := h.tt.MessageView(chGen, genTS)
	d0 := decodedMessages.Load()
	refetch()
	if d := decodedMessages.Load() - d0; d != 0 {
		t.Errorf("a refetch of the same bucket decoded %d messages", d)
	}
	if after, _ := h.tt.MessageView(chGen, genTS); docID(after) != docID(before) {
		t.Error("the unchanged view was converted again")
	}
	// one message edited in core: that one decodes again
	h.app.S.SetLatest(chGen, []slack.Message{
		{Type: "message", TS: genTS, User: "UALICE", Text: "the job fair is tomorrow"},
		{Type: "message", TS: ts2, User: "UBOB", Text: "see https://example.com/?utm_source=x", Reactions: []slack.Reaction{{Name: "tada", Count: 2, Users: []string{"UALICE", selfID}}}},
		{Type: "message", TS: "1700000003.000300", User: selfID, Text: "hello there"},
	}, false)
	d1 := decodedMessages.Load()
	refetch()
	if d := decodedMessages.Load() - d1; d != 1 {
		t.Errorf("a refetch after one message changed decoded %d messages; want 1", d)
	}
	if after, _ := h.tt.MessageView(chGen, genTS); !strings.Contains(after.Text, "tomorrow") {
		t.Errorf("the edited message's view: %q", after.Text)
	}
}

// InjectedMessages checks core once per call however many messages a
// plugin injected (it was once per message: a scan of the timeline and of
// every cached thread each, 4 times a second per open list).
func TestInjectedMessagesOneStorePass(t *testing.T) {
	h := newHarness(t)
	var injected []map[string]any
	for _, ts := range []string{"1700000004.000400", "1700000005.000500", "1700000006.000600"} {
		injected = append(injected, map[string]any{"type": "message", "channel": chGen, "ts": ts, "user": "UBOB", "text": "kept by a logger " + ts})
	}
	b, _ := json.Marshal(injected)
	h.js(`globalThis.__un = api.messages.injectMessages(() => ` + string(b) + `); return 1`)
	eventually(t, 3*time.Second, "the injected messages", func() bool { return len(h.tt.InjectedMessages(chGen)) == 3 })
	p0 := h.tt.ui.views.held.Load()
	for i := 0; i < 4; i++ {
		h.tt.InjectedMessages(chGen)
	}
	if n := h.tt.ui.views.held.Load() - p0; n != 4 {
		t.Errorf("4 calls for 3 injected messages made %d store passes; want 4", n)
	}
	// and what core holds is still left out
	h.app.S.SetLatest(chGen, []slack.Message{{Type: "message", TS: "1700000005.000500", User: "UBOB", Text: "core has it now"}}, false)
	got := h.tt.InjectedMessages(chGen)
	var tss []string
	for _, m := range got {
		tss = append(tss, m.TS)
	}
	if slices.Contains(tss, "1700000005.000500") || len(tss) != 2 {
		t.Errorf("injected after core got one of them: %v", tss)
	}
}

// A change that lands while a message's conversion runs (after it read
// the store, before it was indexed) leaves that conversion stale: it asks
// for a frame, moves the view epoch (so a list re-reads at once, not 250
// ms later: the frame it asked for came and went inside a row's
// viewRefresh, and an idle window drew no other), and the next read makes
// it again with the new name.
func TestChangeDuringFirstConversion(t *testing.T) {
	h := newHarness(t)
	const fileTS = "1700000007.000700"
	h.app.S.SetLatest(chAnn, []slack.Message{{Type: "message", TS: fileTS, User: "UALICE", Text: "the board",
		Files: []slack.File{{ID: "F0BOARD02", Name: "board.pdf", Title: "Board", Mimetype: "application/pdf", Filetype: "pdf", PrettyType: "PDF", Mode: "hosted", User: "UBOB"}}}}, false)
	h.js(`globalThis.__un = api.messages.patchMessageText((t) => t.replace(/board/g, 'BOARD')); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	var once sync.Once
	var epAt uint64
	var invAt int64
	hook := func(k viewSK) {
		if k != (viewSK{chAnn, fileTS}) {
			return
		}
		once.Do(func() { // Bob renames himself while it's being made
			u := *mustUser(h.app.S, "UBOB")
			u.Profile.DisplayName = "robert"
			h.app.S.PutUsers([]slack.User{u})
			h.tt.mirror.noteConv(core.Event{Type: "user", UserID: "UBOB"})
			epAt, invAt = h.tt.ViewEpoch(), h.ui.invalidations.Load()
		})
	}
	convDone.Store(&hook)
	t.Cleanup(func() { convDone.Store(nil) })
	var first core.Message
	eventually(t, 3*time.Second, "the file message's view", func() bool {
		var ok bool
		first, ok = h.tt.MessageView(chAnn, fileTS)
		return ok
	})
	if h.tt.ViewEpoch() == epAt {
		t.Error("the stale conversion left the view epoch: a list would wait out its 250 ms to read again")
	}
	if h.ui.invalidations.Load() == invAt {
		t.Error("the stale conversion asked for no frame")
	}
	again, _ := h.tt.MessageView(chAnn, fileTS)
	if docID(again) == docID(first) || !strings.Contains(fileOwners(again), "robert") {
		t.Errorf("the read after it got owners %q (the stale one: %v); want robert's", fileOwners(again), docID(again) == docID(first))
	}
}

// fileOwners are the uploader names m's Doc shows.
func fileOwners(m core.Message) string {
	var out []string
	for _, b := range m.Doc.Blocks {
		if b.File != nil {
			out = append(out, b.File.Uploader)
		}
	}
	return strings.Join(out, ",")
}
