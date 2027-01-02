package ui

import (
	"image"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/slackc/kit"
)

// slackcState wires the Taut component registry (internal/ui/slackc) to
// the app: its environment, the per-frame hook and the plugin overlay
// layer. Free while no plugin runtime is attached.
type slackcState struct {
	core   *core.App
	inited bool
}

// slackcFrame runs at the start of every frame.
func (a *App) slackcFrame(gtx layout.Context) {
	if c := a.Core(); !a.slackc.inited || c != a.slackc.core {
		if !a.slackc.inited {
			// Native components plugins can render (api.elements, avatars,
			// mrkdwn, blocks): map writes only, no JS.
			kit.Register()
			messages.RegisterSlackHosts()
		}
		a.slackc.inited, a.slackc.core = true, c
		// the overlay layers' focus of last resort, the replay that takes
		// none, and the shell's Escape for one a plugin's layer left
		slackc.FocusFallback = a.focusFallback
		slackc.FocusInert = func() bool { return a.intro != nil }
		slackc.ShellEscape = func(gtx layout.Context, ke key.Event) { a.keys.escape(gtx, a, ke) }
		slackc.Init(slackc.Env{
			Theme:       a.th,
			Images:      a.images,
			Invalidate:  a.Invalidate,
			TreeChanged: a.treeChanged,
			ShowOverlay: func(o interface {
				Layout(gtx layout.Context) layout.Dimensions
				Dismissed() bool
			}) {
				a.ShowOverlay(o)
			},
			Toast:           a.Toast,
			OpenURL:         openURL,
			DownloadFile:    func(f *richtext.File) { popups.DownloadFile(a, f) },
			ViewFile:        func(f *richtext.File) bool { return popups.ViewFile(a, f) },
			Navigate:        a.Navigate,
			FollowLink:      func(href string) bool { return a.FollowLink(href, false) },
			Core:            c,
			PointerWin:      func() image.Point { return a.ptrWin },
			OpenEmojiPicker: a.OpenEmojiPicker,
			OpenProfile:     a.OpenProfile,
			OpenProfileCard: a.OpenProfileCard,
		})
	}
	slackc.Frame(gtx)
}

// slackcOverlays draws plugin modals, menus and document.body content
// above the native overlays.
func (a *App) slackcOverlays(gtx layout.Context) {
	if slackc.HasOverlays() {
		slackc.LayoutOverlays(gtx)
	}
}

// globalPointer forwards window pointer input to plugins that listen on
// document/window (Oneko's mousemove); free while none listens.
func (a *App) globalPointer(gtx layout.Context, pe pointer.Event) {
	var typ string
	switch pe.Kind {
	case pointer.Move, pointer.Drag:
		typ = "mousemove"
	case pointer.Press:
		typ = "mousedown"
	case pointer.Release:
		typ = "mouseup"
	default:
		return
	}
	if slackc.WantsGlobal(typ) {
		slackc.GlobalPointer(typ, pe.Position.X, pe.Position.Y, gtx.Metric.PxPerDp, int(pe.Buttons))
	}
}
