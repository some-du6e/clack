package composer

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	vclip "github.com/some-du6e/clack/internal/clip"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/huddle"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/shortcut"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// TestComposerAuditShots draws the channel composer in the states the
// composer audit changed (docs/COMPOSER-AUDIT.md), light and dark at 2x:
// typed text (no clip buttons, Run shortcut disabled), an empty composer
// (Run shortcut enabled), a heading line (the ¶ trigger's heading icon,
// bold disabled) and a message 1,234 characters over the limit (the red
// "-1,234" pill, send disabled). It saves composer-audit-<state>-<mode>.png
// to COMPOSER_AUDIT_SHOTS_DIR (the composer-audit workflow) and is
// skipped without it. Synthetic workspace only.
func TestComposerAuditShots(t *testing.T) {
	dir := os.Getenv("COMPOSER_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("COMPOSER_AUDIT_SHOTS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	app, _ := syntheticApp(t, func(*store.Store) {})
	stubTyping(t)
	states := []struct {
		name string
		doc  func() *Doc
	}{
		{"typed", func() *Doc { d := NewDoc(); d.Insert(0, "Ship it", Attr{}); return d }},
		{"empty", NewDoc},
		{"heading", func() *Doc { d := NewDoc(); d.Insert(0, "Release notes", Attr{}); d.Lines[0].Kind = Header1; return d }},
		// Karim: "a quote overlaps with the thingy": an empty quote line
		// (no placeholder, the caret past the bar), then a quote of three
		// lines and a paragraph after it
		{"quote-empty", func() *Doc { d := NewDoc(); d.Lines[0].Kind = Quote; return d }},
		{"quote-lines", func() *Doc {
			d := NewDoc()
			d.Insert(0, "first quoted line\nsecond quoted line\n\nafter the quote", Attr{})
			d.SetLineKind(0, 2, Quote)
			return d
		}},
		{"overlimit", func() *Doc {
			d := NewDoc()
			d.Insert(0, strings.Repeat("lorem ipsum ", (composerMaxLength+1234)/12)+strings.Repeat("x", (composerMaxLength+1234)%12), Attr{})
			return d
		}},
	}
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		for _, s := range states {
			t.Run(s.name+"-"+mode, func(t *testing.T) {
				const scale = 2
				w, h := 760*scale, 220*scale
				th := theme.New(dark)
				clearDraft(tChGen, "")
				t.Cleanup(func() { clearDraft(tChGen, "") })
				c := New(&slickHost{app: app, th: th}, tChGen, "")
				t.Cleanup(c.Close)
				c.ed.SetDoc(s.doc())
				d := c.ed.Doc()
				c.ed.SetSelection(d.LineEnd(0), d.LineEnd(0))
				var ops op.Ops
				frame := func() {
					ops.Reset()
					paint.FillShape(&ops, th.C.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
					gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
						Constraints: layout.Constraints{Max: image.Pt(w, h)}, Now: time.Now()}
					slackc.Frame(gtx)
					c.Layout(gtx)
				}
				frame()
				frame()
				if s.name == "overlimit" && c.overLimit() != 1234 {
					t.Fatalf("over by %d, want 1234", c.overLimit())
				}
				img := pixeltest.Render(t, w, h, &ops)
				path := filepath.Join(dir, fmt.Sprintf("composer-audit-%s-%s.png", s.name, mode))
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, img); err != nil {
					t.Fatal(err)
				}
				t.Logf("wrote %s", path)
			})
		}
	}
}

// TestAutocompleteShots draws the four lists ranked by Slack's rules over
// the fake API's synthetic workspace (autocomplete_slack_test.go), light
// and dark at 2x: "@al", "#gen", ":smi" and "/rem". It saves
// autocomplete-<list>-<mode>.png to AUTOCOMPLETE_SHOTS_DIR (the
// autocomplete workflow) and is skipped without it.
func TestAutocompleteShots(t *testing.T) {
	dir := os.Getenv("AUTOCOMPLETE_SHOTS_DIR")
	if dir == "" {
		t.Skip("AUTOCOMPLETE_SHOTS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	imgs := &shotImages{}
	lists := []struct {
		name, text string
		ready      func([]string) bool
	}{
		{"members", "@al", func(n []string) bool { return hasName(n, "alina") }},
		{"channels", "#gen", func(n []string) bool { return hasName(n, "genetics") }},
		{"emoji", ":smi", func(n []string) bool { return len(n) > 3 }},
		{"commands", "/rem", func(n []string) bool { return len(n) > 0 }},
	}
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		for _, l := range lists {
			t.Run(l.name+"-"+mode, func(t *testing.T) {
				app, _ := acSlackApp(t)
				th := theme.Bare(dark)
				th.SetShaper(theme.NewShaper())
				th.Images = imgs
				ac := newAutocomplete(&shotHost{slickHost: slickHost{app: app, th: th}, imgs: shotCache()}, tChGen)
				t.Cleanup(ac.Close)
				ac.commands = []core.Command{{Name: "/remind", Desc: "Set a reminder"}, {Name: "/rename", Desc: "Rename a channel"},
					{Name: "/feed", Desc: "Manage RSS feeds"}, {Name: "/away", Desc: "Toggle your away status"}}
				names := acSettle(t, ac, l.text, l.ready)
				t.Logf("%s: %v", l.text, names)

				const scale = 2
				w, h := 520*scale, 420*scale
				var ops op.Ops
				paint.FillShape(&ops, th.C.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
				gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
					Constraints: layout.Constraints{Max: image.Pt(w-32*scale, h-32*scale)}}
				if l.name == "emoji" {
					warmImages(ac, gtx)
				}
				st := op.Offset(image.Pt(16*scale, 16*scale)).Push(gtx.Ops)
				ac.Layout(gtx, 0)
				st.Pop()
				img := pixeltest.Render(t, w, h, &ops)
				path := filepath.Join(dir, fmt.Sprintf("autocomplete-%s-%s.png", l.name, mode))
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, img); err != nil {
					t.Fatal(err)
				}
				t.Logf("wrote %s", path)
			})
		}
	}
}

// shotHost serves images from Slack's public emoji CDN (static files, no
// cookie) so the emoji rows draw their pictures.
type shotHost struct {
	slickHost
	imgs *imgcache.Cache
}

func (h *shotHost) Images() *imgcache.Cache { return h.imgs }

func shotCache() *imgcache.Cache {
	cl := &http.Client{Timeout: 5 * time.Second}
	return imgcache.New(func(ctx context.Context, url string) ([]byte, error) {
		if !strings.HasPrefix(url, "https://a.slack-edge.com/") {
			return nil, fmt.Errorf("not a public CDN url: %s", url)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		resp, err := cl.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	}, "", nil)
}

// warmImages lays the popup out once so it asks for its images at their
// real sizes, then gives the fetches time to land.
func warmImages(ac *Autocomplete, gtx layout.Context) {
	var scratch op.Ops
	g := gtx
	g.Ops = &scratch
	ac.Layout(g, 0)
	time.Sleep(3 * time.Second)
	scratch.Reset()
	ac.Layout(g, 0) // decoded at size now
	time.Sleep(500 * time.Millisecond)
}

// The thread composer's "Also send to #clack" (BroadcastControls, 63o2)
// draws the channel as Slack's InlineChannelEntity: the "channel" SvgIcon
// at 1em (12px) sitting 0.125em under the baseline, 2px, then the name in
// bold. alpha.59 drew the stroked 12px hash autocomplete uses, heavier
// and lower than the text, which read as "# clack" (Karim, 2026-11-13).
// The native checkbox's bottom is on the text's baseline and the label
// text sits 1px up (c-label--inline .c-label__text top -1px).
func TestBroadcastRowShots(t *testing.T) {
	for _, dark := range []bool{false, true} {
		th := theme.Bare(dark)
		th.Shaper = theme.NewShaper()
		var c chrome
		p := c.palette(th)
		w, h := 320, 26
		draw := func(f func(gtx layout.Context)) *image.RGBA {
			var ops op.Ops
			paint.FillShape(&ops, p.bg, clip.Rect{Max: image.Pt(w, h)}.Op())
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h))}
			f(gtx)
			return pixeltest.Render(t, w, h, &ops)
		}
		mode := "light"
		if dark {
			mode = "dark"
		}
		shot := func(name string, img *image.RGBA) {
			dir := os.Getenv("ICON_SHOTS_DIR") // the icon-shots workflow's artifact
			if dir == "" {
				return
			}
			if f, err := os.Create(filepath.Join(dir, name+"-"+mode+".png")); err == nil {
				png.Encode(f, img)
				f.Close()
			}
		}
		st := &chromeState{Mode: modeThread, ChannelName: "clack"}
		img := draw(func(gtx layout.Context) { c.layoutBroadcast(gtx, th, p, st, 0, w, 0) })
		shot("broadcast-channel", img)
		on := *st
		on.Broadcast = true
		shot("broadcast-channel-checked", draw(func(gtx layout.Context) { c.layoutBroadcast(gtx, th, p, &on, 0, w, 0) }))
		dm := chromeState{Mode: modeThread, IsDM: true}
		shot("broadcast-dm", draw(func(gtx layout.Context) { c.layoutBroadcast(gtx, th, p, &dm, 0, w, 0) }))
		priv := *st
		priv.Private = true
		shot("broadcast-private", draw(func(gtx layout.Context) { c.layoutBroadcast(gtx, th, p, &priv, 0, w, 0) }))

		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
		s := textStyle{Size: 12, LineHeight: 18}
		textX := gtx.Dp(13.5) + 13 + 12
		preW := crMeasure(gtx, th.Shaper, s, "Also send to")
		hashX := textX + preW + c.space(gtx, th.Shaper, 1)
		aW := crMeasure(gtx, th.Shaper, s, "A")
		capBox, capInk := inkBox(img, image.Rect(textX, 0, textX+aW, h), p.hint, p.bg)
		hashBox, hashInk := inkBox(img, image.Rect(hashX, 0, hashX+12, h), p.hint, p.bg)
		if capInk == 0 || hashInk == 0 {
			t.Fatalf("%s: nothing drawn (A ink %d, # ink %d)", mode, capInk, hashInk)
		}
		// Slack's channel glyph spans its 12px box from 2.75 to 17.25 of
		// 20 units: as tall as Lato's capitals, give or take a pixel, and
		// ending about 1.5px under their baseline
		if hashBox.Dy() > capBox.Dy()+2 || hashBox.Min.Y < capBox.Min.Y-1 || hashBox.Max.Y > capBox.Max.Y+2 {
			t.Errorf("%s: # ink %v vs the A's %v", mode, hashBox, capBox)
		}
		old := draw(func(gtx layout.Context) {
			defer op.Offset(image.Pt(2, 6)).Push(gtx.Ops).Pop()
			strokedHash(gtx, 12, p.hint)
		})
		oldBox, oldInk := inkBox(old, image.Rect(0, 0, w, h), p.hint, p.bg)
		t.Logf("%s: # ink %d in %v; the stroked hash alpha.59 drew %d in %v", mode, hashInk, hashBox, oldInk, oldBox)
		// the name starts 2px after the 12px icon, in bold
		nameX := hashX + 12 + 2
		if _, ink := inkBox(img, image.Rect(hashX+12, 0, nameX, h), p.hint, p.bg); ink > capInk/8 {
			t.Errorf("%s: ink %d in the 2px gap after the icon", mode, ink)
		}
		boldW := crMeasure(gtx, th.Shaper, textStyle{Size: 12, LineHeight: 18, Weight: theme.Bold}, "clack")
		nameBox, _ := inkBox(img, image.Rect(nameX, 0, w, h), p.hint, p.bg)
		if nameBox.Min.X > nameX+1 || nameBox.Max.X < nameX+boldW-2 || nameBox.Max.X > nameX+boldW+1 {
			t.Errorf("%s: the name's ink %v, want it over [%d,%d) (bold clack)", mode, nameBox, nameX, nameX+boldW)
		}

		// the checkbox (unchecked: a 1px border) ends on the baseline;
		// the text is drawn 1px up from the label's top
		cbBox, _ := inkBox(img, image.Rect(gtx.Dp(13.5), 0, gtx.Dp(13.5)+13, h), p.checkBorder, p.bg)
		_, ld := crRec(gtx, th.Shaper, 1<<12, s, "Also send to")
		base := 8 + ld.Size.Y - ld.Baseline
		if cbBox.Dy() != 13 || cbBox.Max.Y != base {
			t.Errorf("%s: checkbox ink %v, want 13px ending on the baseline at y=%d", mode, cbBox, base)
		}
		if capBox.Max.Y > base || capBox.Max.Y < base-2 {
			t.Errorf("%s: the A's ink ends at %d, want on the baseline 1px up (%d)", mode, capBox.Max.Y, base-1)
		}
	}
}

// voiceMic is a synthetic microphone that sounds enough like speech for
// the recorder's noise suppression to keep it: internal/huddle's
// synthSpeech (TestMicNoiseSuppression's), a glottal pulse train gliding
// 100 to 150 Hz through a vowel's three formants, 250 ms syllables with
// gaps, at -20 dBFS; looped in 20 ms chunks at real time.
type voiceMic struct {
	stop chan struct{}
	once sync.Once
}

func newVoiceMic() huddle.Device { return &voiceMic{stop: make(chan struct{})} }

var voicePCM = func() []int16 {
	const rate = 48000
	n := 6 * rate
	pcm, on := make([]float64, n), make([]bool, n)
	vowels := [][3]float64{{730, 1090, 2440}, {270, 2290, 3010}, {530, 1840, 2480}, {300, 870, 2240}, {660, 1720, 2410}}
	type res struct{ a1, a2, b, y1, y2 float64 }
	mk := func(f, bw float64) res {
		r := math.Exp(-math.Pi * bw / rate)
		th := 2 * math.Pi * f / rate
		return res{a1: 2 * r * math.Cos(th), a2: -r * r, b: 1 - r}
	}
	var rs [3]res
	phase, t, syl := 0.0, 0, 0
	for t < n {
		v := vowels[syl%len(vowels)]
		for k := range rs {
			rs[k] = mk(v[k], 80+40*float64(k))
		}
		sylLen := rate / 4
		for i := 0; i < sylLen && t < n; i, t = i+1, t+1 {
			env := math.Sin(math.Pi * float64(i) / float64(sylLen))
			phase += (100 + 50*float64(i)/float64(sylLen)) / rate
			x := 0.0
			if phase >= 1 {
				phase--
				x = 1
			}
			for k := range rs {
				r := &rs[k]
				y := r.b*x + r.a1*r.y1 + r.a2*r.y2
				r.y2, r.y1 = r.y1, y
				x = y
			}
			pcm[t], on[t] = x*env, true
		}
		gap := rate * 12 / 100
		if syl%4 == 3 {
			gap = rate * 6 / 10
		}
		t += gap
		syl++
	}
	var s float64
	var c int
	for i, v := range pcm {
		if on[i] {
			s += v * v
			c++
		}
	}
	scale := math.Pow(10, -20.0/20) * 32768 / math.Sqrt(s/float64(c))
	out := make([]int16, n)
	for i, v := range pcm {
		out[i] = int16(math.Max(-32768, math.Min(32767, v*scale)))
	}
	return out
}()

func (d *voiceMic) Start(capture func([]int16), _ func([]int16)) error {
	go func() {
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		buf := make([]int16, 960)
		n := 0
		for {
			select {
			case <-d.stop:
				return
			case <-t.C:
			}
			for i := range buf {
				buf[i] = voicePCM[n%len(voicePCM)]
				n++
			}
			if capture != nil {
				capture(buf)
			}
		}
	}()
	return nil
}

func (d *voiceMic) Close() { d.once.Do(func() { close(d.stop) }) }

// TestAudioClipShots draws the audio recorder's states over the channel
// composer, light and dark at 2x: recording (the blue waveform and the
// timer), the last 10 s (red), the speedbump an outside click shows, the
// microphone error dialog, and the attached clip waiting in the composer
// (PendingAudioMessageUpload). composer-audit-clip-<state>-<mode>.png in
// COMPOSER_AUDIT_SHOTS_DIR (composer-audit-shots); skipped without it.
// fakeslack and a synthetic microphone only.
func TestAudioClipShots(t *testing.T) {
	dir := os.Getenv("COMPOSER_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("COMPOSER_AUDIT_SHOTS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	setClipRecorder(t, true)
	useToneMic(t)
	stubTyping(t)
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		for _, state := range []string{"recording", "warning", "speedbump", "micerror", "pending"} {
			t.Run(state+"-"+mode, func(t *testing.T) {
				app, _, ch := clipFake(t, map[string]any{"allow_audio_clips": true})
				oldDev, oldLimit := ClipDevice, clipTimeLimit
				t.Cleanup(func() { ClipDevice, clipTimeLimit = oldDev, oldLimit })
				ClipDevice = newVoiceMic
				switch state {
				case "warning":
					clipTimeLimit = 11 * time.Second // the last 10 s from 1 s on
				case "micerror":
					ClipDevice = func() huddle.Device { return deadMic{} }
				}
				clearDraft(ch, "")
				t.Cleanup(func() { clearDraft(ch, "") })
				const scale = 2
				w, h := 760*scale, 360*scale
				th := theme.New(dark)
				host := &clipHost{slickHost: slickHost{app: app, th: th}}
				c := New(host, ch, "")
				t.Cleanup(c.Close)
				c.Origin = image.Pt(0, 200*scale)
				if state == "pending" { // the attachment row: room for the whole box
					c.Origin = image.Pt(0, 100*scale)
				}
				var ops op.Ops
				frame := func() {
					ops.Reset()
					paint.FillShape(&ops, th.C.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
					gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
						Constraints: layout.Constraints{Max: image.Pt(w, h)}, Now: time.Now()}
					slackc.Frame(gtx)
					g := gtx
					g.Constraints.Max = image.Pt(w, h-c.Origin.Y)
					tr := op.Offset(c.Origin).Push(&ops)
					c.Layout(g)
					tr.Pop()
					host.layoutOverlays(gtx)
				}
				until := func(what string, cond func() bool) {
					t.Helper()
					deadline := time.Now().Add(15 * time.Second)
					for !cond() {
						if time.Now().After(deadline) {
							t.Fatalf("timed out waiting for %s", what)
						}
						frame()
						time.Sleep(10 * time.Millisecond)
					}
				}
				frame()
				frame()
				c.ui.btn[crAudio].Click()
				frame()
				rec := c.ClipRecorder()
				if rec == nil {
					t.Fatal("the button opened no recorder")
				}
				if state == "micerror" {
					until("the error dialog", func() bool { return len(host.open()) == 2 })
				} else {
					until("recording", func() bool { return rec.State() == vclip.Recording })
					until("2.4 s of waveform", func() bool { return rec.Elapsed() >= 2400*time.Millisecond })
				}
				switch state {
				case "warning":
					if !rec.Warning() {
						t.Fatal("no warning 8.6 s before the limit")
					}
				case "speedbump":
					c.clipPop.speedbump()
				case "pending":
					c.StopClip()
					until("the clip uploaded", func() bool {
						c.att.mu.Lock()
						defer c.att.mu.Unlock()
						return len(c.att.chips) == 1 && c.att.chips[0].prepared != nil
					})
				}
				frame()
				frame()
				img := pixeltest.Render(t, w, h, &ops)
				path := filepath.Join(dir, fmt.Sprintf("composer-audit-clip-%s-%s.png", state, mode))
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, img); err != nil {
					t.Fatal(err)
				}
				t.Logf("wrote %s", path)
			})
		}
	}
}

// forgetDraft drops ch's in-memory draft: its text and its attachments
// (attStore keeps those across composers, with the first one's host).
func forgetDraft(ch string) {
	clearDraft(ch, "")
	attStore.Lock()
	delete(attStore.m, draftKey(ch, ""))
	attStore.Unlock()
}

// c2ShotHost is the GIF test host with a real image cache (the fake's
// images; the attached files' own bytes through localimg).
type c2ShotHost struct {
	*gifTestHost
	img *imgcache.Cache
}

func (h c2ShotHost) Images() *imgcache.Cache { return h.img }

// TestComposer2Shots draws the composer-2 branch's ports, light and dark
// at 2x, into COMPOSER_AUDIT_SHOTS_DIR (the composer-audit-shots
// workflow; skipped without it): the draft's GIF tiles after a file, the
// + menu's GIF row, Edit file details and the pending file viewer, the
// snippet dialog's Title counter, share warning and conversation picker,
// a message before and after Mod+Shift+F, and the floating bar past the
// composer's right edge. Synthetic data and internal/fakeslack only.
func TestComposer2Shots(t *testing.T) {
	dir := os.Getenv("COMPOSER_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("COMPOSER_AUDIT_SHOTS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	app, fs := fakeslackApp(t)
	app.SetTeamPrefs(map[string]json.RawMessage{"allow_native_gif_picker": json.RawMessage("true")})
	images := imgcache.New(fs.Fetch, "", nil)
	stubTyping(t)
	ch := fs.ChannelIDs()[2]
	app.S.PutConv(slack.Conversation{ID: ch, Name: "design-crit", IsChannel: true, IsMember: true})
	clearDraft(ch, "")
	t.Cleanup(func() { clearDraft(ch, "") })
	const scale = 2
	save := func(t *testing.T, name string, w, h int, ops *op.Ops) {
		img := pixeltest.Render(t, w, h, ops)
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s.png", name)
	}
	frame := func(th *theme.Theme, ops *op.Ops, r *input.Router, w, h int, draw func(gtx layout.Context)) {
		ops.Reset()
		paint.FillShape(ops, th.C.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(image.Pt(w, h)), Now: time.Now()}
		if r != nil {
			gtx.Source = r.Source()
		}
		slackc.Frame(gtx)
		draw(gtx)
		if r != nil {
			r.Frame(ops)
		}
	}
	overlay := func(t *testing.T, th *theme.Theme, name string, o popups.Overlay, focus any) {
		w, h := 1100*scale, 760*scale
		var ops op.Ops
		var r input.Router
		for i := 0; i < 6; i++ {
			frame(th, &ops, &r, w, h, func(gtx layout.Context) {
				if focus != nil && i == 1 {
					gtx.Execute(key.FocusCmd{Tag: focus})
				}
				o.Layout(gtx)
			})
			time.Sleep(60 * time.Millisecond) // the image cache decodes off the frame
		}
		save(t, name, w, h, &ops)
	}
	composerShot := func(t *testing.T, th *theme.Theme, name string, c *Composer, w, h int, setup func(i int)) {
		var ops op.Ops
		var r input.Router
		for i := 0; i < 5; i++ {
			if setup != nil {
				setup(i)
			}
			time.Sleep(40 * time.Millisecond)
			frame(th, &ops, &r, w*scale, h*scale, func(gtx layout.Context) {
				gtx.Constraints = layout.Constraints{Max: image.Pt(w*scale, h*scale)}
				off := op.Offset(image.Pt(0, (h-200)*scale)).Push(gtx.Ops)
				c.Layout(gtx)
				off.Pop()
			})
		}
		save(t, name, w*scale, h*scale, &ops)
	}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		th := theme.New(dark)
		gh := &gifTestHost{ovHost: &ovHost{slickHost: &slickHost{app: app, th: th}}}
		h := c2ShotHost{gifTestHost: gh, img: images}

		t.Run("gif-tiles-"+mode, func(t *testing.T) {
			forgetDraft(ch) // no draft (files, GIFs) left by the shot before
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			c.att.Add("crit.png", imgSynthPNG(t, 120, 80))
			c.att.addGif(testGif("a").Selected(true))
			c.att.addGif(testGif("b").Selected(true))
			composerShot(t, th, "c2-gif-tiles-"+mode, c, 760, 300, nil)
		})
		t.Run("plus-menu-gif-"+mode, func(t *testing.T) {
			forgetDraft(ch) // no draft (files, GIFs) left by the shot before
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			c.att.Menu(image.Rect(40*scale, 600*scale, 68*scale, 628*scale), c.plusMenu())
			overlay(t, th, "c2-plus-menu-gif-"+mode, h.last(), nil)
		})
		t.Run("edit-file-"+mode, func(t *testing.T) {
			forgetDraft(ch) // no draft (files, GIFs) left by the shot before
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			c.att.Add("aerial.png", imgSynthPNG(t, 320, 200))
			chip := firstChip(t, c)
			d := c.att.openEditFile([]*attChip{chip}, 0, editFileOpts{entry: "media_viewer_button"})
			d.alts[0].SetText("Aerial view of a synthetic coastline")
			overlay(t, th, "c2-edit-file-"+mode, d.m, nil)
		})
		t.Run("edit-alt-text-"+mode, func(t *testing.T) {
			forgetDraft(ch) // no draft (files, GIFs) left by the shot before
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			c.att.Add("one.png", imgSynthPNG(t, 200, 200))
			c.att.Add("two.png", imgSynthPNG(t, 200, 120))
			firstChip(t, c)
			d := c.att.openEditFile(c.att.imageChips(), 0, editFileOpts{altOnly: true, submitLabel: "Send", entry: "alt_text_speedbump"})
			overlay(t, th, "c2-edit-alt-text-"+mode, d.m, &d.alts[0])
		})
		t.Run("pending-viewer-"+mode, func(t *testing.T) {
			forgetDraft(ch) // no draft (files, GIFs) left by the shot before
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			c.att.Add("crit.png", imgSynthPNG(t, 120, 80))
			chip := firstChip(t, c)
			c.att.openPreview(chip)
			overlay(t, th, "c2-pending-viewer-"+mode, h.last(), nil)
		})
		t.Run("snippet-counter-warning-"+mode, func(t *testing.T) {
			forgetDraft(ch) // no draft (files, GIFs) left by the shot before
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			d := openSnippetDialog(c, snippetSpec{text: "SELECT id, name\nFROM members\nWHERE team = 'hackclub' -- synthetic\n", ch: ch})
			d.title.SetText(strings.Repeat("long-title-", 20) + "query.sql") // 229 characters
			d.typ = "sql"
			d.ch = "C0SYNTHFAR"
			d.picked = core.Conv{ID: "C0SYNTHFAR", Name: "far-away", Kind: "channel", Preview: true}
			overlay(t, th, "c2-snippet-counter-warning-"+mode, d.m, &d.title)
		})
		t.Run("snippet-picker-"+mode, func(t *testing.T) {
			forgetDraft(ch) // no draft (files, GIFs) left by the shot before
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			d := openSnippetDialog(c, snippetSpec{text: "x", ch: ch})
			p := newConvPicker(d, image.Rect(300*scale, 640*scale, 560*scale, 676*scale))
			p.ed.SetText("de")
			p.query = "de"
			p.refilter()
			w, hh := 1100*scale, 760*scale
			var ops op.Ops
			var r input.Router
			for i := 0; i < 4; i++ {
				frame(th, &ops, &r, w, hh, func(gtx layout.Context) {
					d.m.Layout(gtx)
					p.Layout(gtx)
				})
			}
			save(t, "c2-snippet-picker-"+mode, w, hh, &ops)
		})
		t.Run("markdown-convert-"+mode, func(t *testing.T) {
			for _, after := range []bool{false, true} {
				forgetDraft(ch)
				c := New(h, ch, "")
				t.Cleanup(c.Close)
				d := NewDoc()
				d.Insert(0, "Ship *bold* and _italic_ with `code`\n- one item\n- another\n> a quote", Attr{})
				c.ed.SetDoc(d)
				name := fmt.Sprintf("c2-markdown-before-%s", mode)
				if after {
					c.ed.ConvertMarkdown()
					name = fmt.Sprintf("c2-markdown-after-%s", mode)
				}
				composerShot(t, th, name, c, 760, 320, nil)
			}
		})
	}
	// the floating bar near the window's right edge: the composer is a
	// narrow column at the right of a 1,400px window
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run("floating-bar-window-"+mode, func(t *testing.T) {
			th := theme.New(dark)
			h := winHost{ovHost: &ovHost{slickHost: &slickHost{app: app, th: th}}, w: 1000 * scale}
			forgetDraft(ch) // no draft (files, GIFs) left by the shot before
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			old := showFormatting
			formattingWrite.Lock()
			formattingWrite.pending, formattingWrite.on = 1, false
			formattingWrite.Unlock()
			t.Cleanup(func() {
				formattingWrite.Lock()
				formattingWrite.pending = 0
				formattingWrite.Unlock()
				showFormatting = old
			})
			d := NewDoc()
			d.Insert(0, "one two three four five six seven", Attr{})
			c.ed.SetDoc(d)
			c.Focus()
			cw := 420 * scale
			c.Origin = image.Pt(1000*scale-cw, 0)
			var ops op.Ops
			var r input.Router
			w, hh := 1000*scale, 260*scale
			for i := 0; i < 6; i++ {
				if i == 3 {
					c.ed.SetSelection(24, 27)
				}
				frame(th, &ops, &r, w, hh, func(gtx layout.Context) {
					gtx.Constraints = layout.Constraints{Max: image.Pt(cw, hh)}
					off := op.Offset(image.Pt(c.Origin.X, 110*scale)).Push(gtx.Ops)
					c.Layout(gtx)
					off.Pop()
				})
			}
			save(t, "c2-floating-bar-window-"+mode, w, hh, &ops)
		})
	}
}

// TestDraftsButtonShots draws the composer's bottom right as Karim's
// capture had it (1x, 900px wide, light, then dark) with "hey" typed in a
// channel holding five other drafts: the drafts button with its count
// left of the send button and the formatting tip under the box, then the
// button's menu open above it. Into COMPOSER_AUDIT_SHOTS_DIR (the
// composer-audit-shots workflow; skipped without it). Synthetic drafts on
// internal/fakeslack.
func TestDraftsButtonShots(t *testing.T) {
	dir := os.Getenv("COMPOSER_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("COMPOSER_AUDIT_SHOTS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	setOnline(t, func() (bool, time.Time) { return true, time.Time{} })
	app, _ := fakeslackApp(t)
	app.SetExperimentGroup("draft_management_in_composer", "treatment")
	ch := tChGen
	forget := func() { forgetDraft(ch); serverDraftIDs.Delete(draftKey(ch, "")) }
	forget()
	t.Cleanup(forget)
	ctx := context.Background()
	for i := 1; i <= 5; i++ {
		if _, err := dmStash(ctx, app, ch, fmt.Sprintf("synthetic stashed draft %d", i)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Millisecond)
	}
	if _, err := app.Drafts(ctx); err != nil {
		t.Fatal(err)
	}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		th := theme.New(dark)
		h := &ovHost{slickHost: &slickHost{app: app, th: th}}
		c := New(h, ch, "")
		d := NewDoc()
		d.Insert(0, "hey", Attr{})
		c.ed.SetDoc(d)
		c.ed.SetSelection(3, 3)
		const w, hh, boxH = 900, 420, 150
		var ops op.Ops
		var r input.Router
		frame := func(menu bool) {
			ops.Reset()
			paint.FillShape(&ops, th.C.Bg, clip.Rect{Max: image.Pt(w, hh)}.Op())
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: layout.Exact(image.Pt(w, hh)), Now: time.Now(), Source: r.Source()}
			slackc.Frame(gtx)
			c.Origin = image.Pt(0, hh-boxH)
			off := op.Offset(c.Origin).Push(gtx.Ops)
			g := gtx
			g.Constraints = layout.Constraints{Max: image.Pt(w, boxH)}
			c.Layout(g)
			off.Pop()
			if menu {
				for _, o := range h.overlays {
					if !o.Dismissed() {
						o.Layout(gtx)
					}
				}
			}
			r.Frame(&ops)
		}
		save := func(name string) {
			img := pixeltest.Render(t, w, hh, &ops)
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			t.Logf("wrote %s.png", name)
		}
		for range 6 { // the tip's 200ms fade-in, the drafts counted
			frame(false)
			time.Sleep(60 * time.Millisecond)
		}
		rb, _, n := dmButton(c)
		if n != 6 {
			t.Errorf("%s: the drafts button counts %d, want 6", mode, n)
		}
		save("drafts-button-" + mode + "-1x")
		dmOpenMenu(c, rb.Add(c.Origin).Add(image.Pt(0, c.top)))
		for range 3 { // menus measure, then place
			frame(true)
			time.Sleep(40 * time.Millisecond)
		}
		if m, ok := h.last().(*popups.Menu); ok {
			t.Logf("%s menu %q", mode, m.Labels())
		}
		save("drafts-menu-" + mode + "-1x")
		c.Close()
	}
}

// shotImages serves emoji images for the screenshots: the real PNG from
// Slack's public emoji CDN (static files, no cookie) when it can be
// fetched, else a yellow disc.
type shotImages struct {
	mu  sync.Mutex
	got map[string]paint.ImageOp
}

func (s *shotImages) Get(url string, px int) (paint.ImageOp, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.got == nil {
		s.got = map[string]paint.ImageOp{}
	}
	if op, ok := s.got[url]; ok {
		return op, true
	}
	var img image.Image
	cl := http.Client{Timeout: 5 * time.Second}
	if resp, err := cl.Get(url); err == nil {
		if resp.StatusCode == 200 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			img, _ = png.Decode(bytesReader(b))
		}
		resp.Body.Close()
	}
	if img == nil {
		const n = 32
		m := image.NewRGBA(image.Rect(0, 0, n, n))
		for y := 0; y < n; y++ {
			for x := 0; x < n; x++ {
				if dx, dy := x-n/2, y-n/2; dx*dx+dy*dy < n*n/4 {
					m.Set(x, y, color.NRGBA{R: 0xf5, G: 0xc0, B: 0x2a, A: 0xff})
				}
			}
		}
		img = m
	}
	op := paint.NewImageOp(img)
	s.got[url] = op
	return op, true
}

type byteReader struct {
	b []byte
	i int
}

func (r *byteReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}

func bytesReader(b []byte) io.Reader { return &byteReader{b: b} }

// TestComposerEmojiShots draws, light and dark at 2x: the message
// composer with typed, picked and pasted emoji (atoms) plus one in inline
// code (raw, slot + image); and a theme.Editor field (search box,
// plain_text_input) with emoji, tones and a ZWJ sequence. It saves
// composer-emoji-<mode>.png to EMOJI_SHOTS_DIR (the composer-emoji
// workflow) and is skipped without it.
func TestComposerEmojiShots(t *testing.T) {
	dir := os.Getenv("EMOJI_SHOTS_DIR")
	if dir == "" {
		t.Skip("EMOJI_SHOTS_DIR not set")
	}
	imgs := &shotImages{}
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		t.Run(mode, func(t *testing.T) {
			const scale = 2
			w, h := 640*scale, 150*scale
			th := theme.Bare(dark)
			th.SetShaper(theme.NewShaper())
			th.Images = imgs
			p := &th.C
			var ops op.Ops
			paint.FillShape(&ops, p.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(image.Pt(w, h))}
			at := func(x, y, cw, ch int, f func(gtx layout.Context)) {
				g := gtx
				g.Constraints = layout.Exact(image.Pt(cw*scale, ch*scale))
				st := op.Offset(image.Pt(x*scale, y*scale)).Push(gtx.Ops)
				f(g)
				st.Pop()
			}
			label := func(y int, s string) {
				at(16, y, 600, 18, func(g layout.Context) { th.Label(g, 12, theme.Regular, p.FgMuted, s) })
			}

			// 1. the message composer
			label(8, "Composer: typed 😀 👍🏽 👨‍👩‍👧‍👦 🇺🇸 ❤️, :tada: by hand, `🚀` in inline code")
			e := emojiEditor(nil)
			edType(e, "Ship it ")
			edInput(e, "😀 👍🏽 👨‍👩‍👧‍👦 🇺🇸 ❤️")
			edType(e, " :tada: then ")
			e.ToggleStyle(Code)
			edInput(e, "🚀 code")
			e.ToggleStyle(Code)
			edType(e, " done")
			st := DefaultEditorStyle(th.Shaper)
			st.Color, st.CodeColor, st.CodeBg, st.CodeBorder = p.Fg, p.CodeFg, p.CodeBg, p.CodeBorder
			st.Images = imgs.Get
			at(16, 30, 608, 40, func(g layout.Context) { e.Layout(g, st) })

			// 2. a theme.Editor field, new and old
			label(84, "Field (theme.Editor: search box, plain_text_input): typed emoji as Slack's images")
			txt := "find 🎉 party 👋🏾 in #general 🧑🏽‍💻"
			var ed widget.Editor
			ed.SingleLine = true
			ed.SetText(txt)
			at(16, 106, 608, 30, func(g layout.Context) {
				th.Editor(g, &ed, 15, p.Fg, theme.WithAlpha(p.Accent, 0x55))
			})
			img := pixeltest.Render(t, w, h, &ops)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, fmt.Sprintf("composer-emoji-%s.png", mode))
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			t.Logf("wrote %s", path)
		})
	}
}

// TestExpComposerShots draws what the exp-composer branch ported, light
// and dark at 2x, into COMPOSER_AUDIT_SHOTS_DIR (the composer-audit-shots
// workflow; skipped without it): the Custom time dialog
// (ScheduleMessageDialog), the snippet dialog, the paste-limit dialog
// with Create a Snippet, the + menu, and the composer under the
// scheduled-send context bar. Synthetic data and internal/fakeslack only.
func TestExpComposerShots(t *testing.T) {
	dir := os.Getenv("COMPOSER_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("COMPOSER_AUDIT_SHOTS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	app, fs := fakeslackApp(t)
	stubTyping(t)
	ch := fs.ChannelIDs()[2]
	app.S.PutConv(slack.Conversation{ID: ch, Name: "design-crit", IsChannel: true, IsMember: true})
	clearDraft(ch, "")
	t.Cleanup(func() { clearDraft(ch, "") })
	const scale = 2
	save := func(t *testing.T, name string, w, h int, ops *op.Ops) {
		img := pixeltest.Render(t, w, h, ops)
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s.png", name)
	}
	frame := func(th *theme.Theme, ops *op.Ops, w, h int, draw func(gtx layout.Context)) {
		ops.Reset()
		paint.FillShape(ops, th.C.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(image.Pt(w, h)), Now: time.Now()}
		slackc.Frame(gtx)
		draw(gtx)
	}
	// overlay draws o (twice: overlays settle on their second frame)
	overlay := func(t *testing.T, th *theme.Theme, name string, o popups.Overlay) {
		w, h := 1100*scale, 760*scale
		var ops op.Ops
		for i := 0; i < 3; i++ {
			frame(th, &ops, w, h, func(gtx layout.Context) { o.Layout(gtx) })
		}
		save(t, name, w, h, &ops)
	}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		th := theme.New(dark)
		h := &ovHost{slickHost: &slickHost{app: app, th: th}}
		c := New(h, ch, "")
		t.Cleanup(c.Close)

		t.Run("schedule-dialog-"+mode, func(t *testing.T) {
			p := openSchedulePicker(h, schedCustomDefault(time.Now(), nil), nil, func(time.Time) {})
			overlay(t, th, fmt.Sprintf("exp-schedule-dialog-%s", mode), p.m)
		})
		t.Run("snippet-dialog-"+mode, func(t *testing.T) {
			d := openSnippetDialog(c, snippetSpec{text: "package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n", ch: ch})
			d.title.SetText("main.go")
			d.typ = "go"
			overlay(t, th, fmt.Sprintf("exp-snippet-dialog-%s", mode), d.m)
		})
		t.Run("paste-limit-"+mode, func(t *testing.T) {
			c.pasteLimitDialog("x")
			overlay(t, th, fmt.Sprintf("exp-paste-limit-%s", mode), h.last())
		})
		t.Run("plus-menu-"+mode, func(t *testing.T) {
			c.att.Menu(image.Rect(40*scale, 600*scale, 68*scale, 628*scale), c.plusMenu())
			overlay(t, th, fmt.Sprintf("exp-plus-menu-%s", mode), h.last())
		})
	}
	// the floating formatting bar over a selection, Aa off
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run("floating-bar-"+mode, func(t *testing.T) {
			th := theme.New(dark)
			h := &ovHost{slickHost: &slickHost{app: app, th: th}}
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			old := showFormatting
			formattingWrite.Lock()
			formattingWrite.pending, formattingWrite.on = 1, false
			formattingWrite.Unlock()
			t.Cleanup(func() {
				formattingWrite.Lock()
				formattingWrite.pending = 0
				formattingWrite.Unlock()
				showFormatting = old
			})
			d := NewDoc()
			d.Insert(0, "Ship the floating formatting bar today", Attr{})
			c.ed.SetDoc(d)
			c.Focus()
			var r input.Router
			w, hh := 760*scale, 260*scale
			var ops op.Ops
			for i := 0; i < 6; i++ {
				if i == 3 {
					c.ed.SetSelection(9, 28) // "floating formatting"
				}
				frame(th, &ops, w, hh, func(gtx layout.Context) {
					gtx.Source = r.Source()
					gtx.Constraints = layout.Constraints{Max: image.Pt(w, hh)}
					off := op.Offset(image.Pt(0, 110*scale)).Push(gtx.Ops)
					c.Layout(gtx)
					off.Pop()
				})
				r.Frame(&ops)
			}
			if !c.fbar.shown {
				t.Fatal("no floating bar")
			}
			save(t, fmt.Sprintf("exp-floating-bar-%s", mode), w, hh, &ops)
		})
	}

	// the scheduled-send bar over the composer
	if _, err := app.ScheduleMessage(context.Background(), core.SendOpts{Channel: ch, Text: "later"}, time.Now().Add(26*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run("scheduled-bar-"+mode, func(t *testing.T) {
			th := theme.New(dark)
			h := &ovHost{slickHost: &slickHost{app: app, th: th}}
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			c.sbar.seen, c.sbar.init, c.sbar.lastLay = 0, true, time.Now() // opened before the schedule
			w, hh := 760*scale, 240*scale
			var ops op.Ops
			for i := 0; i < 2; i++ {
				frame(th, &ops, w, hh, func(gtx layout.Context) {
					gtx.Constraints = layout.Constraints{Max: image.Pt(w, hh)}
					c.Layout(gtx)
				})
			}
			if c.top == 0 {
				t.Fatal("no scheduled-send bar")
			}
			save(t, fmt.Sprintf("exp-scheduled-bar-%s", mode), w, hh, &ops)
		})
	}
}

// TestSpellcheckShots draws the composer's text with two misspellings,
// then right-clicks one: the underline (Chromium's wave on Windows and
// Linux, its macOS dots) and the desktop shell's menu, light and dark at
// 2x. It checks the underline inked the marker colour under each word
// and nowhere under the correct ones, and saves
// spellcheck-<mode>-<style>.png to SPELL_SHOTS_DIR when set.
func TestSpellcheckShots(t *testing.T) {
	dir := os.Getenv("SPELL_SHOTS_DIR")
	for _, dark := range []bool{false, true} {
		for _, mac := range []bool{false, true} {
			mode, style := "light", "wave"
			if dark {
				mode = "dark"
			}
			if mac {
				style = "mac"
			}
			t.Run(mode+"-"+style, func(t *testing.T) {
				prev := SpellMacStyle
				SpellMacStyle = mac
				t.Cleanup(func() { SpellMacStyle = prev })
				th := theme.New(dark)
				st := DefaultEditorStyle(theme.NewShaper())
				p := &th.C
				st.Color, st.Caret = p.Fg, p.Fg
				const sc = 2
				size := image.Pt(420, 260)
				e := newSpellEnv(t, 0, func(e *spellEnv) {
					e.scale, e.size, e.st = sc, size, st
					e.host = &keysHost{slickHost: &slickHost{th: th}}
					e.paint = func(gtx layout.Context) {
						paint.FillShape(gtx.Ops, p.Bg, clip.Rect{Max: gtx.Constraints.Max}.Op())
					}
				})
				d := NewDoc()
				d.Insert(0, "Teh quick fox jumps over the wrold", Attr{})
				e.ed.SetDoc(d)
				e.frame()
				e.settle(1200 * time.Millisecond)
				if got := e.bad(); len(got) != 2 {
					t.Fatalf("marked %q", got)
				}
				// marker pixels: clearly red (the marker colour over the
				// background, blended in linear light by Gio)
				under := func(img *image.RGBA, lo, hi int) int {
					x0, base, _, _, _ := e.ed.lay.caretInfo(lo)
					x1, _, _, _, _ := e.ed.lay.caretInfo(hi)
					n := 0
					for y := base; y < base+8*sc; y++ {
						for x := x0; x < x1; x++ {
							c := img.RGBAAt(x, y)
							if int(c.R)-int(max(c.G, c.B)) > 60 {
								n++
							}
						}
					}
					return n
				}
				// the underline, before any menu
				e.ops.Reset()
				g := e.gtx()
				e.paint(g)
				e.ed.Layout(g, e.st)
				img := pixeltest.Render(t, size.X*sc, size.Y*sc, &e.ops)
				if n := under(img, 0, 3); n < 6 {
					t.Errorf("%d marker pixels under Teh", n)
				}
				if n := under(img, 29, 34); n < 6 {
					t.Errorf("%d marker pixels under wrold", n)
				}
				if n := under(img, 4, 9); n != 0 {
					t.Errorf("%d marker pixels under quick", n)
				}
				save(t, dir, fmt.Sprintf("spellcheck-%s-%s.png", mode, style), img)

				// the menu at a right-click on "wrold"
				x, base, _, _, _ := e.ed.lay.caretInfo(31)
				pt := f32.Pt(float32(x), float32(base-4*sc))
				NotePointer(pt.Round())
				e.r.Queue(
					pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonSecondary, Position: pt},
					pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt},
				)
				e.settle(100 * time.Millisecond)
				if len(e.host.shown) == 0 {
					t.Fatal("no menu")
				}
				m := e.host.shown[len(e.host.shown)-1].(*popups.Menu)
				e.ops.Reset()
				g = e.gtx()
				e.paint(g)
				e.ed.Layout(g, e.st)
				for i := 0; i < 2; i++ { // menus measure, then place
					m.Layout(g)
				}
				img = pixeltest.Render(t, size.X*sc, size.Y*sc, &e.ops)
				save(t, dir, fmt.Sprintf("spellcheck-menu-%s-%s.png", mode, style), img)
				t.Logf("menu %q", m.Labels())
			})
		}
	}
}

func save(t *testing.T, dir, name string, img image.Image) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestW10Shots draws gap-w10's ports light and dark at 2x into
// COMPOSER_AUDIT_SHOTS_DIR (the composer-audit-shots workflow; skipped
// without it): a list typed inside a quote with the full-width markers
// and the code fence that ends a code line, the link dialog's rich text
// for a selection holding an emoji, and the @ list's offline help.
// Synthetic data and internal/fakeslack only. The native spellcheck menu
// is the OS's own and has no headless shot.
func TestW10Shots(t *testing.T) {
	dir := os.Getenv("COMPOSER_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("COMPOSER_AUDIT_SHOTS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const scale = 2
	save := func(t *testing.T, name string, w, h int, ops *op.Ops) {
		img := pixeltest.Render(t, w, h, ops)
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s.png", name)
	}
	frame := func(th *theme.Theme, ops *op.Ops, r *input.Router, w, h int, draw func(gtx layout.Context)) {
		ops.Reset()
		paint.FillShape(ops, th.C.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(image.Pt(w, h)), Now: time.Now(), Source: r.Source()}
		slackc.Frame(gtx)
		draw(gtx)
		r.Frame(ops)
	}
	app, _ := fakeslackApp(t)
	ch := "C0W10SHOT"
	t.Cleanup(func() { forgetDraft(ch) })
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		th := theme.New(dark)
		h := &ovHost{slickHost: &slickHost{app: app, th: th}}

		t.Run("quoted-list-"+mode, func(t *testing.T) {
			forgetDraft(ch)
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			e := NewEditor()
			edType(e, ">Quoted lead-in")
			edPress(e, key.NameReturn, key.ModShift)
			edType(e, "- first point")
			edPress(e, key.NameReturn, key.ModShift)
			edType(e, "second point")
			edPress(e, key.NameReturn, key.ModShift)
			edPress(e, key.NameReturn, 0) // leaves the list
			// Latin inside the full-width markers: the runner has no CJK font
			edType(e, "Full-width ＊bold＊ and ｀code｀ and ＿italic＿")
			edPress(e, key.NameReturn, key.ModShift)
			edType(e, "```code line```")
			edType(e, "after the block")
			c.ed.SetDoc(e.Doc())
			w, hh := 760, 360
			var ops op.Ops
			var r input.Router
			for i := 0; i < 5; i++ {
				time.Sleep(40 * time.Millisecond)
				frame(th, &ops, &r, w*scale, hh*scale, func(gtx layout.Context) {
					gtx.Constraints = layout.Constraints{Max: image.Pt(w*scale, hh*scale)}
					off := op.Offset(image.Pt(0, 40*scale)).Push(gtx.Ops)
					c.Layout(gtx)
					off.Pop()
				})
			}
			save(t, "w10-quoted-list-"+mode, w*scale, hh*scale, &ops)
		})

		t.Run("link-rich-"+mode, func(t *testing.T) {
			forgetDraft(ch)
			h := w10ImgHost{ovHost: h, imgs: shotCache()} // the emoji from Slack's public CDN
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			d := NewDoc()
			end := d.Insert(0, "see ", Attr{})
			end = d.InsertAtom(end, &Atom{Kind: AtomEmoji, ID: "tada", Text: ":tada:", Uni: "🎉"})
			end = d.Insert(end, " the ", Attr{})
			d.Insert(end, "docs", Attr{Style: Bold})
			c.ed.SetDoc(d)
			c.ed.SetSelection(0, c.ed.Doc().Len())
			c.openLink()
			o := h.last()
			w, hh := 1100*scale, 760*scale
			var ops op.Ops
			var r input.Router
			for i := 0; i < 8; i++ {
				frame(th, &ops, &r, w, hh, func(gtx layout.Context) { o.Layout(gtx) })
				time.Sleep(400 * time.Millisecond) // the CDN fetch and decode
			}
			save(t, "w10-link-rich-"+mode, w, hh, &ops)
		})

		t.Run("autocomplete-offline-"+mode, func(t *testing.T) {
			prev := acClientOnline
			acClientOnline = func(Host) bool { return false }
			t.Cleanup(func() { acClientOnline = prev })
			acApp, _ := acSlackApp(t)
			ac := newAutocomplete(&slickHost{app: acApp, th: th}, tChGen)
			t.Cleanup(ac.Close)
			acSettle(t, ac, "@al", func(n []string) bool { return hasName(n, "alina") })
			w, hh := 600*scale, 320*scale
			var ops op.Ops
			paint.FillShape(&ops, th.C.Bg, clip.Rect{Max: image.Pt(w, hh)}.Op())
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
				Constraints: layout.Constraints{Max: image.Pt(w-32*scale, hh-32*scale)}}
			st := op.Offset(image.Pt(16*scale, 16*scale)).Push(gtx.Ops)
			ac.Layout(gtx, 0)
			st.Pop()
			save(t, "w10-autocomplete-offline-"+mode, w, hh, &ops)
		})
	}
}

// w10ImgHost is ovHost with an image cache (the emoji in the link
// dialog's rich text).
type w10ImgHost struct {
	*ovHost
	imgs *imgcache.Cache
}

func (h w10ImgHost) Images() *imgcache.Cache { return h.imgs }

// TestW28Shots draws gap-w28's ports light and dark at 2x into
// COMPOSER_AUDIT_SHOTS_DIR (the composer-audit-shots workflow; skipped
// without it): the Mod+K coachmark over a composer with text selected
// (Windows' Ctrl chip), a code block inside a quote between a quote line
// and a plain code block, and a 520px composer whose footer folded with
// the overflow row open. Synthetic data and internal/fakeslack only.
func TestW28Shots(t *testing.T) {
	dir := os.Getenv("COMPOSER_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("COMPOSER_AUDIT_SHOTS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := shortcut.GOOS
	shortcut.GOOS = "windows" // Karim's platform: Ctrl + V
	t.Cleanup(func() { shortcut.GOOS = old })
	const scale = 2
	save := func(t *testing.T, name string, w, h int, ops *op.Ops) {
		img := pixeltest.Render(t, w, h, ops)
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s.png", name)
	}
	frame := func(th *theme.Theme, ops *op.Ops, r *input.Router, w, h int, draw func(gtx layout.Context)) {
		ops.Reset()
		paint.FillShape(ops, th.C.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(image.Pt(w, h)), Now: time.Now(), Source: r.Source()}
		slackc.Frame(gtx)
		draw(gtx)
		r.Frame(ops)
	}
	app, _ := fakeslackApp(t)
	ch := "C0W28SHOT"
	t.Cleanup(func() { forgetDraft(ch) })
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		th := theme.New(dark)

		t.Run("cmdk-coachmark-"+mode, func(t *testing.T) {
			forgetDraft(ch)
			h := &cmdKHost{ovHost: &ovHost{slickHost: &slickHost{app: app, th: th}}}
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			d := NewDoc()
			d.Insert(0, "The release notes are on the wiki", Attr{})
			c.ed.SetDoc(d)
			c.ed.SetSelection(26, 34) // "the wiki"
			c.cmdKSelected()
			w, hh := 760, 360
			var ops op.Ops
			var r input.Router
			for i := 0; i < 5; i++ {
				time.Sleep(40 * time.Millisecond)
				frame(th, &ops, &r, w*scale, hh*scale, func(gtx layout.Context) {
					top := (hh - 130) * scale
					c.Origin = image.Pt(0, top)
					off := op.Offset(image.Pt(0, top)).Push(gtx.Ops)
					g := gtx
					g.Constraints = layout.Constraints{Max: image.Pt(w*scale, 130*scale)}
					c.Layout(g)
					off.Pop()
					for _, o := range h.overlays {
						if !o.Dismissed() {
							o.Layout(gtx)
						}
					}
				})
			}
			save(t, "w28-cmdk-coachmark-"+mode, w*scale, hh*scale, &ops)
		})

		t.Run("quoted-code-"+mode, func(t *testing.T) {
			forgetDraft(ch)
			h := &ovHost{slickHost: &slickHost{app: app, th: th}}
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			e := NewEditor()
			edType(e, ">")
			edType(e, "Run it like this:")
			edPress(e, key.NameReturn, key.ModShift)
			edType(e, "```")
			edType(e, "go test ./internal/ui/composer")
			edPress(e, key.NameReturn, key.ModShift)
			edType(e, "go vet ./...")
			edPress(e, key.NameReturn, key.ModShift)
			edPress(e, key.NameReturn, key.ModShift) // code exit
			edType(e, "```")
			edType(e, "plain code")
			c.ed.SetDoc(e.Doc())
			w, hh := 760, 380
			var ops op.Ops
			var r input.Router
			for i := 0; i < 5; i++ {
				time.Sleep(40 * time.Millisecond)
				frame(th, &ops, &r, w*scale, hh*scale, func(gtx layout.Context) {
					gtx.Constraints = layout.Constraints{Max: image.Pt(w*scale, hh*scale)}
					off := op.Offset(image.Pt(0, 20*scale)).Push(gtx.Ops)
					c.Layout(gtx)
					off.Pop()
				})
			}
			save(t, "w28-quoted-code-"+mode, w*scale, hh*scale, &ops)
		})

		t.Run("narrow-footer-"+mode, func(t *testing.T) {
			forgetDraft(ch)
			h := &ovHost{slickHost: &slickHost{app: app, th: th}}
			c := New(h, ch, "")
			t.Cleanup(c.Close)
			d := NewDoc()
			d.Insert(0, "A narrow composer", Attr{})
			c.ed.SetDoc(d)
			w, hh := 260, 220 // a 220px composer box: the toolbar is 114px, narrower than its 137px of buttons
			var ops op.Ops
			var r input.Router
			for i := 0; i < 6; i++ {
				if i == 2 {
					c.ui.more.open = true
				}
				time.Sleep(40 * time.Millisecond)
				frame(th, &ops, &r, w*scale, hh*scale, func(gtx layout.Context) {
					top := 80 * scale
					c.Origin = image.Pt(0, top)
					off := op.Offset(image.Pt(0, top)).Push(gtx.Ops)
					g := gtx
					g.Constraints = layout.Constraints{Max: image.Pt(w*scale, (hh-80)*scale)}
					c.Layout(g)
					off.Pop()
				})
			}
			if !c.ui.f.fold {
				t.Errorf("not folded (toolbar %d)", c.ui.f.eq)
			}
			save(t, "w28-narrow-footer-"+mode, w*scale, hh*scale, &ops)
		})
	}
}
