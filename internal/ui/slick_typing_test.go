package ui

import (
	"encoding/json"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

// BetterTypingIndicator patches TypingNames and hands <Original> member
// links as firstTyper/secondTyper. Karim's screenshot: the name came out
// at the 15px body size with "is typing…" as raised small text. In
// Slack's DOM those nodes sit in TypingNames' <b> inside
// .p-notification_bar__section (10.5px, 1rem line, foreground_max), so the
// whole line is one 10.5px run on one baseline in the 24px bar. Ink
// taller than ~12px means a name drew at the body size again.
func TestSlickViewBetterTypingIndicator(t *testing.T) {
	e := newSV(t)
	e.install("BetterTypingIndicator", map[string]any{"showAvatars": false})
	e.until(5*time.Second, "TypingNames patched", func() bool { return slackc.Patched("TypingNames") })
	sh := newSVShooter(t, e)
	var cv *convo
	e.until(8*time.Second, "#general's composer laid out", func() bool {
		cv = e.a.convos[ttGen+"/"]
		return cv != nil && !cv.compRect.Empty()
	})
	typing := func(users ...string) {
		for _, u := range users {
			raw, _ := json.Marshal(map[string]any{"type": "user_typing", "channel": ttGen, "user": u})
			e.ca.Inject(slack.Event{Type: "user_typing", Channel: json.RawMessage(`"` + ttGen + `"`), Raw: raw})
		}
	}
	for _, c := range []struct {
		name  string
		users []string
	}{
		{"better-typing-one", []string{svAlice}},
		{"better-typing-two", []string{svAlice, svBob}},
	} {
		typing(c.users...)
		e.until(6*time.Second, c.name+" through the plugin", func() bool { return e.tree("slick-typing-indicator") != "" })
		e.wait(600*time.Millisecond, func() bool { return false })
		logTree := func() {
			if tr := e.tree("slick-typing-indicator"); tr != "" {
				i := strings.Index(tr, "slick-typing-indicator")
				t.Logf("%s tree: %s", c.name, tr[max(i-600, 0):min(i+2400, len(tr))])
			}
		}
		for _, dark := range []bool{false, true} {
			e.a.th.SetDark(dark)
			e.wait(300*time.Millisecond, func() bool { return false })
			img := sh.shot()
			r := cv.compRect
			bar := image.Rect(r.Min.X, r.Max.Y-24, r.Max.X, r.Max.Y)
			top, bottom, ok := inkRows(img, bar)
			mode := map[bool]string{false: "-light", true: "-dark"}[dark]
			sh.save(c.name+mode, img.SubImage(image.Rect(r.Min.X, max(r.Min.Y-20, 0), r.Max.X, min(r.Max.Y+10, e.sz.Y))).(*image.RGBA))
			if !ok {
				t.Errorf("%s%s: no typing line drawn in the bar %v", c.name, mode, bar)
				continue
			}
			t.Logf("%s%s: ink rows %d..%d of the bar's %d..%d", c.name, mode, top, bottom, bar.Min.Y, bar.Max.Y)
			if h := bottom - top + 1; h > 12 {
				logTree()
				t.Errorf("%s%s: the typing line's ink is %dpx tall; 10.5px text is ~10px (a name at the 15px body size again?)", c.name, mode, h)
			}
			if top <= bar.Min.Y || bottom >= bar.Max.Y-1 {
				t.Errorf("%s%s: the typing line's ink (%d..%d) leaves the 24px bar %d..%d", c.name, mode, top, bottom, bar.Min.Y, bar.Max.Y)
			}
		}
		e.a.th.SetDark(false)
		typing(c.users...)
	}
}

// inkRows finds the first and last rows of r holding text ink: pixels
// far from the row's left-edge background.
func inkRows(img *image.RGBA, r image.Rectangle) (top, bottom int, ok bool) {
	r = r.Intersect(img.Bounds())
	bg := img.RGBAAt(r.Max.X-4, r.Min.Y+r.Dy()/2)
	top, bottom = -1, -1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X + 4; x < r.Min.X+r.Dx()/2; x++ {
			if colorDist(img.RGBAAt(x, y), bg) > 90 {
				if top < 0 {
					top = y
				}
				bottom = y
				break
			}
		}
	}
	return top, bottom, top >= 0
}

func colorDist(a, b color.RGBA) int {
	d := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return d(a.R, b.R) + d(a.G, b.G) + d(a.B, b.B)
}

// In a thread, with profile pictures on (the plugin's default), Better
// Typing Indicator draws its own line: the typer's 16px avatar and a
// member link, not Slack's plain "<b>name</b> is typing". Karim's thread
// composer (2026-12-18) showed the plain line with no picture, the
// plugin's fallback when it finds no typers for the conversation or no
// phrases. The line also sits in the 24px bar like the channel's.
func TestSlickViewBetterTypingIndicatorThread(t *testing.T) {
	e := smEnv(t)
	// a root and a reply in the store: the thread list gives the reply box
	// its row only once it has the thread (this harness serves no API)
	e.ca.S.SetThread(smPriv, smRootTS, []slack.Message{
		{Type: "message", TS: smRootTS, ThreadTS: smRootTS, User: svBob, Text: "the root", ReplyCount: 1},
		{Type: "message", TS: "1700000200.000200", ThreadTS: smRootTS, User: svBob, Text: "a reply"},
	})
	e.install("BetterTypingIndicator", map[string]any{"showAvatars": true})
	e.until(5*time.Second, "TypingNames patched", func() bool {
		return slackc.Patched("TypingNames") && slackc.Patched("ThreadTypingIndicator")
	})
	e.smThread()
	var cv *convo
	e.until(8*time.Second, "the thread's composer laid out", func() bool {
		cv = e.a.convos[smPriv+"/"+smRootTS]
		return cv != nil && !cv.compRect.Empty()
	})
	raw, _ := json.Marshal(map[string]any{"type": "user_typing", "channel": smPriv, "user": svAlice, "thread_ts": smRootTS})
	e.ca.Inject(slack.Event{Type: "user_typing", Channel: json.RawMessage(`"` + smPriv + `"`), Raw: raw})
	if !e.wait(6*time.Second, func() bool { return e.tree("slick-typing-indicator__member") != "" }) {
		tr := e.tree("TypingNames")
		t.Fatalf("the thread's typing line fell back to Slack's plain one (no slick-typing-indicator__member); tree: %.3000s", tr)
	}
	if e.tree("slick-typing-indicator__avatar") == "" {
		t.Error("the thread's typing line has no avatar slot")
	}
	sh := newSVShooter(t, e)
	e.wait(600*time.Millisecond, func() bool { return false })
	img := sh.shot()
	r := cv.compRect
	sh.save("better-typing-thread", img.SubImage(image.Rect(r.Min.X, max(r.Min.Y-20, 0), r.Max.X, min(r.Max.Y+10, e.sz.Y))).(*image.RGBA))
	bar := image.Rect(r.Min.X, r.Max.Y-24, r.Max.X, r.Max.Y)
	top, bottom, ok := inkRows(img, bar)
	if !ok {
		t.Fatalf("no typing line drawn in the thread's bar %v", bar)
	}
	if top <= bar.Min.Y || bottom >= bar.Max.Y-1 {
		t.Errorf("the thread's typing line (%d..%d) leaves the 24px bar %d..%d", top, bottom, bar.Min.Y, bar.Max.Y)
	}
	// the avatar centres on the name (.slick-typing-indicator__avatar
	// align-self: center in MemberLink's flex box), not on its baseline:
	// Karim saw it sit high in this test's own screenshot (2026-12-18)
	ax, ok := firstInkCol(img, bar)
	if !ok {
		t.Fatal("no avatar ink in the bar")
	}
	at, ab, _ := inkRows(img, image.Rect(ax, bar.Min.Y, ax+16, bar.Max.Y))
	tt, tb, ok := inkRows(img, image.Rect(ax+20, bar.Min.Y, ax+140, bar.Max.Y))
	if !ok {
		t.Fatal("no name ink after the avatar")
	}
	ac, tc := float64(at+ab)/2, float64(tt+tb)/2
	t.Logf("avatar rows %d..%d (centre %.1f), text rows %d..%d (centre %.1f)", at, ab, ac, tt, tb, tc)
	if d := ac - tc; d < -2.5 || d > 2.5 {
		t.Errorf("the avatar's centre (%.1f) is %.1fpx off the name's (%.1f)", ac, d, tc)
	}
}

// firstInkCol is the first column of r, past its left 4px, holding ink.
func firstInkCol(img *image.RGBA, r image.Rectangle) (int, bool) {
	r = r.Intersect(img.Bounds())
	bg := img.RGBAAt(r.Max.X-4, r.Min.Y+r.Dy()/2)
	for x := r.Min.X + 4; x < r.Max.X; x++ {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			if colorDist(img.RGBAAt(x, y), bg) > 90 {
				return x, true
			}
		}
	}
	return 0, false
}
