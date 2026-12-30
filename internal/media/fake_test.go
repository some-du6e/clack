package media_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/op/paint"
	"github.com/some-du6e/clack/internal/media"
	"github.com/some-du6e/clack/internal/media/mediatest"
	"github.com/some-du6e/clack/internal/slack"
)

func TestMediaBehavior(t *testing.T) {
	t.Run("ManagerOnePlays", testManagerOnePlays)
	t.Run("ManagerTimeUpdate", testManagerTimeUpdate)
	t.Run("ManagerNoBackend", testManagerNoBackend)
	t.Run("PaceLimit", testPaceLimit)
	t.Run("ProbeLyingSizes", testProbeLyingSizes)
	t.Run("ProbeLongMoov", testProbeLongMoov)
	t.Run("RangeSourceReadsAll", testRangeSourceReadsAll)
	t.Run("RangeSourceReadAhead", testRangeSourceReadAhead)
	t.Run("RangeSourceCacheCap", testRangeSourceCacheCap)
	t.Run("RangeSourceCacheCountsBlocks", testRangeSourceCacheCountsBlocks)
	t.Run("RangeSourceThreeReaders", testRangeSourceThreeReaders)
	t.Run("RangeSourceRestartOnSeek", testRangeSourceRestartOnSeek)
	t.Run("RangeSourceStartsAtMissingByte", testRangeSourceStartsAtMissingByte)
	t.Run("RangeSourceMoovAtEnd", testRangeSourceMoovAtEnd)
	t.Run("RangeSource200", testRangeSource200)
	t.Run("RangeSourceCloseCancels", testRangeSourceCloseCancels)
	t.Run("RangeSourceOpenError", testRangeSourceOpenError)
	t.Run("RangeSourceUnknownTotal", testRangeSourceUnknownTotal)
	t.Run("RangeSourceLogOnce", testRangeSourceLogOnce)
	t.Run("ProbeFixtures", testProbeFixtures)
	t.Run("FakePlaysFixture", testFakePlaysFixture)
	t.Run("FakeFramesNeedAsks", testFakeFramesNeedAsks)
	t.Run("FakeSeekPaused", testFakeSeekPaused)
	t.Run("FakeLoops", testFakeLoops)
	t.Run("FakeErrors", testFakeErrors)
	t.Run("FakeClose", testFakeClose)
	t.Run("FakePoster", testFakePoster)
	t.Run("ManagerFailedNotPlaying", testManagerFailedNotPlaying)
	t.Run("FakeCloseEndsGET", testFakeCloseEndsGET)
}

// Slack's MediaPlaybackCoordinator (bxCZ): a player's play event pauses
// every other player, so one plays at a time.
func testManagerOnePlays(t *testing.T) {
	m := fakeManager()
	a, ra, _ := open(t, m, "FM1", mediatest.GreyGreyRed)
	b, rb, _ := open(t, m, "FM2", mediatest.GreyGreyRed)
	c, _, _ := open(t, m, "FM3", mediatest.Silent) // never played
	a.SetLoop(true)
	b.SetLoop(true)
	a.Play()
	ra.wait(t, media.Playing, 5*time.Second)
	b.Play()
	rb.wait(t, media.Playing, 5*time.Second)
	ra.wait(t, media.Pause, 2*time.Second)
	if pl := m.Playing(); len(pl) != 1 || pl[0] != b {
		t.Errorf("%d playing, want only the one played last", len(pl))
	}
	a.Play()
	ra.wait(t, media.Playing, 2*time.Second)
	rb.wait(t, media.Pause, 2*time.Second)
	if pl := m.Playing(); len(pl) != 1 || pl[0] != a {
		t.Errorf("%d playing, want only the first again", len(pl))
	}
	if st := c.State(); !st.Paused {
		t.Errorf("the player never played: %+v", st)
	}
	if m.Len() != 3 {
		t.Errorf("Len %d, want 3", m.Len())
	}
	m.CloseAll()
	if m.Len() != 0 {
		t.Errorf("Len %d after CloseAll", m.Len())
	}
}

// The manager's timeupdate comes every 250 ms while a player plays, and
// not while it's paused.
func testManagerTimeUpdate(t *testing.T) {
	m := fakeManager()
	h, r, _ := open(t, m, "FM4", mediatest.GreyGreyRed)
	h.SetLoop(true)
	h.Play()
	r.wait(t, media.Playing, 5*time.Second)
	n0 := r.count(media.TimeUpdate)
	time.Sleep(1100 * time.Millisecond)
	if n := r.count(media.TimeUpdate) - n0; n < 3 || n > 6 {
		t.Errorf("%d timeupdates in 1.1 s of playing, want 4", n)
	}
	h.Pause()
	r.wait(t, media.Pause, time.Second)
	n1 := r.count(media.TimeUpdate)
	time.Sleep(700 * time.Millisecond)
	if n := r.count(media.TimeUpdate) - n1; n != 0 {
		t.Errorf("%d timeupdates while paused", n)
	}
}

// A manager with no backend makes no players (Linux, Windows arm64, …).
func testManagerNoBackend(t *testing.T) {
	m := media.NewManager(nil)
	if err := m.Available(); !errors.Is(err, media.ErrNoBackend) {
		t.Fatalf("Available %v, want ErrNoBackend (this test binary registers none)", err)
	}
	src, _ := mediatest.Source("FM5", mediatest.GreyGreyRed, false)
	if _, err := m.Open(src, nil, nil); err == nil || m.Len() != 0 {
		t.Errorf("Open: %v, %d players", err, m.Len())
	}
	if media.Available() == nil {
		t.Error("media.Available with nothing registered")
	}
}

// slackSource is a Source reading url through c.DownloadRange, as the app
// opens a message's video (core.OpenRange).
func slackSource(c *slack.Client, id, url string) media.Source {
	return media.Source{FileID: id, Mime: "video/mp4", Ext: "mp4", Open: func(ctx context.Context, off int64) (io.ReadCloser, media.Info, error) {
		resp, info, err := c.DownloadRange(ctx, url, off, -1)
		mi := media.Info{Status: info.Status, Total: info.Total, Seekable: info.Seekable}
		if err != nil {
			return nil, mi, err
		}
		return resp.Body, mi, nil
	}}
}

// SKEPTIC note 1's first test: files.slack.com is assumed to answer
// ranges (206), and nothing may depend on it. The fixture plays to its end
// through the Slack client (the recorded TLS hello's transport, the
// cookie, Download's guards) both from a server answering ranges and from
// one that answers every request with the whole file (200), with the moov
// first and at the end; the one log line says which it was.
func TestPlaysOverDownloadRange(t *testing.T) {
	for _, tc := range []struct {
		name  string
		data  []byte
		whole bool
	}{
		{"206 faststart", mediatest.GreyGreyRed, false},
		{"206 moov at the end", mediatest.MoovAtEnd, false},
		{"200 faststart", mediatest.GreyGreyRed, true},
		{"200 moov at the end", mediatest.MoovAtEnd, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ranges atomic.Int32
			h := mediatest.Handler(tc.data, tc.whole)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Cookie") != "d=xoxd-test" {
					http.Error(w, "no cookie", 403)
					return
				}
				if r.Header.Get("Range") != "" {
					ranges.Add(1)
				}
				h.ServeHTTP(w, r)
			}))
			defer srv.Close()
			c := slack.New(slack.Creds{Cookie: "xoxd-test", UserID: "USELF", TeamURL: srv.URL + "/"})
			logf, lines := logLines()
			m := media.NewManager(media.NewFake(media.FakeOptions{Log: logf}))
			id := fmt.Sprintf("FDR%d", time.Now().UnixNano())
			r := newRecorder()
			p, err := m.Open(slackSource(c, id, srv.URL+"/files-pri/T1-"+id+"/v.mp4"), r.frameReady, r.onEvent)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			p.Play()
			g := draw(p)
			md := r.wait(t, media.LoadedMetadata, 10*time.Second)
			r.wait(t, media.Ended, 10*time.Second)
			g.end()
			if md.State.Duration != 3*time.Second || md.State.Size.X != 320 {
				t.Errorf("metadata %+v", md.State)
			}
			if ranges.Load() == 0 {
				t.Error("no request asked for a range")
			}
			p.Close()
			<-p.Done()
			status := "206"
			if tc.whole {
				status = "200"
			}
			want := fmt.Sprintf(`media: %s: http %s, %d bytes, seekable %v, ftyp "isom", video "avc1"`, id, status, len(tc.data), !tc.whole)
			deadline := time.Now().Add(2 * time.Second)
			for len(lines()) == 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if l := lines(); len(l) != 1 || !strings.Contains(l[0], want) {
				t.Errorf("logged %q, want %q", l, want)
			}
		})
	}
}

// A stream is held to 30 s of the file's average bitrate past the
// position, and 8 MB more; nothing holds it before the metadata or near
// the end.
func testPaceLimit(t *testing.T) {
	const total = 600 << 20 // a 10-minute video of 600 MB: 1 MB a second
	for _, tc := range []struct {
		pos, dur time.Duration
		want     int64
	}{
		{0, 0, -1},                            // no metadata yet
		{0, 10 * time.Minute, 30<<20 + 8<<20}, // 30 s of it
		{2 * time.Minute, 10 * time.Minute, 150<<20 + 8<<20},
		{9*time.Minute + 40*time.Second, 10 * time.Minute, -1}, // the rest
		{0, 3 * time.Second, -1},                               // a clip shorter than the lead
	} {
		if got := media.PaceLimit(total, tc.pos, tc.dur); got != tc.want {
			t.Errorf("at %v of %v: %d, want %d", tc.pos, tc.dur, got, tc.want)
		}
	}
	if got := media.PaceLimit(-1, 0, time.Minute); got != -1 {
		t.Errorf("an unknown size: %d, want no limit", got)
	}
}

// A request Pace holds while the player is paused costs no wake-ups: it
// waits on the state, not a timer. Round 3's review, a MINOR: AVPlayer
// keeps its to-end request open while paused, and the request held there
// woke 10 times a second for as long as the tile stayed on screen. Once it
// plays, the limit moving with the position, Pace looks again every 100 ms,
// and lets the request go once the limit passes it.
func TestPaceWaitsWhilePaused(t *testing.T) {
	src, _ := mediatest.Source("FPACE", mediatest.GreyGreyRed, false)
	rs := source(src, quiet, nil)
	defer rs.Close()
	var b media.Base
	b.Init() // paused
	b.Update(func(st *media.State) { st.Duration = 10 * time.Minute })
	var wakes atomic.Int64
	undo := media.SetPaceWake(func() { wakes.Add(1) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan bool, 1)
	const cur = 9 << 20 // past 30 s of a 10-minute file's bitrate and the 8 MB slack: held
	go func() { done <- b.Pace(ctx, rs, cur) }()
	defer func() {
		cancel()
		<-done
		undo()
	}()
	time.Sleep(600 * time.Millisecond)
	if n := wakes.Load(); n != 1 {
		t.Errorf("paused for 600 ms, the held request woke %d times, want once (its wait)", n)
	}
	select {
	case <-done:
		t.Fatal("Pace let the request go while paused")
	default:
	}
	b.Update(func(st *media.State) { st.Paused, st.Ready = false, media.HaveEnoughData })
	time.Sleep(450 * time.Millisecond)
	if n := wakes.Load(); n < 3 {
		t.Errorf("playing for 450 ms: %d waits in all, want it looking again every 100 ms", n)
	}
	b.Update(func(st *media.State) { st.Pos = 9*time.Minute + 40*time.Second }) // the rest is within the lead
	select {
	case ok := <-done:
		if !ok {
			t.Error("Pace ended as if cancelled")
		}
		done <- ok // for the deferred wait
	case <-time.After(2 * time.Second):
		t.Fatal("the limit passed the request and Pace held it on")
	}
}

// box is an ISO BMFF box: a 32-bit size, or 1 and a 64-bit size (large),
// its type and body.
func box(typ string, body []byte) []byte {
	b := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(b, uint32(8+len(body)))
	copy(b[4:], typ)
	return append(b, body...)
}

// liar is a box header claiming size bytes (a 64-bit size), with no body.
func liar(typ string, size uint64) []byte {
	b := make([]byte, 16)
	binary.BigEndian.PutUint32(b, 1)
	copy(b[4:], typ)
	binary.BigEndian.PutUint64(b[8:], size)
	return b
}

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

// Box sizes a file can't have (near 2^63, or 2^64-1, which is negative as
// an int64) at the top level, in the moov, in a trak, and past the first
// 64 KB: the probe gives up on them instead of wrapping its offsets (an
// upload crafted so crashed whoever played it).
func testProbeLyingSizes(t *testing.T) {
	ftyp := mediatest.GreyGreyRed[:32]
	mvhd := box("mvhd", make([]byte, 100))
	pad := box("free", make([]byte, 70<<10)) // pushes what follows past the head
	for name, data := range map[string][]byte{
		"top level":        cat(ftyp, liar("free", math.MaxInt64)),
		"top level, 2^64":  cat(ftyp, liar("free", math.MaxUint64)),
		"top, then moov":   cat(ftyp, liar("free", math.MaxInt64-40), box("moov", mvhd)),
		"in the moov":      cat(ftyp, box("moov", cat(mvhd, liar("trak", math.MaxInt64)))),
		"in the moov, 2nd": cat(ftyp, box("moov", cat(mvhd, box("udta", nil), liar("free", math.MaxInt64-7)))),
		"in a trak":        cat(ftyp, box("moov", cat(mvhd, box("trak", cat(box("tkhd", make([]byte, 84)), liar("mdia", math.MaxInt64)))))),
		"in a trak, 32bit": cat(ftyp, box("moov", cat(mvhd, box("trak", cat(box("tkhd", make([]byte, 84)), []byte{0xff, 0xff, 0xff, 0xff, 'm', 'd', 'i', 'a'}))))),
		"past the head":    cat(ftyp, pad, liar("free", math.MaxInt64)),
		"past the head, 2": cat(ftyp, pad, box("free", nil), liar("mdat", math.MaxInt64-3)),
		"huge duration":    cat(ftyp, box("moov", box("mvhd", append([]byte{1, 0, 0, 0}, bytes.Repeat([]byte{0xff}, 28)...)))),
	} {
		t.Run(name, func(t *testing.T) {
			p := media.ProbeMP4(data) // a panic fails the test
			if p.Entry == "avc1" {
				t.Errorf("%+v from a file with no video track", p)
			}
		})
	}
}

// A moov longer than the probe keeps, its video track after what's kept,
// is a video unknown ("?"), not a file with no video ("none").
func testProbeLongMoov(t *testing.T) {
	ftyp := mediatest.GreyGreyRed[:32]
	audio := box("trak", cat(box("tkhd", make([]byte, 84)), box("mdia", box("hdlr", append(make([]byte, 8), "soun"...))), box("free", make([]byte, 80<<10))))
	data := cat(ftyp, box("moov", cat(box("mvhd", make([]byte, 100)), audio, box("trak", nil))))
	if p := media.ProbeMP4(data); p.Entry != "?" {
		t.Errorf("entry %q, want ? (the video track may be past the 64 KB read)", p.Entry)
	}
}

// FuzzProbeMP4: whatever the bytes, the probe neither panics nor loops.
func FuzzProbeMP4(f *testing.F) {
	for _, seed := range [][]byte{
		mediatest.GreyGreyRed, mediatest.MoovAtEnd, mediatest.Silent,
		cat(mediatest.GreyGreyRed[:32], liar("free", math.MaxInt64)),
		cat(mediatest.GreyGreyRed[:32], box("moov", liar("trak", math.MaxInt64))),
		[]byte("<html>sign in</html>"),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		media.ProbeMP4(b)
	})
}

const mb = 1 << 20

// bigFile is n bytes, distinct at every offset.
func bigFile(n int) []byte {
	b := make([]byte, n)
	for i := 0; i+8 <= n; i += 8 {
		binary.LittleEndian.PutUint64(b[i:], uint64(i)*0x9e3779b97f4a7c15)
	}
	return b
}

// settled waits until o's bodies stop bringing bytes, and returns their
// count.
func settled(t *testing.T, o *mediatest.Opener) int64 {
	t.Helper()
	last, still := int64(-1), 0
	for i := 0; i < 600; i++ {
		n := o.Stats().Bytes
		if n == last {
			if still++; still >= 20 {
				return n
			}
		} else {
			still = 0
		}
		last = n
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the source kept reading: %d bytes", last)
	return 0
}

func readAt(t *testing.T, s *media.RangeSource, off int64, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := s.ReadAt(b, off); err != nil {
		t.Fatalf("ReadAt(%d, %d): %v", off, n, err)
	}
	return b
}

func quiet(string, ...any) {}

// logLines is a log func and what it logged.
func logLines() (func(string, ...any), func() []string) {
	var mu sync.Mutex
	var lines []string
	return func(f string, a ...any) {
			mu.Lock()
			lines = append(lines, fmt.Sprintf(f, a...))
			mu.Unlock()
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), lines...)
		}
}

// source is a RangeSource of src logging into logf, with a set of logged
// files of its test's own (a test run again in the same process logs
// again).
func source(src media.Source, logf func(string, ...any), logged *sync.Map) *media.RangeSource {
	if logged == nil {
		logged = new(sync.Map)
	}
	return media.NewRangeSource(src, media.RangeOptions{Log: logf, Logged: logged})
}

// The fixture read through the source is the fixture: one GET, the
// answer's size, the first answer's status.
func testRangeSourceReadsAll(t *testing.T) {
	src, o := mediatest.Source("FRS1", mediatest.GreyGreyRed, false)
	s := source(src, quiet, nil)
	defer s.Close()
	info, err := s.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info != (media.Info{Status: 206, Total: int64(len(mediatest.GreyGreyRed)), Seekable: true}) {
		t.Errorf("info %+v", info)
	}
	if got := readAt(t, s, 0, len(mediatest.GreyGreyRed)); !bytes.Equal(got, mediatest.GreyGreyRed) {
		t.Error("the bytes read aren't the file's")
	}
	if _, err := s.ReadSome(context.Background(), make([]byte, 10), info.Total); !errors.Is(err, io.EOF) {
		t.Errorf("a read at the end: %v, want io.EOF", err)
	}
	if st := o.Stats(); len(st.Offsets) != 1 || st.Bytes != info.Total {
		t.Errorf("%d GETs (%v) bringing %d bytes, want one", len(st.Offsets), st.Offsets, st.Bytes)
	}
}

// The GET reads at most ReadAhead past the furthest byte read, and on as
// reads move on: a paused player's source stops there.
func testRangeSourceReadAhead(t *testing.T) {
	data := bigFile(40 * mb)
	src, o := mediatest.Source("FRS2", data, false)
	s := source(src, quiet, nil)
	defer s.Close()
	if !bytes.Equal(readAt(t, s, 0, mb), data[:mb]) {
		t.Fatal("bytes differ")
	}
	n := settled(t, o)
	if n < mb+media.ReadAhead || n > mb+media.ReadAhead+64<<10 {
		t.Errorf("after reading 1 MB the GET brought %d bytes, want 9 MB (1 MB and 8 MB ahead)", n)
	}
	if !bytes.Equal(readAt(t, s, 5*mb, 4096), data[5*mb:5*mb+4096]) {
		t.Fatal("bytes differ")
	}
	if got := len(o.Stats().Offsets); got != 1 {
		t.Errorf("a read of what was read ahead made %d GETs, want the one", got)
	}
	// a read just past what's come waits for the GET, which reads on
	off := int64(n) + 100<<10
	if !bytes.Equal(readAt(t, s, off, 4096), data[off:off+4096]) {
		t.Fatal("bytes differ")
	}
	n2 := settled(t, o)
	if want := off + 4096 + media.ReadAhead; n2 < want || n2 > want+64<<10 {
		t.Errorf("after a read at %d the GET brought %d bytes, want %d", off, n2, want)
	}
	if st := o.Stats(); len(st.Offsets) != 1 {
		t.Errorf("GETs at %v, want one", st.Offsets)
	}
}

// The cache holds at most CacheMax: reading a 40 MB file through keeps
// 16 MB, and every byte comes once.
func testRangeSourceCacheCap(t *testing.T) {
	data := bigFile(40 * mb)
	src, o := mediatest.Source("FRS3", data, false)
	s := source(src, quiet, nil)
	defer s.Close()
	for off := 0; off < len(data); off += mb {
		if !bytes.Equal(readAt(t, s, int64(off), mb), data[off:off+mb]) {
			t.Fatalf("bytes at %d differ", off)
		}
		if c := s.Stats().Cached; c > media.CacheMax {
			t.Fatalf("at %d MB the cache holds %d bytes, over %d", off/mb, c, media.CacheMax)
		}
	}
	settled(t, o)
	if st := o.Stats(); len(st.Offsets) != 1 || st.Bytes != int64(len(data)) {
		t.Errorf("GETs at %v brought %d bytes, want one bringing the file once", st.Offsets, st.Bytes)
	}
}

// Scattered seeks on a slow link leave blocks partly filled: each counts
// whole (it holds its 256 KB), so the cache stays within CacheMax.
func testRangeSourceCacheCountsBlocks(t *testing.T) {
	data := bigFile(100 * mb)
	src, o := mediatest.Source("FRS4", data, false)
	o.Delay = time.Millisecond
	s := source(src, quiet, nil)
	defer s.Close()
	r := rand.New(rand.NewSource(2))
	for i := 0; i < 120; i++ {
		off := r.Int63n(int64(len(data)) - 4096)
		if !bytes.Equal(readAt(t, s, off, 4096), data[off:off+4096]) {
			t.Fatalf("bytes at %d differ", off)
		}
		if c := s.Stats().Cached; c > media.CacheMax+media.BlockSize*2 {
			t.Fatalf("after %d seeks the blocks hold %d bytes, over %d", i, c, media.CacheMax)
		}
	}
}

// Two readers far apart, each reading in order (a demuxer's video and its
// audio, AVFoundation's request from 0 and its request for the moov),
// each keep a GET: the GETs don't change hands with every read.
func TestRangeSourceTwoReaders(t *testing.T) {
	data := bigFile(40 * mb)
	src, o := mediatest.Source("FRS5", data, false)
	o.Delay = 100 * time.Microsecond
	s := source(src, quiet, nil)
	defer s.Close()
	var wg sync.WaitGroup
	for _, base := range []int64{0, 20 * mb} {
		wg.Add(1)
		go func(base int64) {
			defer wg.Done()
			b := make([]byte, 64<<10)
			for off := base; off < base+6*mb; off += int64(len(b)) {
				if _, err := s.ReadAt(b, off); err != nil {
					t.Error(err)
					return
				}
				if !bytes.Equal(b, data[off:off+int64(len(b))]) {
					t.Errorf("bytes at %d differ", off)
					return
				}
			}
		}(base)
	}
	wg.Wait()
	st, rs := o.Stats(), s.Stats()
	t.Logf("two readers of 6 MB each, 20 MB apart: %d GETs at %v, %d restarts, %d bytes", len(st.Offsets), st.Offsets, rs.Restarts, st.Bytes)
	if len(st.Offsets) > 2 || rs.Restarts != 0 || st.MaxOpen > 2 {
		t.Errorf("%d GETs, %d restarts, %d open at once: want one GET each", len(st.Offsets), rs.Restarts, st.MaxOpen)
	}
}

// Three readers far apart share two GETs: one changes hands at most once
// a tenure, never at each read.
func testRangeSourceThreeReaders(t *testing.T) {
	data := bigFile(60 * mb)
	src, o := mediatest.Source("FRS6", data, false)
	o.Delay = 200 * time.Microsecond
	s := source(src, quiet, nil)
	defer s.Close()
	var wg sync.WaitGroup
	start := time.Now()
	for _, base := range []int64{0, 20 * mb, 40 * mb} {
		wg.Add(1)
		go func(base int64) {
			defer wg.Done()
			b := make([]byte, 64<<10)
			for off := base; off < base+3*mb; off += int64(len(b)) {
				if _, err := s.ReadAt(b, off); err != nil {
					t.Error(err)
					return
				}
			}
		}(base)
	}
	wg.Wait()
	took := time.Since(start)
	st, rs := o.Stats(), s.Stats()
	t.Logf("three readers of 3 MB, 20 MB apart, in %v: %d GETs, %d restarts, %d bytes, %d open at most", took, len(st.Offsets), rs.Restarts, st.Bytes, st.MaxOpen)
	// a restart needs a GET to have brought 1 MB or had 300 ms: 9 MB read
	// allow 9 by bytes, and the time allows took/300ms
	if bound := int64(9+took/(300*time.Millisecond)) + 3; int64(len(st.Offsets)) > bound || st.MaxOpen > 2 {
		t.Errorf("%d GETs (%d open at once), want at most %d", len(st.Offsets), st.MaxOpen, bound)
	}
}

// A seek outside what was read gets a GET of its own; back inside it,
// nothing is fetched again; a third place takes the least recently read
// GET's place.
func testRangeSourceRestartOnSeek(t *testing.T) {
	data := bigFile(40 * mb)
	src, o := mediatest.Source("FRS7", data, false)
	s := source(src, quiet, nil)
	defer s.Close()
	readAt(t, s, 0, 64<<10)
	readAt(t, s, 30*mb+12345, 64<<10)
	readAt(t, s, 100, 64<<10) // still cached
	settled(t, o)
	want := []int64{0, 30 * mb}
	if got := o.Stats().Offsets; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("GETs at %v, want %v", got, want)
	}
	time.Sleep(350 * time.Millisecond) // the GETs had their tenure
	readAt(t, s, 20*mb, 64<<10)
	if got := o.Stats().Offsets; len(got) != 3 || got[2] != 20*mb {
		t.Errorf("GETs at %v, want a third at 20 MB", got)
	}
	if st := s.Stats(); st.Restarts != 1 || st.MaxInFlight != 2 {
		t.Errorf("%+v, want 1 restart, two GETs at once at most", st)
	}
}

// A GET started for a read in a block partly cached starts at the
// block's first missing byte, not at its start.
func testRangeSourceStartsAtMissingByte(t *testing.T) {
	data := bigFile(4 * mb)
	src, o := mediatest.Source("FRS8", data, false)
	o.Cut = 100 << 10 // the first body ends 100 KB into the first block
	s := source(src, quiet, nil)
	defer s.Close()
	readAt(t, s, 0, 50<<10)
	o.Change(func(o *mediatest.Opener) { o.Cut = 0 })
	readAt(t, s, 120<<10, 50<<10)
	if got := o.Stats().Offsets; len(got) != 2 || got[1] != 100<<10 {
		t.Errorf("GETs at %v, want the second at the first missing byte, 102400", got)
	}
}

// moovAtEnd is a file of about n bytes: ftyp, an mdat, then the fixture's
// moov (an original not made for progressive playback).
func moovAtEnd(n int) []byte {
	f := mediatest.MoovAtEnd
	head := f[:40] // ftyp, free
	moov := f[mediatest.MoovAtEndMoov:]
	mdat := make([]byte, n)
	binary.BigEndian.PutUint32(mdat, uint32(n))
	copy(mdat[4:], "mdat")
	return append(append(append([]byte(nil), head...), mdat...), moov...)
}

// A file whose moov is at its end: the demuxer reads the start, jumps to
// the moov once and back; the log line then names the video's sample
// entry, once for the file.
func testRangeSourceMoovAtEnd(t *testing.T) {
	data := moovAtEnd(20 * mb)
	moovAt := int64(len(data) - (len(mediatest.MoovAtEnd) - mediatest.MoovAtEndMoov))
	logf, lines := logLines()
	src, o := mediatest.Source("FRS9", data, false)
	s := source(src, logf, nil)
	readAt(t, s, 0, 64<<10)
	if p := s.Probe(); p.Brand != "isom" || p.Entry != "" || p.MoovAt != -1 || p.NextAt != moovAt {
		t.Errorf("after the start: %+v, want the brand, and the box after the mdat next", p)
	}
	readAt(t, s, moovAt, int(int64(len(data))-moovAt))
	readAt(t, s, 12*mb, 64<<10) // the mdat, past the first GET's read-ahead
	s.Close()
	s.Wait()
	st := o.Stats()
	if len(st.Offsets) != 3 || st.Offsets[0] != 0 || st.Offsets[1] != moovAt/media.BlockSize*media.BlockSize || st.Offsets[2] != 12*mb {
		t.Errorf("GETs at %v, want the start, the moov's block, the mdat", st.Offsets)
	}
	if p := s.Probe(); p.Entry != mediatest.SampleEntry || p.Width != 320 || p.Height != 180 || p.Duration != 3*time.Second {
		t.Errorf("probe %+v", p)
	}
	if l := lines(); len(l) != 1 || !strings.Contains(l[0], `FRS9: http 206, `+fmt.Sprint(len(data))+` bytes, seekable true, ftyp "isom", video "avc1", moov at the end`) {
		t.Errorf("logged %q", l)
	}
	if st.Open != 0 {
		t.Errorf("%d bodies left open after Close", st.Open)
	}
}

// A server ignoring ranges (a 200): the file is read in order from byte
// 0, a read ahead waits for it, a read behind what's cached starts over
// from 0; the log says so.
func testRangeSource200(t *testing.T) {
	data := bigFile(40 * mb)
	logf, lines := logLines()
	src, o := mediatest.Source("FRS10", data, true)
	s := source(src, logf, nil)
	defer s.Close()
	if !bytes.Equal(readAt(t, s, 10*mb, 4096), data[10*mb:10*mb+4096]) {
		t.Fatal("bytes differ")
	}
	info, _ := s.Info(context.Background())
	if info.Seekable || info.Status != 200 || info.Total != int64(len(data)) {
		t.Errorf("info %+v, want a 200, not seekable", info)
	}
	for off := 10 * mb; off < len(data); off += mb {
		readAt(t, s, int64(off), mb)
	}
	time.Sleep(350 * time.Millisecond)                    // its tenure
	if !bytes.Equal(readAt(t, s, 0, 4096), data[:4096]) { // evicted: from 0 again
		t.Fatal("bytes differ")
	}
	settled(t, o)
	// the first asked for its read's block, and got the file from 0
	if st := o.Stats(); len(st.Offsets) != 2 || st.Offsets[0] != 10*mb || st.Offsets[1] != 0 || st.MaxOpen != 1 {
		t.Errorf("GETs at %v (%d open at once), want one from 10 MB answered from 0, then from 0", st.Offsets, st.MaxOpen)
	}
	s.Close()
	if l := lines(); len(l) != 1 || !strings.Contains(l[0], "FRS10: http 200, 41943040 bytes, seekable false") {
		t.Errorf("logged %q", l)
	}
}

// Close ends a read waiting for its bytes at once, and the GET's body.
func testRangeSourceCloseCancels(t *testing.T) {
	data := bigFile(40 * mb)
	src, o := mediatest.Source("FRS11", data, true)
	o.Delay = 20 * time.Millisecond // 32 KB a read: a slow network
	s := source(src, quiet, nil)
	done := make(chan error, 1)
	go func() {
		_, err := s.ReadAt(make([]byte, 10), 30*mb)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	s.Close()
	select {
	case err := <-done:
		if !errors.Is(err, media.ErrClosed) {
			t.Errorf("the waiting read: %v, want ErrClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close didn't end the waiting read")
	}
	s.Wait()
	if st := o.Stats(); st.Open != 0 || st.MaxOpen != 1 {
		t.Errorf("%d bodies open after Close (%d at most)", st.Open, st.MaxOpen)
	}
	if _, err := s.ReadSome(context.Background(), make([]byte, 1), 0); !errors.Is(err, media.ErrClosed) {
		t.Errorf("a read after Close: %v", err)
	}
	// a read's own context ends it too
	s2 := source(src, quiet, nil)
	defer s2.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := s2.ReadSome(ctx, make([]byte, 1), 35*mb); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a read whose context ended: %v", err)
	}
}

// A GET that fails to open fails the reads; reads right after don't ask
// again; the failure is the file's log line, with the status and no URL.
func testRangeSourceOpenError(t *testing.T) {
	logf, lines := logLines()
	src, o := mediatest.Source("FRS12", mediatest.GreyGreyRed, false)
	o.Fail, o.FailStatus = errors.New("slack: not a file URL (https://files.slack.com/files-pri/T1-F1/secret.mp4)"), 403
	s := source(src, logf, nil)
	defer s.Close()
	for i := 0; i < 3; i++ {
		if _, err := s.ReadSome(context.Background(), make([]byte, 10), 0); err == nil || err.Error() != o.Fail.Error() {
			t.Errorf("read %d: %v, want the GET's error", i, err)
		}
	}
	if n := len(o.Stats().Offsets); n != 1 {
		t.Errorf("%d GETs, want 1", n)
	}
	if l := lines(); len(l) != 1 || l[0] != "media: FRS12: http 403, the file wasn't served: the request failed" {
		t.Errorf("logged %q", l)
	}
}

// A server that cuts every body at the same byte: the read waiting past
// it fails after the GET that brought nothing new, not a GET a round
// trip; then the source holds off (1 s, then 2 s).
func TestRangeSourceShortBodies(t *testing.T) {
	data := bigFile(4 * mb)
	src, o := mediatest.Source("FRS13", data, false)
	o.Cut = 3 * mb
	s := source(src, quiet, nil)
	defer s.Close()
	readAt(t, s, 0, 64<<10)
	settled(t, o)
	t0 := time.Now()
	_, err := s.ReadAt(make([]byte, 4096), 3*mb+100<<10)
	if !errors.Is(err, media.ErrShort) || time.Since(t0) > time.Second {
		t.Errorf("the read past the cut: %v after %v, want ErrShort at once", err, time.Since(t0))
	}
	if n := len(o.Stats().Offsets); n != 2 {
		t.Errorf("%d GETs, want 2 (the one cut, the one bringing nothing)", n)
	}
	if _, err := s.ReadSome(context.Background(), make([]byte, 10), 3*mb+200<<10); !errors.Is(err, media.ErrShort) || len(o.Stats().Offsets) != 2 {
		t.Errorf("a read within the hold: %v, %d GETs; want the error, no GET", err, len(o.Stats().Offsets))
	}
	time.Sleep(1100 * time.Millisecond)
	s.ReadSome(context.Background(), make([]byte, 10), 3*mb+200<<10)
	time.Sleep(1200 * time.Millisecond) // within the doubled hold
	s.ReadSome(context.Background(), make([]byte, 10), 3*mb+200<<10)
	if n := len(o.Stats().Offsets); n != 3 {
		t.Errorf("%d GETs after 2.3 s, want 3 (the second failure holds 2 s)", n)
	}
}

// A server saying when to come back (Retry-After) is left alone that long.
func TestRangeSourceRetryAfter(t *testing.T) {
	src, o := mediatest.Source("FRS14", mediatest.GreyGreyRed, false)
	o.Fail = mediatest.RetryAfter{D: 3 * time.Second}
	s := source(src, quiet, nil)
	defer s.Close()
	s.ReadSome(context.Background(), make([]byte, 10), 0)
	time.Sleep(1500 * time.Millisecond)
	if _, err := s.ReadSome(context.Background(), make([]byte, 10), 0); err == nil || len(o.Stats().Offsets) != 1 {
		t.Errorf("1.5 s into a 3 s Retry-After: %v, %d GETs; want the error, no new GET", err, len(o.Stats().Offsets))
	}
}

// A later answer for another version of the file (a new validator), or
// the whole file after ranges, fails the source: its bytes aren't mixed in.
func TestRangeSourceChanged(t *testing.T) {
	for name, change := range map[string]func(o *mediatest.Opener){
		"etag":  func(o *mediatest.Opener) { o.ETag = `"v2"` },
		"200":   func(o *mediatest.Opener) { o.Whole = true },
		"total": func(o *mediatest.Opener) { o.Data = o.Data[:30*mb] },
	} {
		t.Run(name, func(t *testing.T) {
			data := bigFile(40 * mb)
			src, o := mediatest.Source("FRS15"+name, data, false)
			o.ETag = `"v1"`
			s := source(src, quiet, nil)
			defer s.Close()
			readAt(t, s, 0, 4096)
			o.Change(change)
			if _, err := s.ReadAt(make([]byte, 4096), 25*mb); !errors.Is(err, media.ErrChanged) {
				t.Errorf("a read after the file changed: %v, want ErrChanged", err)
			}
			if _, err := s.ReadAt(make([]byte, 10), 100); !errors.Is(err, media.ErrChanged) {
				t.Errorf("even of what's cached: %v, want ErrChanged", err)
			}
		})
	}
}

// A file the answers didn't size: a read past its end is the end (the
// 416 names the size), not an error.
func testRangeSourceUnknownTotal(t *testing.T) {
	data := bigFile(mb)
	src, o := mediatest.Source("FRS16", data, false)
	o.UnknownTotal = true
	s := source(src, quiet, nil)
	defer s.Close()
	got := readAt(t, s, 0, mb)
	if !bytes.Equal(got, data) {
		t.Fatal("bytes differ")
	}
	if _, err := s.ReadSome(context.Background(), make([]byte, 10), mb); !errors.Is(err, io.EOF) {
		t.Errorf("a read at the end: %v, want io.EOF", err)
	}
	if _, err := s.ReadSome(context.Background(), make([]byte, 10), 2*mb); !errors.Is(err, io.EOF) {
		t.Errorf("a read past the end: %v, want io.EOF", err)
	}
	// the first read past the end: its GET's 416 says where the end is
	s2 := source(src, quiet, nil)
	defer s2.Close()
	if _, err := s2.ReadSome(context.Background(), make([]byte, 10), 2*mb); !errors.Is(err, io.EOF) {
		t.Errorf("a first read past the end: %v, want io.EOF (the 416's size)", err)
	}
	if n, err := s2.ReadSome(context.Background(), make([]byte, 10), 0); n == 0 || err != nil {
		t.Errorf("then a read at 0: %d, %v", n, err)
	}
}

// A file played twice is logged once.
func testRangeSourceLogOnce(t *testing.T) {
	logf, lines := logLines()
	logged := new(sync.Map)
	for i := 0; i < 2; i++ {
		src, _ := mediatest.Source("FRS17", mediatest.GreyGreyRed, false)
		s := source(src, logf, logged)
		readAt(t, s, 0, len(mediatest.GreyGreyRed))
		s.Close()
		s.Wait()
	}
	if l := lines(); len(l) != 1 || !strings.Contains(l[0], `media: FRS17: http 206, 24943 bytes, seekable true, ftyp "isom", video "avc1"`) || strings.Contains(l[0], "moov at the end") {
		t.Errorf("logged %q, want one line", l)
	}
}

// The probe reads each fixture's brand, sample entry, duration and size,
// and where its moov is.
func testProbeFixtures(t *testing.T) {
	for name, tc := range map[string]struct {
		data   []byte
		moovAt int64
	}{
		"faststart":   {mediatest.GreyGreyRed, 32},
		"moov-at-end": {mediatest.MoovAtEnd, mediatest.MoovAtEndMoov},
		"silent":      {mediatest.Silent, 32},
	} {
		p := media.ProbeMP4(tc.data)
		if p != (media.MP4Info{Brand: "isom", Entry: "avc1", MoovAt: tc.moovAt, NextAt: -1, Duration: 3 * time.Second, Width: 320, Height: 180}) {
			t.Errorf("%s: %+v", name, p)
		}
	}
	if p := media.ProbeMP4([]byte("<html>sign in</html>")); p.Entry != "" || p.Brand != "" {
		t.Errorf("a page: %+v", p)
	}
}

// Two readers to the end of one file, the second starting past the
// first's GET (AVFoundation's 0-end and X-end requests): once the first
// GET reaches the bytes the second brought, it ends, and its reader takes
// them from the cache, so the file comes once between them. Round 4 step
// 5: each kept its GET to the end and the file came twice.
func TestRangeSourceOverlappingReadersShare(t *testing.T) {
	data := bigFile(6 * mb)
	src, o := mediatest.Source("FRSO", data, false)
	o.Delay = time.Millisecond // a network: the GETs take a while
	s := media.NewRangeSource(src, media.RangeOptions{Ahead: 512 << 10, Near: 128 << 10, Log: quiet, Logged: new(sync.Map)})
	defer s.Close()
	read := func(off int64, step time.Duration, done chan<- error) {
		buf := make([]byte, 64<<10)
		for cur := off; cur < int64(len(data)); {
			n, err := s.ReadSome(context.Background(), buf, cur)
			if n > 0 && !bytes.Equal(buf[:n], data[cur:cur+int64(n)]) {
				done <- fmt.Errorf("the bytes at %d differ", cur)
				return
			}
			cur += int64(n)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				done <- err
				return
			}
			time.Sleep(step)
		}
		done <- nil
	}
	a, b := make(chan error, 1), make(chan error, 1)
	go read(0, 3*time.Millisecond, a) // the one behind
	readAt(t, s, 0, 1)                // its GET is open
	go read(2*mb, 0, b)               // past its read-ahead: a GET of its own
	if err := <-b; err != nil {
		t.Fatal(err)
	}
	if err := <-a; err != nil {
		t.Fatal(err)
	}
	st, rs := o.Stats(), s.Stats()
	t.Logf("GETs at %v brought %d bytes of %d; %d merged", st.Offsets, st.Bytes, len(data), rs.Merged)
	if len(st.Offsets) < 2 {
		t.Skip("one GET served both: the second read came within the first's read-ahead")
	}
	if lim := int64(len(data)) * 6 / 5; st.Bytes > lim || rs.Merged == 0 {
		t.Errorf("two readers to the end brought %d bytes of a %d-byte file (%d GETs merged): each read it", st.Bytes, len(data), rs.Merged)
	}
}

// A reader dropped where it read to, and another beginning a little behind
// it (AVFoundation drops its first request to the end and asks again from
// where the asset's bytes end): the second reads again bytes the first
// read, then the first GET's read-ahead, and every byte comes from the
// network once. The least recently used going first, that read-ahead
// (brought before the second reader began, and read by nothing since) went
// before the blocks read again, and a GET brought it again (macOS runs on
// 222f3fc9: two or three 256 KB blocks of TestAVFReadsAhead's file twice).
func TestRangeSourceKeepsReadAhead(t *testing.T) {
	const block = 64 << 10
	data := bigFile(4 * mb)
	src, o := mediatest.Source("FRSK", data, false)
	s := media.NewRangeSource(src, media.RangeOptions{Block: block, Cache: 16 * block, Ahead: 8 * block, Near: 2 * block, Log: quiet, Logged: new(sync.Map)})
	defer s.Close()
	readAt(t, s, 0, 5*block) // the first, dropped there
	if n := settled(t, o); n < 13*block {
		t.Fatalf("its GET stopped at %d, want its read-ahead of 8 blocks past the 5 read", n)
	}
	buf := make([]byte, block)
	for cur := int64(3 * block); cur < int64(len(data)); { // the second, slower than the network
		n, err := s.ReadSome(context.Background(), buf, cur)
		if n > 0 && !bytes.Equal(buf[:n], data[cur:cur+int64(n)]) {
			t.Fatalf("the bytes at %d differ", cur)
		}
		cur += int64(n)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	st := o.Stats()
	t.Logf("GETs at %v, their spans %v: %d bytes of %d", st.Offsets, st.Spans, st.Bytes, len(data))
	if again := st.Again(); again > 0 {
		t.Errorf("%d bytes came twice (GETs at %v): the read-ahead went before the blocks read again", again, st.Offsets)
	}
}

// recorder keeps a player's events, and counts frameReady.
type recorder struct {
	mu     sync.Mutex
	events []media.Event
	ready  atomic.Int64
	ch     chan media.Event
}

// inOrder is whether want's events are in got, in that order.
func inOrder(got, want []media.EventKind) bool {
	i := 0
	for _, k := range got {
		if i < len(want) && k == want[i] {
			i++
		}
	}
	return i == len(want)
}

func newRecorder() *recorder { return &recorder{ch: make(chan media.Event, 1024)} }

func (r *recorder) frameReady() { r.ready.Add(1) }

func (r *recorder) onEvent(ev media.Event) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
	select {
	case r.ch <- ev:
	default:
	}
}

// wait waits for an event of kind k, and returns it.
func (r *recorder) wait(t *testing.T, k media.EventKind, within time.Duration) media.Event {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case ev := <-r.ch:
			if ev.Kind == k {
				return ev
			}
		case <-deadline:
			t.Fatalf("no %v within %v; got %v", k, within, r.kinds())
		}
	}
}

func (r *recorder) kinds() []media.EventKind {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []media.EventKind
	for _, ev := range r.events {
		if ev.Kind != media.TimeUpdate {
			out = append(out, ev.Kind)
		}
	}
	return out
}

func (r *recorder) count(k media.EventKind) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, ev := range r.events {
		if ev.Kind == k {
			n++
		}
	}
	return n
}

// gpu asks for h's frame every 10 ms (a window drawing it) until stop,
// keeping the colours it was handed and when.
type gpu struct {
	stop chan struct{}
	done chan struct{}
	mu   sync.Mutex
	seen []shown
}

type shown struct {
	at time.Duration // the player's position then
	c  color.NRGBA
}

func draw(h media.Player) *gpu {
	g := &gpu{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(g.done)
		tk := time.NewTicker(10 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-g.stop:
				return
			case <-tk.C:
				if c, ok := media.FakeAsk(h); ok {
					g.mu.Lock()
					g.seen = append(g.seen, shown{h.State().Pos, c})
					g.mu.Unlock()
				}
			}
		}
	}()
	return g
}

func (g *gpu) end() []shown {
	close(g.stop)
	<-g.done
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.seen
}

func open(t *testing.T, m *media.Manager, id string, data []byte) (*media.Handle, *recorder, *mediatest.Opener) {
	t.Helper()
	src, o := mediatest.Source(id, data, false)
	r := newRecorder()
	h, err := m.Open(src, r.frameReady, r.onEvent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h, r, o
}

func fakeManager() *media.Manager {
	return media.NewManager(media.NewFake(media.FakeOptions{Log: quiet}))
}

// The fake plays the fixture as a <video> does: metadata (3 s, 320×180),
// data and the first frame, play and playing, a timeupdate every 250 ms,
// the fixture's colours as it goes, then pause and ended at 3 s.
func testFakePlaysFixture(t *testing.T) {
	m := fakeManager()
	h, r, _ := open(t, m, "FF1", mediatest.GreyGreyRed)
	h.Play()
	g := draw(h)
	md := r.wait(t, media.LoadedMetadata, 5*time.Second)
	if d := md.State.Duration; d < 2950*time.Millisecond || d > 3050*time.Millisecond || md.State.Size.X != 320 || md.State.Size.Y != 180 {
		t.Errorf("loadedmetadata: %v %v, want 3 s, 320×180", d, md.State.Size)
	}
	end := r.wait(t, media.Ended, 10*time.Second)
	seen := g.end()
	if !end.State.Ended || !end.State.Paused || end.State.Pos != end.State.Duration {
		t.Errorf("ended: %+v", end.State)
	}
	// play() can come before the metadata (play, waiting, …, playing) or
	// after it (…, play, playing)
	got := r.kinds()
	for _, order := range [][]media.EventKind{
		{media.DurationChange, media.LoadedMetadata, media.LoadedData, media.FirstFrame, media.Playing, media.Pause, media.Ended},
		{media.Play, media.Playing},
	} {
		if !inOrder(got, order) {
			t.Errorf("events %v, want %v in order", got, order)
		}
	}
	if n := len(got); n != 9 && n != 8 || got[n-1] != media.Ended || (n == 9) != (got[0] == media.Play && got[1] == media.Waiting) {
		t.Errorf("events %v", got)
	}
	if n := r.count(media.TimeUpdate); n < 9 || n > 16 {
		t.Errorf("%d timeupdates over 3 s, want about 12 (every 250 ms)", n)
	}
	bad, n := 0, 0
	for _, s := range seen {
		if s.at > 0 {
			n++
			if !mediatest.Matches(s.at, color.RGBA(s.c)) {
				bad++
				if bad < 4 {
					t.Errorf("at %v the frame was %v, want %s", s.at, s.c, mediatest.Want(s.at))
				}
			}
		}
	}
	if n < 100 {
		t.Errorf("only %d frames drawn over 3 s", n)
	}
	if fr := h.Stats().Frames; fr < 60 || fr > 100 {
		t.Errorf("%d frames published over 3 s at 30 fps", fr)
	}
}

// Without the GPU asking (minimized, covered, scrolled off), frames stop
// a second after the last ask, and so do the ticks; an ask brings them
// back. Paused, nothing is published or polled.
func testFakeFramesNeedAsks(t *testing.T) {
	m := fakeManager()
	h, r, _ := open(t, m, "FF2", mediatest.GreyGreyRed)
	h.SetLoop(true)
	h.Play()
	r.wait(t, media.Playing, 5*time.Second)
	time.Sleep(1500 * time.Millisecond) // no asks after Play's
	st1 := h.Stats()
	time.Sleep(500 * time.Millisecond)
	st2 := h.Stats()
	if st2.Frames != st1.Frames || st2.Ticks != st1.Ticks || r.ready.Load() > 40 {
		t.Errorf("no asks for over a second: frames %d→%d, ticks %d→%d, %d repaints", st1.Frames, st2.Frames, st1.Ticks, st2.Ticks, r.ready.Load())
	}
	if p := h.State().Pos; p < 1500*time.Millisecond {
		t.Errorf("the clock stopped with the frames: at %v", p)
	}
	g := draw(h)
	time.Sleep(500 * time.Millisecond)
	g.end()
	st3 := h.Stats()
	if st3.Frames-st2.Frames < 10 {
		t.Errorf("asked again: %d frames in 0.5 s", st3.Frames-st2.Frames)
	}
	h.Pause()
	r.wait(t, media.Pause, time.Second)
	g = draw(h)
	time.Sleep(100 * time.Millisecond)
	st4 := h.Stats()
	time.Sleep(time.Second)
	g.end()
	st5 := h.Stats()
	if st5.Frames != st4.Frames || st5.Ticks != st4.Ticks {
		t.Errorf("paused, drawn: frames %d→%d, ticks %d→%d in 1 s, want none", st4.Frames, st5.Frames, st4.Ticks, st5.Ticks)
	}
}

// A seek while paused shows the frame there (once); seeking and seeked
// fire.
func testFakeSeekPaused(t *testing.T) {
	m := fakeManager()
	h, r, _ := open(t, m, "FF3", mediatest.GreyGreyRed)
	r.wait(t, media.FirstFrame, 5*time.Second)
	if c, ok := media.FakeAsk(h); !ok || !mediatest.Matches(0, color.RGBA(c)) {
		t.Errorf("the first frame: %v %v, want grey 64", c, ok)
	}
	before := r.ready.Load()
	h.Seek(1500 * time.Millisecond)
	ev := r.wait(t, media.Seeked, 2*time.Second)
	if ev.State.Pos != 1500*time.Millisecond || !ev.State.Paused {
		t.Errorf("seeked: %+v", ev.State)
	}
	if c, _ := media.FakeAsk(h); !mediatest.Matches(1500*time.Millisecond, color.RGBA(c)) {
		t.Errorf("after the seek: %v, want grey 192", c)
	}
	if n := r.ready.Load() - before; n != 1 {
		t.Errorf("%d repaints for a seek while paused, want 1", n)
	}
	if r.count(media.Seeking) != 1 {
		t.Errorf("events %v", r.kinds())
	}
}

// A looping video seeks to 0 at its end instead of ending.
func testFakeLoops(t *testing.T) {
	m := fakeManager()
	h, r, _ := open(t, m, "FF4", mediatest.Silent)
	h.SetLoop(true)
	h.Seek(2700 * time.Millisecond)
	h.Play()
	g := draw(h)
	r.wait(t, media.Seeked, 5*time.Second) // the Seek
	r.wait(t, media.Seeked, 5*time.Second) // the loop
	g.end()
	if r.count(media.Ended) != 0 || h.State().Paused {
		t.Errorf("events %v: a loop ended", r.kinds())
	}
	if p := h.State().Pos; p > time.Second {
		t.Errorf("after the loop at %v", p)
	}
}

// What can't play errors with HTML5's codes: a source that fails to open
// (2, network), bytes that aren't a video (4), a decode error (3).
func testFakeErrors(t *testing.T) {
	m := fakeManager()
	src, o := mediatest.Source("FF5", mediatest.GreyGreyRed, false)
	o.Fail = errors.New("slack: not a file URL")
	r := newRecorder()
	h, err := m.Open(src, r.frameReady, r.onEvent)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if ev := r.wait(t, media.Error, 5*time.Second); ev.State.Err != media.ErrSrcNotSupported {
		t.Errorf("a source that fails before its metadata: error %d, want 4 (Chromium's for a src)", ev.State.Err)
	}
	_, r2, _ := open(t, m, "FF6", []byte("<html>sign in</html>"))
	if ev := r2.wait(t, media.Error, 5*time.Second); ev.State.Err != media.ErrSrcNotSupported {
		t.Errorf("a page: error %d, want 4", ev.State.Err)
	}
	m3 := media.NewManager(media.NewFake(media.FakeOptions{Err: media.ErrDecode, Log: quiet}))
	h3, r3, _ := open(t, m3, "FF7", mediatest.GreyGreyRed)
	h3.Play()
	if ev := r3.wait(t, media.Error, 5*time.Second); ev.State.Err != media.ErrDecode || ev.State.Duration == 0 {
		t.Errorf("a decode error: %+v", ev.State)
	}
	time.Sleep(300 * time.Millisecond)
	if r3.count(media.Playing) != 0 || h3.Stats().Frames != 0 {
		t.Errorf("a player with an error played: %v", r3.kinds())
	}
}

// Close ends the player: its events, its source's GET, its place in the
// manager.
func testFakeClose(t *testing.T) {
	m := fakeManager()
	h, r, o := open(t, m, "FF8", mediatest.GreyGreyRed)
	h.Play()
	r.wait(t, media.Playing, 5*time.Second)
	if m.Len() != 1 {
		t.Errorf("Len %d", m.Len())
	}
	h.Close()
	select {
	case <-h.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the handle's goroutine outlived Close")
	}
	if m.Len() != 0 {
		t.Errorf("Len %d after Close", m.Len())
	}
	deadline := time.Now().Add(2 * time.Second)
	for o.Stats().Open != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := o.Stats().Open; n != 0 {
		t.Errorf("%d bodies open after Close", n)
	}
	n := r.ready.Load()
	time.Sleep(200 * time.Millisecond)
	if r.ready.Load() != n {
		t.Error("frames after Close")
	}
}

// The fake draws its still, the poster, until its first frame and after
// an error, as the real backends draw theirs.
func testFakePoster(t *testing.T) {
	poster := paint.NewImageOp(image.NewRGBA(image.Rect(0, 0, 32, 18)))
	m := media.NewManager(media.NewFake(media.FakeOptions{Log: quiet, FailAfter: 300 * time.Millisecond}))
	src, o := mediatest.Source("FF9", mediatest.GreyGreyRed, false)
	o.Delay = 200 * time.Millisecond // the first frame comes late
	r := newRecorder()
	h, err := m.Open(src, r.frameReady, r.onEvent)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.Op(poster, image.Pt(320, 180))
	if got := media.FakeImage(h); got != poster {
		t.Error("before the first frame: not the poster")
	}
	r.wait(t, media.FirstFrame, 5*time.Second)
	if got := media.FakeImage(h); got == poster {
		t.Error("after the first frame: still the poster")
	}
	h.Play()
	g := draw(h)
	r.wait(t, media.Error, 5*time.Second)
	g.end()
	if got := media.FakeImage(h); got != poster {
		t.Error("after an error: not the poster")
	}
}

// A player that fails mid-file isn't playing: the timeupdates stop and
// the manager doesn't list it, though HTML leaves it unpaused.
func testManagerFailedNotPlaying(t *testing.T) {
	m := media.NewManager(media.NewFake(media.FakeOptions{Log: quiet, FailAfter: 500 * time.Millisecond}))
	h, r, _ := open(t, m, "FF10", mediatest.GreyGreyRed)
	h.Play()
	g := draw(h)
	defer g.end()
	ev := r.wait(t, media.Error, 5*time.Second)
	if ev.State.Err != media.ErrNetwork || ev.State.Paused {
		t.Errorf("error %+v, want 2 and not paused", ev.State)
	}
	n := r.count(media.TimeUpdate)
	time.Sleep(700 * time.Millisecond)
	if d := r.count(media.TimeUpdate) - n; d != 0 {
		t.Errorf("%d timeupdates after the error", d)
	}
	if pl := m.Playing(); len(pl) != 0 {
		t.Errorf("%d listed as playing after the error", len(pl))
	}
	if h.Events() != nil {
		t.Error("a handle's Events isn't nil: a reader there would take events from the coordinator")
	}
}

// Close ends the source's GET mid-body: a big file on a slow link is
// still being read ahead when the player closes.
func testFakeCloseEndsGET(t *testing.T) {
	m := fakeManager()
	src, o := mediatest.Source("FF11", bigFile(40*mb), false)
	o.Delay = 5 * time.Millisecond
	r := newRecorder()
	h, err := m.Open(src, r.frameReady, r.onEvent)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := o.Stats().Open; n != 1 {
		t.Fatalf("%d bodies open before Close, want the one reading ahead", n)
	}
	h.Close()
	<-h.Done()
	deadline := time.Now().Add(2 * time.Second)
	for o.Stats().Open != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := o.Stats().Open; n != 0 {
		t.Errorf("%d bodies open after Close", n)
	}
}
