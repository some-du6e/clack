package messages

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// rpFetch serves a 64px PNG for any URL and counts the fetches per URL.
type rpFetch struct {
	mu sync.Mutex
	n  map[string]int
}

func (f *rpFetch) fetch(_ context.Context, u string) ([]byte, error) {
	f.mu.Lock()
	if f.n == nil {
		f.n = map[string]int{}
	}
	f.n[u]++
	f.mu.Unlock()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for i := range img.Pix {
		img.Pix[i] = 0xc0
	}
	img.Set(3, 3, color.RGBA{R: 255, A: 255})
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes(), nil
}

func (f *rpFetch) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.n {
		n += c
	}
	return n
}

// TestReactionPickDrawsAtOnce: picking an emoji from the reaction picker is
// Slack's optimistic update (submitAddOrRemoveReaction): the pill is drawn
// in the frame after the pick while reactions.add is still held
// (fakeslack Fault.ReplyDelay), with the picture the picker already loaded
// (no new fetch, no `:name:` fallback): custom emoji, a custom alias, a
// standard emoji, and a custom emoji on a thread reply. Karim 2026-11-12:
// ":verity:" took a while to show and "looked not cached properly".
func TestReactionPickDrawsAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name, emoji string
		reply       bool
	}{
		{"custom", "verity", false},
		{"custom alias", "verity_too", false},
		{"standard", "tada", false},
		{"custom on a reply", "verity", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, fs, ts := esApp(t)
			app.S.CustomEmoji.Set(map[string]string{
				"verity":     "https://emoji.slack-edge.com/" + fakeslack.TeamID + "/verity/0a1b2c.png",
				"verity_too": "alias:verity",
			})
			root := ts["status"]
			reply := root[:len(root)-1] + "9" // a reply a moment later
			if tc.reply {
				fs.SetHook(func(method string, form url.Values) (any, bool) {
					if method != "conversations.replies" {
						return nil, false
					}
					return map[string]any{"ok": true, "has_more": false, "messages": []any{
						map[string]any{"type": "message", "ts": root, "thread_ts": root, "user": "UCARA0001", "text": "Back Monday", "reply_count": 1},
						map[string]any{"type": "message", "ts": reply, "thread_ts": root, "user": "UANA00001", "text": "see you"},
					}}, true
				})
				t.Cleanup(func() { fs.SetHook(nil) })
			}
			fs.SetFault("reactions.add", fakeslack.Fault{ReplyDelay: 4 * time.Second})
			t.Cleanup(func() { fs.SetFault("reactions.add", fakeslack.Fault{}) })

			th := theme.New(false)
			f := &rpFetch{}
			imgs := imgcache.New(f.fetch, "", nil)
			host := identityHost{coreHost: coreHost{app: app, th: th}, imgs: imgs}
			var s *listState
			var lay func(gtx layout.Context) layout.Dimensions
			target := ts["inline"]
			if tc.reply {
				v := NewThreadView(host, esChan, root)
				s, lay, target = v.s, v.Layout, reply
			} else {
				v := NewChannelView(host, esChan)
				v.Preview = true
				s, lay = v.s, v.Layout
			}
			ops := new(op.Ops)
			frame := func() {
				ops.Reset()
				gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(700, 420)), Now: time.Now()}
				lay(gtx)
			}
			until(t, 5*time.Second, "the row", frame, func() bool { return s.rows[target] != nil && itemHeight(s, target) > 0 })

			// the picker showed it: its cell's size is loaded
			u, _, ok := app.S.Emoji(tc.emoji)
			if !ok || u == "" {
				t.Fatalf("%s doesn't resolve", tc.emoji)
			}
			const pickerPx = 44 // the picker's 22px cell at 2x, bigger than a pill's 16px
			until(t, 5*time.Second, "the picker's image", frame, func() bool { _, ok := imgs.Get(u, pickerPx); return ok })
			fetched := f.total()

			// the pick: popups.React's unwrapped path
			ev, call := app.ReactBegin(esChan, target, tc.emoji, true)
			if ev == nil {
				t.Fatal("ReactBegin changed nothing (the message isn't in the store?)")
			}
			ApplyEvent(app, *ev)
			done := make(chan error, 1)
			go func() { done <- call(context.Background()) }()

			frame() // the next frame
			r := s.rows[target]
			var url string
			for _, re := range r.m.Reactions {
				if re.Name == tc.emoji {
					if !re.Self || re.Count != 1 {
						t.Errorf("pill %+v: want the viewer's, count 1", re)
					}
					url = re.URL
				}
			}
			if url == "" {
				t.Fatalf("no %s pill in the frame after the pick: %+v", tc.emoji, r.m.Reactions)
			}
			if url != u {
				t.Errorf("the pill's picture %q, the picker's %q", url, u)
			}
			es := dpPx(16)
			if _, ok := imgs.Size(url, es); !ok {
				t.Errorf("the pill's first frame had no picture (no %dpx entry: it fell back to :%s:)", es, tc.emoji)
			}
			// a custom emoji is one image: nothing fetched again. A standard
			// one has a CDN asset per size (emoji-sharp): the scaled copy
			// draws at once and the pill's own size still loads
			if n := f.total(); n != fetched && tc.emoji != "tada" {
				t.Errorf("the pill fetched again (%d → %d)", fetched, n)
			}
			select {
			case err := <-done:
				t.Fatalf("reactions.add answered (%v) before the check: the hold didn't hold", err)
			default:
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			for range 3 {
				frame()
			}
			for _, re := range s.rows[target].m.Reactions {
				if re.Name == tc.emoji && (re.Count != 1 || !re.Self) {
					t.Errorf("after the reply: %+v", re)
				}
			}
		})
	}
}

// dpPx is a dp at the test's scale (1).
func dpPx(v float32) int { return int(v + .5) }

// TestReactionPillClickDrawsAtOnce: a click on an existing pill
// (changeReactionFromUserAction → submitAddOrRemoveReaction, no plugin
// wrapping either) changes it in the next frame while reactions.add or
// reactions.remove is still held (fakeslack Fault.ReplyDelay): adding to
// someone else's pill, and taking the viewer's own off, on a channel
// message and on a thread reply.
func TestReactionPillClickDrawsAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply bool
		emoji string
		add   bool
		count int // after the click
	}{
		{"add to a pill", false, "+1", true, 2},
		{"remove the viewer's", false, "grin", false, 1},
		{"add on a reply", true, "+1", true, 2},
		{"remove on a reply", true, "grin", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, fs, ts := esApp(t)
			root := ts["status"]
			reply := root[:len(root)-1] + "9"
			if tc.reply {
				fs.SetHook(func(method string, form url.Values) (any, bool) {
					if method != "conversations.replies" {
						return nil, false
					}
					return map[string]any{"ok": true, "has_more": false, "messages": []any{
						map[string]any{"type": "message", "ts": root, "thread_ts": root, "user": "UCARA0001", "text": "Back Monday", "reply_count": 1},
						map[string]any{"type": "message", "ts": reply, "thread_ts": root, "user": "UANA00001", "text": "see you", "reactions": []any{
							map[string]any{"name": "grin", "count": 2, "users": []any{"UANA00001", fakeslack.SelfID}},
							map[string]any{"name": "+1", "count": 1, "users": []any{"UCARA0001"}},
						}},
					}}, true
				})
				t.Cleanup(func() { fs.SetHook(nil) })
			}
			method := "reactions.remove"
			if tc.add {
				method = "reactions.add"
			}
			fs.SetFault(method, fakeslack.Fault{ReplyDelay: 4 * time.Second})
			t.Cleanup(func() { fs.SetFault(method, fakeslack.Fault{}) })

			th := theme.New(false)
			imgs := imgcache.New((&rpFetch{}).fetch, "", nil)
			host := identityHost{coreHost: coreHost{app: app, th: th}, imgs: imgs}
			var s *listState
			var lay func(gtx layout.Context) layout.Dimensions
			target := ts["inline"] // grin: the viewer's and UANA's; +1: UCARA's
			if tc.reply {
				v := NewThreadView(host, esChan, root)
				s, lay, target = v.s, v.Layout, reply
			} else {
				v := NewChannelView(host, esChan)
				v.Preview = true
				s, lay = v.s, v.Layout
			}
			ops := new(op.Ops)
			frame := func() {
				ops.Reset()
				gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(700, 420)), Now: time.Now()}
				lay(gtx)
			}
			until(t, 5*time.Second, "the row's pills", frame, func() bool {
				r := s.rows[target]
				return r != nil && itemHeight(s, target) > 0 && len(r.m.Reactions) == 2
			})
			pill := func() (count int, self bool) {
				for _, re := range s.rows[target].m.Reactions {
					if re.Name == tc.emoji {
						return re.Count, re.Self
					}
				}
				return 0, false
			}
			if n, self := pill(); self == tc.add || n != tc.count-map[bool]int{true: 1, false: -1}[tc.add] {
				t.Fatalf("setup: %s count %d, the viewer's %v", tc.emoji, n, self)
			}
			start := time.Now()
			s.react(host, s.rows[target], tc.emoji, tc.add, fakeslack.SelfID)
			frame() // the next frame
			if n, self := pill(); n != tc.count || self != tc.add {
				t.Fatalf("the frame after the click: %s count %d, the viewer's %v; want %d, %v", tc.emoji, n, self, tc.count, tc.add)
			}
			if time.Since(start) > 2*time.Second {
				t.Fatal("the check ran after the hold")
			}
			// the call went out, and after its answer nothing moves
			until(t, 10*time.Second, method, frame, func() bool { return fs.CallCount(method) > 0 })
			time.Sleep(4200 * time.Millisecond)
			for range 3 {
				frame()
			}
			if n, self := pill(); n != tc.count || self != tc.add {
				t.Errorf("after the reply: %s count %d, the viewer's %v", tc.emoji, n, self)
			}
		})
	}
}

// A reaction pill pressed while someone else's reaction changes the bar
// (the lost-click sweep, 2026-11-22): Slack's ReactionBar keys each
// Reaction by its emoji, so a pill pressed while another group comes or
// goes stays that emoji's element and its release is its click. Clack's
// pills were a slice by group index: a new group grew the slice (every
// pill's Clickable moved, and Gio routes a press by its handler's
// address, so the release went nowhere). (A group before the pressed
// pill going moves the pressed pill from under a still pointer, which
// loses the click in Slack too: the release is over another element.)
// Synthetic: the emoji fixture's "shipped it" message (grin: the viewer's
// and Ana's; +1: Cara's), with Gio's router routing a press and a release
// ~100ms apart, the pointer still, a new emoji landing between them, four
// times over (the slice grew past its capacity at 3 and at 5).

func TestReactionPillClickSurvivesOtherReactions(t *testing.T) {
	app, fs, ts := esApp(t)
	target := ts["inline"]
	var mu sync.Mutex
	var calls []url.Values
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "reactions.add" || method == "reactions.remove" {
			mu.Lock()
			cp := url.Values{"method": {method}}
			for k, v := range f {
				cp[k] = v
			}
			calls = append(calls, cp)
			mu.Unlock()
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	th := theme.New(false)
	host := identityHost{coreHost: coreHost{app: app, th: th}, imgs: imgcache.New((&rpFetch{}).fetch, "", nil)}
	v := NewChannelView(host, esChan)
	var rt input.Router
	ops := new(op.Ops)
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(700, 420)),
			Now: time.Now(), Source: rt.Source()}
		v.Layout(gtx)
		rt.Frame(ops)
	}
	grin := func() (image.Rectangle, bool) {
		for _, r := range v.ReactionRects() {
			if r.TS == target && r.Name == "grin" {
				return r.R, true
			}
		}
		return image.Rectangle{}, false
	}
	until(t, 8*time.Second, "the message's pills", frame, func() bool { _, ok := grin(); return ok })
	clk := time.Second
	for i, emoji := range []string{"eyes", "tada", "rocket", "fire"} {
		r, ok := grin()
		if !ok {
			t.Fatalf("click %d: no grin pill drawn", i+1)
		}
		p := f32.Pt(float32(r.Min.X+r.Dx()/2), float32(r.Min.Y+r.Dy()/2))
		clk += time.Second
		rt.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: clk})
		frame()
		frame()
		rt.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: clk + 10*time.Millisecond})
		frame()
		injectEvent(app, esChan, "reaction_added", "", map[string]any{"user": "UCARA0001", "reaction": emoji,
			"item": map[string]any{"type": "message", "channel": esChan, "ts": target}})
		until(t, 5*time.Second, emoji+" drawn while grin is down", frame, func() bool {
			row := v.s.rows[target]
			return row != nil && len(row.groups) == 3+i
		})
		if r2, _ := grin(); r2 != r {
			t.Fatalf("click %d: grin moved from %v to %v under the still pointer", i+1, r, r2)
		}
		rt.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: clk + 110*time.Millisecond})
		frame()
		frame()
		want := []string{"reactions.remove", "reactions.add"}[i%2] // the viewer's grin goes, then comes back, …
		got := ""
		for dl := time.Now().Add(5 * time.Second); time.Now().Before(dl) && got == ""; time.Sleep(10 * time.Millisecond) {
			frame()
			mu.Lock()
			if len(calls) > i {
				got = calls[i].Get("method") + " name=" + calls[i].Get("name")
			}
			mu.Unlock()
		}
		if got != want+" name=grin" {
			t.Fatalf("click %d on grin, %s landing while it was down: got %q, want %s name=grin (Slack's pressed Reaction keeps its click)", i+1, emoji, got, want)
		}
		frame()
	}
}

// A plugin's ReactionBar tree from before a reaction went (review of the
// lost-click sweep): slackc resolves an "@" node's native by its slot,
// kept per prop path, so a tree JS hasn't re-rendered (or one a plugin
// keeps) still calls the natives at the paths the new render no longer
// writes: a dropped pill's. Its group index then pointed past the row's
// groups (an index-out-of-range panic in the frame) or at another emoji's.
// A dropped pill's natives now draw nothing. The plugin here keeps the
// first children it sees with three pills, the way a memoized plugin
// would; then two of the three reactions go. Synthetic.

const freezeBarPlugin = `(() => {
const TautPlugin = globalThis.TautPlugin
class FreezeBar extends TautPlugin {
  static id = 'FreezeBar'
  static pluginName = 'Freeze Bar'
  static description = 'test: keeps the first reaction bar children it sees with three pills'
  static authors = ['test']
  static defaultConfig = { enabled: true }
  start() {
    this.api.patchComponent('ReactionBar', (Original) => (props) => {
      const kept = React.useRef(null)
      if (kept.current === null && Array.isArray(props.children) && props.children.length >= 4) kept.current = props.children
      return React.createElement(Original, Object.assign({}, props, { children: kept.current || props.children }))
    })
  }
}
return FreezeBar
})()`

func TestReactionPillStaleTreeAfterRemoval(t *testing.T) {
	app, _, tt, _, h := pluginEnv(t)
	install(t, tt, []byte(freezeBarPlugin))
	v := NewChannelView(h, tGen)
	v.Preview = true
	f := frameFn(v)
	until(t, 5*time.Second, "the row", f, func() bool { return v.s.rows[tsFair] != nil })
	react := func(typ, user, name string) {
		injectEvent(app, tGen, typ, "", map[string]any{"user": user, "reaction": name,
			"item": map[string]any{"type": "message", "channel": tGen, "ts": tsFair}})
	}
	react("reaction_added", "UANA00001", "eyes")
	react("reaction_added", "UBEN00001", "tada")
	react("reaction_added", "UCAR00001", "rocket")
	until(t, 5*time.Second, "three pills in the plugin's bar", f, func() bool {
		r := v.s.rows[tsFair]
		return r != nil && len(r.groups) == 3 && len(r.pills) == 3
	})
	for i := 0; i < 10; i++ { // the plugin's tree with the three pills, kept
		f()
		time.Sleep(10 * time.Millisecond)
	}
	react("reaction_removed", "UBEN00001", "tada")
	react("reaction_removed", "UCAR00001", "rocket")
	until(t, 5*time.Second, "one group left", f, func() bool {
		r := v.s.rows[tsFair]
		return r != nil && len(r.groups) == 1
	})
	// frames over the kept tree: its third child is the dropped rocket
	// pill's (a path the new render doesn't write)
	for i := 0; i < 30; i++ {
		f()
		time.Sleep(10 * time.Millisecond)
	}
	r := v.s.rows[tsFair]
	if len(r.pills) != 1 || len(r.groups) != 1 || !strings.Contains(r.groups[0].name, "eyes") {
		t.Errorf("after the removals the row has %d pills (%+v), want eyes alone", len(r.pills), r.groups)
	}
}
