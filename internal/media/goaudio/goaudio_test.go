package goaudio

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/media"
	"github.com/some-du6e/clack/internal/media/mediatest"
)

// Go audio against mediatest's audio fixtures (3 s: 440 Hz, then 660 Hz,
// then 880 Hz): every format it decodes gives the file's length and its
// tones, at their level, where they are (and where a seek lands); the
// resampler and the time stretch keep a tone's frequency; a player
// renders the whole file at 48 kHz stereo and ends; with no sound card
// (CI) it keeps real time on its clock, at 1x and at Slack's 2x, from a
// seek made before the file loaded; and a chain falls back to it when the
// backend before it can't play the file.
// goFixtures are the fixtures Go audio decodes: all but the AAC one,
// unless the OS decodes it (Media Foundation's, on Windows).
func goFixtures() []mediatest.AudioFixture {
	var out []mediatest.AudioFixture
	for _, fx := range mediatest.AudioFixtures() {
		if fx.Name != "aac" || DecodesAAC() {
			out = append(out, fx)
		}
	}
	return out
}

// mono decodes the rest of s, its channels averaged.
func mono(t *testing.T, s stream) []float32 {
	t.Helper()
	ch := s.Channels()
	buf := make([]float32, 1024*ch)
	var out []float32
	for i := 0; ; i++ {
		n, err := s.Read(buf)
		for f := 0; f < n; f++ {
			var v float32
			for k := 0; k < ch; k++ {
				v += buf[f*ch+k]
			}
			out = append(out, v/float32(ch))
		}
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if i > 1<<16 {
			t.Fatal("Read never ended")
		}
	}
}

// window is samples [from, to) of mono at rate.
func window(samples []float32, rate int, from, to time.Duration) []float32 {
	a := min(len(samples), int(from.Seconds()*float64(rate)))
	b := min(len(samples), int(to.Seconds()*float64(rate)))
	return samples[a:b]
}

// checkTones checks each second's middle (300-700 ms) holds its tone,
// far louder than the others, at the fixtures' level (a sine of 1/8:
// power 0.0039); off is where the samples start in the file.
func checkTones(t *testing.T, samples []float32, rate int, off time.Duration) {
	t.Helper()
	for i := range mediatest.Tones {
		at := time.Duration(i) * time.Second
		if at+700*time.Millisecond <= off {
			continue
		}
		from, to := max(at+300*time.Millisecond, off)-off, at+700*time.Millisecond-off
		w := window(samples, rate, from, to)
		if len(w) < rate/10 {
			t.Errorf("second %d: %d samples, want at least 100 ms", i+1, len(w))
			continue
		}
		got, ratio := mediatest.Loudest(w, rate)
		p := mediatest.Power(w, rate, mediatest.Tones[i])
		if got != i || ratio < 20 {
			t.Errorf("second %d: the loudest tone is %v Hz, %.1fx the next; want %v Hz", i+1, mediatest.Tones[max(got, 0)], ratio, mediatest.Tones[i])
		}
		if p < 0.0025 || p > 0.0055 {
			t.Errorf("second %d: %v Hz at power %.4f, want the fixture's 0.0039 (a sine of 1/8)", i+1, mediatest.Tones[i], p)
		}
	}
}

func TestDecodesTheFixtures(t *testing.T) {
	for _, fx := range goFixtures() {
		t.Run(fx.Name, func(t *testing.T) {
			s, err := parse(fx.Data, fx.Mime)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			d := time.Duration(s.Frames()) * time.Second / time.Duration(s.Rate())
			tol, slack := 10*time.Millisecond, s.Rate()/100
			switch fx.Name {
			case "mp3": // LAME's delay and padding, and its Xing frame
				tol = 80 * time.Millisecond
			case "aac": // the OS's decoder may keep AAC's 1024 priming frames
				tol, slack = 40*time.Millisecond, s.Rate()/20
			}
			if d < mediatest.AudioDuration-tol || d > mediatest.AudioDuration+tol {
				t.Errorf("duration %v (%d frames at %d Hz), want 3 s", d, s.Frames(), s.Rate())
			}
			samples := mono(t, s)
			if diff := len(samples) - int(s.Frames()); diff < -slack || diff > slack {
				t.Errorf("decoded %d frames, Frames says %d", len(samples), s.Frames())
			}
			t.Logf("%s: %s, %d Hz × %d, %v, %d frames decoded", fx.Name, s.Codec(), s.Rate(), s.Channels(), d, len(samples))
			checkTones(t, samples, s.Rate(), 0)
		})
	}
}

// A seek lands where it says: the tone there, from the frame asked for,
// at the fixtures' level (silence, whose powers are all zero, would make
// any tone "the loudest").
func TestSeekLandsOnTheTone(t *testing.T) {
	for _, fx := range goFixtures() {
		t.Run(fx.Name, func(t *testing.T) {
			s, err := parse(fx.Data, fx.Mime)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for _, at := range []time.Duration{1400 * time.Millisecond, 2500 * time.Millisecond, 200 * time.Millisecond} {
				if err := s.SeekFrame(int64(at.Seconds() * float64(s.Rate()))); err != nil {
					t.Fatal(err)
				}
				ch := s.Channels()
				buf := make([]float32, s.Rate()/5*ch) // 200 ms
				n, err := s.Read(buf)
				if err != nil || n < len(buf)/ch/2 {
					t.Fatalf("after a seek to %v: %d frames, %v", at, n, err)
				}
				w := make([]float32, n)
				for f := range w {
					w[f] = buf[f*ch]
				}
				want := int(at / time.Second)
				if got, ratio := mediatest.Loudest(w[n/4:], s.Rate()); got != want || ratio < 10 {
					t.Errorf("after a seek to %v: the loudest tone is %v Hz (%.1fx), want %v Hz", at, mediatest.Tones[max(got, 0)], ratio, mediatest.Tones[want])
				}
				if p := mediatest.Power(w[n/4:], s.Rate(), mediatest.Tones[want]); p < 0.0025 {
					t.Errorf("after a seek to %v: %v Hz at power %.5f, want the fixture's 0.0039 (not silence)", at, mediatest.Tones[want], p)
				}
			}
		})
	}
}

// Without the OS's decoder AAC is the OS backend's: Go audio says it
// doesn't support it (the element's MEDIA_ERR_SRC_NOT_SUPPORTED, so the
// next backend or url_private plays). A page that isn't audio is never
// supported.
func TestAACIsNotSupported(t *testing.T) {
	cases := map[string][]byte{"not audio": []byte("<html>signed out</html>")}
	if !DecodesAAC() {
		cases["aac"] = mediatest.TonesAAC
	}
	for name, b := range cases {
		if _, err := parse(b, "audio/mp4"); !errors.Is(err, errUnsupported) {
			t.Errorf("%s: %v, want errUnsupported", name, err)
		}
	}
}

// sine is n frames of a sine at freq, amp, rate, ch channels.
func sine(n, rate, ch int, freq, amp float64) []float32 {
	out := make([]float32, n*ch)
	for i := 0; i < n; i++ {
		v := float32(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
		for k := 0; k < ch; k++ {
			out[i*ch+k] = v
		}
	}
	return out
}

func channel(in []float32, ch, k int) []float32 {
	out := make([]float32, len(in)/ch)
	for i := range out {
		out[i] = in[i*ch+k]
	}
	return out
}

// The resampler turns 16 kHz (and 44.1 kHz) into 48 kHz: three times the
// frames (48000/44100 as many), the same tone at the same level.
func TestResamplerKeepsTheTone(t *testing.T) {
	for _, rate := range []int{16000, 44100} {
		in := sine(rate, rate, 2, 1000, 0.5) // 1 s
		r := newResampler(rate, 2)
		r.push(in)
		out := make([]float32, 2*outRate*2)
		n := r.pull(out, true)
		if want := outRate; n < want-50 || n > want+50 {
			t.Errorf("%d Hz: %d frames out for 1 s, want about %d", rate, n, want)
		}
		l := channel(out[:n*2], 2, 0)
		mid := l[n/4 : 3*n/4]
		p := mediatest.Power(mid, outRate, 1000)
		if p < 0.0625*0.9 || p > 0.0625*1.1 {
			t.Errorf("%d Hz: 1 kHz at power %.4f, want 0.0625 (a sine of 1/2)", rate, p)
		}
		if q := mediatest.Power(mid, outRate, 3000); q > p/1000 {
			t.Errorf("%d Hz: 3 kHz at power %.6f next to 1 kHz's %.4f", rate, q, p)
		}
	}
}

// The time stretch (WSOLA) plays 2 s in 1 s at 2x and in 4 s at 0.5x,
// keeping a 440 Hz tone at 440 Hz and its level.
func TestStretchKeepsThePitch(t *testing.T) {
	in := sine(2*outRate, outRate, 2, 440, 0.5)
	for _, rate := range []float64{2, 0.5, 1.5} {
		s := newStretcher()
		s.rate = rate
		var out []float32
		buf := make([]float32, 4*wsolaH*2)
		for i := 0; i < len(in); i += 4800 * 2 { // 100 ms at a time
			s.push(in[i:min(len(in), i+4800*2)])
			for {
				n := s.pull(buf, false)
				out = append(out, buf[:n*2]...)
				if n == 0 {
					break
				}
			}
		}
		for {
			n := s.pull(buf, true)
			out = append(out, buf[:n*2]...)
			if n == 0 {
				break
			}
		}
		frames := len(out) / 2
		want := int(2 * outRate / rate)
		if frames < want-2*wsolaN || frames > want+2*wsolaN {
			t.Errorf("%vx: %d frames out of 2 s, want about %d", rate, frames, want)
		}
		l := channel(out, 2, 0)
		mid := l[len(l)/4 : 3*len(l)/4]
		p := mediatest.Power(mid, outRate, 440)
		if p < 0.0625*0.6 || p > 0.0625*1.4 {
			t.Errorf("%vx: 440 Hz at power %.4f, want about 0.0625", rate, p)
		}
		for _, f := range []float64{220, 880, 440 * rate} {
			if f == 440 {
				continue
			}
			if q := mediatest.Power(mid, outRate, f); q > p/20 {
				t.Errorf("%vx: %v Hz at power %.5f next to 440 Hz's %.4f: the pitch moved", rate, f, q, p)
			}
		}
	}
}

// rec records a player's events.
type rec struct {
	mu  sync.Mutex
	evs []media.Event
	c   chan media.Event
}

func watch(p media.Player) *rec {
	r := &rec{c: make(chan media.Event, 1024)}
	go func() {
		for ev := range p.Events() {
			r.mu.Lock()
			r.evs = append(r.evs, ev)
			r.mu.Unlock()
			select {
			case r.c <- ev:
			default:
			}
		}
	}()
	return r
}

// wait is the next event of kind k within d (an error fails the test).
func (r *rec) wait(t *testing.T, k media.EventKind, d time.Duration) media.Event {
	t.Helper()
	tm := time.NewTimer(d)
	defer tm.Stop()
	for {
		select {
		case ev := <-r.c:
			if ev.Kind == k {
				return ev
			}
			if ev.Kind == media.Error && k != media.Error {
				t.Fatalf("error %d waiting for %v; events %v", ev.State.Err, k, r.kinds())
			}
		case <-tm.C:
			t.Fatalf("no %v within %v; events %v", k, d, r.kinds())
		}
	}
}

func (r *rec) kinds() []media.EventKind {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []media.EventKind
	for _, ev := range r.evs {
		if ev.Kind != media.TimeUpdate {
			out = append(out, ev.Kind)
		}
	}
	return out
}

func inOrder(got, want []media.EventKind) bool {
	i := 0
	for _, k := range got {
		if i < len(want) && k == want[i] {
			i++
		}
	}
	return i == len(want)
}

func source(id string, fx mediatest.AudioFixture) media.Source {
	src, _ := mediatest.Source(id, fx.Data, false)
	src.Ext, src.Mime = fx.Ext, fx.Mime
	return src
}

func fixture(name string) mediatest.AudioFixture {
	for _, fx := range mediatest.AudioFixtures() {
		if fx.Name == name {
			return fx
		}
	}
	panic("no fixture " + name)
}

// noDevice is a machine with no sound card: the player keeps time on its
// clock.
func noDevice(func([]int16)) (io.Closer, error) {
	return nil, errors.New("no audio device (the test's)")
}

func newPlayer(t *testing.T, b *Backend, src media.Source) (media.Player, *rec) {
	t.Helper()
	if b.Logf == nil {
		b.Logf = t.Logf
	}
	p, err := b.New(src, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := watch(p)
	t.Cleanup(p.Close)
	return p, r
}

// fastSink is a sound card that pulls as fast as the player renders,
// keeping every frame.
type fastSink struct {
	mu     sync.Mutex
	frames []int16
	stop   chan struct{}
	done   chan struct{}
}

func (s *fastSink) open(pull func([]int16)) (io.Closer, error) {
	s.stop, s.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(s.done)
		buf := make([]int16, 4800*2)
		for {
			select {
			case <-s.stop:
				return
			case <-time.After(time.Millisecond):
			}
			pull(buf)
			s.mu.Lock()
			s.frames = append(s.frames, buf...)
			s.mu.Unlock()
		}
	}()
	return s, nil
}

func (s *fastSink) Close() error {
	close(s.stop)
	<-s.done
	return nil
}

// The player renders each format whole at 48 kHz stereo: 3 s of frames
// once it plays, with the tones where they are, then ends (the element's
// events in order); the decoded duration is the metadata's.
func TestPlayerRendersTheFile(t *testing.T) {
	for _, fx := range goFixtures() {
		t.Run(fx.Name, func(t *testing.T) {
			sink := &fastSink{}
			p, r := newPlayer(t, &Backend{Output: sink.open}, source("FGA"+fx.Name, fx))
			md := r.wait(t, media.LoadedMetadata, 10*time.Second)
			if d := md.State.Duration; d < 2920*time.Millisecond || d > 3080*time.Millisecond {
				t.Errorf("loadedmetadata's duration %v, want 3 s", d)
			}
			r.wait(t, media.LoadedData, 5*time.Second)
			sink.mu.Lock()
			silent := len(sink.frames)
			sink.mu.Unlock()
			p.Play()
			r.wait(t, media.Ended, 10*time.Second)
			if st := p.State(); !st.Ended || !st.Paused || st.Pos != st.Duration {
				t.Errorf("after ended: %+v", st)
			}
			if !inOrder(r.kinds(), []media.EventKind{media.DurationChange, media.LoadedMetadata, media.LoadedData, media.Play, media.Playing, media.Pause, media.Ended}) {
				t.Errorf("events %v", r.kinds())
			}
			sink.mu.Lock()
			out := append([]int16(nil), sink.frames[silent:]...)
			sink.mu.Unlock()
			// what played: the frames up to the last one that isn't silent
			last := len(out) - 1
			for last >= 0 && out[last] == 0 {
				last--
			}
			played := (last + 2) / 2
			if d := time.Duration(played) * time.Second / outRate; d < 2920*time.Millisecond || d > 3080*time.Millisecond {
				t.Errorf("%v of sound rendered, want 3 s", d)
			}
			l := make([]float32, played)
			for i := range l {
				l[i] = float32(out[2*i]) / 32768
			}
			if fx.Name != "mp3" { // LAME's delay moves its tones by up to 50 ms: the windows allow it
				for i := 0; i < played; i++ {
					if out[2*i] != out[2*i+1] {
						t.Fatalf("frame %d: left %d, right %d; a mono file plays on both", i, out[2*i], out[2*i+1])
					}
				}
			}
			checkTones(t, l, outRate, 0)
		})
	}
}

// With no sound card (CI) the player keeps real time on its clock: the
// position runs with the wall clock and the file ends 3 s after it
// played; paused, the position holds.
func TestPlayerKeepsTimeWithoutASoundCard(t *testing.T) {
	p, r := newPlayer(t, &Backend{Output: noDevice}, source("FGAT", fixture("opus-frag")))
	r.wait(t, media.LoadedData, 10*time.Second)
	p.Play()
	r.wait(t, media.Playing, 5*time.Second)
	t0 := time.Now()
	time.Sleep(time.Second)
	pos, wall := p.State().Pos, time.Since(t0)
	if d := pos - wall; d < -250*time.Millisecond || d > 100*time.Millisecond {
		t.Errorf("after %v of playing the position is %v", wall, pos)
	}
	p.Pause()
	r.wait(t, media.Pause, 5*time.Second)
	held := p.State().Pos
	time.Sleep(300 * time.Millisecond)
	if d := p.State().Pos - held; d != 0 {
		t.Errorf("paused, the position moved %v", d)
	}
	p.Play()
	t1 := time.Now()
	r.wait(t, media.Ended, 8*time.Second)
	left, took := mediatest.AudioDuration-held, time.Since(t1)
	if took < left-200*time.Millisecond || took > left+1500*time.Millisecond {
		t.Errorf("the last %v played in %v", left, took)
	}
}

// At Slack's 2x (media_playback_speed) the clip plays in half the time,
// from a seek made before the file loaded.
func TestPlayerRateAndEarlySeek(t *testing.T) {
	p, r := newPlayer(t, &Backend{Output: noDevice}, source("FGAR", fixture("webm")))
	p.SetRate(2)
	p.Seek(time.Second)
	p.Play()
	ev := r.wait(t, media.Playing, 10*time.Second)
	t0 := time.Now()
	// the position the playing event carried: where it started, not where
	// it got to by the time this goroutine looked
	if pos := ev.State.Pos; pos != time.Second {
		t.Errorf("playing from %v, want the seek's 1 s", pos)
	}
	r.wait(t, media.Ended, 8*time.Second)
	if took := time.Since(t0); took < 800*time.Millisecond || took > 2500*time.Millisecond {
		t.Errorf("2 s at 2x took %v, want about 1 s", took)
	}
}

// Without the OS's decoder AAC fails as MEDIA_ERR_SRC_NOT_SUPPORTED
// before any metadata.
func TestPlayerAACFails(t *testing.T) {
	if DecodesAAC() {
		t.Skip("this build decodes AAC (Media Foundation's source reader): TestPlayerRendersTheFile/aac plays it")
	}
	p, r := newPlayer(t, &Backend{Output: noDevice}, source("FGAE", fixture("aac")))
	p.Play()
	ev := r.wait(t, media.Error, 10*time.Second)
	if ev.State.Err != media.ErrSrcNotSupported {
		t.Errorf("error %d, want %d (src not supported)", ev.State.Err, media.ErrSrcNotSupported)
	}
	for _, k := range r.kinds() {
		if k == media.LoadedMetadata {
			t.Errorf("loadedmetadata before the error: %v", r.kinds())
		}
	}
}

// A chain whose first backend can't play the file (the fake plays only
// video) hands it to Go audio with what was asked meanwhile (the rate,
// the play): it plays to the end at 2x, and no error reaches the page. A
// file neither plays fails as the last one did. Go audio takes no video.
func TestChainFallsBackToGoAudio(t *testing.T) {
	fake := media.NewFake(media.FakeOptions{Log: func(string, ...any) {}})
	ch := media.NewChain(nil, fake, &Backend{Output: noDevice, Logf: t.Logf})
	if !ch.Takes(media.Source{Mime: "video/mp4", Ext: "mp4"}) || !ch.Takes(media.Source{Mime: "audio/mp4", Ext: "m4a"}) {
		t.Error("the chain doesn't take video and audio")
	}
	if (&Backend{}).Takes(media.Source{Mime: "video/mp4", Ext: "mp4"}) {
		t.Error("Go audio takes a video")
	}
	if media.NewChain(nil, &Backend{}).Takes(media.Source{Mime: "video/mp4", Ext: "mp4"}) {
		t.Error("a chain of Go audio alone takes a video")
	}
	p, err := ch.New(source("FGAC", fixture("opus-mp4")), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	r := watch(p)
	p.SetRate(2)
	p.Play()
	md := r.wait(t, media.LoadedMetadata, 10*time.Second)
	if d := md.State.Duration; d < 2950*time.Millisecond || d > 3050*time.Millisecond {
		t.Errorf("duration %v", d)
	}
	t0 := time.Now()
	r.wait(t, media.Ended, 10*time.Second)
	if took := time.Since(t0); took > 2800*time.Millisecond {
		t.Errorf("3 s at 2x took %v", took)
	}
	for _, k := range r.kinds() {
		if k == media.Error {
			t.Errorf("an error reached the page: %v", r.kinds())
		}
	}
	if b, ok := p.(interface{ Backend() string }); !ok || !strings.Contains(b.Backend(), "goaudio") {
		t.Errorf("played by %v", p)
	}

	if DecodesAAC() {
		return // Go audio plays the AAC one too (Media Foundation's decoder)
	}
	q, err := ch.New(source("FGAD", fixture("aac")), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.Close)
	rq := watch(q)
	q.Play()
	if ev := rq.wait(t, media.Error, 10*time.Second); ev.State.Err != media.ErrSrcNotSupported {
		t.Errorf("error %d, want %d", ev.State.Err, media.ErrSrcNotSupported)
	}
}

// bitWriter writes fields most significant bit first, as MPEG audio's
// headers and side info are laid out.
type bitWriter struct {
	b []byte
	n int // bits written
}

func (w *bitWriter) put(v uint32, bits int) {
	for i := bits - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		if v>>uint(i)&1 != 0 {
			w.b[len(w.b)-1] |= 0x80 >> uint(w.n%8)
		}
		w.n++
	}
}

// mpeg2MixedBlocks is n MPEG-2 Layer III frames (ISO/IEC 13818-3: 22.05
// kHz, 64 kbps, mono, no CRC, 208 bytes each) whose one granule switches
// to mixed short blocks (window_switching_flag, block_type 2,
// mixed_block_flag) with scalefac_compress 0. go-mp3 v0.3.4's
// getScaleFactorsMpeg2 makes 6+9+9+9 zero scale factors and 5 more for
// that granule, 38, and then reads them as 13 bands of 3 windows: index
// 38 is past them. A file the decoder fails on, as many a cut or corrupt
// MP3 could be.
func mpeg2MixedBlocks(n int) []byte {
	var w bitWriter
	// the frame header
	w.put(0x7FF, 11) // syncword
	w.put(2, 2)      // ID and the version bit: MPEG-2
	w.put(1, 2)      // layer: III
	w.put(1, 1)      // protection_bit: no CRC
	w.put(8, 4)      // bitrate_index: 64 kbps
	w.put(0, 2)      // sampling_frequency: 22.05 kHz
	w.put(0, 1)      // padding_bit
	w.put(0, 1)      // private_bit
	w.put(3, 2)      // mode: single channel
	w.put(0, 2)      // mode_extension
	w.put(0, 1)      // copyright
	w.put(0, 1)      // original/home
	w.put(0, 2)      // emphasis: none
	// the side info: MPEG-2 mono, one granule (9 bytes)
	w.put(0, 8)  // main_data_begin
	w.put(0, 1)  // private_bits
	w.put(0, 12) // part2_3_length
	w.put(0, 9)  // big_values
	w.put(0, 8)  // global_gain
	w.put(0, 9)  // scalefac_compress
	w.put(1, 1)  // window_switching_flag
	w.put(2, 2)  // block_type: three short windows
	w.put(1, 1)  // mixed_block_flag: the two lowest bands long
	for range 2 {
		w.put(0, 5) // table_select
	}
	for range 3 {
		w.put(0, 3) // subblock_gain
	}
	w.put(0, 1) // scalefac_scale
	w.put(0, 1) // count1table_select
	if len(w.b) != 4+9 || w.n != 8*len(w.b) {
		panic("the header and side info aren't 13 whole bytes")
	}
	frame := append(w.b, make([]byte, 208-len(w.b))...) // the main data: zeros
	return bytes.Repeat(frame, n)
}

// TestDecodeSurvivesADecoderPanic: decodeAudioData's decode runs the
// decoders behind the decode boundary, as the player does (safe.go). On
// an MPEG-2 Layer III stream with mixed short blocks go-mp3 indexes past
// its scale factors; Decode is that file's error (decodeAudioData's
// EncodingError), not a panic taking the app down with it. The player
// shows the same file's error.
func TestDecodeSurvivesADecoderPanic(t *testing.T) {
	b := mpeg2MixedBlocks(4)
	if size, _, rate, valid, ok := mp3Header(b, 0); !valid || !ok || size != 208 || rate != 22050 {
		t.Fatalf("the frame's header reads as %d bytes at %d Hz (valid %v, decodable %v), want 208 at 22050", size, rate, valid, ok)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, rate := range []int{0, 48000} {
		p, err := Decode(ctx, b, "audio/mpeg", rate)
		if !errors.Is(err, errCrashed) {
			t.Errorf("Decode at %d Hz: %v, %v; want the decoder's failure (%v)", rate, p, err, errCrashed)
		}
	}
	// the player's path, behind the same boundary
	if _, err := safeOpen(ctx, b, "audio/mpeg"); !errors.Is(err, errCrashed) {
		t.Errorf("the player's open: %v, want the decoder's failure", err)
	}
}

// TestDecodeStopsAtItsCap: past maxDecodeSamples (frames × channels) a
// decode is ErrDecodeTooLong, read from the file or made by converting it
// to a higher rate; a file right at the cap decodes.
func TestDecodeStopsAtItsCap(t *testing.T) {
	ctx := context.Background()
	const samples = 48000 // TonesWAV: 3 s at 16 kHz, mono
	setDecodeCap(t, samples)
	p, err := Decode(ctx, mediatest.TonesWAV, "audio/wav", 0)
	if err != nil || p.Frames() != samples {
		t.Fatalf("at the cap: %d frames, %v; want %d", p.Frames(), err, samples)
	}
	setDecodeCap(t, samples-1)
	if p, err := Decode(ctx, mediatest.TonesWAV, "audio/wav", 0); !errors.Is(err, ErrDecodeTooLong) {
		t.Errorf("a sample past the cap: %d frames, %v; want ErrDecodeTooLong", p.Frames(), err)
	}
	// 16 kHz to 48 kHz makes 144000: past a cap the file itself fits
	setDecodeCap(t, 100000)
	if p, err := Decode(ctx, mediatest.TonesWAV, "audio/wav", 48000); !errors.Is(err, ErrDecodeTooLong) {
		t.Errorf("converted past the cap: %d frames, %v; want ErrDecodeTooLong", p.Frames(), err)
	}
	if p, err := Decode(ctx, mediatest.TonesWAV, "audio/wav", 32000); err != nil || p.Frames() < 2*samples-64 || p.Frames() > 2*samples {
		t.Errorf("converted to under the cap: %d frames, %v; want about %d", p.Frames(), err, 2*samples)
	}
}

// Decode's cap, as the tests reach it (pcm_test.go, fuzz_test.go).

// decodeCap is the cap Decode holds to.
func decodeCap() int64 { return maxDecodeSamples }

// setDecodeCap is Decode's cap until the test ends.
func setDecodeCap(t *testing.T, n int64) {
	old := maxDecodeSamples
	maxDecodeSamples = n
	t.Cleanup(func() { maxDecodeSamples = old })
}

// The readers are total (review of c38b91b8): a file's bytes come from
// whoever uploaded it, so no input may panic, hang or make the reader
// allocate far past the file. Each case is a file shaped to hit one of the
// gaps the review found: a 64-bit box size that wrapped the bounds check,
// chunk and fragment offsets past the end, boxes nested without end, a
// sample table walked once per chunk per entry, WebM children whose
// headers run past their parent, an OpusTags comment count opus-go
// allocated from, a WAV with 65535 channels, an MP3 whose frames change
// MPEG version (go-mp3's Seek indexed its frame table by the last frame's
// size) and an ID3 tag whose size go-mp3 allocated from. FuzzMP4,
// FuzzWebM, FuzzOgg, FuzzWAV and FuzzMP3 (fuzz_test.go) look for more.
// parse opens b as the player does: the readers under test.
func parse(b []byte, mime string) (stream, error) { return open(context.Background(), b, mime) }

// totally runs f, failing the test if it panics, takes over limit, or
// allocates over 64 MB.
func totally(t *testing.T, limit time.Duration, f func() error) error {
	t.Helper()
	type result struct {
		err   error
		panic any
		alloc uint64
	}
	done := make(chan result, 1)
	go func() {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		var r result
		func() {
			defer func() { r.panic = recover() }()
			r.err = f()
		}()
		runtime.ReadMemStats(&after)
		r.alloc = after.TotalAlloc - before.TotalAlloc
		done <- r
	}()
	select {
	case r := <-done:
		if r.panic != nil {
			t.Errorf("panicked: %v", r.panic)
		}
		if r.alloc > 64<<20 {
			t.Errorf("allocated %d MB for a file of a few KB", r.alloc>>20)
		}
		return r.err
	case <-time.After(limit):
		t.Errorf("took over %v", limit)
		return nil
	}
}

// exercise opens b and, if it opens, reads a little, seeks near its end
// and to the middle, and reads again.
func exercise(b []byte, mime string) error {
	s, err := parse(b, mime)
	if err != nil {
		return err
	}
	defer s.Close()
	if s.Channels() < 1 || s.Channels() > 32 {
		return fmt.Errorf("%d channels", s.Channels())
	}
	buf := make([]float32, 256*s.Channels())
	for i := 0; i < 4; i++ {
		if _, err := s.Read(buf); err != nil {
			break
		}
	}
	for _, f := range []int64{s.Frames() - 100, s.Frames() / 2, 0} {
		if err := s.SeekFrame(max(0, f)); err != nil {
			return err
		}
		if _, err := s.Read(buf); err != nil {
			break
		}
	}
	return nil
}

func be16(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }
func be32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
func be64(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }
func le16(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }
func le32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

// mp4Box is an MP4 box of typ around parts.
func mp4Box(typ string, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	return append(append(be32(uint32(8+len(body))), typ...), body...)
}

// mp4Full is a full box: version 0, flags.
func mp4Full(typ string, flags uint32, parts ...[]byte) []byte {
	return mp4Box(typ, append(be32(flags), bytes.Join(parts, nil)...))
}

var mp4Ftyp = mp4Box("ftyp", []byte("isom"), be32(0), []byte("isomopus"))

// mp4Moov is an Opus track's moov: n samples of size each, in one chunk
// per sample at chunk offsets offs (co64), and mvex's trex.
func mp4Moov(stbl ...[]byte) []byte {
	dOps := mp4Box("dOps", []byte{0, 1}, be16(312), be32(48000), be16(0), []byte{0})
	entry := mp4Box("Opus", make([]byte, 6), be16(1), make([]byte, 8), be16(1), be16(16), be16(0), be16(0), be32(48000<<16), dOps)
	stsd := mp4Full("stsd", 0, be32(1), entry)
	return mp4Box("moov",
		mp4Box("trak",
			mp4Full("tkhd", 0, make([]byte, 8), be32(1), make([]byte, 60)),
			mp4Box("mdia",
				mp4Full("mdhd", 0, make([]byte, 8), be32(48000), be32(0), make([]byte, 4)),
				mp4Full("hdlr", 0, be32(0), []byte("soun"), make([]byte, 12), []byte{0}),
				mp4Box("minf", mp4Box("stbl", append([][]byte{stsd}, stbl...)...)))),
		mp4Box("mvex", mp4Full("trex", 0, be32(1), be32(1), be32(0), be32(0), be32(0))))
}

// ebml is an EBML element: id's bytes, a size of n bytes (1 to 8) for
// len(body), the body.
func ebml(id uint32, n int, body []byte) []byte {
	var out []byte
	for s := 24; s >= 0; s -= 8 {
		if b := byte(id >> s); b != 0 || len(out) > 0 {
			out = append(out, b)
		}
	}
	size := uint64(len(body)) | 1<<(7*n) // the length marker
	for i := n - 1; i >= 0; i-- {
		out = append(out, byte(size>>(8*i)))
	}
	return append(out, body...)
}

// ebmlRaw is an element's id and size as given (sizeBytes: the size's
// vint), its body after.
func ebmlRaw(id []byte, sizeBytes []byte, body []byte) []byte {
	return append(append(append([]byte(nil), id...), sizeBytes...), body...)
}

var webmHeader = ebml(0x1A45DFA3, 1, ebml(0x4282, 1, []byte("webm")))

// oggCRC is Ogg's page checksum (polynomial 0x04C11DB7, MSB first).
func oggCRC(b []byte) uint32 {
	var crc uint32
	for _, c := range b {
		crc ^= uint32(c) << 24
		for i := 0; i < 8; i++ {
			if crc&0x80000000 != 0 {
				crc = crc<<1 ^ 0x04C11DB7
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

// oggPage is one Ogg page holding packet whole (flags: 2 begins the
// stream), its checksum filled in.
func oggPage(flags byte, granule uint64, seq uint32, packet []byte) []byte {
	var segs []byte
	for n := len(packet); ; n -= 255 {
		if n < 255 {
			segs = append(segs, byte(n))
			break
		}
		segs = append(segs, 255)
	}
	h := append([]byte("OggS"), 0, flags)
	h = binary.LittleEndian.AppendUint64(h, granule)
	h = append(h, le32(0x5eed)...)
	h = append(h, le32(seq)...)
	h = append(h, 0, 0, 0, 0) // the checksum
	h = append(h, byte(len(segs)))
	h = append(h, segs...)
	page := append(h, packet...)
	binary.LittleEndian.PutUint32(page[22:], oggCRC(page))
	return page
}

var opusHead = append([]byte("OpusHead"), 1, 1, 0x38, 0x01, 0x80, 0xBB, 0, 0, 0, 0, 0)

// wavFile is a RIFF WAVE file of fmt's fields and data.
func wavFile(format, ch uint16, rate uint32, align, bits uint16, data []byte) []byte {
	f := append(le16(format), le16(ch)...)
	f = append(f, le32(rate)...)
	f = append(f, le32(rate*uint32(align))...)
	f = append(f, le16(align)...)
	f = append(f, le16(bits)...)
	body := append([]byte("WAVE"), "fmt "...)
	body = append(body, le32(uint32(len(f)))...)
	body = append(body, f...)
	body = append(body, "data"...)
	body = append(body, le32(uint32(len(data)))...)
	body = append(body, data...)
	return append(append([]byte("RIFF"), le32(uint32(len(body)))...), body...)
}

// mp3Frames is n frames of MPEG audio header h, framesize bytes each
// (the header, then zeros: silence).
func mp3Frames(h uint32, framesize, n int) []byte {
	var out []byte
	for i := 0; i < n; i++ {
		f := make([]byte, framesize)
		binary.BigEndian.PutUint32(f, h)
		out = append(out, f...)
	}
	return out
}

func TestReadersAreTotal(t *testing.T) {
	type tc struct {
		name, mime string
		b          []byte
		// want, when set, must be in the error (the reader refused the file
		// for this reason)
		want string
		// limit is how long the reader may take (default 2 s)
		limit time.Duration
		// check, when set, checks the stream that opened
		check func(stream) error
	}
	var cases []tc

	// a 64-bit largesize whose sum with the box's offset wraps past the
	// bounds check
	large := append(append(append([]byte(nil), mp4Ftyp...), be32(1)...), "moov"...)
	large = append(large, be64(1<<63-uint64(len(mp4Ftyp)))...)
	cases = append(cases, tc{name: "mp4 largesize wraps", mime: "audio/mp4", b: append(large, make([]byte, 64)...)})

	// a co64 chunk offset past the end of the file
	mdat := mp4Box("mdat", bytes.Repeat([]byte{0xF8, 1, 2, 3}, 4))
	co64 := mp4Moov(mp4Full("stts", 0, be32(1), be32(1), be32(960)), mp4Full("stsc", 0, be32(1), be32(1), be32(1), be32(1)),
		mp4Full("stsz", 0, be32(0), be32(1), be32(4)), mp4Full("co64", 0, be32(1), be64(1<<63)))
	cases = append(cases, tc{name: "mp4 co64 offset past the end", mime: "audio/mp4", b: bytes.Join([][]byte{mp4Ftyp, co64, mdat}, nil)})

	// a fragment's base_data_offset at the top of int64: the sample's end
	// wraps past the bounds check
	frag := mp4Moov(mp4Full("stts", 0, be32(0)), mp4Full("stsc", 0, be32(0)), mp4Full("stsz", 0, be32(0), be32(0)), mp4Full("stco", 0, be32(0)))
	moof := mp4Box("moof", mp4Full("mfhd", 0, be32(1)),
		mp4Box("traf",
			mp4Full("tfhd", 0x1|0x8|0x10, be32(1), be64(1<<63-8), be32(960), be32(16)),
			mp4Full("trun", 0x1, be32(1), be32(0))))
	cases = append(cases, tc{name: "mp4 tfhd base offset wraps", mime: "audio/mp4", b: bytes.Join([][]byte{mp4Ftyp, frag, moof, mdat}, nil)})

	// boxes nested 100,000 deep: moov in moov in moov, a free box inside
	const levels = 100000
	deep := make([]byte, 8*(levels+1))
	for i := 0; i <= levels; i++ {
		binary.BigEndian.PutUint32(deep[8*i:], uint32(len(deep)-8*i))
		copy(deep[8*i+4:], "moov")
	}
	copy(deep[8*levels+4:], "free")
	cases = append(cases, tc{name: "mp4 boxes nested without end", mime: "audio/mp4", b: append(append([]byte(nil), mp4Ftyp...), deep...), want: "nested"})

	// 60,000 chunks and 60,000 stsc entries: once per chunk per entry is
	// 3.6 billion steps
	const n = 60000
	var stco, stsc, stsz []byte
	data := bytes.Repeat([]byte{0xF8}, n)
	moovAt := len(mp4Ftyp)
	stsc = append(be32(0), be32(n)...)
	stsz = append(be32(0), be32(0)...)
	stsz = append(stsz, be32(n)...)
	for i := 0; i < n; i++ {
		stsc = append(stsc, be32(uint32(i+1))...)
		stsc = append(stsc, be32(1)...)
		stsc = append(stsc, be32(1)...)
		stsz = append(stsz, be32(1)...)
	}
	stco = append(be32(0), be32(n)...)
	tables := func(base int) []byte {
		out := append([]byte(nil), stco...)
		for i := 0; i < n; i++ {
			out = append(out, be32(uint32(base+i))...)
		}
		return out
	}
	build := func(base int) []byte {
		return mp4Moov(mp4Full("stts", 0, be32(1), be32(n), be32(960)), mp4Box("stsc", stsc), mp4Box("stsz", stsz), mp4Box("stco", tables(base)))
	}
	m0 := build(0)
	quad := bytes.Join([][]byte{mp4Ftyp, build(moovAt + len(m0) + 8), mp4Box("mdat", data)}, nil)
	cases = append(cases, tc{name: "mp4 sample table walked linearly", mime: "audio/mp4", b: quad, limit: time.Second})

	// WebM: a Tracks element whose size runs past its Segment's end
	tracks := ebmlRaw([]byte{0x16, 0x54, 0xAE, 0x6B}, []byte{0x01, 0, 0, 0, 0, 0, 0, 0x10}, make([]byte, 16))
	seg := ebmlRaw([]byte{0x18, 0x53, 0x80, 0x67}, []byte{0x86}, tracks)
	cases = append(cases, tc{name: "webm child past its segment", mime: "audio/webm", b: append(append([]byte(nil), webmHeader...), seg...)})

	// WebM: a Block whose size runs past its BlockGroup's end
	group := ebmlRaw([]byte{0xA0}, []byte{0x83}, []byte{0xA1, 0x01, 0})
	cluster := ebmlRaw([]byte{0x1F, 0x43, 0xB6, 0x75}, []byte{0x85}, group)
	open := ebmlRaw([]byte{0x18, 0x53, 0x80, 0x67}, []byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, append(cluster, make([]byte, 16)...))
	cases = append(cases, tc{name: "webm block past its group", mime: "audio/webm", b: append(append([]byte(nil), webmHeader...), open...)})

	// Ogg: OpusTags claiming 8 million comments
	tags := append([]byte("OpusTags"), le32(0)...)
	tags = append(tags, le32(1<<23)...)
	tags = append(tags, le32(4)...)
	ogg := append(oggPage(2, 0, 0, opusHead), oggPage(0, 0, 1, tags)...)
	ogg = append(ogg, oggPage(4, 960, 2, []byte{0xF8})...)
	cases = append(cases, tc{name: "ogg tags count", mime: "audio/ogg", b: ogg})

	// WAV: 65535 channels of 8 bits, one frame
	cases = append(cases, tc{name: "wav channels capped", mime: "audio/wav", b: wavFile(1, 65535, 8000, 65535, 8, make([]byte, 65535)),
		check: func(s stream) error {
			if s.Channels() > 32 {
				return fmt.Errorf("%d channels (Chromium plays at most 32)", s.Channels())
			}
			return nil
		}})

	// MP3: 20 MPEG-1 frames, then 20 MPEG-2 ones, and a seek near the end
	mixed := append(mp3Frames(0xFFFB9000, 417, 20), mp3Frames(0xFFF38000, 208, 20)...)
	cases = append(cases, tc{name: "mp3 frames change version", mime: "audio/mpeg", b: mixed})

	// MP3: an ID3 tag whose (not syncsafe) size says 535 MB
	id3 := append([]byte("ID3"), 4, 0, 0, 0xFF, 0xFF, 0xFF, 0xFF)
	cases = append(cases, tc{name: "mp3 id3 size", mime: "audio/mpeg", b: append(id3, mp3Frames(0xFFFB9000, 417, 4)...)})

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			limit := c.limit
			if limit == 0 {
				limit = 2 * time.Second
			}
			run := func() error {
				if c.check != nil {
					s, err := parse(c.b, c.mime)
					if err != nil {
						return err
					}
					defer s.Close()
					if err := c.check(s); err != nil {
						return fmt.Errorf("opened, but %w", err)
					}
				}
				return exercise(c.b, c.mime)
			}
			// The first run reads the code it runs from disk: the test
			// binary's, and on Windows Media Foundation's, which opens
			// what Go's readers refuse (wav_channels_capped's 65535
			// channels). That read is the machine's: a runner's C: behind
			// writes at its cap read in 50 ms to 2.4 s (flake-check
			// mf-cold-diag), and on windows-idle wav_channels_capped took
			// 2 s, its limit (keyboard-focus-2-206's push ci 45208586387,
			// 2026-11-23). The first run is held to a minute (a hang),
			// the second to the case's limit.
			t0 := time.Now()
			totally(t, time.Minute, run)
			first := time.Since(t0)
			err := totally(t, limit, run)
			if err != nil && strings.Contains(err.Error(), "opened, but") {
				t.Error(err)
			}
			if c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("error %v, want one saying %q", err, c.want)
			}
			t.Logf("%s: %v (the first run %v)", c.name, err, first.Round(time.Millisecond))
		})
	}
}
