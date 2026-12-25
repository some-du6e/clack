package slack

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/coder/websocket"
	"github.com/some-du6e/clack/internal/slack/tlsfp"
	"github.com/some-du6e/clack/internal/slack/tlsfp/tlsfptest"
)

func TestTransport(t *testing.T) {
	t.Run("CallMultipartFileLikeFormData", testCallMultipartFileLikeFormData)
	t.Run("FailureDetail", testFailureDetail)
	t.Run("AuthFailureStopsAllTraffic", testAuthFailureStopsAllTraffic)
	t.Run("BackoffOnRepeatedFailures", testBackoffOnRepeatedFailures)
	t.Run("MessageKeepsRawFields", testMessageKeepsRawFields)
	t.Run("NoBackoffForUserRetries", testNoBackoffForUserRetries)
	t.Run("TransportProxies", testTransportProxies)
	t.Run("DownloadRangeCancel", testDownloadRangeCancel)
	t.Run("ParseContentRange", testParseContentRange)
	t.Run("DownloadRangeValidators", testDownloadRangeValidators)
	t.Run("DownloadRangeStreams", testDownloadRangeStreams)
	t.Run("SetSessionCookie", testSetSessionCookie)
	t.Run("DesktopCloseSessionSavesAnswerInFlight", testDesktopCloseSessionSavesAnswerInFlight)
	t.Run("DesktopCloseSessionBoundedWait", testDesktopCloseSessionBoundedWait)
	t.Run("PastedCloseSessionNoop", testPastedCloseSessionNoop)
	t.Run("DesktopDrainSessionKeepsPersister", testDesktopDrainSessionKeepsPersister)
}

// timeoutErr is a net.Error that timed out (an XHR timeout's like).
type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

var _ net.Error = timeoutErr{}

// Synthetic: CallMultipartFile types the file part as a browser's FormData
// types a File (Content-Type, the filename's ", CR and LF percent-encoded),
// with the token first; CallMultipart's part stays application/octet-stream.
func testCallMultipartFileLikeFormData(t *testing.T) {
	type part struct{ name, disp, ctype, body string }
	var parts []part
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts = nil
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			t.Errorf("Content-Type %q: %v", r.Header.Get("Content-Type"), err)
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			parts = append(parts, part{p.FormName(), p.Header.Get("Content-Disposition"), p.Header.Get("Content-Type"), string(b)})
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c := New(Creds{Token: "team-tok", TeamURL: srv.URL + "/"})
	f := MultipartFile{Field: "image", Name: "me \"x\"\r\n.png", Type: "image/png", Data: []byte("PNGDATA")}
	if err := c.CallMultipartFile(context.Background(), "users.preparePhoto", nil, f, nil); err != nil {
		t.Fatal(err)
	}
	if len(parts) != 2 || parts[0].name != "token" || parts[0].body != "team-tok" {
		t.Fatalf("parts %+v", parts)
	}
	img := parts[1]
	if img.disp != `form-data; name="image"; filename="me %22x%22%0D%0A.png"` || img.ctype != "image/png" || img.body != "PNGDATA" {
		t.Errorf("image part %+v", img)
	}
	if err := c.CallMultipart(context.Background(), "emoji.add", nil, "image", "a.png", []byte("x"), nil); err != nil {
		t.Fatal(err)
	}
	if len(parts) != 2 || parts[1].ctype != "application/octet-stream" {
		t.Errorf("CallMultipart's part %+v", parts)
	}
}

// Synthetic: FailureDetail gives the log Slack's error code and the HTTP
// status, or what failed before an answer (each refusal its own label: a
// Slack page where a file was asked for, a redirect off Slack, a host
// Clack doesn't load from; an answer that isn't the JSON asked for), and
// nothing a call carried, not even the URL a *url.Error holds.
func testFailureDetail(t *testing.T) {
	status := 200
	body := `{"ok":false,"error":"too_large"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-secret-token", TeamURL: srv.URL + "/"})
	call := func() error { return c.Call(NoBackoff(context.Background()), "users.setPhoto", nil, nil) }
	if got := FailureDetail(call()); got != "error=too_large http=200" {
		t.Errorf("ok:false: %q", got)
	}
	status, body = 503, "upstream secret page"
	err := call()
	if got := FailureDetail(err); got != "http=503" {
		t.Errorf("503: %q", got)
	}
	if err.Error() != "slack users.setPhoto: http 503" {
		t.Errorf("an HTTP error's text changed: %q", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var v struct{ ID string }
	syntaxErr := json.Unmarshal([]byte("<html>be right back</html>"), &v)
	typeErr := json.Unmarshal([]byte(`{"ID": 12}`), &v)
	tokURL := "https://hackclub.slack.com/api/users.setPhoto?token=xoxc-secret-1&id=1000000000001"
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, "ok"},
		{&Error{Method: "m", Code: "bad\x1b[31m code\n<script>"}, "error=bad31mcodescript"},
		{&Error{Method: "m", Code: ""}, "error=?"},
		{fmt.Errorf("wrapped: %w", &Error{Method: "m", Code: "not_found", Status: 200}), "error=not_found http=200"},
		{RateLimited, "http=429 (rate limited)"},
		{ErrSignedOut, "signed out"},
		{context.DeadlineExceeded, "timeout"},
		{ctx.Err(), "canceled"},
		{ErrTooLarge, "response too large"},
		{ErrNotAFile, "answered with a Slack page, not a file"},
		{&url.Error{Op: "Get", URL: tokURL, Err: ErrNotAFile}, "answered with a Slack page, not a file"},
		{&url.Error{Op: "Get", URL: tokURL, Err: &redirectRefused{`slack: refusing redirect off Slack to "bucket.example.net"`}}, "redirect off Slack refused"},
		{ErrUntrustedHost, "refused (not a host Clack loads from)"},
		{ErrBlockedAddr, "refused (not a host Clack loads from)"},
		{fmt.Errorf("slack m: bad json: %w", syntaxErr), "unexpected answer"},
		{typeErr, "unexpected answer"},
		{&transportError{&url.Error{Op: "Post", URL: tokURL, Err: errors.New("read: connection reset by peer")}}, "network error"},
		{&transportError{io.ErrUnexpectedEOF}, "network error"},
		{&url.Error{Op: "Post", URL: tokURL, Err: timeoutErr{}}, "timeout"},
		{NewHTTPError(404, "core: Fetch: http 404"), "http=404"},
		{errors.New("https://files.slack.com/secret?t=xoxc-1 failed"), "failed"},
	} {
		got := FailureDetail(c.err)
		if got != c.want {
			t.Errorf("FailureDetail(%v) = %q, want %q", c.err, got, c.want)
		}
		if strings.Contains(got, "xoxc") || strings.Contains(got, "hackclub") || strings.Contains(got, "bucket") {
			t.Errorf("FailureDetail(%v) carries part of the call: %q", c.err, got)
		}
	}
	if got := FailureDetail(&Error{Code: strings.Repeat("a", 100)}); got != "error="+strings.Repeat("a", 64) {
		t.Errorf("a long code: %q", got)
	}
}

// Synthetic: a SlackRetries call is tried as Slack's API queue tries it
// (apiq.go): up to 3 times after a 429, 503 or 504, a dropped connection
// or internal_error, waiting Retry-After or the schedule's base (60, 15 or
// 1 s) plus its jitter; once after anything else, and once without
// SlackRetries (where a 429 keeps doPost's own loop).
func TestSlackRetriesLikeSlack(t *testing.T) {
	old := RetryUnit
	RetryUnit = time.Millisecond
	t.Cleanup(func() { RetryUnit = old })
	type answer struct {
		status     int
		body       string
		retryAfter string
		hangUp     bool
	}
	ok := answer{200, `{"ok":true}`, "", false}
	for _, c := range []struct {
		what    string
		answers []answer
		retry   bool // SlackRetries
		calls   int
		wantErr string        // FailureDetail of the error, "" for none
		minWait time.Duration // the schedule's wait, the jitter at 0
	}{
		{"503 then ok", []answer{{503, "", "", false}, ok}, true, 2, "", 60 * time.Millisecond},
		{"504 then ok", []answer{{504, "", "", false}, ok}, true, 2, "", 15 * time.Millisecond},
		{"429 with Retry-After", []answer{{429, "", "2", false}, ok}, true, 2, "", 2 * time.Millisecond},
		{"Retry-After capped", []answer{{503, "", "900", false}, ok}, true, 2, "", 180 * time.Millisecond},
		{"internal_error then ok", []answer{{200, `{"ok":false,"error":"internal_error"}`, "", false}, ok}, true, 2, "", time.Millisecond},
		{"hang-up then ok", []answer{{hangUp: true}, ok}, true, 2, "", 0},
		{"503 three times", []answer{{503, "", "", false}, {503, "", "", false}, {503, "", "", false}, ok}, true, 3, "http=503", 120 * time.Millisecond},
		{"500", []answer{{500, "", "", false}, ok}, true, 1, "http=500", 0},
		{"502", []answer{{502, "", "", false}, ok}, true, 1, "http=502", 0},
		{"bad_image", []answer{{200, `{"ok":false,"error":"bad_image"}`, "", false}, ok}, true, 1, "error=bad_image http=200", 0},
		{"ok:false ratelimited", []answer{{200, `{"ok":false,"error":"ratelimited"}`, "", false}, ok}, true, 1, "error=ratelimited http=200", 0},
		{"not JSON", []answer{{200, "<html>", "", false}, ok}, true, 1, "unexpected answer", 0},
		{"503 without SlackRetries", []answer{{503, "", "", false}, ok}, false, 1, "http=503", 0},
	} {
		t.Run(c.what, func(t *testing.T) {
			var mu sync.Mutex
			n := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				mu.Lock()
				a := c.answers[min(n, len(c.answers)-1)]
				n++
				mu.Unlock()
				if a.hangUp {
					if hj, ok := w.(http.Hijacker); ok {
						if conn, _, err := hj.Hijack(); err == nil {
							conn.Close()
							return
						}
					}
				}
				if a.retryAfter != "" {
					w.Header().Set("Retry-After", a.retryAfter)
				}
				w.WriteHeader(a.status)
				w.Write([]byte(a.body))
			}))
			defer srv.Close()
			cl := New(Creds{Token: "team-tok", TeamURL: srv.URL + "/"})
			jitter := retryJitter
			retryJitter = func(attempts, cap int) int { return 0 } // the shortest wait; its range is checked below
			t.Cleanup(func() { retryJitter = jitter })
			ctx := NoBackoff(context.Background())
			if c.retry {
				ctx = SlackRetries(ctx)
			}
			t0 := time.Now()
			err := cl.Call(ctx, "users.setPhoto", nil, nil)
			took := time.Since(t0)
			if got := FailureDetail(err); c.wantErr == "" && err != nil || c.wantErr != "" && got != c.wantErr {
				t.Fatalf("error %v (%q), want %q", err, got, c.wantErr)
			}
			mu.Lock()
			got := n
			mu.Unlock()
			if got != c.calls {
				t.Errorf("%d calls, want %d", got, c.calls)
			}
			if took < c.minWait {
				t.Errorf("took %v, want at least the schedule's %v", took, c.minWait)
			}
		})
	}
}

// Synthetic: getBackoffJittered's range, Math.floor(Math.random()*(n-1))
// with n = min(cap, 5·2^attempts): 0 to 8 s after the first try, 0 to 18
// after the second, and Retry-After read as parseInt reads it.
func TestRetryScheduleLikeSlack(t *testing.T) {
	for attempts, hi := range map[int]int{1: 8, 2: 18} {
		lo, top := 1<<30, -1
		for i := 0; i < 2000; i++ {
			v := retryJitter(attempts, 179)
			lo, top = min(lo, v), max(top, v)
		}
		if lo != 0 || top != hi {
			t.Errorf("attempts %d: jitter %d..%d, want 0..%d", attempts, lo, top, hi)
		}
	}
	if v := retryJitter(5, 10); v < 0 || v > 8 {
		t.Errorf("capped jitter %d", v)
	}
	for in, want := range map[string]int{"": 0, "0": 0, "2": 2, "15": 15, "1.5": 1, "10abc": 10, "abc": 0, "-5": 0,
		"Wed, 21 Oct 2015 07:28:00 GMT": 0} {
		if got := retryAfterSecs(in); got != want {
			t.Errorf("retryAfterSecs(%q) = %d, want %d", in, got, want)
		}
	}
	for _, c := range []struct {
		err      error
		attempts int
		wait     time.Duration
		ok       bool
	}{
		{&HTTPError{Status: 503}, 1, 60 * RetryUnit, true},
		{&HTTPError{Status: 429}, 2, 60 * RetryUnit, true},
		{&HTTPError{Status: 504}, 1, 15 * RetryUnit, true},
		{&HTTPError{Status: 503, RetryAfter: 7}, 1, 7 * RetryUnit, true},
		{&HTTPError{Status: 503, RetryAfter: 500}, 1, 180 * RetryUnit, true},
		{&HTTPError{Status: 503}, 3, 0, false},
		{&Error{Code: "internal_error"}, 1, RetryUnit, true},
		{&transportError{io.EOF}, 1, RetryUnit, true},
		{&transportError{&url.Error{Op: "Get", URL: "https://x.slack.com/", Err: ErrNotAFile}}, 1, 0, false},
		{&transportError{&url.Error{Op: "Get", URL: "https://x.slack.com/", Err: &redirectRefused{"r"}}}, 1, 0, false},
		{&HTTPError{Status: 500}, 1, 0, false},
		{&Error{Code: "ratelimited"}, 1, 0, false},
		{errors.New("other"), 1, 0, false},
	} {
		jitter := retryJitter
		retryJitter = func(int, int) int { return 0 }
		wait, ok := slackRetryWait(c.err, c.attempts)
		retryJitter = jitter
		if ok != c.ok || ok && wait != c.wait {
			t.Errorf("slackRetryWait(%v, %d) = %v %v, want %v %v", c.err, c.attempts, wait, ok, c.wait, c.ok)
		}
	}
}

// Synthetic: a SlackRetries call whose next wait doesn't fit its
// context's deadline isn't tried again: the last error comes back.
func TestSlackRetriesStopAtTheDeadline(t *testing.T) {
	n := 0
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		w.WriteHeader(503)
	}))
	defer srv.Close()
	cl := New(Creds{Token: "team-tok", TeamURL: srv.URL + "/"})
	ctx, cancel := context.WithTimeout(SlackRetries(NoBackoff(context.Background())), 5*time.Second) // 60 s to wait: no
	defer cancel()
	t0 := time.Now()
	err := cl.Call(ctx, "users.setPhoto", nil, nil)
	if FailureDetail(err) != "http=503" || time.Since(t0) > 4*time.Second {
		t.Fatalf("error %v after %v", err, time.Since(t0))
	}
	mu.Lock()
	defer mu.Unlock()
	if n != 1 {
		t.Errorf("%d calls, want 1", n)
	}
}

// Synthetic: a fake Slack that counts requests.

func testAuthFailureStopsAllTraffic(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"ok":false,"error":"invalid_auth"}`))
	}))
	defer srv.Close()
	c := New(Creds{Token: "t", TeamURL: srv.URL + "/"})
	fired := make(chan string, 4)
	c.OnAuthFailed(func(code string) { fired <- code })
	err := c.Call(context.Background(), "conversations.history", nil, nil)
	if !IsAuthError(err) {
		t.Fatalf("first call: %v", err)
	}
	for i := 0; i < 20; i++ {
		if err := c.Call(context.Background(), "conversations.history", nil, nil); !errors.Is(err, ErrSignedOut) {
			t.Fatalf("call after sign-out: %v", err)
		}
		_ = c.Edge(context.Background(), "users/info", map[string]any{}, nil)
	}
	if _, err := c.Download(context.Background(), srv.URL+"/x"); !errors.Is(err, ErrSignedOut) {
		t.Errorf("download after sign-out: %v", err)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("%d requests reached Slack, want 1", n)
	}
	select {
	case code := <-fired:
		if code != "invalid_auth" {
			t.Errorf("code %q", code)
		}
	case <-time.After(time.Second):
		t.Fatal("OnAuthFailed not called")
	}
	select {
	case <-fired:
		t.Error("OnAuthFailed called twice")
	case <-time.After(50 * time.Millisecond):
	}
	if !c.SignedOut() {
		t.Error("SignedOut false")
	}
	// The realtime loop must not even try to connect.
	r := c.NewRTM()
	done := make(chan struct{})
	go func() { r.Run(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("RTM.Run kept running after sign-out")
	}
}

func testBackoffOnRepeatedFailures(t *testing.T) {
	oldBase, oldMax := BackoffBase, BackoffMax
	BackoffBase, BackoffMax = 40*time.Millisecond, 120*time.Millisecond
	defer func() { BackoffBase, BackoffMax = oldBase, oldMax }()
	var hits atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if fail.Load() {
			w.Write([]byte(`{"ok":false,"error":"channel_not_found"}`))
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c := New(Creds{Token: "t", TeamURL: srv.URL + "/"})
	ctx := context.Background()
	call := func() error { return c.Call(ctx, "conversations.history", map[string][]string{"channel": {"C1"}}, nil) }
	for i := 0; i < 50; i++ { // a tight loop: only the first attempt goes out
		if err := call(); err == nil {
			t.Fatal("expected error")
		}
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("tight loop sent %d requests, want 1", n)
	}
	// A different request is not blocked.
	_ = c.Call(ctx, "conversations.history", map[string][]string{"channel": {"C2"}}, nil)
	if n := hits.Load(); n != 2 {
		t.Errorf("other request blocked: %d", n)
	}
	time.Sleep(50 * time.Millisecond) // past the first window (40 ms)
	_ = call()
	if n := hits.Load(); n != 3 {
		t.Errorf("after the window: %d requests, want 3", n)
	}
	_ = call() // second failure doubled the window (80 ms): blocked now
	if n := hits.Load(); n != 3 {
		t.Errorf("retried inside the doubled window: %d", n)
	}
	time.Sleep(130 * time.Millisecond) // capped at 120 ms
	fail.Store(false)
	if err := call(); err != nil {
		t.Fatalf("recovery: %v", err)
	}
	fail.Store(true)
	_ = call() // success reset the state: this failure goes out
	if n := hits.Load(); n != 5 {
		t.Errorf("after success: %d requests, want 5", n)
	}
	if c.SignedOut() {
		t.Error("non-auth errors must not sign out")
	}
}

func testMessageKeepsRawFields(t *testing.T) {
	var m Message
	raw := `{"ts":"1.0","text":"x","metadata":{"event_type":"relay","event_payload":{"user":"U9"}},
		"attachments":[{"id":1,"fallback":"f","extra_field":{"keep":true}}],
		"bot_profile":{"id":"B1","name":"relay","app_id":"A1","user_id":"U8","team_id":"T1"}}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if string(m.Metadata) == "" || len(m.Attachments) != 1 || m.Attachments[0].Fallback != "f" || m.BotProfile.UserID != "U8" {
		t.Errorf("decoded: %+v", m)
	}
	var att []map[string]any
	_ = json.Unmarshal(m.RawAttachments, &att)
	if len(att) != 1 || att[0]["extra_field"] == nil {
		t.Errorf("raw attachments lost fields: %s", m.RawAttachments)
	}
	var bad Message
	if err := json.Unmarshal([]byte(`{"ts":"2.0","attachments":"oops"}`), &bad); err != nil || bad.TS != "2.0" {
		t.Errorf("malformed attachments failed the message: %v", err)
	}
}

func testNoBackoffForUserRetries(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"ok":false,"error":"msg_too_long"}`))
	}))
	defer srv.Close()
	c := New(Creds{Token: "t", TeamURL: srv.URL + "/"})
	_ = c.Call(context.Background(), "chat.postMessage", nil, nil)
	_ = c.Call(NoBackoff(context.Background()), "chat.postMessage", nil, nil)
	if n := hits.Load(); n != 2 {
		t.Errorf("user retry was backed off: %d", n)
	}
}

// Credential-free fetches never dial loopback, private, link-local (cloud
// metadata) or other non-public addresses.
func TestDialControlRefusesPrivate(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:443":               false,
		"127.8.9.10:80":               false,
		"[::1]:443":                   false,
		"169.254.169.254:80":          false, // cloud metadata
		"10.1.2.3:443":                false,
		"172.16.0.1:443":              false,
		"172.31.255.255:443":          false,
		"192.168.1.1:443":             false,
		"100.64.0.1:443":              false,
		"0.0.0.0:443":                 false,
		"[fe80::1]:443":               false,
		"[fc00::1]:443":               false,
		"[fd12:3456::1]:443":          false,
		"[::ffff:127.0.0.1]:443":      false,
		"[::ffff:169.254.169.254]:80": false,
		"[::]:443":                    false,
		"1.1.1.1:443":                 true,
		"151.101.1.140:443":           true,
		"[2606:4700::1111]:443":       true,
		"172.32.0.1:443":              true,
	} {
		err := dialControl("tcp", addr, nil)
		if (err == nil) != ok {
			t.Errorf("dialControl(%s) = %v, want ok=%v", addr, err, ok)
		}
	}
	if PublicIP(netip.Addr{}) {
		t.Error("zero addr is public")
	}
}

// fpHost is the host the fingerprint tests ask for. .invalid never
// resolves (RFC 6761): every connection is redirected to the loopback
// recorder, and if a redirect were missed nothing would reach a real host.
const fpHost = "clack-fp.invalid"

type fpRecorder struct {
	*tlsfptest.Server
	mu     sync.Mutex
	protos []string // r.Proto of each request, with its path
}

// newFPRecorder starts the recorder and points the API and public dialers'
// TCP dial at it, trusting its test CA. Everything above the TCP dial (the
// ClientHello, verification, proxy choice) is the production code.
func newFPRecorder(t *testing.T) *fpRecorder {
	t.Helper()
	ca := tlsfptest.NewCA(t)
	rec := &fpRecorder{}
	rec.Server = tlsfptest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.protos = append(rec.protos, r.Proto+" "+r.URL.Path)
		rec.mu.Unlock()
		switch {
		case r.URL.Path == "/ws":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			c.Close(websocket.StatusNormalClosure, "")
		case strings.HasPrefix(r.URL.Path, "/files-pri/"):
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "file")
		case strings.HasSuffix(r.URL.Path, ".png"):
			w.Header().Set("Content-Type", "image/png")
			io.WriteString(w, "PNG")
		default:
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true}`)
		}
	}), ca.Leaf(t, fpHost))
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != fpHost+":443" {
			return nil, errors.New("fingerprint test dialled " + addr)
		}
		return rec.Dial(network, addr)
	}
	oldAPI, oldPublic := apiDialer, *publicDialer
	apiDialer = &tlsfp.Dialer{Dial: dial, RootCAs: ca.Pool}
	*publicDialer = tlsfp.Dialer{Dial: dial, RootCAs: ca.Pool}
	t.Cleanup(func() {
		apiDialer = oldAPI
		*publicDialer = oldPublic
		publicTransport.CloseIdleConnections()
	})
	return rec
}

// check asserts that the connections made since n hellos ago all sent
// the recorded ClientHello for fpHost, that there was at least one, and
// that every request was HTTP/1.1.
func (rec *fpRecorder) check(t *testing.T, kind string, n int) int {
	t.Helper()
	want, err := tlsfptest.Parse(tlsfp.Record())
	if err != nil {
		t.Fatal(err)
	}
	hs := rec.Hellos()
	if len(hs) <= n {
		t.Errorf("%s: no TLS connection was made", kind)
	}
	for _, h := range hs[n:] {
		got, err := tlsfptest.Parse(h)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if d := tlsfptest.Diff(got, want, fpHost); d != nil {
			t.Errorf("%s: ClientHello differs from the recording: %s", kind, strings.Join(d, "; "))
		}
	}
	rec.mu.Lock()
	for _, p := range rec.protos {
		if !strings.HasPrefix(p, "HTTP/1.1 ") {
			t.Errorf("%s: request over %s", kind, p)
		}
	}
	rec.protos = nil
	rec.mu.Unlock()
	return len(hs)
}

// Every kind of connection Clack makes to Slack sends the recorded
// ClientHello and speaks HTTP/1.1: Web API calls (pasted and desktop
// sessions), edgeapi, multipart calls, uploads, downloads, the realtime
// socket, the sign-in exchange and credential-free CDN fetches. Each kind
// gets a fresh client, so none rides on another's kept-alive connection.
func TestEveryTransportSendsTheRecordedHello(t *testing.T) {
	rec := newFPRecorder(t)
	ctx := context.Background()
	creds := Creds{Token: "xoxc-fp", Cookie: "xoxd-fp", Team: "T1", TeamURL: "https://" + fpHost + "/"}
	client := func(desktop bool) *Client {
		cr := creds
		if desktop {
			cr.Session = SessionDesktop
		}
		c := New(cr)
		c.EdgeURL = "https://" + fpHost + "/edge/"
		return c
	}
	n := 0
	var out map[string]any
	steps := []struct {
		kind string
		run  func() error
	}{
		{"web API", func() error { return client(false).Call(ctx, "auth.test", nil, &out) }},
		{"web API, desktop session", func() error { return client(true).Call(ctx, "auth.test", nil, &out) }},
		{"edgeapi", func() error { return client(false).Edge(ctx, "users/info", map[string]any{}, &out) }},
		{"multipart", func() error {
			return client(false).CallMultipart(ctx, "files.upload", url.Values{}, "file", "a.txt", []byte("x"), &out)
		}},
		{"upload", func() error {
			return client(false).UploadBytes(ctx, "https://"+fpHost+"/upload", "a.txt", []byte("x"), nil)
		}},
		{"download", func() error {
			resp, err := client(false).Download(ctx, "https://"+fpHost+"/files-pri/T1-F1/a.txt")
			if err == nil {
				resp.Body.Close()
			}
			return err
		}},
		{"realtime websocket", func() error {
			r := client(false).NewRTM()
			r.reconnectURL, r.reconnectAt = "wss://"+fpHost+"/ws", ReadClock()
			err := r.once(ctx)
			var ce websocket.CloseError
			if errors.As(err, &ce) && ce.Code == websocket.StatusNormalClosure {
				return nil // the server accepted, then closed
			}
			return err
		}},
		{"sign-in exchange", func() error {
			jar, _ := cookiejar.New(nil)
			resp, err := magicClient(jar).Get("https://" + fpHost + "/api/auth.loginMagicBulk")
			if err == nil {
				resp.Body.Close()
			}
			return err
		}},
		{"public CDN", func() error {
			_, _, err := GetNoCreds(ctx, "https://"+fpHost+"/a.png", 100)
			return err
		}},
	}
	for _, s := range steps {
		if err := s.run(); err != nil {
			t.Errorf("%s: %v", s.kind, err)
		}
		n = rec.check(t, s.kind, n)
	}
}

// The public transport's address guard still runs under TLS: a Slack
// name that resolves to loopback is refused before any handshake.
func TestPublicTransportGuardUnderTLS(t *testing.T) {
	srv := tlsfptest.NewServer(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), tlsfptest.NewCA(t).Leaf(t, "127.0.0.1"))
	_, err := (&http.Client{Transport: publicTransport}).Get(srv.URL + "/")
	if !errors.Is(err, ErrBlockedAddr) {
		t.Fatalf("loopback fetch: %v, want ErrBlockedAddr", err)
	}
	if len(srv.Hellos()) != 0 {
		t.Fatal("a ClientHello reached loopback")
	}
}

// The API transport honours HTTPS_PROXY (through its own CONNECT) and the
// public one never uses a proxy.
func testTransportProxies(t *testing.T) {
	if p := reflect.ValueOf(apiDialer.Proxy).Pointer(); p != reflect.ValueOf(http.ProxyFromEnvironment).Pointer() {
		t.Error("the API dialer doesn't use HTTPS_PROXY")
	}
	if publicDialer.Proxy != nil {
		t.Error("the public dialer uses a proxy, which would bypass its address guard")
	}
	if publicTransport.Proxy != nil {
		if u, _ := publicTransport.Proxy(&http.Request{URL: &url.URL{Scheme: "http", Host: "a.slack-edge.com"}}); u != nil {
			t.Error("the public transport proxies plain http")
		}
	}
	tr := newTransport()
	if tr.DialTLSContext == nil || tr.TLSNextProto == nil || len(tr.TLSNextProto) != 0 || tr.ForceAttemptHTTP2 {
		t.Error("the API transport isn't tlsfp's HTTP/1.1 transport")
	}
}

// rangeFile is a file's bytes, distinct at every offset.
func rangeFile(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/251)
	}
	return b
}

// A file server answering ranges (http.ServeContent, as files.slack.com
// is assumed to) gives the bytes from the offset with a 206, the total
// from Content-Range, and the request carried the cookie, the range and no
// content coding.
func TestDownloadRange206(t *testing.T) {
	data := rangeFile(100_000)
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "v.mp4", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1", TeamURL: srv.URL + "/"})
	for _, tc := range []struct {
		off, end  int64
		want      []byte
		rangeHdr  string
		wantTotal int64
	}{
		{0, -1, data, "bytes=0-", 100_000},
		{70_000, -1, data[70_000:], "bytes=70000-", 100_000},
		{10, 19, data[10:20], "bytes=10-19", 100_000},
	} {
		resp, info, err := c.DownloadRange(context.Background(), srv.URL+"/files-pri/T1-F1/v.mp4", tc.off, tc.end)
		if err != nil {
			t.Fatalf("%d-%d: %v", tc.off, tc.end, err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if info != (RangeInfo{Status: 206, Start: tc.off, Total: tc.wantTotal, Seekable: true}) {
			t.Errorf("%d-%d: %+v, want a seekable 206 from %d of %d", tc.off, tc.end, info, tc.off, tc.wantTotal)
		}
		if !bytes.Equal(b, tc.want) {
			t.Errorf("%d-%d: %d bytes, not the file's from the offset", tc.off, tc.end, len(b))
		}
		if got.Get("Range") != tc.rangeHdr || got.Get("Cookie") == "" || !strings.Contains(got.Get("Cookie"), "xoxd-1") ||
			got.Get("Accept-Encoding") != "identity;q=1, *;q=0" || got.Get("User-Agent") != UserAgent() {
			t.Errorf("%d-%d: sent Range %q, Cookie %q, Accept-Encoding %q, UA %q", tc.off, tc.end, got.Get("Range"), got.Get("Cookie"), got.Get("Accept-Encoding"), got.Get("User-Agent"))
		}
	}
	// past the end: a 416, with the total
	if _, info, err := c.DownloadRange(context.Background(), srv.URL+"/files-pri/T1-F1/v.mp4", 100_000, -1); err == nil || info.Status != 416 || info.Total != 100_000 {
		t.Errorf("past the end: %+v, %v; want a 416 error knowing the total", info, err)
	} else if he := (*HTTPError)(nil); !errors.As(err, &he) || he.Status != 416 {
		t.Errorf("past the end: %v, want an *HTTPError 416", err)
	}
	if _, _, err := c.DownloadRange(context.Background(), srv.URL+"/files-pri/T1-F1/v.mp4", 5, 2); err == nil {
		t.Error("an end before the offset was sent")
	}
}

// A server that ignores Range answers the whole file with a 200: the
// download is that, from byte 0, and not seekable; its size is the
// Content-Length, unknown (-1) for a chunked answer.
func TestDownloadRange200(t *testing.T) {
	data := rangeFile(5000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		if r.URL.Path != "/files-pri/T1-F1/chunked.mp4" {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		}
		w.Write(data) // over 2 KB: chunked without a Content-Length
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1", TeamURL: srv.URL + "/"})
	for name, total := range map[string]int64{"v.mp4": 5000, "chunked.mp4": -1} {
		resp, info, err := c.DownloadRange(context.Background(), srv.URL+"/files-pri/T1-F1/"+name, 1234, -1)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if info != (RangeInfo{Status: 200, Start: 0, Total: total, Seekable: false}) || !bytes.Equal(b, data) {
			t.Errorf("%s: %+v and %d bytes, want the whole file (total %d), not seekable", name, info, len(b), total)
		}
	}
}

// A file URL answering with a page (sign-in) is refused, as Download
// refuses it.
func TestDownloadRangeRefusesHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusPartialContent)
		w.Write([]byte("<html>sign in</html>"))
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1", TeamURL: srv.URL + "/"})
	if _, _, err := c.DownloadRange(context.Background(), srv.URL+"/files-pri/x", 0, -1); !errors.Is(err, ErrNotAFile) {
		t.Errorf("HTML answer: %v, want ErrNotAFile", err)
	}
}

// Signed out, nothing is sent.
func TestDownloadRangeSignedOut(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1", TeamURL: srv.URL + "/"})
	c.markAuth("invalid_auth")
	if _, _, err := c.DownloadRange(context.Background(), srv.URL+"/files-pri/x", 0, -1); !errors.Is(err, ErrSignedOut) {
		t.Errorf("signed out: %v, want ErrSignedOut", err)
	}
	if hits.Load() != 0 {
		t.Errorf("%d requests after sign-out", hits.Load())
	}
}

// The cookie goes only where Download sends it: never to another host,
// never to a Slack page.
func TestDownloadRangeGuards(t *testing.T) {
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1"})
	ctx := context.Background()
	for _, u := range []string{"https://evil.example/x.mp4", "https://files.slack.com.evil.io/x.mp4", "http://files.slack.com/x.mp4", "https://u:p@files.slack.com/x.mp4"} {
		if _, _, err := c.DownloadRange(ctx, u, 0, -1); !errors.Is(err, ErrUntrustedHost) {
			t.Errorf("DownloadRange(%s) = %v, want ErrUntrustedHost", u, err)
		}
	}
	for _, u := range []string{"https://hackclub.slack.com/ssb/redirect", "https://app.slack.com/client/T1/C1", "https://hackclub.slack.com/files/U1/F1/x.mp4"} {
		if _, _, err := c.DownloadRange(ctx, u, 0, -1); !errors.Is(err, ErrNotAFile) {
			t.Errorf("DownloadRange(%s) = %v, want ErrNotAFile", u, err)
		}
	}
}

// A file URL redirecting to a Slack page (/ssb/redirect: the sign-out
// trap) or off Slack is not followed.
func TestDownloadRangeRedirects(t *testing.T) {
	var evilHits atomic.Int32
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { evilHits.Add(1) }))
	defer evil.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/files-pri/ssb":
			http.Redirect(w, r, "https://hackclub.slack.com/ssb/redirect?r=1", http.StatusFound)
		case "/files-pri/off":
			http.Redirect(w, r, evil.URL+"/x.mp4", http.StatusTemporaryRedirect)
		}
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1", TeamURL: srv.URL + "/"})
	if _, _, err := c.DownloadRange(context.Background(), srv.URL+"/files-pri/ssb", 0, -1); !errors.Is(err, ErrNotAFile) {
		t.Errorf("redirect to /ssb/: %v, want ErrNotAFile", err)
	}
	if resp, _, err := c.DownloadRange(context.Background(), srv.URL+"/files-pri/off", 0, -1); err == nil {
		resp.Body.Close()
		t.Error("followed a redirect off Slack")
	}
	if evilHits.Load() != 0 {
		t.Errorf("the other host got %d requests", evilHits.Load())
	}
}

// Cancelling the context ends a download mid-body: the read fails and the
// server sees its request end.
func testDownloadRangeCancel(t *testing.T) {
	ended := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Range", "bytes 0-999999/1000000")
		w.Header().Set("Content-Length", "1000000")
		w.WriteHeader(http.StatusPartialContent)
		w.Write(make([]byte, 1000))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(ended)
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1", TeamURL: srv.URL + "/"})
	ctx, cancel := context.WithCancel(context.Background())
	resp, info, err := c.DownloadRange(ctx, srv.URL+"/files-pri/x", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if !info.Seekable || info.Total != 1_000_000 {
		t.Errorf("%+v", info)
	}
	if _, err := io.ReadFull(resp.Body, make([]byte, 1000)); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Error("the body read on after the context was cancelled")
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the server's request didn't end")
	}
	if _, _, err := c.DownloadRange(ctx, srv.URL+"/files-pri/x", 0, -1); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled context: %v, want context.Canceled", err)
	}
}

func testParseContentRange(t *testing.T) {
	for _, tc := range []struct {
		in                 string
		first, last, total int64
		ok                 bool
	}{
		{"bytes 0-99/100", 0, 99, 100, true},
		{"bytes 20985-24979/24980", 20985, 24979, 24980, true},
		{"bytes 5-9/*", 5, 9, -1, true},
		{"bytes */24980", -1, -1, 24980, true},
		{"BYTES 1-1/2", 1, 1, 2, true},
		{"bytes 5-4/10", 0, 0, 0, false},
		{"bytes 5-10/10", 0, 0, 0, false},
		{"bytes 5-9", 0, 0, 0, false},
		{"items 0-1/2", 0, 0, 0, false},
		{"bytes */*", 0, 0, 0, false},
		{"", 0, 0, 0, false},
	} {
		f, l, n, ok := parseContentRange(tc.in)
		if ok != tc.ok || (ok && (f != tc.first || l != tc.last || n != tc.total)) {
			t.Errorf("%q: %d %d %d %v", tc.in, f, l, n, ok)
		}
	}
}

// The answer's validators come back with it; an error status keeps its
// Retry-After.
func testDownloadRangeValidators(t *testing.T) {
	data := rangeFile(1000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/files-pri/busy" {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "v.mp4", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), bytes.NewReader(data))
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1", TeamURL: srv.URL + "/"})
	resp, info, err := c.DownloadRange(context.Background(), srv.URL+"/files-pri/T1-F1/v.mp4", 10, -1)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if info.ETag != `"v1"` || info.LastModified != "Sun, 01 Nov 2026 00:00:00 GMT" {
		t.Errorf("validators %q %q", info.ETag, info.LastModified)
	}
	_, _, err = c.DownloadRange(context.Background(), srv.URL+"/files-pri/busy", 0, -1)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 503 || he.RetryAfterDuration() != 7*time.Second {
		t.Errorf("a 503: %v, want an HTTPError with Retry-After 7 s", err)
	}
}

// A streaming GET isn't cut by the client's request timeout (a video
// plays for more than a minute); it is cut once its body brings nothing
// for StreamIdleTimeout.
func testDownloadRangeStreams(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Range", "bytes 0-99999/100000")
		w.Header().Set("Content-Length", "100000")
		w.WriteHeader(http.StatusPartialContent)
		n := 10
		if r.URL.Path == "/files-pri/stall" {
			n = 1
		}
		for i := 0; i < n; i++ {
			w.Write(make([]byte, 1000))
			w.(http.Flusher).Flush()
			time.Sleep(60 * time.Millisecond)
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1", TeamURL: srv.URL + "/"})
	c.HTTP.Timeout = 200 * time.Millisecond // shorter than the body takes
	defer func(d time.Duration) { StreamIdleTimeout = d }(StreamIdleTimeout)
	StreamIdleTimeout = 300 * time.Millisecond
	resp, _, err := c.DownloadRange(context.Background(), srv.URL+"/files-pri/slow", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(io.LimitReader(resp.Body, 10000))
	resp.Body.Close()
	if len(got) != 10000 {
		t.Errorf("read %d of the 10,000 bytes sent over 600 ms: the request timeout cut the stream", len(got))
	}
	resp, _, err = c.DownloadRange(context.Background(), srv.URL+"/files-pri/stall", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	_, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if err == nil || time.Since(t0) > 3*time.Second {
		t.Errorf("a stalled body: %v after %v, want cut after about 300 ms", err, time.Since(t0))
	}
}

// TestReadBodyAsReadAll: readBody reads what io.ReadAll reads, whatever
// the length, the hint (right, wrong, none) and how the reader hands the
// bytes over, and stops with the reader's error and what came before it.
func TestReadBodyAsReadAll(t *testing.T) {
	body := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte('a' + i*7%26)
		}
		return b
	}
	for _, n := range []int{0, 1, 511, 8 << 10, 8<<10 + 1, 100_000, 3 << 20, 9<<20 + 17} {
		want := body(n)
		for _, hint := range []int64{-1, int64(n), int64(n) / 3, int64(n) * 2} {
			for name, wrap := range map[string]func(io.Reader) io.Reader{
				"whole": func(r io.Reader) io.Reader { return r },
				"half":  iotest.HalfReader,
				"bytes": iotest.OneByteReader,
				"eof":   iotest.DataErrReader,
			} {
				if name == "bytes" && n > 100_000 {
					continue
				}
				got, err := readBody(wrap(bytes.NewReader(want)), hint)
				if err != nil || !bytes.Equal(got, want) || got == nil {
					t.Fatalf("n %d hint %d %s: %d bytes, err %v (nil %v)", n, hint, name, len(got), err, got == nil)
				}
				if cap(got) > 2*len(got)+8<<10 {
					t.Errorf("n %d hint %d %s: holds a cap of %d for %d bytes", n, hint, name, cap(got), len(got))
				}
			}
		}
	}
	boom := errors.New("synthetic cut")
	for _, n := range []int{0, 5000, 50_000, 5 << 20} {
		want := body(n)
		got, err := readBody(io.MultiReader(bytes.NewReader(want), iotest.ErrReader(boom)), -1)
		if !errors.Is(err, boom) || !bytes.Equal(got, want) {
			t.Errorf("n %d cut: %d bytes, err %v", n, len(got), err)
		}
	}
}

// cutServer answers every request with an answer cut off part way:
// "length" a body shorter than its Content-Length, "chunked" a chunked
// body that stops inside a chunk, "gzip" a gzipped body whose stream
// stops half way (the transport decompresses it), "exact" a cut that
// falls right after a whole 8 KB, readBody's first chunk.
func cutServer(t *testing.T, mode string) *httptest.Server {
	t.Helper()
	payload := []byte(`{"ok":true,"value":"` + strings.Repeat("synthetic ", 20000) + `"}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == "gzip" {
			var z bytes.Buffer
			zw := gzip.NewWriter(&z)
			zw.Write(payload)
			zw.Close()
			cut := z.Bytes()[:z.Len()/2]
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Length", strconv.Itoa(len(cut)))
			w.Write(cut)
			return
		}
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		switch mode {
		case "length":
			fmt.Fprintf(buf, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n", len(payload))
			buf.Write(payload[:len(payload)/2])
		case "exact":
			fmt.Fprintf(buf, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n", len(payload))
			buf.Write(payload[:8<<10])
		case "chunked":
			fmt.Fprintf(buf, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n")
			fmt.Fprintf(buf, "%x\r\n", 10000)
			buf.Write(payload[:10000])
			fmt.Fprintf(buf, "\r\n%x\r\n", 10000)
			buf.Write(payload[10000:15000])
		}
		buf.Flush()
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestReadBodyCutOff: an answer the connection cuts off is an error, as
// io.ReadAll's is, never a whole answer of fewer bytes; through Call it
// is a request no answer came to (transportError), not a parse of a cut
// body. (Reading chunks with io.ReadFull took the body's own
// io.ErrUnexpectedEOF for ReadFull's short read: the end.)
func TestReadBodyCutOff(t *testing.T) {
	for _, mode := range []string{"length", "exact", "chunked", "gzip"} {
		srv := cutServer(t, mode)
		for _, hint := range []bool{true, false} {
			resp, err := http.Get(srv.URL)
			if err != nil {
				t.Fatalf("%s: %v", mode, err)
			}
			cl := resp.ContentLength
			if !hint {
				cl = -1
			}
			got, err := readBody(resp.Body, cl)
			resp.Body.Close()
			if err == nil {
				t.Errorf("%s (hint %v): a cut-off answer read as a whole one of %d bytes", mode, hint, len(got))
			}
		}
		// what io.ReadAll says of the same answer: an error too
		if resp, err := http.Get(srv.URL); err == nil {
			_, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if rerr == nil {
				t.Errorf("%s: io.ReadAll read the cut-off answer whole (the server doesn't cut it)", mode)
			}
		}
		if mode == "gzip" {
			continue // the client's own transport and headers decide gzip: readBody's part is above
		}
		c := New(Creds{Token: "tok", TeamURL: srv.URL + "/team/"})
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		var out struct {
			Value string `json:"value"`
		}
		err := c.Call(ctx, "plain.method", nil, &out)
		cancel()
		var te *transportError
		if !errors.As(err, &te) {
			t.Errorf("%s: Call over a cut-off answer: %v (value %d bytes), want a transport error", mode, err, len(out.Value))
		}
	}
}

// sessionServer is a Slack API that rotates d-s on every answer, the way
// Slack does, and records what each request carried.
type sessionServer struct {
	srv *httptest.Server
	mu  sync.Mutex
	// per request
	cookies, uas []string
	hints        []string
	ds           int
	// extra Set-Cookies for the next answer
	next []*http.Cookie
}

func newSessionServer(t *testing.T) *sessionServer {
	s := &sessionServer{ds: 1794000000}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.cookies = append(s.cookies, r.Header.Get("Cookie"))
		s.uas = append(s.uas, r.Header.Get("User-Agent"))
		s.hints = append(s.hints, r.Header.Get("sec-ch-ua"))
		s.ds++
		http.SetCookie(w, &http.Cookie{Name: "d-s", Value: strconv.Itoa(s.ds), Domain: ".slack.com", Path: "/", Secure: true, HttpOnly: true})
		for _, k := range s.next {
			http.SetCookie(w, k)
		}
		s.next = nil
		s.mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/files-pri/") {
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("png"))
			return
		}
		if r.URL.Path == "/upload" {
			w.Write([]byte("ok"))
			return
		}
		if r.Header.Get("Upgrade") != "" {
			http.Error(w, "no", http.StatusForbidden) // the handshake's headers are all the test needs
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *sessionServer) last() (cookie, ua, hints string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.cookies) - 1
	return s.cookies[n], s.uas[n], s.hints[n]
}

func (s *sessionServer) setNext(cs ...*http.Cookie) {
	s.mu.Lock()
	s.next = cs
	s.mu.Unlock()
}

// every way a client talks to Slack: an API call, a file download, an
// upload and the realtime socket's handshake
func exerciseClient(t *testing.T, c *Client, s *sessionServer) (cookies, uas, hints []string) {
	t.Helper()
	ctx := context.Background()
	add := func() {
		ck, ua, h := s.last()
		cookies, uas, hints = append(cookies, ck), append(uas, ua), append(hints, h)
	}
	if err := c.Call(ctx, "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	add()
	resp, err := c.Download(ctx, s.srv.URL+"/files-pri/T1-F1/x.png")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	add()
	if err := c.UploadBytes(ctx, s.srv.URL+"/upload", "x.txt", []byte("x"), nil); err != nil {
		t.Fatal(err)
	}
	add()
	r := c.NewRTM()
	r.reconnectURL, r.reconnectAt = "ws"+strings.TrimPrefix(s.srv.URL, "http")+"/websocket", ReadClock()
	if err := r.once(ctx); err == nil {
		t.Fatal("handshake should fail against the fake")
	}
	add()
	return
}

// A pasted session: d only (never d-s, whatever Slack sets), Clack's own
// User-Agent (an old creds.json's browser user agent is ignored), no client
// hints, Set-Cookie ignored, nothing written anywhere.
func TestPastedSessionUnchanged(t *testing.T) {
	s := newSessionServer(t)
	legacy := "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/155.0.0.0 Safari/537.36"
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-paste%2F1", CookieDS: "1700000000", TeamURL: s.srv.URL + "/", UserAgent: legacy})
	if ht, ok := c.HTTP.Transport.(honestTransport); !ok {
		t.Errorf("pasted session transport %T, want the plain one behind honestTransport", c.HTTP.Transport)
	} else if _, ok := ht.base.(*http.Transport); !ok {
		t.Errorf("pasted session base transport %T, want the plain one", ht.base)
	}
	saved := false
	c.PersistSession(func(Creds) error { saved = true; return nil })
	s.setNext(&http.Cookie{Name: "d", Value: "xoxd-rotated", Domain: ".slack.com"}, &http.Cookie{Name: "lc", Value: "1"})
	for round := 0; round < 2; round++ {
		cookies, uas, hints := exerciseClient(t, c, s)
		for i := range cookies {
			if cookies[i] != "d=xoxd-paste%2F1" {
				t.Errorf("round %d request %d Cookie = %q, want d only", round, i, cookies[i])
			}
			if uas[i] != UserAgent() {
				t.Errorf("round %d request %d UA = %q, want %q", round, i, uas[i], UserAgent())
			}
			if hints[i] != "" {
				t.Errorf("round %d request %d sent client hints %q", round, i, hints[i])
			}
		}
	}
	c.FlushSession()
	if saved || c.SessionCookie() != "xoxd-paste%2F1" || c.SessionCreds() != c.Creds {
		t.Errorf("pasted session changed: saved %v cookie %q", saved, c.SessionCookie())
	}
}

func desktopCreds(base string) Creds {
	return Creds{Session: SessionDesktop, Token: "xoxc-1", Cookie: "xoxd-mine%2F1", Cookies: "lc=1794000000; d-s=1794000000",
		Team: "T1", UserID: "U1", TeamURL: base + "/"}
}

// A desktop session sends every cookie it has, follows Slack's rotation on
// every kind of request, and sends Clack's own User-Agent everywhere.
func TestDesktopSessionJar(t *testing.T) {
	s := newSessionServer(t)
	c := New(desktopCreds(s.srv.URL))
	cookies, uas, hints := exerciseClient(t, c, s)
	want := []string{
		"d=xoxd-mine%2F1; d-s=1794000000; lc=1794000000",
		"d=xoxd-mine%2F1; d-s=1794000001; lc=1794000000", // d-s rotated by the call
		"d=xoxd-mine%2F1; d-s=1794000002; lc=1794000000", // … and by the download
		"d=xoxd-mine%2F1; d-s=1794000003; lc=1794000000", // … and by the upload
	}
	for i := range want {
		if cookies[i] != want[i] {
			t.Errorf("request %d Cookie = %q, want %q", i, cookies[i], want[i])
		}
		if uas[i] != UserAgent() {
			t.Errorf("request %d UA = %q, want %q", i, uas[i], UserAgent())
		}
		if hints[i] != "" {
			t.Errorf("request %d sent client hints %q", i, hints[i])
		}
	}
	// The socket handshake's answer rotated d-s too.
	if got := c.SessionCreds().Cookies; got != "d-s=1794000004; lc=1794000000" {
		t.Errorf("after the handshake: %q", got)
	}

	// New cookies are kept, deleted ones dropped, a rotated d replaces d,
	// and a deleted d is ignored.
	s.setNext(&http.Cookie{Name: "uc", Value: "u1", Domain: ".slack.com"},
		&http.Cookie{Name: "lc", Value: "", MaxAge: -1},
		&http.Cookie{Name: "d", Value: "xoxd-rotated%2F2", Domain: ".slack.com"})
	if err := c.Call(context.Background(), "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	s.setNext(&http.Cookie{Name: "d", Value: "deleted", Expires: time.Unix(1, 0)},
		&http.Cookie{Name: "bad", Value: strings.Repeat("x", maxCookieValue+1)})
	if err := c.Call(context.Background(), "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(context.Background(), "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	if ck, _, _ := s.last(); ck != "d=xoxd-rotated%2F2; d-s=1794000006; uc=u1" {
		t.Errorf("after rotation Cookie = %q", ck)
	}
	got := c.SessionCreds()
	if got.Cookie != "xoxd-rotated%2F2" || got.Cookies != "d-s=1794000007; uc=u1" || got.Token != "xoxc-1" || !got.Desktop() {
		t.Errorf("SessionCreds = cookie %q others %q", got.Cookie, got.Cookies)
	}
}

// Cookies from anywhere but slack.com (or the client's own API origin, here
// the test server) are never taken in.
func TestDesktopSessionIgnoresOtherHosts(t *testing.T) {
	c := New(desktopCreds("https://hackclub.slack.com"))
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "d", Value: "xoxd-evil"})
		http.SetCookie(w, &http.Cookie{Name: "evil", Value: "1"})
	}))
	defer other.Close()
	req, _ := http.NewRequest(http.MethodGet, other.URL+"/", nil)
	resp, err := c.HTTP.Transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := c.SessionCreds(); got.Cookie != "xoxd-mine%2F1" || strings.Contains(got.Cookies, "evil") {
		t.Errorf("took cookies from another host: %q %q", got.Cookie, got.Cookies)
	}
}

// Rotated cookies reach creds.json, owner-only, debounced: a burst of
// answers is one write.
func TestDesktopSessionPersists(t *testing.T) {
	oldSoon, oldLazy := credsFlushSoon, credsFlushLazy
	credsFlushSoon, credsFlushLazy = 30*time.Millisecond, 150*time.Millisecond
	defer func() { credsFlushSoon, credsFlushLazy = oldSoon, oldLazy }()
	s := newSessionServer(t)
	dir := filepath.Join(t.TempDir(), "clack")
	path := filepath.Join(dir, "creds.json")
	c := New(desktopCreds(s.srv.URL))
	var mu sync.Mutex
	writes := 0
	c.PersistSession(func(nc Creds) error {
		// count the write once the file is there: the wait below reads it
		// as soon as writes > 0 (ci 43413422669 read it mid-write)
		err := WriteCreds(path, nc)
		mu.Lock()
		writes++
		mu.Unlock()
		return err
	})
	for i := 0; i < 5; i++ {
		if err := c.Call(context.Background(), "plain.method", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	// only d-s moved: the lazy debounce
	time.Sleep(60 * time.Millisecond)
	mu.Lock()
	if writes != 0 {
		t.Errorf("%d writes before the lazy debounce", writes)
	}
	mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := writes
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, err := readCredsFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Desktop() || got.Cookie != "xoxd-mine%2F1" || got.Cookies != "d-s=1794000005; lc=1794000000" || got.Token != "xoxc-1" {
		t.Errorf("saved %q %q", got.Cookie, got.Cookies)
	}
	mu.Lock()
	if writes != 1 {
		t.Errorf("%d writes for one burst, want 1", writes)
	}
	mu.Unlock()
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Errorf("creds.json mode %v", fi.Mode().Perm())
		}
		if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
			t.Errorf("config dir mode %v", fi.Mode().Perm())
		}
	}

	// A rotated d is saved soon; FlushSession saves what's pending at once.
	s.setNext(&http.Cookie{Name: "d", Value: "xoxd-rotated%2F2"})
	if err := c.Call(context.Background(), "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	c.FlushSession()
	if got, _ := readCredsFile(path); got.Cookie != "xoxd-rotated%2F2" || got.Cookies != "d-s=1794000006; lc=1794000000" {
		t.Errorf("after flush %q %q", got.Cookie, got.Cookies)
	}
	// Nothing new: no write.
	mu.Lock()
	before := writes
	mu.Unlock()
	c.FlushSession()
	mu.Lock()
	if writes != before {
		t.Error("FlushSession wrote unchanged cookies")
	}
	mu.Unlock()

	// After PersistSession(nil) (sign-out, account switch), nothing is
	// written, however late.
	c.PersistSession(nil)
	if err := c.Call(context.Background(), "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	c.FlushSession()
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	if writes != before {
		t.Error("wrote after PersistSession(nil)")
	}
	mu.Unlock()
}

// readCredsFile is ReadCreds without the host check (the test server is
// http on 127.0.0.1).
func readCredsFile(path string) (Creds, error) {
	var c Creds
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	return c, err
}

func testSetSessionCookie(t *testing.T) {
	p := New(Creds{Token: "xoxc-1", Cookie: "xoxd-a"})
	p.SetSessionCookie("xoxd-b")
	if p.Creds.Cookie != "xoxd-b" || p.cookieHeader() != "d=xoxd-b" {
		t.Errorf("pasted: %q", p.cookieHeader())
	}
	d := New(desktopCreds("https://hackclub.slack.com"))
	d.SetSessionCookie("xoxd-b")
	if d.SessionCookie() != "xoxd-b" || !strings.HasPrefix(d.cookieHeader(), "d=xoxd-b; ") {
		t.Errorf("desktop: %q", d.cookieHeader())
	}
}

// heldServer answers "held.method" only once release is closed, with a
// rotated d. arrived is closed once that request is in flight at the server.
type heldServer struct {
	srv     *httptest.Server
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
	relOnce sync.Once
}

func newHeldServer(t *testing.T) *heldServer {
	h := &heldServer{arrived: make(chan struct{}), release: make(chan struct{})}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "held.method") {
			w.Write([]byte(`{"ok":true}`))
			return
		}
		h.once.Do(func() { close(h.arrived) })
		<-h.release
		http.SetCookie(w, &http.Cookie{Name: "d", Value: "xoxd-rotated", Domain: ".slack.com", Path: "/", Secure: true, HttpOnly: true})
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(func() {
		h.free()
		h.srv.Close()
	})
	return h
}

func (h *heldServer) free() { h.relOnce.Do(func() { close(h.release) }) }

// savedD records every d the persister was handed.
type savedD struct {
	mu sync.Mutex
	ds []string
}

func (s *savedD) save(c Creds) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ds = append(s.ds, c.Cookie)
	return nil
}

func (s *savedD) saw(d string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.ds {
		if v == d {
			return true
		}
	}
	return false
}

// waitUntil polls cond for up to 5 seconds.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// drainWaiting reports whether CloseSession is waiting on an open round trip.
func drainWaiting(c *Client) bool {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()
	return c.sess.idle != nil
}

// Regression: an answer still in flight when the session closes must have
// its rotated d saved. Before CloseSession, FlushSession then
// PersistSession(nil) detached the saver while the answer was out, and the
// rotation was lost.
func testDesktopCloseSessionSavesAnswerInFlight(t *testing.T) {
	oldSoon, oldLazy := credsFlushSoon, credsFlushLazy
	credsFlushSoon, credsFlushLazy = time.Hour, time.Hour // only explicit flushes write
	defer func() { credsFlushSoon, credsFlushLazy = oldSoon, oldLazy }()

	h := newHeldServer(t)
	c := New(desktopCreds(h.srv.URL))
	var saved savedD
	c.PersistSession(saved.save)

	done := make(chan error, 1)
	go func() { done <- c.Call(context.Background(), "held.method", nil, nil) }()
	<-h.arrived

	closed := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		closed <- c.CloseSession(ctx)
	}()
	waitUntil(t, "CloseSession to wait on the open answer", func() bool { return drainWaiting(c) })
	h.free()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-closed; err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	if !saved.saw("xoxd-rotated") {
		t.Fatalf("rotated d not saved before detach; saved d values: %q", saved.ds)
	}
	if c.sess.persist != nil {
		t.Error("CloseSession left the persister attached")
	}
}

// CloseSession never waits past its context: an answer that never comes
// still gets the flush and the detach, and the call returns the context's
// error.
func testDesktopCloseSessionBoundedWait(t *testing.T) {
	oldSoon, oldLazy := credsFlushSoon, credsFlushLazy
	credsFlushSoon, credsFlushLazy = time.Hour, time.Hour
	defer func() { credsFlushSoon, credsFlushLazy = oldSoon, oldLazy }()

	h := newHeldServer(t)
	c := New(desktopCreds(h.srv.URL))
	var saved savedD
	c.PersistSession(saved.save)
	done := make(chan error, 1)
	go func() { done <- c.Call(context.Background(), "held.method", nil, nil) }()
	<-h.arrived

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.CloseSession(ctx); err != context.DeadlineExceeded {
		t.Fatalf("CloseSession = %v, want deadline exceeded", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("CloseSession blocked %v past its deadline", d)
	}
	if c.sess.persist != nil {
		t.Error("persister still attached after a timed-out CloseSession")
	}
	h.free()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if saved.saw("xoxd-rotated") {
		t.Error("a late answer was saved after the detach")
	}
}

// A pasted session has no jar: CloseSession is a no-op.
func testPastedCloseSessionNoop(t *testing.T) {
	s := newSessionServer(t)
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-paste%2F1", CookieDS: "1700000000", TeamURL: s.srv.URL + "/"})
	saved := false
	c.PersistSession(func(Creds) error { saved = true; return nil })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.CloseSession(ctx); err != nil {
		t.Fatal(err)
	}
	if saved {
		t.Error("pasted session saved something")
	}
}

// DrainSession waits for the answer in flight but doesn't detach, so a
// session that is still live keeps saving.
func testDesktopDrainSessionKeepsPersister(t *testing.T) {
	oldSoon, oldLazy := credsFlushSoon, credsFlushLazy
	credsFlushSoon, credsFlushLazy = time.Hour, time.Hour
	defer func() { credsFlushSoon, credsFlushLazy = oldSoon, oldLazy }()

	h := newHeldServer(t)
	c := New(desktopCreds(h.srv.URL))
	var saved savedD
	c.PersistSession(saved.save)
	done := make(chan error, 1)
	go func() { done <- c.Call(context.Background(), "held.method", nil, nil) }()
	<-h.arrived

	drained := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		drained <- c.DrainSession(ctx)
	}()
	waitUntil(t, "DrainSession to wait on the open answer", func() bool { return drainWaiting(c) })
	h.free()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-drained; err != nil {
		t.Fatalf("DrainSession: %v", err)
	}
	if c.sess.persist == nil {
		t.Fatal("DrainSession detached the persister")
	}
	c.FlushSession()
	if !saved.saw("xoxd-rotated") {
		t.Fatalf("rotated d not saved by flush after drain; saved %q", saved.ds)
	}
}
