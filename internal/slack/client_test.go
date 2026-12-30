package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClient(t *testing.T) {
	t.Run("EnterpriseCrossWorkspaceRouting", testEnterpriseCrossWorkspaceRouting)
	t.Run("WebSocketURL", testWebSocketURL)
	t.Run("CallMultipart", testCallMultipart)
	t.Run("DownloadCanvasHTML", testDownloadCanvasHTML)
	t.Run("CanvasCallRefuses", testCanvasCallRefuses)
	t.Run("CanvasCallErrors", testCanvasCallErrors)
	t.Run("CanvasCallAnswerCap", testCanvasCallAnswerCap)
	t.Run("PackEmojiJSONMatchesEncodingJSON", testPackEmojiJSONMatchesEncodingJSON)
	t.Run("DownloadEmailHTML", testDownloadEmailHTML)
	t.Run("ClientAllow", testClientAllow)
}

// Synthetic: a fake Slack with a team and an enterprise host.
func TestAdaptiveRouting(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		host := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[0] // team | ent
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		mu.Lock()
		seen = append(seen, host+":"+method+":"+r.PostForm.Get("token"))
		mu.Unlock()
		switch {
		case method == "org.only" && host == "team":
			w.Write([]byte(`{"ok":false,"error":"team_is_restricted"}`))
		case method == "team.only" && host == "ent":
			w.Write([]byte(`{"ok":false,"error":"enterprise_is_restricted"}`))
		default:
			w.Write([]byte(`{"ok":true,"value":"` + host + `"}`))
		}
	}))
	defer srv.Close()
	c := New(Creds{Token: "team-tok", EnterpriseToken: "ent-tok", EnterpriseID: "E1", TeamURL: srv.URL + "/team/", EnterpriseURL: srv.URL + "/ent/"})
	ctx := context.Background()
	var out struct {
		Value string `json:"value"`
	}
	call := func(m string) string {
		out.Value = ""
		if err := c.Call(ctx, m, nil, &out); err != nil {
			t.Fatalf("%s: %v", m, err)
		}
		return out.Value
	}
	if call("org.only") != "ent" || call("org.only") != "ent" {
		t.Error("org.only not routed to the enterprise host")
	}
	if call("client.counts") != "ent" { // static entMethods
		t.Error("client.counts not on the enterprise host")
	}
	if call("team.only") != "team" || call("plain.method") != "team" {
		t.Error("team methods not on the team host")
	}
	mu.Lock()
	got := strings.Join(seen, " ")
	mu.Unlock()
	// The first org.only call falls back once; the second goes straight to ent.
	want := "team:org.only:team-tok ent:org.only:ent-tok ent:org.only:ent-tok ent:client.counts:ent-tok team:team.only:team-tok team:plain.method:team-tok"
	if got != want {
		t.Errorf("calls:\n got %s\nwant %s", got, want)
	}
}

func testEnterpriseCrossWorkspaceRouting(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		host := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[0]
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		mu.Lock()
		seen = append(seen, host+":"+method+":"+r.PostForm.Get("token"))
		mu.Unlock()
		switch {
		case method == "custom.channelRead" && host == "team":
			w.Write([]byte(`{"ok":false,"error":"channel_not_found"}`))
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()
	c := New(Creds{Token: "team-tok", EnterpriseToken: "ent-tok", EnterpriseID: "E1", TeamURL: srv.URL + "/team/", EnterpriseURL: srv.URL + "/ent/"})
	ctx := context.Background()
	for _, m := range []string{"conversations.history", "conversations.info", "chat.postMessage", "conversations.genericInfo"} {
		if err := c.Call(ctx, m, nil, nil); err != nil {
			t.Fatalf("%s: %v", m, err)
		}
	}
	if err := c.Call(ctx, "custom.channelRead", nil, nil); err != nil {
		t.Fatalf("custom.channelRead: %v", err)
	}
	mu.Lock()
	got := strings.Join(seen, " ")
	mu.Unlock()
	want := "ent:conversations.history:ent-tok ent:conversations.info:ent-tok ent:chat.postMessage:ent-tok ent:conversations.genericInfo:ent-tok team:custom.channelRead:team-tok ent:custom.channelRead:ent-tok"
	if got != want {
		t.Errorf("calls:\n got %s\nwant %s", got, want)
	}
}

func testWebSocketURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":true,"primary_websocket_url":"wss://wss-primary-x.slack.com/","fallback_websocket_url":"wss://wss-backup-x.slack.com/","routing_context":"TE1-2"}`))
	}))
	defer srv.Close()
	c := New(Creds{Token: "team-tok", EnterpriseToken: "ent-tok", EnterpriseID: "E1", Team: "T1", TeamURL: srv.URL + "/", EnterpriseURL: srv.URL + "/"})
	u := c.WebSocketURL(context.Background(), false)
	for _, want := range []string{"wss://wss-primary-x.slack.com/?", "token=ent-tok", "gateway_server=TE1-2", "enterprise_id=E1", "flannel=3"} {
		if !strings.Contains(u, want) {
			t.Errorf("ws url missing %q: %s", want, u)
		}
	}
	if strings.Contains(u, "agent_version%3D1%26") {
		t.Error("agent_version=1 makes the gateway drop the socket")
	}
	if b := c.WebSocketURL(context.Background(), true); !strings.HasPrefix(b, "wss://wss-backup-x.slack.com/?") {
		t.Errorf("fallback url: %s", b)
	}
}

func testCallMultipart(t *testing.T) {
	var got struct {
		token, mode, name, file, fname string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("not multipart: %v", err)
		}
		got.token, got.mode, got.name = r.FormValue("token"), r.FormValue("mode"), r.FormValue("name")
		if f, h, err := r.FormFile("image"); err == nil {
			b := make([]byte, 16)
			n, _ := f.Read(b)
			got.file, got.fname = string(b[:n]), h.Filename
		}
		w.Write([]byte(`{"ok":false,"error":"error_name_taken"}`))
	}))
	defer srv.Close()
	c := New(Creds{Token: "team-tok", TeamURL: srv.URL + "/"})
	err := c.CallMultipart(context.Background(), "emoji.add", map[string][]string{"mode": {"data"}, "name": {"parrot"}}, "image", "parrot.png", []byte("PNGDATA"), nil)
	var se *Error
	if !errors.As(err, &se) || se.Code != "error_name_taken" {
		t.Errorf("error = %v", err)
	}
	if got.token != "team-tok" || got.mode != "data" || got.name != "parrot" || got.file != "PNGDATA" || got.fname != "parrot.png" {
		t.Errorf("multipart fields: %+v", got)
	}
}

// honestRecorder is a fake Slack that keeps every request's headers.
type honestRecorder struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen []honestSeen
}

type honestSeen struct {
	what   string // request kind, from the path
	header http.Header
}

func newHonestRecorder(t *testing.T) *honestRecorder {
	h := &honestRecorder{}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		what := r.URL.Path
		if r.Header.Get("Upgrade") != "" {
			what = "websocket handshake"
		}
		h.mu.Lock()
		h.seen = append(h.seen, honestSeen{what: what, header: r.Header.Clone()})
		h.mu.Unlock()
		switch {
		case what == "websocket handshake":
			http.Error(w, "no", http.StatusForbidden) // the handshake's headers are all the test needs
		case r.URL.Path == "/files-pri/T1-F1/redirect.png":
			http.Redirect(w, r, "/files-pri/T1-F1/x.png", http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/files-pri/"), strings.HasSuffix(r.URL.Path, ".png"):
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("png"))
		case r.URL.Path == "/upload":
			w.Write([]byte("ok"))
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *honestRecorder) take() []honestSeen {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.seen
	h.seen = nil
	return s
}

// checkHonest fails t for any request that claims to be a browser: a
// User-Agent other than Clack's (or holding a browser token), or any
// client hint, fetch-metadata, Origin or Referer header.
func checkHonest(t *testing.T, kind string, seen []honestSeen) {
	t.Helper()
	for _, s := range seen {
		uas := s.header.Values("User-Agent")
		if len(uas) != 1 || uas[0] != UserAgent() {
			t.Errorf("%s %s: User-Agent %q, want exactly %q", kind, s.what, uas, UserAgent())
		}
		for _, ua := range uas {
			if tok := browserToken(ua); tok != "" {
				t.Errorf("%s %s: User-Agent %q contains %q", kind, s.what, ua, tok)
			}
		}
		for k := range s.header {
			if BrowserOnlyHeader(k) {
				t.Errorf("%s %s: sent %s: %q", kind, s.what, k, s.header.Values(k))
			}
		}
	}
}

// Every kind of request Clack makes to Slack, for a pasted session and a
// desktop session: Web API (team and org host, form and multipart),
// edgeapi, file download (and its redirect hop), upload, the realtime
// handshake, a request a caller decorated with browser headers, the
// credential-free CDN fetch and desktop sign-in (exchange, token page,
// auth.test). Not one may carry a browser identity.
func TestNoBrowserDisguise(t *testing.T) {
	ctx := context.Background()
	h := newHonestRecorder(t)
	base := h.srv.URL
	pasted := Creds{Token: "xoxc-1", Cookie: "xoxd-1", Team: "T1", TeamURL: base + "/",
		EnterpriseToken: "xoxc-org", EnterpriseID: "E1", EnterpriseURL: base + "/",
		UserAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/157.0.0.0 Safari/537.36"} // legacy, ignored
	desktop := desktopCreds(base)
	desktop.EnterpriseToken, desktop.EnterpriseID, desktop.EnterpriseURL = "xoxc-org", "E1", base+"/"
	want := []string{
		"/api/plain.method", "/api/files.upload", "/api/edge/E1/users/info",
		"/files-pri/T1-F1/redirect.png", "/files-pri/T1-F1/x.png", "/upload",
		"websocket handshake", "/api/decorated",
	}
	sort.Strings(want)
	for _, kc := range []struct {
		kind  string
		creds Creds
	}{{"pasted", pasted}, {"desktop", desktop}} {
		c := New(kc.creds)
		if err := c.callOn(ctx, "plain.method", false, nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := c.callOn(ctx, "plain.method", true, nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := c.CallMultipart(ctx, "files.upload", nil, "file", "x.txt", []byte("x"), nil); err != nil {
			t.Fatal(err)
		}
		if err := c.Edge(ctx, "users/info", map[string]any{"ids": []string{"U1"}}, nil); err != nil {
			t.Fatal(err)
		}
		resp, err := c.Download(ctx, base+"/files-pri/T1-F1/redirect.png")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if err := c.UploadBytes(ctx, base+"/upload", "x.txt", []byte("x"), nil); err != nil {
			t.Fatal(err)
		}
		r := c.NewRTM()
		r.reconnectURL, r.reconnectAt = "ws"+strings.TrimPrefix(base, "http")+"/websocket", ReadClock()
		if err := r.once(ctx); err == nil {
			t.Fatal("handshake should fail against the fake")
		}
		// A request someone dressed up as Chrome still leaves as Clack.
		req, _ := http.NewRequest(http.MethodPost, base+"/api/decorated", nil)
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/157.0.0.0 Safari/537.36")
		req.Header.Set("sec-ch-ua", `"Chromium";v="157"`)
		req.Header.Set("Sec-CH-UA-Platform", `"Windows"`)
		req.Header.Set("Sec-Fetch-Site", "same-site")
		req.Header.Set("Sec-Fetch-Mode", "cors")
		req.Header.Set("Origin", "https://app.slack.com")
		req.Header.Set("Referer", "https://app.slack.com/client/T1")
		resp, err = c.HTTP.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if req.Header.Get("Origin") == "" {
			t.Error("the transport changed the caller's request instead of a copy")
		}

		seen := h.take()
		var got []string
		have := map[string]bool{}
		for _, s := range seen {
			if !have[s.what] {
				have[s.what] = true
				got = append(got, s.what)
			}
		}
		sort.Strings(got)
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s: request kinds\n got %v\nwant %v", kc.kind, got, want)
		}
		checkHonest(t, kc.kind, seen)
	}

	// Credential-free CDN and image fetches (PublicHTTP), for either kind.
	ht, ok := PublicHTTP.Transport.(honestTransport)
	if !ok || ht.base != http.RoundTripper(publicTransport) {
		t.Fatalf("PublicHTTP.Transport = %T, want honestTransport around publicTransport", PublicHTTP.Transport)
	}
	defer func(rt http.RoundTripper) { PublicHTTP.Transport = rt }(PublicHTTP.Transport)
	PublicHTTP.Transport = honestTransport{rewriteTransport{h.srv}} // publicTransport won't dial loopback
	if _, _, err := GetNoCreds(ctx, "https://a.slack-edge.com/avatar.png", 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FetchPublic(ctx, "https://example.com/picture.png", 1<<20); err != nil {
		t.Fatal(err)
	}
	if seen := h.take(); len(seen) != 2 {
		t.Errorf("public fetches: %d requests, want 2", len(seen))
	} else {
		checkHonest(t, "public", seen)
	}
}

// Desktop sign-in: the magic-link exchange, the token page and auth.test.
func TestNoBrowserDisguiseSignIn(t *testing.T) {
	f := newFakeDesktopSlack(t)
	sets, _ := ParseMagicLink("slack://t08psq7bq/magic-login/abc")
	if _, err := LoginMagic(context.Background(), sets, MagicConfig{}); err != nil {
		t.Fatal(err)
	}
	reqs := f.requests()
	if len(reqs) != 3 {
		t.Fatalf("%d requests, want exchange, token page, auth.test", len(reqs))
	}
	var seen []honestSeen
	for _, r := range reqs {
		u := url.URL{Path: r.URL.Path}
		seen = append(seen, honestSeen{what: u.String(), header: r.Header})
	}
	checkHonest(t, "sign-in", seen)
}

// membersEdge is an edge users/info that answers ids starting with "U"
// (ids in pending are pending the first time they're asked; ids in failing
// make their chunk's request fail) and records what was asked.
type membersEdge struct {
	srv      *httptest.Server
	mu       sync.Mutex
	asked    [][]string
	bodies   []map[string]json.RawMessage
	pending  map[string]int // id -> how many more answers list it pending
	failing  map[string]bool
	inFlight atomic.Int32
	peak     atomic.Int32
}

func newMembersEdge(t *testing.T) (*membersEdge, *Client) {
	e := &membersEdge{pending: map[string]int{}, failing: map[string]bool{}}
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := e.inFlight.Add(1)
		defer e.inFlight.Add(-1)
		for {
			p := e.peak.Load()
			if n <= p || e.peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond) // overlap concurrent chunks
		b, _ := io.ReadAll(r.Body)
		var body map[string]json.RawMessage
		_ = json.Unmarshal(b, &body)
		var up map[string]int
		_ = json.Unmarshal(body["updated_ids"], &up)
		ids := make([]string, 0, len(up))
		for id := range up {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		e.mu.Lock()
		e.asked = append(e.asked, ids)
		e.bodies = append(e.bodies, body)
		var res []User
		var pending, failed []string
		fail := false
		for _, id := range ids {
			switch {
			case e.failing[id]:
				fail = true
			case e.pending[id] > 0:
				e.pending[id]--
				pending = append(pending, id)
			case strings.HasPrefix(id, "U"):
				res = append(res, User{ID: id, Name: strings.ToLower(id)})
			default:
				failed = append(failed, id)
			}
		}
		e.mu.Unlock()
		if fail {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "results": res, "pending_ids": pending, "failed_ids": failed})
	}))
	t.Cleanup(e.srv.Close)
	c := New(Creds{Token: "xoxc-test", UserID: "USELF", Team: "T1"})
	c.EdgeURL = e.srv.URL + "/edge/"
	return e, c
}

func memberIDs(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%07d", prefix, i)
	}
	return out
}

// Slack's fetchMembersById: chunks of 100 ids, two requests at a time,
// each with check_interaction, include_profile_only_users and the ids
// as updated_ids at 0.
func TestMembersInfoChunks(t *testing.T) {
	e, c := newMembersEdge(t)
	ids := memberIDs("U", 250)
	r := c.MembersInfo(context.Background(), ids)
	if r.Err != nil || len(r.Users) != 250 || len(r.Missing) != 0 || len(r.Failed) != 0 {
		t.Fatalf("users %d missing %d failed %d err %v", len(r.Users), len(r.Missing), len(r.Failed), r.Err)
	}
	if len(e.asked) != 3 {
		t.Fatalf("%d requests, want 3", len(e.asked))
	}
	for _, a := range e.asked {
		if len(a) > MembersPerQuery {
			t.Errorf("a request asked for %d ids", len(a))
		}
	}
	if p := e.peak.Load(); p > MembersInFlight {
		t.Errorf("%d requests in flight at once, want at most %d", p, MembersInFlight)
	}
	b := e.bodies[0]
	if string(b["check_interaction"]) != "true" || string(b["include_profile_only_users"]) != "true" {
		t.Errorf("body %v", b)
	}
	var up map[string]int
	_ = json.Unmarshal(b["updated_ids"], &up)
	for id, v := range up {
		if v != 0 {
			t.Errorf("updated_ids[%s] = %d", id, v)
		}
	}
}

// pending_ids are asked again (up to three more rounds); ids users/info
// leaves out are missing; a chunk whose request fails is failed.
func TestMembersInfoPendingMissingFailed(t *testing.T) {
	e, c := newMembersEdge(t)
	e.pending["U0000001"] = 2 // answered on the third ask
	e.pending["U0000002"] = 9 // never: missing after four asks
	e.failing["U0000150"] = true
	ids := append(memberIDs("U", 3), "B0000001")
	ids = append(ids, memberIDs("X", 96)...) // fills the first chunk
	ids = append(ids, "U0000150")            // the second, alone
	t0 := time.Now()
	r := c.MembersInfo(context.Background(), ids)
	got := map[string]bool{}
	for _, u := range r.Users {
		got[u.ID] = true
	}
	if !got["U0000000"] || !got["U0000001"] || got["U0000002"] {
		t.Errorf("users %v", got)
	}
	missing := strings.Join(r.Missing, ",")
	if !strings.Contains(missing, "U0000002") || !strings.Contains(missing, "B0000001") || strings.Contains(missing, "U0000001") {
		t.Errorf("missing %v", r.Missing)
	}
	if len(r.Failed) != 1 || r.Failed[0] != "U0000150" || r.Err == nil {
		t.Errorf("failed %v err %v", r.Failed, r.Err)
	}
	// rounds 500, 1000, 1500 ms apart
	if d := time.Since(t0); d < 2900*time.Millisecond {
		t.Errorf("pending ids asked again after %s, want the three waits (3 s)", d)
	}
	asks := 0
	for _, a := range e.asked {
		for _, id := range a {
			if id == "U0000002" {
				asks++
			}
		}
	}
	if asks != 4 {
		t.Errorf("a pending id was asked %d times, want 4", asks)
	}
}

// TestTruthy: a JSON value as JavaScript's !!value reads it.
func TestTruthy(t *testing.T) {
	for _, c := range []struct {
		v    string
		want bool
	}{
		{"", false}, {"null", false}, {"false", false}, {`""`, false}, {"0", false}, {"-0", false}, {"0.0", false}, {" 0 ", false},
		{"true", true}, {"{}", true}, {"[]", true}, {`"0"`, true}, {`" "`, true}, {"1", true}, {"-1.5", true}, {`{"comment":""}`, true},
	} {
		if got := truthy(json.RawMessage(c.v)); got != c.want {
			t.Errorf("%q: %v, JavaScript %v", c.v, got, c.want)
		}
	}
}

// TestFileInitialCommentKept: a file's initial_comment stays Slack's own
// value, which encodes back as it came.
func TestFileInitialCommentKept(t *testing.T) {
	var f File
	in := `{"id":"F1","initial_comment":{"id":"Fc1","comment":"","created":0,"user":"U1"}}`
	if err := json.Unmarshal([]byte(in), &f); err != nil {
		t.Fatal(err)
	}
	if got := initialComment(&f); got != `{"id":"Fc1","comment":"","created":0,"user":"U1"}` {
		t.Errorf("initial_comment kept as %s", got)
	}
	var none File
	if err := json.Unmarshal([]byte(`{"id":"F1"}`), &none); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(none); json.Valid(b) && containsKey(b, "initial_comment") {
		t.Errorf("a file without one encodes it: %s", b)
	}
}

func containsKey(b []byte, k string) bool {
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	_, ok := m[k]
	return ok
}

// The initial_comment API (red branches stub these).
func truthy(v json.RawMessage) bool { return Truthy(v) }
func initialComment(f *File) string { return string(f.InitialComment) }

// The canvas export is the only HTML Clack accepts with the cookie: from a
// file URL, never redirected to a page, and only if it is Quip's export.
func testDownloadCanvasHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/files-pri/T1-F1/canvas":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<div class="quip-canvas-content"><p class="line">hi</p></div>`))
		case "/files-pri/T1-F2/canvas":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte("<html>sign in</html>"))
		case "/files-pri/T1-F3/canvas":
			http.Redirect(w, r, "/signin", http.StatusFound)
		case "/files-pri/T1-F4/canvas":
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte(`<div class="quip-canvas-content"></div>`))
		default:
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<div class="quip-canvas-content">page</div>`))
		}
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1", TeamURL: srv.URL + "/"})
	ctx := context.Background()
	if s, err := c.DownloadCanvasHTML(ctx, srv.URL+"/files-pri/T1-F1/canvas", 1<<20); err != nil || s == "" {
		t.Fatalf("export: %q %v", s, err)
	}
	if _, err := c.DownloadCanvasHTML(ctx, srv.URL+"/files-pri/T1-F2/canvas", 1<<20); !errors.Is(err, ErrNotACanvas) {
		t.Errorf("sign-in page: %v", err)
	}
	if _, err := c.DownloadCanvasHTML(ctx, srv.URL+"/files-pri/T1-F3/canvas", 1<<20); err == nil {
		t.Error("redirect to a page followed")
	}
	if _, err := c.DownloadCanvasHTML(ctx, srv.URL+"/files-pri/T1-F4/canvas", 1<<20); !errors.Is(err, ErrNotACanvas) {
		t.Errorf("non-HTML type: %v", err)
	}
	if _, err := c.DownloadCanvasHTML(ctx, srv.URL+"/docs/T1/F1", 1<<20); !errors.Is(err, ErrNotAFile) {
		t.Errorf("a docs page: %v", err)
	}
	if _, err := c.DownloadCanvasHTML(ctx, "https://hackclub.slack.com/docs/T1/F1", 1<<20); !errors.Is(err, ErrNotAFile) {
		t.Errorf("a slack.com docs page: %v", err)
	}
	if _, err := c.DownloadCanvasHTML(ctx, "https://evil.example/files-pri/x", 1<<20); !errors.Is(err, ErrUntrustedHost) {
		t.Errorf("foreign host: %v", err)
	}
	if _, err := c.DownloadCanvasHTML(ctx, srv.URL+"/files-pri/T1-F1/canvas", 8); err == nil {
		t.Error("over max accepted")
	}
}

type canvasHit struct {
	host, path, query, ctype, origin, referer, ua, cookie, body string
	method                                                      string
}

func canvasServer(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, func() []canvasHit) {
	t.Helper()
	var mu sync.Mutex
	var hits []canvasHit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		hits = append(hits, canvasHit{host: r.Host, path: r.URL.Path, query: r.URL.RawQuery, ctype: r.Header.Get("Content-Type"),
			origin: r.Header.Get("Origin"), referer: r.Header.Get("Referer"), ua: r.Header.Get("User-Agent"),
			cookie: r.Header.Get("Cookie"), body: string(b), method: r.Method})
		mu.Unlock()
		answer(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []canvasHit {
		mu.Lock()
		defer mu.Unlock()
		return append([]canvasHit(nil), hits...)
	}
}

func TestCanvasCallIsSlacksRequest(t *testing.T) {
	answer := []byte{0x12, 0x02, 0x08, 0x01, 0x7b} // binary, with a "{" in it
	team, teamHits := canvasServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(answer)
	})
	ent, entHits := canvasServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(answer)
	})
	form := []CanvasField{{"thread", "ABCdEfGhIjK"}, {"document", "ABC9"}, {"retry_count", "0"}, {"session", "0123456789ab"},
		{"sequence", "3"}, {"data_binary", "Cgt+/w=="}, {"title", "Plan & café (1) *x* 'y' ~z!"}}

	// in an org: the enterprise host and token (XgZX.Kc's top-level team)
	c := New(Creds{Token: "xoxc-team", Cookie: "xoxd-c", EnterpriseToken: "xoxc-org", EnterpriseID: "E1", Team: "T1",
		TeamURL: team.URL + "/", EnterpriseURL: ent.URL + "/"})
	got, err := c.CanvasCall(context.Background(), "edit-document", form)
	if err != nil || string(got) != string(answer) {
		t.Fatalf("CanvasCall = %x, %v", got, err)
	}
	if n := len(teamHits()); n != 0 {
		t.Errorf("%d calls went to the team host", n)
	}
	h := entHits()
	if len(h) != 1 {
		t.Fatalf("%d calls to the enterprise host", len(h))
	}
	want := "thread=ABCdEfGhIjK&document=ABC9&retry_count=0&session=0123456789ab&sequence=3&data_binary=Cgt%2B%2Fw%3D%3D" +
		"&title=Plan%20%26%20caf%C3%A9%20(1)%20*x*%20'y'%20~z!&token=xoxc-org"
	switch hit := h[0]; {
	case hit.method != http.MethodPost || hit.path != "/canvas/-/edit-document" || hit.query != "_x_version_ts=noversion":
		t.Errorf("%s %s?%s", hit.method, hit.path, hit.query)
	case hit.ctype != "application/x-www-form-urlencoded":
		t.Errorf("content type %q", hit.ctype)
	case hit.body != want:
		t.Errorf("body\n got %s\nwant %s", hit.body, want)
	case hit.origin != "" || hit.referer != "":
		t.Errorf("Origin %q, Referer %q: Clack's honest headers send neither", hit.origin, hit.referer)
	case hit.ua != UserAgent():
		t.Errorf("User-Agent %q, want Clack's %q", hit.ua, UserAgent())
	case !strings.Contains(hit.cookie, "d=xoxd-c"):
		t.Errorf("cookie %q", hit.cookie)
	}

	// a workspace outside an org: the team's
	c = New(Creds{Token: "xoxc-team", Cookie: "xoxd-c", Team: "T1", TeamURL: team.URL + "/"})
	if _, err := c.CanvasCall(context.Background(), "load-data", []CanvasField{{"request_binary", "CgA="}}); err != nil {
		t.Fatal(err)
	}
	if h := teamHits(); len(h) != 1 || h[0].path != "/canvas/-/load-data" || h[0].body != "request_binary=CgA%3D&token=xoxc-team" {
		t.Errorf("team call %+v", h)
	}
}

func testCanvasCallRefuses(t *testing.T) {
	srv, hits := canvasServer(t, func(w http.ResponseWriter, r *http.Request) {})
	c := New(Creds{Token: "t", Cookie: "d", Team: "T1", TeamURL: srv.URL + "/"})
	for _, p := range []string{"run-document-fixers", "save-diagnostics-report", "../api/auth.signout", "load-data/x", ""} {
		if _, err := c.CanvasCall(context.Background(), p, nil); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("CanvasCall(%q) = %v, want ErrNotAllowed", p, err)
		}
	}
	c.Allow = func(method string) bool { return method != CanvasMethod("edit-document") }
	if _, err := c.CanvasCall(context.Background(), "edit-document", nil); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("a client that doesn't allow it: %v", err)
	}
	if n := len(hits()); n != 0 {
		t.Errorf("%d refused calls went out", n)
	}
}

func testCanvasCallErrors(t *testing.T) {
	mode := ""
	srv, _ := canvasServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "json":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"ok":false,"error":"not_allowed_token_type"}`))
		case "json body":
			w.Write([]byte(`{"ok":false,"error":"ratelimited"}`))
		case "json ok":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Write([]byte(`{"ok":true}`))
		case "auth":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"ok":false,"error":"invalid_auth"}`))
		case "409":
			w.WriteHeader(http.StatusConflict)
		case "brace":
			w.Write([]byte("{\x08\x01|")) // a group start for field 15: protobuf, not JSON
		}
	})
	c := New(Creds{Token: "t", Cookie: "d", Team: "T1", TeamURL: srv.URL + "/"})
	call := func(m string) ([]byte, error) {
		mode = m
		return c.CanvasCall(context.Background(), "fetch-latest", []CanvasField{{"request_binary", m}})
	}
	var se *Error
	if _, err := call("json"); !errors.As(err, &se) || se.Code != "not_allowed_token_type" || se.Method != "canvas/fetch-latest" {
		t.Errorf("JSON error: %v", err)
	}
	if _, err := call("json body"); !errors.As(err, &se) || se.Code != "ratelimited" {
		t.Errorf("JSON error without its content type: %v", err)
	}
	var pe *ParseError
	if _, err := call("json ok"); !errors.As(err, &pe) {
		t.Errorf("a JSON answer that isn't an error: %v", err)
	}
	var he *HTTPError
	if _, err := call("409"); !errors.As(err, &he) || he.Status != http.StatusConflict {
		t.Errorf("409: %v", err)
	}
	if b, err := call("brace"); err != nil || string(b) != "{\x08\x01|" {
		t.Errorf("protobuf starting with {: %q, %v", b, err)
	}
	if _, err := call("auth"); !IsAuthError(err) || !c.SignedOut() {
		t.Errorf("invalid_auth: %v, signed out %v", err, c.SignedOut())
	}
	if _, err := call("brace"); !errors.Is(err, ErrSignedOut) {
		t.Errorf("after signing out: %v", err)
	}
}

func TestEncodeURIComponent(t *testing.T) {
	for in, want := range map[string]string{
		"AZaz09-_.!~*'()": "AZaz09-_.!~*'()",
		" +/=&?#%":        "%20%2B%2F%3D%26%3F%23%25",
		"café😀":           "caf%C3%A9%F0%9F%98%80",
		"":                "",
	} {
		if got := encodeURIComponent(in); got != want {
			t.Errorf("encodeURIComponent(%q) = %q, want %q", in, got, want)
		}
	}
}

// A canvas answer past quip's cap is refused, read one byte past it and
// no further: nothing could decode it (the review of B1: the body was
// read whole, as every Web API answer is).
func testCanvasCallAnswerCap(t *testing.T) {
	answer := func(n int) func(w http.ResponseWriter, r *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			chunk := make([]byte, 1<<20)
			for n > 0 {
				k := min(n, len(chunk))
				if _, err := w.Write(chunk[:k]); err != nil {
					return
				}
				n -= k
			}
		}
	}
	big, _ := canvasServer(t, answer(MaxCanvasAnswer+(4<<20)))
	c := New(Creds{Token: "t", Cookie: "d", Team: "T1", TeamURL: big.URL + "/"})
	if b, err := c.CanvasCall(context.Background(), "load-data", []CanvasField{{"request_binary", "big"}}); err == nil || b != nil {
		t.Errorf("an answer 4 MiB over the cap: %d bytes, %v", len(b), err)
	}
	// the control: an answer at the cap is read whole
	at, _ := canvasServer(t, answer(MaxCanvasAnswer))
	c2 := New(Creds{Token: "t", Cookie: "d", Team: "T1", TeamURL: at.URL + "/"})
	if b, err := c2.CanvasCall(context.Background(), "load-data", []CanvasField{{"request_binary", "at"}}); err != nil || len(b) != MaxCanvasAnswer {
		t.Errorf("an answer at the cap: %d bytes, %v", len(b), err)
	}
}

func testPackEmojiJSONMatchesEncodingJSON(t *testing.T) {
	body := `{"ok":true,"cache_ts":"1.0","meta":{"x":[1,{"emoji":"no"}]},"emoji":{` +
		`"party":"https:\/\/emoji.slack-edge.com\/T0\/party\/a.gif",` +
		`"pp":"alias:party", "q\"uote":"https:\/\/e\/q.png",` +
		`"u":"é😀", "skip":null, "num":3, "obj":{"a":"b"},` +
		` "last" : "v"},"categories_version":"5"}`
	var want struct {
		Emoji map[string]any `json:"emoji"`
	}
	if err := json.Unmarshal([]byte(body), &want); err != nil {
		t.Fatal(err)
	}
	packed, n, err := PackEmojiJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	parts := strings.Split(strings.TrimSuffix(packed, "\n"), "\n")
	for i := 0; i+1 < len(parts); i += 2 {
		got[parts[i]] = parts[i+1]
	}
	strs := 0
	for k, v := range want.Emoji {
		s, ok := v.(string)
		if !ok {
			if _, has := got[k]; has {
				t.Errorf("%q: a non-string value was packed", k)
			}
			continue
		}
		strs++
		if got[k] != s {
			t.Errorf("%q = %q, want %q", k, got[k], s)
		}
	}
	if n != strs || len(got) != strs {
		t.Errorf("packed %d (%d), want %d", n, len(got), strs)
	}
	if _, _, err := PackEmojiJSON([]byte(`{"ok":true,"emoji":{"a":"b"`)); err == nil {
		t.Error("truncated JSON accepted")
	}
	if p, n, err := PackEmojiJSON([]byte(`{"ok":true}`)); err != nil || n != 0 || p != "" {
		t.Errorf("no emoji key: %q %d %v", p, n, err)
	}
}

// The email page is read from a file URL with ?iframe=1, and no other HTML
// answer passes for it.
func testDownloadEmailHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch {
		case r.URL.Path == "/files-pri/T1-F1/email" && r.URL.Query().Get("iframe") == "1":
			_, _ = io.WriteString(w, `<html>`+emailPageMark+`Acme News</body></html>`)
		default:
			_, _ = io.WriteString(w, `<html><body>Sign in</body></html>`)
		}
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-test", Cookie: "xoxd-test", TeamURL: srv.URL + "/"})
	ctx := context.Background()
	got, err := c.DownloadEmailHTML(ctx, srv.URL+"/files-pri/T1-F1/email", 1<<20)
	if err != nil || !strings.Contains(got, "Acme News") {
		t.Fatalf("page %q, %v", got, err)
	}
	if _, err := c.DownloadEmailHTML(ctx, srv.URL+"/files-pri/T1-F2/email", 1<<20); !errors.Is(err, ErrNotAnEmail) {
		t.Errorf("a sign-in page: %v", err)
	}
	if _, err := c.DownloadEmailHTML(ctx, srv.URL+"/ssb/redirect", 1<<20); !errors.Is(err, ErrNotAFile) {
		t.Errorf("a non-file URL: %v", err)
	}
}

// SetSignInTransport points the sign-in client (magicClient) at rt for the
// external tests (cookie_signin_fake_test.go: fakeslack imports slack, so
// those tests are package slack_test) and returns the undo.
func SetSignInTransport(rt http.RoundTripper) func() {
	prev := magicTransport
	magicTransport = rt
	return func() { magicTransport = prev }
}

// Client.Allow: a method it doesn't allow (Web API, edge, or a file
// upload) never reaches the server; an allowed one does.
func testClientAllow(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-t", TeamURL: srv.URL + "/", EnterpriseURL: srv.URL + "/"})
	c.EdgeURL = srv.URL + "/edge/"
	c.Allow = func(m string) bool { return m == "users.info" }
	ctx := context.Background()
	if err := c.Call(ctx, "users.prefs.set", nil, nil); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("users.prefs.set: %v, want ErrNotAllowed", err)
	}
	if err := c.Edge(ctx, "users/info", map[string]any{}, nil); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("edge users/info: %v, want ErrNotAllowed", err)
	}
	if err := c.UploadBytes(ctx, srv.URL+"/upload", "a.txt", []byte("x"), nil); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("upload: %v, want ErrNotAllowed", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("%d refused requests reached the server", n)
	}
	if err := c.Call(ctx, "users.info", nil, nil); err != nil {
		t.Errorf("users.info: %v", err)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("the allowed call made %d requests, want 1", n)
	}
}
