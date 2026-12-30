package huddle

import (
	"context"
	"encoding/json"
	"image"
	"net/url"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestSession(t *testing.T) {
	t.Run("PeerMessageRoundTrip", testPeerMessageRoundTrip)
	t.Run("DecodeFrames", testDecodeFrames)
	t.Run("Transcript", testTranscript)
	t.Run("YUV", testYUV)
	t.Run("ParticipantsJSON", testParticipantsJSON)
	t.Run("UserOfExternal", testUserOfExternal)
	t.Run("TwoDevices", testTwoDevices)
	t.Run("HandRaiseRoundTrip", testHandRaiseRoundTrip)
	t.Run("StickerTTL", testStickerTTL)
	t.Run("RoomBackground", testRoomBackground)
	t.Run("DMHuddleRing", testDMHuddleRing)
}

func testPeerMessageRoundTrip(t *testing.T) {
	ts := int64(1234)
	in := &PeerMessage{
		Reacji:           &Reacji{Emoji: "tada", Type: ReacjiStandard},
		Draw:             &Draw{Type: DrawNew, Segment: &Segment{A: Point{0.1, 0.2}, B: Point{0.3, 0.4}, C: Point{0.5, 0.6}, D: Point{0.7, 0.8}}, Hue: 200, ItemID: "att"},
		FromPeerIDString: "me",
		Capabilities:     &Capabilities{IsDrawEnabled: true},
		MuteRequest:      &MuteRequest{PeerID: "you"},
		AwarenessBroadcast: &Awareness{Channel: "C1", User: "U1",
			State: []AwarenessPayload{{FieldName: "a", FieldValue: "b", FieldTimestampMS: &ts}}},
		JukeboxRequest:      &JukeboxRequest{SongKey: "k", Stop: true},
		ContentShareDetails: &ContentShareDetails{SourceType: "desktop:screen", ItemID: "att"},
		TranscriptCatchUp:   &TranscriptCatchUp{Type: 3, Lines: []TranscriptLine{{UserID: "U1", Content: "hi", StartTimeMS: 5, EndTimeMS: 9}}, RequestID: "r"},
		KickNotification:    &KickNotification{KickedUserID: "U2"},
	}
	out, err := DecodePeerMessage(in.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		a, _ := json.Marshal(in)
		b, _ := json.Marshal(out)
		t.Fatalf("round trip:\n%s\n%s", a, b)
	}
	if out.Kind() != "jukeboxRequest" {
		t.Fatalf("kind %q", out.Kind())
	}
	neg := &PeerMessage{Draw: &Draw{Type: DrawChangeHue, Hue: -5}}
	if got, _ := DecodePeerMessage(neg.Encode()); got.Draw.Hue != -5 {
		t.Fatalf("negative hue: %d", got.Draw.Hue)
	}
}

func testDecodeFrames(t *testing.T) {
	b := buildFrame(ftJoinAck, func(w *pbw) {
		w.msg(5, func(w *pbw) {
			w.msg(1, func(w *pbw) {
				w.str(1, "user")
				w.str(2, "pass")
				w.uint(3, 300)
				w.str(4, "turn:a:3478?transport=udp")
				w.str(4, "turns:a:443?transport=tcp")
			})
		})
	})
	f, err := decodeFrame(b)
	if err != nil || f.Type != ftJoinAck || f.Turn == nil || f.Turn.Username != "user" || len(f.Turn.URIs) != 2 {
		t.Fatalf("join ack: %+v %v", f, err)
	}

	b = buildFrame(ftIndex, func(w *pbw) {
		w.msg(8, func(w *pbw) {
			w.msg(2, func(w *pbw) {
				w.uint(1, 7)
				w.uint(3, 1500)
				w.uint(6, 3)
				w.str(8, "att#content")
				w.uint(9, mediaVideo)
				w.str(10, "E1-R1-U9")
				w.uint(11, 1920)
				w.uint(12, 1080)
			})
			w.uint(4, 3)
		})
	})
	f, err = decodeFrame(b)
	if err != nil || f.Index == nil || len(f.Index.Sources) != 1 || f.Index.NumParticipants != 3 {
		t.Fatalf("index: %+v %v", f, err)
	}
	if s := f.Index.Sources[0]; s.StreamID != 7 || s.GroupID != 3 || s.AttendeeID != "att#content" || s.Width != 1920 || userOfExternal(s.ExternalUserID) != "U9" {
		t.Fatalf("source: %+v", s)
	}

	b = buildFrame(ftSubscribeAck, func(w *pbw) {
		w.msg(7, func(w *pbw) {
			w.str(3, "v=0\r\n")
			w.msg(4, func(w *pbw) {
				w.uint(1, 7)
				w.uint(2, 0xdeadbeef)
			})
		})
	})
	f, err = decodeFrame(b)
	if err != nil || f.SDPAnswer != "v=0\r\n" || len(f.Tracks) != 1 || f.Tracks[0].SSRC != 0xdeadbeef {
		t.Fatalf("suback: %+v %v", f, err)
	}

	pm := (&PeerMessage{Reacji: &Reacji{Emoji: "wave"}}).Encode()
	b = buildFrame(ftDataMessage, func(w *pbw) {
		w.msg(23, func(w *pbw) {
			w.msg(1, func(w *pbw) {
				w.str(1, TopicData)
				w.bytes(2, pm)
				w.str(4, "att")
			})
		})
	})
	f, err = decodeFrame(b)
	if err != nil || len(f.Data) != 1 || f.Data[0].SenderAttendee != "att" {
		t.Fatalf("data: %+v %v", f, err)
	}
	if m, _ := DecodePeerMessage(f.Data[0].Data); m.Reacji == nil || m.Reacji.Emoji != "wave" {
		t.Fatalf("data payload: %+v", m)
	}

	// what we send parses back
	if f, err := decodeFrame(encodePing(pingTypePong, 9)); err != nil || f.Type != ftPingPong || f.PingType != pingTypePong || f.PingID != 9 {
		t.Fatalf("ping: %+v %v", f, err)
	}
	if f, err := decodeFrame(encodeSubscribe(subscribeReq{SDP: "x", Receive: []uint32{0, 7}})); err != nil || f.Type != ftSubscribe {
		t.Fatalf("subscribe: %+v %v", f, err)
	}
}

func testTranscript(t *testing.T) {
	var w pbw
	w.msg(1, func(w *pbw) { // event
		w.msg(2, func(w *pbw) { // transcript
			w.msg(1, func(w *pbw) { // result
				w.msg(1, func(w *pbw) { // alternative
					w.msg(1, func(w *pbw) { w.str(3, "att") })
					w.str(2, "hello there")
				})
				w.boolean(4, true)
				w.str(5, "res1")
			})
		})
	})
	res, _ := decodeTranscript(w.b)
	if len(res) != 1 || res[0].Text != "hello there" || res[0].Speaker != "att" || !res[0].Partial || res[0].ResultID != "res1" {
		t.Fatalf("transcript: %+v", res)
	}
}

func testYUV(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 2))
	Y := []byte{235, 235, 16, 16, 235, 235, 16, 16}
	cb := []byte{128, 128}
	cr := []byte{128, 128}
	yuv420ToRGBA(img, Y, cb, cr, 4, 2, 0, 0, false)
	if img.Pix[0] < 254 || img.Pix[8] != 0 || img.Pix[3] != 255 {
		t.Fatalf("pix %v", img.Pix[:12])
	}
}

func TestOpus(t *testing.T) {
	enc, err := newOpusEnc()
	if err != nil {
		t.Fatal(err)
	}
	dec, err := newOpusDec()
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, frameSamples)
	for i := range pcm {
		pcm[i] = int16(8000 * ((i/50)%2*2 - 1))
	}
	var peak float64
	for i := 0; i < 10; i++ {
		pkt, err := enc.encode(pcm, make([]byte, 0, 1500))
		if err != nil || len(pkt) == 0 {
			t.Fatalf("encode: %v", err)
		}
		out, err := dec.decode(pkt)
		if err != nil || len(out) == 0 || len(out) > frameSamples*playChannels || len(out)%playChannels != 0 { // the first frame may be short
			t.Fatalf("decode: %d %v", len(out), err)
		}
		peak = max(peak, level(out))
	}
	if peak < 0.05 {
		t.Fatalf("decoded level %.3f", peak)
	}
	if out, err := dec.decode(nil); err != nil || len(out) != frameSamples*playChannels {
		t.Fatalf("plc: %d %v", len(out), err)
	}
}

func testParticipantsJSON(t *testing.T) {
	var p struct {
		P participants `json:"p"`
	}
	if err := json.Unmarshal([]byte(`{"p":[{"user_id":"U1"},{"id":"U2"}]}`), &p); err != nil || len(p.P) != 2 || p.P[1] != "U2" {
		t.Fatalf("%v %v", p.P, err)
	}
	if err := json.Unmarshal([]byte(`{"p":["U3"]}`), &p); err != nil || len(p.P) != 1 {
		t.Fatalf("%v %v", p.P, err)
	}
}

func testUserOfExternal(t *testing.T) {
	for in, want := range map[string]string{
		"E09V59WQY1E-R0CGNGYKT9N-U0CFFEW8VMK":                "U0CFFEW8VMK",
		"E09V59WQY1E-R0CGNGYKT9N-U0CFFEW8VMK-12566582084688": "U0CFFEW8VMK",
		"E1-R1-U9": "U9",
	} {
		if got := userOfExternal(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func testTwoDevices(t *testing.T) {
	s := &Session{o: Options{SelfID: "U1"}, people: map[string]*Participant{}, byAtt: map[string]string{}, join: &joinInfo{}}
	s.person("U1").AttendeeID = "a1"
	s.byAtt["a1"] = "U1"
	if k := s.keyFor("a2", "U1"); k != "U1/a2" || s.people[k].UserID != "U1" || s.people[k].Self {
		t.Fatalf("second device: %q %+v", k, s.people[k])
	}
	if k := s.keyFor("b1", "U2"); k != "U2" || s.userOf("b1") != "U2" {
		t.Fatalf("other user: %q", k)
	}
}

// Raise hand and the other stickers against the fake Chime: Slack's
// awareness sync (an AwarenessQuery on connect, a broadcast of your
// stickyEmoji per change, AwarenessClose on leaving) both ways.
func testHandRaiseRoundTrip(t *testing.T) {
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
	until := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s (fake saw %+v, state %+v)", what, fk.Awareness(), s.State().Participants)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	until("connected and asked", func() bool { return s.State().Phase == Connected && fk.Awareness().Queries >= 1 })

	sticker := func(st State, user string) string {
		for _, p := range st.Participants {
			if p.UserID == user {
				return p.Sticker
			}
		}
		return "?"
	}
	broadcast := func() (string, bool) {
		a := fk.Awareness().Last
		if a == nil || a.Channel != FakeRoomID || a.User != fakeSelf {
			return "", false
		}
		for _, e := range a.State {
			if e.FieldName == AwarenessSticky {
				return e.FieldValue, true
			}
		}
		return "", true
	}

	// raise: your tile, and a broadcast with stickyEmoji
	const hand = "raised_hand::skin-tone-3"
	if err := s.ToggleSticker(hand); err != nil {
		t.Fatal(err)
	}
	if got := sticker(s.State(), fakeSelf); got != hand || s.Sticker() != hand {
		t.Fatalf("your sticker %q", got)
	}
	until("the raise broadcast", func() bool { v, ok := broadcast(); return ok && v == hand })
	n := fk.Awareness().Broadcasts

	// lower: the same click again broadcasts no sticker
	if err := s.ToggleSticker(hand); err != nil {
		t.Fatal(err)
	}
	if got := sticker(s.State(), fakeSelf); got != "" {
		t.Fatalf("lowered: %q", got)
	}
	until("the lower broadcast", func() bool { v, ok := broadcast(); return ok && v == "" && fk.Awareness().Broadcasts > n })

	// the other person raises and lowers theirs
	until("the remote person", func() bool { return sticker(s.State(), fakeRemote) != "?" })
	if err := fk.RemoteSticker("raised_hand"); err != nil {
		t.Fatal(err)
	}
	until("their raised hand", func() bool { return sticker(s.State(), fakeRemote) == "raised_hand" })
	if err := fk.RemoteSticker("coffee"); err != nil {
		t.Fatal(err)
	}
	until("their Be right back", func() bool { return sticker(s.State(), fakeRemote) == "coffee" })
	if err := fk.RemoteSticker(""); err != nil {
		t.Fatal(err)
	}
	until("their sticker off", func() bool { return sticker(s.State(), fakeRemote) == "" })

	s.Leave()
	if c := fk.Awareness().Closes; c != 1 {
		t.Errorf("AwarenessClose on leaving: %d", c)
	}
}

// Someone else's sticker lapses 60 s after their last broadcast; yours
// stays.
func testStickerTTL(t *testing.T) {
	now := time.Now()
	p := Participant{UserID: "U1", Sticker: "raised_hand", StickerAt: now.Add(-59 * time.Second)}
	if stickerAt(p, now) != "raised_hand" {
		t.Fatal("expired early")
	}
	p.StickerAt = now.Add(-61 * time.Second)
	if stickerAt(p, now) != "" {
		t.Fatal("didn't expire")
	}
	p.Self = true
	if stickerAt(p, now) != "raised_hand" {
		t.Fatal("yours expired")
	}

	// the awareness messages survive the wire
	m := &PeerMessage{AwarenessBroadcast: &Awareness{Channel: FakeRoomID, User: "U1",
		State: []AwarenessPayload{{FieldName: AwarenessSticky, FieldValue: "raised_hand::skin-tone-2"}}}}
	got, err := DecodePeerMessage(m.Encode())
	if err != nil || got.AwarenessBroadcast == nil || got.AwarenessBroadcast.User != "U1" ||
		len(got.AwarenessBroadcast.State) != 1 || got.AwarenessBroadcast.State[0].FieldValue != "raised_hand::skin-tone-2" {
		t.Fatalf("decoded %+v (%v)", got.AwarenessBroadcast, err)
	}
}

// The huddle's theme: rooms.join's background_id, then the room updates
// (HtDl's updateHuddle: a room with its channels and thread root sets it
// as it stands, so an update without background_id takes it off). Fake
// Chime only.
func testRoomBackground(t *testing.T) {
	clip, err := os.ReadFile("testdata/testsrc-320x180.h264")
	if err != nil {
		t.Fatal(err)
	}
	fk := NewFake(clip, t.Errorf)
	t.Cleanup(fk.Close)
	fk.SetBackground("ARIZONA")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Join(ctx, Options{Client: fk.Caller(), SelfID: fakeSelf, Logf: t.Logf, Device: NewToneDevice(440)}, "C0TEST")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Leave)
	if got := s.State().Background; got != "ARIZONA" {
		t.Fatalf("theme %q after rooms.join, want ARIZONA", got)
	}
	s.HandleRoomEvent("sh_room_update", FakeBackgroundUpdate("C0TEST", "GRADIENT_03"))
	if got := s.State().Background; got != "GRADIENT_03" {
		t.Fatalf("theme %q after the update, want GRADIENT_03", got)
	}
	// a ring update (no thread root) says nothing about the theme
	s.HandleRoomEvent("sh_room_update", FakeRingUpdate("C0TEST", "U0OTHER", "pending"))
	if got := s.State().Background; got != "GRADIENT_03" {
		t.Fatalf("theme %q after a ring update, want it kept", got)
	}
	s.HandleRoomEvent("sh_room_update", FakeBackgroundUpdate("C0TEST", ""))
	if got := s.State().Background; got != "" {
		t.Fatalf("theme %q after it was taken off", got)
	}
}

// A 1:1 huddle: Slack's client starts it with rooms.join in the DM and
// nothing else (joinRoom: channel_id, regions, multidevice). The ringing
// is the server's: it sends the callee huddle_invite and tells the
// caller through the room's last_invite_status_by_user, which the
// session turns into State.Invites (Slack's pending tiles).
func testDMHuddleRing(t *testing.T) {
	clip, err := os.ReadFile("testdata/testsrc-320x180.h264")
	if err != nil {
		t.Fatal(err)
	}
	fk := NewFake(clip, t.Errorf)
	defer fk.Close()
	const dm, callee = "D0FAKEDM01", "U0CALLEE01"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Join(ctx, Options{Client: fk.Caller(), SelfID: fakeSelf, Device: NewToneDevice(440), Logf: t.Logf}, dm)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Leave()

	calls := fk.Calls()
	if len(calls) != 1 || calls[0].Method != "rooms.join" {
		t.Fatalf("Slack calls for a DM huddle: %+v (want rooms.join only)", calls)
	}
	want := url.Values{"channel_id": {dm}, "regions": {"us-east-2"}, "multidevice": {"false"}}
	if !reflect.DeepEqual(calls[0].Params, want) {
		t.Fatalf("rooms.join %v, want %v", calls[0].Params, want)
	}
	if got := s.join.Participants; !reflect.DeepEqual(got, []string{fakeSelf}) || len(s.State().Invites) != 0 {
		t.Fatalf("a new DM huddle: participants %v, invites %+v", got, s.State().Invites)
	}

	ring := func(status string) []Invite {
		s.HandleRoomEvent("sh_room_update", FakeRingUpdate(dm, callee, status))
		return s.State().Invites
	}
	if got := ring("pending"); !reflect.DeepEqual(got, []Invite{{UserID: callee, Status: "pending"}}) {
		t.Fatalf("ringing: %+v", got)
	}
	if got := ring("joining_soon"); !reflect.DeepEqual(got, []Invite{{UserID: callee, Status: "joining_soon"}}) {
		t.Fatalf("joining soon: %+v", got)
	}
	if got := ring("declined"); !reflect.DeepEqual(got, []Invite{{UserID: callee, Status: "declined"}}) {
		t.Fatalf("declined: %+v", got)
	}
	if got := ring("missed"); len(got) != 0 {
		t.Fatalf("missed still shows: %+v", got)
	}

	// they pick up: the invite goes, they're a participant
	ring("pending")
	raw, _ := json.Marshal(map[string]any{"type": "sh_room_join", "user": callee, "room": map[string]any{"id": FakeRoomID}})
	s.HandleRoomEvent("sh_room_join", raw)
	st := s.State()
	if len(st.Invites) != 0 {
		t.Fatalf("invite after joining: %+v", st.Invites)
	}
	found := false
	for _, p := range st.Participants {
		found = found || p.UserID == callee
	}
	if !found {
		t.Fatalf("callee not a participant: %+v", st.Participants)
	}

	// the room's pending_invitees (a list or an object) count as pending
	r := roomJSON{PendingInvitees: json.RawMessage(`["U1"]`)}
	if got := r.invites(); !reflect.DeepEqual(got, map[string]string{"U1": "pending"}) {
		t.Fatalf("pending_invitees list: %v", got)
	}
	r = roomJSON{PendingInvitees: json.RawMessage(`{"U2":true}`), LastInviteStatus: map[string]string{"U3": "declined"}}
	if got := r.invites(); !reflect.DeepEqual(got, map[string]string{"U2": "pending", "U3": "declined"}) {
		t.Fatalf("pending_invitees object: %v", got)
	}
	if (roomJSON{}).invites() != nil {
		t.Fatal("no invite fields: not nil")
	}
}
