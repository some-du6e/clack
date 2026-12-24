package huddleui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hajimehoshi/go-mp3"

	"github.com/some-du6e/clack/internal/huddle"
	"github.com/some-du6e/clack/internal/slack/tlsfp"
	"github.com/some-du6e/clack/internal/taut"
)

// The invite sound. Slack's playHuddleInviteSound (client-boot ws4B) plays
// the file the huddle_invite_sound_v2 pref names, once (no loop), on the
// default output, unless the mute_huddle_sounds pref is on
// (canPlayHuddleSound) or you're in Do Not Disturb; an unset pref or
// "none" is silence. The names are Slack's notification sounds (rpMl's $O
// and N7); the files are its public CDN assets (BLe4), fetched without
// any cookie and cached under the user cache directory.

// slackSoundCDN is the build's asset path (webpack's publicPath).
const slackSoundCDN = "https://a.slack-edge.com/bv1-13-br/"

// slackSounds maps a sound pref value to its CDN file (BLe4).
var slackSounds = map[string]string{
	"b2.mp3":                         "b2-5fd58e3.mp3",                         // Ding
	"animal_stick.mp3":               "animal_stick-caaec1f.mp3",               // Boing
	"been_tree.mp3":                  "been_tree-6428cfb.mp3",                  // Drop
	"complete_quest_requirement.mp3": "complete_quest_requirement-74d22f6.mp3", // Ta-da
	"confirm_delivery.mp3":           "confirm_delivery-7da5529.mp3",           // Plink
	"flitterbug.mp3":                 "flitterbug-a658890.mp3",                 // Wow
	"here_you_go_lighter.mp3":        "here_you_go_lighter-313ec4e.mp3",        // Here you go
	"hi_flowers_hit.mp3":             "hi_flowers_hit-8fa995c.mp3",             // Hi
	"knock_brush.mp3":                "knock_brush-ac2b6e8.mp3",                // Knock Brush
	"save_and_checkout.mp3":          "save_and_checkout-3792bb8.mp3",          // Whoa!
	"item_pickup.mp3":                "item_pickup-b0e3113.mp3",                // Yoink
	"hummus.mp3":                     "hummus-2e2613c.mp3",                     // Hummus
	"boop.mp3":                       "boop-0ccd0e9.mp3",                       // Boop
	"boop_remix.mp3":                 "boop_remix-fbf4aad.mp3",                 // Boop Plus
}

// Sound is one of Slack's notification sounds: its pref value and label.
type Sound struct{ Value, Label string }

// MessageSounds are the Notifications page's "Notification sound
// (messages)" options in Slack's order: None, then rpMl's $O (the
// desktop_sound / priority_desktop_sound select).
var MessageSounds = []Sound{
	{"none", "None"}, {"b2.mp3", "Ding"}, {"animal_stick.mp3", "Boing"}, {"been_tree.mp3", "Drop"},
	{"complete_quest_requirement.mp3", "Ta-da"}, {"confirm_delivery.mp3", "Plink"}, {"flitterbug.mp3", "Wow"},
	{"here_you_go_lighter.mp3", "Here you go"}, {"hi_flowers_hit.mp3", "Hi"}, {"knock_brush.mp3", "Knock Brush"},
	{"save_and_checkout.mp3", "Whoa!"}, {"item_pickup.mp3", "Yoink"}, {"hummus.mp3", "Hummus"}, {"boop.mp3", "Boop"},
}

// HuddleSounds are "Notification sound (huddles)": the message sounds
// and N7's Boop Plus (huddle_invite_sound_v2).
var HuddleSounds = append(append([]Sound(nil), MessageSounds...), Sound{"boop_remix.mp3", "Boop Plus"})

// SoundLabel is Slack's label for a sound pref value ("" for one it
// doesn't ship).
func SoundLabel(v string) string {
	for _, s := range HuddleSounds {
		if s.Value == v {
			return s.Label
		}
	}
	return ""
}

// SoundURL is the CDN URL of one of Slack's sounds by its pref value
// ("knock_brush.mp3" → .../knock_brush-ac2b6e8.mp3), the url Slack's sound
// playback (Ofe8 play) is handed; "" for "none" and names Slack doesn't
// ship.
func SoundURL(file string) string {
	if cdn, ok := slackSounds[file]; ok {
		return slackSoundCDN + cdn
	}
	return ""
}

// SoundBytes is the file behind one of Slack's CDN sound URLs (what
// SoundURL makes, or another sound of the build's by its hashed name), from
// Clack's cache or the CDN without a cookie; ok is false for any other URL.
func SoundBytes(url string) ([]byte, bool) {
	file, ok := strings.CutPrefix(url, slackSoundCDN)
	if !ok || strings.ContainsAny(file, "?#") {
		return nil, false
	}
	b, err := soundBytes(file)
	return b, err == nil
}

// Hooked is the pref value ("knock_brush.mp3") of the Slack sound behind
// one of Slack's CDN sound URLs when PlayHook (tests) is set: a page
// element playing it (Slack's sound playback on the plugins' page) hands
// the hook each sound it plays, as Clack's own path does. ok is false
// without the hook or for any other URL.
func Hooked(url string) (pref string, ok bool) {
	if PlayHook == nil {
		return "", false
	}
	return SoundPref(url)
}

// SoundPref is the pref value ("knock_brush.mp3") of the Slack sound
// behind one of Slack's CDN sound URLs (SoundURL's); ok is false for any
// other URL.
func SoundPref(url string) (pref string, ok bool) {
	for pref, cdn := range slackSounds {
		if url == slackSoundCDN+cdn {
			return pref, true
		}
	}
	return "", false
}

// PlayHook, when set (tests), gets every sound PlaySlackSound would play
// instead of the speakers.
var PlayHook func(file string)

// PlaySlackSound plays one of Slack's sounds once (a pref value like
// "knock_brush.mp3"), the way Slack's sound playback (3kvt play) does for
// a notification or a preview in Preferences. "none", "" and unknown
// names are silence. Any goroutine; returns at once.
func PlaySlackSound(file string) {
	cdn, ok := slackSounds[file]
	if !ok {
		return
	}
	if h := PlayHook; h != nil {
		h(file)
		return
	}
	go func() {
		pcm, err := loadSound(cdn)
		if err != nil {
			log.Printf("sound %s: %v", file, err)
			return
		}
		if err := huddle.PlaySound(pcm, nil, log.Printf); err != nil {
			log.Printf("sound %s: %v", file, err)
		}
	}()
}

// PlayCDNSound plays one of Slack's CDN sounds once by its file name (the
// clip recorder's "pop_v2-86c5be3.mp3", cfKp uY), as Ofe8's play does:
// the default output, no loop. PlayHook gets it instead when set. Any
// goroutine; returns at once.
func PlayCDNSound(cdn string) {
	if h := PlayHook; h != nil {
		h(cdn)
		return
	}
	go func() {
		pcm, err := loadSound(cdn)
		if err != nil {
			log.Printf("sound %s: %v", cdn, err)
			return
		}
		if err := huddle.PlaySound(pcm, nil, log.Printf); err != nil {
			log.Printf("sound %s: %v", cdn, err)
		}
	}()
}

type ringState struct {
	mu   sync.Mutex
	stop chan struct{}
	// page is the sound playing on the plugins' page, and on its runtime
	page string
	on   *taut.Taut
}

// InviteSound is the file an invite would ring with now ("" = silent):
// huddle_invite_sound_v2, unless mute_huddle_sounds.
func (c *Controller) InviteSound() string {
	app := c.h.Core()
	if app == nil || app.PrefBool("mute_huddle_sounds", false) {
		return ""
	}
	f := app.PrefString("huddle_invite_sound_v2")
	if f == "none" {
		return ""
	}
	return f
}

// ringInvite plays the invite sound once, through Slack's
// playHuddleInviteSound thunk, so plugins may drop or silence it. Slack
// passes it nothing; Clack names the invite, so a rule about its
// conversation reaches the ring too. Callers checked DND and that you're
// not in a huddle.
func (c *Controller) ringInvite(inv *incoming) {
	file := c.InviteSound()
	if file == "" {
		return
	}
	stop := make(chan struct{})
	c.ring.mu.Lock()
	c.stopRingLocked()
	c.ring.stop = stop
	c.ring.mu.Unlock()
	tt := c.taut()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	args := map[string]any{"channelId": inv.Channel, "userId": inv.Sender, "callId": inv.Call}
	_, err := taut.Dispatch(ctx, tt, "playHuddleInviteSound", args, func(_ context.Context, out map[string]any) (any, error) {
		if silent, _ := out["silent"].(bool); !silent {
			c.playRing(tt, file, stop)
		}
		return nil, nil
	})
	if err != nil {
		log.Printf("huddle: playHuddleInviteSound: %v", err)
	}
}

// playRing plays file until stop closes: on the plugins' page while they
// run, where a plugin may swap the sound (CustomSounds), else natively.
func (c *Controller) playRing(tt *taut.Taut, file string, stop chan struct{}) {
	c.ring.mu.Lock()
	defer c.ring.mu.Unlock()
	if c.ring.stop != stop {
		return // answered or replaced meanwhile
	}
	if c.Ring != nil {
		c.Ring(file)
		return
	}
	cdn, ok := slackSounds[file]
	if !ok {
		return
	}
	if url := SoundURL(file); tt != nil && tt.PlaySound(url) {
		c.ring.page, c.ring.on = url, tt
		return
	}
	go func() {
		pcm, err := loadSound(cdn)
		if err != nil {
			log.Printf("huddle: invite sound %s: %v", file, err)
			return
		}
		select {
		case <-stop:
			return
		default:
		}
		if err := huddle.PlaySound(pcm, stop, log.Printf); err != nil {
			log.Printf("huddle: invite sound: %v", err)
		}
	}()
}

// stopRing stops the invite sound (respondToHuddleInvite and a cleared
// invite stop it).
func (c *Controller) stopRing() {
	c.ring.mu.Lock()
	c.stopRingLocked()
	c.ring.mu.Unlock()
}

func (c *Controller) stopRingLocked() {
	if c.ring.stop != nil {
		close(c.ring.stop)
		c.ring.stop = nil
	}
	if c.ring.page != "" {
		c.ring.on.StopSound(c.ring.page)
		c.ring.page, c.ring.on = "", nil
	}
}

var sounds struct {
	mu  sync.Mutex
	pcm map[string][]int16
}

// loadSound returns a CDN sound as 48 kHz stereo PCM (memory, then disk,
// then the CDN).
func loadSound(file string) ([]int16, error) {
	sounds.mu.Lock()
	if p, ok := sounds.pcm[file]; ok {
		sounds.mu.Unlock()
		return p, nil
	}
	sounds.mu.Unlock()
	b, err := soundBytes(file)
	if err != nil {
		return nil, err
	}
	pcm, err := decodeMP3(b)
	if err != nil {
		return nil, err
	}
	sounds.mu.Lock()
	if sounds.pcm == nil {
		sounds.pcm = map[string][]int16{}
	}
	sounds.pcm[file] = pcm
	sounds.mu.Unlock()
	return pcm, nil
}

func soundBytes(file string) ([]byte, error) {
	if strings.ContainsAny(file, `/\`) || !strings.HasSuffix(file, ".mp3") {
		return nil, errors.New("bad sound name")
	}
	var path string
	if dir, err := os.UserCacheDir(); err == nil {
		path = filepath.Join(dir, "clack", "sounds", file)
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return b, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, slackSoundCDN+file, nil)
	if err != nil {
		return nil, err
	}
	res, err := tlsfp.Client.Do(req) // a public asset: no cookie, no token; Slack's ClientHello for its CDN
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("CDN: " + res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if path != "" && os.MkdirAll(filepath.Dir(path), 0o755) == nil {
		tmp := path + ".part"
		if os.WriteFile(tmp, b, 0o644) == nil {
			_ = os.Rename(tmp, path)
		}
	}
	return b, nil
}

// decodeMP3 decodes to 48 kHz interleaved stereo.
func decodeMP3(b []byte) ([]int16, error) {
	d, err := mp3.NewDecoder(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(d) // 16-bit little-endian stereo
	if err != nil && len(raw) == 0 {
		return nil, err
	}
	pcm := make([]int16, len(raw)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(raw[2*i:]))
	}
	return huddle.ResampleStereo(pcm, d.SampleRate()), nil
}
