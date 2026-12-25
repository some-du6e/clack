package composer

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/hovercard"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Texty's @group tooltip (group_tip.go): TextyTooltipUserGroup over a
// user group slug in the composer. Synthetic data and internal/fakeslack
// only. With COMPOSER_AUDIT_SHOTS_DIR set (composer-audit-shots) the
// tooltip is saved light and dark at 2x, for a 6-member group and a
// 14-member one ("… and 4 others").

// bigGroupID is a synthetic workspace group of 14 (past
// TooltipMemberNames' 11).
const bigGroupID = "S0FAKETIPS"

// groupTipEnv is a composer over fakeslack with the boot's user groups
// (and bigGroupID) stored, the viewer signed in, and a count of
// usergroups.users.list calls.
type groupTipEnv struct {
	t     *testing.T
	app   *core.App
	c     *Composer
	r     input.Router
	ops   op.Ops
	now   time.Time
	scale float32
	size  image.Point
	mu    sync.Mutex
	lists map[string]int
}

func newGroupTipEnv(t *testing.T, dark bool, scale float32) *groupTipEnv {
	t.Helper()
	app, fs := fakeslackApp(t)
	stubTyping(t)
	e := &groupTipEnv{t: t, app: app, now: time.Now(), scale: scale, lists: map[string]int{}}
	big := make([]string, 14)
	for i := range big {
		big[i] = fmt.Sprintf("U0FAKE%05d", i+1)
	}
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method != "usergroups.users.list" {
			return nil, false
		}
		e.mu.Lock()
		e.lists[form.Get("usergroup")]++
		e.mu.Unlock()
		if form.Get("usergroup") == bigGroupID {
			return map[string]any{"ok": true, "users": big}, true
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gs, err := app.C.Usergroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gs = append(gs, slack.Usergroup{ID: bigGroupID, Handle: "bigcrew", Name: "Big crew", UserCount: 14, TeamID: fakeslack.TeamID})
	app.S.SetUsergroups(gs)
	app.S.Lock()
	app.S.Self = slack.User{ID: fakeslack.SelfID, Name: "self"}
	app.S.Unlock()
	ch := fs.ChannelIDs()[0]
	clearDraft(ch, "")
	t.Cleanup(func() { clearDraft(ch, "") })
	sh := theme.NewShaper()
	th := theme.New(dark)
	th.SetShapers(sh, sh)
	e.c = New(&slickHost{app: app, th: th}, ch, "")
	t.Cleanup(e.c.Close)
	e.c.st = e.c.editorStyle()
	e.size = image.Pt(int(560*scale), int(220*scale))
	return e
}

// listCalls is how many times usergroups.users.list was asked for group.
func (e *groupTipEnv) listCalls(group string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lists[group]
}

// frame lays out the editor 140dp down (room for the tooltip above it).
func (e *groupTipEnv) frame() {
	e.ops.Reset()
	th := e.c.h.Theme()
	paint.FillShape(&e.ops, th.C.Bg, clip.Rect{Max: e.size}.Op())
	gtx := layout.Context{Ops: &e.ops, Metric: unit.Metric{PxPerDp: e.scale, PxPerSp: e.scale}, Source: e.r.Source(), Now: e.now,
		Constraints: layout.Exact(e.size)}
	slackc.Frame(gtx)
	off := e.edOrigin()
	st := op.Offset(off).Push(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(e.size.X-off.X*2, int(60*e.scale))}
	e.c.layoutEditor(g)
	st.Pop()
	e.r.Frame(&e.ops)
	e.now = e.now.Add(16 * time.Millisecond)
}

func (e *groupTipEnv) edOrigin() image.Point { return image.Pt(int(20*e.scale), int(140*e.scale)) }

// move puts the pointer at p (editor px) and lays out two frames.
func (e *groupTipEnv) move(p image.Point) {
	w := p.Add(e.edOrigin())
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(w.X), float32(w.Y))})
	e.frame()
	e.frame()
}

// atomCentre is the middle of the pill at rune pos.
func (e *groupTipEnv) atomCentre(pos int) image.Point {
	a, b := e.c.ed.PosRect(pos), e.c.ed.PosRect(pos+1)
	return image.Pt((a.Min.X+b.Min.X)/2, (a.Min.Y+a.Max.Y)/2)
}

// setDoc puts "cc " + the atom + " hi" in the composer.
func (e *groupTipEnv) setDoc(at *Atom) {
	d := NewDoc()
	d.Insert(0, "cc ", Attr{})
	d.InsertAtom(3, at)
	d.Insert(4, " hi", Attr{})
	e.c.ed.SetDoc(d)
	e.frame()
}

func (e *groupTipEnv) wait(what string, cond func() bool) {
	e.t.Helper()
	dl := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(dl) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
		e.frame()
	}
}

func TestGroupTooltipLikeSlack(t *testing.T) {
	e := newGroupTipEnv(t, false, 1)
	g := &e.c.gtip
	e.setDoc(&Atom{Kind: AtomUsergroup, ID: fakeslack.WorkspaceGroupID, Text: "@snackcrew"})

	// no members stored: the hover fetches them, nothing shows meanwhile
	e.move(e.atomCentre(3))
	if g.last != fakeslack.WorkspaceGroupID {
		t.Fatalf("hovering the slug: group %q, want %s", g.last, fakeslack.WorkspaceGroupID)
	}
	e.wait("usergroups.users.list", func() bool { ids, _ := e.app.UsergroupTooltipIDs(fakeslack.WorkspaceGroupID); return len(ids) == 6 })
	if n := e.listCalls(fakeslack.WorkspaceGroupID); n != 1 {
		t.Errorf("usergroups.users.list asked %d times, want once", n)
	}
	e.frame()
	if !g.tip.Showing(e.now) {
		t.Fatal("the members came in but no tooltip shows (no delay: a Popover from onMouseOver)")
	}
	ids, _ := e.app.UsergroupTooltipIDs(fakeslack.WorkspaceGroupID)
	items := popups.TooltipMemberNameItems(ids, fakeslack.SelfID, e.app.S.MemberName)
	if len(items) != 6 || items[0].Text != "You" {
		t.Errorf("items %+v: want 6, the viewer (first) as You", items)
	}

	// off the slug it hides at once; back on, no second fetch
	e.move(image.Pt(2, e.atomCentre(3).Y))
	if g.last != "" || g.tip.Showing(e.now) {
		t.Errorf("off the slug: group %q, showing %v", g.last, g.tip.Showing(e.now))
	}
	e.move(e.atomCentre(3))
	if !g.tip.Showing(e.now) || e.listCalls(fakeslack.WorkspaceGroupID) != 1 {
		t.Errorf("back on the slug: showing %v, %d lists; want shown from the stored members, 1 list", g.tip.Showing(e.now), e.listCalls(fakeslack.WorkspaceGroupID))
	}

	// a selection with a length: showTooltip returns
	e.c.ed.SetSelection(0, 2)
	e.frame()
	e.frame()
	if g.tip.Showing(e.now) {
		t.Error("the tooltip shows with text selected")
	}
	e.c.ed.SetSelection(0, 0)

	// a person's slug has no group tooltip
	e.setDoc(&Atom{Kind: AtomUser, ID: fakeslack.ProfileID, Text: "@prof"})
	e.move(e.atomCentre(3))
	if g.last != "" || g.tip.Showing(e.now) {
		t.Errorf("over a user slug: group %q, showing %v", g.last, g.tip.Showing(e.now))
	}
}

// TooltipMemberNames past 11: the first 10 and "4 others".
func TestGroupTooltipTruncatesLikeSlack(t *testing.T) {
	e := newGroupTipEnv(t, false, 1)
	e.setDoc(&Atom{Kind: AtomUsergroup, ID: bigGroupID, Text: "@bigcrew"})
	e.move(e.atomCentre(3))
	e.wait("the 14 members", func() bool { ids, _ := e.app.UsergroupTooltipIDs(bigGroupID); return len(ids) == 14 })
	e.frame()
	ids, _ := e.app.UsergroupTooltipIDs(bigGroupID)
	items := popups.TooltipMemberNameItems(ids, fakeslack.SelfID, e.app.S.MemberName)
	if len(items) != 11 || items[10].Text != "4 others" {
		t.Errorf("14 members: %d items, last %+v; want 10 names and \"4 others\"", len(items), items[len(items)-1])
	}
	if !e.c.gtip.tip.Showing(e.now) {
		t.Error("no tooltip over the 14-member group")
	}
}

func TestGroupTooltipShots(t *testing.T) {
	dir := os.Getenv("COMPOSER_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("COMPOSER_AUDIT_SHOTS_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		for _, grp := range []struct{ id, handle, name string }{
			{fakeslack.WorkspaceGroupID, "@snackcrew", "group-tooltip"},
			{bigGroupID, "@bigcrew", "group-tooltip-14"},
		} {
			e := newGroupTipEnv(t, dark, 2)
			e.setDoc(&Atom{Kind: AtomUsergroup, ID: grp.id, Text: grp.handle})
			e.move(e.atomCentre(3))
			e.wait("the members", func() bool { ids, _ := e.app.UsergroupTooltipIDs(grp.id); return len(ids) > 0 })
			// the names: users.info for each member
			time.Sleep(500 * time.Millisecond)
			e.frame()
			e.frame()
			img := pixeltest.Render(t, e.size.X, e.size.Y, &e.ops)
			name := grp.name + "-" + map[bool]string{false: "light", true: "dark"}[dark]
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
	}
}

// Texty's tooltips and hover cards over the composer's atoms
// (texty_tip.go): an emoji's title tooltip and a person's profile card.
// Synthetic data and internal/fakeslack only. With
// COMPOSER_AUDIT_SHOTS_DIR set (composer-audit-shots) the emoji tooltip
// is saved light and dark at 2x, in the middle of the box and at its
// left edge against the window's.

// windowIs makes the test frame the window for tooltip placement: its
// size, and the last pointer move (frame coordinates are window ones).
func (e *groupTipEnv) windowIs(ptr *image.Point) {
	ws, wp := theme.WindowSize, theme.WindowPointer
	e.t.Cleanup(func() { theme.WindowSize, theme.WindowPointer = ws, wp })
	theme.WindowSize = func() image.Point { return e.size }
	theme.WindowPointer = func() (image.Point, bool) { return *ptr, true }
}

// moveWin is move with the window pointer kept up to date.
func (e *groupTipEnv) moveWin(ptr *image.Point, p image.Point) {
	*ptr = p.Add(e.edOrigin())
	e.move(p)
	e.frame() // the tooltip's origin learnt from the move
}

// emojiAtom has a long name, so its tooltip is wider than the room left
// of an emoji at the start of the box.
func emojiAtom() *Atom {
	return &Atom{Kind: AtomEmoji, ID: "large_green_circle", Text: ":large_green_circle:", Uni: "🟢"}
}

func TestEmojiTooltipLikeSlack(t *testing.T) {
	e := newGroupTipEnv(t, false, 1)
	var ptr image.Point
	e.windowIs(&ptr)
	tt := &e.c.ttip.tip
	e.setDoc(emojiAtom())
	e.moveWin(&ptr, e.atomCentre(3))
	if !tt.Showing(e.now) {
		t.Fatal("no tooltip over the emoji (a Popover from onMouseOver: no delay)")
	}
	if got := emojiTitle(emojiAtom()); got != ":large_green_circle:" {
		t.Errorf("title %q, want the emoji's data-title :large_green_circle:", got)
	}
	pl := tt.Placed()
	if pl.Pos != theme.TipTop || pl.Box.Empty() {
		t.Errorf("placed %s %v, want over the emoji (TooltipTip --top)", pl.Pos, pl.Box)
	}
	if pl.Arrow.Half == 0 || pl.Arrow.C.Y != pl.Box.Max.Y {
		t.Errorf("arrow %+v: want it on the box's bottom edge", pl.Arrow)
	}
	if pl.Arrow.Half == 0 {
		t.Error("no arrow (c-tooltip__tip__arrow)")
	}
	// off the emoji it hides at once (no hover card in the document)
	e.moveWin(&ptr, image.Pt(2, e.atomCentre(3).Y))
	if tt.Showing(e.now) {
		t.Error("the tooltip stays off the emoji")
	}
	// not while text is selected
	e.moveWin(&ptr, e.atomCentre(3))
	e.c.ed.SetSelection(0, 2)
	e.frame()
	e.frame()
	if tt.Showing(e.now) {
		t.Error("the tooltip shows with text selected")
	}
	e.c.ed.SetSelection(0, 0)
	// a person's slug has no title tooltip
	e.setDoc(&Atom{Kind: AtomUser, ID: fakeslack.ProfileID, Text: "@prof"})
	e.moveWin(&ptr, e.atomCentre(3))
	if tt.Showing(e.now) {
		t.Error("a title tooltip over a user slug")
	}
}

// At the window's left edge the tooltip shifts inside instead of being
// clipped (Texty's Popover: allowance 0), its arrow still on the emoji.
func TestEmojiTooltipKeepsInsideTheWindow(t *testing.T) {
	e := newGroupTipEnv(t, false, 1)
	var ptr image.Point
	e.windowIs(&ptr)
	d := NewDoc()
	d.InsertAtom(0, emojiAtom())
	e.c.ed.SetDoc(d)
	e.frame()
	e.moveWin(&ptr, e.atomCentre(0))
	tt := &e.c.ttip.tip
	if !tt.Showing(e.now) {
		t.Fatal("no tooltip")
	}
	pl := tt.Placed()
	org := e.edOrigin()
	box := pl.Box.Add(org)
	if box.Min.X < 0 || box.Max.X > e.size.X || box.Min.Y < 0 {
		t.Errorf("tooltip %v leaves the %v window", box, e.size)
	}
	if c := e.atomCentre(0).X; pl.Arrow.C.X < c-2 || pl.Arrow.C.X > c+2 {
		t.Errorf("arrow at x %d, want on the emoji (%d)", pl.Arrow.C.X, c)
	}
}

// A person's slug opens their profile card through the root's hover card
// at once (Request.Texty); an app's or a bot's doesn't.
func TestSlugProfileCardLikeSlack(t *testing.T) {
	e := newGroupTipEnv(t, false, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e.app.EnsureUsers(ctx, []string{fakeslack.ProfileID, fakeslack.ThreadAppUserID})
	if u, ok := e.app.User(fakeslack.ProfileID); !ok || u.IsBot {
		t.Fatalf("the profile fixture: %+v %v", u, ok)
	}
	var ptr image.Point
	prev := hovercard.Default()
	ctl := &hovercard.Controller{Pointer: func() image.Point { return ptr }}
	hovercard.SetDefault(ctl)
	t.Cleanup(func() { hovercard.SetDefault(prev) })
	e.setDoc(&Atom{Kind: AtomUser, ID: fakeslack.ProfileID, Text: "@prof"})
	ptr = e.atomCentre(3).Add(e.edOrigin())
	e.move(e.atomCentre(3))
	e.frame()
	ctl.Frame(e.now, false, false)
	req, _, open := ctl.Open()
	if !open || req.UserID != fakeslack.ProfileID || !req.Texty {
		t.Fatalf("over a person's slug: open %v, %+v; want their card at once (Texty)", open, req)
	}
	// the slug's window bounds: under the pointer, inside its line
	line := e.c.ed.PosRect(3).Add(e.edOrigin())
	if !ptr.In(req.Anchor) || req.Anchor.Min.Y < line.Min.Y || req.Anchor.Max.Y > line.Max.Y || req.Anchor.Dx() < 8 {
		t.Errorf("anchor %v: want the slug's box under the pointer %v, in its line %v", req.Anchor, ptr, line)
	}
	// off the slug: closes after hideTooltipDelayed's 250ms
	e.move(image.Pt(2, e.atomCentre(3).Y))
	ctl.Frame(e.now, false, false)
	if _, _, open := ctl.Open(); !open {
		t.Error("closed at once; Texty waits 250ms (the pointer may be going to the card)")
	}
	ctl.Frame(e.now.Add(300*time.Millisecond), false, false)
	if _, _, open := ctl.Open(); open {
		t.Error("still open 300ms after leaving the slug")
	}
	// an app's bot user: no profile card (renderComposerAppHoverCard)
	e.setDoc(&Atom{Kind: AtomUser, ID: fakeslack.ThreadAppUserID, Text: "@launch"})
	e.move(e.atomCentre(3))
	e.frame()
	ctl.Frame(e.now.Add(time.Second), false, false)
	if req, _, open := ctl.Open(); open {
		t.Errorf("a bot's slug opened %+v", req)
	}
}

func TestTextyTooltipShots(t *testing.T) {
	dir := os.Getenv("COMPOSER_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("COMPOSER_AUDIT_SHOTS_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		for _, edge := range []bool{false, true} {
			e := newGroupTipEnv(t, dark, 2)
			var ptr image.Point
			e.windowIs(&ptr)
			pos := 3
			if edge {
				d := NewDoc()
				d.InsertAtom(0, emojiAtom())
				e.c.ed.SetDoc(d)
				e.frame()
				pos = 0
			} else {
				e.setDoc(emojiAtom())
			}
			time.Sleep(300 * time.Millisecond) // the emoji image
			e.moveWin(&ptr, e.atomCentre(pos))
			e.frame()
			img := pixeltest.Render(t, e.size.X, e.size.Y, &e.ops)
			name := "emoji-tooltip"
			if edge {
				name += "-left-edge"
			}
			name += "-" + map[bool]string{false: "light", true: "dark"}[dark]
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
	}
}

// A channel slug opens Slack's ChannelHoverCard through the root's hover
// card at once and without buttons (TextyTooltip); an app's slug shows
// renderComposerAppHoverCard's fallback, the member tooltip, at once,
// and hides it off the slug; a person's never does.
func TestSlugChannelCardAndAppTipLikeSlack(t *testing.T) {
	e := newGroupTipEnv(t, false, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e.app.EnsureUsers(ctx, []string{fakeslack.ProfileID, fakeslack.AppUserID})
	var ptr image.Point
	e.windowIs(&ptr)
	prev := hovercard.Default()
	ctl := &hovercard.Controller{Pointer: func() image.Point { return ptr }}
	hovercard.SetDefault(ctl)
	t.Cleanup(func() { hovercard.SetDefault(prev) })
	ch := e.c.ch
	e.setDoc(&Atom{Kind: AtomChannel, ID: ch, Text: "#general"})
	e.moveWin(&ptr, e.atomCentre(3))
	ctl.Frame(e.now, false, false)
	req, _, open := ctl.Open()
	if !open || req.ChannelID != ch || !req.Texty || req.Buttons || req.UserID != "" {
		t.Fatalf("over a channel slug: open %v, %+v; want %s's card at once, no buttons", open, req, ch)
	}
	if !ptr.In(req.Anchor) {
		t.Errorf("anchor %v doesn't hold the pointer %v", req.Anchor, ptr)
	}
	mt := &e.c.ttip.mtip
	if mt.Showing(e.now) {
		t.Error("the member tooltip over a channel slug")
	}
	e.moveWin(&ptr, image.Pt(2, e.atomCentre(3).Y))
	ctl.Frame(e.now, false, false) // left: the 250ms close starts
	if _, _, open := ctl.Open(); !open {
		t.Error("closed at once; Texty waits 250ms")
	}
	ctl.Frame(e.now.Add(300*time.Millisecond), false, false)
	if _, _, open := ctl.Open(); open {
		t.Error("the channel card stayed 300ms after leaving the slug")
	}

	e.setDoc(&Atom{Kind: AtomUser, ID: fakeslack.AppUserID, Text: "@app"})
	e.moveWin(&ptr, e.atomCentre(3))
	if !mt.Showing(e.now) {
		t.Fatal("no member tooltip over an app's slug (a Popover from onMouseOver: no delay)")
	}
	if pl := mt.Placed(); pl.Pos != theme.TipTop || pl.Box.Empty() {
		t.Errorf("placed %s %v, want over the slug", pl.Pos, pl.Box)
	}
	ctl.Frame(e.now.Add(time.Second), false, false)
	if req, _, open := ctl.Open(); open {
		t.Errorf("an app's slug opened a hover card %+v", req)
	}
	if dir := os.Getenv("HOVER_SHOTS_DIR"); dir != "" {
		img := pixeltest.Render(t, e.size.X, e.size.Y, &e.ops)
		if f, err := os.Create(filepath.Join(dir, "composer-app-slug-tip.png")); err == nil {
			_ = png.Encode(f, img)
			f.Close()
		}
	}
	e.moveWin(&ptr, image.Pt(2, e.atomCentre(3).Y))
	if mt.Showing(e.now) {
		t.Error("the member tooltip stays off the slug")
	}
	e.setDoc(&Atom{Kind: AtomUser, ID: fakeslack.ProfileID, Text: "@prof"})
	e.moveWin(&ptr, e.atomCentre(3))
	if mt.Showing(e.now) {
		t.Error("the member tooltip over a person's slug")
	}
}

// The composer's buttons are Slack's ComposerButton, whose Tooltip waits
// 500 ms (CDN build 36d315d11944): Aa's shows only after it, without
// plugins and with the composer drawn from OwlMode's tree.
func TestComposerButtonTipDelay(t *testing.T) {
	for _, tc := range []tbCase{tbCases[4], tbCases[0]} {
		t.Run(tc.name, func(t *testing.T) {
			g := newTBRig(t, tc, 633)
			g.settle()
			g.mouse(pointer.Move, 0, g.at(crAa))
			t0 := g.now
			tip := &g.c.ui.tip[crAa]
			for g.now.Sub(t0) < 470*time.Millisecond {
				g.frame()
				if tip.Showing(g.now) {
					t.Fatalf("Aa's tooltip showed %v into the hover; ComposerButton waits 500 ms", g.now.Sub(t0))
				}
			}
			for g.now.Sub(t0) < 560*time.Millisecond {
				g.frame()
			}
			if !tip.Showing(g.now) {
				t.Errorf("Aa's tooltip didn't show %v into the hover (%s)", g.now.Sub(t0), g.state())
			}
		})
	}
}

// NotificationBar's renderFormattingTips (SyrM): Enter on Windows, Return
// on macOS and Linux (+oeN uF isWindows), Shift only while Enter sends.
func TestHintSourceLikeSlack(t *testing.T) {
	cases := []struct {
		goos                      string
		newlinePref, preNL, inPre bool
		want                      string
	}{
		{"windows", false, false, false, "<b>Shift + Enter</b> to add a new line"},
		{"darwin", false, false, false, "<b>Shift + Return</b> to add a new line"},
		{"linux", false, false, false, "<b>Shift + Return</b> to add a new line"},
		{"windows", true, false, false, "<b>Enter</b> to add a new line"},
		{"darwin", true, false, false, "<b>Return</b> to add a new line"},
		{"linux", true, false, false, "<b>Return</b> to add a new line"},
		{"windows", false, true, true, "<b>Enter</b> to add a new line"},
		{"linux", false, true, true, "<b>Return</b> to add a new line"},
		{"windows", false, true, false, "<b>Shift + Enter</b> to add a new line"}, // not in ``` code
		{"windows", false, false, true, "<b>Shift + Enter</b> to add a new line"}, // the pref is off
	}
	for _, c := range cases {
		if got := hintSource(c.goos, c.newlinePref, c.preNL, c.inPre); got != c.want {
			t.Errorf("hintSource(%s, newline %v, pre %v/%v) = %q, want %q", c.goos, c.newlinePref, c.preNL, c.inPre, got, c.want)
		}
	}
}
