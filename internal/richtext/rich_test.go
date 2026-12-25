package richtext

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
)

// rich_text_header and rich_text_divider (Slack's RichTextRenderer J825:
// RichTextHeader by level, nothing without elements; RichTextDivider).
// Synthetic fixtures.
func TestRichTextHeaderDivider(t *testing.T) {
	sec := func(s string) string {
		return `{"type":"rich_text_section","elements":[{"type":"text","text":"` + s + `"}]}`
	}
	hdr := func(level, s string) string {
		lv := ""
		if level != "" {
			lv = `"level":` + level + `,`
		}
		return `{"type":"rich_text_header",` + lv + `"elements":[{"type":"text","text":"` + s + `","style":{"bold":true}}]}`
	}
	d := blocksMsg(t, `[{"type":"rich_text","elements":[`+hdr("1", "Title")+`,`+sec("intro")+`,{"type":"rich_text_divider"},`+
		hdr("3", "Small")+`,`+hdr("", "Default")+`,`+hdr("9", "Odd")+`,`+hdr("4", "Four")+`,{"type":"rich_text_header","level":1,"elements":[]},`+sec("end")+`]}]`)
	eq(t, "header and divider", richOf(*d), []string{"header 1 first: Title", "Paragraph", "divider", "header 3: Small",
		"header 2: Default", "header 2: Odd", "header 4: Four", "Paragraph"})
	eq(t, "plain", PlainText(*d), "Title\nintro\nSmall\nDefault\nOdd\nFour\nend")
}

// richOf describes a Doc's rich_text headers and dividers through the
// API the coverage round added ("header <level>[ first]: <text>",
// "divider"; other blocks by kind). Tests reach them only through this
// file, so the red-evidence commit can stub it.
func richOf(d Doc) []string {
	var out []string
	for _, b := range d.Blocks {
		switch b.Kind {
		case RichHeader:
			s := "header " + strconv.Itoa(b.Level)
			if b.First {
				s += " first"
			}
			out = append(out, s+": "+SpansText(b.Spans))
		case RichDivider:
			out = append(out, "divider")
		default:
			out = append(out, b.kindName())
		}
	}
	return out
}

// groupRes is fakeRes in user group S1 (design) and not S2.
type groupRes struct{ fakeRes }

func (groupRes) InUsergroup(id string) bool { return id == "S1" }

// UserGroup (boot-shared fg3x) adds c-mrkdwn__user_group--mention, the
// self highlight, when the viewer is in the group (isUserInGroup over
// usergroups.membership): Karim's "pingroups are not highlighted"
// (2026-11-10). In mrkdwn and in rich_text blocks alike.
func TestUsergroupMentionOfYourGroup(t *testing.T) {
	var r groupRes
	for _, c := range []struct {
		name string
		d    Doc
	}{
		{"mrkdwn", Doc{Blocks: FromMrkdwn(r, "ping <!subteam^S1> and <!subteam^S2|@ops>")}},
		{"rich_text", FromMessage(r, &slack.Message{Blocks: json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` +
			`{"type":"usergroup","usergroup_id":"S1"},{"type":"text","text":" and "},{"type":"usergroup","usergroup_id":"S2"}]}]}]`)})},
	} {
		var mine, other *Span
		for i := range c.d.Blocks {
			for j := range c.d.Blocks[i].Spans {
				sp := &c.d.Blocks[i].Spans[j]
				if sp.Kind != Usergroup {
					continue
				}
				switch sp.ID {
				case "S1":
					mine = sp
				case "S2":
					other = sp
				}
			}
		}
		if mine == nil || other == nil {
			t.Fatalf("%s: user group spans missing: %+v", c.name, c.d.Blocks)
		}
		if !mine.Self || other.Self {
			t.Errorf("%s: your group Self %v, another group Self %v; want true, false", c.name, mine.Self, other.Self)
		}
	}
	// without the resolver method nothing is yours
	for _, b := range FromMrkdwn(R, "<!subteam^S1>") {
		for _, sp := range b.Spans {
			if sp.Kind == Usergroup && sp.Self {
				t.Errorf("Self without membership data: %+v", sp)
			}
		}
	}
}

// Workflow mentions (jp/6 WorkflowMention with Po6V
// getWorkflowSlugAttributes). Synthetic fixtures only, in the shape of a
// rich_text workflow_mention element (keys only).

func TestWorkflowMentionVariants(t *testing.T) {
	t.Cleanup(func() { SetWorkflowSlugs(nil) })
	trig := map[string]WorkflowSlug{
		"Ft0OK": {Title: "Run\u00a0deploy\u00ad"},
		"Ft0UN": {},
		"Ft0NO": {Title: "Secret", Error: "access_denied"},
		"Ft0GO": {Error: "trigger_not_found"},
	}
	SetWorkflowSlugs(func(id string) (WorkflowSlug, bool) {
		s, ok := trig[id]
		return s, ok
	})
	el := func(id string) string {
		return `{"type":"workflow_mention","function_trigger_id":"` + id + `","workflow_id":"Wf0X","text":"Element text","url":"https://slack.com/shortcuts/` + id + `/abc"}`
	}
	r := &fakeRes{}
	cases := []struct {
		id, text, icon string
		off            bool
	}{
		{"Ft0OK", "Run deploy", "play", false},
		{"Ft0UN", "Element text", "play", false}, // no workflow title: the element's text
		{"Ft0NO", "Secret", "lock", true},
		{"Ft0GO", "Deleted workflow", "trash", true},
	}
	for _, c := range cases {
		sp := slugOf(t, FromMessage(r, lrMessage(el(c.id))))
		if sp.Text != c.text || sp.Icon != c.icon || sp.Off != c.off || sp.ID != c.id || sp.URL != "https://slack.com/shortcuts/"+c.id+"/abc" {
			t.Errorf("%s: %q %q off %v id %q url %q, want %q %q %v", c.id, sp.Text, sp.Icon, sp.Off, sp.ID, sp.URL, c.text, c.icon, c.off)
		}
		if ps := sp.PartSpans(); len(ps) != 1 || ps[0].Text != c.text {
			t.Errorf("%s: parts %+v", c.id, ps)
		}
	}
	// not loaded yet: nothing drawn (isLoading)
	for _, b := range FromMessage(r, lrMessage(el("Ft0NEW"))).Blocks {
		for _, s := range b.Spans {
			if s.Kind == Canvas || s.Text == "Element text" {
				t.Errorf("an unloaded trigger drew %+v", s)
			}
		}
	}
	// without the ui's resolver: the element's text
	SetWorkflowSlugs(nil)
	if got := PlainText(FromMessage(r, lrMessage(el("Ft0OK")))); got != "Element text" {
		t.Errorf("no resolver: %q", got)
	}
}

func TestWorkflowMentionTrigger(t *testing.T) {
	blocks := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` +
		`{"type":"link","url":"https://example.com"},` +
		`{"type":"workflow_mention","function_trigger_id":"Ft0A","url":"https://slack.com/shortcuts/Ft0A/x"}]}]}]`)
	if id := WorkflowMentionTrigger(blocks, "https://slack.com/shortcuts/Ft0A/x"); id != "Ft0A" {
		t.Errorf("mention: %q", id)
	}
	if id := WorkflowMentionTrigger(blocks, "https://example.com"); id != "" {
		t.Errorf("a plain link: %q", id)
	}
	if id := WorkflowMentionTrigger(nil, "x"); id != "" {
		t.Errorf("no blocks: %q", id)
	}
}

func TestSanitizeSlugText(t *testing.T) {
	if got := sanitizeSlugText("\u200bA\u2028B C\u00a0D\u00ade\ufeff"); got != "A\nB C De" {
		t.Errorf("%q", got)
	}
}

// botStateRes is the fake resolver with members' state: U0BOT00001 and
// U0BOT00002 loaded, U0BOTDELE1 deleted, U0GONE0001 not found by
// users.info (Slack's non-existent member: known, not deleted); any other
// member-shaped id is still being fetched.
type botStateRes struct{ fakeRes }

func (botStateRes) MemberDeleted(id string) (bool, bool) {
	switch id {
	case "U0BOT00001", "U0BOT00002", "U0GONE0001":
		return false, true
	case "U0BOTDELE1":
		return true, true
	}
	return false, false
}

// share_shortcut: Slack's ShareShortcut (boot-shared KrN7) takes the
// block's own fields (createShortcutFromBlock 1BgL) and draws
// WorkflowEntity, its state from the workflow's bot member; the byline is
// WorkflowTriggerTypeLabel (b2Ud). Synthetic blocks in the shape the API
// sends (the one real one, 2026-11-18: app_collaborators, app_id,
// bot_user_id, button_label, description, function_trigger_id,
// is_workflow_app, owning_team_id, share_url, title, trigger_type,
// trigger_subtype, url, workflow_id…).
func TestShareShortcutBlock(t *testing.T) {
	defer withTriggerIcons("https://wf.test/app.png")()
	sc := func(extra string) string {
		return `[{"type":"share_shortcut","block_id":"s1","function_trigger_id":"Ft0SHORT01","app_id":"A0001","owning_team_id":"T1",
			"title":"Request a review","description":"Asks the team for a review","share_url":"https://slack.com/shortcuts/Ft0SHORT01/abc",
			"workflow_id":"Wf0001","button_label":"Start","app_collaborators":["U2"],"is_workflow_app":true` + extra + `}]`
	}
	cases := []struct {
		name, blocks string
		want         []string
	}{
		{"a link trigger: Start Workflow trips its url, no byline",
			sc(`,"trigger_type":"shortcut","url":"https://slack.com/shortcuts/Ft0SHORT01/def","bot_user_id":"U0BOT00001"`),
			[]string{"enabled shortcut Request a review|Asks the team for a review|url=https://slack.com/shortcuts/Ft0SHORT01/def|byline=|bicon=|icon=https://wf.test/app.png|ai=false|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
		{"no trigger_type is a link trigger; contains_ai_steps is the AI badge",
			sc(`,"url":"https://slack.com/shortcuts/Ft0SHORT01/def","bot_user_id":"U0BOT00002","contains_ai_steps":true`),
			[]string{"enabled shortcut Request a review|Asks the team for a review|url=https://slack.com/shortcuts/Ft0SHORT01/def|byline=|bicon=|icon=https://wf.test/app.png|ai=true|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
		{"an event trigger words its event and has no Start button",
			sc(`,"trigger_type":"event","trigger_subtype":"reaction_added","url":"https://slack.com/shortcuts/x","bot_user_id":"U0BOT00001"`),
			[]string{"enabled event Request a review|Asks the team for a review|url=|byline=Starts when a reaction is used|bicon=add-reaction|icon=https://wf.test/app.png|ai=false|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
		{"an event subtype Slack doesn't know has no byline; a slack#/events/ prefix is stripped",
			"", nil},
		{"scheduled",
			sc(`,"trigger_type":"scheduled","bot_user_id":"U0BOT00001"`),
			[]string{"enabled scheduled Request a review|Asks the team for a review|url=|byline=Starts on a schedule|bicon=clock|icon=https://wf.test/app.png|ai=false|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
		{"a member-shaped bot still being fetched is the loading card (isUnknownObject)",
			sc(`,"url":"https://slack.com/shortcuts/Ft0SHORT01/def","bot_user_id":"U0BOT00009"`),
			[]string{"loading shortcut Request a review|Asks the team for a review|url=https://slack.com/shortcuts/Ft0SHORT01/def|byline=|bicon=|icon=https://wf.test/app.png|ai=false|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
		// getMemberById: no id, an id that isn't member-shaped and a member
		// users.info didn't find are non-existent members, not unknown
		{"no bot at all is the enabled card",
			sc(`,"url":"https://slack.com/shortcuts/Ft0SHORT01/def"`),
			[]string{"enabled shortcut Request a review|Asks the team for a review|url=https://slack.com/shortcuts/Ft0SHORT01/def|byline=|bicon=|icon=https://wf.test/app.png|ai=false|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
		{"a bot id that isn't member-shaped is the enabled card",
			sc(`,"url":"https://slack.com/shortcuts/Ft0SHORT01/def","bot_user_id":"U9"`),
			[]string{"enabled shortcut Request a review|Asks the team for a review|url=https://slack.com/shortcuts/Ft0SHORT01/def|byline=|bicon=|icon=https://wf.test/app.png|ai=false|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
		{"a bot users.info didn't find is the enabled card",
			sc(`,"url":"https://slack.com/shortcuts/Ft0SHORT01/def","bot_user_id":"U0GONE0001"`),
			[]string{"enabled shortcut Request a review|Asks the team for a review|url=https://slack.com/shortcuts/Ft0SHORT01/def|byline=|bicon=|icon=https://wf.test/app.png|ai=false|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
		{"a service trigger names its service",
			sc(`,"trigger_type":"service","service_name":"GitHub","bot_user_id":"U0BOT00001"`),
			[]string{"enabled service Request a review|Asks the team for a review|url=|byline=Starts with a GitHub event|bicon=code|icon=https://wf.test/app.png|ai=false|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
		{"a service trigger without a service_name: a third party",
			sc(`,"trigger_type":"service","bot_user_id":"U0BOT00001"`),
			[]string{"enabled service Request a review|Asks the team for a review|url=|byline=Starts with a third party event|bicon=code|icon=https://wf.test/app.png|ai=false|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
		{"a deleted bot: the workflow no longer exists",
			sc(`,"url":"https://slack.com/shortcuts/Ft0SHORT01/def","bot_user_id":"U0BOTDELE1"`),
			[]string{"deleted shortcut Request a review|Asks the team for a review|url=https://slack.com/shortcuts/Ft0SHORT01/def|byline=|bicon=|icon=https://wf.test/app.png|ai=false|share=https://slack.com/shortcuts/Ft0SHORT01/abc|wf=Wf0001"}},
	}
	for _, c := range cases {
		if c.want == nil { // the prefixed subtype
			d := FromMessage(botStateRes{}, msg(t, `{"ts":"1.0","text":"x","blocks":`+sc(`,"trigger_type":"event","trigger_subtype":"slack#/events/user_joined_channel/C1","bot_user_id":"U0BOT00001"`)+`}`))
			got := shortcutOf(d)
			if len(got) != 1 || !strings.Contains(got[0], "byline=Starts when someone joins a channel|bicon=user-add") {
				t.Errorf("%s: %q", c.name, got)
			}
			d = FromMessage(botStateRes{}, msg(t, `{"ts":"1.0","text":"x","blocks":`+sc(`,"trigger_type":"event","trigger_subtype":"weather_changed","bot_user_id":"U0BOT00001"`)+`}`))
			if got := shortcutOf(d); len(got) != 1 || !strings.Contains(got[0], "byline=|bicon=|") {
				t.Errorf("%s: unknown subtype %q", c.name, got)
			}
			continue
		}
		d := FromMessage(botStateRes{}, msg(t, `{"ts":"1.0","text":"x","blocks":`+c.blocks+`}`))
		eq(t, c.name, shortcutOf(d), c.want)
	}
	// KrN7: a function_trigger_id that isn't a trigger id
	// (looksLikeTriggerId, ^Ft[A-Z0-9]{7,}$) is the text, no card
	for _, id := range []string{"Ft0001", "Ft0abcdefgh", "Wf0SHORT01", ""} {
		d := FromMessage(botStateRes{}, msg(t, `{"ts":"1.0","text":"x","blocks":[{"type":"share_shortcut","function_trigger_id":"`+id+`","title":"T"}]}`))
		if got := shortcutOf(d); len(got) != 0 {
			t.Errorf("trigger id %q: a card %q", id, got)
		}
		eq(t, "trigger id "+id, d.Blocks, []Block{{Kind: Paragraph, Kit: true, Spans: []Span{tx("UNKNOWN SHORTCUT TYPE")}}})
	}
	// in an attachment, as the real one came (a shared workflow link's unfurl)
	d := FromMessage(botStateRes{}, msg(t, `{"ts":"1.0","text":"<https://slack.com/shortcuts/Ft0SHORT01/abc>","attachments":[{"id":1,"from_url":"https://slack.com/shortcuts/Ft0SHORT01/abc","blocks":`+
		sc(`,"url":"https://slack.com/shortcuts/Ft0SHORT01/def","bot_user_id":"U0BOT00001"`)+`}]}`))
	found := false
	for _, b := range d.Blocks {
		if b.Att != nil {
			found = len(shortcutOf(Doc{Blocks: b.Att.Text})) == 1
		}
	}
	if !found {
		t.Errorf("attachment: no card in %s", dump(d.Blocks))
	}
}

// shortcutOf describes a Doc's share_shortcut cards (shortcut.go) as
// "<state> <type> <title>|<description>|url=…|byline=…|icon=…|ai=…".
// withTriggerIcons installs a workflow slug resolver that knows every
// trigger with icon. Tests reach the card only through this file, so the
// red-evidence commit can stub it.
func shortcutOf(d Doc) []string {
	var out []string
	for _, b := range d.Blocks {
		if b.Kind != ShortcutBlock || b.Shortcut == nil {
			continue
		}
		s := b.Shortcut
		out = append(out, s.State+" "+s.TriggerType+" "+s.Title+"|"+s.Description+"|url="+s.URL+"|byline="+s.Byline+
			"|bicon="+s.BylineIcon+"|icon="+s.Icon+"|ai="+strconv.FormatBool(s.AI)+"|share="+s.ShareURL+"|wf="+s.WorkflowID)
	}
	return out
}

func withTriggerIcons(icon string) func() {
	SetWorkflowSlugs(func(string) (WorkflowSlug, bool) { return WorkflowSlug{Title: "t", Icon: icon}, true })
	return func() { SetWorkflowSlugs(nil) }
}
