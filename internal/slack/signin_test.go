package slack

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack/tlsfp"
	"github.com/some-du6e/clack/internal/slack/tlsfp/tlsfptest"
)

func TestSignInBehavior(t *testing.T) {
	t.Run("SignInValidatesBeforeNetwork", testSignInValidatesBeforeNetwork)
	t.Run("CleanCookie", testCleanCookie)
	t.Run("ExpandPastedTeams", testExpandPastedTeams)
	t.Run("NoSessionEndingMethods", testNoSessionEndingMethods)
	t.Run("LoginDoesNotFetch", testLoginDoesNotFetch)
	t.Run("RefusedMethodSpellings", testRefusedMethodSpellings)
	t.Run("CookieHeaderNeverSendsDS", testCookieHeaderNeverSendsDS)
	t.Run("ParseMagicLinkClassic", testParseMagicLinkClassic)
	t.Run("ParseMagicLinkV2", testParseMagicLinkV2)
	t.Run("LoginMagicGridTokens", testLoginMagicGridTokens)
	t.Run("LoginMagicNoTokenOnPage", testLoginMagicNoTokenOnPage)
	t.Run("ParseIncomingConfig", testParseIncomingConfig)
	t.Run("LoginMagicEnterpriseOrgLinkAndMultiOrg", testLoginMagicEnterpriseOrgLinkAndMultiOrg)
	t.Run("SignInErrorKinds", testSignInErrorKinds)
	t.Run("LoginMagicDPoP", testLoginMagicDPoP)
	t.Run("BoundClientProofs", testBoundClientProofs)
	t.Run("DPoPRejectionStopsTraffic", testDPoPRejectionStopsTraffic)
	t.Run("EnableDPoPMissingKey", testEnableDPoPMissingKey)
	t.Run("ParseDPoPRef", testParseDPoPRef)
	t.Run("AccountKeysAreIsolated", testAccountKeysAreIsolated)
	t.Run("LegacyMigrationDoesNotBreakOtherLegacySession", testLegacyMigrationDoesNotBreakOtherLegacySession)
	t.Run("LegacyMigrationFallsBack", testLegacyMigrationFallsBack)
	t.Run("AccountRefMissingKey", testAccountRefMissingKey)
	t.Run("LoginMagicFailureRemovesKeys", testLoginMagicFailureRemovesKeys)
	t.Run("LoginMagicKeepsOnlyWinningKey", testLoginMagicKeepsOnlyWinningKey)
	t.Run("TwoSignInsUnbindIndependently", testTwoSignInsUnbindIndependently)
	t.Run("AccountRefRejected", testAccountRefRejected)
	t.Run("AccountKeyRoundTripAndFileModes", testAccountKeyRoundTripAndFileModes)
	t.Run("RemoveOnlyAccountKeys", testRemoveOnlyAccountKeys)
	t.Run("EnableDPoPLoadsAccountRef", testEnableDPoPLoadsAccountRef)
	t.Run("LoopbackRefusedOutsideHarness", testLoopbackRefusedOutsideHarness)
	t.Run("HarnessAcceptsLoopbackOnly", testHarnessAcceptsLoopbackOnly)
}

func testSignInValidatesBeforeNetwork(t *testing.T) {
	cases := []struct {
		in   SignInInput
		want string
	}{
		{SignInInput{Token: "xoxc-1", Cookie: "xoxd-1"}, "workspace"},
		{SignInInput{Workspace: "hackclub", Token: "nope", Cookie: "xoxd-1"}, "xoxc-"},
		{SignInInput{Workspace: "hackclub", Token: "xoxc-1", Cookie: "abc"}, "xoxd-"},
	}
	for _, c := range cases {
		_, err := SignIn(context.Background(), c.in)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("SignIn(%+v) = %v, want error mentioning %q", c.in, err, c.want)
		}
	}
}

func testCleanCookie(t *testing.T) {
	cases := map[string]string{
		"xoxd-a/b+c=":         "xoxd-a%2Fb%2Bc%3D",
		"d=xoxd-abc":          "xoxd-abc",
		"xoxd-a%2Fb":          "xoxd-a%2Fb",
		"  xoxd-abc ; Path=/": "xoxd-abc",
		"":                    "",
	}
	for in, want := range cases {
		if got := cleanCookie(in, "d"); got != want {
			t.Errorf("cleanCookie(%q) = %q, want %q", in, got, want)
		}
	}
	if got := cleanCookie("d-s=1794000000", "d-s"); got != "1794000000" {
		t.Errorf("d-s = %q", got)
	}
}

func testExpandPastedTeams(t *testing.T) {
	in := SignInInput{Workspace: "hackclub", Token: `[{"name":"Hack Club","id":"E1","url":"https://hackclub.enterprise.slack.com/","token":"xoxc-org"},{"name":"Hack Club","id":"T1","url":"https://hackclub.slack.com/","token":"xoxc-team"}]`, Cookie: "xoxd-1"}
	if err := expandPastedTeams(&in); err != nil {
		t.Fatal(err)
	}
	if in.Token != "xoxc-team" || in.OrgToken != "xoxc-org" || in.OrgURL != "https://hackclub.enterprise.slack.com/" || in.Workspace != "https://hackclub.slack.com/" {
		t.Fatalf("got %+v", in)
	}
	bare := SignInInput{Workspace: "hackclub", Token: "xoxc-abc"}
	if err := expandPastedTeams(&bare); err != nil || bare.Token != "xoxc-abc" {
		t.Fatalf("bare token changed: %+v %v", bare, err)
	}
	bad := SignInInput{Token: `[{"id":"E1","token":"xoxc-org"}]`}
	if err := expandPastedTeams(&bad); err == nil {
		t.Fatal("want error without a T… team")
	}
	multi := SignInInput{
		Workspace: "mit.enterprise.slack.com",
		Token: `[{"id":"E0","url":"https://other.enterprise.slack.com/","token":"xoxc-other-org"},` +
			`{"id":"E1","url":"https://mit.enterprise.slack.com/","token":"xoxc-mit-org"},` +
			`{"id":"T0","url":"https://other.slack.com/","token":"xoxc-t0","enterprise_id":"E0"},` +
			`{"id":"T1","url":"https://sub1.slack.com/","token":"xoxc-t1","enterprise_id":"E1"}]`,
	}
	if err := expandPastedTeams(&multi); err != nil {
		t.Fatal(err)
	}
	if multi.Token != "xoxc-t1" || multi.OrgToken != "xoxc-mit-org" || multi.OrgURL != "https://mit.enterprise.slack.com/" {
		t.Errorf("multi-org expand = %+v", multi)
	}
}

// Clack must never end the user's Slack session.
func testNoSessionEndingMethods(t *testing.T) {
	c := New(Creds{Token: "t", TeamURL: "http://127.0.0.1:1/"})
	for m := range forbiddenMethods {
		if err := c.Call(context.Background(), m, nil, nil); !errors.Is(err, ErrForbiddenMethod) {
			t.Errorf("Call(%s) = %v, want ErrForbiddenMethod", m, err)
		}
	}
	root := filepath.Join("..", "..")
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, filepath.Join("slack", "client.go")) ||
			// the plugin fetch deny list (signOutMethods) names them only to refuse them
			strings.HasSuffix(p, filepath.Join("jsrt", "boot.go")) {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range []string{"auth.signout", "auth.revoke", "enterpriseSignout"} {
			if strings.Contains(string(b), m) {
				t.Errorf("%s mentions %s", p, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func testLoginDoesNotFetch(t *testing.T) {
	if _, err := Login(context.Background(), "hackclub", "xoxd-synthetic"); !errors.Is(err, ErrLoginUnavailable) {
		t.Errorf("Login = %v", err)
	}
}

// Method names that aren't plain names are refused, so a plugin can't reach
// /api/auth.signout around the exact-name check.
func testRefusedMethodSpellings(t *testing.T) {
	for _, m := range []string{"auth.signout?x=1", "auth.signout/", "../auth.signout", "AUTH.SIGNOUT", "Auth.EnterpriseSignout", "auth.revoke#", "auth.signout ", ""} {
		if !refusedMethod(m) {
			t.Errorf("refusedMethod(%q) = false, want true", m)
		}
	}
	for _, m := range []string{"auth.test", "conversations.history", "users.prefs.get", "client.counts"} {
		if refusedMethod(m) {
			t.Errorf("refusedMethod(%q) = true, want false", m)
		}
	}
}

// d-s is never sent: Slack re-sets it to the current time on every response,
// so a stored one is always stale (docs/SIGNOUT-AUDIT.md).
func testCookieHeaderNeverSendsDS(t *testing.T) {
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-1", CookieDS: "1794000000"})
	if h := c.cookieHeader(); h != "d=xoxd-1" {
		t.Errorf("cookieHeader = %q, want d only", h)
	}
}

// The cookie-only sign-in goes out on the API transport only: every
// connection sends tlsfp's recorded OpenSSL ClientHello (never Go's
// crypto/tls hello) over HTTP/1.1, it makes exactly the token page and one
// auth.test, and it never requests /ssb/redirect, not even when the token
// page redirects there. The TCP dial goes to a loopback recorder that
// answers as app.slack.com and hackclub.slack.com; nothing reaches Slack.
func TestSignInCookieUsesTheRecordedHello(t *testing.T) {
	if magicTransport != nil {
		t.Fatal("a test left magicTransport set: this test needs the real API transport")
	}
	hosts := []string{"app.slack.com", "hackclub.slack.com"}
	ca := tlsfptest.NewCA(t)
	var mu sync.Mutex
	var reqs []string
	redirect := false
	srv := tlsfptest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.Proto+" "+r.Host+" "+r.URL.Path+" cookie="+r.Header.Get("Cookie"))
		red := redirect
		mu.Unlock()
		switch {
		case r.URL.Path == "/auth" && red:
			http.Redirect(w, r, "https://hackclub.slack.com/ssb/redirect", http.StatusFound)
		case r.URL.Path == "/auth":
			io.WriteString(w, `<script>sessionStorage.incomingConfig = JSON.stringify({"teams":{"T1":{"id":"T1","url":"https://hackclub.slack.com/","token":"xoxc-fp-1-2-3abc"}}})</script>`)
		case r.URL.Path == "/api/auth.test":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true,"team_id":"T1","user_id":"U1","url":"https://hackclub.slack.com/"}`)
		default:
			http.NotFound(w, r)
		}
	}), ca.Leaf(t, hosts...))
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		for _, h := range hosts {
			if addr == h+":443" {
				return srv.Dial(network, addr)
			}
		}
		return nil, errors.New("cookie sign-in dialled " + addr)
	}
	old := apiDialer
	apiDialer = &tlsfp.Dialer{Dial: dial, RootCAs: ca.Pool}
	t.Cleanup(func() { apiDialer = old })

	c, err := SignIn(context.Background(), SignInInput{Workspace: "hackclub", Cookie: "d=xoxd-fp%2Fabc; d-s=1794000000"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Token != "xoxc-fp-1-2-3abc" || c.Cookie != "xoxd-fp%2Fabc" || c.Team != "T1" {
		t.Errorf("creds %#v", c)
	}
	mu.Lock()
	got := append([]string(nil), reqs...)
	mu.Unlock()
	want := []string{"HTTP/1.1 app.slack.com /auth cookie=d=xoxd-fp%2Fabc", "HTTP/1.1 hackclub.slack.com /api/auth.test cookie=d=xoxd-fp%2Fabc"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	rec, err := tlsfptest.Parse(tlsfp.Record())
	if err != nil {
		t.Fatal(err)
	}
	hs := srv.Hellos()
	if len(hs) == 0 {
		t.Fatal("no TLS connection")
	}
	for _, h := range hs {
		p, err := tlsfptest.Parse(h)
		if err != nil {
			t.Fatal(err)
		}
		if tlsfptest.Diff(p, rec, hosts[0]) != nil && tlsfptest.Diff(p, rec, hosts[1]) != nil {
			t.Errorf("a ClientHello differs from the recording: %s", strings.Join(tlsfptest.Diff(p, rec, hosts[0]), "; "))
		}
	}

	// the token page redirecting to /ssb/redirect: refused before the
	// request goes out
	mu.Lock()
	redirect, reqs = true, nil
	mu.Unlock()
	if _, err := SignIn(context.Background(), SignInInput{Workspace: "hackclub", Cookie: "xoxd-fp%2Fabc"}); err == nil {
		t.Fatal("signed in through a redirect to /ssb/redirect")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, r := range reqs {
		if strings.Contains(r, "/ssb/") {
			t.Errorf("requested %q", r)
		}
	}
}

// The sign-in client's redirects carry the session Slack just vended, so a
// hop to /ssb/redirect is refused however the path is written: Go's
// ResolveReference removes only literal dot segments, so a Location of
// /x/%2e%2e/ssb/redirect arrives as /x/../ssb/redirect, and a doubled
// slash or a ";…" parameter hides the prefix from a plain comparison, as
// do encodings a server decodes twice and look-alikes NFKC folds.
func TestBannedPageNormalises(t *testing.T) {
	hop := func(target string) error {
		return magicRedirect(&http.Request{URL: mustURL(t, target), Header: http.Header{}}, nil)
	}
	for _, u := range []string{
		"https://hackclub.slack.com/ssb/redirect",
		"https://hackclub.slack.com/ssb/redirect/",
		"https://hackclub.slack.com/SSB/Redirect?x=1",
		"https://hackclub.slack.com/x/../ssb/redirect",
		"https://hackclub.slack.com/x/%2e%2e/ssb/redirect",
		"https://hackclub.slack.com/ssb/%2e/redirect",
		"https://hackclub.slack.com/ssb/%2fredirect",
		"https://hackclub.slack.com/ssb//redirect",
		"https://hackclub.slack.com//ssb/redirect",
		"https://hackclub.slack.com/ssb;x/redirect",
		"https://hackclub.slack.com/ssb/redirect;jsessionid=1",
		// the page once a server decodes twice or three times (a slash, an
		// "r", an "s"), or applies NFKC (a fullwidth slash or backslash,
		// fullwidth letters)
		"https://hackclub.slack.com/ssb/%252fredirect",
		"https://hackclub.slack.com/ssb%252fredirect",
		"https://hackclub.slack.com/ssb/%2572edirect",
		"https://hackclub.slack.com/%2573sb/redirect",
		"https://hackclub.slack.com/%252573sb/redirect",
		"https://hackclub.slack.com/ssb%EF%BC%8Fredirect",
		"https://hackclub.slack.com/ssb%EF%BC%BCredirect",
		"https://hackclub.slack.com/%EF%BD%93%EF%BD%93%EF%BD%82/redirect",
		// a fullwidth or small percent (U+FF05, U+FE6A) NFKC-folds to '%',
		// which a decode→NFKC→decode server reads as an escape: these build
		// the "/" of /ssb/redirect and the "s" of ssb from fullwidth percents
		// (round 5)
		"https://hackclub.slack.com/ssb%EF%BC%852fredirect",
		"https://hackclub.slack.com/%EF%B9%AA2573sb/redirect",
		// and the overlong '/' C0 AF built the same way (round 6)
		"https://hackclub.slack.com/ssb%EF%BC%85c0%EF%BC%85afredirect",
	} {
		if !bannedPage(mustURL(t, u)) {
			t.Errorf("bannedPage(%s) = false, want true", u)
		}
		if hop(u) == nil {
			t.Errorf("sign-in redirect to %s followed", u)
		}
	}
	for _, u := range []string{
		"https://hackclub.slack.com/",
		"https://hackclub.slack.com/checkcookie?redir=%2Fssb%2Fredirect",
		"https://app.slack.com/client/T1/C1",
		"https://slack.com/signin/find",
		"https://hackclub.slack.com/ssb/signin_redirect",
		"https://hackclub.slack.com/ssb/signin",
	} {
		if bannedPage(mustURL(t, u)) {
			t.Errorf("bannedPage(%s) = true, want false", u)
		}
		if err := hop(u); err != nil {
			t.Errorf("sign-in redirect to %s: %v (want followed)", u, err)
		}
	}
}

func testParseMagicLinkClassic(t *testing.T) {
	sets, err := ParseMagicLink("slack://T08PSQ7BQ/magic-login/abc-DEF_123")
	if err != nil {
		t.Fatal(err)
	}
	if len(sets) != 1 || sets[0].BaseDomain != "slack.com" || sets[0].RequiresDPoP ||
		strings.Join(sets[0].Tokens, ",") != "z-app-T08PSQ7BQ-abc-DEF_123" {
		t.Errorf("sets = %+v", sets)
	}
	// KDE's kde-open lowercases the host: the team id comes back upper case.
	sets, err = ParseMagicLink("slack://t08psq7bq/magic-login/abc123/?host=hackclub.enterprise.slack.com&dpop=1")
	if err != nil {
		t.Fatal(err)
	}
	if sets[0].Tokens[0] != "z-app-T08PSQ7BQ-abc123" || sets[0].BaseDomain != "hackclub.enterprise.slack.com" || !sets[0].RequiresDPoP {
		t.Errorf("lowercased: %+v", sets)
	}
	// An org (E) id works too.
	if sets, err := ParseMagicLink("SLACK://E0123456789/magic-login/x1"); err != nil || sets[0].Tokens[0] != "z-app-E0123456789-x1" {
		t.Errorf("org id: %+v %v", sets, err)
	}
}

func testParseMagicLinkV2(t *testing.T) {
	sets, err := ParseMagicLink("slack://login-v2/?0.host=slack.com&0.tokens=aaa_bbb&0.dpop=1&1.host=hackclub.enterprise.slack.com&1.tokens=ccc")
	if err != nil {
		t.Fatal(err)
	}
	if len(sets) != 2 {
		t.Fatalf("sets = %+v", sets)
	}
	if strings.Join(sets[0].Tokens, ",") != "aaa,bbb" || sets[0].BaseDomain != "slack.com" || !sets[0].RequiresDPoP {
		t.Errorf("set 0 = %+v", sets[0])
	}
	if strings.Join(sets[1].Tokens, ",") != "ccc" || sets[1].BaseDomain != "hackclub.enterprise.slack.com" || sets[1].RequiresDPoP {
		t.Errorf("set 1 = %+v", sets[1])
	}
	if _, err := ParseMagicLink("slack://login-v2/?0.host=slack.com"); err == nil {
		t.Error("set without tokens accepted")
	}
	if _, err := ParseMagicLink("slack://login-v2/?0.tokens=a"); err == nil {
		t.Error("set without host accepted")
	}
	if _, err := ParseMagicLink("slack://login-v2/"); err == nil {
		t.Error("empty login-v2 accepted")
	}
}

func TestParseMagicLinkHostile(t *testing.T) {
	for _, raw := range []string{
		"slack://T08PSQ7BQ/magic-login/abc?host=evil.com",
		"slack://T08PSQ7BQ/magic-login/abc?host=slack.com.evil.io",
		"slack://T08PSQ7BQ/magic-login/abc?host=evil.com%2Fslack.com",
		"slack://T08PSQ7BQ/magic-login/abc?host=slack.com:8443",
		"slack://T08PSQ7BQ/magic-login/abc?host=user@slack.com",
		"slack://T08PSQ7BQ/magic-login/abc?host=xn--slck-loa.com",
		"slack://T08PSQ7BQ/magic-login/abc?host=sl%C3%A4ck.com",
		"slack://T08PSQ7BQ/magic-login/abc?host=127.0.0.1",
		"slack://T08PSQ7BQ/magic-login/abc?host=evilslack.com",
		"slack://login-v2/?0.host=slack.com&0.tokens=a&1.host=evil.com&1.tokens=b",
		"slack://login-v2/?0.host=slack.com&0.tokens=a%26x%3D1",
		"slack://login-v2/?0.host=slack.com&0.tokens=a,b",
		"https://slack.com/T08PSQ7BQ/magic-login/abc",
		"slack://channel?team=T1&id=C1",
		"slack://T08PSQ7BQ/magic-login/",
		"",
	} {
		if sets, err := ParseMagicLink(raw); err == nil {
			t.Errorf("ParseMagicLink(%q) = %+v, want an error", raw, sets)
		}
	}
	if IsMagicLink("slack://channel?team=T1&id=C1") || IsMagicLink("https://x/magic-login/a") {
		t.Error("IsMagicLink matched a navigation link")
	}
	if !IsMagicLink(" slack://T08PSQ7BQ/magic-login/abc ") || !IsMagicLink("slack://login-v2/?0.host=slack.com") {
		t.Error("IsMagicLink missed a sign-in link")
	}
}

// rewriteTransport sends every request to srv, keeping the original host in
// X-Orig-Host. The client (and its cookie jar) still sees https://*.slack.com.
type rewriteTransport struct{ srv *httptest.Server }

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	u, _ := url.Parse(rt.srv.URL)
	r2 := r.Clone(r.Context())
	r2.Header.Set("X-Orig-Host", r.URL.Host)
	r2.Header.Set("X-Orig-Scheme", r.URL.Scheme)
	r2.URL.Scheme, r2.URL.Host, r2.Host = u.Scheme, u.Host, ""
	return http.DefaultTransport.RoundTrip(r2)
}

// fakeDesktopSlack is just enough of Slack for desktop sign-in.
type fakeDesktopSlack struct {
	mu        sync.Mutex
	srv       *httptest.Server
	reqs      []*http.Request
	exchange  func(w http.ResponseWriter, r *http.Request)
	bootHTML  string
	rotateDS  int      // d-s value set on every API answer, incremented each time
	authTests []string // "host token" of every auth.test, as the server saw it
}

func (f *fakeDesktopSlack) requests() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*http.Request(nil), f.reqs...)
}

func newFakeDesktopSlack(t *testing.T) *fakeDesktopSlack {
	f := &fakeDesktopSlack{rotateDS: 1794000000,
		bootHTML: `<html><script>(function(){ if (!window.parent) return; sessionStorage.incomingConfig = JSON.stringify({"teams":{"T08PSQ7BQ":{"id":"T08PSQ7BQ","name":"Hack Club","url":"https:\/\/hackclub.slack.com\/","domain":"hackclub","token":"xoxc-vended-1-2-3abc"}}}); window.parent.postMessage('gantry_auth_notify', "https:\/\/app.slack.com"); })();</script></html>`}
	f.exchange = func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "d", Value: "xoxd-vended%2Fabc", Domain: ".slack.com", Path: "/", Secure: true, HttpOnly: true})
		http.SetCookie(w, &http.Cookie{Name: "lc", Value: "1794000000", Domain: ".slack.com", Path: "/", Secure: true})
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "token_results": map[string]any{
			"z-app-T08PSQ7BQ-abc": map[string]any{"team": map[string]any{"id": "T08PSQ7BQ", "url": "https://hackclub.slack.com/"}, "user": "U1"}}})
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reqs = append(f.reqs, r.Clone(context.Background()))
		f.mu.Unlock()
		host := r.Header.Get("X-Orig-Host")
		switch {
		case r.URL.Path == "/api/auth.loginMagicBulk":
			f.exchange(w, r)
		case r.URL.Path == "/auth" && host == "app.slack.com":
			if c, err := r.Cookie("d"); err != nil || c.Value != "xoxd-vended%2Fabc" {
				w.Write([]byte("<html>sign in</html>"))
				return
			}
			w.Write([]byte(f.bootHTML))
		case strings.HasPrefix(r.URL.Path, "/api/"):
			f.mu.Lock()
			f.rotateDS++
			ds := f.rotateDS
			f.mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "d-s", Value: strconv.Itoa(ds), Domain: ".slack.com", Path: "/", Secure: true, HttpOnly: true})
			r.ParseForm()
			if r.URL.Path == "/api/auth.test" {
				f.mu.Lock()
				f.authTests = append(f.authTests, host+" "+r.FormValue("token"))
				f.mu.Unlock()
			}
			switch r.FormValue("token") {
			case "xoxc-vended-1-2-3abc":
				json.NewEncoder(w).Encode(map[string]any{"ok": true, "team_id": "T08PSQ7BQ", "user_id": "U1", "url": "https://hackclub.slack.com/", "enterprise_id": "E1"})
			case "xoxc-org-1-2-3abcd":
				json.NewEncoder(w).Encode(map[string]any{"ok": true, "team_id": "E1", "user_id": "U1", "url": "https://hackclub.enterprise.slack.com/"})
			default:
				json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	magicTransport = rewriteTransport{f.srv}
	t.Cleanup(func() { magicTransport = nil })
	return f
}

func TestLoginMagicExchange(t *testing.T) {
	f := newFakeDesktopSlack(t)
	sets, _ := ParseMagicLink("slack://t08psq7bq/magic-login/abc")
	c, err := LoginMagic(context.Background(), sets, MagicConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Session != SessionDesktop || c.Token != "xoxc-vended-1-2-3abc" || c.Cookie != "xoxd-vended%2Fabc" ||
		c.Team != "T08PSQ7BQ" || c.UserID != "U1" || c.TeamURL != "https://hackclub.slack.com/" || c.UserAgent != "" {
		t.Errorf("creds = %#v (token %q cookie %q)", c, c.Token, c.Cookie)
	}
	if !strings.Contains(c.Cookies, "lc=1794000000") || !strings.Contains(c.Cookies, "d-s=") || strings.Contains(c.Cookies, "d=xoxd") {
		t.Errorf("other cookies = %q", c.Cookies)
	}
	reqs := f.requests()
	if len(reqs) != 3 {
		t.Fatalf("%d requests, want exchange, token page, auth.test", len(reqs))
	}
	ex := reqs[0]
	if ex.Method != http.MethodGet || ex.Header.Get("X-Orig-Host") != "slack.com" || ex.Header.Get("X-Orig-Scheme") != "https" ||
		ex.URL.RawQuery != "magic_tokens=z-app-T08PSQ7BQ-abc&ssb=1" {
		t.Errorf("exchange = %s %s?%s on %s", ex.Method, ex.URL.Path, ex.URL.RawQuery, ex.Header.Get("X-Orig-Host"))
	}
	if ex.Header.Get("Cookie") != "" {
		t.Errorf("exchange sent cookies %q: nothing from the browser may go along", ex.Header.Get("Cookie"))
	}
	for _, r := range reqs {
		if ua := r.Header.Get("User-Agent"); ua != UserAgent() {
			t.Errorf("%s UA = %q, want %q", r.URL.Path, ua, UserAgent())
		}
		if r.Header.Get("sec-ch-ua") != "" {
			t.Errorf("%s sent client hints", r.URL.Path)
		}
	}
	if q := reqs[1]; q.URL.Path != "/auth" || q.URL.RawQuery != "app=client&return_to=%2Fclient%2FT08PSQ7BQ&teams=&iframe=1" || q.Header.Get("X-Orig-Host") != "app.slack.com" ||
		!strings.Contains(q.Header.Get("Cookie"), "d=xoxd-vended%2Fabc") {
		t.Errorf("token page = %s?%s on %s", q.URL.Path, q.URL.RawQuery, q.Header.Get("X-Orig-Host"))
	}
	if q := reqs[2]; q.URL.Path != "/api/auth.test" || q.Header.Get("X-Orig-Host") != "hackclub.slack.com" || !strings.Contains(q.Header.Get("Cookie"), "d=xoxd-vended%2Fabc") {
		t.Errorf("auth.test = %s on %s cookie %q", q.URL.Path, q.Header.Get("X-Orig-Host"), q.Header.Get("Cookie"))
	}
}

func testLoginMagicGridTokens(t *testing.T) {
	f := newFakeDesktopSlack(t)
	f.bootHTML = `<html><script>(function(){ if (!window.parent) return; sessionStorage.incomingConfig = JSON.stringify({"teams":{"E1":{"id":"E1","url":"https:\/\/hackclub.enterprise.slack.com\/","token":"xoxc-org-1-2-3abcd"},"T08PSQ7BQ":{"id":"T08PSQ7BQ","url":"https:\/\/hackclub.slack.com\/","token":"xoxc-vended-1-2-3abc","enterprise_api_token":"xoxc-org-1-2-3abcd"},"T999":{"id":"T999","token":"xoxc-other-1-2-3abc"}}}); window.parent.postMessage('gantry_auth_notify', "https:\/\/app.slack.com"); })();</script></html>`
	sets, _ := ParseMagicLink("slack://T08PSQ7BQ/magic-login/abc")
	c, err := LoginMagic(context.Background(), sets, MagicConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Token != "xoxc-vended-1-2-3abc" || c.EnterpriseToken != "xoxc-org-1-2-3abcd" || c.EnterpriseID != "E1" || c.EnterpriseURL != "https://hackclub.enterprise.slack.com/" {
		t.Errorf("grid creds: team %q org %q %q", c.Token, c.EnterpriseToken, c.EnterpriseURL)
	}
	// One auth.test, with the workspace token: the org token is never sent
	// to auth.test (every Grid sign-out so far followed that call).
	f.mu.Lock()
	tests := append([]string(nil), f.authTests...)
	f.mu.Unlock()
	if strings.Join(tests, ",") != "hackclub.slack.com xoxc-vended-1-2-3abc" {
		t.Errorf("auth.test calls = %v, want one with the workspace token", tests)
	}
}

func TestLoginMagicErrors(t *testing.T) {
	f := newFakeDesktopSlack(t)
	sets, _ := ParseMagicLink("slack://T08PSQ7BQ/magic-login/abc")
	ctx := context.Background()

	f.exchange = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":false,"error":"invalid_magic_token"}`))
	}
	if _, err := LoginMagic(ctx, sets, MagicConfig{}); err == nil || !strings.Contains(err.Error(), "expired or was already used") || !errors.Is(err, ErrMagicLinkUsed) {
		t.Errorf("used link: %v (the sign-in card's short words need ErrMagicLinkUsed)", err)
	}

	f.exchange = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":true,"token_results":{"x":{"auth_redir":"https://hackclub.slack.com/sso/saml/start","reason":"sso"}}}`))
	}
	_, err := LoginMagic(ctx, sets, MagicConfig{})
	var re *MagicRedirectError
	if !errors.As(err, &re) || re.URL != "https://hackclub.slack.com/sso/saml/start" || !strings.Contains(err.Error(), "browser") {
		t.Errorf("auth_redir: %v", err)
	}
	f.exchange = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":true,"token_results":{"x":{"auth_redir":"https://evil.example/phish"}}}`))
	}
	if _, err := LoginMagic(ctx, sets, MagicConfig{}); !errors.As(err, &re) || re.URL != "" {
		t.Errorf("off-Slack auth_redir must not be shown: %v", err)
	}

	f.exchange = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":true,"token_results":{"x":{"team":{"id":"T1","url":"https://evil.example/"}}}}`))
	}
	if _, err := LoginMagic(ctx, sets, MagicConfig{}); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Errorf("off-Slack team url: %v", err)
	}

	// No d cookie vended.
	f.exchange = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":true,"token_results":{"x":{"team":{"id":"T1","url":"https://hackclub.slack.com/"}}}}`))
	}
	if _, err := LoginMagic(ctx, sets, MagicConfig{}); err == nil || !strings.Contains(err.Error(), "session cookie") {
		t.Errorf("no cookie: %v", err)
	}

	// A redirect off Slack is refused.
	f.exchange = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example/x", http.StatusFound)
	}
	if _, err := LoginMagic(ctx, sets, MagicConfig{}); err == nil || !strings.Contains(err.Error(), "refusing redirect") {
		t.Errorf("redirect: %v", err)
	}

	// Nor is one to /ssb/redirect, even on Slack.
	f.exchange = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://hackclub.slack.com/ssb/redirect?x=1", http.StatusFound)
	}
	if _, err := LoginMagic(ctx, sets, MagicConfig{}); err == nil || !strings.Contains(err.Error(), "/ssb/redirect") {
		t.Errorf("redirect to /ssb/redirect: %v", err)
	}
	for _, r := range f.requests() {
		if strings.HasPrefix(r.URL.Path, "/ssb/redirect") {
			t.Errorf("loaded %s", r.URL.Path)
		}
	}

	// A token set built by hand still can't go anywhere but slack.com.
	if _, err := LoginMagic(ctx, []MagicTokenSet{{Tokens: []string{"a"}, BaseDomain: "evil.com"}}, MagicConfig{}); err == nil {
		t.Error("hand-built set for evil.com accepted")
	}
	if _, err := LoginMagic(ctx, []MagicTokenSet{{Tokens: []string{"a&b=1"}, BaseDomain: "slack.com"}}, MagicConfig{}); err == nil {
		t.Error("token with & accepted")
	}
}

func testLoginMagicNoTokenOnPage(t *testing.T) {
	f := newFakeDesktopSlack(t)
	f.bootHTML = "<html>nothing here</html>"
	sets, _ := ParseMagicLink("slack://T08PSQ7BQ/magic-login/abc")
	_, err := LoginMagic(context.Background(), sets, MagicConfig{})
	if err == nil || !strings.Contains(err.Error(), "had no tokens") || !strings.Contains(err.Error(), "app.slack.com/auth") {
		t.Errorf("err = %v", err)
	}
	// Only the token page: never /ssb/redirect or any other page,
	// and no auth.test without a token.
	var paths []string
	for _, r := range f.requests() {
		paths = append(paths, r.Header.Get("X-Orig-Host")+r.URL.Path)
	}
	if strings.Join(paths, " ") != "slack.com/api/auth.loginMagicBulk app.slack.com/auth" {
		t.Errorf("requests = %v", paths)
	}
}

func TestRedactMagicLinks(t *testing.T) {
	for _, s := range []string{
		"slack://T08PSQ7BQ/magic-login/secret-tok-1",
		"https://slack.com/api/auth.loginMagicBulk?magic_tokens=secret-tok-1&ssb=1",
		"slack://login-v2/?0.host=slack.com&0.tokens=secret-tok-1",
		"Cookie: lc=secret-tok-1",
	} {
		if r := Redact(s); strings.Contains(r, "secret-tok-1") {
			t.Errorf("Redact(%q) = %q", s, r)
		}
	}
	in := SignInInput{Link: "slack://T08PSQ7BQ/magic-login/secret-tok-1"}
	if strings.Contains(in.String(), "secret") {
		t.Errorf("SignInInput leaks the link: %s", in)
	}
	c := Creds{Cookies: "lc=secret-tok-1"}
	if strings.Contains(c.String(), "secret") {
		t.Errorf("Creds leaks cookies: %s", c)
	}
}

// The token page's config: the exchange's team first, the org token and
// address apart, and nothing but xoxc- values.
func testParseIncomingConfig(t *testing.T) {
	page := []byte(`<script>sessionStorage.incomingConfig = JSON.stringify({"teams":{` +
		`"E1":{"id":"E1","url":"https:\/\/hackclub.enterprise.slack.com\/","token":"xoxc-org-1"},` +
		`"T2":{"id":"T2","token":"xoxc-two-1"},` +
		`"T1":{"id":"T1","token":"xoxc-one-1","enterprise_api_token":"xoxc-org-1"},` +
		`"T3":{"id":"T3","token":"xoxb-bot-1"}}}); </script>`)
	got := parseIncomingConfig(page, "T1")
	if strings.Join(got.Team, " ") != "xoxc-one-1 xoxc-two-1" || got.Org != "xoxc-org-1" || got.OrgURL != "https://hackclub.enterprise.slack.com/" {
		t.Errorf("T1: %+v", got)
	}
	if got := parseIncomingConfig(page, "t2"); strings.Join(got.Team, " ") != "xoxc-two-1 xoxc-one-1" {
		t.Errorf("t2: %+v", got)
	}
	evil := []byte(`incomingConfig = JSON.stringify({"teams":{"E1":{"id":"E1","url":"https://evil.example/","token":"xoxc-org-1"},"T1":{"id":"T1","token":"xoxc-one-1"}}})`)
	if got := parseIncomingConfig(evil, "T1"); got.OrgURL != "" {
		t.Errorf("off-Slack org url kept: %+v", got)
	}
	for _, bad := range []string{"", "<html>no config</html>", "incomingConfig = JSON.stringify({not json", `incomingConfig = JSON.stringify({"teams":{"T1":{"token":"xoxp-1"}}})`} {
		if got := parseIncomingConfig([]byte(bad), "T1"); len(got.Team) != 0 || got.Org != "" {
			t.Errorf("%q: %+v", bad, got)
		}
	}
}

func testLoginMagicEnterpriseOrgLinkAndMultiOrg(t *testing.T) {
	f := newFakeDesktopSlack(t)
	f.exchange = func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "d", Value: "xoxd-vended%2Fabc", Domain: ".slack.com", Path: "/", Secure: true, HttpOnly: true})
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "token_results": map[string]any{
			"z-app-E01MIT0001-abc": map[string]any{"team": map[string]any{"id": "E01MIT0001", "url": "https://mit.enterprise.slack.com/"}, "user": "U1"},
		}})
	}
	f.bootHTML = `<html><script>sessionStorage.incomingConfig = JSON.stringify({"teams":{` +
		`"E00OTHER01":{"id":"E00OTHER01","url":"https:\/\/other.enterprise.slack.com\/","token":"xoxc-org-other"},` +
		`"E01MIT0001":{"id":"E01MIT0001","url":"https:\/\/mit.enterprise.slack.com\/","token":"xoxc-org-mit"},` +
		`"T00OTHER01":{"id":"T00OTHER01","url":"https:\/\/other.slack.com\/","token":"xoxc-other-1","enterprise_id":"E00OTHER01"},` +
		`"T08PSQ7BQ":{"id":"T08PSQ7BQ","url":"https:\/\/hackclub.slack.com\/","token":"xoxc-vended-1-2-3abc","enterprise_id":"E01MIT0001","enterprise_api_token":"xoxc-org-mit"}` +
		`}});</script></html>`
	// auth.test returns E01MIT0001 for xoxc-vended-1-2-3abc by overriding the server handler.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Header.Get("X-Orig-Host")
		switch {
		case r.URL.Path == "/api/auth.loginMagicBulk":
			f.exchange(w, r)
		case r.URL.Path == "/auth" && host == "app.slack.com":
			w.Write([]byte(f.bootHTML))
		case r.URL.Path == "/api/auth.test":
			r.ParseForm()
			f.mu.Lock()
			f.authTests = append(f.authTests, host+" "+r.FormValue("token"))
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "team_id": "T08PSQ7BQ", "user_id": "U1", "url": "https://hackclub.slack.com/", "enterprise_id": "E01MIT0001"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	magicTransport = rewriteTransport{srv}

	sets, err := ParseMagicLink("slack://E01MIT0001/magic-login/abc")
	if err != nil {
		t.Fatal(err)
	}
	c, err := LoginMagic(context.Background(), sets, MagicConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if c.EnterpriseID != "E01MIT0001" || c.EnterpriseToken != "xoxc-org-mit" || c.EnterpriseURL != "https://mit.enterprise.slack.com/" {
		t.Errorf("enterprise creds = %q %q %q", c.EnterpriseID, c.EnterpriseToken, c.EnterpriseURL)
	}
	if c.Team != "T08PSQ7BQ" || c.TeamURL != "https://hackclub.slack.com/" {
		t.Errorf("team creds = %q %q", c.Team, c.TeamURL)
	}
	f.mu.Lock()
	tests := append([]string(nil), f.authTests...)
	f.mu.Unlock()
	if strings.Join(tests, ",") != "hackclub.slack.com xoxc-vended-1-2-3abc" {
		t.Errorf("auth.test went to %v, want workspace host hackclub.slack.com", tests)
	}

	// enterprise_domain fallback + matching by enterprise host.
	page := []byte(`incomingConfig = JSON.stringify({"teams":{` +
		`"T1":{"id":"T1","url":"https:\/\/sub1.slack.com\/","token":"xoxc-t1","enterprise_id":"E1","enterprise_api_token":"xoxc-e1","enterprise_domain":"acme"}` +
		`}})`)
	pt := parseIncomingConfigFor(page, "", "acme.enterprise.slack.com")
	if pt.Org != "xoxc-e1" || pt.OrgURL != "https://acme.enterprise.slack.com/" || pt.TeamURL != "https://sub1.slack.com/" {
		t.Errorf("enterprise_domain parse = %+v", pt)
	}
}

// The kinds the sign-in card has short words for match with errors.Is and
// leave the error's own text alone (clack login prints it).
func testSignInErrorKinds(t *testing.T) {
	used := magicError("invalid_magic_token")
	if !errors.Is(used, ErrMagicLinkUsed) || errors.Is(used, ErrSlackUnreachable) {
		t.Errorf("%v: Is(ErrMagicLinkUsed) %v", used, errors.Is(used, ErrMagicLinkUsed))
	}
	if want := "that sign-in link has expired or was already used (invalid_magic_token). Links work once and only for a few minutes: get a new one"; used.Error() != want {
		t.Errorf("text changed: %q", used.Error())
	}
	if other := magicError("team_not_found_x"); errors.Is(other, ErrMagicLinkUsed) {
		t.Errorf("%v matched ErrMagicLinkUsed", other)
	}
	inner := &MagicRedirectError{URL: "https://hackclub.slack.com/sso"}
	k := &kindError{fmt.Errorf("wrapped: %w", inner), ErrSlackUnreachable}
	var re *MagicRedirectError
	if !errors.Is(k, ErrSlackUnreachable) || !errors.As(k, &re) || re != inner || k.Error() != "wrapped: "+inner.Error() {
		t.Errorf("kindError: Is %v, As %v, %q", errors.Is(k, ErrSlackUnreachable), re == inner, k.Error())
	}
}

// checkProof verifies a Dpop header: its shape, its signature, and that it
// names method and htu. It returns the claims and the public key.
func checkProof(t *testing.T, p, method, htu string) (map[string]any, *ecdsa.PublicKey) {
	t.Helper()
	parts := strings.Split(p, ".")
	if len(parts) != 3 {
		t.Fatalf("proof has %d parts", len(parts))
	}
	dec := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatalf("not base64url: %v", err)
		}
		return b
	}
	var hdr struct {
		Typ string            `json:"typ"`
		Alg string            `json:"alg"`
		JWK map[string]string `json:"jwk"`
	}
	if err := json.Unmarshal(dec(parts[0]), &hdr); err != nil {
		t.Fatal(err)
	}
	if hdr.Typ != "dpop+jwt" || hdr.Alg != "ES256" || hdr.JWK["kty"] != "EC" || hdr.JWK["crv"] != "P-256" || len(hdr.JWK) != 4 {
		t.Errorf("header %+v", hdr)
	}
	pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(dec(hdr.JWK["x"])), Y: new(big.Int).SetBytes(dec(hdr.JWK["y"]))}
	sig := dec(parts[2])
	if len(sig) != 64 {
		t.Fatalf("signature is %d bytes, want 64 (r||s)", len(sig))
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Error("signature doesn't verify")
	}
	var claims map[string]any
	if err := json.Unmarshal(dec(parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	if len(claims) != 4 || claims["htm"] != method || claims["htu"] != htu || claims["jti"] == "" {
		t.Errorf("claims %v, want htm %s htu %s", claims, method, htu)
	}
	if iat, _ := claims["iat"].(float64); time.Since(time.Unix(int64(iat), 0)) > time.Minute {
		t.Errorf("iat %v", claims["iat"])
	}
	return claims, pub
}

func TestDPoPProofShape(t *testing.T) {
	dir := t.TempDir()
	k, err := loadOrCreateDPoPKey(dir, "slack.com")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse("https://hackclub.slack.com/api/conversations.history?x=1#f")
	p1, _ := k.proof(http.MethodPost, u, false)
	p2, _ := k.proof(http.MethodPost, u, false)
	c1, pub := checkProof(t, p1, "POST", "https://hackclub.slack.com/api/conversations.history")
	c2, _ := checkProof(t, p2, "POST", "https://hackclub.slack.com/api/conversations.history")
	if c1["jti"] == c2["jti"] {
		t.Error("jti repeated")
	}
	ws, _ := url.Parse("https://wss-primary.slack.com/?token=xoxc-secret")
	pw, _ := k.proof(http.MethodGet, ws, true)
	checkProof(t, pw, "GET", "wss://wss-primary.slack.com/")
	if strings.Contains(pw, "secret") {
		t.Error("query in the proof")
	}

	// The same key comes back from disk, owner-only.
	k2, err := loadOrCreateDPoPKey(dir, "SLACK.com")
	if err != nil {
		t.Fatal(err)
	}
	if !k2.priv.PublicKey.Equal(pub) || k2.header != k.header {
		t.Error("key not reloaded")
	}
	p := filepath.Join(dir, "dpop-keys", "slack.com.pem")
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("key file %v %v", fi, err)
		}
		if fi, _ := os.Stat(filepath.Dir(p)); fi.Mode().Perm() != 0o700 {
			t.Errorf("key dir mode %v", fi.Mode().Perm())
		}
	}
	// Another domain, another key.
	k3, _ := loadOrCreateDPoPKey(dir, "hackclub.enterprise.slack.com")
	if k3 == nil || k3.priv.PublicKey.Equal(pub) {
		t.Error("domains share a key")
	}
	for _, d := range []string{"../slack.com", "evil.com", "slack.com/../../x", "", "a/slack.com"} {
		if _, err := loadOrCreateDPoPKey(dir, d); err == nil {
			t.Errorf("key for %q", d)
		}
	}
	if err := os.WriteFile(p, []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateDPoPKey(dir, "slack.com"); err == nil {
		t.Error("a corrupt key was replaced silently")
	}
}

// A dpop=1 link binds: the exchange, the boot page and auth.test carry
// proofs from one key, and the creds say which domain's key.
func testLoginMagicDPoP(t *testing.T) {
	f := newFakeDesktopSlack(t)
	sets, _ := ParseMagicLink("slack://T08PSQ7BQ/magic-login/abc?dpop=1")
	if _, err := LoginMagic(context.Background(), sets, MagicConfig{}); err == nil || !strings.Contains(err.Error(), "DPoP") {
		t.Errorf("no key dir: %v", err)
	}
	n0 := len(f.requests())
	dir := t.TempDir()
	c, err := LoginMagic(context.Background(), sets, MagicConfig{DPoPDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.DPoP, "slack.com:") {
		t.Fatalf("creds DPoP %q, want a per-sign-in key reference", c.DPoP)
	}
	reqs := f.requests()[n0:]
	want := []string{"https://slack.com/api/auth.loginMagicBulk", "https://app.slack.com/auth", "https://hackclub.slack.com/api/auth.test"}
	if len(reqs) != len(want) {
		t.Fatalf("%d requests", len(reqs))
	}
	var key *ecdsa.PublicKey
	for i, r := range reqs {
		_, pub := checkProof(t, r.Header.Get("Dpop"), r.Method, want[i])
		if key != nil && !key.Equal(pub) {
			t.Errorf("request %d used another key", i)
		}
		key = pub
	}
	_, id, _ := parseDPoPRef(c.DPoP)
	if _, err := os.Stat(dpopAccountKeyPath(dir, id)); err != nil {
		t.Error(err)
	}
	if keyFileExists(filepath.Join(dir, "dpop-keys", "slack.com.pem")) {
		t.Error("a new sign-in wrote the shared slack.com key")
	}
	// Unbound links send no proof at all.
	n0 = len(f.requests())
	sets, _ = ParseMagicLink("slack://T08PSQ7BQ/magic-login/abc")
	if c, err := LoginMagic(context.Background(), sets, MagicConfig{DPoPDir: dir}); err != nil || c.DPoP != "" {
		t.Fatalf("unbound: %v %q", err, c.DPoP)
	}
	for _, r := range f.requests()[n0:] {
		if r.Header.Get("Dpop") != "" {
			t.Errorf("unbound %s sent a proof", r.URL.Path)
		}
	}
}

type dpopServer struct {
	srv   *httptest.Server
	hits  atomic.Int32
	mu    sync.Mutex
	proof []string
	path  []string
	// answer, when set, writes the response
	answer func(w http.ResponseWriter, r *http.Request) bool
}

func newDPoPServer(t *testing.T) *dpopServer {
	s := &dpopServer{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		s.proof = append(s.proof, r.Header.Get("Dpop"))
		s.path = append(s.path, r.URL.Path)
		ans := s.answer
		s.mu.Unlock()
		if ans != nil && ans(w, r) {
			return
		}
		if strings.HasPrefix(r.URL.Path, "/files-pri/") {
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("png"))
			return
		}
		if r.Header.Get("Upgrade") != "" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *dpopServer) lastProof() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.proof[len(s.proof)-1]
}

func boundClient(t *testing.T, s *dpopServer, dir string) *Client {
	t.Helper()
	cr := desktopCreds(s.srv.URL)
	cr.DPoP = "slack.com"
	return New(cr)
}

func testBoundClientProofs(t *testing.T) {
	s := newDPoPServer(t)
	dir := t.TempDir()
	if _, err := loadOrCreateDPoPKey(dir, "slack.com"); err != nil {
		t.Fatal(err)
	}
	c := boundClient(t, s, dir)
	ctx := context.Background()
	// Until the key is loaded, nothing is sent.
	err := c.Call(ctx, "plain.method", nil, nil)
	var de *DPoPError
	if !errors.As(err, &de) || s.hits.Load() != 0 {
		t.Fatalf("before EnableDPoP: %v, %d requests", err, s.hits.Load())
	}
	if err := c.EnableDPoP(dir); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(NoBackoff(ctx), "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	checkProof(t, s.lastProof(), "POST", s.srv.URL+"/api/plain.method")
	// The websocket handshake carries one, named by its ws:// URL.
	r := c.NewRTM()
	r.reconnectURL, r.reconnectAt = "ws"+strings.TrimPrefix(s.srv.URL, "http")+"/websocket?token=x", ReadClock()
	_ = r.once(ctx)
	checkProof(t, s.lastProof(), "GET", "ws"+strings.TrimPrefix(s.srv.URL, "http")+"/websocket")
	// File downloads don't (not in the evidence).
	resp, err := c.Download(ctx, s.srv.URL+"/files-pri/T1-F1/x.png")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if s.lastProof() != "" {
		t.Error("download carried a proof")
	}
}

// dpop-unbind deletes the key, stops the proofs and saves the creds unbound.
func TestDPoPUnbind(t *testing.T) {
	s := newDPoPServer(t)
	dir := t.TempDir()
	loadOrCreateDPoPKey(dir, "slack.com")
	c := boundClient(t, s, dir)
	if err := c.EnableDPoP(dir); err != nil {
		t.Fatal(err)
	}
	var saved atomic.Value
	c.PersistSession(func(nc Creds) error { saved.Store(nc); return nil })
	s.answer = func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("dpop-unbind", "true")
		return false
	}
	ctx := context.Background()
	if err := c.Call(ctx, "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.answer = nil
	s.mu.Unlock()
	if err := c.Call(ctx, "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	if s.lastProof() != "" {
		t.Error("still sending proofs after dpop-unbind")
	}
	if _, err := os.Stat(filepath.Join(dir, "dpop-keys", "slack.com.pem")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("key file kept: %v", err)
	}
	c.FlushSession()
	if nc, _ := saved.Load().(Creds); nc.DPoP != "" || nc.Token == "" {
		t.Errorf("saved creds DPoP %q", nc.DPoP)
	}
}

// A rejected proof ends the session's traffic at once: one request, a
// clear error, no retries (calls, other methods, the socket).
func testDPoPRejectionStopsTraffic(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer func(w http.ResponseWriter, r *http.Request) bool
	}{
		{"401", func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("WWW-Authenticate", `DPoP error="invalid_dpop_proof", algs="ES256"`)
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"ok":false,"error":"invalid_auth"}`))
			return true
		}},
		{"error code", func(w http.ResponseWriter, r *http.Request) bool {
			w.Write([]byte(`{"ok":false,"error":"invalid_dpop_proof"}`))
			return true
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newDPoPServer(t)
			s.answer = tc.answer
			dir := t.TempDir()
			loadOrCreateDPoPKey(dir, "slack.com")
			c := boundClient(t, s, dir)
			fired := make(chan string, 2)
			c.OnAuthFailed(func(code string) { fired <- code })
			if err := c.EnableDPoP(dir); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			c.Call(ctx, "plain.method", nil, nil)
			for i := 0; i < 5; i++ {
				c.Call(NoBackoff(ctx), "other.method", nil, nil)
			}
			r := c.NewRTM()
			r.reconnectURL, r.reconnectAt = "ws"+strings.TrimPrefix(s.srv.URL, "http")+"/websocket", ReadClock()
			r.once(ctx)
			if n := s.hits.Load(); n != 1 {
				t.Errorf("%d requests reached Slack, want 1", n)
			}
			if !c.SignedOut() {
				t.Error("not signed out")
			}
			select {
			case code := <-fired:
				if !strings.Contains(code, "dpop") {
					t.Errorf("code %q", code)
				}
			case <-time.After(time.Second):
				t.Error("OnAuthFailed not called")
			}
		})
	}
}

// A bound session whose key is gone sends nothing and says why.
func testEnableDPoPMissingKey(t *testing.T) {
	s := newDPoPServer(t)
	c := boundClient(t, s, "")
	fired := make(chan string, 1)
	c.OnAuthFailed(func(code string) { fired <- code })
	err := c.EnableDPoP(t.TempDir())
	var de *DPoPError
	if !errors.As(err, &de) || !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), "sign in again") {
		t.Errorf("err %v", err)
	}
	if err := c.Call(context.Background(), "plain.method", nil, nil); err == nil || s.hits.Load() != 0 {
		t.Errorf("sent without a key: %v, %d", err, s.hits.Load())
	}
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Error("OnAuthFailed not called")
	}
	// Unbound sessions have nothing to enable.
	if err := New(desktopCreds(s.srv.URL)).EnableDPoP(""); err != nil {
		t.Error(err)
	}
}

// accountRef is a well-formed account reference for test use.
const accountRef = "slack.com:0123456789abcdef0123456789abcdef"

func refClient(t *testing.T, s *dpopServer, ref string) *Client {
	t.Helper()
	cr := desktopCreds(s.srv.URL)
	cr.DPoP = ref
	return New(cr)
}

func unbindResponse() *http.Response {
	return &http.Response{Header: http.Header{"Dpop-Unbind": []string{"true"}}}
}

// accountKeyFiles lists the per-sign-in key files under dir.
func accountKeyFiles(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(dir, "dpop-keys", "accounts"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

func keyFileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func testParseDPoPRef(t *testing.T) {
	good := []string{"slack.com", "hackclub.enterprise.slack.com", accountRef}
	for _, r := range good {
		if _, _, err := parseDPoPRef(r); err != nil {
			t.Errorf("%q: %v", r, err)
		}
	}
	bad := []string{
		"", "evil.com", "../slack.com", "slack.com/../../x", "a/slack.com",
		"slack.com:", "slack.com:0123", "slack.com:0123456789ABCDEF0123456789ABCDEF",
		"slack.com:../../../../etc/passwd", "slack.com:0123456789abcdef0123456789abcdef/../x",
		"evil.com:0123456789abcdef0123456789abcdef", ":0123456789abcdef0123456789abcdef",
	}
	for _, r := range bad {
		if _, _, err := parseDPoPRef(r); err == nil {
			t.Errorf("accepted %q", r)
		}
	}
	if d, id, _ := parseDPoPRef(accountRef); d != "slack.com" || id != "0123456789abcdef0123456789abcdef" {
		t.Errorf("parsed %q %q", d, id)
	}
	if d, id, _ := parseDPoPRef("slack.com"); d != "slack.com" || id != "" {
		t.Errorf("legacy parsed %q %q", d, id)
	}
}

// Two sign-ins to slack.com get two keys. One account's unbind deletes only
// its own key file, and the other account keeps signing with its key.
func testAccountKeysAreIsolated(t *testing.T) {
	s := newDPoPServer(t)
	dir := t.TempDir()
	ka, err := newAccountDPoPKey(dir, "slack.com")
	if err != nil {
		t.Fatal(err)
	}
	kb, err := newAccountDPoPKey(dir, "slack.com")
	if err != nil {
		t.Fatal(err)
	}
	if ka.ref == kb.ref || ka.path == kb.path || ka.priv.PublicKey.Equal(&kb.priv.PublicKey) {
		t.Fatal("two sign-ins share a key or a name")
	}
	if !strings.HasPrefix(ka.ref, "slack.com:") {
		t.Errorf("ref %q isn't an account reference", ka.ref)
	}
	if keyFileExists(filepath.Join(dir, "dpop-keys", "slack.com.pem")) {
		t.Error("a sign-in wrote the shared slack.com key")
	}

	ca := refClient(t, s, ka.ref)
	cb := refClient(t, s, kb.ref)
	if err := ca.EnableDPoP(dir); err != nil {
		t.Fatal(err)
	}
	if err := cb.EnableDPoP(dir); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := cb.Call(NoBackoff(ctx), "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	_, pubB := checkProof(t, s.lastProof(), "POST", s.srv.URL+"/api/plain.method")
	if !pubB.Equal(&kb.priv.PublicKey) {
		t.Fatal("account B signed with another key")
	}

	// Account A is unbound by Slack.
	ca.dpop.observe(unbindResponse())
	if keyFileExists(ka.path) {
		t.Error("A's key file survived its own unbind")
	}
	if !keyFileExists(kb.path) {
		t.Fatal("A's unbind deleted B's key")
	}
	if err := cb.Call(NoBackoff(ctx), "plain.method", nil, nil); err != nil {
		t.Fatalf("B broke after A's unbind: %v", err)
	}
	_, pubB = checkProof(t, s.lastProof(), "POST", s.srv.URL+"/api/plain.method")
	if !pubB.Equal(&kb.priv.PublicKey) {
		t.Error("B's proof changed key")
	}
}

// Legacy: the key is copied, not replaced, so Slack's binding still holds.
// The shared file stays for other legacy sessions.
func TestLegacyMigrationKeepsSlackBinding(t *testing.T) {
	s := newDPoPServer(t)
	dir := t.TempDir()
	legacy, err := loadOrCreateDPoPKey(dir, "slack.com")
	if err != nil {
		t.Fatal(err)
	}
	c := refClient(t, s, "slack.com")
	var saved Creds
	c.PersistSession(func(nc Creds) error { saved = nc; return nil })

	if err := c.EnableDPoPIsolated(dir); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.Creds.DPoP, "slack.com:") {
		t.Fatalf("still on the shared key: %q", c.Creds.DPoP)
	}
	if err := c.Call(NoBackoff(context.Background()), "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	_, pub := checkProof(t, s.lastProof(), "POST", s.srv.URL+"/api/plain.method")
	if !pub.Equal(&legacy.priv.PublicKey) {
		t.Fatal("the migrated session presents a different key than Slack bound")
	}
	if !keyFileExists(filepath.Join(dir, "dpop-keys", "slack.com.pem")) {
		t.Error("migration removed the shared key")
	}
	c.FlushSession()
	if saved.DPoP != c.Creds.DPoP {
		t.Errorf("saved DPoP %q, want the new reference", saved.DPoP)
	}
}

// Legacy sessions sharing the old key: after one migrates and unbinds,
// the other still loads the shared key and signs.
func testLegacyMigrationDoesNotBreakOtherLegacySession(t *testing.T) {
	s := newDPoPServer(t)
	dir := t.TempDir()
	shared, err := loadOrCreateDPoPKey(dir, "slack.com")
	if err != nil {
		t.Fatal(err)
	}
	a := refClient(t, s, "slack.com")
	b := refClient(t, s, "slack.com")
	if err := a.EnableDPoPIsolated(dir); err != nil {
		t.Fatal(err)
	}
	_, aid, _ := parseDPoPRef(a.Creds.DPoP)
	aPath := dpopAccountKeyPath(dir, aid)
	if !keyFileExists(aPath) {
		t.Fatal("A has no key file of its own")
	}
	a.dpop.observe(unbindResponse())
	if keyFileExists(aPath) {
		t.Error("A's unbind left its key file")
	}
	if err := b.EnableDPoP(dir); err != nil {
		t.Fatalf("B lost its shared key: %v", err)
	}
	if err := b.Call(NoBackoff(context.Background()), "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	_, pub := checkProof(t, s.lastProof(), "POST", s.srv.URL+"/api/plain.method")
	if !pub.Equal(&shared.priv.PublicKey) {
		t.Error("B signs with another key")
	}
}

// If the move can't happen, the session keeps its shared key exactly as
// EnableDPoP would load it.
func testLegacyMigrationFallsBack(t *testing.T) {
	t.Run("no shared key", func(t *testing.T) {
		s := newDPoPServer(t)
		dir := t.TempDir()
		c := refClient(t, s, "slack.com")
		err := c.EnableDPoPIsolated(dir)
		var de *DPoPError
		if !errors.As(err, &de) || !strings.Contains(err.Error(), "missing") {
			t.Fatalf("err %v", err)
		}
		if c.Creds.DPoP != "slack.com" || keyFileExists(filepath.Join(dir, "dpop-keys", "accounts")) {
			t.Error("made an account key without a shared one")
		}
		if err := c.Call(context.Background(), "plain.method", nil, nil); err == nil || s.hits.Load() != 0 {
			t.Errorf("sent without a key: %v", err)
		}
	})
	t.Run("account directory blocked", func(t *testing.T) {
		s := newDPoPServer(t)
		dir := t.TempDir()
		legacy, err := loadOrCreateDPoPKey(dir, "slack.com")
		if err != nil {
			t.Fatal(err)
		}
		// A file where the accounts directory should go.
		if err := os.WriteFile(filepath.Join(dir, "dpop-keys", "accounts"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		c := refClient(t, s, "slack.com")
		if err := c.EnableDPoPIsolated(dir); err != nil {
			t.Fatal(err)
		}
		if c.Creds.DPoP != "slack.com" {
			t.Fatalf("moved to %q despite the failed write", c.Creds.DPoP)
		}
		if err := c.Call(NoBackoff(context.Background()), "plain.method", nil, nil); err != nil {
			t.Fatal(err)
		}
		_, pub := checkProof(t, s.lastProof(), "POST", s.srv.URL+"/api/plain.method")
		if !pub.Equal(&legacy.priv.PublicKey) {
			t.Error("fallback changed the key")
		}
	})
}

// A reference to a missing account key sends nothing and says so, like a
// missing legacy key.
func testAccountRefMissingKey(t *testing.T) {
	s := newDPoPServer(t)
	dir := t.TempDir()
	c := refClient(t, s, accountRef)
	err := c.EnableDPoP(dir)
	var de *DPoPError
	if !errors.As(err, &de) || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("err %v", err)
	}
	if err := c.Call(context.Background(), "plain.method", nil, nil); err == nil || s.hits.Load() != 0 {
		t.Errorf("sent without a key: %v", err)
	}
}

// A sign-in that fails leaves no key behind, whether it fails at the
// exchange or after it.
func testLoginMagicFailureRemovesKeys(t *testing.T) {
	sets, _ := ParseMagicLink("slack://T08PSQ7BQ/magic-login/abc?dpop=1")
	cases := map[string]func(w http.ResponseWriter, r *http.Request){
		"exchange refused": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("WWW-Authenticate", `DPoP error="invalid_dpop_proof"`)
			w.WriteHeader(http.StatusUnauthorized)
		},
		"no workspace in answer": func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`{"ok":true,"token_results":{}}`))
		},
		"no session cookie": func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`{"ok":true,"token_results":{"x":{"team":{"id":"T08PSQ7BQ","url":"https://hackclub.slack.com/"}}}}`))
		},
	}
	for name, answer := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeDesktopSlack(t)
			f.exchange = answer
			dir := t.TempDir()
			if _, err := LoginMagic(context.Background(), sets, MagicConfig{DPoPDir: dir}); err == nil {
				t.Fatal("sign-in succeeded")
			}
			if n := accountKeyFiles(t, dir); len(n) != 0 {
				t.Errorf("failed sign-in left %d key file(s)", len(n))
			}
		})
	}
}

// Two sets, both asking for DPoP: the sign-in keeps only the key of the
// session it returns.
func testLoginMagicKeepsOnlyWinningKey(t *testing.T) {
	f := newFakeDesktopSlack(t)
	sets := []MagicTokenSet{
		{Tokens: []string{"z-app-T08PSQ7BQ-abc"}, BaseDomain: "slack.com", RequiresDPoP: true},
		{Tokens: []string{"z-app-T08PSQ7BQ-def"}, BaseDomain: "slack.com", RequiresDPoP: true},
	}
	dir := t.TempDir()
	c, err := LoginMagic(context.Background(), sets, MagicConfig{DPoPDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.requests()) < 2 {
		t.Fatal("both sets should have been exchanged")
	}
	kept := accountKeyFiles(t, dir)
	_, id, _ := parseDPoPRef(c.DPoP)
	if len(kept) != 1 || kept[0] != id+".pem" {
		t.Errorf("key files %v, want only %s.pem", kept, id)
	}
}

// Two sign-ins into one config directory: each unbind removes only its own
// key, and the other sign-in still loads its key.
func testTwoSignInsUnbindIndependently(t *testing.T) {
	newFakeDesktopSlack(t)
	sets, _ := ParseMagicLink("slack://T08PSQ7BQ/magic-login/abc?dpop=1")
	dir := t.TempDir()
	c1, err := LoginMagic(context.Background(), sets, MagicConfig{DPoPDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := LoginMagic(context.Background(), sets, MagicConfig{DPoPDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if c1.DPoP == c2.DPoP {
		t.Fatal("two sign-ins got the same key reference")
	}
	cl1, cl2 := New(c1), New(c2)
	if err := cl1.EnableDPoP(dir); err != nil {
		t.Fatal(err)
	}
	if err := cl2.EnableDPoP(dir); err != nil {
		t.Fatal(err)
	}
	cl1.dpop.observe(unbindResponse())
	if len(accountKeyFiles(t, dir)) != 1 {
		t.Fatalf("after one unbind: %v", accountKeyFiles(t, dir))
	}
	if cl2.dpop.key == nil || cl2.dpop.failed != nil {
		t.Error("the other sign-in lost its key")
	}
}

// Malformed or path-escaping references never reach the file system.
func testAccountRefRejected(t *testing.T) {
	s := newDPoPServer(t)
	dir := t.TempDir()
	for _, ref := range []string{
		"slack.com:../../../x", "slack.com:0123456789ABCDEF0123456789ABCDEF",
		"slack.com:0123", "evil.com:0123456789abcdef0123456789abcdef",
	} {
		c := refClient(t, s, ref)
		if err := c.EnableDPoP(dir); err == nil {
			t.Errorf("accepted %q", ref)
		}
	}
	if err := RemoveAccountDPoPKey(dir, "slack.com"); err == nil {
		t.Error("RemoveAccountDPoPKey accepted the shared key")
	}
}

func testAccountKeyRoundTripAndFileModes(t *testing.T) {
	dir := t.TempDir()
	k, err := newAccountDPoPKey(dir, "SLACK.com")
	if err != nil {
		t.Fatal(err)
	}
	k2, err := loadDPoPRef(dir, k.ref)
	if err != nil {
		t.Fatal(err)
	}
	if !k2.priv.PublicKey.Equal(&k.priv.PublicKey) || k2.header != k.header || k2.ref != k.ref {
		t.Error("account key didn't reload")
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(k.path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("key file %v %v", fi, err)
		}
		if fi, _ := os.Stat(filepath.Join(dir, "dpop-keys", "accounts")); fi.Mode().Perm() != 0o700 {
			t.Errorf("accounts dir mode %v", fi.Mode().Perm())
		}
	}
}

// Only an account key is ever removed by discard or RemoveAccountDPoPKey.
func testRemoveOnlyAccountKeys(t *testing.T) {
	dir := t.TempDir()
	shared, err := loadOrCreateDPoPKey(dir, "slack.com")
	if err != nil {
		t.Fatal(err)
	}
	shared.discard()
	if !keyFileExists(shared.path) {
		t.Fatal("discard removed the shared key")
	}
	if err := RemoveAccountDPoPKey(dir, "slack.com"); err == nil || !keyFileExists(shared.path) {
		t.Fatalf("RemoveAccountDPoPKey on the shared key: %v", err)
	}

	k, err := newAccountDPoPKey(dir, "slack.com")
	if err != nil {
		t.Fatal(err)
	}
	k.discard()
	if keyFileExists(k.path) {
		t.Error("discard kept an account key")
	}
	k, _ = newAccountDPoPKey(dir, "slack.com")
	if err := RemoveAccountDPoPKey(dir, k.ref); err != nil || keyFileExists(k.path) {
		t.Errorf("RemoveAccountDPoPKey: %v", err)
	}
	if err := RemoveAccountDPoPKey(dir, k.ref); err != nil {
		t.Errorf("second removal: %v", err)
	}
	if !keyFileExists(shared.path) {
		t.Error("removing an account key touched the shared one")
	}
}

// The unchanged API keeps loading account references, so sign-in code can
// move to newAccountDPoPKey without touching the load path.
func testEnableDPoPLoadsAccountRef(t *testing.T) {
	s := newDPoPServer(t)
	dir := t.TempDir()
	k, err := newAccountDPoPKey(dir, "slack.com")
	if err != nil {
		t.Fatal(err)
	}
	c := refClient(t, s, k.ref)
	c.PersistSession(func(Creds) error { return nil })
	if err := c.EnableDPoP(dir); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(NoBackoff(context.Background()), "plain.method", nil, nil); err != nil {
		t.Fatal(err)
	}
	_, pub := checkProof(t, s.lastProof(), "POST", s.srv.URL+"/api/plain.method")
	if !pub.Equal(&k.priv.PublicKey) {
		t.Error("wrong key")
	}
}

func testLoopbackRefusedOutsideHarness(t *testing.T) {
	if harnessLoopback {
		t.Skip("perfharness build")
	}
	if slackURL("ws://127.0.0.1:8930/ws", "wss") || CheckCredsHosts(Creds{TeamURL: "http://127.0.0.1:8930/"}) == nil {
		t.Fatal("release builds must refuse loopback Slack hosts")
	}
}

func testHarnessAcceptsLoopbackOnly(t *testing.T) {
	old := harnessLoopback
	harnessLoopback = true
	defer func() { harnessLoopback = old }()
	if !slackURL("ws://127.0.0.1:8930/ws", "wss") || CheckCredsHosts(Creds{TeamURL: "http://localhost:1/"}) != nil {
		t.Fatal("harness should accept loopback")
	}
	if slackURL("ws://example.com/ws", "wss") || slackURL("ftp://127.0.0.1/", "https") {
		t.Fatal("harness must still refuse non-loopback hosts and other schemes")
	}
}
