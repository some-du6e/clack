package ui

import (
	"image"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"

	"github.com/some-du6e/clack/internal/ui/theme"
)

// Overlay scrollbar for the channel sidebar list, matching Slack's
// .p-channel_sidebar .c-scrollbar__track (width 8px, top/bottom 4px, right 0)
// and .c-scrollbar__bar (border-radius 4px, rgba(fg, .52), visible on hover
// or while scrolling, draggable).

type sbScrollbar struct {
	lastPos    layout.Position
	lastScroll time.Time
	dragging   bool
	dragY      float32
	hover      bool
	thumb      image.Rectangle
}

const (
	sbScrollInset  = 4
	sbScrollWidth  = 8
	sbScrollMinBar = 36
)

// sbScrollThumbRect computes the scrollbar thumb rectangle in list-local px.
// Returns an empty rectangle when content fits within listH.
func sbScrollThumbRect(listW, listH, total, top, inset, width, minBar int) image.Rectangle {
	if listW <= 0 || listH <= 0 || total <= listH {
		return image.Rectangle{}
	}
	track := listH - 2*inset
	if track <= 0 {
		return image.Rectangle{}
	}
	th := min(max(minBar, listH*listH/total), track)
	maxTop := total - listH
	clamped := min(max(top, 0), maxTop)
	ty := inset
	if maxTop > 0 {
		ty += (track - th) * clamped / maxTop
	}
	x := max(0, listW-width)
	return image.Rect(x, ty, x+width, ty+th)
}

func (a *App) layoutSidebarScrollbar(gtx layout.Context, listW, listH int) {
	s := &a.sidebar
	sb := &s.sb
	n := len(s.kb.order)
	if n == 0 || len(s.kb.rowOff) <= n || listW <= 0 || listH <= 0 {
		sb.thumb = image.Rectangle{}
		return
	}
	total := s.kb.rowOff[n]
	if total <= listH {
		sb.thumb = image.Rectangle{}
		sb.dragging = false
		return
	}
	now := gtx.Now
	if now.IsZero() {
		now = time.Now()
	}
	pos := s.list.Position
	if pos != sb.lastPos {
		sb.lastPos = pos
		sb.lastScroll = now
	}

	inset := gtx.Dp(sbScrollInset)
	w := gtx.Dp(sbScrollWidth)
	minBar := gtx.Dp(sbScrollMinBar)

	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: sb,
			Kinds:  pointer.Press | pointer.Drag | pointer.Release | pointer.Enter | pointer.Leave | pointer.Cancel,
		})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Enter:
			sb.hover = true
		case pointer.Leave:
			sb.hover = false
		case pointer.Press:
			sb.dragging, sb.dragY = true, e.Position.Y
		case pointer.Drag:
			if sb.dragging {
				track := listH - 2*inset
				if track > 0 {
					dy := e.Position.Y - sb.dragY
					px := int(dy * float32(total) / float32(track))
					if px != 0 {
						s.setScrollTop(s.scrollTop() + px)
						sb.dragY = e.Position.Y
						sb.lastScroll = now
						gtx.Execute(op.InvalidateCmd{})
					}
				}
			}
		case pointer.Release, pointer.Cancel:
			sb.dragging = false
		}
	}

	recent := !sb.lastScroll.IsZero() && now.Sub(sb.lastScroll) < 1200*time.Millisecond
	if !(s.hover || sb.hover || sb.dragging || recent) {
		sb.thumb = image.Rectangle{}
		return
	}
	if recent {
		gtx.Execute(op.InvalidateCmd{At: sb.lastScroll.Add(1250 * time.Millisecond)})
	}
	sb.thumb = sbScrollThumbRect(listW, listH, total, s.scrollTop(), inset, w, minBar)
	if sb.thumb.Empty() {
		return
	}
	alpha := uint8(0x85) // rgba(..., 0.52) matching Slack's .c-scrollbar__bar
	if sb.hover || sb.dragging {
		alpha = 0xa8
	}
	col := theme.Over(theme.WithAlpha(a.th.C.SidebarTextUnread, alpha), a.sbBase)
	theme.RRect(gtx, sb.thumb, w/2, col)

	area := clip.Rect(sb.thumb).Push(gtx.Ops)
	event.Op(gtx.Ops, sb)
	area.Pop()
}
