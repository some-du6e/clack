package slack

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// FileIsImage is 2HRR's fileIsImage: image/* plus thumb_360 or
// thumb_360_gif, a HEIC/HEIF's thumb_800, or a Salesforce file.
func TestFileIsImage(t *testing.T) {
	for _, c := range []struct {
		name string
		f    *File
		want bool
	}{
		{"thumbed png", &File{Mimetype: "image/png", Filetype: "png", Thumb360: "t360"}, true},
		{"gif with only its animated thumb", &File{Mimetype: "image/gif", Filetype: "gif", Thumb360GIF: "t360gif"}, true},
		{"png Slack made no thumbs for", &File{Mimetype: "image/png", Filetype: "png", URLPrivate: "orig", OriginalW: 828, OriginalH: 25208}, false},
		{"heic with thumb_800", &File{Mimetype: "image/heic", Filetype: "heic", Thumb800: "t800"}, true},
		{"heif with thumb_800", &File{Mimetype: "image/heif", Filetype: "heif", Thumb800: "t800"}, true},
		{"png with thumb_800 only", &File{Mimetype: "image/png", Filetype: "png", Thumb800: "t800"}, false},
		{"salesforce image", &File{Mimetype: "image/png", Filetype: "png", IsSalesforceFile: true}, true},
		{"pdf with a thumb_360", &File{Mimetype: "application/pdf", Filetype: "pdf", Thumb360: "t360"}, false},
		{"no mimetype", &File{Filetype: "png", Thumb360: "t360"}, false},
		{"nil", nil, false},
	} {
		if got := FileIsImage(c.f); got != c.want {
			t.Errorf("%s: FileIsImage = %v, want %v", c.name, got, c.want)
		}
	}
}

// FileIsPlayableVideo follows Slack's fileIsPlayableVideo case by case.
func TestFileIsPlayableVideo(t *testing.T) {
	for _, c := range []struct {
		name string
		f    File
		want bool
	}{
		{"mp4", File{Mimetype: "video/mp4", Filetype: "mp4"}, true},
		{"mov", File{Mimetype: "video/quicktime", Filetype: "mov"}, true},
		{"webm", File{Mimetype: "video/webm", Filetype: "webm"}, true},
		{"MP4 upper", File{Mimetype: "video/mp4", Filetype: "MP4"}, true},
		{"mkv without its mp4", File{Mimetype: "video/x-matroska", Filetype: "mkv"}, false},
		{"mkv with its mp4", File{Mimetype: "video/x-matroska", Filetype: "mkv", MP4: "https://files.slack.com/x.mp4"}, true},
		{"avi without", File{Mimetype: "video/x-msvideo", Filetype: "avi"}, false},
		{"a clip", File{Subtype: "slack_video", Filetype: "mkv"}, true},
		{"a video story", File{Subtype: "video_story"}, true},
		{"an audio clip", File{Subtype: "slack_audio", Mimetype: "video/mp4", Filetype: "mp4"}, false},
		{"an audio story", File{Subtype: "audio_story", Filetype: "mp4"}, false},
		{"a name pronunciation", File{Subtype: "slack_name_pronunciation", Filetype: "mp4"}, false},
		{"a tombstone", File{Mode: "tombstone", Filetype: "mp4"}, false},
		{"external", File{IsExternal: true, Filetype: "mp4", Mimetype: "video/mp4"}, false},
		{"external with outputs", File{IsExternal: true, Filetype: "mp4", Video: &FileVideo{Outputs: json.RawMessage(`[{"url":"x"}]`)}}, true},
		{"external with no outputs", File{IsExternal: true, Filetype: "mp4", Video: &FileVideo{Outputs: json.RawMessage(`[]`)}}, false},
		{"salesforce", File{IsExternal: true, ExternalType: "salesforce", Filetype: "mov"}, true},
		{"an image", File{Mimetype: "image/png", Filetype: "png"}, false},
		{"mp4 audio", File{Mimetype: "audio/mp4", Filetype: "m4a"}, false},
	} {
		if got := FileIsPlayableVideo(&c.f); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if FileIsPlayableVideo(nil) {
		t.Error("nil plays")
	}
	var f File
	if err := json.Unmarshal([]byte(`{"filetype":"mp4","thumb_video_ts":"https://x/y.jpg","hls_embed":"data:x","vtt":"v","aac":"a","media_progress":{"offset_ms":1500,"media_watched":true},"video":{"outputs":[1]}}`), &f); err != nil {
		t.Fatal(err)
	}
	if f.ThumbVideoTS != "https://x/y.jpg" || f.HLSEmbed != "data:x" || f.VTT != "v" || f.AAC != "a" || f.MediaProgress == nil || f.MediaProgress.OffsetMS != 1500 || !f.MediaProgress.MediaWatched || f.Video == nil {
		t.Errorf("decoded %+v", f)
	}
}

// Synthetic: FileType is the type Chromium 156 gives a File by its name,
// on an OS that gives no type: the text after the last "." in either case,
// the primary list before the secondary one, the first entry of each that
// has the extension.
func TestFileTypeLikeChromium(t *testing.T) {
	defer SetPlatformMimeTypes(nil)()
	for _, c := range []struct{ name, want string }{
		{"BlockKitSend (2).js", "text/javascript"}, // Karim's file (2026-11-22)
		{"worker.mjs", "text/javascript"},
		{"index.ts", ""}, // neither list has it: application/octet-stream
		{"main.go", ""},
		{"script.py", ""},
		{"data.json", "application/json"},
		{"README.md", "text/markdown"},
		{"notes.txt", "text/plain"},
		{"notes.text", "text/plain"},
		{"table.csv", "text/csv"},
		{"page.html", "text/html"},
		{"icon.svg", "image/svg+xml"},
		{"bundle.zip", "application/zip"},
		{"report.pdf", "application/pdf"},
		{"shot.png", "image/png"}, // before image/apng's "png,apng"
		{"clip.mp4", "video/mp4"},
		{"SCRIPT.JS", "text/javascript"},
		{"Shot.PnG", "image/png"},
		{"README", ""},
		{"archive.tar.gz", "application/gzip"}, // the last extension
		{"backup.tgz", "application/gzip"},     // before application/x-gzip
		{"archive.tar", "application/x-tar"},
		{".bashrc", ""},
		{"trailing.", ""},
		{"song.mp3", "audio/mpeg"},   // before audio/mp3
		{"movie.webm", "video/webm"}, // before audio/webm
		{"photo.jpe", "image/jpeg"},
		{"favicon.ico", "image/x-icon"}, // before image/vnd.microsoft.icon
		{"style.css", "text/css"},
		{"run.sh", "text/x-sh"},
		{"setup.exe", "application/octet-stream"},
		{"a.ſvg", ""}, // ASCII case only: no "ſ" for "s"
	} {
		if got := FileType(c.name); got != c.want {
			t.Errorf("FileType(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

// Synthetic: Chromium asks the OS between its lists
// (GetMimeTypeFromExtensionHelper): the primary list's type wins over the
// OS's, the OS's over the secondary list's, which is left for what the OS
// doesn't type. The OS gets the extension as the name has it, "" for a
// name ending in "."; a name with no ".", or with a NUL or more than 65536
// units in its extension, asks nothing.
func TestFileTypeAsksTheOSBetweenLists(t *testing.T) {
	var asked []string
	types := map[string]string{"js": "application/x-os-js", "md": "text/x-os-markdown", "py": "text/x-python", "PY": "text/x-os-upper"}
	defer SetPlatformMimeTypes(func(ext string) (string, bool) {
		asked = append(asked, ext)
		m, ok := types[ext]
		return m, ok
	})()
	for _, c := range []struct {
		name, want string
		asked      []string
	}{
		{"BlockKitSend (2).js", "text/javascript", nil}, // primary: the OS isn't asked
		{"README.md", "text/x-os-markdown", []string{"md"}},
		{"script.py", "text/x-python", []string{"py"}},
		{"SCRIPT.PY", "text/x-os-upper", []string{"PY"}},
		{"notes.txt", "text/plain", []string{"txt"}}, // the OS has none: the secondary list's
		{"main.go", "", []string{"go"}},
		{"trailing.", "", []string{""}},
		{"README", "", nil},
		{"nul.p\x00y", "", nil},
		{"long." + strings.Repeat("a", 65537), "", nil},
		{"long." + strings.Repeat("a", 65536), "", []string{strings.Repeat("a", 65536)}},
	} {
		asked = nil
		if got := FileType(c.name); got != c.want || !slices.Equal(asked, c.asked) {
			t.Errorf("FileType(%.40q) = %q asking the OS %.40q; want %q asking %.40q", c.name, got, asked, c.want, c.asked)
		}
	}
}

// Synthetic: an upload is one "file" part, named and typed as a browser's
// FormData names and types a File: UploadBytes types it by its name
// (FileType; application/octet-stream when neither list has it), with the
// name's ", CR and LF percent-encoded; UploadPart posts a snippet's Blob,
// which FormData names "blob". Go's CreateFormFile typed every part
// application/octet-stream, and Slack filed a .js as Binary.
func TestUploadPartLikeFormData(t *testing.T) {
	defer SetPlatformMimeTypes(nil)() // main.go untyped, as on an OS without a type for .go
	type part struct{ field, disp, ctype, body string }
	var ctype string
	var parts []part
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctype, parts = r.Header.Get("Content-Type"), nil
		mt, params, err := mime.ParseMediaType(ctype)
		if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
			t.Errorf("Content-Type %q (%v), want multipart/form-data with a boundary", ctype, err)
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			parts = append(parts, part{p.FormName(), p.Header.Get("Content-Disposition"), p.Header.Get("Content-Type"), string(b)})
		}
		w.Write([]byte("OK - 1\n"))
	}))
	defer srv.Close()
	c := New(Creds{Token: "xoxc-1", Cookie: "xoxd-a", TeamURL: srv.URL + "/"})
	ctx := context.Background()
	for _, tc := range []struct {
		name, data string
		snippet    *MultipartFile
		disp, typ  string
	}{
		{name: "BlockKitSend (2).js", data: "console.log(1)\n", disp: `form-data; name="file"; filename="BlockKitSend (2).js"`, typ: "text/javascript"},
		{name: "main.go", data: "package main\n", disp: `form-data; name="file"; filename="main.go"`, typ: "application/octet-stream"},
		{name: "SHOT.PNG", data: "PNG", disp: `form-data; name="file"; filename="SHOT.PNG"`, typ: "image/png"},
		{name: "README", data: "hi", disp: `form-data; name="file"; filename="README"`, typ: "application/octet-stream"},
		{name: "a.tar.gz", data: "gz", disp: `form-data; name="file"; filename="a.tar.gz"`, typ: "application/gzip"},
		{name: "me \"x\"\r\n.txt", data: "t", disp: `form-data; name="file"; filename="me %22x%22%0D%0A.txt"`, typ: "text/plain"},
		{snippet: &MultipartFile{Field: "file", Name: "blob", Type: "text/x-go", Data: []byte("package main\n")},
			data: "package main\n", disp: `form-data; name="file"; filename="blob"`, typ: "text/x-go"},
	} {
		var err error
		if tc.snippet != nil {
			err = c.UploadPart(ctx, srv.URL+"/upload/F1", *tc.snippet, nil)
		} else {
			err = c.UploadBytes(ctx, srv.URL+"/upload/F1", tc.name, []byte(tc.data), nil)
		}
		if err != nil {
			t.Fatalf("%q: %v", tc.name, err)
		}
		if len(parts) != 1 {
			t.Fatalf("%q: %d parts (%+v), want the one file part", tc.name, len(parts), parts)
		}
		p := parts[0]
		if p.field != "file" || p.disp != tc.disp || p.ctype != tc.typ || p.body != tc.data {
			t.Errorf("%q: part %+v, want disposition %q, type %q", tc.name, p, tc.disp, tc.typ)
		}
	}
}

// cacheGlob is one leaf of a test mime.cache's reverse suffix tree: the
// suffix as code points (so one can hold a surrogate), the type, and the
// word after the type's offset (the weight in its low byte, flags above).
type cacheGlob struct {
	suffix []rune
	mime   string
	word   uint32
}

// mimeCacheBytes writes a mime.cache (format 1.2) whose reverse suffix tree
// holds globs, each node's leaves first in globs' order and then its child
// nodes by character, the nodes' blocks breadth first. leafAt[i] is the
// offset of globs[i]'s leaf record.
func mimeCacheBytes(globs []cacheGlob) (buf []byte, leafAt []uint32) {
	type trie struct {
		char     rune
		leaves   []int
		children []*trie
	}
	root := &trie{}
	for i, g := range globs {
		n := root
		for j := len(g.suffix) - 1; j >= 0; j-- {
			k := slices.IndexFunc(n.children, func(c *trie) bool { return c.char == g.suffix[j] })
			if k < 0 {
				n.children = append(n.children, &trie{char: g.suffix[j]})
				slices.SortFunc(n.children, func(a, b *trie) int { return int(a.char) - int(b.char) })
				k = slices.IndexFunc(n.children, func(c *trie) bool { return c.char == g.suffix[j] })
			}
			n = n.children[k]
		}
		n.leaves = append(n.leaves, i)
	}
	buf = make([]byte, mimeCacheHeader)
	strAt := map[string]uint32{}
	for _, g := range globs {
		if _, ok := strAt[g.mime]; !ok {
			strAt[g.mime] = uint32(len(buf))
			buf = append(append(buf, g.mime...), 0)
		}
	}
	for len(buf)%4 != 0 {
		buf = append(buf, 0)
	}
	alias := uint32(len(buf))
	buf = append(buf, 0, 0, 0, 0) // N_ALIASES 0, standing in for every empty list
	tree := uint32(len(buf))
	buf = append(buf, make([]byte, 8)...)
	binary.BigEndian.PutUint16(buf[0:], 1)
	binary.BigEndian.PutUint16(buf[2:], 2)
	for _, off := range []int{4, 8, 12, 20, 24, 28, 32, 36} {
		binary.BigEndian.PutUint32(buf[off:], alias)
	}
	binary.BigEndian.PutUint32(buf[16:], tree)
	var order []*trie
	for q := []*trie{root}; len(q) > 0; q = q[1:] {
		order = append(order, q[0])
		q = append(q, q[0].children...)
	}
	blockAt := map[*trie]uint32{}
	at := uint32(len(buf))
	for _, n := range order {
		blockAt[n] = at
		at += uint32(12 * (len(n.leaves) + len(n.children)))
	}
	binary.BigEndian.PutUint32(buf[tree:], uint32(len(root.leaves)+len(root.children)))
	binary.BigEndian.PutUint32(buf[tree+4:], blockAt[root])
	leafAt = make([]uint32, len(globs))
	for _, n := range order {
		for _, i := range n.leaves {
			leafAt[i] = uint32(len(buf))
			buf = binary.BigEndian.AppendUint32(buf, 0)
			buf = binary.BigEndian.AppendUint32(buf, strAt[globs[i].mime])
			buf = binary.BigEndian.AppendUint32(buf, globs[i].word)
		}
		for _, c := range n.children {
			buf = binary.BigEndian.AppendUint32(buf, uint32(c.char))
			buf = binary.BigEndian.AppendUint32(buf, uint32(len(c.leaves)+len(c.children)))
			buf = binary.BigEndian.AppendUint32(buf, blockAt[c])
		}
	}
	return buf, leafAt
}

func glob(suffix, mime string, weight uint32) cacheGlob {
	return cacheGlob{suffix: []rune(suffix), mime: mime, word: weight}
}

// xdgFixture is a database over testdata/xdg's two mime.cache files, which
// update-mime-database 2.4 (shared-mime-info 2.4) wrote from the
// packages/clack-test.xml next to each (run `update-mime-database .` in a
// mime dir to write them again): home as $XDG_DATA_HOME, then share and a
// dir with no cache as $XDG_DATA_DIRS.
func xdgFixture(now func() time.Time) *xdgMime {
	env := map[string]string{
		"XDG_DATA_HOME": "testdata/xdg/home",
		"XDG_DATA_DIRS": "testdata/xdg/share:testdata/xdg/none",
	}
	return &xdgMime{dirs: func() []string { return xdgDataDirs(func(k string) string { return env[k] }) }, now: now}
}

// The real file: what platform_mime_util_linux.cc gives each extension
// over update-mime-database's own output, and FileType asking it between
// Chromium's lists. A higher weight wins (*.py at 60), a tie goes to the
// leaf the file has first (*.ts) or to the earlier dir (*.go), a later dir
// wins by weight (*.md); only "*.ext" globs count, matched exactly, so
// "HEIC" misses the lowercased "*.HEIC" and "*.C" (case-sensitive) and
// "*.c" are two; image/x-ico is image/x-icon and application/octet-stream
// none.
func TestXDGFixtureLikeChromium(t *testing.T) {
	for _, f := range []string{"testdata/xdg/home/mime/mime.cache", "testdata/xdg/share/mime/mime.cache"} {
		buf, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !parseMimeCache(buf, map[string]weightedMime{}) {
			t.Errorf("%s doesn't parse", f)
		}
	}
	x := xdgFixture(time.Now)
	for _, c := range []struct{ ext, want string }{
		{"py", "text/x-clack-python3"},
		{"ts", "video/x-clack-mp2t"},
		{"go", "text/x-clack-go"},
		{"md", "text/x-clack-md-share"},
		{"mov", "text/x-clack-mov"},
		{"rs", "text/x-clack-rust"},
		{"ico", "image/x-icon"},
		{"bin", ""},
		{"C", "text/x-clack-cpp"},
		{"c", "text/x-clack-c"},
		{"heic", "image/x-clack-heic"},
		{"HEIC", ""},
		{"PY", ""},
		{"zst", ""},
		{"txt~", ""},
		{"é", "text/x-clack-e-acute"},
		{"日本", "text/x-clack-nihon"},
		{"🦀", "text/x-clack-crab"},
		{"go/", "text/x-clack-go"}, // FilePath("foo.go/").Extension() is ".go"
		{"a/go", ""},               // and FilePath("foo.a/go")'s base name has none
		{"", ""},
	} {
		got, ok := x.platformType(c.ext)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("platformType(%q) = %q, %v; want %q", c.ext, got, ok, c.want)
		}
	}
	if len(x.files) != 2 {
		t.Errorf("read %+v, want the two caches", x.files)
	}

	defer SetPlatformMimeTypes(x.platformType)()
	for _, c := range []struct{ name, want string }{
		{"icon.svg", "image/svg+xml"},          // the primary list over the OS
		{"README.md", "text/x-clack-md-share"}, // the OS over the secondary list
		{"walkthrough.mov", "text/x-clack-mov"},
		{"main.go", "text/x-clack-go"},
		{"script.py", "text/x-clack-python3"},
		{"IMG_0001.HEIC", ""},
		{"img_0001.heic", "image/x-clack-heic"},
		{"backup.tar.zst", ""},
		{"setup.bin", "application/octet-stream"}, // the OS's octet-stream is none: the secondary list's
		{"README", ""},
	} {
		if got := FileType(c.name); got != c.want {
			t.Errorf("FileType(%q) over the fixture = %q, want %q", c.name, got, c.want)
		}
	}
}

// Synthetic: ParseMimeTypes' rules and limits, over trees written to
// order. A tie keeps the first leaf; the word's flags are ignored; the
// weight is 50 when the file ends before it; a suffix not starting with "."
// counts for nothing; characters are written as CBU8_APPEND_UNSAFE does
// (a surrogate too); a suffix past 100 bytes is skipped with its subtree.
func TestMimeCacheParseLikeChromium(t *testing.T) {
	long := ".z" + strings.Repeat("a", 98) // 100 bytes: kept
	tooLong := "." + strings.Repeat("b", 100)
	wide := "." + strings.Repeat("é", 50) // 101 bytes
	buf, _ := mimeCacheBytes([]cacheGlob{
		glob(".tie", "text/x-first", 50), glob(".tie", "text/x-second", 50),
		glob(".up", "text/x-low", 40), glob(".up", "text/x-high", 90),
		glob(".flag", "text/x-flagged", 0x100|80), glob(".flag", "text/x-plain", 70),
		glob("~", "text/x-tilde", 50), glob("", "text/x-root", 50),
		glob(".tar.zst", "application/x-zst", 50),
		{suffix: []rune{'.', 0xd800, 'x'}, mime: "text/x-surrogate", word: 50},
		{suffix: []rune{'.', 0x10ffff}, mime: "text/x-max", word: 50},
		glob(long, "text/x-long", 50), glob(tooLong, "text/x-too-long", 50), glob(wide, "text/x-wide", 50),
	})
	m := map[string]weightedMime{}
	if !parseMimeCache(buf, m) {
		t.Fatal("the tree doesn't parse")
	}
	want := map[string]weightedMime{
		"tie":              {"text/x-first", 50},
		"up":               {"text/x-high", 90},
		"flag":             {"text/x-flagged", 80},
		"tar.zst":          {"application/x-zst", 50},
		"\xed\xa0\x80x":    {"text/x-surrogate", 50},
		"\xf4\x8f\xbf\xbf": {"text/x-max", 50},
		long[1:]:           {"text/x-long", 50},
	}
	if !maps.Equal(m, want) {
		t.Errorf("parsed %q,\nwant %q", m, want)
	}

	// the last leaf's weight word cut off: 50, which beats the 40 before it
	cut, _ := mimeCacheBytes([]cacheGlob{glob(".w", "text/x-forty", 40), glob(".w", "text/x-cut", 99)})
	m = map[string]weightedMime{}
	if !parseMimeCache(cut[:len(cut)-4], m) || m["w"] != (weightedMime{"text/x-cut", 50}) {
		t.Errorf("a cache ending before the last weight: %q, want text/x-cut at 50", m)
	}

	// an earlier file's type stays unless a later one weighs more
	m = map[string]weightedMime{"tie": {"text/x-earlier", 50}, "up": {"text/x-earlier", 80}}
	parseMimeCache(buf, m)
	if m["tie"].mime != "text/x-earlier" || m["up"].mime != "text/x-high" {
		t.Errorf("over earlier types: %q", m)
	}
}

// Synthetic: a malformed cache fails, keeping what it gave before the
// failure (the stack takes the root's last child first, so ".b" is read
// before ".a").
func TestMimeCacheMalformed(t *testing.T) {
	good, leafAt := mimeCacheBytes([]cacheGlob{glob(".a", "text/x-a", 50), glob(".b", "text/x-b", 50)})
	alias := binary.BigEndian.Uint32(good[4:])
	tree := binary.BigEndian.Uint32(good[16:])
	firstRoot := binary.BigEndian.Uint32(good[tree+4:])
	patch := func(off, v uint32) []byte {
		b := bytes.Clone(good)
		binary.BigEndian.PutUint32(b[off:], v)
		return b
	}
	for _, c := range []struct {
		name string
		buf  []byte
		left []string // the extensions parsed before the failure
	}{
		{"shorter than the header", good[:39], nil},
		{"alias list past the file", patch(4, uint32(len(good))+4), nil},
		{"alias list inside the header", patch(4, 36), nil},
		{"no NUL before the alias list", func() []byte { b := bytes.Clone(good); b[alias-1] = 'x'; return b }(), nil},
		{"tree inside the header", patch(16, 36), nil},
		{"tree off a word boundary", patch(16, tree+1), nil},
		{"tree at the file's end", patch(16, uint32(len(good))), nil},
		{"too many roots", patch(tree, mimeCacheMaxChar+1), nil},
		{"roots before the tree", patch(tree+4, tree-4), nil},
		{"a character past U+10FFFF", patch(firstRoot, mimeCacheMaxChar+1), nil},
		{"a child block before the tree", patch(firstRoot+8, tree-4), nil},
		{"a type inside the header", patch(leafAt[0]+4, 36), []string{"b"}},
		{"a type at the alias list", patch(leafAt[0]+4, alias), []string{"b"}},
		{"a leaf past the file", good[:leafAt[1]+4], nil},
	} {
		m := map[string]weightedMime{}
		if parseMimeCache(c.buf, m) {
			t.Errorf("%s: parsed", c.name)
		}
		if got := slices.Sorted(maps.Keys(m)); !slices.Equal(got, c.left) {
			t.Errorf("%s: left %q, want %q", c.name, got, c.left)
		}
	}
	m := map[string]weightedMime{}
	if !parseMimeCache(good, m) || len(m) != 2 {
		t.Errorf("the unpatched cache: %v, %q", parseMimeCache(good, map[string]weightedMime{}), m)
	}
}

// Synthetic: the tree may hold 30000 nodes, not one more; a file may be 10
// MiB, not a byte more.
func TestMimeCacheLimits(t *testing.T) {
	roots := func(n int) []byte {
		buf := make([]byte, mimeCacheHeader, mimeCacheHeader+8+12*n)
		binary.BigEndian.PutUint32(buf[4:], mimeCacheHeader) // the header's last byte is NUL
		binary.BigEndian.PutUint32(buf[16:], mimeCacheHeader)
		buf = binary.BigEndian.AppendUint32(buf, uint32(n))
		buf = binary.BigEndian.AppendUint32(buf, mimeCacheHeader+8)
		for c := 1; c <= n; c++ { // a childless node per character
			buf = binary.BigEndian.AppendUint32(buf, uint32(c))
			buf = binary.BigEndian.AppendUint32(buf, 0)
			buf = binary.BigEndian.AppendUint32(buf, mimeCacheHeader)
		}
		return buf
	}
	if !parseMimeCache(roots(mimeCacheMaxNodes), map[string]weightedMime{}) {
		t.Errorf("%d nodes don't parse", mimeCacheMaxNodes)
	}
	if parseMimeCache(roots(mimeCacheMaxNodes+1), map[string]weightedMime{}) {
		t.Errorf("%d nodes parse", mimeCacheMaxNodes+1)
	}

	good, _ := mimeCacheBytes([]cacheGlob{glob(".a", "text/x-a", 50)})
	dir := t.TempDir()
	for size, ok := range map[int]bool{mimeCacheMaxSize: true, mimeCacheMaxSize + 1: false} {
		p := filepath.Join(dir, "mime.cache")
		if err := os.WriteFile(p, append(bytes.Clone(good), make([]byte, size-len(good))...), 0o644); err != nil {
			t.Fatal(err)
		}
		if buf, read := readMimeCache(p); read != ok || ok && !parseMimeCache(buf, map[string]weightedMime{}) {
			t.Errorf("a %d-byte cache: read %v, want %v", size, read, ok)
		}
	}
	if _, read := readMimeCache(dir); read {
		t.Error("read a directory as a cache")
	}
}

// Synthetic: the database reads every dir's cache once, checks the files
// it read at most every 5 s, and reads them all again when one changed or
// went away; a cache that turns up in a dir that had none isn't noticed
// until then (Chromium watches only the files it read).
func TestXDGReloadsChangedCaches(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	write := func(dir, suffix, mime string, mod time.Time) {
		t.Helper()
		p := filepath.Join(dir, "mime", "mime.cache")
		buf, _ := mimeCacheBytes([]cacheGlob{glob(suffix, mime, 50)})
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, buf, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	now := t0
	x := &xdgMime{dirs: func() []string { return []string{a, b} }, now: func() time.Time { return now }}
	check := func(at time.Duration, ext, want string) {
		t.Helper()
		now = t0.Add(at)
		if got := x.fileMimeType(ext); got != want {
			t.Errorf("at +%v: %q is %q, want %q", at, ext, got, want)
		}
	}
	write(a, ".go", "text/x-one", t0)
	check(0, "go", "text/x-one")
	check(0, "rs", "")
	write(b, ".rs", "text/x-rust", t0)
	check(6*time.Second, "rs", "") // a's file is as it was: b's new one isn't read
	write(a, ".go", "text/x-two", t0.Add(time.Minute))
	check(8*time.Second, "go", "text/x-one") // 2 s since the last check
	check(12*time.Second, "go", "text/x-two")
	check(12*time.Second, "rs", "text/x-rust")
	if err := os.Remove(filepath.Join(a, "mime", "mime.cache")); err != nil {
		t.Fatal(err)
	}
	check(18*time.Second, "go", "")
	check(18*time.Second, "rs", "text/x-rust")
}

// Synthetic: GetXDGDataSearchLocations' dirs.
func TestXDGDataDirs(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want []string
	}{
		{map[string]string{"HOME": "/home/k"}, []string{"/home/k/.local/share", "/usr/local/share", "/usr/share"}},
		{map[string]string{"HOME": "/home/k/", "XDG_DATA_DIRS": ""}, []string{"/home/k/.local/share", "/usr/local/share", "/usr/share"}},
		{map[string]string{"XDG_DATA_HOME": "/x", "HOME": "/home/k", "XDG_DATA_DIRS": "/a::/b:"}, []string{"/x", "/a", "/b"}},
		{map[string]string{"TMPDIR": "/t"}, []string{"/t/.local/share", "/usr/local/share", "/usr/share"}},
		{map[string]string{}, []string{"/tmp/.local/share", "/usr/local/share", "/usr/share"}},
	} {
		if got := xdgDataDirs(func(k string) string { return c.env[k] }); !slices.Equal(got, c.want) {
			t.Errorf("%v: %q, want %q", c.env, got, c.want)
		}
	}
}

// Synthetic credentials only: the right shape, nobody's session.
const (
	testXoxc    = "xoxc-1111111111-2222222222-3333333333-aaaabbbbccccdddd"
	testXoxcOrg = "xoxc-9999999999-8888888888-7777777777-eeeeffff00001111"
	testXoxd    = "xoxd-AbC%2Fdef%2BGhI%3D%3D"
	testTeams   = `{"teams":{"T0AAA":{"id":"T0AAA","name":"Other","url":"https://other.slack.com/","token":"` + testXoxcOrg + `"},` +
		`"T0BBB":{"id":"T0BBB","name":"Hack Club","url":"https://hackclub.slack.com/","token":"` + testXoxc + `"},` +
		`"E0CCC":{"id":"E0CCC","name":"Hack Club Org","url":"https://hackclub.enterprise.slack.com/","token":"` + testXoxcOrg + `"}}}`
)

func TestClassifyPaste(t *testing.T) {
	cases := []struct {
		name, in string
		want     Paste
	}{
		{"link", " slack://T08PSQ7BQ/magic-login/abc123\n", Paste{Kind: PasteLink, Link: "slack://T08PSQ7BQ/magic-login/abc123"}},
		{"login-v2", "slack://login-v2/?0.host=slack.com&0.tokens=aaa_bbb", Paste{Kind: PasteLink, Link: "slack://login-v2/?0.host=slack.com&0.tokens=aaa_bbb"}},
		{"teams JSON picks the matching team and the org", testTeams, Paste{Kind: PasteTeams, Workspace: "https://hackclub.slack.com/", Token: testXoxc, OrgToken: testXoxcOrg, OrgURL: "https://hackclub.enterprise.slack.com/"}},
		{"teams JSON, pretty-printed", strings.ReplaceAll(testTeams, ",", ",\n  "), Paste{Kind: PasteTeams, Workspace: "https://hackclub.slack.com/", Token: testXoxc, OrgToken: testXoxcOrg, OrgURL: "https://hackclub.enterprise.slack.com/"}},
		{"bare token", "  " + testXoxc + " ", Paste{Kind: PasteToken, Token: testXoxc}},
		{"bare d", testXoxd, Paste{Kind: PasteCookie, Cookie: testXoxd}},
		{"d=", "d=" + testXoxd, Paste{Kind: PasteCookie, Cookie: testXoxd}},
		{"Cookie header", "b=abc; d=" + testXoxd + "; d-s=1794000000; lc=1", Paste{Kind: PasteCookie, Cookie: testXoxd}},
		{"DevTools row", "d\t" + testXoxd + "\t.slack.com\t/\t2027-01-01T00:00:00.000Z\t84\t✓\t✓\tLax", Paste{Kind: PasteCookie, Cookie: testXoxd}},
		// junk: left alone
		{"empty", "   ", Paste{}},
		{"a message", "a message I copied, https://example.com", Paste{}},
		{"not slack JSON", `{"hello":"world"}`, Paste{}},
		{"broken JSON", `{"teams":{`, Paste{}},
		{"teams without a workspace token", `{"teams":{"E0CCC":{"id":"E0CCC","url":"https://x.enterprise.slack.com/","token":"` + testXoxcOrg + `"}}}`, Paste{}},
		{"short token", "xoxc-123", Paste{}},
		{"token with junk", testXoxc + "<script>", Paste{}},
		{"bot token", "xox" + "b-1111111111-2222222222-aaaabbbbccccdddd", Paste{}}, // split: push protection reads it as a real one
		{"d-s only", "d-s=1794000000", Paste{}},
		{"d with junk", "d=xoxd-abc\"def<ghijklmnopqrstu", Paste{}},
		{"another site's link", "https://slack.com/magic-login/abc", Paste{}},
		{"too long", strings.Repeat("x", MaxPaste+1), Paste{}},
	}
	for _, c := range cases {
		if got := ClassifyPaste(c.in, "hackclub"); got != c.want {
			t.Errorf("%s: ClassifyPaste = %+v, want %+v", c.name, got, c.want)
		}
	}
	// the workspace picks the team
	if got := ClassifyPaste(testTeams, "other"); got.Token != testXoxcOrg || got.Workspace != "https://other.slack.com/" {
		t.Errorf("workspace other: %+v", got)
	}
}
