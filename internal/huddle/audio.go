package huddle

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	opus "github.com/some-du6e/clack/internal/huddle/opus"
)

// Audio runs at Opus's native 48 kHz: the microphone is mono, the huddle's
// mixed audio from Chime is decoded and played as stereo.
const (
	sampleRate    = 48000
	frameSamples  = sampleRate / 50 // 20 ms
	playChannels  = 2
	maxPlayBuffer = sampleRate * playChannels / 4 // 250 ms
)

// Device is the sound card. Start begins delivering microphone PCM (mono,
// 48 kHz) to capture, in any chunk size, and pulls playback PCM (stereo
// interleaved, 48 kHz) from playback. Either side may be unavailable.
type Device interface {
	Start(capture func(pcm []int16), playback func(out []int16)) error
	Close()
}

// openDefaultDevice opens the system's default microphone and speakers
// (miniaudio when built with cgo; see audio_malgo.go).
var openDefaultDevice func(logf func(string, ...any)) (Device, error)

// toneDevice replaces the microphone with a synthetic tone (for testing on
// machines without a microphone) and discards playback.
type toneDevice struct {
	hz   float64
	stop chan struct{}
	once sync.Once
}

// NewToneDevice is a Device whose "microphone" is a hz sine tone that
// pulses on and off every second (so the speaking indicator moves). The
// playback side is pulled at real time and discarded.
func NewToneDevice(hz float64) Device { return &toneDevice{hz: hz, stop: make(chan struct{})} }

func (d *toneDevice) Start(capture func([]int16), playback func([]int16)) error {
	go func() {
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		mic := make([]int16, frameSamples)
		out := make([]int16, frameSamples*playChannels)
		var n int
		for {
			select {
			case <-d.stop:
				return
			case <-t.C:
			}
			for i := range mic {
				ph := float64(n) / sampleRate
				amp := 0.0
				if int(ph)%2 == 0 { // 1 s on, 1 s off
					amp = 0.25
				}
				mic[i] = int16(amp * 32767 * math.Sin(2*math.Pi*d.hz*ph))
				n++
			}
			if capture != nil {
				capture(mic)
			}
			if playback != nil {
				playback(out)
			}
		}
	}()
	return nil
}

func (d *toneDevice) Close() { d.once.Do(func() { close(d.stop) }) }

// nullDevice discards playback at real time and captures silence.
func newNullDevice() Device { return &toneDevice{hz: 0, stop: make(chan struct{})} }

// playBuffer is the jitter/FIFO between the network decoder and the sound
// card callback.
type playBuffer struct {
	mu     sync.Mutex
	buf    []int16
	muted  bool
	primed bool
	// local is a sound mixed into your speakers only (the lounge music):
	// it never reaches the microphone or the huddle
	local     []int16
	localPos  int
	localLoop bool
	// sounds are the app's one-shot sounds on your speakers (Test
	// Speaker), each its own voice as each of Slack's sounds is its own
	// <audio> element (client-boot Ofe8: one cached element per URL), so
	// they play over the music and one played again starts over
	sounds map[string]*soundVoice
}

type soundVoice struct {
	pcm []int16
	pos int
}

func (p *playBuffer) push(pcm []int16) {
	p.mu.Lock()
	p.buf = append(p.buf, pcm...)
	if over := len(p.buf) - maxPlayBuffer; over > 0 {
		p.buf = append(p.buf[:0], p.buf[over:]...)
	}
	if len(p.buf) >= sampleRate*playChannels/25 { // 40 ms prebuffer
		p.primed = true
	}
	p.mu.Unlock()
}

func (p *playBuffer) pull(out []int16) {
	p.mu.Lock()
	n := 0
	if p.primed {
		n = copy(out, p.buf)
		p.buf = append(p.buf[:0], p.buf[n:]...)
		if len(p.buf) == 0 {
			p.primed = false
		}
	}
	muted := p.muted
	if muted {
		n = 0
	}
	for i := n; i < len(out); i++ {
		out[i] = 0
	}
	// the local sound plays even deafened (Slack's lounge music is its own
	// audio element, not the huddle's)
	for i := 0; i < len(out) && len(p.local) > 0; i++ {
		if p.localPos >= len(p.local) {
			if !p.localLoop {
				p.local = nil
				break
			}
			p.localPos = 0
		}
		v := int32(out[i]) + int32(p.local[p.localPos])
		out[i] = int16(min(max(v, -32768), 32767))
		p.localPos++
	}
	for name, v := range p.sounds {
		n := min(len(out), len(v.pcm)-v.pos)
		for i := 0; i < n; i++ {
			s := int32(out[i]) + int32(v.pcm[v.pos+i])
			out[i] = int16(min(max(s, -32768), 32767))
		}
		if v.pos += n; v.pos >= len(v.pcm) {
			delete(p.sounds, name)
		}
	}
	p.mu.Unlock()
}

// playSound starts name's sound (interleaved stereo, 48 kHz) on your
// speakers from its start, whatever it was doing (Ofe8's ZH:
// currentTime = 0, then play), beside the other sounds; nil stops it.
func (p *playBuffer) playSound(name string, pcm []int16) {
	p.mu.Lock()
	if len(pcm) == 0 {
		delete(p.sounds, name)
	} else {
		if p.sounds == nil {
			p.sounds = map[string]*soundVoice{}
		}
		p.sounds[name] = &soundVoice{pcm: pcm}
	}
	p.mu.Unlock()
}

func (p *playBuffer) soundPlaying(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sounds[name] != nil
}

// playLocal mixes pcm (interleaved stereo, 48 kHz) into the speakers,
// replacing whatever local sound played; nil stops it.
func (p *playBuffer) playLocal(pcm []int16, loop bool) {
	p.mu.Lock()
	p.local, p.localPos, p.localLoop = pcm, 0, loop
	p.mu.Unlock()
}

func (p *playBuffer) localPlaying() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.local) > 0
}

func (p *playBuffer) setMuted(m bool) {
	p.mu.Lock()
	p.muted = m
	p.mu.Unlock()
}

// micFramer cuts captured PCM into 20 ms frames.
type micFramer struct {
	mu   sync.Mutex
	buf  []int16
	out  chan []int16
	drop int
	w    micWatch
}

func newMicFramer() *micFramer { return &micFramer{out: make(chan []int16, 16)} }

func (m *micFramer) write(pcm []int16) {
	m.mu.Lock()
	m.note(pcm, time.Now())
	m.buf = append(m.buf, pcm...)
	for len(m.buf) >= frameSamples {
		f := make([]int16, frameSamples)
		copy(f, m.buf)
		m.buf = append(m.buf[:0], m.buf[frameSamples:]...)
		select {
		case m.out <- f:
		default:
			m.drop++
		}
	}
	m.mu.Unlock()
}

// level is the RMS of pcm on a 0..1 scale.
func level(pcm []int16) float64 {
	if len(pcm) == 0 {
		return 0
	}
	var s float64
	for _, v := range pcm {
		f := float64(v) / 32768
		s += f * f
	}
	return math.Sqrt(s / float64(len(pcm)))
}

// opusEnc and opusDec run every call into the transpiled libopus on the
// codec goroutine (codecstack.go): its C keeps Go stack addresses as
// uintptr, and on any other goroutine a stack that grows mid-call turns
// the frame into noise.

type opusEnc struct{ e *opus.Encoder }

func newOpusEnc() (enc *opusEnc, err error) {
	codecCall(func() {
		var e *opus.Encoder
		if e, err = opus.NewEncoder(sampleRate, 1, opus.ApplicationVoIP); err != nil {
			return
		}
		_ = e.SetBitrate(32000)
		_ = e.SetComplexity(5)
		enc = &opusEnc{e: e}
	})
	return enc, err
}

func (o *opusEnc) encode(pcm []int16, out []byte) (pkt []byte, err error) {
	// libopus's assertions abort (a Go panic in the transpiled build): drop
	// the frame and start a fresh encoder rather than take the app down
	defer func() {
		if r := recover(); r != nil {
			pkt, err = nil, fmt.Errorf("opus encoder: %v", r)
			if e, ferr := newOpusEnc(); ferr == nil {
				o.e = e.e // the old one may be mid-call state: leave it
			}
		}
	}()
	var n int
	codecCall(func() { n, err = o.e.Encode(pcm, frameSamples, out[:cap(out)]) })
	if err != nil {
		return nil, err
	}
	return out[:n], nil
}

type opusDec struct {
	d   *opus.Decoder
	pcm []int16
}

func newOpusDec() (dec *opusDec, err error) {
	codecCall(func() {
		var d *opus.Decoder
		if d, err = opus.NewDecoder(sampleRate, playChannels); err != nil {
			return
		}
		dec = &opusDec{d: d, pcm: make([]int16, 120*sampleRate/1000*playChannels)}
	})
	return dec, err
}

// decode returns interleaved stereo PCM (valid until the next call). A nil
// packet runs packet-loss concealment for one 20 ms frame.
func (o *opusDec) decode(pkt []byte) (pcm []int16, err error) {
	// a packet that trips libopus's assertions (a Go panic in the
	// transpiled build) is dropped, with a fresh decoder for the next one
	defer func() {
		if r := recover(); r != nil {
			opusAborts.Add(1)
			pcm, err = nil, fmt.Errorf("opus decoder: %v", r)
			if d, ferr := newOpusDec(); ferr == nil {
				o.d = d.d
			}
		}
	}()
	frame := len(o.pcm) / playChannels
	if pkt == nil {
		frame = frameSamples
	}
	var n int
	codecCall(func() { n, err = o.d.Decode(pkt, o.pcm, frame, false) })
	if err != nil {
		return nil, err
	}
	return o.pcm[:n*playChannels], nil
}

// AudioDevice is one microphone or output (the join preview's and
// Preferences' device pickers).
type AudioDevice struct {
	ID, Name string
	Default  bool
}

// listAudioDevices lists capture (true) or playback devices; nil without
// cgo (audio_malgo.go).
var listAudioDevices func(capture bool) ([]AudioDevice, error)

// ErrNoAudio: this build has no sound card support.
var ErrNoAudio = errors.New("huddle: this build has no audio support")

// AudioDevices lists the microphones (capture) or outputs.
func AudioDevices(capture bool) ([]AudioDevice, error) {
	if listAudioDevices == nil {
		return nil, ErrNoAudio
	}
	return listAudioDevices(capture)
}

var devSel struct {
	sync.Mutex
	mic, speaker string
}

// SelectAudioDevices picks the microphone and output that sessions and
// previews open from now on (AudioDevice.ID; "" is the system default).
func SelectAudioDevices(mic, speaker string) {
	devSel.Lock()
	devSel.mic, devSel.speaker = mic, speaker
	devSel.Unlock()
}

// SelectedAudioDevices reports them.
func SelectedAudioDevices() (mic, speaker string) {
	devSel.Lock()
	defer devSel.Unlock()
	return devSel.mic, devSel.speaker
}
