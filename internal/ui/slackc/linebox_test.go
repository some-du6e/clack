package slackc

import "testing"

// A plugin's elements take Slack's body line height and base margins, not
// the browser's (sk.base in slack-kit styles).
func TestSlackBaseLineBoxes(t *testing.T) {
	v, _ := layoutJS(t, `{"t":"div","k":1,"c":[`+
		`{"t":"p","k":2,"p":{"id":"p"},"c":["alpha"]},`+
		`{"t":"h2","k":3,"p":{"id":"h"},"c":["beta"]},`+
		`{"t":"ul","k":4,"p":{"id":"u"},"c":[{"t":"li","k":5,"p":{"id":"l"},"c":["gamma"]}]},`+
		`{"t":"button","k":6,"p":{"id":"b"},"c":["delta"]}]}`, 1000, 1000)
	for _, c := range []struct {
		id                  string
		line, top, bot, inl float32
	}{
		{"p", 15 * 1.46668, 0, 16, 0},
		{"h", 22 * 1.36365, 0, 0, 0},
		{"u", 15 * 1.46668, 0, 16, 20},
		{"l", 15 * 1.46668, 0, 4, 0},
	} {
		b := byID(v, c.id)
		m := b.st.Margin
		if lh := v.lineHeight(&b.st); !near(lh, c.line) {
			t.Errorf("%s: line %.2f, want %.2f", c.id, lh, c.line)
		}
		if m[0].Px != c.top || m[2].Px != c.bot || m[3].Px != c.inl {
			t.Errorf("%s: margins top %v bottom %v left %v, want %v %v %v", c.id, m[0].Px, m[2].Px, m[3].Px, c.top, c.bot, c.inl)
		}
	}
	if b := byID(v, "b"); !near(v.lineHeight(&b.st), 15*1.2) {
		t.Errorf("button line %.2f, want normal", v.lineHeight(&b.st))
	}
}
