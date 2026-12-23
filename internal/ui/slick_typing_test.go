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
			// not the bar's last row: the pane's 1px border is drawn there
			// (dark theme), inside the pane's box as a CSS border is
			text := image.Rect(bar.Min.X, bar.Min.Y, bar.Max.X, bar.Max.Y-1)
			top, bottom, ok := inkRows(img, text)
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
			if top <= text.Min.Y || bottom >= text.Max.Y-1 {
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
	return inkRowsIn(img, r.Min.X+4, r.Min.X+r.Dx()/2, r, img.RGBAAt(r.Max.X-4, r.Min.Y+r.Dy()/2), 90)
}

// inkRowsIn is inkRows over columns x0..x1 of r, against bg, for ink
// further than lim from it.
func inkRowsIn(img *image.RGBA, x0, x1 int, r image.Rectangle, bg color.RGBA, lim int) (top, bottom int, ok bool) {
	top, bottom = -1, -1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := x0; x < x1; x++ {
			if colorDist(img.RGBAAt(x, y), bg) > lim {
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
	// align-self: center in MemberLink's flex box) and the name and "is
	// typing" share one baseline (the link's baseline is its name's, CSS
	// Flexbox 8.5). Karim saw the line off in this test's own screenshot
	// (2026-12-18): the phrase sat 4px below the name, the flex link's
	// baseline taken from the avatar. Columns: the avatar's (any tint: the
	// light theme's placeholder is pale), then the name's and the phrase's
	// ink runs, split at the first blank gap of 3px or more after the name.
	cols := inkCols(img, bar, 15)
	if len(cols) < 3 {
		t.Fatalf("ink runs in the bar %v: %v, want the avatar, the name and the phrase", bar, cols)
	}
	// the phrase is every run after the name ("is", "typing": a space
	// can be 3px wide)
	av, name, phrase := cols[0], cols[1], [2]int{cols[2][0], cols[len(cols)-1][1]}
	bg := img.RGBAAt(bar.Max.X-4, bar.Min.Y+bar.Dy()/2)
	at, ab, _ := inkRowsIn(img, av[0], av[1], bar, bg, 15)
	nt, nb, _ := inkRowsIn(img, name[0], name[1], bar, bg, 90)
	_, pb, _ := inkRowsIn(img, phrase[0], phrase[1], bar, bg, 90)
	ac, nc := float64(at+ab)/2, float64(nt+nb)/2
	t.Logf("avatar x%v rows %d..%d; name x%v rows %d..%d; phrase x%v bottom %d", av, at, ab, name, nt, nb, phrase, pb)
	if d := ac - nc; d < -2.5 || d > 2.5 {
		t.Errorf("the avatar's centre (%.1f) is %.1fpx off the name's (%.1f)", ac, d, nc)
	}
	// "alice" has no descender; "is typing" does (y, p, g): its bottom is
	// the baseline plus the descender, ~2-4px below the name's
	if d := pb - nb; d < 1 || d > 5 {
		t.Errorf("the phrase's ink ends %dpx below the name's (want 1..5: one baseline, the phrase's descenders)", d)
	}
}

// inkCols is r's runs of columns holding ink (further than thr from the
// bar's background), split at gaps of 3 or more blank columns, past r's
// left 4px.
func inkCols(img *image.RGBA, r image.Rectangle, thr int) [][2]int {
	r = r.Intersect(img.Bounds())
	bg := img.RGBAAt(r.Max.X-4, r.Min.Y+r.Dy()/2)
	var out [][2]int
	start, blank := -1, 0
	for x := r.Min.X + 4; x < r.Max.X; x++ {
		ink := false
		for y := r.Min.Y; y < r.Max.Y && !ink; y++ {
			ink = colorDist(img.RGBAAt(x, y), bg) > thr
		}
		switch {
		case ink && start < 0:
			start, blank = x, 0
		case ink:
			blank = 0
		case start >= 0:
			if blank++; blank >= 3 {
				out = append(out, [2]int{start, x - blank + 1})
				start = -1
			}
		}
	}
	if start >= 0 {
		out = append(out, [2]int{start, r.Max.X})
	}
	return out
}
