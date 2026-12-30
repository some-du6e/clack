package richview

import (
	"image"
	"strconv"
	"strings"

	"gioui.org/font"

	"github.com/some-du6e/clack/internal/expandable"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// The line above a message's files in channels and threads: Slack's
// FilesMetaTextWrapper, which MessageFiles wraps around the gallery
// whenever shouldUseCompactStack is unset (the message pane and threads
// never set it). .c-message_kit__file__meta: 13px text in
// foreground_max .7, flex and centred in a 22px line (measured on
// Karim's screenshot of Slack), 4px under it; then a non-breaking space
// and the collapse button (caret-down-filled / caret-right-filled, 1em,
// the text color).
//
//	the file's owner and " | " first when someone other than the sender
//	  owns the one file (renderUploader: "BetterClient | Canvas")
//	one image, snippet or video, or any collapsed file: its title
//	one other file, expanded: pretty_type ("PDF"; "Video", "Audio",
//	  "Post" for Arugula; an app's email "Email", or "Email from
//	  {appName}" when the file names the app)
//	several files: "N files"
//
// The button toggles the files' expandable (getExpandableKey("files",
// ts, {fileIds, viewContext}) in the expandables store, expander.go):
// collapsed, only the line is left. With no state yet, files are
// expanded unless the sender is an unverified outsider in a DM
// (collapseFromUnverifiedUser) or one is an image and
// expand_internal_inline_imgs is off (FilesMetaTextWrapper's
// isExpanded); toggleExpanded sets the opposite of what shows.

// fileMetaLineH is the meta line's height (dp).
const fileMetaLineH = 22

// filesKey is the files' expandables key: getExpandableKey("files", ts,
// {fileIds, viewContext}), the message's ts and the view's context; ""
// in a doc drawn without a message ts (filesLocalKey).
func (l *lay) filesKey(files []*richtext.File) string {
	ids := make([]string, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	return expandable.Key(expandable.Files, l.opts.TS, expandable.Opts{FileIDs: ids, ViewContext: l.opts.ViewContext})
}

// filesLocalKey is the files' toggle in the View's own state, in a doc
// drawn without a message ts (a plugin's Blocks host, kit content), where
// the store has no key for them: set, the files show the opposite of
// their default.
func filesLocalKey(files []*richtext.File) string {
	ids := make([]string, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	return "files:" + strings.Join(ids, "_")
}

// filesExpanded is FilesMetaTextWrapper's isExpanded: the key's state,
// else filesDefault; without a key the View's toggle of the default.
func (l *lay) filesExpanded(files []*richtext.File) bool {
	k := l.filesKey(files)
	if k == "" {
		return l.filesDefault(files) != l.collapsed[filesLocalKey(files)]
	}
	if on, ok := xp().Expanded(k); ok {
		return on
	}
	return l.filesDefault(files)
}

// filesDefault is isExpanded with no state: collapsed for an unverified
// outsider's files in a DM or when one is an image and
// expand_internal_inline_imgs is off.
func (l *lay) filesDefault(files []*richtext.File) bool {
	if l.filesFromUnverified() {
		return false
	}
	for _, f := range files {
		if f.IsImage && uipref.Get().NoInternalImgs {
			return false
		}
	}
	return true
}

// filesFromUnverified is FilesMetaTextWrapper's collapseFromUnverifiedUser.
func (l *lay) filesFromUnverified() bool {
	return l.opts.Sender != "" && xp().CollapseFromUnverifiedUser(l.opts.Sender, l.opts.Channel)
}

// filesDisclosure is shouldShowUnverifiedDisclosure: collapsed by the
// unverified rule, with no state of the viewer's.
func (l *lay) filesDisclosure(files []*richtext.File) bool {
	k := l.filesKey(files)
	if k == "" { // no key: "just show this one" would have nothing to set
		return false
	}
	if _, ok := xp().Expanded(k); ok {
		return false
	}
	return l.filesFromUnverified()
}

// fileMetaText is renderMetaText for the files.
func fileMetaText(files []*richtext.File, expanded bool) string {
	return fileMetaTextFor(files, expanded, false)
}

// fileMetaTextFor is fileMetaText with new_email_rendering off (emailV1).
func fileMetaTextFor(files []*richtext.File, expanded, emailV1 bool) string {
	if len(files) != 1 {
		return strconv.Itoa(len(files)) + " files"
	}
	f := files[0]
	if f.IsImage || f.IsSnippet || f.IsVideo || !expanded {
		return firstNonEmptyStr(f.Title, f.Name)
	}
	switch {
	case f.IsAudio:
		return "Audio"
	case f.Email != nil && f.Email.AppID != "":
		// renderEmailMetaText: "Email" with new_email_rendering on and no
		// app_name, else "Email from {appName}", the app named or
		// "Unknown email app"
		if !emailV1 && f.Email.AppName == "" {
			return i18n.T("files", "Email")
		}
		app := f.Email.AppName
		if app == "" {
			app = i18n.T("files", "Unknown email app")
		}
		return i18n.T("files", "Email from {appName}", "appName", app)
	case f.PrettyType == "Arugula":
		return "Post"
	case richtext.IsCanvasFile(f): // renderSingleFileTitle: isCanvas
		return "Canvas"
	case f.PrettyType != "":
		return f.PrettyType
	}
	return "file"
}

func firstNonEmptyStr(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// fileMeta lays out the meta line for files at (x, y) and returns its
// height (with the 4px under it) and whether the files are shown.
func (l *lay) fileMeta(files []*richtext.File, x, y, w int) (int, bool) {
	return l.fileMetaWith(files, 0, x, y, w)
}

// fileMetaWith is fileMeta with wos work object cards in the gallery
// too (work_objects_rearrangement): renderMetaText counts them, "{n}
// attachments" for more than one item.
func (l *lay) fileMetaWith(files []*richtext.File, wos, x, y, w int) (int, bool) {
	p := &l.st.Palette
	expanded := l.filesExpanded(files)
	lineH := l.dp(fileMetaLineH)
	fs := flowStyle{face: font.Font{Typeface: l.st.Face}, size: l.sp(13), lineH: lineH, col: p.Text2,
		emoji: l.dp(16), maxLines: 1, ellipsis: true}
	label := fileMetaTextFor(files, expanded, l.st.emailV1)
	if wos > 0 {
		label = i18n.T("files", "{fileCount, plural, =1 {attachment} other {# attachments}}", "fileCount", len(files)+wos)
	}
	k := l.faceFor(fs.face, fs.size, 0)
	if l.curPart != 0 {
		k = l.partFace(k, l.curPart)
	}
	if f := files[0]; len(files) == 1 && wos == 0 && f.Uploader != "" {
		// renderUploader: the owner (a member link in the text's color)
		// and the separator (sk_primary_foreground .33)
		ut := l.d.addTarget(target{kind: tUser, id: f.UploaderID, underline: true})
		l.addText(f.Uploader, &fs, k, fs.col, 0, -1, ut)
		l.addText(" | ", &fs, k, rgba(p.Text.R, p.Text.G, p.Text.B, 0.33), 0, -1, -1)
	}
	if f := files[0]; len(files) == 1 && wos == 0 && isEmailFile(f) && f.Email.Title != nil && !expanded {
		l.addSpans(f.Email.Title, &fs) // a collapsed email's title, its emoji as images
	} else {
		l.addText(label, &fs, k, fs.col, 0, -1, -1)
	}
	_, tw := l.flow(x, y, max(w-l.dp(24), l.dp(40)), &fs)
	endX := x + tw
	if n := len(l.d.lines); n > 0 {
		if ln := l.d.lines[n-1]; ln.f1 > ln.f0 {
			f := l.d.frags[ln.f1-1]
			endX = int(f.x + f.w + 0.999)
		}
	}
	l.plainAdd("\n")
	// the button: an 8x7 caret 11.5px after the text, on the x-height;
	// toggleExpanded sets the opposite of what shows
	var tg int16
	if k := l.filesKey(files); k != "" {
		tg = l.d.addTarget(target{kind: tExpandable, id: k, on: !expanded})
	} else {
		tg = l.d.addTarget(target{kind: tCollapse, key: filesLocalKey(files)}) // the View's toggle
	}
	cx := endX + l.dp(11.5) + l.dp(4)
	cy := y + lineH/2 + l.dp(1)
	kind, cr := bCaret, image.Rect(cx-l.dp(4), cy-l.dp(3), cx+l.dp(4), cy+l.dp(4))
	if !expanded {
		kind, cr = bCaretRight, image.Rect(cx-l.dp(3), cy-l.dp(4), cx+l.dp(4), cy+l.dp(4))
	}
	l.d.boxes = append(l.d.boxes, box{kind: kind, r: cr, fill: p.Text, target: -1})
	l.d.hits = append(l.d.hits, hit{r: image.Rect(cx-l.dp(8), y, cx+l.dp(8), y+lineH), t: tg})
	return lineH + l.dp(4), expanded
}
