package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

// PrivateChannelMapper names a private channel the viewer can't see
// where Slack draws its "Private channel" chip: a message mentions a
// channel edge channels/info named in failed_ids, the plugin's state
// reads Slack's {id, isNonExistent} stub for it, and the mention shows
// the name the plugin knows (a local name here, so nothing goes to
// Flaron) with the lock. docs/PLUGINS-live-slick.md had "the
// missing-channel pill never triggers".
func TestSlickViewPrivateChannelMapperNamesHidden(t *testing.T) {
	const hidden, ts, local = "C0HIDDEN01", "1700000000.000100", "secret-launch"
	e := newSV(t, func(home string, a *App, ca *core.App) {
		ca.S.SetChannelAccess(hidden, richtext.ChannelHidden)
		ca.S.SetLatest(ttGen, []slack.Message{
			{Type: "message", TS: ts, User: svBob, Text: "synthetic: see <#" + hidden + "> for the plan"},
		}, false)
	})
	e.a.Taut().DataWrite("slick:plugin:PrivateChannelMapper", "localNames", `{"`+hidden+`":"`+local+`"}`)
	e.a.Navigate("c/" + ttGen)
	e.until(10*time.Second, "the Private channel chip", func() bool {
		return strings.Contains(e.rowWords(ts), richtext.PrivateChannelLabel)
	})
	e.install("PrivateChannelMapper", map[string]any{"flaron": false})
	e.until(5*time.Second, "BaseMrkdwnChannel patched", func() bool { return slackc.Patched("BaseMrkdwnChannel") })
	// the plugin's own pill takes the chip's place: its span with the lock
	// and the name, drawn over the mention as the component's tree
	e.until(15*time.Second, "the mention named by the plugin", func() bool {
		return e.tree(`"data-slick-pcm-id":"`+hidden+`"`, `"v":"`+local+`"`) != ""
	})
}

// rowWords is what #general's row ts painted.
func (e *svEnv) rowWords(ts string) string {
	c := e.a.convos[ttGen+"/"]
	if c == nil {
		return ""
	}
	l, ok := c.list.(channelList)
	if !ok {
		return ""
	}
	return strings.Join(l.RowWords(ts), " ")
}
