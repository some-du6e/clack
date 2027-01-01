package ui

import (
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/ui/messages"
)

// sharedJumpLanded checks TestSharedMessageOpensItsReply's jump past its
// route: the pane highlights the linked reply, and the conversation beside
// it, which the click came from, highlights nothing.
func sharedJumpLanded(t *testing.T, e *perfEnv, ch, root, reply string) {
	t.Helper()
	e.waitDrawn(t, "the linked reply highlighted in the pane", 10*time.Second, "", ch, root, func(rows []messages.SenderView) bool { return lit(rows, reply) })
	if lit(e.paneRows("", ch, ""), root) {
		t.Error("the thread's root is highlighted in the conversation: the link names the reply")
	}
}
