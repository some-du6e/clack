package jsrt

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/localimg"
)

func TestRuntime(t *testing.T) {
	t.Run("EvalBasics", testEvalBasics)
	t.Run("Errors", testErrors)
	t.Run("TimeoutInterrupts", testTimeoutInterrupts)
	t.Run("PanicsDoNotCrash", testPanicsDoNotCrash)
	t.Run("HostFunctions", testHostFunctions)
	t.Run("Modules", testModules)
	t.Run("PluginIIFE", testPluginIIFE)
	t.Run("RemoteValueWaitsForJSThread", testRemoteValueWaitsForJSThread)
	t.Run("RemoteValueOnJSThread", testRemoteValueOnJSThread)
	t.Run("RemoteValueAfterClose", testRemoteValueAfterClose)
	t.Run("PromiseSettleRace", testPromiseSettleRace)
	t.Run("TimeoutInJobNamesTheTask", testTimeoutInJobNamesTheTask)
	t.Run("WatchdogNamesTheStuckTask", testWatchdogNamesTheStuckTask)
	t.Run("TaskLabel", testTaskLabel)
	t.Run("AtobBtoaGo", testAtobBtoaGo)
	t.Run("ZlibOp", testZlibOp)
	t.Run("IndexedDBPersists", testIndexedDBPersists)
	t.Run("StoredKeysSealed", testStoredKeysSealed)
	t.Run("ObjectURLForImages", testObjectURLForImages)
}

// newTest starts a runtime with a fake fetch and in-memory storage.
func newTest(t testing.TB, opts ...func(*Options)) *Runtime {
	t.Helper()
	var mu sync.Mutex
	var logs []string
	o := Options{
		Log: func(level, msg string) {
			mu.Lock()
			logs = append(logs, level+": "+msg)
			mu.Unlock()
			t.Logf("js %s: %s", level, msg)
		},
		Fetch: fakeFetch,
	}
	for _, f := range opts {
		f(&o)
	}
	r, err := New(o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(r.Close)
	return r
}

// fakeFetch answers http://test/… with synthetic data.
func fakeFetch(ctx context.Context, req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}
	h := http.Header{}
	status := 200
	var out string
	switch req.URL.Path {
	case "/json":
		h.Set("Content-Type", "application/json")
		out = `{"ok":true,"n":42,"q":"` + req.URL.Query().Get("q") + `"}`
	case "/echo":
		h.Set("Content-Type", req.Header.Get("Content-Type"))
		h.Set("X-Method", req.Method)
		h.Set("X-Custom", req.Header.Get("X-Custom"))
		out = string(body)
	case "/slow":
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
		out = "slow"
	case "/404":
		status = 404
		out = "not found"
	case "/bytes":
		h.Set("Content-Type", "application/octet-stream")
		out = string([]byte{0, 1, 2, 255})
	default:
		h.Set("Content-Type", "text/plain")
		out = "hello " + req.URL.Path
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(out)), Request: req}, nil
}

func evalString(t testing.TB, r *Runtime, src string) string {
	t.Helper()
	var s string
	err := r.Do(func(js *Ctx) error {
		v, err := js.Eval("test.js", src)
		if err != nil {
			return err
		}
		s = v.String()
		return nil
	})
	if err != nil {
		t.Fatalf("eval %q: %v", src, err)
	}
	return s
}

func testEvalBasics(t *testing.T) {
	r := newTest(t)
	cases := map[string]string{
		`1+2`:                        "3",
		`'a'.repeat(3)`:              "aaa",
		`[1,2,3].map(x=>x*2).join()`: "2,4,6",
		`typeof React.createElement`: "function",
		`(() => { class A { #x = 5; get x() { return this.#x } static #s = 1; static s() { return A.#s } }; return new A().x + A.s() })()`: "6",
		`10n ** 20n + ''`:               "100000000000000000000",
		`({a:{b:null}}).a?.b?.c ?? 'd'`: "d",
		`Object.groupBy([1,2,3], x => x % 2 ? 'odd' : 'even').odd.length`:           "2",
		`[3,1,2].toSorted().join('')`:                                               "123",
		`'x'.at(-1) + [1,2].findLast(x => x)`:                                       "x2",
		`/(?<=a)b/.test('ab') && /\p{L}/u.test('é') && /[\p{L}--[a-z]]/v.test('A')`: "true",
		`new Set([1,2]).union(new Set([3])).size`:                                   "3",
		`typeof WeakRef + typeof FinalizationRegistry`:                              "functionfunction",
		`new Proxy({}, { get: (_, k) => k + '!' }).hi`:                              "hi!",
		`RegExp.escape('a.b')`:                                                      "\\x61\\.b",
		`Map.groupBy([1,2,3], x => x > 1).get(true).length`:                         "2",
		`(function f() { return 1 }).toString()`:                                    "function f() { return 1 }",
		`new Function('a', 'return a * 2')(21)`:                                     "42",
		`[...(function*(){ yield 1; yield 2 })()].length`:                           "2",
	}
	for src, want := range cases {
		if got := evalString(t, r, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}

func testErrors(t *testing.T) {
	r := newTest(t)
	err := r.Do(func(js *Ctx) error {
		_, err := js.Eval("e.js", `throw new TypeError("boom")`)
		return err
	})
	je, ok := err.(*JSError)
	if !ok || je.Name != "TypeError" || je.Message != "boom" {
		t.Fatalf("err = %#v", err)
	}
	err = r.Do(func(js *Ctx) error {
		_, err := js.Eval("e.js", `syntax error here(`)
		return err
	})
	if je, ok := err.(*JSError); !ok || je.Name != "SyntaxError" {
		t.Fatalf("syntax err = %#v", err)
	}
}

func testTimeoutInterrupts(t *testing.T) {
	r := newTest(t, func(o *Options) { o.Timeout = 200 * time.Millisecond })
	start := time.Now()
	err := r.Do(func(js *Ctx) error {
		_, err := js.Eval("loop.js", `for(;;){}`)
		return err
	})
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("infinite loop not interrupted: %v after %v", err, time.Since(start))
	}
	// still usable afterwards
	if got := evalString(t, r, `1+1`); got != "2" {
		t.Fatalf("after interrupt: %q", got)
	}
}

func testPanicsDoNotCrash(t *testing.T) {
	r := newTest(t)
	err := r.Do(func(js *Ctx) error { panic("boom") })
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Do panic: %v", err)
	}
	r.Post(func(js *Ctx) { panic("posted boom") })
	r.Expose("bad", func(js *Ctx, this Value, args []Value) (any, error) { panic("host boom") })
	if got := evalString(t, r, `try { __clack.bad() } catch (e) { 'caught:' + e.message }`); !strings.Contains(got, "host boom") {
		t.Fatalf("host panic: %s", got)
	}
	if got := evalString(t, r, `40 + 2`); got != "42" {
		t.Fatalf("after panics: %s", got)
	}
}

func testHostFunctions(t *testing.T) {
	r := newTest(t)
	r.Expose("add", func(js *Ctx, this Value, args []Value) (any, error) {
		return args[0].Float() + args[1].Float(), nil
	})
	r.ExposeJSON("echo", func(args []json.RawMessage) (any, error) {
		return map[string]any{"got": args}, nil
	})
	r.ExposeAsync("later", func(ctx context.Context, args []json.RawMessage) (any, error) {
		time.Sleep(10 * time.Millisecond)
		return "done:" + string(args[0]), nil
	})
	if got := evalString(t, r, `__clack.add(2, 40)`); got != "42" {
		t.Fatalf("add = %s", got)
	}
	if got := evalString(t, r, `JSON.stringify(__clack.echo({a:1}, "x"))`); got != `{"got":[{"a":1},"x"]}` {
		t.Fatalf("echo = %s", got)
	}
	_ = r.Do(func(js *Ctx) error {
		_, err := js.Eval("g.js", `globalThis.api = { async run(x) { const v = await __clack.later(x); return {v, ok: true} } }`)
		return err
	})
	out, err := r.Call(context.Background(), "api.run", 7)
	if err != nil || string(out) != `{"v":"done:7","ok":true}` {
		t.Fatalf("Call = %s, %v", out, err)
	}
	// errors cross both ways
	r.Expose("fail", func(js *Ctx, this Value, args []Value) (any, error) {
		return nil, &JSError{Name: "RangeError", Message: "nope"}
	})
	if got := evalString(t, r, `try { __clack.fail() } catch (e) { e.name + ':' + e.message }`); got != "RangeError:nope" {
		t.Fatalf("fail = %s", got)
	}
}

func testModules(t *testing.T) {
	r := newTest(t)
	r.Module("lib", `export const x = 40; export default function add(a) { return a + x }`)
	r.Module("main", `import add, { x } from "lib"; import React from "react"; export const y = add(2); export const r = typeof React.useState;`)
	// top-level await on a timer (I/O-like) settles through Runtime.Import
	r.Module("tla", `await new Promise((r) => setTimeout(r, 20)); export const ready = 'yes';`)
	tla, err := r.Import("tla")
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Do(func(js *Ctx) error {
		if got := tla.Get("ready").String(); got != "yes" {
			t.Errorf("tla ready = %q", got)
		}
		return nil
	})
	ns, err := r.Import("main")
	if err != nil {
		t.Fatal(err)
	}
	var y float64
	var rs string
	_ = r.Do(func(js *Ctx) error {
		y = ns.Get("y").Float()
		rs = ns.Get("r").String()
		return nil
	})
	if y != 42 || rs != "function" {
		t.Fatalf("y=%v r=%v", y, rs)
	}
}

func testPluginIIFE(t *testing.T) {
	r := newTest(t)
	// the shape taut's build:user-plugin emits
	src := `(() => {
var TautPlugin = globalThis.TautPlugin;
class Hello extends TautPlugin { name = "Hello"; #n = 1; start() { return this.#n } }
return Hello;
})()`
	_ = r.Do(func(js *Ctx) error {
		_, err := js.Eval("taut.js", `globalThis.TautPlugin = class TautPlugin {}`)
		return err
	})
	err := r.Do(func(js *Ctx) error {
		cls, err := js.Eval("Hello.js", src)
		if err != nil {
			return err
		}
		inst, err := cls.New()
		if err != nil {
			return err
		}
		v, err := inst.Method("start")
		if err != nil {
			return err
		}
		if v.Int() != 1 || inst.Get("name").String() != "Hello" {
			t.Errorf("plugin: %v %v", v.Int(), inst.Get("name").String())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestJSSuites runs every testdata/*.test.js in a fresh runtime. A suite
// registers tests with test(name, fn) (fn may be async) and uses assert /
// assertEq / assertThrows.
func TestJSSuites(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.test.js")
	for _, f := range files {
		f := f
		t.Run(filepath.Base(f), func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			r := newTest(t)
			if err := r.Do(func(js *Ctx) error {
				_, err := js.Eval("harness.js", jsHarness)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if err := r.Do(func(js *Ctx) error {
				_, err := js.Eval(filepath.Base(f), string(src))
				return err
			}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			out, err := r.Call(ctx, "__runTests")
			if err != nil {
				t.Fatal(err)
			}
			var res []struct {
				Name string `json:"name"`
				OK   bool   `json:"ok"`
				Err  string `json:"err"`
				MS   float64
			}
			if err := json.Unmarshal(out, &res); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if len(res) == 0 {
				t.Fatal("no tests")
			}
			for _, x := range res {
				if !x.OK {
					t.Errorf("%s: %s", x.Name, x.Err)
				}
			}
		})
	}
}

const jsHarness = `
globalThis.__tests = [];
globalThis.test = (name, fn) => __tests.push({ name, fn });
const show = (v) => { try { return JSON.stringify(v) } catch { return String(v) } };
globalThis.assert = (c, msg) => { if (!c) throw new Error('assert failed' + (msg ? ': ' + msg : '')) };
globalThis.assertEq = (a, b, msg) => {
  const sa = show(a), sb = show(b);
  if (sa !== sb || (typeof a !== typeof b)) throw new Error((msg ? msg + ': ' : '') + 'got ' + sa + ' (' + typeof a + '), want ' + sb + ' (' + typeof b + ')');
};
globalThis.assertThrows = async (fn, name) => {
  try { await fn() } catch (e) { if (name && e.name !== name) throw new Error('threw ' + e.name + ': ' + e.message + ', want ' + name); return e }
  throw new Error('did not throw' + (name ? ' ' + name : ''));
};
globalThis.sleep = (ms) => new Promise((r) => setTimeout(r, ms));
globalThis.__runTests = async () => {
  const out = [];
  for (const t of __tests) {
    const t0 = performance.now();
    try {
      await Promise.race([t.fn(), new Promise((_, rej) => setTimeout(() => rej(new Error('test timed out')), 10000))]);
      out.push({ name: t.name, ok: true, MS: performance.now() - t0 });
    } catch (e) {
      out.push({ name: t.name, ok: false, err: (e && e.stack) ? e.message + '\n' + e.stack : String(e) });
    }
  }
  return out;
};
`

// TestLocalTimeZone: Date's local time is the host's zone, the same one Intl
// uses (Slick's OfficeHours builds its windows with getHours/setHours). It
// runs itself again with TZ pinned to a zone that isn't UTC.
func TestLocalTimeZone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Go reads the local zone from the registry on Windows: TZ doesn't set time.Local")
	}
	if os.Getenv("JSRT_TZ_CHILD") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLocalTimeZone$", "-test.count=1", "-test.v")
		cmd.Env = append(os.Environ(), "JSRT_TZ_CHILD=1", "TZ=America/New_York")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: TestLocalTimeZone") {
			t.Fatalf("TZ=America/New_York: %v\n%s", err, out)
		}
		return
	}
	if time.Local.String() != "America/New_York" {
		t.Fatalf("child zone %q", time.Local)
	}
	r := newTest(t)
	got := evalString(t, r, `JSON.stringify((() => {
		const winter = new Date(Date.UTC(2026, 0, 15, 17, 0)), summer = new Date(Date.UTC(2026, 6, 4, 13, 30))
		const set = new Date(Date.UTC(2026, 10, 7, 12, 0)); set.setHours(9, 0, 0, 0)
		return {
			zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
			winter: [winter.getTimezoneOffset(), winter.getHours(), winter.getDate()],
			summer: [summer.getTimezoneOffset(), summer.getHours(), summer.getDay()],
			local: new Date(2026, 6, 4, 9, 30).getTime() === summer.getTime(),
			setHours: set.toISOString(),
			parsed: new Date('2026-01-15T12:00:00').getTime() === winter.getTime(),
			str: winter.toString().includes('GMT-0500'),
			intl: winter.toLocaleTimeString('en-US') === winter.toLocaleTimeString('en-US', { timeZone: 'America/New_York' }),
		}
	})())`)
	want := `{"zone":"America/New_York","winter":[300,12,15],"summer":[240,9,6],"local":true,"setHours":"2026-11-07T14:00:00.000Z","parsed":true,"str":true,"intl":true}`
	if got != want {
		t.Errorf("local time\n got %s\nwant %s", got, want)
	}
}

// A user's timer that comes due during a steady stream of in-order tasks
// (socket events, store updates) fires after the ones queued before it,
// and the plain queue (the renders, the views' reads) gets its turns
// meanwhile. Promoting every in-order task waiting, again after each
// batch, held the timer and every plain task until the stream paused.
func TestUserTimerLeavesThePlainQueueItsTurns(t *testing.T) {
	r := newTest(t)
	fired := make(chan time.Time, 1)
	r.Expose("timerFired", func(*Ctx, Value, []Value) (any, error) {
		select {
		case fired <- time.Now():
		default:
		}
		return nil, nil
	})
	if _, err := r.Eval("timer.js", `globalThis.lane = { timer() { setTimeout(() => __clack.timerFired(), 20) } }`); err != nil {
		t.Fatal(err)
	}
	// in-order tasks of 3 ms, one every 2 ms: the in-order queue never
	// runs dry while the stream goes on
	stop := make(chan struct{})
	var bg sync.WaitGroup
	bg.Add(1)
	go func() {
		defer bg.Done()
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				r.PostInOrder(func(*Ctx) { time.Sleep(3 * time.Millisecond) })
			}
		}
	}()
	defer func() {
		close(stop)
		bg.Wait()
		_ = r.Do(func(*Ctx) error { return nil })
	}()
	time.Sleep(40 * time.Millisecond)
	if _, err := r.Call(UserBlocking(context.Background()), "lane.timer"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond) // the timer comes due while the stream goes on
	t0 := time.Now()
	ran := make(chan struct{})
	r.Post(func(*Ctx) { close(ran) })
	select {
	case <-ran:
		if d := time.Since(t0); d > 800*time.Millisecond {
			t.Errorf("a plain task ran %v after it was queued, the in-order stream going on: the due user timer held the queue", d.Round(time.Millisecond))
		}
	case <-time.After(1500 * time.Millisecond):
		t.Error("a plain task never ran while the in-order stream went on: the due user timer held the queue")
	}
	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Error("the user's timer never fired while the in-order stream went on")
	}
}

// parkJS parks the JS thread inside the engine (a host function called
// from JS, so a jr_eval is on the wasm stack) until the returned release
// is called.
func parkJS(t *testing.T, r *Runtime) (release func()) {
	t.Helper()
	parked, unpark := make(chan struct{}), make(chan struct{})
	r.Expose("park", func(*Ctx, Value, []Value) (any, error) {
		close(parked)
		<-unpark
		return nil, nil
	})
	r.Post(func(js *Ctx) { _, _ = js.Eval("park.js", "__clack.park()") })
	select {
	case <-parked:
	case <-time.After(5 * time.Second):
		t.Fatal("the JS thread never reached the park host function")
	}
	var once sync.Once
	release = func() { once.Do(func() { close(unpark) }) }
	t.Cleanup(release)
	return release
}

// testRemoteValueWaitsForJSThread: Runtime.Eval hands its Value to the
// caller's goroutine, and Value is a fmt.Stringer, so fmt.Sprint(v) there
// called jr_to_string from that goroutine while the JS thread was inside
// the engine too: two goroutines in one wasm instance, sharing its stack
// pointer and malloc. The plugin-bench gaps job's probe (fmt.Sprint of an
// Eval result between scroll frames) hit "wasm error: out of bounds memory
// access" in jr_call that way. Off the JS thread a Value's methods must
// wait for the JS thread instead, and so must the Values they return.
func testRemoteValueWaitsForJSThread(t *testing.T) {
	r := newTest(t)
	v, err := r.Eval("v.js", `({s: "hello", o: {n: 42}})`)
	if err != nil {
		t.Fatal(err)
	}
	release := parkJS(t, r)

	got := make(chan string, 1)
	go func() {
		// a derived Value (Get) is as remote as the one it came from
		got <- fmt.Sprint(v.Get("s"), " ", v.Get("o").Get("n").Int())
	}()
	select {
	case s := <-got:
		t.Fatalf("Value methods ran off the JS thread while it was inside the engine (got %q)", s)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	select {
	case s := <-got:
		if s != "hello 42" {
			t.Fatalf("got %q, want %q", s, "hello 42")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the off-thread Value call never completed")
	}
	if err := r.Do(func(js *Ctx) error { return nil }); err != nil {
		t.Fatalf("the runtime didn't survive: %v", err)
	}
}

// testRemoteValueOnJSThread: a remote Value handed back to the JS thread
// (into a Do) works there directly, without a Do round trip into itself.
func testRemoteValueOnJSThread(t *testing.T) {
	r := newTest(t)
	v, err := r.Eval("v.js", `({f(x) { return x * 2 }})`)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := r.Do(func(js *Ctx) error {
		x, err := v.Method("f", 21)
		n = x.Int()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n != 42 {
		t.Fatalf("f(21) = %d", n)
	}
	// and from the caller's goroutine, while nothing else runs
	x, err := v.Method("f", 4)
	if err != nil || x.Int() != 8 {
		t.Fatalf("off-thread f(4) = %v, %v", x, err)
	}
}

// testRemoteValueAfterClose: a remote Value outliving its runtime is
// undefined, not a hang or a call into a closed engine.
func testRemoteValueAfterClose(t *testing.T) {
	r := newTest(t)
	v, err := r.Eval("v.js", `({s: "x"})`)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	<-r.Done()
	done := make(chan string, 1)
	go func() { done <- v.Get("s").String() }()
	select {
	case s := <-done:
		if s != "undefined" {
			t.Fatalf("got %q after Close", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a remote Value's method hung after Close")
	}
}

// testPromiseSettleRace: NewPromise's resolve and reject may be called
// from any goroutine, once between them; called at the same time, both
// passed the unsynchronized once check and Posted a settle, the second
// calling its freed functions.
func testPromiseSettleRace(t *testing.T) {
	r := newTest(t)
	const n = 64
	var settles []func()
	if err := r.Do(func(js *Ctx) error {
		for i := 0; i < n; i++ {
			_, resolve, reject := js.NewPromise()
			settles = append(settles, func() { resolve(1) }, func() { reject(errors.New("no")) })
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, f := range settles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			f()
		}()
	}
	close(start)
	wg.Wait()
	if err := r.Do(func(js *Ctx) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

// logSink collects a Runtime's log lines.
type logSink struct {
	mu    sync.Mutex
	lines []string
}

func (s *logSink) log(level, msg string) {
	s.mu.Lock()
	s.lines = append(s.lines, level+": "+msg)
	s.mu.Unlock()
}

// wait returns the first line containing sub, failing after 10 s.
func (s *logSink) wait(t *testing.T, sub string) string {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		for _, l := range s.lines {
			if strings.Contains(l, sub) {
				s.mu.Unlock()
				return l
			}
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("no log line with %q in %q", sub, s.lines)
	return ""
}

// "uncaught (in job): jsrt: timeout" once said nothing about which task
// ran the job; it names the task now (here the Call's path) and how long
// it ran.
func testTimeoutInJobNamesTheTask(t *testing.T) {
	var sink logSink
	r := newTest(t, func(o *Options) { o.Timeout = 200 * time.Millisecond; o.Log = sink.log })
	if err := r.Do(func(js *Ctx) error {
		_, err := js.Eval("flood.js", `globalThis.floodJobs = () => { (function f() { Promise.resolve().then(f) })(); return 1 }`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Call(context.Background(), "floodJobs"); err != nil {
		t.Fatal(err)
	}
	l := sink.wait(t, "uncaught (in job)")
	if !strings.Contains(l, "uncaught (in job) in Call floodJobs, running ") || !strings.Contains(l, "jsrt: timeout") {
		t.Errorf("timeout line %q doesn't name the Call", l)
	}
	if got := evalString(t, r, `'alive'`); got != "alive" {
		t.Fatalf("after the flood: %q", got)
	}

	// a Post names the Go function that queued it
	r.Post(func(js *Ctx) {
		_, _ = js.Eval("flood2.js", `(function f() { Promise.resolve().then(f) })()`)
	})
	l = sink.wait(t, "in Post from ")
	if !strings.Contains(l, "Post from jsrt.testTimeoutInJobNamesTheTask") {
		t.Errorf("timeout line %q doesn't name the Post's caller", l)
	}
}

// The watchdog's "abandoning the JS runtime" line names the stuck task.
func testWatchdogNamesTheStuckTask(t *testing.T) {
	var sink logSink
	r := newTest(t, func(o *Options) { o.Timeout = 200 * time.Millisecond; o.Log = sink.log })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	r.Expose("stuck", func(js *Ctx, this Value, args []Value) (any, error) {
		select {
		case <-release:
		case <-time.After(30 * time.Second):
		}
		return nil, nil
	})
	err := r.Do(func(js *Ctx) error {
		_, err := js.Eval("stuck.js", `__clack.stuck()`)
		return err
	})
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("stuck task: %v", err)
	}
	l := sink.wait(t, "abandoning the JS runtime")
	if !strings.Contains(l, "a task (Do from jsrt.testWatchdogNamesTheStuckTask, running ") {
		t.Errorf("watchdog line %q doesn't name the task", l)
	}
}

// Timers are named by id.
func testTaskLabel(t *testing.T) {
	for _, tc := range []struct {
		t    task
		want string
	}{
		{task{kind: "timer", what: "12"}, "timer 12"},
		{task{kind: "Call", what: "taut.rtmEvent"}, "Call taut.rtmEvent"},
		{task{kind: "setImmediate"}, "setImmediate"},
	} {
		if got := tc.t.label(); got != tc.want {
			t.Errorf("label %q, want %q", got, tc.want)
		}
	}
	tk := task{kind: "Post", pc: callerPC(0)}
	if got := tk.label(); got != "Post from jsrt.testTaskLabel" {
		t.Errorf("Post label %q", got)
	}
}

// TestFreedValueNotReleasedTwice: a Value freed by hand (NewPromise's
// settle functions, after every resolve) must not be released again when
// Go collects it. The engine reuses the freed handle number for the next
// value, so a second release frees that live value's slot, and the slot
// then holds whatever comes after: Taut's componentElement saw its props
// or its element turn into __clack (React #31) and its function into a
// non-function ("TypeError: not a function").
func TestFreedValueNotReleasedTwice(t *testing.T) {
	r := newTest(t)
	var live Value
	func() {
		var resolve func(any)
		if err := r.Do(func(js *Ctx) error {
			_, resolve, _ = js.NewPromise()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		resolve(1) // Posts the settle, which Frees resolve's and reject's Values
		if err := r.Do(func(js *Ctx) error {
			// takes the handle number reject's Value just gave back
			var err error
			live, err = js.ParseJSON([]byte(`{"keep":"me"}`))
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}()
	// collect the freed Values (resolve is out of scope) and let any
	// cleanup's release run on the JS thread; then hand out more handles
	for i := 0; i < 20; i++ {
		runtime.GC()
		time.Sleep(5 * time.Millisecond)
		_ = r.Do(func(js *Ctx) error {
			for j := 0; j < 4; j++ {
				_, _ = js.ParseJSON([]byte(`"other"`))
			}
			return nil
		})
	}
	var got string
	if err := r.Do(func(js *Ctx) error {
		got = live.Get("keep").String()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got != "me" {
		t.Fatalf(`live value's "keep" is %q after the freed Values were collected; its handle was released twice`, got)
	}
}

// A setTimeout(0) yield loop the user's input started gives the queue a
// turn between its slices, as a browser's does: the user's lane passes to
// the input's own timers, not to the timers they set in turn. Fired back
// to back on the user's lane, such a loop (HaikuWarning compacting its
// dictionary after a send) held every plain task (React's scheduler, the
// plugins' renders, view reads) until its chain ran out, 10 s after Enter.
func TestUserYieldLoopLetsTheQueueRun(t *testing.T) {
	r := newTest(t)
	if _, err := r.Eval("loop.js", `globalThis.loop = {
		start(ms) {
			const end = Date.now() + ms
			const slice = () => {
				const t0 = Date.now()
				while (Date.now() - t0 < 2) {}
				if (Date.now() < end) setTimeout(slice, 0)
			}
			setTimeout(slice, 0)
		},
	}`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{{"send", UserChain(context.Background())}, {"click", UserBlocking(context.Background())}} {
		if _, err := r.Call(tc.ctx, "loop.start", 300); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond) // the loop is running
		t0 := time.Now()
		ran := make(chan time.Duration, 1)
		r.Post(func(*Ctx) { ran <- time.Since(t0) })
		d := <-ran
		t.Logf("%s: a plain task ran %v after it was queued, a 300 ms yield loop of 2 ms slices running", tc.name, d.Round(time.Millisecond))
		if d > 60*time.Millisecond {
			t.Errorf("%s: a plain task waited %v behind the user's yield loop", tc.name, d.Round(time.Millisecond))
		}
		time.Sleep(350 * time.Millisecond) // the loop ends
		_ = r.Do(func(*Ctx) error { return nil })
	}
}

// What comes in order with the user's input (a socket event, a store
// update) runs ahead of the queued renders, as Slack's store takes an
// event when it arrives and its renders follow: a user's chain that waits
// for one (Owl's view_opened, after its executeAppAction) waited behind
// every render queued before it.
func TestInOrderRunsAheadOfRenders(t *testing.T) {
	l := newLaneRecorder(t)
	g := l.hold("G", true)
	for i := 0; i < 4; i++ {
		l.post(l.r.Post, fmt.Sprintf("render%d", i))
	}
	l.post(l.r.PostInOrder, "view_opened")
	l.post(l.r.Post, "render4")
	l.post(l.r.PostInOrder, "store")
	close(g)
	l.drain()
	if got, want := l.got(), "G, view_opened, store, render0, render1, render2, render3, render4"; got != want {
		t.Errorf("ran %s,\nwant %s", got, want)
	}
}

// Rects and continuous events queued while the JS thread is busy wait as
// one task each, the newest: the layout as it is now, the pointer where it
// is now. Each frame's SetRects (every frame while scrolling) and mouse
// move queued a task of its own, and the user's next send ran behind a
// hundred stale ones.
func TestQueuedRectsAndMovesCoalesce(t *testing.T) {
	r := newTest(t)
	if _, err := r.Eval("count.js", `globalThis.__counts = { rects: 0, moves: 0, lastX: -1, keys: 0 }
		const setRects = __clack.setRects
		__clack.setRects = (rects) => { __counts.rects++; __counts.keys = Object.keys(rects).length; return setRects(rects) }
		const dispatch = __clack.dispatch
		__clack.dispatch = (k, e) => {
			if (e.type === 'mousemove') { __counts.moves++; __counts.lastX = e.clientX }
			return dispatch(k, e)
		}
		globalThis.counts = () => __counts`); err != nil {
		t.Fatal(err)
	}
	hold, running := make(chan struct{}), make(chan struct{})
	r.Post(func(*Ctx) {
		close(running)
		<-hold
	})
	<-running
	for i := 0; i < 100; i++ {
		r.SetRects(map[int]Rect{i: {X: float32(i), W: 10, H: 10}})
		ev, _ := json.Marshal(map[string]any{"type": "mousemove", "clientX": i, "clientY": 5})
		r.DispatchEvent(0, ev)
	}
	close(hold)
	_ = r.Do(func(*Ctx) error { return nil })
	raw, err := r.Call(context.Background(), "counts")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Rects, Moves, LastX, Keys int
	}
	_ = json.Unmarshal(raw, &c)
	if c.Rects != 1 || c.Keys != 100 {
		t.Errorf("%d setRects calls with %d boxes the last, want one with all 100", c.Rects, c.Keys)
	}
	if c.Moves != 1 || c.LastX != 99 {
		t.Errorf("%d mousemoves dispatched, the last at x=%d; want the newest alone (x=99)", c.Moves, c.LastX)
	}
}

// The collector's cleanups queue a handle release between two moves
// (releaseLater, on its own goroutine, after any collection): the moves
// still go out as one, the newest. A release runs no JS, so nothing sees
// the move run ahead of it; counted as a task queued after the move, it
// split them (train-163's push ci 45025576198: 2 mousemoves, the last at
// x=99, in TestQueuedRectsAndMovesCoalesce's 100).
func TestMovesCoalesceAcrossAHandleRelease(t *testing.T) {
	r := newTest(t)
	if _, err := r.Eval("count.js", `globalThis.__moves = []
		const dispatch = __clack.dispatch
		__clack.dispatch = (k, e) => { if (e.type === 'mousemove') __moves.push(e.clientX); return dispatch(k, e) }
		globalThis.moves = () => __moves`); err != nil {
		t.Fatal(err)
	}
	hs := leaked(t, r, 1)
	unblock := blockJS(t, r)
	move := func(x int) {
		ev, _ := json.Marshal(map[string]any{"type": "mousemove", "clientX": x, "clientY": 5})
		r.DispatchEvent(0, ev)
	}
	move(1)
	r.releaseLater(hs[0])
	move(2)
	unblock()
	_ = r.Do(func(*Ctx) error { return nil })
	raw, err := r.Call(context.Background(), "moves")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "[2]" {
		t.Errorf("mousemoves dispatched at %s, want the newest alone ([2])", raw)
	}
}

// A drag's last pointermove, dispatched before its pointerup, runs before
// it however much plain work is queued: the pointerup goes on the user's
// lane ahead of the queue and takes the move queued before it along, as a
// browser dispatches input in order. Run behind the queue, the move came
// after the up, and a drag ended where its previous move had left it.
func TestMoveBeforeLaterUpUnderBacklog(t *testing.T) {
	r := newTest(t)
	if _, err := r.Eval("seen.js", `globalThis.__seen = []
		const dispatch = __clack.dispatch
		__clack.dispatch = (k, e) => { __seen.push(e.type); return dispatch(k, e) }
		globalThis.seen = () => __seen`); err != nil {
		t.Fatal(err)
	}
	hold, running := make(chan struct{}), make(chan struct{})
	r.Post(func(*Ctx) {
		close(running)
		<-hold
	})
	<-running
	for i := 0; i < 20; i++ { // the renders queued meanwhile
		r.Post(func(js *Ctx) {
			arr := js.Global().Get("__seen")
			_, _ = arr.Method("push", "render")
		})
	}
	move, _ := json.Marshal(map[string]any{"type": "pointermove", "clientX": 40, "clientY": 5, "buttons": 1})
	up, _ := json.Marshal(map[string]any{"type": "pointerup", "clientX": 40, "clientY": 5})
	r.DispatchEvent(0, move)
	r.DispatchEvent(0, up)
	close(hold)
	_ = r.Do(func(*Ctx) error { return nil })
	raw, err := r.Call(context.Background(), "seen")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	_ = json.Unmarshal(raw, &got)
	if len(got) < 2 || got[0] != "pointermove" || got[1] != "pointerup" {
		t.Errorf("ran %v: want the pointermove, then the pointerup, then the renders", got)
	}
}

func testAtobBtoaGo(t *testing.T) {
	for in, want := range map[string]string{"aGk=": "hi", "aGk": "hi", " aG\nk= ": "hi", "": "", "/w==": "ÿ", "AAEC": "\x00\x01\x02"} {
		if got, ok := atobGo(in); !ok || got != want {
			t.Errorf("atob(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"a", "a===", "ab=c", "*abc", "aGk==="} {
		if _, ok := atobGo(bad); ok {
			t.Errorf("atob(%q) accepted", bad)
		}
	}
	for in, want := range map[string]string{"hi": "aGk=", "ÿ": "/w==", "": ""} {
		if got, ok := btoaGo(in); !ok || got != want {
			t.Errorf("btoa(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	if _, ok := btoaGo("π"); ok {
		t.Error("btoa accepted a code point above U+00FF")
	}
	// fast: a dictionary-sized payload in well under the task timeout
	big := strings.Repeat("éabc", 200000)
	t0 := time.Now()
	enc, ok := btoaGo(big)
	dec, ok2 := atobGo(enc)
	if !ok || !ok2 || dec != big || time.Since(t0) > 2*time.Second {
		t.Errorf("round trip ok=%v/%v equal=%v in %v", ok, ok2, dec == big, time.Since(t0))
	}
}

func testZlibOp(t *testing.T) {
	// made by Python's gzip module: another implementation's output inflates
	py, _ := base64.StdEncoding.DecodeString("H4sIAAAAAAACA0vMU8jPSVEozsxJzStRKMjPSwEA9skZVxIAAAA=")
	if out, err := zlibOp("d", "gzip", py); err != nil || string(out) != "an old silent pond" {
		t.Fatalf("inflate python gzip: %q %v", out, err)
	}
	in := []byte(strings.Repeat("splash silence again ", 1000))
	for _, f := range []string{"gzip", "deflate", "deflate-raw"} {
		z, err := zlibOp("c", f, in)
		if err != nil || len(z) == 0 || len(z) >= len(in) {
			t.Fatalf("%s compress: %d bytes, %v", f, len(z), err)
		}
		back, err := zlibOp("d", f, z)
		if err != nil || !bytes.Equal(back, in) {
			t.Fatalf("%s round trip: %v", f, err)
		}
	}
	if _, err := zlibOp("d", "gzip", []byte{1, 2, 3}); err == nil {
		t.Error("garbage inflated")
	}
	if _, err := zlibOp("c", "brotli", in); err == nil {
		t.Error("unknown format accepted")
	}
	// a bomb past maxInflate is refused, not buffered whole
	old := maxInflate
	maxInflate = 4 << 20
	defer func() { maxInflate = old }()
	var bomb bytes.Buffer
	w := gzip.NewWriter(&bomb)
	zero := make([]byte, 1<<20)
	for i := int64(0); i < maxInflate>>20+1; i++ {
		w.Write(zero)
	}
	w.Close()
	if _, err := zlibOp("d", "gzip", bomb.Bytes()); err == nil {
		t.Error("output cap not enforced")
	}
}

// testIndexedDBPersists: records, non-extractable CryptoKeys among them,
// survive into a new runtime over the same storage.
func testIndexedDBPersists(t *testing.T) {
	kvs := map[string]KV{}
	master := bytes.Repeat([]byte{7}, 32)
	storage := func(o *Options) {
		o.MasterKey = func() ([]byte, error) { return master, nil }
		o.Storage = func(ns string) KV {
			if kvs[ns] == nil {
				kvs[ns] = NewMemKV()
			}
			return kvs[ns]
		}
	}
	const open = `const open = () => new Promise((resolve, reject) => {
		const req = indexedDB.open('persist', 1)
		req.onupgradeneeded = () => req.result.createObjectStore('keys')
		req.onsuccess = () => resolve(req.result)
		req.onerror = () => reject(req.error)
	})
	const done = (req) => new Promise((resolve, reject) => { req.onsuccess = () => resolve(req.result); req.onerror = () => reject(req.error) })
	const alg = { name: 'ECDSA', hash: 'SHA-256' }, data = new Uint8Array([1, 2, 3])
	`
	run := func(body string) string {
		r := newTest(t, storage)
		defer r.Close()
		if _, err := r.Eval("t.js", "globalThis.run = async () => {"+open+body+"}"); err != nil {
			t.Fatal(err)
		}
		out, err := r.Call(t.Context(), "run")
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	sig := run(`const pair = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign', 'verify'])
		const db = await open()
		const tx = db.transaction('keys', 'readwrite')
		tx.objectStore('keys').put({ priv: pair.privateKey, pub: pair.publicKey }, 'device')
		await new Promise((resolve) => { tx.oncomplete = resolve })
		return btoa(String.fromCharCode(...new Uint8Array(await crypto.subtle.sign(alg, pair.privateKey, data))))`)
	got := run(`const db = await open()
		const { priv, pub } = await done(db.transaction('keys').objectStore('keys').get('device'))
		const old = Uint8Array.from(atob(` + sig + `), (c) => c.charCodeAt(0))
		const fresh = await crypto.subtle.sign(alg, priv, data)
		return [priv.extractable, await crypto.subtle.verify(alg, pub, old, data), await crypto.subtle.verify(alg, pub, fresh, data)].join()`)
	if got != `"false,true,true"` {
		t.Errorf("after reopening: %s", got)
	}
}

// testStoredKeysSealed: a key's bytes are neither in storage nor readable
// by editing what is, and a clear-text key stored earlier is sealed.
func testStoredKeysSealed(t *testing.T) {
	kv := NewMemKV()
	raw := bytes.Repeat([]byte{0xa5}, 32)
	clear := base64.StdEncoding.EncodeToString(raw)
	kv.Set(`["old"]`, `{"version":1,"stores":{"keys":{"keyPath":null,"autoIncrement":false}}}`)
	kv.Set(`["old","keys","\"k\""]`, `["key","secret",false,{"name":"AES-GCM","length":256},["encrypt","decrypt"],"`+clear+`"]`)
	master := bytes.Repeat([]byte{7}, 32)
	options := func(o *Options) {
		o.MasterKey = func() ([]byte, error) { return master, nil }
		o.Storage = func(string) KV { return kv }
	}
	run := func() string {
		r := newTest(t, options)
		defer r.Close()
		if _, err := r.Eval("t.js", `globalThis.run = async () => {
			const done = (req) => new Promise((resolve, reject) => { req.onsuccess = () => resolve(req.result); req.onerror = () => reject(req.error) })
			const db = await done(indexedDB.open('old'))
			const key = await done(db.transaction('keys').objectStore('keys').get('k'))
			const iv = new Uint8Array(12)
			const sealed = await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, iv)
			const exported = await crypto.subtle.exportKey('raw', key).then(() => 'exported', (e) => e.name)
			return [key.extractable, sealed.byteLength, exported].join()
		}`); err != nil {
			t.Fatal(err)
		}
		out, err := r.Call(t.Context(), "run")
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	for range 2 { // the run that seals it, then a restart
		if got := run(); got != `"false,28,InvalidAccessError"` {
			t.Errorf("the stored key: %s", got)
		}
		for _, name := range kv.Keys() {
			if v, _ := kv.Get(name); strings.Contains(v, clear) {
				t.Errorf("%s still holds the key in clear", name)
			}
		}
	}
}

// testObjectURLForImages: an image blob's object URL is readable natively
// until it is revoked or the runtime closes.
func testObjectURLForImages(t *testing.T) {
	r := newTest(t)
	if _, err := r.Eval("t.js", `globalThis.make = () => URL.createObjectURL(new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' }))`); err != nil {
		t.Fatal(err)
	}
	make := func() string {
		out, err := r.Call(t.Context(), "make")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Trim(string(out), `"`)
	}
	revoked, kept := make(), make()
	if b, ok := localimg.Get(revoked); !ok || string(b) != "\x01\x02\x03" {
		t.Fatalf("Get(%q) = %v, %v", revoked, b, ok)
	}
	if _, err := r.Eval("r.js", `URL.revokeObjectURL('`+revoked+`')`); err != nil {
		t.Fatal(err)
	}
	if _, ok := localimg.Get(revoked); ok {
		t.Error("a revoked URL still holds its bytes")
	}
	r.Close()
	<-r.Done()
	if _, ok := localimg.Get(kept); ok {
		t.Error("a closed runtime's URL still holds its bytes")
	}
}

// TestAssetPackFresh: assets.pack must match the files it is built from.
func TestAssetPackFresh(t *testing.T) {
	got, err := unpackAssets()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range PackFiles {
		want, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got[name], want) {
			t.Errorf("assets.pack is stale for %s: run go generate ./internal/jsrt and commit assets.pack", name)
		}
	}
}
