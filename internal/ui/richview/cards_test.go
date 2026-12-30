package richview

import (
	"image"
	"image/color"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/richtext"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

func TestCardBlocks(t *testing.T) {
	t.Run("CallCardEdges", testCallCardEdges)
	t.Run("CallFacepileOverflow", testCallFacepileOverflow)
	t.Run("CallFaceLoadError", testCallFaceLoadError)
	t.Run("CallIconGlyph", testCallIconGlyph)
	t.Run("CallCardLayout", testCallCardLayout)
	t.Run("CardLayout", testCardLayout)
	t.Run("CardActionSlots", testCardActionSlots)
	t.Run("CardIconBox", testCardIconBox)
	t.Run("CardLabelLines", testCardLabelLines)
	t.Run("AlertWidth", testAlertWidth)
	t.Run("BoxedBlocksLayout", testBoxedBlocksLayout)
	t.Run("RichHeaderDividerLayout", testRichHeaderDividerLayout)
	t.Run("ContainerLayout", testContainerLayout)
	t.Run("KitCardTokens", testKitCardTokens)
}

// setDefaultAvatar sets DefaultAvatar until the returned func runs (red
// branches stub it: a no-op).
func setDefaultAvatar(u string) func() {
	old := DefaultAvatar
	DefaultAvatar = u
	return func() { DefaultAvatar = old }
}

// testCallCardEdges: an external participant without an avatar_url shows
// Slack's ava_0002 (Facepile's renderExternalAvatarFallback, 3px
// corners); a missed DM call with a join_url and its facepile hidden has
// no footer band (renderCallFooter returns null), so the card closes
// under its header.
func testCallCardEdges(t *testing.T) {
	defer setDefaultAvatar("local://ava_0002")()
	st := newTestStyle()
	start := strconv.FormatInt(time.Now().Unix()-600, 10)
	d := kitDoc(t, `[{"type":"call","call_id":"R1","call":{"v1":{"id":"R1","name":"Design review","date_start":`+start+`,
		"join_url":"https://call.test/j","active_participants":[{"slack_id":"U1"},{"external_id":"g1","display_name":"Guest"}],"all_participants":[]}}}]`)
	v := layoutAt(st, d, Options{}, 800)
	if ims := imgsWithURL(&v.d, "local://ava_0002"); len(ims) != 1 || ims[0].r.Dx() != 36 || ims[0].radii[0] != 3 {
		t.Errorf("guest face %+v, want ava_0002 at 36px with 3px corners", ims)
	}
	// the viewer (U0) missed U9's DM call
	d = kitDoc(t, `[{"type":"call","call_id":"R2","call":{"v1":{"id":"R2","is_dm_call":true,"channels":["D1"],"created_by":"U9","was_missed":true,
		"date_start":1700000000,"date_end":1700000060,"join_url":"https://call.test/j2","all_participants":[{"slack_id":"U9"}]}}}]`)
	v = layoutAt(st, d, Options{}, 800)
	p := st.Palette
	body := Over(rgba(p.Text.R, p.Text.G, p.Text.B, 0.04), p.Panel)
	for _, b := range v.d.boxes {
		if b.kind == bFill && b.fill == body {
			t.Errorf("a footer band %v on a missed DM call with its facepile hidden", b.r)
		}
	}
	if !hasFrag(&v.d, "missed") {
		t.Errorf("no status: %q", fragStrings(&v.d))
	}
}

// testCallFacepileOverflow: seven people in a call show five faces, the
// fifth under "+2" (Facepile: maxNumFaces 5, the rest counted on the
// last face): the overlay's dark box sits under its text
// (.c-avatar__additional_overlay), on the face.
func testCallFacepileOverflow(t *testing.T) {
	st := newTestStyle()
	start := strconv.FormatInt(time.Now().Unix()-600, 10)
	ps := ""
	for i := 1; i <= 7; i++ {
		if i > 1 {
			ps += ","
		}
		ps += `{"external_id":"g` + strconv.Itoa(i) + `","display_name":"Guest","avatar_url":"https://call.test/g` + strconv.Itoa(i) + `.png"}`
	}
	d := kitDoc(t, `[{"type":"call","call_id":"R1","call":{"v1":{"id":"R1","name":"All hands","date_start":`+start+`,
		"join_url":"https://call.test/j","active_participants":[`+ps+`],"all_participants":[]}}}]`)
	v := layoutAt(st, d, Options{}, 800)
	var faces []imgPrim
	for _, im := range v.d.imgs {
		if strings.HasPrefix(im.url, "https://call.test/g") {
			faces = append(faces, im)
		}
	}
	if len(faces) != 5 {
		t.Fatalf("%d faces, want 5", len(faces))
	}
	fifth := faces[4].r
	more := findFrag(t, &v.d, "+2")
	if int(more.x) < fifth.Min.X || int(more.x+more.w) > fifth.Max.X || more.top < fifth.Min.Y || more.bot > fifth.Max.Y {
		t.Errorf("+2 at (%.0f, %d)-(%.0f, %d), want inside the fifth face %v", more.x, more.top, more.x+more.w, more.bot, fifth)
	}
	var overlay *box
	for i := range v.d.boxes {
		if b := &v.d.boxes[i]; b.r == fifth && b.kind == bFill && b.fill == rgba(0, 0, 0, 0.5) {
			overlay = b
		}
	}
	if overlay == nil || overlay.layer != 2 {
		t.Errorf("overlay %+v, want the 50%% black box on layer 2 (over the face, under the +2)", overlay)
	}
}

// failImages fails every URL in bad and has every other one ready,
// recording what was asked for.
type failImages struct {
	bad  map[string]bool
	asks map[string]int
}

func (f *failImages) Get(url string, _ int) (paint.ImageOp, bool) {
	f.asks[url]++
	if f.bad[url] {
		return paint.ImageOp{}, false
	}
	return paint.NewImageOp(image.NewRGBA(image.Rect(0, 0, 4, 4))), true
}

func (f *failImages) Failed(url string, _ int) bool { return f.bad[url] }

// testCallFaceLoadError: an external participant whose avatar_url fails
// to load shows ava_0002 instead: Facepile's renderExternalAvatar is an Img
// whose renderError is renderExternalAvatarFallback (ConnectedBaseAvatar
// with no member), so the face doesn't wait on its broken image.
func testCallFaceLoadError(t *testing.T) {
	defer setDefaultAvatar("local://ava_0002")()
	st := newTestStyle()
	imgs := &failImages{bad: map[string]bool{"https://call.test/broken.png": true}, asks: map[string]int{}}
	st.Images = imgs
	start := strconv.FormatInt(time.Now().Unix()-600, 10)
	d := kitDoc(t, `[{"type":"call","call_id":"R3","call":{"v1":{"id":"R3","name":"Sync","date_start":`+start+`,
		"join_url":"https://call.test/j","active_participants":[{"external_id":"g1","display_name":"Guest","avatar_url":"https://call.test/broken.png"}],
		"all_participants":[]}}}]`)
	v := New(d, Options{})
	var ops op.Ops
	v.Layout(testGtx(&ops, 800), st, &recHandler{})
	ims := imgsWithURL(&v.d, "https://call.test/broken.png")
	if len(ims) != 1 || imgOnFail(ims[0]) != "local://ava_0002" {
		t.Fatalf("guest face %+v, want its avatar_url with ava_0002 for a load error", ims)
	}
	if imgs.asks["local://ava_0002"] == 0 {
		t.Errorf("the failed avatar didn't draw ava_0002 (asked %v)", imgs.asks)
	}
	for _, p := range v.pending {
		if p >= 0 && v.d.imgs[p].url == "https://call.test/broken.png" {
			t.Error("the face whose avatar failed is still waiting, with ava_0002 ready")
		}
	}
}

// testCallIconGlyph: a call card without an app icon draws renderCallIcon's
// glyph in its blue (or, ended, grey) square: the declined DM call's
// call-declined, from the icon font.
func testCallIconGlyph(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"call","call_id":"R4","call":{"v1":{"id":"R4","is_dm_call":true,"was_rejected":true,"channels":["D1"],"created_by":"U9",
		"date_start":1700000000,"date_end":1700000060,"all_participants":[{"slack_id":"U9"}]}}}]`)
	v := layoutAt(st, d, Options{}, 800)
	if ims := imgsWithURL(&v.d, iconURL+"call-declined-font"); len(ims) != 1 || ims[0].r.Dx() != 20 {
		t.Errorf("declined DM call icon %+v, want the 20px call-declined glyph", ims)
	}
	if ims := imgsWithURL(&v.d, iconURL+"phone"); len(ims) != 0 {
		t.Errorf("the declined DM call drew the phone glyph %+v", ims)
	}
}

// testCallCardLayout: a call block lays out as Slack's PlatformCallSubtype
// (boot-shared 9CtN, client-boot-styles .p-call_subtype*): "Call" and
// its toggle, then 4px down the card (≤440 wide, 1px border, 8px
// corners): the 16px-padded header with the 36px app icon and the title
// 12px right of it, the "Meeting ID" body, the footer with the 36px
// faces and the primary Join button (min-width 80) at its right edge.
// Join opens the call's join_url; the toggle hides the card.
func testCallCardLayout(t *testing.T) {
	st := newTestStyle()
	start := strconv.FormatInt(time.Now().Unix()-600, 10)
	d := kitDoc(t, `[{"type":"call","call_id":"R1","call":{"v1":{"id":"R1","name":"Standup","app_id":"A1",
		"app_icon_urls":{"image_72":"https://call.test/72.png"},"date_start":`+start+`,"display_id":"123-456",
		"join_url":"https://call.test/j","active_participants":[{"slack_id":"U1"},{"slack_id":"U2"}],"all_participants":[]}}}]`)
	v := layoutAt(st, d, Options{}, 800)
	lbl := findFrag(t, &v.d, "Call")
	var card *box
	for i := range v.d.boxes {
		b := &v.d.boxes[i]
		if b.kind == bBorder && b.radius == 8 && b.r.Dx() == 440 && b.fill == st.Palette.Panel {
			card = b
			break
		}
	}
	if card == nil {
		t.Fatalf("no 440px call card; boxes %+v", v.d.boxes)
	}
	if card.r.Min.Y != lbl.bot+4 || card.r.Min.X != 0 {
		t.Errorf("card at %v, want 4px under the Call line (bottom %d) at x 0", card.r.Min, lbl.bot)
	}
	icons := imgsWithURL(&v.d, "https://call.test/72.png")
	if len(icons) != 1 {
		t.Fatalf("app icons %d", len(icons))
	}
	ic := icons[0].r
	if want := image.Rect(17, card.r.Min.Y+17, 17+36, card.r.Min.Y+17+36); ic != want {
		t.Errorf("icon %v, want %v (1px border + 16px padding, 36px)", ic, want)
	}
	title := findFrag(t, &v.d, "Standup")
	if int(title.x) != ic.Max.X+12 || title.top != ic.Min.Y {
		t.Errorf("title at (%.0f, %d), want (%d, %d)", title.x, title.top, ic.Max.X+12, ic.Min.Y)
	}
	for _, w := range []string{"Started", "Meeting", "ID:", "Join"} {
		if !hasFrag(&v.d, w) {
			t.Errorf("no %q in the card; have %q", w, fragStrings(&v.d))
		}
	}
	join := findFrag(t, &v.d, "Join")
	var btn *box
	for i := range v.d.boxes {
		b := &v.d.boxes[i]
		if b.kind == bFill && b.fill == st.Palette.Primary && b.r.Dy() == 36 {
			btn = b
		}
	}
	if btn == nil {
		t.Fatal("no 36px primary Join button")
	}
	if btn.r.Max.X != card.r.Max.X-17 || btn.r.Dx() < 80 || join.x < float32(btn.r.Min.X) || join.x+join.w > float32(btn.r.Max.X) {
		t.Errorf("Join button %v (label at %.0f+%.0f), want ≥80 wide, 16px inside the card's right edge %d", btn.r, join.x, join.w, card.r.Max.X)
	}
	faces := 0
	for _, b := range boxesOf(&v.d, bFill) {
		if b.r.Dx() == 36 && b.r.Dy() == 36 && b.fill == st.Palette.Placeholder {
			faces++
		}
	}
	if faces != 2 {
		t.Errorf("facepile faces %d, want 2", faces)
	}
	// Join opens the join URL
	h := &recHandler{}
	tj := int16(-1)
	for i, tg := range v.d.targets {
		if tg.kind == tCard && tg.url == "https://call.test/j" {
			tj = int16(i)
		}
	}
	if tj < 0 {
		t.Fatal("no Join target")
	}
	v.activate(tj, btn.r.Min, h)
	if len(h.urls) != 1 || h.urls[0] != "https://call.test/j" {
		t.Errorf("Join opened %q", h.urls)
	}
	// the toggle hides the card
	tc := int16(-1)
	for i, tg := range v.d.targets {
		if tg.kind == tCollapse {
			tc = int16(i)
		}
	}
	if tc < 0 {
		t.Fatal("no Call toggle")
	}
	v.activate(tc, image.Point{}, h)
	v.relayout(st, 800, 1, 1)
	if hasFrag(&v.d, "Standup") || !hasFrag(&v.d, "Call") {
		t.Errorf("collapsed call still draws its card: %q", fragStrings(&v.d))
	}
}

// testCardLayout: a card lays out as Slack's Card (7Xkb on aJif,
// client-boot-styles .card*): 8px down, at most 340px wide (at least 180),
// the 1px otl-ter border with radius 12; 12px padding, 12px between the
// parts: the hero image at the content's width and 4:3 with radius 4,
// the header with the 36px icon and the title 12px right of it, the
// actions at the bottom against the right edge.
func testCardLayout(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"card","block_id":"c1","hero_image":{"type":"image","image_url":"https://img.test/h.png","alt_text":"h"},
		"icon":{"type":"image","image_url":"https://img.test/i.png","alt_text":"i"},"title":{"type":"plain_text","text":"Alpha"},
		"body":{"type":"mrkdwn","text":"Bravo"},
		"actions":[{"type":"button","action_id":"a","text":{"type":"plain_text","text":"Charlie"}}]}]`)
	v := layoutAt(st, d, Options{}, 800)
	var frame *box
	for i := range v.d.boxes {
		if b := &v.d.boxes[i]; b.kind == bBorder && b.radius == 12 {
			frame = b
			break
		}
	}
	if frame == nil || frame.r.Min != image.Pt(0, 8) || frame.r.Dx() != 340 {
		t.Fatalf("card frame %+v, want 340 wide at (0, 8)", frame)
	}
	heroes, icons := imgsWithURL(&v.d, "https://img.test/h.png"), imgsWithURL(&v.d, "https://img.test/i.png")
	if len(heroes) != 1 || len(icons) != 1 {
		t.Fatalf("%d hero images, %d icons", len(heroes), len(icons))
	}
	hero, ic := heroes[0].r, icons[0].r
	inner := 340 - 2*13
	if want := image.Rect(13, 8+13, 13+inner, 8+13+int(float32(inner)/1.33333+0.5)); hero != want || heroes[0].radii[0] != 4 {
		t.Errorf("hero %v (radius %d), want %v with radius 4", hero, heroes[0].radii[0], want)
	}
	if ic.Min != image.Pt(13, hero.Max.Y+12) || ic.Dx() != 36 || !icons[0].fit {
		t.Errorf("icon %v (fit %v), want 36px contained at (13, %d)", ic, icons[0].fit, hero.Max.Y+12)
	}
	if a := findFrag(t, &v.d, "Alpha"); int(a.x) != ic.Max.X+12 {
		t.Errorf("title at x %.0f, want %d", a.x, ic.Max.X+12)
	}
	b := findFrag(t, &v.d, "Bravo")
	if b.top != ic.Max.Y+12 || int(b.x) != 13 {
		t.Errorf("body at (%.0f, %d), want (13, %d)", b.x, b.top, ic.Max.Y+12)
	}
	c := findFrag(t, &v.d, "Charlie")
	var btn *box
	for i := range v.d.boxes {
		if bx := &v.d.boxes[i]; bx.r.Min.Y > b.bot && bx.r.Max.X <= 340 && bx.r.Min.X <= int(c.x) && bx.r.Max.X >= int(c.x+c.w) && bx.r.Dy() >= 28 {
			btn = bx
		}
	}
	if btn == nil || btn.r.Max.X != 340-13 || btn.r.Min.Y != b.bot+12 {
		t.Errorf("button %+v, want its right edge at %d, 12px under the body (%d)", btn, 340-13, b.bot+12)
	}
	if frame.r.Max.Y != btn.r.Max.Y+13 {
		t.Errorf("card bottom %d, want the button's %d + 12 + 1", frame.r.Max.Y, btn.r.Max.Y)
	}
	// a narrow column: the card keeps its 180px minimum
	v = layoutAt(st, d, Options{}, 150)
	for i := range v.d.boxes {
		if b := &v.d.boxes[i]; b.kind == bBorder && b.radius == 12 {
			if b.r.Dx() != 180 {
				t.Errorf("narrow card %v, want 180 wide", b.r)
			}
			break
		}
	}
}

// fixedElements is an Elements host whose button runs are 60×36 per
// button, 8px apart, and draw nothing.
type fixedElements struct{}

func (fixedElements) ElementsSize(bs []rt.Button, maxW int, _ bool, _ unit.Metric) (image.Point, bool) {
	return image.Pt(min(60*len(bs)+8*(len(bs)-1), maxW), 36), false
}

func (fixedElements) LayoutElements(gtx layout.Context, _ []rt.Button, _ bool) layout.Dimensions {
	return layout.Dimensions{Size: gtx.Constraints.Max}
}

func (fixedElements) ElementsVersion() uint32 { return 0 }

// testCardActionSlots: in a message a card's buttons are the Elements
// host's (they always have an action_id), placed as Card's
// .actionsContainer places them: three or more put the danger ones in
// .actionsLeft at the content's left edge (partitionActions, fWi9), the
// rest in .actionsRight against its right edge, primary last; one row,
// 12px under the body.
func testCardActionSlots(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"card","block_id":"c1","title":{"type":"plain_text","text":"Alpha"},"body":{"type":"mrkdwn","text":"Bravo"},
		"actions":[{"type":"button","action_id":"no","text":{"type":"plain_text","text":"Decline"},"style":"danger"},
		{"type":"button","action_id":"yes","text":{"type":"plain_text","text":"Accept"},"style":"primary"},
		{"type":"button","action_id":"maybe","text":{"type":"plain_text","text":"Maybe"}}]}]`)
	v := layoutAt(st, d, Options{Elements: fixedElements{}}, 800)
	b := findFrag(t, &v.d, "Bravo")
	if len(v.d.slots) != 2 {
		t.Fatalf("%d slots, want the left group and the right one: %+v", len(v.d.slots), v.d.slots)
	}
	var left, right slot
	for _, s := range v.d.slots {
		if s.bs[0].ActionID == "no" {
			left = s
		} else {
			right = s
		}
	}
	ids := func(bs []rt.Button) (out []string) {
		for _, bt := range bs {
			out = append(out, bt.ActionID)
		}
		return
	}
	if got := ids(left.bs); len(got) != 1 || got[0] != "no" {
		t.Errorf("left group %q, want [no]", got)
	}
	if got := ids(right.bs); len(got) != 2 || got[0] != "maybe" || got[1] != "yes" {
		t.Errorf("right group %q, want [maybe yes] (primary last)", got)
	}
	if left.r != image.Rect(13, b.bot+12, 13+60, b.bot+12+36) {
		t.Errorf("left group at %v, want 60×36 at (13, %d)", left.r, b.bot+12)
	}
	if right.r != image.Rect(340-13-128, b.bot+12, 340-13, b.bot+12+36) {
		t.Errorf("right group at %v, want 128×36 ending at x %d, y %d", right.r, 340-13, b.bot+12)
	}
}

// testCardIconBox: a card's icon image sits in Card's .iconImageContainer:
// a 36px ThumbnailContainer with the surface.secondary background, radius
// 8, and the image is object-fit contain at max-width/max-height 100%, so
// a small icon keeps its natural size (CSS px), centred, instead of
// growing to 36px.
func testCardIconBox(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"card","block_id":"c1","icon":{"type":"image","image_url":"https://img.test/i.png","alt_text":"i"},
		"title":{"type":"plain_text","text":"Alpha"}}]`)
	v := layoutAt(st, d, Options{}, 800)
	icons := imgsWithURL(&v.d, "https://img.test/i.png")
	if len(icons) != 1 || !icons[0].fit || !imgBare(icons[0]) || imgNoUp(icons[0]) != 1 {
		t.Fatalf("icon %+v, want one contained image that never grows (noUp 1 at scale 1), nothing under it", icons)
	}
	ir := icons[0].r
	found := false
	for _, b := range v.d.boxes {
		if b.kind == bFill && b.r == ir && b.radius == 8 && b.fill == (&lay{st: st}).tok("surf-sec") {
			found = true
		}
	}
	if !found {
		t.Errorf("no surface.secondary box (radius 8) at the icon's %v", ir)
	}
	for _, c := range []struct {
		r     image.Rectangle
		sz    image.Point
		f     float32
		want  image.Rectangle
		small bool
	}{
		{image.Rect(0, 0, 36, 36), image.Pt(16, 16), 1, image.Rect(10, 10, 26, 26), true},
		{image.Rect(0, 0, 72, 72), image.Pt(16, 16), 2, image.Rect(20, 20, 52, 52), true}, // 16 CSS px at 2x
		{image.Rect(0, 0, 36, 36), image.Pt(64, 16), 1, image.Rect(0, 0, 36, 36), false},  // wider than the box: contained
		{image.Rect(0, 0, 36, 36), image.Pt(36, 36), 1, image.Rect(0, 0, 36, 36), false},
	} {
		if got, small := noUpRectOf(c.r, c.sz, c.f); got != c.want || small != c.small {
			t.Errorf("noUpRect(%v, %v, %v) = %v %v, want %v %v", c.r, c.sz, c.f, got, small, c.want, c.small)
		}
	}
}

// testCardLabelLines: a card's title and subtitle are StackedLabels in
// Panda's text styles, body 15px/1.5 (a 22.5px line) and caption
// 13px/1.25 (16.25px).
func testCardLabelLines(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[{"type":"card","block_id":"c1","title":{"type":"plain_text","text":"Alpha"},"subtitle":{"type":"plain_text","text":"Bravo"}}]`)
	v := layoutAt(st, d, Options{}, 800)
	a, b := findFrag(t, &v.d, "Alpha"), findFrag(t, &v.d, "Bravo")
	if a.bot-a.top != 23 || b.bot-b.top != 16 || b.top != a.bot {
		t.Errorf("title line %d-%d, subtitle %d-%d; want 23px and 16px lines, one under the other", a.top, a.bot, b.top, b.bot)
	}
}

// Synthetic fixtures only.

// ccHandler records contact card actions.
type ccHandler struct {
	recHandler
	acts []string
}

func (h *ccHandler) ContactCardAction(act string, c *rt.ContactCard, _ image.Rectangle, _ bool) {
	h.acts = append(h.acts, act+":"+c.UserID)
}

func contactDoc(c rt.ContactCard) rt.Doc {
	return doc(rt.Block{Kind: rt.ContactCardBlock, Kit: true, Contact: &c})
}

var robinCard = rt.ContactCard{UserID: "U1", CardID: "CC1", Member: rt.ContactMember{Name: "Robin", Avatar: "https://img.test/robin.png",
	Team: "Fake Club", CanInteract: true, CanShare: true}}

// SimpleContactCard in its pillow: 328px at most, the 36px avatar 12px in
// with 8px corners, the name 16px bold, the team under it; the actions'
// group at top 12px, right 12px.
func TestContactCardLayout(t *testing.T) {
	v := layoutAt(newTestStyle(), contactDoc(robinCard), Options{}, 600)
	cs := v.ContactCardRects()
	if len(cs) != 1 {
		t.Fatalf("%d contact card bars", len(cs))
	}
	if r := cs[0].R; r.Dx() != 328 || r.Dy() != 36+2*12+2 {
		t.Errorf("card %v, want 328×%d", r, 36+2*12+2)
	}
	var avatar *imgPrim
	for i := range v.d.imgs {
		if v.d.imgs[i].url == robinCard.Member.Avatar {
			avatar = &v.d.imgs[i]
		}
	}
	if avatar == nil || avatar.r != image.Rect(12, 12, 48, 48) || avatar.radii != [4]int{8, 8, 8, 8} {
		t.Errorf("avatar %+v, want 36px at 12,12 with 8px corners", avatar)
	}
	name := findFrag(t, &v.d, "Robin")
	if name.size != 16 || name.x != 60 {
		t.Errorf("name at x %v, %vpx; want 60, 16px", name.x, name.size)
	}
	team := findFrag(t, &v.d, "Fake")
	if team.top <= name.top || team.x != 60 {
		t.Errorf("team at %v,%d under the name at %d", team.x, team.top, name.top)
	}
	var acts []string
	for a, r := range cs[0].Actions {
		acts = append(acts, a)
		if r.Dx() != 32 || r.Min.Y != 12+4 {
			t.Errorf("%s button %v, want 32px at top 16 (12 in, the group's 4px padding)", a, r)
		}
	}
	sort.Strings(acts)
	if strings.Join(acts, " ") != "message share_contact" {
		t.Errorf("actions %q", acts)
	}
	// a team the client hasn't loaded: the bar, no name
	c := robinCard
	c.Member.Team, c.Member.TeamUnknown = "", true
	v = layoutAt(newTestStyle(), contactDoc(c), Options{}, 600)
	for _, f := range textFrags(&v.d) {
		if f.sh.str == "Fake" {
			t.Errorf("unknown team drew its name")
		}
	}
	bar := false
	for _, b := range v.d.boxes {
		if b.kind == bFill && b.r.Min.X == 60 && b.r.Dy() == 13 {
			bar = true
		}
	}
	if !bar {
		t.Errorf("no loading bar for the unknown team")
	}
	// no card id: no actions
	c = robinCard
	c.CardID = ""
	if v := layoutAt(newTestStyle(), contactDoc(c), Options{}, 600); len(v.ContactCardRects()) != 0 {
		t.Errorf("a card without its id has actions")
	}
}

// A click on the card opens the member's profile when the viewer can
// interact with them (a stranger's card takes none); the actions reach
// the handler.
func TestContactCardClicks(t *testing.T) {
	h := &ccHandler{}
	hs := newHarness(contactDoc(robinCard), h)
	hs.w = 600
	hs.frame()
	name := findFrag(t, &hs.v.d, "Robin")
	hs.clickRect(fragRect(name), 0)
	if len(h.users) != 1 || h.users[0] != "U1" {
		t.Errorf("card click: OpenUser %q", h.users)
	}
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: center(name)})
	cs := hs.v.ContactCardRects()
	if len(cs) != 1 {
		t.Fatalf("%d bars", len(cs))
	}
	hs.clickRect(cs[0].Actions["share_contact"], time.Second)
	if len(h.acts) != 1 || h.acts[0] != "share_contact:U1" {
		t.Errorf("actions %q", h.acts)
	}
	// a stranger's card: no profile on click
	s := robinCard
	s.Member.CanInteract = false
	h = &ccHandler{}
	hs = newHarness(contactDoc(s), h)
	hs.w = 600
	hs.frame()
	hs.clickRect(fragRect(findFrag(t, &hs.v.d, "Robin")), 0)
	if len(h.users) != 0 {
		t.Errorf("a stranger's card opened %q", h.users)
	}
}

// testAlertWidth: a message's alert is its block wrapper's flex item
// (.p-block_kit_renderer__block_wrapper{display:flex}; .c-alert sets no
// width), so its box shrinks to the text (1px border, 16px padding, the
// 20px icon and 12px, the text, 16px, 1px) and wraps only at the column.
// A callout's child (renderBlocks: no wrapper) fills the callout.
func testAlertWidth(t *testing.T) {
	st := newTestStyle()
	long := strings.Repeat("word ", 60)
	d := kitDoc(t, `[
		{"type":"alert","text":{"type":"plain_text","text":"Alfa"},"level":"info"},
		{"type":"alert","text":{"type":"plain_text","text":"`+long+`Bravo"},"level":"warning"},
		{"type":"callout","child_blocks":[{"type":"alert","text":{"type":"plain_text","text":"Charlie"},"level":"error"}]}
	]`)
	v := layoutAt(st, d, Options{}, 800)
	var alerts []box
	var callout *box
	for i := range v.d.boxes {
		switch b := &v.d.boxes[i]; {
		case b.radius == 8 && b.kind == bFill:
			alerts = append(alerts, *b)
		case b.radius == 12 && b.kind == bBorder:
			callout = b
		}
	}
	if len(alerts) != 3 || callout == nil {
		t.Fatalf("%d alert boxes and callout %v, want 3 and one", len(alerts), callout)
	}
	alfa := findFrag(t, &v.d, "Alfa")
	if want := int(alfa.x+alfa.w+0.999) + 16 + 1; alerts[0].r.Min.X != 0 || alerts[0].r.Max.X != want {
		t.Errorf("short alert %v, want 0 to %d (its text and padding)", alerts[0].r, want)
	}
	if alerts[1].r.Dx() != 800 {
		t.Errorf("long alert %v, want the column's 800px", alerts[1].r)
	}
	if want := callout.r.Inset(1 + 12); alerts[2].r.Min.X != want.Min.X || alerts[2].r.Max.X != want.Max.X {
		t.Errorf("callout's alert %v, want the callout's inner %d to %d", alerts[2].r, want.Min.X, want.Max.X)
	}
}

// testBoxedBlocksLayout: alert, callout and loading blocks lay out as
// Slack's client-boot-styles draw them (kitcards.go): the alert's 8px
// block margin (kept on the first block), its box with 12/16 padding,
// the 20px level icon 1px down and the text 12px right of it; the
// callout's 12px-radius bordered box 12px around its children, whose
// margins collapse; the loading block's 52px spinner, centred.
func testBoxedBlocksLayout(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[
		{"type":"alert","text":{"type":"plain_text","text":"Alfa"},"level":"info"},
		{"type":"callout","background_color":"blue","child_blocks":[
			{"type":"section","text":{"type":"mrkdwn","text":"Bravo"}},
			{"type":"section","text":{"type":"mrkdwn","text":"Charlie"}}]},
		{"type":"loading"}
	]`)
	v := layoutAt(st, d, Options{}, 800)
	// the alert: its 8px margin first, then the 1px border and 12px padding
	alfa := findFrag(t, &v.d, "Alfa")
	icons := imgsWithURL(&v.d, iconURL+"info")
	if len(icons) != 1 {
		t.Fatalf("info icons %d", len(icons))
	}
	ic := icons[0].r
	if want := image.Rect(17, 8+1+12+1, 17+20, 8+1+12+1+20); ic != want {
		t.Errorf("alert icon %v, want %v", ic, want)
	}
	if int(alfa.x) != ic.Max.X+12 || alfa.top != 8+1+12 {
		t.Errorf("alert text at (%.0f, %d), want (%d, %d)", alfa.x, alfa.top, ic.Max.X+12, 8+1+12)
	}
	var alertBox, calloutBox *box
	for i := range v.d.boxes {
		b := &v.d.boxes[i]
		switch {
		case b.radius == 8 && b.r.Min.Y == 8:
			alertBox = b
		case b.radius == 12 && b.kind == bBorder:
			calloutBox = b
		}
	}
	if alertBox == nil || alertBox.r.Dy() != 1+12+22+12+1 {
		t.Fatalf("alert box %+v, want one at y 8, 48 tall", alertBox)
	}
	if calloutBox == nil {
		t.Fatal("no callout box")
	}
	// the alert's 8px bottom margin, then the callout (no margin of its own)
	if want := alertBox.r.Max.Y + 8; calloutBox.r.Min.Y != want {
		t.Errorf("callout top %d, want %d", calloutBox.r.Min.Y, want)
	}
	bravo, charlie := findFrag(t, &v.d, "Bravo"), findFrag(t, &v.d, "Charlie")
	// 1px border + 12px padding + the first section's own 8px top margin
	if want := calloutBox.r.Min.Y + 1 + 12 + 8; bravo.top != want || int(bravo.x) != 13 {
		t.Errorf("first child at (%.0f, %d), want (13, %d)", bravo.x, bravo.top, want)
	}
	// collapsed margins: max(4, 8) between the two sections
	if want := bravo.bot + 8; charlie.top != want {
		t.Errorf("second child top %d, want %d (margins collapse)", charlie.top, want)
	}
	if want := charlie.bot + 4 + 12 + 1; calloutBox.r.Max.Y != want {
		t.Errorf("callout bottom %d, want %d", calloutBox.r.Max.Y, want)
	}
	// the loading block's spinner: 52px, centred (margin: 0 auto), its
	// ring filling the box (noMargin)
	if len(v.d.spinners) != 1 || v.d.spinners[0].r != image.Rect(374, calloutBox.r.Max.Y, 426, calloutBox.r.Max.Y+52) ||
		!spinFills(v.d.spinners[0]) {
		t.Errorf("loading spinner %+v, want 52px at (374, %d) with its ring filling it", v.d.spinners, calloutBox.r.Max.Y)
	}
}

// testRichHeaderDividerLayout: rich_text_header and rich_text_divider
// lay out as client-boot-styles draw them: .p-rich_text_header margin
// 1em 0 4px (none above the rich_text block's first child), level_1
// 18px/24, level_2 15px/22; .p-rich_text_divider a 1px rule with 8px
// margins; siblings' margins collapse.
func testRichHeaderDividerLayout(t *testing.T) {
	st := newTestStyle()
	sec := func(s string) string {
		return `{"type":"rich_text_section","elements":[{"type":"text","text":"` + s + `"}]}`
	}
	d := kitDoc(t, `[{"type":"rich_text","elements":[
		{"type":"rich_text_header","level":1,"elements":[{"type":"text","text":"Alpha"}]},`+sec("Bravo")+`,
		{"type":"rich_text_divider"},`+sec("Charlie")+`,
		{"type":"rich_text_header","level":2,"elements":[{"type":"text","text":"Delta"}]},`+sec("Echo")+`]}]`)
	v := layoutAt(st, d, Options{}, 600)
	a, b, c := findFrag(t, &v.d, "Alpha"), findFrag(t, &v.d, "Bravo"), findFrag(t, &v.d, "Charlie")
	dl, e := findFrag(t, &v.d, "Delta"), findFrag(t, &v.d, "Echo")
	if a.top != 0 || a.bot != 24 || a.size != 18 {
		t.Errorf("level 1 header line %d–%d at %dpx, want 0–24 at 18px", a.top, a.bot, a.size)
	}
	if want := a.bot + 4; b.top != want {
		t.Errorf("text after the header at %d, want %d", b.top, want)
	}
	var rule *box
	for _, bx := range boxesOf(&v.d, bFill) {
		if bx.r.Dy() == 1 && bx.fill == st.Palette.Divider {
			rule = &bx
		}
	}
	if rule == nil || rule.r.Min.Y != b.bot+8 || rule.r.Dx() != 600 {
		t.Fatalf("divider %+v, want a 600px rule at %d", rule, b.bot+8)
	}
	if want := rule.r.Max.Y + 8; c.top != want {
		t.Errorf("text after the divider at %d, want %d", c.top, want)
	}
	if want := c.bot + 15; dl.top != want || dl.size != 15 {
		t.Errorf("level 2 header at %d (%dpx), want %d at 15px", dl.top, dl.size, want)
	}
	if want := dl.bot + 4; e.top != want {
		t.Errorf("text after the second header at %d, want %d", e.top, want)
	}
}

// testContainerLayout: a container block lays out as Slack's
// ContainerBlock (yWQF, .containerBlock*): 16px down (kept on the first
// block), a 480px standard box with radius 12, the 12px-padded header
// with the 36px icon and the title 12px right of it, centred on the row;
// the bare children 12px in, the first without its top margin; a
// collapsible container's header hides and shows them.
func testContainerLayout(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[
		{"type":"container","title":{"type":"plain_text","text":"Alpha"},"subtitle":{"type":"plain_text","text":"Bravo"},
		 "icon":{"type":"image","image_url":"https://img.test/c.png","alt_text":"c"},
		 "child_blocks":[{"type":"section","text":{"type":"mrkdwn","text":"Charlie"}}]},
		{"type":"container","title":{"type":"plain_text","text":"Delta"},"is_collapsible":true,"width":"narrow",
		 "child_blocks":[{"type":"section","text":{"type":"mrkdwn","text":"Echo"}}]}
	]`)
	v := layoutAt(st, d, Options{}, 800)
	var boxes []box
	for _, b := range v.d.boxes {
		if b.kind == bBorder && b.radius == 12 {
			boxes = append(boxes, b)
		}
	}
	if len(boxes) != 2 {
		t.Fatalf("container boxes %d, want 2", len(boxes))
	}
	c1, c2 := boxes[0], boxes[1]
	if c1.r.Min != image.Pt(0, 16) || c1.r.Dx() != 480 || c2.r.Dx() != 320 {
		t.Errorf("containers %v and %v, want 480 wide at (0, 16) and 320 wide", c1.r, c2.r)
	}
	icons := imgsWithURL(&v.d, "https://img.test/c.png")
	if len(icons) != 1 {
		t.Fatalf("icons %d", len(icons))
	}
	ic := icons[0].r
	// title 23 + subtitle 16 = 39 > 36: the icon is centred on the 39px row
	if want := image.Rect(13, 16+13+1, 13+36, 16+13+1+36); ic != want {
		t.Errorf("icon %v, want %v", ic, want)
	}
	a, b, c := findFrag(t, &v.d, "Alpha"), findFrag(t, &v.d, "Bravo"), findFrag(t, &v.d, "Charlie")
	if int(a.x) != ic.Max.X+12 || a.top != 16+13 || b.top != a.top+23 || b.size != 13 {
		t.Errorf("title at (%.0f, %d), subtitle top %d (%dpx); want (%d, %d), %d, 13px", a.x, a.top, b.top, b.size, ic.Max.X+12, 16+13, 16+13+23)
	}
	// the header ends 12px under the row; the first child has no top margin
	if want := 16 + 1 + 12 + 39 + 12; c.top != want || int(c.x) != 13 {
		t.Errorf("child at (%.0f, %d), want (13, %d)", c.x, c.top, want)
	}
	if want := c.bot + 4 + 12 + 1; c1.r.Max.Y != want {
		t.Errorf("container bottom %d, want %d (the section's 4px, 12px padding, border)", c1.r.Max.Y, want)
	}
	if !hasFrag(&v.d, "Echo") {
		t.Fatal("the collapsible container starts open")
	}
	tc := int16(-1)
	for i, tg := range v.d.targets {
		if tg.kind == tCollapse {
			tc = int16(i)
		}
	}
	if tc < 0 {
		t.Fatal("no header toggle")
	}
	h := &recHandler{}
	v.activate(tc, image.Point{}, h)
	v.relayout(st, 800, 1, 1)
	if hasFrag(&v.d, "Echo") || !hasFrag(&v.d, "Delta") {
		t.Errorf("collapsed container: %q", fragStrings(&v.d))
	}
}

// testKitCardTokens: the new cards' texts take Slack's tokens, light and
// dark (client-boot-styles):
//   - a container's title content-pry, its subtitle content-sec, its
//     collapse caret 1em (15px) at the header's right padding;
//   - an alert's text content-pry (.c-alert--boxed), its links inheriting
//     it, always underlined (.c-alert :any-link);
//   - a call card's title and status rgba(var(--sk_primary_foreground),1),
//     its Meeting ID rgba(var(--sk_foreground_max),.7) over the card body;
//   - a callout's border over its own fill (background-clip border-box).
func testKitCardTokens(t *testing.T) {
	start := strconv.FormatInt(time.Now().Unix()-600, 10)
	for _, dark := range []bool{false, true} {
		st := newTestStyle()
		if dark {
			st.SetPalette(DarkPalette())
		}
		p := st.Palette
		d := kitDoc(t, `[
			{"type":"container","title":{"type":"plain_text","text":"Alpha"},"subtitle":{"type":"plain_text","text":"Bravo"},"is_collapsible":true,
			 "child_blocks":[{"type":"section","text":{"type":"mrkdwn","text":"Charlie"}}]},
			{"type":"alert","level":"error","text":{"type":"mrkdwn","text":"Delta <https://x.test|Echo>"}},
			{"type":"call","call_id":"R1","call":{"v1":{"id":"R1","name":"Foxtrot","date_start":`+start+`,"display_id":"123-456",
			 "join_url":"https://call.test/j","active_participants":[{"slack_id":"U1"}],"all_participants":[]}}},
			{"type":"callout","background_color":"jade","child_blocks":[{"type":"section","text":{"type":"mrkdwn","text":"Golf"}}]}
		]`)
		v := layoutAt(st, d, Options{}, 800)
		vars := css.SlackVars(dark)
		tok := func(name string) color.NRGBA {
			s := vars["--dt_color-"+name]
			if strings.Count(s, ",") == 2 && !strings.Contains(s, "(") {
				s = "rgb(" + s + ")"
			}
			c, _ := css.ParseColor(s)
			return Over(c, p.Panel)
		}
		sk := func(name string, a float64) color.NRGBA {
			c, _ := css.ParseColor("rgb(" + vars["--"+name] + ")")
			c.A = uint8(float64(c.A)*a + 0.5)
			return c
		}
		body := Over(rgba(p.Text.R, p.Text.G, p.Text.B, 0.04), p.Panel)
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		for _, c := range []struct {
			word string
			want color.NRGBA
		}{
			{"Alpha", tok("content-pry")},
			{"Bravo", tok("content-sec")},
			{"Delta", tok("content-pry")},
			{"Echo", tok("content-pry")},
			{"Foxtrot", Over(sk("sk_primary_foreground", 1), p.Panel)},
			{"Meeting", Over(sk("sk_foreground_max", 0.7), body)},
		} {
			if f := findFrag(t, &v.d, c.word); f.col != c.want {
				t.Errorf("%s: %q drawn in %v, want %v", mode, c.word, f.col, c.want)
			}
		}
		if f := findFrag(t, &v.d, "Echo"); f.style&richtext.Underline == 0 {
			t.Errorf("%s: the alert's link isn't underlined", mode)
		}
		carets := imgsWithURL(&v.d, iconURL+"caret-down")
		var box0 *box
		for i := range v.d.boxes {
			if b := &v.d.boxes[i]; b.kind == bBorder && b.radius == 12 {
				box0 = b
				break
			}
		}
		if len(carets) != 1 || box0 == nil {
			t.Fatalf("%s: %d carets, container %v", mode, len(carets), box0)
		}
		if r := carets[0].r; r.Dx() != 15 || r.Max.X != box0.r.Max.X-1-12 {
			t.Errorf("%s: caret %v, want 15px ending at the header's padding (%d)", mode, r, box0.r.Max.X-13)
		}
		// the callout's translucent border lies over its own jade fill
		jade, otl := rgb(227, 255, 243), rgba(0x5e, 0x5d, 0x60, 0x21/255.0) // plt-jade-0, otl-ter
		if dark {
			jade, otl = rgb(5, 36, 27), rgba(0x79, 0x7c, 0x81, 0x80/255.0) // otl-sec
		}
		var callout *box
		for i := range v.d.boxes {
			if b := &v.d.boxes[i]; b.kind == bBorder && b.radius == 12 && b.fill == jade {
				callout = b
			}
		}
		if callout == nil || callout.stroke != Over(otl, jade) {
			t.Errorf("%s: callout %+v, want its border %v over the jade", mode, callout, Over(otl, jade))
		}
	}
}

// Synthetic fixtures only.

// spHandler records share_prompt sends.
type spHandler struct {
	recHandler
	sent []string
}

func (h *spHandler) SharePromptSend(p *rt.SharePrompt) { h.sent = append(h.sent, p.PromptID) }

func promptDoc(p rt.SharePrompt) rt.Doc {
	return doc(rt.Block{Kind: rt.SharePromptBlock, Kit: true, BlockID: "sp", Prompt: &p})
}

var pipelinePrompt = rt.SharePrompt{Label: "Weekly pipeline", Prompt: "Summarise this week's pipeline changes", PromptID: "P1",
	BotUserID: "UAF", AgentName: "Pipeline Agent", AgentAvatar: "https://img.test/a.png", Shown: true}

// hasWord reports whether a text frag of v reads s.
func hasWord(v *View, s string) bool {
	for _, f := range textFrags(&v.d) {
		if f.sh.str == s {
			return true
		}
	}
	return false
}

// SharePromptButton's card: 426px at most outside canvases (the view's
// width in one), the label over "Prompt" in the header, the prompt, and
// Send to {agentName} 12px under it inside the card. A prompt Slack
// wouldn't draw (Shown false) draws nothing and has no margins.
func TestSharePromptLayout(t *testing.T) {
	st := newTestStyle()
	v := layoutAt(st, promptDoc(pipelinePrompt), Options{}, 600)
	rs := v.SharePromptRects()
	if len(rs) != 1 {
		t.Fatalf("%d share prompts", len(rs))
	}
	r := rs[0]
	if r.Card.Dx() != 426 {
		t.Errorf("card %v: want 426 wide (.promptCardMaxWidth)", r.Card)
	}
	if !r.Send.In(r.Card) || r.Send.Dy() != 36 || r.Send.Min.X != r.Card.Min.X+12 || r.Card.Max.Y-r.Send.Max.Y != 12 {
		t.Errorf("Send %v in card %v: want a 36px button 12px in from the left and the bottom", r.Send, r.Card)
	}
	for _, w := range []string{"Weekly", "Prompt", "Summarise", "Send", "Pipeline", "Agent"} {
		if !hasWord(v, w) {
			t.Errorf("no %q", w)
		}
	}
	if v := layoutAt(st, promptDoc(pipelinePrompt), Options{Canvas: true}, 600); len(v.SharePromptRects()) != 1 || v.SharePromptRects()[0].Card.Dx() <= 426 {
		t.Errorf("in a canvas: card %v, want past 426 (no max-width there)", v.SharePromptRects())
	}
	hidden := pipelinePrompt
	hidden.Shown = false
	if v := layoutAt(st, promptDoc(hidden), Options{}, 600); len(v.SharePromptRects()) != 0 || v.d.size.Y != 0 {
		t.Errorf("not shown: %d cards, height %d; want nothing", len(v.SharePromptRects()), v.d.size.Y)
	}
	// with no prompt there's no preview: Send sits 12px under the header's
	// 12px padding and 40px tile, plus the body's 12px
	empty := pipelinePrompt
	empty.Prompt = ""
	v = layoutAt(st, promptDoc(empty), Options{}, 600)
	if rs := v.SharePromptRects(); len(rs) != 1 || rs[0].Send.Min.Y-rs[0].Card.Min.Y != 12+40+12+12 {
		t.Errorf("no prompt: %v, want Send 76px under the card's top", rs)
	}
}

// Send to {agentName} is the handler's SharePromptSend.
func TestSharePromptSend(t *testing.T) {
	h := &spHandler{}
	hs := newHarness(promptDoc(pipelinePrompt), h)
	hs.w = 600
	hs.frame()
	rs := hs.v.SharePromptRects()
	if len(rs) != 1 {
		t.Fatalf("%d share prompts", len(rs))
	}
	hs.clickRect(rs[0].Send, 0)
	if strings.Join(h.sent, ",") != "P1" {
		t.Errorf("sent %q, want [P1]", h.sent)
	}
}

// A plain prompt is TruncatedExpandableText's: three lines and "Show
// more" under them when it runs over; expanded, all of it and "Less"
// after it, which folds it again. A prompt that fits has neither.
func TestSharePromptShowMore(t *testing.T) {
	long := pipelinePrompt
	long.Prompt = strings.Repeat("Summarise this week's pipeline changes by region and owner. ", 12) + "Finally"
	hs := newHarness(promptDoc(long), &spHandler{})
	hs.w = 600
	hs.frame()
	if !hasWord(hs.v, "Show") || hasWord(hs.v, "Finally") || hasWord(hs.v, "Less") {
		t.Fatalf("folded: want Show more and the text cut before its last word")
	}
	h0 := hs.v.SharePromptRects()[0].Card.Dy()
	hs.clickRect(fragRect(findFrag(t, &hs.v.d, "Show")), 0)
	hs.frame()
	if hasWord(hs.v, "Show") || !hasWord(hs.v, "Finally") || !hasWord(hs.v, "Less") {
		t.Fatalf("expanded: want every word and Less, no Show more")
	}
	if h1 := hs.v.SharePromptRects()[0].Card.Dy(); h1 <= h0 {
		t.Errorf("expanded card %d tall, folded %d", h1, h0)
	}
	hs.clickRect(fragRect(findFrag(t, &hs.v.d, "Less")), time.Second)
	hs.frame()
	if !hasWord(hs.v, "Show") || hasWord(hs.v, "Less") {
		t.Errorf("after Less: want it folded again")
	}
	if v := layoutAt(newTestStyle(), promptDoc(pipelinePrompt), Options{}, 600); hasWord(v, "Show") || hasWord(v, "Less") {
		t.Errorf("a prompt that fits shows Show more or Less")
	}
}

// prompt_rich_text draws instead of the prompt, cut as TruncatedBlocks
// cuts it (150 characters) with " Show more"; expanded, "Show less".
func TestSharePromptRichText(t *testing.T) {
	rich := pipelinePrompt
	words := strings.Repeat("Summarise the pipeline. ", 8) + "Finally"
	rich.Rich = []rt.Block{{Kind: rt.Paragraph, Spans: []rt.Span{{Kind: rt.Text, Text: words}}}}
	hs := newHarness(promptDoc(rich), &spHandler{})
	hs.w = 600
	hs.frame()
	if !hasWord(hs.v, "Show") || hasWord(hs.v, "Finally") {
		t.Fatalf("rich text over 150 characters: want it cut with Show more")
	}
	hs.clickRect(fragRect(findFrag(t, &hs.v.d, "Show")), 0)
	hs.frame()
	if !hasWord(hs.v, "Finally") || !hasWord(hs.v, "less") {
		t.Errorf("expanded: want every word and Show less")
	}
}

// TestOpaqueFillsStayOverUnder: dark mode's pre fill,
// rgba(232,232,232,.04) over the pane, comes to (34,37,41), the color of
// the opaque Placeholder a colourless attachment's bar, a v2 card's bar
// and a gallery tile take. See-through fills were found by that color, so
// on a hovered, active-thread, pinned or flashing row the opaque bar took
// the row's tint too. Slack's .c-message_attachment__border is base-ter,
// opaque, on every row; a pre block shows the row through it, and an
// inline code chip (base-sec) doesn't.
func TestOpaqueFillsStayOverUnder(t *testing.T) {
	p := DarkPalette()
	st := NewStyle(sharedShaper(), noImages{}, p)
	st.Face, st.Mono = "Go", "Go Mono"
	m := slack.Message{Type: "message", TS: "1762700000.000200", User: "U0", Text: "see `code` here\n```block```",
		Attachments: []slack.Attachment{{ID: 1, Fallback: "a note", Title: "A note", Text: "an attachment with no colour"}}}
	v := New(rt.FromMessage(codeRes{}, &m), Options{})
	v.Layout(testGtx(new(op.Ops), 600), st, nil) // a real layout: it takes the palette's see-through fills
	pre := rgba(232, 232, 232, 0.04)
	for _, under := range []struct {
		name string
		c    color.NRGBA
	}{
		{"a hovered row", rgb(34, 37, 41)},
		{"the open thread's root", rgb(47, 30, 0)},
		{"the jump highlight's hold", rgb(0x45, 0x3f, 0x28)},
	} {
		v.SetUnder(under.c)
		bars, chips, blocks := 0, 0, 0
		for i := range v.d.boxes {
			b := &v.d.boxes[i]
			switch {
			case b.kind == bFill && !b.inline && b.fill == p.Placeholder:
				bars++
				if got := v.drawnFill(b, false); got != p.Placeholder {
					t.Errorf("on %s the attachment's bar drew %v; want the opaque Placeholder %v", under.name, got, p.Placeholder)
				}
			case b.kind == bBorder && b.inline:
				chips++
				if got := v.drawnFill(b, false); got != p.CodeBg {
					t.Errorf("on %s the code chip drew %v; want its opaque fill %v", under.name, got, p.CodeBg)
				}
			case b.kind == bBorder && b.fill == p.PreBg:
				blocks++
				if got, want := v.drawnFill(b, false), Over(pre, under.c); got != want {
					t.Errorf("on %s the pre block drew %v; want its rgba over the row, %v", under.name, got, want)
				}
			}
		}
		if bars == 0 || chips == 0 || blocks == 0 {
			t.Fatalf("on %s: %d attachment bars, %d code chips and %d pre blocks laid out", under.name, bars, chips, blocks)
		}
	}
}

// TestSeeThroughFillsOverUnder: Slack's pre and mention fills are
// rgba, so over a row's own background (the jump highlight's yellow, a
// hover) they show it through them. A View over such a fill (SetUnder)
// composites its palette's see-through fills over it instead of the pane,
// leaves opaque colors alone, and records again when the fill changes.
func TestSeeThroughFillsOverUnder(t *testing.T) {
	p := LightPalette()
	yellow := color.NRGBA{R: 0xfc, G: 0xf4, B: 0xda, A: 255} // #f2c74433 over white
	v := &View{}
	if got := v.overUnder(p.PreBg, p.raw.PreBg); got != p.PreBg {
		t.Errorf("over the pane: pre %v, want the palette's %v", got, p.PreBg)
	}
	v.SetUnder(yellow)
	for _, c := range []struct {
		name          string
		flat, raw, in color.NRGBA
	}{
		{"pre", p.PreBg, p.raw.PreBg, rgba(29, 28, 29, 0.04)},
		{"a mention", p.MentionBg, p.raw.MentionBg, rgba(54, 197, 240, 0.13)},
		{"your own mention", p.SelfMentionBg, p.raw.SelfMentionBg, rgba(255, 198, 0, 0.18)},
	} {
		if c.raw != c.in {
			t.Errorf("%s: the palette keeps %v as its rgba, want %v", c.name, c.raw, c.in)
		}
		if got, want := v.overUnder(c.flat, c.raw), Over(c.in, yellow); got != want {
			t.Errorf("%s over the highlight: %v, want %v", c.name, got, want)
		}
	}
	if got := v.overUnder(p.Text, color.NRGBA{}); got != p.Text {
		t.Errorf("an opaque color changed over the highlight: %v", got)
	}
	v.recorded = true
	v.SetUnder(yellow)
	if !v.recorded {
		t.Errorf("the same fill again dropped the recording")
	}
	v.SetUnder(color.NRGBA{})
	if v.recorded {
		t.Errorf("a new fill kept the recording drawn over the old one")
	}
}
