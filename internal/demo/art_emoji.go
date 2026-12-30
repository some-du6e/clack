package demo

// The demo's emoji: Quillfeather's custom emoji and shared drawing
// helpers. Standard emoji are rasterized from the system emoji font on
// js/wasm (art_emoji_js.go) and drawn locally on desktop (art_emoji_std.go,
// art_emoji_gen.go).
// Every drawing is in a 100x100 unit space and readable at 22px: bold
// silhouettes, a darker rim, few details.

import (
	"hash/fnv"
	"image/color"
	"math"
)

// customEmoji are the workspace's custom emoji (emoji.list).
var customEmoji = []string{"quill", "rip-lamby", "prinny", "big-linda", "honey-pot-dale", "mr-pemberton",
	"quillie", "ultra-bright", "yogurt-alert", "safety-whistle", "stonks-paper", "okayest-boss"}

// drawCustomEmoji draws a custom emoji at px (false: not one of ours).
func drawCustomEmoji(name string, px int) ([]byte, bool) {
	f, ok := customArt[name]
	if !ok {
		return nil, false
	}
	px = min(max(px, 8), maxPx)
	c := newCV(px, px, float64(px)/100)
	f(c)
	return c.png(), true
}

// ---- palette ----

var (
	featC   = hex("#5b3a0e") // eyes, brows, smile lines
	mouthC  = hex("#6e2412")
	tongueC = hex("#f06a7c")
	tearC   = hex("#4fb3f6")
	handC   = hex("#ffc83d")
	handO   = hex("#d4900a")
	redC    = hex("#e53935")
	greenC  = hex("#3fae49")
	goldC   = hex("#f5b82e")
	goldO   = hex("#c98a07")
	greyC   = hex("#9aa3ad")
	paperC  = hex("#fbfbf8")
	lineC   = hex("#c9ced6")
	outC    = hex("#3a3f47")
	pinkC   = hex("#f7a1c4")
	brownC  = hex("#8b5a2b")
)

// ---- helpers ----

// xf maps a shape built around (0,0) to centre (cx,cy), scaled by sc and
// rotated by rot radians.
func xf(s *shape, cx, cy, sc, rot float64) *shape {
	ca, sa := math.Cos(rot), math.Sin(rot)
	for _, p := range s.polys {
		for i, q := range p {
			p[i] = pt{cx + sc*(q.x*ca-q.y*sa), cy + sc*(q.x*sa+q.y*ca)}
		}
	}
	return s
}

// two fills a figure in its outline colour grown by e, then in col: a
// rim that stays outside even where the figure's parts overlap.
func two(c *cv, build func(e float64) *shape, col, rim color.RGBA, e float64) {
	c.fill(rim, build(e))
	c.fill(col, build(0))
}

// halfDown is the lower half of an ellipse: flat edge at y (an open mouth).
func (s *shape) halfDown(cx, y, rx, ry float64) *shape {
	var xy []float64
	for i := 0; i <= 32; i++ {
		t := math.Pi * float64(i) / 32
		xy = append(xy, cx+rx*math.Cos(t), y+ry*math.Sin(t))
	}
	return s.poly(xy...)
}

func honeyPot(c *cv) {
	pot := func(e float64) *shape {
		return sh().blob(20-e, 40, 50, 30-e, 80+e, 40, 88+e, 66, 72, 92+e, 28, 92+e, 12-e, 66)
	}
	two(c, pot, hex("#c47a2c"), hex("#7a4a1a"), 2.5)
	c.fill(hex("#7a4a1a"), sh().rrect(22, 24, 56, 14, 6))
	c.fill(hex("#a8642a"), sh().rrect(24, 26, 52, 10, 5))
	c.fill(hex("#ffb81c"), sh().blob(26, 36, 74, 36, 72, 44, 66, 46, 64, 60, 60, 46, 40, 46, 36, 54, 32, 46))
	c.fill(hex("#fff1c9"), sh().rrect(30, 56, 40, 22, 4))
	c.text(50, 72, 11, hex("#7a4a1a"), "HONEY", alignCenter, true)
	c.fill(hex("#c98a07"), sh().line(70, 6, 52, 30, 4))
	c.fill(hex("#9c6a2a"), sh().rrect(64, 0, 14, 10, 4))
}

func catFace(c *cv, fur, dark, light color.RGBA) {
	head := func(e float64) *shape {
		return sh().ellipse(50, 56, 42+e, 36+e).poly(12-e, 46, 16-e, 8-e, 42, 26).poly(88+e, 46, 84+e, 8-e, 58, 26)
	}
	two(c, head, fur, dark, 2.5)
	c.fill(pinkC, sh().poly(20, 36, 22, 16, 36, 28).poly(80, 36, 78, 16, 64, 28))
	c.fill(light, sh().ellipse(50, 70, 22, 15))
	c.fill(featC, sh().ellipse(34, 52, 5, 7).ellipse(66, 52, 5, 7))
	c.fill(hex("#e2687a"), sh().poly(45, 62, 55, 62, 50, 68))
	c.fill(featC, sh().arc(44, 68, 6, math.Pi*0.1, math.Pi*0.9, 2.5).arc(56, 68, 6, math.Pi*0.1, math.Pi*0.9, 2.5))
	c.fill(dark, sh().line(4, 62, 26, 66, 2.2).line(6, 74, 26, 72, 2.2).line(96, 62, 74, 66, 2.2).line(94, 74, 74, 72, 2.2))
}

func trophy(c *cv) {
	cup := func(e float64) *shape {
		return sh().halfDown(50, 12-e, 30+e, 46+2*e).ring(22, 32, 12, 6+2*e).ring(78, 32, 12, 6+2*e).
			rect(44-e, 54, 12+2*e, 20).rrect(28-e, 72-e, 44+2*e, 10+2*e, 3).rrect(22-e, 80-e, 56+2*e, 14+2*e, 3)
	}
	two(c, cup, goldC, goldO, 2.5)
	c.fill(hex("#7a5306"), sh().rrect(32, 83, 36, 8, 2))
	c.fill(alpha(white, 0.45), sh().ellipseRot(36, 26, 5, 12, 0.1))
}

// paper is a sheet with a folded corner.
func paper(c *cv, x, y, w, h float64) {
	f := 16.0
	c.fill(hex("#a8b0ba"), sh().poly(x-2, y-2, x+w-f+1, y-2, x+w+2, y+f-1, x+w+2, y+h+2, x-2, y+h+2))
	c.fill(paperC, sh().poly(x, y, x+w-f, y, x+w, y+f, x+w, y+h, x, y+h))
	c.fill(hex("#dfe3e8"), sh().poly(x+w-f, y, x+w-f, y+f, x+w, y+f))
}

// fallbackEmoji is the neutral stand-in for an emoji without a drawing:
// a soft round face in a pastel picked by the stem.
func fallbackEmoji(c *cv, stem string) {
	h := fnv.New32a()
	h.Write([]byte(stem))
	pastels := []string{"#a7c7f2", "#b8e0c2", "#f5c6a5", "#d9c2f0", "#f7d488", "#f4b6c2", "#a9dfe0"}
	base := hex(pastels[h.Sum32()%uint32(len(pastels))])
	c.fill(shade(base, -0.25), sh().circle(50, 51, 44))
	c.fillSrc(c.grad(50, 9, 50, 93, shade(base, 0.35), base), sh().circle(50, 51, 42))
	d := shade(base, -0.55)
	c.fill(d, sh().circle(36, 44, 4.5).circle(64, 44, 4.5))
	c.fill(d, sh().arc(50, 52, 15, math.Pi*0.25, math.Pi*0.75, 4.5))
}

// ---- Quillfeather's custom emoji ----

var customArt = map[string]func(c *cv){
	"quill": quillEmoji,
	"rip-lamby": func(c *cv) {
		c.fill(hex("#ffd93b"), sh().ring(50, 12, 18, 5).hole())
		c.fill(hex("#ffd93b"), sh().ellipse(50, 12, 20, 6).ellipse(50, 12, 15, 3).hole())
		body := func(e float64) *shape { return sh().rrect(8-e, 30-e, 84+2*e, 44+2*e, 10+e) }
		two(c, body, hex("#b9c0c9"), hex("#5c6670"), 2.5)
		c.fill(hex("#2b2f36"), sh().rrect(16, 60, 68, 7, 3))
		c.fill(paperC, sh().poly(26, 64, 74, 64, 70, 94, 30, 94))
		c.fill(hex("#2b2f36"), sh().line(26, 38, 38, 50, 4.5).line(38, 38, 26, 50, 4.5).line(62, 38, 74, 50, 4.5).line(74, 38, 62, 50, 4.5))
		c.text(50, 88, 15, hex("#d6343f"), "RIP", alignCenter, true)
	},
	"prinny": func(c *cv) {
		c.fill(outC, sh().rrect(26, 4, 48, 26, 3))
		c.fill(white, sh().rect(28, 6, 44, 24))
		body := func(e float64) *shape { return sh().rrect(6-e, 24-e, 88+2*e, 54+2*e, 12+e) }
		two(c, body, hex("#9aa3ad"), hex("#3a3f47"), 2.5)
		c.fill(hex("#2b2f36"), sh().line(22, 36, 42, 42, 4.5).line(58, 42, 78, 36, 4.5).circle(34, 50, 5).circle(66, 50, 5))
		c.fill(hex("#2b2f36"), sh().arc(50, 74, 12, math.Pi*1.2, math.Pi*1.8, 4.5))
		c.fill(hex("#2b2f36"), sh().rect(20, 72, 60, 6))
		c.fill(white, sh().poly(24, 76, 76, 76, 74, 96, 26, 96))
		c.text(50, 92, 13, hex("#d6343f"), "PR-7", alignCenter, true)
	},
	"big-linda": forklift,
	"honey-pot-dale": func(c *cv) {
		honeyPot(c)
		c.fill(hex("#2f6fd6"), sh().polyline(4, 30, 30, 50, 58, 70, 30))
		c.fill(white, sh().rrect(40, 54, 20, 26, 3))
		c.fill(hex("#2f6fd6"), sh().rect(40, 54, 20, 7))
		c.fill(outC, sh().rect(44, 66, 12, 2.5).rect(44, 72, 9, 2.5))
	},
	"mr-pemberton": func(c *cv) {
		catFace(c, hex("#9aa3ad"), hex("#5c6670"), hex("#d5dae0"))
		// smug half-lidded eyes over the plain ones
		c.fill(hex("#9aa3ad"), sh().rect(26, 42, 16, 9).rect(58, 42, 16, 9))
		c.fill(hex("#5c6670"), sh().line(26, 50, 42, 50, 3).line(58, 50, 74, 50, 3))
		c.fill(hex("#2b2f36"), sh().ellipse(50, 30, 10, 3))
		c.fill(hex("#d6343f"), sh().rrect(28, 84, 44, 8, 4))
		c.fill(goldC, sh().circle(50, 92, 5))
	},
	"quillie": func(c *cv) {
		trophy(c)
		c.fill(hex("#127a78"), xf(sh().ellipse(0, -10, 7, 22), 52, 30, 1, 0.4))
		c.fill(hex("#2bb3a8"), xf(sh().ellipse(1, -10, 4, 18), 52, 30, 1, 0.4))
		c.fill(hex("#1d2b36"), xf(sh().line(0, -4, 0, 22, 2.5), 52, 30, 1, 0.4))
	},
	"ultra-bright": func(c *cv) {
		for i := 0; i < 12; i++ {
			a := math.Pi / 6 * float64(i)
			c.fill(hex("#ffd93b"), sh().line(50+30*math.Cos(a), 50+30*math.Sin(a), 50+46*math.Cos(a), 50+46*math.Sin(a), 5))
		}
		c.fill(alpha(hex("#fff6b0"), 0.8), sh().circle(50, 50, 34))
		c.fill(hex("#8a939e"), sh().rrect(20, 30, 60, 40, 4))
		c.fill(white, sh().rrect(22, 32, 56, 36, 3))
		c.fill(hex("#2f6fd6"), sh().rect(22, 44, 56, 12))
		c.text(50, 54, 10, white, "ULTRA", alignCenter, true)
	},
	"yogurt-alert": func(c *cv) {
		c.fill(hex("#ff5a5a"), sh().line(30, 10, 36, 16, 4).line(70, 10, 64, 16, 4).line(50, 2, 50, 9, 4))
		c.fill(hex("#b5182c"), sh().halfDown(50, 30, 14, -18).rect(34, 28, 32, 5))
		c.fill(hex("#ef3b3b"), sh().halfDown(50, 29, 12, -15))
		cup := func(e float64) *shape { return sh().poly(18-e, 38-e, 82+e, 38-e, 72+e, 94+e, 28-e, 94+e) }
		two(c, cup, white, hex("#8a939e"), 2.5)
		c.fill(hex("#8a939e"), sh().rrect(14, 34, 72, 8, 3))
		c.fill(pinkC, sh().rect(24, 54, 52, 22))
		c.fill(hex("#d6343f"), sh().circle(50, 65, 7))
		c.fill(greenC, sh().poly(48, 58, 52, 52, 56, 58))
	},
	"safety-whistle": func(c *cv) {
		w := func(e float64) *shape {
			return sh().circle(40, 58, 28+e).rrect(40, 30-e, 54+e, 22+2*e, 6)
		}
		two(c, w, hex("#ff8a1f"), hex("#b3550a"), 2.5)
		c.fill(hex("#b3550a"), sh().circle(40, 58, 9).rect(84, 36, 6, 10))
		c.fill(alpha(white, 0.5), sh().ellipseRot(30, 46, 6, 10, 0.6))
		c.fill(hex("#2f6fd6"), sh().ring(14, 30, 8, 4))
	},
	"stonks-paper": func(c *cv) {
		paper(c, 12, 8, 62, 84)
		c.fill(lineC, sh().rect(20, 26, 40, 3).rect(20, 36, 34, 3))
		c.fill(hex("#2e8b3a"), sh().polyline(10, 24, 82, 44, 62, 56, 70, 82, 38))
		c.fill(hex("#2e8b3a"), sh().poly(66, 30, 94, 22, 88, 50))
		c.fill(hex("#43b649"), sh().polyline(6, 24, 82, 44, 62, 56, 70, 80, 40))
	},
	"okayest-boss": func(c *cv) {
		c.fill(hex("#a8b0ba"), sh().quad(4, 40, 22, 34, 12, 42, 4).quad(4, 58, 22, 52, 12, 60, 4))
		c.fill(hex("#8a939e"), sh().ring(80, 56, 12, 9))
		c.fill(white, sh().ring(80, 56, 12, 5))
		c.fill(hex("#8a939e"), sh().rrect(10, 26, 66, 68, 10))
		c.fill(white, sh().rrect(12, 28, 62, 64, 9))
		c.text(43, 68, 30, hex("#2f6fd6"), "OK", alignCenter, true)
		c.fill(hex("#e8394d"), sh().line(22, 80, 64, 80, 3.5))
	},
}

func quillEmoji(c *cv) {
	r := func(s *shape) *shape { return xf(s, 52, 46, 1, math.Pi/4) }
	c.fill(hex("#0b5554"), r(sh().blob(0, -46, 15, -30, 18, -4, 10, 22, 0, 34, -10, 22, -18, -4, -15, -30)))
	c.fill(hex("#2bb3a8"), r(sh().blob(0, -42, 12, -28, 14, -4, 8, 18, 0, 28, -8, 18, -14, -4, -12, -28)))
	c.fill(hex("#8fe0d6"), r(sh().blob(-2, -36, -10, -24, -12, -4, -7, 14, -1, 18)))
	c.fill(hex("#0b5554"), r(sh().line(0, -40, 0, 40, 3.5)))
	c.fill(hex("#1d2b36"), r(sh().poly(-3, 36, 3, 36, 0, 52)))
	c.fill(hex("#1d2b36"), sh().ellipse(22, 90, 12, 4))
}

func forklift(c *cv) {
	y := hex("#ffc61a")
	yo := hex("#b88a00")
	c.fill(outC, sh().rect(70, 10, 5, 70).rect(70, 74, 28, 5))
	body := func(e float64) *shape {
		return sh().rrect(8-e, 46-e, 60+2*e, 30+2*e, 6+e).polyline(5+2*e, 20, 46, 24, 16, 54, 16, 62, 46)
	}
	two(c, body, y, yo, 2.5)
	c.fill(hex("#bfe3ff"), sh().poly(26, 44, 29, 21, 52, 21, 58, 44))
	c.fill(hex("#2b2f36"), sh().circle(22, 80, 12).circle(56, 80, 12))
	c.fill(hex("#c3cad2"), sh().circle(22, 80, 5).circle(56, 80, 5))
	c.fill(hex("#2b2f36"), sh().rect(10, 58, 12, 4))
	// Big Linda's bow
	c.fill(hex("#e8394d"), sh().poly(36, 8, 26, 2, 26, 14).poly(36, 8, 46, 2, 46, 14).circle(36, 8, 3.5))
}
