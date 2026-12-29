package ui

import (
	"context"
	"encoding/json"
	"image"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gesture"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Canvases and lists in the sidebar (core/sidebar_docs.go) over fakeslack
// Size.FileChannels: synthetic file channels shaped like the real
// account's. Nothing here talks to Slack. With PREVIEW_SHOTS_DIR set
// (the sidebar-experiments workflow) the rows are saved light and dark.

func docsEnv(t *testing.T, groups map[string]string) *perfEnv {
	t.Helper()
	sz := fakeslack.Small
	sz.FileChannels = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	if organizeShotsDir() != "" && e.gpu == nil {
		w, err := pixeltest.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		e.gpu = w
	}
	e.waitReady()
	c := e.a.data.core
	for _, g := range []string{core.ExpListsPinToSidebar, core.ExpProgrammableSidebar, core.ExpSidebarIA6} {
		c.SetExperimentGroup(g, groups[g]) // "" = not assigned, Slack's default
	}
	e.settle(300 * time.Millisecond)
	return e
}

// sbRowHeight is the drawn height of the sidebar row with item key k.
func (e *perfEnv) sbRowHeight(t *testing.T, k string) int {
	t.Helper()
	s := &e.a.sidebar
	p := s.sbPos(k)
	if p < 0 {
		t.Fatalf("no sidebar row %q", k)
	}
	return s.kb.rowOff[p+1] - s.kb.rowOff[p]
}

func TestSidebarDocsHiddenByDefaultCases(t *testing.T) {
	t.Run("DocsHiddenByDefault", testSidebarDocsHiddenByDefault)
	t.Run("DocRows", testSidebarDocRows)
	t.Run("StarredBanner", testSidebarStarredBanner)
	t.Run("StarredNewBadge", testSidebarStarredNewBadge)
}

// With GH off (no lists_pin_to_sidebar, programmable_sidebar or
// sidebar_ia6) a canvas's or list's conversation isn't in the sidebar,
// the model or the switcher's conversations, even in a section.
func testSidebarDocsHiddenByDefault(t *testing.T) {
	e := docsEnv(t, nil)
	e.until("sidebar rows", 10*time.Second, func() bool { return len(e.a.model().Sections) > 0 })
	for _, id := range []string{fakeslack.FileChanSnacks, fakeslack.FileChanStatus, fakeslack.FileChanKitchen} {
		if e.sidebarHas(id) {
			t.Errorf("%s has a sidebar row with GH off", id)
		}
		if e.a.model().conv(id) != nil {
			t.Errorf("%s is in the model's conversations", id)
		}
		for _, c := range e.a.data.core.Snapshot().Convs {
			if c.ID == id {
				t.Errorf("%s is in the snapshot (the switcher, pickers and unread totals read it)", id)
			}
		}
	}
	e.organizeShot(t, "sidebar-docs-hidden-light")
}

// programmable_sidebar: the section's canvas and list are document rows
// (their icons, the canvas's :emoji: drawn), as tall as a channel row; a
// click opens the canvas view or the list view, and the row is selected
// while its document is open.
func testSidebarDocRows(t *testing.T) {
	e := docsEnv(t, map[string]string{core.ExpProgrammableSidebar: "on"})
	a := e.a
	e.until("document rows", 20*time.Second, func() bool {
		cv, lv := a.model().conv(fakeslack.FileChanSnacks), a.model().conv(fakeslack.FileChanKitchen)
		return cv != nil && lv != nil && cv.Doc == "canvas" && lv.Doc == "list" &&
			e.sidebarHas(fakeslack.FileChanSnacks) && e.sidebarHas(fakeslack.FileChanKitchen)
	})
	if e.sidebarHas(fakeslack.FileChanStatus) {
		t.Error("the file channel no section lists has a row")
	}
	in := sbConvs(a, fakeslack.FileChanSection)
	if !strings.Contains(strings.Join(in, ","), fakeslack.FileChanSnacks) {
		t.Errorf("Projects rows %v, want the canvas's", in)
	}
	if ic := a.sbDocIcon("canvas"); ic != "canvas" {
		t.Errorf("canvas icon %q", ic)
	}
	if ic := a.sbDocIcon("list"); ic != "lists" {
		t.Errorf("list icon %q under programmable_sidebar", ic)
	}
	// the title's :shopping_trolley: is an emoji, not text
	var d dropDrawn
	d.hook(t)
	e.settle(150 * time.Millisecond)
	if d.has(fakeslack.CanvasSnacksTitle) {
		t.Errorf("the canvas row drew %q as text", fakeslack.CanvasSnacksTitle)
	}
	if !d.has(" Snack run") {
		t.Error("the canvas row didn't draw the title's text after the emoji")
	}
	if !d.has("Launch tracker") {
		t.Error("the list row's name wasn't drawn")
	}
	// row heights stay those of a channel row
	ch := ""
	for _, id := range in {
		if c := a.model().conv(id); c != nil && !c.File {
			ch = id
			break
		}
	}
	if ch == "" {
		t.Fatal("no channel row in Projects to compare with")
	}
	if h, want := e.sbRowHeight(t, fakeslack.FileChanSnacks), e.sbRowHeight(t, ch); h != want {
		t.Errorf("canvas row %dpx, channel row %dpx", h, want)
	}
	e.organizeShot(t, "sidebar-docs-light")

	e.clickWith(e.sbRowPoint(t, fakeslack.FileChanSnacks), 0)
	e.until("the canvas view", 10*time.Second, func() bool { return string(a.router.Current()) == "docs/"+fakeslack.CanvasSnacks })
	if !sbDocSelected(a.model().conv(fakeslack.FileChanSnacks), a.router.Current()) {
		t.Error("the canvas row isn't selected while its canvas is open")
	}
	if sbDocSelected(a.model().conv(fakeslack.FileChanKitchen), a.router.Current()) {
		t.Error("the list row is selected while the canvas is open")
	}
	e.settle(500 * time.Millisecond)
	e.organizeShot(t, "sidebar-docs-canvas-open-light")

	e.clickWith(e.sbRowPoint(t, fakeslack.FileChanKitchen), 0)
	e.until("the list view", 10*time.Second, func() bool { return string(a.router.Current()) == "lists/"+fakeslack.ListKitchen })
	e.settle(500 * time.Millisecond)
	e.organizeShot(t, "sidebar-docs-list-open-light")

	a.setDark(true)
	e.settle(300 * time.Millisecond)
	e.organizeShot(t, "sidebar-docs-list-open-dark")
	e.clickWith(e.sbRowPoint(t, fakeslack.FileChanSnacks), 0)
	e.until("the canvas view again", 10*time.Second, func() bool { return string(a.router.Current()) == "docs/"+fakeslack.CanvasSnacks })
	e.settle(500 * time.Millisecond)
	e.organizeShot(t, "sidebar-docs-canvas-open-dark")
	a.Navigate("c/" + ch)
	e.settle(300 * time.Millisecond)
	e.organizeShot(t, "sidebar-docs-dark")
}

// lists_pin_to_sidebar alone: the list is a document row with the
// bullet-list icon; the canvas stays a private channel row (Slack wants
// programmable_sidebar for a canvas document row), its name as plain
// text. Its click is the row's toChannel, which Slack's
// RedirectFileChannel turns into the canvas once the file is known
// (canvas_open.go): files.info has answered by then.
func TestSidebarDocsListsPinOnly(t *testing.T) {
	e := docsEnv(t, map[string]string{core.ExpListsPinToSidebar: "on"})
	a := e.a
	e.until("rows", 20*time.Second, func() bool {
		lv := a.model().conv(fakeslack.FileChanKitchen)
		return lv != nil && lv.Doc == "list" && e.sidebarHas(fakeslack.FileChanSnacks)
	})
	e.settle(500 * time.Millisecond) // the canvas's files.info
	cv := a.model().conv(fakeslack.FileChanSnacks)
	if cv == nil || cv.Doc != "" || cv.Kind != "private" || cv.NameSpans != nil {
		t.Fatalf("canvas row %+v, want a private channel row", cv)
	}
	if ic := a.sbDocIcon("list"); ic != "bullet-list" {
		t.Errorf("list icon %q", ic)
	}
	var d dropDrawn
	d.hook(t)
	e.settle(150 * time.Millisecond)
	if !d.has(fakeslack.CanvasSnacksTitle) {
		t.Errorf("the canvas row didn't draw its name %q as text", fakeslack.CanvasSnacksTitle)
	}
	e.organizeShot(t, "sidebar-docs-lists-pin-light")
	// the row's files.info is the redirect's too (Slack's one file store):
	// the click asks no second files.info and doesn't wait
	if _, known := a.Core().S.KnownCanvasRef(fakeslack.CanvasSnacks); !known {
		t.Errorf("the sidebar's files.info answer isn't in the store the redirect reads")
	}
	e.clickWith(e.sbRowPoint(t, fakeslack.FileChanSnacks), 0)
	e.until("the canvas (RedirectFileChannel's toCanvas)", 10*time.Second, func() bool {
		return string(a.router.Current()) == "docs/"+fakeslack.CanvasSnacks
	})
	e.clickWith(e.sbRowPoint(t, fakeslack.FileChanKitchen), 0)
	e.until("the list view", 10*time.Second, func() bool { return string(a.router.Current()) == "lists/"+fakeslack.ListKitchen })
	a.setDark(true)
	e.settle(300 * time.Millisecond)
	e.organizeShot(t, "sidebar-docs-lists-pin-dark")
}

// filterEnv boots Clack over a small fake; setup runs on the fake first.
func filterEnv(t *testing.T, setup func(fs *fakeslack.Server)) (*perfEnv, *fakeslack.Server) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	if setup != nil {
		setup(fs)
	}
	e := startEnv(t, fs, t.TempDir())
	if dir := os.Getenv("PREVIEW_SHOTS_DIR"); dir != "" && e.gpu == nil { // screenshots (sidebar-experiments.yml)
		w, err := pixeltest.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		e.gpu = w
	}
	e.waitReady()
	e.settle(300 * time.Millisecond)
	return e, fs
}

// filterPoint is inside the sidebar's text filter input.
func filterPoint() image.Point {
	return image.Pt(int(theme.RailW)+8+60, int(theme.TopNavH)+49+8+14)
}

// typeFilter focuses the input with a click and types s into it.
func (e *perfEnv) typeFilter(t *testing.T, s string) {
	t.Helper()
	e.click(filterPoint())
	e.until("filter focused", 5*time.Second, func() bool { return e.a.sidebar.filter.focused })
	e.typeText(s)
	e.frame()
}

// filterRows is the sidebar's rows as "kind:key".
func filterRows(a *App) []string {
	var out []string
	for _, r := range a.sidebar.rows {
		switch r.kind {
		case sbLink:
			out = append(out, "link:"+r.key)
		case sbHeading:
			out = append(out, "heading:"+r.key)
		case sbConv:
			out = append(out, "conv:"+r.key)
		case sbAction:
			out = append(out, "action:"+r.key)
		case sbNote:
			out = append(out, "note")
		case sbNoResults:
			out = append(out, "noresults")
		}
	}
	return out
}

// wantFilterRows is what Slack's B7kx builds for q over the model: each
// matching section's heading, then its matches (core.FilterSidebar).
func wantFilterRows(a *App, q string, m2, m3 bool) []string {
	m := a.model()
	res := core.FilterSidebar(sbFilterSections(m), q, m2, m3, m.FilterNames)
	var out []string
	for _, s := range res {
		var convs []string
		for _, id := range s.Rows {
			if m.conv(id) != nil {
				convs = append(convs, "conv:"+id)
			}
		}
		if len(convs) > 0 {
			out = append(out, "heading:"+s.ID)
			out = append(out, convs...)
		}
	}
	if len(out) == 0 {
		return []string{"noresults"}
	}
	return out
}

// a channel name fragment that matches something
func someChannelFragment(t *testing.T, a *App) string {
	t.Helper()
	for _, s := range a.model().Sections {
		for _, id := range s.Rows {
			if c := a.model().conv(id); c != nil && c.Kind == "channel" && len(c.Name) > 6 {
				return c.Name[:4]
			}
		}
	}
	t.Fatal("no channel to filter for")
	return ""
}

// sidebar_text_filter: what is typed reaches the rows 150 ms later; the
// rows are the matching sections' headings and matches only (no page
// links, divider or "Add channels"); nothing matching is the no-results
// row, whose "Search {team}" runs the search and clears the filter;
// Escape clears it and keeps "Close / mark as read" away.
func TestSidebarTextFilter(t *testing.T) {
	e, _ := filterEnv(t, nil)
	a := e.a
	if !a.sbFilterOn() {
		t.Fatal("sidebar_text_filter isn't on for the fake account")
	}
	before := filterRows(a)
	if len(before) == 0 || !strings.HasPrefix(before[0], "link:") {
		t.Fatalf("unfiltered sidebar starts %v", before)
	}
	q := someChannelFragment(t, a)
	e.typeFilter(t, q)
	if got := a.sidebar.filter.text; got != q {
		t.Fatalf("input holds %q, want %q", got, q)
	}
	if a.sidebar.fq != "" {
		t.Error("the rows followed the text before the 150 ms debounce")
	}
	e.until("debounced filter", 3*time.Second, func() bool { return a.sidebar.fq == q })
	e.shot("sidebar-filter-typed")
	got, want := filterRows(a), wantFilterRows(a, q, true, true)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("filtered rows:\n got %v\nwant %v", got, want)
	}
	for _, r := range got {
		if strings.HasPrefix(r, "link:") || strings.HasPrefix(r, "action:") {
			t.Errorf("filtered sidebar kept %s", r)
		}
	}
	for _, r := range a.sidebar.rows {
		if r.kind == sbHeading && !r.open {
			t.Errorf("heading %s isn't drawn expanded while filtering", r.key)
		}
	}

	// Escape empties the input (FilterInputBase + the keydown's clear)
	e.key(key.NameEscape, 0)
	e.until("Escape cleared the rows", 3*time.Second, func() bool { return a.sidebar.fq == "" })
	if a.sidebar.filter.text != "" || a.sidebar.filter.ed.Text() != "" || a.sidebar.fq != "" {
		t.Errorf("Escape left %q / %q / rows %q", a.sidebar.filter.text, a.sidebar.filter.ed.Text(), a.sidebar.fq)
	}
	if rows := filterRows(a); len(rows) == 0 || !strings.HasPrefix(rows[0], "link:") {
		t.Errorf("clearing didn't bring the whole sidebar back: %v", rows)
	}

	// nothing matches: TextFilterNoResultsRow, and its search handoff
	e.typeFilter(t, "zzqqxxvv")
	e.until("no results", 3*time.Second, func() bool { return a.sidebar.fq == "zzqqxxvv" })
	if got := filterRows(a); strings.Join(got, " ") != "noresults" {
		t.Fatalf("no-match rows %v", got)
	}
	e.shot("sidebar-filter-no-results")
	top := int(theme.TopNavH) + 49 + 8 + 28 + 10
	btn := image.Pt(int(theme.RailW)+a.sidebar.width/2, top+(130-23-16-28)/2+23+16+14)
	e.click(btn)
	e.settle(100 * time.Millisecond)
	if r := string(a.router.Current()); r != "search?q="+url.QueryEscape("zzqqxxvv") {
		t.Errorf("Search {team} went to %q", r)
	}
	if a.sidebar.filter.text != "" || a.sidebar.fq != "" {
		t.Error("the search handoff didn't clear the filter")
	}
}

func TestSidebarTextFilterCases(t *testing.T) {
	t.Run("Resets", testSidebarTextFilterResets)
	t.Run("ClosedDMs", testSidebarTextFilterClosedDMs)
	t.Run("Fuzzy", testSidebarTextFilterFuzzy)
}

// The filter clears when the switcher opens a conversation (pqxE's
// "sidebar-text-filter-reset") and on a Home click while on Home.
func testSidebarTextFilterResets(t *testing.T) {
	e, _ := filterEnv(t, nil)
	a := e.a
	q := someChannelFragment(t, a)
	e.typeFilter(t, q)
	e.until("debounced filter", 3*time.Second, func() bool { return a.sidebar.fq == q })
	if popups.OnConversationPicked == nil {
		t.Fatal("the switcher has no reset hook")
	}
	popups.OnConversationPicked()
	e.frame()
	if a.sidebar.filter.text != "" || a.sidebar.fq != "" {
		t.Error("a switcher pick kept the filter")
	}
	e.typeFilter(t, q)
	e.until("debounced filter", 3*time.Second, func() bool { return a.sidebar.fq == q })
	e.openChannel(fakeslackMemberChannel(e))
	a.railClick("home", image.Point{})
	e.frame()
	if a.sidebar.filter.text != "" {
		t.Error("Home on Home kept the filter")
	}
}

// Without sidebar_text_filter there's no input: the list starts under the
// header and nothing is filtered; turning it back on brings the input.
func TestSidebarTextFilterFollowsExperiment(t *testing.T) {
	e, _ := filterEnv(t, nil)
	a := e.a
	c := a.Core()
	c.SetExperimentGroup(core.ExpSidebarTextFilter, "off")
	e.settle(400 * time.Millisecond)
	if a.sbFilterOn() {
		t.Fatal("still on after forcing off")
	}
	rows := filterRows(a)
	if len(rows) == 0 || !strings.HasPrefix(rows[0], "link:") {
		t.Fatalf("rows without the filter: %v", rows)
	}
	e.shot("sidebar-filter-off")
	// the input's spot is the list's first row now (the list starts 6px
	// under the header): a click there opens that page
	e.click(filterPoint())
	e.settle(150 * time.Millisecond)
	if a.sidebar.filter.focused {
		t.Error("the input is there with sidebar_text_filter off")
	}
	if got, want := string(a.router.Current()), strings.TrimPrefix(rows[0], "link:"); got != want {
		t.Errorf("a click under the header opened %q, want the first row's %q", got, want)
	}
	c.SetExperimentGroup(core.ExpSidebarTextFilter, "")
	e.settle(400 * time.Millisecond)
	if a.sbFilterOn() {
		t.Error("not assigned should read as off (Slack's null)")
	}
	c.ClearExperimentGroup(core.ExpSidebarTextFilter)
	e.settle(400 * time.Millisecond)
	q := someChannelFragment(t, a)
	e.typeFilter(t, q)
	e.until("debounced filter", 3*time.Second, func() bool { return a.sidebar.fq == q })
}

// sidebar_text_filter_m2: closed DMs whose person matches join Direct
// messages; without m2 they don't. Focusing the input loads sidebar.dms
// when it hasn't answered yet.
func testSidebarTextFilterClosedDMs(t *testing.T) {
	const closed = "D0CLOSED0001"
	const user = "U0FAKE00050"
	e, fs := filterEnv(t, func(fs *fakeslack.Server) {
		fs.AddClosedDM(closed, user)
		fs.SetFault("sidebar.dms", fakeslack.Fault{Error: "fatal_error", Times: 1}) // boot's call fails
	})
	a := e.a
	c := a.Core()
	if c.SidebarDMsKnown() {
		t.Fatal("sidebar.dms answered at boot despite the fault")
	}
	n0 := fs.CallCount("sidebar.dms")
	e.click(filterPoint())
	e.until("sidebar.dms on focus", 10*time.Second, func() bool { return c.SidebarDMsKnown() })
	if fs.CallCount("sidebar.dms") != n0+1 {
		t.Errorf("focus made %d sidebar.dms calls", fs.CallCount("sidebar.dms")-n0)
	}
	e.settle(400 * time.Millisecond) // the snapshot with the closed DM
	if e.sidebarHas(closed) {
		t.Fatal("the closed DM is in the sidebar")
	}
	u, ok := c.User(user)
	if !ok || u.Name == "" {
		t.Fatalf("no name for %s", user)
	}
	q := strings.ToLower(strings.Fields(u.Name)[0])
	if len(q) > 6 {
		q = q[:6]
	}
	e.typeText(q)
	e.until("debounced filter", 3*time.Second, func() bool { return a.sidebar.fq == q })
	has := func() bool {
		for _, r := range a.sidebar.rows {
			if r.kind == sbConv && r.key == closed {
				return true
			}
		}
		return false
	}
	if !has() {
		t.Fatalf("m2: the closed DM (%q) didn't match %q: %v", u.Name, q, filterRows(a))
	}
	if got, want := filterRows(a), wantFilterRows(a, q, true, true); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("m2 rows:\n got %v\nwant %v", got, want)
	}
	c.SetExperimentGroup(core.ExpSidebarTextFilterM2, "off")
	e.settle(400 * time.Millisecond)
	if has() {
		t.Error("without m2 the closed DM still matched")
	}
}

// sidebar_text_filter_m3: the fuzzy filter matches a channel by its
// words' initials, which the plain filter (a substring) doesn't.
func testSidebarTextFilterFuzzy(t *testing.T) {
	e, _ := filterEnv(t, nil)
	a := e.a
	var q, id string
	for _, s := range a.model().Sections {
		for _, cid := range s.Rows {
			c := a.model().conv(cid)
			if c == nil || c.Kind != "channel" || !strings.Contains(c.Name, "-") {
				continue
			}
			parts := strings.Split(c.Name, "-")
			if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
				continue
			}
			ini := parts[0][:1] + parts[1][:1]
			if !strings.Contains(strings.ReplaceAll(c.Name, "-", ""), ini) {
				q, id = ini, cid
				break
			}
		}
		if q != "" {
			break
		}
	}
	if q == "" {
		t.Skip("no channel whose initials aren't a substring")
	}
	matched := func() bool {
		for _, r := range a.sidebar.rows {
			if r.kind == sbConv && r.key == id {
				return true
			}
		}
		return false
	}
	e.typeFilter(t, q)
	e.until("debounced filter", 3*time.Second, func() bool { return a.sidebar.fq == q })
	if !matched() {
		t.Errorf("m3: %q didn't match %s by its initials", q, a.model().conv(id).Name)
	}
	a.Core().SetExperimentGroup(core.ExpSidebarTextFilterM3, "off")
	e.settle(400 * time.Millisecond)
	if matched() {
		t.Errorf("without m3, %q still matched %s", q, a.model().conv(id).Name)
	}
}

// Under a plugin patching ChannelSidebar slackc also lays the sidebar out
// in measure passes (gtx.Disabled()), where Gio reports nothing focused.
// The filter's focus edges come only from passes that deliver input: each
// measure pass looked like a blur and the next frame like a new focus, so
// onFocus (the closed DMs' sidebar.dms, tried again while it fails) ran
// once per relayout.
func TestSidebarTextFilterMeasurePassKeepsFocus(t *testing.T) {
	e, fs := filterEnv(t, func(fs *fakeslack.Server) {
		fs.SetFault("sidebar.dms", fakeslack.Fault{Error: "fatal_error", Times: 1000}) // every try fails
	})
	a := e.a
	e.click(filterPoint())
	e.until("the filter focused", 5*time.Second, func() bool { return a.sidebar.filter.focused })
	e.settle(300 * time.Millisecond)
	n0 := fs.CallCount("sidebar.dms")
	sz := image.Pt(240, 28)
	for i := 0; i < 5; i++ {
		// a measure pass: no input source, as slackc's gtx.Disabled()
		m := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(sz), Now: time.Now()}
		a.layoutSidebarFilter(m, sz)
		if !a.sidebar.filter.focused {
			t.Fatalf("measure pass %d: the focused filter looks blurred", i+1)
		}
		e.frame()
	}
	e.settle(300 * time.Millisecond)
	if n := fs.CallCount("sidebar.dms") - n0; n != 0 {
		t.Errorf("%d more sidebar.dms calls after measure passes of the focused filter; want none", n)
	}
}

func TestSidebar(t *testing.T) {
	t.Run("SectionHeadingButtonsStayHovered", testSectionHeadingButtonsStayHovered)
	t.Run("SidebarMenuUsesPopupsActions", testSidebarMenuUsesPopupsActions)
	t.Run("SecondaryWidthPerTab", testSecondaryWidthPerTab)
}

// Karim, 2026-11-12: "you cant even make a channel here bc it flickers".
// The Channels heading's ⋯ and + show on Slack's
// .p-channel_sidebar__section_heading:hover, the whole row's, buttons
// included. Moving the pointer along the heading onto ⋯ and then + keeps
// them up on every frame in between, and clicking + opens the
// create-channel modal (SectionMenuPlusButton: "Create a channel").
func testSectionHeadingButtonsStayHovered(t *testing.T) {
	e, _ := previewEnv(t)
	e.settle(300 * time.Millisecond)
	a := e.a
	var id string
	for _, s := range a.model().Sections {
		if s.Type == "channels" {
			id = s.ID
			break
		}
	}
	if id == "" {
		t.Fatal("no Channels section")
	}
	from := e.sbRowPoint(t, "sectionHeading-"+id)
	// the buttons at the row's right (sbHeadingControls): + 8px in, ⋯ 2px
	// before it, 24px each
	right := a.sidebar.origin.X + a.sidebar.width
	plus := image.Pt(right-8-12, from.Y)
	more := image.Pt(right-8-24-2-12, from.Y)

	e.movePtr(from)
	e.frame()
	if a.sidebar.headCtl != id {
		t.Fatalf("pointer on the heading: its buttons aren't drawn (headCtl %q)", a.sidebar.headCtl)
	}
	sawMore := false
	for x := from.X; x <= plus.X; x += 2 {
		e.movePtr(image.Pt(x, from.Y))
		if a.sidebar.headCtl != id {
			t.Fatalf("pointer at x=%d (⋯ at %d, + at %d): the heading's buttons went away", x, more.X, plus.X)
		}
		if x >= more.X-4 && x <= more.X+4 && a.clicks.get("sbh.more."+id).Hovered() {
			sawMore = true
		}
	}
	if !sawMore {
		t.Error("the pointer never hovered ⋯ on its way to +")
	}
	for range 3 { // resting on +: still steady
		e.frame()
		if a.sidebar.headCtl != id {
			t.Fatal("resting on +: the heading's buttons went away")
		}
	}
	if !a.clicks.get("sbh.plus." + id).Hovered() {
		t.Fatalf("+ at %v isn't hovered", plus)
	}
	e.click(plus)
	e.frame()
	e.frame()
	if _, ok := topOverlay[*popups.CreateChannelModal](a); !ok {
		t.Fatal("clicking + didn't open the create-channel modal")
	}
	if a.sbCollapsed(&sbRow{kind: sbHeading, key: id, section: id}) {
		t.Error("clicking + toggled the section too")
	}
}

// The sidebar row menu runs popups' channel-menu actions, as Slack does:
// leaving #general shows Slack's "Membership is required" alert (no
// conversations.leave; public channels are left at once, private ones
// ask: channels_audit_test.go), closing a DM doesn't ask, and star/mute
// are popups' real actions; the other keys stay the shell's.
func testSidebarMenuUsesPopupsActions(t *testing.T) {
	a, ca := ttApp(t, t.TempDir())
	ca.S.PutConv(slack.Conversation{ID: "D0ALICE01", IsIM: true, User: "UALICE01", IsMember: true})
	for _, key := range []string{"toggle_star", "toggle_mute", "leave", "close"} {
		if popups.ChannelMenuAction(a, ttGen, key) == nil {
			t.Errorf("%s isn't popups' action", key)
		}
		if a.sbMenuDo(ttGen, key) == nil {
			t.Errorf("%s does nothing in the sidebar", key)
		}
	}
	for _, key := range []string{"view_details", "copy_link", "copy_name", "mark_read"} {
		if popups.ChannelMenuAction(a, ttGen, key) != nil {
			t.Errorf("popups claims %s", key)
		}
		if a.sbMenuDo(ttGen, key) == nil {
			t.Errorf("the shell lost %s", key)
		}
	}
	n := len(a.overlays)
	a.sbMenuDo(ttGen, "leave")()
	if len(a.overlays) != n+1 {
		t.Fatalf("leaving #general showed %d overlays, want Slack's alert", len(a.overlays)-n)
	}
	if _, ok := a.overlays[len(a.overlays)-1].(*popups.Modal); !ok {
		t.Errorf("leaving #general showed %T, want the alert modal", a.overlays[len(a.overlays)-1])
	}
	n = len(a.overlays)
	a.sbMenuDo("D0ALICE01", "close")()
	for _, o := range a.overlays[n:] { // (popups' async pump is an overlay too)
		if _, ok := o.(*popups.Modal); ok {
			t.Errorf("closing a DM asked for confirmation")
		}
	}
}

// The Starred section's empty states, External connections' place and the
// closed DMs a draft or a huddle keeps (sidebar_starred.go, core
// sidebar_rules.go) over fakeslack's Size.FewSections, Size.ConnectSection
// and closed DMs: synthetic data, nothing here talks to Slack. With
// PREVIEW_SHOTS_DIR set (the sidebar-experiments workflow) each state is
// saved light and dark (sidebar-starred-*.png, sidebar-connect-*.png).

// sectionsEnv boots Clack over a fake of size sz (setup runs on it first),
// with a GPU window when screenshots are wanted.
func sectionsEnv(t *testing.T, sz fakeslack.Size, setup func(fs *fakeslack.Server)) (*perfEnv, *fakeslack.Server) {
	t.Helper()
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	if setup != nil {
		setup(fs)
	}
	e := startEnv(t, fs, t.TempDir())
	if organizeShotsDir() != "" && e.gpu == nil {
		w, err := pixeltest.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		e.gpu = w
	}
	e.waitReady()
	e.settle(300 * time.Millisecond)
	return e, fs
}

// starredID is fakeslack's Starred section.
const starredID = "L0FAKE00"

// Nothing starred and two custom sections: Starred shows, and while it's
// open EmptyStarredSectionRow's banner sits under its heading, 44px, the
// label in the sidebar's colour from 32px in (the list's 8, the banner's
// 24), wrapped as Chrome wraps it; collapsing the section, organize mode,
// the text filter and a starred conversation each take it away.
func testSidebarStarredBanner(t *testing.T) {
	sz := fakeslack.Small
	sz.FewSections = true
	e, _ := sectionsEnv(t, sz, nil)
	a := e.a
	e.until("the banner row", 15*time.Second, func() bool { return a.sidebar.sbPos(sbStarredBannerKey) >= 0 })
	if h := e.sbRowHeight(t, sbStarredBannerKey); h != 44 {
		t.Errorf("banner row %dpx, want 44", h)
	}
	var sec *sbSection
	for i := range a.model().Sections {
		if s := &a.model().Sections[i]; s.ID == starredID {
			sec = s
		}
	}
	if sec == nil || !sec.StarredBanner || len(sec.Rows) != 0 {
		t.Fatalf("Starred section %+v, want it empty with the banner", sec)
	}
	// the label, on one line or split between words on two
	words := strings.Fields("Drag and drop important stuff here")
	var d dropDrawn
	d.hook(t)
	e.settle(150 * time.Millisecond)
	drawn := false
	for k := 1; k <= len(words); k++ {
		first, rest := strings.Join(words[:k], " "), strings.Join(words[k:], " ")
		if d.has(first) && (rest == "" || d.has(rest)) {
			drawn = true
		}
	}
	if !drawn {
		t.Error("the banner's label isn't drawn")
	}
	if first, rest := a.sbBannerLines(e.context(), strings.Join(words, " "), 120); first == "" || rest == "" ||
		first+" "+rest != strings.Join(words, " ") {
		t.Errorf("at 120px the label splits %q / %q, want two lines of its words", first, rest)
	}
	e.organizeShot(t, "sidebar-starred-empty-light")
	a.setDark(true)
	e.settle(300 * time.Millisecond)
	e.organizeShot(t, "sidebar-starred-empty-dark")
	a.setDark(false)
	e.frame()

	// collapsed: no banner
	head := "sectionHeading-" + starredID
	e.clickWith(e.sbRowPoint(t, head), 0)
	e.until("collapsed", 5*time.Second, func() bool { return a.sidebar.sbPos(sbStarredBannerKey) < 0 })
	e.clickWith(e.sbRowPoint(t, head), 0)
	e.until("open again", 5*time.Second, func() bool { return a.sidebar.sbPos(sbStarredBannerKey) >= 0 })

	// starring a channel: Starred lists it, no banner
	c := a.Core()
	ch := e.fs.ChannelIDs()[0]
	if err := c.Star(context.Background(), ch, true); err != nil {
		t.Fatal(err)
	}
	e.until("starred row", 10*time.Second, func() bool {
		return a.sidebar.sbPos(ch) >= 0 && a.sidebar.sbPos(sbStarredBannerKey) < 0 && sbConvs(a, starredID) != nil
	})
	if err := c.Star(context.Background(), ch, false); err != nil {
		t.Fatal(err)
	}
	e.until("the banner back", 10*time.Second, func() bool { return a.sidebar.sbPos(sbStarredBannerKey) >= 0 })
}

// The megaphone's starred_section_new_badge with the banner's condition
// (MGQu): the Starred heading carries EducationTag's "New" and the section
// is held collapsed; clicking the heading opens it at once (the banner
// shows) and clears the badge 500 ms later (recordAndClearNewBadge:
// megaphone.setNotificationAsSeen dismiss, step the badge).
func testSidebarStarredNewBadge(t *testing.T) {
	sz := fakeslack.Small
	sz.FewSections = true
	e, fs := sectionsEnv(t, sz, func(fs *fakeslack.Server) { fs.SetNewBadges(starredNewBadge) })
	a := e.a
	e.until("the badge", 15*time.Second, func() bool { return a.sidebar.starBadgeID == starredID })
	if a.sidebar.starForcedID != starredID {
		t.Fatalf("Starred isn't held collapsed (forced %q)", a.sidebar.starForcedID)
	}
	head := &sbRow{kind: sbHeading, key: starredID}
	if !a.sbCollapsed(head) || a.sidebar.sbPos(sbStarredBannerKey) >= 0 {
		t.Error("the held section is open")
	}
	if w := a.sbStarredTagWidth(e.context(), head); w <= 8 {
		t.Errorf("no room for the New tag (%d)", w)
	}
	var d dropDrawn
	d.hook(t)
	e.settle(150 * time.Millisecond)
	if !d.has(starredNewLabel()) {
		t.Error("the heading didn't draw New")
	}
	e.organizeShot(t, "sidebar-starred-new-light")
	a.setDark(true)
	e.settle(300 * time.Millisecond)
	e.organizeShot(t, "sidebar-starred-new-dark")

	e.clickWith(e.sbRowPoint(t, "sectionHeading-"+starredID), 0)
	e.until("open with the banner", 5*time.Second, func() bool {
		return a.sidebar.starForcedID == "" && a.sidebar.sbPos(sbStarredBannerKey) >= 0
	})
	e.until("the badge cleared", 5*time.Second, func() bool { return !a.Core().MegaphoneNewBadge(starredNewBadge) })
	e.until("the dismissal", 5*time.Second, func() bool {
		for _, c := range fs.UnreadsCalls() {
			if c.Method == "megaphone.setNotificationAsSeen" && c.Form.Get("step") == starredNewBadge && c.Form.Get("action") == "dismiss" {
				return true
			}
		}
		return false
	})
	e.until("no tag", 5*time.Second, func() bool { return a.sidebar.starBadgeID == "" })
	e.organizeShot(t, "sidebar-starred-opened-dark")
}

// External connections (should_show_connect_section and a slack_connect
// section): the externally shared channel moves there, the section sits
// where the user's list puts it (after Channels, before Direct messages
// here) and reads Slack's static name.
func TestSidebarConnectPlacement(t *testing.T) {
	sz := fakeslack.Small
	sz.ThreadHeader, sz.ConnectSection = true, true
	e, _ := sectionsEnv(t, sz, nil)
	a := e.a
	e.until("External connections", 15*time.Second, func() bool {
		return slices.Contains(sbConvs(a, fakeslack.ConnectSectionID), fakeslack.ThreadSharedID)
	})
	var types []string
	for _, s := range a.model().Sections {
		types = append(types, s.Type)
		if s.Type == "slack_connect" && (s.Name != "External connections" || !s.DefaultName) {
			t.Errorf("section name %q (default %v), want Slack's static External connections", s.Name, s.DefaultName)
		}
	}
	ch, sc, dm := slices.Index(types, "channels"), slices.Index(types, "slack_connect"), slices.Index(types, "direct_messages")
	if ch < 0 || sc != ch+1 || dm != sc+1 {
		t.Errorf("sections %v, want Channels, External connections, Direct messages in a row", types)
	}
	if slices.Contains(sbConvs(a, "L0FAKECH"), fakeslack.ThreadSharedID) {
		t.Error("the shared channel is still in Channels")
	}
	e.sbRowPoint(t, "sectionHeading-"+fakeslack.ConnectSectionID) // scrolled into view
	e.organizeShot(t, "sidebar-connect-light")
	a.setDark(true)
	e.settle(300 * time.Millisecond)
	e.organizeShot(t, "sidebar-connect-dark")
}

// A closed DM with a draft stays in Direct messages (lJBI's
// hasDraftByChannelId), its draft pencil on, and leaves when the draft is
// deleted; one with a huddle on stays until the huddle ends (the huddle
// UI's rooms, which core's rules read).
func TestSidebarClosedDMKept(t *testing.T) {
	const drafted, huddling = "D0CLOSED0002", "D0CLOSED0003"
	users := []string{"U0FAKE00051", "U0FAKE00052"}
	var dr string
	e, _ := filterEnv(t, func(fs *fakeslack.Server) {
		fs.AddClosedDM(drafted, users[0])
		fs.AddClosedDM(huddling, users[1])
		dr = fs.AddDraft(fakeslack.Draft{Blocks: draftBlocks("see you then"), Destinations: draftDest(drafted, "")})
	})
	a := e.a
	// sidebar.dms answered (until then every DM counts as open), the
	// closed DM without a draft or a huddle leaves; the drafted one stays
	e.until("sidebar.dms", 15*time.Second, func() bool { return a.Core().SidebarDMsKnown() })
	e.until("the bare closed DM out", 10*time.Second, func() bool { return !e.sidebarHas(huddling) })
	e.until("the drafted DM", 15*time.Second, func() bool { return e.sidebarHas(drafted) && a.data.draftChans[drafted] })
	if err := a.Core().DeleteDraft(context.Background(), dr); err != nil {
		t.Fatal(err)
	}
	e.until("the drafted DM gone", 10*time.Second, func() bool { return !e.sidebarHas(drafted) })

	room := func(name string, ended bool) core.Event {
		raw, _ := json.Marshal(map[string]any{"user": users[1], "room": map[string]any{"id": "R0KEEP", "channels": []string{huddling},
			"participants": []string{users[1]}, "has_ended": ended}})
		return core.Event{Type: "huddle", Name: name, Channel: huddling, Raw: raw}
	}
	a.huddles().Handle(room("sh_room_join", false))
	e.until("the huddling DM", 10*time.Second, func() bool { return e.sidebarHas(huddling) })
	a.huddles().Handle(room("sh_room_update", true))
	e.until("the huddle over", 10*time.Second, func() bool { return !e.sidebarHas(huddling) })
}

// Slack's Home sidebar column (W2CY): auto is .24 of the window less the
// rail and the 4px padding, within 180 … 450; a manual width is clamped
// to the same range.
func TestSidebarWidthLikeSlack(t *testing.T) {
	for _, c := range []struct {
		win    float32
		intent int
		mode   string
		want   int
	}{
		{1440, 0, "auto", 328}, // (1440-74)*.24 = 327.84
		{1920, 0, "auto", 443}, // Karim's ~420 at ~1820
		{1820, 0, "auto", 419},
		{800, 0, "auto", 180},
		{2600, 0, "auto", 450},
		{1440, 300, "manual", 300},
		{1440, 600, "manual", 450},
		{1440, 100, "manual", 180},
		{1440, 300, "auto", 328}, // an intent counts only in manual mode
	} {
		s := sidebarState{}
		s.intent, s.mode = c.intent, c.mode
		if got := s.widthFor(c.win); got != c.want {
			t.Errorf("window %v, %d %q: %d, want %d", c.win, c.intent, c.mode, got, c.want)
		}
	}
	// ui.json from before auto saved the fixed 232 for everyone
	for _, c := range []struct {
		w          int
		mode       string
		wantIntent int
		wantMode   string
	}{
		{232, "", 0, "auto"},
		{300, "", 300, "manual"},
		{0, "", 0, "auto"},
		{-5, "", 0, "auto"},
		{232, "manual", 232, "manual"},
		{400, "auto", 0, "auto"},
	} {
		s := sidebarState{}
		s.loadWidth(c.w, c.mode)
		if s.intent != c.wantIntent || s.mode != c.wantMode {
			t.Errorf("loadWidth(%d, %q) = %d %q, want %d %q", c.w, c.mode, s.intent, s.mode, c.wantIntent, c.wantMode)
		}
	}
}

// sidebarDrag drags the sidebar's resizer from its edge to x.
func (e *perfEnv) sidebarDrag(x int) {
	a := e.a
	y := float32(a.primaryOrigin.Y + 200)
	from := f32.Pt(float32(int(theme.RailW)+a.sidebar.width), y)
	to := f32.Pt(float32(x), y)
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: from},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: from},
	)
	e.frame()
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: from.Add(f32.Pt((to.X-from.X)/2, 0))},
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: to},
	)
	e.frame()
	e.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: to})
	e.frame()
	e.frame()
	a.sidebar.rz.click = gesture.ClickRun{} // the next press is no double click
}

// The resizer: a dragged width is "manual" and kept in ui.json, a drag
// near the default snaps back to "auto", a double click resets it, and
// auto follows the window.
func TestSidebarResizeLikeSlack(t *testing.T) {
	e, _ := previewEnv(t)
	e.frame()
	s := &e.a.sidebar
	if s.width != 328 || s.mode == "manual" {
		t.Fatalf("1440 window: sidebar %d (%q), want 328 auto", s.width, s.mode)
	}
	edge := int(theme.RailW) + 328

	e.sidebarDrag(edge + 100)
	if s.width != 428 || s.mode != "manual" {
		t.Errorf("dragged 100px right: %d (%q), want 428 manual", s.width, s.mode)
	}
	e.a.flushPrefs()
	b, err := os.ReadFile(filepath.Join(e.home, "ui.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		W         int             `json:"sidebar_w"`
		Mode      string          `json:"sidebar_w_mode"`
		Collapsed json.RawMessage `json:"collapsed"`
	}
	if err := json.Unmarshal(b, &saved); err != nil || saved.W != 428 || saved.Mode != "manual" {
		t.Errorf("ui.json sidebar_w %d %q (%v), want 428 manual", saved.W, saved.Mode, err)
	}
	if saved.Collapsed != nil {
		t.Errorf("ui.json still keeps collapsed sections: %s (they're the account's)", saved.Collapsed)
	}

	e.sidebarDrag(int(theme.RailW) + 900)
	if s.width != sbWidthMax {
		t.Errorf("dragged far right: %d, want %d", s.width, sbWidthMax)
	}
	e.sidebarDrag(int(theme.RailW) + 20)
	if s.width != sbWidthMin {
		t.Errorf("dragged far left: %d, want %d", s.width, sbWidthMin)
	}
	e.sidebarDrag(edge + 10) // within 15px of the default
	if s.width != 328 || s.mode != "auto" {
		t.Errorf("dragged near the default: %d (%q), want 328 auto", s.width, s.mode)
	}

	// a double click resets a manual width
	e.sidebarDrag(edge - 60)
	if s.mode != "manual" {
		t.Fatalf("dragged 60px left: %q, want manual", s.mode)
	}
	y := float32(e.a.primaryOrigin.Y + 200)
	at := f32.Pt(float32(int(theme.RailW)+s.width), y)
	for range 2 {
		e.r.Queue(
			pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: at},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		)
		e.frame()
		e.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
		e.frame()
	}
	e.frame()
	if s.width != 328 || s.mode != "auto" {
		t.Errorf("double click: %d (%q), want 328 auto", s.width, s.mode)
	}

	// auto follows the window
	e.size = image.Pt(1920, 1000)
	e.frame()
	if s.width != 443 {
		t.Errorf("1920 window: %d, want 443", s.width)
	}
}

// A heading's toggle goes to the account (channel_sections "c"), and the
// account's change elsewhere (pref_change) redraws the sidebar.
func TestSectionCollapseSyncsInSidebar(t *testing.T) {
	e, fs := previewEnv(t)
	e.frame()
	a := e.a
	c := a.Core()
	var head *sbRow
	for i := range a.sidebar.rows {
		if r := &a.sidebar.rows[i]; r.kind == sbHeading && strings.HasPrefix(r.key, "L") {
			head = r
			break
		}
	}
	if head == nil {
		t.Fatal("no section heading")
	}
	id := head.key
	sectionC := func() string {
		v, _ := fs.Pref("channel_sections")
		str, _ := v.(string)
		var l map[string]map[string]any
		_ = json.Unmarshal([]byte(str), &l)
		cv, _ := l[id]["c"].(string)
		return cv
	}

	a.sbSetCollapsed(head, true)
	e.frame()
	if !a.sidebar.collapsed[id] {
		t.Fatal("the toggle didn't collapse the heading")
	}
	c.FlushSectionCollapsed() // the 3 s debounce
	if got := sectionC(); got != "1" {
		t.Errorf("account channel_sections[%s].c = %q, want \"1\"", id, got)
	}
	e.settle(200 * time.Millisecond) // our write's echo keeps it collapsed
	if !a.sidebar.collapsed[id] {
		t.Error("the heading opened again after the write")
	}

	// another client opens it: pref_change
	evs, stop := c.Subscribe()
	defer stop()
	c.SetRealtime(true)
	dl := time.After(10 * time.Second)
	for up := false; !up; {
		select {
		case ev := <-evs:
			up = ev.Type == "connection" && ev.Connected
		case <-dl:
			t.Fatal("no realtime connection")
		}
	}
	fs.SetPrefs(map[string]any{"channel_sections": `{"` + id + `":{"c":"0"}}`})
	fs.Push(map[string]any{"type": "pref_change", "name": "channel_sections", "value": `{"` + id + `":{"c":"0"}}`})
	e.until("the heading open after pref_change", 10*time.Second, func() bool { return !a.sidebar.collapsed[id] })
}

// Activity and To-dos keep their own secondary pane width, as Slack keeps
// secondaryWidthIntentForActivity / …ForLater beside the channel views'.
func testSecondaryWidthPerTab(t *testing.T) {
	a, _ := expNavApp(t, nil)
	a.router.Push("c/C1")
	a.syncSecondaryTab()
	a.secondary.width = 500 // dragged in a channel
	a.router.Push("activity")
	a.syncSecondaryTab()
	if a.secondary.width != 0 {
		t.Errorf("Activity took the channel's %d, want its own auto (0)", a.secondary.width)
	}
	a.secondary.width = 700 // dragged in Activity
	a.router.Push("later")
	a.syncSecondaryTab()
	if a.secondary.width != 0 {
		t.Errorf("To-dos: %d, want auto", a.secondary.width)
	}
	a.router.Push("c/C1")
	a.syncSecondaryTab()
	if a.secondary.width != 500 {
		t.Errorf("back in the channel: %d, want 500", a.secondary.width)
	}
	a.router.Push("activity")
	a.syncSecondaryTab()
	if a.secondary.width != 700 {
		t.Errorf("back in Activity: %d, want 700", a.secondary.width)
	}
	if a.secTabWidth("") != 500 || a.secTabWidth("activity") != 700 || a.secTabWidth("later") != 0 {
		t.Errorf("saved widths %d %d %d, want 500 700 0", a.secTabWidth(""), a.secTabWidth("activity"), a.secTabWidth("later"))
	}
}

// performBulkChannelMove's toast: Manage conversations' save says
// "Updated conversations in <section>." in every group (Slack dropped
// manage_conversations_strings and kept that wording: qQEZ, build
// 8f19be21ed7e, the 2026-11-21 drift), so forcing the old gate off
// changes nothing; one channel moved
// by the header's Move to… is "Moved #x to <section>."; Undo sends the
// reverse move.
func TestSectionMoveToast(t *testing.T) {
	e, fs := filterEnv(t, nil)
	a := e.a
	c := a.Core()
	const to, from = "L0FAKE02", "L0FAKE01" // Projects, Hack Club (the fake's custom sections)
	src := a.sectionByID(from)
	if src == nil || len(src.All) < 2 || a.sectionByID(to) == nil {
		t.Fatalf("fake sections: %+v", a.model().Sections)
	}
	moved := append([]string(nil), src.All[:2]...)
	in := func(sec, ch string) bool {
		for _, s := range fs.Sections() {
			if s.ID == sec {
				return slices.Contains(s.Channels, ch)
			}
		}
		return false
	}
	manage := func() {
		t.Helper()
		a.openCreateSection("", to)
		m, ok := topOverlay[*popups.CreateSectionModal](a)
		if !ok {
			t.Fatal("no Manage conversations modal")
		}
		for _, id := range moved {
			m.Toggle(id)
		}
		m.Submit()
		if m.Bumped() { // "already organized in other sections": Move Conversations
			m.Submit()
		}
	}

	a.toast = toastState{}
	manage()
	e.until("moved", 10*time.Second, func() bool { return in(to, moved[0]) && in(to, moved[1]) })
	e.until("toast", 5*time.Second, func() bool { return a.toast.text != "" })
	if got, want := a.toast.text, "Updated conversations in Projects."; got != want {
		t.Errorf("Manage conversations: %q, want %q", got, want)
	}
	if a.toast.undo == nil {
		t.Fatal("no Undo")
	}
	a.undoToast()
	e.until("undone", 10*time.Second, func() bool { return !in(to, moved[0]) && in(from, moved[0]) && in(from, moved[1]) })

	c.SetExperimentGroup("manage_conversations_strings", "off")
	e.settle(300 * time.Millisecond)
	a.toast = toastState{}
	manage()
	e.until("moved again", 10*time.Second, func() bool { return in(to, moved[0]) && in(to, moved[1]) })
	e.until("toast", 5*time.Second, func() bool { return a.toast.text != "" })
	if got, want := a.toast.text, "Updated conversations in Projects."; got != want {
		t.Errorf("manage_conversations_strings forced off: %q, want %q (the gate is gone)", got, want)
	}
	a.undoToast()
	e.until("undone again", 10*time.Second, func() bool { return !in(to, moved[0]) && in(from, moved[0]) && in(from, moved[1]) })
	c.ClearExperimentGroup("manage_conversations_strings")

	// one channel through the header's Move to…: its own strings
	ch := moved[0]
	e.openChannel(ch)
	e.settle(300 * time.Millisecond)
	dst := a.sectionByID("L0FAKE03") // Events
	if dst == nil {
		t.Fatal("no Events section")
	}
	a.toast = toastState{}
	a.moveChannelTo(ch, dst, a.channelSections(ch))
	e.until("Move to…", 10*time.Second, func() bool { return in("L0FAKE03", ch) })
	e.until("toast", 5*time.Second, func() bool { return a.toast.text != "" })
	if got, want := a.toast.text, "Moved #"+a.model().conv(ch).Name+" to Events."; got != want {
		t.Errorf("one channel: %q, want %q", got, want)
	}
	var mv core.SectionMove
	if a.bulkMoveText(mv) != "Moved 0 conversations." || (core.SectionMove{}).Count != 0 {
		t.Error("an empty move")
	}
}
