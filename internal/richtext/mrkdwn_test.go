package richtext

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
	"unsafe"

	"github.com/some-du6e/clack/internal/slack"
)

func TestText(t *testing.T) {
	t.Run("MrkdwnBoundaries", testMrkdwnBoundaries)
	t.Run("OnlyEmoji", testOnlyEmoji)
	t.Run("FindHighlighted", testFindHighlighted)
	t.Run("ListHugeOffset", testListHugeOffset)
	t.Run("ListIndentOutOfRange", testListIndentOutOfRange)
	t.Run("SafeURL", testSafeURL)
	t.Run("NeedsProxy", testNeedsProxy)
	t.Run("FitSideAndColor", testFitSideAndColor)
}

// All fixtures in this package are synthetic (Hack Club scraping policy:
// never store real message content).

type fakeRes struct{}

var (
	fakeUsers  = map[string]string{"U1": "alice", "USELF": "me", "U2": "@bob"}
	fakeChans  = map[string]string{"C1": "general"}
	fakeGroups = map[string]string{"S1": "design"}
	fakeEmoji  = map[string][2]string{
		"smile":             {"https://e.test/smile.png", "😄"},
		"wave":              {"https://e.test/wave.png", "👋"},
		"wave::skin-tone-3": {"https://e.test/wave-3.png", "👋🏼"},
		"+1":                {"https://e.test/+1.png", "👍"},
		"white_check_mark":  {"https://e.test/check.png", "✅"},
		"ça_marche":         {"https://e.test/ca.png", ""},
		"寿司":                {"https://e.test/sushi.png", ""},
		"parrot":            {"https://e.test/parrot.gif", ""},
	}
)

func (fakeRes) UserName(id string) string      { return fakeUsers[id] }
func (fakeRes) ChannelName(id string) string   { return fakeChans[id] }
func (fakeRes) UsergroupName(id string) string { return fakeGroups[id] }
func (fakeRes) SelfID() string                 { return "USELF" }
func (fakeRes) Emoji(name string) (string, string, bool) {
	e, ok := fakeEmoji[name]
	return e[0], e[1], ok
}

var R fakeRes

// span constructors
func tx(s string) Span          { return Span{Kind: Text, Text: s} }
func st(s string, x Style) Span { return Span{Kind: Text, Text: s, Style: x} }
func lk(label, url string) Span { return Span{Kind: Link, Text: label, URL: url} }
func em(name string) Span       { e := fakeEmoji[name]; return emSpan(name, e) }
func br() Span                  { return Span{Kind: Break} }
func brk(k BrKind) Span         { return Span{Kind: Break, Br: k} }
func para(ss ...Span) Block     { return Block{Kind: Paragraph, Spans: ss} }
func quote(ss ...Span) Block    { return Block{Kind: Quote, Spans: ss} }
func pre(ss ...Span) Block      { return Block{Kind: Preformatted, Spans: ss} }
func with(s Span, x Style) Span { s.Style |= x; return s }
func user(id, text string) Span { return Span{Kind: User, ID: id, Text: text, Self: id == "USELF"} }
func chn(id, text string) Span  { return Span{Kind: Channel, ID: id, Text: text} }
func grp(id, text string) Span  { return Span{Kind: Usergroup, ID: id, Text: text} }
func bcast(name string) Span    { return Span{Kind: Broadcast, ID: name, Text: "@" + name, Self: true} }
func dump(v any) string         { b, _ := json.MarshalIndent(v, "", " "); return string(b) }
func emSpan(name string, e [2]string) Span {
	t := e[1]
	if t == "" {
		t = ":" + name + ":"
	}
	return Span{Kind: Emoji, Text: t, URL: e[0], ID: name}
}

func eq(t *testing.T, name string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %s\nwant %s", name, dump(got), dump(want))
	}
}

// checkInvariants enforces documented guarantees on every produced block.
func checkInvariants(t *testing.T, name string, bs []Block) {
	t.Helper()
	var spans func(where string, ss []Span)
	spans = func(where string, ss []Span) {
		for _, s := range ss {
			if strings.Contains(s.Text, "\n") && !IsRaw(&s) {
				t.Errorf("%s: %s span %q contains a newline", name, where, s.Text)
			}
			if s.Kind == Break && s.Text != "" {
				t.Errorf("%s: %s Break with text %q", name, where, s.Text)
			}
			if s.Kind == Link && SafeURL(s.URL) == "" {
				t.Errorf("%s: %s unsafe link %q", name, where, s.URL)
			}
		}
	}
	var walk func([]Block)
	walk = func(bs []Block) {
		for _, b := range bs {
			spans("block", b.Spans)
			for _, it := range b.Items {
				spans("item", it)
			}
			for _, f := range b.Fields {
				spans("field", f)
			}
			if b.FieldShort != nil && len(b.FieldShort) != len(b.Fields) {
				t.Errorf("%s: FieldShort len %d != Fields len %d", name, len(b.FieldShort), len(b.Fields))
			}
			if b.Kind == AttachmentBlock && b.Att == nil {
				t.Errorf("%s: Attachment block without Att", name)
			}
			if b.Kind == FileBlock && b.File == nil {
				t.Errorf("%s: File block without File", name)
			}
			if b.Att != nil {
				spans("pretext", b.Att.Pretext)
				spans("title", b.Att.Title)
				spans("footer", b.Att.Footer)
				walk(b.Att.Text)
			}
			if b.Image != nil && SafeImage(b.Image.URL) == "" {
				t.Errorf("%s: unsafe image %q", name, b.Image.URL)
			}
			walk(b.Children)
		}
	}
	walk(bs)
}

func TestFromMrkdwn(t *testing.T) {
	date := FormatDate(time.Unix(1700000000, 0), "{date_num} at {time}")
	cases := []struct {
		name, in string
		want     []Block
	}{
		{"empty", "", nil},
		{"plain", "hello world", []Block{para(tx("hello world"))}},
		{"bold", "a *bold* b", []Block{para(tx("a "), st("bold", Bold), tx(" b"))}},
		{"italic", "_ital_", []Block{para(st("ital", Italic))}},
		{"strike", "~gone~", []Block{para(st("gone", Strike))}},
		{"two bolds", "*a* and *b*", []Block{para(st("a", Bold), tx(" and "), st("b", Bold))}},
		{"nested", "*bold _both_*", []Block{para(st("bold ", Bold), st("both", Bold|Italic))}},
		{"strike bold", "~*both*~", []Block{para(st("both", Bold|Strike))}},
		{"punct after", "*bold*.", []Block{para(st("bold", Bold), tx("."))}},
		{"parens", "(*bold*)", []Block{para(tx("("), st("bold", Bold), tx(")"))}},
		{"quote chars", `"_x_"`, []Block{para(tx(`"`), st("x", Italic), tx(`"`))}},
		{"intraword underscore", "snake_case_name", []Block{para(tx("snake_case_name"))}},
		{"intraword star", "2*3*4", []Block{para(tx("2*3*4"))}},
		{"space inside markers", "* not bold *", []Block{para(tx("* not bold *"))}},
		{"close needs boundary", "*bold*text", []Block{para(tx("*bold*text"))}},
		{"italic may hold underscores", "_italic_text_", []Block{para(st("italic_text", Italic))}},
		{"empty markers", "** __", []Block{para(tx("** __"))}},
		{"unmatched", "a * b", []Block{para(tx("a * b"))}},
		{"code", "`code *x*`", []Block{para(st("code *x*", Code))}},
		{"two codes", "`a` `b`", []Block{para(st("a", Code), tx(" "), st("b", Code))}},
		{"code in bold", "*`x`*", []Block{para(st("x", Code|Bold))}},
		{"link in code", "`see <https://x.test|x>`", []Block{para(st("see ", Code), with(lk("x", "https://x.test"), Code))}},
		{"code no emoji", "`:smile:`", []Block{para(st(":smile:", Code))}},
		{"lone backtick", "it`s", []Block{para(tx("it`s"))}},
		{"link label", "<https://x.test|label>", []Block{para(lk("label", "https://x.test"))}},
		{"bare link", "<https://x.test/a_b_c>", []Block{para(lk("https://x.test/a_b_c", "https://x.test/a_b_c"))}},
		{"link amp", "<https://x.test?a=1&amp;b=2|q &amp; a>", []Block{para(lk("q & a", "https://x.test?a=1&b=2"))}},
		{"mailto", "<mailto:a@b.test|a@b.test>", []Block{para(lk("a@b.test", "mailto:a@b.test"))}},
		{"mailto bare", "<mailto:a@b.test>", []Block{para(lk("a@b.test", "mailto:a@b.test"))}},
		{"unsafe link", "<javascript:alert(1)|click>", []Block{para(tx("click"))}},
		{"bold link", "*<https://x.test|link>*", []Block{para(with(lk("link", "https://x.test"), Bold))}},
		{"bold around link", "*see <https://x.test|this> now*", []Block{para(st("see ", Bold), with(lk("this", "https://x.test"), Bold), st(" now", Bold))}},
		{"user", "hi <@U1>", []Block{para(tx("hi "), user("U1", "@alice"))}},
		{"self", "<@USELF>", []Block{para(user("USELF", "@me"))}},
		{"user at-name", "<@U2>", []Block{para(user("U2", "@bob"))}},
		{"user label", "<@U9|someone>", []Block{para(user("U9", "@someone"))}},
		{"user unknown", "<@U9>", []Block{para(user("U9", "@U9"))}},
		{"channel", "<#C1>", []Block{para(chn("C1", "#general"))}},
		{"channel label", "<#C2|random>", []Block{para(chn("C2", "#random"))}},
		{"channel empty label", "<#C1|>", []Block{para(chn("C1", "#general"))}}, // the store's name, as <#C1>
		{"usergroup", "<!subteam^S1>", []Block{para(grp("S1", "@design"))}},
		{"usergroup label", "<!subteam^S2|@ops>", []Block{para(grp("S2", "@ops"))}},
		{"here", "<!here>", []Block{para(bcast("here"))}},
		{"here label", "<!here|here>", []Block{para(bcast("here"))}},
		{"channel bcast", "<!channel>", []Block{para(bcast("channel"))}},
		{"everyone", "<!everyone>", []Block{para(bcast("everyone"))}},
		{"other special", "<!foo|Foo>", []Block{para(tx("Foo"))}},
		{"date", "<!date^1700000000^{date_num} at {time}|fallback>", []Block{para(Span{Kind: Date, Text: date, ID: "1700000000"})}},
		{"date link", "<!date^1700000000^{date_num} at {time}^https://d.test|f>", []Block{para(Span{Kind: Date, Text: date, ID: "1700000000", URL: "https://d.test"})}},
		{"date bad", "<!date^nope^{date}|Fallback>", []Block{para(tx("Fallback"))}},
		{"escapes", "a &amp; b &lt;c&gt; &amp;lt;", []Block{para(tx("a & b <c> &lt;"))}},
		{"escaped not token", "&lt;@U1&gt;", []Block{para(tx("<@U1>"))}},
		{"emoji", ":smile: hi", []Block{para(em("smile"), tx(" hi"))}},
		{"emoji skin", ":wave::skin-tone-3:", []Block{para(em("wave::skin-tone-3"))}},
		{"emoji adjacent", ":smile::wave:", []Block{para(em("smile"), em("wave"))}},
		{"emoji plus", ":+1:", []Block{para(em("+1"))}},
		{"emoji underscore not italic", "_:white_check_mark: done_", []Block{para(with(em("white_check_mark"), Italic), st(" done", Italic))}},
		{"custom emoji", "hi :parrot:", []Block{para(tx("hi "), em("parrot"))}},
		{"unknown emoji", ":nope: :smile:", []Block{para(tx(":nope: "), em("smile"))}},
		{"localized emoji", "a :ça_marche: b :寿司:", []Block{para(tx("a "), em("ça_marche"), tx(" b "), em("寿司"))}},
		{"time not emoji", "at 10:30:00", []Block{para(tx("at 10:30:00"))}},
		{"lines", "line1\nline2\n\nline4", []Block{para(tx("line1"), br(), tx("line2"), br(), br(), tx("line4"))}},
		{"style per line", "*a\nb*", []Block{para(tx("*a"), br(), tx("b*"))}},
		{"quote", "&gt; quoted *b*\nnot", []Block{quote(tx("quoted "), st("b", Bold)), para(tx("not"))}},
		{"quote raw gt", "> q", []Block{quote(tx("q"))}},
		{"quote multi", "&gt; a\n&gt; b", []Block{quote(tx("a"), br(), tx("b"))}},
		{"quote rest", "x\n&gt;&gt;&gt; a\nb", []Block{para(tx("x")), quote(tx("a"), br(), tx("b"))}},
		{"gt mid-line", "a &gt; b", []Block{para(tx("a > b"))}},
		{"pre", "before\n```\ncode *x*\n<@U1> :smile:\n```\nafter", []Block{
			para(tx("before")), pre(tx("code *x*"), br(), user("U1", "@alice"), tx(" :smile:")), para(tx("after")),
		}},
		{"pre inline", "look ```a &amp; b``` ok", []Block{para(tx("look ")), pre(tx("a & b")), para(tx(" ok"))}},
		{"pre only", "```x```", []Block{pre(tx("x"))}},
		{"two pres", "```a```\n```b```", []Block{pre(tx("a")), pre(tx("b"))}},
		{"unterminated fence", "```unterminated", []Block{para(tx("```unterminated"))}},
		{"third fence literal", "```a``` b ```c", []Block{pre(tx("a")), para(tx(" b ```c"))}},
		{"unicode", "héllo *wörld* 日本", []Block{para(tx("héllo "), st("wörld", Bold), tx(" 日本"))}},
		{"unclosed token", "a <b", []Block{para(tx("a <b"))}},
		{"space token", "< not a token>", []Block{para(tx("< not a token>"))}},
	}
	for _, c := range cases {
		got := FromMrkdwn(R, c.in)
		eq(t, c.name, got, c.want)
		checkInvariants(t, c.name, got)
	}
}

// testMrkdwnBoundaries pins Slack's word-boundary rule for inline markers,
// as measured against Slack's renderer (see prefixOK in mrkdwn.go).
func testMrkdwnBoundaries(t *testing.T) {
	const u = "https://x.test"
	B, I, S, C := Bold, Italic, Strike, Code
	cases := []struct {
		name, in string
		want     []Span
	}{
		// Unicode punctuation from U+2000-U+206F / U+2E00-U+2E7F is a boundary.
		{"em dashes", "——————*static noise*——————", []Span{tx("——————"), st("static noise", B), tx("——————")}},
		{"ellipsis then space", "hmm… *happy noises*", []Span{tx("hmm… "), st("happy noises", B)}},
		{"ellipsis tight", "…*x*…", []Span{tx("…"), st("x", B), tx("…")}},
		{"en dash italic", "–_x_–", []Span{tx("–"), st("x", I), tx("–")}},
		{"em dash strike", "—~x~—", []Span{tx("—"), st("x", S), tx("—")}},
		{"em dash code", "—`x`—", []Span{tx("—"), st("x", C), tx("—")}},
		{"curly double quotes", "“*x*”", []Span{tx("“"), st("x", B), tx("”")}},
		{"curly single quotes", "‘_x_’", []Span{tx("‘"), st("x", I), tx("’")}},
		{"bullet and interrobang", "•*x*‽", []Span{tx("•"), st("x", B), tx("‽")}},
		{"two-em dash", "⸺*x*⸺", []Span{tx("⸺"), st("x", B), tx("⸺")}},
		{"zero-width space", "a\u200b*x*\u200bb", []Span{tx("a\u200b"), st("x", B), tx("\u200bb")}},
		{"nbsp", "a\u00a0*x*\u00a0b", []Span{tx("a\u00a0"), st("x", B), tx("\u00a0b")}},
		{"ideographic space", "日本\u3000*x*\u3000日本", []Span{tx("日本\u3000"), st("x", B), tx("\u3000日本")}},
		// ASCII punctuation: openers before, closers and most others after.
		{"brackets", "[*x*] {_y_}", []Span{tx("["), st("x", B), tx("] {"), st("y", I), tx("}")}},
		{"sentence punct", "*a*! *b*? *c*: *d*; *e*,", []Span{
			st("a", B), tx("! "), st("b", B), tx("? "), st("c", B), tx(": "), st("d", B), tx("; "), st("e", B), tx(","),
		}},
		{"possessive", "it's *x*'s", []Span{tx("it's "), st("x", B), tx("'s")}},
		{"slashes and dashes", "x/*y*/z *a*-*b*", []Span{tx("x/"), st("y", B), tx("/z "), st("a", B), tx("-"), st("b", B)}},
		{"apostrophe before", "'*x*'", []Span{tx("'*x*'")}},
		{"closer before", ")*x*", []Span{tx(")*x*")}},
		{"opener after", "*x*(", []Span{tx("*x*(")}},
		{"at after", "*x*@", []Span{tx("*x*@")}},
		{"backslash", "\\*x*\\", []Span{tx("\\*x*\\")}},
		{"pipe", "|_x_|", []Span{tx("|_x_|")}},
		// Escapes count as their raw text: "&amp;" ends with ';' and starts with '&'.
		{"escape before", "&amp;*x*", []Span{tx("&"), st("x", B)}},
		{"escape after", "*x*&amp;", []Span{tx("*x*&")}},
		{"escaped gt before", "a &gt;_x_", []Span{tx("a >"), st("x", I)}},
		// Letters, digits, CJK and other punctuation/symbols block formatting.
		{"mid-word", "a*b*c", []Span{tx("a*b*c")}},
		{"letter before", "a*b* c", []Span{tx("a*b* c")}},
		{"letter after", "a *b*c", []Span{tx("a *b*c")}},
		{"digit after", "*x*9", []Span{tx("*x*9")}},
		{"accented letter", "é_x_é", []Span{tx("é_x_é")}},
		{"cjk tight", "日本*x*日本", []Span{tx("日本*x*日本")}},
		{"cjk spaced", "日本 *x* 日本", []Span{tx("日本 "), st("x", B), tx(" 日本")}},
		{"cjk brackets", "「*x*」", []Span{tx("「*x*」")}},
		{"cjk full stop", "*x*。", []Span{tx("*x*。")}},
		{"fullwidth parens", "（_x_）", []Span{tx("（_x_）")}},
		{"guillemets", "«*x*»", []Span{tx("«*x*»")}},
		{"inverted question", "¿*x*?", []Span{tx("¿*x*?")}},
		{"middle dot", "·~x~·", []Span{tx("·~x~·")}},
		{"euro", "€*x*€", []Span{tx("€*x*€")}},
		{"arrow", "→*x*", []Span{tx("→*x*")}},
		{"black star", "★*x*★", []Span{tx("★*x*★")}},
		{"trademark", "*x*™", []Span{tx("*x*™")}},
		// Emoji, :emoji:, links and mentions are boundaries.
		{"emoji", "😀*x*😀", []Span{tx("😀"), st("x", B), tx("😀")}},
		{"emoji skin tone", "👍🏽_x_👍🏽", []Span{tx("👍🏽"), st("x", I), tx("👍🏽")}},
		{"emoji vs16", "❤\ufe0f*x*❤\ufe0f", []Span{tx("❤\ufe0f"), st("x", B), tx("❤\ufe0f")}},
		{"bmp emoji", "✨*x*⭐", []Span{tx("✨"), st("x", B), tx("⭐")}},
		{"emoji code", ":smile:*x*:wave:", []Span{em("smile"), st("x", B), em("wave")}},
		{"emoji inside", "*:smile:*", []Span{with(em("smile"), B)}},
		{"mentions around", "<@U1>*x*<#C1>", []Span{user("U1", "@alice"), st("x", B), chn("C1", "#general")}},
		{"links around", "<https://x.test|a>_x_<https://x.test|b>", []Span{lk("a", u), st("x", I), lk("b", u)}},
		// Content: not empty or blank, not starting/ending with its own marker;
		// bold may not have spaces on both inner sides, strike none before the closer.
		{"bold trailing inner space", "*x * y", []Span{st("x ", B), tx(" y")}},
		{"bold leading inner space", "* x*", []Span{st(" x", B)}},
		{"bold first closer wins", "*a * b*", []Span{st("a ", B), tx(" b*")}},
		{"multiplication", "2 * 3 * 4", []Span{tx("2 * 3 * 4")}},
		{"italic spaces both sides", "_ x _", []Span{st(" x ", I)}},
		{"italic blank", "_ _", []Span{tx("_ _")}},
		{"strike trailing inner space", "~x ~", []Span{tx("~x ~")}},
		{"strike leading inner space", "~ x~", []Span{st(" x", S)}},
		{"double stars", "**", []Span{tx("**")}},
		{"four stars", "****", []Span{tx("****")}},
		{"markdown bold", "**x**", []Span{tx("**x**")}},
		{"triple stars", "***x***", []Span{tx("***x***")}},
		{"star pairs", "*a**b*", []Span{tx("*a**b*")}},
		{"double underscores", "__x__ _y__", []Span{tx("__x__ _y__")}},
		{"unmatched open", "*x", []Span{tx("*x")}},
		{"unmatched close", "x*", []Span{tx("x*")}},
		{"lone markers", "a * b _ c ~ d", []Span{tx("a * b _ c ~ d")}},
		// Bold and strike stop at their next marker; italic may skip some.
		{"bold no inner star", "*a *b* c*", []Span{tx("*a "), st("b", B), tx(" c*")}},
		{"bold blocked closer", "*a*b c*", []Span{tx("*a*b c*")}},
		{"strike no inner tilde", "~a~b~", []Span{tx("~a~b~")}},
		{"italic inner underscore", "_a_b_", []Span{st("a_b", I)}},
		{"italic first closer wins", "_a_ b_", []Span{st("a", I), tx(" b_")}},
		{"italic double inner", "_a__b_", []Span{st("a__b", I)}},
		{"italic punct closer", "_a_._", []Span{st("a", I), tx("._")}},
		{"italic no closer", "_a_b_c", []Span{tx("_a_b_c")}},
		{"snake case", "snake_case_name", []Span{tx("snake_case_name")}},
		// Several on a line, nesting and overlap.
		{"all four", "*a* _b_ ~c~ `d`", []Span{st("a", B), tx(" "), st("b", I), tx(" "), st("c", S), tx(" "), st("d", C)}},
		{"adjacent with comma", "*x*,*y*", []Span{st("x", B), tx(","), st("y", B)}},
		{"bold italic", "*_x_*", []Span{st("x", B|I)}},
		{"italic bold", "_*x*_", []Span{st("x", B|I)}},
		{"strike italic", "~_x_~", []Span{st("x", I|S)}},
		{"inner italic at end", "*x _y_*", []Span{st("x ", B), st("y", B|I)}},
		{"inner italic at start", "*_x_ y*", []Span{st("x", B|I), st(" y", B)}},
		{"overlap", "*a _b* c_", []Span{st("a ", B), st("b", B|I), st(" c", I)}},
		{"italic then star", "_x_*y*", []Span{st("x", I), tx("*y*")}},
		{"bold then tilde", "*x*~y~", []Span{st("x", B), tx("~y~")}},
		{"bold then underscore", "*x*_y_", []Span{tx("*x*_y_")}},
		{"star underscore mismatch", "*_x*_", []Span{tx("*_x*_")}},
		// Code: boundary before, anything after; atomic for the markers.
		{"code letter before", "a`x`", []Span{tx("a`x`")}},
		{"code letter after", "`x`s", []Span{st("x", C), tx("s")}},
		{"code blank", "` `", []Span{tx("` `")}},
		{"code spaces kept", "` x `", []Span{st(" x ", C)}},
		{"code after code", "`a``b`", []Span{st("a", C), tx("`b`")}},
		{"code marker before", "_`x`_", []Span{st("x", C|I)}},
		{"stars in code", "`a*b` *c*", []Span{st("a*b", C), tx(" "), st("c", B)}},
		{"bold after code", "`a*b`*c*", []Span{st("a*b", C), tx("*c*")}},
		{"code after bold", "*x*`y`", []Span{st("x", B), st("y", C)}},
		{"code inside bold", "*a `b*c` d*", []Span{st("a ", B), st("b*c", B|C), st(" d", B)}},
		// Link labels are mrkdwn; URLs are not.
		{"formatted label", "<https://x.test|a *b* c>", []Span{lk("a ", u), with(lk("b", u), B), lk(" c", u)}},
		{"stars in url", "<https://x.test/a*b*c>", []Span{lk("https://x.test/a*b*c", "https://x.test/a*b*c")}},
		{"unsafe formatted label", "<javascript:x|_y_>", []Span{st("y", I)}},
		{"mention label not formatted", "<@U9|*x*>", []Span{user("U9", "@*x*")}},
	}
	for _, c := range cases {
		got := FromMrkdwn(R, c.in)
		eq(t, c.name, got, []Block{para(c.want...)})
		checkInvariants(t, c.name, got)
	}
	// Markers never pair across lines.
	eq(t, "across lines", FromMrkdwn(R, "_a\nb_ ~c\nd~"), []Block{para(tx("_a"), br(), tx("b_ ~c"), br(), tx("d~"))})
}

func testOnlyEmoji(t *testing.T) {
	cases := map[string]bool{
		":smile:":                     true,
		" :smile: :wave:\n:+1: ":      true,
		":smile::skin-tone-3:":        false, // not in the fake table
		":wave::skin-tone-3:":         true,
		":smile: hi":                  false,
		":nope:":                      false,
		"":                            false,
		"   ":                         false,
		strings.Repeat(":smile:", 23): true,
		strings.Repeat(":smile:", 24): false,
	}
	for in, want := range cases {
		if got := onlyEmoji(R, in); got != want {
			t.Errorf("onlyEmoji(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestMrkdwnFuzzish(t *testing.T) {
	// Arbitrary inputs must not panic and must keep the invariants.
	inputs := []string{"*", "_", "~", "`", "<", ">", "&", ":", "::", ":::skin-tone-2:", "<>", "<|>", "<@>", "<#>",
		"<!date^>", "<!date^1^>", "```", "``````", "````", "&gt;", "&gt;&gt;&gt;", "*_~`<:&", "\n\n\n", "a\n```\n", "<!subteam^>",
		"*a_b~c*d_e~", "_*_*_*", "😀*😀*", "\xff\xfe*x*"}
	for _, in := range inputs {
		got := FromMrkdwn(R, in)
		checkInvariants(t, fmt.Sprintf("%q", in), got)
		_ = PlainText(Doc{Blocks: got})
	}
}

func msg(t *testing.T, js string) *slack.Message {
	t.Helper()
	var m slack.Message
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatalf("bad fixture: %v\n%s", err, js)
	}
	return &m
}

// fenceShape is bs as "p[...] pre[...] q[...]", each block's text with
// its breaks as newlines.
func fenceShape(bs []Block) string {
	var parts []string
	for _, b := range bs {
		var s strings.Builder
		for _, sp := range b.Spans {
			if sp.Kind == Break {
				s.WriteString("\n")
				continue
			}
			s.WriteString(sp.Text)
		}
		k := map[BlockKind]string{Paragraph: "p", Preformatted: "pre", Quote: "q"}[b.Kind]
		if k == "" {
			k = "?"
		}
		parts = append(parts, k+"["+s.String()+"]")
	}
	return strings.Join(parts, " ")
}

// ``` blocks as Slack's formatter finds them (TSF's pre_rx, gantry-v2-
// vendors, build 031dbe6a7400): a ``` after the text's start, whitespace
// or one of _*?.,-!^;:{([%$#+=" opens one; the first ``` after it with
// the end, whitespace or one of _*?.,-!^;:})]%$#+=…" after it closes it;
// a block of only whitespace keeps its backticks, as do fences without
// those edges or without a close; a <…> token before a fence is an edge
// (TSF's placeholder ends in "-"), and only ASCII whitespace is blank.
// Karim (2026-11-18): an app's "Inspect message" modal, "Here's the raw
// JSON from that message: ```{ …".
//
// Every case's blocks are what Slack's own TSF gives (2026-11-19: module
// j+eK of gantry-v2-vendors.cb6db553e1c67977.min.js run in node,
// getTokensArray(text, "NORMAL", {jumbomoji: true,
// allow_intra_word_formatting: true}) as Mrkdwn calls it). For "own
// lines" TSF also keeps the newline before the closing fence, a
// <LINE:BREAK> just before <PRE:END>: renderPre draws it as the pre's
// last <br>, which adds no line, so the block here ends at "b".
func TestMrkdwnFences(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"after text", "Here's the raw JSON from that message: ```{\n  \"type\": \"message\",\n  \"text\": \"hi\"\n}```",
			"p[Here's the raw JSON from that message: ] pre[{\n  \"type\": \"message\",\n  \"text\": \"hi\"\n}]"},
		{"own lines", "before\n```\na\nb\n```\nafter", "p[before] pre[a\nb] p[after]"},
		{"brackets", "(```a```)", "p[(] pre[a] p[)]"},
		{"in a word", "a```b```c", "p[a```b```c]"},
		{"letter after the close", "x ```y```z", "p[x ```y```z]"},
		{"closes at the edged fence", "```a```b ```c```", "pre[a```b ```c]"},
		{"only spaces", "``` ```", "p[``` ```]"},
		{"empty", "``````", "p[``````]"},
		{"spaces, then a block", "``` ``` ```x```", "p[``` ``` ] pre[x]"},
		{"unterminated", "look: ```{ \"a\": 1", "p[look: ```{ \"a\": 1]"},
		{"two", "```a```\n```b```", "pre[a] pre[b]"},
		// a <…> token is a placeholder ending in "-" when pre_rx runs
		{"after a mention", "<@U1>```code```", "p[@alice] pre[code]"},
		{"after a link", "<https://x.example|log>```a```", "p[log] pre[a]"},
		// StringTools.trim keeps a no-break space; JS's \s has U+FEFF
		{"no-break space block", "```\u00a0```", "pre[\u00a0]"},
		{"U+FEFF edge", "a\ufeff```x```", "p[a\ufeff] pre[x]"},
	} {
		got := FromMrkdwn(R, c.in)
		if s := fenceShape(got); s != c.want {
			t.Errorf("%s: %q\n got %q\nwant %q", c.name, c.in, s, c.want)
		}
		checkInvariants(t, c.name, got)
	}
}

// refAppendRichText is appendRichText as it was before raw spans
// (2026-11-19, 0a17a3f6), the reference eachRichText must cut texts as.
func refAppendRichText(out []Span, s string, lead, first bool) []Span {
	text := func(t string) {
		if t != "" {
			out = append(out, Span{Kind: Text, Text: t})
		}
	}
	brk := func(k BrKind) { out = append(out, Span{Kind: Break, Br: k}) }
	if first {
		ws := len(s) - len(strings.TrimLeftFunc(s, unicode.IsSpace))
		for _, ln := range strings.SplitAfter(s[:ws], "\n") {
			if t, ok := strings.CutSuffix(ln, "\n"); ok {
				text(t)
				brk(BrNone)
			} else {
				text(ln)
			}
		}
		s, lead = s[ws:], false
	}
	virt := lead && strings.HasPrefix(s, "\n")
	if virt {
		s = "\n" + s
	}
	for s != "" {
		loc := richRunRe.FindStringIndex(s)
		if loc == nil {
			loc = []int{len(s), len(s)}
		}
		for k, ln := range strings.Split(s[:loc[0]], "\n") {
			if k > 0 {
				brk(BrLine)
			}
			text(ln)
		}
		if loc[0] == loc[1] {
			break
		}
		run := s[loc[0]:loc[1]]
		k := strings.Count(run, "\n")
		for j, ln := range strings.Split(run, "\n") {
			switch {
			case j == 0:
			case virt && j == 1:
			case !virt && j == k:
				brk(BrNone)
			default:
				brk(BrPara)
			}
			text(ln)
		}
		s, virt = s[loc[1]:], false
	}
	return out
}

// rawTexts are texts made of what BaseText's rules turn on: words,
// spaces, tabs, no-break spaces and newlines, in every order.
func rawTexts(n int) []string {
	parts := []string{"ab", "c", " ", "\t", " ", "\n", "\n", "\n\n", " \n", "\n ", "é"}
	x := uint64(7)
	next := func() uint64 { x ^= x << 13; x ^= x >> 7; x ^= x << 17; return x }
	out := []string{"", "\n", "\n\n", " \n \n", "a\n", "\na", "\n\na", "a\n\n", " a", "\n  \n \nb"}
	for len(out) < n {
		var b strings.Builder
		for k := int(next() % 14); k >= 0; k-- {
			b.WriteString(parts[next()%uint64(len(parts))])
		}
		out = append(out, b.String())
	}
	return out
}

// richLeadRunRe is the run a leading newline makes with the "\n" in front
// of it: what richRunRe matches at the start of "\n"+s, less that "\n".
var richLeadRunRe = regexp.MustCompile(`^(?:\n[ \t\x{00A0}]*)*\n`)

// TestRichTextPieces: eachRichText cuts every text as the old
// appendRichText did, and a raw span stands for exactly those spans;
// nextRun and runEnd find what richRunRe does.
func TestRichTextPieces(t *testing.T) {
	for _, s := range rawTexts(4000) {
		want := richRunRe.FindStringIndex(s)
		if got := nextRun(s); !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: nextRun %v, richRunRe %v", s, got, want)
		}
		if strings.HasPrefix(s, "\n") {
			if got, want := runEnd(s, 0), richLeadRunRe.FindStringIndex(s)[1]; got != want {
				t.Fatalf("%q: runEnd %d, want %d", s, got, want)
			}
		}
		for _, f := range [][2]bool{{false, false}, {true, false}, {true, true}} {
			want := refAppendRichText(nil, s, f[0], f[1])
			var got []Span
			eachRichText(s, f[0], f[1], func(x string) bool {
				if x != "" {
					got = append(got, Span{Kind: Text, Text: x})
				}
				return true
			}, func(k BrKind) bool { got = append(got, Span{Kind: Break, Br: k}); return true })
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%q lead %v first %v: %+v, want %+v", s, f[0], f[1], got, want)
			}
			raw := Span{Kind: Text, Text: s, Br: rawKind(f[0], f[1]), Style: Bold}
			for i := range want {
				if want[i].Kind != Break {
					want[i].Style = Bold
				}
			}
			if got := Expand([]Span{raw}); !reflect.DeepEqual(got, want) && !(len(got) == 0 && len(want) == 0) {
				t.Fatalf("%q raw %v: %+v, want %+v", s, raw.Br, got, want)
			}
		}
	}
}

// giantText is n one-word lines (the giant-wall fixture's shape), with a
// paragraph run every para lines when para > 0.
func giantText(n, para int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte('\n')
			if para > 0 && i%para == 0 {
				b.WriteByte('\n')
			}
		}
		fmt.Fprintf(&b, "w%dx%d", i, i%7)
	}
	return b.String()
}

func giantMessage(t *testing.T, text, field string, pre bool) *slack.Message {
	t.Helper()
	el, _ := json.Marshal(text)
	sec := "rich_text_section"
	if pre {
		sec = "rich_text_preformatted"
	}
	blocks := `[{"type":"rich_text","block_id":"g1","elements":[{"type":"` + sec + `","elements":[{"type":"text","text":` + string(el) + `}]}]}]`
	return &slack.Message{TS: "1.0", User: "U1", Text: field, Blocks: json.RawMessage(blocks)}
}

// expandedDoc is FromMessage with every element cut into spans (RawLines
// out of reach): the Doc a raw span stands for.
func expandedDoc(m *slack.Message) Doc {
	old := RawLines
	RawLines = 1 << 30
	defer func() { RawLines = old }()
	return FromMessage(R, m)
}

func expandDoc(d Doc) Doc {
	bs := append([]Block(nil), d.Blocks...)
	for i := range bs {
		bs[i].Spans = Expand(bs[i].Spans)
	}
	d.Blocks = bs
	return d
}

// TestRawSpanMessage: a text element of RawLines newlines or more is one
// span holding the message's own text (one copy of it), and it stands for
// the spans the element is cut into: the same plain text, the same
// keyword and find marks.
func TestRawSpanMessage(t *testing.T) {
	for _, c := range []struct {
		name string
		text string
		pre  bool
	}{
		{"lines", giantText(3000, 0), false},
		{"paragraphs", giantText(3000, 9), false},
		{"leading newlines", "\n\n " + giantText(1000, 0), false},
		{"pre", giantText(2000, 50), true},
	} {
		text := strings.Clone(c.text)
		m := giantMessage(t, c.text, text, c.pre)
		d := FromMessage(R, m)
		if len(d.Blocks) != 1 || len(d.Blocks[0].Spans) != 1 || !IsRaw(&d.Blocks[0].Spans[0]) {
			t.Fatalf("%s: %d blocks, spans %d: want one raw span", c.name, len(d.Blocks), len(d.Blocks[0].Spans))
		}
		if sp := &d.Blocks[0].Spans[0]; unsafe.StringData(sp.Text) != unsafe.StringData(m.Text) {
			t.Errorf("%s: the raw span's text is a second copy of the message's", c.name)
		}
		want := expandedDoc(m)
		if got := expandDoc(d); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the raw span stands for %d spans, the element is %d", c.name, len(got.Blocks[0].Spans), len(want.Blocks[0].Spans))
		}
		if got, w := PlainText(d), PlainText(want); got != w {
			t.Errorf("%s: plain text %d bytes, want %d", c.name, len(got), len(w))
		}
		for _, words := range [][]string{{"w12x5"}, {"x3"}, {" "}, {"w2999x3"}} {
			hd := FromMessage(R, m)
			HighlightDoc(hd.Blocks, words)
			hw := expandedDoc(m)
			HighlightDoc(hw.Blocks, words)
			if got := expandDoc(hd); !reflect.DeepEqual(got, hw) {
				t.Errorf("%s: keywords %q mark other runs than the element's spans get", c.name, words)
			}
			if got, w := expandDoc(FindHighlighted(d, words)), FindHighlighted(want, words); !reflect.DeepEqual(got, w) {
				t.Errorf("%s: find %q marks other runs than the element's spans get", c.name, words)
			}
		}
	}
	// under the threshold nothing changes: RawLines lines are a span a
	// line and a break between; one more is one raw span
	if d := FromMessage(R, giantMessage(t, giantText(RawLines, 0), "", false)); len(d.Blocks[0].Spans) != 2*RawLines-1 {
		t.Errorf("%d lines: %d spans, want a span a line and a break between", RawLines, len(d.Blocks[0].Spans))
	}
	if d := FromMessage(R, giantMessage(t, giantText(RawLines+1, 0), "", false)); len(d.Blocks[0].Spans) != 1 || !IsRaw(&d.Blocks[0].Spans[0]) {
		t.Errorf("%d lines: %d spans, want one raw span", RawLines+1, len(d.Blocks[0].Spans))
	}
}

// TestRawPreHighlightMidLine: a preformatted element of RawLines lines or
// more (one BrRawPre span) whose keyword, find or search match sits in the
// middle of a line is cut there, and each part after the first stays
// preformatted: laid out a line a piece, whitespace-only lines and all,
// as the element's spans are. (The parts after a cut became BrRaw, rich
// text: a newline, a line of spaces and a newline turned into a paragraph
// run, the spaces moving to the next line's start.)
func TestRawPreHighlightMidLine(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 2*RawLines; i++ {
		fmt.Fprintf(&b, "func w%d() {\n    call(a, body.x%d)\n    \n\t\n}\n", i, i)
	}
	text := b.String()
	m := giantMessage(t, text, "", true)
	if d := FromMessage(R, m); len(d.Blocks) != 1 || len(d.Blocks[0].Spans) != 1 || d.Blocks[0].Spans[0].Br != BrRawPre {
		t.Fatalf("want one BrRawPre span (blocks %d)", len(d.Blocks))
	}
	// whole words in the middle of a line ("a, |body|.x7", "func |w300|("):
	// cuts with no newline in the white space around them, which the cut
	// path takes on any code (keywords match whole words only); then a
	// word after a line's indent
	for _, words := range [][]string{{"body"}, {"body", "w300"}, {"x7"}, {"call"}} {
		hd := FromMessage(R, m)
		HighlightDoc(hd.Blocks, words)
		if len(hd.Blocks) != 1 || len(hd.Blocks[0].Spans) < 2 {
			t.Fatalf("%q: the raw span wasn't cut at its matches: the test misses the cut path", words)
		}
		for i, sp := range hd.Blocks[0].Spans {
			if IsRaw(&sp) && sp.Br != BrRawPre {
				t.Errorf("%q: part %d of the preformatted element is laid out as rich text (Br %d)", words, i, sp.Br)
				break
			}
		}
		hw := expandedDoc(m)
		HighlightDoc(hw.Blocks, words)
		if got := expandDoc(hd); !reflect.DeepEqual(got, hw) {
			n, w := 0, 0
			if len(got.Blocks) > 0 {
				n = len(got.Blocks[0].Spans)
			}
			if len(hw.Blocks) > 0 {
				w = len(hw.Blocks[0].Spans)
			}
			t.Errorf("%q: the highlighted raw span stands for %d spans, the element's highlighted spans are %d", words, n, w)
		}
		if got, w := PlainText(hd), PlainText(hw); got != w {
			t.Errorf("%q: plain text %d bytes, want %d", words, len(got), len(w))
		}
		d := FromMessage(R, m)
		if got, w := expandDoc(FindHighlighted(d, words)), FindHighlighted(expandedDoc(m), words); !reflect.DeepEqual(got, w) {
			t.Errorf("find %q marks other runs than the element's spans get", words)
		}
	}
}

// lxEU's rules: case-insensitive, whole words, not inside @mentions or
// <…>, CJK words match anywhere, longer words first, overlaps merge.
func TestLocateHighlightWords(t *testing.T) {
	cases := []struct {
		text  string
		words []string
		rich  bool
		want  []Match
	}{
		{"Deploy is done", []string{"deploy"}, false, []Match{{0, 6}}},
		{"redeploy it", []string{"deploy"}, false, nil},
		{"deploy-bot", []string{"deploy"}, false, []Match{{0, 6}}},
		{"ping @deploy now", []string{"deploy"}, false, nil},
		{"see <https://x/deploy|link>", []string{"deploy"}, false, nil},
		{"日本語のテスト", []string{"テスト"}, false, []Match{{4, 3}}},
		{"it’s ok", []string{"it's"}, false, []Match{{0, 4}}},
		{"go golang", []string{"go", "golang"}, false, []Match{{0, 2}, {3, 6}}},
		{"x", []string{" ", ""}, false, nil},
	}
	for _, c := range cases {
		got := LocateHighlightWords(c.text, c.words, c.rich)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q %q: %v, want %v", c.text, c.words, got, c.want)
		}
	}
}

func TestHighlightDocSplitsSpans(t *testing.T) {
	bs := []Block{{Kind: Paragraph, Spans: []Span{
		{Kind: Text, Text: "the "}, {Kind: Text, Text: "Release train", Style: Bold}, {Kind: User, Text: "@release", ID: "U1"}, {Kind: Text, Text: " release"},
	}}}
	HighlightDoc(bs, []string{"release"})
	var got []string
	for _, sp := range bs[0].Spans {
		if sp.Style&Highlight != 0 {
			got = append(got, sp.Text)
		}
	}
	if !reflect.DeepEqual(got, []string{"Release", "release"}) {
		t.Fatalf("highlighted %q in %+v", got, bs[0].Spans)
	}
	if bs[0].Spans[1].Style&Bold == 0 || bs[0].Spans[2].Text != " train" || bs[0].Spans[2].Style&Bold == 0 {
		t.Fatalf("split lost styles: %+v", bs[0].Spans)
	}
}

// Find in thread marks every occurrence of the query in a message's rich
// text (substringMatch): inside words, inside @mention text and overlapping
// ones merged, case-insensitively, over a keyword highlight; the blocks
// handed in stay as they were.
func testFindHighlighted(t *testing.T) {
	doc := Doc{Blocks: []Block{
		{Kind: Paragraph, Spans: []Span{{Kind: Text, Text: "Docs are ready, "}, {Kind: User, ID: "U1", Text: "@ada"}, {Kind: Text, Text: " READ it", Style: Highlight}}},
		{Kind: List, Items: [][]Span{{{Kind: Text, Text: "aaa"}}}},
		{Kind: Header, Spans: []Span{{Kind: Text, Text: "read me"}}},
	}}
	before := append([]Span(nil), doc.Blocks[0].Spans...)
	got := FindHighlighted(doc, []string{"rea"})
	var marked []string
	for _, sp := range got.Blocks[0].Spans {
		if sp.Style&FindHighlight != 0 {
			marked = append(marked, sp.Text)
		}
	}
	if want := []string{"rea", "REA"}; !reflect.DeepEqual(marked, want) {
		t.Errorf("marked runs %q, want %q (spans %+v)", marked, want, got.Blocks[0].Spans)
	}
	for _, sp := range got.Blocks[0].Spans {
		if sp.Text == "REA" && sp.Style&Highlight == 0 {
			t.Error("the keyword highlight under the match was dropped")
		}
	}
	if !reflect.DeepEqual(doc.Blocks[0].Spans, before) {
		t.Errorf("the original spans changed: %+v", doc.Blocks[0].Spans)
	}
	// overlapping occurrences ("aa" twice in "aaa") are one run
	ls := FindHighlighted(doc, []string{"aa"}).Blocks[1].Items[0]
	if len(ls) != 1 || ls[0].Text != "aaa" || ls[0].Style&FindHighlight == 0 {
		t.Errorf("list item %+v, want one marked run \"aaa\"", ls)
	}
	// a header isn't BaseRichText: no marks
	for _, sp := range got.Blocks[2].Spans {
		if sp.Style&FindHighlight != 0 {
			t.Errorf("header span %q marked", sp.Text)
		}
	}
	if d := FindHighlighted(doc, []string{" "}); &d.Blocks[0] != &doc.Blocks[0] {
		t.Error("a blank query copied the blocks")
	}
}

// listMsg is a message whose one block is a rich_text_list of style at
// indent and offset (JSON numbers as a sender wrote them), its items "x"
// and "y".
func listMsg(style, indent, offset string) string {
	item := func(s string) string {
		return `{"type":"rich_text_section","elements":[{"type":"text","text":"` + s + `"}]}`
	}
	return `{"ts":"1.0","text":"t","blocks":[{"type":"rich_text","elements":[{"type":"rich_text_list","style":"` + style +
		`","indent":` + indent + `,"offset":` + offset + `,"elements":[` + item("x") + `,` + item("y") + `]}]}]}`
}

// bounded runs f and fails t if it panics or is still running after d.
func bounded(t *testing.T, what string, d time.Duration, f func()) {
	t.Helper()
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		f()
	}()
	select {
	case p := <-done:
		if p != nil {
			t.Errorf("%s panicked: %v", what, p)
		}
	case <-time.After(d):
		t.Errorf("%s still running after %v", what, d)
	}
}

// testListHugeOffset (the review of bkc-128): a sender's ordered list at
// indent 2 (lower-roman) with a huge offset crashed Clack when its toast
// was written (convertNumberToRomanNumeral's "m" per thousand:
// strings.Repeat past makeslice), and an offset of 1e9 asked for a
// megabyte of "m" per item. Slack draws the list with counter-reset
// "list-2 {offset}", which Chromium keeps in 32 bits, and lower-roman
// falls back to decimal above 3999; a negative offset sets no counter
// (the count starts at 1). The toast's text and the plain text count the
// same way, in bounded time and size.
func testListHugeOffset(t *testing.T) {
	for _, c := range []struct{ offset, toast, plain string }{
		{"3997", "mmmcmxcviii. x.\nmmmcmxcix. y.", "3998. x\n3999. y"},
		{"3998", "mmmcmxcix. x.\n4000. y.", "3999. x\n4000. y"},
		{"999999999", "1000000000. x.\n1000000001. y.", "1000000000. x\n1000000001. y"},
		{"4611686018427387904", "2147483647. x.\n2147483647. y.", "2147483647. x\n2147483647. y"},
		{"9223372036854775807", "2147483647. x.\n2147483647. y.", "2147483647. x\n2147483647. y"},
		{"-5", "i. x.\nii. y.", "1. x\n2. y"},
	} {
		m := msg(t, listMsg("ordered", "2", c.offset))
		var toast, plain string
		bounded(t, "offset "+c.offset, 5*time.Second, func() {
			d := FromMessage(R, m)
			toast = NotificationMessageText(R, m, nil)
			plain = PlainText(d)
		})
		if toast != c.toast || len(toast) > 64 {
			t.Errorf("offset %s: toast text %.80q, want %q", c.offset, toast, c.toast)
		}
		if trimLines(plain) != c.plain || len(plain) > 128 {
			t.Errorf("offset %s: plain text %.80q, want %q", c.offset, plain, c.plain)
		}
	}
}

// testListIndentOutOfRange: a list's indent as Slack's client takes it,
// 0 to 8. A negative one panicked in the plain text (strings.Repeat) and
// in a toast's bullet (the marker table indexed at indent%3 < 0); a huge
// one wrote four spaces per level.
func testListIndentOutOfRange(t *testing.T) {
	for _, c := range []struct{ style, indent, toast, plain string }{
		{"bullet", "-1", "• x.\n• y.", "• x\n• y"},
		{"ordered", "-4", "1. x.\n2. y.", "1. x\n2. y"},
		{"bullet", "99", "■ x.\n■ y.", strings.Repeat("    ", 8) + "• x\n" + strings.Repeat("    ", 8) + "• y"},
	} {
		m := msg(t, listMsg(c.style, c.indent, "0"))
		var toast, plain string
		var indent int
		bounded(t, c.style+" indent "+c.indent, 5*time.Second, func() {
			d := FromMessage(R, m)
			if len(d.Blocks) > 0 {
				indent = d.Blocks[0].Indent
			}
			toast = NotificationMessageText(R, m, nil)
			plain = PlainText(d)
		})
		if indent < 0 || indent > 8 {
			t.Errorf("%s indent %s: decoded as %d, want 0-8", c.style, c.indent, indent)
		}
		if toast != c.toast {
			t.Errorf("%s indent %s: toast text %q, want %q", c.style, c.indent, toast, c.toast)
		}
		if strings.TrimRight(plain, "\n") != c.plain {
			t.Errorf("%s indent %s: plain text %q, want %q", c.style, c.indent, plain, c.plain)
		}
	}
}

// trimLines is s with each line's leading and trailing space cut.
func trimLines(s string) string {
	ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := range ls {
		ls[i] = strings.TrimSpace(ls[i])
	}
	return strings.Join(ls, "\n")
}

// Slack's mrkdwn renderer trims its text first (TSF: `var Z=r.trim(H);
// if(0==Z.length)return""`), both ends, of isSpace's characters: char
// codes 9 to 13 and 32, not U+00A0. A section or context element whose
// text trims to nothing keeps its box, empty. Synthetic text.
func trimText(ss []Span) string {
	var b strings.Builder
	for _, s := range ss {
		switch s.Kind {
		case Break:
			b.WriteString("⏎")
		default:
			b.WriteString(s.Text)
		}
	}
	return b.String()
}

func TestMrkdwnTrimLikeTSF(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"\nhello", "hello"},
		{"hello\n\n", "hello"},
		{" \t\r\n\v\fhello there\n \t", "hello there"},
		{"line one\nline two\n", "line one⏎line two"},
		{"\u00a0kept\u00a0", "\u00a0kept\u00a0"}, // not isSpace
		{"\u2003em space\u2003", "\u2003em space\u2003"},
	} {
		if got := trimText(flatten(FromMrkdwn(testNames{}, c.in))); got != c.want {
			t.Errorf("mrkdwn %q renders %q, want %q", c.in, got, c.want)
		}
	}
	for _, in := range []string{"\n", " \n\t ", "\r\n\r\n"} {
		if got := FromMrkdwn(testNames{}, in); got != nil {
			t.Errorf("mrkdwn %q renders %d blocks, want none", in, len(got))
		}
	}
}

// A section and a context whose mrkdwn is only "\n": both blocks stay
// (Slack draws their boxes, empty), the actions between them too.
func TestNewlineOnlyBlocksKeptLikeSlack(t *testing.T) {
	d := FromMessage(testNames{}, msg(t, `{"ts":"1.0","text":"x","blocks":[
		{"type":"section","block_id":"s1","text":{"type":"mrkdwn","text":"\n"}},
		{"type":"actions","block_id":"a1","elements":[{"type":"button","action_id":"b1","text":{"type":"plain_text","text":"Go"}}]},
		{"type":"context","block_id":"c1","elements":[{"type":"mrkdwn","text":"\n"}]},
		{"type":"section","block_id":"s2","text":{"type":"mrkdwn","text":""}}]}`))
	var kinds []BlockKind
	var sec, ctx *Block
	for i := range d.Blocks {
		b := &d.Blocks[i]
		kinds = append(kinds, b.Kind)
		switch {
		case b.Kind == Section && sec == nil:
			sec = b
		case b.Kind == Context:
			ctx = b
		}
	}
	if sec == nil {
		t.Errorf("the section whose text is \"\\n\" was dropped (blocks %v)", kinds)
	} else if len(sec.Spans) != 0 || len(sec.Children) != 0 {
		t.Errorf("the section whose text is \"\\n\" draws %q", trimText(sec.Spans))
	}
	if ctx == nil {
		t.Errorf("the context whose text is \"\\n\" was dropped (blocks %v)", kinds)
	} else if len(ctx.Spans) != 0 {
		t.Errorf("the context whose text is \"\\n\" draws %q", trimText(ctx.Spans))
	}
}

// A legacy attachment whose text is only spaces: Slack's
// MessageAttachmentGeneric draws it when Dv89's hasFooter holds (footer,
// footer_icon or a ts make it renderable), without its fallback (a set
// text rules the fallback div out), and draws nothing when nothing else is
// set.
func TestBlankAttachmentTextLikeSlack(t *testing.T) {
	atts := func(d Doc) []*Attachment {
		var out []*Attachment
		for i := range d.Blocks {
			if b := &d.Blocks[i]; b.Kind == AttachmentBlock && b.Att != nil {
				out = append(out, b.Att)
			}
		}
		return out
	}
	for _, c := range []struct {
		name, att string
		drawn     bool
		footer    string
	}{
		{"spaces and a footer", `{"color":"#2eb67d","text":"  ","footer":"Deploybot"}`, true, "Deploybot"},
		{"spaces, a footer and a fallback", `{"color":"#2eb67d","text":" \t","footer":"Deploybot","fallback":"synthetic fallback"}`, true, "Deploybot"},
		{"spaces and a footer icon", `{"text":"  ","footer_icon":"https://example.com/icon.png"}`, true, ""},
		{"spaces and a ts", `{"text":"  ","ts":1700000000}`, true, ""},
		{"spaces alone", `{"color":"#2eb67d","text":"  "}`, false, ""},
		{"spaces and a fallback", `{"text":"  ","fallback":"synthetic fallback"}`, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := FromMessage(testNames{}, msg(t, `{"ts":"1.0","text":"","attachments":[`+c.att+`]}`))
			as := atts(d)
			if !c.drawn {
				if len(as) != 0 {
					t.Errorf("drawn (%d attachments); Slack's Dv89 finds nothing to render", len(as))
				}
				return
			}
			if len(as) != 1 {
				t.Fatalf("%d attachments, want the one Slack renders", len(as))
			}
			a := as[0]
			if got := trimText(flatten(a.Text)); got != "" {
				t.Errorf("the attachment draws the text %q; Slack draws none (no fallback while text is set)", got)
			}
			if got := trimText(a.Footer); got != c.footer {
				t.Errorf("footer %q, want %q", got, c.footer)
			}
		})
	}
}

// An element whose text formats to nothing keeps its box in a mixed
// context (Context renders a p-context_block_element for every element,
// the 16px spacing after each but the last).
func TestEmptyContextElementKeepsItsBoxLikeSlack(t *testing.T) {
	d := FromMessage(testNames{}, msg(t, `{"ts":"1.0","text":"x","blocks":[
		{"type":"context","block_id":"c1","elements":[{"type":"mrkdwn","text":" "},{"type":"mrkdwn","text":"a synthetic footnote"}]}]}`))
	var ctx *Block
	for i := range d.Blocks {
		if d.Blocks[i].Kind == Context {
			ctx = &d.Blocks[i]
		}
	}
	if ctx == nil {
		t.Fatal("no context block")
	}
	if len(ctx.Children) != 2 || len(ctx.Children[0].Spans) != 0 || trimText(ctx.Children[1].Spans) != "a synthetic footnote" {
		t.Errorf("the context's elements are %d (%+v); Slack's draws two, the first empty", len(ctx.Children), ctx.Children)
	}
}

// TestTruncateHTML holds the port to Slack's html-truncate (gantry-v2-vendors
// LvCQ): every expected value is what that module returned in node for
// the same input (/root/clack-ops/scratch/file-pillows/harness), its
// quirks included: newlines between tags count, "@" counts as "&#64;", a
// cut splits an entity, a closing tag after a self-closing one is written
// as that one again, and a URL is kept whole only when no tag follows it.
func TestTruncateHTML(t *testing.T) {
	for _, c := range []struct {
		name, in string
		n        int
		out      string
		cut      bool
	}{
		{"plain short", "hello world", 20, "hello world", false},
		{"plain long", "abcdefghijklmnopqrstuvwxyz", 10, "abcdefghij...", true},
		{"exact", "abcdefghij", 10, "abcdefghij", false},
		{"one over", "abcdefghijk", 10, "abcdefghij...", true},
		{"html short", "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>a</pre></div>\n<div><pre>b</pre></div>\n</div>\n</div>\n", 50, "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>a</pre></div>\n<div><pre>b</pre></div>\n</div>\n</div>\n", false},
		{"html cut in text", "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>xxxxxxxxxxxxxxxxxxxxxxxxxxxxxx</pre></div>\n<div><pre>yyyyyyyyyyyyyyyyyyyyyyyyyyyyyy</pre></div>\n</div>\n</div>\n", 40, "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>xxxxxxxxxxxxxxxxxxxxxxxxxxxxxx</pre></div>\n<div><pre>yyyyyyy...</pre></div></div></div>", true},
		{"html cut in span", "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre><span class=\"cm-keyword\">def</span> ffffffffffffffffffffffffffffffffffffffff(<span class=\"cm-keyword\">return</span>)</pre></div>\n</div>\n</div>\n", 20, "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre><span class=\"cm-keyword\">def</span> ffffffffffffff...</pre></div></div></div>", true},
		{"at sign", "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>user@example.com is here zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz</pre></div>\n</div>\n</div>\n", 30, "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>user&#64;example.com is here...</pre></div></div></div>", true},
		{"entities", "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>a &lt; b &amp;&amp; c &gt; d qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq</pre></div>\n</div>\n</div>\n", 25, "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>a &lt; b &amp;&amp; c &...</pre></div></div></div>", true},
		{"url text", "see https://example.com/a/b?x=1 and mail me@host.org then more text after it all", 20, "see https://example.com/a/b?x=1...", true},
		{"url early", "go https://example.com/a/b/c/d/e/f/g/h now", 10, "go https://example.com/a/b/c/d/e/f/g/h now", false},
		{"rest short", "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>aaaaaaaaaaaa</pre></div>\n</div>\n</div>\n", 10, "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>aaaaaaaa...</pre></div></div></div>", true},
		{"self closing", "<div>one<br/>two</div><p>xxxxxxxxxxxxxxxxxxxxxxxxxxxxxx</p>", 10, "<div>one<br/>two<br/><p>xxxx...</p>", true},
		{"unicode", "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>héllo wörld 日本語のテキスト日本語のテキスト日本語のテキスト日本語のテキスト 🎉🎉🎉 end</pre></div>\n</div>\n</div>\n", 30, "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>héllo wörld 日本語のテキスト日本語のテキスト...</pre></div></div></div>", true},
		{"emoji pair cut", "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>ab🎉cdeeeeeeeeeeeeeeeeeeee</pre></div>\n</div>\n</div>\n", 5, "<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n<div><pre>ab\uFFFD...</pre></div></div></div>", true},
	} {
		out, cut := TruncateHTML(c.in, c.n)
		if out != c.out || cut != c.cut {
			t.Errorf("%s: TruncateHTML(…, %d) = %q, %v; want %q, %v", c.name, c.n, out, cut, c.out, c.cut)
		}
	}
	// 600 highlighted lines: Slack's 12,800 limit, as computePreviewsForSnippet cuts them
	var lines []string
	for i := 0; i < 600; i++ {
		lines = append(lines, `<span class="cm-keyword">let</span> v`+strconv.Itoa(i)+` = <span class="cm-string">"`+strings.Repeat("abc", 3)+`"</span>; <span class="cm-comment">// line `+strconv.Itoa(i)+`</span>`)
	}
	big := cmDoc(lines...)
	if len(big) != 91679 {
		t.Fatalf("the big input is %d long, want 91679 (as in node)", len(big))
	}
	out, cut := TruncateHTML(big, SnippetDisplayMax)
	sum := sha256.Sum256([]byte(out))
	if !cut || len(out) != 55220 || hex.EncodeToString(sum[:]) != "dcb2327583bfd6c4299ba09163ee5b177799d34468175cb912bbf096aae350db" {
		t.Errorf("12,800: cut %v, %d long (want 55220), tail %q", cut, len(out), out[max(0, len(out)-160):])
	}
}

// cmDoc is Slack's server highlight around lines (each line's HTML).
func cmDoc(lines ...string) string {
	var b strings.Builder
	b.WriteString("<div class=\"CodeMirror cm-s-default CodeMirrorServer\">\n<div class=\"CodeMirror-code\">\n")
	for i, l := range lines {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("<div><pre>" + l + "</pre></div>")
	}
	b.WriteString("\n</div>\n</div>\n")
	return b.String()
}

// TestParseCodeMirror reads Slack's server highlight: one line per div of
// .CodeMirror-code, the text of its pre with the spans' classes, entities
// as their characters, the zero-width space of an empty line dropped, the
// root's theme class kept.
func TestParseCodeMirror(t *testing.T) {
	src := `<div class="CodeMirror cm-s-default CodeMirrorServer" oncopy="if(event.clipboardData){event.clipboardData.setData('text/plain',window.getSelection().toString().replace(/​/g,''));event.preventDefault();event.stopPropagation();}">
<div class="CodeMirror-code">
<div><pre><span class="cm-keyword">def</span> <span class="cm-def">fib</span>(<span class="cm-variable">n</span>):</pre></div>
<div><pre>    <span class="cm-keyword">return</span> <span class="cm-string">"a &lt; b &amp; c"</span> <span class="cm-comment"># x</span></pre></div>
<div><pre>&#8203;</pre></div>
<div><pre><span class="cm-variable cm-property">obj</span><span class="cm-string"><span class="cm-link">http://x</span></span></pre></div>
</div>
</div>
`
	cm := ParseCodeMirror(src)
	if cm == nil {
		t.Fatal("no code")
	}
	if strings.Join(cm.Root, " ") != "CodeMirror cm-s-default CodeMirrorServer" || cm.CSV {
		t.Errorf("root %q csv %v", cm.Root, cm.CSV)
	}
	if len(cm.Lines) != 4 {
		t.Fatalf("%d lines, want 4: %+v", len(cm.Lines), cm.Lines)
	}
	want := []string{`def fib(n):`, `    return "a < b & c" # x`, ``, `objhttp://x`}
	for i, w := range want {
		if got := cm.Lines[i].Plain(); got != w {
			t.Errorf("line %d %q, want %q", i+1, got, w)
		}
	}
	l0 := cm.Lines[0]
	if len(l0) != 6 || l0[0].Text != "def" || strings.Join(l0[0].Classes, "|") != "cm-keyword" || l0[1].Text != " " || len(l0[1].Classes) != 0 ||
		l0[2].Text != "fib" || l0[2].Classes[0] != "cm-def" || l0[5].Text != "):" {
		t.Errorf("line 1 runs %+v", l0)
	}
	if l3 := cm.Lines[3]; len(l3) != 2 || strings.Join(l3[0].Classes, "|") != "cm-variable cm-property" || strings.Join(l3[1].Classes, "|") != "cm-string|cm-link" {
		t.Errorf("line 4 runs %+v", l3)
	}
	if cm.Plain() != strings.Join(want, "\n") {
		t.Errorf("plain %q", cm.Plain())
	}
	// a newline straight after <pre> isn't text; whitespace between the
	// line's div and its pre isn't either
	cm = ParseCodeMirror("<div class=\"CodeMirror\"><div class=\"CodeMirror-code\"><div>\n<pre>\nx  y</pre>\n</div></div></div>")
	if cm == nil || len(cm.Lines) != 1 || cm.Lines[0].Plain() != "x  y" {
		t.Errorf("pre newline: %+v", cm)
	}
	if ParseCodeMirror("") != nil || ParseCodeMirror("plain text") != nil {
		t.Error("a non-CodeMirror string parsed")
	}
}

type expResolver struct {
	Resolver
	exp, going bool
	code       *CodeMirror
	cut        bool
	keys       []string
}

func (r *expResolver) FileExpansion(ch, ts, id string) (bool, bool) {
	r.keys = append(r.keys, ch+"/"+ts+"/"+id)
	return r.exp, r.going
}

func (r *expResolver) SnippetContent(id string) (*CodeMirror, bool, bool) {
	return r.code, r.cut, r.code != nil
}

// TestSnippetFields: a file whose mode is "snippet" is a snippet with its
// highlight, lines_more, preview_is_truncated and edit_link; an uploaded
// text file (mode "hosted") isn't; the message's expandable and the
// fetched content come from the resolver (core's store), by channel,
// message and file.
func TestSnippetFields(t *testing.T) {
	js := `{"ts":"1700000000.000100","text":"","files":[
		{"id":"F1","name":"a.py","title":"a.py","mimetype":"text/plain","filetype":"python","mode":"snippet","lines":9,"lines_more":3,
		 "preview":"a = 1","preview_highlight":"<div class=\"CodeMirror cm-s-default CodeMirrorServer\"><div class=\"CodeMirror-code\"><div><pre><span class=\"cm-variable\">a</span> = 1</pre></div></div></div>",
		 "preview_is_truncated":true,"edit_link":"https://ws.slack.com/files/U1/F1/a.py/edit","url_private":"https://files.slack.com/files-pri/T1-F1/a.py"},
		{"id":"F2","name":"notes.txt","mimetype":"text/plain","filetype":"text","mode":"hosted","preview":"hello","lines":1,
		 "url_private":"https://files.slack.com/files-pri/T1-F2/notes.txt"}]}`
	m := msg(t, js)
	r := &expResolver{Resolver: R, exp: true, code: ParseCodeMirror("<div class=\"CodeMirror\"><div class=\"CodeMirror-code\"><div><pre>x</pre></div><div><pre>y</pre></div></div></div>"), cut: true}
	d := FromMessageIn(r, m, "C1")
	if len(d.Blocks) != 2 {
		t.Fatalf("%d blocks", len(d.Blocks))
	}
	sn, txt := d.Blocks[0].File, d.Blocks[1].File
	if !sn.IsSnippet || sn.Highlight == nil || len(sn.Highlight.Lines) != 1 || sn.Highlight.Lines[0].Plain() != "a = 1" ||
		sn.LinesMore != 3 || !sn.PreviewTruncated || sn.EditLink != "https://ws.slack.com/files/U1/F1/a.py/edit" || sn.Lines != 9 {
		t.Errorf("snippet %+v", sn)
	}
	if !sn.Expanded || sn.Expanding || sn.Content == nil || len(sn.Content.Lines) != 2 || !sn.ContentTruncated {
		t.Errorf("snippet's expandable: expanded %v content %+v truncated %v", sn.Expanded, sn.Content, sn.ContentTruncated)
	}
	if len(r.keys) != 1 || r.keys[0] != "C1/1700000000.000100/F1" {
		t.Errorf("expandable keys %v", r.keys)
	}
	if txt.IsSnippet || txt.Preview != "" || txt.Highlight != nil {
		t.Errorf("a hosted text file %+v", txt)
	}
}

func TestFormatDate(t *testing.T) {
	ts := time.Date(2024, 2, 18, 6, 39, 42, 0, time.UTC)
	later := time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		f    string
		now  time.Time
		want string
	}{
		{"{date_num}", later, "2024-02-18"},
		{"{date_slash}", later, "02/18/2024"},
		{"{date_long}", later, "Sunday, February 18th"}, // within 182 days: no year (excludeYearHelper)
		{"{date_long}", later.AddDate(1, 0, 0), "Sunday, February 18th, 2024"},
		{"{date_long_full}", later, "Sunday, February 18, 2024"},
		{"{date}", later, "February 18th"},
		{"{date}", ts.AddDate(0, 0, 183), "February 18th, 2024"},
		{"{date}", ts.AddDate(0, 0, -181), "February 18th"},
		{"{date_short}", later, "Feb 18, 2024"},
		{"{time}", later, "6:39 AM"},
		{"{time_secs}", later, "6:39:42 AM"},
		{"{date_short} at {time}", later, "Feb 18, 2024 at 6:39 AM"},
		{"{date_pretty}", later, "February 18th"},
		{"{date_pretty}", later.AddDate(1, 0, 0), "February 18th, 2024"},
		{"{date_pretty} at {time}", ts.Add(2 * time.Hour), "Today at 6:39 AM"},
		{"on {date_short_pretty}", ts.Add(24 * time.Hour), "on yesterday"},
		{"{date_long_pretty}", ts.Add(-24 * time.Hour), "Tomorrow"},
		{"{day_divider_pretty}", later, "Sunday, February 18th"},
		{"{day_divider_pretty}", later.AddDate(1, 0, 0), "Sunday, February 18th, 2024"},
		{"{day_divider_pretty}", ts, "Today"},
		{"{ago}", ts.Add(30 * time.Second), "just now"},
		{"{ago}", ts.Add(time.Minute), "1 minute ago"},
		{"{ago}", ts.Add(3 * time.Hour), "3 hours ago"},
		{"{ago}", ts.Add(-48 * time.Hour), "in 2 days"},
		{"{ago}", ts.AddDate(0, 0, 65), "2 months ago"},
		{"{ago}", ts.AddDate(3, 0, 1), "3 years ago"},
		{"{unknown} x", later, "{unknown} x"},
		{"no tokens", later, "no tokens"},
		{"broken {date", later, "broken {date"},
	}
	for _, c := range cases {
		if got := formatDate(ts, c.f, c.now); got != c.want {
			t.Errorf("formatDate(%q, now=%v) = %q, want %q", c.f, c.now, got, c.want)
		}
	}
	for d, want := range map[int]string{1: "1st", 2: "2nd", 3: "3rd", 4: "4th", 11: "11th", 12: "12th", 13: "13th", 21: "21st", 22: "22nd", 23: "23rd", 31: "31st"} {
		if got := ordinal(d); got != want {
			t.Errorf("ordinal(%d) = %q, want %q", d, got, want)
		}
	}
}

func testSafeURL(t *testing.T) {
	cases := map[string]string{
		"https://a.test":      "https://a.test",
		" http://a.test ":     "http://a.test",
		"HTTPS://A.test":      "HTTPS://A.test",
		"mailto:a@b.test":     "mailto:a@b.test",
		"tel:+100":            "tel:+100",
		"slack://open":        "slack://open",
		"/relative":           "/relative",
		"#frag":               "#frag",
		"javascript:alert(1)": "",
		"JaVaScRiPt:alert(1)": "",
		"data:text/html,x":    "",
		"vbscript:x":          "",
		"file:///etc/passwd":  "",
		"plainword":           "",
		"":                    "",
	}
	for in, want := range cases {
		if got := SafeURL(in); got != want {
			t.Errorf("SafeURL(%q) = %q, want %q", in, got, want)
		}
	}
	img := map[string]string{
		"https://i.test/a.png": "https://i.test/a.png",
		"http://i.test/a.png":  "http://i.test/a.png",
		"/file?u=x":            "",
		"data:image/png;x":     "",
		"javascript:x":         "",
	}
	for in, want := range img {
		if got := SafeImage(in); got != want {
			t.Errorf("SafeImage(%q) = %q, want %q", in, got, want)
		}
	}
}

func testNeedsProxy(t *testing.T) {
	cases := map[string]bool{
		"https://files.slack.com/files-pri/T1-F1/a.png":     true,
		"https://files-edu.slack.com/files-pri/T1-F1/a.png": true,
		"https://FILES.slack.com/x":                         true,
		"https://ws.slack.com/files-pri/T1-F1/a.png":        true,
		"https://ws.slack.com/files-tmb/T1-F1/a.png":        true,
		"https://ws.slack.com/archives/C1":                  false,
		"https://emoji.slack-edge.com/T1/parrot/a.gif":      false,
		"https://a.slack-edge.com/x.png":                    false,
		"https://files.slack.com.evil.test/x":               false,
		"https://evil.test/files-pri/x":                     false,
		"not a url":                                         false,
		"":                                                  false,
	}
	for in, want := range cases {
		if got := NeedsProxy(in); got != want {
			t.Errorf("NeedsProxy(%q) = %v, want %v", in, got, want)
		}
	}
}

func testFitSideAndColor(t *testing.T) {
	type wh struct{ w, h int }
	fits := []struct {
		in   [3]int
		want wh
	}{
		{[3]int{2000, 1000, 480}, wh{480, 240}},
		{[3]int{1000, 2000, 480}, wh{240, 480}},
		{[3]int{100, 50, 480}, wh{100, 50}},
		{[3]int{0, 0, 480}, wh{0, 0}},
		{[3]int{3000, 1, 720}, wh{720, 1}},
	}
	for _, f := range fits {
		w, h := fitSide(f.in[0], f.in[1], f.in[2])
		if (wh{w, h}) != f.want {
			t.Errorf("fitSide(%v) = %d,%d want %v", f.in, w, h, f.want)
		}
	}
	colors := map[string]string{"good": "#2EB886", "warning": "#DAA038", "danger": "#A30200", "#abc": "#ABC", "3aa3e3": "#3AA3E3", "red": "", "#12345": "", "": ""}
	for in, want := range colors {
		if got := attachmentColor(in); got != want {
			t.Errorf("attachmentColor(%q) = %q, want %q", in, got, want)
		}
	}
}
