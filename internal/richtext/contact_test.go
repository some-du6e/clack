package richtext

import (
	"strings"
	"testing"
)

func TestCards(t *testing.T) {
	t.Run("CardBlock", testCardBlock)
	t.Run("CheckLists", testCheckLists)
	t.Run("ContactCardDecode", testContactCardDecode)
	t.Run("ContactActions", testContactActions)
}

// A card block is Slack's Card (boot-shared ARtW → 7Xkb): its hero
// image, icon (the slack_icon wins), title and subtitle, body, subtext and
// its actions split by partitionActions (fWi9): with three or more the
// danger ones go left, the rest sit right, danger first and primary last;
// a button's type is getButtonType (szY5: style_v2, then style).
func testCardBlock(t *testing.T) {
	btn := func(id, style, v2 string) string {
		s := `{"type":"button","action_id":"` + id + `","text":{"type":"plain_text","text":"` + id + `"}`
		if style != "" {
			s += `,"style":"` + style + `"`
		}
		if v2 != "" {
			s += `,"style_v2":"` + v2 + `"`
		}
		return s + `}`
	}
	cases := []struct {
		name, blocks string
		want         []string
	}{
		{"every part; two actions sit right, the primary last",
			`[{"type":"card","block_id":"c1","hero_image":{"type":"image","image_url":"https://img.test/h.png","alt_text":"harbour"},
			  "icon":{"type":"image","image_url":"https://img.test/i.png","alt_text":"app"},
			  "title":{"type":"mrkdwn","text":"*Plan* it"},"subtitle":{"type":"mrkdwn","text":"Due Friday"},
			  "body":{"type":"mrkdwn","text":"Review the roadmap"},"subtext":{"type":"mrkdwn","text":"Updated"},
			  "actions":[` + btn("open", "primary", "") + `,` + btn("later", "", "") + `]}]`,
			[]string{"hero=https://img.test/h.png|alt=harbour|icon=https://img.test/i.png|slack=|title=Plan it|subtitle=Due Friday|" +
				"body=Review the roadmap|subtext=Updated|left=[]|right=[later/ open/primary]"}},
		{"three actions: the danger one goes left; style_v2 wins over style",
			`[{"type":"card","block_id":"c2","slack_icon":{"name":"calendar"},"icon":{"type":"image","image_url":"https://img.test/i.png"},
			  "title":{"type":"plain_text","text":"Review"},
			  "actions":[` + btn("decline", "danger", "") + `,` + btn("accept", "primary", "") + `,` + btn("maybe", "danger", "default") + `]}]`,
			[]string{"hero=|alt=|icon=https://img.test/i.png|slack=calendar|title=Review|subtitle=|body=|subtext=|left=[decline/danger]|" +
				"right=[maybe/ accept/primary]"}},
		{"under three actions nothing goes left: danger first",
			`[{"type":"card","block_id":"c3","actions":[` + btn("ok", "primary", "") + `,` + btn("delete", "danger", "") + `]}]`,
			[]string{"hero=|alt=|icon=|slack=|title=|subtitle=|body=|subtext=|left=[]|right=[delete/danger ok/primary]"}},
	}
	for _, c := range cases {
		eq(t, c.name, cardOf(*blocksMsg(t, c.blocks)), c.want)
	}
}

// cardOf describes a Doc's cards (card.go) as "hero=…|alt=…|icon=…|
// slack=…|title=…|subtitle=…|body=…|subtext=…|left=[…]|right=[…]" (the
// actions as action_id/style). Tests reach the card only through this
// file, so the red-evidence commit can stub it.
func cardOf(d Doc) []string {
	ids := func(bs []Button) string {
		var s []string
		for _, b := range bs {
			s = append(s, b.ActionID+"/"+b.Style)
		}
		return "[" + strings.Join(s, " ") + "]"
	}
	var out []string
	for _, b := range d.Blocks {
		if b.Kind != CardBlock || b.Card == nil {
			continue
		}
		c := b.Card
		out = append(out, "hero="+c.Hero+"|alt="+c.HeroAlt+"|icon="+c.Icon+"|slack="+c.SlackIcon+"|title="+SpansText(c.Title)+
			"|subtitle="+SpansText(c.Subtitle)+"|body="+PlainText(Doc{Blocks: c.Body})+"|subtext="+SpansText(c.Subtext)+
			"|left="+ids(c.Left)+"|right="+ids(c.Right))
	}
	return out
}

// Slack's alert (MyNk/MlDl), callout (zMv1/Xhau) and loading (KSQB)
// blocks, build 846030e1ce97. Synthetic fixtures.
func TestBoxedBlocks(t *testing.T) {
	cases := []struct {
		name, blocks string
		want         []string
	}{
		{"alert levels: unset and unknown are default",
			`[{"type":"alert","text":{"type":"mrkdwn","text":"*Heads up*: maintenance"},"level":"warning"},
			  {"type":"alert","text":{"type":"plain_text","text":"Saved"},"level":"success"},
			  {"type":"alert","text":{"type":"plain_text","text":"Plain"}},
			  {"type":"alert","text":{"type":"plain_text","text":"Odd"},"level":"loud"},
			  {"type":"alert","text":{"type":"mrkdwn","text":"FYI"},"level":"info"},
			  {"type":"alert","text":{"type":"mrkdwn","text":"Failed"},"level":"error"}]`,
			[]string{"alert warning: Heads up: maintenance", "alert success: Saved", "alert default: Plain", "alert default: Odd",
				"alert info: FYI", "alert error: Failed"}},
		{"callout colours and child blocks; unknown children without a fallback draw nothing",
			`[{"type":"callout","background_color":"indigo","child_blocks":[{"type":"header","text":{"type":"plain_text","text":"Title"}},
				{"type":"section","text":{"type":"mrkdwn","text":"body"}},{"type":"mystery"},{"type":"divider"},
				{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"rich"}]}]}]},
			  {"type":"callout","background_color":"teal","child_blocks":[]},
			  {"type":"callout"}]`,
			[]string{"callout indigo [Header* Section* Divider* Paragraph]", "callout green []", "callout green []"}},
		{"loading", `[{"type":"loading","block_id":"l1"}]`, []string{"loading"}},
		{"containers: rich_text_title wins, widths, collapsing, the divider only without collapsing",
			`[{"type":"container","title":{"type":"plain_text","text":"Plain :wave:"},"rich_text_title":{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Rich ","style":{"bold":true}},{"type":"emoji","name":"smile"}]}]},
				"subtitle":{"type":"mrkdwn","text":"*sub* title"},"icon":{"type":"image","image_url":"https://img.test/i.png","alt_text":"i"},"width":"wide","has_header_divider":true,
				"child_blocks":[{"type":"section","text":{"type":"mrkdwn","text":"a"}},{"type":"mystery"},{"type":"divider"}]},
			  {"type":"container","title":{"type":"plain_text","text":"Fold"},"is_collapsible":true,"default_collapsed":true,"has_header_divider":true,"width":"enormous","child_blocks":[]},
			  {"type":"container","title":{"type":"plain_text","text":"Open"},"default_collapsed":true},
			  {"type":"container","title":{"type":"plain_text","text":"Null"},"width":null}]`,
			// a width Slack lacks, or null, adds no max-width class: full
			// ("standard" is only width's default parameter)
			// the unknown child gets the container's fallback card (yWQF's
			// slot keeps the message's UnsupportedBlockFallback)
			[]string{"container wide title=Rich 😄 subtitle=sub title icon=https://img.test/i.png divider [Section UnknownBlock Divider]",
				"container full title=Fold subtitle= icon= collapsible collapsed []",
				"container standard title=Open subtitle= icon= []",
				"container full title=Null subtitle= icon= []"}},
		{"a header's numeric level still decodes beside a string one",
			`[{"type":"header","text":{"type":"plain_text","text":"H"},"level":2},{"type":"alert","text":{"type":"plain_text","text":"A"},"level":"info"}]`,
			[]string{"alert info: A"}},
	}
	for _, c := range cases {
		d := blocksMsg(t, c.blocks)
		eq(t, c.name, boxedOf(*d), c.want)
	}
	d := blocksMsg(t, `[{"type":"header","text":{"type":"plain_text","text":"H"},"level":2}]`)
	if len(d.Blocks) != 1 || d.Blocks[0].Level != 2 {
		t.Errorf("header level: %s", dump(d.Blocks))
	}
	// beside a string level, the header's numeric one still decodes: it
	// draws, with its level
	d = blocksMsg(t, `[{"type":"header","text":{"type":"plain_text","text":"H"},"level":2},{"type":"alert","text":{"type":"plain_text","text":"A"},"level":"info"}]`)
	if len(d.Blocks) != 2 || d.Blocks[0].Kind != Header || d.Blocks[0].Level != 2 {
		t.Errorf("header beside an alert: %s", dump(d.Blocks))
	}
}

// boxedOf describes a Doc's boxed blocks (kitcards.go), through the API
// the coverage round added: "alert <level>: <text>", "callout <colour>
// [<child kinds>]", "loading", "container <width> title=… [<child kinds>]". Tests reach those blocks only through
// this file, so the red-evidence commit can stub it.
func boxedOf(d Doc) []string {
	var out []string
	for _, b := range d.Blocks {
		switch b.Kind {
		case AlertBlock:
			out = append(out, "alert "+b.Tone+": "+PlainText(Doc{Blocks: b.Children}))
		case CalloutBlock:
			var ks []string
			for _, c := range b.Children {
				k := c.kindName()
				if c.Kit {
					k += "*"
				}
				ks = append(ks, k)
			}
			out = append(out, "callout "+b.Tone+" ["+strings.Join(ks, " ")+"]")
		case LoadingBlock:
			out = append(out, "loading")
		case ContainerBlock:
			ci := b.Container
			s := "container " + ci.Width + " title=" + SpansText(ci.Title) + " subtitle=" + SpansText(ci.Subtitle) + " icon=" + ci.Icon
			if ci.Collapsible {
				s += " collapsible"
			}
			if ci.DefaultCollapsed {
				s += " collapsed"
			}
			if ci.HeaderDivider {
				s += " divider"
			}
			var ks []string
			for _, c := range b.Children {
				ks = append(ks, c.kindName())
			}
			out = append(out, s+" ["+strings.Join(ks, " ")+"]")
		}
	}
	return out
}

// Check lists (N8wa BS: checklist true or style "check"): each item's
// state is its own checked, else the list's (RichTextList's e.checked ??
// c); a check list never draws ordered markers.
func testCheckLists(t *testing.T) {
	sec := func(text, extra string) string {
		return `{"type":"rich_text_section"` + extra + `,"elements":[{"type":"text","text":"` + text + `"}]}`
	}
	d := blocksMsg(t, `[{"type":"rich_text","elements":[
		{"type":"rich_text_list","style":"check","checked":true,"elements":[`+sec("done", "")+`,`+sec("todo", `,"checked":false`)+`]},
		{"type":"rich_text_list","style":"ordered","checklist":true,"indent":1,"elements":[`+sec("nested", "")+`]},
		{"type":"rich_text_list","style":"bullet","elements":[`+sec("plain", "")+`]}]}]`)
	if len(d.Blocks) != 3 {
		t.Fatalf("blocks %s", dump(d.Blocks))
	}
	type state struct {
		Check   bool
		Checked []bool
		Ordered bool
	}
	var got []state
	for _, b := range d.Blocks {
		c, cs := checkOf(b)
		got = append(got, state{c, cs, b.Ordered})
	}
	eq(t, "check lists", got, []state{{true, []bool{true, false}, false}, {true, []bool{false}, false}, {false, nil, false}})
}

// checkOf is a List block's check list state (red branches stub it).
func checkOf(b Block) (check bool, checked []bool) { return b.Check, b.Checked }

// Synthetic fixtures only.

// contactRes is the test resolver with members for contact cards.
type contactRes struct {
	fakeRes
	members map[string]ContactMember
}

func (r contactRes) ContactMember(id string) (ContactMember, bool) {
	m, ok := r.members[id]
	return m, ok
}

// A contact_card's member and card ids in either spelling, the member as
// the resolver has them; Slack's error block while the member is unknown
// or the id isn't a string, and with no resolver; one in a container's
// children too.
func testContactCardDecode(t *testing.T) {
	r := contactRes{members: map[string]ContactMember{"U1": {Name: "Robin", Team: "Fake Club", CanInteract: true, CanShare: true}}}
	build := func(blocks string) Doc {
		return FromMessage(r, msg(t, `{"ts":"1.0","text":"fallback text","blocks":`+blocks+`}`))
	}
	for _, b := range []string{
		`{"type":"contact_card","block_id":"cc","contact_user_id":"U1","contact_card_id":"CC1"}`,
		`{"type":"contact_card","block_id":"cc","contactUserId":"U1","contactCardId":"CC1"}`,
	} {
		d := build(`[` + b + `]`)
		if len(d.Blocks) != 1 || d.Blocks[0].Kind != ContactCardBlock || d.Blocks[0].Contact == nil {
			t.Fatalf("%s: %s", b, dump(d.Blocks))
		}
		c := d.Blocks[0].Contact
		if c.UserID != "U1" || c.CardID != "CC1" || c.Member.Name != "Robin" || c.Member.Team != "Fake Club" || d.Blocks[0].BlockID != "cc" {
			t.Errorf("%s: card %+v", b, c)
		}
	}
	for _, c := range []struct{ name, block string }{
		{"unknown member", `{"type":"contact_card","contact_user_id":"U9","contact_card_id":"CC9"}`},
		{"a number id", `{"type":"contact_card","contact_user_id":7}`},
		{"no id", `{"type":"contact_card"}`},
	} {
		d := build(`[` + c.block + `,{"type":"section","text":{"type":"mrkdwn","text":"after"}}]`)
		if len(d.Blocks) != 2 || d.Blocks[0].Kind != Unsupported || PlainText(Doc{Blocks: d.Blocks[1:]}) != "after" {
			t.Errorf("%s: %s", c.name, dump(d.Blocks))
		}
	}
	// no ContactResolver: the error block
	if d := blocksMsg(t, `[{"type":"contact_card","contact_user_id":"U1","contact_card_id":"CC1"}]`); len(d.Blocks) != 1 || d.Blocks[0].Kind != Unsupported {
		t.Errorf("no resolver: %s", dump(d.Blocks))
	}
	d := build(`[{"type":"container","child_blocks":[{"type":"contact_card","contact_user_id":"U1","contact_card_id":"CC1"}]}]`)
	if len(d.Blocks) != 1 || len(d.Blocks[0].Children) != 1 || d.Blocks[0].Children[0].Kind != ContactCardBlock {
		t.Errorf("in a container: %s", dump(d.Blocks))
	}
	// notifications: nothing of its own (convertContactCardBlockToPlainText
	// speaks only in message summaries)
	if got := notificationTextOf(t, `{"ts":"1.0","text":"fallback","blocks":[{"type":"contact_card","contact_user_id":"U1","contact_card_id":"CC1"}]}`); strings.Contains(got, "Robin") {
		t.Errorf("notification %q", got)
	}
}

// ContactCard's actions and click, by its member.
func testContactActions(t *testing.T) {
	for _, c := range []struct {
		name    string
		card    ContactCard
		acts    string
		profile bool
	}{
		{"a member the viewer can talk to", ContactCard{UserID: "U1", CardID: "C", Member: ContactMember{CanInteract: true, CanShare: true}}, "message share_contact", true},
		{"a stranger", ContactCard{UserID: "U1", CardID: "C", Member: ContactMember{CanShare: true}}, "message share_contact save_info", false},
		{"a stranger nobody may share", ContactCard{UserID: "U1", CardID: "C"}, "message save_info", false},
		{"profile only", ContactCard{UserID: "U1", CardID: "C", Member: ContactMember{ProfileOnly: true}}, "", true},
		{"deleted stranger", ContactCard{UserID: "U1", CardID: "C", Member: ContactMember{Deleted: true}}, "message", false},
		{"no card id", ContactCard{UserID: "U1", Member: ContactMember{CanInteract: true, CanShare: true}}, "", true},
	} {
		if got := strings.Join(ContactActions(&c.card), " "); got != c.acts {
			t.Errorf("%s: actions %q, want %q", c.name, got, c.acts)
		}
		if got := ContactOpensProfile(&c.card); got != c.profile {
			t.Errorf("%s: opens the profile %v, want %v", c.name, got, c.profile)
		}
	}
}

// MessageKitAttachments hands an attachment with a work object to
// MessageAttachmentWorkObject: one WorkObject block, its rich text
// fields as blocks, the members and channels its fields name resolved;
// a Tableau work object (no Tableau client) draws nothing, never an
// unfurl.
func TestWorkObjectAttachment(t *testing.T) {
	d := FromMessage(R, msg(t, `{"type":"message","ts":"1.0","user":"U1","text":"<https://tracker.example.com/T-1>",
		"attachments":[
		 {"id":1,"from_url":"https://tracker.example.com/T-1","app_unfurl_url":"https://tracker.example.com/T-1?from=slack","is_app_unfurl":true,
		  "title":"must not draw","service_name":"must not draw",
		  "work_object_entity":{"work_object_type":"external","entity_id":"W:A1:T-1","app_id":"A1","display_type":"Task",
		   "layouts":{"expanded":{"title":{"text":"Fix it"},"fields":{"elements":[
		    {"field_type":"rich_text","label":"Body","rich_text":{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"hello "},{"type":"user","user_id":"U1"}]}]}},
		    {"field_type":"user","label":"Who","user":[{"user_type":"slack","user_id":"U2"}]},
		    {"field_type":"channel","label":"Where","channel":[{"channel_id":"C1"}]}]}}}}},
		 {"id":2,"from_url":"https://tableau.example.com/v/1","work_object":{"work_object_type":"tableau","entity_id":"W:A2:v1","layouts":{"compact":{"title":{"text":"Chart"}}}}}]}`))
	var wos []*WorkObject
	for _, b := range d.Blocks {
		if b.Kind == AttachmentBlock && b.Att != nil {
			if b.Att.WorkObject == nil {
				t.Fatalf("an unfurl from a work object attachment: %+v", b.Att)
			}
			wos = append(wos, b.Att.WorkObject)
		}
	}
	if len(wos) != 1 {
		t.Fatalf("%d work objects, want 1 (the Tableau one draws nothing)", len(wos))
	}
	wo := wos[0]
	if wo.E.EntityID != "W:A1:T-1" || wo.AppUnfurlURL != "https://tracker.example.com/T-1?from=slack" {
		t.Errorf("entity %q, app_unfurl_url %q", wo.E.EntityID, wo.AppUnfurlURL)
	}
	body := wo.RichField("expanded", 0)
	if got := PlainText(Doc{Blocks: body}); got != "hello @alice" {
		t.Errorf("rich text field %q", got)
	}
	if m := wo.Member("U2"); m.Name != "@bob" {
		t.Errorf("member %+v", m)
	}
	if c := wo.Channel("C1"); c != "general" {
		t.Errorf("channel %q", c)
	}
}
