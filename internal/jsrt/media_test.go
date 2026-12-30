package jsrt

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMediaBehavior(t *testing.T) {
	t.Run("LateMediaOpenAfterShutdown", testLateMediaOpenAfterShutdown)
	t.Run("DialogShowModal", testDialogShowModal)
}

// fakeMedia is a MediaHost recording what the page opened. Its players
// play as soon as they're told to, two seconds long, and end when the
// test ends them.
type fakeMedia struct {
	mu      sync.Mutex
	opened  []fakeOpen
	players []*fakePlayer
	// gate, when set, holds each Open until the test closes the channel
	// it sends there
	gate chan chan struct{}
}

type fakeOpen struct {
	Src  string
	Data []byte
}

func (h *fakeMedia) Open(src string, data []byte) (MediaPlayer, error) {
	if h.gate != nil {
		release := make(chan struct{})
		h.gate <- release
		<-release
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.opened = append(h.opened, fakeOpen{src, append([]byte(nil), data...)})
	if src == "https://example.com/broken.mp3" {
		return nil, errors.New("unsupported")
	}
	p := &fakePlayer{ch: make(chan MediaEvent, 32), done: make(chan struct{})}
	h.players = append(h.players, p)
	return p, nil
}

func (h *fakeMedia) last() *fakePlayer {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.players) == 0 {
		return nil
	}
	return h.players[len(h.players)-1]
}

type fakePlayer struct {
	mu      sync.Mutex
	ch      chan MediaEvent
	done    chan struct{}
	closed  bool
	plays   int
	volume  float64
	muted   bool
	loop    bool
	seekPos time.Duration
}

func (p *fakePlayer) send(ev MediaEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.ch <- ev
	}
}

func (p *fakePlayer) Play() {
	p.mu.Lock()
	p.plays++
	p.mu.Unlock()
	p.send(MediaEvent{Type: "loadedmetadata", Duration: 2 * time.Second, Paused: true, Ready: 1})
	p.send(MediaEvent{Type: "playing", Duration: 2 * time.Second, Ready: 4})
}
func (p *fakePlayer) Pause() {
	p.send(MediaEvent{Type: "pause", Duration: 2 * time.Second, Paused: true, Ready: 4})
}
func (p *fakePlayer) Seek(t time.Duration) {
	p.mu.Lock()
	p.seekPos = t
	p.mu.Unlock()
}
func (p *fakePlayer) SetVolume(v float64) { p.mu.Lock(); p.volume = v; p.mu.Unlock() }
func (p *fakePlayer) SetMuted(m bool)     { p.mu.Lock(); p.muted = m; p.mu.Unlock() }
func (p *fakePlayer) SetLoop(l bool)      { p.mu.Lock(); p.loop = l; p.mu.Unlock() }
func (p *fakePlayer) Next() (MediaEvent, bool) {
	select {
	case ev := <-p.ch:
		return ev, true
	case <-p.done:
		return MediaEvent{}, false
	}
}
func (p *fakePlayer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		close(p.done)
	}
}

// end plays the player to its end: timeupdate, pause, ended, as a media
// element's player does (types: some of them, in that order).
func (p *fakePlayer) end(types ...string) {
	for _, ty := range types {
		p.send(MediaEvent{Type: ty, Pos: 2 * time.Second, Duration: 2 * time.Second, Paused: true, Ended: true, Ready: 4})
	}
}

// TestMediaElementPlays: an <audio> element plays through the host's
// player as Chromium's does. play() opens the element's src (an https URL
// the host opens itself; a blob: URL's bytes read by the page), hands the
// player the element's volume, muted and loop, and resolves once the player
// plays; play then playing fire, paused is false, duration is the
// player's. At the end: paused and ended both true as the position gets
// there (Chromium's TimeChanged sets paused as playback ends, before its
// events fire), then pause, then ended. A
// source the host can't play rejects with NotSupportedError and fires
// error; pause() before playing rejects the pending play() with
// AbortError; a new src closes the player. Without a host play() rejects
// with NotSupportedError, as before.
func TestMediaElementPlays(t *testing.T) {
	host := &fakeMedia{}
	r := newTest(t, func(o *Options) { withMedia(o, host) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	call := func(fn string, v any) {
		t.Helper()
		got, err := r.Call(ctx, fn)
		if err != nil {
			t.Fatalf("%s: %v", fn, err)
		}
		if err := json.Unmarshal(got, v); err != nil {
			t.Fatalf("%s: %s: %v", fn, got, err)
		}
	}
	evalString(t, r, `
const slackSound = 'https://a.slack-edge.com/bv1-13-br/knock_brush-ac2b6e8.mp3';
const watch = (a) => { const seen = []; for (const t of ['play', 'playing', 'pause', 'ended', 'error']) a.addEventListener(t, () => seen.push(t)); return seen; };
globalThis.playSlack = async () => {
  const a = globalThis.a = new Audio(slackSound);
  globalThis.seen = watch(a);
  a.volume = 0.5; a.muted = true; a.loop = false;
  const before = a.paused;
  await a.play();
  await new Promise((r) => setTimeout(r, 0));
  return { before, paused: a.paused, duration: a.duration, currentSrc: a.currentSrc, seen, media: a instanceof HTMLMediaElement };
};
globalThis.atEnd = () => ({ paused: a.paused, ended: a.ended });
globalThis.waitEnded = () => new Promise((resolve) => {
  const done = () => resolve({ paused: a.paused, ended: a.ended, currentTime: a.currentTime, seen });
  if (seen.includes('ended')) done(); else a.addEventListener('ended', () => setTimeout(done, 0), { once: true });
});
globalThis.playBlob = async () => {
  const b = new Audio(URL.createObjectURL(new Blob([new Uint8Array([7, 8, 9])], { type: 'audio/mpeg' })));
  await b.play();
  return b.currentSrc.startsWith('blob:');
};
globalThis.playBroken = async () => {
  const c = new Audio('https://example.com/broken.mp3');
  const seen = watch(c);
  try { await c.play(); return { settled: 'resolved' }; } catch (err) {
    await new Promise((r) => setTimeout(r, 0));
    return { settled: 'rejected', name: err.name, seen, code: c.error && c.error.code };
  }
};
globalThis.pauseFirst = async () => {
  const d = new Audio(slackSound + '?pause');
  const p = d.play();
  d.pause();
  try { await p; return 'resolved'; } catch (err) { return err.name; }
};
globalThis.newSrc = async () => { a.src = slackSound + '?again'; return { paused: a.paused, currentSrc: a.currentSrc }; };
0`)

	var played struct {
		Before, Paused bool
		Duration       float64
		CurrentSrc     string
		Seen           []string
		Media          bool
	}
	call("playSlack", &played)
	if !played.Before || played.Paused || played.Duration != 2 || !played.Media {
		t.Errorf("playing: %+v, want paused before, playing after, duration 2", played)
	}
	if want := "https://a.slack-edge.com/bv1-13-br/knock_brush-ac2b6e8.mp3"; played.CurrentSrc != want {
		t.Errorf("currentSrc %q, want %q", played.CurrentSrc, want)
	}
	if len(played.Seen) < 2 || played.Seen[0] != "play" || played.Seen[1] != "playing" {
		t.Errorf("events %v, want play then playing", played.Seen)
	}
	host.mu.Lock()
	first := host.opened[0]
	host.mu.Unlock()
	if first.Src != played.CurrentSrc || first.Data != nil {
		t.Errorf("opened %q with %d bytes, want the https URL for the host to open itself", first.Src, len(first.Data))
	}
	p := host.last()
	p.mu.Lock()
	vol, muted, plays := p.volume, p.muted, p.plays
	p.mu.Unlock()
	if vol != 0.5 || !muted || plays != 1 {
		t.Errorf("the player got volume %v, muted %v, %d plays", vol, muted, plays)
	}

	// the position at the end (the player's timeupdate): ended, and paused
	// with it; no script sees one without the other
	p.end("timeupdate")
	var atEnd struct{ Paused, Ended bool }
	for dl := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		call("atEnd", &atEnd)
		if atEnd.Ended || time.Now().After(dl) {
			break
		}
	}
	if !atEnd.Ended || !atEnd.Paused {
		t.Errorf("at the end's timeupdate: %+v, want ended and paused", atEnd)
	}
	p.end("pause", "ended")
	var ended struct {
		Paused, Ended bool
		CurrentTime   float64
		Seen          []string
	}
	call("waitEnded", &ended)
	if !ended.Paused || !ended.Ended || ended.CurrentTime != 2 {
		t.Errorf("at the end: %+v, want paused and ended at 2 s", ended)
	}
	if n := len(ended.Seen); n < 2 || ended.Seen[n-2] != "pause" || ended.Seen[n-1] != "ended" {
		t.Errorf("events %v, want pause then ended last", ended.Seen)
	}

	var blob bool
	call("playBlob", &blob)
	host.mu.Lock()
	got := host.opened[len(host.opened)-1]
	host.mu.Unlock()
	if !blob || string(got.Data) != "\x07\x08\x09" {
		t.Errorf("a blob: source opened %q with %v, want its bytes read by the page", got.Src, got.Data)
	}

	var broken struct {
		Settled, Name string
		Seen          []string
		Code          int
	}
	call("playBroken", &broken)
	if broken.Settled != "rejected" || broken.Name != "NotSupportedError" || broken.Code != 4 || len(broken.Seen) == 0 || broken.Seen[len(broken.Seen)-1] != "error" {
		t.Errorf("a source the host can't play: %+v", broken)
	}

	var paused string
	call("pauseFirst", &paused)
	if paused != "AbortError" {
		t.Errorf("pause() before playing: play() %s, want AbortError", paused)
	}

	var again struct {
		Paused     bool
		CurrentSrc string
	}
	call("newSrc", &again)
	if !again.Paused || again.CurrentSrc != "" {
		t.Errorf("a new src: %+v, want paused and nothing loaded", again)
	}
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Error("a new src left the old player open")
	}

	bare := newTest(t)
	evalString(t, bare, `globalThis.bare = async () => { try { await new Audio('https://a.slack-edge.com/x.mp3').play(); return 'resolved'; } catch (err) { return err.name; } }; 0`)
	got2, err := bare.Call(ctx, "bare")
	if err != nil || string(got2) != `"NotSupportedError"` {
		t.Errorf("without a media host: %s %v", got2, err)
	}
}

func testLateMediaOpenAfterShutdown(t *testing.T) {
	var players mediaPlayers
	players.closeAll()
	p := &fakePlayer{done: make(chan struct{})}
	if id := players.add(p); id != 0 || !p.closed || len(players.m) != 0 {
		t.Fatal("late player survived shutdown")
	}
}

// withMedia gives the runtime a media host (TestMediaElementPlays). A red
// run proving the test fails on code without one swaps this file for a
// stand-in.
func withMedia(o *Options, h MediaHost) { o.Media = h }

// TestMediaElementSecondPlayDuringLoad: a second play() while the
// element's first load is still opening (two notifications of one sound
// close together, the first time the runtime plays it) doesn't start a
// load of its own, as Chromium doesn't fetch the resource again; both
// play() calls settle with that load. And a load the element left behind
// closes only its own player: with the host's opens released newest
// first, the element keeps a live player, and a third play() plays it.
// (Before, the second play opened a second player under the same element
// id; the first load's late continuation closed by id, dropping the live
// one, and that sound played nothing again until a restart.)
func TestMediaElementSecondPlayDuringLoad(t *testing.T) {
	host := &fakeMedia{gate: make(chan chan struct{}, 4)}
	r := newTest(t, func(o *Options) { withMedia(o, host) })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	evalString(t, r, `
globalThis.twoPlays = () => {
  const a = globalThis.el = new Audio('https://a.slack-edge.com/bv1-13-br/knock_brush-ac2b6e8.mp3');
  globalThis.settled = [];
  a.play().then(() => settled.push('first'), (e) => settled.push('first: ' + e.name));
  a.play().then(() => settled.push('second'), (e) => settled.push('second: ' + e.name));
  return true;
};
globalThis.third = async () => {
  const r = await Promise.race([el.play().then(() => 'played', (e) => e.name), new Promise((ok) => setTimeout(() => ok('timeout'), 3000))]);
  return { third: r, settled, paused: el.paused };
};
0`)
	if _, err := r.Call(ctx, "twoPlays"); err != nil {
		t.Fatal(err)
	}
	// the opens the two plays started (one, now; two before)
	var opens []chan struct{}
	for wait := time.After(2 * time.Second); ; {
		select {
		case c := <-host.gate:
			opens = append(opens, c)
			continue
		case <-time.After(300 * time.Millisecond):
		case <-wait:
		}
		break
	}
	for i := len(opens) - 1; i >= 0; i-- { // newest first: the late one is the older load
		close(opens[i])
		time.Sleep(150 * time.Millisecond)
	}
	got, err := r.Call(ctx, "third")
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Third   string
		Settled []string
		Paused  bool
	}
	if err := json.Unmarshal(got, &res); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	host.mu.Lock()
	opened, players := len(host.opened), append([]*fakePlayer(nil), host.players...)
	host.mu.Unlock()
	var live []*fakePlayer
	for _, p := range players {
		p.mu.Lock()
		if !p.closed {
			live = append(live, p)
		}
		p.mu.Unlock()
	}
	if opened != 1 {
		t.Errorf("%d opens for two plays of one src during its load, want 1", opened)
	}
	if len(live) != 1 {
		t.Fatalf("%d live players after the loads settled (of %d opened), want the element's one", len(live), opened)
	}
	live[0].mu.Lock()
	plays := live[0].plays
	live[0].mu.Unlock()
	if res.Third != "played" || plays < 2 || res.Paused {
		t.Errorf("the third play(): %q, the player told to play %d times, paused %v; want it playing again", res.Third, plays, res.Paused)
	}
	if len(res.Settled) != 2 || res.Settled[0] != "first" || res.Settled[1] != "second" {
		t.Errorf("the first two play() calls settled %v, want both resolved, in order", res.Settled)
	}
}

// The audio tests' hooks into the runtime (audio_host_test.go).

// withAudio gives the page an audio host (Options.Audio).
func withAudio(o *Options, h AudioHost) { o.Audio = h }

// timersFired is how many timers r has fired.
func timersFired(r *Runtime) uint64 { return r.fired.Load() }

// recordedHeld is how many samples the host holds for the page's
// recordings.
func recordedHeld(r *Runtime) int {
	r.audioRecs.mu.Lock()
	defer r.audioRecs.mu.Unlock()
	return r.audioRecs.held
}

// setRecordCap is maxRecordSamples until the test ends.
func setRecordCap(t *testing.T, n int) {
	old := maxRecordSamples
	maxRecordSamples = n
	t.Cleanup(func() { maxRecordSamples = old })
}

// fakeAudio is an AudioHost the tests steer: it notes what it's given, and
// its decoder and encoder can panic, as another's code can on a file.
type fakeAudio struct {
	mu                       sync.Mutex
	panicDecode, panicEncode bool
	rates                    []int // Decode's
	encodes                  []fakeEncode
}

type fakeEncode struct {
	samples, ch, rate int
	mime              string
}

func (h *fakeAudio) Decode(_ context.Context, data []byte, rate int) ([][]float32, error) {
	h.mu.Lock()
	h.rates = append(h.rates, rate)
	p := h.panicDecode
	h.mu.Unlock()
	if p {
		panic("index out of range [38] with length 38") // go-mp3's, on an MPEG-2 granule with mixed blocks
	}
	return [][]float32{make([]float32, 480)}, nil
}

func (h *fakeAudio) Supports(mime string) bool { return strings.HasPrefix(mime, "audio/mp4") }

func (h *fakeAudio) Encode(pcm []float32, ch, rate, bps int, mime string) ([]byte, error) {
	h.mu.Lock()
	h.encodes = append(h.encodes, fakeEncode{len(pcm), ch, rate, mime})
	p := h.panicEncode
	h.mu.Unlock()
	if p {
		panic("the encoder's own bug")
	}
	return []byte("m4a"), nil
}

func (h *fakeAudio) got() ([]int, []fakeEncode) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]int(nil), h.rates...), append([]fakeEncode(nil), h.encodes...)
}

// callJSON calls the page's fn and decodes its result into v.
func callJSON(t *testing.T, r *Runtime, fn string, v any, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	got, err := r.Call(ctx, fn, args...)
	if err != nil {
		t.Fatalf("%s: %v", fn, err)
	}
	if err := json.Unmarshal(got, v); err != nil {
		t.Fatalf("%s: %s: %v", fn, got, err)
	}
}

// recordJS is a page recording an oscillator through a MediaStream
// destination: record(ms) stops after ms (or lets the recorder stop
// itself) and resolves with the recorder's events.
const recordJS = `
globalThis.record = (ms) => new Promise((resolve) => {
  const ctx = new AudioContext();
  const osc = ctx.createOscillator(), dest = ctx.createMediaStreamDestination();
  osc.connect(dest); osc.start();
  const rec = new MediaRecorder(dest.stream, { mimeType: 'audio/mp4' });
  const seen = [];
  rec.addEventListener('start', () => seen.push('start'));
  rec.addEventListener('error', (e) => seen.push('error ' + e.error.name + ': ' + e.error.message));
  rec.addEventListener('dataavailable', (e) => seen.push('dataavailable ' + e.data.size));
  rec.addEventListener('stop', () => { seen.push('stop ' + rec.state); ctx.close(); resolve(seen); });
  rec.start();
  if (ms > 0) setTimeout(() => rec.stop(), ms);
});
`

// TestAudioHostPanicsReject: a host whose decoder or encoder panics (a
// third-party decoder on a malformed file: go-mp3 on an MPEG-2 granule
// with mixed blocks) fails the page's call as any failure does,
// decodeAudioData with EncodingError and the recorder with an error event
// before its (empty) file and stop, and the runtime and the process carry
// on. The host's goroutine had no recover: the panic took the app down.
func TestAudioHostPanicsReject(t *testing.T) {
	host := &fakeAudio{panicDecode: true, panicEncode: true}
	r := newTest(t, func(o *Options) { withAudio(o, host) })
	evalString(t, r, recordJS+`
globalThis.decodeBad = async () => {
  const ctx = new AudioContext();
  try { await ctx.decodeAudioData(new Uint8Array([0xff, 0xf3, 0x80, 0xc0]).buffer); return 'resolved'; }
  catch (e) { return e.name + ': ' + e.message; } finally { ctx.close(); }
};
0`)
	var got string
	callJSON(t, r, "decodeBad", &got)
	if got != "EncodingError: Unable to decode audio data" {
		t.Errorf("decodeAudioData with a decoder that panics: %q, want EncodingError", got)
	}
	var seen []string
	callJSON(t, r, "record", &seen, 150)
	want := []string{"start", "error UnknownError: MediaRecorder: the encoder failed", "dataavailable 0", "stop inactive"}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Errorf("a recording whose encoder panics: %q, want %q", seen, want)
	}
	if s := evalString(t, r, `String(6 * 7)`); s != "42" {
		t.Errorf("the runtime after the panics: %q", s)
	}
}

// TestAudioHostClampsRateAndChannels: plugin code can call the host
// functions itself (__jr.host), and what they hand the host keeps to Web
// Audio's bounds, as dom.js's callers do: 3000 to 768000 Hz and 1 to 32
// channels. A rate of 10^12 asked the resampler for terabytes.
func TestAudioHostClampsRateAndChannels(t *testing.T) {
	host := &fakeAudio{}
	r := newTest(t, func(o *Options) { withAudio(o, host) })
	evalString(t, r, `
globalThis.direct = async () => {
  const H = globalThis.__jr.host, rates = [];
  for (const rate of [1e12, 1, -5, NaN, 44100]) rates.push((await H.audioDecode(new Uint8Array([1, 2, 3]), rate)).rate);
  const a = H.audioRecord();
  H.audioRecordPush(a, new Float32Array(64));
  await H.audioRecordEncode(a, 1e6, 1e12, 128000, 'audio/mp4');
  const b = H.audioRecord();
  await H.audioRecordEncode(b, -3, 0, 128000, 'audio/mp4');
  return rates;
};
0`)
	var rates []int
	callJSON(t, r, "direct", &rates)
	asked, encodes := host.got()
	want := []int{768000, 3000, 3000, 3000, 44100}
	if !equalInts(rates, want) || !equalInts(asked, want) {
		t.Errorf("decode rates: the page got %v, the host was asked %v; want %v", rates, asked, want)
	}
	if len(encodes) != 2 || encodes[0] != (fakeEncode{64, 32, 768000, "audio/mp4"}) || encodes[1] != (fakeEncode{0, 1, 3000, "audio/mp4"}) {
		t.Errorf("encodes %+v, want 64 samples of 32 channels at 768000 Hz, then none of 1 at 3000", encodes)
	}
}

// TestMediaRecorderStreamsToTheHost: a MediaRecorder hands what it renders
// to the host as it records (each 100 ms capture), so the page's heap
// never holds the recording and stop() has none to gather; the host
// encodes the lot at stop. The recording kept raw float32 stereo in JS
// and copied it all once more at stop, in one task.
func TestMediaRecorderStreamsToTheHost(t *testing.T) {
	host := &fakeAudio{}
	r := newTest(t, func(o *Options) { withAudio(o, host) })
	evalString(t, r, recordJS+"0")
	var seen []string
	done := make(chan struct{})
	held := 0
	go func() {
		defer close(done)
		for i := 0; i < 50 && held == 0; i++ { // while it records
			time.Sleep(20 * time.Millisecond)
			held = recordedHeld(r)
		}
	}()
	callJSON(t, r, "record", &seen, 600)
	<-done
	if held == 0 {
		t.Error("the host held nothing while the recorder recorded: the page kept it all to stop")
	}
	want := []string{"start", "dataavailable 3", "stop inactive"}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Errorf("the recorder's events %q, want %q", seen, want)
	}
	_, encodes := host.got()
	// 600 ms of stereo at 48 kHz, give or take the timers' lateness
	if len(encodes) != 1 || encodes[0].ch != 2 || encodes[0].rate != 48000 || encodes[0].samples < 2*48000*55/100 || encodes[0].samples > 2*48000*90/100 {
		t.Errorf("encodes %+v, want one of about 600 ms of stereo at 48 kHz", encodes)
	}
	if n := recordedHeld(r); n != 0 {
		t.Errorf("the host still holds %d samples after the recording was encoded", n)
	}
}

// TestMediaRecorderStopsAtTheCap: the host holds what the page's
// recorders record up to maxRecordSamples. A recording reaching it stops
// there, as a recorder does on a fatal error: error, then dataavailable
// with the file so far, then stop. A long recording grew the page's heap
// without end.
func TestMediaRecorderStopsAtTheCap(t *testing.T) {
	host := &fakeAudio{}
	setRecordCap(t, 2*4800) // 100 ms of stereo at 48 kHz
	r := newTest(t, func(o *Options) { withAudio(o, host) })
	evalString(t, r, recordJS+"0")
	var seen []string
	callJSON(t, r, "record", &seen, 0) // only the cap stops it
	want := []string{"start", "error UnknownError: MediaRecorder: the recording is longer than this page records", "dataavailable 3", "stop inactive"}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Errorf("the recorder's events %q, want %q", seen, want)
	}
	if _, encodes := host.got(); len(encodes) != 1 || encodes[0].samples != 2*4800 {
		t.Errorf("encodes %+v, want one of the cap's 9600 samples", encodes)
	}
	if n := recordedHeld(r); n != 0 {
		t.Errorf("the host still holds %d samples", n)
	}
}

// TestAudioClockTimerFarOff: a source stopping 3,000,000 s from now (past
// setTimeout's 2^31-1 ms) arms its context's timer for that far ahead at
// most. A delay past it was setTimeout's 0, and the timer re-armed at once,
// over and over, pinning a core.
func TestAudioClockTimerFarOff(t *testing.T) {
	r := newTest(t)
	evalString(t, r, `
globalThis.far = () => {
  const ctx = globalThis.farCtx = new AudioContext();
  const osc = ctx.createOscillator();
  osc.connect(ctx.destination);
  osc.start(); osc.stop(3e6);
  return new Promise((resolve) => setTimeout(() => resolve(ctx.state), 400));
};
0`)
	before := timersFired(r)
	var state string
	callJSON(t, r, "far", &state)
	if n := timersFired(r) - before; n > 20 {
		t.Errorf("%d timers fired in the 400 ms after a source's far-off stop, want a few", n)
	}
	if state != "running" {
		t.Errorf("the context is %q", state)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// <dialog>: showModal() puts it in the top layer (serialized as "modal",
// no attribute a plugin could see), focuses its autofocus control, and
// Escape fires cancel then close, as browsers do (HaikuWarning listens
// for close). show() opens it in place.
func testDialogShowModal(t *testing.T) {
	r := newTest(t)
	bodies := make(chan string, 64)
	r.OnDocument(func(body []byte, css []string) { bodies <- string(body) })
	waitBody := func(what string, ok func(string) bool) string {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case b := <-bodies:
				if ok(b) {
					return b
				}
			case <-deadline:
				t.Fatalf("timed out waiting for a document with %s", what)
			}
		}
	}
	got := evalString(t, r, `(() => {
  const d = document.createElement('dialog'); d.id = 'd'
  const one = document.createElement('button'); one.textContent = 'one'
  const two = document.createElement('button'); two.autofocus = true; two.textContent = 'two'
  d.append(one, two); document.body.append(d)
  globalThis.events = []
  d.addEventListener('cancel', () => events.push('cancel'))
  d.addEventListener('close', () => events.push('close'))
  d.showModal()
  let threw = ''
  try { d.show() } catch (e) { threw = e.name }
  d.showModal() // already modal: nothing happens
  return JSON.stringify([d.open, d.getAttributeNames().join(','), document.activeElement === two, threw, events.length])
})()`)
	if got != `[true,"id,open",true,"InvalidStateError",0]` {
		t.Fatalf("after showModal(): %s", got)
	}
	b := waitBody(`a modal dialog`, func(b string) bool { return strings.Contains(b, `"modal":true`) })
	if !strings.Contains(b, `"t":"dialog"`) || !strings.Contains(b, `"focus":true`) {
		t.Errorf("document: %s", b)
	}

	// Escape (Go sends keys for the document to the focused element)
	if _, err := r.DispatchEventSync(context.Background(), 0, []byte(`{"type":"keydown","key":"Escape","code":"Escape"}`)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		got = evalString(t, r, `JSON.stringify([events, document.getElementById('d').open, document.getElementById('d').returnValue, document.activeElement === document.body])`)
		if strings.Contains(got, `"close"`) || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got != `[["cancel","close"],false,"",true]` {
		t.Errorf("after Escape: %s", got)
	}
	waitBody(`the dialog closed`, func(b string) bool { return strings.Contains(b, `"t":"dialog"`) && !strings.Contains(b, `"modal"`) })

	// a cancel listener that prevents it keeps the dialog open; close()
	// on a closed dialog fires nothing; show() is never modal
	got = evalString(t, r, `(() => {
  const d = document.getElementById('d')
  events.length = 0
  d.addEventListener('cancel', (e) => e.preventDefault())
  d.showModal()
  return String(d.open)
})()`)
	if got != "true" {
		t.Fatalf("reopen: %s", got)
	}
	if _, err := r.DispatchEventSync(context.Background(), 0, []byte(`{"type":"keydown","key":"Escape","code":"Escape"}`)); err != nil {
		t.Fatal(err)
	}
	got = evalString(t, r, `(() => {
  const d = document.getElementById('d')
  const kept = d.open
  d.close('done')
  const rv = d.returnValue
  d.close()
  d.show()
  return JSON.stringify([kept, events, rv, d.open])
})()`)
	if got != `[true,["cancel"],"done",true]` {
		t.Errorf("prevented cancel / close / show: %s", got)
	}
	time.Sleep(50 * time.Millisecond)
	if got = evalString(t, r, `JSON.stringify(events)`); got != `["cancel","close"]` {
		t.Errorf("events after close(), close() again: %s (one close)", got)
	}
	waitBody(`a non-modal open dialog`, func(b string) bool {
		return strings.Contains(b, `"open":""`) && !strings.Contains(b, `"modal"`)
	})

	// showModal() on a dialog outside the document throws
	if got = evalString(t, r, `(() => { try { document.createElement('dialog').showModal(); return 'no' } catch (e) { return e.name } })()`); got != "InvalidStateError" {
		t.Errorf("showModal() on a disconnected dialog: %s", got)
	}
}
