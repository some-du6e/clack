package richview

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/op"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/hovercard"
)

func TestMentionsAndLinks(t *testing.T) {
	t.Run("GroupMentionFollowsLateMembership", testGroupMentionFollowsLateMembership)
	t.Run("UnknownGroupDrawsNoID", testUnknownGroupDrawsNoID)
	t.Run("MentionLabelFromPlugins", testMentionLabelFromPlugins)
	t.Run("MentionReadsMemberWhenDrawn", testMentionReadsMemberWhenDrawn)
	t.Run("SystemMentionUnknownIsEmpty", testSystemMentionUnknownIsEmpty)
	t.Run("MentionColorsLikeSlack", testMentionColorsLikeSlack)
	t.Run("NoLinkingMentionsAreInert", testNoLinkingMentionsAreInert)
	t.Run("NoLinkingTakesNoHand", testNoLinkingTakesNoHand)
	t.Run("ChannelTabSlugPill", testChannelTabSlugPill)
}

// A mention of a group the store can't name draws MissingUserGroup's bar,
// never the group's id, and lays out again once the group is found not to
// exist or the store names it.
func testUnknownGroupDrawsNoID(t *testing.T) {
	s := store.New("")
	miss := MemberLoading
	SetGroupMiss(func(string) MemberMiss { return miss })
	t.Cleanup(func() { SetGroupMiss(nil) })
	const id = "S0LATEGRP01"
	d := rt.Doc{Blocks: rt.FromMrkdwn(s, "by <!subteam^"+id+"> and <!subteam^"+id+"|@named>")}
	st := newTestStyle()
	v := layoutAt(st, d, Options{}, 480)
	check := func(when string, bar bool) {
		t.Helper()
		var ops op.Ops
		v.Layout(testGtx(&ops, 480), st, &recHandler{})
		var txt string
		for _, f := range textFrags(&v.d) {
			txt += f.sh.str
		}
		if strings.Contains(txt, id) == bar {
			t.Errorf("%s: drew %q", when, txt)
		}
		if !strings.Contains(txt, "@named") {
			t.Errorf("%s: a mention with its own label isn't drawn: %q", when, txt)
		}
		bars := 0
		for _, b := range v.d.boxes {
			if b.r.Dy() == 8 && b.r.Dx() >= 80 {
				bars++
			}
		}
		if want := map[bool]int{true: 1}[bar]; bars != want {
			t.Errorf("%s: %d bars, want %d", when, bars, want)
		}
	}
	check("unknown", true)
	miss = MemberGone
	check("non-existent", true)
	miss = MemberLoaded
	check("named", false) // the converted text, until "names" converts it again
}

// A group mention converted before usergroups.membership answered (a
// launch's first messages, Activity's rows) takes the self highlight once
// it does, and loses it on leaving or deactivation, without being
// converted again (groups.go). Synthetic groups.
func testGroupMentionFollowsLateMembership(t *testing.T) {
	s := store.New("")
	SetGroupMember(s.InUsergroup)
	t.Cleanup(func() { SetGroupMember(nil) })
	d := rt.Doc{Blocks: rt.FromMrkdwn(s, "<!subteam^S1> <!subteam^S2>")}
	s.SetUsergroups([]slack.Usergroup{{ID: "S1", Handle: "mine"}, {ID: "S2", Handle: "other"}})
	// converted with raw ids: the names are a reconversion's job
	st := newTestStyle()
	v := layoutAt(st, d, Options{}, 480)
	check := func(when string, self bool) {
		t.Helper()
		var ops op.Ops
		v.Layout(testGtx(&ops, 480), st, &recHandler{})
		want := map[bool]color.NRGBA{false: st.Palette.MentionText, true: st.Palette.SelfLinkText}
		if got := findFrag(t, &v.d, "@S1").col; got != want[self] {
			t.Errorf("%s: your group %v, want %v", when, got, want[self])
		}
		if got := findFrag(t, &v.d, "@S2").col; got != want[false] {
			t.Errorf("%s: another group %v, want %v", when, got, want[false])
		}
	}
	check("before membership", false)
	s.SetMyUsergroups([]string{"S1"})
	check("usergroups.membership answered", true)
	s.SetMyUsergroup("S1", false)
	check("subteam_self_removed", false)
	s.SetMyUsergroup("S1", true)
	check("subteam_self_added", true)
	s.PutUsergroup(slack.Usergroup{ID: "S1", Handle: "mine", DateDelete: 1})
	check("deactivated", false)
	for _, sp := range d.Blocks[0].Spans {
		if sp.Self {
			t.Errorf("the shared doc's span was written: %+v", sp)
		}
	}
}

// A user mention names the member as plugins present it (Nicknames'
// patched members slice, through the ui root's MemberLabel): the label
// replaces the parsed "@name", the doc is laid out again when the label
// changes, and the parsed name comes back when the plugin stops changing
// the member. Synthetic names.
func testMentionLabelFromPlugins(t *testing.T) {
	labels := map[string]string{}
	calls := 0
	SetMemberLabel(func(id string) (string, bool) {
		calls++
		n, ok := labels[id]
		return n, ok
	})
	t.Cleanup(func() { SetMemberLabel(nil) })
	st := NewStyle(themeShaper(), noImages{}, LightPalette())
	doc := rt.Doc{Blocks: []rt.Block{{Kind: rt.Paragraph, Spans: []rt.Span{
		{Kind: rt.Text, Text: "ping "},
		{Kind: rt.User, Text: "@alice", ID: "UALICE0001"},
		{Kind: rt.Text, Text: " about the "},
		{Kind: rt.Channel, Text: "#general", ID: "C0GENERAL1"},
	}}}}
	const w = 480
	v := layoutAt(st, doc, Options{}, w)
	text := func() string {
		var ops op.Ops
		v.Layout(testGtx(&ops, w), st, &recHandler{})
		return v.TextRange(0, v.PlainLen())
	}
	if got := text(); !strings.Contains(got, "@alice") {
		t.Fatalf("unpatched: %q, want the parsed @alice", got)
	}
	labels["UALICE0001"] = "Ally the Nicknamed"
	if got := text(); !strings.Contains(got, "@Ally the Nicknamed") || strings.Contains(got, "@alice") {
		t.Errorf("with a nickname: %q", got)
	}
	if got := text(); !strings.Contains(got, "#general") {
		t.Errorf("the channel mention changed: %q", got)
	}
	delete(labels, "UALICE0001")
	if got := text(); !strings.Contains(got, "@alice") || strings.Contains(got, "Ally") {
		t.Errorf("the nickname removed: %q", got)
	}
	// no hook (no plugin runtime): nothing is asked or recorded
	SetMemberLabel(nil)
	calls = 0
	v2 := layoutAt(st, doc, Options{}, w)
	if len(v2.d.names) != 0 || calls != 0 {
		t.Errorf("without a hook the layout recorded %d mentions and asked %d times", len(v2.d.names), calls)
	}
}

// A mention whose member the store didn't hold when its message loaded
// (core builds message docs without asking: core/lazy_users.go) reads the
// member as it draws (MemberRead, Slack's getMemberById in MemberSlug):
// each layout reads it, and until the member is known the mention is
// BaseMissingMember's bar (MissingText: 120px by 8, its bottom on the
// baseline; outlined once users/info says there's no such member), never
// the parsed id, in the drawing or the plain text. Then the doc is laid
// out again with the name; a plugin's label still wins. Synthetic names.
func testMentionReadsMemberWhenDrawn(t *testing.T) {
	known := map[string]string{}
	gone := map[string]bool{}
	reads := 0
	SetMemberRead(func(id string) (string, MemberMiss) {
		reads++
		if n, ok := known[id]; ok {
			return n, MemberLoaded
		}
		if gone[id] {
			return "", MemberGone
		}
		return "", MemberLoading
	})
	t.Cleanup(func() { SetMemberRead(nil) })
	st := NewStyle(themeShaper(), noImages{}, LightPalette())
	doc := rt.Doc{Blocks: []rt.Block{{Kind: rt.Paragraph, Spans: []rt.Span{
		{Kind: rt.Text, Text: "ping "},
		{Kind: rt.User, Text: "@UBOB000001", ID: "UBOB000001"},
		{Kind: rt.Text, Text: " please"},
	}}}}
	const w = 480
	v := layoutAt(st, doc, Options{}, w)
	text := func() string {
		var ops op.Ops
		v.Layout(testGtx(&ops, w), st, &recHandler{})
		return v.TextRange(0, v.PlainLen())
	}
	// the bar: a 120x8 box whose bottom is the text's baseline
	bar := func() (b box, ok bool) {
		for _, bx := range v.d.boxes {
			if bx.r.Dx() == 120 && bx.r.Dy() == 8 {
				return bx, true
			}
		}
		return box{}, false
	}
	baseline := func() int {
		for _, f := range textFrags(&v.d) {
			return int(f.y)
		}
		return -1
	}
	got := text()
	if strings.Contains(got, "UBOB000001") || !strings.Contains(got, "ping") || !strings.Contains(got, "please") {
		t.Fatalf("unknown member: %q, want the text around the mention and no id", got)
	}
	if m := v.MissingMembers(); len(m) != 1 || m[0] != "UBOB000001" {
		t.Fatalf("unknown member: bars for %v, want UBOB000001's", m)
	}
	b, ok := bar()
	if !ok {
		t.Fatalf("unknown member: no 120x8 MissingText bar among %d boxes", len(v.d.boxes))
	}
	if b.kind != bFill || b.fill != st.Palette.Missing || b.r.Max.Y != baseline() {
		t.Errorf("unknown member's bar: kind %v fill %v bottom %d (baseline %d), want base-ter on the baseline", b.kind, b.fill, b.r.Max.Y, baseline())
	}
	n := reads
	text()
	if reads <= n {
		t.Errorf("a drawn mention didn't read its member again (%d reads, then %d)", n, reads)
	}
	// users/info didn't return it: the outlined bar
	gone["UBOB000001"] = true
	if got := text(); strings.Contains(got, "UBOB000001") {
		t.Errorf("non-existent member: %q shows the id", got)
	}
	if b, ok := bar(); !ok || b.kind != bBorder || b.stroke != st.Palette.MissingLine || b.fill.A != 0 {
		t.Errorf("non-existent member: bar %+v (found %v), want the 1px outline", b, ok)
	}
	known["UBOB000001"] = "bob"
	if got := text(); !strings.Contains(got, "@bob") || strings.Contains(got, "UBOB000001") {
		t.Errorf("the member arrived: %q, want @bob", got)
	}
	if m := v.MissingMembers(); len(m) != 0 {
		t.Errorf("the member arrived: still bars for %v", m)
	}
	if _, ok := bar(); ok {
		t.Error("the member arrived: the bar is still drawn")
	}
	SetMemberLabel(func(id string) (string, bool) { return "Bobby", id == "UBOB000001" })
	t.Cleanup(func() { SetMemberLabel(nil) })
	if got := text(); !strings.Contains(got, "@Bobby") {
		t.Errorf("a plugin's label: %q, want @Bobby", got)
	}
}

// A system message (Muted) names its people with RollupName, whose name
// for a member the store can't name is "": no bar and no id, then the
// name once it loads. Synthetic names.
func testSystemMentionUnknownIsEmpty(t *testing.T) {
	known := map[string]string{}
	SetMemberRead(func(id string) (string, MemberMiss) {
		if n, ok := known[id]; ok {
			return n, MemberLoaded
		}
		return "", MemberLoading
	})
	t.Cleanup(func() { SetMemberRead(nil) })
	st := NewStyle(themeShaper(), noImages{}, LightPalette())
	doc := rt.Doc{Blocks: []rt.Block{{Kind: rt.Paragraph, Spans: []rt.Span{
		{Kind: rt.User, Text: "", ID: "UCAROL0001"},
		{Kind: rt.Text, Text: " joined the channel"},
	}}}}
	const w = 480
	v := layoutAt(st, doc, Options{Muted: true}, w)
	text := func() string {
		var ops op.Ops
		v.Layout(testGtx(&ops, w), st, &recHandler{})
		return v.TextRange(0, v.PlainLen())
	}
	if got := text(); strings.Contains(got, "UCAROL0001") || !strings.Contains(got, "joined the channel") {
		t.Errorf("unknown member: %q", got)
	}
	if m := v.MissingMembers(); len(m) != 0 {
		t.Errorf("a system message drew bars for %v", m)
	}
	known["UCAROL0001"] = "carol"
	if got := text(); !strings.Contains(got, "carol joined the channel") {
		t.Errorf("the member arrived: %q, want carol joined the channel", got)
	}
}

// Slack's mention classes (client-boot-styles .c-member_slug--link and
// --mention, .c-mrkdwn__user_group--link and --mention, .c-mrkdwn__broadcast
// --link --mention; the 2026 tokens of slack-kit-gantry-v2-styles): every
// mention box has 3px corners and 1px 2px padding. A person or group:
// content-hgl-1 on surf-hgl-1 (light #1264a3 on #36c5f021, dark #2ba5ce on
// #03669640). A mention of you, or of a group you're in: surf-hgl-3 behind
// the link color (#ffc6002e; dark #a073002e under content-hgl-3 #dea700).
// A broadcast: bold, surf-hgl-3, the text color (dark content-hgl-3).
// Karim's dark "@channel" in Activity (2026-11-10) was light text on a
// rgba(242,199,68,.3) box.
func testMentionColorsLikeSlack(t *testing.T) {
	for _, dark := range []bool{false, true} {
		st := newTestStyle()
		if dark {
			st.SetPalette(DarkPalette())
		}
		p := st.Palette
		d := doc(para(
			rt.Span{Kind: rt.User, Text: "@alice", ID: "U1"}, txt(" "),
			rt.Span{Kind: rt.User, Text: "@me", ID: "U9", Self: true}, txt(" "),
			rt.Span{Kind: rt.Usergroup, Text: "@design", ID: "S1", Self: true}, txt(" "),
			rt.Span{Kind: rt.Usergroup, Text: "@ops", ID: "S2"}, txt(" "),
			rt.Span{Kind: rt.Broadcast, Text: "@channel", ID: "channel", Self: true},
		))
		v := layoutAt(st, d, Options{}, 800)
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		link, self, text := rgb(18, 100, 163), rgb(18, 100, 163), rgb(29, 28, 29)
		linkBg, selfBg := Over(rgba(54, 197, 240, 0x21/255.0), p.Panel), Over(rgba(255, 198, 0, 0x2e/255.0), p.Panel)
		if dark {
			link, self, text = rgb(43, 165, 206), rgb(222, 167, 0), rgb(222, 167, 0)
			linkBg, selfBg = Over(rgba(3, 102, 150, 0x40/255.0), p.Panel), Over(rgba(160, 115, 0, 0x2e/255.0), p.Panel)
		}
		for _, c := range []struct {
			text   string
			fg, bg color.NRGBA
		}{
			{"@alice", link, linkBg}, {"@me", self, selfBg}, {"@design", self, selfBg}, {"@ops", link, linkBg}, {"@channel", text, selfBg},
		} {
			f := findFrag(t, &v.d, c.text)
			if f.col != c.fg {
				t.Errorf("%s %s: text %v, want %v", mode, c.text, f.col, c.fg)
			}
			var pill *box
			for i := range v.d.boxes {
				if b := &v.d.boxes[i]; b.kind == bFill && boxContainsFrag(*b, f) {
					pill = b
				}
			}
			if pill == nil {
				t.Errorf("%s %s: no box", mode, c.text)
				continue
			}
			if pill.fill != c.bg {
				t.Errorf("%s %s: box %v, want %v", mode, c.text, pill.fill, c.bg)
			}
			if pill.radius != 3 {
				t.Errorf("%s %s: corners %d, want 3", mode, c.text, pill.radius)
			}
			if l, r := f.x-float32(pill.r.Min.X), float32(pill.r.Max.X)-(f.x+f.w); l < 1.5 || l > 2.5 || r < 1.5 || r > 2.5 {
				t.Errorf("%s %s: horizontal padding %.1f / %.1f, want 2", mode, c.text, l, r)
			}
		}
	}
}

// Options.NoLinking is SimpleRichTextPreview without withSlackLinks: a
// channel's, a member's and a link's spans are drawn, but no target is
// under the pointer, so no hover card and no click; without it the
// channel mention is BaseMrkdwnChannel's link, its ChannelHoverCard.
func testNoLinkingMentionsAreInert(t *testing.T) {
	c := &hovercard.Controller{}
	ptr := image.Point{}
	c.Pointer = func() image.Point { return ptr }
	hovercard.SetDefault(c)
	defer hovercard.SetDefault(nil)
	t0 := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	d := doc(para(txt("see "), rt.Span{Kind: rt.Channel, Text: "#plans", ID: "C0NOLINK01"}, txt(" and "),
		rt.Span{Kind: rt.User, Text: "@robin", ID: "U0NOLINK01"}, txt(" at "), rt.Span{Kind: rt.Link, Text: "doc", URL: "https://example.invalid/doc"}))
	for _, inert := range []bool{false, true} {
		hs := newHarness(d, &recHandler{})
		hs.v.SetOptions(Options{NoLinking: inert})
		hs.frame()
		for _, label := range []string{"#plans", "@robin", "doc"} {
			f := findFrag(t, &hs.v.d, label)
			p := center(f)
			ptr = image.Pt(int(p.X+.5), int(p.Y+.5))
			hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
			hs.frame()
			c.Frame(t0, false, false)
			_, pending := c.Pending()
			hit := hs.v.targetAt(f32.Pt(p.X, p.Y)) >= 0
			switch {
			case inert && (pending || hit):
				t.Errorf("NoLinking: %s takes the pointer (card %v, target %v)", label, pending, hit)
			case !inert && label == "#plans" && !pending:
				t.Errorf("a linked %s reports no hover card", label)
			}
			hs.send(pointer.Event{Kind: pointer.Leave, Source: pointer.Mouse, Position: p})
			hs.frame()
			c.Frame(t0, false, false)
		}
	}
}

// Under NoLinking (pointer-events:none) the mentions and links don't set
// the hand either; without it they do.
func testNoLinkingTakesNoHand(t *testing.T) {
	d := doc(para(txt("see "), rt.Span{Kind: rt.Channel, Text: "#plans", ID: "C0NOLINK01"}, txt(" at "),
		rt.Span{Kind: rt.Link, Text: "doc", URL: "https://example.invalid/doc"}))
	for _, inert := range []bool{false, true} {
		hs := newHarness(d, &recHandler{})
		hs.v.SetOptions(Options{NoLinking: inert})
		hs.frame()
		for _, label := range []string{"#plans", "doc"} {
			f := findFrag(t, &hs.v.d, label)
			if got := hs.v.handFrag(f, false); got == inert {
				t.Errorf("NoLinking %v: %s takes the hand %v", inert, label, got)
			}
		}
	}
}

// A resolved channel-tab slug (richtext tabslug.go) is a RichTextSlug
// pill: the tab's icon, "Pins in ", the private channel's lock where its
// name starts, then the name; one slug target that links to the tab and
// keeps the tab id for TabSlugCard. Synthetic names.
func testChannelTabSlugPill(t *testing.T) {
	st := NewStyle(themeShaper(), noImages{}, LightPalette())
	doc := rt.Doc{Blocks: []rt.Block{{Kind: rt.Paragraph, Spans: []rt.Span{
		{Kind: rt.ChannelTab, Text: "Pins in secret", Pre: len("Pins in "), ID: "G1", URL: "/archives/G1/tabs/pins",
			Icon: "pin", ChIcon: "lock", Chan: "secret"},
	}}}}
	v := layoutAt(st, doc, Options{}, 520)
	var order []string
	for i := range v.d.frags {
		f := &v.d.frags[i]
		switch {
		case f.kind == fText && f.sh != nil && strings.TrimSpace(f.sh.str) != "":
			order = append(order, strings.TrimSpace(f.sh.str))
		case f.kind != fText && strings.HasPrefix(f.url, iconURL):
			order = append(order, f.url)
		}
	}
	if got, want := strings.Join(order, " "), "icon:pin Pins in icon:lock secret"; got != want {
		t.Errorf("the pill's parts %q, want %q", got, want)
	}
	name := findFrag(t, &v.d, "secret")
	tg := v.d.targets[name.target]
	if !tg.slug || tg.underline || tg.kind != tLink || tg.url != "/archives/G1/tabs/pins" || tg.id != "G1" || tg.tab != "pins" {
		t.Errorf("the slug's target %+v", tg)
	}
}
