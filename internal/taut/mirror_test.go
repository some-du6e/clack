package taut

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

func TestMirror(t *testing.T) {
	t.Run("WholeJSONSameAsMarshal", testWholeJSONSameAsMarshal)
	t.Run("FingerprintsInPlace", testFingerprintsInPlace)
	t.Run("MirrorUserPrefsKeepsEveryPref", testMirrorUserPrefsKeepsEveryPref)
	t.Run("MirrorUsergroups", testMirrorUsergroups)
	t.Run("MirrorBotDeleted", testMirrorBotDeleted)
	t.Run("MirrorManualPresenceIsTheViewersChoice", testMirrorManualPresenceIsTheViewersChoice)
	t.Run("MirrorMessageKeepsPluginFields", testMirrorMessageKeepsPluginFields)
	t.Run("SlickInjectKeepsLiveThread", testSlickInjectKeepsLiveThread)
	t.Run("SendCheckArgs", testSendCheckArgs)
	t.Run("ErrWithStack", testErrWithStack)
	t.Run("InstalledSHA256", testInstalledSHA256)
	t.Run("OriginalKeepsSlot", testOriginalKeepsSlot)
	t.Run("SliceKeysOnPrototype", testSliceKeysOnPrototype)
	t.Run("MemberAvatarURLs", testMemberAvatarURLs)
	t.Run("MemberFieldsAvatars", testMemberFieldsAvatars)
	t.Run("ViewCacheNoUIWaitWhileJSRuns", testViewCacheNoUIWaitWhileJSRuns)
	t.Run("MessageViewConvertedOnceUntilChanged", testMessageViewConvertedOnceUntilChanged)
	t.Run("ViewCacheStaleWhileInFlight", testViewCacheStaleWhileInFlight)
	t.Run("ViewCacheAsksAgainWhenInvalidatedInFlight", testViewCacheAsksAgainWhenInvalidatedInFlight)
	t.Run("ViewCacheRetriesWhatJSDidntAnswer", testViewCacheRetriesWhatJSDidntAnswer)
	t.Run("ViewCacheMemory", testViewCacheMemory)
	t.Run("EvictionKeepsWhatCoreKept", testEvictionKeepsWhatCoreKept)
	t.Run("ViewCacheDropMembers", testViewCacheDropMembers)
	t.Run("LongBucketKeepsEntries", testLongBucketKeepsEntries)
}

// TestBucketJSONSameAsBucket: the messages slice's JSON the host hands JS
// (bucketJSON, written directly) decodes to exactly what encoding/json
// made of the bucket: every message, text with quotes, backslashes,
// control characters, line and paragraph separators and invalid UTF-8,
// blocks as Slack sent them, and a long text of many lines.
func TestBucketJSONSameAsBucket(t *testing.T) {
	h := newHarness(t)
	m := h.tt.mirror
	long := strings.Repeat("abcdefgh\n", 20000)
	blocks := json.RawMessage(`[{"type":"rich_text","block_id":"b1","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"x \"y\" <z>"}]}]}]`)
	extra := []slack.Message{
		{Type: "message", TS: "1700000100.000100", User: "UALICE", Text: "quote \" backslash \\ tab \t nul \x00 bell \x07 ls \u2028 ps \u2029 bad \xff\xfe end <&>", Blocks: blocks},
		{Type: "message", TS: "1700000200.000100", User: "UBOB", Text: long, Blocks: json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":` + mustJSON(long) + `}]}]}]`)},
		{Type: "message", TS: "1700000300.000100", User: "UBOB", Text: ""},
	}
	tl := h.app.S.Timeline(chGen)
	if tl == nil {
		t.Fatalf("no timeline for %s", chGen)
	}
	h.app.S.SetLatest(chGen, append(append([]slack.Message(nil), tl.Msgs...), extra...), true)
	want, err := json.Marshal(m.bucket(chGen))
	if err != nil {
		t.Fatal(err)
	}
	got := m.bucketJSON(chGen)
	if !json.Valid(got) {
		t.Fatalf("bucketJSON isn't valid JSON (%d bytes)", len(got))
	}
	var a, b map[string]any
	if err := json.Unmarshal(want, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got, &b); err != nil {
		t.Fatal(err)
	}
	if len(a) != len(b) || len(b) < len(extra) {
		t.Fatalf("bucketJSON has %d messages, the bucket %d", len(b), len(a))
	}
	for ts, x := range a {
		if !reflect.DeepEqual(x, b[ts]) {
			xj, _ := json.Marshal(x)
			yj, _ := json.Marshal(b[ts])
			t.Errorf("message %s:\n bucket     %.400s\n bucketJSON %.400s", ts, xj, yj)
		}
	}
	// the order JS sees: the messages by ts, each message's keys sorted,
	// text and blocks among them, as encoding/json writes a map
	if g, w := jsonKeyOrder(t, got), jsonKeyOrder(t, want); !reflect.DeepEqual(g, w) {
		t.Errorf("bucketJSON's keys come in another order than encoding/json's:\n got  %.300v\n want %.300v", g, w)
	}
	if m.bucketJSON("C0NOSUCHCHAN") != nil {
		t.Error("a channel with no messages has a bucket")
	}
}

// jsonKeyOrder lists an object of objects' keys in the order the JSON
// writes them: each top-level key, then its object's keys.
func jsonKeyOrder(t *testing.T, raw []byte) []string {
	t.Helper()
	var top []string
	var byKey map[string]json.RawMessage
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if _, err := dec.Token(); err != nil { // {
		t.Fatal(err)
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		top = append(top, k.(string))
		if byKey == nil {
			byKey = map[string]json.RawMessage{}
		}
		byKey[k.(string)] = v
	}
	var out []string
	for _, k := range top {
		out = append(out, "@"+k)
		d := json.NewDecoder(strings.NewReader(string(byKey[k])))
		if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
			continue
		}
		for d.More() {
			mk, err := d.Token()
			if err != nil {
				t.Fatal(err)
			}
			var skip json.RawMessage
			if err := d.Decode(&skip); err != nil {
				t.Fatal(err)
			}
			out = append(out, mk.(string))
		}
	}
	return out
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// testWholeJSONSameAsMarshal: a chunked bucket written whole (wholeJSON)
// decodes to what encoding/json made of it, and the same entries always
// make the same bytes (the same-bytes check's premise).
func testWholeJSONSameAsMarshal(t *testing.T) {
	b := map[string]json.RawMessage{
		"1700000300.000100": json.RawMessage(`{"ts":"1700000300.000100","text":"a \"quoted\" <b> & line\nbreak"}`),
		"1700000100.000100": json.RawMessage(`{"ts":"1700000100.000100","blocks":[{"type":"rich_text"}],"text":"` + strings.Repeat("x", 100000) + `"}`),
		"1700000200.000100": json.RawMessage(`{"ts":"1700000200.000100","reactions":[{"name":"tada","count":2}]}`),
	}
	want, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	got := wholeJSON(b)
	var x, y any
	if json.Unmarshal(want, &x) != nil || json.Unmarshal(got, &y) != nil {
		t.Fatalf("wholeJSON %.200s isn't JSON", got)
	}
	if !reflect.DeepEqual(x, y) {
		t.Errorf("wholeJSON decodes to something else than encoding/json's:\n%.300s\n%.300s", got, want)
	}
	if string(wholeJSON(b)) != string(got) {
		t.Error("the same entries made different bytes")
	}
	if string(wholeJSON(nil)) != "null" {
		t.Errorf("a nil bucket is %s", wholeJSON(nil))
	}
}

// TestMirrorFileInitialComment: a mirrored message's file carries Slack's
// own initial_comment, the object as Slack sent it (its empty and zero
// fields too), not whether there is one; a file without one has none.
// Synthetic message.
func TestMirrorFileInitialComment(t *testing.T) {
	h := newHarness(t)
	var sm slack.Message
	raw := `{"type":"message","ts":"1700000800.000100","user":"UALICE","text":"","upload":true,"files":[` +
		`{"id":"F0SYNTH0001","name":"a.txt","mimetype":"text/plain","user":"UALICE",` +
		`"initial_comment":{"id":"Fc0SYNTH0001","created":0,"timestamp":1700000800,"user":"UALICE","comment":"","is_intro":true}},` +
		`{"id":"F0SYNTH0002","name":"b.txt","mimetype":"text/plain","user":"UALICE"}]}`
	if err := json.Unmarshal([]byte(raw), &sm); err != nil {
		t.Fatal(err)
	}
	h.app.S.SetLatest("C0FILES", []slack.Message{sm}, false)
	var got map[string]any
	h.jsInto(`
		const m = T.redux.getRawState().messages.C0FILES['1700000800.000100']
		return { comment: m.files[0].initial_comment, none: 'initial_comment' in m.files[1] }`, &got)
	want := map[string]any{"id": "Fc0SYNTH0001", "created": float64(0), "timestamp": float64(1700000800), "user": "UALICE", "comment": "", "is_intro": true}
	if !reflect.DeepEqual(got["comment"], want) {
		t.Errorf("files[0].initial_comment = %#v, Slack's %#v", got["comment"], want)
	}
	if got["none"] != false {
		t.Errorf("a file without an initial_comment has one: %v", got["none"])
	}
}

// A channel's messages fingerprint is the same every time while nothing
// changed, however many threads are cached: the sweep re-sends the slice
// to JS when it differs, and a fingerprint that walked the threads in map
// order re-rendered every messages-reading plugin's rows every 750 ms.
func TestMessagesFingerprintStable(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 12; i++ {
		root := fmt.Sprintf("17000001%02d.000100", i)
		h.app.S.SetThread(chGen, root, []slack.Message{
			{Type: "message", TS: root, User: "UALICE", Text: "root", ThreadTS: root, ReplyCount: 1},
			{Type: "message", TS: fmt.Sprintf("17000002%02d.000100", i), User: "UBOB", Text: "reply", ThreadTS: root},
		})
	}
	m := h.tt.mirror
	fp := m.messagesFP(chGen)
	for i := 0; i < 50; i++ {
		if got := m.messagesFP(chGen); got != fp {
			t.Fatalf("fingerprint changed with nothing changed (%x then %x)", fp, got)
		}
	}
}

// The fingerprints hash in place: the values hash/fnv gave over the bytes
// the copying code built, with next to no allocation (the sweep runs them
// for every watched channel and member every 750 ms).
func testFingerprintsInPlace(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 3; i++ {
		root := fmt.Sprintf("17000003%02d.000100", i)
		h.app.S.SetThread(chGen, root, []slack.Message{
			{Type: "message", TS: root, User: "UALICE", Text: "root", ThreadTS: root, ReplyCount: 1,
				Reactions: []slack.Reaction{{Name: "eyes", Count: 2}}, Edited: &slack.Edited{TS: "1700000400.000100"}},
			{Type: "message", TS: fmt.Sprintf("17000004%02d.000100", i), User: "UBOB", Text: "reply", ThreadTS: root, Subtype: "thread_broadcast"},
		})
	}
	old := func() uint64 {
		f := fnv.New64a()
		write := func(sm *slack.Message) {
			f.Write([]byte(sm.TS))
			if sm.Edited != nil {
				f.Write([]byte(sm.Edited.TS))
			}
			f.Write([]byte(strconv.Itoa(sm.ReplyCount)))
			f.Write([]byte(strconv.Itoa(len(sm.Text))))
			for _, r := range sm.Reactions {
				f.Write([]byte(r.Name))
				f.Write([]byte(strconv.Itoa(r.Count)))
			}
			f.Write([]byte(strconv.Itoa(len(sm.Files))))
			f.Write([]byte(sm.Subtype))
		}
		if tl := h.app.S.Timeline(chGen); tl != nil {
			for i := range tl.Msgs {
				write(&tl.Msgs[i])
			}
		}
		threads := h.app.S.ThreadsIn(chGen)
		roots := make([]string, 0, len(threads))
		for r := range threads {
			roots = append(roots, r)
		}
		sort.Strings(roots)
		for _, r := range roots {
			f.Write([]byte(r))
			for i := range threads[r] {
				write(&threads[r][i])
			}
		}
		return f.Sum64()
	}
	m := h.tt.mirror
	if got, want := m.messagesFP(chGen), old(); got != want {
		t.Fatalf("messages fingerprint %x, the copying code's %x", got, want)
	}
	u, _ := h.app.S.RawUser("UALICE")
	f := fnv.New64a()
	f.Write([]byte(strconv.FormatInt(u.Updated, 10)))
	f.Write([]byte(u.Name + "\x00" + u.RealName + "\x00" + u.Profile.DisplayName + "\x00" + u.Profile.StatusText + "\x00" + u.Profile.StatusTextCanonical + "\x00" + u.Profile.StatusEmoji + "\x00" + u.Profile.Image72))
	if got := m.memberFP("UALICE"); got != f.Sum64() {
		t.Fatalf("member fingerprint %x, the concatenating code's %x", got, f.Sum64())
	}
	if raceOn {
		return // the race detector's instrumentation allocates
	}
	if a := testing.AllocsPerRun(50, func() { m.messagesFP(chGen) }); a > 3 {
		t.Errorf("messagesFP: %.0f allocations a call (the thread keys' slice and the closure at most)", a)
	}
	if a := testing.AllocsPerRun(50, func() { m.memberFP("UALICE") }); a > 0 {
		t.Errorf("memberFP: %.0f allocations a call", a)
	}
	fpCh := m.channelFP(chGen)
	if fpCh == 0 {
		t.Fatal("channelFP returned 0 for existing channel")
	}
	if a := testing.AllocsPerRun(50, func() { m.channelFP(chGen) }); a > 0 {
		t.Errorf("channelFP: %.0f allocations a call", a)
	}
	// Mutating a synthetic channel field must change channelFP so sweep() invalidates it.
	if c, ok := h.app.S.Conv(chGen); ok {
		cp := *c
		cp.Topic = &slack.Purpose{Value: "synthetic updated topic", Creator: "UALICE", LastSet: 1700000001}
		h.app.S.PutConv(cp)
		if m.channelFP(chGen) == fpCh {
			t.Error("channelFP did not change after Topic update")
		}
	}
}

// TestMirrorHoldsJumpWindows: a jump's window (core's store windows) is in
// the mirror as Slack's messages store and channelHistory hold every
// slice: messages[ch] has its messages, channelHistory[ch] lists it as a
// slice of its own before the timeline's, its arrival changes messages'
// fingerprint (the sweep sends it to JS), and Held counts its messages
// (InjectedMessages doesn't take them for a plugin's). The mirror held the
// timeline and the threads only: plugins never saw a window's messages,
// and its rows drew unpatched.
func TestMirrorHoldsJumpWindows(t *testing.T) {
	h := newHarness(t)
	m := h.tt.mirror
	// the timeline with older pages beyond it: a whole history (no older
	// page) takes any older stretch in (timelineMeets), leaving no window
	tl := h.app.S.Timeline(chGen)
	if tl == nil {
		t.Fatalf("no timeline for %s", chGen)
	}
	h.app.S.SetLatest(chGen, tl.Msgs, true)
	fp := m.messagesFP(chGen)
	old := []slack.Message{
		{Type: "message", TS: "1600000100.000100", User: "UALICE", Text: "an old message"},
		{Type: "message", TS: "1600000200.000100", User: "UBOB", Text: "another old one"},
	}
	if _, merged := h.app.S.AddWindow(chGen, old, old[0].TS, old[1].TS, true, true, h.app.S.LiveSeq()); merged {
		t.Fatal("the old stretch joined the timeline; the test needs a window")
	}
	if m.messagesFP(chGen) == fp {
		t.Error("the window left messages' fingerprint as it was: the sweep never sends it to JS")
	}
	b := m.bucket(chGen)
	for _, x := range old {
		if b[x.TS] == nil {
			t.Errorf("messages[%s] lacks the window's %s", chGen, x.TS)
		}
	}
	hist, _ := m.history(chGen).(map[string]any)
	slices, _ := hist["slices"].([]any)
	var first []string
	if len(slices) > 0 {
		if s0, ok := slices[0].(map[string]any); ok {
			first, _ = s0["timestamps"].([]string)
		}
	}
	if len(slices) != 2 || len(first) != 2 || first[0] != old[0].TS || first[1] != old[1].TS {
		t.Errorf("channelHistory[%s]: %d slices, the first %v; want the window's (%s, %s) and then the timeline's", chGen, len(slices), first, old[0].TS, old[1].TS)
	}
	if held := h.app.S.Held(chGen, []store.MsgKey{{TS: old[0].TS}, {TS: old[1].TS}}); !held[0] || !held[1] {
		t.Errorf("Held %v for the window's messages: InjectedMessages takes them for a plugin's own", held)
	}
}

// TestFetchedMessageMarkedOnce: a load that brings a message the plugins'
// slice holds as a copy fetched by id (a jump's window around the message
// its thread lookup fetched: core.ReplyThread hydrates it first) doesn't
// mark it again: it was in JS's copy already (the bucket holds fetched
// copies; one new to the store was marked as it landed, the fetched hook),
// and a second mark held its view a JS round trip more. A message the
// slice lacks is marked, as edit-latency's MessagesAdded has it.
func TestFetchedMessageMarkedOnce(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__un = T.redux.patchSlice('messages', (ch, b) => b); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	m := h.tt.mirror
	m.watch("messages", chGen, m.messagesFP(chGen)) // JS read #general's messages before the load
	const fetched, fresh = "1600000100.000100", "1600000200.000100"
	h.app.S.PutFetched(chGen, []slack.Message{{Type: "message", TS: fetched, User: "UALICE", Text: "fetched by id"}}, h.app.S.LiveSeq())
	if b := m.bucket(chGen); b[fetched] == nil {
		t.Fatalf("messages[%s] lacks the message fetched by id", chGen)
	}
	v := &h.tt.ui.views
	ver := func(ts string) uint64 {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.msgVer[msgKey{chGen, ts}]
	}
	f0, n0 := ver(fetched), ver(fresh)
	h.tt.MessagesAdded(chGen, []string{fetched, fresh})
	if ver(fetched) != f0 {
		t.Errorf("a message fetched by id, in the plugins' slice already, was marked again")
	}
	if ver(fresh) == n0 {
		t.Errorf("a message the plugins' slice lacked wasn't marked")
	}
}

// state.userPrefs is the whole users.prefs.get map, not only the prefs Clack
// parses (SlimMessageBox, BetterHuddles and ReplyActions read others).
func testMirrorUserPrefsKeepsEveryPref(t *testing.T) {
	h := newHarness(t)
	h.app.S.SetRawPrefs(map[string]json.RawMessage{
		"msg_input_sticky_composer": json.RawMessage(`true`),
		"dnd_end_hour":              json.RawMessage(`"08:00"`),
	})
	var got map[string]any
	h.jsInto(`
		const p = T.redux.getRawState().userPrefs
		return { sticky: p.msg_input_sticky_composer, end: p.dnd_end_hour, use: p.emoji_use }
	`, &got)
	if got["sticky"] != true || got["end"] != "08:00" || got["use"] != "{}" {
		t.Errorf("userPrefs = %v", got)
	}
}

// userGroups carries team_id, auto_type and the fetched members, and
// userGroupMembership holds the viewer's groups.
func testMirrorUsergroups(t *testing.T) {
	h := newHarness(t)
	h.app.S.PutUsergroup(slack.Usergroup{ID: "S0GROUP01", Handle: "crew", Name: "Crew", UserCount: 2, TeamID: "T0TEAM001"})
	h.app.S.SetGroupUsers("S0GROUP01", []string{"UALICE", "UBOB"}, false)
	h.app.S.SetMyUsergroups([]string{"S0GROUP01"})
	var got map[string]any
	h.jsInto(`
		const s = T.redux.getRawState()
		const g = s.userGroups.S0GROUP01
		return { team: g?.team_id, users: g?.users?.join(), mine: s.userGroupMembership.S0GROUP01?.isMember }
	`, &got)
	if got["team"] != "T0TEAM001" || got["users"] != "UALICE,UBOB" || got["mine"] != true {
		t.Errorf("user group = %v", got)
	}
}

func testMirrorBotDeleted(t *testing.T) {
	h := newHarness(t)
	h.app.S.PutBot("B0GONE001", store.BotInfo{Name: "Old Bot", Deleted: true})
	var got map[string]any
	h.jsInto(`return { deleted: T.redux.getRawState().bots.B0GONE001?.deleted }`, &got)
	if got["deleted"] != true {
		t.Errorf("bots.B0GONE001.deleted = %v, want true", got["deleted"])
	}
}

// An idle viewer is away without having set themselves away.
func testMirrorManualPresenceIsTheViewersChoice(t *testing.T) {
	h := newHarness(t)
	h.app.S.Lock()
	h.app.S.Self.ManualPresence = "active"
	h.app.S.Presence[selfID] = "away"
	h.app.S.Unlock()
	var got map[string]any
	h.jsInto(`return { mp: T.redux.getRawState().members.`+selfID+`?.manual_presence }`, &got)
	if got["mp"] != "active" {
		t.Errorf("manual_presence = %v, want active", got["mp"])
	}
}

// Fields Clack doesn't read still reach plugins.
func testMirrorMessageKeepsPluginFields(t *testing.T) {
	var sm slack.Message
	if err := json.Unmarshal([]byte(`{"type":"message","ts":"1700000000.000100","text":"x",
		"team":"T0TEAM001","user_team":"T0TEAM002","source_team":"T0TEAM003",
		"delegate_sender_user_id":"UALICE","user_profile":{"name":"alice"}}`), &sm); err != nil {
		t.Fatal(err)
	}
	e := messageJSON("C0SYNTH01", &sm)
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"team": "T0TEAM001", "user_team": "T0TEAM002", "source_team": "T0TEAM003", "delegate_sender_user_id": "UALICE"} {
		if got[k] != want {
			t.Errorf("%s = %v, want %s", k, got[k], want)
		}
	}
	if p, _ := got["user_profile"].(map[string]any); p["name"] != "alice" {
		t.Errorf("user_profile = %v", got["user_profile"])
	}
	if _, ok := got["is_pending"]; ok {
		t.Error("a confirmed message has is_pending")
	}
}

// Slick's injectMessages restores a saved message without rolling back the
// live copy's thread.
func testSlickInjectKeepsLiveThread(t *testing.T) {
	h := newHarness(t)
	sm, ok := h.app.S.Find(chGen, "1700000001.000100")
	if !ok {
		t.Fatal("no seeded message")
	}
	sm.ReplyCount = 3
	tl := h.app.S.Timeline(chGen)
	msgs := append(tl.Msgs[:0:0], tl.Msgs...)
	for i := range msgs {
		if msgs[i].TS == sm.TS {
			msgs[i] = sm
		}
	}
	h.app.S.SetLatest(chGen, msgs, false)
	var got map[string]any
	h.jsInto(`
		const saved = { type: 'message', channel: '`+chGen+`', ts: '1700000001.000100', text: 'saved copy', reply_count: 0 }
		const off = T.messages.injectMessages(() => [saved], { liveThread: true })
		const m = T.getState().messages.`+chGen+`['1700000001.000100']
		const out = { text: m.text, replies: m.reply_count }
		off()
		return out
	`, &got)
	if got["text"] != "saved copy" || got["replies"] != float64(3) {
		t.Errorf("injected message = %v", got)
	}
}

// TestReactionsOfFetchedMessages: a message the store holds only as
// fetched by id (Activity's and Saved's hydration, the Threads view's
// getView: store.PutFetched) has its reactions in the reactions slice, as
// Slack's one messages store has them, and keys and get agree on every
// key: keys("reactions") lists the message through VisitMessages, so get
// must find it too (Store.Find leaves fetched messages out; FindHeld
// doesn't).
func TestReactionsOfFetchedMessages(t *testing.T) {
	h := newHarness(t)
	m := h.tt.mirror
	const ch, ts = "C0FETCHONLY", "1700000400.000100"
	if _, ok := h.app.S.Find(ch, ts); ok {
		t.Fatalf("fixture: %s/%s is already held", ch, ts)
	}
	h.app.S.PutFetched(ch, []slack.Message{{Type: "message", TS: ts, User: "UALICE", Text: "from Activity",
		Reactions: []slack.Reaction{{Name: "tada", Count: 2, Users: []string{"UALICE", "UBOB"}}}}}, h.app.S.LiveSeq())
	if _, ok := h.app.S.Find(ch, ts); ok {
		t.Fatalf("fixture: Find holds the fetched-only %s/%s, so this test proves nothing", ch, ts)
	}
	key := "message-" + ts + "-" + ch
	listed := false
	for _, k := range m.keys("reactions") {
		if k == key {
			listed = true
		}
		if m.get("reactions", k) == nil {
			t.Errorf("keys(\"reactions\") lists %s, but get(\"reactions\", %q) is undefined", k, k)
		}
	}
	if !listed {
		t.Fatalf("keys(\"reactions\") doesn't list the fetched message's %s", key)
	}
	rs, ok := m.get("reactions", key).([]any)
	if !ok || len(rs) != 1 {
		t.Fatalf("get(\"reactions\", %q) = %#v, want the message's one reaction", key, m.get("reactions", key))
	}
	r, _ := rs[0].(map[string]any)
	if r["name"] != "tada" {
		t.Errorf("the reaction is %#v, want tada", r)
	}
}

// TestHistoryHiddenFollowsPatches: a patch that filters channelHistory,
// as Slick's HideResolved filters help channels' tickets, reaches the
// UI's lists through HistoryHidden: the timestamps it took out of the key
// a list shows, told whenever the store changes. The patch here reads
// viewUiState too, as HideResolved does to keep a linked message shown: a
// jump's highlight (SetViewHighlight, Slack's {[channel]: {highlightTs},
// ts}) brings the message back with no change to channelHistory, and a
// navigation without one takes it out again. JS watches just the key the
// list asked for; unpatched, nothing is hidden.
func TestHistoryHiddenFollowsPatches(t *testing.T) {
	h := newHarness(t)
	const gone, kept = "1700000002.000200", "1700000001.000100"
	if got, ok := h.tt.HistoryHidden(chGen); got != nil || !ok {
		t.Fatalf("unpatched: %v (%v), want nothing hidden", got, ok)
	}
	h.js(`globalThis.__unpatchHistory = T.redux.patchState((st) => !st.channelHistory ? st : ({
		...st,
		channelHistory: T.redux.mapEntries(st.channelHistory, (key, hist) => {
			if (key !== '` + chGen + `' || !Array.isArray(hist?.slices)) return hist
			const linked = st.viewUiState?.['` + chGen + `']?.['` + chGen + `']?.highlightTs
			return { ...hist, slices: hist.slices.map((s) => ({ ...s, timestamps: s.timestamps.filter((ts) => ts !== '` + gone + `' || ts === linked) })) }
		}),
	}))
	return null`)
	hidden := func(what string, want ...string) {
		t.Helper()
		eventually(t, 5*time.Second, what, func() bool {
			got, ok := h.tt.HistoryHidden(chGen)
			if !ok || got.Len() != len(want) {
				return false
			}
			for _, ts := range want {
				if !got.Has(ts) {
					return false
				}
			}
			return true
		})
	}
	hidden("the message the patch took out", gone)
	if got, _ := h.tt.HistoryHidden(chGen); got.Has(kept) {
		t.Errorf("%s hidden: the patch kept it", kept)
	}
	if keys := h.tt.historyKeys(); !slices.Equal(keys, []string{chGen}) {
		t.Errorf("JS watches %v, want just the list's %s", keys, chGen)
	}

	// a jump to it: the patch keeps the highlighted message, and the
	// change is viewUiState's alone
	h.tt.SetViewHighlight(chGen, gone)
	hidden("nothing hidden with the message highlighted")
	var ui map[string]any
	h.jsInto(`return T.redux.getRawState().viewUiState?.['`+chGen+`'] ?? null`, &ui)
	if hl, _ := ui[chGen].(map[string]any); hl["highlightTs"] != gone || ui["ts"] != gone {
		t.Errorf("viewUiState[%s] = %v, want {%s: {highlightTs: %s}, ts: %s}", chGen, ui, chGen, gone, gone)
	}
	// a navigation with no message to start at drops the highlight
	h.tt.SetViewHighlight(chGen, "")
	hidden("the message hidden again after a plain navigation", gone)
	ui = nil // Unmarshal into a map keeps the keys the new JSON hasn't
	h.jsInto(`return T.redux.getRawState().viewUiState?.['`+chGen+`'] ?? null`, &ui)
	if hl, _ := ui[chGen].(map[string]any); hl == nil || hl["highlightTs"] != nil || ui["ts"] != nil {
		t.Errorf("viewUiState[%s] after the plain navigation = %v, want {%s: {}}", chGen, ui, chGen)
	}

	// the patch gone: nothing hidden
	h.js(`globalThis.__unpatchHistory(); return null`)
	eventually(t, 5*time.Second, "nothing hidden unpatched", func() bool {
		got, ok := h.tt.HistoryHidden(chGen)
		return ok && got == nil
	})
}

// TestChannelHistoryFollowsLoads: channelHistory as JS read it before a
// channel's history loaded follows the load with no event, as Slack's
// reducer makes the slice the load's. A help channel opened for the first
// time was read before its history came (its list asks at once), JS kept
// that read (a missing entry is cached too), and HideResolved, filtering
// what JS read, hid nothing: the mirror's sweep now sees the history JS
// holds change (historyFP), and a load the UI's model takes in
// (MessagesAdded) tells JS at once. A thread reply isn't in the history,
// and a reaction doesn't change it.
func TestChannelHistoryFollowsLoads(t *testing.T) {
	h := newHarness(t)
	const ch = "C0LOADS001"
	const ts1, ts2, ts3, reply = "1700000101.000100", "1700000102.000100", "1700000103.000100", "1700000104.000100"
	h.app.S.PutConv(slack.Conversation{ID: ch, Name: "loads", IsChannel: true, IsMember: true, NumMembers: 3})
	// a patch of channelHistory, as HideResolved's (MessagesAdded's path)
	h.js(`globalThis.__unpatchLoads = T.redux.patchState((st) => st); return null`)
	t.Cleanup(func() { h.js(`globalThis.__unpatchLoads?.(); return null`) })
	listed := func() []string {
		var ts []string
		h.jsInto(`const hist = T.redux.getRawState().channelHistory?.['`+ch+`']
		return hist ? hist.slices.flatMap((s) => s.timestamps) : null`, &ts)
		return ts
	}
	if got := listed(); got != nil {
		t.Fatalf("before any load JS lists %v, want no history", got)
	}
	msg := func(ts string) slack.Message {
		return slack.Message{Type: "message", TS: ts, User: "U0ALICE01", Text: "synthetic message " + ts}
	}
	h.app.S.SetLatest(ch, []slack.Message{msg(ts1), msg(ts2)}, false)
	eventually(t, 5*time.Second, "the first load in JS's history, with no event", func() bool {
		return slices.Equal(listed(), []string{ts1, ts2})
	})
	before := h.tt.mirror.historyFP(ch)
	withReaction := msg(ts2)
	withReaction.Reactions = []slack.Reaction{{Name: "white_check_mark", Count: 1, Users: []string{"U0ALICE01"}}}
	r := msg(reply)
	r.ThreadTS = ts1
	h.app.S.SetLatest(ch, []slack.Message{msg(ts1), withReaction, r}, false)
	if got := h.tt.mirror.historyFP(ch); got != before {
		t.Error("a reaction or a thread reply changed the history's fingerprint: neither is in it")
	}
	// a newer page the model takes in
	h.app.S.SetLatest(ch, []slack.Message{msg(ts1), withReaction, r, msg(ts3)}, false)
	h.tt.MessagesAdded(ch, []string{ts3})
	eventually(t, 5*time.Second, "the page in JS's history", func() bool {
		return slices.Equal(listed(), []string{ts1, ts2, ts3})
	})
}

// Regression tests for bugs found running Taut's plugins live in Clack
// (docs/PLUGINS-live.md).

// Taut calls send checks as check(blocks, {channelId, threadTs}); HaikuWarning
// and OwlMode destructure the second argument, so a single context argument
// threw and the message went out unchecked.
func testSendCheckArgs(t *testing.T) {
	h := newHarness(t)
	h.js(`
		globalThis.__seen = []
		api.composer.addSendCheck(async (blocks, { channelId, threadTs }) => {
			__seen.push({ n: blocks.length, type: blocks[0]?.type ?? '', ch: channelId, ts: threadTs ?? '' })
			return blocks.length !== 2
		})
		return 1`)
	eventually(t, 2*time.Second, "send check registered", h.tt.HasSendChecks)
	one := json.RawMessage(`[{"type":"rich_text","elements":[]}]`)
	two := json.RawMessage(`[{"type":"rich_text","elements":[]},{"type":"rich_text","elements":[]}]`)
	if !h.tt.SendCheck(h.ctx(), ComposerContext{Kind: "thread", ChannelID: chGen, ThreadTs: "1700000001.000100", Blocks: one}) {
		t.Error("a passing check held the message back")
	}
	if h.tt.SendCheck(h.ctx(), ComposerContext{Kind: "channel", ChannelID: chGen, Blocks: two}) {
		t.Error("a check returning false didn't hold the message back")
	}
	var seen []struct {
		N        int
		Type, Ch string
		Ts       string
	}
	h.jsInto(`return __seen`, &seen)
	if len(seen) != 2 || seen[0].N != 1 || seen[0].Type != "rich_text" || seen[0].Ch != chGen || seen[0].Ts != "1700000001.000100" ||
		seen[1].N != 2 || seen[1].Ts != "" {
		t.Errorf("checks saw %+v", seen)
	}
}

func testErrWithStack(t *testing.T) {
	err := &jsrt.JSError{Name: "TypeError", Message: "not a function", Stack: "    at f (a.js:1)\n    at g (b.js:2)\n"}
	if got := errWithStack(err); got != "TypeError: not a function [at f (a.js:1) | at g (b.js:2)]" {
		t.Errorf("errWithStack = %q", got)
	}
	if got := errWithStack(errors.New("plain")); got != "plain" {
		t.Errorf("errWithStack(plain) = %q", got)
	}
	if got := logArg([]any{"MessageSender", []byte("{}")}); got != "MessageSender" {
		t.Errorf("logArg = %q", got)
	}
}

// The plugin Library compares the installed file's sha256 with its index.
func testInstalledSHA256(t *testing.T) {
	h := newHarness(t)
	code := pluginJS(`class LibHash extends TautPlugin { static id = 'LibHash'; static pluginName = 'Lib Hash'; static description = 'd'; static authors = ['jeremy']; static defaultConfig = { enabled: false }; start() {} stop() {} }; return LibHash`)
	if h.tt.InstalledSHA256("LibHash") != "" {
		t.Fatal("hash before install")
	}
	h.install(code, false)
	sum := sha256.Sum256(code)
	if got := h.tt.InstalledSHA256("LibHash"); got != hex.EncodeToString(sum[:]) {
		t.Errorf("InstalledSHA256 = %q", got)
	}
	for _, bad := range []string{"", "../config", "a/b", ".hidden"} {
		if h.tt.InstalledSHA256(bad) != "" {
			t.Errorf("InstalledSHA256(%q) read a file", bad)
		}
	}
}

// A patch that renders <Original> with new props (BetterTypingIndicator's
// <Original firstTyper={…}/>) keeps the Go slot it was mounted for, so Clack
// still draws the native ("no native component for TypingNames" live). A
// fresh instance of the same component inside it doesn't inherit the slot.
func testOriginalKeepsSlot(t *testing.T) {
	h := newHarness(t)
	h.js(`
		const R = globalThis.React
		api.patchComponent('TypingNames', (Original) => () => R.createElement('span', null,
			R.createElement(Original, { firstTyper: 'Ann', severalPeopleAreTyping: false }),
			R.createElement(T.slackComponent('TypingNames'), { __original: true, firstTyper: 'Bob' })))
		return 1`)
	nodes := h.render(4242, "TypingNames", map[string]any{"$slot": 7, "firstTyper": "x"})
	var found []map[string]any
	var walk func([]any)
	walk = func(ns []any) {
		for _, x := range ns {
			m, ok := x.(map[string]any)
			if !ok {
				continue
			}
			if m["t"] == "@" && m["n"] == "TypingNames" {
				found = append(found, m)
			}
			if kids, ok := m["c"].([]any); ok {
				walk(kids)
			}
		}
	}
	walk(nodes)
	if len(found) != 2 {
		t.Fatalf("TypingNames nodes: %v", nodes)
	}
	p0, _ := found[0]["p"].(map[string]any)
	p1, _ := found[1]["p"].(map[string]any)
	if p0["$slot"] != float64(7) || p0["firstTyper"] != "Ann" {
		t.Errorf("Original with new props: %v", p0)
	}
	if _, ok := p1["$slot"]; ok || p1["firstTyper"] != "Bob" {
		t.Errorf("a fresh instance inherited the slot: %v", p1)
	}
}

// Slack's store keeps a slice's keys on its prototype, at both levels of
// messages, and LastSeen scans them there; Clack's proxy reported
// Object.prototype, so LastSeen never saw a cached message.
func testSliceKeysOnPrototype(t *testing.T) {
	h := newHarness(t)
	var got struct {
		Channels []string
		TS       []string
		User     string
		Members  bool
	}
	h.jsInto(`
		const st = T.redux.getStore().getState()
		const keys = (v) => Object.keys(Object.getPrototypeOf(v))
		const chs = keys(st.messages)
		const b = st.messages['`+chGen+`']
		return { Channels: chs, TS: keys(b), User: b['1700000001.000100']?.user ?? '', Members: keys(st.members).includes('UALICE') }`, &got)
	found := false
	for _, c := range got.Channels {
		found = found || c == chGen
	}
	tsFound := false
	for _, ts := range got.TS {
		tsFound = tsFound || ts == "1700000001.000100"
	}
	if !found || !tsFound || got.User == "" || !got.Members {
		t.Errorf("keys on the prototype: %+v", got)
	}
}

// showNotification's message is the stored message in Slack's shape.
func TestSlackMessage(t *testing.T) {
	h := newHarness(t)
	m := h.tt.SlackMessage(chGen, "1700000001.000100")
	if m == nil || m["user"] != "UALICE" || m["channel"] != chGen || m["text"] != "the job fair is today" {
		t.Errorf("SlackMessage = %v", m)
	}
	if h.tt.SlackMessage(chGen, "1.2") != nil {
		t.Error("a message that isn't cached")
	}
	var nilT *Taut
	if nilT.SlackMessage(chGen, "1700000001.000100") != nil {
		t.Error("nil Taut")
	}
}

// Edge profiles carry avatar_hash and no image_* URLs; the members mirror
// fills them in like Slack's client (WhoReacted drew no reactor avatars).
func testMemberAvatarURLs(t *testing.T) {
	h := newHarness(t)
	h.app.S.PutUsers([]slack.User{{ID: "UAVATAR1", Name: "ava", TeamID: teamID, Profile: slack.Profile{AvatarHash: "g5d230ad5be8"}},
		{ID: "UAVATAR2", Name: "own", Profile: slack.Profile{AvatarHash: "abc", Image48: "https://example.com/own-48.png"}}})
	var got struct{ A24, A48, B48, B24 string }
	h.jsInto(`
		const m = T.redux.getStore().getState().members
		return { A24: m.UAVATAR1?.profile?.image_24 ?? '', A48: m.UAVATAR1?.profile?.image_48 ?? '',
			B48: m.UAVATAR2?.profile?.image_48 ?? '', B24: m.UAVATAR2?.profile?.image_24 ?? '' }`, &got)
	if got.A24 != "https://ca.slack-edge.com/"+teamID+"-UAVATAR1-g5d230ad5be8-24" || got.A48 == "" {
		t.Errorf("filled URLs: %+v", got)
	}
	if got.B48 != "https://example.com/own-48.png" || got.B24 == "" {
		t.Errorf("Slack's own URLs are kept, missing ones filled: %+v", got)
	}
}

// A plugin's members.getMember (useMember too) for a member the store
// doesn't hold, never fetched or evicted from the members cache
// (store/members.go): ensureMembersArePresent fetches it (edge
// users/info), and the JS side reads it at once instead of the absent
// entry it had cached, as Slack's selectors see the upsert. An evicted
// member is gone from state.members, as from Slack's store.
func TestGetMemberFetchesMissing(t *testing.T) {
	h := newHarness(t)
	h.api.mu.Lock()
	h.api.reply["edge/"+entID+"/users/info"] = map[string]any{"ok": true, "results": []map[string]any{
		{"id": "UCAROL01", "name": "carol", "real_name": "Carol Example", "profile": map[string]any{"display_name": "carol", "real_name": "Carol Example"}},
	}}
	h.api.mu.Unlock()
	var got struct {
		Before bool    `json:"before"`
		Name   *string `json:"name"`
		Ms     float64 `json:"ms"`
	}
	h.jsInto(`
		const before = T.redux.getRawState().members.UCAROL01 === undefined
		const t0 = Date.now()
		const m = await api.members.getMember('UCAROL01')
		return {before, name: m?.real_name ?? null, ms: Date.now() - t0}`, &got)
	if !got.Before || got.Name == nil || *got.Name != "Carol Example" {
		t.Fatalf("getMember: before=%v name=%v", got.Before, got.Name)
	}
	if got.Ms > 2500 { // getMember's retry waits 3 s: the first read saw it
		t.Errorf("getMember took %.0f ms (a retry: the first read saw the stale entry)", got.Ms)
	}
	if len(h.api.called("edge/"+entID+"/users/info")) == 0 {
		t.Error("users/info wasn't asked")
	}

	// evicted: gone from state.members once the mirror hears of it
	h.app.S.SetMembersSizeForDebug(1, 1)
	gone := h.app.EvictMembers()
	h.app.S.SetMembersSizeForDebug(-1, -1)
	if len(gone) == 0 {
		t.Fatal("nothing evicted")
	}
	eventually(t, 3*time.Second, "the evicted member gone from the mirror", func() bool {
		var absent bool
		h.jsInto(`return T.redux.getRawState().members.UCAROL01 === undefined && T.redux.getRawState().members.UALICE === undefined`, &absent)
		return absent
	})
}

// A member patch that only renames must not shrink the large pictures to
// image_72; one that swaps the picture must not leave the old face behind.
func testMemberFieldsAvatars(t *testing.T) {
	for _, c := range []struct {
		name, profile   string
		want72, want192 string
		want512         string
	}{
		{"rename only", `{"image_72":"a72","image_192":"a192","image_512":"a512"}`, "a72", "a192", "a512"},
		{"no large sizes", `{"image_72":"a72"}`, "a72", "a192", "a512"},
		{"swaps every size", `{"image_72":"b72","image_192":"b192","image_512":"b512"}`, "b72", "b192", "b512"},
		{"swaps image_72 only", `{"image_72":"b72","image_192":"a192","image_512":"a512"}`, "b72", "b72", "b72"},
		{"no picture", `{}`, "a72", "a192", "a512"},
	} {
		f := decodeMember(json.RawMessage(`{"id":"U0SYNTH","profile":` + c.profile + `}`))
		a, b, d := f.Avatars("a72", "a192", "a512")
		if a != c.want72 || b != c.want192 || d != c.want512 {
			t.Errorf("%s: %q %q %q, want %q %q %q", c.name, a, b, d, c.want72, c.want192, c.want512)
		}
	}
}

// api.redux.refresh renders again every patch that calls usePatchVersion:
// Show Real User's MessageWrapper patch on every row, Message Logger's
// rows, and Message Logger refreshes on every edit and delete it logs.
// That was about 1,000 patches in a long channel, each re-rendering its
// native, re-serializing its props (a message's blocks and all) and
// sending its root's same tree to Go again. Natives are memoized now: a
// patch that hands its <Original> what it had stops there (the native
// doesn't render), and its root sends nothing; a change to what the
// patch draws around it, or to the native's props, still goes, and so
// does a portal mounted under the native after the refreshes it skipped.
func TestRefreshSendsNoSameTree(t *testing.T) {
	h := newHarness(t)
	h.js(`
		const R = globalThis.React
		// count the MessageWrapper native's renders (wrapped before taut
		// first asks for it)
		globalThis.__nativeRenders = 0
		const native = globalThis.__clack.native
		let counted
		globalThis.__clack.native = (name) => {
			const C = native(name)
			if (name !== 'MessageWrapper') return C
			counted ??= function CountedNative(props) {
				globalThis.__nativeRenders++
				return C(props)
			}
			return counted
		}
		globalThis.__variant = ''
		globalThis.__label = 'a'
		api.patchComponent('MessageWrapper', (Original) => (props) => {
			const v = api.redux.usePatchVersion()
			// Show Real User's shape: the msg memo follows the patch version
			const msg = R.useMemo(() => props.msg, [props.msg, v])
			return R.createElement('div', { className: 'x-wrap' + globalThis.__variant }, R.createElement(Original, { ...props, msg, label: globalThis.__label }))
		})
		return 1`)
	eventually(t, 3*time.Second, "MessageWrapper patched", func() bool {
		h.ui.mu.Lock()
		defer h.ui.mu.Unlock()
		return has(h.ui.patched, "MessageWrapper")
	})
	const root = 6101
	msg := map[string]any{"type": "message", "channel": chGen, "ts": "1700000001.000100", "user": "UALICE", "text": "the job fair is today",
		"blocks": []any{map[string]any{"type": "rich_text", "block_id": "b", "elements": []any{map[string]any{"type": "rich_text_section",
			"elements": []any{map[string]any{"type": "text", "text": "the job fair is today"}}}}}}}
	nodes := h.render(root, "MessageWrapper", map[string]any{"msg": msg, "channelId": chGen, "viewContext": "message_pane"})
	native := findNative(nodes, "MessageWrapper")
	if !hasClass(nodes, "x-wrap") || native == nil {
		t.Fatalf("first tree: %v", nodes)
	}
	renders := func() int {
		var n int
		h.jsInto(`return globalThis.__nativeRenders`, &n)
		return n
	}
	if renders() == 0 {
		t.Fatal("the MessageWrapper native's renders weren't counted: taut made it before the test wrapped it")
	}
	drain := func(r uint64) int {
		n := 0
		for {
			select {
			case got := <-h.ui.treeCh:
				if got == r {
					n++
				}
			default:
				return n
			}
		}
	}
	time.Sleep(200 * time.Millisecond)
	drain(root)

	n0 := renders()
	for i := 0; i < 5; i++ {
		h.js(`api.redux.refresh(); return 1`)
	}
	time.Sleep(400 * time.Millisecond)
	if n := drain(root); n != 0 {
		t.Errorf("5 refreshes that change nothing the patch draws sent its root's tree %d times; want 0", n)
	}
	if n := renders() - n0; n != 0 {
		t.Errorf("5 refreshes rendered the native %d times; the patch handed it what it had (memoized natives)", n)
	}

	// a refresh that changes what the patch draws around the native sends
	// it, and the native, whose props are the same, still doesn't render
	h.js(`globalThis.__variant = ' x-two'; api.redux.refresh(); return 1`)
	eventually(t, 3*time.Second, "the patch's new class", func() bool {
		return strings.Contains(string(h.rawTree(root)), "x-two")
	})
	if n := renders() - n0; n != 0 {
		t.Errorf("a change around the native rendered it %d times", n)
	}
	// one that changes the native's props renders it
	h.js(`globalThis.__label = 'b'; api.redux.refresh(); return 1`)
	eventually(t, 3*time.Second, "the native's new props", func() bool {
		return strings.Contains(string(h.rawTree(root)), `"label":"b"`)
	})
	if renders() == n0 {
		t.Error("new props didn't render the native")
	}

	// a portal Go mounts under the native after all that still renders
	k, _ := native["k"].(float64)
	if k == 0 {
		t.Fatalf("no k on the native: %v", native)
	}
	const child = 6102
	props, _ := json.Marshal(map[string]any{"msg": msg, "isInteractive": true})
	h.tt.Bridge().RenderIn(child, root, int64(k), "MessageSender", props)
	eventually(t, 3*time.Second, "the portal's tree", func() bool {
		return strings.Contains(string(h.rawTree(child)), `"n":"MessageSender"`)
	})
}

// The patched-view cache the UI reads during layout (MessageView,
// InjectedMessages): Karim's freeze reports of 2026-11-15 had the UI
// goroutine waiting on its lock while a fetch decoded a 124 KB bucket once
// per message, and decoding and converting the same views every frame.

// docID tells conversions apart: a cached conversion hands out the same
// blocks, a new one new blocks.
func docID(m core.Message) uintptr { return reflect.ValueOf(m.Doc.Blocks).Pointer() }

func rawEvent(typ, subtype, ch string, body map[string]any) slack.Event {
	body["type"] = typ
	if subtype != "" {
		body["subtype"] = subtype
	}
	if ch != "" {
		body["channel"] = ch
	}
	raw, _ := json.Marshal(body)
	cj, _ := json.Marshal(ch)
	return slack.Event{Type: typ, Subtype: subtype, Channel: cj, Raw: raw}
}

func testViewCacheNoUIWaitWhileJSRuns(t *testing.T) {
	h := newHarness(t)
	// a long channel: 400 messages of about 1 KB, a 400 KB bucket
	const n = 400
	msgs := make([]slack.Message, n)
	for i := range msgs {
		msgs[i] = slack.Message{Type: "message", TS: fmt.Sprintf("1700001%03d.000100", i), User: "UALICE",
			Text: fmt.Sprintf("message %d %s", i, strings.Repeat("filler words ", 80))}
	}
	h.app.S.SetLatest(chAnn, msgs, false)
	// a messages patch whose every bucket read can be made slow
	h.js(`globalThis.__slow = 0
		globalThis.__un = T.redux.patchSlice('messages', (ch, b) => {
			if (globalThis.__slow) { const t0 = Date.now(); while (Date.now() - t0 < globalThis.__slow) {} }
			return b
		})
		return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	// a frame: every row asks for its view
	frame := func() (worst time.Duration, ok int) {
		for i := range msgs {
			t0 := time.Now()
			if _, got := h.tt.MessageView(chAnn, msgs[i].TS); got {
				ok++
			}
			worst = max(worst, time.Since(t0))
		}
		return worst, ok
	}
	eventually(t, 20*time.Second, "every message's view", func() bool { _, ok := frame(); return ok == n })

	h.js(`globalThis.__slow = 300; return 1`)
	f0 := h.tt.ui.views.fetches.Load()
	h.tt.mirror.invalidate("messages", chAnn) // all 400 stale: refreshed by bucket reads of 300 ms each
	var worst time.Duration
	frames := 0
	for dl := time.Now().Add(1500 * time.Millisecond); time.Now().Before(dl); frames++ {
		w, ok := frame()
		if ok != n {
			t.Fatalf("frame %d: %d of %d views while they refreshed (the last value must stay)", frames, ok, n)
		}
		worst = max(worst, w)
		time.Sleep(4 * time.Millisecond)
	}
	if worst > 30*time.Millisecond {
		t.Errorf("a MessageView call took %v while JS was busy: the UI waited on the cache", worst)
	}
	// each stale key asked of JS once per invalidation (the mirror marks
	// twice), not once per frame that missed while JS was busy
	if b := h.tt.ui.views.fetches.Load() - f0; b > 4 {
		t.Errorf("%d fetch batches over %d frames", b, frames)
	}
}

func testMessageViewConvertedOnceUntilChanged(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__un = api.messages.patchMessageText((t) => t.replace(/job/g, '***')); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	const ts = "1700000001.000100"
	var m core.Message
	eventually(t, 3*time.Second, "the view", func() bool {
		var ok bool
		m, ok = h.tt.MessageView(chGen, ts)
		return ok
	})
	if m.Text != "the *** fair is today" {
		t.Fatalf("view %q", m.Text)
	}
	f0 := h.tt.ui.views.fetches.Load()
	for i := 0; i < 50; i++ { // frames with nothing changed
		again, ok := h.tt.MessageView(chGen, ts)
		if !ok || docID(again) != docID(m) {
			t.Fatalf("frame %d: an unchanged view was converted again (ok %v)", i, ok)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if f := h.tt.ui.views.fetches.Load(); f != f0 {
		t.Errorf("%d fetches for an unchanged view", f-f0)
	}

	// an edit: core's event, the mirror, a new value from JS, converted once
	h.app.Inject(rawEvent("message", "message_changed", chGen, map[string]any{"ts": "1700000099.000100",
		"message": map[string]any{"type": "message", "ts": ts, "user": "UALICE", "text": "the job fair moved to friday",
			"edited": map[string]any{"user": "UALICE", "ts": "1700000099.000100"}}}))
	eventually(t, 3*time.Second, "the edited view", func() bool {
		m2, _ := h.tt.MessageView(chGen, ts)
		return m2.Text == "the *** fair moved to friday"
	})

	// a reaction: the message's state in core
	h.app.Inject(rawEvent("reaction_added", "", "", map[string]any{"user": "UBOB", "reaction": "eyes",
		"item": map[string]any{"type": "message", "channel": chGen, "ts": ts}}))
	eventually(t, 3*time.Second, "the reaction", func() bool {
		m3, _ := h.tt.MessageView(chGen, ts)
		for _, r := range m3.Reactions {
			if r.Name == "eyes" {
				return true
			}
		}
		return false
	})

	// what the conversion reads besides the value: the viewer's highlight
	// words (the JS value doesn't change)
	before, _ := h.tt.MessageView(chGen, ts)
	if highlighted(before, "friday") {
		t.Fatal("highlighted before any keyword")
	}
	h.app.S.Lock()
	p, muted := h.app.S.Prefs, h.app.S.Muted
	h.app.S.Unlock()
	p.Keywords = []string{"friday"}
	h.app.S.SetPrefs(p, muted)
	h.tt.mirror.onEvent(core.Event{Type: "prefs", DocPrefs: true}) // as core marks it (noteDocChange)
	after, _ := h.tt.MessageView(chGen, ts)
	if !highlighted(after, "friday") {
		t.Errorf("a new highlight word didn't reach the cached view")
	}
	// a caller whose copy just changed gets a new conversion
	if fresh, _ := h.tt.MessageViewChanged(chGen, ts); docID(fresh) == docID(after) {
		t.Errorf("MessageViewChanged handed out the cached conversion")
	}
}

func highlighted(m core.Message, word string) bool {
	var walk func(bs []richtext.Block) bool
	walk = func(bs []richtext.Block) bool {
		for _, b := range bs {
			for _, sp := range b.Spans {
				if sp.Style&richtext.Highlight != 0 && strings.Contains(sp.Text, word) {
					return true
				}
			}
			if walk(b.Children) {
				return true
			}
		}
		return false
	}
	return walk(m.Doc.Blocks)
}

func TestInjectedMessagesDecodedOnce(t *testing.T) {
	h := newHarness(t)
	const ts = "1700000005.000500"
	h.js(`globalThis.__un = api.messages.injectMessages(() => [{type: 'message', channel: '` + chGen + `', ts: '` + ts + `', user: 'UBOB', text: 'kept by a logger'}])
		return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	var got []core.Message
	eventually(t, 3*time.Second, "the injected message", func() bool {
		got = h.tt.InjectedMessages(chGen)
		return len(got) == 1
	})
	if got[0].TS != ts || got[0].Text != "kept by a logger" {
		t.Fatalf("injected %+v", got[0])
	}
	f0 := h.tt.ui.views.fetches.Load()
	for i := 0; i < 50; i++ {
		again := h.tt.InjectedMessages(chGen)
		if len(again) != 1 || docID(again[0]) != docID(got[0]) {
			t.Fatalf("call %d: the bucket was decoded or converted again", i)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if f := h.tt.ui.views.fetches.Load(); f != f0 {
		t.Errorf("%d fetches with nothing changed", f-f0)
	}
	// core gets the message (the real copy of a pending send, say): no
	// longer injected, before any refetch
	h.app.S.Upsert(chGen, slack.Message{Type: "message", TS: ts, User: "UBOB", Text: "kept by a logger"})
	if again := h.tt.InjectedMessages(chGen); len(again) != 0 {
		t.Errorf("a message core has came back as injected: %d", len(again))
	}
}

// testViewCacheStaleWhileInFlight: a value asked of JS before an
// invalidation and delivered after it is stale, so the change shows.
func testViewCacheStaleWhileInFlight(t *testing.T) {
	h := newHarness(t)
	v := &h.tt.ui.views
	k := viewKey{"messages", chGen, "1700000001.000100"}
	v.mu.Lock()
	g := v.groupLocked(viewSK{k.slice, k.key})
	asked := v.seq // the worker takes the batch
	v.mu.Unlock()
	v.stale("messages", chGen) // the change lands while JS answers
	v.mu.Lock()
	e := &viewEntry{raw: json.RawMessage(`{}`), ver: asked}
	g.subs[k.sub] = e
	stale := v.staleLocked(e, g, k.slice)
	v.mu.Unlock()
	if !stale {
		t.Fatal("a value asked for before an invalidation counts as fresh")
	}
	v.mu.Lock()
	e.ver = v.seq
	fresh := !v.staleLocked(e, g, k.slice)
	v.mu.Unlock()
	if !fresh {
		t.Fatal("a value asked for after the last invalidation counts as stale")
	}
	// whole-slice and staleAll marks
	v.stale("messages", "")
	v.mu.Lock()
	s1 := v.staleLocked(e, g, k.slice)
	e.ver = v.seq
	v.mu.Unlock()
	v.staleAll()
	v.mu.Lock()
	s2 := v.staleLocked(e, g, k.slice)
	v.mu.Unlock()
	if !s1 || !s2 {
		t.Fatalf("slice-wide %v, staleAll %v", s1, s2)
	}
}

// cached is the entry under messages/ch/ts and whether it's fresh, read
// without asking for it (entry() would ask again, which an idle window
// never does).
func cached(v *viewCache, ch, ts string) (*viewEntry, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	g := v.groups[viewSK{"messages", ch}]
	if g == nil {
		return nil, false
	}
	e := g.subs[ts]
	return e, e != nil && !v.staleLocked(e, g, "messages")
}

// The review's interleaving (perf-plugin-ui-thread, 2026-11-16): an edit
// is invalidated while JS is busy; the fetch it starts is queued ahead of
// the mirror's "invalidate" post, so JS answers with the old bytes after
// the mirror marked the view stale again, and the frame that mark asked
// for was turned away because the key was in flight. The worker must ask
// again by itself, and redraw once the new value is in: an idle window
// gets no other frame.
func testViewCacheAsksAgainWhenInvalidatedInFlight(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__un = api.messages.patchMessageText((t) => t.replace(/job/g, '***')); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	const ts = "1700000001.000100"
	eventually(t, 3*time.Second, "the view", func() bool { _, ok := h.tt.MessageView(chGen, ts); return ok })
	v := &h.tt.ui.views

	// the JS thread busy until released
	block := make(chan struct{})
	h.rt().rt.Post(func(*jsrt.Ctx) { <-block })
	// the edit lands in core, with nothing told yet
	h.app.S.Mutate(chGen, ts, func(m *slack.Message) { m.Text = "the job fair moved to friday" })
	v.stale("messages", chGen)  // the mirror's first mark
	h.tt.MessageView(chGen, ts) // the frame for core's event: asked, queued behind the busy task
	eventually(t, 2*time.Second, "the key in flight", func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.flying[viewKey{"messages", chGen, ts}]
	})
	time.Sleep(30 * time.Millisecond) // its views call is on the JS queue
	// the mirror: stale, then post "invalidate" to JS (behind the views
	// call), mark it stale again and redraw
	h.tt.mirror.invalidate("messages", chGen)
	time.Sleep(50 * time.Millisecond)
	h.tt.MessageView(chGen, ts) // the redraw it asked for: the key is in flight
	n0 := h.ui.invalidations.Load()
	close(block) // JS: the views call (old value), then the invalidate

	// no more frames: the cache must get the edit by itself
	deadline := time.Now().Add(5 * time.Second)
	for {
		e, fresh := cached(v, chGen, ts)
		if e != nil && e.sm != nil && e.sm.Text == "the *** fair moved to friday" && fresh {
			break
		}
		if time.Now().After(deadline) {
			text := "(none)"
			if e != nil && e.sm != nil {
				text = e.sm.Text
			}
			t.Fatalf("after the in-flight answer the view is %q (fresh %v): it was never asked for again", text, fresh)
		}
		time.Sleep(20 * time.Millisecond)
	}
	eventually(t, 2*time.Second, "a redraw for the new value", func() bool { return h.ui.invalidations.Load() > n0 })
}

// A batch JS didn't answer in time is asked again a moment later, without
// waiting for a frame (an idle window might never draw one).
func testViewCacheRetriesWhatJSDidntAnswer(t *testing.T) {
	if raceOn {
		t.Skip("bounds wall-clock time around a 3 s timeout")
	}
	h := newHarness(t)
	h.js(`globalThis.__un = api.messages.patchMessageText((t) => t.replace(/job/g, '***')); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	const ts = "1700000001.000100"
	v := &h.tt.ui.views
	block := make(chan struct{})
	h.rt().rt.Post(func(*jsrt.Ctx) { <-block }) // past the views call's 3 s timeout
	h.tt.MessageView(chGen, ts)                 // asked once: the call times out
	time.Sleep(3500 * time.Millisecond)
	close(block)
	eventually(t, 5*time.Second, "the view after JS came back", func() bool {
		e, fresh := cached(v, chGen, ts)
		return e != nil && e.sm != nil && fresh
	})
}

// Conversion generations: a bump redraws when a conversion it outdates is
// cached and on screen (the UI may have converted with the old generation
// first); "names" bumps the conversions that read its ids (with none, the
// viewer's user groups: every mention's highlight), and "experiments"
// every message (a huddle message's sentence and the emoji set follow
// experiment groups).
func TestConvBumpRedraws(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__un = api.messages.patchMessageText((t) => t.replace(/job/g, '***')); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	const ts = "1700000001.000100"
	eventually(t, 3*time.Second, "the view", func() bool { _, ok := h.tt.MessageView(chGen, ts); return ok })
	v := &h.tt.ui.views

	n0 := h.ui.invalidations.Load()
	v.bumpConv(chGen, ts) // its message changed in core
	if h.ui.invalidations.Load() == n0 {
		t.Error("no redraw after the cached conversion's message changed")
	}
	n1 := h.ui.invalidations.Load()
	h.tt.mirror.onEvent(core.Event{Type: "names", Users: []string{"B0BOT"}}) // a bot no conversion read
	if h.ui.invalidations.Load() != n1 {
		t.Error("the name of a bot no conversion read redrew")
	}
	h.tt.mirror.onEvent(core.Event{Type: "names"}) // the viewer's user groups
	if h.ui.invalidations.Load() == n1 {
		t.Error("no redraw after the viewer's user groups changed")
	}
	g0 := v.convGen(chGen, ts)
	h.tt.mirror.onEvent(core.Event{Type: "experiments"})
	if v.convGen(chGen, ts) == g0 {
		t.Error("an experiments event left the conversions as they were")
	}
	g1 := v.convGen(chGen, ts)
	h.tt.mirror.onEvent(core.Event{Type: "typing", Channel: chGen, UserID: "UBOB"})
	if v.convGen(chGen, ts) != g1 {
		t.Error("a typing event outdated the conversions")
	}
}

// What a message view holds: the decoded message and its conversion, not
// the JSON as well; what core's cache pass lets go goes from here too; and
// the cache is bounded by bytes, not only by entries.
func testViewCacheMemory(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__un = api.messages.patchMessageText((t) => t.replace(/job/g, '***')); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	tss := []string{"1700000001.000100", "1700000002.000200", "1700000003.000300"}
	eventually(t, 3*time.Second, "the views", func() bool {
		for _, ts := range tss {
			if _, ok := h.tt.MessageView(chGen, ts); !ok {
				return false
			}
		}
		return true
	})
	v := &h.tt.ui.views
	for _, ts := range tss {
		e, _ := cached(v, chGen, ts)
		if e == nil || e.raw != nil || e.sum == 0 || e.rawLen == 0 || e.sm == nil {
			t.Fatalf("%s: raw kept %v, sum %x, %d bytes, decoded %v", ts, e != nil && e.raw != nil, e.sum, e.rawLen, e != nil && e.sm != nil)
		}
	}
	// a refetch with the same bytes keeps the conversion
	before, _ := h.tt.MessageView(chGen, tss[0])
	v.stale("messages", chGen)
	h.tt.MessageView(chGen, tss[0])
	eventually(t, 3*time.Second, "the refetch", func() bool { _, fresh := cached(v, chGen, tss[0]); return fresh })
	if after, _ := h.tt.MessageView(chGen, tss[0]); docID(after) != docID(before) {
		t.Error("a refetch of the same value converted it again")
	}

	// core's cache pass kept chGen from its second message on
	h.app.S.Remove(chGen, tss[0])
	h.tt.mirror.onEvent(core.Event{Type: "evicted", Channel: chGen, TS: tss[1]})
	if e, _ := cached(v, chGen, tss[0]); e != nil {
		t.Error("the evicted message's view stayed")
	}
	if e, _ := cached(v, chGen, tss[1]); e == nil {
		t.Error("a message the pass kept lost its view")
	}
	v.mu.Lock()
	n, b := v.n, v.bytes
	v.mu.Unlock()
	if n < 2 || b <= 0 {
		t.Errorf("entries %d, bytes %d after the eviction", n, b)
	}

	// past the byte budget, everything goes when the next answer lands
	v.mu.Lock()
	v.maxBytes = 1
	v.mu.Unlock()
	v.stale("messages", chGen)
	h.tt.MessageView(chGen, tss[2])
	eventually(t, 3*time.Second, "the cache dropped", func() bool {
		e, _ := cached(v, chGen, tss[1])
		return e == nil
	})
}

// Profile changes for members no conversion read, and count or badge
// events, cost nothing: no conversion generation moves, nothing converts
// again, nothing redraws (a busy workspace sends user_change many times a
// second; review of 2026-11-16). So do a channel's details and its member
// count (core's member_count, once per channel on its first open when
// users/counts lands) and tabs of a channel no conversion read: they carry
// a channel but no message, which noteConv would otherwise take as a
// change to every message. A member a conversion read (a mention, a
// file's owner) converts that message again, and only that one, whether a
// frame drew them or not (core.Message.Refs).
func TestUserEventsForUndrawnMembersCostNothing(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__un = api.messages.patchMessageText((t) => t.replace(/job/g, '***')); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	const ts = "1700000001.000100"
	var m core.Message
	eventually(t, 3*time.Second, "the view", func() bool {
		var ok bool
		m, ok = h.tt.MessageView(chGen, ts)
		return ok
	})
	v := &h.tt.ui.views
	time.Sleep(100 * time.Millisecond) // the view's fetch settled
	g0, n0 := v.convGen(chGen, ts), h.ui.invalidations.Load()
	long := time.Now().Add(-time.Minute)
	for i := 0; i < 200; i++ {
		h.tt.mirror.noteConv(core.Event{Type: "user", UserID: "UBOB", Seen: long}) // drawn a minute ago
		h.tt.mirror.noteConv(core.Event{Type: "user", UserID: "UALICE"})           // never drawn
		for _, typ := range []string{"activity_badges", "counts", "poll", "client_online", "realtime", "tabs", "bookmarks"} {
			h.tt.mirror.noteConv(core.Event{Type: typ})
		}
		h.tt.mirror.noteConv(core.Event{Type: "conv", Channel: chGen})
		h.tt.mirror.noteConv(core.Event{Type: "member_count", Channel: chGen, Conv: &core.Conv{ID: chGen, NumMembers: 42}})
	}
	if g := v.convGen(chGen, ts); g != g0 {
		t.Errorf("the conversion generation moved (%d → %d)", g0, g)
	}
	if n := h.ui.invalidations.Load(); n != n0 {
		t.Errorf("%d redraws for members nobody drew and badge events", n-n0)
	}
	if again, _ := h.tt.MessageView(chGen, ts); docID(again) != docID(m) {
		t.Error("the view was converted again")
	}

	// a member a conversion read (a file Bob owns), drawn a minute ago:
	// that conversion is made again and redraws, the others stay; a
	// status change of his converts nothing
	const fileTS = "1700000004.000400"
	h.app.S.SetLatest(chAnn, []slack.Message{{Type: "message", TS: fileTS, User: "UALICE", Text: "the job board",
		Files: []slack.File{{ID: "F0BOARD01", Name: "board.pdf", Title: "Job board", Mimetype: "application/pdf", Filetype: "pdf", PrettyType: "PDF", Mode: "hosted", User: "UBOB"}}}}, false)
	h.tt.mirror.invalidate("messages", chAnn)
	var fm core.Message
	eventually(t, 3*time.Second, "the file message's view", func() bool {
		var ok bool
		fm, ok = h.tt.MessageView(chAnn, fileTS)
		return ok && slices.Contains(fm.Refs.Members, "UBOB")
	})
	fg := v.convGen(chAnn, fileTS)
	n1 := h.ui.invalidations.Load()
	h.tt.mirror.noteConv(core.Event{Type: "user", UserID: "UBOB", Seen: long, SameNames: true})
	if v.convGen(chAnn, fileTS) != fg || h.ui.invalidations.Load() != n1 {
		t.Error("a status change of a member a conversion names converted it again or redrew")
	}
	h.tt.mirror.noteConv(core.Event{Type: "user", UserID: "UBOB", Seen: long})
	if v.convGen(chAnn, fileTS) == fg {
		t.Error("the change of a member a conversion named left it as it was")
	}
	if g := v.convGen(chGen, ts); g != g0 {
		t.Errorf("a conversion that named nobody changed moved (%d → %d)", g0, g)
	}
	if h.ui.invalidations.Load() == n1 {
		t.Error("no redraw for the change of a member a cached conversion named")
	}
	if again, _ := h.tt.MessageView(chAnn, fileTS); docID(again) == docID(fm) {
		t.Error("the conversion that named the member wasn't made again")
	}

	// a pref no conversion reads converts nothing; a names pref
	// (display_real_names, hidden_users) converts again what named a
	// member and not the rest (every prefs event converted every message)
	fg2, n3 := v.convGen(chAnn, fileTS), h.ui.invalidations.Load()
	h.tt.mirror.noteConv(core.Event{Type: "prefs"})
	if v.convGen(chAnn, fileTS) != fg2 || v.convGen(chGen, ts) != g0 || h.ui.invalidations.Load() != n3 {
		t.Error("a pref no conversion reads converted messages again or redrew")
	}
	h.tt.mirror.noteConv(core.Event{Type: "prefs", NamePrefs: true})
	if v.convGen(chAnn, fileTS) == fg2 {
		t.Error("a names pref left the conversion that named a member as it was")
	}
	if g := v.convGen(chGen, ts); g != g0 {
		t.Errorf("a names pref converted again a message that named nobody (%d → %d)", g0, g)
	}
	if h.ui.invalidations.Load() == n3 {
		t.Error("no redraw for a names pref")
	}

	// a conversion no view holds (its view went): a change to what it
	// read redraws nothing, and the index lets it go
	var slot atomic.Pointer[viewConv]
	sm := slack.Message{Type: "message", TS: "1700000005.000500", User: "UBOB", Text: "a file",
		Files: []slack.File{{ID: "F0LOOSE01", Name: "loose.pdf", Title: "Loose", Mimetype: "application/pdf", Filetype: "pdf", PrettyType: "PDF", Mode: "hosted", User: "UALICE"}}}
	first := v.conv(&slot, chGen, &sm, false)
	if !slices.Contains(first.msg.Refs.Members, "UALICE") {
		t.Fatalf("the conversion of a file Alice owns read %+v; want UALICE", first.msg.Refs)
	}
	n2 := h.ui.invalidations.Load()
	h.tt.mirror.noteConv(core.Event{Type: "user", UserID: "UALICE", Seen: long})
	if v.convGen(chGen, sm.TS) == first.gen {
		t.Error("the change of a member a conversion named left its generation")
	}
	if n := h.ui.invalidations.Load(); n != n2 {
		t.Errorf("%d redraws for a member only uncached conversions named", n-n2)
	}
	v.gmu.Lock()
	_, indexed := v.refOf[viewSK{chGen, sm.TS}]
	v.gmu.Unlock()
	if indexed {
		t.Error("the index kept a conversion no view holds")
	}
}

// indexRefs, by itself: a conversion begun (convGenAt) before a change to
// what it read (bumpChange) is stale when it's indexed, one begun after
// isn't. (TestChangeDuringFirstConversion has a real conversion race it.)
func TestIndexRefsStaleness(t *testing.T) {
	h := newHarness(t)
	v := &h.tt.ui.views
	k := viewSK{chGen, "1700000009.000900"}
	_, at := v.convGenAt(k.slice, k.key) // the conversion begins
	v.bumpChange(core.RefChange{Members: []string{"UBOB"}})
	g0 := v.convGen(k.slice, k.key)
	if !v.indexRefs(k, core.MsgRefs{Members: []string{"UBOB"}}, at) {
		t.Error("a conversion under way as a member it read changed wasn't stale")
	}
	if v.convGen(k.slice, k.key) == g0 {
		t.Error("its generation stayed: it would show the old name")
	}
	_, at2 := v.convGenAt(k.slice, k.key) // one begun after the change
	if v.indexRefs(k, core.MsgRefs{Members: []string{"UBOB"}}, at2) {
		t.Error("a conversion begun after the change was stale")
	}

	// a names pref under way: one that read a member is stale, one that
	// read none isn't
	k2 := viewSK{chGen, "1700000009.000950"}
	_, at3 := v.convGenAt(k2.slice, k2.key)
	v.bumpChange(core.RefChange{AnyMember: true})
	if !v.indexRefs(k2, core.MsgRefs{Members: []string{"UCARA"}}, at3) {
		t.Error("a conversion under way as a names pref changed wasn't stale")
	}
	if v.indexRefs(viewSK{chGen, "1700000009.000960"}, core.MsgRefs{Channels: []string{chAnn}}, at3) {
		t.Error("a conversion that read no member was stale after a names pref")
	}
}

// Core's cache pass trims a channel but keeps a thread on screen whole:
// the thread's views stay (they flashed to unpatched text until JS
// answered again), and only messages core let go lose theirs.
func testEvictionKeepsWhatCoreKept(t *testing.T) {
	h := newHarness(t)
	const root, r1, r2 = "1700000001.000100", "1700000001.500000", "1700000001.600000"
	const gone = "1700000002.000200"
	h.app.S.SetThread(chGen, root, []slack.Message{
		{Type: "message", TS: root, User: "UALICE", Text: "the job fair is today", ThreadTS: root, ReplyCount: 2},
		{Type: "message", TS: r1, User: "UBOB", Text: "a job reply", ThreadTS: root},
		{Type: "message", TS: r2, User: "UALICE", Text: "another job reply", ThreadTS: root},
	})
	h.js(`globalThis.__un = api.messages.patchMessageText((t) => t.replace(/job/g, '***')); return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	all := []string{root, r1, r2, gone}
	eventually(t, 3*time.Second, "the views", func() bool {
		for _, ts := range all {
			if _, ok := h.tt.MessageView(chGen, ts); !ok {
				return false
			}
		}
		return true
	})
	v := &h.tt.ui.views
	h.app.S.Remove(chGen, gone) // what the pass let go
	// kept from the channel's newest message on: older than the thread
	h.tt.mirror.onEvent(core.Event{Type: "evicted", Channel: chGen, TS: "1700000003.000300"})
	for _, ts := range []string{root, r1, r2} {
		if e, _ := cached(v, chGen, ts); e == nil {
			t.Errorf("%s: the kept thread's view was dropped", ts)
		}
	}
	if e, _ := cached(v, chGen, gone); e != nil {
		t.Error("the view of a message core let go stayed")
	}
}

// drop takes the members it names and leaves the rest.
func testViewCacheDropMembers(t *testing.T) {
	h := newHarness(t)
	v := &h.tt.ui.views
	v.mu.Lock()
	for i := 0; i < 50; i++ {
		g := v.groupLocked(viewSK{"members", fmt.Sprintf("U%03d", i)})
		g.subs[""] = &viewEntry{raw: json.RawMessage(`{}`), size: 10}
		v.n++
		v.bytes += 10
	}
	v.mu.Unlock()
	v.drop("members", "U001", "U002", "U049", "UNOPE")
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, id := range []string{"U001", "U002", "U049"} {
		if v.groups[viewSK{"members", id}] != nil {
			t.Errorf("%s stayed", id)
		}
	}
	if v.groups[viewSK{"members", "U000"}] == nil || v.n != 47 || v.bytes != 470 {
		t.Errorf("the rest: U000 kept %v, %d entries, %d bytes", v.groups[viewSK{"members", "U000"}] != nil, v.n, v.bytes)
	}
}

// TestRenderedViewContents: Slack's RenderedViewContents is the view
// element itself, a div with p-view_contents p-view_contents--<viewType>
// and its className around its children. Clack's view body comes in as a
// child slot; a patch that puts a node before props.children (Slick's
// ChatTabs, its tab bar) gets it inside the view element, first, with the
// body slot after it. Slack's own layout for the element is a layered
// sheet, so plugin rules win over it.
func TestRenderedViewContents(t *testing.T) {
	h := newHarness(t)
	props := map[string]any{
		"$key": "primary", "className": "p-workspace__primary_view", "viewType": "primary",
		"children": map[string]any{"$slot": 41, "n": "ClackPrimaryViewBody", "p": map[string]any{"style": map[string]any{"flex": "1 1 0"}}},
	}

	view := func(nodes []any) (map[string]any, []any) {
		t.Helper()
		if len(nodes) != 1 {
			t.Fatalf("want one root node, got %d: %s", len(nodes), jsonOf(nodes))
		}
		d, _ := nodes[0].(map[string]any)
		if d["t"] != "div" {
			t.Fatalf("root isn't a div: %s", jsonOf(nodes))
		}
		p, _ := d["p"].(map[string]any)
		if got := p["className"]; got != "p-view_contents p-view_contents--primary p-workspace__primary_view" {
			t.Errorf("view classes %q", got)
		}
		kids, _ := d["c"].([]any)
		return d, kids
	}

	// unpatched: the element around the body slot
	_, kids := view(h.render(1, "RenderedViewContents", props))
	if len(kids) != 1 || findNative(kids, "ClackPrimaryViewBody") == nil {
		t.Fatalf("children %s, want the body slot", jsonOf(kids))
	}
	if n := findNative(kids, "ClackPrimaryViewBody"); n["p"].(map[string]any)["$slot"] != float64(41) {
		t.Errorf("the slot lost its id: %s", jsonOf(n))
	}
	h.ui.mu.Lock()
	sheet := h.ui.styles["clack:view-contents"]
	h.ui.mu.Unlock()
	if !strings.HasPrefix(sheet, "@layer ") || !strings.Contains(sheet, ".p-view_contents") || !strings.Contains(sheet, "position: relative") {
		t.Errorf("view layout sheet %q", sheet)
	}

	// patched as ChatTabs does: <Original {...props}>{bar}{props.children}</Original>
	h.js(`
		const R = globalThis.React
		T.patchComponent('RenderedViewContents', (Original) => (props) =>
			R.createElement(Original, props, R.createElement('div', { className: 'bar' }, 'tabs'), props.children))
		return 1`)
	eventually(t, 3*time.Second, "RenderedViewContents patched", func() bool {
		h.ui.mu.Lock()
		defer h.ui.mu.Unlock()
		return has(h.ui.patched, "RenderedViewContents")
	})
	var out []any
	eventually(t, 3*time.Second, "the bar inside the view", func() bool {
		_, kids = view(h.render(1, "RenderedViewContents", props))
		out = kids
		return len(kids) == 2
	})
	bar, _ := out[0].(map[string]any)
	if bar["t"] != "div" || bar["p"].(map[string]any)["className"] != "bar" {
		t.Errorf("first child %s, want the patch's bar", jsonOf(bar))
	}
	if n, _ := out[1].(map[string]any); n["t"] != "@" || n["n"] != "ClackPrimaryViewBody" {
		t.Errorf("second child %s, want the body slot", jsonOf(n))
	}
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// sustainedBacklog keeps the plugin runtime about depth tasks of each
// behind until the test ends: what patched rows re-rendering for a busy
// channel's messages leave it.
func sustainedBacklog(t *testing.T, r *runtime, each time.Duration, depth int) {
	t.Helper()
	for i := 0; i < depth; i++ {
		r.rt.Post(func(*jsrt.Ctx) { time.Sleep(each) })
	}
	stop := make(chan struct{})
	var bg sync.WaitGroup
	bg.Add(1)
	go func() {
		defer bg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(each):
				r.rt.Post(func(*jsrt.Ctx) { time.Sleep(each) })
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		bg.Wait()
		_ = r.rt.Do(func(*jsrt.Ctx) error { return nil })
	})
}

// injectedText is the text of ch's one injected message ("" for none).
func injectedText(h *harness, ch string) string {
	got := h.tt.InjectedMessages(ch)
	if len(got) != 1 {
		return ""
	}
	return got[0].Text
}

// A whole message bucket (Message Logger's injected messages) is read
// behind a busy runtime in about one queue trip, not one per chunk: its
// chunks go to JS together and run back to back. Each waited behind the
// backlog in turn, so a 300-message bucket took 13 trips, and Message
// Logger's deleted copy came back seconds late.
func TestBucketReadBehindBacklog(t *testing.T) {
	h := newHarness(t)
	const n = 300
	msgs := make([]slack.Message, n)
	for i := range msgs {
		msgs[i] = slack.Message{Type: "message", TS: fmt.Sprintf("1700002%03d.000100", i), User: "UALICE", Text: fmt.Sprintf("message %d", i)}
	}
	h.app.S.SetLatest(chAnn, msgs, false)
	h.js(`globalThis.__injText = 'first'
		globalThis.__un = api.messages.injectMessages(() => [{type: 'message', channel: '` + chAnn + `', ts: '1700003000.000100', user: 'UBOB', text: globalThis.__injText}])
		return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	eventually(t, 10*time.Second, "the injected message", func() bool { return injectedText(h, chAnn) == "first" })
	// the plugin's messages change (Message Logger's log): its provider
	// runs again at the next read (api.redux.refresh bumps patchVersion)
	h.js(`globalThis.__injText = 'second'; api.redux.refresh(); return 1`)

	const each, depth = 10 * time.Millisecond, 50
	sustainedBacklog(t, h.rt(), each, depth)
	t0 := time.Now()
	h.tt.mirror.invalidate("messages", chAnn) // a deletion: the bucket is read again
	for injectedText(h, chAnn) != "second" {
		if time.Since(t0) > 20*time.Second {
			t.Fatal("the bucket never came back")
		}
		time.Sleep(5 * time.Millisecond)
	}
	d := time.Since(t0)
	t.Logf("a %d-entry bucket came back %v after it went stale, the runtime %v behind", n+1, d.Round(time.Millisecond), depth*each)
	if limit := 4 * depth * each; d > limit {
		t.Errorf("a %d-entry bucket took %v behind a %v backlog (want under %v): its chunks waited behind it one after another", n+1, d.Round(time.Millisecond), depth*each, limit)
	}
}

// The chunk edges: a bucket of exactly one chunk and of one more, read
// whole together with single messages of it; an empty bucket.
func TestBucketReadChunkEdges(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__un = api.messages.injectMessages(() => ['` + chAnn + `', '` + chGen + `'].map((ch) => ({type: 'message', channel: ch, ts: '1700009000.000100', user: 'UBOB', text: 'injected in ' + ch})))
		return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	for _, tc := range []struct {
		ch string
		n  int // messages core holds; the bucket holds one more
	}{{chAnn, viewChunk - 1}, {chGen, viewChunk}} {
		msgs := make([]slack.Message, tc.n)
		for i := range msgs {
			msgs[i] = slack.Message{Type: "message", TS: fmt.Sprintf("1700004%03d.000100", i), User: "UALICE", Text: fmt.Sprintf("%s %d", tc.ch, i)}
		}
		h.app.S.SetLatest(tc.ch, msgs, false)
		h.tt.mirror.invalidate("messages", tc.ch)
		eventually(t, 10*time.Second, fmt.Sprintf("%s's injected message (a bucket of %d)", tc.ch, tc.n+1), func() bool {
			return injectedText(h, tc.ch) == "injected in "+tc.ch
		})
		for _, i := range []int{0, tc.n - 1} {
			ts := msgs[i].TS
			eventually(t, 10*time.Second, fmt.Sprintf("%s's message %d", tc.ch, i), func() bool {
				m, ok := h.tt.MessageView(tc.ch, ts)
				return ok && m.Text == msgs[i].Text
			})
		}
	}
	const empty = "C0EMPTY1"
	h.app.S.SetLatest(empty, nil, false)
	h.tt.mirror.invalidate("messages", empty)
	for i := 0; i < 20; i++ {
		if got := h.tt.InjectedMessages(empty); len(got) != 0 {
			t.Fatalf("an empty bucket injected %d messages", len(got))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A whole message bucket read leaves the JS thread to the other work
// between its chunks: a plain task (a render) posted while a bucket whose
// messages are slow to encode is read waits for a chunk and the in-order
// lane's slices (jsrt's orderedSlice; a new batch of plain tasks starts
// the slice again, so about two), never for most of the read. Read in one
// call, the bucket's encoding held the thread for all of it: a send's
// checks waited behind one that encoded a whole bucket (29 ms on the
// runners, with Message Logger's injected messages).
func TestBucketReadLeavesTheThreadTurns(t *testing.T) {
	h := newHarness(t)
	const n = 1000
	msgs := make([]slack.Message, n)
	for i := range msgs {
		msgs[i] = slack.Message{Type: "message", TS: fmt.Sprintf("1700005%03d.000100", i), User: "UALICE", Text: fmt.Sprintf("message %d", i)}
	}
	h.app.S.SetLatest(chAnn, msgs, false)
	// every fourth message costs a millisecond or two to encode (toJSON,
	// which encode honours) once __slow is on: a 1001-entry bucket takes
	// about 250 such
	h.js(`globalThis.__injText = 'first'; globalThis.__slow = false; globalThis.__k = 0
		globalThis.__un = api.messages.injectMessages(() => [{type: 'message', channel: '` + chAnn + `', ts: '1700006000.000100', user: 'UBOB', text: globalThis.__injText}])
		globalThis.__un2 = T.redux.patchSlice('messages', (ch, b) => (b && typeof b === 'object' ? T.redux.mapEntries(b, (ts, m) => (!globalThis.__slow || !m || typeof m !== 'object' ? m : {
			...m,
			toJSON() {
				if (globalThis.__k++ % 4 === 0) { const t0 = Date.now(); while (Date.now() - t0 < 2) {} }
				return m
			},
		})) : b))
		return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	eventually(t, 10*time.Second, "the injected message", func() bool { return injectedText(h, chAnn) == "first" })
	// the next read maps every message again, slow to encode
	h.js(`globalThis.__injText = 'second'; globalThis.__slow = true; api.redux.refresh(); return 1`)
	r := h.rt()
	t0 := time.Now()
	h.tt.mirror.invalidate("messages", chAnn)
	var worst time.Duration
	probes := 0
	for injectedText(h, chAnn) != "second" {
		if time.Since(t0) > 30*time.Second {
			t.Fatal("the bucket never came back")
		}
		p0 := time.Now()
		ran := make(chan struct{})
		r.rt.Post(func(*jsrt.Ctx) { close(ran) })
		select {
		case <-ran:
		case <-time.After(10 * time.Second):
			t.Fatal("a plain task never ran")
		}
		worst = max(worst, time.Since(p0))
		probes++
	}
	read := time.Since(t0)
	t.Logf("a %d-entry bucket read in %v, slow to encode; %d plain tasks posted meanwhile, the longest waited %v", n+1, read.Round(time.Millisecond), probes, worst.Round(time.Millisecond))
	if read < 300*time.Millisecond {
		t.Fatalf("the read took %v: too fast to tell whether it held the thread", read)
	}
	// chunked, the longest wait was 112-175 ms of a 540 ms read on the
	// runners; in one piece, 587 ms of 595
	if limit := read / 2; worst > limit {
		t.Errorf("a plain task waited %v while the bucket was read (want under half the read, %v): the read held the JS thread in one piece", worst.Round(time.Millisecond), limit.Round(time.Millisecond))
	}
}

// A message bucket longer than viewLongBucket keeps its entries, not its
// bytes whole a second time (viewEntry.vals): View reads the same value
// back, the injected message and the messages' views as for any bucket.
func testLongBucketKeepsEntries(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__un = api.messages.injectMessages(() => [{type: 'message', channel: '` + chAnn + `', ts: '1700009000.000100', user: 'UBOB', text: 'injected'}])
		return 1`)
	eventually(t, 2*time.Second, "messages patched", func() bool { return h.tt.SlicePatched("messages") })
	const n = 60
	long := strings.Repeat("synthetic words\n", 100<<10/16) // 100 KB a message: 6 MB
	msgs := make([]slack.Message, n)
	for i := range msgs {
		msgs[i] = slack.Message{Type: "message", TS: fmt.Sprintf("1700004%03d.000100", i), User: "UALICE", Text: fmt.Sprintf("%d %s", i, long)}
	}
	h.app.S.SetLatest(chAnn, msgs, false)
	h.tt.mirror.invalidate("messages", chAnn)
	eventually(t, 20*time.Second, "the injected message", func() bool { return injectedText(h, chAnn) == "injected" })
	for _, i := range []int{0, n - 1} {
		ts := msgs[i].TS
		eventually(t, 10*time.Second, fmt.Sprintf("message %d's view", i), func() bool {
			m, ok := h.tt.MessageView(chAnn, ts)
			return ok && m.Text == msgs[i].Text
		})
	}
	var raw json.RawMessage
	eventually(t, 10*time.Second, "the bucket's view", func() bool {
		r, ok := h.tt.View("messages", chAnn)
		raw = r
		return ok && len(r) > 0
	})
	e := h.tt.ui.views.entry("messages", chAnn, "")
	if e == nil || e.raw != nil || e.vals == nil {
		t.Fatalf("a %d MB bucket's entry holds its bytes whole (raw %v, entries %v)", len(raw)>>20, e != nil && e.raw != nil, e != nil && e.vals != nil)
	}
	if e.rawLen != len(raw) || e.sum != viewSum(raw) {
		t.Errorf("View's bytes (%d) aren't the ones the entry was installed from (%d)", len(raw), e.rawLen)
	}
	var b map[string]struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	if len(b) != n+1 || b[msgs[7].TS].Text != msgs[7].Text || b["1700009000.000100"].Text != "injected" {
		t.Errorf("View's bucket: %d entries (want %d), message 7 right %v", len(b), n+1, b[msgs[7].TS].Text == msgs[7].Text)
	}
}
