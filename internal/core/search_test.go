package core

import (
	"context"
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// wantForm checks p against want; "*" means any non-empty value.
func wantForm(t *testing.T, name string, p url.Values, want map[string]string) {
	t.Helper()
	for k, v := range want {
		got, ok := p[k]
		switch {
		case !ok:
			t.Errorf("%s: %s missing", name, k)
		case v == "*":
			if len(got) != 1 || got[0] == "" {
				t.Errorf("%s: %s = %q, want a value", name, k, got)
			}
		case len(got) != 1 || got[0] != v:
			t.Errorf("%s: %s = %q, want %q", name, k, got, v)
		}
	}
	for k := range p {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: extra arg %s=%q (Slack doesn't send it)", name, k, p.Get(k))
		}
	}
}

// base is the searchModules fetcher's args for every module.
func base(module, query, count, sctx string) map[string]string {
	return map[string]string{"module": module, "query": query, "page": "1", "client_req_id": "*", "search_session_id": "*",
		"extracts": "1", "highlight": "1", "max_extract_len": "200", "extra_message_data": "1", "no_user_profile": "1",
		"count": count, "file_title_only": "false", "query_rewrite_disabled": "false", "include_files_shares": "1",
		"search_context": sctx}
}

func merge(a map[string]string, b map[string]string) map[string]string {
	for k, v := range b {
		a[k] = v
	}
	return a
}

// gap-w24: the messages sort's server override, from Slack's CDN build
// fa938a086569. client-boot rZ6M getSearchParams sends
// disable_sort_override when the window's disableSortOverride is on (the
// sort select's disableSortOverride thunk, dispatched when Most relevant
// is picked), as search in channel (O8Qt) does from its sort handler; the
// messages response's sort_forced_to_recent (only a JSON true) is the
// module's sortForcedToRecent. Fake Slack only.

// smOf is what TestSearchMatches reads of searchMatches: per result, the
// matched attachments' keys and files' ids (the red evidence run swaps
// this file for a stub).
func smOf(raw []byte) map[[2]int][2]map[string]bool {
	out := map[[2]int][2]map[string]bool{}
	for k, v := range searchMatches(raw) {
		out[k] = [2]map[string]bool{v.Attachments, v.Files}
	}
	return out
}

// The window's search filter suggestions (search_suggest.go): Slack's
// parseSuggestions (client-boot rZ6M, build 2c0d02ca130f) merges each new
// search's filter_suggestions into the last ones, the request's own in: /
// from: first. Synthetic ids only.

func suggIDs(ss []FilterSuggestion) string {
	var out []string
	for _, s := range ss {
		id := s.ID
		if s.Checked {
			id += "*"
		}
		out = append(out, id)
	}
	return strings.Join(out, ",")
}

// Wave 7 (exp_wave7.go): the density card's gate (FvhF Ui), the search
// answer's requestor_replied and first highlighted block, and
// SearchRepliesAction's fetch of the viewer's latest reply. Fake Slack
// only.

func TestSearch(t *testing.T) {
	// The results page's module calls carry exactly the args app.slack.com
	// sent for "test" (captured 2026-11-08), one session for all of them.
	t.Run("ModuleParams", func(t *testing.T) {
		s := NewSearchSession()
		rc := `{"active_cid":"","recent_filter_in":[],"recent_filter_from":[]}`
		wantForm(t, "messages", messageSearchParams(SearchOpts{Query: "test", Session: s}, false, false),
			merge(base("messages", "test", "20", "desktop_messages_tab"), map[string]string{
				"search_exclude_bots": "false", "search_only_my_channels": "false", "spell_correction": "FUZZY_MATCH",
				"search_only_team": "", "facets_result_count": "5", "query_refinement_suggestions_version": "1",
				"recent_channels": "", "sort": "score", "sort_dir": "desc", "max_filter_suggestions": "10",
				"request_context": rc, "search_tab_filter": "messages", "search_tab_sort": "score"}))
		p := messageSearchParams(SearchOpts{Query: "test", Session: s, Sort: "oldest", ExactOnly: true,
			RecentChannels: []string{"C1", "D2"}, ActiveCID: "C1"}, true, true)
		for k, v := range map[string]string{"sort": "timestamp", "sort_dir": "asc", "search_exact_matches_only": "true",
			"search_exclude_bots": "true", "search_only_my_channels": "true", "recent_channels": "C1,D2", "search_tab_sort": "timestamp"} {
			if p.Get(k) != v {
				t.Errorf("messages (prefs on, oldest, exact): %s = %q, want %q", k, p.Get(k), v)
			}
		}
		var ctxJSON map[string]any
		if json.Unmarshal([]byte(p.Get("request_context")), &ctxJSON) != nil || ctxJSON["active_cid"] != "C1" {
			t.Errorf("request_context = %s", p.Get("request_context"))
		}
		if p.Get("search_session_id") != s.ID || p.Get("client_req_id") != s.ReqID {
			t.Error("the session ids aren't the search's")
		}
		wantForm(t, "dms", messageSearchParams(SearchOpts{Query: "test", Module: ModDMs, Session: s}, true, true),
			base("dms", "test", "40", "desktop_dms_tab"))
		files := merge(base("files", "test", "0", "desktop_files_tab"), map[string]string{
			"search_exclude_bots": "false", "search_only_my_channels": "false", "search_only_team": "", "facets_result_count": "5",
			"sort": "timestamp", "sort_dir": "desc", "max_filter_suggestions": "10", "request_context": rc,
			"search_tab_filter": "messages", "search_tab_sort": "score"})
		wantForm(t, "files", fileSearchParams(FileSearchOpts{Query: "test", CountOnly: true, Session: s}, false, false), files)
		canv := merge(map[string]string{}, files)
		canv["query"], canv["search_context"] = "type:quip test", "desktop_canvases_tab"
		wantForm(t, "canvases", fileSearchParams(FileSearchOpts{Query: "test", Canvases: true, CountOnly: true, Session: s}, false, false), canv)
		wantForm(t, "channels", channelSearchParams("test", 1, s, false), merge(base("channels", "test", "20", "desktop_channels_tab"),
			map[string]string{"search_only_my_channels": "false", "channel_type": "all", "external_shared_team_ids": "",
				"exclude_my_channels": "0", "request_context": rc, "spell_correction": "FUZZY_MATCH", "sort": "relevant",
				"sort_dir": "desc", "search_only_team": ""}))
		wantForm(t, "people", peopleSearchParams("test", 1, s), merge(base("people", "test", "20", "desktop_people_tab"),
			map[string]string{"tz": "", "external_shared_team_ids": "", "custom_fields": "{}", "hide_deactivated_users": "0",
				"request_context": rc, "spell_correction": "FUZZY_MATCH", "sort": "relevant", "sort_dir": "desc",
				"search_only_team": "", "profile_location": "", "profile_title": "", "profile_division": "",
				"profile_department": "", "profile_celebration": ""}))
		// the popover's Recent messages
		now := time.Unix(1794199974, 0)
		wantForm(t, "inline", inlineParams(InlineOpts{Query: "test", RecentChannels: []string{"C1", "D2"}, FromMe: true, WithMe: true,
			Session: s, Now: now}),
			map[string]string{"search_session_id": s.ID, "client_req_id": s.ReqID, "max_ts": "1794199974", "count": "3",
				"page": "1", "query": "test", "thread_replies": "", "extract_len": "110", "recent_channels": "C1,D2",
				"from_me": "true", "with_me": "true"})
		// QuickMessageResultsOn false (a free team): only the open channel,
		// from/with me false
		wantForm(t, "inline (off)", inlineParams(InlineOpts{Query: "test", Channel: "C1", Session: s, Now: now}),
			map[string]string{"search_session_id": s.ID, "client_req_id": s.ReqID, "max_ts": "1794199974", "count": "3",
				"page": "1", "query": "test", "thread_replies": "", "extract_len": "110", "channel": "C1",
				"from_me": "false", "with_me": "false"})
		// search in channel (⌘F): the channel's in: replaces any other
		wantForm(t, "in channel", messageSearchParams(SearchOpts{Query: "in:<#C9|x> deploy", InChannel: "C1", Sort: "timestamp", Session: s}, true, true),
			merge(base("messages", "in:<#C1> deploy", "10", "search_in_channel"), map[string]string{
				"search_exclude_bots": "false", "sort": "timestamp", "sort_dir": "desc"}))
	})

	// The fake answers in app.slack.com's shapes: two pages for the
	// fixture word, highlight markers stripped, filter suggestions, the
	// modifiers, the prefs and search.inline's extracts.
	t.Run("AgainstFake", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		r, err := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord})
		if err != nil {
			t.Fatal(err)
		}
		if r.Total != fakeslack.SearchFixtureCount || r.Pages != 2 || r.Page != 1 || len(r.Messages) != 20 {
			t.Fatalf("page 1: total %d pages %d page %d, %d messages", r.Total, r.Pages, r.Page, len(r.Messages))
		}
		for _, m := range r.Messages {
			if strings.ContainsAny(m.Text, "\ue000\ue001") {
				t.Fatalf("highlight markers left in %q", m.Text)
			}
			if !strings.Contains(m.Text, fakeslack.SearchWord) || m.Permalink == "" || m.Channel == "" {
				t.Fatalf("result %+v", m)
			}
		}
		if len(r.FilterFrom) == 0 || len(r.FilterIn) == 0 || r.FilterIn[0].Count == 0 {
			t.Errorf("filter_suggestions: in %v from %v", r.FilterIn, r.FilterFrom)
		}
		r2, err := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord, Page: 2})
		if err != nil || r2.Page != 2 || len(r2.Messages) != fakeslack.SearchFixtureCount-20 {
			t.Fatalf("page 2: %v page %d, %d messages", err, r2.Page, len(r2.Messages))
		}
		th, _ := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord + " is:thread"})
		if th.Total == 0 || th.Total >= r.Total {
			t.Errorf("is:thread: %d of %d", th.Total, r.Total)
		}
		for _, m := range th.Messages {
			if m.ReplyCount == 0 {
				t.Errorf("is:thread result without replies: %+v", m)
			}
		}
		old, _ := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord, Sort: "oldest"})
		if len(old.Messages) == 0 || old.Messages[0].TS > old.Messages[len(old.Messages)-1].TS {
			t.Error("oldest isn't oldest first")
		}
		none, _ := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchNothing})
		if none.Total != 0 || len(none.Messages) != 0 {
			t.Errorf("no-results query: %d", none.Total)
		}
		dms, _ := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord, Module: ModDMs})
		if dms.Total != 1 || !strings.HasPrefix(dms.Messages[0].Channel, "D") {
			t.Errorf("dms: %+v", dms)
		}
		// the prefs go out as Slack's params
		if err := a.SetPref(ctx, "search_exclude_bots", true); err != nil {
			t.Fatal(err)
		}
		_, _ = a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord, ExactOnly: true})
		forms := fs.SearchForms("search.modules.messages")
		last := forms[len(forms)-1]
		if last.Get("search_exclude_bots") != "true" || last.Get("search_exact_matches_only") != "true" {
			t.Errorf("prefs not sent: %v", last)
		}

		in, err := a.SearchInline(ctx, InlineOpts{Query: fakeslack.SearchWord})
		if err != nil || len(in.Messages) != 3 || in.Total != fakeslack.SearchFixtureCount {
			t.Fatalf("inline: %v %d of %d", err, len(in.Messages), in.Total)
		}
		// the fake sends the markers JSON-escaped, as Slack does
		for _, m := range in.Messages {
			if strings.ContainsAny(m.Text, "\ue000\ue001\ufffd") || !strings.Contains(strings.ToLower(m.Text), fakeslack.SearchWord) || m.User == "" {
				t.Errorf("inline hit %+v", m)
			}
		}
		files, err := a.AutocompleteFiles(ctx, "zephyr")
		if err != nil || len(files) != 1 || files[0].Title != fakeslack.SearchFileTitle {
			t.Errorf("autocomplete.files: %v %+v", err, files)
		}
		fp, err := a.SearchFiles(ctx, FileSearchOpts{Query: "zephyr"})
		if err != nil || fp.Total != 1 || len(fp.Files) != 1 {
			t.Errorf("files tab: %v %+v", err, fp)
		}
		n, err := a.ModuleCount(ctx, ModFiles, "zephyr", NewSearchSession())
		if err != nil || n != 1 {
			t.Errorf("files count %d %v", n, err)
		}
		if err := a.SaveSearch(ctx, " zephyr "); err != nil {
			t.Fatal(err)
		}
		if s := fs.SavedSearches(); len(s) != 1 || s[0] != "zephyr" {
			t.Errorf("search.save terms %v", s)
		}
	})

	// Search feedback goes out the way Slack's thunks send it, and only to
	// the fake: CombinedSearchFeedbackModal's feedback.submitEnterpriseSearchFeedback
	// (type feedback, feedback_type, text, contact, category, query, the JSON
	// payload, is_test false) and search in channel's search.feedback
	// (client_token, type search, payload).
	t.Run("FeedbackCalls", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		pl := map[string]any{"search_session_id": "S1", "query": "zephyr", "client_version": SearchFeedbackClientVersion}
		if err := a.SubmitSearchFeedback(ctx, SearchFeedback{FeedbackType: "omniswitcher", Category: "missing_results",
			Text: "the channel I wanted isn't there", Contact: true, Query: "zephyr", Payload: pl}); err != nil {
			t.Fatal(err)
		}
		forms := fs.SearchForms("feedback.submitEnterpriseSearchFeedback")
		if len(forms) != 1 {
			t.Fatalf("%d feedback calls", len(forms))
		}
		forms[0].Del("token") // the client's, on every call
		wantForm(t, "feedback.submitEnterpriseSearchFeedback", forms[0], map[string]string{
			"type": "feedback", "feedback_type": "omniswitcher", "text": "the channel I wanted isn't there", "contact": "true",
			"category": "missing_results", "query": "zephyr", "payload": "*", "is_test": "false"})
		var got map[string]any
		if err := json.Unmarshal([]byte(forms[0].Get("payload")), &got); err != nil || got["query"] != "zephyr" ||
			got["client_version"] != "noversion" {
			t.Errorf("payload %q: %v", forms[0].Get("payload"), err)
		}

		if err := a.SearchFeedbackDialog(ctx, map[string]any{"module": "inChannel"}); err != nil {
			t.Fatal(err)
		}
		forms = fs.SearchForms("search.feedback")
		if len(forms) != 1 {
			t.Fatalf("%d search.feedback calls", len(forms))
		}
		forms[0].Del("token")
		wantForm(t, "search.feedback", forms[0], map[string]string{"client_token": "*", "type": "search", "payload": `{"module":"inChannel"}`})
		if tok := forms[0].Get("client_token"); !strings.HasPrefix(tok, "web-") || !a.Interactive().ours(tok, 10000) {
			t.Errorf("client_token %q isn't one Interactive queued", tok)
		}
	})

	// The other tabs' Sort selects are getSortParams': files and canvases
	// default to Most relevant (score) and only count-only calls are forced
	// to the newest first; channels and people send their choice; Exclude
	// archived is channel_type exclude_archived.
	t.Run("TabSorts", func(t *testing.T) {
		for v, want := range map[string][2]string{"score": {"score", "desc"}, "timestamp": {"timestamp", "desc"},
			"timestamp_asc": {"timestamp", "asc"}, "created": {"created", "desc"}, "created_asc": {"created", "asc"},
			"name": {"name", "asc"}, "name_desc": {"name", "desc"}, "member_count": {"member_count", "desc"},
			"member_count_asc": {"member_count", "asc"}, "relevant": {"relevant", "desc"},
			"recentMessages": {"timestamp", "desc"}, "relevantMessages": {"score", "desc"}} {
			if s, d := SearchSortParams(v); s != want[0] || d != want[1] {
				t.Errorf("SearchSortParams(%q) = %s %s, want %s %s", v, s, d, want[0], want[1])
			}
		}
		s := NewSearchSession()
		for _, c := range []struct {
			o         FileSearchOpts
			sort, dir string
		}{
			{FileSearchOpts{Query: "x"}, "score", "desc"},
			{FileSearchOpts{Query: "x", Sort: "name"}, "name", "asc"},
			{FileSearchOpts{Query: "x", Sort: "timestamp_asc", Canvases: true}, "timestamp", "asc"},
			{FileSearchOpts{Query: "x", Sort: "name", CountOnly: true}, "timestamp", "desc"},
		} {
			c.o.Session = s
			p := fileSearchParams(c.o, false, false)
			if p.Get("sort") != c.sort || p.Get("sort_dir") != c.dir {
				t.Errorf("files %+v: sort %s %s, want %s %s", c.o, p.Get("sort"), p.Get("sort_dir"), c.sort, c.dir)
			}
		}
		if p := channelSearchParamsSort("x", "member_count_asc", 1, s, false); p.Get("sort") != "member_count" || p.Get("sort_dir") != "asc" {
			t.Errorf("channels Fewest members: %v", p)
		}
		if p := peopleSearchParamsSort("x", "name_desc", 1, s); p.Get("sort") != "name" || p.Get("sort_dir") != "desc" {
			t.Errorf("people Z to A: %v", p)
		}
		if p := messageSearchParams(SearchOpts{Query: "x", ExcludeArchived: true, Session: s}, false, false); p.Get("channel_type") != "exclude_archived" {
			t.Errorf("Exclude archived: %v", p.Get("channel_type"))
		}
	})

	// A filtered search that finds nothing gets Slack's relaxation fields
	// when the words alone find something (RelaxationSuggestion).
	t.Run("Relaxation", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		empty := ""
		for _, id := range fs.ChannelIDs() {
			r, err := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord + " in:<#" + id + ">"})
			if err == nil && r.Total == 0 {
				empty = id
				if r.Unfiltered != fakeslack.SearchFixtureCount || r.UnfilteredFilter["in"] == nil {
					t.Errorf("relaxation: %d unfiltered, filter %v", r.Unfiltered, r.UnfilteredFilter)
				}
				break
			}
		}
		if empty == "" {
			t.Fatal("no channel without the fixture word")
		}
		if r, _ := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord}); r.Unfiltered != 0 {
			t.Errorf("an unfiltered search has relaxation %d", r.Unfiltered)
		}
	})

	// The Channels and People tabs' filters reach their requests as
	// getChannelSearchApiArguments and getPeopleSearchApiArguments (client-boot
	// rZ6M, build d3de3a487b1c) send them, and the People tab keeps the
	// response's Title and Location facets.
	t.Run("TabFilters", func(t *testing.T) {
		s := SearchSession{ID: "S", ReqID: "R", QueryID: "Q"}
		for typ, want := range map[string]string{"": "all", "all": "all", "public": "private_exclude", "private": "private",
			"archived": "archived", "shared": "external_shared"} {
			p := channelTabParams(ChannelTabOpts{Query: "x", ChannelType: typ, Session: s}, false, false)
			if p.Get("channel_type") != want {
				t.Errorf("Channel type %q: channel_type %q, want %q", typ, p.Get("channel_type"), want)
			}
		}
		// All channels: Channels you've joined is search_only_my_channels,
		// Other channels exclude_my_channels (+!!search_hide_my_channels)
		if p := channelTabParams(ChannelTabOpts{Query: "x", Session: s}, true, false); p.Get("search_only_my_channels") != "true" || p.Get("exclude_my_channels") != "0" {
			t.Errorf("Channels you've joined: %v", p)
		}
		if p := channelTabParams(ChannelTabOpts{Query: "x", Session: s}, false, true); p.Get("exclude_my_channels") != "1" {
			t.Errorf("Other channels: %v", p)
		}
		p := peopleTabParams(PeopleTabOpts{Query: "x", Session: s, Titles: []string{"Engineer", "Designer"},
			Locations: []string{"New York"}, AccountType: "guests", Celebrations: []string{"new_hire"}}, true)
		for k, v := range map[string]string{"profile_title": "Engineer,Designer", "profile_location": "New York",
			"account_type": "4,5,8", "profile_celebration": "new_hire", "hide_deactivated_users": "1"} {
			if p.Get(k) != v {
				t.Errorf("people filters: %s = %q, want %q", k, p.Get(k), v)
			}
		}
		if p := peopleTabParams(PeopleTabOpts{Query: "x", Session: s, AccountType: "all"}, false); p.Has("account_type") {
			t.Errorf("Any account type sends account_type %q", p.Get("account_type"))
		}

		a, fs := canvasApp(t)
		ctx := context.Background()
		pp, err := a.SearchPeopleTabOpts(ctx, PeopleTabOpts{Query: fakeslack.SearchPeopleWord, Session: s})
		if err != nil {
			t.Fatal(err)
		}
		if len(pp.Titles) == 0 || len(pp.Locations) == 0 {
			t.Fatalf("people facets: titles %v, locations %v", pp.Titles, pp.Locations)
		}
		for i := 1; i < len(pp.Locations); i++ {
			if pp.Locations[i].Count > pp.Locations[i-1].Count {
				t.Errorf("locations not by count: %v", pp.Locations)
			}
		}
		all := pp.Total
		one, err := a.SearchPeopleTabOpts(ctx, PeopleTabOpts{Query: fakeslack.SearchPeopleWord, Session: s, Titles: []string{pp.Titles[0].Value}})
		if err != nil {
			t.Fatal(err)
		}
		if one.Total != pp.Titles[0].Count || one.Total >= all {
			t.Errorf("Title %q: %d of %d people, facet says %d", pp.Titles[0].Value, one.Total, all, pp.Titles[0].Count)
		}
		forms := fs.SearchForms("search.modules.people")
		if last := forms[len(forms)-1]; last.Get("profile_title") != pp.Titles[0].Value {
			t.Errorf("profile_title sent %q", last.Get("profile_title"))
		}
	})

	t.Run("SortOverrideParams", func(t *testing.T) {
		s := NewSearchSession()
		for _, c := range []struct {
			name string
			o    SearchOpts
			want string
		}{
			{"results page, off", SearchOpts{Query: "test", Session: s}, ""},
			{"results page, on", SearchOpts{Query: "test", Session: s, DisableSortOverride: true}, "true"},
			{"in channel, off", SearchOpts{Query: "test", InChannel: "C1", Session: s}, ""},
			{"in channel, on", SearchOpts{Query: "test", InChannel: "C1", Session: s, DisableSortOverride: true}, "true"},
		} {
			p := messageSearchParams(c.o, false, false)
			if _, has := p["disable_sort_override"]; has != (c.want != "") || p.Get("disable_sort_override") != c.want {
				t.Errorf("%s: disable_sort_override %q (sent %v), want %q", c.name, p.Get("disable_sort_override"), has, c.want)
			}
		}
		// the DMs module never sends it (getDMSearchApiArguments)
		if p := messageSearchParams(SearchOpts{Query: "test", Module: ModDMs, Session: s, DisableSortOverride: true}, false, false); p.Has("disable_sort_override") {
			t.Error("dms sent disable_sort_override")
		}
	})

	t.Run("SortForcedToRecent", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		for _, c := range []struct {
			raw    any
			module string
			want   bool
		}{
			{true, ModMessages, true},
			{false, ModMessages, false},
			{"true", ModMessages, false}, // !0 === a.sort_forced_to_recent
			{1, ModMessages, false},
			{nil, ModMessages, false},
			{true, ModDMs, false}, // only the messages module's state reads it
		} {
			raw := c.raw
			fs.SetHook(func(method string, f url.Values) (any, bool) {
				if method != "search.modules.messages" && method != "search.modules.dms" {
					return nil, false
				}
				out := map[string]any{"ok": true, "items": []any{}, "pagination": map[string]any{"total_count": 0, "page": 1, "page_count": 0}}
				if raw != nil {
					out["sort_forced_to_recent"] = raw
				}
				return out, true
			})
			r, err := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord, Module: c.module})
			if err != nil {
				t.Fatalf("%v (%s): %v", c.raw, c.module, err)
			}
			if r.SortForcedToRecent != c.want {
				t.Errorf("sort_forced_to_recent %v on %s: %v, want %v", c.raw, c.module, r.SortForcedToRecent, c.want)
			}
		}
		fs.SetHook(nil)
	})

	// A Recent searches row's Delete (rs63's query-history toolbar): rZ6M
	// searchDelete sends search.delete with the row's hash (its terms without
	// one; type slackbot for a Slackbot conversation) and drops the cached
	// history; lwKM's forget takes the query out of the local recents pref
	// (matched by canonicalSearchQuery, channel names aside) and out of every
	// later write, until it is searched again.
	t.Run("DeleteRecent", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		fs.SetSearchHistory("alpha", "beta")
		hs, err := a.RecentSearches(ctx, 10)
		if err != nil || len(hs) != 2 || hs[0].Query != "beta" || hs[0].Hash == "" {
			t.Fatalf("history %v %+v", err, hs)
		}
		if err := a.DeleteRecentSearch(ctx, hs[0]); err != nil {
			t.Fatal(err)
		}
		forms := fs.SearchForms("search.delete")
		if len(forms) != 1 || forms[0].Get("hash") != hs[0].Hash || forms[0].Has("terms") || forms[0].Has("type") {
			t.Fatalf("search.delete %v", forms)
		}
		if _, ok := a.CachedRecentSearches(10); ok {
			t.Error("the cached history survived search.delete")
		}
		if hs, _ = a.RecentSearches(ctx, 10); len(hs) != 1 || hs[0].Query != "alpha" {
			t.Errorf("history after the delete %+v", hs)
		}
		if err := a.DeleteRecentSearch(ctx, QueryHistoryItem{Query: "ask it", Slackbot: true}); err != nil {
			t.Fatal(err)
		}
		if f := fs.SearchForms("search.delete"); len(f) != 2 || f[1].Get("terms") != "ask it" || f[1].Get("type") != "slackbot" || f[1].Has("hash") {
			t.Errorf("search.delete by terms %v", f)
		}

		if q := canonicalSearchQuery("in:<#C0FAKE00001|general> plan <#C2>"); q != "in:<#C0FAKE00001> plan <#C2>" {
			t.Errorf("canonicalSearchQuery %q", q)
		}

		// recents read on: the local pref loses the query
		old := RecentsFlushDelay
		RecentsFlushDelay = time.Hour // flushed by hand
		t.Cleanup(func() { RecentsFlushDelay = old })
		pref := `{"search":[{"query":"keep","type":"SLACK","timestamp":2},` +
			`{"query":"in:<#C0FAKE00001|general> plan","type":"SLACK","timestamp":1}]}`
		if err := a.C.SetPref(ctx, prefRecents, pref); err != nil {
			t.Fatal(err)
		}
		a.SetExperimentGroup("desktop_search_recents_read", "on") // loads the pref
		waitForms(t, "the recents pref", 2, func() int { hs, _ := a.RecentSearches(ctx, 10); return len(hs) })
		a.ForgetRecentSearch("in:<#C0FAKE00001|renamed> plan")
		hs, _ = a.RecentSearches(ctx, 10)
		if len(hs) != 1 || hs[0].Query != "keep" {
			t.Errorf("local recents after the forget %+v", hs)
		}

		// later writes leave it out; searching for it again brings it back
		a.SetExperimentGroup("desktop_search_recents_write", "on")
		a.rec.mu.Lock()
		a.rec.recorded.Search = []RecentSearch{{Query: "in:<#C0FAKE00001> plan", Type: RecentSearchSlack, Timestamp: 3}}
		a.rec.mu.Unlock()
		a.RecordRecentSearch("fresh", RecentSearchSlack)
		a.FlushRecents()
		a.FlushRecentsSync()
		waitForms(t, "the recents write", 1, func() int {
			for _, s := range recentsPrefOf(t, a).Search {
				if s.Query == "fresh" {
					return 1
				}
			}
			return 0
		})
		for _, s := range recentsPrefOf(t, a).Search {
			if canonicalSearchQuery(s.Query) == "in:<#C0FAKE00001> plan" {
				t.Errorf("a forgotten query was written: %+v", recentsPrefOf(t, a).Search)
			}
		}
		a.RecordRecentSearch("in:<#C0FAKE00001|general> plan", RecentSearchSlack)
		a.rec.mu.Lock()
		gone := a.rec.forgotten["in:<#C0FAKE00001> plan"]
		a.rec.mu.Unlock()
		if gone {
			t.Error("searching for it again didn't unforget it")
		}
	})

	// SearchResult's attachmentHasSearchMatch and fileHasSearchMatch
	// (boot-shared IT2K, build a09b625d90aa) on an answer still holding its
	// highlight markers: the card draws only what matched.
	t.Run("Matches", func(t *testing.T) {
		raw := []byte(`{"items":[{"messages":[{"ts":"1","text":"x","attachments":[` +
			`{"id":1,"title":"X post","text":"nothing here"},` +
			`{"id":2,"text":"the zephyr rollout"},` +
			`{"id":3,"title":"t","extracts":{"text":[{"text":"x"}]}},` +
			`{"text":"no id but zephyr"},` +
			`{"id":5,"author_name":"Zephyr bot"}],` +
			`"files":[{"id":"F1","name":"notes.txt"},{"id":"F2","title":"zephyr.pdf"},` +
			`{"id":"F3","name":"a.txt","file_contents_hl":{"lines":[{"line":"x"}]}}]}]}]}`)
		got := smOf(raw)[[2]int{0, 0}]
		atts, files := got[0], got[1]
		for _, k := range []string{"2", "3", "idx:3", "5"} {
			if !atts[k] {
				t.Errorf("attachment %s not matched (%v)", k, atts)
			}
		}
		if atts["1"] {
			t.Error("an attachment without a marker matched")
		}
		if files["F1"] || !files["F2"] || !files["F3"] {
			t.Errorf("files %v, want F2 and F3", files)
		}
	})

	// uniqBy(concat(checked, take(uniqBy(sortBy(concat(fresh, prev),
	// -facet_count), "id"), 5)), "id"): most results first, ties in order
	// (the answer's before the last ones), five at most, the request's own
	// first and checked.
	t.Run("SuggestionsMergeLikeSlack", func(t *testing.T) {
		fs := func(pairs ...any) []FilterSuggestion {
			var out []FilterSuggestion
			for i := 0; i < len(pairs); i += 2 {
				out = append(out, FilterSuggestion{ID: pairs[i].(string), Count: pairs[i+1].(int)})
			}
			return out
		}
		cases := []struct {
			name           string
			checked        []string
			fresh, prev    []FilterSuggestion
			want           string
			wantFirstCount int
		}{
			{"first search", nil, fs("C1", 5, "C2", 3), nil, "C1,C2", 5},
			{"merged by count", nil, fs("C3", 2, "C4", 7), fs("C1", 5, "C2", 3), "C4,C1,C2,C3", 7},
			{"the request's own first", []string{"C3"}, fs("C3", 2, "C4", 7), fs("C1", 5, "C2", 3), "C3*,C4,C1,C2", 0},
			{"five at most", nil, fs("C1", 1, "C2", 2, "C3", 3, "C4", 4, "C5", 5, "C6", 6, "C7", 7), nil, "C7,C6,C5,C4,C3", 7},
			{"ties keep the answer's first", nil, fs("C9", 4), fs("C8", 4), "C9,C8", 4},
			{"one per id (the higher count)", nil, fs("C1", 2), fs("C1", 9, "C2", 1), "C1,C2", 9},
		}
		for _, c := range cases {
			got := suggMerge(c.checked, c.fresh, c.prev)
			if suggIDs(got) != c.want {
				t.Errorf("%s: %s, want %s", c.name, suggIDs(got), c.want)
				continue
			}
			if got[0].Count != c.wantFirstCount {
				t.Errorf("%s: first count %d, want %d", c.name, got[0].Count, c.wantFirstCount)
			}
		}
		in := suggFilterIDs(suggInRef, "in:<#C0AAA0001|general> in:<@U0AAA0002> -in:<#C0AAA0003> deploy")
		from := suggFilterIDs(suggFromRef, "from:<@U0AAA0004> -from:<@U0AAA0005> hi")
		if strings.Join(in, ",") != "C0AAA0001,U0AAA0002" || strings.Join(from, ",") != "U0AAA0004" {
			t.Errorf("request filters: in %v from %v", in, from)
		}
	})

	// A new messages search (FetchSuggestions) fills the window's
	// suggestions from the fake's filter_suggestions; one without it, a DM
	// search or a search in a channel leaves them; a page 2 too.
	t.Run("SuggestionsAgainstFake", func(t *testing.T) {
		a, _ := canvasApp(t)
		ctx := context.Background()
		if in, from := a.SearchSuggestions(); len(in) != 0 || len(from) != 0 {
			t.Fatalf("suggestions before any search: %v %v", in, from)
		}
		if _, err := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord}); err != nil {
			t.Fatal(err)
		}
		if in, _ := a.SearchSuggestions(); len(in) != 0 {
			t.Fatalf("a search without fetchSuggestions filled them: %v", in)
		}
		r, err := a.SearchMessages(ctx, SearchOpts{Query: fakeslack.SearchWord, FetchSuggestions: true})
		if err != nil {
			t.Fatal(err)
		}
		in, from := a.SearchSuggestions()
		if len(in) == 0 || len(in) > searchSuggTop || len(from) == 0 {
			t.Fatalf("in %v from %v", in, from)
		}
		if want := suggIDs(suggMerge(nil, r.FilterIn, nil)); suggIDs(in) != want {
			t.Errorf("in %s, want %s", suggIDs(in), want)
		}
		for _, s := range from {
			if s.ID == a.Self().ID {
				t.Errorf("you are a from suggestion")
			}
		}
		if a.SearchMessagesLoading() {
			t.Error("still loading after the answer")
		}
		// a search in one of them: it leads, checked
		ch := in[len(in)-1].ID
		if _, err := a.SearchMessages(ctx, SearchOpts{Query: "in:<#" + ch + "> " + fakeslack.SearchWord, FetchSuggestions: true}); err != nil {
			t.Fatal(err)
		}
		in2, _ := a.SearchSuggestions()
		if len(in2) == 0 || in2[0].ID != ch || !in2[0].Checked {
			t.Errorf("after in:%s: %s", ch, suggIDs(in2))
		}
	})

	// SearchInThread is Slack's searchInThread: search.inline with
	// find_in_thread, the channel and thread_ts, 100 a page, following
	// next_cursor to the end, and the matches newest first. Against the
	// fake's thread header fixtures (synthetic), one match a page.
	t.Run("InThreadPages", func(t *testing.T) {
		sz := fakeslack.Small
		sz.ThreadHeader = true
		fs, err := fakeslack.Start(sz)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fs.Close() })
		fs.FindInThreadPage = 1
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		t.Cleanup(a.Shutdown)
		ctx := context.Background()
		// "Launch checklist for Friday", "Docs are ready", "Ship it"
		got, err := a.SearchInThread(ctx, fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, "S")
		if err != nil {
			t.Fatal(err)
		}
		want := []string{fakeslack.ThreadReplyTS(1), fakeslack.ThreadReplyTS(0), fakeslack.ThreadRootTS}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("matches %v, want %v (newest first)", got, want)
		}
		forms := fs.SearchForms("search.inline")
		if len(forms) != 3 {
			t.Fatalf("%d search.inline calls, want 3 (a page each)", len(forms))
		}
		for i, f := range forms {
			for k, v := range map[string]string{"query": "S", "channel": fakeslack.ThreadPublicID, "thread_ts": fakeslack.ThreadRootTS,
				"find_in_thread": "true", "count": "100"} {
				if f.Get(k) != v {
					t.Errorf("call %d: %s=%q, want %q", i, k, f.Get(k), v)
				}
			}
			if wantCursor := []string{"", "fit:1", "fit:2"}[i]; f.Get("cursor") != wantCursor {
				t.Errorf("call %d: cursor %q, want %q", i, f.Get("cursor"), wantCursor)
			}
		}
		if got, err := a.SearchInThread(ctx, fakeslack.ThreadPublicID, fakeslack.ThreadRootTS, "nothing like it"); err != nil || len(got) != 0 {
			t.Errorf("no match: %v %v", got, err)
		}
	})

	t.Run("HitBlockAndRequestorReplied", func(t *testing.T) {
		a, fs := canvasApp(t)
		ch := fs.ChannelIDs()[0]
		rt := func(s string) map[string]any {
			return map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": "rich_text_section",
				"elements": []any{map[string]any{"type": "text", "text": s}}}}}
		}
		mark := func(s string) string { return "" + s + "" }
		fs.SetHook(func(method string, f url.Values) (any, bool) {
			if method != "search.modules.messages" {
				return nil, false
			}
			msgs := []any{
				// five blocks, the match in the fourth
				map[string]any{"ts": "1700000001.000100", "user": fakeslack.SelfID, "text": "a b c " + mark("zephyr") + " e",
					"blocks": []any{rt("a"), rt("b"), rt("c"), rt(mark("zephyr")), rt("e")}, "requestor_replied": true,
					"reply_count": 2, "thread_ts": "1700000001.000100"},
				// three blocks: compactCardBlocks keeps them whole
				map[string]any{"ts": "1700000002.000100", "user": fakeslack.SelfID, "text": "x",
					"blocks": []any{rt("x"), rt("y"), rt(mark("zephyr"))}},
				// no match marker at all
				map[string]any{"ts": "1700000003.000100", "user": fakeslack.SelfID, "text": "p",
					"blocks": []any{rt("p"), rt("q"), rt("r"), rt("s")}},
			}
			var items []any
			for _, m := range msgs {
				items = append(items, map[string]any{"channel": map[string]any{"id": ch, "name": "general", "is_channel": true},
					"messages": []any{m}})
			}
			return map[string]any{"ok": true, "items": items, "pagination": map[string]any{"total_count": 3, "page": 1, "page_count": 1}}, true
		})
		defer fs.SetHook(nil)
		r, err := a.SearchMessages(context.Background(), SearchOpts{Query: fakeslack.SearchWord})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Messages) != 3 {
			t.Fatalf("%d results", len(r.Messages))
		}
		m0, m1, m2 := r.Messages[0], r.Messages[1], r.Messages[2]
		if m0.SearchHitBlock != 3 || !m0.RequestorReplied {
			t.Errorf("five blocks: hit block %d, requestor_replied %v; want 3 and true", m0.SearchHitBlock, m0.RequestorReplied)
		}
		if m1.SearchHitBlock != 0 || m1.RequestorReplied {
			t.Errorf("three blocks: hit block %d, requestor_replied %v; want 0 and false", m1.SearchHitBlock, m1.RequestorReplied)
		}
		if m2.SearchHitBlock != 0 {
			t.Errorf("no marker: hit block %d, want 0", m2.SearchHitBlock)
		}
		if m0.Text != "a b c zephyr e" {
			t.Errorf("markers left in the text: %q", m0.Text)
		}
	})

	t.Run("ViewerReply", func(t *testing.T) {
		a, fs := canvasApp(t)
		ch := fs.ChannelIDs()[0]
		root := "1700000000.000100"
		var mu sync.Mutex
		var forms []url.Values
		fs.SetHook(func(method string, f url.Values) (any, bool) {
			if method != "conversations.replies" || f.Get("ts") != root {
				return nil, false
			}
			mu.Lock()
			forms = append(forms, f)
			mu.Unlock()
			msg := func(ts, user, text string) map[string]any {
				return map[string]any{"type": "message", "ts": ts, "user": user, "text": text, "thread_ts": root}
			}
			if f.Get("latest") == "" {
				// the first page: the root and others' replies, more before
				return map[string]any{"ok": true, "has_more": true, "messages": []any{
					msg(root, "U0000000002", "root"), msg("1700000005.000100", "U0000000002", "theirs"),
					msg("1700000006.000100", "U0000000003", "theirs too")}}, true
			}
			return map[string]any{"ok": true, "has_more": false, "messages": []any{
				msg("1700000002.000100", fakeslack.SelfID, "my first answer"), msg("1700000003.000100", fakeslack.SelfID, "my last answer"),
				msg("1700000004.000100", "U0000000002", "after mine")}}, true
		})
		defer fs.SetHook(nil)
		m, ok, err := a.SearchViewerReply(context.Background(), ch, root)
		if err != nil || !ok {
			t.Fatalf("SearchViewerReply: ok %v, %v", ok, err)
		}
		if m.TS != "1700000003.000100" || m.Text != "my last answer" {
			t.Errorf("the viewer's latest reply: %s %q", m.TS, m.Text)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(forms) != 2 {
			t.Fatalf("%d conversations.replies calls, want 2", len(forms))
		}
		want := []struct{ limit, latest string }{{"100", ""}, {"400", "1700000005.000100"}}
		for i, f := range forms {
			if f.Get("channel") != ch || f.Get("limit") != want[i].limit || f.Get("latest") != want[i].latest ||
				f.Get("reason") != "search-engagement-badge-reply-preview" {
				t.Errorf("call %d: %v", i+1, f)
			}
		}
	})
}

func TestFindMessages(t *testing.T) {
	// Slack's highlight markers come raw or JSON-escaped (\ue000, any hex
	// case); all go before decoding, and an escaped backslash stays.
	t.Run("StripHighlightJSON", func(t *testing.T) {
		for _, c := range []struct{ in, want string }{
			{`{"text":"a \ue000zephyr\ue001 b"}`, "a zephyr b"},
			{`{"text":"\uE000Zephyr\uE001 rollout"}`, "Zephyr rollout"},
			{"{\"text\":\"raw \ue000hit\ue001\"}", "raw hit"},
			{`{"text":"mixed \ue000one\ue001 and ` + "\ue000two\ue001" + `"}`, "mixed one and two"},
			{`{"text":"a literal \\ue000 stays"}`, `a literal \ue000 stays`},
			{`{"text":"\\\ue000x\ue001"}`, `\x`},
			{`{"text":"\u00e9t\u00e9 \ue002"}`, "été \ue002"},
			{`{"text":"plain"}`, "plain"},
		} {
			var v struct{ Text string }
			if err := json.Unmarshal(stripHighlightJSON([]byte(c.in)), &v); err != nil || v.Text != c.want {
				t.Errorf("%s: %q, %v; want %q", c.in, v.Text, err, c.want)
			}
		}
		for _, c := range []struct {
			in   string
			want bool
		}{{`"\ue000"`, true}, {`"\uE000"`, true}, {"\"\ue000\"", true}, {`"\ue001"`, false},
			{"\"\ue001\"", false}, {`"\\ue000"`, false}, {`"x"`, false}} {
			if got := hasHighlightStart([]byte(c.in)); got != c.want {
				t.Errorf("hasHighlightStart(%s) = %v", c.in, got)
			}
		}
	})

	// QuickMessageResultsOn is Y/3h E, which replaced omni_quick_message_results
	// (build 8f19be21ed7e, the 2026-11-21 drift): a team with a plan, or an
	// enterprise's, whatever the old experiment's group.
	t.Run("QuickMessageResultsFollowPlan", func(t *testing.T) {
		a, _ := testApp(t)
		a.C.Creds.EnterpriseID = ""
		a.SetExperimentGroup("omni_quick_message_results", "on") // the dropped gate: no effect
		a.setTeamPlan("", "")
		if a.QuickMessageResultsOn() {
			t.Error("a free team has quick message results")
		}
		a.SetExperimentGroup("omni_quick_message_results", "off")
		a.setTeamPlan("std", "")
		if !a.QuickMessageResultsOn() {
			t.Error("a paid team has none")
		}
		a.setTeamPlan("", "E1")
		if !a.QuickMessageResultsOn() {
			t.Error("an enterprise workspace has none")
		}
		a.setTeamPlan("", "")
		a.C.Creds.EnterpriseID = "E1" // signed in to a grid: true before team.info says so
		if !a.QuickMessageResultsOn() {
			t.Error("a grid sign-in has none")
		}
	})
}
