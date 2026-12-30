package huddle

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/huddle/avperm"
)

// synthSpeech is a voiced, speech-like test signal at 48 kHz: a glottal
// pulse train (f0 gliding 100–150 Hz) through three formant resonators
// that change per syllable, in 250 ms syllables with 120 ms gaps and a
// 600 ms pause every 4 syllables. on[i] reports whether sample i is
// inside a syllable. The RMS over the syllables is rmsDB dBFS.
func synthSpeech(seconds float64, rmsDB float64) (pcm []float64, on []bool) {
	n := int(seconds * sampleRate)
	pcm, on = make([]float64, n), make([]bool, n)
	vowels := [][3]float64{{730, 1090, 2440}, {270, 2290, 3010}, {530, 1840, 2480}, {300, 870, 2240}, {660, 1720, 2410}}
	type res struct{ a1, a2, b, y1, y2 float64 }
	mk := func(f, bw float64) res {
		r := math.Exp(-math.Pi * bw / sampleRate)
		th := 2 * math.Pi * f / sampleRate
		return res{a1: 2 * r * math.Cos(th), a2: -r * r, b: 1 - r}
	}
	var rs [3]res
	phase, t, syl := 0.0, 0, 0
	for t < n {
		v := vowels[syl%len(vowels)]
		for k := range rs {
			rs[k] = mk(v[k], 80+40*float64(k))
		}
		sylLen := int(0.25 * sampleRate)
		for i := 0; i < sylLen && t < n; i, t = i+1, t+1 {
			env := math.Sin(math.Pi * float64(i) / float64(sylLen)) // rise and fall
			f0 := 100 + 50*float64(i)/float64(sylLen)
			phase += f0 / sampleRate
			x := 0.0
			if phase >= 1 {
				phase -= 1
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
		gap := int(0.12 * sampleRate)
		if syl%4 == 3 {
			gap = int(0.6 * sampleRate)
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
	scale := fromDB(rmsDB) * 32768 / math.Sqrt(s/float64(c))
	for i := range pcm {
		pcm[i] *= scale
	}
	return pcm, on
}

func addNoise(pcm []float64, dbFS float64, seed int64) []int16 {
	r := rand.New(rand.NewSource(seed))
	amp := fromDB(dbFS) * 32768
	out := make([]int16, len(pcm))
	for i, v := range pcm {
		out[i] = clamp16(float32(v + amp*r.NormFloat64()))
	}
	return out
}

// levels is the RMS (dBFS) of pcm inside and outside the syllables, from
// sample `from` on; delay shifts the mask (RNNoise's output is 20 ms late).
func levels(pcm []int16, on []bool, from, delay int) (speech, gaps float64) {
	var s, g float64
	var sc, gc int
	for i := from; i < len(pcm); i++ {
		j := i - delay
		if j < 0 {
			continue
		}
		f := float64(pcm[i])
		// skip the 30 ms around each edge so smearing doesn't count
		edge := false
		for _, d := range []int{-1440, 1440} {
			if k := j + d; k >= 0 && k < len(on) && on[k] != on[j] {
				edge = true
			}
		}
		if edge {
			continue
		}
		if on[j] {
			s += f * f
			sc++
		} else {
			g += f * f
			gc++
		}
	}
	return dbfs(math.Sqrt(s / float64(max(sc, 1)))), dbfs(math.Sqrt(g / float64(max(gc, 1))))
}

func runMic(p *micProcessor, in []int16) []int16 {
	out := append([]int16(nil), in...)
	for off := 0; off+frameSamples <= len(out); off += frameSamples {
		p.process(out[off : off+frameSamples])
	}
	return out
}

// Automatic gain control lifts quiet speech toward AGC2's target, keeps
// loud speech from clipping, and doesn't pump the noise floor past
// max_output_noise_level_dbfs. Off, the microphone passes untouched.
func TestMicAGC(t *testing.T) {
	const secs = 14.0
	settle := int(8 * sampleRate) // measure once the gain has converged
	quiet, on := synthSpeech(secs, -42)
	in := addNoise(quiet, -75, 1)

	off := runMic(newMicProcessor(false, false), in)
	for i := range in {
		if off[i] != in[i] {
			t.Fatal("AGC and NS off changed the microphone")
		}
	}

	p := newMicProcessor(true, false)
	out := runMic(p, in)
	inS, inG := levels(in, on, settle, 0)
	outS, outG := levels(out, on, settle, 0)
	t.Logf("quiet: speech %.1f → %.1f dBFS, gaps %.1f → %.1f dBFS, gain %.1f dB, speech level %.1f, headroom %.1f, noise %.1f",
		inS, outS, inG, outG, p.agc.gainDB, p.agc.speechDB, p.agc.headroomDB, p.agc.noiseDB)
	if gain := outS - inS; gain < 12 {
		t.Errorf("quiet speech gained %.1f dB, want ≥ 12 (AGC2 brings it toward -%.0f dBFS peaks)", gain, agcHeadroomDB)
	}
	if outS < -32 || outS > -12 {
		t.Errorf("quiet speech came out at %.1f dBFS, want -32…-12", outS)
	}
	if outG > agcMaxOutputNoiseDBFS+1 {
		t.Errorf("the noise floor came out at %.1f dBFS, over AGC2's %.0f", outG, agcMaxOutputNoiseDBFS)
	}

	// loud speech (peaks near full scale): no boost, nothing clips
	loud, on2 := synthSpeech(6, -10)
	in2 := addNoise(loud, -70, 2)
	p2 := newMicProcessor(true, false)
	out2 := runMic(p2, in2)
	clipped := 0
	for _, v := range out2 {
		if v >= 32767 || v <= -32768 {
			clipped++
		}
	}
	lS, _ := levels(in2, on2, 3*sampleRate, 0)
	oS, _ := levels(out2, on2, 3*sampleRate, 0)
	t.Logf("loud: speech %.1f → %.1f dBFS, gain %.1f dB, %d clipped", lS, oS, p2.agc.gainDB, clipped)
	if clipped > 0 {
		t.Errorf("%d samples clipped", clipped)
	}
	if oS > lS+1 {
		t.Errorf("loud speech was boosted %.1f dB", oS-lS)
	}
}

// Noise suppression (RNNoise) takes broadband noise out of the gaps
// between words while keeping the words.
func TestMicNoiseSuppression(t *testing.T) {
	speech, on := synthSpeech(8, -26)
	in := addNoise(speech, -40, 3) // 14 dB SNR
	p := newMicProcessor(false, true)
	out := runMic(p, in)
	from := 2 * sampleRate
	delay := 2 * apmFrame // RNNoise's algorithmic delay
	inS, inG := levels(in, on, from, 0)
	outS, outG := levels(out, on, from, delay)
	t.Logf("speech %.1f → %.1f dBFS, noise in the gaps %.1f → %.1f dBFS", inS, outS, inG, outG)
	if red := inG - outG; red < 12 {
		t.Errorf("noise in the gaps fell %.1f dB, want ≥ 12", red)
	}
	if loss := inS - outS; loss > 6 {
		t.Errorf("speech lost %.1f dB, want ≤ 6", loss)
	}
	if snrIn, snrOut := inS-inG, outS-outG; snrOut < snrIn+10 {
		t.Errorf("SNR %.1f → %.1f dB, want ≥ 10 dB better", snrIn, snrOut)
	}
}

// The sender runs the chain: set changes it mid-huddle.
func TestMicProcessorToggle(t *testing.T) {
	p := newMicProcessor(true, true)
	if a, n := p.enabled(); !a || !n {
		t.Fatal("not on")
	}
	p.set(false, false)
	buf := []int16{1, 2, 3}
	p.process(buf)
	if buf[0] != 1 || buf[2] != 3 {
		t.Fatal("off but processed")
	}
}

func TestMicSilentWatch(t *testing.T) {
	m := newMicFramer()
	t0 := time.Unix(1000, 0)
	if s, _ := m.silent(t0.Add(time.Hour)); s {
		t.Fatal("silent before capture started")
	}
	m.started(t0)
	if s, _ := m.silent(t0.Add(time.Second)); s {
		t.Fatal("silent within the grace period")
	}
	if s, why := m.silent(t0.Add(3 * time.Second)); !s || !strings.Contains(why, "no audio") {
		t.Fatalf("no callbacks: %v %q", s, why)
	}
	zeros := make([]int16, 480)
	for i := 0; i < 30; i++ {
		m.mu.Lock()
		m.note(zeros, t0.Add(time.Duration(i)*100*time.Millisecond))
		m.mu.Unlock()
	}
	if s, why := m.silent(t0.Add(3 * time.Second)); !s || !strings.Contains(why, "silence") {
		t.Fatalf("zeros: %v %q", s, why)
	}
	noise := append([]int16(nil), zeros...)
	noise[7] = 3
	m.mu.Lock()
	m.note(noise, t0.Add(3*time.Second))
	m.mu.Unlock()
	if s, _ := m.silent(t0.Add(3100 * time.Millisecond)); s {
		t.Fatal("still silent after a non-zero sample")
	}
}

// micDevice is a sound card whose microphone sends zeros until loud is
// closed, then a tone.
type micDevice struct {
	loud chan struct{}
	stop chan struct{}
}

func (d *micDevice) Start(capture func([]int16), playback func([]int16)) error {
	go func() {
		t := time.NewTicker(10 * time.Millisecond)
		defer t.Stop()
		pcm := make([]int16, 480)
		out := make([]int16, 960)
		for n := 0; ; n++ {
			select {
			case <-d.stop:
				return
			case <-t.C:
			}
			select {
			case <-d.loud:
				for i := range pcm {
					pcm[i] = int16(2000 * ((n + i) % 7))
				}
			default:
			}
			if capture != nil {
				capture(pcm)
			}
			if playback != nil {
				playback(out)
			}
		}
	}()
	return nil
}

func (d *micDevice) Close() {
	select {
	case <-d.stop:
	default:
		close(d.stop)
	}
}

func joinMic(t *testing.T, o Options) *Session {
	t.Helper()
	clip, err := os.ReadFile("testdata/testsrc-320x180.h264")
	if err != nil {
		t.Fatal(err)
	}
	fk := NewFake(clip, t.Errorf)
	t.Cleanup(fk.Close)
	o.Client, o.SelfID, o.Logf = fk.Caller(), fakeSelf, t.Logf
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Join(ctx, o, "C0TEST")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Leave)
	return s
}

func waitMic(t *testing.T, s *Session, want MicStatus, d time.Duration) State {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		st := s.State()
		if st.Mic == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("mic %v (%s), want %v", st.Mic, st.MicErr, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func answer(st avperm.Status, after time.Duration) func() <-chan avperm.Status {
	return func() <-chan avperm.Status {
		ch := make(chan avperm.Status, 1)
		time.AfterFunc(after, func() { ch <- st })
		return ch
	}
}

func TestMicDeniedStillJoins(t *testing.T) {
	opened := make(chan struct{}, 4)
	s := joinMic(t, Options{MicAccess: answer(avperm.Denied, 200*time.Millisecond),
		OpenAudio: func(func(string, ...any)) (Device, error) {
			opened <- struct{}{}
			return &micDevice{loud: make(chan struct{}), stop: make(chan struct{})}, nil
		}})
	if st := s.State(); st.Mic != MicStarting {
		t.Fatalf("while the prompt is up: %v", st.Mic)
	}
	waitMic(t, s, MicDenied, 5*time.Second)
	if !MicDenied.Problem() || MicStarting.Problem() {
		t.Fatal("Problem")
	}
	// only the speakers opened; the huddle still connects and sends silence
	deadline := time.Now().Add(20 * time.Second)
	for s.State().Phase != Connected || s.audioOutCount() < 10 {
		if time.Now().After(deadline) {
			t.Fatalf("phase %v, audio out %d", s.State().Phase, s.audioOutCount())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := len(opened); n != 1 {
		t.Fatalf("opened the sound card %d times, want 1 (speakers only)", n)
	}
}

func TestMicFailedSurfaces(t *testing.T) {
	n := 0
	s := joinMic(t, Options{MicAccess: answer(avperm.Authorized, 0),
		OpenAudio: func(func(string, ...any)) (Device, error) {
			n++
			if n == 1 {
				return &micDevice{loud: make(chan struct{}), stop: make(chan struct{})}, nil
			}
			return nil, errors.New("ma_device_init: no capture device")
		}})
	st := waitMic(t, s, MicFailed, 5*time.Second)
	if !strings.Contains(st.MicErr, "no capture device") {
		t.Fatalf("MicErr %q", st.MicErr)
	}
}

func TestMicZerosThenSound(t *testing.T) {
	dev := &micDevice{loud: make(chan struct{}), stop: make(chan struct{})}
	s := joinMic(t, Options{MicAccess: answer(avperm.Authorized, 0),
		OpenAudio: func(func(string, ...any)) (Device, error) {
			return &micDevice{loud: dev.loud, stop: make(chan struct{})}, nil
		}})
	waitMic(t, s, MicOK, 5*time.Second)
	st := waitMic(t, s, MicSilent, 25*time.Second) // sendAudio checks once connected
	if !strings.Contains(st.MicErr, "silence") {
		t.Fatalf("MicErr %q", st.MicErr)
	}
	close(dev.loud)
	waitMic(t, s, MicOK, 5*time.Second)
}

func (s *Session) audioOutCount() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats.audioOut
}

// TestOpusRoundTrip: the fake's Opus (VoIP, mono 48 kHz, the 440 Hz tone
// device) decodes with the receive side's stereo decoder. Isolates the
// codec from WebRTC (it aborted on darwin/arm64 in CI).
func TestOpusRoundTrip(t *testing.T) {
	enc, err := newOpusEnc()
	if err != nil {
		t.Fatal(err)
	}
	dec, err := newOpusDec()
	if err != nil {
		t.Fatal(err)
	}
	frames := make(chan []int16, 200)
	tone := NewToneDevice(660).(*toneDevice)
	// render 100 frames synchronously, as the tone device would
	mic := make([]int16, frameSamples)
	n := 0
	for f := 0; f < 100; f++ {
		for i := range mic {
			ph := float64(n) / sampleRate
			mic[i] = int16(0.25 * 32767 * math.Sin(2*math.Pi*tone.hz*ph))
			n++
		}
		frames <- append([]int16(nil), mic...)
	}
	close(frames)
	buf := make([]byte, 0, 1500)
	var peak float64
	i := 0
	for p := range frames {
		pkt, err := enc.encode(p, buf)
		if err != nil {
			t.Fatalf("encode %d: %v", i, err)
		}
		pcm, err := dec.decode(pkt)
		if err != nil {
			t.Fatalf("decode %d (%d bytes, TOC %#x): %v", i, len(pkt), pkt[0], err)
		}
		if lv := level(pcm); lv > peak {
			peak = lv
		}
		i++
	}
	if peak < 0.05 {
		t.Errorf("decoded peak level %.3f", peak)
	}
	t.Logf("100 frames round trip, peak %.3f", peak)
}

// The Opus codec is libopus transpiled to Go (kazzmir/opus-go), generated
// on linux/amd64. testdata/opus-ref-amd64.bin holds what it encodes there
// for refPCM, so other platforms (the macOS arm64 job) can check that they
// decode those packets without tripping libopus's assertions, and whether
// they encode the same bytes. CLACK_OPUS_REF=write regenerates it (on
// linux/amd64 only). The decoded PCM isn't compared: the transpiled
// decoder's output varies a little from process to process even on amd64.

const refFrames = 150 // 3 s

// refPCM is frame i of a speech-like test signal: a 220 Hz tone with
// harmonics and a 4 Hz envelope, plus a silent stretch (DTX/CNG paths).
func refPCM(i int) []int16 {
	pcm := make([]int16, frameSamples)
	for j := range pcm {
		n := i*frameSamples + j
		ts := float64(n) / sampleRate
		env := 0.5 + 0.5*math.Sin(2*math.Pi*4*ts)
		if i >= 100 && i < 120 {
			env = 0
		}
		v := 0.3*math.Sin(2*math.Pi*220*ts) + 0.15*math.Sin(2*math.Pi*440*ts) + 0.07*math.Sin(2*math.Pi*1320*ts)
		pcm[j] = int16(8000 * env * v / 0.52)
	}
	return pcm
}

type opusRef struct{ pkts [][]byte }

func encodeRef(t *testing.T) [][]byte {
	enc, err := newOpusEnc()
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for i := 0; i < refFrames; i++ {
		pkt, err := enc.encode(refPCM(i), make([]byte, 0, 1500))
		if err != nil {
			t.Fatalf("encode %d: %v", i, err)
		}
		out = append(out, append([]byte(nil), pkt...))
	}
	return out
}

// decodeRef decodes pkts with a fresh decoder and returns the loudest
// frame's level; any error (a recovered libopus assertion) fails t.
func decodeRef(t *testing.T, pkts [][]byte) float64 {
	t.Helper()
	dec, err := newOpusDec()
	if err != nil {
		t.Fatal(err)
	}
	peak := 0.0
	for i, p := range pkts {
		pcm, err := dec.decode(p)
		if err != nil {
			t.Fatalf("%s/%s: decode packet %d (%s): %v", runtime.GOOS, runtime.GOARCH, i, describe(p), err)
		}
		peak = max(peak, level(pcm))
	}
	return peak
}

func readRef(t *testing.T) opusRef {
	b, err := os.ReadFile("testdata/opus-ref-amd64.bin")
	if err != nil {
		t.Fatal(err)
	}
	var r opusRef
	for len(b) > 0 {
		n := int(binary.BigEndian.Uint16(b))
		r.pkts = append(r.pkts, b[2:2+n])
		b = b[2+n:]
	}
	return r
}

func TestOpusMatchesAMD64(t *testing.T) {
	if os.Getenv("CLACK_OPUS_REF") == "write" {
		if runtime.GOOS+"/"+runtime.GOARCH != "linux/amd64" {
			t.Fatal("write the reference on linux/amd64")
		}
		pkts := encodeRef(t)
		var buf bytes.Buffer
		for _, p := range pkts {
			_ = binary.Write(&buf, binary.BigEndian, uint16(len(p)))
			buf.Write(p)
		}
		if err := os.WriteFile("testdata/opus-ref-amd64.bin", buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	ref := readRef(t)
	if len(ref.pkts) != refFrames {
		t.Fatalf("reference has %d packets", len(ref.pkts))
	}
	// 1. amd64's packets decode here
	if peak := decodeRef(t, ref.pkts); peak < 0.05 {
		t.Errorf("amd64's packets decode to level %.3f", peak)
	}
	// 2. this platform encodes the same packets (logged: a different
	// float rounding, e.g. arm64's fused multiply-add, may legitimately
	// change them; 3. checks they still decode)
	got := encodeRef(t)
	diff := 0
	first := -1
	for i := range got {
		if !bytes.Equal(got[i], ref.pkts[i]) {
			diff++
			if first < 0 {
				first = i
			}
		}
	}
	if diff > 0 {
		t.Logf("%s/%s encodes %d of %d frames differently from amd64 (first: frame %d, %s vs %s)", runtime.GOOS, runtime.GOARCH,
			diff, len(got), first, describe(got[first]), describe(ref.pkts[first]))
	}
	// 3. and decodes its own packets, on amd64's decoder too (the file)
	if peak := decodeRef(t, got); peak < 0.05 {
		t.Errorf("own packets decode to level %.3f", peak)
	}
	t.Logf("%s/%s: %d of %d frames encode like amd64", runtime.GOOS, runtime.GOARCH, len(got)-diff, len(got))
}

// A packet that trips a libopus assertion must not take the app down.
func TestOpusDecodeRecovers(t *testing.T) {
	dec, err := newOpusDec()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range [][]byte{{0xff, 0xff, 0xff}, {0x0b, 0xff, 0x00, 0x13, 0x37}, make([]byte, 1275)} {
		_, _ = dec.decode(p) // an error or noise, but no panic
	}
	ref := readRef(t)
	for i, p := range ref.pkts[:20] {
		if _, err := dec.decode(p); err != nil {
			t.Fatalf("packet %d after junk: %v", i, err)
		}
	}
}

func describe(p []byte) string {
	if len(p) == 0 {
		return "empty"
	}
	return fmt.Sprintf("%d bytes toc %#02x", len(p), p[0])
}
