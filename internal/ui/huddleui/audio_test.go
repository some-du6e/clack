package huddleui

import (
	"context"
	"encoding/json"
	"image"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/huddle"
	"github.com/some-du6e/clack/internal/huddle/avperm"
	"github.com/some-du6e/clack/internal/huddle/bgblur"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

func TestHuddleAudioVideo(t *testing.T) {
	t.Run("HuddleBlurPref", testHuddleBlurPref)
	t.Run("HuddleJoinPrefs", testHuddleJoinPrefs)
}

// fxHost is avHost with the device's camera background effect.
type fxHost struct {
	avHost
	fx huddle.VideoEffect
}

func (h *fxHost) HuddleVideoEffect() huddle.VideoEffect { return h.fx }

// personCamera sends bgblur's synthetic person, a still webcam picture.
type personCamera struct {
	f    *bgblur.Frame
	stop chan struct{}
	once sync.Once
}

func newPersonCamera(w, h int) *personCamera {
	img, _ := bgblur.SyntheticPerson(w, h)
	return &personCamera{f: bgblur.FrameFromRGBA(img), stop: make(chan struct{})}
}

func (c *personCamera) Start(onFrame func(*huddle.CameraFrame)) error {
	go func() {
		t := time.NewTicker(time.Second / 15)
		defer t.Stop()
		for {
			select {
			case <-c.stop:
				return
			case <-t.C:
			}
			onFrame(&huddle.CameraFrame{W: c.f.W, H: c.f.H, Y: append([]byte(nil), c.f.Y...), UV: append([]byte(nil), c.f.UV...),
				YStride: c.f.YStride, UVStride: c.f.UVStride, At: time.Now()})
		}
	}()
	return nil
}

func (c *personCamera) Close() { c.once.Do(func() { close(c.stop) }) }

// "Blur your video background…" (the device's prefs.video.effect) reaches
// the session's options, the live session and the open join preview.
func testHuddleBlurPref(t *testing.T) {
	e := newShotEnv(t, false)
	h := &fxHost{avHost: avHost{hcHost: *e.h, agc: true}, fx: huddle.VideoEffectBlur}
	e.c.h = h
	if o := e.c.options(e.h.app); o.VideoEffect != huddle.VideoEffectBlur {
		t.Fatalf("options VideoEffect %q, want blur", o.VideoEffect)
	}
	s := avJoin(t, e)
	e.c.SetVideoEffect(huddle.VideoEffectNone)
	if s.VideoEffect() != huddle.VideoEffectNone {
		t.Fatalf("live session effect %q after turning blur off", s.VideoEffect())
	}
	e.c.SetVideoEffect(huddle.VideoEffectBlur)
	if s.VideoEffect() != huddle.VideoEffectBlur {
		t.Fatalf("live session effect %q after turning blur on", s.VideoEffect())
	}
	// the join preview window follows on its next frame
	w := &previewWindow{c: e.c, fx: huddle.VideoEffectNone}
	w.p = huddle.StartPreview(huddle.Options{Device: huddle.NewToneDevice(440)}, false)
	defer w.p.Close()
	e.c.mu.Lock()
	e.c.pwin = w
	e.c.mu.Unlock()
	e.c.SetVideoEffect(huddle.VideoEffectBlur)
	w.view()
	if w.p.VideoEffect() != huddle.VideoEffectBlur {
		t.Fatalf("join preview effect %q", w.p.VideoEffect())
	}
	e.c.mu.Lock()
	e.c.pwin = nil
	e.c.mu.Unlock()
}

// TestHuddleShotsBlur: the join preview's self view of a synthetic person,
// without and with the blur (blur-self-preview-{off,on}-{light,dark}).
func TestHuddleShotsBlur(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		e := newShotEnv(t, dark)
		c := e.c
		th := theme.New(dark)
		var cl previewClicks
		frames := map[string]*image.RGBA{}
		shots := map[string]*image.RGBA{}
		for _, fx := range []huddle.VideoEffect{huddle.VideoEffectNone, huddle.VideoEffectBlur} {
			cam := newPersonCamera(640, 360)
			p := huddle.StartPreview(huddle.Options{Device: huddle.NewToneDevice(440), VideoEffect: fx,
				OpenCamera: func(func(string, ...any)) (huddle.Camera, error) { return cam, nil }}, true)
			var f huddle.VideoFrame
			for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if f = p.Frame(); f.Img != nil && f.Seq >= 3 {
					break
				}
			}
			p.Close()
			if f.Img == nil {
				t.Fatalf("%s: no preview frame with effect %q", mode, fx)
			}
			name := "off"
			if fx == huddle.VideoEffectBlur {
				name = "on"
			}
			frames[name] = f.Img
			v := previewView{Self: huddle.FakeSelfUser, MicOn: true, CamOn: true, Frame: f.Img, FrameSeq: f.Seq,
				Labels: [3]string{"MacBook Pro Microphone", "MacBook Pro Speakers", "FaceTime HD Camera"}}
			v.Title, v.Avatars, v.JoinLabel = c.previewTitle(hcChannel)
			var vid videoOps // its own: the image cache is keyed by frame seq, which both previews share
			shots[name] = render(t, "blur-self-preview-"+name+"-"+mode, previewW, previewH, func(gtx C) {
				layoutPreview(gtx, th, c, v, &cl, &vid)
			})
		}
		// the window shows it: thousands of pixels of the video differ
		diff := 0
		for i := 0; i+3 < len(shots["on"].Pix) && i+3 < len(shots["off"].Pix); i += 4 {
			d := 0
			for k := 0; k < 3; k++ {
				v := int(shots["on"].Pix[i+k]) - int(shots["off"].Pix[i+k])
				d += max(v, -v)
			}
			if d > 24 {
				diff++
			}
		}
		if diff < 5000 {
			t.Errorf("%s: the blurred and plain previews differ in only %d px", mode, diff)
		}
		// the frames themselves: the face is the camera's, the shelf isn't
		off, on := frames["off"], frames["on"]
		w, h := off.Rect.Dx(), off.Rect.Dy()
		block := func(x, y int) (d int) {
			for dy := 0; dy < 8; dy++ {
				for dx := 0; dx < 8; dx++ {
					i := (y+dy)*off.Stride + 4*(x+dx)
					for k := 0; k < 3; k++ {
						v := int(off.Pix[i+k]) - int(on.Pix[i+k])
						d += max(v, -v)
					}
				}
			}
			return
		}
		face, shelf := block(w/2-4, h*44/100), block(w*12/100, h*55/100) // mirrored: the shelf is on the left
		if face > 40 || shelf < 300 {
			t.Errorf("%s: face changed by %d, shelf by %d", mode, face, shelf)
		}
	}
}

// overlayHost is a popups.Host that keeps what ShowOverlay got.
type overlayHost struct {
	hcHost
	shown []popups.Overlay
}

func (h *overlayHost) ShowOverlay(o popups.Overlay)              { h.shown = append(h.shown, o) }
func (h *overlayHost) OpenEmojiPicker(image.Point, func(string)) {}
func (h *overlayHost) OpenProfile(image.Point, string)           {}
func (h *overlayHost) OpenMessageMenu(image.Point, core.Message) {}
func (h *overlayHost) OpenLightbox(richtext.Image, core.Message) {}
func (h *overlayHost) CloseSecondary()                           {}

func setPrefs(app *core.App, kv map[string]any) {
	raw := map[string]json.RawMessage{}
	for k, v := range kv {
		b, _ := json.Marshal(v)
		raw[k] = b
	}
	app.S.SetRawPrefs(raw)
}

// Audio & video > "Automatically turn on captions when you’re in a huddle"
// (huddles_cc_by_default) starts the session with captions shown; "Send a
// warning if you’re starting a huddle in a channel with more than 150
// members" (huddles_show_shouty_rooster) asks before starting one there.
func testHuddleJoinPrefs(t *testing.T) {
	e := newShotEnv(t, false)
	app := e.h.app
	setPrefs(app, map[string]any{"huddles_cc_by_default": true})
	if !e.c.options(app).Captions {
		t.Fatal("huddles_cc_by_default didn't turn captions on")
	}
	setPrefs(app, map[string]any{"huddles_cc_by_default": false})
	if e.c.options(app).Captions {
		t.Fatal("captions on with huddles_cc_by_default off")
	}

	oh := &overlayHost{hcHost: *e.h}
	e.c.h = oh
	app.S.PutConv(slack.Conversation{ID: "C0BIG", Name: "announcements", IsChannel: true, IsMember: true, NumMembers: 151})
	ran := false
	if !e.c.shoutyRooster("C0BIG", func() { ran = true }) || len(oh.shown) != 1 || ran {
		t.Fatalf("no warning starting a huddle in a 151-member channel (shown %d)", len(oh.shown))
	}
	oh.shown[0].(*popups.Modal).PressDefault()
	if !ran {
		t.Fatal("OK didn't start the huddle")
	}
	if e.c.shoutyRooster(hcChannel, func() {}) {
		t.Fatal("warned in a 2-member channel")
	}
	setPrefs(app, map[string]any{"huddles_show_shouty_rooster": false})
	if e.c.shoutyRooster("C0BIG", func() {}) {
		t.Fatal("warned with huddles_show_shouty_rooster off")
	}
}

// speakerIconAt is the Test Speaker row's icon at `at` after the clicks
// (offsets from one start), and whether it jiggles.
func speakerIconAt(c *Controller, clicks []time.Duration, at time.Duration) (string, bool) {
	c.spk.mu.Lock()
	c.spk.start, c.spk.click = time.Time{}, time.Time{}
	c.spk.mu.Unlock()
	t0 := time.Unix(1_000_000, 0)
	for _, d := range clicks {
		c.spk.clicked(t0.Add(d))
	}
	name, jiggle, _ := c.spk.icon(t0.Add(at))
	return name, jiggle
}

// testAudioRows is the huddle window's Audio settings menu.
func testAudioRows(c *Controller, s *huddle.Session) []popups.MenuItem {
	return c.audioMenu(s, c.h.Theme(), false)
}

// testSpeakerRow is the menu's Test Speaker row, in the huddle window or
// the bottom bar.
func testSpeakerRow(c *Controller, s *huddle.Session, inBar bool) popups.MenuItem {
	for _, it := range c.audioMenu(s, c.h.Theme(), inBar) {
		if it.Key == "test-audio" {
			return it
		}
	}
	return popups.MenuItem{}
}

// Karim, α.112: "test speaker feels wonky". Slack's Test Speaker
// (testspeaker.go: ifMn useTestSpeakerMenuItem, Ofe8, cfKp) checked here:
// its icon, the menus it leaves open, the music it plays beside, and the
// output a Speaker pick plays it on.

func TestTestSpeakerIconLikeSlack(t *testing.T) {
	uipref.Reset() // Allow animations on, Slack's default
	t.Cleanup(uipref.Reset)
	e := newShotEnv(t, false)
	ms := time.Millisecond
	once := []time.Duration{0}
	for _, c := range []struct {
		at     time.Duration
		icon   string
		jiggle bool
	}{
		{0, "sound-filled", true}, {249 * ms, "sound-filled", true},
		{250 * ms, "sound-medium-filled", true}, {500 * ms, "sound-filled", true},
		{750 * ms, "sound-down-filled", true}, {1000 * ms, "sound-medium-filled", true},
		{1249 * ms, "sound-medium-filled", true}, {1250 * ms, "sound", false}, {3 * time.Second, "sound", false},
	} {
		if got, jig := speakerIconAt(e.c, once, c.at); got != c.icon || jig != c.jiggle {
			t.Errorf("%v after the click: %s (jiggling %v), Slack's %s (jiggling %v)", c.at, got, jig, c.icon, c.jiggle)
		}
	}
	// a second click while it runs: sound-filled until the next step, and
	// the count isn't restarted
	twice := []time.Duration{0, 800 * ms}
	for _, c := range []struct {
		at   time.Duration
		icon string
	}{{900 * ms, "sound-filled"}, {1000 * ms, "sound-medium-filled"}, {1250 * ms, "sound"}} {
		if got, _ := speakerIconAt(e.c, twice, c.at); got != c.icon {
			t.Errorf("clicked again at 800 ms: at %v %s, Slack's %s", c.at, got, c.icon)
		}
	}
	// Allow animations off: nothing changes
	uipref.Set(store.Prefs{NoAnimations: true})
	if got, jig := speakerIconAt(e.c, once, 100*ms); got != "sound" || jig {
		t.Errorf("animations off: %s (jiggling %v), want sound, still", got, jig)
	}
	uipref.Reset()

	// the row: "Test Speaker"; the bottom bar's popover closes on it, the
	// huddle window's devices menu stays open
	s := avJoin(t, e)
	if r := testSpeakerRow(e.c, s, false); r.Label != "Test Speaker" || !r.KeepOpen {
		t.Errorf("in the huddle window: %q, stays open %v; want Test Speaker, open", r.Label, r.KeepOpen)
	}
	if r := testSpeakerRow(e.c, s, true); r.KeepOpen {
		t.Error("in the bottom bar the menu stays open after Test Speaker; Slack's popover closes on any pick")
	}
}

// TestTestSpeakerKeepsTheMusic: the test sound plays beside the lounge
// music (each of Slack's sounds is its own <audio> element), not in its
// place.
func TestTestSpeakerKeepsTheMusic(t *testing.T) {
	installAVHooks(t) // every sound: one second, looped or not
	e := newShotEnv(t, false)
	setPrefs(e.h.app, map[string]any{"huddles_play_music_when_last": true, "huddles_play_music_timeout": 1})
	s := avJoin(t, e)
	e.c.sessionStarted(s)
	alone := huddle.State{Phase: huddle.Connected, Participants: []huddle.Participant{{UserID: huddle.FakeSelfUser, Self: true}}}
	e.c.musicTick(s, alone)
	avWaitFor(t, "the lounge music", func() bool { return e.c.MusicPlaying() && s.LocalPlaying() })
	r := testSpeakerRow(e.c, s, false)
	if r.Do == nil {
		t.Fatal("no Test Speaker row")
	}
	r.Do()
	time.Sleep(1600 * time.Millisecond) // the test sound has played out
	if !e.c.MusicPlaying() || !s.LocalPlaying() {
		t.Fatalf("after Test Speaker the lounge music has stopped (playing %v, its sound %v)", e.c.MusicPlaying(), s.LocalPlaying())
	}
}

const testSoundLevel = 20000

// fakeOutput is a sound card output that takes 100 ms to open (a WASAPI
// or Core Audio open does) and counts the samples it played of the test
// sound: the fake Chime's tone (0.25 of full scale) never gets past 11000,
// the test sound (testSoundLevel) always does.
type fakeOutput struct {
	name  string
	heard atomic.Int64
	stop  chan struct{}
	once  sync.Once
}

func (d *fakeOutput) Start(capture func([]int16), playback func([]int16)) error {
	time.Sleep(100 * time.Millisecond)
	go func() {
		tk := time.NewTicker(10 * time.Millisecond)
		defer tk.Stop()
		buf := make([]int16, 960)
		mic := make([]int16, 480)
		for {
			select {
			case <-d.stop:
				return
			case <-tk.C:
			}
			if capture != nil {
				capture(mic)
			}
			if playback != nil {
				playback(buf)
				for _, v := range buf {
					if v > 11000 {
						d.heard.Add(1)
					}
				}
			}
		}
	}()
	return nil
}

func (d *fakeOutput) Close() { d.once.Do(func() { close(d.stop) }) }

// TestSpeakerPickPlaysOnTheNewOutput: picking a Speaker saves it, reopens
// the speakers on it and plays the test sound there, not on the output you
// left (useAudioOutSettingsMenuItems: the sound plays on the preferred
// sink, once it's the new one). The old output plays the huddle until the
// new one is swapped in, then goes quiet (huddle.TestOverlappingSpeakerPicks),
// so what it played before the test sound began (the room's tone, which
// can pass testSoundLevel's threshold at its peaks) doesn't count.
func TestSpeakerPickPlaysOnTheNewOutput(t *testing.T) {
	oldList, oldLoad := listAudioDevices, loadMusic
	var firstOut atomic.Pointer[fakeOutput]
	var soundAt atomic.Int64 // the old output's loud samples when the test sound was asked for
	soundAt.Store(-1)
	listAudioDevices = func(capture bool) ([]huddle.AudioDevice, error) {
		if capture {
			return []huddle.AudioDevice{{ID: "m1", Name: "Microphone", Default: true}}, nil
		}
		return []huddle.AudioDevice{{ID: "o1", Name: "Speakers", Default: true}, {ID: "o2", Name: "Headphones"}}, nil
	}
	loadMusic = func(string) ([]int16, error) { // half a second the outputs can tell from the huddle's tone
		if f := firstOut.Load(); f != nil {
			soundAt.CompareAndSwap(-1, f.heard.Load())
		}
		pcm := make([]int16, 48000)
		for i := range pcm {
			pcm[i] = testSoundLevel
		}
		return pcm, nil
	}
	t.Cleanup(func() { listAudioDevices, loadMusic = oldList, oldLoad; huddle.SelectAudioDevices("", "") })
	huddle.SelectAudioDevices("", "")

	var mu sync.Mutex
	outs := map[string]*fakeOutput{}
	open := func(func(string, ...any)) (huddle.Device, error) {
		_, out := huddle.SelectedAudioDevices()
		d := &fakeOutput{name: out, stop: make(chan struct{})}
		mu.Lock()
		if outs[out] == nil { // the speakers' (the microphone's opens after them, on the same id)
			outs[out] = d
		}
		mu.Unlock()
		return d, nil
	}
	granted := func() <-chan avperm.Status {
		ch := make(chan avperm.Status, 1)
		ch <- avperm.Authorized
		return ch
	}
	e := newShotEnv(t, false)
	fk := huddle.NewFake(nil, t.Errorf)
	t.Cleanup(fk.Close)
	fk.SoloRoom() // no one else (the fake's mix still carries its tone)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := huddle.Join(ctx, huddle.Options{Client: fk.Caller(), SelfID: huddle.FakeSelfUser, MicAccess: granted, OpenAudio: open,
		Logf: t.Logf, OnChange: func() {}}, hcChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Leave)
	e.c.mu.Lock()
	e.c.s = s
	e.c.mu.Unlock()
	waitState(t, s, "connected", func(st huddle.State) bool { return st.Phase == huddle.Connected })
	mu.Lock()
	first := outs[""]
	mu.Unlock()
	if first == nil {
		t.Fatal("the speakers didn't open")
	}
	firstOut.Store(first)

	// Speaker › Headphones
	var pick func()
	for _, it := range testAudioRows(e.c, s) {
		if it.Key == "av-speaker-device-menu-item_Headphones" {
			pick = it.Do
		}
	}
	if pick == nil {
		t.Fatal("no Headphones row")
	}
	pick()
	time.Sleep(900 * time.Millisecond)
	mu.Lock()
	head := outs["o2"]
	mu.Unlock()
	if head == nil {
		t.Fatal("the speakers didn't reopen on Headphones")
	}
	at := soundAt.Load()
	if at < 0 {
		t.Fatal("the test sound never played")
	}
	if n := first.heard.Load() - at; n > 0 {
		t.Errorf("the test sound played %d samples on the Speakers you switched away from", n)
	}
	t.Logf("the Speakers played %d loud samples of the huddle before the test sound began", at)
	if n := head.heard.Load(); n < 20000 {
		t.Errorf("the Headphones played %d samples of the test sound, want it all (48000)", n)
	}
}
