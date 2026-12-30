package jsrt

import (
	"regexp"
	"testing"
)

// A native's props reach Go the same whether they are plain data, written
// by JSON.stringify as they are, or hold something nativeProps has to turn
// into data first, however deep it is.
func TestNativePropsJSON(t *testing.T) {
	r := newTest(t)
	ids := regexp.MustCompile(`"\$(fn|node)":\d+`)
	for _, c := range []struct{ name, props, want string }{
		{"nothing", `{}`, `{}`},
		{"a message", `{ msg: { ts: '1.2', blocks: [{ type: 'x', elements: [{ n: 0, b: false, z: null }] }] } }`, `{"msg":{"ts":"1.2","blocks":[{"type":"x","elements":[{"n":0,"b":false,"z":null}]}]}}`},
		{"undefined", `{ a: undefined, b: [undefined, 1] }`, `{"b":[null,1]}`},
		{"not finite", `{ a: NaN, b: [-Infinity] }`, `{"a":null,"b":[null]}`},
		{"a function deep in", `{ a: [{ b: { f: () => 1 } }] }`, `{"a":[{"b":{"f":{"$fn":N}}}]}`},
		{"a Go func", `{ f: Object.assign(() => 1, { $gofn: 7 }) }`, `{"f":{"$gofn":7}}`},
		{"a Map and a Set", `{ m: new Map([['k', { v: 1 }]]), s: new Set([1, 'b']) }`, `{"m":{"k":{"v":1}},"s":[1,"b"]}`},
		{"a Date", `{ d: new Date(5) }`, `{"d":"1970-01-01T00:00:00.005Z"}`},
		{"toJSON", `{ j: { toJSON() { return { q: 1 } } } }`, `{"j":{"q":1}}`},
		{"a symbol and a bigint", `{ s: Symbol('s'), b: 12n }`, `{"b":"12"}`},
		{"an element", `{ n: document.createElement('div') }`, `{"n":{"$node":N}}`},
		{"a slot", `{ s: { $slot: 3, n: 'X', p: { a: [1] } } }`, `{"s":{"$slot":3,"n":"X","p":{"a":[1]}}}`},
	} {
		got := evalString(t, r, `(() => { const id = __clack.createRoot(); __clack.render(id, React.createElement(__clack.native('Thing'), `+c.props+`));
			return JSON.stringify(__jr.serializeNode(__clack.rootContainer(id).firstChild).p) })()`)
		if got = ids.ReplaceAllString(got, `"$$$1":N`); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
