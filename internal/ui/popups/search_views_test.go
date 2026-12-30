package popups

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestSearchViews(t *testing.T) {
	t.Run("searchPopoverClosedDMNamedLater", testSearchPopoverClosedDMNamedLater)
	t.Run("searchSwitcherStillPointer", testSearchSwitcherStillPointer)
	t.Run("searchSwitcherKeyboardOnly", testSearchSwitcherKeyboardOnly)
	t.Run("searchSwitcherHoverThenEnter", testSearchSwitcherHoverThenEnter)
	t.Run("searchSwitcherEnterOnPerson", testSearchSwitcherEnterOnPerson)
	t.Run("searchInChannelDrawsResultCards", testSearchInChannelDrawsResultCards)
	t.Run("searchInChannelMenusOpenAtThePane", testSearchInChannelMenusOpenAtThePane)
	t.Run("searchRowsMetrics", testSearchRowsMetrics)
	t.Run("searchRowsFileText", testSearchRowsFileText)
	t.Run("searchRowsFiles", testSearchRowsFiles)
	t.Run("searchRowsChannels", testSearchRowsChannels)
	t.Run("searchRowsChannelRequired", testSearchRowsChannelRequired)
	t.Run("searchRowsShots", testSearchRowsShots)
	t.Run("searchPopoverBlankSlate", testSearchPopoverBlankSlate)
	t.Run("searchPopoverRecentsGroups", testSearchPopoverRecentsGroups)
	t.Run("searchPopoverTyping", testSearchPopoverTyping)
	t.Run("searchPopoverQuickMessages", testSearchPopoverQuickMessages)
	t.Run("searchQueryTokens", testSearchQueryTokens)
	t.Run("searchPopoverKeys", testSearchPopoverKeys)
	t.Run("searchViewResults", testSearchViewResults)
	t.Run("searchViewTabFilters", testSearchViewTabFilters)
	t.Run("searchViewTabSorts", testSearchViewTabSorts)
	t.Run("searchViewRelaxation", testSearchViewRelaxation)
	t.Run("searchViewPagination", testSearchViewPagination)
	t.Run("searchViewEmptyAndFiles", testSearchViewEmptyAndFiles)
	t.Run("searchInChannel", testSearchInChannel)
	t.Run("searchPopoverGhostText", testSearchPopoverGhostText)
	t.Run("searchFeedbackFromPopover", testSearchFeedbackFromPopover)
	t.Run("searchFeedbackFromResults", testSearchFeedbackFromResults)
	t.Run("searchInChannelFeedbackAndSort", testSearchInChannelFeedbackAndSort)
	t.Run("searchOpenFile", testSearchOpenFile)
	t.Run("searchMoreMenuDetails", testSearchMoreMenuDetails)
	t.Run("searchShots", testSearchShots)
	t.Run("searchInCompleterGroupDMsAndWorkspaces", testSearchInCompleterGroupDMsAndWorkspaces)
	t.Run("searchFacetSelectLikeSlack", testSearchFacetSelectLikeSlack)
	t.Run("searchSortForcedToRecentLikeSlack", testSearchSortForcedToRecentLikeSlack)
	t.Run("searchHiddenSenderCardsLikeSlack", testSearchHiddenSenderCardsLikeSlack)
	t.Run("searchResultMenuLaterRowsLikeSlack", testSearchResultMenuLaterRowsLikeSlack)
	t.Run("searchW24Shots", testSearchW24Shots)
	t.Run("searchSetText", testSearchSetText)
	t.Run("searchOfflineNotice", testSearchOfflineNotice)
	t.Run("searchInChannelHeader", testSearchInChannelHeader)
	t.Run("searchInChannelSkeleton", testSearchInChannelSkeleton)
	t.Run("searchInChannelEmptyState", testSearchInChannelEmptyState)
	t.Run("searchSourcePillLogo", testSearchSourcePillLogo)
	t.Run("searchMoreCounts", testSearchMoreCounts)
	t.Run("searchChannelsPills", testSearchChannelsPills)
	t.Run("searchPeoplePills", testSearchPeoplePills)
	t.Run("searchWorkObjectsGrouping", testSearchWorkObjectsGrouping)
	t.Run("searchWorkObjectSources", testSearchWorkObjectSources)
}

// The quick switcher lists a closed DM whose partner the members cache let
// go, once users/info has the partner again, without being reopened. The
// snapshot names a closed DM only while the store holds its partner (core
// reads closed DMs' partners raw); the switcher's own lookup asks for a
// missing one, and its candidates load again when that member is in.
func testSearchPopoverClosedDMNamedLater(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	const dm, partner = "D0SWCLOSED01", fakeslack.ProfileID // a closed DM; nothing else draws its partner
	fs.AddClosedDM(dm, partner)
	a := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	// the members cache lets everyone but the viewer go
	a.S.SetMembersSizeForDebug(1, 1)
	a.EvictMembers()
	a.S.SetMembersSizeForDebug(-1, -1)
	if _, ok := a.S.RawUser(partner); ok {
		t.Fatal("the closed DM's partner is still in the store")
	}
	noNet := func(context.Context, string) ([]byte, error) { return nil, errors.New("no network in tests") }
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	srResetRecents()
	t.Cleanup(srResetRecents)
	h := &tzHost{a: a, th: th, im: imgcache.New(noNet, "", nil)}

	p := NewSearchPopover(h, "", image.Rectangle{})
	d := &srDrv{size: image.Pt(1280, 800), w: p}
	d.frame()
	if !p.snapOK {
		t.Fatal("the switcher took no snapshot")
	}
	d.until(t, "the closed DM among the switcher's conversations once its partner is in", func() bool {
		_, ok := p.byConv[dm]
		return ok && p.dmOf[partner] == dm
	})
	if _, ok := a.S.RawUser(partner); !ok {
		t.Error("the switcher's lookup didn't fetch the partner")
	}
}

// The Channels tab's "Join…" caret menu joins the channel it was opened
// on (review of thread-header-hover-4): its rows captured the row's index,
// and a page landing while the menu was open moved another channel to it,
// which "Just for today" then joined. Synthetic: fakeslack's channels.

func TestSearchJoinMenuJoinsItsChannel(t *testing.T) {
	e := srNewEnv(t, false)
	ch := e.fs.ChannelIDs()[1]
	word := strings.Split(e.h.a.ConvRef(ch).Name, "-")[0]
	v, d := srView(t, e, word, false)
	v.setTab(srTabChannels)
	d.until(t, "channels", func() bool { return !v.loading && len(v.chans) > 0 })
	d.frame()
	target := v.chans[0]
	v.chans[0].IsMember = false // a channel to join
	var mu sync.Mutex
	var joined []string
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if strings.Contains(method, "join") {
			mu.Lock()
			joined = append(joined, f.Get("channel"))
			mu.Unlock()
		}
		return nil, false
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	v.chanUIOf(target.ID).caretR = image.Rect(900, 10, 924, 34) // where the caret was drawn
	e.h.mu.Lock()
	e.h.shown = nil
	e.h.mu.Unlock()
	v.joinMenu(srTestGtx(), 0)
	e.h.mu.Lock()
	var m *Menu
	for _, o := range e.h.shown {
		if mm, ok := o.(*Menu); ok {
			m = mm
		}
	}
	e.h.mu.Unlock()
	if m == nil {
		t.Fatal("no Join… menu")
	}
	// a page lands while the menu is open: another channel at index 0
	v.chans = append(srSynthChans("PAGE", 1), v.chans...)
	v.growRows(len(v.chans))
	for _, it := range m.items {
		if it.Label == "Just for today" && it.Do != nil {
			it.Do()
		}
	}
	d.until(t, "the join", func() bool { mu.Lock(); defer mu.Unlock(); return len(joined) > 0 })
	mu.Lock()
	defer mu.Unlock()
	if joined[0] != target.ID {
		t.Errorf("Just for today joined %s, want %s, the channel the menu was opened on", joined[0], target.ID)
	}
}

// openerHost is the search tests' Host with Slack's navigation to a
// message whose thread is known (MessageOpener: the ui root's
// OpenAtMessage), recorded.
type openerHost struct {
	*tzHost
	mu    sync.Mutex
	opens []string
}

func (h *openerHost) OpenAtMessage(ch, ts, thread string, highlightRoot bool) {
	h.mu.Lock()
	h.opens = append(h.opens, fmt.Sprintf("%s %s thread %s highlightRoot=%v", ch, ts, thread, highlightRoot))
	h.mu.Unlock()
}

// TestSearchResultOpensReplyAtReply: a search result that is a reply
// opens its thread at the reply: messageActionsJumpAction in the SEARCH
// container (w0Cl) is toThread({channelId, threadTs, replyTs}), without
// highlightRoot, from the card's body and its Open in home alike. Clack
// navigated to the thread's route, which opened the thread at its top,
// the reply neither placed nor highlighted. The result is a synthetic
// search answer.
func TestSearchResultOpensReplyAtReply(t *testing.T) {
	e := srNewEnv(t, false)
	const word, ch, root, reply = "zqreplyprobe", "C0FAKE00002", "1762516000.000100", "1762516060.000100"
	text := "a synthetic " + word + " reply"
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "search.modules.messages" || !strings.Contains(f.Get("query"), word) {
			return nil, false
		}
		m := map[string]any{"ts": reply, "thread_ts": root, "user": e.fs.UserIDs()[1], "iid": "I" + reply, "text": text,
			"permalink": "https://fake.slack.com/archives/" + ch + "/p" + strings.ReplaceAll(reply, ".", "") + "?thread_ts=" + root,
			"extracts":  []map[string]any{{"text": text, "truncated_head": false, "truncated_tail": false}}}
		return map[string]any{"ok": true, "query": f.Get("query"), "module": "messages", "filters": map[string]any{},
			"items": []any{map[string]any{"iid": "I" + reply, "team": fakeslack.TeamID,
				"channel":  map[string]any{"id": ch, "name": "synthetic-search", "is_channel": true, "teams": []string{fakeslack.TeamID}},
				"messages": []any{m}}},
			"pagination":         map[string]any{"total_count": 1, "page": 1, "per_page": 20, "page_count": 1, "first": 1, "last": 1},
			"filter_suggestions": map[string]any{"in": []any{}, "from": []any{}}}, true
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	h := &openerHost{tzHost: e.h}
	v := NewSearchView(h, word)
	v.SetOrigin(image.Pt(0, 0))
	d := &srDrv{size: image.Pt(1280, 800), w: v}
	d.until(t, "the results", func() bool { return v.started && !v.loading })
	if len(v.cards) != 1 || len(v.msgs) != 1 {
		t.Fatalf("%d cards for %d messages, want the one reply", len(v.cards), len(v.msgs))
	}
	for _, c := range []struct {
		name string
		b    *widget.Clickable
	}{{"the card", &v.cards[0].click}, {"Open in home", &v.cards[0].jump}} {
		c.b.Click()
		d.frame()
		d.frame()
	}
	h.mu.Lock()
	got := slices.Clone(h.opens)
	h.mu.Unlock()
	want := ch + " " + reply + " thread " + root + " highlightRoot=false"
	if !slices.Equal(got, []string{want, want}) {
		t.Errorf("the card and Open in home opened %q, want the thread at the reply twice (%q)", got, want)
	}
	e.h.mu.Lock()
	navs := slices.Clone(e.h.navs)
	e.h.mu.Unlock()
	if len(navs) > 0 {
		t.Errorf("the result navigated to %q instead", navs)
	}
}

// Ctrl+K's pointer and keys as Slack's omniswitcher has them
// (SearchAutocomplete, client-boot-shared XPKo, build 031dbe6a7400):
//
//   - a row's onMouseMove picks it (selectedIndex, setText false,
//     navigationMethod "mouse"), so the pointer has to move: a row that
//     comes under a still pointer (the switcher opening over it, results
//     arriving, the list scrolling to a keyboard pick) gets no mousemove
//     and isn't picked;
//   - leaving the list (onMouseLeaveList) picks nothing;
//   - ↓ / ↑ move the pick a row (increment/decrementSelectedIndex);
//   - Enter takes the picked row, else the top hit (pseudo-selected);
//   - taking a person opens their DM (searchAutocompleteSuggestionAccept,
//     client-boot-render Gdrn: getDMIdForMember, else openDM), and their
//     profile only when Slack won't start the DM (cannot_initiate_dm).
//
// Karim (2026-11-18): "i did control k and searched clack up and hit
// enter but i think i was hovering over someone and i went to their
// profile": Clack picked the row that came under the resting pointer.

// srRowBox is row i's box in the window as the last frame laid it out.
func srRowBox(p *SearchPopover, i int) image.Rectangle {
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	top := p.listOrg.Y + p.rowTop(gtx, i)
	return image.Rect(p.rect.Min.X, top, p.rect.Max.X, top+dp(gtx, p.rows[i].heightDp()))
}

// srRowUnder is the row whose box holds pt, or -1.
func srRowUnder(p *SearchPopover, pt image.Point) int {
	if !pt.In(p.rect) || pt.Y < p.listOrg.Y {
		return -1
	}
	for i := range p.rows {
		if pt.In(srRowBox(p, i)) {
			return i
		}
	}
	return -1
}

// srRowCenter is the middle of row i's box.
func srRowCenter(p *SearchPopover, i int) image.Point {
	r := srRowBox(p, i)
	return image.Pt(r.Min.X+r.Dx()/3, (r.Min.Y+r.Max.Y)/2)
}

// srClear empties the switcher's box.
func srClear(d *srDrv, p *SearchPopover) {
	d.r.Queue(key.EditEvent{Range: key.Range{Start: 0, End: p.ed.Len()}, Text: ""}, key.SelectionEvent{})
	d.frame()
	d.frame()
}

// srSettle draws frames for a while (the directory searches answer).
func srSettle(d *srDrv, dur time.Duration) {
	for end := time.Now().Add(dur); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		d.frame()
	}
}

// srPersonRow is person id's row, or -1.
func srPersonRow(p *SearchPopover, id string) int {
	for i := range p.rows {
		if p.rows[i].kind == srRUser && p.rows[i].id == id {
			return i
		}
	}
	return -1
}

// srNextRow is the row ↓ picks after row i, or -1.
func srNextRow(p *SearchPopover, i int) int {
	for j := i + 1; j < len(p.rows); j++ {
		if p.rows[j].selectable() {
			return j
		}
	}
	return -1
}

// srRouteOf is where Enter on r goes, for the rows that navigate at once.
func srRouteOf(r srRow) (string, bool) {
	switch {
	case r.kind == srRConv || r.kind == srRChan:
		return "c/" + r.id, true
	case r.kind == srRUser && r.conv != "":
		return "c/" + r.conv, true
	case r.kind == srRPlace:
		return r.id, true
	}
	return "", false
}

func srNavs(e *srEnv) []string {
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	return slices.Clone(e.h.navs)
}

func srToasts(e *srEnv) []string {
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	return slices.Clone(e.h.toasts)
}

// srRecordProfiles records the profiles opened (pfOpenFull).
func srRecordProfiles(t *testing.T) func() []string {
	t.Helper()
	old := OpenFullProfile
	var mu sync.Mutex
	var opened []string
	OpenFullProfile = func(id string) {
		mu.Lock()
		opened = append(opened, id)
		mu.Unlock()
	}
	t.Cleanup(func() { OpenFullProfile = old })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(opened)
	}
}

// srPeople are people the switcher lists by their full name, by id: the
// ones with a DM in the sidebar and the ones without. Boot knows only the
// sidebar's people, so the directory's are fetched first (users.info), as
// a workspace's would be once seen.
func srPeople(t *testing.T, e *srEnv) (withDM, noDM []core.User, dmOf map[string]string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	e.h.a.EnsureUsers(ctx, e.fs.UserIDs())
	probe := NewQuickSwitcher(e.h)
	d := &srDrv{size: image.Pt(1280, 800), w: probe}
	d.until(t, "the snapshot", func() bool { return probe.snapOK })
	dmOf = probe.dmOf
	ids := e.fs.UserIDs()
	slices.Sort(ids)
	for _, id := range ids {
		u, ok := e.h.a.User(id)
		if !ok || u.ID == e.h.a.Self().ID || u.IsBot || u.Deleted || u.DisplayName == "" || u.Handle == "" || !strings.Contains(u.RealName, " ") {
			continue
		}
		if dmOf[u.ID] != "" {
			withDM = append(withDM, u)
		} else {
			noDM = append(noDM, u)
		}
	}
	probe.Dismiss()
	if len(withDM) == 0 || len(noDM) < 2 {
		t.Fatalf("fixture: %d people with a DM, %d without", len(withDM), len(noDM))
	}
	return withDM, noDM, dmOf
}

// srWindow is the window under the switcher: views that hear the pointer
// (as the app's do), so a pointer resting there is one Gio's router
// tracks, and the switcher once open.
type srWindow struct {
	tag  int
	p    *SearchPopover
	open bool
}

func (w *srWindow) Layout(gtx layout.Context) layout.Dimensions {
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &w.tag, Kinds: pointer.Move | pointer.Enter | pointer.Leave}); !ok {
			break
		}
	}
	area := clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops)
	event.Op(gtx.Ops, &w.tag)
	area.Pop()
	if w.open {
		return w.p.Layout(gtx)
	}
	return layout.Dimensions{Size: gtx.Constraints.Max}
}

// Results arriving under a still pointer (Karim, 2026-11-18): the pointer
// comes to rest below the switcher's short list, then the query goes and
// the blank slate's rows grow under it. No mousemove came, so nothing is
// picked, and Enter opens the top hit, not the row under the pointer.
func testSearchSwitcherStillPointer(t *testing.T) {
	e := srNewEnv(t, false)
	p := NewSearchPopover(e.h, "qqzzxxjj", image.Rectangle{})
	d := &srDrv{size: image.Pt(1280, 800), w: p}
	d.until(t, "the switcher", func() bool { return p.snapOK && len(p.rows) > 0 && !p.rect.Empty() })
	srSettle(d, 400*time.Millisecond)
	rest := image.Pt(p.rect.Min.X+160, p.rect.Max.Y+40)
	srMoveTo(d, rest.X, rest.Y) // a real move, over nothing of the switcher's
	if p.picked {
		t.Fatalf("a move below the list picked row %d", p.sel)
	}
	srClear(d, p)
	d.until(t, "a row under the still pointer", func() bool {
		i := srRowUnder(p, rest)
		return i >= 0 && p.rows[i].selectable()
	})
	srSettle(d, 300*time.Millisecond)
	under := srRowUnder(p, rest)
	if under < 0 || under == p.firstRow() {
		t.Fatalf("fixture: row %d is under the pointer, the top hit is %d", under, p.firstRow())
	}
	if p.picked {
		t.Fatalf("row %d (%q) came under the still pointer and is picked: Slack picks a row only on a mousemove", p.sel, p.rows[p.sel].title)
	}
	top := p.rows[p.firstRow()]
	want, ok := srRouteOf(top)
	if !ok {
		t.Fatalf("fixture: the top hit is a %v row %+v", top.kind, top)
	}
	d.press(key.NameReturn)
	if navs := srNavs(e); !p.Dismissed() || len(navs) == 0 || navs[len(navs)-1] != want {
		t.Errorf("Enter: dismissed %v, navs %q; want the top hit %q, not row %d (%q) under the pointer", p.Dismissed(), navs, want, under, p.rows[under].title)
	}
}

// Keys only, with the pointer resting over the list: ↓ moves the pick a
// row at a time, also once the list scrolls under the pointer (no
// mousemove), and Enter opens the row the keys picked.
func testSearchSwitcherKeyboardOnly(t *testing.T) {
	e := srNewEnv(t, false)
	p := NewSearchPopover(e.h, "a", image.Rectangle{})
	d := &srDrv{size: image.Pt(1280, 300), w: p} // a short window: the list scrolls
	d.until(t, "the switcher's rows", func() bool { return p.snapOK && p.dirFired && len(p.rows) > 0 })
	srSettle(d, 500*time.Millisecond)
	start := srNextRow(p, srNextRow(p, -1)) // the second row
	if start < 0 {
		t.Fatalf("fixture: rows %+v", p.rows)
	}
	pt := srRowCenter(p, start)
	srMoveTo(d, pt.X, pt.Y) // the pointer moves onto it (a pick), then rests
	if !p.picked || p.sel != start {
		t.Fatalf("the move onto row %d picked %v row %d", start, p.picked, p.sel)
	}
	want, scrolled := start, false
	for n := 0; n < 14; n++ {
		next := srNextRow(p, want)
		if next < 0 {
			break
		}
		pos := p.list.Position
		d.press(key.NameDownArrow)
		scrolled = scrolled || p.list.Position != pos
		if !p.picked || p.sel != next {
			t.Fatalf("↓ %d: picked %v row %d (%q), want row %d (%q); row %d is under the still pointer",
				n+1, p.picked, p.sel, p.rows[max(p.sel, 0)].title, next, p.rows[next].title, srRowUnder(p, pt))
		}
		want = next
		if r, ok := srRouteOf(p.rows[want]); ok && scrolled && n >= 2 {
			n0 := len(srNavs(e))
			d.press(key.NameReturn)
			if navs := srNavs(e); !p.Dismissed() || len(navs) != n0+1 || navs[n0] != r {
				t.Errorf("Enter after the keys: dismissed %v, navs %q, want %q", p.Dismissed(), navs[n0:], r)
			}
			return
		}
	}
	t.Fatalf("fixture: the list scrolled %v, %d rows; no row to open after three ↓ with it scrolled", scrolled, len(p.rows))
}

// A hover, then Enter: Ctrl+K opens over a pointer resting where a
// person's row comes, and nothing is picked (no mousemove); the pointer
// moves on the row, which picks it, and Enter opens the person's DM, not
// their profile.
func testSearchSwitcherHoverThenEnter(t *testing.T) {
	e := srNewEnv(t, false)
	profiles := srRecordProfiles(t)
	withDM, _, dmOf := srPeople(t, e)
	who := withDM[0]
	// where the person's row is, in a switcher like the one that opens
	probe := NewSearchPopover(e.h, who.RealName, image.Rectangle{})
	pd := &srDrv{size: image.Pt(1280, 800), w: probe}
	pd.until(t, "the person's row", func() bool { return probe.snapOK && probe.dirFired && srPersonRow(probe, who.ID) >= 0 })
	srSettle(pd, 500*time.Millisecond)
	pt := srRowCenter(probe, srPersonRow(probe, who.ID))
	probe.Dismiss()

	p := NewSearchPopover(e.h, who.RealName, image.Rectangle{})
	w := &srWindow{p: p}
	d := &srDrv{size: image.Pt(1280, 800), w: w}
	d.frame()
	srMoveTo(d, pt.X, pt.Y) // the pointer rests over the window
	w.open = true           // Ctrl+K
	d.until(t, "the person's row under the pointer", func() bool {
		return p.snapOK && p.dirFired && srPersonRow(p, who.ID) >= 0
	})
	srSettle(d, 500*time.Millisecond)
	i := srPersonRow(p, who.ID)
	if srRowUnder(p, pt) != i {
		t.Fatalf("fixture: row %d is under the pointer, the person's is %d", srRowUnder(p, pt), i)
	}
	if p.picked {
		t.Fatalf("the switcher opened over the still pointer and picked row %d (%q): Slack picks a row only on a mousemove", p.sel, p.rows[p.sel].title)
	}
	srMoveTo(d, pt.X+6, pt.Y) // the pointer moves on the row
	if !p.picked || p.sel != i {
		t.Fatalf("a move on %s's row: picked %v row %d, want %d", who.RealName, p.picked, p.sel, i)
	}
	d.press(key.NameReturn)
	navs := srNavs(e)
	if want := "c/" + dmOf[who.ID]; !p.Dismissed() || len(navs) == 0 || navs[len(navs)-1] != want {
		t.Errorf("Enter on %s: dismissed %v, navs %q, want their DM %q", who.RealName, p.Dismissed(), navs, want)
	}
	if got := profiles(); len(got) != 0 {
		t.Errorf("Enter on a person opened profiles %q", got)
	}
}

// Enter on a person, keys only: their DM when one exists; else
// conversations.open and then the new DM; never their profile, except
// when Slack won't start the DM (cannot_initiate_dm), which shows it.
func testSearchSwitcherEnterOnPerson(t *testing.T) {
	e := srNewEnv(t, false)
	profiles := srRecordProfiles(t)
	withDM, noDM, dmOf := srPeople(t, e)
	refused := noDM[1]
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "conversations.open" && f.Get("users") == refused.ID {
			return map[string]any{"ok": false, "error": "cannot_initiate_dm"}, true
		}
		return nil, false
	})
	enter := func(who core.User) *SearchPopover {
		t.Helper()
		// the switcher finds a person with no DM only through the
		// directory search, which fakeslack answers by handle
		q := who.RealName
		if dmOf[who.ID] == "" {
			q = who.Handle
		}
		p := NewSearchPopover(e.h, q, image.Rectangle{})
		d := &srDrv{size: image.Pt(1280, 800), w: p}
		d.until(t, who.RealName+"'s row", func() bool { return p.snapOK && p.dirFired && srPersonRow(p, who.ID) >= 0 })
		srSettle(d, 400*time.Millisecond)
		for n := 0; n <= len(p.rows) && !(p.picked && p.sel == srPersonRow(p, who.ID)); n++ {
			d.press(key.NameDownArrow)
		}
		if i := srPersonRow(p, who.ID); !p.picked || p.sel != i {
			t.Fatalf("↓ never picked %s's row %d (picked %v row %d)", who.RealName, i, p.picked, p.sel)
		}
		n0 := len(srNavs(e))
		d.press(key.NameReturn)
		srSettle(d, 300*time.Millisecond)
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && len(srNavs(e)) == n0 && len(profiles()) == 0 && len(srToasts(e)) == 0; {
			srSettle(d, 50*time.Millisecond) // conversations.open
		}
		if !p.Dismissed() {
			t.Errorf("Enter on %s left the switcher open", who.RealName)
		}
		return p
	}

	// a DM in the sidebar
	enter(withDM[0])
	if navs := srNavs(e); len(navs) == 0 || navs[len(navs)-1] != "c/"+dmOf[withDM[0].ID] {
		t.Errorf("Enter on %s (a DM): navs %q, want c/%s", withDM[0].RealName, navs, dmOf[withDM[0].ID])
	}
	// no DM yet: conversations.open, then the DM
	who := noDM[0]
	enter(who)
	navs := srNavs(e)
	if !slices.Contains(e.fs.OpenedDMs(), who.ID) || len(navs) == 0 || !strings.HasPrefix(navs[len(navs)-1], "c/D") {
		t.Errorf("Enter on %s (no DM): conversations.open for %q, navs %q, want the new DM", who.RealName, e.fs.OpenedDMs(), navs)
	}
	if got := profiles(); len(got) != 0 {
		t.Errorf("Enter on a person opened profiles %q", got)
	}
	// Slack won't start the DM: the profile
	n0 := len(srNavs(e))
	enter(refused)
	if got := profiles(); !slices.Equal(got, []string{refused.ID}) {
		t.Errorf("Enter on %s (cannot_initiate_dm): profiles %q, want theirs; toasts %q", refused.RealName, got, srToasts(e))
	}
	if navs := srNavs(e); len(navs) != n0 {
		t.Errorf("cannot_initiate_dm navigated to %q", navs[n0:])
	}
	if ts := srToasts(e); len(ts) != 0 {
		t.Errorf("toasts %q", ts)
	}
}

// spClick is popover row i's button and spLanded what the popover does
// when its rows change (search_views_test.go).
func spClick(p *SearchPopover, i int) *widget.Clickable { return p.click(i) }
func spLanded(p *SearchPopover)                         { p.pruneClicks() }

// The search popover's row buttons follow their rows (the lost-click
// sweep's deferred relatives): a row's button is its row's while results
// arrive above it or a new query's rows replace the list, so a held row
// keeps its press (its Clickable stays put) and never becomes another
// row's. They were a slice by index.

func TestSearchPopoverRowButtonsFollowRows(t *testing.T) {
	p := &SearchPopover{}
	row := func(id string) srRow { return srRow{kind: srRMsg, id: id} }
	p.rows = []srRow{row("C1/1.1"), row("C1/1.2")}
	spLanded(p)
	held := spClick(p, 0)
	// a result arrives above the held one
	p.rows = []srRow{row("C1/1.0"), row("C1/1.1"), row("C1/1.2")}
	spLanded(p)
	if spClick(p, 1) != held {
		t.Error("the held row's button changed when a row arrived above it")
	}
	if spClick(p, 0) == held {
		t.Error("the new row took the held row's button")
	}
	// a new query's rows: the held row is gone, its button with it
	p.rows = []srRow{row("C2/2.1"), row("C2/2.2")}
	spLanded(p)
	if spClick(p, 0) == held || spClick(p, 1) == held {
		t.Error("a new query's row took the held row's button")
	}
}

// "Show fewer" clicked in the quick switcher's blank slate (review of
// thread-header-hover-4, a crash): activate on a "Show N more" / "Show
// fewer" row rebuilds the rows without closing, and the click loop went
// on reading p.rows[i] past the new end (index out of range: Show fewer
// takes rows away with Recent places below it). Clicked through Layout,
// as a hand does: the press and the release in frames of their own.

func TestSearchPopoverShowFewerClick(t *testing.T) {
	e := srNewEnv(t, false)
	p := NewQuickSwitcher(e.h)
	d := &srDrv{size: image.Pt(1280, 800), w: p}
	d.until(t, "the snapshot", func() bool { return p.snapOK })
	var ids []string
	for id := range p.byConv {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	if len(ids) < 13 {
		t.Fatalf("fixture: %d conversations", len(ids))
	}
	p.unreads = ids[:13]
	// Recent places below the unreads: pages and channels that aren't
	// among them (an unread is listed there, not here)
	RecordRecentPlace("view:later", "To-dos", "todos")
	RecordRecentPlace("view:saved", "Saved", "saved")
	for _, id := range ids[13:] {
		if e.h.a.ConvRef(id).Name != "" {
			RecordRecentPlace(id, "", "")
		}
	}
	p.rebuild(time.Now(), true)
	for i := 0; i < 3; i++ {
		d.frame()
	}
	clk := time.Second
	// clickRow hovers the popover until the row titled title reads
	// hovered, then presses and releases there in frames of their own
	clickRow := func(title string) {
		t.Helper()
		k := -1
		for i := range p.rows {
			if p.rows[i].kind == srRMore && p.rows[i].title == title {
				k = i
			}
		}
		if k < 0 {
			t.Fatalf("no %q row: %q", title, srTitles(p.rows, srRMore))
		}
		r := p.Rect()
		var at f32.Point
		found := false
		for y := r.Min.Y; y < r.Max.Y && !found; y += 6 {
			x := r.Min.X + 40
			clk += time.Millisecond
			q := f32.Pt(float32(x), float32(y))
			d.r.Queue(pointer.Event{Kind: pointer.Move, Position: q, Source: pointer.Mouse, Time: clk})
			d.frame()
			if k < len(p.rows) && spClick(p, k).Hovered() {
				at, found = q, true
			}
		}
		if !found {
			t.Fatalf("no point over the %q row in %v", title, r)
		}
		d.r.Queue(pointer.Event{Kind: pointer.Press, Position: at, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse, Time: clk + 10*time.Millisecond})
		d.frame()
		d.r.Queue(pointer.Event{Kind: pointer.Release, Position: at, Source: pointer.Mouse, Time: clk + 90*time.Millisecond})
		d.frame()
		d.frame()
		clk += time.Second
	}
	clickRow("Show 3 more")
	if got := srTitles(p.rows, srRMore); !slices.Equal(got, []string{"Show fewer"}) {
		t.Fatalf("after Show 3 more: %q", got)
	}
	// the crash needs rows below Show fewer (Recent places): the loop
	// went on past the shorter list's end
	below := 0
	for i := range p.rows {
		if p.rows[i].kind == srRMore {
			below = len(p.rows) - 1 - i
		}
	}
	if below < 3 {
		t.Fatalf("fixture: %d rows below Show fewer, want Recent places there (%q)", below, srTitles(p.rows, srRHeader))
	}
	clickRow("Show fewer")
	if got := srTitles(p.rows, srRMore); !slices.Equal(got, []string{"Show 3 more"}) {
		t.Errorf("after Show fewer: %q, want the ten again with Show 3 more", got)
	}
}

// sicCardsT is search in channel's result cards.
func sicCardsT(v *SearchInChannel) []*srCard {
	if v.res == nil {
		return nil
	}
	return v.res.cards
}

// Search in channel draws its results with the results page's card, as
// Slack's list renders a "message-result" item (variant card) in both:
// the rich body (a channel link is a link), the card's click on its text,
// the time's link. A synthetic answer, through a real router.
func testSearchInChannelDrawsResultCards(t *testing.T) {
	e := srNewEnv(t, false)
	const word, ch, ts, other = "zqinchannelcard", "C0FAKE00002", "1762516300.000100", "C0FAKE00003"
	text := "a synthetic " + word + " body that goes on, see <#" + other + "|other-place> please"
	sicAnswer(t, e, word, ch, ts, text)
	h := &openerHost{tzHost: e.h}
	v := NewSearchInChannel(h, ch)
	v.SetOrigin(image.Pt(0, 0))
	v.Search(word)
	d := &srDrv{size: image.Pt(420, 800), w: v}
	var body *richview.View
	d.until(t, "the in-channel result card", func() bool {
		cs := sicCardsT(v)
		if len(cs) != 1 {
			return false
		}
		body = cs[0].rich.body
		return body != nil
	})
	d.frame()
	d.frame()
	full, _, ok := d.r.Source().AreaBounds(body)
	if !ok || full.Empty() {
		t.Fatalf("the card's body has no input area (%v, %v)", full, ok)
	}
	var onText, onLink f32.Point
	for y := 1; y < full.Dy() && (onText == (f32.Point{}) || onLink == (f32.Point{})); y += 2 {
		for x := 1; x < full.Dx(); x++ {
			p := f32.Pt(float32(x)+.5, float32(y)+.5)
			switch hit := body.HitAt(p); {
			case hit.Kind == richview.HitNone && hit.Text && onText == (f32.Point{}) && x > 20:
				onText = p
			case hit.Kind == richview.HitChannel && onLink == (f32.Point{}):
				onLink = p
			}
		}
	}
	if onText == (f32.Point{}) || onLink == (f32.Point{}) {
		t.Fatalf("no plain text (%v) or channel link (%v) in the card's body: not the results page's rich card", onText, onLink)
	}
	at := f32.Pt(onText.X+float32(full.Min.X), onText.Y+float32(full.Min.Y))
	d.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: at, Time: 10 * time.Second},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at, Time: 10*time.Second + 10*time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at, Time: 10*time.Second + 30*time.Millisecond})
	for range 3 {
		d.frame()
	}
	h.mu.Lock()
	opens := append([]string(nil), h.opens...)
	h.mu.Unlock()
	if len(opens) != 1 || !strings.HasPrefix(opens[0], ch+" "+ts+" ") {
		t.Errorf("a click on the in-channel card's text opened %q, want the message %s %s", opens, ch, ts)
	}
}

// sicAnswer makes the fake answer search in channel's query for word with
// one result, message ts in ch.
func sicAnswer(t *testing.T, e *srEnv, word, ch, ts, text string) {
	t.Helper()
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "search.modules.messages" || !strings.Contains(f.Get("query"), word) {
			return nil, false
		}
		m := map[string]any{"ts": ts, "user": e.fs.UserIDs()[1], "iid": "I" + ts, "text": text,
			"permalink": "https://fake.slack.com/archives/" + ch + "/p" + strings.ReplaceAll(ts, ".", ""),
			"extracts":  []map[string]any{{"text": text, "truncated_head": false, "truncated_tail": false}}}
		return map[string]any{"ok": true, "query": f.Get("query"), "module": "messages", "filters": map[string]any{},
			"items": []any{map[string]any{"iid": "I" + ts, "team": fakeslack.TeamID,
				"channel":  map[string]any{"id": ch, "name": "synthetic-search", "is_channel": true, "teams": []string{fakeslack.TeamID}},
				"messages": []any{m}}},
			"pagination":         map[string]any{"total_count": 1, "page": 1, "per_page": 10, "page_count": 1, "first": 1, "last": 1},
			"filter_suggestions": map[string]any{"in": []any{}, "from": []any{}}}, true
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
}

// sicAt draws the pane at its place in the window.
type sicAt struct {
	at image.Point
	v  *SearchInChannel
}

func (w sicAt) Layout(gtx layout.Context) layout.Dimensions {
	defer op.Offset(w.at).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Exact(image.Pt(420, 760))
	return w.v.Layout(gtx)
}

// sicOriginHost is the ui root's: the secondary column (the pane's) at at.
type sicOriginHost struct {
	*openerHost
	at image.Point
}

func (h sicOriginHost) SecondaryOrigin() image.Point { return h.at }

// In the app the pane is in the secondary column, right of the channel:
// a card's More actions opens at its kebab in the window, the pane's
// place (the host's SecondaryOrigin) added, not at the pane's own
// coordinates.
func testSearchInChannelMenusOpenAtThePane(t *testing.T) {
	e := srNewEnv(t, false)
	const word, ch, ts = "zqinchannelmenu", "C0FAKE00002", "1762516400.000100"
	sicAnswer(t, e, word, ch, ts, "a synthetic "+word+" body")
	at := image.Pt(300, 60)
	h := sicOriginHost{openerHost: &openerHost{tzHost: e.h}, at: at}
	v := NewSearchInChannel(h, ch)
	v.Search(word)
	d := &srDrv{size: image.Pt(800, 900), w: sicAt{at: at, v: v}}
	d.until(t, "the in-channel result card", func() bool { return len(sicCardsT(v)) == 1 })
	d.frame()
	d.frame()
	c := sicCardsT(v)[0]
	body, _, ok := d.r.Source().AreaBounds(&c.click)
	if !ok || body.Empty() {
		t.Fatalf("the card has no click area (%v, %v)", body, ok)
	}
	clock := 10 * time.Second
	move := func(p image.Point) {
		clock += 100 * time.Millisecond
		d.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y)), Time: clock})
		d.frame()
		d.frame()
	}
	move(body.Min.Add(image.Pt(30, 10)))
	kb, _, ok := d.r.Source().AreaBounds(&c.kebab)
	if !ok || kb.Empty() {
		t.Fatalf("the hovered card draws no More actions (%v, %v)", kb, ok)
	}
	k := kb.Min.Add(kb.Size().Div(2))
	move(k)
	clock += 100 * time.Millisecond
	p := f32.Pt(float32(k.X), float32(k.Y))
	e.h.mu.Lock()
	n := len(e.h.shown)
	e.h.mu.Unlock()
	d.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: clock},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: clock + 20*time.Millisecond})
	for range 3 {
		d.frame()
	}
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	if len(e.h.shown) <= n {
		t.Fatal("a click on More actions opened nothing")
	}
	m, ok := e.h.shown[len(e.h.shown)-1].(*Menu)
	if !ok {
		t.Fatalf("More actions opened %T", e.h.shown[len(e.h.shown)-1])
	}
	if tr := m.opts.Trigger; tr.Dx() == 0 || !tr.Overlaps(kb.Inset(-2)) {
		t.Errorf("the menu's trigger is %v in the window; the kebab is at %v (the pane at %v)", tr, kb, at)
	}
}

// A search result held while the results change (the lost-click sweep's
// deferred relatives): Slack keys its result rows by the result, so a row
// held while more results load keeps its click, and one held while a new
// search's results land is gone with its result (no click). The search
// view's controls were slices by index: growth moved every Clickable (Gio
// routes a press by its handler's address), and a new search put another
// result under a held one, which the release then opened. The search
// popover's rows likewise (search_views_test.go). Synthetic:
// fakeslack's search fixtures.

func srSynthChans(prefix string, n int) []core.ChannelHit {
	out := make([]core.ChannelHit, n)
	for i := range out {
		out[i] = core.ChannelHit{ID: fmt.Sprintf("C0%s%04d", prefix, i), Name: fmt.Sprintf("synthetic-%s-%d", strings.ToLower(prefix), i), Kind: "channel", NumMembers: 3}
	}
	return out
}

func TestSearchRowClickSurvivesResultChanges(t *testing.T) {
	for _, tc := range []struct {
		name string
		land func(v *SearchView)
		open bool // the release opens the held result
	}{
		{"more results load", func(v *SearchView) {
			v.chans = append(v.chans, srSynthChans("MORE", 12)...)
			v.growRows(len(v.chans))
		}, true},
		{"a new search's results land", func(v *SearchView) {
			n := len(v.chans)
			v.chans = append(v.chans[:0], srSynthChans("NEWQ", n)...)
			v.growRows(n)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := srNewEnv(t, false)
			ch := e.fs.ChannelIDs()[1]
			word := strings.Split(e.h.a.ConvRef(ch).Name, "-")[0]
			v, d := srView(t, e, word, false)
			v.setTab(srTabChannels)
			d.until(t, "channels", func() bool { return !v.loading && len(v.chans) > 0 })
			for i := 0; i < 3; i++ {
				d.frame()
			}
			held := v.chans[0].ID
			gtx := srTestGtx()
			px := v.padX(gtx, d.size.X)
			y0, ok := v.srChanRowY(gtx, 0)
			if !ok {
				t.Fatal("the first channel isn't on screen")
			}
			p := f32.Pt(float32(px+60), float32(y0+30))
			srMoveTo(d, int(p.X), int(p.Y))
			e.h.mu.Lock()
			e.h.navs = nil
			e.h.mu.Unlock()
			at := time.Second
			d.r.Queue(pointer.Event{Kind: pointer.Press, Position: p, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse, Time: at})
			d.frame()
			tc.land(v)
			d.frame()
			d.frame()
			d.r.Queue(pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse, Time: at + 100*time.Millisecond})
			d.frame()
			d.frame()
			e.h.mu.Lock()
			navs := append([]string(nil), e.h.navs...)
			e.h.mu.Unlock()
			want := []string{}
			if tc.open {
				want = []string{"c/" + held}
			}
			if strings.Join(navs, " ") != strings.Join(want, " ") {
				t.Errorf("%s while %s was down: the release opened %v, want %v (Slack keys its result rows by the result)", tc.name, held, navs, want)
			}
		})
	}
}

// Taut's Censorship in search results (popups-taut): the results page
// hands its page to the Redux mirror as Slack's store keeps it
// (searchResults.main.response.results.messages.items[page]), and each
// card takes its MessageListItem result back from the slice as plugins
// present it, so patchMessageText's mask (its path
// response.results.messages.items[*][*].messages[*]) shows on the card as
// in Slack. The DMs tab's rows sit under the dms module, which the
// plugin's path doesn't cover, as in Slack.
func TestTautCensorshipSearch(t *testing.T) {
	e := tzNewEnv(t)
	e.load(t, "Censorship") // its default terms: job, employment
	tzUntil(t, 10*time.Second, "searchResults patched", func() bool { return e.tt.SlicePatched("searchResults") })

	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(800, 600))}
	th := e.h.Theme()
	cl := colorsOf(th)
	res := func(text string) core.SearchResult {
		return core.SearchResult{Messages: []core.Message{
			{Channel: tzGen, TS: "1700000010.000100", User: "UALICE", Text: text},
			{Channel: tzGen, TS: "1700000011.000100", User: "UBOB", Text: "nothing to hide here"},
		}, Total: 2, Page: 1, Pages: 1}
	}

	v := NewSearchView(e.h, "openings")
	v.addMessages(res("any job openings for the employment fair?"), 1)
	tzUntil(t, 10*time.Second, "the first card masked", func() bool {
		gtx.Ops.Reset()
		v.card(gtx, th, cl, 0, 760)
		v.card(gtx, th, cl, 1, 760)
		return v.cards[0].ovText != ""
	})
	c := v.cards[0]
	if strings.Contains(c.ovText, "job") || strings.Contains(c.ovText, "employment") || !strings.Contains(c.ovText, "***") {
		t.Errorf("card text %q, want the terms masked", c.ovText)
	}
	var flat strings.Builder
	for _, sg := range c.flat {
		flat.WriteString(sg.Text)
	}
	if f := flat.String(); strings.Contains(f, "job") || !strings.Contains(f, "openings") {
		t.Errorf("the card draws %q", f)
	}
	if v.cards[1].ovText != "" {
		t.Errorf("the second card took an override (%q) with nothing to mask", v.cards[1].ovText)
	}
	if r := v.storeResult(0); r == nil {
		t.Error("no store row for the first card")
	}

	// the DMs tab: results.dms, outside the plugin's path, stay as sent
	dm := NewSearchView(e.h, "openings&module=dms")
	dm.addMessages(res("a job in a DM"), 1)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		Pump()
		gtx.Ops.Reset()
		dm.card(gtx, th, cl, 0, 760)
		time.Sleep(20 * time.Millisecond)
	}
	if got := dm.cards[0].ovText; got != "" {
		t.Errorf("the DMs tab's card was masked (%q): Slack's patch path covers the messages module only", got)
	}
}
