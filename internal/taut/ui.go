package taut

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// UIHooks connect plugins to Clack's native UI. The ui root fills them in
// (wiring slackc, popups, composer); every field is optional. They are
// called from any goroutine (often the JS thread), so they must not block.
type UIHooks struct {
	// Attached is called once the JS runtime is up, with the slackc.Bridge
	// implementation (ui root: slackc.SetBridge(b)).
	Attached func(b *Bridge)
	// Deliver installs a host tree for a root (slackc.Deliver).
	Deliver func(root uint64, tree []byte)
	// ReconcilerRecovered says a JS timeout cut React off and every root
	// mounted so far is gone from JS: mount them again after wait
	// (slackc.RemountAll; jsrt's Options.OnReconcilerRecover).
	ReconcilerRecovered func(wait time.Duration)
	// SetPatched is the full set of patched component names (slackc.SetPatched).
	SetPatched func(names []string)
	// CallGo runs a slackc Go func that crossed into JS as {"$gofn":id}.
	CallGo func(id int64, args []byte) ([]byte, error)
	// SetStyle / RemoveStyle feed slackc's CSS engine (api.setStyle, user CSS "user").
	SetStyle    func(key, css string)
	RemoveStyle func(key string)
	// Overlays is every open plugin modal/overlay; their roots' trees come
	// through Deliver (ids with bit 52 set).
	Overlays func(o []Overlay)
	// PreferencesTabs lists tabs plugins added to Preferences.
	PreferencesTabs func(tabs []PreferencesTab)
	// Invalidate asks for a redraw (patched views changed, settings changed).
	Invalidate func()
	// Toast shows a short notice (enqueueHuddleToast); el is a root to
	// render when the content is a React element (0 = text only).
	Toast func(text string, icon string, d time.Duration)
	// OpenPreferences opens Preferences (on a tab when given).
	OpenPreferences func(tab string)
	// DeepLink opens a slack:// URI inside Clack (Slack's handleDeepLink
	// thunk: slack://channel?team=…&id=…, slack://user?…, slack://app?…);
	// true if it was handled. nil: handleDeepLink resolves false.
	DeepLink func(uri string) bool
	// ThreadPane answers api.threads.usePane(): op loaded | topReply |
	// jumpToReply for the pane showing ch/threadTs.
	ThreadPane func(op, ch, threadTs, arg string) any
	// Input is Slack's input proxy for a composer: op isEmpty | getContents
	// | setContents | focus | insertText.
	Input func(op string, where InputWhere, arg json.RawMessage) any
	// SetLocalDraft puts a draft (Slack's setLocalDraft action) into its composer.
	SetLocalDraft func(draft json.RawMessage)
	// SwitchAccount signs in as creds (empty: show the sign-in screen).
	SwitchAccount func(c slack.Creds)
	// OnDocument gets the DOM plugins append to document.body (a host
	// tree) and every <style> in document.head (slackc.SetDocument).
	OnDocument func(body []byte, css []string)
	// OnDocumentProps gets <html>'s and <body>'s own props: classes,
	// inline style vars (slackc.SetDocumentProps).
	OnDocumentProps func(html, body []byte)
}

// InputWhere names a composer the way Slack does.
type InputWhere struct {
	ViewContext string `json:"viewContext"`
	ChannelID   string `json:"channelId"`
}

// RegisterInput tells plugins a composer exists (Slack's isInputRegistered).
func (t *Taut) RegisterInput(w InputWhere, has bool) {
	if !t.Started() {
		return
	}
	if rt, err := t.ensureRuntime(); err == nil {
		rt.post("registerInput", w, has)
	}
}

// Overlay is a plugin modal (or other floating layer) to draw above the shell.
type Overlay struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind"` // modal
	Root  uint64 `json:"root"`
	Title string `json:"title"`
}

// PreferencesTab is a tab a plugin added with api.preferences.addTab.
type PreferencesTab struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
}

type statePatchInfo struct {
	Version int64    `json:"version"`
	All     bool     `json:"all"`
	Slices  []string `json:"slices"`
}

type composerHooks struct {
	Buttons []struct {
		ID        string   `json:"id"`
		Placement string   `json:"placement"`
		Kinds     []string `json:"kinds"`
	} `json:"buttons"`
	SendChecks     int  `json:"sendChecks"`
	LinkTransforms int  `json:"linkTransforms"`
	InlineMarkup   bool `json:"inlineMarkup"`
	SendTransforms int  `json:"sendTransforms"`
	// ClipboardPatched: a plugin replaced the stand-in Quill clipboard's
	// preparePastedDelta (05_slack.js), so pastes go through it.
	ClipboardPatched bool `json:"clipboardPatched"`
}

type uiState struct {
	t *Taut

	mu         sync.Mutex
	components []string
	composer   composerHooks
	state      statePatchInfo
	overlays   []Overlay
	tabs       []PreferencesTab
	rtmAll     bool
	rtmTypes   map[string]bool

	patchedSlices atomic.Pointer[statePatchInfo]
	hooks         atomic.Pointer[composerHooks]
	actionable    atomic.Bool
	// textRewrites: a patch of the messages slice rewrote a message's text
	// since the patched slices last changed (NoteTextRewrite)
	textRewrites atomic.Bool

	roots   map[uint64]*jsrt.Root // slackc root → jsrt root
	rootsMu sync.Mutex

	views   viewCache
	history historyView // channelHistory as the patches leave it (history.go)
}

func newUIState(t *Taut) *uiState {
	u := &uiState{t: t, roots: map[uint64]*jsrt.Root{}}
	u.views.init(t)
	u.history.init()
	return u
}

func (u *uiState) publishPatched() {
	u.mu.Lock()
	names := append([]string(nil), u.components...)
	if len(u.composer.Buttons) > 0 {
		names = append(names, "TautComposerButtons")
	}
	u.mu.Unlock()
	sort.Strings(names)
	if f := u.t.opts.UI.SetPatched; f != nil {
		f(names)
	}
}

func (u *uiState) setPatchedComponents(names []string) {
	u.mu.Lock()
	u.components = names
	u.mu.Unlock()
	u.publishPatched()
}

func (u *uiState) setComposerHooks(h composerHooks) {
	u.mu.Lock()
	u.composer = h
	u.mu.Unlock()
	u.hooks.Store(&h)
	u.publishPatched()
}

func (u *uiState) setStatePatched(s statePatchInfo) {
	u.mu.Lock()
	// which slices plugins patch changed (a patch added or gone): the UI
	// starts or stops reading views of them, which it does only in a frame
	moved := u.state.All != s.All || !slices.Equal(u.state.Slices, s.Slices)
	had := slices.Contains(u.state.Slices, "channelHistory") || u.state.All
	u.state = s
	u.mu.Unlock()
	if moved {
		u.textRewrites.Store(false) // what rewrote text may be gone: seen again if not
	}
	if had && !s.All && !slices.Contains(s.Slices, "channelHistory") {
		// JS stops watching channelHistory once nothing patches it
		// (tellGoHistory): a patch that comes back is posted every key
		// again
		u.history.reset()
	}
	if !s.All && len(s.Slices) == 0 {
		u.patchedSlices.Store(nil)
	} else {
		u.patchedSlices.Store(&s)
	}
	u.views.staleAll()
	if f := u.views.t.opts.UI.Invalidate; moved && f != nil {
		f()
	}
}

func (u *uiState) setRTMTypes(types []string) {
	m := map[string]bool{}
	all := false
	for _, t := range types {
		if t == "*" {
			all = true
		}
		m[t] = true
	}
	u.mu.Lock()
	u.rtmTypes, u.rtmAll = m, all
	u.mu.Unlock()
}

func (u *uiState) setOverlays(o []Overlay) {
	u.mu.Lock()
	u.overlays = o
	u.mu.Unlock()
	if f := u.t.opts.UI.Overlays; f != nil {
		f(o)
	}
}

func (u *uiState) setTabs(tabs []PreferencesTab) {
	u.mu.Lock()
	u.tabs = tabs
	u.mu.Unlock()
	if f := u.t.opts.UI.PreferencesTabs; f != nil {
		f(tabs)
	}
	u.t.changed()
}

// Overlays returns the open plugin overlays.
func (t *Taut) Overlays() []Overlay {
	t.ui.mu.Lock()
	defer t.ui.mu.Unlock()
	return append([]Overlay(nil), t.ui.overlays...)
}

// PreferencesTabs returns the tabs plugins added.
func (t *Taut) PreferencesTabs() []PreferencesTab {
	t.ui.mu.Lock()
	defer t.ui.mu.Unlock()
	return append([]PreferencesTab(nil), t.ui.tabs...)
}

// onRaw forwards a realtime frame to rtm.on listeners (only the types some
// plugin listens for).
func (t *Taut) onRaw(ev slack.Event) {
	t.ui.mu.Lock()
	want := t.ui.rtmAll || t.ui.rtmTypes[ev.Type]
	t.ui.mu.Unlock()
	if !want || len(ev.Raw) == 0 {
		return
	}
	t.mu.Lock()
	rt := t.rt
	t.mu.Unlock()
	if rt != nil {
		rt.post("rtmEvent", json.RawMessage(ev.Raw))
	}
}

func (t *Taut) toast(o obj) {
	f := t.opts.UI.Toast
	if f == nil {
		return
	}
	text := o.str("content")
	var icon struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(o["svgIconProps"], &icon)
	var ms float64
	_ = json.Unmarshal(o["duration"], &ms)
	if ms <= 0 {
		ms = 5000
	}
	f(text, icon.Name, time.Duration(ms)*time.Millisecond)
}

// ---- the slackc bridge ----

// Bridge implements slackc.Bridge over the JS runtime (the ui root passes
// it to slackc.SetBridge; internal/taut doesn't import Gio).
type Bridge struct{ t *Taut }

// Bridge returns the slackc bridge.
func (t *Taut) Bridge() *Bridge { return &Bridge{t: t} }

// Detach says the UI let go of t (a sign-out, an account switch): its
// Close comes later, on another goroutine, and a runtime that starts
// meanwhile still calls Attached; the UI's post of it binds nothing once
// Detached (the flakes-1122d review: a start that beat Close bound the
// dying Taut's bridge after the detach).
func (t *Taut) Detach() { t.detached.Store(true) }

// Detached reports that the bridge's Taut was detached or closed: the UI
// binds it no more.
func (b *Bridge) Detached() bool { return b.t.detached.Load() || b.t.closed.Load() }

// Of reports whether b is t's bridge.
func (b *Bridge) Of(t *Taut) bool { return b != nil && t != nil && b.t == t }

// with runs f with the runtime. slackc calls the Bridge from the UI
// goroutine, which must never wait for a runtime to start (hundreds of ms
// cold, up to the init timeout) or to restart after a crash: without a
// live one the start happens in the background and f runs once it's up
// (not at all if it fails).
func (b *Bridge) with(f func(r *runtime)) {
	if r := b.t.liveRuntime(); r != nil {
		f(r)
		return
	}
	go func() {
		if r, err := b.t.ensureRuntime(); err == nil {
			f(r)
		}
	}()
}

func (b *Bridge) root(r *runtime, id uint64) *jsrt.Root {
	u := b.t.ui
	u.rootsMu.Lock()
	defer u.rootsMu.Unlock()
	jr := u.roots[id]
	if jr == nil {
		deliver := b.t.opts.UI.Deliver
		jr = r.rt.NewRoot(func(tree []byte) {
			if deliver != nil {
				deliver(id, tree)
			}
		})
		u.roots[id] = jr
	}
	return jr
}

// mount renders the element __taut.<fn>(args…) returns into root id.
func (b *Bridge) mount(id uint64, fn string, args ...any) { b.mountAt(id, 0, fn, args...) }

// mountAt is mount; with k > 0 the root is a portal inside the tree that
// holds host node k (jsrt Root.RenderPortal). It never starts the runtime
// on the caller's (UI) goroutine: see with.
func (b *Bridge) mountAt(id uint64, k int64, fn string, args ...any) {
	b.with(func(r *runtime) { b.mountIn(r, id, k, fn, args...) })
}

// mount1 is one root to render: the element __taut.<fn>(args…) returns.
type mount1 struct {
	root *jsrt.Root
	k    int64 // > 0: a portal under this host node
	fn   string
	args []any // strings, numbers and JSON ([]byte)
}

func (m *mount1) size() int {
	n := 0
	for _, a := range m.args {
		if x, ok := a.([]byte); ok {
			n += len(x)
		}
	}
	return n
}

// mountBatch is the renders one JS task does together.
type mountBatch struct {
	ms    []mount1
	bytes int
	seq   uint64 // its task's number, 0 until it has one
}

// A frame renders many roots (a message row scrolled into view up to nine).
// As a task and a React pass each, a fifth of the plugins' time in a scroll
// went to the passes. The bounds keep a task about as short as one big
// component's render, so the user's input waits no longer behind it.
const (
	mountsPerTask     = 8
	mountBytesPerTask = 32 << 10
)

// mountIn queues a render. It joins the renders queued just before it while
// theirs is the newest task: nothing queued in between runs after it. A
// root rendered again before its first render ran is rendered once, with
// the newest props.
func (b *Bridge) mountIn(r *runtime, id uint64, k int64, fn string, args ...any) {
	m := mount1{root: b.root(r, id), k: k, fn: fn, args: args}
	n := m.size()
	r.mountMu.Lock()
	if q := r.mounts; q != nil && q.seq != 0 && q.seq == r.rt.NewestTask() {
		for i := range q.ms {
			if q.ms[i].root == m.root {
				q.bytes += n - q.ms[i].size()
				q.ms[i] = m
				r.mountMu.Unlock()
				return
			}
		}
		if len(q.ms) < mountsPerTask && q.bytes+n <= mountBytesPerTask {
			q.ms, q.bytes = append(q.ms, m), q.bytes+n
			r.mountMu.Unlock()
			return
		}
	}
	q := &mountBatch{ms: []mount1{m}, bytes: n}
	r.mounts = q
	r.mountMu.Unlock()
	seq := r.rt.PostNumbered(func(js *jsrt.Ctx) {
		r.mountMu.Lock()
		ms := q.ms
		if r.mounts == q {
			r.mounts = nil // too late to join
		}
		r.mountMu.Unlock()
		b.renderMounts(r, js, ms)
	})
	r.mountMu.Lock()
	q.seq = seq
	r.mountMu.Unlock()
}

// renderMounts renders ms in one React pass (JS thread).
func (b *Bridge) renderMounts(r *runtime, js *jsrt.Ctx, ms []mount1) {
	if f := jsrt.ProbeMounts; f != nil {
		f(mountsJSON(ms))
	}
	if len(ms) == 1 {
		b.renderMount(js, ms[0])
		return
	}
	taut := js.Global().Get("__taut")
	endParse := jsrt.ProbeStart("mount: parse")
	list, err := js.ParseJSON(mountsJSON(ms))
	endParse()
	if err == nil {
		endEls := jsrt.ProbeStart("mount: elements")
		list, err = taut.Get("mountElements").CallThis(taut, list)
		endEls()
	}
	if err != nil {
		// one with bad JSON, or a patch that hung as it was applied: each
		// in a task of its own, so only that one goes without, and ahead of
		// what is queued, which may hold newer props for the same roots
		for _, m := range ms {
			r.rt.PostUserBlocking(func(js *jsrt.Ctx) { b.renderMount(js, m) })
		}
		return
	}
	roots := make([]*jsrt.Root, len(ms))
	for i, m := range ms {
		roots[i] = m.root
	}
	defer jsrt.ProbeStart("mount: react")()
	if err := r.rt.RenderMany(js, roots, list); err != nil {
		b.t.logf("taut: render %d components: %s", len(ms), errWithStack(err))
	}
}

// mountsJSON is ms as __taut.mountElements takes them: [[root, k, fn, args…], …].
func mountsJSON(ms []mount1) []byte {
	n := 64 * len(ms)
	for i := range ms {
		n += ms[i].size()
	}
	out := append(make([]byte, 0, n), '[')
	for _, m := range ms {
		if m.root.Closed() {
			continue
		}
		if len(out) > 1 {
			out = append(out, ',')
		}
		out = strconv.AppendUint(append(out, '['), m.root.ID(), 10)
		out = strconv.AppendInt(append(out, ','), m.k, 10)
		for _, a := range append([]any{m.fn}, m.args...) {
			out = append(out, ',')
			if x, ok := a.([]byte); ok {
				out = append(out, x...)
				continue
			}
			x, _ := json.Marshal(a)
			out = append(out, x...)
		}
		out = append(out, ']')
	}
	return append(out, ']')
}

// renderMount renders one root (JS thread).
func (b *Bridge) renderMount(js *jsrt.Ctx, m mount1) {
	defer jsrt.ProbeStart("mount: one root")()
	taut := js.Global().Get("__taut")
	vals := make([]any, len(m.args))
	for i, a := range m.args {
		switch x := a.(type) {
		case []byte:
			v, err := js.ParseJSON(x)
			if err != nil {
				b.t.logf("taut: %s: bad JSON", m.fn)
				return
			}
			vals[i] = v
		default:
			vals[i] = x
		}
	}
	el, err := taut.Get(m.fn).CallThis(taut, vals...)
	if err != nil {
		b.t.logf("taut: %s %v: %s", m.fn, logArg(m.args), errWithStack(err))
		return
	}
	if m.k > 0 {
		err = m.root.RenderPortal(js, m.k, el)
	} else {
		err = m.root.Render(js, el)
	}
	if err != nil {
		b.t.logf("taut: render %s %v: %s", m.fn, logArg(m.args), errWithStack(err))
	}
}

// Render mounts or updates root with the (patched) Slack component name.
func (b *Bridge) Render(root uint64, name string, props []byte) {
	if len(props) == 0 {
		props = []byte("{}")
	}
	b.mount(root, "componentElement", name, props)
}

// RenderIn is Render for a patched component a native draws inside the
// patched root parent, under its host node parentK (slackc.NestedBridge):
// it mounts as a portal there, so the contexts and providers that root's
// patches put around that native reach it, as in Slack's single tree.
func (b *Bridge) RenderIn(root, parent uint64, parentK int64, name string, props []byte) {
	if len(props) == 0 {
		props = []byte("{}")
	}
	if parentK <= 0 {
		b.mount(root, "componentElement", name, props)
		return
	}
	b.mountAt(root, parentK, "componentElement", name, props)
}

// RenderFn mounts root rendering the JS function fn called with args.
func (b *Bridge) RenderFn(root uint64, fn int64, args []byte) {
	if len(args) == 0 {
		args = []byte("[]")
	}
	b.mount(root, "fnElement", float64(fn), args)
}

// Unmount unmounts root.
func (b *Bridge) Unmount(root uint64) {
	u := b.t.ui
	u.rootsMu.Lock()
	jr := u.roots[root]
	delete(u.roots, root)
	u.rootsMu.Unlock()
	if jr != nil {
		jr.Unmount()
	}
}

// Dispatch fires a DOM event at host node target.
func (b *Bridge) Dispatch(target int64, event []byte) {
	b.with(func(r *runtime) { r.rt.DispatchEvent(int(target), event) })
}

// DispatchResult is Dispatch telling done (any goroutine) whether a JS
// listener stopped the event's propagation (slackc.ResultBridge: a focused
// plugin element's Escape keydown goes on to Clack's overlay layers unless
// one did, as a DOM keydown bubbles up to react-modal). With no runtime to
// dispatch to, or one that shuts down first (its queued tasks never run),
// done hears false.
func (b *Bridge) DispatchResult(target int64, event []byte, done func(propagationStopped bool)) {
	b.withAnswer(done, func(r *runtime, answer func(bool)) {
		r.rt.DispatchEventThen(int(target), event, func(res jsrt.EventResult, err error) {
			answer(err == nil && res.PropagationStopped)
		})
	})
}

// CallEvent calls JS function prop fn with args that carry a DOM event
// ({"$event": fields}, which the TautAPI makes React's synthetic event:
// the handler can call stopPropagation and preventDefault) and tells done
// (any goroutine) whether it stopped the event (slackc.EventBridge: kit's
// FormTextInput onKeyDown). One JS task, queued in order with Dispatch's
// (the same field's DOM keydown comes after it). done hears false with no
// runtime, one that shuts down first, or a call that fails.
func (b *Bridge) CallEvent(fn int64, args []byte, done func(stopped bool)) {
	path := "callHostFn"
	if IsTautFn(fn) {
		path = "callFn"
	}
	b.withAnswer(done, func(r *runtime, answer func(bool)) {
		r.rt.PostUserBlocking(func(js *jsrt.Ctx) { // the user's key (jsrt UserBlocking)
			stopped := false
			defer func() { answer(stopped) }()
			a, err := js.ParseJSON(args)
			if err != nil {
				return
			}
			v, err := js.Global().Get("__taut").Get(path).Call(float64(fn), a)
			if err != nil {
				return
			}
			res, err := v.JSON()
			if err != nil {
				return
			}
			var out struct {
				Event struct {
					Stopped bool `json:"stopped"`
				} `json:"$event"`
			}
			if json.Unmarshal(res, &out) == nil {
				stopped = out.Event.Stopped
			}
		})
	})
}

// ErrFnGone is CallTruthy's answer for a function JS no longer has (its
// tree re-rendered or unmounted): no handler is there to decide.
var ErrFnGone = errors.New("taut: the JS function is gone")

// CallTruthy calls JS function prop fn with args the way Slack calls a
// handler whose return value decides what runs next (slackc.TruthyBridge;
// MAMenu's dispatchMessageAction: `onSelectAction(…) || native(…)`): done
// hears, on any goroutine, whether it returned something truthy as JS
// sees it, right away (a Promise is truthy and isn't awaited), or threw
// (a handler the runtime interrupted, past its task timeout, counts as
// one); err when no handler answered: no runtime could start, it shut
// down first, or the function is gone (ErrFnGone). It is the user's input
// (a message menu's pick: Slick's onSelectAction), on the user-blocking
// lane as Call and CallEvent are: ahead of the queued renders, in order
// with the user's other input; on the plain lane, a pick waited behind the
// runtime's backlog. Args carrying {"$event": fields} give the handler
// React's synthetic event.
func (b *Bridge) CallTruthy(fn int64, args []byte, done func(truthy, threw bool, err error)) {
	path := "callHostFnTruthy"
	if IsTautFn(fn) {
		path = "callFnTruthy"
	}
	var once sync.Once
	answered := make(chan struct{})
	answer := func(truthy, threw bool, err error) {
		once.Do(func() {
			close(answered)
			done(truthy, threw, err)
		})
	}
	run := func(r *runtime) {
		go func() {
			select {
			case <-r.rt.Done():
				answer(false, false, jsrt.ErrClosed)
			case <-answered:
			}
		}()
		r.rt.PostUserBlocking(func(js *jsrt.Ctx) {
			a, err := js.ParseJSON(args)
			if err != nil {
				answer(false, false, err)
				return
			}
			v, err := js.Global().Get("__taut").Get(path).Call(float64(fn), a)
			if err != nil {
				answer(false, true, nil) // the handler failed as it ran (interrupted): a throw
				return
			}
			res, err := v.JSON()
			if err != nil {
				answer(false, false, err)
				return
			}
			var out struct {
				Truthy bool `json:"truthy"`
				Threw  bool `json:"threw"`
				Gone   bool `json:"gone"`
			}
			if err := json.Unmarshal(res, &out); err != nil {
				answer(false, false, err)
				return
			}
			if out.Gone {
				answer(false, false, ErrFnGone)
				return
			}
			answer(out.Truthy, out.Threw, nil)
		})
	}
	if r := b.t.liveRuntime(); r != nil {
		run(r)
		return
	}
	go func() {
		r, err := b.t.ensureRuntime()
		if err != nil {
			answer(false, false, err)
			return
		}
		run(r)
	}()
}

// withAnswer runs f on the live runtime (starting one if need be) with an
// answer that reaches done once: f's, or false if the runtime shuts down
// before f answers (its queued tasks never run) or can't start.
func (b *Bridge) withAnswer(done func(bool), f func(r *runtime, answer func(bool))) {
	run := func(r *runtime) {
		var once sync.Once
		answered := make(chan struct{})
		answer := func(v bool) {
			once.Do(func() {
				close(answered)
				done(v)
			})
		}
		go func() {
			select {
			case <-r.rt.Done():
				answer(false)
			case <-answered:
			}
		}()
		f(r, answer)
	}
	if r := b.t.liveRuntime(); r != nil {
		run(r)
		return
	}
	go func() {
		r, err := b.t.ensureRuntime()
		if err != nil {
			done(false)
			return
		}
		run(r)
	}()
}

// Call calls a JS function prop; done (optional) gets its JSON result, on
// another goroutine. The props Go calls are the user's: a control's
// onClick, onChange, onSelect, a menu item, a plugin's
// prepareAndSendMessage. They run on the user-blocking lane, in order with
// the user's other input and sends (jsrt UserBlocking): a send after a
// click sees what the click did (OwlMode's mode toggle, then Enter). With
// the runtime running the call is queued before Call returns, on the
// caller's goroutine, whatever the function and done: a menu item's Taut
// function and a call with done went through a goroutine of their own
// first, and a click after them could go ahead.
func (b *Bridge) Call(fn int64, args []byte, done func(result []byte, err error)) {
	if done == nil && !IsTautFn(fn) {
		b.with(func(r *runtime) { r.rt.CallFnUserBlocking(int(fn), args) })
		return
	}
	var a json.RawMessage = args
	if len(a) == 0 {
		a = json.RawMessage("[]")
	}
	path := "__taut.callHostFn"
	if IsTautFn(fn) {
		path = "__taut.callFn"
	}
	call := func(r *runtime) {
		r.rt.CallThen(UserAction(context.Background()), path, func(res json.RawMessage, err error) {
			if done != nil {
				done(res, err)
			}
		}, float64(fn), a)
	}
	if r := b.t.liveRuntime(); r != nil {
		call(r)
		return
	}
	go func() {
		r, err := b.t.ensureRuntime()
		if err != nil {
			if done != nil {
				done(nil, err)
			}
			return
		}
		call(r)
	}()
}

// WantsEvent reports whether any JS listens for window/document-level
// events of type typ (Oneko's mousemove, StreamerMode's keydown), so slackc
// forwards global input at target 0. False while no runtime runs; never
// starts one.
func (b *Bridge) WantsEvent(typ string) bool {
	b.t.mu.Lock()
	r := b.t.rt
	b.t.mu.Unlock()
	return r != nil && r.rt.WantsEvent(typ)
}

// SetRects reports laid-out host node boxes.
func (b *Bridge) SetRects(rects map[int64][4]float32) {
	m := make(map[int]jsrt.Rect, len(rects))
	for k, v := range rects {
		m[int(k)] = jsrt.Rect{X: v[0], Y: v[1], W: v[2], H: v[3]}
	}
	b.with(func(r *runtime) { r.rt.SetRects(m) })
}

// SetViewport reports the window size, scale and color scheme.
func (b *Bridge) SetViewport(w, h, dpr float32, dark bool) {
	b.with(func(r *runtime) { r.rt.SetViewport(w, h, dpr, dark) })
}

// RenderPreferencesTab mounts a plugin's Preferences tab into root.
func (b *Bridge) RenderPreferencesTab(root uint64, tabID string) {
	b.mount(root, "preferencesTabElement", tabID)
}

// RenderEditor mounts option key's custom editor into root; onChange gets
// each value the editor saves (after Taut's checks, see SetOption).
func (b *Bridge) RenderEditor(root uint64, pluginID, key string, value json.RawMessage, onChange func(json.RawMessage)) *GoHandle {
	h := b.t.Func(func(args []json.RawMessage) (any, error) {
		if len(args) > 0 && onChange != nil {
			onChange(args[0])
		}
		return nil, nil
	})
	if len(value) == 0 {
		value = json.RawMessage("null")
	}
	b.mount(root, "editorElement", pluginID, key, []byte(value), float64(h.ID))
	return h
}

// RenderDataPanel mounts a running plugin's dataPanel into root.
func (b *Bridge) RenderDataPanel(root uint64, pluginID string) {
	b.mount(root, "dataPanelElement", pluginID)
}

// Mount renders into root the element globalThis.__taut[fn](args…)
// returns. Extensions (Extension.Prelude) add their element factories to
// __taut and mount them with this, as RenderDataPanel does Taut's: Slick's
// plugin panels (api.settings.panel). args are JSON values; []byte is
// parsed as JSON.
func (b *Bridge) Mount(root uint64, fn string, args ...any) {
	b.mount(root, fn, args...)
}

// ---- composer and message hooks (UI owners call these) ----

func (t *Taut) composer() *composerHooks { return t.ui.hooks.Load() }

// ComposerButtons reports whether plugins added composer buttons; when
// true, ui-composer renders slackc "TautComposerButtons" with props
// {placement: "native"|"end", context: ComposerContext}.
func (t *Taut) ComposerButtons() bool {
	h := t.composer()
	return h != nil && len(h.Buttons) > 0
}

// ComposerButtonsFor is how many composer.addButton buttons are for
// composers of kind (channel | thread | edit | draft | other): Taut's
// TextyButtonOverflow patch puts each among the toolbar's children,
// whether or not its render returns null (app/slack/composer/
// buttons.tsx), so they count toward the toolbar's fold. Nil-safe.
func (t *Taut) ComposerButtonsFor(kind string) int {
	if t == nil {
		return 0
	}
	h := t.composer()
	if h == nil {
		return 0
	}
	n := 0
	for _, b := range h.Buttons {
		for _, k := range b.Kinds {
			if k == kind {
				n++
				break
			}
		}
	}
	return n
}

// ComposerContext is Taut's ComposerContext: kind channel | thread | edit
// | draft | other, with Broadcast for a thread composer's checkbox.
type ComposerContext struct {
	Kind      string             `json:"kind"`
	ChannelID string             `json:"channelId,omitempty"`
	ThreadTs  string             `json:"threadTs,omitempty"`
	Broadcast *ComposerBroadcast `json:"broadcast,omitempty"`
	// Blocks and Text are the message being sent (for send checks that
	// read it, like Slick's addSendCheck(blocks, context)).
	Blocks json.RawMessage `json:"blocks,omitempty"`
	Text   string          `json:"text,omitempty"`
}

// ComposerBroadcast is the "Also send to #channel" checkbox; Set is a Go
// func handle (see Taut.Func) JS calls with the new state.
type ComposerBroadcast struct {
	Active      bool      `json:"active"`
	ChannelType string    `json:"channelType"`
	Set         *GoHandle `json:"set"`
}

// HasSendChecks reports whether SendCheck must run before a send.
func (t *Taut) HasSendChecks() bool { h := t.composer(); return h != nil && h.SendChecks > 0 }

// SendCheck runs every plugin send check (which may ask the user, e.g. a
// confirm modal); false keeps the message in the composer. Call it off the
// UI goroutine before sending, when HasSendChecks.
func (t *Taut) SendCheck(ctx context.Context, c ComposerContext) bool {
	answer := make(chan bool, 1)
	t.sendCheck(ctx, c, func(ok bool) { answer <- ok }, false)
	return <-answer
}

// SendCheckAsync is SendCheck answering done on another goroutine. With
// the runtime running, the checks' JS call is queued before it returns,
// on the caller's goroutine: the composer's, at Enter, ahead of its own
// re-render after it, which the checks waited for when they were queued a
// goroutine switch later (a user-blocking task runs ahead of the queued
// ones, never of the one running).
func (t *Taut) SendCheckAsync(ctx context.Context, c ComposerContext, done func(ok bool)) {
	t.sendCheck(ctx, c, done, true)
}

func (t *Taut) sendCheck(ctx context.Context, c ComposerContext, answer func(bool), async bool) {
	if !t.HasSendChecks() {
		if async {
			go answer(true)
		} else {
			answer(true)
		}
		return
	}
	type result struct {
		ok  bool
		err error
	}
	done := make(chan result, 1)
	cctx, cancel := context.WithCancel(ctx)
	call := func(rt *runtime) {
		rt.rt.CallThen(cctx, "__taut.sendCheck", func(raw json.RawMessage, err error) {
			var ok bool
			if err == nil && len(raw) > 0 {
				err = json.Unmarshal(raw, &ok)
			}
			done <- result{ok, err}
		}, c)
	}
	rt := t.liveRuntime()
	if rt != nil {
		call(rt) // queued now (CallThen)
	}
	wait := func() {
		defer cancel()
		if rt == nil {
			var err error
			if rt, err = t.ensureRuntime(); err != nil {
				answer(true)
				return
			}
			call(rt)
		}
		// A check may wait for the user as long as they take (HaikuWarning's
		// dialog). But when the runtime's watchdog interrupts a task, QuickJS
		// leaves the promises that task would have settled pending forever, so
		// a check it hit (or a promise checks share, like HaikuWarning's
		// dictionary) never answers. Once that has happened, a check that stays
		// pending with nothing open for the user fails like a check that threw:
		// it is ignored.
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		var idle time.Duration
		for {
			select {
			case r := <-done:
				if r.err != nil {
					t.logf("taut: send check: %v", r.err)
					answer(true)
					return
				}
				answer(r.ok)
				return
			case <-tick.C:
				if rt.rt.Interrupts() == 0 || t.sendCheckWaiting(ctx, rt) {
					idle = 0
					continue
				}
				idle += time.Second
				if idle >= sendCheckGrace {
					t.logf("taut: send check: pending %v with nothing open for the user after the JS runtime interrupted a task (an interrupted promise never settles); ignoring it", idle)
					answer(true)
					return
				}
			}
		}
	}
	if async {
		go wait()
	} else {
		wait()
	}
}

// sendCheckGrace is how long a send check may stay pending with nothing
// open for the user once the runtime has interrupted a task.
var sendCheckGrace = 10 * time.Second

// sendCheckWaiting reports whether something a pending send check may be
// waiting on is open: a plugin overlay (api.modal's confirm, alert,
// openModal) or a dialog in the document (an open <dialog>, role=dialog).
// A runtime too busy to answer counts as waiting.
func (t *Taut) sendCheckWaiting(ctx context.Context, rt *runtime) bool {
	if len(t.Overlays()) > 0 {
		return true
	}
	// behind the queued work, as the check's own awaits may be: a busy
	// runtime that can't answer in time counts as waiting
	pctx, cancel := context.WithTimeout(jsrt.Ordinary(ctx), 2*time.Second)
	defer cancel()
	var open bool
	if err := rt.call(pctx, "sendCheckWaiting", &open); err != nil {
		return true
	}
	return open
}

// HasSendTransforms reports whether TransformSendBlocks changes anything.
func (t *Taut) HasSendTransforms() bool { h := t.composer(); return h != nil && h.SendTransforms > 0 }

// TransformSendBlocks applies onMessageSendBlocks transforms to the Block
// Kit of a message being sent, edited or scheduled (idempotent). core's
// Send/Edit/ScheduleMessage callers pass their blocks through it.
func (t *Taut) TransformSendBlocks(ctx context.Context, blocks json.RawMessage) json.RawMessage {
	if !t.HasSendTransforms() || len(blocks) == 0 {
		return blocks
	}
	rt, err := t.ensureRuntime()
	if err != nil {
		return blocks
	}
	out, err := rt.rt.Call(ctx, "__taut.transformSendBlocks", blocks)
	if err != nil || len(out) == 0 || string(out) == "null" {
		return blocks
	}
	return out
}

// HasLinkTransforms reports whether pasted / dialog links go through TransformLink.
func (t *Taut) HasLinkTransforms() bool { h := t.composer(); return h != nil && h.LinkTransforms > 0 }

// TransformLink rewrites a link coming into the composer (source "paste"
// or "link-dialog"); ui-composer applies the paste with the result.
func (t *Taut) TransformLink(ctx context.Context, url, source string) string {
	if !t.HasLinkTransforms() {
		return url
	}
	rt, err := t.ensureRuntime()
	if err != nil {
		return url
	}
	var out string
	if err := rt.call(ctx, "transformLink", &out, url, map[string]string{"source": source}); err != nil || out == "" {
		return url
	}
	return out
}

// HasPasteClipboard reports whether pastes go through the composers'
// stand-in Quill clipboard (PreparePastedDelta): a plugin patched its
// preparePastedDelta, as Slick's ClearURLs patches Slack's.
func (t *Taut) HasPasteClipboard() bool { h := t.composer(); return h != nil && h.ClipboardPatched }

// PreparePastedDelta runs a paste into a native composer of kind (channel,
// thread, edit or other) through its stand-in Quill clipboard, as Texty's
// handleOnPaste hands the pasted delta to the clipboard module: ops are
// the pasted delta's, formats the caret's (Quill's getFormat). It returns
// the ops to insert, and false when they're the ones given (no plugin
// changed them, or JS didn't answer). ctx bounds the plugin's call too,
// not only its wait for the JS thread (jsrt.LeaveRunning): a paste whose
// call runs past it goes in as it came, the call left to finish.
func (t *Taut) PreparePastedDelta(ctx context.Context, kind string, ops json.RawMessage, formats map[string]any) (json.RawMessage, bool) {
	if !t.HasPasteClipboard() {
		return ops, false
	}
	rt, err := t.ensureRuntime()
	if err != nil {
		return ops, false
	}
	if formats == nil {
		formats = map[string]any{}
	}
	var out json.RawMessage
	if err := rt.call(jsrt.LeaveRunning(ctx), "preparePastedDelta", &out, kind, ops, formats); err != nil || len(out) == 0 || string(out) == "null" {
		return ops, false
	}
	return out, !bytes.Equal(out, ops)
}

// ComposerFocus tells the stand-in Quill of the native composer of kind
// that the composer took (on) or lost the keyboard focus: its .ql-editor
// is document.activeElement while it has it, and takes focus and focusin
// (blur and focusout) as Slack's does, for plugins that find the
// composer's clipboard on focusin. In order with other events; a runtime
// that starts later is told which composer has the focus.
func (t *Taut) ComposerFocus(kind string, on bool) {
	if on {
		t.composerFocused.Store(&kind)
	} else if k := t.composerFocused.Load(); k != nil && *k == kind {
		t.composerFocused.CompareAndSwap(k, nil)
	}
	if rt := t.liveRuntime(); rt != nil {
		rt.post("composerFocus", kind, on)
	}
}

// HasInlineMarkup reports whether a plugin replaced the composer's inline
// formatting shortcuts (RealMarkdown).
func (t *Taut) HasInlineMarkup() bool { h := t.composer(); return h != nil && h.InlineMarkup }

// MarkupSpan is one piece of inline markup. Offsets are runes into the
// parsed line (JS counts UTF-16 units; ParseInlineMarkup converts).
type MarkupSpan struct {
	Start        int             `json:"start"`
	End          int             `json:"end"`
	ContentStart int             `json:"contentStart"`
	ContentEnd   int             `json:"contentEnd"`
	Format       json.RawMessage `json:"format"` // "bold"|"italic"|"strike"|"code"|{"link":url}|null
}

// ParseInlineMarkup runs the plugin's parse on one line of composer text.
func (t *Taut) ParseInlineMarkup(ctx context.Context, line string) []MarkupSpan {
	if !t.HasInlineMarkup() {
		return nil
	}
	rt, err := t.ensureRuntime()
	if err != nil {
		return nil
	}
	var spans []MarkupSpan
	_ = rt.call(ctx, "inlineMarkup", &spans, "parse", line)
	toRune := utf16ToRune(line)
	for i := range spans {
		sp := &spans[i]
		sp.Start, sp.End, sp.ContentStart, sp.ContentEnd = toRune(sp.Start), toRune(sp.End), toRune(sp.ContentStart), toRune(sp.ContentEnd)
	}
	return spans
}

// utf16ToRune maps UTF-16 offsets into s (what JS strings count) to rune offsets.
func utf16ToRune(s string) func(int) int {
	idx := []int{0} // idx[utf16 offset] = rune offset
	r := 0
	for _, c := range s {
		r++
		idx = append(idx, r)
		if c >= 0x10000 {
			idx = append(idx, r) // the low surrogate lands on the same rune boundary
		}
	}
	return func(u int) int {
		if u < 0 {
			return 0
		}
		if u >= len(idx) {
			return r
		}
		return idx[u]
	}
}

// SerializeInlineMarkup gives the markers for a format ("bold", …).
func (t *Taut) SerializeInlineMarkup(ctx context.Context, format any) (open, close string) {
	rt, err := t.ensureRuntime()
	if err != nil || !t.HasInlineMarkup() {
		return "", ""
	}
	var pair []string
	_ = rt.call(ctx, "inlineMarkup", &pair, "serialize", format)
	if len(pair) == 2 {
		return pair[0], pair[1]
	}
	return "", ""
}

// EscapeInlineMarkup makes literal text read back as itself.
func (t *Taut) EscapeInlineMarkup(ctx context.Context, text string) string {
	rt, err := t.ensureRuntime()
	if err != nil || !t.HasInlineMarkup() {
		return text
	}
	var out string
	if rt.call(ctx, "inlineMarkup", &out, "escape", text) != nil {
		return text
	}
	return out
}

// ActionablePatched reports whether ActionableMessage may differ from the stored message.
func (t *Taut) ActionablePatched() bool { return t.ui.actionable.Load() }

// ActionableMessage is the message Slack's edit/delete checks, the up-arrow
// and the editor see (patchActionableMessage), e.g. a relayed message
// counted as yours. ok is false when unchanged or unknown.
func (t *Taut) ActionableMessage(ctx context.Context, ch, ts string) (slack.Message, bool) {
	if !t.ActionablePatched() {
		return slack.Message{}, false
	}
	rt, err := t.ensureRuntime()
	if err != nil {
		return slack.Message{}, false
	}
	raw, err := rt.rt.Call(ctx, "__taut.actionable", ch, ts)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return slack.Message{}, false
	}
	var m slack.Message
	if json.Unmarshal(raw, &m) != nil {
		return slack.Message{}, false
	}
	return m, true
}

// ---- patched views for native rendering ----

// EditHold bounds how long a row whose message a plugin may rewrite holds
// the view of the revision before an edit while JS answers for the edit (a
// JS round trip, ~35 ms): past it the row draws core's copy of the edit
// (messages.applyView, views.viewMsg).
const EditHold = 200 * time.Millisecond

// NoteTextRewrite records that a view the UI compared with its message
// had another text: a patch of the messages slice rewrites text (a word
// Censorship masks, Message Logger's marks). Such a patch can rewrite an
// edit that brings what it rewrites into a message it left alone, so the
// rows hold the text they drew while JS answers for an edit (TextRewrites),
// as Slack's patched selector draws the edit already rewritten in the
// render after it. One that only rewrites senders (ShowRealUser's sentBy)
// or nothing never sets it, and an edit draws in the next frame.
func (t *Taut) NoteTextRewrite() {
	if t != nil {
		t.ui.textRewrites.Store(true)
	}
}

// TextRewrites reports whether a patch of the messages slice rewrote any
// message's text since the patched slices last changed (NoteTextRewrite).
func (t *Taut) TextRewrites() bool { return t != nil && t.ui.textRewrites.Load() }

// SlicePatched reports whether plugins change how slice reads (cheap).
func (t *Taut) SlicePatched(slice string) bool {
	if t == nil {
		return false
	}
	s := t.ui.patchedSlices.Load()
	if s == nil {
		return false
	}
	if s.All {
		return true
	}
	for _, x := range s.Slices {
		if x == slice {
			return true
		}
	}
	return false
}

// MessageView is message ch/ts as plugins present it (patchMessageText,
// patchSlice('messages'), injectMessages). Never blocks: until the patched
// value has been computed (a moment, then the UI is invalidated) it
// returns ok=false and the UI draws m as is. The fetch worker decodes the
// value off the UI goroutine, and its conversion to a core.Message is
// made once and kept until the value, the message in core, or what the
// conversion reads (names, prefs, emoji) changes: it used to be decoded
// and converted (highlighting and all) on every call, every frame on the
// Activity page.
func (t *Taut) MessageView(ch, ts string) (core.Message, bool) {
	m, _, ok := t.MessageViewConv(ch, ts, false)
	return m, ok
}

// MessageViewChanged is MessageView for a caller whose own copy of the
// message just changed (a new revision from core's events): the view is
// converted again now, so it never shows the message's previous state
// while the mirror is still on the event that changed it.
func (t *Taut) MessageViewChanged(ch, ts string) (core.Message, bool) {
	m, _, ok := t.MessageViewConv(ch, ts, true)
	return m, ok
}

// MessageViewConv is MessageView (fresh: MessageViewChanged) with the
// serial of the conversion it returns, which changes whenever the view is
// converted again: when its value changed, or what the conversion read (a
// member's name, a channel's tabs: bumpChange) did, though nothing else a
// caller compares may have.
func (t *Taut) MessageViewConv(ch, ts string, fresh bool) (core.Message, uint64, bool) {
	m, id, _, ok := t.MessageViewState(ch, ts, fresh, 0)
	return m, id, ok
}

// MessageViewState is MessageViewConv, and whether the value it converted
// is ready: one JS gave after every change to this message (and every
// change to its channel's bucket as a whole) marked so far was posted to
// it, none queued, and after the mirror handled core's event need (the
// core.Event.EmitSeq of the event that wrote the caller's copy; 0: none).
// One that isn't may be the plugins' copy of the revision before an
// update, while JS hasn't answered for the new one. A change to another message of the
// channel doesn't hold it: round 5's ready was the channel's, and while
// anything in it changed within each JS round trip an edit drew its
// unpatched source (a word Censorship masks) and a viewed row never went
// back to its source.
// Ready without ok: JS answered, and has no such message.
func (t *Taut) MessageViewState(ch, ts string, fresh bool, need uint64) (m core.Message, conv uint64, ready, ok bool) {
	if !t.SlicePatched("messages") {
		return core.Message{}, 0, false, false
	}
	e, ready := t.ui.views.entryStateNeed("messages", ch, ts, need)
	if e == nil || e.sm == nil {
		return core.Message{}, 0, ready, false // ready: JS answered, and has no such message
	}
	c := t.ui.views.conv(&e.conv, ch, e.sm, fresh)
	return c.msg, c.id, ready, true
}

// MessagesChanged tells taut that core's copies of messages tss of ch
// changed with no event the mirror handles: a load read a newer copy
// than the one the UI had (core's poll writes the newest page while the
// socket is down; a reload after a resync). Their views get the marks an
// event's change makes (mirror.invalidateMsg), so none is ready before JS
// has the new copy, and JS reads the channel's bucket again now rather
// than at the mirror's next sweep.
func (t *Taut) MessagesChanged(ch string, tss []string) {
	if t == nil || ch == "" || !t.SlicePatched("messages") {
		return
	}
	for _, ts := range tss {
		if ts != "" {
			t.mirror.invalidateMsg(ch, ts)
		}
	}
}

// WindowLoaded tells taut that core took a jump's window of ch in (store
// windows: a first load or a page): channelHistory[ch] lists it as a slice
// of its own now (mirror.history), and JS reads that again now. Its
// messages are the load's (the model's markLoadChanged: MessagesAdded,
// once, while JS holds an older copy of ch's messages, which lacks them),
// and the mark that takes them to JS takes ch off the sweep's watch, so
// nothing else would tell JS the history changed.
func (t *Taut) WindowLoaded(ch string) {
	if t == nil || ch == "" || !t.SlicePatched("messages") && !t.SlicePatched("channelHistory") {
		return
	}
	t.mirror.invalidate("channelHistory", ch)
}

// MessagesAdded is MessagesChanged for messages a load brought that the
// UI's model of ch didn't have (a thread pane's replies, an older page, a
// jump's window): marked only while JS holds a copy of ch's messages it
// read before, which lacks them, so their views waited for the mirror's
// sweep (a thread pane's first open under a text patch drew core's copy
// ~650 ms). JS that never read the conversation reads them all fresh with
// the first view asked for, and marking a first window's every message
// held each of its views a JS round trip more (a channel's settled first
// draw took 124 ms, not 17). A message fetched by id is in JS's copy
// already (the bucket holds the fetched copies, and one new to the store
// was marked as it landed: the fetched hook), so a load that brings it
// again (a jump's window around the message its thread lookup fetched)
// doesn't mark it twice.
func (t *Taut) MessagesAdded(ch string, tss []string) {
	if t == nil || ch == "" || len(tss) == 0 {
		return
	}
	// channelHistory[ch] lists them now (mirror.history): a copy JS read
	// before the load lacks them. It goes at once rather than at the
	// sweep's next look (historyFP): a help channel's first load left its
	// resolved tickets drawn under HideResolved until then
	if t.SlicePatched("channelHistory") && t.mirror.watching("channelHistory", ch) {
		t.mirror.invalidate("channelHistory", ch)
	}
	if !t.SlicePatched("messages") || !t.mirror.watching("messages", ch) {
		return
	}
	if held := t.app.S.FetchedHas(ch, tss); slices.Contains(held, true) {
		var rest []string
		for i, ts := range tss {
			if !held[i] {
				rest = append(rest, ts)
			}
		}
		if tss = rest; len(tss) == 0 {
			return
		}
	}
	t.MessagesChanged(ch, tss)
}

// InjectedMessages lists messages plugins added to ch (injectMessages)
// that core doesn't have, as UI messages. Non-blocking like MessageView,
// and cheap: the fetch worker decodes the channel's bucket once per value
// and keeps (converted) only the messages core didn't have when it came;
// here they're checked against core again. (Every call used to decode
// the whole bucket, 124 KB in a long channel, and look up each of its
// messages in core, copying the timeline once per message.)
func (t *Taut) InjectedMessages(ch string) []core.Message {
	if !t.SlicePatched("messages") {
		return nil
	}
	e := t.ui.views.entry("messages", ch, "")
	if e == nil || len(e.inj) == 0 {
		return nil
	}
	// The bucket is the mirror of core's messages as plugins left them,
	// and it may be a frame or two stale: a pending send's local copy
	// (swapped for the confirmed message since) or a message core already
	// has under another ts must not come back as "injected" (the message
	// showed twice after every send with Message Logger on).
	// One pass over the store for all of them (Holds for each scanned the
	// timeline and every cached thread once per message, 4 times a
	// second per open list).
	keys := make([]store.MsgKey, len(e.inj))
	for i := range e.inj {
		keys[i] = store.MsgKey{TS: e.inj[i].ts, CID: e.inj[i].cid}
	}
	held := t.app.S.Held(ch, keys)
	t.ui.views.held.Add(1)
	var out []core.Message
	for i, in := range e.inj {
		if held[i] {
			continue
		}
		if _, local := t.app.LocalTS(in.ts); local {
			continue
		}
		out = append(out, t.ui.views.convert(&in.conv, ch, in.sm, false))
	}
	return out // the worker sorted them by ts
}

// MemberView is member id as plugins present it (Nicknames,
// StreamerMode…): the Slack-shaped member JSON. Non-blocking; decoded
// once per value by the fetch worker.
func (t *Taut) MemberView(id string) (MemberFields, bool) {
	if !t.SlicePatched("members") {
		return MemberFields{}, false
	}
	e := t.ui.views.entry("members", id, "")
	if e == nil || e.mem == nil {
		return MemberFields{}, false
	}
	return *e.mem, true
}

func decodeMember(raw json.RawMessage) *MemberFields {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var u slack.User
	if json.Unmarshal(raw, &u) != nil {
		return nil
	}
	return &MemberFields{Name: firstNonEmpty(u.Profile.DisplayName, u.RealName, u.Name), RealName: firstNonEmpty(u.RealName, u.Profile.RealName),
		DisplayName: u.Profile.DisplayName, Avatar: firstNonEmpty(u.Profile.Image72, u.Profile.Image48),
		Avatar192: u.Profile.Image192, Avatar512: u.Profile.Image512, StatusText: u.Profile.StatusText,
		StatusEmoji: u.Profile.StatusEmoji, Raw: raw}
}

// MemberFields are the parts of a patched member the UI draws.
type MemberFields struct {
	Name, RealName, DisplayName, Avatar, StatusText, StatusEmoji string
	Avatar192, Avatar512                                         string // image_192, image_512
	Raw                                                          json.RawMessage
}

// Avatars is a member's three pictures (image_72, image_192, image_512)
// as the patched member has them, given the unpatched ones. A size the
// patched member lacks or left alone keeps the unpatched picture, unless
// a plugin swapped the image_72: then that one stands in, so the old face
// doesn't show through. Slack's profile pane reads image_512, never an
// upscaled image_72.
func (f MemberFields) Avatars(a72, a192, a512 string) (string, string, string) {
	if f.Avatar == "" {
		return a72, a192, a512
	}
	pick := func(patched, orig string) string {
		switch {
		case patched != "" && patched != orig:
			return patched
		case f.Avatar != a72:
			return f.Avatar
		}
		return orig
	}
	return f.Avatar, pick(f.Avatar192, a192), pick(f.Avatar512, a512)
}

// ChannelView is channel id as plugins present it (PrivateChannel…).
// Non-blocking; decoded once per value by the fetch worker.
func (t *Taut) ChannelView(id string) (ChannelFields, bool) {
	if !t.SlicePatched("channels") {
		return ChannelFields{}, false
	}
	e := t.ui.views.entry("channels", id, "")
	if e == nil || e.ch == nil {
		return ChannelFields{}, false
	}
	return *e.ch, true
}

func decodeChannel(raw json.RawMessage) *ChannelFields {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var c struct {
		Name       string `json:"name"`
		IsPrivate  bool   `json:"is_private"`
		IsArchived bool   `json:"is_archived"`
		IsMember   bool   `json:"is_member"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return nil
	}
	return &ChannelFields{Name: c.Name, IsPrivate: c.IsPrivate, IsArchived: c.IsArchived, IsMember: c.IsMember, Raw: raw}
}

// ChannelFields are the parts of a patched channel the UI draws.
type ChannelFields struct {
	Name                            string
	IsPrivate, IsArchived, IsMember bool
	Raw                             json.RawMessage
}

// ChannelRestriction is whether the viewer may post in ch at the top level
// and in threads, as plugins present it (readOnlyChannels /
// threadOnlyChannels, e.g. RestrictedChannelWarning). Without patches it
// comes straight from the mirror's own rules.
func (t *Taut) ChannelRestriction(ch string) (readOnly, threadOnly bool) {
	if !t.SlicePatched("readOnlyChannels") && !t.SlicePatched("threadOnlyChannels") {
		c, ok := t.app.S.Conv(ch)
		if !ok {
			return false, false
		}
		post, thread := t.mirror.restrictions(c)
		return post && thread, post && !thread
	}
	// both values decoded in turn into one struct, the second's fields
	// winning where it has them
	for _, s := range []string{"readOnlyChannels", "threadOnlyChannels"} {
		if e := t.ui.views.entry(s, ch, ""); e != nil && e.restr != nil {
			if e.restr.IsReadOnly != nil {
				readOnly = *e.restr.IsReadOnly
			}
			if e.restr.IsThreadOnly != nil {
				threadOnly = *e.restr.IsThreadOnly
			}
		}
	}
	return readOnly, threadOnly
}

type restrFields struct {
	IsReadOnly   *bool `json:"isReadOnly"`
	IsThreadOnly *bool `json:"isThreadOnly"`
}

// ViewIn reads slice[key] the way a plugin's redux.StateView presents it
// to the components inside it: native "@" nodes rendered inside one carry
// its id as the prop "$view" (a number). Non-blocking like View.
func (t *Taut) ViewIn(viewID int64, slice, key string) (json.RawMessage, bool) {
	if viewID == 0 {
		return t.View(slice, key)
	}
	return t.ui.views.get(slice, key, "view:"+strconv.FormatInt(viewID, 10))
}

// View is the generic form: getState()[slice][key] (key "" = the slice),
// as JSON. Non-blocking (ok=false until computed).
func (t *Taut) View(slice, key string) (json.RawMessage, bool) {
	if !t.SlicePatched(slice) {
		return nil, false
	}
	return t.ui.views.get(slice, key, "")
}

// viewCache keeps patched values for the UI (MessageView, View…). A miss
// or a stale entry queues its key for the one fetch worker; the UI gets
// the last value (or none) now and an Invalidate when the new one lands.
//
// The UI goroutine holds mu for map lookups only. The worker calls JS and
// decodes with mu released, and takes it again just to swap results in.
// It used to decode a channel's whole bucket under mu once for every
// message asked of it, while each frame's lookups waited on mu, and each
// frame that missed while JS was busy started another fetch of the same
// keys (Karim's 2.5 s freezes on the Activity page, 2026-11-15).
//
// Staleness is by sequence number: marking a slice or key stale is O(1)
// (it walked every entry, twice per typing event), and a value asked of JS
// before an invalidation that lands after it stays stale.
type viewKey struct{ slice, key, sub string }

type viewSK struct{ slice, key string }

type viewEntry struct {
	// raw is the value as JS sent it, except for a message of a bucket
	// (slice messages, sub ts): there it's decoded into sm and let go,
	// and sum and rawLen tell a refetch of the same bytes
	raw    json.RawMessage
	sum    uint64
	rawLen int
	size   int    // bytes it holds, about (the cache's budget)
	ver    uint64 // seq when the worker asked JS for it (mu)

	// decoded by the worker, read-only once installed
	sm    *slack.Message // a message (slice messages, sub ts)
	inj   []*viewInj     // a channel's bucket (messages, key ch, sub ""): what core didn't have
	mem   *MemberFields  // a member (members)
	ch    *ChannelFields // a channel (channels)
	restr *restrFields   // readOnlyChannels / threadOnlyChannels

	conv atomic.Pointer[viewConv] // sm converted (MessageView)

	// A message's or a bucket's (messages slice): the bytes of the bucket
	// it was decoded from (a refetch of the same bytes decodes nothing;
	// work updates them, mu) and, for a bucket, its messages' keys then.
	bsum  uint64
	blen  int
	bkeys []store.MsgKey
	// vals: a long bucket read in chunks keeps its entries, not raw (the
	// same entries again, in one value: a channel of 908,000-character
	// messages held 137 MB twice); get writes raw again from them
	vals map[string]json.RawMessage

	// same: the fetch found the value the installed entry it was handed
	// holds, and decoded nothing (work keeps that entry, taking bsum and
	// blen)
	same bool
}

// viewLongBucket: a chunked bucket longer than this keeps its entries and
// not its bytes whole (viewEntry.vals).
const viewLongBucket = 4 << 20

// viewInj is a message of a bucket that core didn't have; sum and rawLen
// tell its bytes, so a refetch keeps it (decoded and converted) when
// they didn't change.
type viewInj struct {
	ts, cid string
	sum     uint64
	rawLen  int
	sm      *slack.Message
	conv    atomic.Pointer[viewConv]
}

// viewConv is a message converted for the UI, at conversion generation
// gen; id is the conversion's serial (convSerial).
type viewConv struct {
	gen, id uint64
	msg     core.Message
}

var convSerial atomic.Uint64

// decodedMessages counts message decodes (tests: what a refetch costs).
var decodedMessages atomic.Int64

// viewGroup is the cached values under one (slice, key): a message bucket's
// messages share theirs.
type viewGroup struct {
	ver    uint64 // seq of its last invalidation
	readAt int64  // when the UI last read one of them (viewNow; mu)
	subs   map[string]*viewEntry
}

type viewCache struct {
	t *Taut

	mu       sync.Mutex
	groups   map[viewSK]*viewGroup
	sliceVer map[string]uint64 // seq of each slice's last whole invalidation
	sliceN   map[string]int    // groups per slice
	allVer   uint64            // seq of the last staleAll
	seq      uint64
	n        int // entries
	want     map[viewKey]bool
	flying   map[viewKey]bool // asked of JS, not back yet
	busy     bool             // the worker runs or is about to
	fetches  atomic.Int64     // worker batches (tests)
	held     atomic.Int64     // store passes InjectedMessages made (tests)
	maxSubs  int              // entries before everything is dropped (20000)
	bytes    int              // what the entries hold, about
	maxBytes int              // bytes before everything is dropped (64 MiB)
	failN    int              // fetches that failed in a row (retry backoff)

	// What the UI reads, and when (entry, viewNow): the latest read of
	// all, and of each slice. A change to values the UI hasn't read
	// within viewOnScreen of its latest read is off screen (a channel
	// left, a member no row draws now): it's marked stale, so the next
	// read fetches it, and draws nothing. Every message, update and
	// delete in any channel opened this session redrew the window, and
	// every profile change of a member a row once drew.
	lastRead  int64
	sliceRead map[string]int64
	onScreen  int64 // viewOnScreen (tests set it shorter, under mu)

	// epoch moves with every change to what a view shows (a new value, a
	// stale mark, a conversion made again): lists and rows re-read their
	// views when it moved, not 250 ms later (ViewEpoch)
	epoch atomic.Uint64

	// conversion generations (MessageView): the mirror bumps a message's
	// on core's events about it or about a member or conversation its
	// conversion read (refBy), and the global one on events about prefs,
	// emoji and the rest core.App.message reads
	gmu    sync.Mutex
	gseq   uint64
	global uint64
	msgGen map[viewSK]uint64 // channel, ts → gseq
	// what each conversion read (core.Message.Refs): member,
	// conversation or file id → the messages whose conversion read it,
	// and back (gmu), so a change to one converts just those again
	// (bumpChange). refSeq is each id's last change (gseq): a conversion
	// that was under way as it changed converts again (indexRefs).
	refBy  map[string]map[viewSK]struct{}
	refOf  map[viewSK]core.MsgRefs
	refSeq map[string]uint64
	// inflight counts the conversions of each message under way (conv),
	// so a change to one being made isn't lost (bumpConv)
	inflight map[viewSK]int
	// the changes queued for JS and not posted yet (mirror.invalidate to
	// send), per key and per whole slice: a value JS gives meanwhile is
	// from before them, whatever its sequence says
	pend    map[viewSK]int
	pendAll map[string]int
	// A message's own marks (the messages slice, channel and ts): the seq
	// of the last change to that message alone (a new one, an update, a
	// reaction, a delete: mirror.invalidateMsg), and how many such changes
	// are queued for JS and not posted. Its bucket's fetch staleness stays
	// the channel's (the group's ver: JS reads the bucket whole), but its
	// readiness takes only these and the bucket's own marks (chanVer: the
	// bucket changed as a whole, an eviction or a change the sweep found).
	msgVer  map[msgKey]uint64
	pendMsg map[msgKey]int
	chanVer map[string]uint64
	// mirrorSeen is the EmitSeq of the last core event the mirror handled,
	// its marks made: a message an event wrote isn't ready before it, as
	// JS may not have heard of the change yet (the hub applied the event
	// first, or the viewer's own reaction, applied in the frame)
	mirrorSeen atomic.Uint64
	// needWait is the smallest need a read found the mirror behind (0:
	// none): noteSeen asks for a frame once the mirror passes it, as the
	// view turned ready with nothing else changing, and a row waiting on
	// it reads again only when asked (an idle window lays nothing out)
	needWait atomic.Uint64
}

// msgKey is a message of the messages slice (its view's readiness).
type msgKey struct{ ch, ts string }

// maxMsgMarks bounds msgVer: past it they start over with a whole mark.
const maxMsgMarks = 50000

// viewOnScreen is how recently, before the UI's latest read, values must
// have been read to be on screen: rows re-read their views at least every
// viewRefresh (250 ms) while frames draw, and a window drawing nothing
// read everything on screen in its last frame.
const viewOnScreen = int64(time.Second)

var viewBase = time.Now()

// viewNow is the time on viewBase's monotonic clock (ns).
func viewNow() int64 { return int64(time.Since(viewBase)) }

// visibleLocked reports whether g was read within viewOnScreen of the
// UI's latest read (mu held).
func (v *viewCache) visibleLocked(g *viewGroup) bool {
	return g != nil && g.readAt >= v.lastRead-v.onScreen
}

// ViewEpoch moves with every change to what the views on screen hand out
// (MessageView, InjectedMessages, MemberView…: a value fetched, one marked
// stale, a conversion to be made again, of a view read within
// viewOnScreen): a list or a row re-reads its views when it moved since
// it last read, rather than after viewRefresh. The one frame a change
// asks for came and went inside a row's 250 ms, and with nothing else
// laying the window out (an idle window, or one whose only frames are an
// animated emoji's quiet ones) the row kept the old view. A change to
// views off screen doesn't move it: with it every event in any channel,
// every profile change, had every row on screen read all its views again
// in the next frame.
func (t *Taut) ViewEpoch() uint64 {
	if t == nil {
		return 0
	}
	return t.ui.views.epoch.Load()
}

// maxConvKeys bounds the per-message generations and the conversions'
// index: past it they start over with a global bump.
const maxConvKeys = 50000

func (v *viewCache) init(t *Taut) {
	v.t = t
	v.groups = map[viewSK]*viewGroup{}
	v.sliceVer = map[string]uint64{}
	v.sliceN = map[string]int{}
	v.want = map[viewKey]bool{}
	v.flying = map[viewKey]bool{}
	v.msgGen = map[viewSK]uint64{}
	v.refBy = map[string]map[viewSK]struct{}{}
	v.refOf = map[viewSK]core.MsgRefs{}
	v.refSeq = map[string]uint64{}
	v.inflight = map[viewSK]int{}
	v.msgVer, v.pendMsg, v.chanVer = map[msgKey]uint64{}, map[msgKey]int{}, map[string]uint64{}
	v.sliceRead = map[string]int64{}
	v.onScreen = viewOnScreen
	v.maxSubs = 20000
	v.maxBytes = 64 << 20
}

// viewRetry is how soon a batch JS didn't answer is asked again (doubling
// with each failure in a row, up to viewRetryMax).
const (
	viewRetry    = 250 * time.Millisecond
	viewRetryMax = 5 * time.Second
)

// kickLocked starts the worker if it isn't running (mu held).
func (v *viewCache) kickLocked() {
	if !v.busy {
		v.busy = true
		time.AfterFunc(2*time.Millisecond, v.work) // a frame's misses in one batch
	}
}

// groupLocked returns (creating) the group of (slice, key). Groups exist
// from the first request on, so an invalidation while it's in flight
// marks what comes back stale.
func (v *viewCache) groupLocked(sk viewSK) *viewGroup {
	g := v.groups[sk]
	if g == nil {
		g = &viewGroup{subs: map[string]*viewEntry{}}
		v.groups[sk] = g
		v.sliceN[sk.slice]++
	}
	return g
}

func (v *viewCache) staleLocked(e *viewEntry, g *viewGroup, slice string) bool {
	return e.ver < g.ver || e.ver < v.sliceVer[slice] || e.ver < v.allVer
}

// entry returns slice[key][sub]'s cached value (nil until the first one
// arrives), queueing a fetch when it's missing or stale. Never waits on JS.
func (v *viewCache) entry(slice, key, sub string) *viewEntry {
	e, _ := v.entryState(slice, key, sub)
	return e
}

// entryState is entry, and whether its value is ready: fetched after the
// changes marked for it (not stale) and with none queued for JS that it
// may be from before (pending).
func (v *viewCache) entryState(slice, key, sub string) (*viewEntry, bool) {
	return v.entryStateNeed(slice, key, sub, 0)
}

// entryStateNeed is entryState for a message whose copy core's event need
// wrote (MessageViewState): its readiness is its own (msgVer, pendMsg),
// its bucket's whole marks and the mirror's having handled need.
func (v *viewCache) entryStateNeed(slice, key, sub string, need uint64) (*viewEntry, bool) {
	k := viewKey{slice, key, sub}
	now := viewNow()
	v.mu.Lock()
	g := v.groupLocked(viewSK{slice, key})
	g.readAt, v.lastRead, v.sliceRead[slice] = now, max(v.lastRead, now), now
	e := g.subs[sub]
	stale := e != nil && v.staleLocked(e, g, slice)
	// a key in flight isn't asked twice: if it was invalidated meanwhile,
	// the worker asks again when it lands (work)
	if (e == nil || stale) && !v.want[k] && !v.flying[k] {
		v.want[k] = true
		v.kickLocked()
	}
	ready := e != nil && v.pend[viewSK{slice, key}] == 0 && v.pendAll[slice] == 0
	if ready && slice == "messages" && sub != "" {
		// a message's own marks and its bucket's, not allVer: a plugin-wide
		// refresh (api.redux.refresh, Message Logger's after every edit or
		// delete it logs anywhere) changes no message, and an entry fetched
		// before it is JS's copy of the same revision. Waiting on it, every
		// row of a list built again (another pane, listCache's eviction)
		// drew its source for a JS round trip after each refresh: the
		// masked word in clear. allVer still makes the entry stale, so it's
		// asked again (staleLocked).
		mk := msgKey{key, sub}
		ready = e.ver >= v.msgVer[mk] && e.ver >= v.chanVer[key] && e.ver >= v.sliceVer[slice] &&
			v.pendMsg[mk] == 0 && v.seen(need)
	} else {
		ready = ready && !stale
	}
	v.mu.Unlock()
	return e, ready
}

// msgPending counts a change to message ch/ts queued for JS (d 1) or
// posted to it (d -1).
func (v *viewCache) msgPending(ch, ts string, d int) {
	v.mu.Lock()
	k := msgKey{ch, ts}
	ready := false
	if v.pendMsg[k] += d; v.pendMsg[k] <= 0 {
		delete(v.pendMsg, k)
		// the last change posted: a view of it work installed while it was
		// queued, with its marks behind it, was held back (work announces
		// no pending message); it's ready now, and the row waiting on it
		// reads it again when the epoch moves
		if g := v.groups[viewSK{"messages", ch}]; d < 0 && g != nil && v.visibleLocked(g) {
			if e := g.subs[ts]; e != nil && v.msgMarksReadyLocked(viewKey{"messages", ch, ts}, e.ver) {
				ready = true
				v.epoch.Add(1)
			}
		}
	}
	v.mu.Unlock()
	if f := v.t.opts.UI.Invalidate; ready && f != nil {
		f()
	}
}

// msgStale marks message ch/ts's view stale: its bucket's fetch (the
// group, as stale does) and its own readiness. Reports whether the bucket
// is on screen (stale's).
func (v *viewCache) msgStale(ch, ts string) (onScreen bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	defer func() {
		if onScreen {
			v.epoch.Add(1)
		}
	}()
	v.seq++
	if len(v.msgVer) >= maxMsgMarks {
		clear(v.msgVer)
		v.sliceVer["messages"] = v.seq // every message stale once: as safe as the marks let go
	}
	v.msgVer[msgKey{ch, ts}] = v.seq
	g := v.groups[viewSK{"messages", ch}]
	if g == nil {
		return false
	}
	g.ver = v.seq
	return len(g.subs) > 0 && v.visibleLocked(g)
}

// noteSeen records that the mirror handled core's event seq (its marks
// made); events come to it in EmitSeq order. A read that found the
// mirror behind is ready now if nothing else holds it, and nothing else
// asks for the frame that draws it: the epoch moves and the UI gets one.
func (v *viewCache) noteSeen(seq uint64) {
	if seq > v.mirrorSeen.Load() {
		v.mirrorSeen.Store(seq)
	}
	for {
		w := v.needWait.Load()
		if w == 0 || seq < w {
			return
		}
		if v.needWait.CompareAndSwap(w, 0) {
			break
		}
	}
	v.epoch.Add(1)
	if f := v.t.opts.UI.Invalidate; f != nil {
		f()
	}
}

// seen reports whether the mirror handled need. When it hasn't, the read
// is noted (needWait) so noteSeen asks for a frame once it has; it's
// noted before looking again, and noteSeen stores mirrorSeen before it
// looks at needWait, so one of the two sees the other.
func (v *viewCache) seen(need uint64) bool {
	if v.mirrorSeen.Load() >= need {
		return true
	}
	for {
		w := v.needWait.Load()
		if w != 0 && w <= need || v.needWait.CompareAndSwap(w, need) {
			break
		}
	}
	return v.mirrorSeen.Load() >= need
}

// msgMarksReadyLocked reports whether a view of message k (the messages
// slice, its channel and ts) fetched at ver is past the marks of the
// message and its bucket (mu held).
func (v *viewCache) msgMarksReadyLocked(k viewKey, ver uint64) bool {
	return ver >= v.msgVer[msgKey{k.key, k.sub}] && ver >= v.chanVer[k.key] && ver >= v.sliceVer["messages"]
}

// pendingAdd counts changes to slice's keys (all of it with none) queued
// for JS (d 1) or posted to it (d -1).
func (v *viewCache) pendingAdd(slice string, keys []string, d int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pend == nil {
		v.pend, v.pendAll = map[viewSK]int{}, map[string]int{}
	}
	if len(keys) == 0 {
		if v.pendAll[slice] += d; v.pendAll[slice] <= 0 {
			delete(v.pendAll, slice)
		}
		return
	}
	for _, k := range keys {
		sk := viewSK{slice, k}
		if v.pend[sk] += d; v.pend[sk] <= 0 {
			delete(v.pend, sk)
		}
	}
}

func (v *viewCache) get(slice, key, sub string) (json.RawMessage, bool) {
	e := v.entry(slice, key, sub)
	if e == nil {
		return nil, false
	}
	if e.raw == nil && e.vals != nil {
		return wholeJSON(e.vals), true // the bytes it was installed from
	}
	return e.raw, true
}

// staleAll marks every view stale (what plugins patch changed: a patch
// added or gone, api.redux.refresh, Message Logger's on every edit and
// delete it logs) and asks JS again for those on screen now. The ones
// that come back changed move the epoch and redraw (work); the rest draw
// nothing. It used to ask for a frame, every time and for changes
// anywhere, which the rows on screen then skipped: inside their 250 ms,
// with the epoch where it was, none read again.
func (v *viewCache) staleAll() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.seq++
	v.allVer = v.seq
	for sk, g := range v.groups {
		if !v.visibleLocked(g) {
			continue // fetched again when next read
		}
		for sub := range g.subs {
			if k := (viewKey{sk.slice, sk.key, sub}); !v.flying[k] { // one in flight is asked again when it lands
				v.want[k] = true
			}
		}
	}
	if len(v.want) > 0 {
		v.kickLocked()
	}
}

// stale marks the cached views of slice (key "" = all) stale, reporting
// whether one of them is on screen (visibleLocked): those the UI reads
// again soon; the rest are fetched again when next read.
func (v *viewCache) stale(slice, key string) (onScreen bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	// what's on screen reads again at once (ViewEpoch); the rest when
	// next read, whose fetch the mark makes
	defer func() {
		if onScreen {
			v.epoch.Add(1)
		}
	}()
	v.seq++
	if key == "" {
		v.sliceVer[slice] = v.seq
		return v.sliceN[slice] > 0 && v.sliceRead[slice] >= v.lastRead-v.onScreen
	}
	if slice == "messages" {
		// the bucket as a whole: every message's readiness (msgStale marks
		// one message's)
		if len(v.chanVer) >= maxMsgMarks {
			clear(v.chanVer)
			v.sliceVer[slice] = v.seq
		}
		v.chanVer[key] = v.seq
	}
	g := v.groups[viewSK{slice, key}]
	if g == nil {
		return false
	}
	g.ver = v.seq
	return len(g.subs) > 0 && v.visibleLocked(g)
}

// work is the fetch worker: one batch at a time until nothing is wanted,
// so a busy runtime gets each key asked once, not once per frame.
// viewTrace, when set (TraceViews), hears each view the worker announces
// to the UI and why.
var viewTrace atomic.Pointer[func(slice, key, sub, why string)]

// TraceViews sets (nil clears) a hook that hears each view the view
// cache's worker announces to the UI (it asks for a frame for it) and why:
// for tests, which reads ask for the frames.
func TraceViews(f func(slice, key, sub, why string)) {
	if f == nil {
		viewTrace.Store(nil)
		return
	}
	viewTrace.Store(&f)
}

func traceView(k viewKey, why string) {
	if f := viewTrace.Load(); f != nil {
		(*f)(k.slice, k.key, k.sub, why)
	}
}

// traceMsg traces message ch/ts's marks: the version, its own mark and
// the pending count now.
func (v *viewCache) traceMsg(ch, ts, what string) {
	if viewTrace.Load() == nil {
		return
	}
	v.mu.Lock()
	mk := msgKey{ch, ts}
	why := fmt.Sprintf("%s (seq %d, its mark %d, pending %d)", what, v.seq, v.msgVer[mk], v.pendMsg[mk])
	v.mu.Unlock()
	traceView(viewKey{"messages", ch, ts}, why)
}

func (v *viewCache) work() {
	for {
		v.mu.Lock()
		if len(v.want) == 0 {
			v.busy = false
			v.mu.Unlock()
			return
		}
		keys := make([]viewKey, 0, len(v.want))
		// what's installed for them now: the fetch decodes only what changed
		have := make(map[viewKey]*viewEntry, len(v.want))
		for k := range v.want {
			keys = append(keys, k)
			v.flying[k] = true
			if g := v.groups[viewSK{k.slice, k.key}]; g != nil {
				if e := g.subs[k.sub]; e != nil {
					have[k] = e
				}
			}
		}
		clear(v.want)
		ver := v.seq
		v.mu.Unlock()

		got, failed := v.fetch(keys, have) // JS and decoding, mu released
		v.fetches.Add(1)

		v.mu.Lock()
		dropped := false // every group went: the ones read again are new, never read
		if v.n > v.maxSubs || len(v.groups) > v.maxSubs || v.bytes > v.maxBytes {
			dropped = true
			// bounded: drop everything (what's on screen comes back), and
			// count what's in flight as stale
			clear(v.groups)
			clear(v.sliceN)
			v.n, v.bytes = 0, 0
			v.seq++
			v.allVer = v.seq
			v.gmu.Lock() // no conversion is left: nothing they read is anyone's
			clear(v.refOf)
			clear(v.refBy)
			v.gmu.Unlock()
		}
		changed := false // a value on screen changed (visibleLocked)
		var retry []viewKey
		for _, k := range keys {
			delete(v.flying, k)
			e := got[k]
			if e == nil {
				if failed {
					retry = append(retry, k)
				}
				continue
			}
			g := v.groupLocked(viewSK{k.slice, k.key})
			cur := g.subs[k.sub]
			if e.same && cur != have[k] {
				// it matched an entry that went meanwhile (dropped,
				// replaced): nothing was decoded, so ask again
				v.want[k] = true
				continue
			}
			if e.same || cur != nil && cur.inj == nil && e.inj == nil && cur.sameValue(e) {
				// the same value: keep what was decoded and converted (a
				// bucket's injected list also depends on what core had
				// when it came: fetch keeps it only when that's the same
				// too, a message core deleted since that a logger keeps
				// being injected now)
				was := cur.ver
				cur.ver = ver
				// A message's view this answer made ready (its marks behind
				// it now: JS's copy taken after the change, asked again
				// because it came from a call that ran before the change's
				// last mark) shows nothing new, but a row waiting on it (its
				// source drawn, or a viewed row whose plugins stopped
				// changing it) reads it again only when the epoch moves, or
				// a frame comes 250 ms on, which an idle window never lays
				// out: the masked word stayed in clear until a mouse move
				if k.slice == "messages" && k.key != "" && k.sub != "" && (dropped || v.visibleLocked(g)) &&
					!v.msgMarksReadyLocked(k, was) && v.msgMarksReadyLocked(k, ver) && v.pendMsg[msgKey{k.key, k.sub}] == 0 {
					changed = true
					v.epoch.Add(1)
					if viewTrace.Load() != nil {
						traceView(k, fmt.Sprintf("ready: the same bytes, its marks behind them now (was %d, ver %d, its mark %d, pending %d)",
							was, ver, v.msgVer[msgKey{k.key, k.sub}], v.pendMsg[msgKey{k.key, k.sub}]))
					}
				}
				if e.blen > 0 {
					cur.bsum, cur.blen = e.bsum, e.blen
				}
			} else {
				if cur == nil {
					v.n++
				} else {
					v.bytes -= cur.size
				}
				v.bytes += e.size
				e.ver = ver
				// what the UI sees changed; a channel's bucket shows only
				// its injected list, which may have come back as it was
				// (the same messages, kept decoded and converted)
				bucket := k.slice == "messages" && k.key != "" && k.sub == ""
				// a message with a change still queued for JS (pendMsg)
				// isn't ready, whatever its marks: this answer is from
				// before the change, and no row draws it. The message's
				// read once the change is posted announces it (send's
				// marks stale this one), or msgPending does when its
				// count goes to 0 with this one ready. Announced here, an
				// idle runtime's at-once answer on the in-order lane, 8 ms
				// before the post, asked for a frame that drew nothing new
				// on every edit under a plugin patching the messages slice
				// (flake-check's activity-edits: 80 frames for 20 edits,
				// 61 before e0cab406c)
				held := k.slice == "messages" && k.key != "" && k.sub != "" && v.pendMsg[msgKey{k.key, k.sub}] > 0
				if !held && (!bucket || cur == nil || !sameInj(cur.inj, e.inj)) && (dropped || v.visibleLocked(g)) {
					changed = true
					v.epoch.Add(1)
					if viewTrace.Load() != nil {
						traceView(k, fmt.Sprintf("a new value (first %v, marks ready %v, stale %v, ver %d, its mark %d, pending %d)", cur == nil,
							k.slice != "messages" || k.sub == "" || v.msgMarksReadyLocked(k, ver), v.staleLocked(e, g, k.slice),
							ver, v.msgVer[msgKey{k.key, k.sub}], v.pendMsg[msgKey{k.key, k.sub}]))
					}
				}
				g.subs[k.sub] = e
				cur = e
			}
			// Invalidated while JS answered (the mirror marks a change again
			// once it has posted it to JS, behind this call): the value may
			// be from before the change, and a frame that asked meanwhile
			// was turned away (flying). Ask again: that call comes after
			// the change. Without it an idle window kept the plugins'
			// pre-edit value for good.
			if v.staleLocked(cur, g, k.slice) {
				v.want[k] = true
			}
		}
		delay := time.Duration(0)
		if len(retry) > 0 {
			delay = min(viewRetry<<min(v.failN, 5), viewRetryMax)
			v.failN++
		} else if !failed {
			v.failN = 0
		}
		v.mu.Unlock()
		if len(retry) > 0 {
			// JS didn't answer (busy past the timeout, or the call failed):
			// ask again in a moment, not on the next frame, which may never
			// come to an idle window
			time.AfterFunc(delay, func() {
				v.mu.Lock()
				for _, k := range retry {
					if !v.flying[k] {
						v.want[k] = true
					}
				}
				v.kickLocked()
				v.mu.Unlock()
			})
		}
		if f := v.t.opts.UI.Invalidate; changed && f != nil {
			f()
		}
	}
}

// sameValue reports whether e holds the bytes x does.
func (x *viewEntry) sameValue(e *viewEntry) bool {
	if x.raw != nil || e.raw != nil {
		return bytes.Equal(x.raw, e.raw) && x.rawLen == e.rawLen
	}
	return x.sum == e.sum && x.rawLen == e.rawLen
}

// drop forgets slice's cached values under keys (all of slice with none).
func (v *viewCache) drop(slice string, keys ...string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(keys) == 0 {
		for sk, g := range v.groups {
			if sk.slice == slice {
				v.dropGroupLocked(sk, g)
			}
		}
		return
	}
	// a lookup per key: the members pass lets thousands go at once, and
	// scanning every group for each of them held mu for tens of ms
	for _, k := range keys {
		sk := viewSK{slice, k}
		if g := v.groups[sk]; g != nil {
			v.dropGroupLocked(sk, g)
		}
	}
}

func (v *viewCache) dropGroupLocked(sk viewSK, g *viewGroup) {
	for _, e := range g.subs {
		v.n--
		v.bytes -= e.size
	}
	delete(v.groups, sk)
	v.sliceN[sk.slice]--
	if sk.slice == "messages" { // its conversions went: what they read is no one's
		var keys []viewSK
		for ts, e := range g.subs {
			if ts != "" {
				keys = append(keys, viewSK{sk.key, ts})
			}
			for i := range e.inj {
				keys = append(keys, viewSK{sk.key, e.inj[i].ts})
			}
		}
		v.unindex(keys) // gmu inside mu, as everywhere
	}
}

// dropEvicted forgets the views of ch's messages core's cache pass let go
// (its "evicted" event): those core no longer holds. Not those older than
// the event's oldest kept: the pass keeps a thread on screen whole while
// it trims its channel, and dropping that thread's root and replies made
// them flash back to their unpatched text until JS answered again.
func (v *viewCache) dropEvicted(ch string) {
	sk := viewSK{"messages", ch}
	v.mu.Lock()
	var subs []string
	if g := v.groups[sk]; g != nil {
		for ts := range g.subs {
			if ts != "" {
				subs = append(subs, ts)
			}
		}
	}
	v.mu.Unlock()
	// asked of core with mu released: the UI goroutine's lookups wait on it
	var gone []string
	for _, ts := range subs {
		// a copy fetched by id is core's too (Activity's, Saved's): its
		// view stays, as the pass never drops what those views draw
		if !v.t.app.S.Keeps(ch, ts) {
			gone = append(gone, ts)
		}
	}
	if len(gone) == 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	g := v.groups[sk]
	if g == nil {
		return
	}
	injected := map[string]bool{} // what the bucket's injected list still converts
	if b := g.subs[""]; b != nil {
		for i := range b.inj {
			injected[b.inj[i].ts] = true
		}
	}
	var keys []viewSK
	for _, ts := range gone {
		if e := g.subs[ts]; e != nil {
			delete(g.subs, ts)
			v.n--
			v.bytes -= e.size
			if !injected[ts] {
				keys = append(keys, viewSK{ch, ts})
			}
		}
	}
	v.unindex(keys)
}

// viewChunk is how many entries one JS read of views takes at most
// (fetch): a message's encode costs QuickJS a fraction of a ms, so a call
// stays at a few ms, React's time slice.
const viewChunk = 25

// fetch asks JS for keys and decodes what changed of what comes back: one
// read per (slice, key), each message bucket decoded once for all of its
// messages asked for. have are the entries installed for keys: one whose
// bytes come back as they were comes back same, nothing decoded or
// converted (each event in the open channel had the worker decode every
// message asked of its bucket again, and its injected messages, to find
// most of them unchanged). failed: a call to JS failed (the keys it
// didn't answer are worth asking again); with no runtime nothing is asked
// or failed.
func (v *viewCache) fetch(keys []viewKey, have map[viewKey]*viewEntry) (out map[viewKey]*viewEntry, failed bool) {
	v.t.mu.Lock()
	rt := v.t.rt
	v.t.mu.Unlock()
	if rt == nil {
		return nil, false
	}
	out = make(map[viewKey]*viewEntry, len(keys))
	// StateView reads go one by one through __taut.viewIn
	var plain []viewKey
	for _, k := range keys {
		if !strings.HasPrefix(k.sub, "view:") {
			plain = append(plain, k)
			continue
		}
		id, _ := strconv.ParseInt(strings.TrimPrefix(k.sub, "view:"), 10, 64)
		var key any = k.key
		if k.key == "" {
			key = nil
		}
		// on the in-order lane with the invalidates, as the views' reads
		// below: a plain read runs whenever the in-order work gives the
		// plain queue a turn (orderedSlice), ahead of an older invalidate
		// still queued, and came back with the state from before it
		ctx, cancel := context.WithTimeout(jsrt.InOrder(context.Background()), 3*time.Second)
		raw, err := rt.rt.Call(ctx, "__taut.viewIn", float64(id), k.slice, key)
		cancel()
		if err == nil {
			out[k] = &viewEntry{raw: raw, rawLen: len(raw), size: len(raw) + 64}
		} else {
			failed = true
		}
	}
	// one read per (slice, key): the whole value, or the entries asked for
	// (a message bucket's messages), at most viewChunk entries a JS task,
	// so no read holds the thread long: a send's checks waited behind one
	// that encoded a whole bucket (29 ms on the runners). The first chunk
	// of each, and a whole message bucket's keys (its injected messages),
	// go in one call; the rest then go together, each a task of its own,
	// back to back: a bucket costs two trips through the queue, not one a
	// chunk (13 behind a busy runtime for a 300-message timeline).
	type pairReq struct {
		whole bool
		subs  []string
	}
	reqs := map[viewSK]*pairReq{}
	var order []viewSK
	for _, k := range plain {
		sk := viewSK{k.slice, k.key}
		r := reqs[sk]
		if r == nil {
			r = &pairReq{}
			reqs[sk] = r
			order = append(order, sk)
		}
		if k.sub == "" {
			r.whole = true
		} else {
			r.subs = append(r.subs, k.sub)
		}
	}
	if len(order) == 0 {
		return out, failed
	}
	jsKey := func(key string) any {
		if key == "" {
			return nil
		}
		return key
	}
	type part struct {
		sk   viewSK
		subs []string
	}
	const (
		kindWhole = iota // the value in one piece
		kindList         // a whole message bucket: its keys and first chunk
		kindSubs         // the first chunk of the entries asked for
	)
	type spec struct {
		sk   viewSK
		kind int
	}
	var first [][3]any
	var specs []spec
	var rest []part
	for _, sk := range order {
		r := reqs[sk]
		switch {
		case r.whole && sk.slice == "messages" && sk.key != "":
			first = append(first, [3]any{sk.slice, sk.key, map[string]int{"first": viewChunk}})
			specs = append(specs, spec{sk, kindList})
		case r.whole:
			first = append(first, [3]any{sk.slice, jsKey(sk.key), nil})
			specs = append(specs, spec{sk, kindWhole})
		default:
			first = append(first, [3]any{sk.slice, jsKey(sk.key), r.subs[:min(viewChunk, len(r.subs))]})
			specs = append(specs, spec{sk, kindSubs})
			for i := viewChunk; i < len(r.subs); i += viewChunk {
				rest = append(rest, part{sk, r.subs[i:min(i+viewChunk, len(r.subs))]})
			}
		}
	}
	vals := map[viewSK]json.RawMessage{}
	buckets := map[viewSK]map[string]json.RawMessage{}
	chunked := map[viewSK]bool{} // whole message buckets read in chunks
	torn := map[viewSK]bool{}    // a chunk didn't answer: asked again
	merge := func(sk viewSK, raw json.RawMessage) {
		var b map[string]json.RawMessage
		_ = json.Unmarshal(raw, &b)
		m := buckets[sk]
		if m == nil {
			m = make(map[string]json.RawMessage, len(b))
			buckets[sk] = m
		}
		for ts, x := range b {
			m[ts] = x
		}
	}
	// the reads go on the runtime's in-order lane, with the invalidate
	// tasks (runtime.postWith): in-order tasks run ahead of the plain
	// queue, so a plain read queued before an invalidate ran after it, and
	// came back with the change's bytes at a ver below its last mark,
	// ready only on the refetch, whose same bytes announce it (work).
	// Guarded by TestViewedRowGoesBackWithOnlyInvalidateFrames
	ctx, cancel := context.WithTimeout(jsrt.InOrder(context.Background()), 3*time.Second)
	var got []json.RawMessage
	err := rt.call(ctx, "views", &got, first)
	cancel()
	if err != nil || len(got) != len(first) {
		return out, true
	}
	for i, sp := range specs {
		switch sp.kind {
		case kindWhole:
			vals[sp.sk] = got[i]
		case kindSubs:
			merge(sp.sk, got[i])
		case kindList:
			var lr struct {
				Keys []string        `json:"keys"`
				Part json.RawMessage `json:"part"`
			}
			_ = json.Unmarshal(got[i], &lr)
			chunked[sp.sk] = true
			merge(sp.sk, lr.Part)
			for j := viewChunk; j < len(lr.Keys); j += viewChunk {
				rest = append(rest, part{sp.sk, lr.Keys[j:min(j+viewChunk, len(lr.Keys))]})
			}
		}
	}
	if len(rest) > 0 {
		type answer struct {
			i   int
			raw json.RawMessage
			err error
		}
		answers := make(chan answer, len(rest))
		for i, p := range rest {
			ctx, cancel := context.WithTimeout(jsrt.InOrder(context.Background()), 3*time.Second)
			rt.rt.CallThen(ctx, "__taut.views", func(raw json.RawMessage, err error) {
				cancel()
				answers <- answer{i, raw, err}
			}, [][3]any{{p.sk.slice, jsKey(p.sk.key), p.subs}})
		}
		for range rest {
			a := <-answers
			sk := rest[a.i].sk
			var res []json.RawMessage
			if a.err != nil || json.Unmarshal(a.raw, &res) != nil || len(res) != 1 {
				torn[sk], failed = true, true
				continue
			}
			merge(sk, res[0])
		}
	}
	bucket := func(sk viewSK) map[string]json.RawMessage {
		b, ok := buckets[sk]
		if !ok {
			_ = json.Unmarshal(vals[sk], &b)
			buckets[sk] = b
		}
		return b
	}
	// a whole message bucket read in chunks, as one value: its entries
	// written again in key order (the same entries make the same bytes),
	// which the same-bytes check compares as it compared JS's encoding of
	// the bucket whole
	wholes := map[viewSK]json.RawMessage{}
	whole := func(sk viewSK) json.RawMessage {
		w, ok := wholes[sk]
		if !ok {
			w = wholeJSON(bucket(sk))
			wholes[sk] = w
		}
		return w
	}
	for _, k := range plain {
		sk := viewSK{k.slice, k.key}
		cur := have[k]
		var raw json.RawMessage
		switch {
		case torn[sk] && (k.sub == "" || bucket(sk)[k.sub] == nil):
			continue // its chunk didn't answer: asked again
		case k.sub != "":
			raw = bucket(sk)[k.sub] // one message of a bucket
		case chunked[sk]:
			raw = whole(sk) // the bucket whole again
			// decoded from the very bytes this bucket has now, its
			// injected list from what core held then
			if cur != nil && cur.blen == len(raw) && cur.bsum == viewSum(raw) && v.sameHeld(k.key, cur.inj, cur.bkeys) {
				out[k] = &viewEntry{same: true, bsum: viewSum(raw), blen: len(raw)}
				continue
			}
		default:
			raw = vals[sk]
		}
		e := &viewEntry{raw: raw, rawLen: len(raw), size: len(raw) + 64}
		switch k.slice {
		case "messages":
			if k.sub != "" {
				// decoded and converted, the bytes aren't needed again:
				// a hash tells a refetch of the same value
				e.raw, e.sum = nil, viewSum(raw)
				if cur != nil && cur.sm != nil && cur.sum == e.sum && cur.rawLen == e.rawLen {
					out[k] = &viewEntry{same: true} // this message's bytes as they were
					continue
				}
				e.sm = decodeMessage(raw)
				if e.sm != nil && len(raw) >= 32<<10 {
					// passed through, a long message's text and blocks are
					// core's bytes: held once (a channel of 908,000-character
					// messages held each twice)
					v.t.app.S.ShareContent(k.key, e.sm)
				}
				e.size = 3*len(raw) + 256 // the decoded message and its conversion
			} else if k.key != "" {
				e.bsum, e.blen = viewSum(raw), len(raw)
				var prev []*viewInj
				if cur != nil {
					prev = cur.inj
				}
				b := bucket(sk)
				e.inj = v.injected(k.key, b, prev)
				e.bkeys = make([]store.MsgKey, 0, len(b))
				for ts, raw := range b {
					e.bkeys = append(e.bkeys, store.MsgKey{TS: ts, CID: clientMsgID(raw)})
				}
				e.size += 3*1024*len(e.inj) + 48*len(e.bkeys)
				if chunked[sk] && len(raw) > viewLongBucket {
					e.raw, e.sum, e.vals = nil, e.bsum, b // sameValue: sum and length
				}
			}
		case "members":
			if cur != nil && cur.mem != nil && bytes.Equal(cur.raw, raw) {
				out[k] = &viewEntry{same: true}
				continue
			}
			e.mem = decodeMember(raw)
			e.size += 256
		case "channels":
			if cur != nil && cur.ch != nil && bytes.Equal(cur.raw, raw) {
				out[k] = &viewEntry{same: true}
				continue
			}
			e.ch = decodeChannel(raw)
			e.size += 128
		case "readOnlyChannels", "threadOnlyChannels":
			var r restrFields
			if json.Unmarshal(raw, &r) == nil {
				e.restr = &r
			}
		}
		out[k] = e
	}
	return out, failed
}

// sameHeld reports whether, of the bucket messages keys (what the last
// decode of ch's bucket saw), core holds just what it did then: the
// injected list inj is the same.
func (v *viewCache) sameHeld(ch string, inj []*viewInj, keys []store.MsgKey) bool {
	held := v.t.app.S.Held(ch, keys)
	injected := make(map[string]bool, len(inj))
	for _, in := range inj {
		injected[in.ts] = true
	}
	n := 0
	for i, k := range keys {
		if held[i] {
			if injected[k.TS] {
				return false // core has one it didn't
			}
			continue
		}
		if !injected[k.TS] {
			return false // one core had is gone (a logger keeps it): injected now
		}
		n++
	}
	return n == len(inj)
}

// clientMsgID is raw's client_msg_id, found without decoding the message.
func clientMsgID(raw json.RawMessage) string {
	i := bytes.Index(raw, []byte(`"client_msg_id":"`))
	if i < 0 {
		return ""
	}
	rest := raw[i+len(`"client_msg_id":"`):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return string(rest[:j])
}

// sameInj reports whether a and b are the same injected messages, kept as
// they were.
func sameInj(a, b []*viewInj) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// viewSum is FNV-1a of b.
func viewSum(b []byte) uint64 {
	h := uint64(14695981039346656037)
	for _, c := range b {
		h ^= uint64(c)
		h *= 1099511628211
	}
	return h
}

func decodeMessage(raw json.RawMessage) *slack.Message {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	decodedMessages.Add(1)
	var sm slack.Message
	if json.Unmarshal(raw, &sm) != nil {
		return nil
	}
	return &sm
}

// injected is the messages of ch's bucket that core doesn't have, by ts,
// converted (worker goroutine). One of prev (the last list) whose bytes
// didn't change is kept as it was, decoded and converted.
func (v *viewCache) injected(ch string, bucket map[string]json.RawMessage, prev []*viewInj) []*viewInj {
	if len(bucket) == 0 {
		return nil
	}
	have, cids := v.t.app.S.MessageKeys(ch)
	old := make(map[string]*viewInj, len(prev))
	for _, in := range prev {
		old[in.ts] = in
	}
	var out []*viewInj
	for ts, raw := range bucket {
		if have[ts] {
			continue
		}
		if p := old[ts]; p != nil && p.rawLen == len(raw) && p.sum == viewSum(raw) {
			if p.cid == "" || !cids[p.cid] {
				out = append(out, p)
			}
			continue
		}
		sm := decodeMessage(raw)
		if sm == nil || sm.ClientMsgID != "" && cids[sm.ClientMsgID] {
			continue
		}
		out = append(out, &viewInj{ts: ts, cid: sm.ClientMsgID, sum: viewSum(raw), rawLen: len(raw), sm: sm})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ts < out[j].ts })
	for _, in := range out {
		v.convert(&in.conv, ch, in.sm, false)
	}
	return out
}

// convert is sm (a decoded view, never written) as a UI message: made
// again only when the conversion generation of ch/sm.TS moved since, or
// when fresh.
func (v *viewCache) convert(slot *atomic.Pointer[viewConv], ch string, sm *slack.Message, fresh bool) core.Message {
	return v.conv(slot, ch, sm, fresh).msg
}

// conv is convert's conversion itself.
func (v *viewCache) conv(slot *atomic.Pointer[viewConv], ch string, sm *slack.Message, fresh bool) *viewConv {
	k := viewSK{ch, sm.TS}
	v.gmu.Lock()
	gen, at := max(v.global, v.msgGen[k]), v.gseq
	if c := slot.Load(); c != nil && !fresh && c.gen == gen {
		v.gmu.Unlock()
		return c
	}
	v.inflight[k]++ // a bumpConv meanwhile records the message's generation
	v.gmu.Unlock()
	m := *sm
	c := &viewConv{gen: gen, id: convSerial.Add(1), msg: v.t.app.MessageFromSlack(ch, &m)}
	slot.Store(c)
	if f := convDone.Load(); f != nil {
		(*f)(k)
	}
	stale := v.indexRefs(k, c.msg.Refs, at)
	v.gmu.Lock()
	if v.inflight[k]--; v.inflight[k] <= 0 {
		delete(v.inflight, k)
	}
	stale = stale || max(v.global, v.msgGen[k]) != gen
	v.gmu.Unlock()
	if stale {
		// something it read changed while it was being made (a bump that
		// came before it was indexed): the next read makes it again, and
		// lists read again at once (ViewEpoch), not after their 250 ms
		v.epoch.Add(1)
		if f := v.t.opts.UI.Invalidate; f != nil {
			f()
		}
	}
	return c
}

// convDone, tests only, runs once a conversion read the store and before
// it's indexed (a change landing then is what indexRefs' at catches).
var convDone atomic.Pointer[func(k viewSK)]

// convGenAt is convGen, and the sequence then (indexRefs' at).
func (v *viewCache) convGenAt(ch, ts string) (gen, at uint64) {
	v.gmu.Lock()
	defer v.gmu.Unlock()
	return max(v.global, v.msgGen[viewSK{ch, ts}]), v.gseq
}

// indexRefs records what the conversion of k read, in place of what its
// last conversion read. A conversion begun at sequence at that read
// something bumpChange changed since is stale at once: it reports true
// with k's generation moved on.
func (v *viewCache) indexRefs(k viewSK, r core.MsgRefs, at uint64) (stale bool) {
	ids := r.RefIDs()
	v.gmu.Lock()
	defer v.gmu.Unlock()
	for _, id := range ids {
		if v.refSeq[id] > at {
			stale = true
		}
	}
	if len(r.Members) > 0 && v.refSeq[anyMember] > at {
		stale = true
	}
	if stale {
		v.gseq++
		v.msgGen[k] = v.gseq
	}
	old, had := v.refOf[k]
	n := len(ids)
	if n == 0 && !had {
		return stale
	}
	v.unindexLocked(k, old)
	if n == 0 {
		return stale
	}
	if !had && len(v.refOf) >= maxConvKeys {
		// start over: every conversion is made (and indexed) again
		clear(v.refOf)
		clear(v.refBy)
		clear(v.refSeq)
		clear(v.msgGen)
		v.gseq++
		v.global = v.gseq
	}
	v.refOf[k] = r
	for _, id := range ids {
		set := v.refBy[id]
		if set == nil {
			set = map[viewSK]struct{}{}
			v.refBy[id] = set
		}
		set[k] = struct{}{}
	}
	return stale
}

// unindexLocked forgets that k's conversion read refs (gmu held).
func (v *viewCache) unindexLocked(k viewSK, refs core.MsgRefs) {
	for _, id := range refs.RefIDs() {
		if set := v.refBy[id]; set != nil {
			delete(set, k)
			if len(set) == 0 {
				delete(v.refBy, id)
			}
		}
	}
	delete(v.refOf, k)
}

// unindex forgets the conversions of keys (their views went).
func (v *viewCache) unindex(keys []viewSK) {
	if len(keys) == 0 {
		return
	}
	v.gmu.Lock()
	for _, k := range keys {
		if refs, ok := v.refOf[k]; ok {
			v.unindexLocked(k, refs)
		}
	}
	v.gmu.Unlock()
}

// anyMember is refSeq's key for a change to every member's names
// (RefChange.AnyMember): a conversion that read a member while it came is
// stale (indexRefs).
const anyMember = "*"

// bumpChange makes the conversions that read what c changed be made
// again, and only those: a profile change converted every message again,
// or none. It redraws only when one of them is still cached and on screen
// (a view's conversion that went keeps nothing on screen, one in a
// channel left long ago draws nothing now), and forgets those no view
// holds. One hold of mu and gmu throughout: a conversion indexing itself
// between a check and the unindex lost its index for good.
func (v *viewCache) bumpChange(c core.RefChange) {
	if c.Empty() {
		return
	}
	if c.All {
		v.bumpConv("", "")
		return
	}
	ids := c.IDs()
	if c.AnyMember {
		ids = append(ids, anyMember)
	}
	v.mu.Lock()
	v.gmu.Lock()
	v.gseq++
	seq := v.gseq
	if len(v.refSeq)+len(ids) > maxConvKeys {
		clear(v.refSeq)
	}
	for _, id := range ids {
		v.refSeq[id] = seq
	}
	var keys []viewSK
	for _, id := range ids {
		for k := range v.refBy[id] {
			keys = append(keys, k)
		}
	}
	if c.AnyMember {
		for k, refs := range v.refOf {
			if len(refs.Members) > 0 {
				keys = append(keys, k)
			}
		}
	}
	redraw := false
	if len(keys) > 0 {
		// a generation for every conversion that read it, cached or not: a
		// slot no view entry holds (an injected message's) is converted
		// again from it when next read
		if len(v.msgGen)+len(keys) >= maxConvKeys {
			clear(v.msgGen)
			v.global = seq
		} else {
			for _, k := range keys {
				v.msgGen[k] = seq
			}
		}
		for _, k := range keys {
			if !v.convCachedLocked(k.slice, k.key) {
				if refs, ok := v.refOf[k]; ok {
					v.unindexLocked(k, refs)
				}
				continue
			}
			redraw = redraw || v.visibleLocked(v.groups[viewSK{"messages", k.slice}])
		}
	}
	v.gmu.Unlock()
	v.mu.Unlock()
	if !redraw {
		return // nothing on screen read it: a view read later converts again then
	}
	v.epoch.Add(1)
	if f := v.t.opts.UI.Invalidate; f != nil {
		f()
	}
}

// convGen is the generation of what converting ch/ts reads.
func (v *viewCache) convGen(ch, ts string) uint64 {
	v.gmu.Lock()
	defer v.gmu.Unlock()
	return max(v.global, v.msgGen[viewSK{ch, ts}])
}

// bumpConv makes conversions of ch/ts (with ts "", of every message) be
// made again, and redraws when one of them is cached and on screen: the
// UI hears core's event on its own and may have drawn, converting with
// the old generation, before the mirror got here (new highlight words, a
// thread's subscription), and nothing else would redraw for it. A
// message's generation is kept only while it has a conversion, cached
// or being made: every message event workspace-wide added one, and at
// maxConvKeys they all started over with a global bump.
func (v *viewCache) bumpConv(ch, ts string) {
	global := ch == "" || ts == ""
	redraw := false
	v.mu.Lock()
	v.gmu.Lock()
	v.gseq++
	if global {
		clear(v.msgGen)
		v.global = v.gseq
		redraw = v.sliceN["messages"] > 0 && v.sliceRead["messages"] >= v.lastRead-v.onScreen
	} else {
		k := viewSK{ch, ts}
		cached := v.convCachedLocked(ch, ts)
		if cached || v.inflight[k] > 0 {
			if len(v.msgGen) >= maxConvKeys {
				clear(v.msgGen)
				v.global = v.gseq
			} else {
				v.msgGen[k] = v.gseq
			}
		}
		redraw = cached && v.visibleLocked(v.groups[viewSK{"messages", ch}])
	}
	v.gmu.Unlock()
	v.mu.Unlock()
	if !redraw {
		return
	}
	v.epoch.Add(1)
	if f := v.t.opts.UI.Invalidate; f != nil {
		f()
	}
}

// convCached reports whether a conversion of ch/ts is cached (with ch "",
// of any message).
func (v *viewCache) convCached(ch, ts string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.convCachedLocked(ch, ts)
}

func (v *viewCache) convCachedLocked(ch, ts string) bool {
	if ch == "" {
		return v.sliceN["messages"] > 0
	}
	g := v.groups[viewSK{"messages", ch}]
	if g == nil {
		return false
	}
	if e := g.subs[ts]; e != nil && e.conv.Load() != nil {
		return true
	}
	if b := g.subs[""]; b != nil {
		for i := range b.inj {
			if b.inj[i].ts == ts {
				return true
			}
		}
	}
	return false
}

// File is a file crossing to JS as a real File (thunk args like
// addAndUploadPendingFile): {"$file": {name, type, data}}.
type File struct {
	Name string
	Type string
	Data []byte
	// Subtype, Duration (seconds) and AudioWaveSamples are the File's own
	// upload fields, as Slack's recorder (useAudioWaveformRecorder) sets
	// them on the File and CustomNameRecording does from decodeAudioData.
	// Slack's UploadQueue (boot-shared HnCu) sends the subtype with the
	// upload (files.getUploadURL and files.completeUpload); duration and
	// audio_wave_samples stay on the pending File for the tiles that draw
	// it while it uploads, and the server's file record has its own once
	// it is processed.
	Subtype          string
	Duration         float64
	AudioWaveSamples []float64
}

// UploadType is the type f's upload goes up with: Slack's FormData sends
// a File's type, application/octet-stream when it has none (a plugin's new
// File([..], name) without one), never a type guessed from its name.
func (f File) UploadType() string {
	if f.Type == "" {
		return "application/octet-stream"
	}
	return f.Type
}

func (f File) MarshalJSON() ([]byte, error) {
	o := map[string]any{"name": f.Name, "type": f.Type, "size": len(f.Data), "data": f.Data}
	if f.Subtype != "" {
		o["subtype"] = f.Subtype
	}
	if f.Duration > 0 {
		o["duration"] = f.Duration
	}
	if f.AudioWaveSamples != nil {
		o["audio_wave_samples"] = f.AudioWaveSamples
	}
	return json.Marshal(map[string]any{"$file": o})
}

func (f *File) UnmarshalJSON(b []byte) error {
	var v struct {
		F *struct {
			Name             string    `json:"name"`
			Type             string    `json:"type"`
			Data             []byte    `json:"data"`
			Subtype          string    `json:"subtype"`
			Duration         float64   `json:"duration"`
			AudioWaveSamples []float64 `json:"audio_wave_samples"`
		} `json:"$file"`
	}
	if err := json.Unmarshal(b, &v); err != nil || v.F == nil {
		return nil
	}
	f.Name, f.Type, f.Data = v.F.Name, v.F.Type, v.F.Data
	f.Subtype, f.Duration, f.AudioWaveSamples = v.F.Subtype, v.F.Duration, v.F.AudioWaveSamples
	return nil
}

// logArg is the first mount argument when it is a component name; props are
// never logged (they can carry message contents).
func logArg(args []any) string {
	if len(args) > 0 {
		if s, ok := args[0].(string); ok {
			return s
		}
	}
	return ""
}

// errWithStack formats a JS error with the top of its stack (function names
// and positions only), so plugin failures in the log say where they threw.
func errWithStack(err error) string {
	var je *jsrt.JSError
	if !errors.As(err, &je) || je.Stack == "" {
		return err.Error()
	}
	lines := strings.Split(strings.TrimSpace(je.Stack), "\n")
	if len(lines) > 6 {
		lines = lines[:6]
	}
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	return err.Error() + " [" + strings.Join(lines, " | ") + "]"
}

// wholeJSON is a message bucket's entries as one JSON object, keys in
// order: each entry's bytes as JS encoded them, not re-validated and
// copied through encoding/json (a bucket of 908,000-character messages is
// a hundred megabytes; encoding/json made three times that of garbage).
func wholeJSON(b map[string]json.RawMessage) json.RawMessage {
	if b == nil {
		return json.RawMessage("null")
	}
	keys := make([]string, 0, len(b))
	n := 2
	for k, v := range b {
		keys = append(keys, k)
		n += len(k) + len(v) + 4
	}
	sort.Strings(keys)
	out := make([]byte, 0, n)
	out = append(out, '{')
	for i, k := range keys {
		if i > 0 {
			out = append(out, ',')
		}
		out = appendJSONString(out, k)
		out = append(out, ':')
		if v := b[k]; len(v) > 0 {
			out = append(out, v...)
		} else {
			out = append(out, "null"...)
		}
	}
	return append(out, '}')
}
