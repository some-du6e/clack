package videoplayer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	gkey "gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/media"
	"github.com/some-du6e/clack/internal/media/goaudio"
	"github.com/some-du6e/clack/internal/media/mediatest"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestPlayerPlayback(t *testing.T) {
	t.Run("AudioTiles", testAudioTiles)
	t.Run("AudioClipPlaysAndFallsBack", testAudioClipPlaysAndFallsBack)
	t.Run("AudioMP3Plays", testAudioMP3Plays)
	t.Run("AudioSpeedPref", testAudioSpeedPref)
	t.Run("AudioScrubPlaysFromThere", testAudioScrubPlaysFromThere)
	t.Run("AudioShownTime", testAudioShownTime)
	t.Run("AudioLayout", testAudioLayout)
	t.Run("AudioSource", testAudioSource)
	t.Run("AudioRepaintsWhilePlaying", testAudioRepaintsWhilePlaying)
	t.Run("AudioDoesNotDock", testAudioDoesNotDock)
	t.Run("AutoplayPausesTheOtherOnceItPlays", testAutoplayPausesTheOtherOnceItPlays)
	t.Run("ControlsKeys", testControlsKeys)
	t.Run("CornerDockButton", testCornerDockButton)
	t.Run("ControlTooltips", testControlTooltips)
	t.Run("OverlayActiveWhileMenuOpen", testOverlayActiveWhileMenuOpen)
	t.Run("MediaTile", testMediaTile)
	t.Run("ClickMountsAndToggles", testClickMountsAndToggles)
	t.Run("OnePlaysAtATime", testOnePlaysAtATime)
	t.Run("OffscreenPausesThenCloses", testOffscreenPausesThenCloses)
	t.Run("VolumePrefs", testVolumePrefs)
	t.Run("ProgressAt", testProgressAt)
	t.Run("PillTime", testPillTime)
	t.Run("SliderValues", testSliderValues)
	t.Run("LoopAndExt", testLoopAndExt)
	t.Run("TileShowsServerProgress", testTileShowsServerProgress)
	t.Run("PlayerStartsAtServerProgress", testPlayerStartsAtServerProgress)
	t.Run("OverlaySizeClasses", testOverlaySizeClasses)
	t.Run("ControlsBarEmptyPartTakesNoClick", testControlsBarEmptyPartTakesNoClick)
	t.Run("VolumePopoverOpensFromMute", testVolumePopoverOpensFromMute)
}

// The audio player (audio.go: Slack's FileAudio → AudioPlayer) on Go
// audio, keeping time on its clock (no sound card), every URL serving one
// of mediatest's audio fixtures (3 s of tones): which files it takes, the
// click that mounts and plays (the aac rendition first, url_private when
// it doesn't decode here), the pause and the end, the media_playback_speed
// pref and who it applies to, the scrubber's seek, the time shown, and the
// geometry of both styles.

const (
	clipAAC = "https://files.slack.com/files-tmb/T1-F0CLIP-aac/audio_message.m4a"
	clipURL = "https://files.slack.com/files-pri/T1-F0CLIP/audio_message.webm"
	mp3URL  = "https://files.slack.com/files-pri/T1-F0MP3/standup.mp3"
)

func clipFile() *richtext.File {
	return &richtext.File{ID: "F0CLIP", Name: "audio_message.webm", Title: "Audio clip", Type: "webm", Mime: "audio/webm", Subtype: "slack_audio",
		IsAudio: true, DurationMS: 12000, URL: clipURL, MediaURL: clipAAC, Waveform: []int{4, 9, 18, 30, 44, 61, 72, 80, 66, 52, 47, 58, 70, 84, 95, 88}}
}

func mp3File() *richtext.File {
	return &richtext.File{ID: "F0MP3", Name: "standup.mp3", Title: "standup.mp3", Type: "mp3", Mime: "audio/mpeg", IsAudio: true,
		DurationMS: 154000, Size: 900 << 10, URL: mp3URL}
}

var (
	audioThemeOnce sync.Once
	audioTheme     *theme.Theme
)

// audioEnv is a controller on Go audio with no sound card, each URL in
// files serving its bytes; opened lists the URLs the players read.
type audioRig struct {
	c        *Controller
	p        *prefs
	mu       sync.Mutex
	opened   []string
	repaints atomic.Int64
}

func audioEnv(t *testing.T, exp func(string) string, files map[string][]byte) *audioRig {
	t.Helper()
	audioThemeOnce.Do(func() { audioTheme = theme.New(false) })
	if exp == nil {
		exp = func(string) string { return "off" }
	}
	r := &audioRig{p: &prefs{vals: map[string]json.RawMessage{}}}
	openers := map[string]*mediatest.Opener{}
	for u, b := range files {
		_, o := mediatest.Source("FAUD", b, false)
		openers[u] = o
	}
	noCard := func(func([]int16)) (io.Closer, error) { return nil, errors.New("no sound card (the test's)") }
	r.c = New(Env{
		Manager: media.NewManager(media.NewChain(nil, &goaudio.Backend{Output: noCard, Logf: t.Logf})),
		Open: func(ctx context.Context, u string, off int64) (io.ReadCloser, media.Info, error) {
			r.mu.Lock()
			r.opened = append(r.opened, u)
			r.mu.Unlock()
			o := openers[u]
			if o == nil {
				return nil, media.Info{Total: -1}, fmt.Errorf("no file at %s", u)
			}
			return o.Open(ctx, off)
		},
		Repaint:    func() { r.repaints.Add(1) },
		Pref:       r.p.get,
		SetPref:    r.p.set,
		Experiment: exp,
		Theme:      func() *theme.Theme { return audioTheme },
	})
	t.Cleanup(r.c.CloseAll)
	return r
}

func (r *audioRig) urls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, u := range r.opened {
		if len(out) == 0 || out[len(out)-1] != u {
			out = append(out, u)
		}
	}
	return out
}

func audioClick(c *Controller, r *Row, f *richtext.File) {
	c.Click(r.pane, r.ch, r.ts, f.ID)
}

// Audio files are the player's with Go audio alone, videos aren't (it
// plays no video), and an audio file with no URL stays a plain card.
func testAudioTiles(t *testing.T) {
	a := audioEnv(t, nil, nil)
	if a.c.Available() {
		t.Error("videos play in place with Go audio alone")
	}
	if !a.c.AudioAvailable() {
		t.Fatal("no audio player with Go audio")
	}
	r := a.c.Row("channel", "C1", "1.0", nil)
	if !r.MediaTile(clipFile(), 1, false) || !r.MediaTile(mp3File(), 1, false) {
		t.Error("an audio file isn't the player's")
	}
	if r.MediaTile(videoFile("F3"), 1, false) {
		t.Error("a video is a player's with Go audio alone")
	}
	none := mp3File()
	none.URL = ""
	if r.MediaTile(none, 1, false) {
		t.Error("an audio file with no URL is a player's")
	}
}

// The clip's first click mounts its player playing the aac rendition;
// Go audio has no AAC, so it plays url_private (its own webm) instead:
// the file's 3 s once its metadata came, not duration_ms's 12 s. The next
// click pauses it, the next plays on, and it plays to its end.
func testAudioClipPlaysAndFallsBack(t *testing.T) {
	a := audioEnv(t, nil, map[string][]byte{clipAAC: mediatest.TonesAAC, clipURL: mediatest.TonesWebM})
	c := a.c
	r := c.Row("channel", "C1", "1.0", nil)
	f := clipFile()
	frame(c, [2]any{r, f})
	if st := state(t, c, r, f); st.Mounted || st.Duration != 12*time.Second {
		t.Fatalf("before the click: %+v (want no player and duration_ms's 12 s)", st)
	}
	audioClick(c, r, f)
	waitFor(t, "playing", 10*time.Second, func() bool { st := state(t, c, r, f); return st.Playing && !st.Loading })
	st := state(t, c, r, f)
	switch got := a.urls(); {
	case goaudio.DecodesAAC(): // Media Foundation's decoder: the aac rendition plays
		if st.Alt || len(got) != 1 || got[0] != clipAAC {
			t.Errorf("read %v (url_private: %v), want the aac rendition alone", got, st.Alt)
		}
	case !st.Alt:
		t.Error("playing without having fallen back to url_private")
	case len(got) < 2 || got[0] != clipAAC || got[len(got)-1] != clipURL:
		t.Errorf("read %v, want the aac rendition, then url_private", got)
	}
	if st.Duration < 2950*time.Millisecond || st.Duration > 3050*time.Millisecond {
		t.Errorf("duration %v, want the file's 3 s", st.Duration)
	}
	if st.Err != 0 {
		t.Errorf("error %d after the fallback", st.Err)
	}
	audioClick(c, r, f)
	waitFor(t, "paused", 5*time.Second, func() bool { return !state(t, c, r, f).Playing })
	at := state(t, c, r, f).Player.State().Pos
	audioClick(c, r, f)
	waitFor(t, "playing again", 5*time.Second, func() bool { return state(t, c, r, f).Playing })
	if p := state(t, c, r, f).Player.State().Pos; p < at {
		t.Errorf("played on from %v, paused at %v", p, at)
	}
	waitFor(t, "the end", 8*time.Second, func() bool {
		st := state(t, c, r, f)
		return !st.Playing && st.Player != nil && st.Player.State().Ended
	})
}

// An mp3 with no aac rendition plays its url_private.
func testAudioMP3Plays(t *testing.T) {
	a := audioEnv(t, nil, map[string][]byte{mp3URL: mediatest.TonesMP3})
	c := a.c
	r := c.Row("channel", "C1", "1.0", nil)
	f := mp3File()
	frame(c, [2]any{r, f})
	audioClick(c, r, f)
	waitFor(t, "playing", 10*time.Second, func() bool { st := state(t, c, r, f); return st.Playing && !st.Loading })
	if st := state(t, c, r, f); st.Alt || st.Duration < 2950*time.Millisecond || st.Duration > 3100*time.Millisecond {
		t.Errorf("playing: %+v", st)
	}
}

// media_playback_speed (Cv's .25 to 2) is the clip's playbackRate (an
// audio message), not the mp3 card's unless transcribe_opt_in_ui_v2 is on;
// a value outside Cv is 1. At 2x the clip plays in half its time.
func testAudioSpeedPref(t *testing.T) {
	files := map[string][]byte{clipAAC: mediatest.TonesAAC, clipURL: mediatest.TonesWebM, mp3URL: mediatest.TonesMP3}
	a := audioEnv(t, nil, files)
	a.p.set("media_playback_speed", 2)
	c := a.c
	r := c.Row("channel", "C1", "1.0", nil)
	clip, mp3 := clipFile(), mp3File()
	frame(c, [2]any{r, clip}, [2]any{r, mp3})
	audioClick(c, r, clip)
	waitFor(t, "the clip playing", 10*time.Second, func() bool { st := state(t, c, r, clip); return st.Playing && !st.Loading })
	t0 := time.Now()
	if st := state(t, c, r, clip); st.Rate != 2 {
		t.Errorf("the clip's rate %v, want the pref's 2 (also after the fallback to url_private: %v)", st.Rate, st.Alt)
	}
	waitFor(t, "the clip's end", 8*time.Second, func() bool {
		st := state(t, c, r, clip)
		return st.Player != nil && st.Player.State().Ended
	})
	if took := time.Since(t0); took > 2800*time.Millisecond {
		t.Errorf("3 s at 2x took %v", took)
	}
	audioClick(c, r, mp3)
	waitFor(t, "the mp3 mounted", 5*time.Second, func() bool { return state(t, c, r, mp3).Mounted })
	if st := state(t, c, r, mp3); st.Rate != 1 {
		t.Errorf("the mp3 card's rate %v, want 1 (the pref is an audio message's)", st.Rate)
	}

	b := audioEnv(t, func(n string) string {
		if n == "transcribe_opt_in_ui_v2" {
			return "on"
		}
		return "off"
	}, files)
	b.p.set("media_playback_speed", "1.25")
	r2 := b.c.Row("channel", "C1", "2.0", nil)
	frame(b.c, [2]any{r2, mp3})
	audioClick(b.c, r2, mp3)
	waitFor(t, "the mp3 mounted", 5*time.Second, func() bool { return state(t, b.c, r2, mp3).Mounted })
	if st := state(t, b.c, r2, mp3); st.Rate != 1.25 {
		t.Errorf("with transcribe_opt_in_ui_v2 the card's rate is %v, want the pref's 1.25", st.Rate)
	}
	b.p.set("media_playback_speed", 3)
	b.c.mu.Lock()
	got := b.c.prefSpeedLocked()
	b.c.mu.Unlock()
	if got != 1 {
		t.Errorf("media_playback_speed 3 (not one of Cv) reads %v, want 1", got)
	}
}

// The scrubber's mousedown (setTime) on a player not mounted yet mounts
// one there, playing: the last second plays and the clip ends. The track
// maps the pointer to the time: its middle is half the duration.
func testAudioScrubPlaysFromThere(t *testing.T) {
	a := audioEnv(t, nil, map[string][]byte{mp3URL: mediatest.TonesMP3})
	c := a.c
	r := c.Row("channel", "C1", "1.0", nil)
	f := mp3File()
	layoutAt(c, r, f, image.Pt(426, 92))
	st := state(t, c, r, f)
	if st.AudioScrub.Empty() {
		t.Fatal("no scrubber laid out")
	}
	c.mu.Lock()
	tl := c.tiles[r.key(f)]
	z := tl.au.z
	mid := image.Pt((z.track.Min.X+z.track.Max.X)/2, (z.track.Min.Y+z.track.Max.Y)/2)
	if got := z.timeAt(mid, 3*time.Second); got < 1450*time.Millisecond || got > 1550*time.Millisecond {
		t.Errorf("the track's middle is %v of 3 s", got)
	}
	c.audioSeekLocked(tl, 2*time.Second)
	c.mu.Unlock()
	waitFor(t, "playing", 10*time.Second, func() bool { st := state(t, c, r, f); return st.Playing && !st.Loading })
	t0 := time.Now()
	if p := state(t, c, r, f).Player.State().Pos; p < 1950*time.Millisecond {
		t.Errorf("playing from %v, want the scrubber's 2 s", p)
	}
	waitFor(t, "the end", 6*time.Second, func() bool {
		st := state(t, c, r, f)
		return st.Player != nil && st.Player.State().Ended
	})
	if took := time.Since(t0); took > 2500*time.Millisecond {
		t.Errorf("the last second took %v", took)
	}
}

// The time shown (eW) is the duration until the player was used, then
// the position.
func testAudioShownTime(t *testing.T) {
	a := audioEnv(t, nil, map[string][]byte{clipAAC: mediatest.TonesAAC, clipURL: mediatest.TonesWebM})
	c := a.c
	r := c.Row("channel", "C1", "1.0", nil)
	f := clipFile()
	frame(c, [2]any{r, f})
	c.mu.Lock()
	tl := c.tiles[r.key(f)]
	if tl.au == nil {
		tl.au = &audioState{}
	}
	before := tl.shownTime()
	c.mu.Unlock()
	if before != 12*time.Second {
		t.Errorf("before a click the time shows %v, want duration_ms's 12 s", before)
	}
	audioClick(c, r, f)
	c.mu.Lock()
	after := tl.shownTime()
	c.mu.Unlock()
	if after >= time.Second {
		t.Errorf("after the click the time shows %v, want the position (about 0), not the duration", after)
	}
}

// Both styles as Slack lays them out (1 px a dp): the clip's flat row
// (426×60: the 34px play button in the 12px padding and 1px border, the
// waveform scrubber 12px after it, the 32px More at the right) and the
// card (426×92: the 36px play button, then the 18px scrubber row 12px
// below it).
func testAudioLayout(t *testing.T) {
	a := audioEnv(t, nil, nil)
	c := a.c
	r := c.Row("channel", "C1", "1.0", nil)
	clip, mp3 := clipFile(), mp3File()
	layoutAt(c, r, clip, image.Pt(426, 60))
	c.mu.Lock()
	z := c.tiles[r.key(clip)].au.z
	c.mu.Unlock()
	if z.play != image.Rect(13, 13, 47, 47) {
		t.Errorf("the clip's play button %v, want (13,13)-(47,47)", z.play)
	}
	if z.scrub.Min.X != 59 || z.scrub.Dy() != 34 || z.scrub.Dx() < 200 {
		t.Errorf("the clip's scrubber %v", z.scrub)
	}
	if z.more.Dx() != 32 || z.more.Max.X != 413 {
		t.Errorf("the clip's More %v, want 32px at the right", z.more)
	}
	if z.speed.Empty() || z.speed.Max.X > z.more.Min.X-8 || z.speed.Dy() != 28 {
		t.Errorf("the clip's speed control %v (More %v)", z.speed, z.more)
	}
	if !z.transcript.Empty() {
		t.Errorf("a transcript button %v with no team pref", z.transcript)
	}
	layoutAt(c, r, mp3, image.Pt(426, 92))
	c.mu.Lock()
	z = c.tiles[r.key(mp3)].au.z
	c.mu.Unlock()
	if z.play != image.Rect(13, 13, 49, 49) {
		t.Errorf("the card's play button %v, want (13,13)-(49,49)", z.play)
	}
	if z.scrub.Min != image.Pt(13, 61) || z.scrub.Dy() != 18 || z.scrub.Dx() < 300 {
		t.Errorf("the card's scrubber %v, want from (13,61), 18px tall", z.scrub)
	}
	if !z.speed.Empty() || !z.more.Empty() {
		t.Errorf("the card has a speed control %v or More %v without transcribe_opt_in_ui_v2", z.speed, z.more)
	}
}

// The player's source: the demuxer from the URL's extension (the aac
// rendition is an m4a), else the filetype.
func testAudioSource(t *testing.T) {
	f := clipFile()
	for _, tc := range []struct {
		u         string
		ext, mime string
	}{
		{clipAAC, "m4a", "audio/mp4"},
		{clipURL, "webm", "audio/webm"},
		{mp3URL, "mp3", "audio/mpeg"},
		{"https://files.slack.com/files-tmb/T1-F0CLIP-aac/download", "m4a", "audio/mp4"}, // the aac rendition with no extension
		{"https://files.slack.com/files-pri/T1-F0CLIP/download", "webm", "audio/webm"},   // url_private: the filetype
	} {
		u := tc.u
		g := *f
		switch u {
		case "https://files.slack.com/files-tmb/T1-F0CLIP-aac/download":
			g.MediaURL = u
		case "https://files.slack.com/files-pri/T1-F0CLIP/download":
			g.URL = u
		}
		src := audioSource(&g, u)
		if src.Ext != tc.ext || src.Mime != tc.mime || src.FileID != f.ID {
			t.Errorf("%s: %+v, want %s %s", u, src, tc.ext, tc.mime)
		}
	}
}

// A playing clip repaints with every time update, the pointer elsewhere:
// its time and its waveform's fill move on (the review of c38b91b8: they
// froze once the pointer left, the repaint being the video overlay's,
// which shows only while hovered).
func testAudioRepaintsWhilePlaying(t *testing.T) {
	a := audioEnv(t, nil, map[string][]byte{clipAAC: mediatest.TonesAAC, clipURL: mediatest.TonesWebM})
	c := a.c
	r := c.Row("channel", "C1", "1.0", nil)
	f := clipFile()
	frame(c, [2]any{r, f})
	audioClick(c, r, f)
	waitFor(t, "playing", 10*time.Second, func() bool { st := state(t, c, r, f); return st.Playing && !st.Loading })
	if st := state(t, c, r, f); st.Hover {
		t.Fatal("hovered: the test needs the pointer elsewhere")
	}
	before := a.repaints.Load()
	time.Sleep(900 * time.Millisecond) // three of the 250 ms time updates at least
	if n := a.repaints.Load() - before; n < 2 {
		t.Errorf("%d repaints in 900 ms of playing, want one a time update", n)
	}
}

// A playing clip never docks into the mini player (Slack's message
// lists give FileAudio no onOpenMiniPlayer): scrolled under 10% it plays
// on; its message gone, it stops.
func testAudioDoesNotDock(t *testing.T) {
	a := audioEnv(t, func(string) string { return "on" }, map[string][]byte{clipAAC: mediatest.TonesAAC, clipURL: mediatest.TonesWebM})
	c := a.c
	if !c.PipOn() {
		t.Fatal("clips_pip is off: the test needs it on")
	}
	r := c.Row("channel", "C1", "1.0", nil)
	f := clipFile()
	frame(c, [2]any{r, f})
	audioClick(c, r, f)
	waitFor(t, "playing", 10*time.Second, func() bool { st := state(t, c, r, f); return st.Playing && !st.Loading })
	r.MediaVisible(f, 0.05) // the observer's first report: skipped
	r.MediaVisible(f, 0.5)
	r.MediaVisible(f, 0.05)
	if _, m, ok := c.Pip(); ok {
		t.Fatalf("scrolled away while playing, the clip docked: %+v", m)
	}
	time.Sleep(100 * time.Millisecond)
	if !state(t, c, r, f).Playing {
		t.Error("scrolled away, the clip stopped (it plays on)")
	}
	frame(c) // another conversation
	if _, m, ok := c.Pip(); ok {
		t.Fatalf("its message gone while playing, the clip docked: %+v", m)
	}
	waitFor(t, "the clip paused with its message gone", 5*time.Second, func() bool { return !state(t, c, r, f).Playing })
}

// Round 4, step 4: a video that starts pauses the one playing only once
// it has the data to play. Chromium fires <video autoplay>'s play when
// enough data has come, and fIJO's onPlay (tI) is where it calls
// bxCZ.playbackStarted; before, the other video paused at the click.

func testAutoplayPausesTheOtherOnceItPlays(t *testing.T) {
	c, _ := slowEnv(t, 250*time.Millisecond, media.FakeOptions{}) // every read waits: a new player loads a while
	a, fa := c.Row("channel", "C1", "1.0", nil), videoFile("FA")
	b, fb := c.Row("channel", "C1", "2.0", nil), videoFile("FB")
	frame(c, [2]any{a, fa}, [2]any{b, fb})
	click(c, a, fa)
	waitForTile(t, c, a, fa, "A playing", 15*time.Second, func() bool { st := state(t, c, a, fa); return st.Playing && !st.Loading })
	click(c, b, fb)
	time.Sleep(150 * time.Millisecond)
	if !state(t, c, b, fb).Loading {
		t.Skip("B loaded within 150 ms")
	}
	if !state(t, c, a, fa).Playing {
		t.Error("A paused at B's click, B still loading: it plays on until B plays")
	}
	waitForTile(t, c, b, fb, "B playing", 15*time.Second, func() bool { st := state(t, c, b, fb); return st.Playing && !st.Loading })
	waitForTile(t, c, a, fa, "A paused once B plays", 5*time.Second, func() bool { return !state(t, c, a, fa).Playing })
	// a click on a loaded, paused video pauses the other at once (play()
	// on a video with its data fires play then)
	click(c, a, fa)
	waitForTile(t, c, a, fa, "A playing again", 5*time.Second, func() bool { return state(t, c, a, fa).Playing })
	waitForTile(t, c, b, fb, "B paused at once", 2*time.Second, func() bool { return !state(t, c, b, fb).Playing })
}

// Round 4, step 3: the controls' keyboard and focus (keys.go), the
// corner's Dock to corner (PipButton) and the controls' tooltips (Kit's
// Tooltip on ToggleMute, FullscreenButton, PipButton and
// VideoActionsButton). Before, nothing on the player took the focus or a
// key, and the corner had Expand and More actions only.

// cornerHost is a row host with the corner's every action.
type cornerHost struct {
	menuHost
	mu       sync.Mutex
	expanded int
}

func (h *cornerHost) ExpandVideo(f *richtext.File, at time.Duration, autoplay bool) bool {
	h.mu.Lock()
	h.expanded++
	h.mu.Unlock()
	return true
}

func (g *tileRig) tileOf() *tile {
	g.c.mu.Lock()
	defer g.c.mu.Unlock()
	return g.c.tiles[g.r.key(g.f)]
}

// focusOn gives control i the focus, as Tab reaching it does.
func (g *tileRig) focusOn(i int) {
	t := g.tileOf()
	g.focus = &t.ftags[i]
	g.frame()
	g.frame()
}

func (g *tileRig) press(k gkey.Name, mods gkey.Modifiers) {
	g.router.Queue(gkey.Event{Name: k, Modifiers: mods, State: gkey.Press}, gkey.Event{Name: k, Modifiers: mods, State: gkey.Release})
	g.frame()
	g.frame()
}

func near(a, b time.Duration) bool { return a-b < 60*time.Millisecond && b-a < 60*time.Millisecond }

func testControlsKeys(t *testing.T) {
	c, p := fakeEnv(t)
	h := &cornerHost{}
	g := &tileRig{c: c, r: c.Row("channel", "C1", "1.0", h), f: videoFile("F1"), size: image.Pt(480, 270), at: time.Second}
	g.frame()
	g.frame()

	// the scrubber (X7vT): → a second, Shift+→ a tenth, Home the start
	g.focusOn(fScrub)
	if st := state(t, c, g.r, g.f); !st.Active {
		t.Error("the scrubber has the focus and the controls are hidden (fIJO's onFocus keeps them)")
	}
	g.press(gkey.NameRightArrow, 0)
	if st := state(t, c, g.r, g.f); !near(st.Elapsed, time.Second) || !st.Mounted || st.Playing {
		t.Errorf("→ on the scrubber: %+v, want the time at 1s, the player mounted, not playing", st)
	}
	waitForTile(t, c, g.r, g.f, "the player at 1s", 5*time.Second, func() bool { g.frame(); return near(state(t, c, g.r, g.f).Elapsed, time.Second) })
	g.press(gkey.NameRightArrow, gkey.ModShift)
	waitForTile(t, c, g.r, g.f, "Shift+→: 1.1s", 5*time.Second, func() bool { g.frame(); return near(state(t, c, g.r, g.f).Elapsed, 1100*time.Millisecond) })
	g.press(gkey.NameHome, 0)
	waitForTile(t, c, g.r, g.f, "Home: the start", 5*time.Second, func() bool { g.frame(); return state(t, c, g.r, g.f).Elapsed < 60*time.Millisecond })

	// the volume: the mute's focus opens the slider; ↓ a hundredth,
	// PageDown a tenth, Home mutes
	g.focusOn(fMute)
	if st := state(t, c, g.r, g.f); !st.VolumeOpen {
		t.Error("the mute has the focus and the slider is closed (--keyboard_focus:focus-within opens it)")
	}
	g.press(gkey.NameSpace, 0)
	if muted, _ := c.Volume(); !muted {
		t.Error("Space on the mute: not muted")
	}
	g.press(gkey.NameReturn, 0)
	if muted, _ := c.Volume(); muted {
		t.Error("Enter on the mute: still muted")
	}
	g.focusOn(fSlider)
	g.press(gkey.NameDownArrow, 0)
	if _, v := c.Volume(); v != 0.99 {
		t.Errorf("↓ on the volume: %v, want 0.99", v)
	}
	g.press(gkey.NamePageDown, 0)
	if _, v := c.Volume(); v != 0.89 {
		t.Errorf("PageDown: %v, want 0.89", v)
	}
	g.press(gkey.NameHome, 0)
	if muted, _ := c.Volume(); !muted {
		t.Error("Home on the volume: 0 mutes")
	}
	if w := p.writes(); !slices.Contains(w, "media_volume=0.99") || !slices.Contains(w, "media_volume=0.89") {
		t.Errorf("the volume keys wrote %v, want each change's media_volume", w)
	}

	// the pill: Space plays, Enter pauses
	g.focusOn(fPill)
	g.press(gkey.NameSpace, 0)
	waitForTile(t, c, g.r, g.f, "playing from the pill's Space", 10*time.Second, func() bool { g.frame(); return state(t, c, g.r, g.f).Playing })
	g.press(gkey.NameReturn, 0)
	waitForTile(t, c, g.r, g.f, "paused from the pill's Enter", 5*time.Second, func() bool { g.frame(); return !state(t, c, g.r, g.f).Playing })

	// the corner: More actions and Expand by Enter
	g.focusOn(fMore)
	g.press(gkey.NameReturn, 0)
	h.menuHost.mu.Lock()
	opened := h.menuHost.opened
	h.menuHost.mu.Unlock()
	if opened != 1 {
		t.Errorf("Enter on More actions opened %d menus", opened)
	}
	g.focusOn(fExpand)
	g.press(gkey.NameSpace, 0)
	h.mu.Lock()
	ex := h.expanded
	h.mu.Unlock()
	if ex != 1 {
		t.Errorf("Space on Expand expanded %d times", ex)
	}
	// Dock to corner by Enter
	g.focusOn(fDock)
	g.press(gkey.NameReturn, 0)
	if _, _, ok := c.Pip(); !ok || c.PipTrigger() != "manual" {
		t.Errorf("Enter on Dock to corner: docked %v by %q, want manual", ok, c.PipTrigger())
	}
}

// The corner holds Expand, Dock to corner and More actions, right to
// left 2px apart, with clips_pip on and the player wider than 154px;
// Dock to corner's click docks it, playing on if it played. Without
// clips_pip there's none.
func testCornerDockButton(t *testing.T) {
	c, _ := fakeEnv(t)
	g := &tileRig{c: c, r: c.Row("channel", "C1", "1.0", &cornerHost{}), f: videoFile("F1"), size: image.Pt(480, 270), at: time.Second}
	g.frame()
	g.ev(pointer.Move, image.Pt(240, 100), 0)
	z := g.zones()
	if z.dock.Empty() || z.expand.Max.X+2 != z.dock.Min.X || z.dock.Max.X+2 != z.more.Min.X {
		t.Fatalf("the corner: Expand %v, Dock %v, More %v, want them in a row 2px apart", z.expand, z.dock, z.more)
	}
	click(c, g.r, g.f)
	waitTilePlaying(t, c, g.r, g.f, g.frame)
	d := z.dock.Min.Add(z.dock.Max).Div(2)
	g.ev(pointer.Move, d, 0)
	g.ev(pointer.Press, d, pointer.ButtonPrimary)
	g.ev(pointer.Release, d, 0)
	if _, _, ok := c.Pip(); !ok || c.PipTrigger() != "manual" {
		t.Fatalf("the Dock to corner click: docked %v by %q", ok, c.PipTrigger())
	}
	waitPipPlaying(t, c, [2]any{g.r, g.f})

	off, _ := fakeEnvExp(t, func(name string) string {
		if name == "clips_pip" {
			return "off"
		}
		return "on"
	})
	o := &tileRig{c: off, r: off.Row("channel", "C1", "1.0", &cornerHost{}), f: videoFile("F1"), size: image.Pt(480, 270), at: time.Second}
	o.frame()
	o.ev(pointer.Move, image.Pt(240, 100), 0)
	if z := o.zones(); !z.dock.Empty() {
		t.Errorf("Dock to corner %v without clips_pip", z.dock)
	}
}

// The controls' tooltips: Mute or Unmute (60ms, below with the vertical
// volume), Expand, Dock to corner and More actions (above).
func testControlTooltips(t *testing.T) {
	_, o := mediatest.Source("FVT", mediatest.GreyGreyRed, false)
	pr := &prefs{vals: map[string]json.RawMessage{}}
	type tip struct {
		label string
		below bool
		delay time.Duration
	}
	var mu sync.Mutex
	shown := map[string]tip{}
	c := New(Env{
		Manager: media.NewManager(media.NewFake(media.FakeOptions{Log: func(string, ...any) {}})),
		Open: func(ctx context.Context, _ string, off int64) (io.ReadCloser, media.Info, error) {
			return o.Open(ctx, off)
		},
		Pref: pr.get, SetPref: pr.set, Experiment: func(string) string { return "on" },
		Tooltip: func(gtx layout.Context, id any, hovered bool, r image.Rectangle, below bool, delay time.Duration, label string) {
			if hovered {
				mu.Lock()
				shown[label] = tip{label, below, delay}
				mu.Unlock()
			}
		},
	})
	t.Cleanup(c.CloseAll)
	g := &tileRig{c: c, r: c.Row("channel", "C1", "1.0", &cornerHost{}), f: videoFile("F1"), size: image.Pt(480, 270), at: time.Second}
	g.frame()
	g.ev(pointer.Move, image.Pt(240, 100), 0)
	z := g.zones()
	for _, w := range []struct {
		r     image.Rectangle
		label string
		delay time.Duration
	}{{z.mute, "Mute", 60 * time.Millisecond}, {z.expand, "Expand", 0}, {z.dock, "Dock to corner", 0}, {z.more, "More actions", 0}} {
		g.ev(pointer.Move, w.r.Min.Add(w.r.Max).Div(2), 0)
		g.frame()
		mu.Lock()
		got, ok := shown[w.label]
		mu.Unlock()
		if !ok || got.below || got.delay != w.delay {
			t.Errorf("hovering %v: tooltip %+v (%v), want %q above after %v", w.r, got, ok, w.label, w.delay)
		}
	}
}

// tileActive is whether the overlay shows its controls (State.Active).
func tileActive(st State) bool { return st.Active }

// Round 3's review, a MINOR: the overlay stays active while its More
// actions menu is open (frPc's onPopoverOpen keeps fIJO's --active), so
// its controls don't vanish under the menu when the pointer moves onto
// it. tileActive is menu_hooks_test.go's.

// menuHost records the menus the corner opens.
type menuHost struct {
	mu      sync.Mutex
	opened  int
	onClose func()
}

func (h *menuHost) OpenFile(*richtext.File) {}
func (h *menuHost) FileAction(a richview.FileAction, f *richtext.File, btn image.Rectangle) {
	h.mu.Lock()
	h.opened++
	h.mu.Unlock()
}
func (h *menuHost) OpenFileMenu(f *richtext.File, win, view image.Rectangle, onClose func()) bool {
	h.mu.Lock()
	h.opened++
	h.onClose = onClose
	h.mu.Unlock()
	return true
}

func testOverlayActiveWhileMenuOpen(t *testing.T) {
	c, _ := slowEnv(t, 0, media.FakeOptions{})
	h := &menuHost{}
	r := c.Row("channel", "C1", "1.0", h)
	f := videoFile("F1")
	var router input.Router
	var ops op.Ops
	now := time.Now()
	frame := func() {
		ops.Reset()
		now = now.Add(20 * time.Millisecond)
		gtx := layout.Context{Ops: &ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(480, 270)), Source: router.Source()}
		c.BeginFrame()
		r.LayoutMedia(gtx, richview.MediaSlot{File: f, Poster: image.Rect(0, 0, 480, 270)})
		c.EndFrame()
		router.Frame(&ops)
	}
	frame()
	at := time.Second
	ev := func(k pointer.Kind, p image.Point, btn pointer.Buttons) {
		at += 30 * time.Millisecond
		router.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Buttons: btn, Position: f32.Pt(float32(p.X), float32(p.Y)), Time: at})
		frame()
	}
	ev(pointer.Move, image.Pt(240, 100), 0)
	frame()
	more := state(t, c, r, f).More
	if more.Empty() {
		t.Fatal("no More actions in the corner")
	}
	m := more.Min.Add(more.Max).Div(2)
	ev(pointer.Move, m, 0)
	ev(pointer.Press, m, pointer.ButtonPrimary)
	ev(pointer.Release, m, 0)
	h.mu.Lock()
	opened := h.opened
	h.mu.Unlock()
	if opened != 1 {
		t.Fatalf("%d menus opened, want More actions'", opened)
	}
	ev(pointer.Move, image.Pt(600, 100), 0) // onto the menu, off the tile
	frame()
	if !tileActive(state(t, c, r, f)) {
		t.Error("the pointer went onto the open menu and the overlay's controls hid")
	}
	h.mu.Lock()
	closeMenu := h.onClose
	h.mu.Unlock()
	if closeMenu != nil {
		closeMenu()
		frame()
		if tileActive(state(t, c, r, f)) {
			t.Error("the menu closed with the pointer away, and the overlay stays active")
		}
	}
}

// prefs is an account's prefs as users.prefs.set leaves them, at once.
type prefs struct {
	mu   sync.Mutex
	vals map[string]json.RawMessage
	sets []string
}

func (p *prefs) get(name string) (json.RawMessage, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.vals[name]
	return v, ok
}

func (p *prefs) set(name string, v any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b, _ := json.Marshal(v)
	p.vals[name] = b
	p.sets = append(p.sets, name+"="+string(b))
}

func (p *prefs) writes() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.sets...)
}

// fakeEnv is a controller on the fake backend, the fixture behind every
// URL, with every experiment on.
func fakeEnv(t *testing.T) (*Controller, *prefs) {
	t.Helper()
	return fakeEnvExp(t, func(string) string { return "on" })
}

// fakeEnvExp is fakeEnv with exp's experiments.
func fakeEnvExp(t *testing.T, exp func(string) string) (*Controller, *prefs) {
	t.Helper()
	_, o := mediatest.Source("FVP", mediatest.GreyGreyRed, false)
	p := &prefs{vals: map[string]json.RawMessage{}}
	c := New(Env{
		Manager: media.NewManager(media.NewFake(media.FakeOptions{Log: func(string, ...any) {}})),
		Open: func(ctx context.Context, _ string, off int64) (io.ReadCloser, media.Info, error) {
			return o.Open(ctx, off)
		},
		Pref:       p.get,
		SetPref:    p.set,
		Experiment: exp,
	})
	t.Cleanup(c.CloseAll)
	return c, p
}

// fakeEnvSlow is fakeEnv with a source of its own per file, each file's
// reads waiting slow[its id] (a network, or a runner, that slow).
func fakeEnvSlow(t *testing.T, slow map[string]time.Duration) *Controller {
	t.Helper()
	var mu sync.Mutex
	openers := map[string]*mediatest.Opener{}
	p := &prefs{vals: map[string]json.RawMessage{}}
	c := New(Env{
		Manager: media.NewManager(media.NewFake(media.FakeOptions{Log: func(string, ...any) {}})),
		Open: func(ctx context.Context, u string, off int64) (io.ReadCloser, media.Info, error) {
			mu.Lock()
			o := openers[u]
			if o == nil {
				_, o = mediatest.Source("FVP", mediatest.GreyGreyRed, false)
				for id, d := range slow {
					if strings.Contains(u, "-"+id+"/") {
						o.Delay = d
					}
				}
				openers[u] = o
			}
			mu.Unlock()
			return o.Open(ctx, off)
		},
		Pref:       p.get,
		SetPref:    p.set,
		Experiment: func(string) string { return "on" },
	})
	t.Cleanup(c.CloseAll)
	return c
}

func videoFile(id string) *richtext.File {
	return &richtext.File{ID: id, Name: "clip.mp4", Type: "mp4", Mime: "video/mp4", IsVideo: true, DurationMS: 83000,
		URL: "https://files.slack.com/files-pri/T1-" + id + "/clip.mp4"}
}

// frame is a full layout that lays the rows' tiles out (BeginFrame, the
// tiles, EndFrame).
func frame(c *Controller, tiles ...[2]any) {
	c.BeginFrame()
	c.mu.Lock()
	for _, rt := range tiles {
		r, f := rt[0].(*Row), rt[1].(*richtext.File)
		t := c.tileLocked(r.key(f), f)
		t.laid = c.frame
		c.pendingResumeLocked(t) // as the overlay's layout: a closed mini player's time
	}
	c.mu.Unlock()
	c.EndFrame()
}

func click(c *Controller, r *Row, f *richtext.File) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clickLocked(c.tileLocked(r.key(f), f))
}

func state(t *testing.T, c *Controller, r *Row, f *richtext.File) State {
	t.Helper()
	st, ok := c.TileState(r.pane, r.ch, r.ts, f.ID)
	if !ok {
		t.Fatalf("no tile for %s in %s", f.ID, r.ts)
	}
	return st
}

func waitFor(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	for dl := time.Now().Add(d); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(dl) {
			t.Fatalf("no %s within %v", what, d)
		}
	}
}

// strictWaits (CLACK_VP_STRICT_WAITS=1) gives waitForTile the plain wall
// time it replaced: the red side of its proof under load.
var strictWaits = os.Getenv("CLACK_VP_STRICT_WAITS") != ""

// waitForTile is waitFor for r's tile of f, on the tile's own progress
// rather than a span of wall time: d is how long it may go neither loading
// nor ok. While it loads (the spinner, or its player waiting for data) the
// wait goes on, up to a minute for a hang. A player starts once it has read
// its file's metadata, on the runner's CPU, and on a loaded runner that
// went past 5 s (train-143's TestOnePlaysAtATime, α.133's
// TestCornerDockButton). A failure says what the tile and its player were
// doing.
func waitForTile(t *testing.T, c *Controller, r *Row, f *richtext.File, what string, d time.Duration, ok func() bool) {
	t.Helper()
	start := time.Now()
	var still time.Time // since the tile last loaded
	for !ok() {
		st := state(t, c, r, f)
		switch {
		case strictWaits:
			if time.Since(start) > d {
				t.Fatalf("no %s within %v (strict): %s", what, d, tileReport(st))
			}
		case tileLoading(st):
			still = time.Time{}
		case still.IsZero():
			still = time.Now()
		case time.Since(still) > d:
			t.Fatalf("no %s: %v without it, the video not loading: %s", what, d, tileReport(st))
		}
		if time.Since(start) > time.Minute {
			t.Fatalf("no %s within a minute, the video loading all along: %s", what, tileReport(st))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// tileLoading is whether st's video is still coming: the spinner, or its
// player waiting for data to play.
func tileLoading(st State) bool {
	return st.Loading || st.Player != nil && st.Player.State().Waiting
}

// tileReport is a tile's state and its player's, for a failure.
func tileReport(st State) string {
	s := fmt.Sprintf("the tile mounted %v, playing %v, loading %v, played %v, error %d, at %v of %v",
		st.Mounted, st.Playing, st.Loading, st.Played, st.Err, st.Elapsed, st.Duration)
	if p := st.Player; p != nil {
		ps, x := p.State(), p.Stats()
		s += fmt.Sprintf("; its player paused %v, waiting %v, ended %v, ready %d, error %d, at %v; %d requests, %d bytes read, %d events dropped, %d frames, %d ticks",
			ps.Paused, ps.Waiting, ps.Ended, ps.Ready, ps.Err, ps.Pos, x.Requests, x.BytesRead, x.Dropped, x.Frames, x.Ticks)
	}
	return s
}

// A lone playable video plays in place; a gallery's tiles and the "+ N"
// tile stay as they were (their click opens the media viewer in Slack).
func testMediaTile(t *testing.T) {
	c, _ := fakeEnv(t)
	r := c.Row("channel", "C1", "1.0", nil)
	f := videoFile("F1")
	if !r.MediaTile(f, 1, false) {
		t.Error("a lone video isn't a player's")
	}
	if r.MediaTile(f, 2, false) || r.MediaTile(f, 1, true) {
		t.Error("a gallery's tile, or the + N tile, plays in place")
	}
	img := &richtext.File{ID: "F2", IsImage: true, URL: "https://files.slack.com/x.png"}
	if r.MediaTile(img, 1, false) {
		t.Error("an image is a player's")
	}
	none := New(Env{Manager: media.NewManager(nil)})
	if none.Available() && media.Available() != nil {
		t.Error("available with no backend")
	}
}

// The first click mounts a player with autoplay, the spinner showing
// until it plays; the next pauses it and the next plays on (tE).
func testClickMountsAndToggles(t *testing.T) {
	c, _ := fakeEnv(t)
	r := c.Row("channel", "C1", "1.0", nil)
	f := videoFile("F1")
	frame(c, [2]any{r, f})
	if st := state(t, c, r, f); st.Mounted || st.Played {
		t.Fatalf("a player before the click: %+v", st)
	}
	click(c, r, f)
	if st := state(t, c, r, f); !st.Mounted || !st.Loading {
		t.Fatalf("after the click: %+v, want mounted with the spinner", st)
	}
	waitForTile(t, c, r, f, "playing", 5*time.Second, func() bool { st := state(t, c, r, f); return st.Playing && !st.Loading })
	if d := state(t, c, r, f).Duration; d < 2950*time.Millisecond || d > 3050*time.Millisecond {
		t.Errorf("duration %v, want the fixture's 3 s (not duration_ms's 1:23) once its metadata came", d)
	}
	click(c, r, f)
	waitForTile(t, c, r, f, "paused", 5*time.Second, func() bool { return !state(t, c, r, f).Playing })
	at := state(t, c, r, f).Elapsed
	click(c, r, f)
	waitForTile(t, c, r, f, "playing again", 5*time.Second, func() bool { return state(t, c, r, f).Playing })
	if st := state(t, c, r, f); st.Elapsed < at {
		t.Errorf("played on from %v, after pausing at %v", st.Elapsed, at)
	}
}

// One video plays at a time (MediaPlaybackCoordinator): the second's play
// pauses the first. The first plays once its data is in: its play event
// comes at once, and the spinner goes when it plays. Waiting only for the
// play event, the test clicked the second while the first still loaded,
// and when the first's data came its start paused the second, as Slack's
// coordinator does (an autoplay's start pauses the others): the second,
// paused while it waited, never played. A loaded runner's metadata came
// that late (train-143, 44970400272: "no the second playing within 5s");
// "late" gives that order every time.
func testOnePlaysAtATime(t *testing.T) {
	for _, tc := range []struct {
		name         string
		first, other time.Duration // each Read of the file's body waits this
	}{
		{"at once", 0, 0},
		{"the first's data late", 300 * time.Millisecond, 600 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f1, f2 := videoFile("F1"), videoFile("F2")
			c := fakeEnvSlow(t, map[string]time.Duration{f1.ID: tc.first, f2.ID: tc.other})
			r1, r2 := c.Row("channel", "C1", "1.0", nil), c.Row("channel", "C1", "2.0", nil)
			frame(c, [2]any{r1, f1}, [2]any{r2, f2})
			click(c, r1, f1)
			waitForTile(t, c, r1, f1, "the first playing", 5*time.Second, func() bool { st := state(t, c, r1, f1); return st.Playing && !st.Loading })
			click(c, r2, f2)
			waitForTile(t, c, r2, f2, "the second playing", 5*time.Second, func() bool { st := state(t, c, r2, f2); return st.Playing && !st.Loading })
			waitForTile(t, c, r1, f1, "the first paused", 5*time.Second, func() bool { return !state(t, c, r1, f1).Playing })
		})
	}
}

// Without clips_pip (no mini player), a playing video the list shows
// under 10% of plays on (YPBt's observer isn't active); one the layout no
// longer draws pauses, then closes after unmountAfter, keeping where it
// was (React unmounting its row); the next player starts there.
func testOffscreenPausesThenCloses(t *testing.T) {
	defer func(d time.Duration) { unmountAfter = d }(unmountAfter)
	unmountAfter = 300 * time.Millisecond
	c, _ := fakeEnvExp(t, func(name string) string {
		if name == "clips_pip" {
			return "off"
		}
		return "on"
	})
	r := c.Row("channel", "C1", "1.0", nil)
	f := videoFile("F1")
	frame(c, [2]any{r, f})
	click(c, r, f)
	waitForTile(t, c, r, f, "playing", 5*time.Second, func() bool { return state(t, c, r, f).Playing })
	r.MediaVisible(f, 0.5)
	r.MediaVisible(f, 0.05)
	time.Sleep(100 * time.Millisecond)
	if st := state(t, c, r, f); !st.Playing || st.InPip {
		t.Fatalf("under 10%% visible without clips_pip: %+v, want it playing on", st)
	}
	time.Sleep(300 * time.Millisecond)
	frame(c) // a layout that doesn't draw it: another conversation
	waitForTile(t, c, r, f, "paused off the screen", 5*time.Second, func() bool { return !state(t, c, r, f).Playing })
	at := state(t, c, r, f).Elapsed
	waitFor(t, "closed", 5*time.Second, func() bool { return c.Mounted() == 0 })
	if p, ok := c.Progress(f.ID); !ok || p < at-50*time.Millisecond || p <= 0 {
		t.Errorf("progress %v (%v), want where it stopped, %v", p, ok, at)
	}
	frame(c, [2]any{r, f}) // back: the poster with the time played
	st := state(t, c, r, f)
	if st.Mounted || !st.Played || st.Elapsed <= 0 {
		t.Errorf("laid out again after closing: %+v, want the poster with the time played", st)
	}
	if got := pillTime(c.tiles[r.key(f)], false); got != clock(st.Elapsed) {
		t.Errorf("the pill reads %q, want the time played %q", got, clock(st.Elapsed))
	}
}

// ToggleMute and the volume slider write media_muted and media_volume as
// Slack's do: the click flips the mute; a volume of 0 mutes, any other
// unmutes, and a dragged volume is written once, when the drag ends.
func testVolumePrefs(t *testing.T) {
	c, p := fakeEnv(t)
	c.mu.Lock()
	c.syncPrefsLocked()
	if c.muted || c.vol != 1 {
		t.Errorf("no prefs: muted %v, volume %v; want unmuted at 1 (media_volume ?? 1)", c.muted, c.vol)
	}
	c.toggleMuteLocked()
	c.setVolumeLocked(0.4, true)
	c.setVolumeLocked(0.45, true)
	c.setVolumeLocked(0.45, false)
	c.setVolumeLocked(0, false)
	c.toggleMuteLocked()
	muted, vol := c.muted, c.vol
	c.mu.Unlock()
	want := []string{"media_muted=true", "media_muted=false", "media_volume=0.45", "media_muted=true", "media_muted=false"}
	got := p.writes()
	if len(got) != len(want) {
		t.Fatalf("prefs written %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("prefs written %v, want %v", got, want)
		}
	}
	if muted || vol != 0.45 {
		t.Errorf("unmuted after muting at 0: muted %v, volume %v; want the pref's 0.45 back", muted, vol)
	}
	for raw, w := range map[string]float64{`0.5`: 0.5, `"0.25"`: 0.25, `null`: 1, ``: 1, `2`: 1, `"x"`: 1} {
		if got := prefVolume(json.RawMessage(raw)); got != w {
			t.Errorf("media_volume %s reads %v, want %v", raw, got, w)
		}
	}
	for raw, w := range map[string]bool{`true`: true, `false`: false, `"true"`: true, ``: false} {
		if got := prefBool(json.RawMessage(raw)); got != w {
			t.Errorf("media_muted %s reads %v, want %v", raw, got, w)
		}
	}
}

// saveMediaProgress (gnNF) keeps 0 for a video left within a second of
// its end, else where it was left.
func testProgressAt(t *testing.T) {
	for _, c := range []struct{ pos, dur, want time.Duration }{
		{1900 * time.Millisecond, 3 * time.Second, 1900 * time.Millisecond},
		{2001 * time.Millisecond, 3 * time.Second, 0},
		{3 * time.Second, 3 * time.Second, 0},
		{5 * time.Second, 0, 5 * time.Second}, // no duration yet
	} {
		if got := progressAt(c.pos, c.dur); got != c.want {
			t.Errorf("left at %v of %v: progress %v, want %v", c.pos, c.dur, got, c.want)
		}
	}
}

// The pill's time is fIJO's: the duration at rest, the time played once
// it plays or was partly played, "Video" with neither (and the time
// played, 0:00, hovered); w7xZ's format.
func testPillTime(t *testing.T) {
	f := videoFile("F1")
	tl := &tile{f: f}
	if got := pillTime(tl, false); got != "1:23" {
		t.Errorf("at rest: %q, want the duration 1:23", got)
	}
	tl.playing = true
	if got := pillTime(tl, false); got != "0:00" {
		t.Errorf("playing at 0: %q, want 0:00", got)
	}
	tl.playing, tl.elapsed = false, 61500*time.Millisecond
	if got := pillTime(tl, false); got != "1:01" {
		t.Errorf("paused at 61.5 s: %q, want 1:01", got)
	}
	nd := &tile{f: &richtext.File{ID: "F2", IsVideo: true}}
	if got := pillTime(nd, false); got != "Video" {
		t.Errorf("no duration: %q, want Video", got)
	}
	if got := pillTime(nd, true); got != "0:00" {
		t.Errorf("no duration, hovered: %q, want 0:00", got)
	}
	for d, w := range map[time.Duration]string{0: "0:00", 5 * time.Second: "0:05", 83 * time.Second: "1:23", 600 * time.Second: "10:00",
		3723 * time.Second: "1:02:03", 36001 * time.Second: "10:00:01", 999 * time.Millisecond: "0:00"} {
		if got := clock(d); got != w {
			t.Errorf("clock(%v) = %q, want %q", d, got, w)
		}
	}
}

// The scrubber and the volume slider read X7vT's way: the place along the
// track, clamped; the volume in hundredths, from the bottom when
// vertical.
func testSliderValues(t *testing.T) {
	z := zones{track: image.Rect(100, 0, 300, 4), slider: image.Rect(10, 10, 80, 26)}
	for x, w := range map[int]time.Duration{50: 0, 100: 0, 150: 750 * time.Millisecond, 200: 1500 * time.Millisecond, 400: 3 * time.Second} {
		if got := z.timeAt(image.Pt(x, 2), 3*time.Second); got != w {
			t.Errorf("timeAt(%d) = %v, want %v", x, got, w)
		}
	}
	if got := z.volumeAt(image.Pt(45, 18)); got != 0.5 {
		t.Errorf("volumeAt the middle = %v, want .5", got)
	}
	z.vertical, z.slider = true, image.Rect(0, 100, 32, 170)
	if got := z.volumeAt(image.Pt(16, 100)); got != 1 {
		t.Errorf("vertical top = %v, want 1", got)
	}
	if got := z.volumeAt(image.Pt(16, 170)); got != 0 {
		t.Errorf("vertical bottom = %v, want 0", got)
	}
}

// A file whose title says "loop" loops under looping_video_option; the
// demuxer comes from the source's extension, else the filetype.
func testLoopAndExt(t *testing.T) {
	c, _ := fakeEnv(t)
	if c.loops(videoFile("F1")) {
		t.Error("clip.mp4 loops")
	}
	if !c.loops(&richtext.File{Name: "x.mp4", Title: "Skate LOOP"}) {
		t.Error("a title saying loop doesn't loop")
	}
	for u, w := range map[string]string{"https://f/x/a.MOV": "mov", "https://f/x/a.mp4?x=1": "mp4", "https://f/x/a": "webm"} {
		if got := ext(&richtext.File{URL: u, Type: "webm"}); got != w {
			t.Errorf("ext(%s) = %s, want %s", u, got, w)
		}
	}
}

// Round 3's review, a MINOR: before any click the pill and the scrubber
// show where the viewer left the file on the server (media_progress,
// fIJO's use_media_elapsed via xnwb). On the round-3 head (0cbe7e63) they
// showed only the local progress.

func testTileShowsServerProgress(t *testing.T) {
	c, _ := slowEnv(t, 0, media.FakeOptions{})
	r := c.Row("channel", "C1", "1.0", nil)
	f := videoFile("F1")
	f.MediaOffsetMS = 30000 // watched to 0:30 elsewhere
	layoutAt(c, r, f, image.Pt(480, 270))
	st := state(t, c, r, f)
	if st.Mounted || st.Elapsed != 30*time.Second || !st.Played {
		t.Errorf("before any click: %+v, want the time played, 0:30, from media_progress", st)
	}
	if got := pillTimeOf(c, r, f); got != "0:30" {
		t.Errorf("the pill reads %q, want 0:30", got)
	}
	w := videoFile("F2")
	w.MediaOffsetMS, w.MediaWatched = 30000, true // watched to the end: starts over
	layoutAt(c, r, w, image.Pt(480, 270))
	if st := state(t, c, r, w); st.Elapsed != 0 || st.Played {
		t.Errorf("a watched file: %+v, want it at rest at 0", st)
	}
}

// pillTimeOf is the tile's pill, not hovered.
func pillTimeOf(c *Controller, r *Row, f *richtext.File) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.tiles[r.key(f)]
	if t == nil {
		return ""
	}
	return pillTime(t, false)
}

// A first player starts where the viewer left the file on the server
// (media_progress.offset_ms), or at 0 once it was watched (xnwb).
func testPlayerStartsAtServerProgress(t *testing.T) {
	c, _ := slowEnv(t, 0, media.FakeOptions{})
	r := c.Row("channel", "C1", "1.0", nil)
	f := videoFile("F1")
	f.MediaOffsetMS = 1500
	layoutAt(c, r, f, image.Pt(480, 270))
	click(c, r, f)
	waitForTile(t, c, r, f, "playing", 10*time.Second, func() bool { st := state(t, c, r, f); return st.Playing && !st.Loading })
	if p := state(t, c, r, f).Player.State().Pos; p < 1400*time.Millisecond || p > 2300*time.Millisecond {
		t.Errorf("the first player starts at %v, want media_progress's 1.5 s", p)
	}
	w := videoFile("F2")
	w.MediaOffsetMS, w.MediaWatched = 1500, true
	layoutAt(c, r, w, image.Pt(480, 270))
	click(c, r, w)
	waitForTile(t, c, r, w, "playing", 10*time.Second, func() bool { st := state(t, c, r, w); return st.Playing && !st.Loading })
	if p := state(t, c, r, w).Player.State().Pos; p > 700*time.Millisecond {
		t.Errorf("a watched file's player starts at %v, want 0", p)
	}
}

// Round 3's review: MAJOR 6, the overlay's size classes on narrow tiles
// (fIJO in gallery contexts: buttonSize x-small at 154 CSS px or less,
// no mute or volume at 138 or less), and the controls container's empty
// parts, which take no click (a MINOR). On the round-3 head (0cbe7e63)
// every width drew the 32px mute, past a 116px tile's edge, and a click
// on the container's empty part toggled the video.

// layoutAt lays the tile out at size (1 px a dp).
func layoutAt(c *Controller, r *Row, f *richtext.File, size image.Point) {
	var ops op.Ops
	var router input.Router
	gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(size), Source: router.Source()}
	c.BeginFrame()
	r.LayoutMedia(gtx, richview.MediaSlot{File: f, Poster: image.Rectangle{Max: size}})
	c.EndFrame()
	router.Frame(&ops)
}

func testOverlaySizeClasses(t *testing.T) {
	c, _ := slowEnv(t, 0, media.FakeOptions{})
	f := videoFile("F1")
	for _, tc := range []struct {
		w     int
		mute  int // the mute button's width, 0 for none
		label string
	}{
		{300, 32, "small"},
		{150, 28, "x-small"},
		{116, 0, "x-small, no volume (a portrait phone video in the thread pane)"},
	} {
		r := c.Row("channel", "C1", "1.0", nil)
		layoutAt(c, r, f, image.Pt(tc.w, tc.w*16/9))
		st := state(t, c, r, f)
		if got := st.Mute.Dx(); got != tc.mute {
			t.Errorf("%dpx wide (%s): the mute button %dpx wide (%v), want %d", tc.w, tc.label, got, st.Mute, tc.mute)
		}
		if !st.Mute.Empty() && st.Mute.Max.X > tc.w-8 {
			t.Errorf("%dpx wide: the mute button %v runs past the controls (the tile is %dpx)", tc.w, st.Mute, tc.w)
		}
	}
}

// A press and release on the controls bar's empty part right of the mute
// button does nothing; the same on the tile above the bar plays it.
func testControlsBarEmptyPartTakesNoClick(t *testing.T) {
	c, _ := slowEnv(t, 0, media.FakeOptions{})
	r := c.Row("channel", "C1", "1.0", nil)
	f := videoFile("F1")
	layoutAt(c, r, f, image.Pt(480, 270))
	c.mu.Lock()
	tl := c.tiles[r.key(f)]
	z := tl.z
	c.mu.Unlock()
	if z.mute.Empty() {
		t.Fatal("no mute button laid out")
	}
	empty := image.Pt(z.mute.Max.X+40, (z.mute.Min.Y+z.mute.Max.Y)/2)
	if got := z.at(empty, false); got != zNone {
		t.Errorf("the bar's empty part at %v is zone %d, want none (no click of its own)", empty, got)
	}
	if got := z.at(image.Pt(240, 60), false); got != zTile {
		t.Errorf("the tile above the bar is zone %d, want the overlay's button", got)
	}
}

// Round 3's review, two NITs on the volume control (lGYe in the inline
// player, css-volume-pillow.txt). Its hidden slider takes no hover and no
// press (visibility:hidden), so the slider opens from the mute button
// alone: .16 s later in the popover (players over 330px), at once in the
// vertical box. And the slider's press writes media_volume, because X7vT
// calls onChange before onMouseDown; its release writes it again where a
// drag left it. On the round-3 head (0cbe7e63) the hidden slider's area
// opened the slider at once, and a press wrote nothing until the release.

// tileRig lays one tile out frame after frame through one router, as a
// list does, and sends it pointer events.
type tileRig struct {
	c      *Controller
	r      *Row
	f      *richtext.File
	size   image.Point
	router input.Router
	ops    op.Ops
	at     time.Duration
	focus  any // a tag the next frame focuses (keys_test.go)
}

func (g *tileRig) frame() {
	g.ops.Reset()
	gtx := layout.Context{Ops: &g.ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(g.size), Source: g.router.Source()}
	if g.focus != nil {
		gtx.Execute(gkey.FocusCmd{Tag: g.focus})
		g.focus = nil
	}
	g.c.BeginFrame()
	g.r.LayoutMedia(gtx, richview.MediaSlot{File: g.f, Poster: image.Rectangle{Max: g.size}})
	g.c.EndFrame()
	g.router.Frame(&g.ops)
}

func (g *tileRig) ev(k pointer.Kind, p image.Point, btn pointer.Buttons) {
	g.at += 30 * time.Millisecond
	g.router.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Buttons: btn, Position: f32.Pt(float32(p.X), float32(p.Y)), Time: g.at})
	g.frame()
}

// zones are the controls the last layout drew.
func (g *tileRig) zones() zones {
	g.c.mu.Lock()
	defer g.c.mu.Unlock()
	return g.c.tiles[g.r.key(g.f)].z
}

// volOpen is whether the slider shows.
func (g *tileRig) volOpen() bool {
	g.c.mu.Lock()
	defer g.c.mu.Unlock()
	t := g.c.tiles[g.r.key(g.f)]
	return t.volOver || t.vol
}

func testVolumePopoverOpensFromMute(t *testing.T) {
	c, p := fakeEnv(t)
	g := &tileRig{c: c, r: c.Row("channel", "C1", "1.0", nil), f: videoFile("F1"), size: image.Pt(480, 270), at: time.Second}
	g.frame()
	g.ev(pointer.Move, image.Pt(240, 100), 0) // hovered: the controls show
	z := g.zones()
	if z.mute.Empty() || z.slider.Empty() || z.vertical {
		t.Fatalf("a 480px player's controls: %+v, want the popover's mute and slider", z)
	}
	hidden := z.slider.Min.Add(z.slider.Max).Div(2)
	g.ev(pointer.Move, hidden, 0)
	if g.volOpen() {
		t.Error("the pointer on the hidden slider's area opened it: it takes no hover")
	}
	g.ev(pointer.Press, hidden, pointer.ButtonPrimary)
	g.ev(pointer.Release, hidden, 0)
	if w := p.writes(); len(w) != 0 {
		t.Errorf("a press on the hidden slider wrote %v", w)
	}
	mute := z.mute.Min.Add(z.mute.Max).Div(2)
	g.ev(pointer.Move, mute, 0)
	if g.volOpen() {
		t.Error("the slider opened the moment the pointer reached the mute: the popover waits .16 s")
	}
	opened := false
	for dl := time.Now().Add(2 * time.Second); time.Now().Before(dl) && !opened; time.Sleep(10 * time.Millisecond) {
		g.frame()
		opened = g.volOpen()
	}
	if !opened {
		t.Fatal("the pointer rested on the mute and the slider never opened")
	}
	g.ev(pointer.Move, hidden, 0) // along the open slider: it stays open
	if !g.volOpen() {
		t.Fatal("the open slider closed as the pointer moved onto it")
	}
	g.ev(pointer.Press, hidden, pointer.ButtonPrimary)
	v1 := z.volumeAt(hidden)
	if w := p.writes(); !slices.Equal(w, []string{fmt.Sprintf("media_volume=%v", v1)}) {
		t.Errorf("after the slider's press: %v, want media_volume=%v written at the press", w, v1)
	}
	drag := image.Pt(z.slider.Min.X+z.slider.Dx()*3/4, hidden.Y)
	v2 := z.volumeAt(drag)
	g.ev(pointer.Move, drag, pointer.ButtonPrimary) // held: the router makes it a drag
	if n := len(p.writes()); n != 1 {
		t.Errorf("%d writes during the drag, want none past the press's", n-1)
	}
	g.ev(pointer.Release, drag, 0)
	want := []string{fmt.Sprintf("media_volume=%v", v1), fmt.Sprintf("media_volume=%v", v2)}
	if w := p.writes(); !slices.Equal(w, want) {
		t.Errorf("the press and the drag's release wrote %v, want %v", w, want)
	}
	if muted, vol := c.Volume(); muted || vol != v2 {
		t.Errorf("after the drag: muted %v at %v, want %v", muted, vol, v2)
	}

	// the vertical box (330px or less) opens at once from the mute
	n := len(p.writes())
	v := &tileRig{c: c, r: c.Row("channel", "C1", "2.0", nil), f: videoFile("F2"), size: image.Pt(300, 170), at: 10 * time.Second}
	v.frame()
	v.ev(pointer.Move, image.Pt(150, 40), 0)
	vz := v.zones()
	if !vz.vertical || vz.mute.Empty() {
		t.Fatalf("a 300px player's controls: %+v, want the vertical volume", vz)
	}
	v.ev(pointer.Move, vz.mute.Min.Add(vz.mute.Max).Div(2), 0)
	if !v.volOpen() {
		t.Error("the vertical volume didn't open at once from the mute")
	}
	if w := p.writes()[n:]; len(w) != 0 {
		t.Errorf("hovering the vertical volume wrote %s", strings.Join(w, ", "))
	}
}
