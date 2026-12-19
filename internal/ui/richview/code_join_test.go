package richview

import (
	"testing"

	rt "github.com/some-du6e/clack/internal/richtext"
)

// TestInlineCodeJoins: code elements side by side are one chip, as
// Slack's decorateInlineCode makes them (the first's right cap and the
// next's left cap go: .c-mrkdwn__code--no_right_cap / --no_left_cap), a
// code-styled mention included, whose pill sits inside the chip. Karim's
// GitHub help message (2026-12-18): "`@GitHub` `[your prompt]`" as one
// code run broke into a pill and a separate chip.
func TestInlineCodeJoins(t *testing.T) {
	st := NewStyle(themeShaper(), noImages{}, DarkPalette())
	d := doc(para(txt("try "),
		rt.Span{Kind: rt.User, ID: pwApp, Text: "@GitHub", Style: rt.Code},
		rt.Span{Kind: rt.Text, Text: " [your prompt]", Style: rt.Code},
		txt(" now")))
	v := layoutAt(st, d, Options{}, 600)
	var chips []box
	for _, b := range v.d.boxes {
		if b.kind == bBorder && b.inline {
			chips = append(chips, b)
		}
	}
	if len(chips) != 2 {
		t.Fatalf("%d code chip pieces, want 2 (around the mention, then the text's): %+v", len(chips), chips)
	}
	a, b := chips[0], chips[1]
	if a.r.Dx() <= 0 || b.r.Dx() <= 0 {
		t.Fatalf("an empty chip: %v, %v", a.r, b.r)
	}
	if d := b.r.Min.X - a.r.Max.X; d < -1 || d > 1 {
		t.Errorf("the chips don't touch: %v then %v", a.r, b.r)
	}
	if a.cut&cutEnd == 0 || b.cut&cutStart == 0 {
		t.Errorf("the joined sides keep their caps: first cut %b, second cut %b", a.cut, b.cut)
	}
	if a.cut&cutStart != 0 || b.cut&cutEnd != 0 {
		t.Errorf("the run's outer ends lost their caps: first cut %b, second cut %b", a.cut, b.cut)
	}
	pill := pwFrag(&v.d, "@GitHub")
	if pill == nil {
		t.Fatal("no @GitHub frag")
	}
	if pill.x < float32(a.r.Min.X) || pill.x+pill.w > float32(a.r.Max.X)+0.5 {
		t.Errorf("the mention (%v..%v) isn't inside its chip %v", pill.x, pill.x+pill.w, a.r)
	}
}
