package slackc

import (
	"log"
	"time"

	"gioui.org/layout"
)

func watchedRow(name string) bool {
	switch name {
	case "MessageWrapper", "Message", "ConnectedChannel", "Channel", "ChannelContextMenu", "ActivityItem", "ActivityRowContentDetailed", "ActivityRowContentDense", "ActivityRowContentSingleLine", "ActivityRowContentMultiLine":
		return true
	}
	return false
}

// UI goroutine only. Count draws, not unique rows. Never log props or keys.
type rowLog struct {
	at             time.Time
	draws, retries int
}

var blankRows = map[string]rowLog{}

func noteBlankRow(t time.Time, in *inst, d layout.Dimensions, retry bool) {
	l := blankRows[in.name]
	l.draws++
	if retry {
		l.retries++
	}
	if l.at.IsZero() || t.Sub(l.at) >= 10*time.Second {
		log.Printf("slackc: blank row %s root=%d size=%v tree=%s draws=%d retries=%d", in.name, in.root, d.Size, treeState(in), l.draws, l.retries)
		l = rowLog{at: t}
	}
	blankRows[in.name] = l
}
