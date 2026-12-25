package shortcut

import (
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"
)

func TestShortcuts(t *testing.T) {
	t.Run("ClickHint", testClickHint)
	t.Run("HardHintPattern", testHardHintPattern)
	t.Run("SectionsMac", testSectionsMac)
	t.Run("SectionsLinuxWindows", testSectionsLinuxWindows)
	t.Run("SectionsFlags", testSectionsFlags)
	t.Run("FilterSections", testFilterSections)
	t.Run("FormatPerOS", testFormatPerOS)
	t.Run("FormatAsWritten", testFormatAsWritten)
	t.Run("ChipsPerOS", testChipsPerOS)
	t.Run("ParsePerOS", testParsePerOS)
}

// Slack's literal modifier-click hints (boot-render getTilesTemplate,
// wrqs renderMenuPlaceholderItem, Zxh6's tab rail menu).
func testClickHint(t *testing.T) {
	for _, c := range []struct{ goos, in, want string }{
		{"darwin", "Mod+Alt", "⌘ Opt Click"},
		{"darwin", "Mod", "⌘ Click"},
		{"linux", "Mod+Alt", "Ctrl Alt Click"},
		{"windows", "Mod+Alt", "Ctrl Alt Click"},
		{"linux", "Mod", "Ctrl Click"},
		{"linux", "not a combo", "not a combo"},
	} {
		if got := ClickHintFor(c.goos, c.in); got != c.want {
			t.Errorf("ClickHintFor(%q, %q) = %q, want %q", c.goos, c.in, got, c.want)
		}
	}
}

// hardHint matches a shortcut hint written out for one platform: "Ctrl+K",
// "Cmd+Shift+S", "Ctrl Shift 1", or a macOS glyph like "⌘C" or "⇧⌘K".
var hardHint = regexp.MustCompile(`\b(Ctrl|Cmd|Command)(\+| )(Shift|Alt|Option|[A-Z0-9,./\[\]=-])|[⌘⌥⇧⌃]`)

// TestNoHardCodedHints fails when a Go string literal outside this package
// spells a shortcut for one platform. Write the combo in this package's
// syntax and show it with Format or Chips ("Mod+Shift+K"), so macOS gets
// ⇧⌘K and Windows and Linux get Ctrl+Shift+K. Comments and tests may
// say anything.
func TestNoHardCodedHints(t *testing.T) {
	formatter := map[string]bool{"IDENTFormat": true, "IDENTFormatFor": true, "IDENTChips": true, "IDENTChipsFor": true, "IDENTParse": true, "IDENTFormatAsWritten": true}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	self, _ := filepath.Abs(".")
	var bad []string
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p == self || d.Name() == "testdata" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			fs := token.NewFileSet()
			f := fs.AddFile(p, -1, len(src))
			var s scanner.Scanner
			s.Init(f, src, nil, 0)
			var prev [4]string // the last tokens, newest last
			for {
				pos, tok, lit := s.Scan()
				if tok == token.EOF {
					break
				}
				last := prev
				copy(prev[:], prev[1:])
				prev[3] = tok.String() + lit
				if tok != token.STRING || !hardHint.MatchString(lit) {
					continue
				}
				// a combo handed straight to the formatter is fine:
				// shortcut.Format("Ctrl+1") is ⌃1 / Ctrl+1
				if last[0] == "IDENTshortcut" && last[1] == "." && formatter[last[2]] && last[3] == "(" {
					continue
				}
				rel, _ := filepath.Rel(root, p)
				at := fs.Position(pos)
				bad = append(bad, rel+":"+itoa(at.Line)+": "+lit)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(bad) > 0 {
		t.Errorf("hard-coded shortcut hints (use shortcut.Format/Chips with a \"Mod+…\" combo):\n%s", strings.Join(bad, "\n"))
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// The scan's pattern catches the spellings it is for and leaves combos
// and prose alone.
func testHardHintPattern(t *testing.T) {
	for _, s := range []string{"Ctrl+C", "Ctrl+Shift+S", "Cmd+K", "Ctrl Shift 1", "⌘C", "⇧⌘K", "Ctrl+,", "%d selected. Ctrl+Enter attaches them."} {
		if !hardHint.MatchString(s) {
			t.Errorf("%q not caught", s)
		}
	}
	for _, s := range []string{"Mod+C", "Mod+Shift+S", "Alt+Up", "Ctrl+click", "delete", "L", "Esc"} {
		if hardHint.MatchString(s) {
			t.Errorf("%q caught", s)
		}
	}
}

func baseOpts(goos string) ListOpts {
	return ListOpts{GOOS: goos, KeyboardLocale: "us", TabRail: []string{"home", "dms", "activity-inbox", "later"},
		TabLabels:     map[string]string{"home": "Home", "dms": "DMs", "activity-inbox": "Activity", "later": "To-dos"},
		ActivityLabel: "Activity", ActivityTab: func(t string) bool { return t == "activity-inbox" },
		Huddles: true, CanvasAccess: true, CanvasCreate: true, UndoSend: true, PrivateForward: true,
		ActivityInbox: true, LaterTodos: true}
}

func titles(secs []Section) string {
	var t []string
	for _, s := range secs {
		t = append(t, s.Title)
	}
	return strings.Join(t, "|")
}

func find(secs []Section, title string) (Shortcut, bool) {
	for _, s := range secs {
		for _, r := range s.Shortcuts {
			if r.Title == title {
				return r, true
			}
		}
	}
	return Shortcut{}, false
}

// shortcutsData's sections and rows in the desktop app on macOS.
func testSectionsMac(t *testing.T) {
	secs := Sections(baseOpts("darwin"))
	want := "Basics|Sidebar|Navigation|Screen readers|Messaging|Mark Messages Read and Unread|Channels & Direct Messages|" +
		"All Unreads|Activity|Files and Snippets|Canvas Editing|Workspace Switching|Tab Switching|When focused on a message|Channel Sections|Huddles"
	if got := titles(secs); got != want {
		t.Errorf("sections\n%s\nwant\n%s", got, want)
	}
	check := func(title, keys string) {
		t.Helper()
		r, ok := find(secs, title)
		if !ok {
			t.Errorf("no %q", title)
			return
		}
		if got := strings.Join(r.Keys, "|"); got != keys {
			t.Errorf("%s: %s, want %s", title, got, keys)
		}
	}
	check("New message", "key_Cmd|key_N|  or  |key_Shift|key_Cmd|key_K")
	check("Jump to…", "key_Cmd|key_K|  or  |key_T")
	check("Back in history", "key_Cmd|key_[") // the ⌘← row is for other keyboards
	check("Edit last message (in empty text input)", "key_↑|  or  |key_Cmd|key_↑")
	check("Move focus to the next section", "key_F6|  or  |key_Ctrl|key_Cmd|key_→")
	check("Preferences", "key_Cmd|key_,")
	check("Mark a message as unread", "key_Option|  and click message")
	check("Toggle huddles start / stop", "key_Shift|key_Cmd|key_H")
	check("Forward", "key_F")
	check("Add / complete a to-do", "key_A")
	// the rail's first nine tabs (Ctrl+N on a Mac), the Activity tab with ⇧⌘M too
	check("DMs", "key_Ctrl|key_2")
	check("Activity", "key_Ctrl|key_3|  or  |key_Shift|key_Cmd|key_M")
	if r, _ := find(secs, "DMs"); r.Tab != "dms" {
		t.Errorf("DMs row tab %q", r.Tab)
	}
	if _, ok := find(secs, "Save / remove from Later"); ok {
		t.Error("Save / remove from Later shown with later_todos")
	}
	if r, _ := find(secs, "Jump to…"); r.Info != "Jump to another conversation by just typing its name" || r.ID != "quick_switcher" {
		t.Errorf("Jump to… %+v", r)
	}
	if n := len(secs[0].Shortcuts); secs[0].Shortcuts[n-1].Title != "Open Help" {
		t.Errorf("Basics ends with %q", secs[0].Shortcuts[n-1].Title)
	}
}

// Off macOS: keysLinux / keysWin, Cmd → Ctrl, Option → Alt, and the rows
// blocked on Windows and Linux (Preferences, the ⌘← history keys) gone.
func testSectionsLinuxWindows(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		secs := Sections(baseOpts(goos))
		r, _ := find(secs, "Back in history")
		if strings.Join(r.Keys, "|") != "key_Alt|key_←" {
			t.Errorf("%s: Back in history %v", goos, r.Keys)
		}
		if _, ok := find(secs, "Preferences"); ok {
			t.Errorf("%s: Preferences listed", goos)
		}
		r, _ = find(secs, "Jump to…")
		if strings.Join(r.Keys, "|") != "key_Ctrl|key_K|  or  |key_T" {
			t.Errorf("%s: Jump to… %v", goos, r.Keys)
		}
		r, _ = find(secs, "Activity")
		if strings.Join(r.Keys, "|") != "key_Ctrl|key_Shift|key_3|  or  |key_Shift|key_Ctrl|key_M" {
			t.Errorf("%s: the Activity tab %v", goos, r.Keys)
		}
		r, _ = find(secs, "Previous channel or DM")
		if strings.Join(r.Keys, "|") != "key_Alt|key_↑" {
			t.Errorf("%s: Previous channel or DM %v", goos, r.Keys)
		}
	}
	r, _ := find(Sections(baseOpts("windows")), "Toggle huddles start / stop")
	if strings.Join(r.Keys, "|") != "key_Ctrl|key_Shift|key_H" {
		t.Errorf("windows huddle keys %v", r.Keys)
	}
}

// The rows and sections the flags switch.
func testSectionsFlags(t *testing.T) {
	o := baseOpts("darwin")
	o.ActivityInbox, o.Huddles, o.CanvasAccess, o.LaterTodos, o.PrivateForward, o.UndoSend, o.CanvasCreate = false, false, false, false, false, false, false
	o.SubmitForward, o.UpToEdit = true, true
	o.TabRail = []string{"home", "dms"}
	secs := Sections(o)
	for _, s := range []string{"Activity", "Huddles", "Canvas Editing"} {
		if strings.Contains("|"+titles(secs)+"|", "|"+s+"|") {
			t.Errorf("%s listed", s)
		}
	}
	for title, want := range map[string]bool{"Save / remove from Later": true, "Add / complete a to-do": false, "Share": true,
		"Forward": false, "Unsend last message (in empty text input)": false, "New canvas": false, "Submit forward dialog": true} {
		if _, ok := find(secs, title); ok != want {
			t.Errorf("%q listed %v, want %v", title, ok, want)
		}
	}
	r, _ := find(secs, "Edit last message (in empty text input)")
	if strings.Join(r.Keys, "|") != "key_Cmd|key_↑" {
		t.Errorf("↑ edits: %v", r.Keys)
	}
	// no Activity tab in the rail: ⇧⌘M's own row, which runs open_activity
	r, ok := find(secs, "Activity")
	if !ok || r.ID != "open_activity" || strings.Join(r.Keys, "|") != "key_Shift|key_Cmd|key_M" {
		t.Errorf("Activity row %+v", r)
	}
}

// filterSections and countShortcuts.
func testFilterSections(t *testing.T) {
	secs := Sections(baseOpts("darwin"))
	f := FilterSections(secs, "THREAD")
	if CountShortcuts(f) == 0 {
		t.Fatal("no thread rows")
	}
	for _, s := range f {
		for _, r := range s.Shortcuts {
			if !strings.Contains(strings.ToLower(r.Title), "thread") {
				t.Errorf("%q matched thread", r.Title)
			}
		}
	}
	if len(FilterSections(secs, "zzzz")) != 0 {
		t.Error("nonsense matched")
	}
	if CountShortcuts(secs) < 100 {
		t.Errorf("%d rows", CountShortcuts(secs))
	}
}

// setGOOS formats and binds as goos for the rest of the test.
func setGOOS(t *testing.T, goos string) {
	prev := GOOS
	GOOS = goos
	t.Cleanup(func() { GOOS = prev })
}

// Format matches the labels Slack's web client writes per platform:
// "⌘C" / "Ctrl+C", "⇧⌘S" / "Ctrl+Shift+S", "⌘F" / "Ctrl+F", the
// shortcuts dialog's Option→Alt and Cmd→Ctrl swap, and ^1 for the More
// menu's tab numbers on macOS.
func testFormatPerOS(t *testing.T) {
	cases := []struct {
		combo, mac, win, linux string
	}{
		{"Mod+C", "⌘C", "Ctrl+C", "Ctrl+C"},
		{"Mod+Shift+S", "⇧⌘S", "Ctrl+Shift+S", "Ctrl+Shift+S"},
		{"Mod+F", "⌘F", "Ctrl+F", "Ctrl+F"},
		{"Mod+Shift+K", "⇧⌘K", "Ctrl+Shift+K", "Ctrl+Shift+K"},
		{"Mod+,", "⌘,", "Ctrl+,", "Ctrl+,"},
		{"Mod+.", "⌘.", "Ctrl+.", "Ctrl+."},
		{"Mod++", "⌘+", "Ctrl++", "Ctrl++"},
		{"Mod+Shift+Enter", "⇧⌘Enter", "Ctrl+Shift+Enter", "Ctrl+Shift+Enter"},
		{"Mod+Alt+Shift+C", "⌥⇧⌘C", "Ctrl+Alt+Shift+C", "Ctrl+Alt+Shift+C"},
		{"Mod+Shift+7", "⇧⌘7", "Ctrl+Shift+7", "Ctrl+Shift+7"},
		{"Ctrl+1", "⌃1", "Ctrl+1", "Ctrl+1"},
		{"Ctrl+Mod+F", "⌃⌘F", "Ctrl+F", "Ctrl+F"},
		{"Alt+Up", "⌥↑", "Alt+↑", "Alt+↑"},
		{"Alt+Shift+Down", "⌥⇧↓", "Alt+Shift+↓", "Alt+Shift+↓"},
		{"Shift+Esc", "⇧Esc", "Shift+Esc", "Shift+Esc"},
		{"Cmd+k", "⌘K", "Ctrl+K", "Ctrl+K"}, // Cmd is Mod, as in Slack's key_Cmd
		{"Esc", "Esc", "Esc", "Esc"},
		{"L", "L", "L", "L"},
		{"delete", "delete", "delete", "delete"},                         // Slack's Delete message… label
		{"Ctrl Shift 1", "Ctrl Shift 1", "Ctrl Shift 1", "Ctrl Shift 1"}, // not a combo: as given
		{"", "", "", ""},
	}
	for _, c := range cases {
		for _, os := range []struct{ goos, want string }{{"darwin", c.mac}, {"windows", c.win}, {"linux", c.linux}} {
			if got := FormatFor(os.goos, c.combo); got != os.want {
				t.Errorf("FormatFor(%s, %q) = %q, want %q", os.goos, c.combo, got, os.want)
			}
			setGOOS(t, os.goos)
			if got := Format(c.combo); got != os.want {
				t.Errorf("Format(%q) on %s = %q, want %q", c.combo, os.goos, got, os.want)
			}
		}
	}
}

// FormatAsWritten keeps the written modifier order on macOS, for
// Slack's literal "⌘⇧Enter" (the + menu's Text snippet); elsewhere it is
// Format.
func testFormatAsWritten(t *testing.T) {
	cases := []struct{ combo, mac, win string }{
		{"Mod+Shift+Enter", "⌘⇧Enter", "Ctrl+Shift+Enter"},
		{"Shift+Mod+Enter", "⇧⌘Enter", "Ctrl+Shift+Enter"},
		{"Mod+O", "⌘O", "Ctrl+O"},
		{"Mod+Alt+K", "⌘⌥K", "Ctrl+Alt+K"},
		{"Mod++", "⌘+", "Ctrl++"},
		{"Esc", "Esc", "Esc"},
		{"Ctrl Shift 1", "Ctrl Shift 1", "Ctrl Shift 1"},
	}
	for _, c := range cases {
		if got := FormatAsWrittenFor("darwin", c.combo); got != c.mac {
			t.Errorf("FormatAsWrittenFor(darwin, %q) = %q, want %q", c.combo, got, c.mac)
		}
		if got := FormatAsWrittenFor("windows", c.combo); got != c.win {
			t.Errorf("FormatAsWrittenFor(windows, %q) = %q, want %q", c.combo, got, c.win)
		}
		setGOOS(t, "darwin")
		if got := FormatAsWritten(c.combo); got != c.mac {
			t.Errorf("FormatAsWritten(%q) on darwin = %q, want %q", c.combo, got, c.mac)
		}
	}
}

// Chips follow Slack's KeyboardKeysTooltip: ⌘, Option, Shift, key on
// macOS; Ctrl, Alt, Shift, key elsewhere.
func testChipsPerOS(t *testing.T) {
	cases := []struct {
		combo      string
		mac, other []string
	}{
		{"Mod+B", []string{"⌘", "B"}, []string{"Ctrl", "B"}},
		{"Mod+Shift+X", []string{"⌘", "Shift", "X"}, []string{"Ctrl", "Shift", "X"}},
		{"Mod+Alt+Shift+C", []string{"⌘", "Option", "Shift", "C"}, []string{"Ctrl", "Alt", "Shift", "C"}},
		{"Esc", []string{"Esc"}, []string{"Esc"}},
		{"-", []string{"-"}, []string{"-"}},
		{"+", []string{"+"}, []string{"+"}},
		{"", nil, nil},
	}
	for _, c := range cases {
		if got := ChipsFor("darwin", c.combo); !slices.Equal(got, c.mac) {
			t.Errorf("ChipsFor(darwin, %q) = %q, want %q", c.combo, got, c.mac)
		}
		for _, goos := range []string{"windows", "linux"} {
			if got := ChipsFor(goos, c.combo); !slices.Equal(got, c.other) {
				t.Errorf("ChipsFor(%s, %q) = %q, want %q", goos, c.combo, got, c.other)
			}
		}
	}
}

// Parse binds Mod to ⌘ on macOS and Ctrl elsewhere; Ctrl is always the
// Control key.
func testParsePerOS(t *testing.T) {
	cases := []struct {
		goos, combo string
		name        key.Name
		mods        key.Modifiers
	}{
		{"darwin", "Mod+Shift+A", "A", key.ModCommand | key.ModShift},
		{"linux", "Mod+Shift+A", "A", key.ModCtrl | key.ModShift},
		{"windows", "Mod+K", "K", key.ModCtrl},
		{"darwin", "Ctrl+1", "1", key.ModCtrl},
		{"darwin", "Alt+Up", key.NameUpArrow, key.ModAlt},
		{"linux", "Mod+[", "[", key.ModCtrl},
		{"linux", "Mod++", "+", key.ModCtrl},
		{"linux", "Shift+Esc", key.NameEscape, key.ModShift},
		{"linux", "Mod+Enter", key.NameReturn, key.ModCtrl},
		{"linux", "Mod+,", ",", key.ModCtrl},
	}
	for _, c := range cases {
		setGOOS(t, c.goos)
		if n, m := Parse(c.combo); n != c.name || m != c.mods {
			t.Errorf("Parse(%q) on %s = %q %v, want %q %v", c.combo, c.goos, n, m, c.name, c.mods)
		}
	}
}

// ID and EventID are Slack's kE2I: a registered key and a press agree on
// the same id, Mod is ⌘ on macOS (Control matches nothing there) and
// Ctrl elsewhere, and Shift only counts for letters and named keys.
func TestMenuKeyIDs(t *testing.T) {
	for k, want := range map[string]string{
		"l": "l", "L": "l", "mod+c": "mod+c", "mod+shift+s": "mod+shift+s",
		"Delete": "delete", "del": "del", "Backspace": "backspace", "ctrl+c": "", "mod+": "",
	} {
		if got := ID(k); got != want {
			t.Errorf("ID(%q) = %q, want %q", k, got, want)
		}
	}
	cases := []struct {
		goos string
		name key.Name
		mods key.Modifiers
		want string
	}{
		{"darwin", "L", 0, "l"},
		{"darwin", "L", key.ModShift, "shift+l"},
		{"darwin", "C", key.ModCommand, "mod+c"},
		{"darwin", "C", key.ModCtrl, ""},
		{"darwin", "S", key.ModCommand | key.ModShift, "mod+shift+s"},
		{"darwin", key.NameDeleteBackward, 0, "backspace"},
		{"darwin", key.NameDeleteForward, 0, "delete"},
		{"linux", "C", key.ModCtrl, "mod+c"},
		{"linux", "C", key.ModSuper, ""},
		{"windows", "L", key.ModAlt, "alt+l"},
		{"linux", "/", key.ModShift, "/"},
	}
	for _, c := range cases {
		setGOOS(t, c.goos)
		if got := EventID(c.name, c.mods); got != c.want {
			t.Errorf("EventID(%q, %v) on %s = %q, want %q", c.name, c.mods, c.goos, got, c.want)
		}
		if c.want == "" || c.mods == key.ModShift && c.want == string(c.name) {
			continue // a shifted symbol: its id carries no shift
		}
		// the filter for the id hears this very press
		n, m, ok := Filter(c.want)
		if !ok || n != c.name || m != c.mods {
			t.Errorf("Filter(%q) on %s = %q %v, want %q %v", c.want, c.goos, n, m, c.name, c.mods)
		}
	}
}
