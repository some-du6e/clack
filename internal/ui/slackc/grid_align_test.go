package slackc

import "testing"

// Text in a fixed-height grid box with place-items: center sits in the
// middle of the box, as in a browser: the box's one row takes its height.
func TestGridCentresInFixedHeight(t *testing.T) {
	for _, c := range []struct{ name, style string }{
		{"place-items", `"display":"grid","placeItems":"center","height":"64px"`},
		{"align-content", `"display":"grid","alignContent":"center","textAlign":"center","height":"64px"`},
		{"min-height", `"display":"grid","placeItems":"center","minHeight":"64px"`},
		{"flex", `"display":"flex","alignItems":"center","justifyContent":"center","height":"64px"`},
	} {
		v, _ := layoutJS(t, `{"t":"div","k":1,"c":[{"t":"span","k":2,"p":{"id":"ph","style":{`+c.style+
			`,"width":"64px","fontSize":"28px","border":"1px solid"}},"c":["+"]}]}`, 600, 400)
		b := byID(v, "ph")
		k := b.lk[0]
		if !near(b.h, 66) {
			t.Errorf("%s: box height %.2f, want 66", c.name, b.h)
		}
		if k.h >= 64 && c.name != "flex" {
			t.Errorf("%s: text box %.2f tall, not its line", c.name, k.h)
		}
		if y := k.y + k.h/2; !near(y, b.h/2) {
			t.Errorf("%s: text centred at y %.2f, want %.2f", c.name, y, b.h/2)
		}
		if c.name != "align-content" {
			if x := k.x + k.w/2; !near(x, b.w/2) {
				t.Errorf("%s: text centred at x %.2f, want %.2f", c.name, x, b.w/2)
			}
		}
	}
}
