package ui

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/layout"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestSidebarOffscreenVIPUnreadsAndMentions(t *testing.T) {
	m := &model{
		Convs: map[string]*convInfo{
			"C0SYNTH001": {ID: "C0SYNTH001", Name: "vip-dm", Unread: true},
			"C0SYNTH002": {ID: "C0SYNTH002", Name: "regular-unread", Unread: true},
			"C0SYNTH003": {ID: "C0SYNTH003", Name: "visible-room", Unread: false},
			"C0SYNTH004": {ID: "C0SYNTH004", Name: "below-unread", Unread: true},
			"C0SYNTH005": {ID: "C0SYNTH005", Name: "below-mention", Unread: true, Mentions: 2},
		},
	}
	rows := []sbRow{
		{kind: sbConv, key: "C0SYNTH001", section: core.PrioritySectionID},
		{kind: sbConv, key: "C0SYNTH002", section: "S_CHANNELS"},
		{kind: sbConv, key: "C0SYNTH003", section: "S_CHANNELS"},
		{kind: sbConv, key: "C0SYNTH004", section: "S_CHANNELS"},
		{kind: sbConv, key: "C0SYNTH005", section: "S_CHANNELS"},
	}
	order := []int{0, 1, 2, 3, 4}
	rowOff := []int{0, 28, 56, 84, 112, 140}

	st := sbOffscreenUnreads(rows, order, rowOff, 56, 28, m, nil)
	if !st.above || !st.aboveVIP || st.aboveMentions {
		t.Fatalf("above = %+v, want above=true aboveVIP=true aboveMentions=false", st)
	}
	if st.aboveTarget != 0 {
		t.Errorf("aboveTarget = %d, want 0 (VIP unread row)", st.aboveTarget)
	}
	if !st.below || st.belowVIP || !st.belowMentions {
		t.Fatalf("below = %+v, want below=true belowVIP=false belowMentions=true", st)
	}
	if st.belowTarget != 4 {
		t.Errorf("belowTarget = %d, want 4 (mentioned row)", st.belowTarget)
	}
}

func TestMoreUnreadsPillColors(t *testing.T) {
	a := &App{th: theme.New(false)}
	a.th.C.ChromeA = color.NRGBA{R: 0xf8, G: 0xcb, B: 0xb9, A: 0xff}
	a.sbBase = color.NRGBA{R: 0xfe, G: 0xf8, B: 0xf8, A: 0xff}
	a.sbPal = a.th.C
	a.sbPal.SidebarTextUnread = color.NRGBA{R: 0x1c, G: 0x09, B: 0x01, A: 0xff}
	a.sbPal.SidebarActive = color.NRGBA{R: 0x53, G: 0x1c, B: 0x61, A: 0xff}

	bg, fg, _ := a.moreUnreadsPillColors(false)
	if bg == a.sbPal.SidebarActive {
		t.Fatalf("light unreads pill used SidebarActive (%v); want frosted light surface", bg)
	}
	if bg.R < 235 || bg.G < 225 || bg.B < 220 {
		t.Errorf("light unreads pill bg = %v, want light frosted surface", bg)
	}
	if fg != a.sbPal.SidebarTextUnread {
		t.Errorf("light unreads pill fg = %v, want %v", fg, a.sbPal.SidebarTextUnread)
	}

	mBg, mFg, _ := a.moreUnreadsPillColors(true)
	if mBg != a.sbPal.Badge || mFg != a.sbPal.BadgeText {
		t.Errorf("mentions pill = (%v, %v), want Badge (%v, %v)", mBg, mFg, a.sbPal.Badge, a.sbPal.BadgeText)
	}
}

func TestSidebarCompactRowIndent(t *testing.T) {
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	a := &App{}
	a.sidebar.width = 180
	if got := a.sbRowIndent(gtx); got != 8 {
		t.Errorf("indent at 180dp = %d, want 8", got)
	}
	a.sidebar.width = 219
	if got := a.sbRowIndent(gtx); got != 8 {
		t.Errorf("indent at 219dp = %d, want 8", got)
	}
	a.sidebar.width = 220
	if got := a.sbRowIndent(gtx); got != 16 {
		t.Errorf("indent at 220dp = %d, want 16", got)
	}
	a.sidebar.width = 270
	if got := a.sbRowIndent(gtx); got != 16 {
		t.Errorf("indent at 270dp = %d, want 16", got)
	}
}

func TestSidebarScrollThumbRect(t *testing.T) {
	if r := sbScrollThumbRect(180, 600, 500, 0, 4, 8, 36); !r.Empty() {
		t.Errorf("non-overflowing list produced thumb %v, want empty", r)
	}
	top := sbScrollThumbRect(180, 600, 2400, 0, 4, 8, 36)
	if top != image.Rect(172, 4, 180, 154) {
		t.Errorf("top thumb = %v, want (172,4)-(180,154)", top)
	}
	bot := sbScrollThumbRect(180, 600, 2400, 1800, 4, 8, 36)
	if bot != image.Rect(172, 446, 180, 596) {
		t.Errorf("bottom thumb = %v, want (172,446)-(180,596)", bot)
	}
	tiny := sbScrollThumbRect(180, 600, 30000, 0, 4, 8, 36)
	if tiny.Dy() != 36 {
		t.Errorf("very long list thumb height = %d, want min 36", tiny.Dy())
	}
}
