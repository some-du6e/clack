package taut

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

func TestAPI(t *testing.T) {
	t.Run("PluginWebAPIs", testPluginWebAPIs)
	t.Run("PluginCryptoKeysSealed", testPluginCryptoKeysSealed)
	t.Run("FileUploadType", testFileUploadType)
	t.Run("TextyInputShape", testTextyInputShape)
	t.Run("PendingFileShapes", testPendingFileShapes)
	t.Run("MirrorBotsIncludesUserID", testMirrorBotsIncludesUserID)
	t.Run("NavigateThunk", testNavigateThunk)
	t.Run("NavigateViewState", testNavigateViewState)
	t.Run("ThunkRegisteredLater", testThunkRegisteredLater)
	t.Run("RenamedComponentAliases", testRenamedComponentAliases)
	t.Run("FromDraftSlugs", testFromDraftSlugs)
}

// A plugin's apiCall settles the way Slack's API request does (Slack web
// client build 35b42de8b870: the apiCall thunk client-boot 0hZc, its
// SlackApiRequest QCxN, BaseRequest Umoo, the API queue 7quX, SlackError
// 9BpC). Clack's client talks to internal/fakeslack, whose hook answers
// chat.postMessage the way Slack can; a Taut plugin dispatches the thunk
// and reports what its catch sees.

// apiProbePlugin dispatches a thunk for the test and reports how it
// settled: the response, or the error's class, name, message, own keys
// (undefined values as "<undefined>") and whether it has data. It also
// records every apiCall its patch sees.
const apiProbePlugin = `class APIProbe extends TautPlugin {
  static id = 'APIProbe'
  static pluginName = 'API probe'
  static description = 'calls Slack the way plugins do and reports what its catch sees'
  static authors = ['clack']
  static defaultConfig = { enabled: false }
  start() {
    const api = this.api
    globalThis.__apiSeen = []
    api.redux.patchThunk('apiCall', (original) => (options, ...rest) => {
      globalThis.__apiSeen.push({ method: options?.method, expedited: options?.EXPEDITED === true })
      return original(options, ...rest)
    })
    globalThis.__apiProbe = async (thunk, options) => {
      try {
        const res = await api.redux.dispatchThunk(thunk, options)
        return { settled: 'resolved', keys: res && typeof res === 'object' ? Object.keys(res) : [], res }
      } catch (err) {
        const own = {}
        for (const k of Object.keys(err)) own[k] = err[k] === undefined ? '<undefined>' : err[k]
        return { settled: 'rejected', isError: err instanceof Error, ctor: err?.constructor?.name, name: err?.name,
          message: err?.message, keys: Object.keys(err), hasData: 'data' in err, own }
      }
    }
    globalThis.__userAPIProbe = async (method, params, options) => {
      try {
        return { settled: 'resolved', res: await api.userAPI(method, params, options) }
      } catch (err) {
        return { settled: 'rejected', ctor: err?.constructor?.name, name: err?.name, message: err?.message }
      }
    }
  }
  stop() {
    delete globalThis.__apiProbe
    delete globalThis.__userAPIProbe
  }
}
return APIProbe`

type apiSettled struct {
	Settled string         `json:"settled"`
	Keys    []string       `json:"keys"`
	Res     map[string]any `json:"res"`
	IsError bool           `json:"isError"`
	Ctor    string         `json:"ctor"`
	Name    any            `json:"name"`
	Message string         `json:"message"`
	HasData bool           `json:"hasData"`
	Own     map[string]any `json:"own"`
}

type apiCallEnv struct {
	*harness
	fs *fakeslack.Server
	// answer, when set, answers chat.postMessage (fakeslack's own handler
	// otherwise); posts counts the requests that reached the fake
	answer atomic.Pointer[func(form url.Values) any]
	posts  atomic.Int64
}

// newAPICallEnv is the harness over fakeslack with the probe plugin
// running; Slack's retry schedule runs in hundredths (10 ms a second) and
// a request times out after timeout.
func newAPICallEnv(t *testing.T, timeout time.Duration) *apiCallEnv {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	old := slack.RetryUnit
	slack.RetryUnit = 10 * time.Millisecond
	t.Cleanup(func() { slack.RetryUnit = old })
	c := slack.New(fs.Creds())
	c.HTTP.Timeout = timeout
	e := &apiCallEnv{fs: fs}
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method != "chat.postMessage" {
			return nil, false
		}
		e.posts.Add(1)
		if f := e.answer.Load(); f != nil {
			return (*f)(form), true
		}
		return nil, false
	})
	e.harness = newHarnessOn(t, newFakeAPI(t), c)
	e.install(pluginJS(apiProbePlugin), true)
	eventually(t, renderWait(), "the probe plugin", func() bool {
		var up bool
		e.jsInto(`return typeof globalThis.__apiProbe === 'function'`, &up)
		return up
	})
	return e
}

func (e *apiCallEnv) answerWith(f func(form url.Values) any) { e.answer.Store(&f) }

// probe dispatches thunk with options from the plugin.
func (e *apiCallEnv) probe(thunk string, options any) apiSettled {
	e.t.Helper()
	b, err := json.Marshal(options)
	if err != nil {
		e.t.Fatal(err)
	}
	var out apiSettled
	e.jsInto(fmt.Sprintf("return await globalThis.__apiProbe(%q, %s)", thunk, b), &out)
	return out
}

func postOptions(text string) map[string]any {
	return map[string]any{"method": "chat.postMessage", "args": map[string]any{"channel": "C0FAKE00001", "text": text}}
}

// requestID is Slack's generateId (client-boot EVbb) over Clack's
// bootData.version_uid ("clack"): the request's _x_id.
var requestID = regexp.MustCompile(`^clack-\d+\.\d{3}$`)

func sameAnswer(t *testing.T, what string, got any, want []byte) {
	t.Helper()
	var w any
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatal(err)
	}
	g, _ := json.Marshal(got)
	var gv any
	_ = json.Unmarshal(g, &gv)
	if !reflect.DeepEqual(gv, w) {
		t.Errorf("%s = %s, want the server's answer %s", what, g, want)
	}
}

func eqKeys(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s keys %q, want %q", what, got, want)
	}
}

// Slack's SlackError (9BpC) after _onNotOk: its class fields in order,
// then name and status.
var slackErrorKeys = []string{"args", "data", "apiErrorCode", "id", "method", "subType", "type", "attempts", "doNotFetchAuth", "name", "status"}

// TestAPICallNotOkLikeSlack: an {"ok":false} answer rejects with Slack's
// SlackError: err.data is the answer's JSON whole (errors, warning,
// response_metadata.messages: which block chat.postMessage refused), its
// message `<request id> <method> not ok: <code>`, its name the code.
func TestAPICallNotOkLikeSlack(t *testing.T) {
	e := newAPICallEnv(t, 10*time.Second)
	body := []byte(`{"ok":false,"error":"invalid_blocks","errors":["downloading image failed [json-pointer:/blocks/2/accessory/image_url]"],` +
		`"warning":"missing_charset","response_metadata":{"messages":["[ERROR] downloading image failed [json-pointer:/blocks/2/accessory/image_url]"],"warnings":["missing_charset"]}}`)
	e.answerWith(func(url.Values) any { return body })
	got := e.probe("apiCall", postOptions("not ok"))
	if got.Settled != "rejected" {
		t.Fatalf("apiCall %s, want rejected: %+v", got.Settled, got)
	}
	sameAnswer(t, "err.data", got.Own["data"], body)
	id, _ := got.Own["id"].(string)
	if !requestID.MatchString(id) {
		t.Errorf("err.id %q, want Slack's generateId(version_uid)", id)
	}
	if want := id + " chat.postMessage not ok: invalid_blocks"; got.Message != want {
		t.Errorf("err.message %q, want %q", got.Message, want)
	}
	if !got.IsError || got.Ctor != "SlackError" || got.Name != "invalid_blocks" {
		t.Errorf("err is %s (Error: %v) named %v, want a SlackError named invalid_blocks", got.Ctor, got.IsError, got.Name)
	}
	eqKeys(t, "err", got.Keys, slackErrorKeys)
	for k, want := range map[string]any{"apiErrorCode": "invalid_blocks", "method": "chat.postMessage", "status": 200.0, "attempts": 1.0,
		"subType": "<undefined>", "type": "<undefined>", "doNotFetchAuth": "<undefined>"} {
		if got.Own[k] != want {
			t.Errorf("err.%s = %v, want %v", k, got.Own[k], want)
		}
	}
	sameAnswer(t, "err.args", got.Own["args"], []byte(`{"token":"[redacted]","channel":"C0FAKE00001","text":"not ok"}`))
	if n := e.posts.Load(); n != 1 {
		t.Errorf("%d requests, want 1: Slack's queue doesn't try a refused message again", n)
	}

	// the backoff guard answers the same request again at once, with the
	// same answer
	again := e.probe("apiCall", postOptions("not ok"))
	sameAnswer(t, "a repeat's err.data", again.Own["data"], body)
	if again.Name != "invalid_blocks" || again.Ctor != "SlackError" {
		t.Errorf("a repeat rejected with %s %v", again.Ctor, again.Name)
	}

	// apiCallExpedited is apiCall with EXPEDITED (0hZc T): apiCall's
	// patches see it, and it rejects the same way
	exp := e.probe("apiCallExpedited", postOptions("expedited"))
	sameAnswer(t, "apiCallExpedited's err.data", exp.Own["data"], body)
	if exp.Name != "invalid_blocks" {
		t.Errorf("apiCallExpedited rejected with %v", exp.Name)
	}
	var seen []struct {
		Method    string `json:"method"`
		Expedited bool   `json:"expedited"`
	}
	e.jsInto(`return globalThis.__apiSeen`, &seen)
	if len(seen) != 3 || !seen[2].Expedited || seen[2].Method != "chat.postMessage" || seen[0].Expedited {
		t.Errorf("apiCall's patch saw %+v, want the two calls and then the expedited one", seen)
	}
}

// TestAPICallResolvesLikeSlack: the response is SlackApiRequest's: the
// request ids, args and method ahead of the answer's own fields.
func TestAPICallResolvesLikeSlack(t *testing.T) {
	e := newAPICallEnv(t, 10*time.Second)
	got := e.probe("apiCall", postOptions("resolves"))
	if got.Settled != "resolved" {
		t.Fatalf("apiCall %s: %+v", got.Settled, got)
	}
	eqKeys(t, "the response", got.Keys[:min(4, len(got.Keys))], []string{"request_id", "client_request_id", "args", "method"})
	if got.Res["ok"] != true || got.Res["ts"] == nil || got.Res["request_id"] != nil {
		t.Errorf("response %v", got.Res)
	}
	if id, _ := got.Res["client_request_id"].(string); !requestID.MatchString(id) {
		t.Errorf("client_request_id %q", id)
	}
	sameAnswer(t, "response.args", got.Res["args"], []byte(`{"token":"[redacted]","channel":"C0FAKE00001","text":"resolves"}`))
}

// TestAPICallRateLimitedLikeSlack: {"ok":false} with a rate-limit code
// fails at once (the queue's dummy request): Slack's error, as
// BaseRequest.throwError builds it over the SlackError, with status
// RATELIMITED, the answer as response and retryAfter 60 s and its jitter.
func TestAPICallRateLimitedLikeSlack(t *testing.T) {
	e := newAPICallEnv(t, 10*time.Second)
	body := []byte(`{"ok":false,"error":"ratelimited"}`)
	e.answerWith(func(url.Values) any { return body })
	got := e.probe("apiCall", postOptions("rate limited"))
	if got.Settled != "rejected" || got.Ctor != "Error" || got.Name != "ratelimited" {
		t.Fatalf("apiCall %s %s %v, want rejected with an Error named ratelimited: %+v", got.Settled, got.Ctor, got.Name, got)
	}
	sameAnswer(t, "err.data", got.Own["data"], body)
	id, _ := got.Own["id"].(string)
	if want := id + " chat.postMessage not ok: ratelimited"; !requestID.MatchString(id) || got.Message != want {
		t.Errorf("err.message %q, want %q", got.Message, want)
	}
	eqKeys(t, "err", got.Keys, append(append([]string(nil), slackErrorKeys...), "response", "retryAfter"))
	if got.Own["status"] != "RATELIMITED" || got.Own["response"] != string(body) || got.Own["attempts"] != 1.0 {
		t.Errorf("err status %v response %v attempts %v", got.Own["status"], got.Own["response"], got.Own["attempts"])
	}
	// _getRetryAfterMs: 60 s plus getBackoffJittered({attempts: 1}): 0…8
	if ra, _ := got.Own["retryAfter"].(float64); ra < 60000 || ra > 68000 || ra != float64(int(ra)/1000*1000) {
		t.Errorf("err.retryAfter %v, want 60000…68000 in whole seconds", got.Own["retryAfter"])
	}
	if n := e.posts.Load(); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

// TestAPICallRetriesLikeSlack: what Slack's queue tries again (an HTTP
// 429, internal_error, no answer at all, a timeout) goes out 3 times; what
// it doesn't (a 500, a page that isn't JSON) once. Each rejects with the
// error BaseRequest builds for its last try.
func TestAPICallRetriesLikeSlack(t *testing.T) {
	e := newAPICallEnv(t, 500*time.Millisecond)
	transportKeys := []string{"method", "status", "response", "retryAfter", "attempts"}
	check := func(name string, got apiSettled, message string, status any, response string, attempts float64, raLo, raHi float64) {
		t.Helper()
		if got.Settled != "rejected" || got.Ctor != "Error" || got.Message != message {
			t.Errorf("%s: %s %s %q, want rejected with Error %q", name, got.Settled, got.Ctor, got.Message, message)
		}
		if got.Own["status"] != status || got.Own["response"] != response || got.Own["attempts"] != attempts || got.Own["method"] != "chat.postMessage" {
			t.Errorf("%s: status %v response %q attempts %v method %v, want %v %q %v", name, got.Own["status"], got.Own["response"], got.Own["attempts"], got.Own["method"], status, response, attempts)
		}
		if ra, _ := got.Own["retryAfter"].(float64); ra < raLo || ra > raHi {
			t.Errorf("%s: retryAfter %v, want %v…%v", name, got.Own["retryAfter"], raLo, raHi)
		}
	}

	// an HTTP 429 with Retry-After: tried 3 times, a second apart
	e.posts.Store(0)
	limited := `{"ok":false,"error":"ratelimited"}`
	e.answerWith(func(url.Values) any {
		return fakeslack.Reply{Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"1"}}, Body: []byte(limited)}
	})
	got := e.probe("apiCall", postOptions("429"))
	check("429", got, "Request completed but is not OK", 429.0, limited, 3, 1000, 1000)
	eqKeys(t, "429 err", got.Keys, transportKeys)
	if got.HasData {
		t.Errorf("429: err.data %v: Slack's HTTP errors have none", got.Own["data"])
	}
	if n := e.posts.Load(); n != 3 {
		t.Errorf("429: %d requests, want 3", n)
	}

	// a 500 page: final at once, retryAfter 30 s and its jitter
	e.posts.Store(0)
	page := "<html><body>Internal Server Error</body></html>"
	e.answerWith(func(url.Values) any {
		return fakeslack.Reply{Status: http.StatusInternalServerError, Header: http.Header{"Content-Type": {"text/html"}}, Body: []byte(page)}
	})
	got = e.probe("apiCall", postOptions("500"))
	check("500", got, "Request completed but is not OK", 500.0, page, 1, 30000, 38000)
	if n := e.posts.Load(); n != 1 {
		t.Errorf("500: %d requests, want 1", n)
	}

	// internal_error: tried 3 times; Slack's error over the SlackError,
	// status 0 (throwError's CLIENT_UNKNOWN)
	e.posts.Store(0)
	internal := `{"ok":false,"error":"internal_error","warning":"retry"}`
	e.answerWith(func(url.Values) any { return []byte(internal) })
	got = e.probe("apiCall", postOptions("internal"))
	id, _ := got.Own["id"].(string)
	if got.Settled != "rejected" || got.Name != "internal_error" || got.Message != id+" chat.postMessage not ok: internal_error" {
		t.Errorf("internal_error: %s %v %q", got.Settled, got.Name, got.Message)
	}
	sameAnswer(t, "internal_error's err.data", got.Own["data"], []byte(internal))
	if got.Own["status"] != 0.0 || got.Own["attempts"] != 3.0 || got.Own["response"] != internal {
		t.Errorf("internal_error: status %v attempts %v response %v", got.Own["status"], got.Own["attempts"], got.Own["response"])
	}
	if n := e.posts.Load(); n != 3 {
		t.Errorf("internal_error: %d requests, want 3", n)
	}

	// a 200 that isn't JSON: SlackApiRequest's _parse_error, final
	e.posts.Store(0)
	notJSON := "<html>Slack is down</html>"
	e.answerWith(func(url.Values) any { return []byte(notJSON) })
	got = e.probe("apiCall", postOptions("not json"))
	id, _ = got.Own["id"].(string)
	if got.Ctor != "SlackError" || got.Name != "_parse_error" || got.Message != id+" chat.postMessage not ok: _parse_error" {
		t.Errorf("not JSON: %s %v %q", got.Ctor, got.Name, got.Message)
	}
	data, _ := got.Own["data"].(map[string]any)
	if msg, _ := data["parse_error_message"].(string); data["ok"] != false || data["error"] != "_parse_error" || msg == "" || data["payload_size"] != float64(len(notJSON)) {
		t.Errorf("not JSON: err.data %v", data)
	}
	if n := e.posts.Load(); n != 1 {
		t.Errorf("not JSON: %d requests, want 1", n)
	}

	// no answer (the connection dropped): tried 3 times
	e.answer.Store(nil)
	e.fs.SetFault("chat.postMessage", fakeslack.Fault{HangUp: true})
	got = e.probe("apiCall", postOptions("hang up"))
	check("no answer", got, "Request did not complete.", 0.0, "", 3, 1000, 39000)
	eqKeys(t, "no answer err", got.Keys, transportKeys)
	e.fs.SetFault("chat.postMessage", fakeslack.Fault{})

	// past the request timeout: tried 3 times
	e.fs.SetFault("chat.postMessage", fakeslack.Fault{Delay: 2 * time.Second})
	got = e.probe("apiCall", postOptions("timeout"))
	check("timeout", got, "Request timed out after 60 seconds.", "TIMEOUT", "", 3, 1000, 39000)
	e.fs.SetFault("chat.postMessage", fakeslack.Fault{})
}

type userAPISettled struct {
	Settled string         `json:"settled"`
	Res     map[string]any `json:"res"`
	Ctor    string         `json:"ctor"`
	Name    string         `json:"name"`
	Message string         `json:"message"`
}

func (e *apiCallEnv) userAPI(text string, options map[string]any) userAPISettled {
	e.t.Helper()
	if options == nil {
		options = map[string]any{}
	}
	b, _ := json.Marshal(options)
	var out userAPISettled
	e.jsInto(fmt.Sprintf(`return await globalThis.__userAPIProbe('chat.postMessage', {channel: 'C0FAKE00001', text: %q}, %s)`, text, b), &out)
	return out
}

// TestUserAPIErrorsLikeTaut: api.userAPI fails the way Taut's own
// fetch-based userAPI does (app/api/userAPI.ts at TAUT_PIN): the answer's
// JSON whole in "failed:", the page in "HTTP <status>:", a 429 thrown at
// once unless rateLimitRetries asks for another try after its
// Retry-After, a rate-limit code tried again after 2 s, res.json()'s
// SyntaxError and fetch's TypeError. One request per try: nothing else
// tries again.
func TestUserAPIErrorsLikeTaut(t *testing.T) {
	e := newAPICallEnv(t, 10*time.Second)
	want := func(name string, got userAPISettled, ctor, message string) {
		t.Helper()
		if got.Settled != "rejected" || got.Ctor != ctor || (message != "" && got.Message != message) {
			t.Errorf("%s: %s %s %q, want rejected with %s %q", name, got.Settled, got.Ctor, got.Message, ctor, message)
		}
	}
	posts := func(name string, n int64) {
		t.Helper()
		if got := e.posts.Swap(0); got != n {
			t.Errorf("%s: %d requests, want %d", name, got, n)
		}
	}
	e.posts.Store(0)

	body := `{"ok":false,"error":"invalid_blocks","errors":["downloading image failed [json-pointer:/blocks/2/accessory/image_url]"],"response_metadata":{"messages":["[ERROR] downloading image failed [json-pointer:/blocks/2/accessory/image_url]"]}}`
	e.answerWith(func(url.Values) any { return []byte(body) })
	want("not ok", e.userAPI("not ok", nil), "Error", "[Taut] userAPI chat.postMessage failed: "+body)
	posts("not ok", 1)

	page := "<html>Bad Gateway</html>"
	e.answerWith(func(url.Values) any { return fakeslack.Reply{Status: http.StatusBadGateway, Body: []byte(page)} })
	want("502", e.userAPI("502", nil), "Error", "[Taut] userAPI chat.postMessage HTTP 502: "+page)
	posts("502", 1)

	e.answerWith(func(url.Values) any {
		return fakeslack.Reply{Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"1"}}, Body: []byte(`{"ok":false,"error":"ratelimited"}`)}
	})
	want("429", e.userAPI("429", nil), "Error", "[Taut] userAPI chat.postMessage rate limited")
	posts("429", 1)

	// a 429, then the answer: one more try after Retry-After
	var tries atomic.Int64
	e.answerWith(func(url.Values) any {
		if tries.Add(1) == 1 {
			return fakeslack.Reply{Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"1"}}}
		}
		return []byte(`{"ok":true,"ts":"1.2"}`)
	})
	t0 := time.Now()
	got := e.userAPI("429 then ok", map[string]any{"rateLimitRetries": 1})
	if got.Settled != "resolved" || got.Res["ts"] != "1.2" || time.Since(t0) < 900*time.Millisecond {
		t.Errorf("429 then ok: %+v after %v, want the answer after Retry-After's second", got, time.Since(t0))
	}
	posts("429 then ok", 2)

	// a rate-limit code: tried again after 2 s, then thrown with the answer
	limited := `{"ok":false,"error":"ratelimited"}`
	e.answerWith(func(url.Values) any { return []byte(limited) })
	t0 = time.Now()
	want("ratelimited", e.userAPI("ratelimited", map[string]any{"rateLimitRetries": 1}), "Error", "[Taut] userAPI chat.postMessage failed: "+limited)
	if d := time.Since(t0); d < 1900*time.Millisecond {
		t.Errorf("ratelimited: thrown after %v, want after the 2 s wait", d)
	}
	posts("ratelimited", 2)

	e.answerWith(func(url.Values) any { return []byte("<html>Slack is down</html>") })
	want("not JSON", e.userAPI("not json", nil), "SyntaxError", "")
	posts("not JSON", 1)

	e.answer.Store(nil)
	e.fs.SetFault("chat.postMessage", fakeslack.Fault{HangUp: true})
	want("no answer", e.userAPI("hang up", nil), "TypeError", "Failed to fetch")
	e.fs.SetFault("chat.postMessage", fakeslack.Fault{})
}

// TestPresenceSubscriptionLikeSlack: Slack's presence manager (client-boot
// 4hlf) through its thunks, as LastSeen and OnlineCount dispatch them: a
// member's first subscriber sends presence_sub with the member in, 100 ms
// on; another subscriber, and every one but the last leaving, send
// nothing; the last one leaving sends it without the member; an id that
// isn't a member's, USLACKBOT or none subscribes nothing.
func TestPresenceSubscriptionLikeSlack(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	e := &apiCallEnv{fs: fs, harness: newBootedHarness(t, fs)}
	e.install(pluginJS(apiProbePlugin), true)
	eventually(t, renderWait(), "the probe plugin", func() bool {
		var up bool
		e.jsInto(`return typeof globalThis.__apiProbe === 'function'`, &up)
		return up
	})
	subs := func() [][]string {
		var out [][]string
		for _, f := range e.fs.SocketFrames() {
			var m struct {
				Type string   `json:"type"`
				IDs  []string `json:"ids"`
			}
			if json.Unmarshal([]byte(f), &m) == nil && m.Type == "presence_sub" {
				out = append(out, m.IDs)
			}
		}
		return out
	}
	eventually(t, 15*time.Second, "the socket's hello presence_sub", func() bool { return len(subs()) > 0 })
	dispatch := func(thunk, id string) {
		t.Helper()
		if got := e.probe(thunk, id); got.Settled != "resolved" {
			t.Fatalf("%s(%q): %+v", thunk, id, got)
		}
	}
	const member = "U0FAKE00077" // not the viewer, not a DM partner
	if s := subs(); slices.Contains(s[len(s)-1], member) {
		t.Fatalf("%s is in Clack's own presence set already: %v", member, s)
	}
	n := len(subs())
	dispatch("addMemberToPresenceSubscription", member)
	eventually(t, 5*time.Second, "presence_sub with the member", func() bool {
		s := subs()
		return len(s) > n && slices.Contains(s[len(s)-1], member)
	})
	n = len(subs())
	dispatch("addMemberToPresenceSubscription", member)      // 2 subscribers
	dispatch("removeMemberFromPresenceSubscription", member) // 1
	time.Sleep(400 * time.Millisecond)
	if s := subs(); len(s) != n {
		t.Errorf("a second subscriber and its leaving sent presence_sub: %v", s[n:])
	}
	dispatch("removeMemberFromPresenceSubscription", member) // none
	eventually(t, 5*time.Second, "presence_sub without the member", func() bool {
		s := subs()
		return len(s) > n && !slices.Contains(s[len(s)-1], member)
	})
	n = len(subs())
	for _, id := range []string{"C0FAKE00001", "USLACKBOT", "", "U123"} {
		dispatch("addMemberToPresenceSubscription", id)
	}
	dispatch("removeMemberFromPresenceSubscription", "U0FAKE00078") // never subscribed
	time.Sleep(400 * time.Millisecond)
	if s := subs(); len(s) != n {
		t.Errorf("ids that aren't members' or were never subscribed sent presence_sub: %v", s[n:])
	}
}

// upsertEmoji adds emoji on this client, and IndexedDB is written to its own
// file under the plugin data directory.
func testPluginWebAPIs(t *testing.T) {
	h := newHarness(t)
	h.js(`await api.redux.dispatchThunk('upsertEmoji', [{ name: 'synthetic_moji', value: 'blob:clack/synthetic', updated: 1 }])
		await new Promise((resolve, reject) => {
			const req = indexedDB.open('synthetic', 1)
			req.onupgradeneeded = () => req.result.createObjectStore('s')
			req.onerror = () => reject(req.error)
			req.onsuccess = () => {
				const tx = req.result.transaction('s', 'readwrite')
				tx.objectStore('s').put('v', 'k')
				tx.oncomplete = () => resolve()
			}
		})`)
	if url, _, ok := h.app.Emoji("synthetic_moji"); !ok || url != "blob:clack/synthetic" {
		t.Errorf("Emoji = %q, %v", url, ok)
	}
	if err := h.tt.data.flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "storage", "indexedDB.json")); err != nil {
		t.Errorf("IndexedDB wasn't persisted: %v", err)
	}
}

// A CryptoKey a plugin stores is sealed under a key file no storage API reads.
func testPluginCryptoKeysSealed(t *testing.T) {
	h := newHarness(t)
	h.js(`const key = await crypto.subtle.importKey('raw', new TextEncoder().encode('synthetic-key-32-bytes-long-0000'), 'AES-GCM', false, ['encrypt'])
		await new Promise((resolve, reject) => {
			const req = indexedDB.open('sealed', 1)
			req.onupgradeneeded = () => req.result.createObjectStore('s')
			req.onerror = () => reject(req.error)
			req.onsuccess = () => {
				const tx = req.result.transaction('s', 'readwrite')
				tx.objectStore('s').put(key, 'k')
				tx.oncomplete = () => resolve()
				tx.onabort = () => reject(tx.error)
			}
		})`)
	if err := h.tt.data.flush(); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(h.dir, "storage", "indexedDB.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, clear := range []string{"synthetic-key-32-bytes", base64.StdEncoding.EncodeToString([]byte("synthetic-key-32-bytes-long-0000"))} {
		if strings.Contains(string(stored), clear) {
			t.Errorf("indexedDB.json holds the key in clear")
		}
	}
	info, err := os.Stat(filepath.Join(h.dir, "keys", "cryptokey.key"))
	if err != nil || info.Size() != 32 {
		t.Fatalf("master key file: %v, %v", info, err)
	}
	// a restart reads the same master key back
	first, err := h.tt.data.masterKey()
	if err != nil {
		t.Fatal(err)
	}
	if again, err := newDataStore(h.dir).masterKey(); err != nil || !bytes.Equal(first, again) {
		t.Errorf("master key changed on reopen: %v", err)
	}
}

// flannelSettled is how a query settled, as the test's catch saw it.
type flannelSettled struct {
	Found   bool           `json:"found"`
	Settled string         `json:"settled"`
	Res     map[string]any `json:"res"`
	Ctor    string         `json:"ctor"`
	Name    string         `json:"name"`
	Message string         `json:"message"`
	Own     map[string]any `json:"own"`
}

// query calls the flannel client's query export, found as OnlineCount
// finds it (named query, its source naming "Unsupported flannel method"),
// for team ("" for selfTeamIds.teamId) with {method, args} and extra
// request fields (JS source).
func (e *apiCallEnv) query(team, method string, args any, extra string) flannelSettled {
	e.t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		e.t.Fatal(err)
	}
	var out flannelSettled
	e.jsInto(fmt.Sprintf(`
		const query = T.getExport((x) => typeof x === 'function' && x.name === 'query' && Function.prototype.toString.call(x).includes('Unsupported flannel method'))
		if (!query) return { found: false }
		const team = %q || T.getRawState().selfTeamIds.teamId
		try {
			return { found: true, settled: 'resolved', res: await query(team, { method: %q, args: %s, %s }) }
		} catch (err) {
			const own = {}
			for (const k of Object.keys(err)) own[k] = err[k] === undefined ? '<undefined>' : err[k]
			return { found: true, settled: 'rejected', ctor: err?.constructor?.name, name: err?.name, message: err?.message, own }
		}`, team, method, b, extra), &out)
	if !out.Found {
		e.t.Fatal("no query export named query whose source names \"Unsupported flannel method\"")
	}
	return out
}

// TestFlannelQueryLikeSlack: Slack's flannel client (client-boot EVxR,
// build a09b625d90aa) sends a method of its table to the team's edge cache
// and settles as its FlannelRequest (Ln2M) over BaseRequest (Umoo) does:
// the answer with flannelUrl, args (Clack's token "[redacted]"), method
// and clientRequestId; a not-ok answer as a FlannelRequestError (its name
// Error's, "Flannel <method> not ok: <error>", data, method, args, id,
// attempts), at once even for internal_error; permission_denied through
// BaseRequest.throwError (status PERMISSION_DENIED); an HTTP failure as
// BaseRequest's Error (data {ok: false, error: message}), a 503 tried
// three times. A method outside the table, another team or an aborted
// signal reject, as Slack's do, and nothing goes out.
func TestFlannelQueryLikeSlack(t *testing.T) {
	e := newAPICallEnv(t, 5*time.Second)
	const ch = fakeslack.ViewsChannel
	people := []string{fakeslack.SynthMemberID(92001), fakeslack.SynthMemberID(92002)}
	e.fs.SetRoster(ch, people...)
	list := func(marker string) map[string]any {
		return map[string]any{"channels": []string{ch}, "filter": "everyone AND NOT bots AND NOT apps", "count": 100, "marker": marker}
	}
	calls := func() int64 { return e.fs.CallCount("edge/users/list") }

	got := e.query("", "users/list", list(""), "")
	if got.Settled != "resolved" {
		t.Fatalf("users/list: %+v", got)
	}
	r := got.Res
	var ids []string
	if rs, ok := r["results"].([]any); ok {
		for _, x := range rs {
			if m, ok := x.(map[string]any); ok {
				ids = append(ids, fmt.Sprint(m["id"]))
			}
		}
	}
	if r["ok"] != true || !slices.Equal(ids, people) || r["next_marker"] != "" {
		t.Errorf("users/list's answer: ok %v, results %v, next_marker %v; want the channel's %v", r["ok"], ids, r["next_marker"], people)
	}
	if r["method"] != "users/list" || r["flannelUrl"] != e.app.C.EdgeBase() {
		t.Errorf("method %v, flannelUrl %v; want users/list at %s", r["method"], r["flannelUrl"], e.app.C.EdgeBase())
	}
	if id, _ := r["clientRequestId"].(string); !regexp.MustCompile(`^clack-\d+\.\d{3}$`).MatchString(id) {
		t.Errorf("clientRequestId %q", id)
	}
	if a, _ := r["args"].(map[string]any); a["token"] != "[redacted]" || a["filter"] != "everyone AND NOT bots AND NOT apps" {
		t.Errorf("the answer's args %v: want the query's, the token [redacted]", r["args"])
	}

	notOK := func(code, marker string) flannelSettled {
		t.Helper()
		e.fs.SetFault("edge/users/list", fakeslack.Fault{Error: code, Times: 3})
		defer e.fs.SetFault("edge/users/list", fakeslack.Fault{})
		return e.query("", "users/list", list(marker), "")
	}
	for _, code := range []string{"invalid_cursor", "internal_error"} {
		n := calls()
		got := notOK(code, "m-"+code)
		if got.Settled != "rejected" || got.Ctor != "FlannelRequestError" || got.Name != "Error" || got.Message != "Flannel users/list not ok: "+code {
			t.Errorf("%s: %+v, want a FlannelRequestError %q", code, got, "Flannel users/list not ok: "+code)
			continue
		}
		data, _ := got.Own["data"].(map[string]any)
		if data["error"] != code || data["method"] != "users/list" || got.Own["method"] != "users/list" || got.Own["id"] != data["clientRequestId"] {
			t.Errorf("%s: data %v, method %v, id %v", code, data, got.Own["method"], got.Own["id"])
		}
		if got.Own["attempts"] != float64(1) || calls()-n != 1 {
			t.Errorf("%s: %v attempts, %d requests; a not-ok answer is final", code, got.Own["attempts"], calls()-n)
		}
	}
	if got := notOK("permission_denied", "m-perm"); got.Settled != "rejected" || got.Ctor != "Error" || got.Message != "Flannel users/list not ok: permission_denied" ||
		got.Own["status"] != "PERMISSION_DENIED" || got.Own["method"] != "users/list" {
		t.Errorf("permission_denied: %+v, want BaseRequest's throwError with status PERMISSION_DENIED", got)
	}

	httpFail := func(status, times int, marker string) flannelSettled {
		t.Helper()
		e.fs.SetFault("edge/users/list", fakeslack.Fault{Status: status, Times: times})
		defer e.fs.SetFault("edge/users/list", fakeslack.Fault{})
		return e.query("", "users/list", list(marker), "")
	}
	if got := httpFail(404, 1, "m-404"); got.Settled != "rejected" || got.Ctor != "Error" || got.Message != "Request completed but is not OK" ||
		got.Own["status"] != float64(404) || got.Own["attempts"] != float64(1) {
		t.Errorf("HTTP 404: %+v", got)
	} else if data, _ := got.Own["data"].(map[string]any); data["ok"] != false || data["error"] != "Request completed but is not OK" {
		t.Errorf("HTTP 404's data %v: want {ok: false, error: the message}", got.Own["data"])
	}
	if got := httpFail(503, 3, "m-503"); got.Settled != "rejected" || got.Own["status"] != float64(503) || got.Own["attempts"] != float64(3) {
		t.Errorf("HTTP 503 three times: %+v, want 3 attempts", got)
	}

	n := calls()
	if got := e.query("", "users/nope", map[string]any{}, ""); got.Settled != "rejected" || got.Message != "[Taut] Clack sends no flannel socket message (users/nope)" {
		t.Errorf("a method outside the table: %+v", got)
	}
	if got := e.query("", "users/nope", map[string]any{"type": "x"}, ""); got.Settled != "rejected" || got.Message != "Arguments must not include `type` or `subtype` fields" {
		t.Errorf("a gateway query with a type: %+v", got)
	}
	if got := e.query("T0NOTMINE1", "users/list", list("m-team"), ""); got.Settled != "rejected" {
		t.Errorf("another team's query: %+v", got)
	}
	if got := e.query("", "users/list", list("m-abort"), "signal: AbortSignal.abort()"); got.Settled != "rejected" || got.Name != "AbortError" || got.Message != "Request was cancelled" {
		t.Errorf("an aborted signal: %+v", got)
	}
	if calls() != n {
		t.Errorf("%d edge users/list went out for queries Slack rejects", calls()-n)
	}
}

// TestPresenceSubscriptionGetterLikeSlack: the presence manager's
// getPresenceSubscriptionByTeamId (client-boot 4hlf) is the count of
// subscribers for each member presence_sub carries: Clack's own set, the
// viewer in it, one each, and the members plugins subscribed what they
// counted; undefined for a team the client isn't signed in to.
func TestPresenceSubscriptionGetterLikeSlack(t *testing.T) {
	e := newAPICallEnv(t, 5*time.Second)
	counts := func(team string) map[string]int {
		t.Helper()
		var out map[string]int
		e.jsInto(fmt.Sprintf(`const g = T.getExport((x) => typeof x === 'function' && x.name === 'getPresenceSubscriptionByTeamId')
			if (!g) throw new Error('no getPresenceSubscriptionByTeamId export')
			const m = g(%q || T.getRawState().selfTeamIds.teamId)
			return m === undefined ? null : m`, team), &out)
		return out
	}
	self := e.app.C.Creds.UserID
	if m := counts(""); m[self] != 1 {
		t.Errorf("the viewer's count %d in %v, want 1", m[self], m)
	}
	const member = "U0FAKE00077"
	for i := 0; i < 2; i++ {
		if got := e.probe("addMemberToPresenceSubscription", member); got.Settled != "resolved" {
			t.Fatalf("addMemberToPresenceSubscription: %+v", got)
		}
	}
	if m := counts(""); m[member] != 2 {
		t.Errorf("%s subscribed twice counts %d: %v", member, m[member], m)
	}
	if got := e.probe("removeMemberFromPresenceSubscription", member); got.Settled != "resolved" {
		t.Fatalf("removeMemberFromPresenceSubscription: %+v", got)
	}
	if m := counts(""); m[member] != 1 {
		t.Errorf("%s after one leaving counts %d", member, m[member])
	}
	if m := counts("T0NOTMINE1"); m != nil {
		t.Errorf("another team's map %v, want undefined", m)
	}
}

// TestFlannelQueueLikeSlack: flannel queries go through Slack's API queue
// (client-boot 7quX, ApiQ.q): an identical query already running is
// answered by that one (one request, the same answer); at most 5 of one
// method run at once (7 users/list: 5 go out, 2 wait); and an abort
// rejects with AbortError and stops the request, its retries included (a
// 503 is tried 3 times otherwise).
func TestFlannelQueueLikeSlack(t *testing.T) {
	e := newAPICallEnv(t, 5*time.Second)
	const ch = fakeslack.ViewsChannel
	e.fs.SetRoster(ch, fakeslack.SynthMemberID(92101))
	calls := func() int64 { return e.fs.CallCount("edge/users/list") }
	const q = `const query = T.getExport((x) => typeof x === 'function' && x.name === 'query' && Function.prototype.toString.call(x).includes('Unsupported flannel method'))
		const team = T.getRawState().selfTeamIds.teamId
		const list = (marker, signal) => query(team, { method: 'users/list', args: { channels: ['` + ch + `'], count: 100, marker }, signal })
		`
	var ok bool

	n := calls()
	var same bool
	e.jsInto(q+`const [a, b] = await Promise.all([list('dup'), list('dup')]); return a === b`, &same)
	if !same || calls()-n != 1 {
		t.Errorf("two identical queries: the same answer %v, %d requests; want one request answering both", same, calls()-n)
	}

	e.fs.SetFault("edge/users/list", fakeslack.Fault{Delay: 800 * time.Millisecond})
	n = calls()
	e.jsInto(q+`globalThis.many = Promise.all([1, 2, 3, 4, 5, 6, 7].map((i) => list('m' + i))); return true`, &ok)
	time.Sleep(300 * time.Millisecond)
	if got := calls() - n; got != 5 {
		t.Errorf("%d users/list running at once, want 5 (ApiQ's per-method limit)", got)
	}
	e.jsInto(`await many; return true`, &ok)
	if got := calls() - n; got != 7 {
		t.Errorf("%d users/list in all, want the 7", got)
	}
	e.fs.SetFault("edge/users/list", fakeslack.Fault{})

	e.fs.SetFault("edge/users/list", fakeslack.Fault{Status: 503, Times: 3})
	defer e.fs.SetFault("edge/users/list", fakeslack.Fault{})
	n = calls()
	e.jsInto(q+`globalThis.ac = new AbortController(); globalThis.aborted = list('abort', ac.signal).then(() => 'resolved', (err) => err.name); return true`, &ok)
	eventually(t, 5*time.Second, "the first try", func() bool { return calls()-n >= 1 })
	var name string
	e.jsInto(`ac.abort(); return await aborted`, &name)
	time.Sleep(3 * time.Second) // past the retry's wait (60 s in Slack's units, 0.6-2.4 s here)
	if name != "AbortError" || calls()-n != 1 {
		t.Errorf("an aborted query: %q after %d requests, want AbortError and no retry", name, calls()-n)
	}
}

// A plugin's File goes up with its own type, as Slack's FormData sends a
// File: application/octet-stream when it has none (new File([..], name)
// without one), never a type guessed from its name.
func testFileUploadType(t *testing.T) {
	for _, c := range []struct {
		f    File
		want string
	}{
		{File{Name: "a.js", Type: "text/javascript"}, "text/javascript"},
		{File{Name: "a.js"}, "application/octet-stream"},
		{File{Name: "audio_message.m4a", Type: "audio/mp4"}, "audio/mp4"},
	} {
		if got := c.f.UploadType(); got != c.want {
			t.Errorf("%+v: UploadType() = %q, want %q", c.f, got, c.want)
		}
	}
}

// testTextyInputShape: Slick's CharacterCounter finds Slack's editor with
// {filter: isTextyInput}: a react.memo whose type's prototype has a
// getNumCharsOverLimit method. taut's TextyInput native is that shape no
// matter who creates it first, a filter-only patch matches it, and the
// ref its Original gets is Slack's {instance: {quill}}, which the feed
// (the composer's prelude in the app) keeps current.
func testTextyInputShape(t *testing.T) {
	h := newHarness(t)
	// the native exists before any feed is installed, as when the runtime
	// draws TextyInput before the composer's prelude runs
	var shape struct {
		Memo, Method, Known bool
		Name                string
	}
	h.jsInto(`const c = T.nativeFor('TextyInput')
	return { Memo: c?.$$typeof === Symbol.for('react.memo'), Method: typeof c?.type?.prototype?.getNumCharsOverLimit === 'function',
	  Name: T.componentName(c), Known: typeof c === 'function' }`, &shape)
	if !shape.Memo || !shape.Method || !shape.Known || shape.Name != "TextyInput" {
		t.Fatalf("TextyInput native: %+v", shape)
	}

	// CharacterCounter's patch: filter-only, forwarding a ref to Original
	h.js(`
		const isTexty = (c) => c?.$$typeof === Symbol.for('react.memo') && typeof c.type?.prototype?.getNumCharsOverLimit === 'function'
		T.feedNative('TextyInput', (props) => { const { $test, ...rest } = props; return { state: $test || null, props: rest } })
		globalThis.__texty = { handle: null, changes: 0 }
		T.patchComponent({ filter: isTexty }, (Original) => (props) => {
			const ref = React.useCallback((node) => { globalThis.__texty.handle = node }, [])
			return React.createElement(Original, { ...props, ref })
		})
		return 1`)
	eventually(t, 3*time.Second, "TextyInput patched", func() bool {
		h.ui.mu.Lock()
		defer h.ui.mu.Unlock()
		return has(h.ui.patched, "TextyInput")
	})

	nodes := h.render(1, "TextyInput", map[string]any{"maxLength": 10, "$test": map[string]any{"length": 5, "index": 5, "selected": 0}})
	if n := findNative(nodes, "TextyInput"); n == nil {
		t.Fatalf("no TextyInput native drawn: %v", nodes)
	} else if p, _ := n["p"].(map[string]any); p["$test"] != nil || p["ref"] != nil {
		t.Errorf("the feed's data or the ref reached the native: %v", p)
	}
	var q struct {
		Quill, On                  bool
		Length, Index, Sel, OverBy int
	}
	read := `const hd = globalThis.__texty.handle; const quill = hd?.instance?.quill
		return { Quill: !!quill, On: typeof quill?.on === 'function' && typeof quill?.off === 'function',
		  Length: quill?.getLength(), Index: quill?.getSelection(false)?.index, Sel: quill?.getSelection(false)?.length,
		  OverBy: hd?.instance?.getNumCharsOverLimit?.() }`
	eventually(t, 3*time.Second, "the ref's quill", func() bool {
		h.jsInto(read, &q)
		return q.Quill && q.Length == 6
	})
	if !q.On || q.Index != 5 || q.Sel != 0 || q.OverBy != 0 {
		t.Errorf("quill after 5 characters: %+v", q)
	}

	// typing past the limit and selecting: editor-change fires, the quill follows
	h.js(`const quill = globalThis.__texty.handle.instance.quill
		quill.on('editor-change', () => { globalThis.__texty.changes++ })
		return 1`)
	h.render(1, "TextyInput", map[string]any{"maxLength": 10, "$test": map[string]any{"length": 12, "index": 2, "selected": 4}})
	var changes int
	eventually(t, 3*time.Second, "editor-change after the feed changed", func() bool {
		h.jsInto(`return globalThis.__texty.changes`, &changes)
		return changes > 0
	})
	h.jsInto(read, &q)
	if q.Length != 13 || q.Index != 2 || q.Sel != 4 || q.OverBy != 2 {
		t.Errorf("quill after 12 characters, 4 selected: %+v", q)
	}
}

// fakePending is the composer's side of the pending-file hooks.
type fakePending struct {
	mu        sync.Mutex
	files     []PendingFile
	persisted []string
}

func (f *fakePending) install(t *testing.T) {
	list, rename, persist, edit := PendingFiles, RenamePendingFile, PersistPendingFile, EditFile
	t.Cleanup(func() { PendingFiles, RenamePendingFile, PersistPendingFile, EditFile = list, rename, persist, edit })
	PendingFiles = func() []PendingFile {
		f.mu.Lock()
		defer f.mu.Unlock()
		return append([]PendingFile(nil), f.files...)
	}
	RenamePendingFile = func(id, title string) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		for i := range f.files {
			if f.files[i].ID == id {
				f.files[i].Title = title
				return true
			}
		}
		return false
	}
	PersistPendingFile = func(_ context.Context, id string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, p := range f.files {
			if p.ID == id {
				f.persisted = append(f.persisted, id)
				return nil
			}
		}
		return fmt.Errorf("no pending file %s", id)
	}
	EditFile = func(_ context.Context, fileID, title string) (PendingFile, bool, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		for i := range f.files {
			if f.files[i].FileID == fileID {
				f.files[i].Title = title
				return f.files[i], true, nil
			}
		}
		return PendingFile{}, false, nil
	}
}

// testPendingFileShapes: what AnonymiseFileNames' toggle uses. The
// composer's pending files are state.pendingFileUploads (and state.files
// once uploaded); updatePendingFile is a webpack export with meta.name,
// whose action renames through the composer's hook and is visible in the
// same task; maybePersistPendingFileData and editFileApi are thunks over
// the hooks, and editFileApi's new title is in state.files when it
// resolves.
func testPendingFileShapes(t *testing.T) {
	f := &fakePending{files: []PendingFile{
		{ID: "clack_pending_1", Name: "x7k2m9q.png", Title: "x7k2m9q.png", Size: 14, Mimetype: "image/png"},
		{ID: "clack_pending_2", Name: "notes.txt", Title: "notes.txt", Size: 3, Mimetype: "text/plain", FileID: "F0UP"},
	}}
	f.install(t)
	h := newHarness(t)

	var got struct {
		Export, Meta            bool
		Keys, FileKeys          []string
		Title, Status, FileName string
		After                   string
		Unknown                 bool
	}
	h.jsInto(`
		const update = T.getExport((v) => typeof v === 'function' && v.meta?.name === 'updatePendingFile')
		const st = () => T.redux.getStore().getState()
		const e = st().pendingFileUploads?.clack_pending_1
		const out = { Export: typeof update === 'function', Meta: update?.meta?.name === 'updatePendingFile',
		  Keys: Object.keys(st().pendingFileUploads), FileKeys: Object.keys(st().files),
		  Title: e?.title, Status: e?.status, FileName: e?.file?.name, Unknown: st().pendingFileUploads.nope === undefined }
		T.redux.getStore().dispatch(update({ pendingFileId: 'clack_pending_1', title: 'vacation.png' }))
		out.After = st().pendingFileUploads?.clack_pending_1?.title
		return out`, &got)
	if !got.Export || !got.Meta {
		t.Fatalf("updatePendingFile export: %+v", got)
	}
	if fmt.Sprint(got.Keys) != "[clack_pending_1 clack_pending_2]" || fmt.Sprint(got.FileKeys) != "[F0UP]" || !got.Unknown {
		t.Errorf("slices: pendingFileUploads %v, files %v, unknown key undefined: %v", got.Keys, got.FileKeys, got.Unknown)
	}
	if got.Title != "x7k2m9q.png" || got.Status != "pending" || got.FileName != "x7k2m9q.png" {
		t.Errorf("pending entry: %+v", got)
	}
	if got.After != "vacation.png" {
		t.Errorf("title after updatePendingFile = %q, want vacation.png in the same task", got.After)
	}
	if fs := PendingFiles(); fs[0].Title != "vacation.png" {
		t.Errorf("the composer's file after updatePendingFile: %+v", fs[0])
	}

	var res struct {
		Persisted, Missing string
		Edited, Other      string
	}
	h.jsInto(`
		const out = {}
		await T.redux.dispatchThunk('maybePersistPendingFileData', { pendingFileId: 'clack_pending_1' })
		out.Persisted = 'ok'
		try { await T.redux.dispatchThunk('maybePersistPendingFileData', { pendingFileId: 'gone' }); out.Missing = 'resolved' } catch (e) { out.Missing = 'rejected' }
		await T.redux.dispatchThunk('editFileApi', { fileId: 'F0UP', title: 'shopping.txt' })
		out.Edited = T.redux.getRawState()?.files?.F0UP?.title
		try { await T.redux.dispatchThunk('editFileApi', { fileId: 'F0ELSE', title: 'x' }); out.Other = 'resolved' } catch (e) { out.Other = 'rejected' }
		return out`, &res)
	if res.Persisted != "ok" || res.Missing != "rejected" {
		t.Errorf("maybePersistPendingFileData: %+v", res)
	}
	f.mu.Lock()
	persisted := fmt.Sprint(f.persisted)
	f.mu.Unlock()
	if persisted != "[clack_pending_1]" {
		t.Errorf("persisted %s, want [clack_pending_1]", persisted)
	}
	if res.Edited != "shopping.txt" || res.Other != "rejected" {
		t.Errorf("editFileApi: %+v (want files.F0UP.title shopping.txt when it resolves, unknown ids rejected)", res)
	}
}

// TestUploadFileFieldsLikeSlack: a File's own upload fields, as Slack's
// recorder sets them on the File and CustomNameRecording does from
// decodeAudioData (subtype, duration, audio_wave_samples), cross the
// bridge with it both ways: a File Go hands JS comes out a File carrying
// them, and addAndUploadPendingFile's File reaches Go with them. Slack's
// UploadQueue (boot-shared HnCu) sends the subtype with the upload: a name
// recording files.upload uploads names slack_name_pronunciation in
// files.getUploadURL and in completeUpload's files entry.
func TestUploadFileFieldsLikeSlack(t *testing.T) {
	e := newAPICallEnv(t, 5*time.Second)
	type upload struct {
		File File `json:"file"`
	}
	in := File{Name: "audio_name_pronunciation.mp3", Type: "audio/mpeg", Data: []byte("ID3 synthetic")}
	in = withUploadFields(in, "slack_name_pronunciation", 2.5, []float64{12, 40.5, 99})
	var got File
	native := func(ctx context.Context, a upload) (any, error) { got = a.File; return map[string]any{}, nil }
	if _, err := Dispatch(e.ctx(), e.tt, "addAndUploadPendingFile", upload{in}, native); err != nil {
		t.Fatal(err)
	}
	sub, dur, wave := uploadFields(got)
	if got.Name != in.Name || got.Type != in.Type || string(got.Data) != string(in.Data) || sub != "slack_name_pronunciation" ||
		dur != 2.5 || !slices.Equal(wave, []float64{12, 40.5, 99}) {
		t.Errorf("the File across the bridge: %q %q %q, subtype %q, duration %v, audio_wave_samples %v; want its own fields kept",
			got.Name, got.Type, got.Data, sub, dur, wave)
	}

	var id string
	e.jsInto(`const f = Object.assign(new File([new Uint8Array([0x49, 0x44, 0x33, 4, 0, 0, 0, 0, 0, 0])], 'audio_name_pronunciation.mp3', { type: 'audio/mpeg' }),
			{ subtype: 'slack_name_pronunciation', duration: 2.5, audio_wave_samples: [12, 40, 99] })
		return await T.files.upload(f)`, &id)
	if id == "" {
		t.Fatal("files.upload gave no file id")
	}
	for _, u := range e.fs.Uploads() {
		if u.ID != id {
			continue
		}
		if u.Subtype != "slack_name_pronunciation" || u.CompleteSubtype != "slack_name_pronunciation" || u.URLArgs.Get("filename") != "audio_name_pronunciation.mp3" {
			t.Errorf("the upload: subtype %q, completeUpload's %q, filename %q; want the name recording's slack_name_pronunciation in both",
				u.Subtype, u.CompleteSubtype, u.URLArgs.Get("filename"))
		}
		return
	}
	t.Errorf("no upload %s at the server", id)
}

// withUploadFields is f with its own upload fields (taut.File).
func withUploadFields(f File, subtype string, duration float64, wave []float64) File {
	f.Subtype, f.Duration, f.AudioWaveSamples = subtype, duration, wave
	return f
}

// uploadFields is f's own upload fields.
func uploadFields(f File) (string, float64, []float64) {
	return f.Subtype, f.Duration, f.AudioWaveSamples
}

// ShowSendingBot checks bot.user_id !== msg.user to decide whether a bot
// posted on behalf of a person or as itself. state.bots[id] must include
// user_id (and app_id / team_id) so a bot's own messages aren't double-badged.
func testMirrorBotsIncludesUserID(t *testing.T) {
	h := newHarness(t)
	h.app.S.PutBot("B0GITHUB1", store.BotInfo{
		Name:   "GitHub",
		Icon:   "https://avatars.invalid/gh.png",
		AppID:  "A0GITHUB1",
		UserID: "U0GITHUB1",
		TeamID: "T0TEAM001",
	})
	h.app.S.PutBot("B0CACHED1", store.BotInfo{
		Name: "Cached Bot",
		Icon: "https://avatars.invalid/c.png",
	})
	h.app.S.NoteBotUserID("B0CACHED1", "U0CACHED1")

	var got map[string]any
	h.jsInto(`
		const s = T.redux.getRawState()
		return {
			ghUser: s.bots.B0GITHUB1?.user_id,
			ghApp: s.bots.B0GITHUB1?.app_id,
			ghTeam: s.bots.B0GITHUB1?.team_id,
			cachedUser: s.bots.B0CACHED1?.user_id,
		}
	`, &got)
	if got["ghUser"] != "U0GITHUB1" {
		t.Errorf("bots.B0GITHUB1.user_id = %v, want U0GITHUB1", got["ghUser"])
	}
	if got["ghApp"] != "A0GITHUB1" {
		t.Errorf("bots.B0GITHUB1.app_id = %v, want A0GITHUB1", got["ghApp"])
	}
	if got["ghTeam"] != "T0TEAM001" {
		t.Errorf("bots.B0GITHUB1.team_id = %v, want T0TEAM001", got["ghTeam"])
	}
	if got["cachedUser"] != "U0CACHED1" {
		t.Errorf("bots.B0CACHED1.user_id = %v, want U0CACHED1", got["cachedUser"])
	}
}

// TestPluginExperimentOverridesReachCore: whatever a plugin does to Slack's
// experiments slice reaches core's experiment checks, live, and goes away
// with the plugin. Taut's api.experiments (Taut's Experiments,
// BringBackSlackbot) and a raw slice patch (Slick's Experiments) take the
// same path.
func TestPluginExperimentOverridesReachCore(t *testing.T) {
	h := newHarness(t)
	forced := func() map[string]string { return h.app.ForcedExperiments() }

	id := h.install(pluginJS(`class ForceExp extends TautPlugin {
  static id = 'ForceExp'
  static pluginName = 'Force experiments'
  static description = 'forces experiment groups'
  static authors = ['jeremy']
  static category = 'other'
  static defaultConfig = {enabled: false}
  start() {
    this.api.experiments.set('filter_dormant_channels', 'off')
    this.api.experiments.set('clack_test_unassigned', null)
  }
}
return ForceExp`), true)
	eventually(t, renderWait(), "api.experiments in core", func() bool {
		return h.app.Experiment("filter_dormant_channels") == "off"
	})
	// null on an experiment the server never assigned reads the same: nothing to force
	if _, ok := forced()["clack_test_unassigned"]; ok {
		t.Errorf("an unassigned experiment forced to null was sent: %v", forced())
	}
	if err := h.tt.SetEnabled(h.ctx(), id, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, renderWait(), "the groups back after the plugin stopped", func() bool { return len(forced()) == 0 })

	id = h.install(pluginJS(`class PatchExp extends TautPlugin {
  static id = 'PatchExp'
  static pluginName = 'Patch experiments'
  static description = 'patches the experiments slice'
  static authors = ['jeremy']
  static category = 'other'
  static defaultConfig = {enabled: false}
  start() {
    this.api.redux.patchSlice('experiments',
      (name, a) => name === 'sidebar_section_search' ? {...(a ?? {experiment_id: 'from-override', type: 'user'}), group: 'off', log_exposures: false} : a,
      () => ['sidebar_section_search'])
  }
}
return PatchExp`), true)
	eventually(t, renderWait(), "a slice patch in core", func() bool {
		return h.app.Experiment("sidebar_section_search") == "off"
	})
	if err := h.tt.SetEnabled(h.ctx(), id, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, renderWait(), "the patch gone", func() bool { return len(forced()) == 0 })
}

// TestExperimentReadsModule: Clack's own experiment checks are a module
// source in the format the Experiments plugins scan for, next to Slack's
// selectors module.
func TestExperimentReadsModule(t *testing.T) {
	h := newHarness(t)
	var src, got string
	h.jsInto(`return [...T.getModuleSources()].find(([id]) => id === 'clack-experiment-reads')?.[1] ?? ''`, &src)
	for _, want := range []string{`x=n("experiments")`, `"on"===(0,x.getGroupForUser)(s,"filter_dormant_channels")`,
		`"without_edu"===(0,x.getGroupForUser)(s,"dm_recency_sort_rollout")||"with_edu"===(0,x.getGroupForUser)(s,"dm_recency_sort_rollout")`} {
		if !strings.Contains(src, want) {
			t.Errorf("reads module lacks %s:\n%.300s", want, src)
		}
	}
	// Slack's getters answer null for an experiment the viewer isn't in
	h.jsInto(`const m = T.getExport((e) => e && typeof e === 'object' && typeof e.getGroupForUserWithoutExposure === 'function'); return String(m.getGroupForUser({experiments: {}}, 'nope')) + ',' + m.getGroupForUserWithoutExposure({experiments: {a: {group: 'on'}}}, 'a')`, &got)
	if got != "null,on" {
		t.Errorf("selectors: %s", got)
	}
}

// Slack's navigate thunk (client-boot pf/G → navigateInMainWindow, qBXZ):
// Clack opens the views it has through their deep links (UIHooks.DeepLink)
// and, as Slack's, resolves undefined whatever happened, so a caller
// checking `result === false` (Slick's ChatTabs) goes on. A thread opens
// beside its channel (Slack's forceRenderInPrimary draws it alone).
func testNavigateThunk(t *testing.T) {
	h := newHarness(t)
	out := h.js(`
		const r = []
		for (const args of [
			{ id: 'thread', viewType: 'Thread', params: { threadId: 'C0GENERAL1-1700000002.000200', highlightRoot: true }, options: { forceRenderInPrimary: true, forceBackStack: true } },
			{ id: 'C0GENERAL1', viewType: 'Channel' },
			{ id: 'UALICE0001', viewType: 'Profile' },
			{ id: 'whatever', viewType: 'BrowseApps' },
			{ id: 'thread', viewType: 'Thread', params: { threadId: 'nonsense' } },
		]) {
			const v = await T.redux.dispatchThunk('navigate', args)
			r.push(v === undefined ? 'undefined' : v === null ? 'null' : JSON.stringify(v))
		}
		return r`)
	var results []string
	if err := json.Unmarshal(out, &results); err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		if r != "undefined" {
			t.Errorf("navigate #%d resolved %s, Slack's resolves undefined", i, r)
		}
	}
	h.ui.mu.Lock()
	links := slices.Clone(h.ui.links)
	h.ui.mu.Unlock()
	want := []string{
		"slack://channel?id=C0GENERAL1&thread_ts=1700000002.000200",
		"slack://channel?id=C0GENERAL1",
		"slack://user?id=UALICE0001",
	}
	if !slices.Equal(links, want) {
		t.Errorf("deep links %q, want %q", links, want)
	}
}

// Slack's view state as plugins read it (ChatTabs' currentTab): the main
// window's active tab and its primary view. The route Clack shows is a
// Channel view; a thread navigate asked for in the primary view is that
// Thread view while Clack shows it (beside its channel), until the window
// moves on. A route update that comes before the thread's leaves it be.
func testNavigateViewState(t *testing.T) {
	h := newHarness(t)
	var got []string
	view := func(channel, thread string) {
		t.Helper()
		var v string
		h.jsInto(`T.setView(`+jsQuote(channel)+`, `+jsQuote(thread)+`)
			const s = T.redux.getStore().getState()
			const p = s.view?.['v2::main::' + s.window?.main?.activeTab + '::primary']
			return (s.window?.main?.activeTab ?? '-') + ' ' + (p ? p.viewType + ':' + (p.params?.threadId ?? p.id) : '-')`, &v)
		got = append(got, v)
	}
	view("C0GENERAL1", "")
	h.js(`await T.redux.dispatchThunk('navigate', { id: 'thread', viewType: 'Thread', params: { threadId: 'C0GENERAL1-1700000002.000200' }, options: { forceRenderInPrimary: true } }); return null`)
	view("C0GENERAL1", "")                  // the old route, before the thread's
	view("C0GENERAL1", "1700000002.000200") // the thread navigate opened
	view("C0GENERAL1", "")                  // the window moved on
	view("C0GENERAL1", "1700000002.000200") // the same thread opened some other way
	h.js(`await T.redux.dispatchThunk('navigate', { id: 'thread', viewType: 'Thread', params: { threadId: 'C0GENERAL1-1700000003.000300' } }); return null`)
	view("C0GENERAL1", "1700000003.000300") // no forceRenderInPrimary: beside the channel
	want := []string{
		"home Channel:C0GENERAL1",
		"home Channel:C0GENERAL1",
		"home Thread:C0GENERAL1-1700000002.000200",
		"home Channel:C0GENERAL1",
		"home Channel:C0GENERAL1",
		"home Channel:C0GENERAL1",
	}
	if !slices.Equal(got, want) {
		t.Errorf("views %q, want %q", got, want)
	}
}

// A thunk Go registers once the runtime runs (blockkit's sendActions, when
// the plugins started first) gets its JS creator then: a plugin's
// dispatch finds it, though JS rejects a thunk it doesn't know at once.
func testThunkRegisteredLater(t *testing.T) {
	h := newHarness(t)
	h.js(`return null`) // the runtime runs, its natives defined
	h.tt.RegisterThunk("lateThunkForTest", func(ctx context.Context, a []json.RawMessage) (any, error) { return "late", nil })
	var got string
	h.jsInto(`return await T.redux.dispatchThunk('lateThunkForTest', {})`, &got)
	if got != "late" {
		t.Errorf("the late thunk answered %q", got)
	}
}

// A channel's header tab in Slack's view state (Slick's ChatTabs since
// #504 comes back to the canvas, files or pins a channel had open): the
// window showing one has Slack's view for it as the primary view, a
// Canvas view in the channel's tab (inChannelTab) or the channel's view
// with the tab's id (toChannelTab); a view naming another channel isn't
// taken. navigate with such a view opens the channel's tab, Messages for
// "channel", through the tab link (getChannelTabPermalink's).
func TestNavigateHeaderTabs(t *testing.T) {
	h := newHarness(t)
	canvas := `{ id: 'Qp:F0CANVAS1', viewType: 'Canvas', params: { entityId: 'Qp:F0CANVAS1', parentTab: 'C0GENERAL1', tabId: 'Ct0CANVAS1' } }`
	files := `{ id: 'C0GENERAL1', viewType: 'Channel', params: { tabId: 'files', parentTab: 'C0GENERAL1' } }`
	var got []string
	h.jsInto(`const out = []
		for (const tab of [`+canvas+`, `+files+`, { id: 'C0OTHER001', viewType: 'Channel', params: { tabId: 'pins', parentTab: 'C0OTHER001' } }, null]) {
			T.setView('C0GENERAL1', '', tab)
			const s = T.redux.getStore().getState()
			const p = s.view?.['v2::main::' + s.window?.main?.activeTab + '::primary']
			out.push(p.viewType + ':' + p.id + ':' + (p.params?.tabId ?? '-'))
		}
		return out`, &got)
	want := []string{"Canvas:Qp:F0CANVAS1:Ct0CANVAS1", "Channel:C0GENERAL1:files", "Channel:C0GENERAL1:-", "Channel:C0GENERAL1:-"}
	if !slices.Equal(got, want) {
		t.Errorf("views %q, want %q", got, want)
	}
	h.js(`for (const v of [` + canvas + `, ` + files + `, { id: 'C0GENERAL1', viewType: 'Channel', params: { tabId: 'channel', parentTab: 'C0GENERAL1' } }])
			await T.redux.dispatchThunk('navigate', v)
		return null`)
	h.ui.mu.Lock()
	links := slices.Clone(h.ui.links)
	h.ui.mu.Unlock()
	wantLinks := []string{
		"slack://channel?id=C0GENERAL1&tab=Ct0CANVAS1",
		"slack://channel?id=C0GENERAL1&tab=files",
		"slack://channel?id=C0GENERAL1&tab=channel",
	}
	if !slices.Equal(links, wantLinks) {
		t.Errorf("deep links %q, want %q", links, wantLinks)
	}
}

// The stand-in Quill's Go side (ui.go), for quill_test.go.

func composerFocus(tt *Taut, kind string, on bool) { tt.ComposerFocus(kind, on) }

func pasteClipboardOn(tt *Taut) bool { return tt.HasPasteClipboard() }

func preparePaste(ctx context.Context, tt *Taut, kind string, ops json.RawMessage, formats map[string]any) (json.RawMessage, bool) {
	return tt.PreparePastedDelta(ctx, kind, ops, formats)
}

// patchOnFocus is a plugin's part that patches Slack's composer clipboard
// the way Slick's ClearURLs does: on a composer's focusin, through the
// clipboard module's class prototype, once; __restore puts it back.
const patchOnFocus = `globalThis.__seen = []
document.addEventListener('focusin', (e) => {
  const c = e.target.closest && e.target.closest('.ql-container')
  __seen.push(c ? c.getAttribute('data-composer') : 'none')
  const cb = c && c.__quill && c.__quill.getModule('clipboard')
  const proto = cb && Object.getPrototypeOf(cb)
  if (!proto || typeof proto.preparePastedDelta !== 'function' || globalThis.__restore) return
  const prepare = proto.preparePastedDelta
  proto.preparePastedDelta = function (args) {
    const ops = args.pastedDelta.ops.map((op) => typeof op.insert === 'string' ? { ...op, insert: op.insert.replace('utm_source=x&', '') } : op)
    return prepare.call(this, { ...args, pastedDelta: new args.pastedDelta.constructor(ops) })
  }
  globalThis.__restore = () => { proto.preparePastedDelta = prepare }
}, true)
return 0`

// Slack's composer as Quill (05_slack.js): each native composer kind has a
// stand-in .ql-container whose editor is document.activeElement while the
// composer has the keyboard focus (focusin on it, as Slack's), and whose
// __quill's clipboard a plugin patches by its class's prototype. A paste
// goes through the clipboard's preparePastedDelta only while a plugin has
// replaced it (Go is told), with the pasted delta's ops and the caret's
// formats, and what it returns goes in; the plugin's restore turns that
// off again.
func TestQuillClipboardStandIn(t *testing.T) {
	h := newHarness(t)
	ctx := h.ctx()
	ops := json.RawMessage(`[{"insert":"see https://example.com/?utm_source=x&id=7\n"}]`)
	if pasteClipboardOn(h.tt) {
		t.Fatal("pastes go through JS before a plugin patched the clipboard")
	}
	if out, changed := preparePaste(ctx, h.tt, "channel", ops, nil); changed || string(out) != string(ops) {
		t.Fatalf("an unpatched clipboard changed the paste: %s", out)
	}
	h.js(patchOnFocus)
	composerFocus(h.tt, "thread", true)
	eventually(t, 5*time.Second, "the plugin's patch told to Go", func() bool { return pasteClipboardOn(h.tt) })
	var st struct {
		Seen   []string
		Active string
	}
	h.jsInto(`const a = document.activeElement, c = a.closest && a.closest('.ql-container')
return { Seen: __seen, Active: c ? c.getAttribute('data-composer') + ' ' + a.className : a.tagName }`, &st)
	if !slices.Equal(st.Seen, []string{"thread"}) || st.Active != "thread ql-editor" {
		t.Errorf("focusin seen on %q, the active element %q; want the thread composer's .ql-editor", st.Seen, st.Active)
	}
	out, changed := preparePaste(ctx, h.tt, "channel", ops, map[string]any{"blockquote": true})
	if !changed || strings.Contains(string(out), "utm_source") || !strings.Contains(string(out), "id=7") {
		t.Errorf("the patched clipboard's paste: %s (changed %v)", out, changed)
	}
	// the composer's blur leaves the focus nowhere
	composerFocus(h.tt, "thread", false)
	eventually(t, 5*time.Second, "the blur", func() bool {
		var a string
		h.jsInto(`return document.activeElement.tagName`, &a)
		return a == "BODY"
	})
	// the plugin puts the clipboard back: pastes stop going through it
	h.js(`__restore(); return 0`)
	eventually(t, 5*time.Second, "the restore told to Go", func() bool { return !pasteClipboardOn(h.tt) })
	if out, changed := preparePaste(ctx, h.tt, "channel", ops, nil); changed {
		t.Errorf("after the restore the paste changed: %s", out)
	}
}

// slowOnPaste patches the composer clipboard as patchOnFocus does, with a
// preparePastedDelta that takes 3 s and then changes the paste.
const slowOnPaste = `globalThis.__ran = 0
document.addEventListener('focusin', (e) => {
  const c = e.target.closest && e.target.closest('.ql-container')
  const cb = c && c.__quill && c.__quill.getModule('clipboard')
  const proto = cb && Object.getPrototypeOf(cb)
  if (!proto || typeof proto.preparePastedDelta !== 'function' || globalThis.__slow) return
  const prepare = proto.preparePastedDelta
  globalThis.__slow = true
  proto.preparePastedDelta = function (args) {
    const end = Date.now() + 3000
    while (Date.now() < end) {}
    __ran++
    return prepare.call(this, { ...args, pastedDelta: new args.pastedDelta.constructor([{ insert: 'late\n' }]) })
  }
}, true)
return 0`

// The composer's deadline bounds a plugin's preparePastedDelta while it
// runs, not only while it waits for the JS thread: the paste goes in as
// it came at the deadline, and the call runs on to its end, its answer
// dropped. It held the UI goroutine until the plugin returned, up to
// jsrt's task limit.
func TestPreparePasteBoundedWhileRunning(t *testing.T) {
	h := newHarness(t)
	h.js(slowOnPaste)
	composerFocus(h.tt, "channel", true)
	eventually(t, 5*time.Second, "the plugin's patch told to Go", func() bool { return pasteClipboardOn(h.tt) })
	h.js(`return 0`) // nothing queued ahead of the paste: its call runs at once
	ops := json.RawMessage(`[{"insert":"see https://example.com/\n"}]`)
	// the composer's is 150 ms; 500 so a slow runner surely starts the call first
	ctx, cancel := context.WithTimeout(UserAction(context.Background()), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	out, changed := preparePaste(ctx, h.tt, "channel", ops, nil)
	took := time.Since(start)
	if changed || string(out) != string(ops) {
		t.Errorf("a paste whose plugin call ran past the deadline came back %s (changed %v); want it as it came", out, changed)
	}
	if took > 2*time.Second {
		t.Errorf("the paste waited %v for a 3 s plugin call, past its 500 ms", took)
	}
	var ran int
	h.jsInto(`return __ran`, &ran) // after the call: it holds the JS thread
	if ran != 1 {
		t.Errorf("the plugin's call ran %d times, want once, to its end", ran)
	}
}

// A composer focused before the runtime starts is focused in it once it
// has: a plugin that starts then sees the stand-in editor as
// document.activeElement.
func TestQuillFocusBeforeStart(t *testing.T) {
	h := newHarness(t)
	composerFocus(h.tt, "edit", true)
	eventually(t, 5*time.Second, "the edit composer's editor active", func() bool {
		var a string
		h.jsInto(`const a = document.activeElement, c = a.closest && a.closest('.ql-container')
return c ? c.getAttribute('data-composer') : a.tagName`, &a)
		return a == "edit"
	})
}

// Slack renames components between gantry builds (Slick's renamedComponents.ts).
// A plugin patching either the old or new name must reach Clack's boundary.
func testRenamedComponentAliases(t *testing.T) {
	cases := []struct {
		alias  string
		target string
	}{
		{"BroadcastPreamble", "BaseBroadcastPreamble"},
		{"ContextMenuTrigger", "ContextMenuTriggerWithKeyboardFocus"},
		{"BaseMessageFile", "MessageFile"},
		{"BaseMrkdwnChannelComponent", "BaseMrkdwnChannel"},
		{"MenuFromTemplateInner", "MenuFromTemplate"},
	}
	h := newHarness(t)
	for i, tc := range cases {
		h.js(`
			const R = globalThis.React
			api.patchComponent(` + `'` + tc.alias + `'` + `, (Original) => (props) =>
				R.createElement('div', { className: 'alias-hit-` + tc.alias + `' }, R.createElement(Original, props)))
			return 1`)
		nodes := h.render(uint64(6100+i), tc.target, map[string]any{"$key": "k"})
		if !hasClass(nodes, "alias-hit-"+tc.alias) {
			t.Errorf("patching %q did not wrap %q: %v", tc.alias, tc.target, nodes)
		}
		if findNative(nodes, tc.target) == nil {
			t.Errorf("patching %q dropped native %q: %v", tc.alias, tc.target, nodes)
		}
	}
}

// A plugin turns the composer's delta into blocks itself (OwlMode's
// blocks.fromDraft): a message or link slug must come out as Slack's
// createSlugChunkFromOp writes it, not as its label in plain text.
func testFromDraftSlugs(t *testing.T) {
	h := newHarness(t)
	var got []map[string]any
	h.jsInto(`const blocks = await T.blocks.fromDraft([
		{insert: 'someone in #synthetic', attributes: {slackslug: {type: 'message', id: '1700000000.000200', label: 'someone in #synthetic',
			secondaryObjectId: 'C0SYNTH', url: 'https://x.slack.com/archives/C0SYNTH/p1700000000000200', authorId: 'U0SYNTH', tertiaryObjectId: '1700000000.000100'}}},
		{insert: ' '},
		{insert: 'a page', attributes: {slackslug: {type: 'link', id: 'https://example.com/a', url: 'https://example.com/a', label: 'a page'}}},
		{insert: '\n'},
	]); return blocks[0].elements[0].elements`, &got)
	want := []map[string]any{
		{"type": "message_mention", "message_ts": "1700000000.000200", "channel_id": "C0SYNTH",
			"text": "https://x.slack.com/archives/C0SYNTH/p1700000000000200", "url": "https://x.slack.com/archives/C0SYNTH/p1700000000000200",
			"author_id": "U0SYNTH", "thread_ts": "1700000000.000100"},
		{"type": "text", "text": " "},
		{"type": "link", "url": "https://example.com/a", "text": "a page", "truncated": true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("elements = %v\nwant %v", got, want)
	}
}

// Slick's Unsubscribe plugin reads state.threadSub["<channel>-<ts>"].subscribed,
// dispatches getSubscribed when absent, toggles via updateThreadSubscription,
// and reports feedback through enqueueToast with a Toast element.
func TestThreadSubscriptionThunks(t *testing.T) {
	h := newHarness(t)
	const ch, ts = "C0GENERAL1", "1700000002.000200"
	const key = ch + "-" + ts
	h.api.set("subscriptions.thread.get", map[string]any{"ok": true, "subscriptions": []string{ts}})
	h.api.set("subscriptions.thread.remove", map[string]any{"ok": true})
	h.api.set("subscriptions.thread.add", map[string]any{"ok": true})

	var states []any
	h.jsInto(`const out = []
		const key = `+fmt.Sprintf("%q", key)+`
		out.push(T.redux.getRawState().threadSub?.[key]?.subscribed ?? null)
		await T.redux.dispatchThunk('getSubscribed', { channelId: `+fmt.Sprintf("%q", ch)+`, threadTs: `+fmt.Sprintf("%q", ts)+` })
		out.push(T.redux.getRawState().threadSub?.[key]?.subscribed ?? null)
		await T.redux.dispatchThunk('updateThreadSubscription', { channelId: `+fmt.Sprintf("%q", ch)+`, ts: `+fmt.Sprintf("%q", ts)+`, subscribed: false, messageContainerType: 'thread' })
		out.push(T.redux.getRawState().threadSub?.[key]?.subscribed ?? null)
		await T.redux.dispatchThunk('updateThreadSubscription', { channelId: `+fmt.Sprintf("%q", ch)+`, ts: `+fmt.Sprintf("%q", ts)+`, subscribed: true, messageContainerType: 'thread' })
		out.push(T.redux.getRawState().threadSub?.[key]?.subscribed ?? null)
		const Toast = T.getComponent('Toast')
		await T.redux.dispatchThunk('enqueueToast', { element: React.createElement(Toast, { duration: 4000 }, 'Turned off notifications for replies.') })
		return out`, &states)

	want := []any{nil, true, false, true}
	if !reflect.DeepEqual(states, want) {
		t.Fatalf("threadSub states = %v, want %v", states, want)
	}
	if got := h.api.called("subscriptions.thread.get"); len(got) != 1 || got[0].Get("channel") != ch || got[0].Get("thread_ts") != ts {
		t.Errorf("subscriptions.thread.get calls = %v", got)
	}
	if got := h.api.called("subscriptions.thread.remove"); len(got) != 1 || got[0].Get("channel") != ch || got[0].Get("thread_ts") != ts {
		t.Errorf("subscriptions.thread.remove calls = %v", got)
	}
	if got := h.api.called("subscriptions.thread.add"); len(got) != 1 || got[0].Get("channel") != ch || got[0].Get("thread_ts") != ts {
		t.Errorf("subscriptions.thread.add calls = %v", got)
	}
	h.ui.mu.Lock()
	toasts := slices.Clone(h.ui.toasts)
	h.ui.mu.Unlock()
	if len(toasts) == 0 || !strings.Contains(toasts[len(toasts)-1], "Turned off notifications for replies.") {
		t.Errorf("toasts = %v, want Turned off notifications for replies.", toasts)
	}
}
