package quip

import (
	"bytes"
	"testing"
)

func TestLinkCard(t *testing.T) {
	t.Run("LinkUnfurlCardDecodes", testLinkUnfurlCardDecodes)
	t.Run("ParseUnfurlID", testParseUnfurlID)
	t.Run("PairLinkCardsByURL", testPairLinkCardsByURL)
}

// testLinkUnfurlCardDecodes: a link card section (type 56) holds a
// ContentLinkUnfurlCard in Content field 50: its url, its type
// (SLACK_UNFURL 3), the slack_unfurl_id of its unfurl container and
// is_unfurled are read, and the section encodes back byte for byte.
func testLinkUnfurlCardDecodes(t *testing.T) {
	const (
		u  = "https://example.com/repo"
		id = "suo:T0FAKE0001/C0FAKE00000/1762500000.000100"
	)
	card := bytes.Join([][]byte{
		pbBytes(1, []byte(u)),
		pbUint(2, 3),
		pbBytes(3, pbBytes(3, pbBytes(1, []byte(id)))), // card_content.slack_unfurl.slack_unfurl_id
		pbUint(6, 1),
	}, nil)
	b := bytes.Join([][]byte{
		pbBytes(1, []byte("temp:C:LC1s1")),
		pbUint(9, uint64(TypeLinkUnfurlCard)),
		pbBytes(12, pbBytes(50, card)),
	}, nil)
	var s Section
	if err := Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	gotURL, gotType, gotID, gotUnfurled := cardFields(&s)
	if gotURL != u || gotType != 3 || gotID != id || !gotUnfurled {
		t.Errorf("card url %q type %d unfurl id %q unfurled %v, want %q 3 %q true", gotURL, gotType, gotID, gotUnfurled, u, id)
	}
	if out := Marshal(&s); !bytes.Equal(out, b) {
		t.Errorf("encoded %x, want %x", out, b)
	}
}

// cardFields reads a link card section's card through Content.LinkUnfurl
// (a red tree swaps this file for the old code, where the card stays raw
// in Content.Other).
func cardFields(s *Section) (url string, typ int32, unfurlID string, unfurled bool) {
	if s.Content == nil || s.Content.LinkUnfurl == nil {
		return "", 0, "", false
	}
	c := s.Content.LinkUnfurl
	return str(c.URL), c.CardType(), c.UnfurlID(), c.IsUnfurled != nil && *c.IsUnfurled
}

// testParseUnfurlID: a slack_unfurl_id is "suo:<team>/<channel>/<ts>"
// (the webapp's parseSlackUnfurlId); anything else names no container.
func testParseUnfurlID(t *testing.T) {
	const id = "suo:T0FAKE0001/C0FAKE00000/1762500000.000100"
	team, ch, ts, ok := ParseUnfurlID(id)
	if !ok || team != "T0FAKE0001" || ch != "C0FAKE00000" || ts != "1762500000.000100" {
		t.Errorf("ParseUnfurlID(%q) = %q %q %q %v", id, team, ch, ts, ok)
	}
	for _, bad := range []string{"", "suo:", "suo:T/C", "suo:T/C/1/2", "sc:T/C/1"} {
		if _, _, _, ok := ParseUnfurlID(bad); ok {
			t.Errorf("ParseUnfurlID(%q) ok", bad)
		}
	}
	if got := UnfurlID("T0FAKE0001", "C0FAKE00000", "1762500000.000100"); got != id {
		t.Errorf("UnfurlID = %q, want %q", got, id)
	}
}

// testPairLinkCardsByURL: the export's link cards pair with the model's
// card sections by url, each the next unused one, not by count: a file
// card (type 56 too) or a card the export doesn't show is skipped.
func testPairLinkCardsByURL(t *testing.T) {
	mk := func(id, u string) *Section {
		return &Section{ID: Ptr(id), Type: Ptr(TypeLinkUnfurlCard), Content: &Content{LinkUnfurl: &LinkUnfurlCard{URL: Ptr(u)}}}
	}
	cards := []*Section{mk("f", "https://example.com/file.pdf"), mk("a1", "https://example.com/a"), mk("b", "https://example.com/b"), mk("a2", "https://example.com/a")}
	got := PairLinkCards(cards, []string{"https://example.com/a", "https://example.com/a", "https://example.com/c", "https://example.com/b"})
	want := []string{"a1", "a2", "", "b"}
	for i, s := range got {
		id := ""
		if s != nil {
			id = *s.ID
		}
		if id != want[i] {
			t.Errorf("card %d paired with %q, want %q", i, id, want[i])
		}
	}
}
