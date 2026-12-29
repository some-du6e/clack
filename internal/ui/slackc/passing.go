package slackc

import (
	"encoding/json"
	"reflect"
	"sync"
	"sync/atomic"
)

// ProbeWaitAll (a throwaway probe) has an opening list wait for every part, as before.
var ProbeWaitAll atomic.Bool

// Most patched components draw what Clack draws without the patch: a plugin
// wraps every message row to mark the few it has something to say about. A
// channel opened for the first time waited under its skeleton for all of
// them, two dozen React roots, though the sender lines alone looked any
// different. So a component whose first trees have all been its own native,
// as Go handed it over, for passStreak roots in a row is passing: a list
// that opens (BeginOpening) doesn't wait for it, and asks JS for it once its
// rows show. One tree that draws anything else and it is waited for again.
//
// Only inside parents, up to the list, whose own trees all came back like
// that (what the list itself is in, Chat Tabs' view, says nothing of a row). A row's outermost
// component is always waited for, and when a plugin marked the row (Message
// Logger's deleted message, whose context the parts inside read) so is all of
// it.

// passStreak is how many roots in a row it takes.
const passStreak = 12

var passing struct {
	sync.Mutex
	n map[string]int // component → first trees in a row that changed nothing
}

func resetPassing() {
	passing.Lock()
	passing.n = nil
	passing.Unlock()
}

func notePassing(name string, same bool) {
	passing.Lock()
	defer passing.Unlock()
	if !same {
		delete(passing.n, name)
		return
	}
	if passing.n == nil {
		passing.n = map[string]int{}
	}
	passing.n[name]++
}

func isPassing(name string) bool {
	passing.Lock()
	defer passing.Unlock()
	return passing.n[name] >= passStreak && !ProbeWaitAll.Load()
}

// waitedFor reports whether a list that opens waits for in's first tree.
func (in *inst) waitedFor() bool {
	if in.key.parent == openIn || !isPassing(in.name) {
		return true
	}
	rootsMu.Lock()
	defer rootsMu.Unlock()
	for id := in.key.parent; id != openIn; {
		p := roots[id] // nil past the top: not in the list
		if p == nil || !p.plain.Load() {
			return true
		}
		id = p.key.parent
	}
	return false
}

// opening: a list that isn't shown yet is being laid out; putOff, a passing
// component in it wasn't asked of JS (UI goroutine).
var opening, putOff bool

// openIn is the root the list that opened last is drawn in, 0 for none (UI
// goroutine).
var openIn uint64

// BeginOpening says that what is laid out until EndOpening waits for its
// plugins' output before it shows.
func BeginOpening() {
	opening, putOff, openIn = true, false, 0
	if c := curRender; c != nil && c.view != nil && c.n != nil {
		openIn = c.view.root
	}
}

// EndOpening reports whether renders were put off: the next layout outside
// an opening asks for them.
func EndOpening() bool {
	opening = false
	return putOff
}

// passThrough reports whether tree is component name's own native and
// nothing else, with the props and the parts it was given (JSON, as sent).
func passThrough(given []byte, name string, tree []*Node) bool {
	if len(given) == 0 || len(tree) != 1 || tree[0].T != "@" || tree[0].N != name {
		return false
	}
	var p map[string]any
	if json.Unmarshal(given, &p) != nil {
		return false
	}
	return sameProps(p, tree[0])
}

// sameProps reports whether node n has the props p, its children included.
func sameProps(p map[string]any, n *Node) bool {
	left := len(n.P)
	for k, v := range p {
		switch k {
		case "children":
			continue
		case "key", "ref": // React's own: no node has them
			continue
		}
		x, ok := n.P[k]
		if !ok || !sameValue(v, x) {
			return false
		}
		left--
	}
	if _, ok := n.P["$slot"]; ok && p["$slot"] == nil {
		left-- // compared by sameParts
	}
	return left == 0 && sameParts(p["children"], n.C)
}

// sameParts reports whether nodes are the parts v names, each as it was.
func sameParts(v any, nodes []*Node) bool {
	var parts []any
	switch v := v.(type) {
	case nil:
	case []any:
		for _, x := range v {
			if x != nil {
				parts = append(parts, x)
			}
		}
	default:
		parts = []any{v}
	}
	if len(parts) != len(nodes) {
		return false
	}
	for i, x := range parts {
		n := nodes[i]
		if s, ok := x.(string); ok {
			if !n.IsText() || n.V != s {
				return false
			}
			continue
		}
		m, ok := x.(map[string]any)
		if !ok || m["$slot"] == nil || n.T != "@" || n.N != m["n"] || n.P["$slot"] != m["$slot"] {
			return false
		}
		p, _ := m["p"].(map[string]any)
		if !sameProps(p, n) {
			return false
		}
	}
	return true
}

// sameValue compares a prop as Go sent it with the one that came back
// (decodeValue's: JSON's own types but for functions and elements).
func sameValue(sent, got any) bool {
	switch s := sent.(type) {
	case map[string]any:
		if id, ok := s["$gofn"].(float64); ok && len(s) == 1 {
			f := goFn(int64(id))
			return isFunc(f) && isFunc(got) && reflect.ValueOf(f).Pointer() == reflect.ValueOf(got).Pointer()
		}
		if id, ok := s["$fn"].(float64); ok && len(s) == 1 {
			f, ok := got.(JSFunc)
			return ok && f.ID == int64(id)
		}
		if s["$slot"] != nil {
			e, ok := got.(Element)
			return ok && sameParts(s, e.Nodes)
		}
		g, ok := got.(Props)
		if !ok || len(g) != len(s) {
			return false
		}
		for k, v := range s {
			if x, ok := g[k]; !ok || !sameValue(v, x) {
				return false
			}
		}
		return true
	case []any:
		if e, ok := got.(Element); ok {
			return sameParts(s, e.Nodes)
		}
		g, ok := got.([]any)
		if !ok || len(g) != len(s) {
			return false
		}
		for i := range s {
			if !sameValue(s[i], g[i]) {
				return false
			}
		}
		return true
	}
	return sent == got // nil, string, bool, float64
}
