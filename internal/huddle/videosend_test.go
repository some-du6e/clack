package huddle

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/huddle/avperm"
	"github.com/some-du6e/clack/internal/huddle/bgblur"
)

// firstVideoDirection is the direction attribute of the offer's first
// video m-section (the camera's).
func firstVideoDirection(sdp string) (dir string, ssrc bool) {
	i := strings.Index(sdp, "m=video")
	if i < 0 {
		return "", false
	}
	sec := sdp[i+1:]
	if j := strings.Index(sec, "\nm="); j >= 0 {
		sec = sec[:j]
	}
	for _, d := range []string{"sendrecv", "recvonly", "sendonly", "inactive"} {
		if strings.Contains(sec, "a="+d) {
			dir = d
		}
	}
	return dir, strings.Contains(sec, "a=ssrc:")
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool, info func() string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %s", what, info())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestFakeCamera turns the test camera on against the fake Chime, checks
// SUBSCRIBE and the SDP advertise it the way the Chime SDK does, that H.264
// arrives and decodes at the fake, that a PLI gets a keyframe, that your
// tile is marked and previewed (mirrored), then turns it off and on again.
func TestFakeCamera(t *testing.T) {
	clip, err := os.ReadFile("testdata/testsrc-320x180.h264")
	if err != nil {
		t.Fatal(err)
	}
	fk := NewFake(clip, t.Errorf)
	defer fk.Close()
	f := fk.f
	f.cam.dropFirst.Store(true)  // the first keyframe lost (TestFakeScreenShare): the fake asks for another
	f.cam.dropPLIKey.Store(true) // and the one answering its PLI: it asks again
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Join(ctx, Options{
		Client: fk.Caller(), SelfID: fakeSelf, Device: NewToneDevice(440), Logf: t.Logf,
		OpenCamera: func(func(string, ...any)) (Camera, error) { return NewTestCamera(320, 180, 15), nil },
	}, "C0TEST")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Leave()
	waitFor(t, 15*time.Second, "media", func() bool { return s.State().Phase == Connected && f.subs.Load() >= 2 },
		func() string { return s.State().Phase.String() })
	if dir, _ := firstVideoDirection(f.lastSub().SDP); dir != "recvonly" {
		t.Errorf("camera m-section before SetCamera: %q, want recvonly", dir)
	}
	subsBefore := f.subs.Load()

	s.SetCamera(true)
	if st := s.State().Camera.State; st != CameraStarting && st != CameraOn {
		t.Errorf("right after SetCamera(true): %s", st)
	}
	c := &f.cam
	info := func() string {
		return s.State().Camera.State.String() + "; fake got " + itoa64(c.pkts.Load()) + " packets, " + itoa64(c.frames.Load()) +
			" pictures (" + itoa64(c.undecodable.Load()) + " undecodable, " + itoa64(c.keyReqs.Load()) + " keyframe requests), " + itoa64(c.keys.Load()) + " keyframes (" + itoa64(c.keysPLI.Load()) + " after PLI); " + s.Stats()
	}
	waitFor(t, 20*time.Second, "camera video at the fake", func() bool {
		return s.State().Camera.State == CameraOn && c.frames.Load() >= 10 && c.keysPLI.Load() >= 1
	}, info)
	t.Logf("on: %s", info())
	if w, h := c.w.Load(), c.h.Load(); w != 320 || h != 180 {
		t.Errorf("fake decoded %dx%d, want 320x180", w, h)
	}
	if m, _ := c.mime.Load().(string); !strings.EqualFold(m, "video/H264") {
		t.Errorf("camera codec %q", m)
	}
	sub := f.lastSub()
	if f.subs.Load() <= subsBefore || sub.Duplex != streamDuplex {
		t.Errorf("SUBSCRIBE duplex %d (want DUPLEX=3)", sub.Duplex)
	}
	if len(sub.Video) != 1 {
		t.Fatalf("SUBSCRIBE video send streams: %+v", sub.Video)
	}
	if v := sub.Video[0]; v.StreamID != 2 || v.GroupID != 2 || v.TrackLabel != "AmazonChimeExpressVideo" || v.AttendeeID != fakeSelfAtt ||
		v.MediaType != mediaVideo || v.Framerate != 15 || v.MaxBitrateKbps != 1500 {
		t.Errorf("SUBSCRIBE video stream: %+v", v)
	}
	if dir, ssrc := firstVideoDirection(sub.SDP); dir != "sendrecv" || !ssrc {
		t.Errorf("camera m-section while on: %q (ssrc lines %v), want sendrecv with an ssrc", dir, ssrc)
	}

	// you: marked as on camera, a mirrored preview, no subscription to yourself
	st := s.State()
	if len(st.Participants) == 0 || !st.Participants[0].Self || !st.Participants[0].Camera {
		t.Errorf("self participant: %+v", st.Participants)
	}
	for _, v := range st.Videos {
		if v.AttendeeID == fakeSelfAtt {
			t.Errorf("subscribed to your own camera: %+v", v)
		}
	}
	var pv VideoFrame
	waitFor(t, 5*time.Second, "self preview", func() bool { pv = s.Frame(SelfVideoKey); return pv.Img != nil && pv.Seq > 1 }, info)
	if b := pv.Img.Bounds(); b.Dx() != 320 || b.Dy() != 180 {
		t.Errorf("preview %v", b)
	}
	// the pattern's white bar is on the left, black on the right: mirrored
	l, r := pv.Img.RGBAAt(2, 30), pv.Img.RGBAAt(317, 30)
	if l.R > 40 || r.R < 220 {
		t.Errorf("preview not mirrored: left %v, right %v", l, r)
	}

	// off: recvonly again, RX, no video stream; the packets stop
	s.SetCamera(false)
	waitFor(t, 10*time.Second, "camera off", func() bool {
		sub := f.lastSub()
		return s.State().Camera.State == CameraOff && sub.Duplex == streamRX && len(sub.Video) == 0
	}, info)
	if dir, _ := firstVideoDirection(f.lastSub().SDP); dir != "recvonly" {
		t.Errorf("camera m-section after SetCamera(false): %q, want recvonly", dir)
	}
	if st := s.State(); st.Participants[0].Camera {
		t.Error("still marked on camera")
	}
	time.Sleep(300 * time.Millisecond)
	n := c.pkts.Load()
	time.Sleep(700 * time.Millisecond)
	if d := c.pkts.Load() - n; d > 0 {
		t.Errorf("%d camera packets after turning it off", d)
	}
	if pv := s.Frame(SelfVideoKey); pv.Img != nil {
		t.Error("preview still showing after the camera went off")
	}

	// and on again (a new sender on the same m-section)
	before := c.frames.Load()
	s.SetCamera(true)
	waitFor(t, 15*time.Second, "camera on again", func() bool {
		return s.State().Camera.State == CameraOn && c.frames.Load() >= before+10 && f.lastSub().Duplex == streamDuplex
	}, info)
	if got := countVideoSections(f.lastSub().SDP); got != 2 {
		t.Errorf("%d video m-sections after camera on/off/on, want 2 (camera + share)", got)
	}
}

func countVideoSections(sdp string) int { return strings.Count(sdp, "m=video") }

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

// TestCameraUnsupported: without a backend (and no test camera) the
// camera reports unsupported instead of failing silently.
func TestCameraUnsupported(t *testing.T) {
	if openDefaultCamera != nil || testCamEnv() {
		t.Skip("this build has a camera backend")
	}
	clip, err := os.ReadFile("testdata/testsrc-320x180.h264")
	if err != nil {
		t.Fatal(err)
	}
	fk := NewFake(clip, t.Errorf)
	defer fk.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Join(ctx, Options{Client: fk.Caller(), SelfID: fakeSelf, Device: NewToneDevice(440), Logf: t.Logf}, "C0TEST")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Leave()
	s.SetCamera(true)
	waitFor(t, 5*time.Second, "unsupported", func() bool { return s.State().Camera.State == CameraUnsupported },
		func() string { return s.State().Camera.State.String() })
	if CameraSupported() {
		t.Error("CameraSupported() with no backend")
	}
}

// Nothing logs through Options.Logf once Leave has returned: pion runs
// OnConnectionStateChange on its own goroutine, and its "peer connection
// closed" used to reach a test's t.Logf after the test ended (a panic:
// TestCameraUnsupported, TestHuddleShotsTiles).
func TestNoLogAfterLeave(t *testing.T) {
	clip, err := os.ReadFile("testdata/testsrc-320x180.h264")
	if err != nil {
		t.Fatal(err)
	}
	fk := NewFake(clip, t.Errorf)
	defer fk.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var left atomic.Bool
	var late atomic.Value
	logf := func(format string, args ...any) {
		if left.Load() {
			late.Store(fmt.Sprintf(format, args...))
			return
		}
		t.Logf(format, args...)
	}
	s, err := Join(ctx, Options{Client: fk.Caller(), SelfID: fakeSelf, Device: NewToneDevice(440), Logf: logf}, "C0TEST")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "connected", func() bool { return s.State().Phase == Connected },
		func() string { return s.State().Phase.String() })
	s.Leave()
	left.Store(true)
	s.logf("huddle: peer connection %s", "closed") // what a late pion callback does
	time.Sleep(200 * time.Millisecond)             // and anything else still winding down
	if v := late.Load(); v != nil {
		t.Errorf("logged after Leave returned: %q", v)
	}
}

// stillCamera sends one picture over and over, like a webcam pointed at
// someone sitting still. After each frame comes back from the session (on
// the camera goroutine, so without racing the self view's buffers) it
// records how much the background and the face changed.
type stillCamera struct {
	f        *bgblur.Frame
	fps      int
	stop     chan struct{}
	once     sync.Once
	bg, face atomic.Int64
	n        atomic.Int64
}

func newStillCamera(w, h int) *stillCamera {
	img, _ := bgblur.SyntheticPerson(w, h)
	return &stillCamera{f: bgblur.FrameFromRGBA(img), fps: 15, stop: make(chan struct{})}
}

func (c *stillCamera) frame() *CameraFrame {
	return &CameraFrame{W: c.f.W, H: c.f.H, Y: append([]byte(nil), c.f.Y...), UV: append([]byte(nil), c.f.UV...),
		YStride: c.f.YStride, UVStride: c.f.UVStride, At: time.Now()}
}

func (c *stillCamera) Start(onFrame func(*CameraFrame)) error {
	go func() {
		t := time.NewTicker(time.Second / time.Duration(c.fps))
		defer t.Stop()
		for {
			select {
			case <-c.stop:
				return
			case <-t.C:
			}
			fr := c.frame()
			onFrame(fr)
			bg, face := c.changed(fr)
			c.bg.Store(int64(bg))
			c.face.Store(int64(face))
			c.n.Add(1)
		}
	}()
	return nil
}

// changed sums |ΔY| over 8×8 blocks of the shelf (right of the person)
// and of the face, between fr and the camera's picture.
func (c *stillCamera) changed(fr *CameraFrame) (bg, face int) {
	w, h := c.f.W, c.f.H
	block := func(x, y int) (d int) {
		for dy := 0; dy < 8; dy++ {
			for dx := 0; dx < 8; dx++ {
				i := (y+dy)*c.f.YStride + x + dx
				v := int(fr.Y[i]) - int(c.f.Y[i])
				d += max(v, -v)
			}
		}
		return
	}
	for _, p := range [][2]int{{w * 86 / 100, h * 30 / 100}, {w * 80 / 100, h * 55 / 100}, {w * 90 / 100, h * 80 / 100}} {
		bg += block(p[0], p[1])
	}
	return bg, block(w/2-4, h*44/100)
}

// blurred: the last frame's background changed and its face didn't.
func (c *stillCamera) blurred() bool { return c.bg.Load() > 150 && c.face.Load() < 20 }
func (c *stillCamera) plain() bool   { return c.n.Load() > 0 && c.bg.Load() == 0 && c.face.Load() == 0 }
func (c *stillCamera) info() string  { return itoa64(c.bg.Load()) + " / " + itoa64(c.face.Load()) }

func (c *stillCamera) Close() { c.once.Do(func() { close(c.stop) }) }

// TestVideoEffectToggle: with "blur" the camera frames are blurred before
// the self view and the encoder; switching it off mid-huddle stops it and
// frees the model, switching it back on resumes. Fake Chime only.
func TestVideoEffectToggle(t *testing.T) {
	fk := NewFake(nil, t.Errorf)
	defer fk.Close()
	cam := newStillCamera(320, 180)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Join(ctx, Options{
		Client: fk.Caller(), SelfID: fakeSelf, Device: NewToneDevice(440), Logf: t.Logf, VideoEffect: VideoEffectBlur,
		OpenCamera: func(func(string, ...any)) (Camera, error) { return cam, nil },
	}, "C0TEST")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Leave()
	if s.VideoEffect() != VideoEffectBlur {
		t.Fatalf("effect %q from Options", s.VideoEffect())
	}
	waitFor(t, 15*time.Second, "media", func() bool { return s.State().Phase == Connected }, func() string { return s.State().Phase.String() })
	s.SetCamera(true)
	fx := &s.cam.fx
	waitFor(t, 20*time.Second, "blurred frames sent", func() bool {
		return fx.applied.Load() >= 6 && s.cam.sent.Load() >= 4 && cam.blurred()
	}, func() string { return s.State().Camera.State.String() + " " + s.Stats() + "; " + cam.info() })
	t.Logf("blur: %d frames processed, last %v", fx.applied.Load(), time.Duration(fx.took.Load()))
	if img := s.Frame(SelfVideoKey).Img; img == nil {
		t.Error("no self view")
	}

	s.SetVideoEffect(VideoEffectNone)
	waitFor(t, 5*time.Second, "the plain camera", func() bool {
		fx.runMu.Lock()
		freed := fx.fx == nil
		fx.runMu.Unlock()
		return freed && cam.plain()
	}, cam.info)
	n := fx.applied.Load()
	sent := s.cam.sent.Load()
	waitFor(t, 5*time.Second, "frames still sent", func() bool { return s.cam.sent.Load() >= sent+3 }, func() string { return s.Stats() })
	if fx.applied.Load() != n {
		t.Errorf("frames processed with the effect off")
	}

	s.SetVideoEffect(VideoEffectBlur)
	waitFor(t, 5*time.Second, "blur again", func() bool { return fx.applied.Load() > n && cam.blurred() }, cam.info)
	// a background image isn't implemented: the camera goes out unchanged
	s.SetVideoEffect(VideoEffectImage)
	waitFor(t, 5*time.Second, "bg means plain", cam.plain, cam.info)
}

// TestVideoEffectPreview: the join preview's camera shows the effect too.
func TestVideoEffectPreview(t *testing.T) {
	cam := newStillCamera(320, 180)
	dev := NewToneDevice(440)
	defer dev.Close()
	p := StartPreview(Options{Device: dev, VideoEffect: VideoEffectBlur, OpenCamera: func(func(string, ...any)) (Camera, error) { return cam, nil }}, true)
	defer p.Close()
	until(t, "a blurred preview", func() bool { return cam.blurred() && p.Frame().Img != nil })
	p.SetVideoEffect(VideoEffectNone)
	until(t, "a plain preview", cam.plain)
}

func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The join preview's microphone level lights while you talk, and its
// camera shows your mirrored picture until turned off; nothing joins.
func TestPreviewDevices(t *testing.T) {
	dev := NewToneDevice(440) // 1 s of tone, 1 s of silence
	defer dev.Close()
	p := StartPreview(Options{Device: dev, OpenCamera: func(func(string, ...any)) (Camera, error) {
		return NewTestCamera(320, 180, 15), nil
	}}, true)
	defer p.Close()
	until(t, "the mic", func() bool { st, _ := p.Mic(); return st == MicOK })
	until(t, "talking", p.Talking)
	until(t, "the camera", func() bool { return p.Camera().State == CameraOn && p.Frame().Img != nil })
	if b := p.Frame().Img.Bounds(); b.Dx() != 320 || b.Dy() != 180 {
		t.Fatalf("preview %v", b)
	}
	p.SetCamera(false)
	if p.Camera().State != CameraOff || p.Frame().Img != nil {
		t.Fatalf("camera off: %v, picture %v", p.Camera(), p.Frame().Img != nil)
	}
	until(t, "the tone's silent second", func() bool { return !p.Talking() })
}

// A denied microphone shows as denied (the preview's red mic badge).
func TestPreviewMicDenied(t *testing.T) {
	p := StartPreview(Options{MicAccess: func() <-chan avperm.Status {
		ch := make(chan avperm.Status, 1)
		ch <- avperm.Denied
		return ch
	}}, false)
	defer p.Close()
	until(t, "denied", func() bool { st, _ := p.Mic(); return st == MicDenied })
}

// Speaker picks mid-huddle (SwitchSpeakers): the output you're on plays
// until the new one is swapped in, and when picks overlap the newest one
// plays, whichever output finishes opening last.

// heldOutput is an output whose open can be held (a Bluetooth output still
// opening when you pick again); it counts the loud samples it plays.
type heldOutput struct {
	name   string
	hold   chan struct{} // the speakers' Start waits for it (nil: no wait)
	opened func(*heldOutput)
	loud   atomic.Int64
	closed atomic.Bool
	stop   chan struct{}
	once   sync.Once
}

// loudSound and loudSample tell the test's sound from the fake room's
// tone, which stays under loudSample.
const loudSound, loudSample = 24000, 12000

func (d *heldOutput) Start(capture func([]int16), playback func([]int16)) error {
	if playback != nil {
		d.opened(d)
		if d.hold != nil {
			<-d.hold
		}
	}
	go func() {
		tk := time.NewTicker(10 * time.Millisecond)
		defer tk.Stop()
		mic := make([]int16, 480)
		buf := make([]int16, 2*480) // 10 ms, stereo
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
					if v > loudSample {
						d.loud.Add(1)
					}
				}
			}
		}
	}()
	return nil
}

func (d *heldOutput) Close() { d.once.Do(func() { d.closed.Store(true); close(d.stop) }) }

// grows reports whether n() grows by more than by within d.
func grows(n func() int64, by int64, d time.Duration) bool {
	n0 := n()
	for dl := time.Now().Add(d); time.Now().Before(dl); time.Sleep(10 * time.Millisecond) {
		if n()-n0 > by {
			return true
		}
	}
	return false
}

func TestOverlappingSpeakerPicks(t *testing.T) {
	SelectAudioDevices("", "")
	t.Cleanup(func() { SelectAudioDevices("", "") })
	var mu sync.Mutex
	outs := map[string]*heldOutput{} // the speakers opened on each output
	speakers := func(id string) *heldOutput {
		mu.Lock()
		defer mu.Unlock()
		return outs[id]
	}
	slow := make(chan struct{})
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(slow) }) })
	o := Options{
		MicAccess: func() <-chan avperm.Status {
			ch := make(chan avperm.Status, 1)
			ch <- avperm.Authorized
			return ch
		},
		OpenAudio: func(func(string, ...any)) (Device, error) {
			_, out := SelectedAudioDevices()
			d := &heldOutput{name: out, stop: make(chan struct{}), opened: func(d *heldOutput) {
				mu.Lock()
				outs[d.name] = d
				mu.Unlock()
			}}
			if out == "out-slow" {
				d.hold = slow
			}
			return d, nil
		},
	}
	_, s := fakeJoin(t, o)
	waitUntil(t, "the speakers open", func() bool { return speakers("") != nil })
	first := speakers("")
	sound := make([]int16, 2*48000) // a second of it, stereo
	for i := range sound {
		sound[i] = loudSound
	}
	s.PlaySound("test", sound)
	if !grows(first.loud.Load, 2000, 3*time.Second) {
		t.Fatal("the speakers don't play the sound")
	}

	// Speaker › a slow output: while it opens, you keep hearing the huddle
	// on the output you're on (it used to go quiet the moment the open
	// began, the playback buffer backing up meanwhile into lasting delay)
	SelectAudioDevices("", "out-slow")
	var slowPlayed atomic.Bool
	s.SwitchSpeakers(func() { slowPlayed.Store(true) })
	waitUntil(t, "out-slow opening", func() bool { return speakers("out-slow") != nil })
	s.PlaySound("test", sound)
	if !grows(first.loud.Load, 2000, 2*time.Second) {
		t.Errorf("while out-slow opens, the output you're on went quiet (%d loud samples in all)", first.loud.Load())
	}

	// you pick again before it's open: a fast output, which opens at once
	SelectAudioDevices("", "out-fast")
	s.SwitchSpeakers(nil)
	waitUntil(t, "out-fast swapped in", func() bool { f := speakers("out-fast"); return f != nil && first.closed.Load() })
	fast := speakers("out-fast")

	// then the slow output finishes opening, after the pick that replaced it
	release.Do(func() { close(slow) })
	slowOut := speakers("out-slow")
	waitUntil(t, "one of out-slow and out-fast closed", func() bool { return slowOut.closed.Load() || fast.closed.Load() })
	time.Sleep(200 * time.Millisecond)
	s.PlaySound("test", sound)
	fastHears := grows(fast.loud.Load, 2000, 2*time.Second)
	if fast.closed.Load() {
		t.Errorf("out-fast, your last pick, was closed: the slow open you replaced was swapped in after it")
	}
	if !slowOut.closed.Load() {
		t.Errorf("out-slow, the pick you replaced, is still open")
	}
	if !fastHears {
		t.Errorf("out-fast plays nothing (%d loud samples) and out-slow %d: the huddle is silent on the output you picked",
			fast.loud.Load(), slowOut.loud.Load())
	}
	if slowPlayed.Load() {
		t.Errorf("the replaced pick ran its follow-up (Test Speaker's sound) as if its output played")
	}
}
