package slackc

import (
	"testing"

	"gioui.org/layout"
)

// Slack's utility and form classes on a plugin's own elements take Slack's
// values: without them a plugin's spacing collapses to nothing.
func TestSlackHelperAndFormClasses(t *testing.T) {
	SetStyle("test:helpers", `.row { display: flex; align-items: flex-start } .b { display: block; width: 10px; height: 10px }`)
	t.Cleanup(func() { RemoveStyle("test:helpers") })
	v := NewView(963)
	tree := `[{"t":"div","k":1,"p":{"className":"row"},"c":[
		{"t":"div","k":2,"p":{"className":"b","id":"a"}},
		{"t":"div","k":3,"p":{"className":"b margin_left_25 margin_top_100","id":"m"}},
		{"t":"div","k":4,"p":{"className":"padding_left_50 padding_right_25","id":"p"},"c":[
			{"t":"div","k":5,"p":{"className":"b","id":"in"}}]}]},
		{"t":"fieldset","k":6,"p":{"className":"c-fieldset","id":"f"},"c":[
			{"t":"div","k":7,"p":{"className":"b","id":"fc"}}]},
		{"t":"div","k":8,"p":{"className":"b","id":"after"}}]`
	v.Layout(testGtx(600, 400), mustTree(t, tree), "TestHelpers", nil, func(gtx layout.Context, _ Props) layout.Dimensions { return layout.Dimensions{} })
	checkBox(t, v, "a", 0, 0, 10, 10)
	checkBox(t, v, "m", 14, 16, 10, 10)
	checkBox(t, v, "p", 24, 0, 22, 10)
	checkBox(t, v, "in", 32, 0, 10, 10)
	// .c-fieldset: no UA border, padding or side margin; 20px below
	checkBox(t, v, "fc", 0, 26, 10, 10)
	checkBox(t, v, "after", 0, 56, 10, 10)
}
