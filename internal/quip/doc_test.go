package quip

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestDocument(t *testing.T) {
	t.Run("QuipReadLoad", testQuipReadLoad)
	t.Run("QuipApplyChanges", testQuipApplyChanges)
	t.Run("QuipControls", testQuipControls)
	t.Run("QuipParseRTMLTooDeep", testQuipParseRTMLTooDeep)
	t.Run("QuipWalkRTMLLinear", testQuipWalkRTMLLinear)
	t.Run("QuipUnmarshalBudget", testQuipUnmarshalBudget)
	t.Run("QuipUnmarshalRefusesMalformed", testQuipUnmarshalRefusesMalformed)
	t.Run("QuipMarshalWritesSetZeros", testQuipMarshalWritesSetZeros)
	t.Run("QuipBase64", testQuipBase64)
	t.Run("QuipValidUTF8", testQuipValidUTF8)
	t.Run("QuipSectionIDs", testQuipSectionIDs)
	t.Run("QuipOrderHelpers", testQuipOrderHelpers)
	t.Run("QuipCompactRefusesBadMarks", testQuipCompactRefusesBadMarks)
}

func textSection(id string, seq int64, pos, rtml string) Section {
	return Section{ID: Ptr(id), Sequence: Ptr(seq), Position: Ptr(pos), PositionPath: Ptr(pos), Type: Ptr(TypeText),
		Content: &Content{Text: &ContentText{Text: Ptr(rtml)}}}
}

func loadAnswer(secs ...Section) *LoadWrapper {
	return &LoadWrapper{Response: &LoadResponse{Success: Ptr(true), Objects: &Payload{
		Threads:   []Thread{{ID: Ptr("TH"), Sequence: Ptr(int64(5000)), DocumentID: Ptr("DOCx")}},
		Documents: []Document{{ID: Ptr("DOCx"), Sequence: Ptr(int64(5000)), ThreadID: Ptr("TH"), MaxSectionSequence: Ptr(int64(5000))}},
		Sections:  secs,
	}, Indexes: []Index{{Name: Ptr("Section/DOCx"), Entries: []IndexEntry{{ObjectID: Ptr("b"), SortValue: Ptr("aab")}, {ObjectID: Ptr("a"), SortValue: Ptr("aaa")}}}}}}
}

func ids(secs []*Section) string {
	var out []string
	for _, s := range secs {
		out = append(out, *s.ID)
	}
	return strings.Join(out, ",")
}

func testQuipReadLoad(t *testing.T) {
	d, err := ReadLoad("TH", loadAnswer(textSection("b", 2000, "zzz", "two"), textSection("a", 1000, "zzy", "one")))
	if err != nil {
		t.Fatal(err)
	}
	// the index orders them, not their own positions
	if got := ids(d.Sections()); got != "a,b" {
		t.Errorf("order %s", got)
	}
	r := d.FetchRequest()
	want := &FetchRequest{Requests: []FetchThread{{ThreadID: Ptr("TH"), ClientThreadSequence: Ptr(int64(5000)), ClientMaxSectionSequence: Ptr(int64(5000))}}}
	if !reflect.DeepEqual(r, want) {
		t.Errorf("FetchRequest %+v", r)
	}
	// preserialized sections count too
	w := loadAnswer()
	w.Preserialized = &Preserialized{Items: []PreserializedItem{{IDType: Ptr(IDTypeSection), Values: []Raw{Marshal(Ptr(textSection("a", 1000, "aaa", "one")))}},
		{IDType: Ptr(int32(79)), Values: []Raw{{0xff}}}}}
	if d, err := ReadLoad("TH", w); err != nil || ids(d.Sections()) != "a" {
		t.Errorf("preserialized: %v", err)
	}
	for name, c := range map[string]struct {
		w    *LoadWrapper
		auth bool
	}{
		"error string": {&LoadWrapper{Error: Ptr("Not authorized")}, false},
		"auth":         {&LoadWrapper{Response: &LoadResponse{Failures: []Failure{{Reason: Ptr(FailAuth)}}}}, true},
		"not found":    {&LoadWrapper{Response: &LoadResponse{Failures: []Failure{{Reason: Ptr(FailNotFound)}}}}, false},
		"other thread": {loadAnswer(), false},
	} {
		thread := "TH"
		if name == "other thread" {
			thread = "ELSE"
		}
		_, err := ReadLoad(thread, c.w)
		var le *LoadError
		if !errors.As(err, &le) || le.Auth() != c.auth {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ReadLoad("TH", &LoadWrapper{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("no response: %v", err)
	}
}

func testQuipApplyChanges(t *testing.T) {
	d, err := ReadLoad("TH", loadAnswer(textSection("a", 1000, "aaa", "one"), textSection("b", 2000, "aab", "two")))
	if err != nil {
		t.Fatal(err)
	}
	changes := func(c *Changes) *FetchResponse { return &FetchResponse{Changes: c} }
	// an older update is dropped, the same sequence applies, a newer one replaces
	old := textSection("a", 500, "aaa", "stale")
	same := textSection("b", 2000, "aab", "two again")
	newer := textSection("c", 6000, "aac", "three")
	changed, reload := d.Apply(changes(&Changes{Data: &Payload{
		Documents: []Document{{ID: Ptr("DOCx"), Sequence: Ptr(int64(6000)), MaxSectionSequence: Ptr(int64(6000))}},
		Sections:  []Section{old, same, newer},
	}, Indexes: []IndexChange{{IndexID: Ptr("Section/DOCx"), ChangedEntries: []ChangedEntry{{ID: Ptr("c"), SortValue: Ptr("aac")}}}}}))
	if reload || strings.Join(changed, ",") != "b,c" {
		t.Errorf("changed %v reload %v", changed, reload)
	}
	if SectionRTML(d.Section("a")) != "one" || SectionRTML(d.Section("b")) != "two again" || ids(d.Sections()) != "a,b,c" {
		t.Errorf("after: %q %q %s", SectionRTML(d.Section("a")), SectionRTML(d.Section("b")), ids(d.Sections()))
	}
	if *d.FetchRequest().Requests[0].ClientMaxSectionSequence != 6000 {
		t.Error("the document's max_section_sequence didn't move")
	}
	// a deletion and a rename (temp_ids)
	del := textSection("b", 7000, "aab", "two")
	del.Deleted = Ptr(true)
	d.Apply(changes(&Changes{TempIDs: []TempID{{TempID: Ptr("c"), RealID: Ptr("C1")}}, Data: &Payload{Sections: []Section{del}},
		Indexes: []IndexChange{{IndexID: Ptr("Section/DOCx"), ChangedEntries: []ChangedEntry{{ID: Ptr("b"), Remove: Ptr(true)}}}}}))
	if ids(d.Sections()) != "a,C1" || d.Section("b") == nil || !*d.Section("b").Deleted || d.Section("c") != nil {
		t.Errorf("after delete and rename: %s", ids(d.Sections()))
	}
	// the server says reload: nothing applies
	for name, c := range map[string]*Changes{
		"backlog reload": {Data: &Payload{BacklogReloadModelData: Ptr(true), Sections: []Section{textSection("a", 9000, "aaa", "x")}}},
		"index reload":   {Indexes: []IndexChange{{IndexID: Ptr("Section/DOCx"), Reload: Ptr(true)}}, Data: &Payload{Sections: []Section{textSection("a", 9000, "aaa", "x")}}},
	} {
		if _, reload := d.Apply(changes(c)); !reload || SectionRTML(d.Section("a")) != "one" {
			t.Errorf("%s: reload %v, a = %q", name, reload, SectionRTML(d.Section("a")))
		}
	}
	// a section of another document is not this one's
	other := textSection("z", 9000, "aaz", "elsewhere")
	other.DocumentID = Ptr("OTHER")
	if changed, _ := d.Apply(changes(&Changes{Data: &Payload{Sections: []Section{other}}})); len(changed) != 0 || d.Section("z") != nil {
		t.Error("took another document's section")
	}
	if changed, reload := d.Apply(&FetchResponse{}); changed != nil || reload {
		t.Error("an empty answer changed something")
	}
}

func testQuipControls(t *testing.T) {
	rtml := `Hi <control id="c1"></control>, <annotation id="a1"><b>x</b><control data-id="c2" id="no"></control></annotation> <control id=c3></control>`
	if got := strings.Join(ControlIDs(rtml), ","); got != "c1,c2,c3" {
		t.Errorf("ControlIDs = %s", got)
	}
	if got := strings.Join(AnnotationIDs(rtml), ","); got != "a1" {
		t.Errorf("AnnotationIDs = %s", got)
	}
	ctl := func(c *Content) *Section { return &Section{SectionClass: Ptr(ClassControl), Content: c} }
	for want, s := range map[[2]any]*Section{
		{ControlUser, "U0123"}:     ctl(&Content{SlackUser: &SlackUser{SlackUserID: Ptr("su:U0123")}}),
		{ControlUser, "S0123"}:     ctl(&Content{SlackUser: &SlackUser{SlackUserID: Ptr("su:S0123")}}),
		{ControlChannel, "C0123"}:  ctl(&Content{SlackChannel: &SlackChannel{SlackChannelID: Ptr("sc:C0123")}}),
		{ControlEmoji, "smile"}:    ctl(&Content{SlackEmoji: &SlackEmoji{SlackEmojiID: Ptr("se:smile/E0123")}}),
		{ControlEmoji, "named"}:    ctl(&Content{SlackEmoji: &SlackEmoji{EmojiName: Ptr("named"), SlackEmojiID: Ptr("se:x/E1")}}),
		{ControlBroadcast, "here"}: ctl(&Content{SlackBroadcast: &SlackBroadcast{Range: Ptr("here")}}),
		{ControlDate, ""}:          ctl(&Content{SlackDate: &SlackDate{UTCDateMs: Ptr(int64(1))}}),
		{ControlNone, ""}:          {Content: &Content{SlackUser: &SlackUser{SlackUserID: Ptr("su:U1")}}}, // not a control section
	} {
		if k, id := Control(s); k != want[0] || id != want[1] {
			t.Errorf("Control = %v %q, want %v %q", k, id, want[0], want[1])
		}
	}
	d, _ := ReadLoad("TH", loadAnswer(textSection("a", 1000, "aaa", `x <control id="c1"></control><control id="gone"></control>`),
		Section{ID: Ptr("c1"), Sequence: Ptr(int64(1000)), SectionClass: Ptr(ClassControl), Content: &Content{SlackBroadcast: &SlackBroadcast{Range: Ptr("here")}}}))
	if cs := d.Controls(d.Section("a")); len(cs) != 1 || *cs[0].ID != "c1" {
		t.Errorf("Controls = %v", cs)
	}
}

// A fragment deeper than Clack's HTML parser goes (512 open elements) is
// a parse Slack's doesn't make: ParseRTML says so and keeps the text.
// It read such a section as empty (the review of B1), and a save made
// from that would have blanked it.
func testQuipParseRTMLTooDeep(t *testing.T) {
	deep := strings.Repeat("<span>", 600) + "kept" + strings.Repeat("</span>", 600)
	if text, marks, ok := ParseRTML(deep); ok || text != deep || marks != nil {
		t.Errorf("600 nested tags: %d bytes of text, marks %v, ok %v; want the RTML itself, no marks, not ok", len(text), marks, ok)
	}
	// the control: 400 deep is in the parser's reach
	shallow := strings.Repeat("<span>", 400) + "kept" + strings.Repeat("</span>", 400)
	if text, _, ok := ParseRTML(shallow); !ok || text != "kept" {
		t.Errorf("400 nested tags: %q, ok %v", text, ok)
	}
}

// walkRTML is linear in the tree: a crafted section (240 marks deep, 240
// looked-through tags inside them, then many lines) cost each node a
// search of the open marks for every ancestor, and each mark its
// subtree's text again (the review of B1: minutes at a few MB). The deep
// walk takes about what a flat one over the same lines does.
func testQuipWalkRTMLLinear(t *testing.T) {
	lines := strings.Repeat("x<br>", 20000)
	walk := func(rtml string) time.Duration {
		t.Helper()
		root := rtmlRoot(rtml)
		if root == nil {
			t.Fatal("the fragment didn't parse")
		}
		best := time.Duration(math.MaxInt64)
		for i := 0; i < 3; i++ {
			c := &idCollector{}
			start := time.Now()
			if !walkRTML(root, c) {
				t.Fatal("the walk stopped")
			}
			best = min(best, time.Since(start))
		}
		return best
	}
	flat := walk("<b><span>" + lines)
	deep := walk(strings.Repeat("<b>", 240) + strings.Repeat("<span>", 240) + lines)
	if deep > 10*flat+50*time.Millisecond {
		t.Errorf("240 marks and 240 tags deep: %v, flat: %v", deep, flat)
	}
}

// An answer of empty records can't decode to gigabytes: each is a whole
// struct (an empty Section, 416 bytes, from two), so repeated fields draw
// on a budget of 24 times the answer's size (the review of B1: 16 MiB of
// empty sections came to about 3.5 GB).
func testQuipUnmarshalBudget(t *testing.T) {
	empty := bytes.Repeat([]byte{0x3a, 0x00}, 1<<19) // Payload.Sections: 512Ki empty sections in 1 MiB
	var p Payload
	if err := Unmarshal(empty, &p); !errors.Is(err, ErrMalformed) {
		t.Errorf("1 MiB of empty sections: %v, %d sections", err, len(p.Sections))
	}
	// the control: as many sections as real ones are big (an id and a
	// sequence, smaller than any section Slack sends) fit
	sec := Marshal(&Section{ID: Ptr("temp:C:ABC1234567890abcdef0123456"), Sequence: Ptr(int64(12345))})
	if len(sec) >= 128 {
		t.Fatalf("a %d-byte section needs a longer length", len(sec))
	}
	var many []byte
	for len(many) < 1<<20 {
		many = append(many, 0x3a, byte(len(sec)))
		many = append(many, sec...)
	}
	var q Payload
	if err := Unmarshal(many, &q); err != nil || len(q.Sections) < 20000 {
		t.Errorf("1 MiB of small sections: %v, %d sections", err, len(q.Sections))
	}
}

func pbVarint(n uint64) []byte {
	var w writer
	w.varint(n)
	return w.b
}

func pbKey(num, wt int) []byte { return pbVarint(uint64(num)<<3 | uint64(wt)) }

func pbBytes(num int, b []byte) []byte {
	return append(append(pbKey(num, 2), pbVarint(uint64(len(b)))...), b...)
}

func pbUint(num int, n uint64) []byte { return append(pbKey(num, 0), pbVarint(n)...) }

func testQuipUnmarshalRefusesMalformed(t *testing.T) {
	deepGroup := func(n int) []byte {
		var b []byte
		for i := 0; i < n; i++ {
			b = append(b, pbKey(900, 3)...)
		}
		for i := 0; i < n; i++ {
			b = append(b, pbKey(900, 4)...)
		}
		return b
	}
	for name, b := range map[string][]byte{
		"truncated varint":     {0x10, 0x80},
		"length past the end":  append(pbKey(1, 2), 0x64, 'a'),
		"varint of 11 bytes":   append(pbKey(2, 0), 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01),
		"tenth byte too big":   append(pbKey(2, 0), 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02),
		"string as a varint":   pbUint(1, 5),
		"message as a varint":  pbUint(12, 1),
		"group end alone":      pbKey(5, 4),
		"group ends wrong":     append(pbKey(900, 3), pbKey(901, 4)...),
		"group never ends":     pbKey(900, 3),
		"groups too deep":      deepGroup(40),
		"wire type 6":          pbKey(900, 6),
		"fixed32 cut short":    append(pbKey(900, 5), 1, 2),
		"packed number cut":    append(pbKey(2, 2), 0x02, 0x80),
		"repeated number cut":  append(pbKey(4, 2), 0x01, 0x80),
		"repeated as fixed64":  append(pbKey(4, 1), make([]byte, 8)...),
		"nested message short": pbBytes(12, pbBytes(1, []byte{0x0a, 0x05, 'a'})),
	} {
		t.Run(name, func(t *testing.T) {
			var s Section
			if err := Unmarshal(b, &s); !errors.Is(err, ErrMalformed) {
				t.Errorf("Unmarshal(%x) = %v, want ErrMalformed", b, err)
			}
		})
	}
	var s Section
	if err := Unmarshal(make([]byte, MaxMessage+1), &s); !errors.Is(err, ErrMalformed) {
		t.Errorf("an answer over MaxMessage: %v", err)
	}
	// nesting: RichTextAPI > section > block > style is fine, but a
	// message 40 deep (here: unknown groups inside a kept record's
	// message) is refused
	if err := Unmarshal(deepGroup(maxDepth-1), &s); err != nil {
		t.Errorf("groups %d deep: %v", maxDepth-1, err)
	}
}

func TestQuipUnmarshalKeepsSlacksFieldsOnly(t *testing.T) {
	// attributes: 2 checked (named), 5 cell_formatting_options (Slack's,
	// not named), 36 (not in Slack's schema), 1 indentation (named)
	b := pbBytes(16, bytes.Join([][]byte{pbUint(5, 3), pbUint(2, 1), pbUint(36, 7), pbUint(1, 2)}, nil))
	var s Section
	if err := Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	a := s.Attributes
	if a == nil || a.Checked == nil || !*a.Checked || a.Indentation == nil || *a.Indentation != 2 {
		t.Fatalf("attributes %+v", a)
	}
	if want := pbUint(5, 3); !bytes.Equal(a.Other, want) {
		t.Errorf("kept %x, want only field 5 (%x)", a.Other, want)
	}
	// written back in field order: 1, 2, then 5
	want := pbBytes(16, bytes.Join([][]byte{pbUint(1, 2), pbUint(2, 1), pbUint(5, 3)}, nil))
	if got := Marshal(&s); !bytes.Equal(got, want) {
		t.Errorf("Marshal = %x, want %x", got, want)
	}
	// Section names every field it reads; Unknown lists the others
	var u Section
	if err := Unmarshal(append(pbUint(999, 1), pbUint(300, 2)...), &u); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(u.Unknown, []int32{999, 300}) || !bytes.Equal(u.Other, pbUint(300, 2)) {
		t.Errorf("unknown %v, kept %x", u.Unknown, u.Other)
	}
}

func testQuipMarshalWritesSetZeros(t *testing.T) {
	s := Section{ID: Ptr(""), Sequence: Ptr(int64(0)), Deleted: Ptr(false), Content: &Content{}, Parents: &Parents{}}
	want := "0a00" + "1000" + "1800" + "6200" + "6a00"
	if got := hex.EncodeToString(Marshal(&s)); got != want {
		t.Errorf("Marshal = %s, want %s", got, want)
	}
	if got := Marshal(&Section{}); len(got) != 0 {
		t.Errorf("an empty section = %x", got)
	}
	if got := FieldsString(&s); got != "1,2,3,12,13" {
		t.Errorf("FieldsString = %q", got)
	}
}

func testQuipBase64(t *testing.T) {
	r := &LoadRequest{ObjectIDs: []string{"ABCdEfGhIjK"}, BulkLoads: []BulkLoad{{Type: Ptr(BulkThread), Arg0: Ptr("ABCdEfGhIjK")}}}
	// the same request's bytes from Slack's encoder (quip-wire-encode.json, "load request")
	const want = "CgtBQkNkRWZHaElqSxoPCAESC0FCQ2RFZkdoSWpL"
	if got := MarshalBase64(r); got != want {
		t.Errorf("MarshalBase64 = %s, want %s", got, want)
	}
	var back LoadRequest
	if err := UnmarshalBase64(want, &back); err != nil || !reflect.DeepEqual(&back, r) {
		t.Errorf("UnmarshalBase64 = %+v, %v", back, err)
	}
	if err := UnmarshalBase64("not base64!", &back); !errors.Is(err, ErrMalformed) {
		t.Errorf("bad base64: %v", err)
	}
}

func testQuipValidUTF8(t *testing.T) {
	ok := &DocumentData{Sections: []Section{{ID: Ptr("a"), Content: &Content{Text: &ContentText{Text: Ptr("café")}}}}}
	if !ValidUTF8(ok) {
		t.Error("valid text refused")
	}
	bad := &DocumentData{Sections: []Section{{Content: &Content{Text: &ContentText{Text: Ptr("a\xffb")}}}}}
	if ValidUTF8(bad) {
		t.Error("invalid UTF-8 in a nested string passed")
	}
	if !ValidUTF8(&Section{Status: Raw{0xff}}) {
		t.Error("bytes are not text")
	}
}

func testQuipSectionIDs(t *testing.T) {
	re := regexp.MustCompile(`^temp:C:XyZ[0-9a-f]{25}$`)
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id := NewSectionID("XyZ")
		if !re.MatchString(id) || !IsNewSectionID(id, "XyZ") || seen[id] {
			t.Fatalf("NewSectionID = %q (seen %v)", id, seen[id])
		}
		seen[id] = true
	}
	const hex25 = "0123456789abcdef012345678"
	if !IsNewSectionID("temp:C:XyZ"+hex25, "XyZ") {
		t.Errorf("IsNewSectionID refused temp:C:XyZ%s", hex25)
	}
	for _, id := range []string{"temp:C:XyZ" + hex25[:24], "temp:C:XyZ" + hex25 + "9", "temp:C:AbC" + hex25,
		"temp:C:XyZ" + strings.ToUpper(hex25), "temp:XyZ" + hex25, "XyZ" + hex25} {
		if IsNewSectionID(id, "XyZ") {
			t.Errorf("IsNewSectionID(%q)", id)
		}
	}
	if s := SessionID(); !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(s) {
		t.Errorf("SessionID = %q", s)
	}
	if got := ShardChars(&Document{ID: Ptr("ABCdef"), ShardChars: Ptr("XyZ")}); got != "XyZ" {
		t.Errorf("ShardChars with shard_chars = %q", got)
	}
	if got := ShardChars(&Document{ID: Ptr("ABCdef")}); got != "ABC" {
		t.Errorf("ShardChars from the id = %q", got)
	}
	for in, want := range map[[2]string]string{
		{"user", "U0123"}: "su:U0123", {"user", "su:U0123"}: "su:U0123", {"user", "S0123"}: "su:S0123",
		{"channel", "C0123"}: "sc:C0123", {"file", "F0123"}: "sf:F0123",
	} {
		var got string
		switch in[0] {
		case "user":
			got = UserID(in[1])
		case "channel":
			got = ChannelID(in[1])
		case "file":
			got = FileID(in[1])
		}
		if got != want {
			t.Errorf("%s id of %q = %q, want %q", in[0], in[1], got, want)
		}
	}
	if got := EmojiID("smile", "E0123"); got != "se:smile/E0123" {
		t.Errorf("EmojiID = %q", got)
	}
	if got := SlackID("sc:C0123"); got != "C0123" {
		t.Errorf("SlackID = %q", got)
	}
}

func testQuipOrderHelpers(t *testing.T) {
	if StripTemp("aab:temp") != "aab" || StripTemp("aab") != "aab" || StripTemp("a:tempb") != "a" {
		t.Error("StripTemp")
	}
	if !IsTemp("aab:temp") || IsTemp("aab") || IsTemp("aab:tempx") {
		t.Error("IsTemp")
	}
	if got := PositionPath("aaa", "aab:temp"); got != "aaa-aab:temp" {
		t.Errorf("PositionPath = %q", got)
	}
}

func testQuipCompactRefusesBadMarks(t *testing.T) {
	for _, m := range []Mark{
		{Name: "b", Flag: true, Start: -1, End: 2},
		{Name: "b", Flag: true, Start: 2, End: 1},
		{Name: "b", Flag: true, Start: 0, End: 9},
		{Name: "b", Flag: true, Start: 2, End: 3}, // inside é
	} {
		if out, ok := CompactRTML("aé", []Mark{m}); ok {
			t.Errorf("CompactRTML took %+v: %q", m, out)
		}
	}
	if out, ok := CompactRTML("aé", []Mark{{Name: "b", Flag: true, Start: 1, End: 3}}[:0]); !ok || out != "aé" {
		t.Errorf("no marks: %q %v", out, ok)
	}
	if out, ok := CompactRTML("aéb", []Mark{{Name: "b", Flag: true, Start: 1, End: 3}}); !ok || out != "a<b>é</b>b" {
		t.Errorf("a mark on é: %q %v", out, ok)
	}
	if !strings.Contains(EscapeText("x y", false), " ") {
		t.Error("EscapeText dropped U+2028")
	}
}
