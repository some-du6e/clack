package slackc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gioui.org/font"
	"gioui.org/text"
	gtfont "github.com/go-text/typesetting/font"
	gtot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/slack/tlsfp"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/woff2"
)

// @font-face web fonts from themes and user CSS.
//
// The declared files (data: or https:) and any @import-ed stylesheet's
// faces load off the UI goroutine. Gio's shaper takes its fonts when it is
// built, so once they arrive a new theme shaper is built with each web
// family beside the UI font and installed (SetUIShaper), and fontFor names
// that family. When the root's font-family (body, *) is a web font, it
// also takes the UI font's place, so native widgets draw with it too.
//
// Limits: every declared face loads (up to maxWebFaces), not only the ones
// in use; of unicode-range subsets only the one with Latin letters loads,
// and other scripts fall back to the UI font; local() is ignored.

const (
	maxFontBytes   = 8 << 20  // one file, as fetched
	maxDecodedFont = 16 << 20 // one file, decompressed
	maxFontMemory  = 48 << 20 // every loaded font
	maxFontDisk    = 64 << 20 // the disk cache
	maxSheetBytes  = 1 << 20  // an @import-ed stylesheet
	maxWebFaces    = 48
	maxFontImports = 4
	fontTimeout    = 20 * time.Second
)

type webFile struct {
	done  bool
	data  []byte         // sfnt or WOFF 1; nil when it failed
	faces []css.FontFace // an @import-ed stylesheet's rules
}

var webLoads = struct {
	sync.Mutex
	files map[string]*webFile
	gen   atomic.Uint64 // finished loads and builds
	slots chan struct{} // concurrent loads
}{files: map[string]*webFile{}, slots: make(chan struct{}, 4)}

// webFace is one face to register: a file at one weight and style.
type webFace struct {
	family string // lowercased
	key    string // the file's URL
	data   []byte
	wmin   float32
	wmax   float32
	italic bool
}

type webPlan struct {
	sig   string
	faces []webFace
	root  string // lowercased web family the root uses, or ""
}

type webBuilt struct {
	sh   *text.Shaper
	sig  string
	base *theme.UIFont
	fams map[string]font.Typeface
}

// web is the UI goroutine's state.
var web struct {
	ver, gen uint64
	dark     bool
	seen     bool
	plan     webPlan
	sh       *text.Shaper // the installed shaper with web fonts, or nil
	applied  string       // sh's plan signature
	base     *theme.UIFont
	building bool
}

var (
	webReady atomic.Pointer[webBuilt]
	// webFamilies maps a lowercased family to its typeface in the
	// installed shaper.
	webFamilies atomic.Pointer[map[string]font.Typeface]
)

// webTypeface is def with the first web family of a font-family list ahead
// of it.
func webTypeface(list string, def font.Typeface) font.Typeface {
	m := webFamilies.Load()
	if m == nil {
		return def
	}
	for rest := list; rest != ""; {
		var name string
		name, rest, _ = strings.Cut(rest, ",")
		name = familyKey(name)
		if tf, ok := (*m)[name]; ok {
			return tf + ", " + theme.Typeface
		}
		if name == "lato" || name == "slack-lato" || name == "monospace" {
			break
		}
	}
	return def
}

func familyKey(s string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(s), `"'`))
}

// webFontsFrame runs at the start of a frame (UI goroutine). With no
// @font-face anywhere it is two atomic loads.
func webFontsFrame() {
	th := env().Theme
	if th == nil {
		return
	}
	ver, gen := Styles.Version(), webLoads.gen.Load()
	if !web.seen || ver != web.ver || gen != web.gen || th.Dark != web.dark {
		web.seen, web.ver, web.gen, web.dark = true, ver, gen, th.Dark
		web.plan = planWebFonts(th.Dark)
	}
	base := theme.DefaultUIFont()
	if b := webReady.Swap(nil); b != nil {
		web.building = false
		if b.sig == web.plan.sig && b.base == base {
			installWebShaper(th, b)
		}
	}
	// stale: the plan or the Preferences font changed, or someone else
	// installed a shaper over ours
	stale := web.plan.sig != web.applied ||
		web.sh != nil && (web.base != base || th.Shaper != web.sh)
	if stale && !web.building {
		web.building = true
		go buildWebShaper(web.plan, base)
	}
}

func installWebShaper(th *theme.Theme, b *webBuilt) {
	old := web.sh
	web.applied, web.base = b.sig, b.base
	web.sh = b.sh
	if b.sig == "" {
		web.sh = nil // plain again: nothing left to watch
		webFamilies.Store(nil)
	} else {
		webFamilies.Store(&b.fams)
	}
	th.SetUIShaper(b.sh)
	theme.ForgetShaper(old)
}

// planWebFonts starts the loads the sheets need and describes what is
// loaded now.
func planWebFonts(dark bool) webPlan {
	decls := Styles.FontFaces()
	imports := Styles.FontImports()
	used := map[string]bool{}
	for i, u := range imports {
		if i == maxFontImports {
			break
		}
		used[u] = true
		if f := loadWeb(u, true); f.done {
			decls = append(decls, f.faces...)
		}
	}
	var p webPlan
	var sig strings.Builder
	n := 0
	for _, d := range decls {
		if !css.CoversRune(d.Range, 'A') {
			continue
		}
		if n == maxWebFaces {
			break
		}
		n++
		// the first source that loads; later ones only after it failed
		for _, src := range d.Sources {
			if !fontFormat(src.Format) || !fontURL(src.URL) {
				continue
			}
			used[src.URL] = true
			f := loadWeb(src.URL, false)
			if f.done && f.data == nil {
				continue
			}
			if f.done {
				w := webFace{family: familyKey(d.Family), key: src.URL, data: f.data, wmin: d.WeightMin, wmax: d.WeightMax, italic: d.Italic}
				p.faces = append(p.faces, w)
				fmt.Fprintf(&sig, "%q %x %g %g %t;", w.family, sha256.Sum256([]byte(w.key)), w.wmin, w.wmax, w.italic)
			}
			break
		}
	}
	forgetWeb(used)
	if len(p.faces) == 0 {
		return p
	}
	list := Styles.RootFontFamily(css.Env{Dark: dark})
	for rest := list; rest != ""; {
		var name string
		name, rest, _ = strings.Cut(rest, ",")
		name = familyKey(name)
		if slices.ContainsFunc(p.faces, func(f webFace) bool { return f.family == name }) {
			p.root = name
			break
		}
		if name == "lato" || name == "slack-lato" {
			break
		}
	}
	fmt.Fprintf(&sig, "root=%q", p.root)
	p.sig = sig.String()
	return p
}

func fontFormat(f string) bool {
	switch strings.TrimSuffix(f, "-variations") {
	case "", "truetype", "opentype", "woff", "woff2", "collection":
		return true
	}
	return false
}

func fontURL(u string) bool {
	l := strings.ToLower(u[:min(len(u), 8)])
	return strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "data:")
}

// forgetWeb drops finished files no sheet names any more.
func forgetWeb(used map[string]bool) {
	webLoads.Lock()
	defer webLoads.Unlock()
	for u, f := range webLoads.files {
		if f.done && !used[u] {
			delete(webLoads.files, u)
		}
	}
}

// loadWeb returns u's state, starting its load the first time.
func loadWeb(u string, sheet bool) webFile {
	webLoads.Lock()
	defer webLoads.Unlock()
	if f := webLoads.files[u]; f != nil {
		return *f
	}
	f := &webFile{}
	webLoads.files[u] = f
	go func() {
		webLoads.slots <- struct{}{}
		defer func() { <-webLoads.slots }()
		data, faces, err := readWeb(u, sheet)
		if err != nil {
			log.Printf("slackc: web font %s: %v", shortURL(u), err)
		}
		webLoads.Lock()
		held := len(data)
		for _, o := range webLoads.files {
			held += len(o.data)
		}
		if held > maxFontMemory {
			log.Printf("slackc: web font %s: over the %d MB limit", shortURL(u), maxFontMemory>>20)
			data = nil
		}
		f.done, f.data, f.faces = true, data, faces
		webLoads.Unlock()
		webLoads.gen.Add(1)
		invalidate()
	}()
	return *f
}

// shortURL is u for a log line: no data: payload and no query.
func shortURL(u string) string {
	if p, err := url.Parse(u); err == nil && p.Scheme == "https" {
		return p.Host + p.Path
	}
	return "data: URL"
}

func readWeb(u string, sheet bool) (data []byte, faces []css.FontFace, err error) {
	defer func() { // a malformed font must not take the app down
		if r := recover(); r != nil {
			data, faces, err = nil, nil, fmt.Errorf("parsing: %v", r)
		}
	}()
	if sheet {
		b, err := webBytes(u, maxSheetBytes)
		if err != nil {
			return nil, nil, err
		}
		base, err := url.Parse(u)
		if err != nil {
			return nil, nil, err
		}
		faces = css.ParseFontFaces(string(b))
		for _, f := range faces {
			for i := range f.Sources {
				if r, err := url.Parse(f.Sources[i].URL); err == nil && r.Scheme != "data" {
					f.Sources[i].URL = base.ResolveReference(r).String()
				}
			}
		}
		return nil, faces, nil
	}
	b, err := webBytes(u, maxFontBytes)
	if err != nil {
		return nil, nil, err
	}
	data, err = decodeFont(b)
	if path := webCachePath(u); err != nil && path != "" {
		os.Remove(path) // not a font (an error page): fetch it again next time
	}
	return data, nil, err
}

// decodeFont checks a TTF, OTF, TTC, WOFF or WOFF2 file and returns bytes
// go-text reads.
func decodeFont(b []byte) ([]byte, error) {
	switch {
	case woff2.IsWOFF2(b):
		var err error
		if b, err = woff2.Decode(b); err != nil {
			return nil, err
		}
	case len(b) >= 44 && string(b[:4]) == "wOFF":
		// cap the sizes its tables claim before anything inflates them
		total := uint64(0)
		for i := range int(binary.BigEndian.Uint16(b[12:14])) {
			e := 44 + 20*i
			if e+20 > len(b) {
				return nil, errors.New("truncated WOFF")
			}
			total += uint64(binary.BigEndian.Uint32(b[e+12:]))
		}
		if total > maxDecodedFont {
			return nil, errors.New("WOFF too large")
		}
	}
	if len(b) > maxDecodedFont {
		return nil, errors.New("font too large")
	}
	if _, err := theme.ParseFace(theme.FaceSlot{Data: b}); err != nil {
		return nil, err
	}
	return b, nil
}

// webCacheDir is where downloaded fonts are kept ("" keeps nothing).
var webCacheDir = func() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "clack", "webfonts")
}

// webCachePath is u's file in the disk cache ("" for data: URLs and when
// there is no cache).
func webCachePath(u string) string {
	dir := webCacheDir()
	if dir == "" || !strings.HasPrefix(strings.ToLower(u[:min(len(u), 8)]), "https://") {
		return ""
	}
	sum := sha256.Sum256([]byte(u))
	return filepath.Join(dir, hex.EncodeToString(sum[:]))
}

// webBytes reads a data: URL, or an https URL through the disk cache.
func webBytes(u string, max int) ([]byte, error) {
	if len(u) >= 5 && strings.EqualFold(u[:5], "data:") {
		return dataURL(u[5:], max)
	}
	path := webCachePath(u)
	if path != "" {
		if b, err := os.ReadFile(path); err == nil && len(b) <= max {
			return b, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), fontTimeout)
	defer cancel()
	b, err := webFetch(ctx, u, max)
	if err != nil {
		return nil, err
	}
	if path != "" && os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		if os.WriteFile(path+".part", b, 0o600) == nil && os.Rename(path+".part", path) == nil {
			pruneWebCache(filepath.Dir(path), maxFontDisk)
		}
	}
	return b, nil
}

// pruneWebCache removes the oldest files until dir holds at most limit
// bytes.
func pruneWebCache(dir string, limit int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var files []os.FileInfo
	total := int64(0)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			files = append(files, fi)
			total += fi.Size()
		}
	}
	slices.SortFunc(files, func(a, b os.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })
	for _, fi := range files {
		if total <= limit {
			return
		}
		if os.Remove(filepath.Join(dir, fi.Name())) == nil {
			total -= fi.Size()
		}
	}
}

func dataURL(s string, max int) ([]byte, error) {
	meta, payload, ok := strings.Cut(s, ",")
	if !ok {
		return nil, errors.New("malformed data: URL")
	}
	var b []byte
	var err error
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(meta)), ";base64") {
		payload = strings.Join(strings.Fields(payload), "")
		b, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
	} else {
		var d string
		d, err = url.PathUnescape(payload)
		b = []byte(d)
	}
	if err != nil {
		return nil, err
	}
	if len(b) > max {
		return nil, errors.New("data: URL too large")
	}
	return b, nil
}

// webClient dials public addresses only (checked on the address actually
// dialled, so DNS can't point it at this machine or the LAN), ignores
// proxies, and follows only https redirects. No cookies.
var webClient = func() *http.Client {
	tr := tlsfp.NewTransport(&tlsfp.Dialer{
		Dial: (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !slack.PublicIP(ap.Addr()) {
				return slack.ErrBlockedAddr
			}
			return nil
		}}).DialContext,
	})
	tr.IdleConnTimeout = 30 * time.Second
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 || r.URL.Scheme != "https" {
				return errors.New("redirect refused")
			}
			return tlsfp.CheckURL(r.URL)
		},
	}
}()

// webFetch GETs an https URL (tests replace it).
var webFetch = func(ctx context.Context, raw string, max int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	if req.URL.Scheme != "https" || req.URL.User != nil {
		return nil, errors.New("not a plain https URL")
	}
	if err := tlsfp.CheckURL(req.URL); err != nil { // `clack demo`
		return nil, err
	}
	slack.HonestHeaders(req.Header)
	res, err := webClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New(res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, int64(max)+1))
	if err == nil && len(b) > max {
		err = errors.New("file too large")
	}
	return b, err
}

// buildWebShaper builds the theme shaper for a plan off the UI goroutine.
func buildWebShaper(p webPlan, base *theme.UIFont) {
	b := &webBuilt{sig: p.sig, base: base, fams: map[string]font.Typeface{}}
	var extra []theme.FaceSlot
	for _, f := range p.faces {
		tf, ok := b.fams[f.family]
		if !ok {
			sum := sha256.Sum256([]byte(f.family))
			tf = font.Typeface("Clack Web " + hex.EncodeToString(sum[:8]))
			b.fams[f.family] = tf
		}
		// one face per declared weight, or per Clack weight in a range
		var at []float32
		if f.wmin == f.wmax {
			at = []float32{f.wmin}
		} else {
			for _, w := range []float32{300, 400, 500, 600, 700, 900} {
				if w >= f.wmin && w <= f.wmax {
					at = append(at, w)
				}
			}
			if len(at) == 0 {
				at = []float32{f.wmin}
			}
		}
		style := font.Regular
		if f.italic {
			style = font.Italic
		}
		for _, w := range at {
			extra = append(extra, theme.FaceSlot{Family: string(tf), Slot: theme.Slot{Weight: font.Weight(w - 400), Style: style},
				Data: f.data, Vars: weightVars(f.data, w)})
		}
	}
	ui := base
	if p.root != "" {
		ui = rootUIFont(p)
	}
	sh, err := theme.NewShaperWith(ui, extra...)
	if err != nil {
		log.Printf("slackc: web fonts: %v", err)
		sh, _ = theme.NewShaperWith(base)
		b.fams = map[string]font.Typeface{}
	}
	b.sh = sh
	webReady.Store(b)
	webLoads.gen.Add(1)
	invalidate()
}

// rootUIFont fills the UI font's slots from the root family's faces: the
// nearest weight of the slot's style, else of any.
func rootUIFont(p webPlan) *theme.UIFont {
	u := &theme.UIFont{Name: "web:" + p.root}
	for i, s := range theme.Slots {
		want := float32(s.Weight) + 400
		var best *webFace
		bestScore := float32(1e9)
		for j := range p.faces {
			f := &p.faces[j]
			if f.family != p.root {
				continue
			}
			score := max(f.wmin-want, want-f.wmax, 0)
			if f.italic != (s.Style == font.Italic) {
				score += 10000
			}
			if score < bestScore {
				best, bestScore = f, score
			}
		}
		w := min(max(want, best.wmin), best.wmax)
		u.Faces[i] = theme.FaceSlot{Slot: s, Data: best.data, Vars: weightVars(best.data, w)}
	}
	return u
}

// weightVars instances a variable font's wght axis at w.
func weightVars(data []byte, w float32) []gtfont.Variation {
	lds, err := gtot.NewLoaders(bytes.NewReader(data))
	if err != nil || len(lds) == 0 {
		return nil
	}
	raw, err := lds[0].RawTable(gtot.MustNewTag("fvar"))
	if err != nil || len(raw) == 0 {
		return nil
	}
	fv, _, err := tables.ParseFvar(raw)
	if err != nil {
		return nil
	}
	for _, a := range fv.Axis {
		if a.Tag.String() == "wght" {
			return []gtfont.Variation{{Tag: a.Tag, Value: min(max(w, a.Minimum), a.Maximum)}}
		}
	}
	return nil
}
