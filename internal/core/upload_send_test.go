package core

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"log"
	"mime"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/localimg"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

func init() {
	// Slack's waits are long (7.5 s first poll, 5 s degraded refresh):
	// the tests keep their order, not their length.
	UploadPollFirst, UploadPollMax, UploadDegradedRefresh = 20*time.Millisecond, 80*time.Millisecond, 100*time.Millisecond
}

// synthPNG is a synthetic w×h PNG (a gradient; no real content).
func synthPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			im.SetNRGBA(x, y, color.NRGBA{uint8(x * 255 / w), uint8(y * 255 / h), 160, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// docFile is the first file of a message's document, and whether a
// FileStatus line comes before it (and what it says).
func docFile(m *Message) (f *richtext.File, status string, textBefore bool) {
	for _, b := range m.Doc.Blocks {
		switch b.Kind {
		case richtext.FileStatus:
			if len(b.Spans) > 0 {
				status = b.Spans[0].Text
			}
		case richtext.FileBlock:
			return b.File, status, textBefore
		default:
			textBefore = true
		}
	}
	return nil, status, textBefore
}

// A screenshot pasted and sent at once, with no text (Karim's "sending an
// image by itself feels weird"), against fakeslack with the realtime
// socket up. Slack's sequence: the placeholder appears right away with
// the File's own bytes at .5 under "Waiting to upload…" / "Uploading…"
// (appendPlaceholderMessage, PendingFilesAtom); the upload resolves on
// file_created (UploadQueue PROCESSING → files.info); "Sending…" with the
// real file; only then files.share {files, channel, client_msg_id,
// resharing_aware, …} with no blocks and no comment (convertDeltaToBlocks
// gives nothing for an empty delta); the echo replaces the placeholder.
// The row never draws a FILE card and never has a text line above the
// image.
func TestImageOnlySendPlaceholder(t *testing.T) {
	a, fs, log := rtApp(t)
	fs.ProcessDelay = 400 * time.Millisecond
	ch := fs.ChannelIDs()[1]
	if _, err := a.History(context.Background(), ch, ""); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var share url.Values
	processedAtShare := false
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "files.share" {
			id := strings.Split(f.Get("files"), ",")[0]
			up, _ := fs.File(id)
			mu.Lock()
			share, processedAtShare = f, up.Processed
			mu.Unlock()
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })

	data := synthPNG(t, 640, 400)
	pf := NewPendingFile("image.png", "image.png", data)
	go func() {
		p, err := a.PrepareUpload(context.Background(), UploadFile{Name: "image.png", Title: "image.png", Data: data}, pf.Progress)
		pf.Finish(p, err)
	}()
	done := make(chan error, 1)
	go func() {
		_, err := a.Upload(context.Background(), UploadOpts{Channel: ch, Pending: []*PendingFile{pf}})
		done <- err
	}()

	var cid, local string
	log.wait(t, "the placeholder", func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "message" && ev.Channel == ch && ev.Msg != nil && ev.Msg.Pending {
				cid, local = ev.ClientMsgID, ev.TS
				return true
			}
		}
		return false
	})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	log.wait(t, "the echo replacing the placeholder", func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "sent" && ev.ReplacesTS == local {
				return true
			}
		}
		return false
	})

	var statuses []string
	sawLocal, sawReal := false, false
	var pendBox, realBox [2]int
	for _, ev := range log.all() {
		if ev.Msg == nil || ev.ClientMsgID != cid && ev.TS != local {
			continue
		}
		f, status, textBefore := docFile(ev.Msg)
		if f == nil {
			t.Fatalf("%s event without the file: %+v", ev.Type, ev.Msg.Doc.Blocks)
		}
		if !f.IsImage {
			t.Errorf("%s event drew a FILE card (%+v)", ev.Type, f)
		}
		if textBefore {
			t.Errorf("%s event has a line above the image: %+v", ev.Type, ev.Msg.Doc.Blocks)
		}
		if f.Pending {
			sawLocal = sawLocal || (f.Thumb != nil && localimg.Is(f.Thumb.URL))
			pendBox = [2]int{f.Thumb.W, f.Thumb.H}
		} else if f.Thumb != nil && strings.HasPrefix(f.Thumb.URL, fs.URL) {
			sawReal = true
			realBox = [2]int{f.Thumb.W, f.Thumb.H}
		}
		if ev.Type == "sent" && (ev.Msg.Pending || status != "") {
			t.Errorf("confirmed message still pending: %+v status %q", ev.Msg.Pending, status)
		}
		if status != "" && (len(statuses) == 0 || statuses[len(statuses)-1] != status) {
			statuses = append(statuses, status)
		}
	}
	if !sawLocal || !sawReal {
		t.Errorf("placeholder from the File's bytes %v, then the processed file %v", sawLocal, sawReal)
	}
	if pendBox != realBox || pendBox != [2]int{640, 400} {
		t.Errorf("image size %v while pending, %v once shared: the gallery box would jump", pendBox, realBox)
	}
	if len(statuses) < 2 || (statuses[0] != "Waiting to upload…" && statuses[0] != "Uploading…") ||
		statuses[len(statuses)-1] != "Sending…" {
		t.Errorf("meta line: %q, want Waiting to upload…/Uploading… then Sending…", statuses)
	}

	mu.Lock()
	defer mu.Unlock()
	if !processedAtShare {
		t.Error("files.share went out before Slack processed the upload (the echo would carry a stub)")
	}
	if share.Get("channel") != ch || share.Get("client_msg_id") != cid || share.Has("blocks") || share.Has("comment") ||
		share.Has("thread_ts") || share.Get("resharing_aware") != "true" || share.Get("skip_dlp_user_warning") != "false" ||
		share.Get("from_share_modal") != "false" {
		t.Errorf("files.share args: %v", share)
	}
	if n := fs.CallCount("files.getUploadURL"); n != 1 {
		t.Errorf("uploads = %d, want the one at attach", n)
	}
	if got, ok := a.S.Find(ch, local); ok {
		t.Errorf("placeholder still stored: %+v", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for localimg.Len() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := localimg.Len(); n != 0 {
		t.Errorf("%d preview(s) still held after the echo", n)
	}
}

// Every upload already processed at send: the placeholder carries the
// files themselves (appendPlaceholderMessage's files, no pendingFiles), so
// there's no meta line, and the echo changes nothing on screen.
func TestImageSendAllUploaded(t *testing.T) {
	a, fs, log := rtApp(t)
	ch := fs.ChannelIDs()[1]
	data := synthPNG(t, 300, 200)
	p, err := a.PrepareUpload(context.Background(), UploadFile{Name: "shot.png", Title: "shot.png", Data: data}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.File == nil || fileStub(p.File) || p.File.OriginalW != 300 {
		t.Fatalf("PrepareUpload didn't wait for processing: %+v", p.File)
	}
	if _, err := a.Upload(context.Background(), UploadOpts{Channel: ch, Prepared: []PreparedUpload{p}}); err != nil {
		t.Fatal(err)
	}
	var local string
	log.wait(t, "placeholder and echo", func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "message" && ev.Msg != nil && ev.Msg.Pending {
				local = ev.TS
			}
			if ev.Type == "sent" && local != "" && ev.ReplacesTS == local {
				return true
			}
		}
		return false
	})
	var thumbs []string
	for _, ev := range log.all() {
		if ev.Msg == nil || (ev.TS != local && ev.ReplacesTS != local) {
			continue
		}
		f, status, _ := docFile(ev.Msg)
		if f == nil || !f.IsImage || f.Pending || status != "" {
			t.Fatalf("%s: file %+v status %q", ev.Type, f, status)
		}
		thumbs = append(thumbs, f.Thumb.URL)
	}
	if len(thumbs) < 2 || thumbs[0] != thumbs[len(thumbs)-1] {
		t.Errorf("thumbs across the swap: %q (want the same image)", thumbs)
	}
}

// A failed share removes the placeholder (cleanUpPlaceholder) and drops
// its previews; Resend isn't offered for it.
func TestFileSendFailureRemovesPlaceholder(t *testing.T) {
	a, fs, log := rtApp(t)
	ch := fs.ChannelIDs()[1]
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "files.share" {
			return map[string]any{"ok": false, "error": "not_in_channel"}, true
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	_, err := a.Upload(context.Background(), UploadOpts{Channel: ch, Files: []UploadFile{{Name: "x.png", Data: synthPNG(t, 40, 30)}}})
	if err == nil {
		t.Fatal("share error swallowed")
	}
	var local, cid string
	for _, ev := range log.all() {
		if ev.Type == "message" && ev.Msg != nil && ev.Msg.Pending {
			local, cid = ev.TS, ev.ClientMsgID
		}
	}
	if local == "" {
		t.Fatal("no placeholder")
	}
	log.wait(t, "the placeholder removed", func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "delete" && ev.TS == local {
				return true
			}
		}
		return false
	})
	if _, ok := a.S.Find(ch, local); ok {
		t.Error("placeholder kept after a failed share")
	}
	if _, err := a.Resend(context.Background(), ch, cid); err == nil {
		t.Error("Resend offered for a file placeholder")
	}
	if n := localimg.Len(); n != 0 {
		t.Errorf("%d preview(s) held after the failure", n)
	}
}

// Without a realtime connection the upload is polled for
// (pollForFileProcessing) until files.info has the processed file.
func TestPrepareUploadPollsOffline(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	fs.ProcessDelay = 150 * time.Millisecond
	a := New(slack.New(fs.Creds()), store.New(""))
	a.ServeOffline()
	t0 := time.Now()
	p, err := a.PrepareUpload(context.Background(), UploadFile{Name: "p.png", Title: "p.png", Data: synthPNG(t, 50, 20)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(t0) < 150*time.Millisecond || p.File == nil || p.File.Mimetype != "image/png" || p.File.OriginalW != 50 {
		t.Errorf("after %s: %+v", time.Since(t0), p.File)
	}
	if n := fs.CallCount("files.info"); n < 2 {
		t.Errorf("files.info polls = %d", n)
	}
}

// The placeholder's meta line follows PendingFilesMetaTextWrapper.
func TestPlaceholderStatus(t *testing.T) {
	slot := func(pct int, done bool) *phSlot {
		return &phSlot{file: slack.File{UploadPercent: pct}, done: done}
	}
	for _, c := range []struct {
		started bool
		slots   []*phSlot
		want    string
	}{
		{false, []*phSlot{slot(0, true)}, ""},
		{true, []*phSlot{slot(0, false)}, "Waiting to upload…"},
		{true, []*phSlot{slot(40, false)}, "Uploading…"},
		{true, []*phSlot{slot(100, false)}, "Uploading…"},
		{true, []*phSlot{slot(0, true), slot(0, false)}, "Uploading…"},
		{true, []*phSlot{slot(0, true), slot(0, true)}, "Sending…"},
	} {
		ph := &filePlaceholder{started: c.started, slots: c.slots}
		if got := ph.statusLocked(); got != c.want {
			t.Errorf("%+v: %q, want %q", c, got, c.want)
		}
	}
}

// Sending text with an image through every way the upload can go wrong
// (fakeslack's faults: a slow POST, failing getUploadURL / POST /
// completeUpload / share, a share whose reply is lost, duplicated
// realtime events). Each ends in exactly one message carrying both the
// text and the image, or in a visible failure: Upload's error (the
// composer then shows FileUploadErrorDialog and puts the text and file
// back), the placeholder removed, nothing posted (never the text alone).
// The upload log tells which step failed and never names the file.
func TestImageSendFaults(t *testing.T) {
	cases := []struct {
		name    string
		method  string
		fault   fakeslack.Fault
		dup     bool
		wantErr bool
	}{
		{name: "slow upload", method: "upload", fault: fakeslack.Fault{Delay: 700 * time.Millisecond}},
		{name: "getUploadURL fails once (UploadQueue retries)", method: "files.getUploadURL", fault: fakeslack.Fault{Status: 503, Times: 1}},
		{name: "getUploadURL keeps failing", method: "files.getUploadURL", fault: fakeslack.Fault{Status: 500}, wantErr: true},
		{name: "POST dropped once", method: "upload", fault: fakeslack.Fault{HangUp: true, Times: 1}},
		{name: "POST keeps failing", method: "upload", fault: fakeslack.Fault{Status: 500}, wantErr: true},
		{name: "completeUpload API error", method: "files.completeUpload", fault: fakeslack.Fault{Error: "file_upload_failed"}, wantErr: true},
		{name: "share API error", method: "files.share", fault: fakeslack.Fault{Error: "internal_error"}, wantErr: true},
		{name: "share network drop", method: "files.share", fault: fakeslack.Fault{HangUp: true}, wantErr: true},
		{name: "share reply lost", method: "files.share", fault: fakeslack.Fault{HangUp: true, AfterHandle: true}},
		{name: "duplicate events", dup: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, fs, evlog := rtApp(t)
			ch := fs.ChannelIDs()[1]
			if _, err := a.History(context.Background(), ch, ""); err != nil {
				t.Fatal(err)
			}
			fs.DuplicateEvents = c.dup
			if c.method != "" {
				fs.SetFault(c.method, c.fault)
			}
			var logBuf bytes.Buffer
			log.SetOutput(&logBuf)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			const name = "secret-plan.png" // the log must never carry it
			data := synthPNG(t, 200, 120)
			pf := NewPendingFile(name, name, data)
			go func() {
				p, err := a.PrepareUpload(context.Background(), UploadFile{Name: name, Title: name, Data: data}, pf.Progress)
				pf.Finish(p, err)
			}()
			blocks := json.RawMessage(`[{"type":"rich_text","block_id":"b1","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"look at this"}]}]}]`)
			_, err := a.Upload(context.Background(), UploadOpts{Channel: ch, Comment: "look at this", Blocks: blocks, Pending: []*PendingFile{pf}})
			if (err != nil) != c.wantErr {
				t.Fatalf("Upload error %v, want error %v\nlog:\n%s", err, c.wantErr, logBuf.String())
			}
			evlog.wait(t, "the placeholder", func(evs []Event) bool {
				for _, ev := range evs {
					if ev.Type == "message" && ev.Msg != nil && ev.Msg.Pending {
						return true
					}
				}
				return false
			})
			var cid, local string
			for _, ev := range evlog.all() {
				if ev.Type == "message" && ev.Msg != nil && ev.Msg.Pending {
					cid, local = ev.ClientMsgID, ev.TS
					// one row: the text and the image together from the start
					f, _, textBefore := docFile(ev.Msg)
					if f == nil || !f.IsImage || !textBefore {
						t.Errorf("placeholder %+v: want the text and the image in one row", ev.Msg.Doc.Blocks)
					}
				}
			}
			if cid == "" {
				t.Fatal("no placeholder")
			}
			if n := fs.CallCount("chat.postMessage"); n != 0 {
				t.Errorf("chat.postMessage called %d times: the text went alone", n)
			}
			if c.wantErr {
				evlog.wait(t, "the placeholder removed", func(evs []Event) bool {
					for _, ev := range evs {
						if ev.Type == "delete" && ev.TS == local {
							return true
						}
					}
					return false
				})
				if len(fs.Shared()) != 0 {
					t.Errorf("shared after a failure: %+v", fs.Shared())
				}
				if !strings.Contains(logBuf.String(), "failed") {
					t.Errorf("the log doesn't say what failed:\n%s", logBuf.String())
				}
			} else {
				evlog.wait(t, "the message confirmed", func(evs []Event) bool {
					for _, ev := range evs {
						if ev.Type == "sent" && ev.ReplacesTS == local {
							return true
						}
					}
					return false
				})
				time.Sleep(200 * time.Millisecond) // late duplicates
				if n := len(fs.Shared()); n != 1 {
					t.Errorf("%d shares, want one", n)
				}
				n := 0
				for _, m := range a.S.Timeline(ch).Msgs {
					if m.ClientMsgID != cid {
						continue
					}
					n++
					v := a.message(ch, &m)
					f, _, textBefore := docFile(&v)
					if v.Pending || f == nil || !f.IsImage || f.Pending || !textBefore {
						t.Errorf("stored message %+v: want the confirmed text and image", v.Doc.Blocks)
					}
				}
				if n != 1 {
					t.Errorf("%d messages with the send's client_msg_id, want one", n)
				}
			}
			if strings.Contains(logBuf.String(), name) || strings.Contains(logBuf.String(), "look at this") {
				t.Errorf("the log names the file or the text:\n%s", logBuf.String())
			}
			deadline := time.Now().Add(2 * time.Second)
			for localimg.Len() != 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if localimg.Len() != 0 {
				t.Errorf("%d preview(s) left", localimg.Len())
			}
		})
	}
}

// The composer's upload gates (upload_gates.go), checked against Slack's
// selectors: rscm O over conversationsListPrefs and uu7O f. Synthetic
// conversations only.

// listPrefsCalls counts conversations.listPrefs by channel and checks
// each goes out as fetchAndUpsertConversationsListPrefs sends it.
func listPrefsCalls(t *testing.T, f *fakeSlack) func(ch string) int {
	t.Helper()
	var mu sync.Mutex
	n := map[string]int{}
	f.mu.Lock()
	f.hooks["conversations.listPrefs"] = func(v url.Values) {
		if v.Get("reason") != "client_redux_store" {
			t.Errorf("conversations.listPrefs %v: want reason client_redux_store", v)
		}
		mu.Lock()
		n[v.Get("channel")]++
		mu.Unlock()
	}
	f.mu.Unlock()
	return func(ch string) int {
		mu.Lock()
		defer mu.Unlock()
		return n[ch]
	}
}

// setListPrefs makes conversations.listPrefs answer prefs (JSON).
func setListPrefs(f *fakeSlack, body string) {
	f.mu.Lock()
	f.reply["conversations.listPrefs"] = body
	f.mu.Unlock()
}

// listPrefsSettled waits until ch's list prefs are fresh and no fetch runs.
func listPrefsSettled(t *testing.T, a *App, ch string) {
	t.Helper()
	st := a.listPrefs()
	dl := time.Now().Add(5 * time.Second)
	for {
		st.mu.Lock()
		done := st.fresh[ch] && !st.busy && len(st.pending) == 0
		st.mu.Unlock()
		if done {
			return
		}
		if time.Now().After(dl) {
			t.Fatalf("%s's list prefs never settled", ch)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func listPrefsFresh(a *App, ch string) bool {
	st := a.listPrefs()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.fresh[ch]
}

// rscm O: an externally shared conversation whose list prefs turn
// can_upload_files off. The read fetches the prefs once (maybeRefetch)
// and reads them after the answer; other conversations never ask.
// The composer reads the + button's gate on every frame (chromeState),
// in every Slack Connect conversation's composer, thread pane and Threads
// row: once the conversation's list prefs are fresh, a read allocates
// nothing, and nor does a conversation that isn't shared.
func TestSlackConnectGateAllocs(t *testing.T) {
	a, f := testApp(t)
	const shared, internal = "C0SHARED05", "C0INTERNA2"
	a.S.PutConv(slack.Conversation{ID: shared, Name: "partners-allocs", IsChannel: true, IsMember: true, IsExtShared: true})
	a.S.PutConv(slack.Conversation{ID: internal, Name: "internal-allocs", IsChannel: true, IsMember: true})
	setListPrefs(f, `{"ok":true,"prefs":{"can_upload_files":false}}`)
	a.SlackConnectFileSharingBlocked(shared)
	listPrefsSettled(t, a, shared)
	if !a.SlackConnectFileSharingBlocked(shared) {
		t.Fatal("can_upload_files false: not blocked")
	}
	if n := testing.AllocsPerRun(200, func() { a.SlackConnectFileSharingBlocked(shared) }); n != 0 {
		t.Errorf("a read of a Slack Connect conversation's gate allocated %v times, want none", n)
	}
	if n := testing.AllocsPerRun(200, func() { a.SlackConnectFileSharingBlocked(internal) }); n != 0 {
		t.Errorf("a read of a conversation that isn't shared allocated %v times, want none", n)
	}
}

// can_upload_files null reads as allowed, as Slack's `?? true` reads it
// (rscm O: !(Q(e, "can_upload_files", t) ?? !0)): a null pref is no pref,
// and only false (or 0, "") blocks.
func TestSlackConnectNullPrefAllowsUploads(t *testing.T) {
	a, f := testApp(t)
	const null, zero = "C0SHARED03", "C0SHARED04"
	for _, id := range []string{null, zero} {
		a.S.PutConv(slack.Conversation{ID: id, Name: "partners-" + id, IsChannel: true, IsMember: true, IsExtShared: true})
	}
	setListPrefs(f, `{"ok":true,"prefs":{"can_upload_files":null}}`)
	a.SlackConnectFileSharingBlocked(null)
	listPrefsSettled(t, a, null)
	if a.SlackConnectFileSharingBlocked(null) {
		t.Error("can_upload_files null: blocked, want allowed (?? true)")
	}
	setListPrefs(f, `{"ok":true,"prefs":{"can_upload_files":0}}`)
	a.SlackConnectFileSharingBlocked(zero)
	listPrefsSettled(t, a, zero)
	if !a.SlackConnectFileSharingBlocked(zero) {
		t.Error("can_upload_files 0: allowed, want blocked (falsy)")
	}
}

// Each upload goes up as Slack's client posts it: one FormData part named
// and typed as Chromium names and types the File (slack.FileType: its
// lists, and between them the OS's type, here a Mac's for .py and .mov and
// none for .ts or .go), application/octet-stream where none has a type. A snippet goes up as its Blob, which FormData names "blob", of its
// snippet type's type; a voice clip with the recorder's type (audio/mp4, not
// the audio/x-m4a its .m4a name gives); a File with a type of its own (a
// plugin's) with that type. The part's type is what the client controls,
// and Slack's server files the upload by it: an octet-stream part is
// Binary whatever its name. On α.143 Karim's "BlockKitSend (2).js" went up
// octet-stream and came back filetype binary, mimetype
// application/octet-stream, pretty_type Binary (2026-11-22).
func TestUploadTypesLikeSlack(t *testing.T) {
	mac := map[string]string{"py": "text/x-python-script", "mov": "video/quicktime"}
	defer slack.SetPlatformMimeTypes(func(ext string) (string, bool) { m, ok := mac[ext]; return m, ok })()
	a, fs, _ := rtApp(t)
	ctx := context.Background()
	files := map[string]*slack.File{}
	for _, c := range []struct {
		f              UploadFile
		partName, part string // the file part as Slack's client posts it
		snippet, sub   string // files.getUploadURL's snippet_type and subtype
	}{
		{f: UploadFile{Name: "BlockKitSend (2).js"}, partName: "BlockKitSend (2).js", part: "text/javascript"},
		{f: UploadFile{Name: "index.ts"}, partName: "index.ts", part: "application/octet-stream"},
		{f: UploadFile{Name: "main.go"}, partName: "main.go", part: "application/octet-stream"},
		{f: UploadFile{Name: "script.py"}, partName: "script.py", part: "text/x-python-script"},
		{f: UploadFile{Name: "walkthrough.mov"}, partName: "walkthrough.mov", part: "video/quicktime"},
		{f: UploadFile{Name: "data.json"}, partName: "data.json", part: "application/json"},
		{f: UploadFile{Name: "README.md"}, partName: "README.md", part: "text/markdown"},
		{f: UploadFile{Name: "notes.txt"}, partName: "notes.txt", part: "text/plain"},
		{f: UploadFile{Name: "table.csv"}, partName: "table.csv", part: "text/csv"},
		{f: UploadFile{Name: "page.html"}, partName: "page.html", part: "text/html"},
		{f: UploadFile{Name: "icon.svg"}, partName: "icon.svg", part: "image/svg+xml"},
		{f: UploadFile{Name: "bundle.zip"}, partName: "bundle.zip", part: "application/zip"},
		{f: UploadFile{Name: "report.pdf"}, partName: "report.pdf", part: "application/pdf"},
		{f: UploadFile{Name: "shot.png"}, partName: "shot.png", part: "image/png"},
		{f: UploadFile{Name: "clip.mp4"}, partName: "clip.mp4", part: "video/mp4"},
		{f: UploadFile{Name: "SCRIPT.JS"}, partName: "SCRIPT.JS", part: "text/javascript"},
		{f: UploadFile{Name: "README"}, partName: "README", part: "application/octet-stream"},
		{f: UploadFile{Name: "archive.tar.gz"}, partName: "archive.tar.gz", part: "application/gzip"},
		{f: snippetFile("lint.go", "go", "text/x-go", "package main\n"), partName: "blob", part: "text/x-go", snippet: "go"},
		{f: snippetFile("Untitled", "auto", "text/plain", "plain words\n"), partName: "blob", part: "text/plain", snippet: "auto"},
		{f: UploadFile{Name: "audio_message.m4a", Type: "audio/mp4", Subtype: "slack_audio"}, partName: "audio_message.m4a", part: "audio/mp4", sub: "slack_audio"},
		{f: UploadFile{Name: "export.dat", Type: "text/x-custom"}, partName: "export.dat", part: "text/x-custom"},
		{f: UploadFile{Name: "anon.txt", Type: "application/octet-stream"}, partName: "anon.txt", part: "application/octet-stream"},
	} {
		f, name := c.f, c.f.Name
		if f.Data == nil {
			f.Data = []byte("synthetic " + name + "\n")
			if name == "shot.png" {
				f.Data = synthPNG(t, 4, 4)
			}
		}
		f.Title = name
		p, err := a.PrepareUpload(ctx, f, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		up, ok := fs.File(p.ID)
		if !ok {
			t.Fatalf("%s: no upload %s in the fake", name, p.ID)
		}
		if up.PartName != c.partName || up.PartType != c.part {
			t.Errorf("%s: the file part %q went up typed %q; Slack's client posts %q typed %q", name, up.PartName, up.PartType, c.partName, c.part)
		}
		if mt, params, err := mime.ParseMediaType(up.PostType); err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
			t.Errorf("%s: the upload POST's Content-Type %q, want multipart/form-data with a boundary", name, up.PostType)
		}
		if got := up.URLArgs.Get("filename"); got != name {
			t.Errorf("%s: files.getUploadURL filename %q", name, got)
		}
		if got := up.URLArgs.Get("length"); got != strconv.Itoa(len(f.Data)) {
			t.Errorf("%s: files.getUploadURL length %q, want %d", name, got, len(f.Data))
		}
		if got, sub := up.URLArgs.Get("snippet_type"), up.URLArgs.Get("subtype"); got != c.snippet || sub != c.sub {
			t.Errorf("%s: files.getUploadURL snippet_type %q, subtype %q; want %q, %q", name, got, sub, c.snippet, c.sub)
		}
		var refs []struct{ ID, Title, Subtype string }
		if err := json.Unmarshal([]byte(up.CompleteArgs.Get("files")), &refs); err != nil || len(refs) != 1 || refs[0].ID != p.ID || refs[0].Subtype != c.sub {
			t.Errorf("%s: files.completeUpload files %q (%v), want this upload's id and subtype %q", name, up.CompleteArgs.Get("files"), err, c.sub)
		}
		files[name] = p.File
	}
	// and how the fake, filing an upload by its part as Slack's server
	// does, gives it back, and what the message draws for it: a JavaScript
	// file's code icon, not the Binary tile Karim saw
	for _, c := range []struct{ name, filetype, mimetype, pretty, icon string }{
		{"BlockKitSend (2).js", "javascript", "text/javascript", "JavaScript", "code"},
		{"SCRIPT.JS", "javascript", "text/javascript", "JavaScript", "code"},
		{"README.md", "markdown", "text/markdown", "Markdown (raw)", "code"},
		{"notes.txt", "text", "text/plain", "Plain Text", "text-snippet"},
		{"main.go", "binary", "application/octet-stream", "Binary", "binary"},
		{"README", "binary", "application/octet-stream", "Binary", "binary"},
		{"lint.go", "go", "text/x-go", "Go", "code"},
	} {
		f := files[c.name]
		if f == nil {
			t.Errorf("%s: no file object after processing", c.name)
			continue
		}
		if f.Filetype != c.filetype || f.Mimetype != c.mimetype || f.PrettyType != c.pretty {
			t.Errorf("%s: filed as %q, %q, %q; want %q, %q, %q", c.name, f.Filetype, f.Mimetype, f.PrettyType, c.filetype, c.mimetype, c.pretty)
		}
		if got := richtext.FileTypeIcon(f.Filetype, f.Mode, ""); got != c.icon {
			t.Errorf("%s: drawn with the %q icon, want %q", c.name, got, c.icon)
		}
	}
}

// UploadFile.FileType is the File's type as Slack's client holds it: its
// own (a clip's, a plugin File's), a snippet Blob's text/plain, else the
// type Chromium gives its name ("" where neither its lists nor, here, the
// OS have one).
func TestUploadFileType(t *testing.T) {
	defer slack.SetPlatformMimeTypes(nil)()
	for _, c := range []struct {
		f    UploadFile
		want string
	}{
		{UploadFile{Name: "a.js"}, "text/javascript"},
		{UploadFile{Name: "a.go"}, ""},
		{UploadFile{Name: "audio_message.m4a"}, "audio/x-m4a"},
		{UploadFile{Name: "audio_message.m4a", Type: "audio/mp4", Subtype: "slack_audio"}, "audio/mp4"},
		{UploadFile{Name: "lint.go", SnippetType: "go"}, "text/plain"},
		{UploadFile{Name: "lint.go", SnippetType: "go", Type: "text/x-go"}, "text/x-go"},
	} {
		if got := c.f.FileType(); got != c.want {
			t.Errorf("%+v: FileType() = %q, want %q", c.f, got, c.want)
		}
	}
}

// snippetFile is the snippet dialog's upload (composer's snippetUpload):
// content as a Blob of the snippet type's mime type.
func snippetFile(name, snippetType, mime, content string) UploadFile {
	return UploadFile{Name: name, Data: []byte(content), SnippetType: snippetType, Type: mime}
}

// Drafts carry their files: an uploaded (unshared) file's id goes in
// drafts.create/update file_ids, drafts.list describes it (files), DraftFor
// finds the draft for its conversation, and SendDraft shares the files with
// the draft's text and deletes the draft without deleting them. Synthetic
// files, internal/fakeslack.
func TestDraftFiles(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	ctx := context.Background()
	a := New(slack.New(fs.Creds()), store.New(""))
	ch := fs.ChannelIDs()[3]

	p, err := a.PrepareUpload(ctx, UploadFile{Name: "synthetic-plot.png", Title: "synthetic-plot.png", Data: []byte("\x89PNG synthetic")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	gen := a.DraftsGen()
	d, err := a.SaveDraft(ctx, DraftOpts{Channel: ch, FileIDs: []string{p.ID}})
	if err != nil {
		t.Fatal(err)
	}
	live := fs.LiveDrafts()
	if len(live) != 1 || len(live[0].FileIDs) != 1 || live[0].FileIDs[0] != p.ID || string(live[0].Blocks) != "[]" {
		t.Fatalf("server draft %+v, want file_ids [%s] and blocks []", live, p.ID)
	}
	if a.DraftsGen() == gen {
		t.Error("DraftsGen didn't move after SaveDraft")
	}
	got, ok := a.DraftFor(ch, "")
	if !ok || got.ID != d.ID || len(got.FileInfo) != 1 || got.FileInfo[0].Name != "synthetic-plot.png" || got.FileInfo[0].Thumb == "" {
		t.Fatalf("DraftFor = %+v, %v", got, ok)
	}
	if _, ok := a.DraftFor(ch, "1700000000.000100"); ok {
		t.Error("a channel draft matched a thread")
	}

	// text added; a fresh session (restart) lists it with the file
	if _, err := a.SaveDraft(ctx, DraftOpts{ID: d.ID, Channel: ch, Text: "synthetic plot attached", FileIDs: []string{p.ID}}); err != nil {
		t.Fatal(err)
	}
	b := New(slack.New(fs.Creds()), store.New(""))
	ds, err := b.Drafts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Text != "synthetic plot attached" || len(ds[0].FileInfo) != 1 || ds[0].FileInfo[0].ID != p.ID || ds[0].Files != 1 {
		t.Fatalf("drafts after restart: %+v", ds)
	}
	if got, ok := b.DraftFor(ch, ""); !ok || got.FileInfo[0].Name != "synthetic-plot.png" {
		t.Fatalf("restarted DraftFor = %+v, %v", got, ok)
	}

	// another device deletes it: the realtime event drops it
	raw, _ := json.Marshal(map[string]any{"type": "draft_delete", "draft_id": d.ID})
	b.Inject(slack.Event{Type: "draft_delete", Raw: raw})
	if _, ok := b.DraftFor(ch, ""); ok {
		t.Error("draft_delete didn't drop the draft")
	}

	// send from Drafts & sent: shared with the text, draft gone, file kept
	if _, err := a.SendDraft(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	sh := fs.Shared()
	if len(sh) != 1 || sh[0].Channel != ch || len(sh[0].IDs) != 1 || sh[0].IDs[0] != p.ID ||
		(sh[0].Comment != "synthetic plot attached" && !strings.Contains(string(sh[0].Blocks), "synthetic plot attached")) {
		t.Fatalf("shared %+v", sh)
	}
	if len(fs.LiveDrafts()) != 0 {
		t.Error("the sent draft is still live")
	}
	for _, dr := range fs.Drafts() {
		if dr.ID == d.ID && !dr.SkipFileDeletion {
			t.Error("drafts.delete without skip_file_deletion: the shared file would go")
		}
	}
	if f, _ := fs.File(p.ID); !f.Shared || f.Deleted {
		t.Errorf("file after send: %+v", f)
	}
	if _, ok := a.DraftFor(ch, ""); ok {
		t.Error("DraftFor still has the sent draft")
	}
}

func TestUpload(t *testing.T) {
	// Every whole percent an upload moves redraws its placeholder, so
	// PendingFilesSpinner's "Uploading… N%" follows percentComplete; it read
	// the first nonzero percent until the status line changed.
	t.Run("PlaceholderProgressFollowsPercent", func(t *testing.T) {
		pf := &PendingFile{total: 1000}
		ph := &filePlaceholder{started: true, slots: []*phSlot{{pf: pf}}}
		for _, c := range []struct {
			sent  int64
			moved bool
			pct   int
		}{
			{0, false, 0},   // nothing sent: as drawn
			{120, true, 12}, // "Waiting to upload…" becomes "Uploading…" at 12%
			{125, false, 12},
			{340, true, 34}, // the same status line, a new percent
			{990, true, 99},
		} {
			pf.mu.Lock()
			pf.sent = c.sent
			pf.mu.Unlock()
			if got := ph.takeProgress(); got != c.moved {
				t.Errorf("sent %d: takeProgress = %v, want %v", c.sent, got, c.moved)
			}
			if p := ph.slots[0].file.UploadPercent; p != c.pct {
				t.Errorf("sent %d: the placeholder shows %d%%, want %d%%", c.sent, p, c.pct)
			}
		}
	})

	t.Run("SlackConnectFileSharingBlockedLikeSlack", func(t *testing.T) {
		a, f := testApp(t)
		const shared, open, short, internal = "C0SHARED01", "C0SHARED02", "CSHORT", "C0INTERNAL"
		for _, c := range []slack.Conversation{
			{ID: shared, Name: "partners", IsChannel: true, IsMember: true, IsExtShared: true},
			{ID: open, Name: "partners-open", IsChannel: true, IsMember: true, IsExtShared: true},
			{ID: short, Name: "odd-id", IsChannel: true, IsMember: true, IsExtShared: true},
			{ID: internal, Name: "internal", IsChannel: true, IsMember: true},
		} {
			a.S.PutConv(c)
		}
		calls := listPrefsCalls(t, f)
		evs, stop := a.Subscribe()
		defer stop()

		// not shared (5DYq ju), or an id jh4t doesn't take: allowed, no read
		if a.SlackConnectFileSharingBlocked(internal) || a.SlackConnectFileSharingBlocked(short) || a.SlackConnectFileSharingBlocked("C0NOSUCH01") {
			t.Fatal("blocked without a Slack Connect conversation's prefs")
		}
		if calls(internal)+calls(short)+calls("C0NOSUCH01") != 0 {
			t.Fatal("conversations.listPrefs for a conversation the selector doesn't read")
		}

		// can_upload_files false: allowed until the answer, then blocked
		setListPrefs(f, `{"ok":true,"prefs":{"can_upload_files":false,"who_can_post":"type:admin"}}`)
		if a.SlackConnectFileSharingBlocked(shared) {
			t.Fatal("blocked before conversations.listPrefs answered (the store has no entry: ?? true)")
		}
		next(t, evs, "list_prefs")
		listPrefsSettled(t, a, shared)
		for range 3 {
			if !a.SlackConnectFileSharingBlocked(shared) {
				t.Fatal("can_upload_files false: not blocked")
			}
		}
		if n := calls(shared); n != 1 {
			t.Fatalf("conversations.listPrefs %d times for %s, want once (fresh after the answer, no maxAge)", n, shared)
		}

		// can_upload_files true, or missing: allowed
		setListPrefs(f, `{"ok":true,"prefs":{"can_upload_files":true}}`)
		a.SlackConnectFileSharingBlocked(open)
		listPrefsSettled(t, a, open)
		if a.SlackConnectFileSharingBlocked(open) {
			t.Error("can_upload_files true: blocked")
		}

		// channel_updated with connected_team_ids: stale, the next read asks
		// again and the old prefs count until the answer
		setListPrefs(f, `{"ok":true,"prefs":{}}`)
		a.handle(rtm("channel_updated", map[string]any{"channel": shared, "updates": map[string]any{"topic": map[string]any{"value": "x"}}}))
		if !listPrefsFresh(a, shared) {
			t.Fatal("a channel_updated without unlinked or connected_team_ids marked the prefs stale")
		}
		a.handle(rtm("channel_updated", map[string]any{"channel": shared, "updates": map[string]any{"connected_team_ids": []string{"T1", "T2"}}}))
		if listPrefsFresh(a, shared) {
			t.Fatal("channel_updated with connected_team_ids left the prefs fresh")
		}
		if !a.SlackConnectFileSharingBlocked(shared) {
			t.Error("the stale prefs stopped counting before the new answer")
		}
		listPrefsSettled(t, a, shared)
		if a.SlackConnectFileSharingBlocked(shared) || calls(shared) != 2 {
			t.Errorf("after the refetch (prefs without can_upload_files): blocked %v, %d calls; want allowed, 2",
				a.SlackConnectFileSharingBlocked(shared), calls(shared))
		}
		a.handle(rtm("channel_updated", map[string]any{"channel": shared, "updates": map[string]any{"unlinked": 1}}))
		if listPrefsFresh(a, shared) {
			t.Error("channel_updated with unlinked left the prefs fresh")
		}
		a.SlackConnectFileSharingBlocked(shared)
		listPrefsSettled(t, a, shared)

		// slack_connect_pref_changed: allow_sc_file_uploads and
		// external_awareness_context_bar mark every shared conversation stale
		a.handle(rtm("slack_connect_pref_changed", map[string]any{"pref_name": "shared_channel_invite_requested"}))
		if !listPrefsFresh(a, shared) || !listPrefsFresh(a, open) {
			t.Error("shared_channel_invite_requested marked prefs stale")
		}
		for _, p := range []string{"allow_sc_file_uploads", "external_awareness_context_bar"} {
			a.handle(rtm("slack_connect_pref_changed", map[string]any{"pref_name": p}))
			if listPrefsFresh(a, shared) || listPrefsFresh(a, open) {
				t.Errorf("slack_connect_pref_changed %s left a shared conversation's prefs fresh", p)
			}
			a.SlackConnectFileSharingBlocked(shared)
			a.SlackConnectFileSharingBlocked(open)
			listPrefsSettled(t, a, shared)
			listPrefsSettled(t, a, open)
		}

		// channel_deleted, and a slow reconnect (_maybeResetState: the
		// refetcher starts at count 1, the boot's connect)
		a.handle(rtm("channel_deleted", map[string]any{"channel": open}))
		if listPrefsFresh(a, open) {
			t.Error("channel_deleted left the prefs fresh")
		}
		before := calls(shared)
		a.socketConnected(false) // the first connect
		a.socketConnected(true)  // a fast reconnect
		a.SlackConnectFileSharingBlocked(shared)
		if listPrefsSettled(t, a, shared); calls(shared) != before {
			t.Error("the first connect or a fast reconnect fetched the prefs again")
		}
		a.socketConnected(false)
		a.SlackConnectFileSharingBlocked(shared)
		if listPrefsSettled(t, a, shared); calls(shared) != before+1 {
			t.Errorf("a slow reconnect: %d calls, want %d", calls(shared), before+1)
		}

		// a failed read stores nothing and still counts as fresh (the fetch's
		// catch, then _updateAfterRefetch)
		const failing = "C0SHARED03"
		a.S.PutConv(slack.Conversation{ID: failing, Name: "partners-3", IsChannel: true, IsMember: true, IsExtShared: true})
		setListPrefs(f, `{"ok":false,"error":"channel_not_found"}`)
		a.SlackConnectFileSharingBlocked(failing)
		listPrefsSettled(t, a, failing)
		if a.SlackConnectFileSharingBlocked(failing) || calls(failing) != 1 {
			t.Errorf("after a failed read: blocked %v, %d calls; want allowed, 1", a.SlackConnectFileSharingBlocked(failing), calls(failing))
		}
	})

	// uu7O f: external_huddles on, and the viewer is an external guest or the
	// conversation a huddle channel.
	t.Run("RestrictedExternalHuddleLikeSlack", func(t *testing.T) {
		a, _ := testApp(t)
		const huddleCh = "C0HUDDLE01"
		a.S.PutConv(slack.Conversation{ID: huddleCh, Name: "huddle", IsChannel: true, IsMember: true,
			Properties: json.RawMessage(`{"huddles":{"is_huddle_channel":true}}`)})
		a.SetExperimentGroup(ExpExternalHuddles, "")
		if a.RestrictedExternalHuddle(huddleCh) {
			t.Error("restricted without external_huddles")
		}
		a.SetExperimentGroup(ExpExternalHuddles, "on")
		if !a.RestrictedExternalHuddle(huddleCh) {
			t.Error("a huddle channel under external_huddles: not restricted")
		}
		if a.RestrictedExternalHuddle("C1") || a.RestrictedExternalHuddle("") {
			t.Error("restricted outside a huddle channel for a regular member")
		}
		for _, c := range []struct {
			typ  string
			want bool
		}{{"external_guest", true}, {"", false}, {"frontline_worker", false}} {
			a.S.PutUsers([]slack.User{{ID: "USELF", Name: "me", IsRestricted: true, RestrictedUserType: c.typ}})
			if got := a.RestrictedExternalHuddle("C1"); got != c.want {
				t.Errorf("a restricted viewer (%q) in C1: %v, want %v", c.typ, got, c.want)
			}
			if got := a.RestrictedExternalHuddle(""); got != c.want {
				t.Errorf("a restricted viewer (%q), no conversation: %v, want %v", c.typ, got, c.want)
			}
		}
		a.SetExperimentGroup(ExpExternalHuddles, "off")
		if a.RestrictedExternalHuddle("C1") || a.RestrictedExternalHuddle(huddleCh) {
			t.Error("restricted with external_huddles off")
		}
	})
}
