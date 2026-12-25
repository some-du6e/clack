package core

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// A pasted screenshot's message event often beats Slack's processing of
// the upload: its file has a name and url_private but no mimetype,
// filetype or thumbs (media_display_type "unknown"), which draws as a
// generic "FILE image.png" card. Core completes such files with
// files.info, refetches them on file_change (Slack's filesChanged) and
// doesn't let a message_changed copy put the stub back.

const stubFile = "F0STUBIMG01"

// unprocessed is the file object of an upload Slack hasn't processed.
func unprocessed() map[string]any {
	return map[string]any{"id": stubFile, "created": 1794242958, "timestamp": 1794242958, "name": "image.png", "title": "image.png",
		"mimetype": "", "filetype": "", "pretty_type": "", "user": "U0FAKE00001", "editable": false, "size": 0, "mode": "hosted",
		"is_external": false, "external_type": "", "is_public": true, "public_url_shared": false, "display_as_bot": false,
		"url_private":          "https://files.slack.com/files-pri/T0FAKE-" + stubFile + "/image.png",
		"url_private_download": "https://files.slack.com/files-pri/T0FAKE-" + stubFile + "/download/image.png",
		"media_display_type":   "unknown", "permalink": "https://fake.slack.com/files/U0FAKE00001/" + stubFile + "/image.png",
		"has_rich_preview": false, "file_access": "visible"}
}

// processedImage is the same file once Slack is done: a 223px paste with
// thumbs up to thumb_360 only.
func processedImage() map[string]any {
	f := unprocessed()
	th := func(n string) string {
		return "https://files.slack.com/files-tmb/T0FAKE-" + stubFile + "-x/image_" + n + ".png"
	}
	for k, v := range map[string]any{"mimetype": "image/png", "filetype": "png", "pretty_type": "PNG", "size": 21403,
		"media_display_type": "unknown", "is_modified_by_ai": false, "original_w": 223, "original_h": 150,
		"thumb_64": th("64"), "thumb_80": th("80"), "thumb_160": th("160"), "thumb_360": th("360"), "thumb_360_w": 223, "thumb_360_h": 150,
		"thumb_tiny": "AwAeADDS"} {
		f[k] = v
	}
	return f
}

// stubApp is rtApp with files.info answering the stub until processed.
func stubApp(t *testing.T) (*App, func(ev map[string]any), *atomic.Bool, *atomic.Int32, *eventLog, string) {
	t.Helper()
	a, fs, log := rtApp(t)
	ch := fs.ChannelIDs()[1]
	if _, err := a.History(context.Background(), ch, ""); err != nil {
		t.Fatal(err)
	}
	var done atomic.Bool
	var infos atomic.Int32
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "files.info" || f.Get("file") != stubFile {
			return nil, false
		}
		infos.Add(1)
		file := unprocessed()
		if done.Load() {
			file = processedImage()
		}
		return map[string]any{"ok": true, "file": file}, true
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	push := func(ev map[string]any) { fs.Push(ev) }
	return a, push, &done, &infos, log, ch
}

func stubMessage(ch, ts string) map[string]any {
	return map[string]any{"type": "message", "subtype": "file_share", "channel": ch, "ts": ts, "event_ts": ts, "user": "U0FAKE00001",
		"text": "this too", "upload": true, "files": []any{unprocessed()}}
}

// fileIn is the file block of ch/ts as the views get it.
func fileIn(a *App, ch, ts string) *richtext.File {
	m, ok := a.S.Find(ch, ts)
	if !ok {
		return nil
	}
	v := a.MessageFromSlack(ch, &m)
	for _, b := range v.Doc.Blocks {
		if b.Kind == richtext.FileBlock {
			return b.File
		}
	}
	return nil
}

func waitImage(t *testing.T, a *App, log *eventLog, ch, ts, what string) {
	t.Helper()
	log.wait(t, what, func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "update" && ev.TS == ts && ev.Msg != nil {
				for _, b := range ev.Msg.Doc.Blocks {
					if b.Kind == richtext.FileBlock && b.File != nil && b.File.IsImage && b.File.Thumb != nil {
						return true
					}
				}
			}
		}
		return false
	})
	if f := fileIn(a, ch, ts); f == nil || !f.IsImage || f.Thumb == nil || f.Type != "png" {
		t.Fatalf("stored file %+v isn't the processed image", f)
	}
}

var fillDelaysMu sync.Mutex

func shortFill(t *testing.T, d ...time.Duration) {
	fillDelaysMu.Lock()
	prev := fileFillDelays
	fileFillDelays = d
	t.Cleanup(func() { fileFillDelays = prev; fillDelaysMu.Unlock() })
}

// A snippet's Show more (snippets.go) against a fake API: synthetic
// files only.

func snippetMsg() slack.Message {
	return slack.Message{TS: "1700000000.000100", User: "USELF", Files: []slack.File{{ID: "F1", Name: "a.py", Title: "a.py",
		Mode: "snippet", Filetype: "python", Mimetype: "text/plain", Lines: 3, LinesMore: 2, Preview: "a = 1",
		PreviewHighlight: `<div class="CodeMirror cm-s-default CodeMirrorServer"><div class="CodeMirror-code"><div><pre><span class="cm-variable">a</span> = 1</pre></div></div></div>`,
		URLPrivate:       "https://files.slack.com/files-pri/T1-F1/a.py"}}}
}

// TestExpandSnippet is fetchAndExpand: the file's expandable goes
// expanding (an update), files.info {file, page 1, count 500, truncate
// true} brings content_highlight_html, then it is expanded (another
// update) and the message's Doc reads the whole content, cut for
// display as the server said; CollapseFile puts the preview back.
func TestExpandSnippet(t *testing.T) {
	a, f := testApp(t)
	m := snippetMsg()
	a.S.SetLatest("C1", []slack.Message{m}, false)
	full := `<div class="CodeMirror cm-s-default CodeMirrorServer"><div class="CodeMirror-code">` +
		`<div><pre><span class="cm-variable">a</span> = 1</pre></div><div><pre>b = 2</pre></div><div><pre>c = 3</pre></div></div></div>`
	f.reply["files.info"] = string(raw(map[string]any{"ok": true, "file": map[string]any{"id": "F1", "mode": "snippet"},
		"content": "a = 1\nb = 2\nc = 3", "content_highlight_html": full, "content_highlight_html_truncated": true}))
	evs, stop := a.Subscribe()
	defer stop()
	a.ExpandFile("C1", m.TS, "F1")
	ev := next(t, evs, "update")
	sn := docSnippet(t, ev.Msg)
	if !sn.Expanding || sn.Expanded {
		t.Fatalf("first update: expanding %v expanded %v", sn.Expanding, sn.Expanded)
	}
	ev = next(t, evs, "update")
	sn = docSnippet(t, ev.Msg)
	if sn.Expanding || !sn.Expanded || sn.Content == nil || len(sn.Content.Lines) != 3 || !sn.ContentTruncated {
		t.Fatalf("expanded: %+v content %+v", sn, sn.Content)
	}
	if got := sn.Content.Plain(); got != "a = 1\nb = 2\nc = 3" {
		t.Errorf("content %q", got)
	}
	p := f.last("files.info")
	if p.Get("file") != "F1" || p.Get("page") != "1" || p.Get("count") != "500" || p.Get("truncate") != "true" {
		t.Errorf("files.info params %v", p)
	}
	// expanding again does nothing; collapsing puts the preview back
	a.ExpandFile("C1", m.TS, "F1")
	a.CollapseFile("C1", m.TS, "F1")
	ev = next(t, evs, "update")
	if sn = docSnippet(t, ev.Msg); sn.Expanded || sn.Expanding {
		t.Errorf("collapsed: %+v", sn)
	}
	// a failure leaves it collapsed
	f.reply["files.info"] = `{"ok":false,"error":"file_not_found"}`
	a.ExpandFile("C1", m.TS, "F1")
	next(t, evs, "update")
	ev = next(t, evs, "update")
	if sn = docSnippet(t, ev.Msg); sn.Expanded || sn.Expanding {
		t.Errorf("after a failure: %+v", sn)
	}
}

// TestSnippetDisplayCut: content past 12,800 characters is cut for
// display (is_truncated) even when the server sent it whole, as
// html-truncate does it: 400 lines of 99 characters keep 130 (node, on
// Slack's module), while 200 such lines stay whole (what is left after
// the cut is shorter than the limit).
func TestSnippetDisplayCut(t *testing.T) {
	a, f := testApp(t)
	m := snippetMsg()
	a.S.SetLatest("C1", []slack.Message{m}, false)
	line := `<div><pre>` + strings.Repeat("x", 99) + `</pre></div>`
	html := `<div class="CodeMirror"><div class="CodeMirror-code">` + strings.Repeat(line, 400) + `</div></div>`
	f.reply["files.info"] = string(raw(map[string]any{"ok": true, "file": map[string]any{"id": "F1"},
		"content_highlight_html": html, "content_highlight_html_truncated": false}))
	evs, stop := a.Subscribe()
	defer stop()
	a.ExpandFile("C1", m.TS, "F1")
	next(t, evs, "update")
	sn := docSnippet(t, next(t, evs, "update").Msg)
	if !sn.Expanded || !sn.ContentTruncated || sn.Content == nil || len(sn.Content.Lines) != 130 {
		n := 0
		if sn.Content != nil {
			n = len(sn.Content.Lines)
		}
		t.Errorf("cut: expanded %v truncated %v, %d lines", sn.Expanded, sn.ContentTruncated, n)
	}
}

func docSnippet(t *testing.T, m *Message) *richtext.File {
	t.Helper()
	if m == nil {
		t.Fatal("no message in the update")
	}
	for _, b := range m.Doc.Blocks {
		if b.Kind == richtext.FileBlock && b.File != nil && b.File.IsSnippet {
			return b.File
		}
	}
	t.Fatalf("no snippet in %+v", m.Doc.Blocks)
	return nil
}

// canAddReaction: a message that isn't actionable, a file comment, a
// frozen channel, a pending Slack Connect DM and a locked thread take no
// reaction; an ordinary message, a reply in an open thread and a DM do.
func TestCanAddReactionLikeSlack(t *testing.T) {
	a, _ := testApp(t)
	const root, open = "1.000001", "2.000001"
	a.S.SetThread("C1", root, []slack.Message{{TS: root, ThreadTS: root, User: "U1", Text: "a synthetic root", ReplyCount: 1, IsLocked: true},
		{TS: "1.000002", ThreadTS: root, User: "U2", Text: "one"}})
	a.S.SetThread("C1", open, []slack.Message{{TS: open, ThreadTS: open, User: "U1", Text: "another root", ReplyCount: 1}})
	a.S.PutConv(slack.Conversation{ID: "C0FROZEN01", Name: "frozen", IsChannel: true, IsFrozen: true})
	a.S.PutConv(slack.Conversation{ID: "D0PENDING1", IsIM: true, User: "U2", IsPendingExtShared: true})
	a.S.PutConv(slack.Conversation{ID: "D0OPEN0001", IsIM: true, User: "U3"})
	for _, c := range []struct {
		what string
		m    Message
		want bool
	}{
		{"an ordinary message", Message{Channel: "C1", TS: "3.000001"}, true},
		{"a reply in an open thread", Message{Channel: "C1", TS: "2.000002", ThreadTS: open}, true},
		{"a DM", Message{Channel: "D0OPEN0001", TS: "3.000001"}, true},
		{"a reply in a locked thread", Message{Channel: "C1", TS: "1.000002", ThreadTS: root}, false},
		{"a locked thread's root", Message{Channel: "C1", TS: root, ThreadTS: root}, false},
		{"a pending send", Message{Channel: "C1", TS: "3.000001", Pending: true}, false},
		{"a failed send", Message{Channel: "C1", TS: "3.000001", Failed: true}, false},
		{"an ephemeral message", Message{Channel: "C1", TS: "3.000001", Ephemeral: true}, false},
		{"a tombstone", Message{Channel: "C1", TS: "3.000001", Subtype: "tombstone"}, false},
		{"a hidden thread", Message{Channel: "C1", TS: "3.000001", Subtype: "thread_hidden"}, false},
		{"a moderated message", Message{Channel: "C1", TS: "3.000001", Subtype: "moderated"}, false},
		{"a DLP tombstone", Message{Channel: "C1", TS: "3.000001", Subtype: "dlp_tombstone"}, false},
		{"a file comment", Message{Channel: "C1", TS: "3.000001", Subtype: "file_comment"}, false},
		{"a frozen channel's message", Message{Channel: "C0FROZEN01", TS: "3.000001"}, false},
		{"a pending Slack Connect DM's message", Message{Channel: "D0PENDING1", TS: "3.000001"}, false},
	} {
		m := c.m
		if got := a.CanAddReaction(&m); got != c.want {
			t.Errorf("%s: CanAddReaction %v, want %v", c.what, got, c.want)
		}
	}
	if a.CanAddReaction(nil) {
		t.Error("no message takes a reaction")
	}
}

func TestMedia(t *testing.T) {
	// A video's bytes come from the offset asked for, with the cookie; a URL
	// that isn't Slack's is refused before any request.
	t.Run("OpenRange", func(t *testing.T) {
		data := bytes.Repeat([]byte("0123456789abcdef"), 4096)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			if r.Header.Get("Cookie") != "d=xoxd-test" {
				http.Error(w, "no cookie", 403)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			http.ServeContent(w, r, "v.mp4", time.Time{}, bytes.NewReader(data))
		}))
		defer srv.Close()
		a := New(slack.New(slack.Creds{Cookie: "xoxd-test", UserID: "USELF", TeamURL: srv.URL + "/"}), store.New(""))
		body, info, err := a.OpenRange(context.Background(), srv.URL+"/files-pri/T1-F1/v.mp4", 1000)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(body)
		body.Close()
		if !bytes.Equal(b, data[1000:]) || info != (slack.RangeInfo{Status: 206, Start: 1000, Total: int64(len(data)), Seekable: true}) {
			t.Errorf("%d bytes, %+v; want the file from 1000, a seekable 206", len(b), info)
		}
		n := hits.Load()
		for _, u := range []string{"https://evil.example/v.mp4", "http://files.slack.com/files-pri/T1-F1/v.mp4", "https://hackclub.slack.com/ssb/redirect"} {
			if _, _, err := a.OpenRange(context.Background(), u, 0); err == nil {
				t.Errorf("OpenRange(%q) opened", u)
			} else if !strings.Contains(err.Error(), "refuses") && !strings.Contains(err.Error(), "not a file") {
				t.Errorf("OpenRange(%q): %v", u, err)
			}
		}
		if hits.Load() != n {
			t.Errorf("refused URLs made %d requests", hits.Load()-n)
		}
	})

	// AttachmentImage's Download (UvHM): an image whose url is a Slack file's
	// (getFileIdFromUrlWithState: a Slack host's files/<member>/<id>/…,
	// files-pri/<team>-<id>/… or files-tmb/<team>-<id>-<hash>/…) and that the
	// client holds with a url_private_download is that file; any other url,
	// host or member, an unheld file or one without a download URL, isn't.
	t.Run("ImageFile", func(t *testing.T) {
		a, _ := testApp(t)
		held := slack.File{ID: "F0IMAGE0001", Name: "shot.png", Title: "A shot", Mimetype: "image/png", Filetype: "png",
			URLPrivate: "https://files.slack.com/files-pri/T1-F0IMAGE0001/shot.png", URLPrivateDownload: "https://files.slack.com/files-pri/T1-F0IMAGE0001/download/shot.png"}
		noDL := slack.File{ID: "F0IMAGE0002", Name: "nodl.png", Mimetype: "image/png", Filetype: "png", URLPrivate: "https://files.slack.com/files-pri/T1-F0IMAGE0002/nodl.png"}
		a.S.PutUsers([]slack.User{{ID: "U0IMAGEOWN1", Name: "shotowner"}})
		a.S.SetLatest("C1", []slack.Message{{Type: "message", TS: "1700000000.000100", User: "U0IMAGEOWN1", Files: []slack.File{held, noDL}}}, false)
		for u, want := range map[string]string{
			"https://files.slack.com/files-pri/T1-F0IMAGE0001/shot.png":                "F0IMAGE0001",
			"https://files.slack.com/files-tmb/T1-F0IMAGE0001-0a1b2c3d4e/shot_720.png": "F0IMAGE0001",
			"https://example.slack.com/files/U0IMAGEOWN1/F0IMAGE0001/shot.png":         "F0IMAGE0001", // permalink, a known member
			"https://example.slack.com/files/shotowner/F0IMAGE0001/shot.png":           "F0IMAGE0001", // by the member's name
			"https://example.slack.com/files/U1/F0IMAGE0001/shot.png":                  "",            // "U1" isn't a member id, nor anyone's name
			"https://example.slack.com/files/U0NOBODY01/F0IMAGE0001/shot.png":          "",            // a member the store doesn't hold
			"https://files.slack.com/files-pri/T1-F0IMAGE0009/gone.png":                "",            // a file the client doesn't hold
			"https://files.slack.com/files-pri/T1-F0IMAGE0002/nodl.png":                "",            // no url_private_download
			"https://files.slack.evil.com/files-pri/T1-F0IMAGE0001/shot.png":           "",            // not a Slack host
			"https://cdn.example.com/files-pri/T1-F0IMAGE0001/shot.png":                "",
			"https://files.slack.com/files-pri/F0IMAGE0001/shot.png":                   "", // no team part
			"https://files.slack.com/files-pri/T1-notafile/shot.png":                   "",
			"not a url %": "",
		} {
			f, ok := a.ImageFile(u)
			got := ""
			if ok {
				got = f.ID
			}
			if got != want {
				t.Errorf("ImageFile(%q) = %q, want %q", u, got, want)
			}
			if ok && (f.Download != held.URLPrivateDownload || f.Name != "shot.png") {
				t.Errorf("ImageFile(%q): %+v", u, f)
			}
		}
	})

	// Slack reads an image url as new URL(url) does: the host lowercased, dot
	// segments resolved and %2F kept encoded. A path Go would read otherwise
	// names no file (the image fetched could be another file than Download
	// saves); an uppercase host is the files host (review of expand-more).
	t.Run("ImageFileURLParsing", func(t *testing.T) {
		a, _ := testApp(t)
		mk := func(id string) slack.File {
			return slack.File{ID: id, Name: "shot.png", Mimetype: "image/png", Filetype: "png",
				URLPrivate: "https://files.slack.com/files-pri/T1-" + id + "/shot.png", URLPrivateDownload: "https://files.slack.com/files-pri/T1-" + id + "/download/shot.png"}
		}
		a.S.SetLatest("C1", []slack.Message{{Type: "message", TS: "1700000000.000100", User: "U1", Files: []slack.File{mk("F0AAAAAAAA"), mk("F0BBBBBBBB")}}}, false)
		for u, want := range map[string]string{
			"https://FILES.SLACK.COM/files-pri/T1-F0AAAAAAAA/shot.png":                                    "F0AAAAAAAA", // WHATWG lowercases the host
			"https://files.slack.com/files-pri/T1-F0AAAAAAAA/my%20shot.png":                               "F0AAAAAAAA", // an ordinary escape
			"https://files.slack.com/files-pri/T1-F0AAAAAAAA/../../files-pri/T1-F0BBBBBBBB/x.png":         "",           // Slack resolves the dots (to B)
			"https://files.slack.com/files-pri/T1-F0AAAAAAAA/%2e%2e/%2e%2e/files-pri/T1-F0BBBBBBBB/x.png": "",
			"https://files.slack.com/files-pri/./T1-F0AAAAAAAA/shot.png":                                  "",
			"https://files.slack.com/files-pri%2FT1-F0AAAAAAAA/shot.png":                                  "", // Slack keeps %2F: no files-pri/ prefix
			"https://files.slack.com/files-pri/T1-F0AAAAAAAA%5Cx/shot.png":                                "",
		} {
			f, ok := a.ImageFile(u)
			got := ""
			if ok {
				got = f.ID
			}
			if got != want {
				t.Errorf("ImageFile(%q) = %q, want %q", u, got, want)
			}
		}
	})

	// files.getShares (FileShareContext's data: boot-shared dc7t, c2wK
	// formatShareData) against a fake API: asked with file_id; the counts as
	// given; the conversations public and private together, newest first; a
	// share at 0000000000.000000 with no date_last_shared is skipped. A card
	// (0MIe) needs the share's message and channel in the store; an IM's is
	// named for its other member.
	t.Run("FileShares", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["files.getShares"] = `{"ok":true,
		"conversation_shares":{"count":3,"shares":{
			"public":{"C1":[{"ts":"1700000000.000100","channel_name":"general","team_id":"T1","reply_count":0},
				{"ts":"0000000000.000000","channel_name":"general"}]},
			"private":{"D1":[{"ts":"1700000500.000100","thread_ts":"1700000400.000100","reply_count":2}]}}},
		"tab_shares":{"count":1,"shares":{}},
		"file_channel_shares":{"count":0,"shares":{}}}`
		info, err := a.FileShares(context.Background(), "F0EMAIL0001")
		if err != nil {
			t.Fatal(err)
		}
		if p := f.last("files.getShares"); p == nil || p.Get("file_id") != "F0EMAIL0001" {
			t.Errorf("files.getShares params %v, want file_id", p)
		}
		if info.ConversationCount != 3 || info.TabCount != 1 || info.FileChannelCount != 0 {
			t.Errorf("counts %d %d %d, want 3 1 0", info.ConversationCount, info.TabCount, info.FileChannelCount)
		}
		cs := info.Conversations
		if len(cs) != 2 || cs[0].Channel != "D1" || cs[0].ThreadTS != "1700000400.000100" || cs[0].Public ||
			cs[1].Channel != "C1" || cs[1].TS != "1700000000.000100" || !cs[1].Public {
			t.Fatalf("conversations %+v, want D1's newer share, then C1's (the zero ts skipped)", cs)
		}
		if _, ok := a.FileShareCard(cs[1]); ok {
			t.Error("a card for a share whose message the store lacks")
		}
		a.S.SetLatest("C1", []slack.Message{{TS: "1700000000.000100", User: "U1", Text: "the email"}}, false)
		a.S.SetLatest("D1", []slack.Message{{TS: "1700000500.000100", User: "USELF", ThreadTS: "1700000400.000100"}}, false)
		if ls, ok := a.FileShareCard(cs[1]); !ok || ls.Name != "general" || ls.IM || ls.Message.TS != "1700000000.000100" {
			t.Errorf("C1's card %+v %v", ls, ok)
		}
		if ls, ok := a.FileShareCard(cs[0]); !ok || !ls.IM || ls.Name != "Alice" {
			t.Errorf("D1's card %+v %v, want the IM named for Alice", ls, ok)
		}
		f.reply["files.getShares"] = `{"ok":false,"error":"file_not_found"}`
		if _, err := a.FileShares(context.Background(), "F0GONE"); err == nil {
			t.Error("a refused files.getShares read no error")
		}
	})

	t.Run("UnprocessedUploadIsFilled", func(t *testing.T) {
		shortFill(t, 50*time.Millisecond, 100*time.Millisecond, 200*time.Millisecond, 400*time.Millisecond)
		a, push, done, infos, log, ch := stubApp(t)
		const ts = "1794242958.307289"
		push(stubMessage(ch, ts))
		log.wait(t, "the message", func(evs []Event) bool {
			for _, ev := range evs {
				if ev.Type == "message" && ev.TS == ts {
					return true
				}
			}
			return false
		})
		if f := fileIn(a, ch, ts); f == nil || f.IsImage {
			t.Fatalf("the unprocessed file %+v should start as a file card", f)
		}
		// Slack is still processing for the first files.info
		dl := time.Now().Add(5 * time.Second)
		for infos.Load() == 0 && time.Now().Before(dl) {
			time.Sleep(5 * time.Millisecond)
		}
		if infos.Load() == 0 {
			t.Fatal("no files.info for a file with no mimetype or filetype (url_private set)")
		}
		done.Store(true)
		waitImage(t, a, log, ch, ts, "the processed image")
	})

	t.Run("FileChangeRefetchesFile", func(t *testing.T) {
		shortFill(t, 20*time.Millisecond)
		a, push, done, infos, log, ch := stubApp(t)
		const ts = "1794242990.000100"
		push(stubMessage(ch, ts))
		dl := time.Now().Add(5 * time.Second)
		for infos.Load() == 0 && time.Now().Before(dl) {
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond) // fillFiles gave up: still processing
		if f := fileIn(a, ch, ts); f == nil || f.IsImage {
			t.Fatalf("file %+v", f)
		}
		done.Store(true)
		push(map[string]any{"type": "file_change", "file_id": stubFile, "user_id": "U0FAKE00001", "file": map[string]any{"id": stubFile},
			"event_ts": "1794242995.000200"})
		waitImage(t, a, log, ch, ts, "the file_change refetch")

		// a message_changed (an edit) carrying the stub again keeps the image
		n := infos.Load()
		done.Store(false)
		edited := stubMessage(ch, ts)
		edited["text"] = "this too (edited)"
		edited["edited"] = map[string]any{"user": "U0FAKE00001", "ts": "1794243000.000000"}
		delete(edited, "channel")
		push(map[string]any{"type": "message", "subtype": "message_changed", "hidden": true, "channel": ch, "event_ts": "1794243000.000100",
			"message": edited})
		log.wait(t, "the edit", func(evs []Event) bool {
			m, ok := a.S.Find(ch, ts)
			return ok && m.Text == "this too (edited)"
		})
		if f := fileIn(a, ch, ts); f == nil || !f.IsImage || f.Thumb == nil {
			t.Errorf("message_changed put the stub back: %+v", f)
		}
		time.Sleep(100 * time.Millisecond)
		if infos.Load() != n {
			t.Errorf("files.info refetched a file the store already had (%d → %d calls)", n, infos.Load())
		}
	})

	// The memory-only download cache lets go of what nothing asked for in
	// fileIdle (sweep, run by the eviction loop): an idle client keeps what it
	// showed lately, as the image cache does.
	t.Run("FileCacheSweepsIdle", func(t *testing.T) {
		c := newFileCache(1 << 20)
		c.put("old", fileEntry{data: make([]byte, 1000)})
		c.put("new", fileEntry{data: make([]byte, 2000)})
		c.items["old"].Value.(*fileItem).used = time.Now().Add(-2 * fileIdle)
		c.sweep(time.Now().Add(-fileIdle))
		if _, ok := c.get("old"); ok {
			t.Error("an entry idle for twice fileIdle stayed")
		}
		if _, ok := c.get("new"); !ok {
			t.Error("a fresh entry went")
		}
		if c.size != 2000 {
			t.Errorf("size %d after the sweep, want 2000", c.size)
		}
	})

	// RemoveFileFromMessage is chatRemoveFile: chat.removeFile {channel, ts,
	// file}, and the stored message drops the file (files and x_files) once
	// Slack answers ok; an error leaves it.
	t.Run("RemoveFileFromMessage", func(t *testing.T) {
		a, f := testApp(t)
		const ch, ts = "D0REMOVE01", "1700000500.000100"
		m := slack.Message{TS: ts, User: "USELF", Files: []slack.File{{ID: "F0A"}, {ID: "F0B"}}, XFiles: []string{"F0A", "F0B"}}
		a.S.SetLatest(ch, []slack.Message{m}, false)
		var got url.Values
		f.hooks["chat.removeFile"] = func(v url.Values) { got = v }
		f.reply["chat.removeFile"] = `{"ok":false,"error":"cant_update_message"}`
		if err := a.RemoveFileFromMessage(context.Background(), ch, ts, "F0B"); err == nil {
			t.Fatal("an error answer reported ok")
		}
		if s, _ := a.S.Find(ch, ts); len(s.Files) != 2 {
			t.Fatalf("a refused removal took the file out: %+v", s.Files)
		}
		f.reply["chat.removeFile"] = `{"ok":true}`
		if err := a.RemoveFileFromMessage(context.Background(), ch, ts, "F0A"); err != nil {
			t.Fatal(err)
		}
		if got.Get("channel") != ch || got.Get("ts") != ts || got.Get("file") != "F0A" {
			t.Errorf("chat.removeFile sent %v", got)
		}
		s, _ := a.S.Find(ch, ts)
		if len(s.Files) != 1 || s.Files[0].ID != "F0B" || len(s.XFiles) != 1 || s.XFiles[0] != "F0B" {
			t.Errorf("after the removal: files %+v, x_files %v", s.Files, s.XFiles)
		}
	})
}
