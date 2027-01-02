package fakeslack

// Canvases (docs/CANVASES.md): fixture canvases served like Slack serves
// them. files.info describes each quip file; its url_private (GET
// /files-pri/…) is Quip's HTML export; canvases.edit / canvases.create /
// conversations.canvases.create / canvases.access.set / canvases.delete
// change them and push document_update over the realtime socket. Every
// document is made by hand (kitchen.html covers each block type); nothing
// comes from a real workspace.

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/media/mediatest"
	"github.com/some-du6e/clack/internal/quip"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
)

//go:embed canvases/kitchen.html
var kitchenHTML string

// Fixture canvas ids.
const (
	CanvasChannel = "F0CANVAS001" // C0FAKE00000's channel canvas: every block type
	CanvasShared  = "F0CANVAS002" // a standalone canvas shared in C0FAKE00000's history
	CanvasDM      = "F0CANVAS003" // a canvas tab in the first DM
	CanvasImage   = "F0CANVIMG01" // an image the kitchen sink embeds
	CanvasFile    = "F0CANVFILE1" // a PDF the kitchen sink embeds
)

// FakeCanvas is one canvas the fake holds.
type FakeCanvas struct {
	ID, Title, Channel string
	Doc                canvas.Doc
	Created, Updated   int64
	Creator            string
	Access             map[string]string // channel -> level (canvases.access.set)
	Opened             int               // files.open calls
	MarkedRead         []string          // files.markRead calls' reasons
	// ViewerAccess is the viewer's own access ("" = owner): "read" or
	// "comment" make a canvas the viewer can't edit (QuipAccessIndicator)
	ViewerAccess    string
	AccessRequested bool // files.requestPermission was sent (most_recent_access_request_ts)
	// HTML, when set, is the export served verbatim until the first edit
	// (a real export's markup, which canvas.HTML doesn't reproduce); Doc
	// must be its parse, so section ids match. TitleBlocks is files.info's
	// title_blocks (default: none).
	HTML        string
	TitleBlocks []any
	// Thumbnail is the canvas's Block Kit thumbnail, the data of Quip's
	// BLOCK_KIT_THUMBNAIL parcel ({"blocks": [...]}; "": the one Quip makes
	// of Title and Doc, quipThumbnail). ThumbnailLoads counts the parcel's
	// loads.
	Thumbnail      string
	ThumbnailLoads int
	// TitleSpans, when set, is what the title section holds: text with
	// mentions, emoji, links and line breaks, its controls made as a
	// block's are (Title stays the title's text, as files.info gives it).
	// TitleEmojiInfo is the emoji info the title section holds, as Slack's
	// last save left it. A save that changes the title drops both.
	TitleSpans     []richtext.Span
	TitleEmojiInfo []quip.EmojiInfo
	// TitleRich, when set, is the Quip document's title_rich_text_api, as
	// the last save left it. A save that changes the title drops it.
	TitleRich *quip.RichTextAPI
}

type canvasStore struct {
	mu      sync.Mutex
	byID    map[string]*FakeCanvas
	order   []string
	next    int
	edits   []url.Values // canvases.edit calls, as sent
	asks    []url.Values // files.requestPermission calls, as sent
	sockets map[*websocket.Conn]bool
	muted   map[*websocket.Conn]bool // MuteSockets: pongs only
	shared  bool                     // the shared canvas's message is in the history
	// Quip's side (quip.go): each canvas's document, the canvas calls
	// taken, load-data's preserialized form
	quips            map[string]*quipModel
	quipLog          []QuipRequest
	quipPreserialize bool
	// unfurls are the link cards' unfurl containers, by url (linkcards.go)
	unfurls map[string]linkUnfurl
}

var canvasStores = newPerServer() // *Server -> *canvasStore

func (s *Server) canvasStore() *canvasStore {
	if v, ok := canvasStores.Load(s); ok {
		return v.(*canvasStore)
	}
	cs := &canvasStore{byID: map[string]*FakeCanvas{}, sockets: map[*websocket.Conn]bool{}}
	kd, _ := canvas.Parse(kitchenHTML)
	now := time.Now().Unix()
	add := func(c *FakeCanvas) {
		if s.Size.NoFixtureDocs {
			return
		}
		c.Created, c.Updated, c.Access = now-86400*3, now-3600, map[string]string{}
		if c.Creator == "" {
			c.Creator = "U0FAKE00001"
		}
		cs.byID[c.ID] = c
		cs.order = append(cs.order, c.ID)
	}
	add(&FakeCanvas{ID: CanvasChannel, Title: "Launch plan", Channel: "C0FAKE00000", Doc: kd})
	add(&FakeCanvas{ID: CanvasShared, Title: "Weekly sync notes", Doc: canvas.Doc{Blocks: canvas.ParseMarkdown(
		"# Weekly sync\n\nAgenda for this week, with :tada: and **bold** text.\n\n- [x] Ship the beta\n- [ ] Write the changelog\n  - [ ] Screenshots\n\n> Keep it short.", nil)}})
	dm := ""
	s.convMu.Lock() // a test changes the list meanwhile
	for _, c := range s.convs {
		if c.IsIM {
			dm = c.ID
			break
		}
	}
	s.convMu.Unlock()
	add(&FakeCanvas{ID: CanvasDM, Title: "Our plans", Channel: dm, Creator: SelfID, Doc: canvas.Doc{Blocks: canvas.ParseMarkdown(
		"Things to do together:\n\n1. Pick a date\n2. Book tickets", nil)}})
	if s.Size.FileChannels { // the file channels' canvases (file_channels.go)
		for _, c := range fileChannelCanvases() {
			add(c)
		}
	}
	if s.Size.Gallery { // the canvas-section link's canvas (canvas_section.go), the app's FAQ (canvas_file.go)
		add(s.sectionCanvas())
		add(s.faqCanvas())
	}
	v, _ := canvasStores.LoadOrStore(s, cs)
	return v.(*canvasStore)
}

func (cs *canvasStore) secID() string {
	cs.next++
	return fmt.Sprintf("temp:C:FAK%06d", cs.next)
}

// Canvas returns a copy of a fixture canvas's state (tests).
func (s *Server) Canvas(id string) (FakeCanvas, bool) {
	cs := s.canvasStore()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	c, ok := cs.byID[id]
	if !ok {
		return FakeCanvas{}, false
	}
	return *c, true
}

// SetCanvasRichTitle gives canvas id a title section with mentions, emoji,
// links or line breaks (FakeCanvas.TitleSpans) and the emoji info Slack's
// last save left on it; title is its text, as files.info gives it.
func (s *Server) SetCanvasRichTitle(id, title string, spans []richtext.Span, info []quip.EmojiInfo) {
	cs := s.canvasStore()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if c := cs.byID[id]; c != nil {
		c.Title, c.TitleSpans, c.TitleEmojiInfo = title, spans, info
	}
}

// SetCanvasTitleRich gives the canvas's Quip document the
// title_rich_text_api a last save left on it.
func (s *Server) SetCanvasTitleRich(id string, rich *quip.RichTextAPI) {
	cs := s.canvasStore()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if c := cs.byID[id]; c != nil {
		c.TitleRich = rich
	}
}

// CanvasEdits returns the canvases.edit calls received (tests).
func (s *Server) CanvasEdits() []url.Values {
	cs := s.canvasStore()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return append([]url.Values(nil), cs.edits...)
}

// AccessRequests returns the files.requestPermission calls received (tests).
func (s *Server) AccessRequests() []url.Values {
	cs := s.canvasStore()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return append([]url.Values(nil), cs.asks...)
}

// EditCanvasAsOther changes a canvas as another user would in Slack and
// pushes document_update to every socket (live-update tests, CI shots).
func (s *Server) EditCanvasAsOther(id, markdown string) {
	cs := s.canvasStore()
	cs.mu.Lock()
	if c, ok := cs.byID[id]; ok {
		c.Doc.Blocks, c.HTML = append(c.Doc.Blocks, canvas.ParseMarkdown(markdown, s.names())...), ""
		c.Updated = time.Now().Unix()
	}
	cs.mu.Unlock()
	s.pushDocumentUpdate(id)
}

// ReplaceCanvasBlockAsOther is another user's save of the top-level block
// whose section is sectionID: it becomes markdown's one block, with the
// same id. It reports whether there was such a block.
func (s *Server) ReplaceCanvasBlockAsOther(id, sectionID, markdown string) bool {
	cs := s.canvasStore()
	cs.mu.Lock()
	ok := false
	if c, has := cs.byID[id]; has {
		nb := canvas.ParseMarkdown(markdown, s.names())
		for i := range c.Doc.Blocks {
			if c.Doc.Blocks[i].ID == sectionID && len(nb) == 1 {
				nb[0].ID = sectionID
				c.Doc.Blocks[i], c.HTML = nb[0], ""
				c.Updated = time.Now().Unix()
				ok = true
				break
			}
		}
	}
	cs.mu.Unlock()
	if ok {
		s.pushDocumentUpdate(id)
	}
	return ok
}

// InsertCanvasAsOther is EditCanvasAsOther for blocks another user
// inserts before the canvas's top-level block at (its end past the last):
// the blocks after them keep their sections and move down.
func (s *Server) InsertCanvasAsOther(id string, at int, markdown string) {
	cs := s.canvasStore()
	cs.mu.Lock()
	if c, ok := cs.byID[id]; ok {
		at = max(0, min(at, len(c.Doc.Blocks)))
		bs := append([]canvas.Block(nil), c.Doc.Blocks[:at]...)
		bs = append(bs, canvas.ParseMarkdown(markdown, s.names())...)
		c.Doc.Blocks, c.HTML = append(bs, c.Doc.Blocks[at:]...), ""
		c.Updated = time.Now().Unix()
	}
	cs.mu.Unlock()
	s.pushDocumentUpdate(id)
}

// ViewCanvasAsOther pushes file_opened (open) or file_closed for user, as
// Slack does when someone else opens or leaves a canvas.
func (s *Server) ViewCanvasAsOther(id, user string, open bool) {
	typ := "file_closed"
	if open {
		typ = "file_opened"
	}
	s.Push(map[string]any{"type": typ, "file": map[string]string{"id": id}, "viewer": map[string]string{"user_id": user},
		"event_ts": fmt.Sprintf("%d.000200", time.Now().Unix())})
}

// Sockets is how many realtime sockets are connected: Push reaches only
// those, so a test pushing right after boot waits for one. A socket
// StallSockets silenced isn't counted.
func (s *Server) Sockets() int {
	cs := s.canvasStore()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	n := 0
	for _, live := range cs.sockets {
		if live {
			n++
		}
	}
	return n
}

// Push sends a realtime event to every connected socket (not a stalled
// one: StallSockets).
func (s *Server) Push(ev any) {
	b, _ := json.Marshal(ev)
	cs := s.canvasStore()
	cs.mu.Lock()
	var conns []*websocket.Conn
	for c, live := range cs.sockets {
		if live && !cs.muted[c] {
			conns = append(conns, c)
		}
	}
	cs.mu.Unlock()
	for _, c := range conns {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = c.Write(ctx, websocket.MessageText, b)
		cancel()
	}
}

func (s *Server) pushDocumentUpdate(id string) {
	s.Push(map[string]any{"type": "document_update", "file_id": id, "payload": "", "event_ts": fmt.Sprintf("%d.000100", time.Now().Unix())})
}

func (s *Server) addSocket(c *websocket.Conn) {
	cs := s.canvasStore()
	cs.mu.Lock()
	cs.sockets[c] = true
	cs.mu.Unlock()
}

func (s *Server) dropSocket(c *websocket.Conn) {
	cs := s.canvasStore()
	cs.mu.Lock()
	delete(cs.sockets, c)
	delete(cs.muted, c)
	cs.mu.Unlock()
}

// MuteSockets quiets every realtime socket connected now the way Karim's
// went quiet on 2026-11-22 (α.136, 01:57Z to 02:42Z): it still answers the
// client's pings, but nothing else reaches it (no event pushed, no
// reconnect_url), and it isn't closed. The client's liveness check sees a
// live socket; its watchdog (slack rtm.go: nothing of Slack's own for
// twice a reconnect_url's life) is what ends it. The sockets it connects
// next aren't muted.
func (s *Server) MuteSockets() {
	cs := s.canvasStore()
	cs.mu.Lock()
	if cs.muted == nil {
		cs.muted = map[*websocket.Conn]bool{}
	}
	for c := range cs.sockets {
		cs.muted[c] = true
	}
	cs.mu.Unlock()
}

// reconnectURLSenders is each server's SendReconnectURLs ticker.
var reconnectURLSenders = newPerServer() // *Server -> chan struct{} (closed to stop)

// SendReconnectURLs makes the gateway send every live socket that isn't
// muted a reconnect_url every d, as Slack's gateway does through a
// connection's life, the frames a healthy idle socket gets (the client's
// watchdog leaves such a socket be). 0 stops it, as does Close; off by
// default, so the fake's reconnects stay slow ones.
func (s *Server) SendReconnectURLs(d time.Duration) {
	if v, ok := reconnectURLSenders.LoadAndDelete(s); ok {
		close(v.(chan struct{}))
	}
	if d <= 0 {
		return
	}
	stop := make(chan struct{})
	reconnectURLSenders.Store(s, stop)
	url := "ws" + strings.TrimPrefix(s.URL, "http") + "ws?fast=1"
	go func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
			}
			s.Push(map[string]any{"type": "reconnect_url", "url": url})
		}
	}()
}

// StallSockets silences every realtime socket connected now, as a
// socket does that died without a close (a laptop's sleep, a Wi-Fi
// network or a NAT mapping gone, a half-open TCP connection): the fake
// stops answering its pings, and nothing pushed reaches it, but it isn't
// closed, so the client hears nothing at all. The client's liveness
// check (Slack's 90 s without a pong) is what ends it; the sockets it
// connects next are live.
func (s *Server) StallSockets() {
	cs := s.canvasStore()
	cs.mu.Lock()
	for c := range cs.sockets {
		cs.sockets[c] = false
	}
	cs.mu.Unlock()
}

// liveSocket reports whether c is a connected socket StallSockets hasn't
// silenced.
func (s *Server) liveSocket(c *websocket.Conn) bool {
	cs := s.canvasStore()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.sockets[c]
}

// DropSockets cuts every realtime socket, as a network drop does (no
// close handshake): the client connects again, a slow connect, as the
// fake hands out no reconnect_url. Events pushed meanwhile reach nobody.
func (s *Server) DropSockets() {
	cs := s.canvasStore()
	cs.mu.Lock()
	var conns []*websocket.Conn
	for c := range cs.sockets {
		conns = append(conns, c)
	}
	cs.mu.Unlock()
	for _, c := range conns {
		_ = c.CloseNow()
	}
}

type fakeNames struct{ s *Server }

func (n fakeNames) UserName(id string) string {
	if u, ok := n.s.userByID(id); ok {
		return u.Name
	}
	return ""
}

func (n fakeNames) ChannelName(id string) string {
	for _, c := range n.s.convs {
		if c.ID == id {
			return c.Name
		}
	}
	return ""
}

func (s *Server) names() canvas.Names { return fakeNames{s} }

func (s *Server) canvasFile(c *FakeCanvas) map[string]any {
	f := map[string]any{"id": c.ID, "name": c.Title, "title": c.Title, "mimetype": "application/vnd.slack-docs",
		"filetype": "quip", "pretty_type": "Canvas", "mode": "quip", "user": c.Creator, "canvas_creator_id": c.Creator,
		"created": c.Created, "timestamp": c.Created, "updated": c.Updated, "edit_timestamp": c.Updated,
		"editable": c.ViewerAccess == "" || c.ViewerAccess == "write", "access": "owner",
		"editors":              []string{c.Creator, SelfID},
		"url_private":          s.URL + "files-pri/" + TeamID + "-" + c.ID + "/canvas",
		"url_private_download": s.URL + "files-pri/" + TeamID + "-" + c.ID + "/download/canvas",
		"permalink":            s.permalinkHost() + "/docs/" + TeamID + "/" + c.ID,
		"is_public":            true, "comments_count": 0, "show_badge": false, "size": len(c.Title),
		"title_blocks": []any{}, "quip_thread_id": quipThreadID(c),
		"channels": []string{}, "groups": []string{}, "ims": []string{}}
	if c.ViewerAccess != "" {
		f["access"] = c.ViewerAccess
	}
	if c.TitleBlocks != nil {
		f["title_blocks"] = c.TitleBlocks
	}
	if c.AccessRequested {
		f["most_recent_access_request_ts"] = c.Updated
	}
	if c.Channel != "" {
		if strings.HasPrefix(c.Channel, "D") {
			f["ims"] = []string{c.Channel}
		} else {
			f["channels"] = []string{c.Channel}
		}
	}
	return f
}

// handleCanvases answers the canvas methods; handled=false passes on.
func (s *Server) handleCanvases(method string, f url.Values) (any, bool) {
	switch method {
	case "files.info", "files.open", "files.close", "canvases.edit", "canvases.create", "conversations.canvases.create",
		"canvases.access.set", "canvases.delete", "canvases.sections.lookup", "conversations.info", "conversations.history",
		"search.modules.files", "files.requestPermission", "quip.getCanvasBulkSectionIdsData":
	default:
		return nil, false
	}
	cs := s.canvasStore()
	switch method {
	case "quip.getCanvasBulkSectionIdsData": // canvas_section.go
		var ids []string
		if raw := f.Get("section_ids"); strings.HasPrefix(raw, "[") {
			_ = json.Unmarshal([]byte(raw), &ids)
		} else if raw != "" {
			ids = strings.Split(raw, ",")
		}
		cs.mu.Lock()
		c, okc := cs.byID[f.Get("file_id")]
		var secs []any
		if okc {
			secs = bulkSections(c, ids)
		}
		cs.mu.Unlock()
		if !okc {
			return map[string]any{"ok": false, "error": "file_not_found"}, true
		}
		return ok("sections", secs), true
	case "conversations.info": // channels with a canvas tab
		ch := f.Get("channel")
		cs.mu.Lock()
		var tabs []map[string]any
		for _, id := range cs.order {
			if c := cs.byID[id]; c.Channel == ch {
				tabs = append(tabs, map[string]any{"id": "Ct" + c.ID, "type": "canvas", "label": "",
					"data": map[string]any{"file_id": c.ID, "shared_ts": "1762500000.000100"}})
			}
		}
		cs.mu.Unlock()
		if len(tabs) == 0 {
			return nil, false
		}
		tabs = append(tabs, map[string]any{"id": "Ctfiles", "type": "files", "label": ""})
		for _, c := range s.convs {
			if c.ID == ch {
				b, _ := json.Marshal(c)
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				m["properties"] = map[string]any{"tabs": tabs, "canvas": map[string]any{"file_id": tabs[0]["data"].(map[string]any)["file_id"], "is_empty": false}}
				addCounts(m, c, f)
				return ok("channel", m), true
			}
		}
		return nil, false
	case "conversations.history": // the shared canvas's message, newest in C0FAKE00000
		if f.Get("channel") == "C0FAKE00000" {
			s.seedCanvasShare()
		}
		return nil, false
	case "search.modules.files":
		if !strings.Contains(f.Get("query"), "type:quip") && !strings.Contains(f.Get("query"), "type:lists type:quip") {
			return nil, false
		}
		cs.mu.Lock()
		var items []map[string]any
		for _, id := range cs.order {
			items = append(items, s.canvasFile(cs.byID[id]))
		}
		cs.mu.Unlock()
		return ok("items", items, "pagination", map[string]any{"total_count": len(items), "page": 1, "page_count": 1}), true
	case "files.info":
		id := f.Get("file")
		switch id {
		case CanvasImage:
			img := func(w, h int) string {
				return s.URL + "img/" + strconv.Itoa(w) + "x" + strconv.Itoa(h) + "/canvasimg.png"
			}
			return ok("file", map[string]any{"id": id, "name": "diagram.png", "title": "diagram.png", "mimetype": "image/png",
				"filetype": "png", "pretty_type": "PNG", "mode": "hosted", "user": "U0FAKE00001",
				"url_private": img(1280, 720), "thumb_1024": img(1024, 576), "thumb_1024_w": 1024, "thumb_1024_h": 576,
				"thumb_360": img(360, 203), "original_w": 1280, "original_h": 720,
				"permalink": s.permalinkHost() + "/files/U0FAKE00001/" + id + "/diagram.png"}), true
		case CanvasFile:
			return ok("file", map[string]any{"id": id, "name": "report.pdf", "title": "Quarterly report", "mimetype": "application/pdf",
				"filetype": "pdf", "pretty_type": "PDF", "mode": "hosted", "user": "U0FAKE00002", "size": 248000,
				"url_private": s.URL + "files-pri/" + TeamID + "-" + id + "/report.pdf",
				"permalink":   s.permalinkHost() + "/files/U0FAKE00002/" + id + "/report.pdf"}), true
		}
		if id == CodeHTMLFileID && s.Size.CodeChannels { // the code channel's html view (codechannels.go)
			return ok("file", map[string]any{"id": id, "name": "report.html", "title": "Login redirect report", "mimetype": "text/html",
				"filetype": "html", "pretty_type": "HTML", "mode": "hosted", "user": CodeAgentID, "size": 2048,
				"url_private":          s.URL + "files-pri/" + TeamID + "-" + id + "/report.html",
				"url_private_download": s.URL + "files-pri/" + TeamID + "-" + id + "/download/report.html",
				"permalink":            s.permalinkHost() + "/files/" + CodeAgentID + "/" + id + "/report.html"}), true
		}
		cs.mu.Lock()
		defer cs.mu.Unlock()
		if c, okc := cs.byID[id]; okc {
			return ok("file", s.canvasFile(c), "comments", []any{}), true
		}
		return nil, false
	case "files.markRead": // markFileRead (a canvas preview's unmount: reason mark-read-preview)
		cs.mu.Lock()
		defer cs.mu.Unlock()
		c, okc := cs.byID[f.Get("file_id")]
		if !okc {
			return nil, false
		}
		c.MarkedRead = append(c.MarkedRead, f.Get("reason"))
		return ok(), true
	case "files.open", "files.close":
		cs.mu.Lock()
		defer cs.mu.Unlock()
		c, okc := cs.byID[f.Get("file_id")]
		if !okc {
			return map[string]any{"ok": false, "error": "file_not_found"}, true
		}
		if method == "files.open" {
			c.Opened++
			return ok("viewers", []map[string]any{{"user_id": SelfID, "is_focused": true}}, "should_subscribe_and_ping", true), true
		}
		return ok(), true
	case "canvases.create", "conversations.canvases.create":
		title := f.Get("title")
		var content struct {
			Markdown string `json:"markdown"`
		}
		_ = json.Unmarshal([]byte(f.Get("document_content")), &content)
		ch := f.Get("channel_id")
		if method == "conversations.canvases.create" && ch == "" {
			return map[string]any{"ok": false, "error": "invalid_arguments"}, true
		}
		cs.mu.Lock()
		cs.next++
		id := fmt.Sprintf("F0CANVNEW%02d", cs.next)
		now := time.Now().Unix()
		c := &FakeCanvas{ID: id, Title: title, Channel: ch, Creator: SelfID, Created: now, Updated: now, Access: map[string]string{},
			Doc: canvas.Doc{Blocks: canvas.ParseMarkdown(content.Markdown, s.names())}}
		if c.Title == "" {
			c.Title = "Untitled"
		}
		cs.byID[id] = c
		cs.order = append(cs.order, id)
		cs.mu.Unlock()
		return ok("canvas_id", id), true
	case "canvases.delete":
		cs.mu.Lock()
		defer cs.mu.Unlock()
		id := f.Get("canvas_id")
		if _, okc := cs.byID[id]; !okc {
			return map[string]any{"ok": false, "error": "canvas_not_found"}, true
		}
		delete(cs.byID, id)
		for i, x := range cs.order {
			if x == id {
				cs.order = append(cs.order[:i], cs.order[i+1:]...)
				break
			}
		}
		return ok(), true
	case "files.requestPermission": // QuipAccessIndicator's Request … Access
		cs.mu.Lock()
		defer cs.mu.Unlock()
		c, okc := cs.byID[f.Get("file_id")]
		if !okc {
			return nil, false // not a canvas: files.go's
		}
		if rt := f.Get("request_type"); rt != "upgrade" && rt != "comment_upgrade" {
			return map[string]any{"ok": false, "error": "invalid_arguments"}, true
		}
		cs.asks = append(cs.asks, f)
		c.AccessRequested = true
		return ok(), true
	case "canvases.access.set":
		cs.mu.Lock()
		defer cs.mu.Unlock()
		c, okc := cs.byID[f.Get("canvas_id")]
		if !okc {
			return map[string]any{"ok": false, "error": "canvas_not_found"}, true
		}
		var chans []string
		_ = json.Unmarshal([]byte(f.Get("channel_ids")), &chans)
		lvl := f.Get("access_level")
		if lvl != "read" && lvl != "write" && lvl != "comment" && lvl != "owner" {
			return map[string]any{"ok": false, "error": "invalid_arguments"}, true
		}
		for _, ch := range chans {
			c.Access[ch] = lvl
		}
		return ok(), true
	case "canvases.sections.lookup":
		cs.mu.Lock()
		defer cs.mu.Unlock()
		c, okc := cs.byID[f.Get("canvas_id")]
		if !okc {
			return map[string]any{"ok": false, "error": "canvas_not_found"}, true
		}
		var crit struct {
			SectionTypes []string `json:"section_types"`
			ContainsText string   `json:"contains_text"`
		}
		_ = json.Unmarshal([]byte(f.Get("criteria")), &crit)
		var secs []map[string]string
		c.Doc.Walk(func(b *canvas.Block) bool {
			if b.ID == "" {
				return true
			}
			if crit.ContainsText != "" && !strings.Contains(b.Text(), crit.ContainsText) {
				return true
			}
			if len(crit.SectionTypes) > 0 {
				want := false
				for _, t := range crit.SectionTypes {
					switch t {
					case "h1":
						want = want || b.Kind == canvas.Heading1
					case "h2":
						want = want || b.Kind == canvas.Heading2
					case "h3":
						want = want || b.Kind == canvas.Heading3
					case "any_header":
						want = want || b.Kind == canvas.Heading1 || b.Kind == canvas.Heading2 || b.Kind == canvas.Heading3
					}
				}
				if !want {
					return true
				}
			}
			secs = append(secs, map[string]string{"id": b.ID})
			return true
		})
		return ok("sections", secs), true
	case "canvases.edit":
		id := f.Get("canvas_id")
		cs.mu.Lock()
		cs.edits = append(cs.edits, f)
		c, okc := cs.byID[id]
		if !okc {
			cs.mu.Unlock()
			return map[string]any{"ok": false, "error": "canvas_not_found"}, true
		}
		var changes []struct {
			Operation string `json:"operation"`
			SectionID string `json:"section_id"`
			Doc       struct {
				Markdown string `json:"markdown"`
			} `json:"document_content"`
			Title struct {
				Markdown string `json:"markdown"`
			} `json:"title_content"`
		}
		if err := json.Unmarshal([]byte(f.Get("changes")), &changes); err != nil || len(changes) == 0 {
			cs.mu.Unlock()
			return map[string]any{"ok": false, "error": "invalid_arguments"}, true
		}
		for _, ch := range changes {
			if errc := cs.apply(s, c, ch.Operation, ch.SectionID, ch.Doc.Markdown, ch.Title.Markdown); errc != "" {
				cs.mu.Unlock()
				return map[string]any{"ok": false, "error": errc}, true
			}
		}
		c.Updated, c.HTML = time.Now().Unix(), ""
		cs.mu.Unlock()
		go s.pushDocumentUpdate(id)
		return ok(), true
	}
	return nil, false
}

// apply runs one canvases.edit change on c (cs.mu held). Sections are the
// export's ids at any depth (list items, table-cell paragraphs).
func (cs *canvasStore) apply(s *Server, c *FakeCanvas, op, sec, md, title string) string {
	if op == "rename" {
		if strings.TrimSpace(title) == "" {
			return "invalid_arguments"
		}
		c.Title = strings.TrimSpace(title)
		return ""
	}
	// uploads' permalinks are this server's http URLs; Slack's are https
	md = strings.ReplaceAll(md, "]("+s.URL+"files/", "](https://fake.slack.com/files/")
	nb := s.embedUploads(canvas.ParseMarkdown(md, s.names()))
	switch op {
	case "insert_at_start":
		c.Doc.Blocks = append(nb, c.Doc.Blocks...)
		return ""
	case "insert_at_end":
		c.Doc.Blocks = append(c.Doc.Blocks, nb...)
		return ""
	case "replace", "delete", "insert_after", "insert_before":
	default:
		return "invalid_arguments"
	}
	if sec == "" {
		if op == "replace" { // the whole document
			c.Doc.Blocks = nb
			return ""
		}
		return "invalid_arguments"
	}
	if op == "replace" && len(nb) == 1 {
		nb[0].ID = sec // a one-block replace keeps its section
	}
	if !editIn(&c.Doc.Blocks, op, sec, nb) {
		return "canvas_editing_failed"
	}
	return ""
}

// embedUploads turns "![…](permalink)" of a file uploaded to this server
// into what Quip's export holds for it: an image section pointing at the
// file's blob (Clack resolves it with files.info), or an embedded file.
// Called with cs.mu held; takes draftMu for the uploads.
func (s *Server) embedUploads(bs []canvas.Block) []canvas.Block {
	for i := range bs {
		b := &bs[i]
		if b.Kind != canvas.Image || b.Image == nil {
			continue
		}
		host := s.permalinkHost() + "/files/"
		u := b.Image.URL
		if !strings.HasPrefix(u, host) {
			continue
		}
		parts := strings.Split(u[len(host):], "/") // U…/F…/name
		if len(parts) < 2 {
			continue
		}
		s.draftMu.Lock()
		up := s.files[parts[1]]
		var name string
		var w, h int
		if up != nil {
			name, w, h = up.Title, up.W, up.H
		}
		s.draftMu.Unlock()
		if up == nil {
			continue
		}
		if strings.HasPrefix(mimeOf(name), "image/") {
			*b = canvas.Block{Kind: canvas.Image, FileID: up.ID, Image: &canvas.Img{Alt: b.Image.Alt, W: w, H: h,
				URL: "/collab-slack-blob/FAKE/" + up.ID + "?size_name=original", FileID: up.ID}}
			continue
		}
		*b = canvas.Block{Kind: canvas.File, FileID: up.ID, Title: name}
	}
	return bs
}

// editIn finds section sec in bs (or nested containers) and edits there.
func editIn(bs *[]canvas.Block, op, sec string, nb []canvas.Block) bool {
	for i := range *bs {
		b := &(*bs)[i]
		if b.ID == sec {
			var repl []canvas.Block
			switch op {
			case "replace":
				repl = nb
			case "delete":
			case "insert_after":
				repl = append([]canvas.Block{*b}, nb...)
			case "insert_before":
				repl = append(append([]canvas.Block(nil), nb...), *b)
			}
			out := append([]canvas.Block(nil), (*bs)[:i]...)
			out = append(out, repl...)
			*bs = append(out, (*bs)[i+1:]...)
			return true
		}
		kids := nb
		if b.Kind == canvas.Quote { // a quote's paragraphs are Quip sections of style 16: "> …" lands as one
			kids = unquote(nb)
		}
		if editIn(&b.Children, op, sec, kids) {
			return true
		}
		for j := range b.Columns {
			if editIn(&b.Columns[j], op, sec, nb) {
				return true
			}
		}
		for r := range b.Rows {
			for k := range b.Rows[r] {
				if editIn(&b.Rows[r][k].Blocks, op, sec, nb) {
					return true
				}
			}
		}
	}
	return false
}

// unquote is quote blocks as their paragraphs (the first keeps the
// quote's section id).
func unquote(bs []canvas.Block) []canvas.Block {
	var out []canvas.Block
	for _, b := range bs {
		if b.Kind != canvas.Quote {
			out = append(out, b)
			continue
		}
		for i, c := range b.Children {
			if i == 0 && c.ID == "" {
				c.ID = b.ID
			}
			out = append(out, c)
		}
	}
	return out
}

// seedCanvasShare puts a message sharing CanvasShared at the top of
// C0FAKE00000's history (once).
func (s *Server) seedCanvasShare() {
	cs := s.canvasStore()
	cs.mu.Lock()
	if cs.shared {
		cs.mu.Unlock()
		return
	}
	cs.shared = true
	c, okc := cs.byID[CanvasShared]
	if !okc { // Size.NoFixtureDocs
		cs.mu.Unlock()
		return
	}
	file := s.canvasFile(c)
	cs.mu.Unlock()
	b, _ := json.Marshal(file)
	var sf slack.File
	_ = json.Unmarshal(b, &sf)
	ch := "C0FAKE00000"
	s.histMu.Lock()
	msgs, okc := s.hist[ch]
	if !okc {
		msgs = s.history(ch)
	}
	ts := "1762516900.000100"
	if len(msgs) > 0 {
		if f, err := strconv.ParseFloat(msgs[0].TS, 64); err == nil {
			ts = fmt.Sprintf("%.6f", f+60)
		}
	}
	m := slack.Message{Type: "message", User: "U0FAKE00001", TS: ts, Text: "Notes from today's sync", Files: []slack.File{sf}}
	s.hist[ch] = append([]slack.Message{m}, msgs...)
	s.histMu.Unlock()
}

// filesPri serves GET /files-pri/<team>-<file>/…: a canvas's HTML export
// (Quip's shape, regenerated from the current document), or a fixture
// PDF's bytes.
func (s *Server) filesPri(w http.ResponseWriter, r *http.Request) {
	s.count("files-pri")
	if s.emailPage(w, r) {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/files-pri/")
	key, tail, _ := strings.Cut(rest, "/")
	_, id, _ := strings.Cut(key, "-")
	if kind, _, _ := strings.Cut(tail, "/"); kind == "csv" || kind == "json" {
		if s.serveListDownload(w, r, id, kind) { // lists.go
			return
		}
	}
	if s.serveBigFile(w, r, id) { // generated big files (bigfile.go)
		return
	}
	if id == FilesVideoID { // the gallery's video: mediatest's fixture, with ranges (http.ServeContent)
		mediatest.Handler(mediatest.GreyGreyRed, false).ServeHTTP(w, r)
		return
	}
	if serveAudio(w, r, id, tail) { // the gallery's audio files (files.go)
		return
	}
	if id == NameRecordingID { // Robin's name recording (profile.go)
		mediatest.AudioHandler(mediatest.TonesOpusFrag, "audio/mp4").ServeHTTP(w, r)
		return
	}
	if id == CanvasFile {
		w.Header().Set("Content-Type", "application/pdf")
		w.Write([]byte("%PDF-1.4\n% fake\n"))
		return
	}
	cs := s.canvasStore()
	cs.mu.Lock()
	c, okc := cs.byID[id]
	var page string
	if okc {
		page = c.HTML
		if page == "" {
			page = canvas.HTML(c.Doc, cs.secID)
		}
	}
	cs.mu.Unlock()
	if !okc {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(page))
}

// CanvasCalls are a canvas's files.open count and files.markRead reasons.
func (s *Server) CanvasCalls(id string) (opened int, markedRead []string) {
	cs := s.canvasStore()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if c, ok := cs.byID[id]; ok {
		return c.Opened, append([]string(nil), c.MarkedRead...)
	}
	return 0, nil
}
