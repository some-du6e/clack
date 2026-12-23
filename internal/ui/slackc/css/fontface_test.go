package css

import (
	"reflect"
	"testing"
)

func TestFontFaceRules(t *testing.T) {
	e := NewEngine()
	e.Set("t", `@import url('https://fonts.example/css2?family=A;wght@400;700');
:root{--x:1}
@font-face {
  font-family: 'My Font';
  font-style: italic;
  font-weight: 100 900;
  src: local("My Font"), url(data:font/ttf;base64,AAEA) format("truetype"), url("https://cdn.example/f.woff2") format('woff2');
  unicode-range: U+0000-00FF, U+0131;
}
@media screen { @font-face { font-family: Other Font; src: url(https://cdn.example/o.otf) } }
@font-face { font-family: NoSrc }`)
	want := []FontFace{{
		Family: "My Font", WeightMin: 100, WeightMax: 900, Italic: true, Range: "U+0000-00FF, U+0131",
		Sources: []FontSource{{URL: "data:font/ttf;base64,AAEA", Format: "truetype"}, {URL: "https://cdn.example/f.woff2", Format: "woff2"}},
	}, {
		Family: "Other Font", WeightMin: 400, WeightMax: 400, Sources: []FontSource{{URL: "https://cdn.example/o.otf"}},
	}}
	if got := e.FontFaces(); !reflect.DeepEqual(got, want) {
		t.Errorf("faces = %#v", got)
	}
	if got := e.FontImports(); !reflect.DeepEqual(got, []string{"https://fonts.example/css2?family=A;wght@400;700"}) {
		t.Errorf("imports = %q", got)
	}
	e.Remove("t")
	if got := e.FontFaces(); len(got) != 0 {
		t.Errorf("faces after Remove = %#v", got)
	}
}

func TestCoversRune(t *testing.T) {
	for r, want := range map[string]bool{"": true, "U+0000-00FF": true, "U+4??": false, "U+41": true, "U+0400-045F, U+2116": false} {
		if CoversRune(r, 'A') != want {
			t.Errorf("CoversRune(%q) = %v", r, !want)
		}
	}
}

func TestRootFontFamily(t *testing.T) {
	e := NewEngine()
	e.Set("t", `:root{--font-family-default:"My Font",sans-serif} body{font-family:var(--font-family-default) !important}`)
	if got := e.RootFontFamily(Env{}); got != "My Font, sans-serif" {
		t.Errorf("RootFontFamily = %q", got)
	}
	e.Set("t", `:root{--font-family-default:"My Font",sans-serif}`)
	if got := e.RootFontFamily(Env{}); got != "My Font, sans-serif" {
		t.Errorf("RootFontFamily from the variable = %q", got)
	}
}
