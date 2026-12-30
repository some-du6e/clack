package emoji

import (
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestEmojiBehavior(t *testing.T) {
	t.Run("CustomCopyOnWrite", testCustomCopyOnWrite)
	t.Run("Standard", testStandard)
	t.Run("StandardDataFollowsSet", testStandardDataFollowsSet)
	t.Run("NativeFollowsSet", testNativeFollowsSet)
}

func testCustomCopyOnWrite(t *testing.T) {
	var c Custom
	c.Set(map[string]string{"a": "https://e.example/a.png", "b": "alias:a"})
	snap := c.Snapshot()
	c.Put("c", "https://e.example/c.png")
	c.Remove("a")
	if len(snap) != 2 || snap["a"] == "" {
		t.Errorf("snapshot mutated: %v", snap)
	}
	if c.Len() != 2 {
		t.Errorf("len = %d", c.Len())
	}
	// Concurrent iteration of snapshots while writing must not race/crash.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				for range c.Snapshot() {
				}
			}
		}()
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				c.Put("x", "y")
				c.Remove("x")
			}
		}(i)
	}
	wg.Wait()
	if u, _, ok := c.Resolve("b", "apple"); !ok || u != "" && u == "alias:a" {
		t.Errorf("alias resolve: %q %v", u, ok)
	}
}

func testStandard(t *testing.T) {
	img, text, ok := Standard("+1::skin-tone-3")
	if !ok || img != "1f44d-1f3fc" || text == "" {
		t.Errorf("Standard = %q %q %v", img, text, ok)
	}
	if _, _, ok := Standard("definitely-not-an-emoji"); ok {
		t.Error("unknown emoji resolved")
	}
}

// Slack's getEmojiMode: Apple's set on macOS only.
func TestStyleFollowsPlatform(t *testing.T) {
	want := "google"
	if runtime.GOOS == "darwin" {
		want = "apple"
	}
	if got := Style(); got != want {
		t.Errorf("Style() on %s = %q, want %q", runtime.GOOS, got, want)
	}
	if got := URL("1f601", ""); got != CDN+want+"-medium/1f601.png" {
		t.Errorf("URL default = %q", got)
	}
	if u, ok := StandardURL("grin", "", ""); !ok || u != CDN+want+"-medium/1f601.png" {
		t.Errorf("StandardURL(grin) = %q %v", u, ok)
	}
}

// The CDN size a standard emoji loads for the device pixels it covers:
// Slack's <size>@2x for devicePixelRatio > 1, then bigger sizes, never a
// smaller image than the pixels drawn.
func TestForPixels(t *testing.T) {
	const b = "https://a.slack-edge.com/production-standard-emoji-assets/16.0/"
	med := b + "google-medium/1f601.png"
	for _, c := range []struct {
		u    string
		px   int
		want string
	}{
		{med, 0, med},
		{med, 22, med}, // 22px at 100%: medium, 1:1
		{med, 16, med}, // a smaller box keeps the URL's size, scaled down (a 16px reaction)
		{med, 28, b + "google-medium/1f601@2x.png"},  // 22px at 125% (27.5): medium@2x, 44px, like Slack
		{med, 33, b + "google-medium/1f601@2x.png"},  // 150%
		{med, 44, b + "google-medium/1f601@2x.png"},  // 200%
		{med, 45, b + "google-large/1f601@2x.png"},   // past @2x: the next size's @2x (64)
		{med, 32, b + "google-large/1f601.png"},      // 32px jumbomoji at 100%: large, 1:1, like Slack
		{med, 40, b + "google-medium/1f601@2x.png"},  // jumbomoji at 125%
		{med, 48, b + "google-large/1f601@2x.png"},   // jumbomoji at 150%: large@2x, like Slack
		{med, 64, b + "google-xlarge/1f601.png"},     // 64px exactly: xlarge 1:1
		{med, 66, b + "google-xlarge/1f601@2x.png"},  // 22px at 300%: 128
		{med, 500, b + "google-xlarge/1f601@2x.png"}, // the biggest there is
		{b + "apple-small/1f44d-1f3fd.png", 20, b + "apple-small/1f44d-1f3fd@2x.png"},
		{b + "google-large/1f601@2x.png", 32, b + "google-large/1f601.png"}, // 1x when it covers, whatever the URL said
		{b + "google-xlarge/1f601.png", 64, b + "google-xlarge/1f601.png"},
		{b + "google-medium/1f44d/base.png", 30, b + "google-medium/1f44d/base@2x.png"},
		{"https://a.slack-edge.com/production-standard-emoji-assets/17.0/apple-medium/1fae9.png", 40,
			"https://a.slack-edge.com/production-standard-emoji-assets/17.0/apple-medium/1fae9@2x.png"},
		{"https://emoji.slack-edge.com/T1/party/abc.gif", 40, "https://emoji.slack-edge.com/T1/party/abc.gif"},
		{b + "google-huge/1f601.png", 40, b + "google-huge/1f601.png"},
		{b + "sheet_google_64.png", 40, b + "sheet_google_64.png"},
	} {
		if got := ForPixels(c.u, c.px); got != c.want {
			t.Errorf("ForPixels(%q, %d) = %q, want %q", c.u, c.px, got, c.want)
		}
		if n := AssetPx(c.want); n > 0 && n < c.px && n < 128 {
			t.Errorf("ForPixels(%q, %d) loads %d px: the GPU would stretch it", c.u, c.px, n)
		}
	}
	for u, want := range map[string]int{
		b + "google-small/1f601.png": 16, b + "google-medium/1f601@2x.png": 44, b + "apple-large/1f601.png": 32,
		b + "apple-xlarge/1f601@2x.png": 128, "https://example.com/a.png": 0,
	} {
		if got := AssetPx(u); got != want {
			t.Errorf("AssetPx(%q) = %d, want %d", u, got, want)
		}
	}
}

// useSet17 switches to the 17.0 set for one test.
func useSet17(t *testing.T) {
	t.Helper()
	SetV17(true)
	t.Cleanup(func() { SetV17(false) })
}

var unicode17 = []string{"ballet_dancer", "distorted_face", "fight_cloud", "hairy_creature", "landslide", "orca", "treasure_chest", "trombone"}

// The 16.0 set (emoji_v17 off, Slack's IYuW) is the 17.0 one without the
// eight Unicode 17 emoji and without the six new toned emoji's tones; the
// 17.0 set (qU6j) has both and loads the CDN's 17.0 images.
func TestEmojiV17Sets(t *testing.T) {
	if V17() {
		t.Fatal("the 17.0 set is in use before anything asked for it")
	}
	off := StandardList()
	for _, n := range unicode17 {
		if IsStandard(n) || StandardUnicode(n) != "" {
			t.Errorf("16.0 set: %s is standard", n)
		}
		if _, _, ok := Standard(n); ok {
			t.Errorf("16.0 set: Standard(%s) resolved", n)
		}
	}
	if img, _, ok := Standard("dancers::skin-tone-3"); !ok || img != "1f46f" {
		t.Errorf("16.0 set: dancers at tone 3 = %q %v, want its untoned 1f46f", img, ok)
	}
	if img, _, _ := Standard("+1::skin-tone-3"); img != "1f44d-1f3fc" {
		t.Errorf("16.0 set: +1 at tone 3 = %q", img)
	}
	if u, _ := StandardURL("grin", "google", ""); u != CDN+"google-medium/1f601.png" || Base() != CDN || URL("1f601", "google") != u {
		t.Errorf("16.0 set: %s, base %s", u, Base())
	}

	useSet17(t)
	on := StandardList()
	if len(on) != len(off)+len(unicode17) {
		t.Errorf("17.0 set %d emoji, 16.0 set %d: want %d more", len(on), len(off), len(unicode17))
	}
	for _, n := range unicode17 {
		if !IsStandard(n) {
			t.Errorf("17.0 set: %s isn't standard", n)
		}
	}
	if img, _, ok := Standard("orca"); !ok || img != "1facd" {
		t.Errorf("17.0 set: orca = %q %v", img, ok)
	}
	if img, _, _ := Standard("dancers::skin-tone-3"); img != "1f46f-1f3fc" {
		t.Errorf("17.0 set: dancers at tone 3 = %q", img)
	}
	if u, _ := StandardURL("orca", "google", "large"); u != CDN17+"google-large/1facd.png" || Base() != CDN17 {
		t.Errorf("17.0 set: %s, base %s", u, Base())
	}
	// the 16.0 list is the 17.0 one in the same order, less the eight
	var kept []string
	for _, e := range on {
		if !slices.Contains(unicode17, e.Names[0]) {
			kept = append(kept, e.Names[0])
		}
	}
	for i, e := range off {
		if i >= len(kept) || kept[i] != e.Names[0] {
			t.Fatalf("16.0 set row %d is %s, the 17.0 order has %v", i, e.Names[0], kept[i:min(i+1, len(kept))])
		}
	}
}

// StandardData is the set in use's table: the 16.0 one drops the eight
// rows and the six emoji's "s" (their tones).
func testStandardDataFollowsSet(t *testing.T) {
	type row struct {
		Names []string          `json:"n"`
		Image string            `json:"i"`
		Skins map[string]string `json:"s"`
	}
	parse := func(b []byte) map[string]row {
		var f struct {
			Categories []string `json:"categories"`
			Emoji      []row    `json:"emoji"`
		}
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if len(f.Categories) == 0 {
			t.Error("no categories")
		}
		m := map[string]row{}
		for _, e := range f.Emoji {
			m[e.Names[0]] = e
		}
		return m
	}
	off, on := parse(StandardData()), parse(StandardDataFor(true))
	if len(on)-len(off) != len(unicode17) {
		t.Errorf("17.0 table %d rows, 16.0 %d", len(on), len(off))
	}
	for _, n := range unicode17 {
		if _, ok := off[n]; ok {
			t.Errorf("16.0 table lists %s", n)
		}
		if _, ok := on[n]; !ok {
			t.Errorf("17.0 table lacks %s", n)
		}
	}
	for n := range v17Skins {
		if len(off[n].Skins) != 0 || len(on[n].Skins) != 5 {
			t.Errorf("%s tones: 16.0 %v, 17.0 %v", n, off[n].Skins, on[n].Skins)
		}
	}
	if len(off["+1"].Skins) != 5 || off["+1"].Image != "1f44d" {
		t.Errorf("16.0 table's +1: %+v", off["+1"])
	}
}

// The picker's groups are Slack's category tables: the 17.0 table adds
// exactly the eight (v17Only came from comparing Slack's two tables) and
// moves trumpet and coin; every name but the skin tones' is a primary
// name of the set.
func TestCategoriesFollowSet(t *testing.T) {
	names := func(cs []Category) map[string]string {
		m := map[string]string{}
		for _, c := range cs {
			for _, n := range c.Names {
				m[n] = c.Name
			}
		}
		return m
	}
	off, on := CategoriesFor(false), CategoriesFor(true)
	if len(off) != 9 || len(on) != 9 || off[0].Name != "Smileys & People" || off[1].Name != "Skin Tones" {
		t.Fatalf("categories: %d and %d", len(off), len(on))
	}
	no, nn := names(off), names(on)
	var added []string
	for n := range nn {
		if _, ok := no[n]; !ok {
			added = append(added, n)
		}
	}
	slices.Sort(added)
	if strings.Join(added, " ") != strings.Join(unicode17, " ") {
		t.Errorf("the 17.0 categories add %v, want %v", added, unicode17)
	}
	objects := func(cs []Category, from, to string) string {
		for _, c := range cs {
			if c.Name == "Objects" {
				i, j := slices.Index(c.Names, from), slices.Index(c.Names, to)
				if i < 0 || j < i {
					return "?"
				}
				return strings.Join(c.Names[i:j+1], " ")
			}
		}
		return "?"
	}
	if got := objects(off, "saxophone", "violin"); got != "saxophone accordion guitar musical_keyboard trumpet violin" {
		t.Errorf("16.0 Objects: %s", got)
	}
	if got := objects(on, "saxophone", "violin"); got != "saxophone trumpet trombone accordion guitar musical_keyboard violin" {
		t.Errorf("17.0 Objects: %s", got)
	}
	if got := objects(off, "label", "yen"); got != "label moneybag coin yen" {
		t.Errorf("16.0 Objects: %s", got)
	}
	if got := objects(on, "label", "yen"); got != "label coin moneybag treasure_chest yen" {
		t.Errorf("17.0 Objects: %s", got)
	}
	for v, cs := range map[bool][]Category{false: off, true: on} {
		SetV17(v)
		for _, c := range cs {
			if c.Name == "Skin Tones" {
				continue
			}
			for _, n := range c.Names {
				if StandardUnicode(n) == "" {
					t.Errorf("V17 %v: %s (%s) isn't a standard emoji of the set", v, n, c.Name)
				}
			}
		}
	}
	SetV17(false)
	if Categories()[0].Name != off[0].Name || len(Categories()[6].Names) != len(off[6].Names) {
		t.Error("Categories isn't the 16.0 table")
	}
}

// Characters: only the set in use's emoji are found in text or typed,
// and an element's unicode of a 17.0 addition is Hidden under 16.0.
func testNativeFollowsSet(t *testing.T) {
	orca, tone := "\U0001FACD", "\U0001F46F\U0001F3FB"
	idx, _ := Native()
	if _, ok := idx[orca]; ok {
		t.Error("16.0 set: 🫍 is an emoji in text")
	}
	if _, ok := idx[tone]; ok {
		t.Error("16.0 set: toned dancers are an emoji in text")
	}
	if idx["\U0001F44D"] != "1f44d" {
		t.Error("16.0 set: 👍 isn't")
	}
	if _, _, ok := MatchUnicode([]rune(orca), 0); ok {
		t.Error("16.0 set: a typed 🫍 became an emoji")
	}
	if !Hidden("1facd") || !Hidden("1F46F-1F3FB") || !Hidden("1f9d1-1f3fd-200d-1fa70") || Hidden("1f44d") || Hidden("1f46f") || Hidden("") {
		t.Error("16.0 set: Hidden")
	}
	useSet17(t)
	idx, _ = Native()
	if idx[orca] != "1facd" || idx[tone] != "1f46f-1f3fb" {
		t.Errorf("17.0 set: 🫍 %q, toned dancers %q", idx[orca], idx[tone])
	}
	if name, end, ok := MatchUnicode([]rune(orca), 0); !ok || name != "orca" || end != 1 {
		t.Errorf("17.0 set: typed 🫍 = %q %d %v", name, end, ok)
	}
	if Hidden("1facd") {
		t.Error("17.0 set: Hidden(1facd)")
	}
	if rest, ok := TrimCDN(CDN17 + "google-medium/1facd.png"); !ok || rest != "google-medium/1facd.png" {
		t.Errorf("TrimCDN: %q %v", rest, ok)
	}
	if _, ok := TrimCDN("https://example.com/16.0/x.png"); ok {
		t.Error("TrimCDN took another host")
	}
}

func TestMatchUnicode(t *testing.T) {
	for _, c := range []struct {
		in, name string
		n        int // runes consumed; 0 = no match
	}{
		{"😀x", "grinning", 1},
		{"👍", "+1", 1},
		{"👍🏽!", "+1::skin-tone-4", 2},
		{"❤️ ", "heart", 2},
		{"❤ ", "", 0}, // text-default without VS16 stays text, like Slack
		{"©", "", 0},
		{"©️", "copyright", 2},
		{"👨‍👩‍👧‍👦", "man-woman-girl-boy", 7},
		{"🇺🇸", "us", 2},
		{"🏳️‍🌈", "rainbow-flag", 4},
		{"🏳‍🌈", "", 0}, // a bare text-default 🏳 starts no emoji
		{"1️⃣", "one", 3},
		{"a", "", 0},
		{"1", "", 0},
	} {
		name, end, ok := MatchUnicode([]rune(c.in), 0)
		if c.n == 0 {
			if ok {
				t.Errorf("%q matched %q", c.in, name)
			}
			continue
		}
		if !ok || name != c.name || end != c.n {
			t.Errorf("%q = %q, %d, %v; want %q, %d", c.in, name, end, ok, c.name, c.n)
		}
		// the name resolves back to the same emoji
		if _, txt, ok := Standard(name); !ok || txt == "" {
			t.Errorf("%q: Standard(%q) failed", c.in, name)
		}
	}
}

func TestUnicodeFromStem(t *testing.T) {
	for _, c := range []struct {
		stem string
		want string
	}{
		{"1f600", "😀"},
		{"1f44d-1f3fd", "👍🏽"},
		{"2764-fe0f", "❤️"},
		{"1f937-200d-2640-fe0f", "🤷‍♀️"},
		{"0031-fe0f-20e3", "1️⃣"},
		{"1fae8", "🫨"},
		{"", ""},
	} {
		if got := UnicodeFromStem(c.stem); got != c.want {
			t.Errorf("UnicodeFromStem(%q) = %q (%x), want %q (%x)", c.stem, got, []rune(got), c.want, []rune(c.want))
		}
	}
}
