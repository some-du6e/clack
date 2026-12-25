package popups

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The results page's Files, Channels and People results and the search
// modal's "Results feel off? Learn more" (search_rows.go, Slack build
// c07ab895506f's search-view_tsx and boot-shared, client-boot-styles
// cf726c4f2eaecc74). With SEARCH_SHOTS_DIR set, testSearchRowsShots
// writes light and dark PNGs. Fake Slack only.

func srMoveTo(d *srDrv, x, y int) {
	d.r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(float32(x), float32(y)), Source: pointer.Mouse})
	d.frame()
	d.frame()
}

func srClickAt(d *srDrv, x, y int) {
	pt := f32.Pt(float32(x), float32(y))
	d.r.Queue(pointer.Event{Kind: pointer.Move, Position: pt, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Press, Position: pt, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Position: pt, Source: pointer.Mouse})
	d.frame()
	d.frame()
}

func srJoined(texts []string) string { return strings.Join(texts, "\x00") }

// The row metrics at 1x: a file card 70 tall and 8 under it, a channel
// row 75 (the last 76), a 1152px grid of four 273px columns.
func testSearchRowsMetrics(t *testing.T) {
	gtx := srTestGtx()
	if h := srFileRowH(gtx); h != 78 {
		t.Errorf("file row %d, want 1 + 16 + 36 + 16 + 1 + 8", h)
	}
	if h, last := srChanRowH(gtx, 0, 3), srChanRowH(gtx, 2, 3); h != 75 || last != 76 {
		t.Errorf("channel rows %d / last %d, want 1 + 74.25 and its bottom border", h, last)
	}
	for _, c := range []struct{ w, cols, cell int }{{1152, 4, 273}, {1079, 4, 254}, {1059, 3, 339}, {520, 2, 250}, {519, 1, 519}, {200, 1, 200}} {
		if cols, cell := srPeopleGrid(gtx, c.w); cols != c.cols || cell != c.cell {
			t.Errorf("grid %d: %d × %d, want %d × %d (auto-fill minmax(250px, 1fr), gap 20)", c.w, cols, cell, c.cols, c.cell)
		}
	}
	u := core.User{ID: "U1", TZ: "Europe/Berlin"}
	if h := srPersonCardH(gtx, nil, u); h != 96+1+46 {
		t.Errorf("card with a local time %d", h)
	}
	u.IsAdmin = true // no host: a plain workspace, so the admin keeps its band
	if h := srPersonCardH(gtx, nil, u); h != 96+1+46+35 {
		t.Errorf("admin card %d", h)
	}
	if h := srPersonCardH(gtx, nil, core.User{ID: "U2"}); h != 96 {
		t.Errorf("card without a time zone %d", h)
	}
}

// FileEntityUserTimestamp and getActionText.
func testSearchRowsFileText(t *testing.T) {
	e := srNewEnv(t, false)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.Local)
	self := e.h.a.Self()
	f := core.File{ID: "F1", Title: "Plan", User: self.ID, Created: now.Add(-48 * time.Hour).Unix()}
	name := userName(self)
	if got := srFileDetail(e.h, f, false, now); got != "Shared by "+name+" on Nov 13th" {
		t.Errorf("detail %q", got)
	}
	if got := srFileDetail(e.h, f, true, now); !strings.HasPrefix(got, "Created by "+name) {
		t.Errorf("with a creator: filter %q", got)
	}
	f.Modified = now.Add(-time.Hour).Unix() // getFileTimestamp: updated first
	if got := srFileDetail(e.h, f, false, now); got != "Shared by "+name+" today" {
		t.Errorf("updated today %q", got)
	}
	parts := srFileActionParts(core.File{IsImage: true, PrettyType: "PNG"})
	if len(parts) != 3 || parts[1].Text != "PNG" || parts[1].Tag != "strong" {
		t.Errorf("image action %+v, want View <strong>PNG</strong> in Slack", parts)
	}
	for f, want := range map[*core.File]string{{IsCanvas: true}: "Open canvas", {IsList: true}: "Open list", {Filetype: "pdf"}: "Open in browser"} {
		if p := srFileActionParts(*f); len(p) != 1 || p[0].Text != want {
			t.Errorf("action %+v, want %q", p, want)
		}
	}
}

// The Files tab: one card per file with its detail line, the action text
// under the pointer; a click opens it.
func testSearchRowsFiles(t *testing.T) {
	e := srNewEnv(t, false)
	v, d := srView(t, e, fakeslack.SearchWord, false)
	v.setTab(srTabFiles)
	d.until(t, "files", func() bool { return !v.loading && len(v.files) > 0 })
	f := v.files[0]
	x := srJoined(d.scan())
	if !strings.Contains(x, srFileTitle(f)) || !strings.Contains(x, srFileDetail(e.h, f, false, time.Now())) {
		t.Fatalf("title %q / detail %q not drawn: %q", srFileTitle(f), srFileDetail(e.h, f, false, time.Now()), x)
	}
	px := v.padX(srTestGtx(), d.size.X)
	srMoveTo(d, px+300, v.listY+30)
	if !v.row(f.ID).Hovered() {
		t.Fatal("the card isn't hovered")
	}
	x = srJoined(d.scan())
	var act []string
	for _, p := range srFileActionParts(f) {
		act = append(act, p.Text)
	}
	for _, s := range act {
		if !strings.Contains(x, s) {
			t.Errorf("hover: action %q not drawn: %q", act, x)
		}
	}
	if strings.Contains(x, srFileDetail(e.h, f, false, time.Now())) {
		t.Error("hover: the detail line stayed")
	}
}

// srChanAt finds a Channels result that's public, joined and not
// #general.
func srChanAt(t *testing.T, e *srEnv, v *SearchView) int {
	t.Helper()
	for i, ch := range v.chans {
		if cv, ok := e.h.a.Conv(ch.ID); ch.Kind == "channel" && ch.IsMember && !ch.IsArchived && !(ok && cv.IsGeneral) {
			return i
		}
	}
	t.Fatalf("no public joined channel in %+v", v.chans)
	return -1
}

// The Channels tab: Joined and the member count in the metadata; under
// the pointer "View channel", Open in Home and Joined, which reads Leave
// over it and leaves; then Join with the "Join…" caret.
func testSearchRowsChannels(t *testing.T) {
	e := srNewEnv(t, false)
	ch := e.fs.ChannelIDs()[1]
	word := strings.Split(e.h.a.ConvRef(ch).Name, "-")[0]
	v, d := srView(t, e, word, false)
	v.setTab(srTabChannels)
	d.until(t, "channels", func() bool { return !v.loading && len(v.chans) > 0 })
	i := srChanAt(t, e, v)
	hit := v.chans[i]
	x := srJoined(d.scan())
	members := nsSearch.A("{count, plural, =1 {# member} other {# members}}", map[string]any{"count": hit.NumMembers})
	if !strings.Contains(x, "Joined") || !strings.Contains(x, members) {
		t.Fatalf("metadata Joined / %q not drawn: %q", members, x)
	}
	if strings.Contains(x, "Open in Home") || strings.Contains(x, "View channel") {
		t.Fatalf("actions drawn without the pointer: %q", x)
	}
	gtx := srTestGtx()
	px := v.padX(gtx, d.size.X)
	cw := d.size.X - 2*px
	y0, ok := v.srChanRowY(gtx, i)
	if !ok {
		t.Fatalf("row %d isn't on screen", i)
	}
	srMoveTo(d, px+cw/2, y0+40)
	x = srJoined(d.scan())
	for _, want := range []string{"Open in Home", "Joined", "View channel"} {
		if !strings.Contains(x, want) {
			t.Errorf("hover: %q not drawn: %q", want, x)
		}
	}
	s := v.chanState(v.chans[i])
	b := v.chanButtons(gtx, e.h.Theme(), i, cw, s, "Joined")
	jx, jy := px+b.join.Min.X+b.join.Dx()/2, y0+b.join.Min.Y+b.join.Dy()/2
	srMoveTo(d, jx, jy)
	if x := srJoined(d.scan()); !strings.Contains(x, "Leave") || strings.Contains(x, "View channel") {
		t.Errorf("over the button: want Leave and no View channel: %q", x)
	}
	srClickAt(d, jx, jy)
	d.until(t, "conversations.leave", func() bool { return e.fs.CallCount("conversations.leave") == 1 && !v.chans[i].IsMember })
	e.h.mu.Lock()
	early := len(e.h.navs)
	e.h.mu.Unlock()
	if early != 0 {
		t.Errorf("Leave navigated %d times", early)
	}
	s = v.chanState(v.chans[i])
	if !s.temp {
		t.Fatalf("a public channel without the viewer isn't OtvL-eligible: %+v", s)
	}
	b = v.chanButtons(gtx, e.h.Theme(), i, cw, s, "Join")
	srMoveTo(d, px+b.caret.Min.X+b.caret.Dx()/2, y0+b.caret.Min.Y+b.caret.Dy()/2)
	if x := srJoined(d.scan()); !strings.Contains(x, "Join") {
		t.Errorf("after leaving: no Join: %q", x)
	}
	srClickAt(d, px+b.caret.Min.X+b.caret.Dx()/2, y0+b.caret.Min.Y+b.caret.Dy()/2)
	m := srMenu(e.h)
	if m == nil || strings.Join(srLabels(m.items), "|") != "# Join…|Just for today|For 48 hours|For 1 week" {
		t.Fatalf("the caret's menu %v", m)
	}
	jx, jy = px+b.join.Min.X+b.join.Dx()/2, y0+b.join.Min.Y+b.join.Dy()/2
	srClickAt(d, jx, jy)
	d.until(t, "conversations.join", func() bool { return e.fs.CallCount("conversations.join") == 1 && v.chans[i].IsMember })
	// the row and Open in Home open the channel
	srClickAt(d, px+200, y0+40)
	b = v.chanButtons(gtx, e.h.Theme(), i, cw, v.chanState(v.chans[i]), "Joined")
	srClickAt(d, px+b.open.Min.X+5, y0+b.open.Min.Y+5)
	e.h.mu.Lock()
	navs := append([]string(nil), e.h.navs...)
	e.h.mu.Unlock()
	if len(navs) != 2 || navs[0] != "c/"+hit.ID || navs[1] != "c/"+hit.ID {
		t.Errorf("row and Open in Home navigated %q", navs)
	}
}

// #general: "Required" and its tooltip instead of the buttons.
func testSearchRowsChannelRequired(t *testing.T) {
	e := srNewEnv(t, false)
	v, d := srView(t, e, "announcements", false)
	v.setTab(srTabChannels)
	d.until(t, "channels", func() bool { return !v.loading && len(v.chans) > 0 })
	s := v.chanState(v.chans[0])
	if s.inaction != "Required" || s.canLeave {
		t.Fatalf("#general: %+v", s)
	}
	gtx := srTestGtx()
	px := v.padX(gtx, d.size.X)
	cw := d.size.X - 2*px
	d.scan()
	y0, _ := v.srChanRowY(gtx, 0)
	srMoveTo(d, px+cw/2, y0+50)
	var x string
	d.until(t, "Required under the pointer", func() bool {
		x = srJoined(d.scan())
		return strings.Contains(x, "Required ")
	})
	if strings.Contains(x, "Open in Home") || !strings.Contains(x, "View channel") {
		t.Errorf("hover over #general: %q", x)
	}
}

// The People tab: a grid of profile cards; a click opens the profile.
func TestSearchRowsPeople(t *testing.T) {
	e := srNewEnv(t, false)
	v, d := srView(t, e, fakeslack.SearchPeopleWord, false)
	v.setTab(srTabPeople)
	d.until(t, "people", func() bool { return !v.loading && len(v.people) > 4 })
	x := srJoined(d.scan())
	for _, u := range v.people[:4] { // MemberProfileBaseEntity's name: the real name
		if !strings.Contains(x, pfRealName(u)) {
			t.Errorf("%q not drawn: %q", pfRealName(u), x)
		}
	}
	var opened string
	old := OpenFullProfile
	OpenFullProfile = func(id string) { opened = id }
	t.Cleanup(func() { OpenFullProfile = old })
	gtx := srTestGtx()
	px := v.padX(gtx, d.size.X)
	_, cell := srPeopleGrid(gtx, d.size.X-2*px)
	srClickAt(d, px+cell+dp(gtx, 20)+cell/2, v.listY+50) // the second card
	if opened != v.people[1].ID {
		t.Errorf("the second card opened %q, want %s", opened, v.people[1].ID)
	}
}

// OmniswitcherContent: Give feedback, or with a feedback opt-out "Results
// feel off? Learn more", which closes the search for the help article.
func TestSearchResultsFeelOff(t *testing.T) {
	for raw, want := range map[string]bool{"true": true, "false": false, `""`: false, `"0"`: true, "0": false, "1": true, "null": false, "{}": true} {
		if got := srTruthy(json.RawMessage(raw)); got != want {
			t.Errorf("srTruthy(%s) = %v", raw, got)
		}
	}
	e := srNewEnv(t, false)
	p := NewSearchPopover(e.h, "", image.Rectangle{})
	d := &srDrv{size: image.Pt(1280, 800), w: p}
	x := srJoined(d.scan())
	if !strings.Contains(x, "Give feedback") || strings.Contains(x, "Results feel off?") {
		t.Fatalf("default: %q", x)
	}
	for _, k := range []string{"has_hipaa_compliance", "ml_opt_out", "search_feedback_opt_out"} {
		e.h.a.SetTeamPrefs(map[string]json.RawMessage{k: json.RawMessage("true")})
		x = srJoined(d.scan())
		if strings.Contains(x, "Give feedback") || !strings.Contains(x, "Results feel off? ") || !strings.Contains(x, "Learn more") {
			t.Errorf("%s: %q", k, x)
		}
	}
	var got string
	old := srOpenHelp
	srOpenHelp = func(_ Host, u string) { got = u }
	t.Cleanup(func() { srOpenHelp = old })
	p.learnMore.Click()
	d.frame()
	if got != srSearchHelpArticle || !p.Dismissed() {
		t.Errorf("Learn more opened %q, dismissed %v", got, p.Dismissed())
	}
}

// Light and dark PNGs of the rows, their hover states and the footer.
func testSearchRowsShots(t *testing.T) {
	dir := os.Getenv("SEARCH_SHOTS_DIR")
	if dir == "" {
		t.Skip("SEARCH_SHOTS_DIR not set")
	}
	shot := func(d *srDrv, name string) {
		t.Helper()
		w, err := headless.NewWindow(d.size.X, d.size.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		defer w.Release()
		d.frame()
		d.frame()
		if err := w.Frame(&d.ops); err != nil {
			t.Fatalf("gpu frame: %v", err)
		}
		img := image.NewRGBA(image.Rect(0, 0, d.size.X, d.size.Y))
		if err := w.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		e := srNewEnv(t, dark)
		gtx := srTestGtx()

		vf, df := srView(t, e, fakeslack.SearchWord, dark)
		vf.setTab(srTabFiles)
		df.until(t, "files", func() bool { return !vf.loading && len(vf.files) > 0 })
		shot(df, "rows-files-"+mode)
		px := vf.padX(gtx, df.size.X)
		srMoveTo(df, px+300, vf.listY+30)
		shot(df, "rows-files-hover-"+mode)

		ch := e.fs.ChannelIDs()[1]
		word := strings.Split(e.h.a.ConvRef(ch).Name, "-")[0]
		vc, dc := srView(t, e, word, dark)
		vc.setTab(srTabChannels)
		dc.until(t, "channels", func() bool { return !vc.loading && len(vc.chans) > 0 })
		shot(dc, "rows-channels-"+mode)
		i := srChanAt(t, e, vc)
		y0, _ := vc.srChanRowY(gtx, i)
		srMoveTo(dc, px+400, y0+40)
		shot(dc, "rows-channels-hover-"+mode)
		cw := dc.size.X - 2*px
		b := vc.chanButtons(gtx, e.h.Theme(), i, cw, vc.chanState(vc.chans[i]), "Joined")
		srMoveTo(dc, px+b.join.Min.X+10, y0+b.join.Min.Y+10)
		shot(dc, "rows-channels-leave-"+mode)

		vg, dg := srView(t, e, "announcements", dark)
		vg.setTab(srTabChannels)
		dg.until(t, "#general", func() bool { return !vg.loading && len(vg.chans) > 0 })
		gy, _ := vg.srChanRowY(gtx, 0)
		srMoveTo(dg, px+300, gy+40)
		shot(dg, "rows-channels-required-"+mode)

		vp, dpp := srView(t, e, fakeslack.SearchPeopleWord, dark)
		vp.setTab(srTabPeople)
		dpp.until(t, "people", func() bool { return !vp.loading && len(vp.people) > 0 })
		shot(dpp, "rows-people-"+mode)
		srMoveTo(dpp, px+60, vp.listY+40)
		shot(dpp, "rows-people-hover-"+mode)

		e.h.a.SetTeamPrefs(map[string]json.RawMessage{"search_feedback_opt_out": json.RawMessage("true")})
		pop := NewSearchPopover(e.h, "", image.Rectangle{})
		dpo := &srDrv{size: image.Pt(1280, 800), w: pop, dark: dark}
		dpo.frame()
		shot(dpo, "rows-popover-feel-off-"+mode)
		e.h.a.SetExperimentGroup("a11y_underline_button_link", "on")
		e.h.a.S.Lock()
		e.h.a.S.Prefs.UnderlineLinks = true
		e.h.a.S.Unlock()
		shot(dpo, "rows-popover-feel-off-underline-"+mode)
	}
}

// gap-w24 (docs/GAPS-2026-11-12.md W24, gap 10), against Slack's CDN build
// fa938a086569: in:'s group DMs and workspaces (ltuT
// searchChannelsMembersAndWorkspaces; channel sections never show), the
// Title and Location selects' search field (4TgK / K4vW over 1Vs3
// SearchFilterSearchSelect), the messages sort's server override
// (sort_forced_to_recent, disable_sort_override), a hidden person's
// result cards (Wzwx isMsgFromHiddenSender) and the result menu's save
// and reminder rows (oMi4, ih0g). With SEARCH_SHOTS_DIR set,
// testSearchW24Shots writes light and dark PNGs. Fake Slack only.

// srNewEnvSize is srNewEnv on a workspace of size sz.
func srNewEnvSize(t *testing.T, sz fakeslack.Size, dark bool) *srEnv {
	t.Helper()
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	noNet := func(context.Context, string) ([]byte, error) { return nil, errors.New("no network in tests") }
	th := theme.New(dark)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	srResetRecents()
	t.Cleanup(srResetRecents)
	return &srEnv{h: &tzHost{a: a, th: th, im: imgcache.New(noNet, "", nil)}, fs: fs}
}

var srGroupDMSize = fakeslack.Size{Emoji: 50, Users: 30, Channels: 8, DMs: 2, Usergroups: 2, History: 5, GroupDMs: true}

// srKnowGroupDMUsers loads the group DMs' members, as the sidebar does
// for its rows.
func srKnowGroupDMUsers(t *testing.T, e *srEnv) {
	t.Helper()
	var ids []string
	for _, u := range e.fs.GroupDMUsers() {
		ids = append(ids, u.ID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e.h.a.EnsureUsers(ctx, ids)
}

func srItemIDs(items []srACItem, k srACItemKind) []string {
	var out []string
	for _, it := range items {
		if it.kind == k {
			out = append(out, it.id)
		}
	}
	return out
}

// in: offers group DMs (filterMpims: every one with no query, else each
// word matching a member) after the ranked people and channels, then the
// viewer's workspace; never a sidebar section. A pick is the filter
// formatChannelInsertData / formatWorkspaceInsertData make, sent as
// InQuerySuggestionToken's "<#G…>" / "<T…>", and those refs read back as
// the same tokens.
func testSearchInCompleterGroupDMsAndWorkspaces(t *testing.T) {
	e := srNewEnvSize(t, srGroupDMSize, false)
	srKnowGroupDMUsers(t, e)
	rk := newSRACRanker(e.h)
	if rk == nil {
		t.Fatal("no ranker")
	}
	gdmUsers := e.fs.GroupDMUsers()
	all := rk.rankIn("", nil, nil)
	mp := srItemIDs(all, srAIMpim)
	for _, id := range []string{fakeslack.GroupDMNamedID, fakeslack.GroupDMPlainID, fakeslack.GroupDMConnectID, fakeslack.GroupDMBigID} {
		if !slices.Contains(mp, id) {
			t.Errorf("no query: group DM %s missing (%q)", id, mp)
		}
	}
	if got := srItemIDs(all, srAITeam); !slices.Equal(got, []string{fakeslack.TeamID}) {
		t.Errorf("workspaces %q, want the viewer's %s", got, fakeslack.TeamID)
	}
	// SearcherSorter: group DMs after the rest, the team in the second tier
	first := slices.IndexFunc(all, func(it srACItem) bool { return it.kind == srAIMpim })
	for i, it := range all {
		if i > first && it.kind != srAIMpim && it.kind != srAITeam {
			t.Errorf("row %d (%s %q) after the group DMs", i, it.id, it.label)
			break
		}
	}
	if all[len(all)-1].kind != srAITeam {
		t.Errorf("last row %+v, want the workspace", all[len(all)-1])
	}
	// the fifth member is only in the big group DM; two words must both match
	only := gdmUsers[3].Name
	if got := srItemIDs(rk.rankIn(only, nil, nil), srAIMpim); !slices.Equal(got, []string{fakeslack.GroupDMBigID}) {
		t.Errorf("%q: group DMs %q, want only the big one", only, got)
	}
	two := gdmUsers[0].Name + " " + gdmUsers[3].Name
	if got := srItemIDs(rk.rankIn(two, nil, nil), srAIMpim); !slices.Equal(got, []string{fakeslack.GroupDMBigID}) {
		t.Errorf("%q: group DMs %q", two, got)
	}
	// with every word matching, fewer members sort first
	if got := srItemIDs(rk.rankIn(gdmUsers[0].Name+","+gdmUsers[1].Name, nil, nil), srAIMpim); len(got) != 4 || got[3] != fakeslack.GroupDMBigID {
		t.Errorf("two members of all four: %q, want the big one last", got)
	}
	if got := srItemIDs(rk.rankIn("zzqqxx", nil, nil), srAIMpim); len(got) != 0 {
		t.Errorf("no member matches: %q", got)
	}
	snap := e.h.a.Snapshot()
	tname := snap.Team.Name
	if tname == "" {
		t.Fatal("the fake team has no name")
	}
	if got := srItemIDs(rk.rankIn(strings.ToLower(tname[:3]), nil, nil), srAITeam); len(got) != 1 {
		t.Errorf("%q: workspaces %q", tname[:3], got)
	}
	if got := srItemIDs(rk.rankIn("zzqqxx", nil, nil), srAITeam); len(got) != 0 {
		t.Errorf("zzqqxx: workspaces %q", got)
	}

	// the picks
	m := srACMatch{kind: srACFilter, typ: "in", mod: "in:"}
	var big, team srACItem
	for _, it := range all {
		switch {
		case it.id == fakeslack.GroupDMBigID:
			big = it
		case it.kind == srAITeam:
			team = it
		}
	}
	cv, _ := e.h.a.Conv(fakeslack.GroupDMBigID)
	title := convTitle(e.h, cv)
	if big.label != title || strings.HasPrefix(title, "mpdm-") {
		t.Errorf("group DM row %q, want the members' names %q", big.label, title)
	}
	if tok := srACPick(m, big); tok.label != "in:"+title || tok.req != "in:<#"+fakeslack.GroupDMBigID+">" || tok.icon != "lock-filled" {
		t.Errorf("group DM pick %+v", tok)
	}
	if tok := srACPick(m, team); tok.label != "in:"+tname || tok.req != "in:<"+fakeslack.TeamID+">" || tok.icon != "channel" {
		t.Errorf("workspace pick %+v", tok)
	}
	neg := srACMatch{kind: srACFilter, typ: "in", mod: "-in:"}
	if tok := srACPick(neg, team); tok.mod != "-in" || tok.req != "-in:<"+fakeslack.TeamID+">" {
		t.Errorf("-in: workspace pick %+v", tok)
	}
	// the display query
	if text, toks := srDisplayQuery(e.h, "in:<#"+fakeslack.GroupDMBigID+"> deploy"); text != "in:"+title+" deploy" || len(toks) != 1 || toks[0].icon != "lock-filled" {
		t.Errorf("group DM ref reads %q %+v", text, toks)
	}
	if text, toks := srDisplayQuery(e.h, "in:<"+fakeslack.TeamID+"> deploy"); text != "in:"+tname+" deploy" || len(toks) != 1 || toks[0].req != "in:<"+fakeslack.TeamID+">" {
		t.Errorf("workspace ref reads %q %+v", text, toks)
	}
	if text, toks := srDisplayQuery(e.h, "<"+fakeslack.TeamID+"> deploy"); text != "<"+fakeslack.TeamID+"> deploy" || len(toks) != 0 {
		t.Errorf("a bare <T…> became %q %+v", text, toks)
	}

	// the popover's menu draws both rows
	p := NewSearchPopover(e.h, "", image.Rectangle{})
	d := &srDrv{size: image.Pt(1280, 800), w: p}
	d.frame()
	d.frame()
	srType(d, p, "in:"+gdmUsers[3].Name)
	d.until(t, "the in: menu", func() bool {
		return p.ac.open && slices.Contains(srItemIDs(p.ac.items, srAIMpim), fakeslack.GroupDMBigID)
	})
	if x := d.scan(); !srHas(x, title) {
		t.Errorf("the group DM row isn't drawn: %q", x)
	}
}

// SearchFilterSearchSelect for Title and Location: the placeholder, the
// chosen values, Clear all past one and five Suggestions without a
// query; with one, the facets the fuzzy matcher scores (by score) and the
// query itself, 200 ms after the last keystroke; a row toggles its value
// and the popover stays open.
func testSearchFacetSelectLikeSlack(t *testing.T) {
	facets := []core.Facet{{Value: "Brooklyn, NY"}, {Value: "London"}, {Value: "Remote"}, {Value: "Lisbon"},
		{Value: "Berlin"}, {Value: "Boston"}, {Value: "Bogotá"}}
	if got := srFacetSearch(facets, "lon"); !slices.Equal(got, []string{"London"}) {
		t.Errorf("lon: %q", got)
	}
	if got := srFacetSearch(facets, "b"); len(got) != 4 || got[0] != "Brooklyn, NY" {
		t.Errorf("b: %q", got)
	}
	label := func(rows []srFacetRow) []string {
		var out []string
		for _, r := range rows {
			switch r.kind {
			case srFRHeading:
				out = append(out, "# "+r.value)
			case srFRClear:
				out = append(out, "x "+r.value)
			default:
				out = append(out, r.value)
			}
		}
		return out
	}
	if got := label(srFacetRows(nil, facets, "", nil)); !slices.Equal(got,
		[]string{"# Suggestions", "Brooklyn, NY", "London", "Remote", "Lisbon", "Berlin"}) {
		t.Errorf("nothing chosen: %q", got)
	}
	if got := label(srFacetRows([]string{"London", "Paris"}, facets, "", nil)); !slices.Equal(got,
		[]string{"London", "Paris", "x Clear all", "# Suggestions", "Brooklyn, NY", "Remote", "Lisbon", "Berlin"}) {
		t.Errorf("two chosen: %q", got)
	}
	if got := label(srFacetRows(nil, facets, "lon", []string{"London"})); !slices.Equal(got, []string{"London", "lon"}) {
		t.Errorf("a query: %q (want the hits, then the echo row)", got)
	}

	e := srNewEnv(t, false)
	v, d := srView(t, e, fakeslack.SearchPeopleWord, false)
	v.setTab(srTabPeople)
	d.until(t, "people", func() bool { return !v.loading && len(v.people) > 0 && len(v.facetLocs) > 0 })
	v.locationMenu(srTestGtx())
	s, ok := lastShown[*srFacetSelect](e.h)
	if !ok {
		t.Fatal("Location opened no select")
	}
	d.over = func(gtx layout.Context) { s.Layout(gtx) }
	x := d.scan()
	if !srHas(x, "Ex. New York") || !srHas(x, "Suggestions") {
		t.Errorf("Location select: %q", x)
	}
	loc := ""
	for _, r := range s.rows {
		if r.kind == srFROption {
			loc = r.value
			break
		}
	}
	if !slices.Contains(fakeslack.SearchLocations, loc) {
		t.Fatalf("first suggestion %q", loc)
	}
	// type part of it: the hits arrive after the debounce, the echo row last
	q := strings.ToLower(loc[:3])
	s.ed.SetText(q)
	d.frame()
	if s.query != q || len(s.hits) != 0 {
		t.Errorf("the search ran before its 200 ms: hits %q", s.hits)
	}
	d.until(t, "the hits", func() bool { return len(s.hits) > 0 })
	d.frame()
	if got := label(s.rows); len(got) < 2 || got[0] != loc || got[len(got)-1] != q {
		t.Errorf("%q: rows %q", q, got)
	}
	s.pick(0)
	if !slices.Equal(v.locs, []string{loc}) || s.Dismissed() {
		t.Errorf("after a pick: locs %q, dismissed %v", v.locs, s.Dismissed())
	}
	d.until(t, "one location", func() bool { return !v.loading })
	forms := e.fs.SearchForms("search.modules.people")
	if got := forms[len(forms)-1].Get("profile_location"); got != loc {
		t.Errorf("profile_location %q, want %q", got, loc)
	}
	// the echo row adds a value nobody has; a chosen row's click takes it off
	s.pick(len(s.rows) - 1)
	if !slices.Equal(v.locs, []string{loc, q}) {
		t.Errorf("echo row: locs %q", v.locs)
	}
	s.pick(0)
	if !slices.Equal(v.locs, []string{q}) {
		t.Errorf("unpicked: locs %q", v.locs)
	}
	s.Dismiss()

	// Title's placeholder
	v.titleMenu(srTestGtx())
	ts, _ := lastShown[*srFacetSelect](e.h)
	d.over = func(gtx layout.Context) { ts.Layout(gtx) }
	if x := d.scan(); !srHas(x, "Ex. Director") {
		t.Errorf("Title select: %q", x)
	}
	d.over = nil
}

// sort_forced_to_recent: the server sorted newest first, so the select
// shows Newest (with its check); picking Most relevant sends
// disable_sort_override once, and the next search doesn't.
func testSearchSortForcedToRecentLikeSlack(t *testing.T) {
	e := srNewEnv(t, false)
	e.fs.SetSortForcedToRecent(true)
	v, d := srView(t, e, fakeslack.SearchWord, false)
	if !v.sortState.forced || v.sortBy != "score" {
		t.Fatalf("state %+v sort %q", v.sortState, v.sortBy)
	}
	if x := d.scan(); !srHas(x, "Newest") || srHas(x, "Most relevant (default)") {
		t.Errorf("forced: the select reads %q", x)
	}
	v.sortMenu(srTestGtx())
	m := srMenu(e.h)
	for _, it := range m.items {
		if it.Checked != (it.Label == "Newest") {
			t.Errorf("forced: %q checked %v", it.Label, it.Checked)
		}
	}
	for _, it := range m.items {
		if it.Label == "Most relevant (default)" {
			it.Do()
		}
	}
	m.Dismiss()
	d.until(t, "the relevant search", func() bool { return !v.loading })
	forms := e.fs.SearchForms("search.modules.messages")
	last := forms[len(forms)-1]
	if last.Get("disable_sort_override") != "true" || last.Get("sort") != "score" {
		t.Errorf("Most relevant: sort %q disable_sort_override %q", last.Get("sort"), last.Get("disable_sort_override"))
	}
	if v.sortState.forced || v.sortState.noOverride {
		t.Errorf("after the answer: %+v", v.sortState)
	}
	if x := d.scan(); !srHas(x, "Most relevant (default)") {
		t.Errorf("not forced: the select reads %q", x)
	}
	v.search(1)
	d.until(t, "the next search", func() bool { return !v.loading })
	forms = e.fs.SearchForms("search.modules.messages")
	if forms[len(forms)-1].Has("disable_sort_override") {
		t.Error("the next search still sends disable_sort_override")
	}
	if !v.sortState.forced {
		t.Error("the next answer forced the sort again, but the state didn't follow")
	}

	// search in channel: the same select state, its request too
	ch := e.fs.ChannelIDs()[0]
	sc := NewSearchInChannel(e.h, ch)
	dc := &srDrv{size: image.Pt(420, 800), w: sc}
	sc.Search(fakeslack.SearchWord)
	dc.until(t, "the in-channel search", func() bool { return !sc.loading })
	if !sc.sortSt.forced {
		t.Fatal("in channel: not forced")
	}
	if x := dc.scan(); !srHas(x, "Newest") {
		t.Errorf("in channel, forced: %q", x)
	}
	sc.sortSt.picked("score")
	sc.Search(sc.query)
	dc.until(t, "the in-channel relevant search", func() bool { return !sc.loading })
	forms = e.fs.SearchForms("search.modules.messages")
	if last := forms[len(forms)-1]; last.Get("search_context") != "search_in_channel" || last.Get("disable_sort_override") != "true" {
		t.Errorf("in channel, Most relevant: %v", last)
	}
}

// srHideFirstSender hides the first result's sender (hidden_users) and
// returns them.
func srHideFirstSender(t *testing.T, e *srEnv, msgs []core.Message) string {
	t.Helper()
	who := ""
	for _, m := range msgs {
		if m.User != "" && m.User != e.h.a.Self().ID {
			who = m.User
			break
		}
	}
	if who == "" {
		t.Fatal("no other sender in the results")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.h.a.HideUser(ctx, who, ""); err != nil {
		t.Fatal(err)
	}
	return who
}

// A hidden person's result: no header (sender, channel, time), the
// HiddenMessageBody line without Show anyway, the hidden avatar.
func testSearchHiddenSenderCardsLikeSlack(t *testing.T) {
	e := srNewEnv(t, false)
	v, d := srView(t, e, fakeslack.SearchWord, false)
	if len(v.msgs) == 0 {
		t.Fatal("no results")
	}
	who := srHideFirstSender(t, e, v.msgs)
	x := d.scan()
	joined := strings.Join(x, "") // the contents are drawn word by word
	for _, want := range []string{"This message is hidden", "You’re hiding messages from this person."} {
		if !strings.Contains(joined, want) {
			t.Errorf("%q not drawn: %q", want, x)
		}
	}
	if srHas(x, "Show anyway") {
		t.Error("search drew Show anyway (renderShowMessageLink false)")
	}
	for i := range v.msgs {
		if v.msgs[i].User == who && !srHiddenSender(e.h, &v.msgs[i]) {
			t.Errorf("result %d isn't from a hidden sender", i)
		}
	}
	// search in channel
	ch := v.msgs[0].Channel
	sc := NewSearchInChannel(e.h, ch)
	dc := &srDrv{size: image.Pt(420, 800), w: sc}
	sc.Search(fakeslack.SearchWord)
	dc.until(t, "the in-channel search", func() bool { return !sc.loading })
	hid := slices.ContainsFunc(sc.msgs, func(m core.Message) bool { return m.User == who })
	if x := dc.scan(); hid != srHas(x, "This message is hidden") {
		t.Errorf("in channel (a hidden sender's result: %v): %q", hid, x)
	}
}

// The result menu's save and reminder rows follow the message's saved
// metadata as the message menu's do (oMi4, ih0g).
func testSearchResultMenuLaterRowsLikeSlack(t *testing.T) {
	h := hcEnv(t)
	a := h.Core()
	m := mkMsg(false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows := func() (string, string) {
		items := srResultItems(h, m)
		return items[0].Label, items[1].Label
	}
	check := func(stage, save, remind string) {
		t.Helper()
		s, r := rows()
		if s != save || r != remind {
			t.Errorf("%s: %q / %q, want %q / %q", stage, s, r, save, remind)
		}
		if items := srResultItems(h, m); items[0].Icon != SaveActionFor(a, &m).Icon {
			t.Errorf("%s: save icon %q", stage, items[0].Icon)
		}
	}
	check("not saved", "Add to saved", "Add a reminder")
	if err := a.Save(ctx, m.Channel, m.TS, 0); err != nil {
		t.Fatal(err)
	}
	check("saved", "Remove from Saved", "Add a reminder")
	if err := a.MoveToTodos(ctx, m.Channel, m.TS, 0); err != nil {
		t.Fatal(err)
	}
	check("a to-do", "Move to Saved", "Edit reminder")
	// the save row's click is RunSaveAction's: "To-do moved to Saved"
	srResultItems(h, m)[0].Do()
	slUntil(t, 10*time.Second, "the toast", func() { drain() }, func() bool {
		return slices.Contains(h.toastList(), "To-do moved to Saved")
	})
}

// Light and dark PNGs: a hidden person's card, in:'s group DM and
// workspace rows, the Location select with a query.
func testSearchW24Shots(t *testing.T) {
	dir := os.Getenv("SEARCH_SHOTS_DIR")
	if dir == "" {
		t.Skip("SEARCH_SHOTS_DIR not set")
	}
	shot := func(d *srDrv, name string) {
		t.Helper()
		w, err := headless.NewWindow(d.size.X, d.size.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		defer w.Release()
		d.frame()
		d.frame()
		if err := w.Frame(&d.ops); err != nil {
			t.Fatalf("gpu frame: %v", err)
		}
		img := image.NewRGBA(image.Rect(0, 0, d.size.X, d.size.Y))
		if err := w.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		e := srNewEnvSize(t, srGroupDMSize, dark)
		srKnowGroupDMUsers(t, e)
		v, d := srView(t, e, fakeslack.SearchWord, dark)
		srHideFirstSender(t, e, v.msgs)
		shot(d, "w24-search-hidden-sender-"+mode)

		p := NewSearchPopover(e.h, "", image.Rectangle{})
		dpo := &srDrv{size: image.Pt(1280, 800), w: p, dark: dark}
		dpo.frame()
		dpo.frame()
		srType(dpo, p, "in:")
		dpo.until(t, "the in: menu", func() bool {
			return p.ac.open && len(srItemIDs(p.ac.items, srAITeam)) > 0
		})
		// scroll to the group DMs and the workspace at the end (selected)
		p.ac.sel, p.ac.pseudo, p.ac.scroll = len(p.ac.items)-1, false, true
		shot(dpo, "w24-search-in-groupdms-"+mode)

		vp, dpe := srView(t, e, fakeslack.SearchPeopleWord, dark)
		vp.setTab(srTabPeople)
		dpe.until(t, "people", func() bool { return !vp.loading && len(vp.people) > 0 && len(vp.facetLocs) > 0 })
		vp.locs = []string{vp.facetLocs[0].Value}
		vp.search(1)
		dpe.until(t, "a location", func() bool { return !vp.loading })
		vp.locationMenu(srTestGtx())
		s, _ := lastShown[*srFacetSelect](e.h)
		dpe.over = func(gtx layout.Context) { s.Layout(gtx) }
		shot(dpe, "w24-search-location-select-"+mode)
		s.ed.SetText(strings.ToLower(vp.facetLocs[0].Value[:2]))
		dpe.until(t, "the hits", func() bool { return len(s.hits) > 0 })
		shot(dpe, "w24-search-location-query-"+mode)
		dpe.over = nil
	}
}

// gap-w5: setText (↑ / ↓ onto a query suggestion shows its text in the
// box without a new search; other rows and none put the user's query back;
// the pointer and the caret keys leave the box alone) and the footer's
// offline notice (isClientOnline false: the notice in place of the key
// hints and the feedback link).

// srIndexOf is the first row of kind k titled title (-1: none).
func srIndexOf(p *SearchPopover, k srRowKind, title string) int {
	for i := range p.rows {
		if p.rows[i].kind == k && p.rows[i].title == title {
			return i
		}
	}
	return -1
}

func testSearchSetText(t *testing.T) {
	e := srNewEnv(t, false)
	ch := e.fs.ChannelIDs()[1]
	cn := e.h.a.ConvRef(ch).Name
	e.fs.SetSearchHistory("alpha launch", "roadmap in:<#"+ch+"|"+cn+">")

	// history mode: the recent searches
	p := NewSearchPopover(e.h, "", image.Rectangle{})
	d := &srDrv{size: image.Pt(1280, 800), w: p}
	d.until(t, "the snapshot", func() bool { return p.snapOK })
	p.history.Click()
	d.until(t, "the history rows", func() bool { return len(srTitles(p.rows, srRQuery)) == 2 })
	rows := srTitles(p.rows, srRQuery)
	seq := p.seq

	// ↓ picks the newest, and the box shows it
	d.press(key.NameDownArrow)
	r := p.rows[p.sel]
	if !p.picked || r.kind != srRQuery {
		t.Fatalf("↓ picked %v %+v", p.picked, r)
	}
	if got := p.ed.Text(); got != r.title || p.query != r.title {
		t.Errorf("box %q (query %q), want the recent search %q", got, p.query, r.title)
	}
	if p.userQuery() != "" || !p.uqOn {
		t.Errorf("user query %q (shown %v), want the empty one kept", p.userQuery(), p.uqOn)
	}
	if p.seq != seq || !slices.Equal(srTitles(p.rows, srRQuery), rows) || !p.histMode {
		t.Errorf("setText started a search (seq %d → %d) or changed the rows %q", seq, p.seq, srTitles(p.rows, srRQuery))
	}
	if g := p.ghostText(); g != " — Search" {
		t.Errorf("ghost %q, want \" — Search\" after the shown query", g)
	}

	// the other one: its in: ref is a token in the box
	d.press(key.NameDownArrow)
	r = p.rows[p.sel]
	if r.kind != srRQuery {
		t.Fatalf("second ↓ on %+v", r)
	}
	want, toks := srDisplayQuery(e.h, r.id)
	if p.ed.Text() != want || len(p.tokens) != len(toks) {
		t.Errorf("box %q with %d tokens, want %q with %d", p.ed.Text(), len(p.tokens), want, len(toks))
	}
	if strings.Contains(r.id, "<#") && len(p.tokens) != 1 {
		t.Errorf("the in: ref isn't a token: %d tokens", len(p.tokens))
	}

	// past the end: nothing selected, the user's (empty) query back
	d.press(key.NameDownArrow)
	if p.picked || p.ed.Text() != "" || p.uqOn || len(p.tokens) != 0 {
		t.Errorf("past the end: picked %v box %q shown %v tokens %d", p.picked, p.ed.Text(), p.uqOn, len(p.tokens))
	}
	// ↑ from nothing picks the last
	d.press(key.NameUpArrow)
	if p.rows[p.sel].kind != srRQuery || p.ed.Text() != SearchDisplayText(e.h, p.rows[p.sel].id) {
		t.Errorf("↑ box %q on %+v", p.ed.Text(), p.rows[p.sel])
	}

	// the pointer (onMouseMove: setText false) picks without the text
	d.press(key.NameDownArrow) // none again
	first := srIndexOf(p, srRQuery, rows[0])
	p.pick(first)
	d.frame()
	if p.ed.Text() != "" {
		t.Errorf("a pointer pick changed the box to %q", p.ed.Text())
	}

	// the caret keys: nothing selected, the shown text stays
	p.unpick()
	d.press(key.NameDownArrow)
	shown := p.ed.Text()
	d.press(key.NameLeftArrow)
	if p.picked || p.ed.Text() != shown {
		t.Errorf("← picked %v box %q, want nothing picked and %q kept", p.picked, p.ed.Text(), shown)
	}

	// typing makes what the box shows the user's query: a new search
	d.press(key.NameDownArrow) // the first again
	srType(d, p, " x")
	if p.uqOn || p.userQuery() != rows[0]+" x" || p.seq == seq {
		t.Errorf("after typing: shown %v user query %q seq %d", p.uqOn, p.userQuery(), p.seq)
	}

	// Enter on a shown recent search runs it
	p = NewSearchPopover(e.h, "", image.Rectangle{})
	d = &srDrv{size: image.Pt(1280, 800), w: p}
	d.until(t, "the snapshot again", func() bool { return p.snapOK })
	p.history.Click()
	d.until(t, "the history rows again", func() bool { return len(srTitles(p.rows, srRQuery)) == 2 })
	d.press(key.NameDownArrow)
	q := p.rows[p.sel].id
	d.press(key.NameReturn)
	if n := len(e.h.navs); n == 0 || e.h.navs[n-1] != "search?q="+url.QueryEscape(q) {
		t.Errorf("Enter navigated %q, want the recent search %q", e.h.navs, q)
	}

	// typing: ↓ onto a conversation keeps the typed text; the "Show
	// results for" row's replacement is the typed text too
	tp := NewSearchPopover(e.h, cn, image.Rectangle{})
	d = &srDrv{size: image.Pt(1280, 800), w: tp}
	d.until(t, "the typed rows", func() bool {
		return tp.snapOK && slices.ContainsFunc(tp.rows, func(r srRow) bool { return r.kind == srRShow })
	})
	for range len(tp.rows) + 1 {
		d.press(key.NameDownArrow)
		if tp.ed.Text() != cn || tp.uqOn {
			t.Fatalf("↓ onto %+v: box %q shown %v, want %q", tp.rows[tp.sel], tp.ed.Text(), tp.uqOn, cn)
		}
	}
}

func testSearchOfflineNotice(t *testing.T) {
	e := srNewEnv(t, false)
	online := true
	old := srClientOnline
	srClientOnline = func(Host) bool { return online }
	t.Cleanup(func() { srClientOnline = old })

	p := NewSearchPopover(e.h, fakeslack.SearchWord, image.Rectangle{})
	d := &srDrv{size: image.Pt(1280, 800), w: p}
	d.until(t, "suggestions", func() bool { return p.snapOK && len(p.rows) > 0 })
	g := d.gtx()
	if h := p.footerH(g, e.h.Theme(), 649); h != 45 {
		t.Errorf("online footer %d, want 45", h)
	}
	if x := d.scan(); !srHas(x, "Select") || !srHas(x, "Give feedback") || srHas(x, "connection.") {
		t.Errorf("online footer %q", x)
	}

	online = false
	x := d.scan()
	// drawn word by word: "No" "connection." (bold) "Search" … "limited."
	if !srHas(x, "No") || !srHas(x, "connection.") || !srHas(x, "offline,") || !srHas(x, "limited.") {
		t.Errorf("offline footer %q, want the notice", x)
	}
	for _, gone := range []string{"Select", "Give feedback"} {
		if srHas(x, gone) {
			t.Errorf("offline footer still has %q", gone)
		}
	}
	// .offlineNotice__a6x3P in a 649px card: 649 - 32 - 48 = 569 to
	// wrap in, two 16px lines; 12 + 12 padding and the border
	if h := p.footerH(g, e.h.Theme(), 649); h != 1+24+32 {
		t.Errorf("offline footer %d, want 57 (two lines)", h)
	}
	if h := p.footerH(g, e.h.Theme(), 2000); h != 1+24+16 {
		t.Errorf("offline footer in a wide card %d, want 41 (one line)", h)
	}
	// a picked row: still no key hints
	d.press(key.NameDownArrow)
	if x := d.scan(); srHas(x, "Actions") || srHas(x, "Tab") || !srHas(x, "connection.") {
		t.Errorf("offline footer with a pick %q", x)
	}
	// back online
	online = true
	if x := d.scan(); srHas(x, "connection.") || !srHas(x, "Actions") {
		t.Errorf("back online %q", x)
	}
}

// Work objects on the results page (everyone's since Slack dropped
// work_objects_message_search_xp_v2, the 2026-11-21 drift)
// against internal/fakeslack's #work-objects (synthetic data, nothing
// talks to Slack): a messages search also asks search.modules.workObjects,
// each app with matches becomes a source in the [Messages ▾] menu with its
// count, and picking it shows the app's cards (detailed, or compact with
// "View as dense"). With SEARCH_SHOTS_DIR set (the search workflow) both
// layouts are saved, light and dark.

func srWOEnv(t *testing.T, dark bool) *srEnv {
	t.Helper()
	sz := fakeslack.Small
	sz.WorkObjects = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	noNet := func(context.Context, string) ([]byte, error) { return nil, errors.New("no network in tests") }
	th := theme.New(dark)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	srResetRecents()
	t.Cleanup(srResetRecents)
	prev := RichStyle
	t.Cleanup(func() { RichStyle = prev })
	st := richview.NewStyle(sh, nil, richview.LightPalette())
	if dark {
		st.SetPalette(richview.DarkPalette())
	}
	st.Face = theme.Typeface
	RichStyle = func(Host) *richview.Style {
		f := a.WorkObjectFlags()
		st.SetWorkObjects(richview.WorkObjectFlags{Rearrange: f.Rearrange, RefreshTimestamp: f.RefreshTimestamp, Locale: "en-US"})
		return st
	}
	return &srEnv{h: &tzHost{a: a, th: th, im: imgcache.New(noNet, "", nil)}, fs: fs}
}

// searchWorkObjects: the items grouped into one source per app, in the
// order the apps first appear, with Slack's params.
func testSearchWorkObjectsGrouping(t *testing.T) {
	e := srWOEnv(t, false)
	srcs, err := e.h.a.SearchWorkObjects(context.Background(), "example", "timestamp", core.NewSearchSession())
	if err != nil {
		t.Fatal(err)
	}
	if len(srcs) != 2 || srcs[0].AppID != fakeslack.WOTrackerAppID || len(srcs[0].Hits) != 1 ||
		srcs[1].AppID != fakeslack.WODocsAppID || len(srcs[1].Hits) != 2 || !srcs[0].Expanded {
		t.Fatalf("sources %+v", srcs)
	}
	forms := e.fs.SearchForms("search.modules.workObjects")
	if len(forms) != 1 {
		t.Fatalf("%d calls", len(forms))
	}
	f := forms[0]
	if f.Get("reason") != "search-work-objects" || f.Get("sort") != "timestamp" || f.Get("sort_dir") != "desc" ||
		f.Get("search_context") != "desktop_work_object_tab" || f.Get("query") != "example" {
		t.Errorf("params %v", f)
	}
}

// The results page's work object sources and results.
func testSearchWorkObjectSources(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run(mode, func(t *testing.T) {
			e := srWOEnv(t, dark)
			v, d := srView(t, e, "cards", dark)
			d.until(t, "the work object sources", func() bool { return len(v.wo.srcs) == 1 })
			if s := v.wo.srcs[0]; s.AppName != "Example Tracker" || len(s.Hits) != 1 {
				t.Fatalf("source %+v", s)
			}
			// the source menu lists the app after the standard sources
			v.typeMenu(layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(d.size)})
			m := srMenu(e.h)
			if m == nil {
				t.Fatal("no source menu")
			}
			labels := srLabels(m.items)
			if len(labels) == 0 || labels[len(labels)-1] != "Example Tracker" {
				t.Fatalf("source menu %q, want Example Tracker last", labels)
			}
			m.items[len(m.items)-1].Do()
			d.frame()
			if v.woSource() == nil {
				t.Fatal("the app's source isn't selected")
			}
			d.until(t, "the result card", func() bool {
				rv := v.wo.views[fakeslack.WOTaskID]
				return rv != nil && len(rv.WorkObjectRects()) == 1
			})
			srWOShot(t, d, "search-work-objects-detailed-"+mode)
			v.wo.dense = true
			d.frame()
			d.frame()
			srWOShot(t, d, "search-work-objects-dense-"+mode)
			// a standard source again
			v.setTab(srTabMessages)
			if v.woSource() != nil {
				t.Error("still on the work object source")
			}
		})
	}
}

func srWOShot(t *testing.T, d *srDrv, name string) {
	t.Helper()
	dir := os.Getenv("SEARCH_SHOTS_DIR")
	if dir == "" {
		return
	}
	w, err := headless.NewWindow(d.size.X, d.size.Y)
	if err != nil {
		t.Fatalf("headless window: %v", err)
	}
	defer w.Release()
	d.frame()
	d.frame()
	if err := w.Frame(&d.ops); err != nil {
		t.Fatalf("gpu frame: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, d.size.X, d.size.Y))
	if err := w.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
