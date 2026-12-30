package messages

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Slack's getTip (Qvn6): every reactor, the viewer as You/you, listify's
// serial comma, "others" past 50, "You (click to remove)" alone.
func TestReactionTipText(t *testing.T) {
	many := make([]string, 50)
	for i := range many {
		many[i] = "U" + itoa(i)
	}
	for _, c := range []struct {
		re   core.Reaction
		want string
	}{
		{core.Reaction{Name: "tada", Count: 5, Users: []string{"USELF", "U1", "U2", "U3", "U4"}}, "You, U1, U2, U3, and U4 reacted with :tada:"},
		{core.Reaction{Name: "eyes", Count: 1, Users: []string{"U1"}}, "U1 reacted with :eyes:"},
		{core.Reaction{Name: "eyes", Count: 1, Users: []string{"USELF"}, Self: true}, "You (click to remove) reacted with :eyes:"},
		{core.Reaction{Name: "eyes", Count: 2, Users: []string{"U1", "USELF"}, Self: true}, "U1 and you reacted with :eyes:"},
		{core.Reaction{Name: "fire", Count: 73, Users: many}, strings.Join(many, ", ") + ", and others reacted with :fire:"},
	} {
		if got := plainTip(reactionTip(nilHost{}, &c.re, "USELF")); got != c.want {
			t.Errorf("%v: %q, want %q", c.re.Users, got, c.want)
		}
		if tipCountFor(reactionTip(nilHost{}, &c.re, "USELF")) != c.re.Count {
			t.Errorf("%v: tooltip width from count %d, want %d", c.re.Users, tipCountFor(c.want), c.re.Count)
		}
	}
	names, sub := splitReactionTip("You, U1, and U2 reacted with :tada:")
	if names != "You, U1, and U2" || sub != "reacted with :tada:" {
		t.Errorf("split %q / %q", names, sub)
	}
	// the pill's aria-label and count (Reaction 9FoR, formatNumber)
	if got := reactionAria(&core.Reaction{Name: "white_check_mark", Count: 1}); got != "1 reaction, react with white check mark emoji" {
		t.Errorf("aria %q", got)
	}
	if got := reactionAria(&core.Reaction{Name: "tada", Count: 5}); got != "5 reactions, react with tada emoji" {
		t.Errorf("aria %q", got)
	}
	for n, want := range map[int]string{7: "7", 999: "999", 1000: "1,000", 12345: "12,345", 1234567: "1,234,567"} {
		if got := reactionCount(n); got != want {
			t.Errorf("count %d: %q, want %q", n, got, want)
		}
	}
}

// The reaction tooltip: a dark box above the pill with the light emoji
// tile and the (wrapped) text, inside the window.
func TestReactionTooltipDraws(t *testing.T) {
	th := theme.New(false)
	c := colorsFor(th)
	const w, h = 480, 300
	var ops op.Ops
	paint.FillShape(&ops, c.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h)), Now: time.Now()}
	long := "You, Alice Example, Bob Example and 12 others reacted with :large_green_circle:"
	anchor := image.Pt(458, 250) // 6px over a pill near the right edge: kept inside
	reactionTooltip(gtx, nilHost{}, th, c, long, "", image.Rect(440, 256, 476, 280), image.Rect(0, 0, w, h))
	img := pixeltest.Render(t, w, h, &ops)
	box := image.Rect(0, 0, w, anchor.Y)
	if n := pixeltest.Count(img, box, c.Tooltip, 4); n < 3000 {
		t.Fatalf("tooltip box %d px", n)
	}
	if n := pixeltest.Count(img, image.Rect(w-3, 0, w, h), c.Tooltip, 4); n > 0 { // keepInBounds: allowanceX 3
		t.Errorf("tooltip runs off the window's right edge (%d px)", n)
	}
	if n := pixeltest.Count(img, box, rgb(0xffffff), 2); n < 64*64-80 {
		t.Errorf("no 64px emoji tile (%d white px)", n)
	}
	// margin-bottom 8 over the pill (anchor + 6), the arrow's tip 6px
	// under the box, at the pill's centre
	if n := pixeltest.Count(img, image.Rect(anchor.X-2, anchor.Y-1, anchor.X+2, anchor.Y+2), c.Tooltip, 4); n == 0 {
		t.Errorf("no arrow under the box")
	}
	if n := pixeltest.Count(img, image.Rect(0, anchor.Y+5, w, h), c.Tooltip, 4); n > 0 {
		t.Errorf("tooltip reaches the pill (%d px)", n)
	}
	if n := pixeltest.Ink(img, box, c.TooltipText, c.Tooltip); n < 60 {
		t.Errorf("no text (%d px)", n)
	}
	// the text wrapped onto several lines instead of running out of the box
	rows := 0
	for y := 0; y < anchor.Y; y++ {
		if pixeltest.Ink(img, image.Rect(0, y, w, y+1), c.TooltipText, c.Tooltip) > 0 {
			rows++
		}
	}
	if rows < 18 {
		t.Errorf("text spans %d px rows, want 2+ lines", rows)
	}
}

// ReactionBar's collapse (Ltiy), worked by hand: twelve one-digit
// reactions estimate 44px each; at 300px six fit a line (264), the limit is
// the pills under 264+300-38 = 526 (11) and the target those under 462
// (10). Twelve collapse to ten and "2 more"; eleven don't.
func TestReactionBarCollapseLikeSlack(t *testing.T) {
	bar := func(n int, self int) *row {
		r := &row{rc: &rowCtx{selfID: "USELF"}}
		for i := 0; i < n; i++ {
			re := core.Reaction{Name: "e" + itoa(i), Count: 1 + i%9, Users: []string{"U1"}}
			if i == self {
				re.Users, re.Self = []string{"USELF"}, true
			}
			r.m.Reactions = append(r.m.Reactions, re)
		}
		r.growPills()
		return r
	}
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	if shown, more, sel := bar(12, -1).reactionCollapse(gtx, 300); shown != 10 || more != reactMore || sel {
		t.Errorf("12 at 300px: %d shown, button %d, sel %v; want 10, more", shown, more, sel)
	}
	if shown, more, _ := bar(11, -1).reactionCollapse(gtx, 300); shown != 11 || more != 0 {
		t.Errorf("11 at 300px: %d shown, button %d; want all, none", shown, more)
	}
	if shown, more, _ := bar(5, -1).reactionCollapse(gtx, 40); shown != 5 || more != 0 {
		t.Errorf("five never collapse: %d, %d", shown, more)
	}
	// your reaction among the hidden ones marks "N more"
	if _, _, sel := bar(12, 11).reactionCollapse(gtx, 300); !sel {
		t.Errorf("hidden own reaction: not selected")
	}
	// expanded (the bar's reactionKey open in the expandables store):
	// everything, then "Show less"
	r := bar(12, -1)
	r.m.TS, r.m.Channel = "1700600000.000200", "C0RXTIP01"
	key := r.reactionKey()
	richview.SetExpandable(key, true)
	t.Cleanup(func() { richview.SetExpandable(key, false) })
	if shown, more, _ := r.reactionCollapse(gtx, 300); shown != 12 || more != reactLess {
		t.Errorf("expanded: %d shown, button %d", shown, more)
	}
	// counts of ten and up estimate 8px wider: 52px each from the 10th
	r = bar(12, -1)
	for i := range r.m.Reactions {
		r.m.Reactions[i].Count = 10
	}
	// 52s: line 1 holds 5 (260), limit under 260+262 = 522 is 10, target under 458 is 8
	if shown, more, _ := r.reactionCollapse(gtx, 300); shown != 8 || more != reactMore {
		t.Errorf("two-digit counts: %d shown, button %d; want 8, more", shown, more)
	}
	// the bar's width is CSS px: at 2x the same 600 device px is 300
	gtx.Metric = unit.Metric{PxPerDp: 2, PxPerSp: 2}
	if shown, _, _ := bar(12, -1).reactionCollapse(gtx, 600); shown != 10 {
		t.Errorf("2x: %d shown, want 10", shown)
	}
}

// ja-JP's getTip strings (the bundle's shape): the subtitle follows the
// name with no space ("U1さんが :tada: でリアクションしました"), the viewer
// is 自分 and listify joins with 、 and no conjunction. The tooltip draws
// the name in bold, glued to the regular subtitle.
func TestReactionTipLocale(t *testing.T) {
	sub := func(s string) string { return `<span className="c-tooltip__subtitle">` + s + `</span>` }
	b, _ := json.Marshal(map[string]map[string]string{
		"reactions": {
			i18n.Key(tipUser)[:7]:        "{user}" + sub("さんが {emoji} でリアクションしました"),
			i18n.Key(tipUsersAndYou)[:7]: "{users_and_you}" + sub("が {emoji} でリアクションしました"),
		},
		"channel_token": {i18n.Key("you")[:7]: "自分"},
	})
	cat, err := i18n.ParseBundle("ja-JP", b)
	if err != nil {
		t.Fatal(err)
	}
	i18n.Use("ja-JP", cat)
	t.Cleanup(func() { i18n.Use(i18n.EnUS, nil) })
	one := reactionTip(nilHost{}, &core.Reaction{Name: "tada", Count: 1, Users: []string{"U1"}}, "USELF")
	if got := plainTip(one); got != "U1さんが :tada: でリアクションしました" {
		t.Errorf("one = %q", got)
	}
	bold, reg := textStyle{size: 13, weight: theme.Bold}, textStyle{size: 13}
	runs := tipRuns(one, bold, reg)
	if len(runs) != 2 || runs[0] != (tipRun{bold, "U1"}) || runs[1] != (tipRun{reg, "さんが :tada: でリアクションしました"}) {
		t.Errorf("runs %+v", runs)
	}
	toks := tipTokens(runs)
	if len(toks) < 2 || toks[0].s != "U1" || toks[1].s != "さ" || toks[1].space {
		t.Errorf("the name and さ should meet with no space: %+v", toks)
	}
	two := reactionTip(nilHost{}, &core.Reaction{Name: "eyes", Count: 2, Users: []string{"U1", "USELF"}}, "USELF")
	if got := plainTip(two); got != "U1、 自分が :eyes: でリアクションしました" {
		t.Errorf("two = %q", got)
	}
}

// ReactionBar's canReact is canAddReaction: in a thread whose replies are
// turned off the bar has no add button and its pills are disabled
// (disabled={!canReact}, .c-reaction:disabled pointer-events none: no
// click, hover or tooltip, and a right-click is the message's); an open
// message's bar is as before.
func TestReactionBarDisabledLikeSlack(t *testing.T) {
	app, _, ts := shotsApp(t)
	b1, ok := app.S.Find(tShots, ts["b1"])
	if !ok {
		t.Fatal("no b1")
	}
	b1.Reactions = []slack.Reaction{{Name: "wave", Count: 1, Users: []string{"UBEN00001"}}}
	b1.ThreadTS, b1.ReplyCount, b1.IsLocked = b1.TS, 1, true
	app.S.Upsert(tShots, b1)
	b2, ok := app.S.Find(tShots, ts["b2"])
	if !ok {
		t.Fatal("no b2")
	}
	b2.Reactions = []slack.Reaction{{Name: "tada", Count: 1, Users: []string{"UBEN00001"}}}
	app.S.Upsert(tShots, b2)
	if !app.ThreadLocked(tShots, b1.TS) {
		t.Fatal("b1's thread isn't locked: the test checks nothing")
	}
	host := coreHost{app: app, th: theme.New(false)}
	v := NewChannelView(host, tShots)
	v.Preview = true
	f := frameFn(v)
	until(t, 5*time.Second, "the pills", f, func() bool {
		r1, r2 := v.s.rows[ts["b1"]], v.s.rows[ts["b2"]]
		return r1 != nil && r2 != nil && len(r1.groups) == 1 && len(r2.groups) == 1 && r1.rc != nil && r2.rc != nil
	})
	f()
	addKid := func(p slackc.Props) bool {
		for _, k := range p.List("children") {
			if el, ok := k.(slackc.Slot); ok && el.Name == "ReactionAddButton" {
				return true
			}
		}
		return false
	}
	r1 := v.s.rows[ts["b1"]]
	if !rxOff(r1) {
		t.Error("the locked thread's root's pills aren't disabled")
	}
	if p := r1.reactionBarProps(); p.Bool("canReact") || addKid(p) {
		t.Errorf("the locked root's bar: canReact %v, add button %v", p.Bool("canReact"), addKid(p))
	}
	if !r1.addRect.Empty() {
		t.Error("the locked root's bar draws the add button")
	}
	if r1.pills[0].props().Bool("canReact") {
		t.Error("the locked root's pill has canReact")
	}
	r2 := v.s.rows[ts["b2"]]
	if rxOff(r2) {
		t.Error("an open message's pills are disabled")
	}
	if p := r2.reactionBarProps(); !p.Bool("canReact") || !addKid(p) || r2.addRect.Empty() {
		t.Errorf("an open message's bar: canReact %v, add button %v, drawn %v", p.Bool("canReact"), addKid(p), r2.addRect)
	}
}

// rxLocalRec records a bar's local changes (ReactionLocal).
type rxLocalRec struct {
	mu    sync.Mutex
	calls []string
}

func (l *rxLocalRec) Reactions() []core.Reaction { return nil }
func (l *rxLocalRec) Change(name string, add, undo bool) {
	l.mu.Lock()
	l.calls = append(l.calls, fmt.Sprintf("%s add=%v undo=%v", name, add, undo))
	l.mu.Unlock()
}

// A bar outside the list (submitOutside): a failed reactions.add takes
// back only a change the bar's own copy made. The store's message, which
// core didn't change (the viewer reacted already), takes none back; a
// message the store doesn't hold changes locally and back.
func TestSubmitOutsideUndoesOnlyItsOwn(t *testing.T) {
	app, fs, ts := shotsApp(t)
	fs.SetHook(func(method string, _ url.Values) (any, bool) {
		if method == "reactions.add" || method == "reactions.remove" {
			return map[string]any{"ok": false, "error": "too_many_reactions"}, true
		}
		return nil, false
	})
	b1, ok := app.S.Find(tShots, ts["b1"])
	if !ok {
		t.Fatal("no b1")
	}
	b1.Reactions = []slack.Reaction{{Name: "wave", Count: 1, Users: []string{fakeslack.SelfID}}}
	app.S.Upsert(tShots, b1)
	h := coreHost{app: app, th: theme.New(false)}
	held := &rxLocalRec{}
	if err := submitOutside(context.Background(), h, app, held, tShots, b1.TS, "wave", true); err == nil {
		t.Fatal("reactions.add didn't fail")
	}
	if len(held.calls) != 0 {
		t.Errorf("the store's message: local changes %v, want none", held.calls)
	}
	gone := &rxLocalRec{}
	if err := submitOutside(context.Background(), h, app, gone, tShots, "1700000099.000100", "wave", true); err == nil {
		t.Fatal("reactions.add didn't fail")
	}
	if want := []string{"wave add=true undo=false", "wave add=true undo=true"}; fmt.Sprint(gone.calls) != fmt.Sprint(want) {
		t.Errorf("a message the store doesn't hold: local changes %v, want %v", gone.calls, want)
	}
}

// A pill that turns disabled under the pointer (its thread locked) loses
// its ReactionTip: a disabled pill takes no hover (.c-reaction:disabled).
func TestReactionTipLeavesADisabledPill(t *testing.T) {
	e := newTipEnvRows(t, twoReactions, 1)
	var top, height int
	until(t, 5*time.Second, "the row", e.frame, func() bool {
		var r *row
		r, top, height, _ = e.item(tsMulti)
		return r != nil && len(r.groups) == 2
	})
	var on image.Point
	for y := top + 2; y < top+height && on == (image.Point{}); y += 3 {
		for x := 40; x < 400; x += 3 {
			if e.move(image.Pt(x, y)); e.v.s.tipKey != "" {
				on = image.Pt(x, y)
				break
			}
		}
	}
	if on == (image.Point{}) {
		t.Fatal("no pill took the pointer")
	}
	e.rest(on, reactionTipDelay+100*time.Millisecond)
	if e.v.s.tip == "" {
		t.Fatal("the hovered pill shows no tip")
	}
	// its thread's replies are turned off: canAddReaction is false
	m, ok := e.app.S.Find(tGen, tsMulti)
	if !ok {
		t.Fatal("the store lost the message")
	}
	m.ThreadTS, m.ReplyCount, m.IsLocked = m.TS, 1, true
	e.app.S.Upsert(tGen, m)
	cm := e.app.MessageFromSlack(tGen, &m)
	ApplyEvent(e.app, core.Event{Type: "update", Channel: tGen, TS: m.TS, ThreadTS: m.TS, Msg: &cm})
	e.rest(on, 200*time.Millisecond)
	if r, _, _, _ := e.item(tsMulti); r == nil || !rxOff(r) {
		t.Fatal("the locked thread's pills aren't disabled: the test checks nothing")
	}
	if e.v.s.tip != "" {
		t.Errorf("the disabled pill keeps its tip %q", e.v.s.tip)
	}
}

// rxOff reports whether r's reaction pills are disabled (a red run's stub
// is the code before it).
func rxOff(r *row) bool { return r.reactOff }

// Slack's ReactionBar (getDerivedStateFromProps) opens a collapsed bar
// when the viewer's own new reaction lands among the hidden pills: the
// reaction they just added shows, with "Show less", instead of hiding
// behind "N more". Clack kept the bar collapsed. Synthetic data.

func TestOwnHiddenReactionOpensTheBarLikeSlack(t *testing.T) {
	const ch, ts = "C0RXOPEN01", "1700500000.000100"
	app, _ := newTestApp(t)
	self := app.S.SelfID()
	if self == "" {
		t.Fatal("the test app has no viewer")
	}
	app.S.PutConv(slack.Conversation{ID: ch, Name: "reacts", IsChannel: true, IsMember: true, NumMembers: 4})
	var rx []slack.Reaction
	for i := 0; i < 40; i++ {
		rx = append(rx, slack.Reaction{Name: fmt.Sprintf("synth%02d", i), Count: 1, Users: []string{"UBOB"}})
	}
	app.S.SetLatest(ch, []slack.Message{{Type: "message", TS: ts, User: "UALICE", Text: "a synthetic message everyone reacted to", Reactions: rx}}, false)
	var mu sync.Mutex
	var drawn []string
	theme.DrawHook = func(s string) {
		mu.Lock()
		drawn = append(drawn, s)
		mu.Unlock()
	}
	t.Cleanup(func() { theme.DrawHook = nil })
	saw := func(what func(string) bool) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, s := range drawn {
			if what(s) {
				return true
			}
		}
		return false
	}
	reset := func() {
		mu.Lock()
		drawn = drawn[:0]
		mu.Unlock()
	}
	more := func(s string) bool { return strings.HasSuffix(s, " more") }
	less := func(s string) bool { return s == "Show less" }
	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	f := frameFn(v)
	until(t, 5*time.Second, "the collapsed bar", f, func() bool { return saw(more) })
	// the viewer reacts with a new emoji: its pill is the last, hidden
	injectEvent(app, ch, "reaction_added", "", map[string]any{"user": self, "reaction": "synthmine", "item": map[string]any{"type": "message", "channel": ch, "ts": ts}})
	until(t, 5*time.Second, "the viewer's reaction on the message", f, func() bool {
		if r := v.s.rows[ts]; r != nil {
			for _, re := range r.m.Reactions {
				if re.Name == "synthmine" {
					return true
				}
			}
		}
		return false
	})
	reset()
	for i := 0; i < 5; i++ {
		f()
	}
	if saw(more) || !saw(less) {
		t.Fatalf("after the viewer's own hidden reaction the bar draws %q / %q; Slack's opens it (all the pills, \"Show less\")",
			map[bool]string{true: "N more"}[saw(more)], map[bool]string{true: "Show less"}[saw(less)])
	}
	// "Show less" collapses it again
	v.s.rows[ts].reactExpand.Click()
	for i := 0; i < 3; i++ {
		f()
	}
	reset()
	for i := 0; i < 3; i++ {
		f()
	}
	if !saw(more) || saw(less) {
		t.Errorf("after \"Show less\" the bar draws %q / %q; it collapses (\"N more\")",
			map[bool]string{true: "N more"}[saw(more)], map[bool]string{true: "Show less"}[saw(less)])
	}
}

// ReactionBar keeps its isExpanded in the expandables store under the
// message's reactionKey (uFSC: getObjectById, setExpanded; KtEr J:
// "message-<ts>-<channel>"), the account's store: "N more" opens the bar
// for every view of the message, a view made afterwards starts open, and
// "Show less" closes it in the store too. Synthetic data.

func TestReactionBarExpandedInTheStore(t *testing.T) {
	const ch, ts = "C0RXSTORE1", "1700600000.000100"
	app, _ := newTestApp(t)
	app.S.PutConv(slack.Conversation{ID: ch, Name: "reacts", IsChannel: true, IsMember: true, NumMembers: 4})
	var rx []slack.Reaction
	for i := 0; i < 40; i++ {
		rx = append(rx, slack.Reaction{Name: fmt.Sprintf("synth%02d", i), Count: 1, Users: []string{"UBOB"}})
	}
	app.S.SetLatest(ch, []slack.Message{{Type: "message", TS: ts, User: "UALICE", Text: "a synthetic message everyone reacted to", Reactions: rx}}, false)
	key := "message-" + ts + "-" + ch
	t.Cleanup(func() { richview.SetExpandable(key, false) })
	var mu sync.Mutex
	var drawn []string
	theme.DrawHook = func(s string) {
		mu.Lock()
		drawn = append(drawn, s)
		mu.Unlock()
	}
	t.Cleanup(func() { theme.DrawHook = nil })
	saw := func(what func(string) bool) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, s := range drawn {
			if what(s) {
				return true
			}
		}
		return false
	}
	reset := func() {
		mu.Lock()
		drawn = drawn[:0]
		mu.Unlock()
	}
	more := func(s string) bool { return strings.HasSuffix(s, " more") }
	less := func(s string) bool { return s == "Show less" }

	v := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	f := frameFn(v)
	until(t, 5*time.Second, "the collapsed bar", f, func() bool { return saw(more) })
	if on, ok := richview.Expandable(key); on || ok {
		t.Fatalf("the bar's key has a state before any click: %v %v", on, ok)
	}
	v.s.rows[ts].reactExpand.Click() // "N more"
	for i := 0; i < 3; i++ {
		f()
	}
	if on, _ := richview.Expandable(key); !on {
		t.Fatal(`"N more" didn't open the bar's key`)
	}

	// another view of the message starts open
	reset()
	w := NewChannelView(coreHost{app: app, th: theme.New(false)}, ch)
	g := frameFn(w)
	until(t, 5*time.Second, "the second view's open bar", g, func() bool { return saw(less) })
	if saw(more) {
		t.Error(`the second view drew "N more": it didn't read the store`)
	}

	// "Show less" closes it in the store
	w.s.rows[ts].reactExpand.Click()
	for i := 0; i < 3; i++ {
		g()
	}
	if on, ok := richview.Expandable(key); !ok || on {
		t.Errorf(`"Show less" left the key %v %v, want a stored false`, on, ok)
	}
	reset()
	for i := 0; i < 3; i++ {
		g()
	}
	if !saw(more) || saw(less) {
		t.Error(`after "Show less" the bar isn't collapsed`)
	}
}

// OwlMode, in a thread it replies to through Owl, patches ReactionBar to
// hand Original its className plus its own class (taut-owl-reactions and
// a theme class) and rings every pill in the owl colour:
// .c-reaction_bar.<its class> .c-reaction{box-shadow:0 0 0 1px <owl>},
// with an owl-tinted hover and reacted background. In Slack that ring
// replaces the reacted pill's own (client-boot-styles cf726c4f:
// .c-reaction--reacted{box-shadow:0 0 0 1px var(--dt_color-base-inv-hgl-1)}),
// and it follows the pill's 9999px radius. α.113 entered .c-reaction_bar
// without the className, so no rule reached the pills. The plugin here
// does the same with its own class and rule (Taut is GPLv3; its source
// isn't copied).

const ringReactionsPlugin = `(() => {
const TautPlugin = globalThis.TautPlugin;
class RingReactions extends TautPlugin {
  static id = 'RingReactions'
  static pluginName = 'Ring Reactions'
  static description = 'rings the reaction pills in red'
  static authors = ['jeremy']
  static defaultConfig = { enabled: true }
  start() {
    this.api.setStyle('.c-reaction_bar.ring-test .c-reaction { box-shadow: 0 0 0 1px rgb(214, 48, 49); }')
    this.api.patchComponent('ReactionBar', (Original) => (props) =>
      React.createElement(Original, { ...props, className: (props.className ?? '') + ' ring-test' }))
  }
}
return RingReactions
})()`

var ringRed = color.NRGBA{R: 214, G: 48, B: 49, A: 0xff}

// near reports c within tol of want on every channel.
func ringNear(c color.RGBA, want color.NRGBA, tol int) bool {
	d := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	return d(c.R, want.R) <= tol && d(c.G, want.G) <= tol && d(c.B, want.B) <= tol
}

// ringPixels counts the pixels near c in img's rect r and their bounds.
func ringPixels(img *image.RGBA, r image.Rectangle, c color.NRGBA, tol int) (int, image.Rectangle) {
	n, bb := 0, image.Rectangle{}
	b := r.Intersect(img.Bounds())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if ringNear(img.RGBAAt(x, y), c, tol) {
				n++
				bb = bb.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return n, bb
}

func TestOwlReactionsRing(t *testing.T) {
	_, _, tt, _, h := pluginEnv(t)
	install(t, tt, []byte(ringReactionsPlugin))
	until(t, 5*time.Second, "ReactionBar patched", func() {}, func() bool { return slackc.Patched("ReactionBar") })
	v := NewChannelView(h, tGen)
	v.Preview = true
	const w, hgt = 700, 560
	ops := new(op.Ops)
	frame := func() { shotFrame(v, h.th, w, hgt, ops) }
	until(t, 5*time.Second, "the reacted message", frame, func() bool { return v.s.rows[tsTada] != nil })
	var img *image.RGBA
	var n int
	var ring image.Rectangle
	// the reacted message's row, in the view
	rowRect := func() image.Rectangle {
		s := v.s
		for i := s.visible[0]; i < s.visible[1] && i < len(s.items); i++ {
			if s.items[i].key == tsTada && s.heights[i] > 0 {
				return image.Rect(0, s.pos[i], w, s.pos[i]+s.heights[i])
			}
		}
		return image.Rectangle{}
	}
	// one 1px ring round the 43px pill: its flat top and bottom (2 x 19
	// px) and the strongest pixels of its round ends. 60 held only while
	// the UnstyledButton "@" box painted a second, square ring under the
	// pill's own (slackc.Slot.OwnBox).
	until(t, 10*time.Second, "the pill ringed in the rule's red", frame, func() bool {
		img = pixeltest.Render(t, w, hgt, ops)
		n, ring = ringPixels(img, rowRect(), ringRed, 40)
		return n >= 30
	})
	// one pill: the 24px pill and the 1px ring around it
	if ring.Dy() < 25 || ring.Dy() > 27 || ring.Dx() < 30 || ring.Dx() > 80 {
		t.Errorf("red ring bounds %v (%d px): want one 26px-tall ring around the 24px pill", ring, n)
	}
	// round ends: the bounds' corners are outside the ring, the middle of
	// its left edge on it
	mid := (ring.Min.Y + ring.Max.Y) / 2
	for _, p := range []image.Point{ring.Min, {ring.Max.X - 1, ring.Min.Y}, {ring.Min.X, ring.Max.Y - 1}, ring.Max.Sub(image.Pt(1, 1))} {
		if ringNear(img.RGBAAt(p.X, p.Y), ringRed, 60) {
			t.Errorf("ring corner %v is red: drawn square, not round like the pill", p)
		}
	}
	if !ringNear(img.RGBAAt(ring.Min.X, mid), ringRed, 60) && !ringNear(img.RGBAAt(ring.Min.X+1, mid), ringRed, 60) {
		t.Errorf("no ring at the pill's left end (%v)", image.Pt(ring.Min.X, mid))
	}
	// the rule's ring replaces the reacted pill's own (Slack's is a
	// box-shadow too): none of the native ring's blue along the pill's top
	// and bottom edges, just inside the rule's ring (the count's glyphs,
	// the same blue, sit in the middle)
	c := colorsFor(h.th)
	nb := 0
	for _, y := range []int{ring.Min.Y + 1, ring.Max.Y - 2} {
		nb += pixeltest.Count(img, image.Rect(ring.Min.X+12, y, ring.Max.X-12, y+1), c.ReactSelfBorder, 24)
	}
	if nb > 2 {
		t.Errorf("%d px of the reacted pill's own ring colour %v on its edges inside the rule's ring: both drawn", nb, c.ReactSelfBorder)
	}
}
