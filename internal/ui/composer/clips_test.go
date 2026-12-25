package composer

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	vclip "github.com/some-du6e/clack/internal/clip"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/huddle"
	"github.com/some-du6e/clack/internal/media"
	"github.com/some-du6e/clack/internal/media/goaudio"
	"github.com/some-du6e/clack/internal/media/mediatest"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/videoplayer"
)

// clipHost is slickHost keeping the overlays the composer shows, so a
// test lays them out each frame as the ui root does.
type clipHost struct {
	slickHost
	mu   sync.Mutex
	ovs  []popups.Overlay
	vids *videoplayer.Controller // the window's players (Videos), nil: none
}

// Videos is the ui root's: the window's players.
func (h *clipHost) Videos() *videoplayer.Controller { return h.vids }

func (h *clipHost) ShowOverlay(o popups.Overlay) {
	h.mu.Lock()
	h.ovs = append(h.ovs, o)
	h.mu.Unlock()
}

// layoutOverlays draws every overlay not dismissed, oldest first.
func (h *clipHost) layoutOverlays(gtx layout.Context) {
	h.mu.Lock()
	ovs := append([]popups.Overlay(nil), h.ovs...)
	h.mu.Unlock()
	for _, o := range ovs {
		if !o.Dismissed() {
			o.Layout(gtx)
		}
	}
}

func (h *clipHost) open() []popups.Overlay {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []popups.Overlay
	for _, o := range h.ovs {
		if !o.Dismissed() {
			out = append(out, o)
		}
	}
	return out
}

// useToneMic points the recorder at a synthetic microphone (the huddle's
// tone device) and counts the start sounds.
func useToneMic(t *testing.T) *atomic.Int32 {
	t.Helper()
	var plays atomic.Int32
	oldDev, oldSound := ClipDevice, ClipStartSound
	ClipDevice = func() huddle.Device { return huddle.NewToneDevice(440) }
	ClipStartSound = func() { plays.Add(1) }
	t.Cleanup(func() { ClipDevice, ClipStartSound = oldDev, oldSound })
	return &plays
}

// Recording a clip and sending it, against fakeslack, the way Slack's
// AudioPopover and UploadQueue do it:
//
//  1. the microphone button opens the recorder above it: the start sound,
//     then recording, the timer and the waveform moving;
//  2. Stop recording makes audio_message.m4a (Opus in MP4) and attaches it:
//     the popover closes and the clip is a pending file with its waveform
//     and duration, its remove tooltip "Remove audio clip";
//  3. it uploads at once: files.getUploadURL {filename, length, subtype
//     slack_audio}, the bytes, files.completeUpload {files: [{id, title,
//     subtype}]};
//  4. Enter sends it: files.share with the clip's file id.
func TestAudioClipRecordStopSend(t *testing.T) {
	app, fs, ch := clipFake(t, map[string]any{"allow_audio_clips": true})
	fs.ProcessDelay = 50 * time.Millisecond
	setClipRecorder(t, true)
	plays := useToneMic(t)
	stubTyping(t)
	old := draftSyncDelay
	draftSyncDelay = 30 * time.Millisecond
	t.Cleanup(func() { draftSyncDelay = old })
	key0 := draftKey(ch, "")
	forget := func() {
		clearDraft(ch, "")
		serverDraftIDs.Delete(key0)
		attStore.Lock()
		delete(attStore.m, key0)
		attStore.Unlock()
	}
	forget()
	t.Cleanup(forget)

	h := &clipHost{slickHost: slickHost{app: app, th: theme.New(false)}}
	c := New(h, ch, "")
	t.Cleanup(c.Close)
	c.Origin = image.Pt(0, 300) // the composer at the window's bottom, room above it
	var ops op.Ops
	frame := func() {
		gtx := composerFrame(c, &ops)
		h.layoutOverlays(gtx)
	}
	until := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			frame()
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	frame()
	frame()
	if !c.ui.itemVisible(crAudio) {
		t.Fatal("no audio clip button")
	}

	// 1. the button
	c.ui.btn[crAudio].Click()
	frame()
	rec := c.ClipRecorder()
	if rec == nil || len(h.open()) != 1 {
		t.Fatalf("the button opened %d overlays, recorder %v", len(h.open()), rec)
	}
	until("recording", func() bool { return rec.State() == vclip.Recording })
	if plays.Load() != 1 {
		t.Errorf("start sound played %d times", plays.Load())
	}
	// the popover's footer sits on the button: top-left, offsetX -64,
	// offsetY 28, the attach button 64 in
	pop := h.open()[0].(*popups.Popover)
	btn := c.ui.rect[crAudio].Add(c.Origin).Add(image.Pt(0, c.top))
	if r := pop.Rect(); r.Min.X != btn.Min.X-64 || r.Max.Y != btn.Min.Y+28 {
		t.Errorf("popover at %v for the button at %v", r, btn)
	}
	until("1.2 s of recording", func() bool { return rec.Elapsed() >= 1200*time.Millisecond })
	drawn := 0
	for _, d := range rec.Dots() {
		if d >= 0 {
			drawn++
		}
	}
	if drawn < 6 {
		t.Errorf("%d waveform dots after 1.2 s", drawn)
	}
	// an outside click is the speedbump, not a close
	c.clipPop.speedbump()
	frame()
	if len(h.open()) != 1 || c.ClipRecorder() == nil {
		t.Fatal("the overlay click closed the recorder")
	}

	// 2. Stop recording attaches the clip
	c.StopClip()
	until("the clip attached", func() bool { return c.att.Len() == 1 })
	if len(h.open()) != 0 || c.ClipRecorder() != nil {
		t.Error("the popover stayed open after attaching")
	}
	c.att.mu.Lock()
	chip := c.att.chips[0]
	name, cm := chip.name, chip.clip
	data := chip.data
	c.att.mu.Unlock()
	if name != "audio_message.m4a" || cm == nil || cm.subtype != "slack_audio" || cm.mime != "audio/mp4" || len(cm.samples) != 24 {
		t.Fatalf("attached %q %+v", name, cm)
	}
	if cm.duration < 1.1 || cm.duration > 3 {
		t.Errorf("duration %.2f s", cm.duration)
	}
	if tip := attRemoveTip(chip.subtype()); tip != "Remove audio clip" {
		t.Errorf("remove tooltip %q", tip)
	}
	info, err := vclip.Probe(data)
	if err != nil {
		t.Fatal(err)
	}
	if info.Codec != "Opus" || info.Channels != 1 || info.SampleRate != 48000 || math.Abs(info.Duration().Seconds()-cm.duration) > 0.3 {
		t.Errorf("clip %s × %d at %d, %v long (timer %.2f s)", info.Codec, info.Channels, info.SampleRate, info.Duration(), cm.duration)
	}

	// 3. the eager upload, with the clip's subtype
	until("the upload", func() bool {
		ups := fs.Uploads()
		return len(ups) == 1 && ups[0].Completed
	})
	up := fs.Uploads()[0]
	a := up.URLArgs
	if up.Name != "audio_message.m4a" || up.Subtype != "slack_audio" || a.Get("length") != strconv.Itoa(len(data)) ||
		a.Has("snippet_type") || a.Has("alt_txt") {
		t.Errorf("files.getUploadURL %v", a)
	}
	if up.CompleteSubtype != "slack_audio" || up.Title != "audio_message.m4a" {
		t.Errorf("files.completeUpload title %q subtype %q", up.Title, up.CompleteSubtype)
	}
	if got := up.Data(); string(got) != string(data) {
		t.Errorf("the POST carried %d bytes, the clip is %d", len(got), len(data))
	}

	// 4. Enter sends it
	until("the clip processed", func() bool {
		c.att.mu.Lock()
		defer c.att.mu.Unlock()
		return len(c.att.chips) == 1 && c.att.chips[0].prepared != nil
	})
	edPress(c.ed, key.NameReturn, 0)
	until("the share", func() bool { return len(fs.Shared()) == 1 })
	sh := fs.Shared()[0]
	if len(sh.IDs) != 1 || sh.IDs[0] != up.ID || sh.Channel != ch {
		t.Errorf("files.share %+v", sh.Args)
	}
	if fs.CallCount("files.getUploadURL") != 1 {
		t.Errorf("uploaded %d times", fs.CallCount("files.getUploadURL"))
	}
	// the processed file is Slack's voice clip
	var fi struct {
		File struct {
			Subtype    string `json:"subtype"`
			Mimetype   string `json:"mimetype"`
			DurationMS int64  `json:"duration_ms"`
		} `json:"file"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := app.C.Call(ctx, "files.info", url.Values{"file": {up.ID}}, &fi); err != nil {
		t.Fatal(err)
	}
	if fo := fi.File; fo.Subtype != "slack_audio" || fo.Mimetype != "audio/mp4" || fo.DurationMS < 1000 {
		t.Errorf("the shared clip: %+v", fo)
	}
}

// Escape or the × closes the recorder and drops the recording; nothing is
// attached or uploaded. A microphone that won't open shows
// MicrophoneAccessErrorDialog and leaves the popover up.
func TestAudioClipCancelAndMicError(t *testing.T) {
	app, fs, ch := clipFake(t, map[string]any{"allow_audio_clips": true})
	setClipRecorder(t, true)
	useToneMic(t)
	stubTyping(t)
	h := &clipHost{slickHost: slickHost{app: app, th: theme.New(false)}}
	c := New(h, ch, "")
	t.Cleanup(c.Close)
	c.Origin = image.Pt(0, 300)
	var ops op.Ops
	frame := func() { h.layoutOverlays(composerFrame(c, &ops)) }
	frame()
	frame()
	c.ui.btn[crAudio].Click()
	frame()
	rec := c.ClipRecorder()
	if rec == nil {
		t.Fatal("no recorder")
	}
	deadline := time.Now().Add(5 * time.Second)
	for rec.State() != vclip.Recording && time.Now().Before(deadline) {
		frame()
		time.Sleep(10 * time.Millisecond)
	}
	c.clipPop.cancel.Click()
	frame()
	if rec.State() != vclip.Cancelled || c.ClipRecorder() != nil || len(h.open()) != 0 {
		t.Fatalf("after ×: state %s, open overlays %d", rec.State(), len(h.open()))
	}
	frame()
	if c.att.Len() != 0 || fs.CallCount("files.getUploadURL") != 0 {
		t.Errorf("a cancelled clip attached (%d) or uploaded (%d)", c.att.Len(), fs.CallCount("files.getUploadURL"))
	}

	ClipDevice = func() huddle.Device { return deadMic{} }
	c.ui.btn[crAudio].Click()
	frame()
	deadline = time.Now().Add(5 * time.Second)
	for len(h.open()) < 2 && time.Now().Before(deadline) {
		frame()
		time.Sleep(10 * time.Millisecond)
	}
	ovs := h.open()
	if len(ovs) != 2 {
		t.Fatalf("%d overlays after the microphone failed; want the popover and the dialog", len(ovs))
	}
	m, ok := ovs[1].(*popups.Modal)
	if !ok {
		t.Fatalf("second overlay %T", ovs[1])
	}
	m.Dismiss()
	frame()
	if c.ClipRecorder() == nil {
		t.Error("closing the dialog closed the recorder")
	}
}

// deadMic is a microphone that won't open (getUserMedia's error).
type deadMic struct{}

func (deadMic) Start(func([]int16), func([]int16)) error { return errDeadMic }

func (deadMic) Close() {}

var errDeadMic = &deadMicErr{}

type deadMicErr struct{}

func (*deadMicErr) Error() string { return "no microphone" }

// The gate's other terms (Qre6): a Slack Connect channel also needs
// allow_audio_clip_sharing_slack_connect; the edit composer has no clip
// buttons.
func TestAudioClipGate(t *testing.T) {
	app, _, ch := clipFake(t, map[string]any{"allow_audio_clips": true})
	setClipRecorder(t, true)
	stubTyping(t)
	c := New(&slickHost{app: app, th: theme.New(false)}, ch, "")
	t.Cleanup(c.Close)
	if !c.audioClipOn() {
		t.Fatal("off with the pref on")
	}
	setClipRecorder(t, false)
	if c.audioClipOn() {
		t.Error("on without a recorder (window.MediaRecorder)")
	}
	setClipRecorder(t, true)
	// a Slack Connect channel (is_ext_shared)
	app.S.PutConv(slack.Conversation{ID: ch, Name: "shared-clips", IsChannel: true, IsMember: true, IsExtShared: true})
	if c.audioClipOn() {
		t.Error("on in a Slack Connect channel without allow_audio_clip_sharing_slack_connect")
	}
	app.SetTeamPrefs(map[string]json.RawMessage{"allow_audio_clips": json.RawMessage("true"),
		"allow_audio_clip_sharing_slack_connect": json.RawMessage("true")})
	if !c.audioClipOn() {
		t.Error("off in a Slack Connect channel with both prefs")
	}
	for _, c := range []struct {
		in   float64
		want string
	}{{0, "0:00"}, {59.9, "0:59"}, {61, "1:01"}, {300, "5:00"}, {3725, "1:02:05"}} {
		if got := audioTime(math.Floor(c.in)); got != c.want {
			t.Errorf("secondsToAudioTime(%v) = %q, want %q", c.in, got, c.want)
		}
	}
	for sub, want := range map[string]string{"slack_audio": "Remove audio clip", "audio_story": "Remove audio clip",
		"slack_video": "Remove video clip", "": "Remove file"} {
		if got := attRemoveTip(sub); got != want {
			t.Errorf("attRemoveTip(%q) = %q", sub, got)
		}
	}
}

// setClipRecorder makes this build one that can record (Qre6 hP's
// window.MediaRecorder) for the test.
func setClipRecorder(t *testing.T, on bool) {
	t.Helper()
	old := clipRecorder
	clipRecorder = func() bool { return on }
	t.Cleanup(func() { clipRecorder = old })
}

// clipFake is a fakeslack session whose team allows audio clips (team
// prefs loaded), and a channel the composer can post in.
func clipFake(t *testing.T, prefs map[string]any) (*core.App, *fakeslack.Server, string) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	fs.TeamPrefs = prefs
	app := core.New(slack.New(fs.Creds()), store.New(""))
	app.ServeOffline()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := app.LoadTeamPrefs(ctx); err != nil {
		t.Fatal(err)
	}
	return app, fs, fs.ChannelIDs()[2]
}

// composerFrame lays c out at its Origin in a 900×600 window and returns
// the window's frame context (for the overlays).
func composerFrame(c *Composer, ops *op.Ops) layout.Context {
	ops.Reset()
	gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(900, 600)}, Now: time.Now()}
	slackc.Frame(gtx)
	g := gtx
	g.Constraints.Max = image.Pt(900, 600-c.Origin.Y)
	t := op.Offset(c.Origin).Push(ops)
	c.Layout(g)
	t.Pop()
	return gtx
}

// With a recorder and the team's allow_audio_clips, InputContainer's
// canPostAudioMessage (Qre6 hP) holds: MessagePaneInput passes
// enableAudioButton and TextyButtons draws the audio clip button. The
// video button stays out (Clack doesn't record video clips yet), and the
// pref turned off hides the audio one again.
func TestAudioClipButtonWithARecorder(t *testing.T) {
	app, _, ch := clipFake(t, map[string]any{"allow_audio_clips": true, "allow_video_clips": true})
	setClipRecorder(t, true)
	stubTyping(t)
	c := New(&slickHost{app: app, th: theme.New(false)}, ch, "")
	t.Cleanup(c.Close)
	p := c.inputProps()
	if !p.Bool("enableAudioButton") || p.Bool("enableStoryButton") {
		t.Fatalf("enableAudioButton %v, enableStoryButton %v; want the audio button only", p.Bool("enableAudioButton"), p.Bool("enableStoryButton"))
	}
	var ops op.Ops
	composerFrame(c, &ops)
	composerFrame(c, &ops)
	if c.cs.Hide&(1<<crAudio) != 0 || c.cs.Hide&(1<<crVideo) == 0 {
		t.Fatalf("Hide %b: want the video button hidden and the audio one shown", c.cs.Hide)
	}
	if !c.ui.itemVisible(crAudio) || c.ui.itemVisible(crVideo) || c.ui.rect[crAudio].Empty() {
		t.Fatalf("audio visible %v at %v, video visible %v", c.ui.itemVisible(crAudio), c.ui.rect[crAudio], c.ui.itemVisible(crVideo))
	}
	app.SetTeamPrefs(map[string]json.RawMessage{"allow_audio_clips": json.RawMessage("false")})
	composerFrame(c, &ops)
	if c.cs.Hide&(1<<crAudio) == 0 || c.inputProps().Bool("enableAudioButton") {
		t.Error("the audio button stayed with allow_audio_clips off")
	}
}

// The recorder's life with its composer and session: a stop before any
// audio, the composer going (another conversation, the session ending),
// and a draft already holding 10 files.

// silentMic is a microphone that opens and never delivers a frame.
type silentMic struct{}

func (silentMic) Start(func([]int16), func([]int16)) error { return nil }

func (silentMic) Close() {}

// noPanicC runs f, failing the test with what panicked instead of ending
// the test binary.
func noPanicC(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if p := recover(); p != nil {
			t.Errorf("%s panicked: %v", what, p)
		}
	}()
	f()
}

// clipEnv is a composer on fakeslack with a recorder host, its draft and
// attachments forgotten after the test.
type clipEnv struct {
	t   *testing.T
	fs  *fakeslack.Server
	app *core.App
	ch  string
	h   *clipHost
	c   *Composer
	ops op.Ops
}

func newClipEnv(t *testing.T, dev func() huddle.Device) *clipEnv {
	t.Helper()
	app, fs, ch := clipFake(t, map[string]any{"allow_audio_clips": true})
	setClipRecorder(t, true)
	stubTyping(t)
	oldDev, oldSound := ClipDevice, ClipStartSound
	ClipDevice, ClipStartSound = dev, func() {}
	t.Cleanup(func() { ClipDevice, ClipStartSound = oldDev, oldSound })
	key0 := draftKey(ch, "")
	forget := func() {
		clearDraft(ch, "")
		serverDraftIDs.Delete(key0)
		attStore.Lock()
		delete(attStore.m, key0)
		attStore.Unlock()
	}
	forget()
	t.Cleanup(forget)
	e := &clipEnv{t: t, fs: fs, app: app, ch: ch}
	e.h = &clipHost{slickHost: slickHost{app: app, th: theme.New(false)}}
	e.c = New(e.h, ch, "")
	t.Cleanup(func() { noPanicC(t, "the composer closing", e.c.Close) })
	e.c.Origin = image.Pt(0, 300) // the composer at the window's bottom, room above it
	e.frame()
	e.frame()
	return e
}

// frame lays out the composer, then the overlays, as the ui root does.
func (e *clipEnv) frame() { e.h.layoutOverlays(composerFrame(e.c, &e.ops)) }

// overlaysOnly is a frame that doesn't draw the composer (another
// conversation's view is up), then the overlays.
func (e *clipEnv) overlaysOnly() {
	e.ops.Reset()
	gtx := layout.Context{Ops: &e.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(900, 600)}, Now: time.Now()}
	e.h.layoutOverlays(gtx)
}

func (e *clipEnv) until(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
		e.frame()
		time.Sleep(10 * time.Millisecond)
	}
}

// record opens the recorder from the microphone button and waits until it
// records.
func (e *clipEnv) record() *vclip.Recorder {
	e.t.Helper()
	e.c.ui.btn[crAudio].Click()
	e.frame()
	rec := e.c.ClipRecorder()
	if rec == nil {
		e.t.Fatal("the button opened no recorder")
	}
	e.until("recording", func() bool { return rec.State() == vclip.Recording })
	return rec
}

// sawDialog reports whether a MicrophoneAccessErrorDialog (a Modal) was
// ever shown.
func (e *clipEnv) sawDialog() bool {
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	for _, o := range e.h.ovs {
		if _, ok := o.(*popups.Modal); ok {
			return true
		}
	}
	return false
}

func TestAudioClipLifecycle(t *testing.T) {
	t.Run("AudioClipStopBeforeFirstPacket", subAudioClipStopBeforeFirstPacket)
	t.Run("AudioClipGoesWithItsComposer", subAudioClipGoesWithItsComposer)
	t.Run("AudioClipNeverCrossesSessions", subAudioClipNeverCrossesSessions)
	t.Run("AudioClipPastTenFiles", subAudioClipPastTenFiles)
	t.Run("AudioClipPendingCardPlays", subAudioClipPendingCardPlays)
}

// ✓ (Return, Space) as the timer starts, or a microphone that delivers
// nothing, even at the 5:00 stop: no audio reached the encoder, and the
// stop makes Slack's empty audio_message.m4a, which attaches and uploads
// like any clip (StreamManager's recordingend Blob of no chunks; the
// hook's `if (a)` holds for it) as the popover closes. It isn't a
// microphone error: MicrophoneAccessErrorDialog said "Can't access
// microphone" and left the popover up, and then any of its close paths
// (×, Escape, the composer closing: Cancel) closed the recorder's ticker
// channel a second time and panicked the UI goroutine.
func subAudioClipStopBeforeFirstPacket(t *testing.T) {
	e := newClipEnv(t, func() huddle.Device { return silentMic{} })
	rec := e.record()
	e.c.StopClip()
	e.until("the empty clip attached and the popover closed", func() bool {
		return e.c.att.Len() == 1 && len(e.h.open()) == 0
	})
	if rec.State() != vclip.Stopped {
		t.Errorf("state %s", rec.State())
	}
	if e.sawDialog() {
		t.Error("a stop with nothing recorded showed MicrophoneAccessErrorDialog")
	}
	e.c.att.mu.Lock()
	n, m := len(e.c.att.chips[0].data), e.c.att.chips[0].clip
	e.c.att.mu.Unlock()
	if n != 0 || m == nil || m.subtype != "slack_audio" || m.duration > 1 || len(m.samples) != vclip.WaveDots {
		t.Errorf("the clip: %d bytes, %+v", n, m)
	}
	// Slack's getUploadURL for what MediaRecorder gave it: length 0
	e.until("its upload slot", func() bool { return len(e.fs.Uploads()) == 1 })
	if a := e.fs.Uploads()[0].URLArgs; a.Get("length") != "0" || a.Get("subtype") != "slack_audio" || a.Get("filename") != "audio_message.m4a" {
		t.Errorf("files.getUploadURL %v", a)
	}
	// the close paths after it: Escape, a late Cancel, the composer closing
	// (the cleanup)
	noPanicC(t, "Escape", func() { edPress(e.c.ed, key.NameEscape, 0); e.frame() })
	noPanicC(t, "Cancel after the stop", rec.Cancel)
}

// The recorder is the composer's: when another conversation opens (Mod+T,
// Alt+↑/↓, the Switch to Channel menu) or the pane closes, the composer
// isn't drawn, and the popover goes with it as Slack's AudioPopover
// unmounts with MessagePaneInput: the recording is dropped, ✓ can't
// attach it to the conversation that was, nothing uploads, and the old
// composer doesn't take the focus.
func subAudioClipGoesWithItsComposer(t *testing.T) {
	e := newClipEnv(t, func() huddle.Device { return huddle.NewToneDevice(440) })
	rec := e.record()
	time.Sleep(300 * time.Millisecond) // some audio in the encoder
	e.c.focusReq = false
	e.overlaysOnly()
	if rec.State() != vclip.Cancelled || len(e.h.open()) != 0 || e.c.ClipRecorder() != nil {
		t.Fatalf("a frame without its composer: state %s, %d overlays open", rec.State(), len(e.h.open()))
	}
	if e.c.focusReq {
		t.Error("the composer that went asked for the focus")
	}
	// back to the conversation: no recorder to stop, nothing attached
	e.frame()
	e.c.StopClip()
	for i := 0; i < 20; i++ {
		e.frame()
		time.Sleep(10 * time.Millisecond)
	}
	if e.c.att.Len() != 0 || e.fs.CallCount("files.getUploadURL") != 0 {
		t.Errorf("the dropped recording attached (%d) or uploaded (%d)", e.c.att.Len(), e.fs.CallCount("files.getUploadURL"))
	}
}

// The session ending (ui's showLogin, switchAccount, signOut) closes every
// recorder: CloseClips drops the recording, so nothing attaches and
// nothing uploads, in this session or through the next. And a recording
// that stops after its composer's session changed (CloseClips missed it)
// drops its clip: it never attaches, or uploads, in another account.
func subAudioClipNeverCrossesSessions(t *testing.T) {
	e := newClipEnv(t, func() huddle.Device { return huddle.NewToneDevice(440) })
	rec := e.record()
	e.c.focusReq = false
	CloseClips()
	e.frame()
	if rec.State() != vclip.Cancelled || len(e.h.open()) != 0 || e.c.focusReq {
		t.Fatalf("after CloseClips: state %s, %d overlays open, focus asked %v", rec.State(), len(e.h.open()), e.c.focusReq)
	}

	rec = e.record()
	time.Sleep(300 * time.Millisecond)
	other, otherFS, _ := clipFake(t, map[string]any{"allow_audio_clips": true})
	e.h.app = other // the composer's host now serves another session
	e.c.StopClip()
	e.until("the popover closed", func() bool { return len(e.h.open()) == 0 })
	if rec.State() != vclip.Stopped {
		t.Errorf("state %s", rec.State())
	}
	for i := 0; i < 20; i++ {
		e.frame()
		time.Sleep(10 * time.Millisecond)
	}
	if e.c.att.Len() != 0 || otherFS.CallCount("files.getUploadURL") != 0 || e.fs.CallCount("files.getUploadURL") != 0 {
		t.Errorf("a clip recorded in one session attached (%d) or uploaded (%d, %d)", e.c.att.Len(),
			otherFS.CallCount("files.getUploadURL"), e.fs.CallCount("files.getUploadURL"))
	}
}

// With 10 files attached a recording still attaches, as Slack's eager
// upload does (use_eager_upload has no count check): the draft holds 11
// and can't be sent (isComposerDraftSendable's tooManyFiles: the send
// button is off, Enter does nothing) until one goes. It was rejected
// after it was made, and the recording lost.
func subAudioClipPastTenFiles(t *testing.T) {
	e := newClipEnv(t, func() huddle.Device { return huddle.NewToneDevice(440) })
	for i := 0; i < attMaxFiles; i++ {
		e.c.AttachFile("notes"+strconv.Itoa(i)+".txt", []byte("file "+strconv.Itoa(i)))
	}
	e.until("10 files", func() bool { return e.c.att.Len() == attMaxFiles })
	rec := e.record()
	time.Sleep(400 * time.Millisecond)
	e.c.StopClip()
	e.until("the clip, an 11th", func() bool { return e.c.att.Len() == attMaxFiles+1 })
	if rec.State() != vclip.Stopped {
		t.Errorf("state %s", rec.State())
	}
	e.frame()
	if !e.c.tooManyFiles() || !e.c.ui.cur.sendOff() {
		t.Errorf("11 files: tooManyFiles %v, send off %v", e.c.tooManyFiles(), e.c.ui.cur.sendOff())
	}
	shared := len(e.fs.Shared())
	edPress(e.c.ed, key.NameReturn, 0)
	for i := 0; i < 20; i++ {
		e.frame()
		time.Sleep(10 * time.Millisecond)
	}
	if n := len(e.fs.Shared()); n != shared || e.fs.CallCount("chat.postMessage") != 0 {
		t.Errorf("Enter sent a draft of 11 files (files.share %d, chat.postMessage %d)", n-shared, e.fs.CallCount("chat.postMessage"))
	}
	e.c.att.mu.Lock()
	first := e.c.att.chips[0]
	e.c.att.mu.Unlock()
	e.c.att.remove(first)
	e.frame()
	if e.c.tooManyFiles() || e.c.ui.cur.sendOff() {
		t.Errorf("10 files again: tooManyFiles %v, send off %v", e.c.tooManyFiles(), e.c.ui.cur.sendOff())
	}
}

// Once uploaded the pending clip plays, as Slack's PendingFile draws
// FileAudio for the processed file (fileIsPlayableAudio) where
// PendingAudioMessageUpload drew the recording's bytes with its play
// button disabled: the window's player in its mini style, with no speed
// control or More actions, at the natural rate whatever
// media_playback_speed says (ignoresPlaybackSpeedPref), reading the
// uploaded file.
func subAudioClipPendingCardPlays(t *testing.T) {
	e := newClipEnv(t, func() huddle.Device { return huddle.NewToneDevice(440) })
	var mu sync.Mutex
	var clip []byte
	var opened []string
	noCard := func(func([]int16)) (io.Closer, error) { return nil, errors.New("no sound card (the test's)") }
	ctl := videoplayer.New(videoplayer.Env{
		Manager: media.NewManager(media.NewChain(nil, &goaudio.Backend{Output: noCard, Logf: t.Logf})),
		Open: func(ctx context.Context, u string, off int64) (io.ReadCloser, media.Info, error) {
			mu.Lock()
			opened = append(opened, u)
			b := clip
			mu.Unlock()
			_, o := mediatest.Source("FCLIP", b, false)
			return o.Open(ctx, off)
		},
		Pref: func(k string) (json.RawMessage, bool) {
			if k == "media_playback_speed" {
				return json.RawMessage("2"), true
			}
			return nil, false
		},
		Repaint: func() {},
		Theme:   func() *theme.Theme { return e.h.th },
	})
	t.Cleanup(ctl.CloseAll)
	e.h.vids = ctl

	e.record()
	time.Sleep(1200 * time.Millisecond)
	e.c.StopClip()
	var fid string
	e.until("the clip uploaded and processed", func() bool {
		e.c.att.mu.Lock()
		defer e.c.att.mu.Unlock()
		if len(e.c.att.chips) != 1 || e.c.att.chips[0].prepared == nil || e.c.att.chips[0].prepared.File == nil {
			return false
		}
		fid = e.c.att.chips[0].prepared.ID
		mu.Lock()
		clip = e.c.att.chips[0].data
		mu.Unlock()
		return true
	})
	e.frame()
	st, ok := ctl.TileState("composer", "", "", fid)
	if !ok || st.AudioPlay.Empty() || st.AudioScrub.Empty() {
		t.Fatalf("the uploaded clip's card draws no player: %v %+v", ok, st)
	}
	if !st.AudioSpeed.Empty() || !st.AudioMore.Empty() {
		t.Errorf("the mini player drew the speed control %v or More %v", st.AudioSpeed, st.AudioMore)
	}
	if !ctl.Click("composer", "", "", fid) {
		t.Fatal("no tile to click")
	}
	e.until("the clip playing", func() bool {
		st, _ := ctl.TileState("composer", "", "", fid)
		return st.Playing && st.Elapsed > 300*time.Millisecond
	})
	st, _ = ctl.TileState("composer", "", "", fid)
	if st.Rate != 1 {
		t.Errorf("rate %v with media_playback_speed 2, want 1 (ignoresPlaybackSpeedPref)", st.Rate)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(opened) == 0 || !strings.Contains(opened[0], fid) && !strings.Contains(opened[0], "audio_message") {
		t.Errorf("the player read %v, not the uploaded file", opened)
	}
}
