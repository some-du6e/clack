package ui

import (
	"image"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/media"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/videoplayer"
)

// The inline video player (internal/ui/videoplayer) in the App, driven
// through Gio's router over fakeslack's #files-gallery: its "video"
// message (F0FILESVID01, which fakeslack serves from mediatest's fixture
// with ranges) on the fake backend (media.NewFake). Slack's VideoPlayer
// (fIJO): the click, the pause when it scrolls away, the release once
// its conversation is gone, and the mute and volume prefs.

// fakeVideos plays videos on the fake backend for the test.
func fakeVideos(t *testing.T) {
	t.Helper()
	prev := videoBackend
	videoBackend = media.NewFake(media.FakeOptions{Log: func(string, ...any) {}})
	t.Cleanup(func() { videoBackend = prev })
}

// videoTile waits for message ts's video tile on screen (window
// coordinates).
func (e *perfEnv) videoTile(t *testing.T, ts string) messages.FileRect {
	t.Helper()
	var out messages.FileRect
	e.until("the video's tile", 15*time.Second, func() bool {
		for _, r := range rectsOf(e.channelFiles(fakeslack.FilesChannelID), ts) {
			if r.File.IsVideo {
				out = r
				return true
			}
		}
		return false
	})
	return out
}

// videoTileInView scrolls message ts's video tile wholly into the
// channel's list (videoScrollStep) and returns it.
func (e *perfEnv) videoTileInView(t *testing.T, ts string) messages.FileRect {
	t.Helper()
	for i := 0; ; i++ {
		var l channelList
		if c := e.a.convos[fakeslack.FilesChannelID+"/"]; c != nil {
			l, _ = c.list.(channelList)
		}
		if l.ChannelView == nil {
			t.Fatal("no channel list")
		}
		tile, list, in := videoScrollStep(l, ts)
		if in {
			for _, r := range rectsOf(l.FileRects(), ts) {
				if r.File.IsVideo {
					return r
				}
			}
		}
		if i == 60 {
			t.Fatalf("the video's tile %v isn't wholly in the list %v", tile, list)
		}
		e.frame()
		e.frame()
	}
}

// videoState is message ts's player tile in the channel.
func (e *perfEnv) videoState(ts string) (videoplayer.State, bool) {
	if e.a.vids == nil {
		return videoplayer.State{}, false
	}
	return e.a.vids.TileState("channel", fakeslack.FilesChannelID, ts, fakeslack.FilesVideoID)
}

func (e *perfEnv) videoHover(p image.Point, at time.Duration) {
	e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y)), Time: at})
}

func mid(r image.Rectangle) image.Point { return r.Min.Add(r.Max).Div(2) }

// A lone video in a message plays in place (fIJO's tE): there's no
// player until the click, which mounts one with autoplay and the spinner
// until it plays; it plays the file (the fixture's 3 s, its time
// running); the next click pauses it and the next plays on from there. A
// gallery's video stays as it was (Slack opens the media viewer there).
func TestVideoInlinePlay(t *testing.T) {
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 6000), false)
	m := e.filesMsg("video")
	tile := e.videoTile(t, m.TS)
	if e.a.vids == nil || !e.a.vids.Available() {
		t.Fatal("no inline players: the list didn't ask, or the fake backend isn't in use")
	}
	if n := e.a.vids.Mounted(); n != 0 {
		t.Fatalf("%d players before any click (Slack mounts no <video> until then)", n)
	}
	if st, ok := e.videoState(m.TS); !ok || st.Mounted {
		t.Fatalf("the tile isn't the player's, or mounted early: %+v %v", st, ok)
	}
	clk := time.Second
	e.clickAt(mid(tile.R), clk)
	e.until("a player", 5*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Mounted })
	e.until("playing", 15*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing && !st.Loading })
	st, _ := e.videoState(m.TS)
	if st.Duration < 2950*time.Millisecond || st.Duration > 3050*time.Millisecond {
		t.Errorf("duration %v, want the file's own 3 s once its metadata came", st.Duration)
	}
	e.settle(600 * time.Millisecond)
	if p := st.Player.State().Pos; p < 300*time.Millisecond {
		t.Errorf("at %v after 600 ms of playing", p)
	}
	clk += 500 * time.Millisecond
	e.clickAt(mid(tile.R), clk)
	e.until("paused", 5*time.Second, func() bool { st, _ := e.videoState(m.TS); return !st.Playing })
	paused := st.Player.State().Pos
	clk += 500 * time.Millisecond
	e.clickAt(mid(tile.R), clk)
	e.until("playing again", 5*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing })
	if p := st.Player.State().Pos; p < paused {
		t.Errorf("played on from %v, paused at %v", p, paused)
	}
	if n := e.a.vids.Mounted(); n != 1 {
		t.Errorf("%d players for one video", n)
	}
	g := e.filesMsg("image and video")
	if _, ok := e.a.vids.TileState("channel", fakeslack.FilesChannelID, g.TS, fakeslack.FilesVideoID); ok {
		t.Error("the image-and-video gallery's video is a player's: Slack opens the media viewer from a gallery")
	}
}

// A playing video scrolled out of the list docks into the mini player
// (clips_pip, as the test account has it: YPBt), the inline player
// paused, and doesn't play on by itself when it's back.
func TestVideoVisibilityPause(t *testing.T) {
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 900), false)
	ch := fakeslack.FilesChannelID
	m := e.filesMsg("video")
	e.a.jumpToMessage(ch, m.TS, "", false)
	e.settle(800 * time.Millisecond)
	tile := e.videoTileInView(t, m.TS)
	clk := time.Second
	e.clickAt(mid(tile.R), clk)
	e.until("playing", 15*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing })
	for i := 0; i < 12; i++ { // far up the channel: the video's row leaves the list
		e.scroll(e.listPoint(), -600)
		e.frame()
	}
	e.until("paused off the screen", 5*time.Second, func() bool { st, _ := e.videoState(m.TS); return !st.Playing })
	if _, ok := pipShown(e); !ok {
		t.Error("scrolled away while playing, it didn't dock")
	}
	if rs := rectsOf(e.channelFiles(ch), m.TS); len(rs) > 0 {
		view := image.Rectangle{Min: e.a.primaryOrigin, Max: e.size}
		if in := rs[0].R.Intersect(view); in.Dx()*in.Dy()*10 >= rs[0].R.Dx()*rs[0].R.Dy() {
			t.Fatalf("the tile is still on screen at %v", rs[0].R)
		}
	}
	e.a.jumpToMessage(ch, m.TS, "", false)
	e.settle(800 * time.Millisecond)
	if st, _ := e.videoState(m.TS); st.Playing {
		t.Error("back on screen, it played on by itself")
	}
}

// A paused video whose conversation the window leaves lets its player go
// after 10 s, as React unmounting its row does (a playing one docks into
// the mini player: TestVideoPipDocks); the tile then shows the poster with
// the time played, and a new player starts there.
func TestVideoUnmountReleases(t *testing.T) {
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 6000), false)
	ch := fakeslack.FilesChannelID
	m := e.filesMsg("video")
	tile := e.videoTile(t, m.TS)
	e.clickAt(mid(tile.R), time.Second)
	e.until("playing", 15*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing })
	e.settle(500 * time.Millisecond)
	e.clickAt(mid(tile.R), 2*time.Second) // paused: it doesn't dock
	e.until("paused", 5*time.Second, func() bool { st, _ := e.videoState(m.TS); return !st.Playing })
	other := ""
	for _, id := range e.fs.ChannelIDs() {
		if id != ch {
			other = id
			break
		}
	}
	if other == "" {
		t.Fatal("no other channel to open")
	}
	e.openChannel(other)
	e.settle(300 * time.Millisecond)
	e.until("paused once its conversation is gone", 5*time.Second, func() bool { st, _ := e.videoState(m.TS); return !st.Playing })
	if e.a.vids.Mounted() != 1 {
		t.Fatalf("%d players right after leaving, want the paused one kept a while", e.a.vids.Mounted())
	}
	time.Sleep(10500 * time.Millisecond) // unmountAfter
	e.frame()
	if n := e.a.vids.Mounted(); n != 0 {
		t.Fatalf("%d players 10.5 s after the conversation went", n)
	}
	p, ok := e.a.vids.Progress(fakeslack.FilesVideoID)
	if !ok || p <= 0 {
		t.Fatalf("no progress kept (%v, %v)", p, ok)
	}
	e.openChannel(ch)
	tile = e.videoTile(t, m.TS)
	e.settle(300 * time.Millisecond)
	st, ok := e.videoState(m.TS)
	if !ok || st.Mounted || !st.Played || st.Elapsed != p {
		t.Errorf("back in the conversation: %+v %v, want the poster showing the time played, %v", st, ok, p)
	}
	// the next click's player starts there (mountLocked's Seek)
	e.clickAt(mid(tile.R), 20*time.Second)
	e.until("a new player playing", 15*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing && !st.Loading })
	st, _ = e.videoState(m.TS)
	if pos := st.Player.State().Pos; pos < p-100*time.Millisecond || pos > p+900*time.Millisecond {
		t.Errorf("the new player starts at %v, the video was left at %v", pos, p)
	}
}

// Mute and volume are Slack's media_muted and media_volume prefs (lGYe):
// the mute button's click writes media_muted, and the volume slider's,
// unmuting, writes media_muted false and then media_volume, at the press
// (X7vT's onChange comes before its onMouseDown). The slider opens once
// the pointer has rested on the mute .16 s.
func TestVideoPrefs(t *testing.T) {
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 6000), false)
	var mu sync.Mutex
	var sets []string
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "users.prefs.set" && strings.HasPrefix(f.Get("name"), "media_") {
			mu.Lock()
			sets = append(sets, f.Get("name")+"="+f.Get("value"))
			mu.Unlock()
		}
		return nil, false
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	sent := func(want string) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			for _, s := range sets {
				if s == want {
					return true
				}
			}
			return false
		}
	}
	m := e.filesMsg("video")
	tile := e.videoTile(t, m.TS)
	clk := time.Second
	e.videoHover(mid(tile.R), clk)
	e.frame()
	e.frame()
	st, _ := e.videoState(m.TS)
	if !st.Hover || st.Mute.Empty() {
		t.Fatalf("hovered: %+v, want the controls shown", st)
	}
	mute := tile.R.Min.Add(mid(st.Mute))
	clk += 300 * time.Millisecond
	e.clickAt(mute, clk)
	e.until("users.prefs.set media_muted=true", 10*time.Second, sent("media_muted=true"))
	clk += 300 * time.Millisecond
	e.videoHover(mute, clk) // over the control: its slider shows
	e.until("the volume slider", 3*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.VolumeOpen })
	st, _ = e.videoState(m.TS)
	if st.Slider.Empty() {
		t.Fatalf("no volume slider: %+v", st)
	}
	clk += 300 * time.Millisecond
	e.clickAt(tile.R.Min.Add(mid(st.Slider)), clk)
	e.until("users.prefs.set media_muted=false", 10*time.Second, sent("media_muted=false"))
	e.until("users.prefs.set media_volume=0.5", 10*time.Second, sent("media_volume=0.5"))
	e.until("unmuted at .5 once the prefs are in", 10*time.Second, func() bool {
		muted, vol := e.a.vids.Volume()
		return !muted && vol == 0.5
	})
}

// Round 3's review, a test gap: the #files-gallery thread had no video,
// and every App test read the channel's tiles. A video replied in a
// thread plays in the thread pane, as in Slack: the pane's rows take
// their players under "thread"; its More actions has no "Open in thread"
// (frPc, not in a thread pane); one video plays at a time across the
// channel and the pane (bxCZ: the channel's playing pauses the pane's);
// closing the pane lets its paused player go 10 s later (React unmounting
// the pane). The two share one file, so its progress too.

func TestVideoThreadPane(t *testing.T) {
	keepIdlePlayers(t)
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 6000), false)
	ch := fakeslack.FilesChannelID
	root := ""
	for _, c := range e.fs.FilesCases() {
		if c.Name == fakeslack.FilesThread {
			root = c.TS
		}
	}
	reply := ""
	for _, r := range e.fs.FilesReplies(root) {
		for _, f := range r.Files {
			if f.ID == fakeslack.FilesVideoID && r.TS != root {
				reply = r.TS
			}
		}
	}
	if reply == "" {
		t.Fatal("the thread fixture has no video reply")
	}
	inThread := func() (videoplayer.State, bool) {
		return e.a.vids.TileState("thread", ch, reply, fakeslack.FilesVideoID)
	}
	m := e.filesMsg("video")
	clk := time.Second

	e.a.OpenThread(ch, root)
	var tr image.Rectangle
	videoIn := func() image.Rectangle {
		for _, r := range rectsOf(e.threadFiles(ch, root), reply) {
			if r.File.IsVideo {
				return r.R
			}
		}
		return image.Rectangle{}
	}
	e.until("the reply's video tile in the pane", 15*time.Second, func() bool { tr = videoIn(); return !tr.Empty() })
	// the gallery's images load and the pane's rows move: wait for the
	// tile to stay put
	for dl := time.Now().Add(10 * time.Second); time.Now().Before(dl); {
		e.settle(300 * time.Millisecond)
		if r := videoIn(); r == tr && !r.Empty() {
			break
		} else {
			tr = r
		}
	}
	if _, ok := inThread(); !ok {
		t.Fatal("the reply's video isn't the thread pane's player tile")
	}
	// the pane's video plays (from the start: the file hasn't played; the
	// fixture's 3 s leave the checks time). The pane's tile is small
	// (about 204x115): its middle is on the scrubber, which scrubs, so the
	// click goes on the video above the controls, left of the corner.
	free := func(r image.Rectangle) image.Point { return image.Pt(r.Min.X+r.Dx()/3, r.Min.Y+r.Dy()/4) }
	e.clickAt(free(tr), clk)
	for dl := time.Now().Add(15 * time.Second); ; {
		if st, _ := inThread(); st.Playing && !st.Loading {
			break
		}
		if time.Now().After(dl) {
			st, ok := inThread()
			pv, pip := pipShown(e)
			t.Fatalf("the pane's video didn't play after the click at %v (its tile now %v): %+v (%v); mounted %d; mini player %v %+v",
				free(tr), videoIn(), st, ok, e.a.vids.Mounted(), pip, pv)
		}
		e.frame()
		time.Sleep(time.Millisecond)
	}

	// More actions, from the pane: no "Open in thread"
	tr = videoIn()
	clk += 300 * time.Millisecond
	e.videoHover(mid(tr), clk)
	e.frame()
	e.frame()
	st, _ := inThread()
	if st.More.Empty() {
		t.Fatalf("hovered in the pane: %+v, want the corner's More actions", st)
	}
	clk += 300 * time.Millisecond
	e.clickAt(tr.Min.Add(mid(st.More)), clk)
	e.until("the video's menu", 5*time.Second, func() bool { return e.topMenu() != nil })
	labels := e.topMenu().Labels()
	if slices.Contains(labels, "Open in") || slices.Contains(labels, "Open in thread") {
		t.Errorf("the pane's video menu %q offers Open in thread", labels)
	}
	if !slices.Contains(labels, "Download") {
		t.Errorf("the pane's video menu %q, want VideoActionsButton's", labels)
	}
	e.a.dismissTop()
	e.frame()

	// one at a time: the channel's video playing pauses the pane's
	tile := e.videoTile(t, m.TS)
	clk += time.Second
	e.clickAt(mid(tile.R), clk)
	e.until("the channel's video playing", 15*time.Second, func() bool {
		st, _ := e.videoState(m.TS)
		return st.Played && (st.Playing || st.Elapsed >= st.Duration)
	})
	e.until("the pane's video paused (one at a time)", 5*time.Second, func() bool { st, _ := inThread(); return !st.Playing })

	// the pane closes: its video pauses at once, its player goes 10 s on
	e.a.CloseSecondary()
	e.settle(300 * time.Millisecond)
	e.until("the pane's video paused", 5*time.Second, func() bool { st, _ := inThread(); return !st.Playing })
	time.Sleep(10500 * time.Millisecond) // unmountAfter
	e.frame()
	if st, ok := inThread(); ok && st.Mounted {
		t.Errorf("the pane closed 10.5 s ago and its player is still mounted: %+v", st)
	}
}

// Round 3's review (the inline player at 0cbe7e63), the fixes' tests, on
// the fake backend. Their calls into what the fixes added go through
// video_review_hooks_test.go; the red run puts
// testdata/video_review_hooks_red.go.txt in its place on 0cbe7e63.

// A video's frames repaint the main window alone, never the huddle call
// window or the screen share popouts (MAJOR 2: they drew a frame each,
// and the main window's next frame wasn't quiet).
func TestVideoFramesSkipHuddleWindows(t *testing.T) {
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 900), false)
	e.a.huddles() // the huddle controller is live
	fr := playerFrameReady(e)
	p0 := hudPings(e)
	for i := 0; i < 30; i++ {
		fr()
	}
	if d := hudPings(e) - p0; d != 0 {
		t.Errorf("%d of 30 video frames asked the huddle windows to draw", d)
	}
}

// The session ending (auth_failed) shows the sign-in screen and closes
// every player: nothing plays on, with its sound, behind it (MAJOR 3).
func TestVideoSessionEndClosesPlayers(t *testing.T) {
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 6000), false)
	m := e.filesMsg("video")
	tile := e.videoTile(t, m.TS)
	e.clickAt(mid(tile.R), time.Second)
	e.until("playing", 15*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing })
	st, _ := e.videoState(m.TS)
	pl := st.Player
	e.a.sessionEnded()
	e.frame()
	e.until("every player closed behind the sign-in screen", 5*time.Second, func() bool {
		return e.a.vids == nil || e.a.vids.Mounted() == 0
	})
	// the player itself closed: its goroutine gone, its clock stopped
	if h, ok := pl.(*media.Handle); ok {
		select {
		case <-h.Done():
		case <-time.After(2 * time.Second):
			t.Error("the player wasn't closed: its handle's goroutine runs on")
		}
	}
	time.Sleep(200 * time.Millisecond)
	if p := pl.State(); !p.Paused && p.Pos > 0 {
		before := p.Pos
		time.Sleep(300 * time.Millisecond)
		if pl.State().Pos > before {
			t.Errorf("the player plays on behind the sign-in screen (%v, then %v)", before, pl.State().Pos)
		}
	}
}

// The api.accounts sign-in screen (switchAccount with no credentials)
// closes them too.
func TestVideoAccountSwitchClosesPlayers(t *testing.T) {
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 6000), false)
	m := e.filesMsg("video")
	tile := e.videoTile(t, m.TS)
	e.clickAt(mid(tile.R), time.Second)
	e.until("playing", 15*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing })
	e.a.showLogin()
	e.frame()
	e.until("every player closed", 5*time.Second, func() bool { return e.a.vids == nil || e.a.vids.Mounted() == 0 })
}

// Where the viewer is in a video goes to Slack with media.progress.update
// (gnNF's saveMediaProgress, as gBWG times it): a pause sends it at once,
// with the file, offset_ms and duration_ms (MAJOR 5: it was only kept in
// memory).
func TestVideoProgressSentToSlack(t *testing.T) {
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 6000), false)
	var mu sync.Mutex
	var sent []url.Values
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "media.progress.update" {
			mu.Lock()
			sent = append(sent, f)
			mu.Unlock()
		}
		return nil, false
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	m := e.filesMsg("video")
	tile := e.videoTile(t, m.TS)
	e.clickAt(mid(tile.R), time.Second)
	e.until("playing", 15*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing && !st.Loading })
	e.settle(1200 * time.Millisecond)
	e.clickAt(mid(tile.R), 2*time.Second)
	e.until("paused", 5*time.Second, func() bool { st, _ := e.videoState(m.TS); return !st.Playing })
	e.until("media.progress.update after the pause", 10*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sent) > 0
	})
	mu.Lock()
	f := sent[len(sent)-1]
	mu.Unlock()
	off, _ := strconv.Atoi(f.Get("offset_ms"))
	dur, _ := strconv.Atoi(f.Get("duration_ms"))
	if f.Get("file") != "F0FILESVID01" || off < 500 || off > 2900 || dur < 2900 || dur > 3100 {
		t.Errorf("media.progress.update %v, want the video at about 1.2 s of its 3 s", f)
	}
}

// Paused within a second of its end, the progress kept is 0 (gnNF), so
// the next player starts over (MAJOR 5's port: before it, the pause kept
// the time as it was).
func TestVideoProgressNearEndIsZero(t *testing.T) {
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 6000), false)
	m := e.filesMsg("video")
	tile := e.videoTile(t, m.TS)
	e.clickAt(mid(tile.R), time.Second)
	e.until("playing", 15*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing && !st.Loading })
	e.until("2.1 s in", 10*time.Second, func() bool {
		st, _ := e.videoState(m.TS)
		return st.Player != nil && st.Player.State().Pos >= 2100*time.Millisecond
	})
	e.clickAt(mid(tile.R), 5*time.Second)
	e.until("paused", 5*time.Second, func() bool { st, _ := e.videoState(m.TS); return !st.Playing })
	st, _ := e.videoState(m.TS)
	if ps := st.Player.State(); ps.Ended || ps.Pos >= 3*time.Second {
		t.Skipf("the fixture ended before the pause (%v)", ps.Pos)
	}
	if p, ok := e.a.vids.Progress(fakeslack.FilesVideoID); !ok || p != 0 {
		t.Errorf("paused at %v, within a second of the end: progress %v (%v), want 0", st.Elapsed, p, ok)
	}
}

// filesList is the channel list of #files-gallery.
func (e *perfEnv) filesList(t *testing.T) channelList {
	t.Helper()
	var l channelList
	if c := e.a.convos[fakeslack.FilesChannelID+"/"]; c != nil {
		l, _ = c.list.(channelList)
	}
	if l.ChannelView == nil {
		t.Fatal("no channel list")
	}
	return l
}

// A playing video scrolled until about 5% of it shows in the list, its row
// still laid out, docks into the mini player (YPBt's 10% rule, with
// clips_pip as the test account has it): the inline player pauses; at
// about half it plays on. Scrolling the row out of the list
// (TestVideoVisibilityPause) docks it whether or not the share is
// measured; this needs the share.
func TestVideoTenPercentPause(t *testing.T) {
	fakeVideos(t)
	e := filesEnv(t, image.Pt(1440, 900), false)
	ch := fakeslack.FilesChannelID
	m := e.filesMsg("video")
	e.a.jumpToMessage(ch, m.TS, "", false)
	e.settle(800 * time.Millisecond)
	tile := e.videoTileInView(t, m.TS)
	l := e.filesList(t)
	// the tile and the share of it in the list, false once its row isn't
	// laid out
	at := func() (image.Rectangle, float64, bool) {
		for _, r := range rectsOf(l.FileRects(), m.TS) {
			if r.File.IsVideo && r.R.Dy() > 0 {
				in := r.R.Intersect(l.ListRect())
				return r.R, float64(in.Dx()*in.Dy()) / float64(r.R.Dx()*r.R.Dy()), true
			}
		}
		return image.Rectangle{}, 0, false
	}
	// scrollTo moves the tile up across the list's top edge until about
	// share of it shows
	scrollTo := func(share float64) float64 {
		for i := 0; ; i++ {
			r, got, ok := at()
			if !ok {
				t.Fatalf("the video's row left the list on the way to %.0f%%", share*100)
			}
			if got > share-0.025 && got < share+0.025 {
				return got
			}
			if i == 20 {
				t.Fatalf("the tile at %v shows %.1f%%, want about %.0f%%", r, got*100, share*100)
			}
			want := int(share * float64(r.Dy())) // the rows of it to show
			l.ScrollPx(r.Min.Y - l.ListRect().Min.Y + r.Dy() - want)
			e.frame()
			e.frame()
		}
	}
	e.clickAt(mid(tile.R), time.Second)
	e.until("playing", 15*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing && !st.Loading })
	half := scrollTo(0.5)
	e.settle(250 * time.Millisecond)
	if st, _ := e.videoState(m.TS); !st.Playing {
		t.Fatalf("paused with %.0f%% of it showing: above 10%% it plays on", half*100)
	}
	five := scrollTo(0.05)
	e.until("paused", 3*time.Second, func() bool { st, _ := e.videoState(m.TS); return !st.Playing })
	st, _ := e.videoState(m.TS)
	if !st.Mounted {
		t.Fatal("the player closed")
	}
	if ps := st.Player.State(); ps.Ended {
		t.Fatalf("the fixture ended at %.0f%% showing, not paused by the rule", five*100)
	}
	if _, _, ok := at(); !ok {
		t.Error("the row left the list: the pause may be EndFrame's, not the 10% rule's")
	}
	if p, ok := pipShown(e); !ok || p.trigger != "scroll" {
		t.Errorf("under 10%% visible while playing: the mini player %+v (%v), want it docked by the scroll", p, ok)
	}
}

// filesEnvWith is filesEnv with before run on the fake before the client
// starts (a hook from boot on).
func filesEnvWith(t *testing.T, size image.Point, before func(*fakeslack.Server)) *perfEnv {
	t.Helper()
	sz := fakeslack.Small
	sz.Files = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	before(fs)
	e := startEnv(t, fs, t.TempDir())
	e.size = size
	e.waitReady()
	e.openChannel(fakeslack.FilesChannelID)
	n := len(fs.FilesCases())
	e.until("the #files-gallery history", 20*time.Second, func() bool { return e.loadedMessages(fakeslack.FilesChannelID) >= n })
	e.settle(1500 * time.Millisecond)
	return e
}

// No media_muted or media_volume write without the viewer's press, from
// boot on: through a hover, the click that mounts and plays the video, a
// pause, scrolling it away and back, leaving the conversation and coming
// back, and a media_volume of 0.3 set elsewhere (pref_change), which the
// slider and the player take with nothing written. Then the mute's click
// and the slider's give exactly media_muted=true, media_muted=false,
// media_volume=0.5, and the mounted player follows each.
func TestVideoPrefsNoUnpromptedWrites(t *testing.T) {
	keepIdlePlayers(t) // paused a while: the player checked is the one mounted
	fakeVideos(t)
	var mu sync.Mutex
	var sets []string
	e := filesEnvWith(t, image.Pt(1440, 900), func(fs *fakeslack.Server) {
		fs.SetHook(func(method string, f url.Values) (any, bool) {
			if method == "users.prefs.set" && strings.HasPrefix(f.Get("name"), "media_") {
				mu.Lock()
				sets = append(sets, f.Get("name")+"="+f.Get("value"))
				mu.Unlock()
			}
			return nil, false
		})
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	written := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sets...)
	}
	none := func(step string) {
		t.Helper()
		if w := written(); len(w) != 0 {
			t.Fatalf("%s: prefs written without a mute or volume press: %v", step, w)
		}
	}
	ch := fakeslack.FilesChannelID
	m := e.filesMsg("video")
	player := func(step string, muted bool, vol float64) {
		t.Helper()
		st, _ := e.videoState(m.TS)
		if st.Player == nil {
			t.Fatalf("%s: no player", step)
		}
		if ps := st.Player.State(); ps.Muted != muted || ps.Volume != vol {
			t.Errorf("%s: the player is muted %v at %v, want muted %v at %v", step, ps.Muted, ps.Volume, muted, vol)
		}
	}
	e.a.jumpToMessage(ch, m.TS, "", false)
	e.settle(800 * time.Millisecond)
	tile := e.videoTileInView(t, m.TS)
	clk := time.Second
	e.videoHover(mid(tile.R), clk)
	e.frame()
	e.frame()
	none("hovered")
	clk += 300 * time.Millisecond
	e.clickAt(mid(tile.R), clk)
	e.until("playing", 15*time.Second, func() bool { st, _ := e.videoState(m.TS); return st.Playing && !st.Loading })
	e.settle(300 * time.Millisecond)
	none("mounted and playing")
	player("playing", false, 1)
	clk += time.Second
	e.clickAt(mid(tile.R), clk)
	e.until("paused", 5*time.Second, func() bool { st, _ := e.videoState(m.TS); return !st.Playing })
	none("paused")
	for i := 0; i < 12; i++ { // far up the channel: the video's row leaves the list
		e.scroll(e.listPoint(), -600)
		e.frame()
	}
	e.a.jumpToMessage(ch, m.TS, "", false)
	e.settle(800 * time.Millisecond)
	none("scrolled away and back")
	other := ""
	for _, id := range e.fs.ChannelIDs() {
		if id != ch {
			other = id
			break
		}
	}
	e.openChannel(other)
	e.settle(300 * time.Millisecond)
	e.openChannel(ch)
	e.a.jumpToMessage(ch, m.TS, "", false)
	e.settle(800 * time.Millisecond)
	none("left and back")
	player("back", false, 1)

	// media_volume set elsewhere: the slider and the player take it
	go e.a.Core().SetRealtime(true)
	e.until("the socket", 15*time.Second, func() bool { return e.a.data.m.Connected && e.fs.Sockets() > 0 })
	e.fs.SetPrefs(map[string]any{"media_volume": 0.3})
	e.fs.Push(map[string]any{"type": "pref_change", "name": "media_volume", "value": 0.3})
	e.until("the slider at the account's 0.3", 15*time.Second, func() bool { _, v := e.a.vids.Volume(); return v == 0.3 })
	e.frame()
	none("media_volume changed elsewhere")
	player("media_volume changed elsewhere", false, 0.3)

	tile = e.videoTileInView(t, m.TS)
	clk += time.Second
	e.videoHover(mid(tile.R), clk)
	e.frame()
	e.frame()
	st, _ := e.videoState(m.TS)
	if st.Mute.Empty() {
		t.Fatalf("hovered: %+v, want the controls", st)
	}
	mute := tile.R.Min.Add(mid(st.Mute))
	clk += 300 * time.Millisecond
	e.clickAt(mute, clk)
	e.until("media_muted written", 10*time.Second, func() bool { return len(written()) >= 1 })
	e.frame()
	player("muted", true, 0.3)
	clk += 300 * time.Millisecond
	e.videoHover(mute, clk) // resting on the mute: the slider opens
	e.until("the slider open", 3*time.Second, func() bool { st, _ := e.videoState(m.TS); return volumeOpen(st) })
	st, _ = e.videoState(m.TS)
	clk += 300 * time.Millisecond
	e.clickAt(tile.R.Min.Add(mid(st.Slider)), clk)
	e.until("three writes", 10*time.Second, func() bool { return len(written()) >= 3 })
	e.settle(300 * time.Millisecond)
	want := []string{"media_muted=true", "media_muted=false", "media_volume=0.5"}
	if w := written(); !slices.Equal(w, want) {
		t.Errorf("the mute's click and the slider's wrote %v, want %v", w, want)
	}
	player("the slider's click", false, 0.5)
}

// Scrolling a message's video tile into view, with no player in it: the
// App tests' and the real-window test's (round 3's review, a NIT: a red
// branch replaces only the hooks files, and this needs none).

// videoScrollStep is a step bringing message ts's video tile wholly into
// list l, as the last frame laid it out: the list may be anywhere (the
// conversation opened at its end, a jump's message 64dp under its top),
// so in a short window #files-gallery's tall rows can leave the tile
// under the list (FileRects aren't clipped to it) or its row not on
// screen at all. It scrolls toward the tile, or
// toward its row by the rows on screen, and reports where the tile (empty
// while its row is off the screen) and the list were, in true once the
// tile was wholly in the list.
func videoScrollStep(l channelList, ts string) (tile, list image.Rectangle, in bool) {
	list = l.ListRect()
	for _, r := range l.FileRects() {
		if r.TS == ts && r.File.IsVideo {
			tile = r.R
		}
	}
	switch {
	case list.Empty():
	case !tile.Empty() && tile.In(list):
		return tile, list, true
	case !tile.Empty() && tile.Min.Y < list.Min.Y:
		l.ScrollPx(tile.Min.Y - list.Min.Y - 16)
	case !tile.Empty():
		l.ScrollPx(tile.Max.Y - list.Max.Y + 16)
	default:
		rows := l.RowRects()
		switch {
		case len(rows) == 0:
		case tsBefore(ts, rows[0].TS):
			l.ScrollPx(-list.Dy() / 2)
		case tsBefore(rows[len(rows)-1].TS, ts):
			l.ScrollPx(list.Dy() / 2)
		}
	}
	return tile, list, false
}
