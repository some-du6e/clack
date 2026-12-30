package core

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/exif"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// The form fields' validation, against Slack's NYcX validators and s8g3
// limits (boot-shared BEl1's field list, CDN build d3de3a487b1c): the
// first failing rule wins, in validateMemberFullName's order (required,
// max length, then validateMemberName: no leading @, no restricted
// characters, not a name Slack keeps, not only punctuation, no emoji).
func TestValidateProfileFieldLikeSlack(t *testing.T) {
	old := profileEmojiSubtype
	profileEmojiSubtype = func() string { return "2" }
	defer func() { profileEmojiSubtype = old }()
	long := func(n int) string { return strings.Repeat("a", n) }
	for _, c := range []struct {
		field, v string
		want     string
		max      int
		sub      string
	}{
		{"real_name", "", "error_is_required", 0, ""},
		{"real_name", "   ", "error_is_required", 0, ""},
		{"real_name", "Ada Lovelace", "", 0, ""},
		{"real_name", long(80), "", 0, ""},
		{"real_name", long(81), "error_max_length", 80, ""},
		{"real_name", "  " + long(80) + "  ", "", 0, ""}, // trimmed first
		{"real_name", "@ada", "error_no_leading_at", 0, ""},
		{"real_name", "ada!", "error_no_restricted_chars", 0, ""},
		{"real_name", "a<b", "error_no_restricted_chars", 0, ""},
		{"real_name", "O'Brien-Smith Jr.", "", 0, ""},
		{"real_name", "Everyone", "error_no_restricted_values", 0, ""},
		{"real_name", "slackbot", "error_no_restricted_values", 0, ""},
		{"real_name", "...", "error_has_alphanumeric", 0, ""},
		{"real_name", "'-'", "error_has_alphanumeric", 0, ""},
		{"real_name", "Ada 🎉", "error_no_emoji", 0, "2"},
		{"real_name", "Ada 💩", "error_no_emoji", 0, "poop"},
		{"display_name", "", "", 0, ""}, // not required
		{"display_name", long(81), "error_max_length", 80, ""},
		{"display_name", "here", "error_no_restricted_values", 0, ""},
		{"display_name", "ada 😱", "error_no_emoji", 0, "2"},
		{"title", long(249), "", 0, ""},
		{"title", long(250), "error_max_length", 249, ""},
		{"title", "Wrangler 😱 — #1!", "", 0, ""}, // titles may have anything
		{"pronouns", long(81), "error_max_length", 80, ""},
		{"name_pronunciation", long(256), "", 0, ""},
		{"name_pronunciation", long(257), "error_max_length", 256, ""},
		{"real_name", strings.Repeat("😀", 41), "error_max_length", 80, ""}, // UTF-16 length: 82
		{"tz", "", "", 0, ""},
	} {
		got := ValidateProfileField(c.field, c.v)
		if got.Type != c.want || got.MaxLength != c.max || (c.sub != "" && got.Subtype != c.sub) {
			t.Errorf("%s %q: got %+v, want %s max %d sub %q", c.field, c.v, got, c.want, c.max, c.sub)
		}
	}
	// the section editor's rules (EditProfileSectionForm's yup schema)
	if e := ValidateSectionText(long(257)); e.Type != "error_max_length" || e.MaxLength != 256 {
		t.Errorf("section text: %+v", e)
	}
	for v, ok := range map[string]bool{"": true, "https://example.com/x": true, "http://localhost:3000": true,
		"example.com": false, "https://exa mple.com": false, "javascript:alert(1)": false, "https://nodot": false, "mailto:a@b.co": true} {
		if got := ValidateSectionLinkURL(v).OK(); got != ok {
			t.Errorf("link %q valid %v, want %v", v, got, ok)
		}
	}
}

// The crop maths: getImageDisplaySize, BaseImageCrop's first square
// (defaultCropScale 1, centred) and handleUpload's mapping back to image
// pixels with normalizeSquareCrop.
func TestPhotoCropLikeSlack(t *testing.T) {
	dw, dh := PhotoDisplaySize(600, 400, 460)
	if dw != 460 || int(dh*100) != 30666 {
		t.Fatalf("display %v×%v", dw, dh)
	}
	x, y, s := DefaultPhotoCrop(dw, dh)
	if int(x*100) != 7666 || y != 0 || int(s*100) != 30666 {
		t.Fatalf("default square %v,%v %v", x, y, s)
	}
	if c := CropFromDisplay(x, y, s, 600, 400); c != (PhotoCrop{X: 100, Y: 0, Size: 400}) {
		t.Errorf("crop %+v, want 100,0 400", c)
	}
	// a small image is shown as it is and cropped 1:1
	if dw, dh := PhotoDisplaySize(200, 300, 460); dw != 200 || dh != 300 {
		t.Errorf("small %v×%v", dw, dh)
	}
	if c := CropFromDisplay(10, 50, 200, 200, 300); c != (PhotoCrop{X: 0, Y: 50, Size: 200}) {
		t.Errorf("small crop %+v", c) // x clamped to imageWidth - size
	}
	if c := NormalizeSquareCrop(-5, 900, 5000, 300, 200); c != (PhotoCrop{X: 0, Y: 0, Size: 200}) {
		t.Errorf("normalize %+v", c)
	}
}

func pwPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 0x80, A: 0xff})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// processUpload's checks: the File's type by its extension, as Chromium
// types a picked file (and as FormData sends it), must be GIF, PNG or JPEG;
// then the size it loads at, at least 36 and at most 4000 px a side, the
// minimum first. Here the OS types .heic (as a Mac does) and nothing else.
func TestCheckPhoto(t *testing.T) {
	defer slack.SetPlatformMimeTypes(func(ext string) (string, bool) { return "image/heic", ext == "heic" })()
	for name, want := range map[string]string{
		"me.png": "image/png", "ME.PNG": "image/png", "a.gif": "image/gif", "a.jpg": "image/jpeg",
		"a.JPEG": "image/jpeg", "a.jpe": "image/jpeg", "a.jfif": "image/jpeg", "a.pjpeg": "image/jpeg", "a.pjp": "image/jpeg",
		"a.webp": "image/webp", "a.heic": "image/heic", "a.bmp": "image/bmp", "noext": "", "a.png.txt": "text/plain", "dir.png/x": "",
	} {
		if got := PhotoFileType(name); got != want {
			t.Errorf("PhotoFileType(%q) = %q, want %q", name, got, want)
		}
	}
	for typ, ok := range map[string]bool{"image/png": true, "image/gif": true, "image/jpeg": true,
		"image/webp": false, "": false, "image/x-png": false, "application/octet-stream": false} {
		if err := CheckPhotoType(typ); (err == nil) != ok || err != nil && err != ErrPhotoType {
			t.Errorf("CheckPhotoType(%q) = %v", typ, err)
		}
	}
	for _, c := range []struct {
		w, h int
		want error
	}{
		{600, 400, nil}, {36, 36, nil}, {4000, 4000, nil},
		{20, 400, ErrPhotoTooSmall}, {400, 35, ErrPhotoTooSmall}, {4001, 40, ErrPhotoTooBig},
		{20, 4001, ErrPhotoTooSmall}, // the minimum is checked first
		{36, 4001, ErrPhotoTooBig},
	} {
		if err := CheckPhotoSize(c.w, c.h); err != c.want {
			t.Errorf("CheckPhotoSize(%d, %d) = %v, want %v", c.w, c.h, err, c.want)
		}
	}
}

// pwEnv is the fake with the viewer booted into the store and every call
// recorded.
type pwCalls struct {
	mu sync.Mutex
	m  map[string][]url.Values
}

func (c *pwCalls) get(m string) []url.Values {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]url.Values(nil), c.m[m]...)
}

func pwEnv(t *testing.T) (*App, *fakeslack.Server, *pwCalls) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	calls := &pwCalls{m: map[string][]url.Values{}}
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		calls.mu.Lock()
		calls.m[method] = append(calls.m[method], f)
		calls.mu.Unlock()
		return nil, false
	})
	a := New(slack.New(fs.Creds()), store.New(""))
	a.EnsureUsers(context.Background(), []string{fakeslack.SelfID})
	if u, ok := a.S.User(fakeslack.SelfID); ok {
		a.S.Self = *u
	}
	return a, fs, calls
}

// A section's Edit: convertSectionToProfileInput, the edit, then the
// cleanup (the Contact email left out, empty values as null) through
// users.profile.setSections; getSections then serves the new value.
func TestSetProfileSectionLikeSlack(t *testing.T) {
	a, _, calls := pwEnv(t)
	ctx := context.Background()
	ps, err := a.ProfileSections(ctx, fakeslack.SelfID)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := ps.Section("CONTACT")
	in := SectionInput(c)
	if len(in) != 2 || in[0].ElementID != "PeEMAIL" || in[1].ElementID != "PePHONE" || in[1].Kind != "text" {
		t.Fatalf("contact input %+v", in)
	}
	in[1].Text = "+1 555 0100"
	out := CleanSectionInput(c, in)
	if len(out) != 1 || out[0].ElementID != "PePHONE" {
		t.Fatalf("cleaned %+v", out)
	}
	if err := a.SetProfileSection(ctx, fakeslack.SelfID, SectionIDOf(c), out); err != nil {
		t.Fatal(err)
	}
	if ss := calls.get("users.profile.setSections"); len(ss) != 1 || ss[0].Get("section") != "PsCONTACT" ||
		ss[0].Get("elements") != `[{"element_id":"PePHONE","text":{"text":"+1 555 0100"}}]` {
		t.Fatalf("call %v", ss)
	}
	ps, _ = a.ProfileSections(ctx, fakeslack.SelfID)
	c, _ = ps.Section("CONTACT")
	if e := c.Elements[1]; e.Text != "+1 555 0100" || e.IsMissing {
		t.Errorf("phone after save %+v", e)
	}
	// About me: the website cleared goes as null, the date kept
	ab, _ := ps.Section("ADDITIONAL_INFO")
	in = SectionInput(ab)
	for i := range in {
		if in[i].Kind == "link" && in[i].URI != "" {
			in[i].URI, in[i].Display = "", ""
		}
	}
	b, _ := json.Marshal(CleanSectionInput(ab, in))
	if !strings.Contains(string(b), `{"element_id":"PeWEBSITE","link":null}`) || !strings.Contains(string(b), `{"date":{"date":"2024-03-01"},"element_id":"PeSTART"}`) {
		t.Errorf("about me %s", b)
	}
}

// The profile photo as Slack's client sends it (eNqz processUpload and
// EditProfileCropPane, web client build 2c0d02ca130f), against
// fakeslack's users.preparePhoto and users.setPhoto, which check the
// request (fakeslack/photo.go) and answer with a prepared image of their
// own: kept as uploaded when it fits in 1024×1024, fitted into it as a PNG
// otherwise, served on Slack's own hosts (files.slack.com,
// avatars.slack-edge.com, through slack-imgs.com) when the test routes
// them to the fake. Synthetic only: nothing here talks to Slack.

// photoNoisePNG is a w×h PNG that doesn't compress well (one channel is
// noise), like a photo: about a byte a pixel.
func photoNoisePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	r := rand.New(rand.NewPCG(uint64(w), uint64(h)))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 255 / w), G: uint8(r.UintN(256)), B: uint8(y * 255 / h), A: 0xff})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// photoJPEG is a w×h baseline JPEG.
func photoJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: uint8(x ^ y), A: 0xff})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// photoGIF is a GIF whose logical screen is sw×sh and whose one frame
// covers only fr of it.
func photoGIF(t *testing.T, sw, sh int, fr image.Rectangle) []byte {
	t.Helper()
	pal := color.Palette{color.RGBA{0, 0, 0, 0xff}, color.RGBA{0xff, 0x80, 0, 0xff}}
	frame := image.NewPaletted(fr, pal)
	for i := range frame.Pix {
		frame.Pix[i] = 1
	}
	var b bytes.Buffer
	g := &gif.GIF{Image: []*image.Paletted{frame}, Delay: []int{0}, Config: image.Config{ColorModel: pal, Width: sw, Height: sh}}
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// cropPaneSquare is the crop pane's first square, Save as is: BaseImageCrop's
// default (the largest centred square) on an image of w×h shown fitted into
// 460 px, mapped back to its pixels the way handleUpload maps it.
func cropPaneSquare(w, h int) PhotoCrop {
	dw, dh := PhotoDisplaySize(float64(w), float64(h), PhotoCropMaxSize)
	x, y, side := DefaultPhotoCrop(dw, dh)
	return CropFromDisplay(x, y, side, w, h)
}

// photoEnvOn is pwEnv with the prepared images on base (one of Slack's
// hosts), the client's and the credential-less fetches routed to the fake.
func photoEnvOn(t *testing.T, base string) (*App, *fakeslack.Server, *pwCalls) {
	t.Helper()
	a, fs, calls := pwEnv(t)
	fs.SetPhotoBase(base)
	t.Cleanup(fs.RouteSlackHosts(a.C))
	return a, fs, calls
}

// photoLog is the standard logger's output (clack.log) while a test runs.
type photoLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *photoLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *photoLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func capturePhotoLog(t *testing.T) *photoLog {
	t.Helper()
	l := &photoLog{}
	prev := log.Writer()
	log.SetOutput(l)
	t.Cleanup(func() { log.SetOutput(prev) })
	return l
}

// redirectTo answers requests for paths ending in from with a 302 to to,
// and sends the rest on to next.
type redirectTo struct {
	from, to string
	next     http.RoundTripper
}

func (r redirectTo) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(req.URL.Path, r.from) {
		return r.next.RoundTrip(req)
	}
	return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {r.to}},
		Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
}

// A profile field filter rides search.modules people's custom_fields as
// Slack's browser sends it ({"<id>": [value]}); without one it stays {}.
func TestPeopleBrowseCustomFields(t *testing.T) {
	if got := peopleBrowseParams(PeopleBrowseOpts{}).Get("custom_fields"); got != "{}" {
		t.Errorf("no filter: %q", got)
	}
	p := peopleBrowseParams(PeopleBrowseOpts{CustomFields: map[string][]string{"Xf01ABC": {"Fixture Wrangler"}}})
	if got := p.Get("custom_fields"); got != `{"Xf01ABC":["Fixture Wrangler"]}` {
		t.Errorf("custom_fields %q", got)
	}
}

// The calls behind the profile surfaces, on the fake: edge
// channels/membership, apps.permissions.internal.add/denyAdd and
// search.enterprise's user group query.
func TestProfileActionCalls(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	a := New(slack.New(fs.Creds()), store.New(""))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	forms := map[string]url.Values{}
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		switch method {
		case "apps.permissions.internal.add", "apps.permissions.internal.denyAdd", "search.enterprise":
			forms[method] = form
			if method == "apps.permissions.internal.add" {
				return map[string]any{"ok": true, "scope_info": []map[string]any{{"scopes": []string{"chat:write"}, "short_description": "Send messages", "is_dangerous": true}}}, true
			}
			if method == "search.enterprise" {
				return map[string]any{"ok": true, "num_found": 1, "next_cursor_mark": "abc", "items": []map[string]any{{"id": "U0PFA", "name": "pf"}}}, true
			}
			return map[string]any{"ok": true}, true
		}
		return nil, false
	})
	var edgeBody map[string]json.RawMessage
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		edgeBody = body
		return map[string]any{"ok": true, "members": []string{"U1"}, "non_members": []string{"U2"}}, true
	})
	m, err := a.ChannelMembership(ctx, "C1", []string{"U1", "U2"})
	if err != nil || !m["U1"] || m["U2"] || len(m) != 2 {
		t.Fatalf("membership %v %v", m, err)
	}
	if string(edgeBody["channel"]) != `"C1"` || string(edgeBody["as_admin"]) != "false" {
		t.Errorf("channels/membership body %v", edgeBody)
	}
	scopes, err := a.AddAppToChannel(ctx, "U0APP", "C1", false)
	if err != nil || len(scopes) != 1 || !scopes[0].Dangerous || scopes[0].Short != "Send messages" {
		t.Fatalf("scopes %+v %v", scopes, err)
	}
	if f := forms["apps.permissions.internal.add"]; f.Get("app_user") != "U0APP" || f.Get("channel") != "C1" || f.Get("did_confirm") != "false" {
		t.Errorf("add form %v", f)
	}
	if err := a.DenyAddAppToChannel(ctx, "U0APP", "C1"); err != nil || forms["apps.permissions.internal.denyAdd"].Get("app_user") != "U0APP" {
		t.Errorf("denyAdd %v %v", forms["apps.permissions.internal.denyAdd"], err)
	}
	us, next, n, err := a.UsergroupMembers(ctx, "S1", "rob", "")
	if err != nil || len(us) != 1 || us[0].ID != "U0PFA" || next != "abc" || n != 1 {
		t.Fatalf("members %v %q %d %v", us, next, n, err)
	}
	var q struct {
		Type    string              `json:"type"`
		Clauses []map[string]string `json:"clauses"`
	}
	f := forms["search.enterprise"]
	if err := json.Unmarshal([]byte(f.Get("query")), &q); err != nil || q.Type != "and" || len(q.Clauses) != 3 ||
		q.Clauses[1]["type"] != "belongs_to_usergroup_id" || q.Clauses[1]["value"] != "S1" || q.Clauses[2]["type"] != "fuzzy_with_email" {
		t.Errorf("query %s (%v)", f.Get("query"), err)
	}
	if f.Get("cursor_mark") != "*" || f.Get("count") != "100" || f.Get("include_bots") != "0" {
		t.Errorf("search.enterprise form %v", f)
	}
}

// togglePriorityUserById's error toasts.
func TestVIPError(t *testing.T) {
	tooMany := &slack.Error{Code: "too_many_vips", Body: json.RawMessage(`{"ok":false,"error":"too_many_vips","max_vip_limit":50}`)}
	for _, c := range []struct {
		err  error
		want string
	}{
		{&slack.Error{Code: "user_not_found"}, "User is not eligible to be added as VIP."},
		{tooMany, "robin could not be added to VIP. You can only have a maximum of 50 VIPs."},
		{&slack.Error{Code: "ratelimited"}, "Hmm, something went wrong. Try again?"},
		{context.DeadlineExceeded, ""},
	} {
		if got := VIPError(c.err, "robin"); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}

// Edit profile's admin locks: edge permissions/info {user_id,
// permissions, as_admin} (qPNw with no channel and no teams); a missing
// grant, or a failed call, allows nothing (T63e Jr); a team on SSO with
// sso_choose_username false sets display names itself (+CT0 m).
func TestProfileGrantsLikeSlack(t *testing.T) {
	a, fs := inviteApp(t, slack.User{}, `{}`)
	ctx := context.Background()
	var mu sync.Mutex
	var bodies []map[string]json.RawMessage
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		if method == "edge/permissions/info" {
			mu.Lock()
			bodies = append(bodies, body)
			mu.Unlock()
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetEdgeHook(nil) })
	if _, ok := a.CachedProfileGrants(); ok {
		t.Fatal("grants cached before any call")
	}
	g := a.LoadProfileGrants(ctx)
	if g != (ProfileGrants{Name: true, DisplayName: true, Photo: true}) {
		t.Errorf("the fake's default grants: %+v", g)
	}
	mu.Lock()
	if len(bodies) != 1 {
		t.Fatalf("%d permissions/info calls", len(bodies))
	}
	b := bodies[0]
	mu.Unlock()
	var perms []string
	_ = json.Unmarshal(b["permissions"], &perms)
	if string(b["as_admin"]) != "true" || string(b["user_id"]) != `"`+a.S.SelfID()+`"` || b["channel_id"] != nil || b["team_ids"] != nil ||
		len(perms) != 3 || perms[0] != PermUpdateName || perms[1] != PermUpdateDisplayName || perms[2] != PermEditProfilePhoto {
		t.Errorf("body %s", b)
	}
	if c, ok := a.CachedProfileGrants(); !ok || c != g {
		t.Errorf("cached %+v %v", c, ok)
	}

	// only the photo granted
	fs.Permissions = map[string][]string{"": {PermEditProfilePhoto}}
	if g := a.LoadProfileGrants(ctx); g != (ProfileGrants{Photo: true}) {
		t.Errorf("photo only: %+v", g)
	}
	// SSO: auth_mode saml with sso_choose_username false locks the display
	// name even with the grant; "normal", or the pref on, doesn't
	fs.Permissions = nil
	for _, c := range []struct {
		prefs string
		want  bool
	}{
		{`{"auth_mode":"saml","sso_choose_username":false}`, false},
		{`{"auth_mode":"saml","sso_choose_username":true}`, true},
		{`{"auth_mode":"saml"}`, true},
		{`{"auth_mode":"normal","sso_choose_username":false}`, true},
	} {
		var m map[string]json.RawMessage
		_ = json.Unmarshal([]byte(c.prefs), &m)
		a.SetTeamPrefs(m)
		if g := a.LoadProfileGrants(ctx); g.DisplayName != c.want || !g.Name {
			t.Errorf("%s: %+v", c.prefs, g)
		}
	}
	// a failed call allows nothing
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		if method == "edge/permissions/info" {
			return map[string]any{"ok": false, "error": "internal_error"}, true
		}
		return nil, false
	})
	if g := a.LoadProfileGrants(ctx); g != (ProfileGrants{}) {
		t.Errorf("failed call: %+v", g)
	}
}

// users.profile.getSections on the fake: the viewer's own sections carry
// the missing elements (Add Phone, Add Mentor), the manager is fetched,
// and someone else's profile has only what's set.
func TestProfileSections(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	a := New(slack.New(fs.Creds()), store.New(""))
	ctx := context.Background()

	ps, err := a.ProfileSections(ctx, fakeslack.SelfID)
	if err != nil {
		t.Fatal(err)
	}
	if !ps.IsSelf || ps.UserID != fakeslack.SelfID {
		t.Fatalf("user %q self %v", ps.UserID, ps.IsSelf)
	}
	var types []string
	for _, s := range ps.Sections {
		types = append(types, s.Type)
	}
	if len(types) != 6 || types[0] != "HEADER" || types[1] != "CONTACT" || types[2] != "PEOPLE" || types[4] != "ADDITIONAL_INFO" {
		t.Fatalf("sections %v", types)
	}
	c, _ := ps.Section("CONTACT")
	if c.Label != "Contact information" || !c.CanEdit || len(c.Elements) != 2 {
		t.Fatalf("contact %+v", c)
	}
	if e := c.Elements[0]; e.ElementKey != "email" || e.Label != "Email Address" || e.Text != fakeslack.SelfEmail || e.IsMissing {
		t.Errorf("email %+v", e)
	}
	if e := c.Elements[1]; e.ElementKey != "Alternate Phone" || !e.IsMissing || !e.EditableInUI {
		t.Errorf("phone %+v", e)
	}
	p, _ := ps.Section("PEOPLE")
	if len(p.Elements) != 2 || p.Elements[0].Typename != "ProfilePersonElement" || len(p.Elements[0].Persons) != 1 {
		t.Fatalf("people %+v", p)
	}
	if _, ok := a.User(p.Elements[0].Persons[0]); !ok {
		t.Error("the manager wasn't fetched")
	}
	ab, _ := ps.Section("ADDITIONAL_INFO")
	got := map[string]ProfileElement{}
	for _, e := range ab.Elements {
		got[e.Label] = e
	}
	if got["Start Date"].Date != "2024-03-01" || got["Website"].URI != "https://example.com/self" || !got["GitHub"].IsMissing {
		t.Errorf("about me %+v", ab.Elements)
	}
	h, _ := ps.Section("HEADER")
	if len(h.Elements) == 0 || h.Elements[0].Text != fakeslack.SelfTitle {
		t.Errorf("header %+v", h)
	}

	other, err := a.ProfileSections(ctx, fakeslack.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	if other.IsSelf {
		t.Error("someone else's profile is self")
	}
	if c, _ := other.Section("CONTACT"); len(c.Elements) != 0 {
		t.Errorf("someone else's contact section %+v", c)
	}
	for _, s := range other.Sections {
		for _, e := range s.Elements {
			if e.IsMissing {
				t.Errorf("missing element on someone else's profile: %+v", e)
			}
		}
	}
}

// huddles.history's form as Slack's page sends it: the mount fetch is
// just the limit (fetchHuddleHistory({})); a filtered one carries
// transformFiltersForApi's args, its two booleans always (false
// included), arrays comma-joined (getFormData), the Has flags only when
// set; a page adds the cursor.
func TestHuddleHistoryParamsLikeSlack(t *testing.T) {
	p := huddleHistoryParams(HuddleHistoryOpts{})
	if len(p) != 1 || p.Get("limit") != "30" {
		t.Errorf("mount fetch %v", p)
	}
	f := &HuddleFilters{Users: []string{"U1", "U2"}, Channels: []string{"C1"}, StartTS: "100", EndTS: "200",
		MissedOnly: true, UsersOnly: true, HasNotes: true, HasArtifacts: true}
	p = huddleHistoryParams(HuddleHistoryOpts{Cursor: "next", Filters: f})
	for k, want := range map[string]string{"limit": "30", "cursor": "next", "users": "U1,U2", "channels": "C1",
		"start_date_ts": "100", "end_date_ts": "200", "missed_huddles_only": "true", "users_only": "true",
		"has_huddle_notes": "true", "has_artifacts": "true"} {
		if got := p.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if p.Has("has_thread_replies") {
		t.Error("has_thread_replies sent unset")
	}
	p = huddleHistoryParams(HuddleHistoryOpts{Filters: &HuddleFilters{UsersOnly: true}})
	if p.Get("missed_huddles_only") != "false" || p.Get("users_only") != "false" || p.Has("users") {
		t.Errorf("empty filters %v (users_only needs someone)", p)
	}
	if (&HuddleFilters{}).Set() || !(&HuddleFilters{MissedOnly: true}).Set() {
		t.Error("HuddleFilters.Set")
	}
}

// A huddle object's page fields (huddles.history items).
func TestParseHuddlePageFields(t *testing.T) {
	h, ok := ParseHuddle([]byte(`{"id":"R1","has_ended":true,"date_start":10,"date_end":70,"channels":["C1"],
		"thread_root_ts":"1.000100","transcript_file_id":"F1","recording":{"recording_type":"transcription_only"},
		"artifacts":{"file_ids":["F2"],"links":[{"url":"https://example.invalid","title":"Doc"}]},
		"attached_file_ids":["F3"],"missed_participants":{"U2":{},"U1":{}},"channel_type":"public",
		"access_type_by_user":{"U1":0},"background_id":"STAR_GAZING","participant_history":["U1","U2"]}`))
	if !ok || !h.HasEnded || h.ThreadTS != "1.000100" || h.TranscriptFileID != "F1" || h.RecordingType != "transcription_only" ||
		len(h.FileIDs) != 1 || len(h.Links) != 1 || h.Links[0].Title != "Doc" || len(h.AttachedFileIDs) != 1 ||
		len(h.Missed) != 2 || h.Missed[0] != "U1" || h.ChannelType != "public" || h.AccessByUser["U1"] != 0 ||
		h.BackgroundID != "STAR_GAZING" || h.Active {
		t.Errorf("parsed %+v", h)
	}
}

func TestVIPErrorProfile(t *testing.T) {
	// EditProfileFormPane's handleSubmit: the header section first (title and
	// name pronunciation through users.profile.setSections), then the tz pref
	// and users.profile.set with every default but tz and title, the changes
	// but tz, and an empty fields object; the member cache takes the answer.
	t.Run("SaveProfileFormLikeSlack", func(t *testing.T) {
		a, _, calls := pwEnv(t)
		ctx := context.Background()
		ps, err := a.ProfileSections(ctx, fakeslack.SelfID)
		if err != nil {
			t.Fatal(err)
		}
		h := HeaderOf(ps)
		if !h.Found || h.Title == nil || h.Pronunciation == nil || h.Record == nil {
			t.Fatalf("header %+v", h)
		}
		if h.Title.ElementID != "PeTITLE" || SectionIDOf(h.Section) != "PsHEADER" {
			t.Fatalf("ids %q %q", h.Title.ElementID, SectionIDOf(h.Section))
		}
		def := a.ProfileFormDefaults(fakeslack.SelfID)
		if def["title"] != fakeslack.SelfTitle || def["real_name"] == "" || def["tz"] != "America/New_York" {
			t.Fatalf("defaults %v", def)
		}
		// nothing changed: Save just closes, no call
		s := ProfileFormSave{UserID: fakeslack.SelfID, Defaults: def, Changes: map[string]string{"display_name": def["display_name"]},
			Header: h, Title: def["title"], TitleWas: def["title"]}
		if s.Dirty() {
			t.Fatal("unchanged form is dirty")
		}
		if r, err := a.SaveProfileForm(ctx, s); err != nil || !r.Closed || len(calls.get("users.profile.set")) != 0 {
			t.Fatalf("no-op save: %+v %v, %d calls", r, err, len(calls.get("users.profile.set")))
		}
		// a new name, title, pronunciation and time zone
		s.Changes = map[string]string{"real_name": "Ada Fixture", "tz": "Europe/London", "title": "Chief Fixture Officer"}
		s.Title, s.Pronunciation = "Chief Fixture Officer", "AY-duh"
		r, err := a.SaveProfileForm(ctx, s)
		if err != nil || !r.Closed {
			t.Fatalf("save: %+v %v", r, err)
		}
		ss := calls.get("users.profile.setSections")
		if len(ss) != 1 || ss[0].Get("user") != fakeslack.SelfID || ss[0].Get("section") != "PsHEADER" {
			t.Fatalf("setSections %v", ss)
		}
		var els []map[string]any
		if err := json.Unmarshal([]byte(ss[0].Get("elements")), &els); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, e := range els {
			b, _ := json.Marshal(e)
			got[e["element_id"].(string)] = string(b)
		}
		if got["PeTITLE"] != `{"element_id":"PeTITLE","text":{"text":"Chief Fixture Officer"}}` ||
			got["PePRONOUNCE"] != `{"element_id":"PePRONOUNCE","text":{"text":"AY-duh"}}` ||
			got["PeRECORD"] != `{"element_id":"PeRECORD","file":null}` {
			t.Errorf("header elements %v", got)
		}
		if tz := calls.get("users.prefs.set"); len(tz) != 1 || tz[0].Get("name") != "tz" || tz[0].Get("value") != "Europe/London" {
			t.Errorf("tz %v", tz)
		}
		ups := calls.get("users.profile.set")
		if len(ups) != 1 {
			t.Fatalf("users.profile.set ×%d", len(ups))
		}
		var prof map[string]any
		_ = json.Unmarshal([]byte(ups[0].Get("profile")), &prof)
		if prof["real_name"] != "Ada Fixture" || prof["title"] != "Chief Fixture Officer" || prof["display_name"] != def["display_name"] {
			t.Errorf("profile %v", prof)
		}
		if _, ok := prof["tz"]; ok {
			t.Errorf("tz in the profile: %v", prof)
		}
		if f, ok := prof["fields"].(map[string]any); !ok || len(f) != 0 {
			t.Errorf("fields %v", prof["fields"])
		}
		if u, _ := a.User(fakeslack.SelfID); u.RealName != "Ada Fixture" || u.Title != "Chief Fixture Officer" {
			t.Errorf("cache: %q %q", u.RealName, u.Title)
		}
		ps, _ = a.ProfileSections(ctx, fakeslack.SelfID)
		if h := HeaderOf(ps); h.Pronunciation.Text != "AY-duh" || h.Pronunciation.IsMissing {
			t.Errorf("pronunciation after save %+v", h.Pronunciation)
		}
	})

	// invalid_name_specials keeps the form open with the server's field
	// error, but only when users.profile.set's answer is the first one (no tz
	// change): with a tz change the pref's answer is e[0] and the form closes,
	// as Slack's does.
	t.Run("SaveProfileFormNameSpecials", func(t *testing.T) {
		a, _, _ := pwEnv(t)
		ctx := context.Background()
		def := a.ProfileFormDefaults(fakeslack.SelfID)
		s := ProfileFormSave{UserID: fakeslack.SelfID, Defaults: def, Changes: map[string]string{"real_name": "Ada <script>"},
			Title: def["title"], TitleWas: def["title"]}
		r, err := a.SaveProfileForm(ctx, s)
		if err != nil || r.Closed || r.FieldErrors["real_name"].Type != "error_no_special_chars" {
			t.Fatalf("got %+v %v", r, err)
		}
		s.Changes["tz"] = "Asia/Tokyo"
		if r, err := a.SaveProfileForm(ctx, s); err != nil || !r.Closed {
			t.Fatalf("with tz: %+v %v", r, err)
		}
	})

	// The photo: users.preparePhoto with the image, users.setPhoto with the
	// crop, the viewer refetched with the custom picture; users.deletePhoto
	// puts the default back.
	t.Run("PhotoLikeSlack", func(t *testing.T) {
		a, _, calls := pwEnv(t)
		ctx := context.Background()
		if a.HasCustomPhoto(fakeslack.SelfID) {
			t.Fatal("custom photo before the upload")
		}
		if _, err := a.PreparePhoto(ctx, "notes.txt", PhotoFileType("notes.txt"), pwPNG(t, 600, 400)); err != ErrPhotoType {
			t.Fatalf("a .txt file: %v", err)
		}
		if len(calls.get("users.preparePhoto")) != 0 {
			t.Fatal("a failed check still uploaded")
		}
		up, err := a.PreparePhoto(ctx, "me.png", "image/png", pwPNG(t, 600, 400))
		if err != nil || up.ID == "" || up.Width != 600 || up.Height != 400 {
			t.Fatalf("prepare %+v %v", up, err)
		}
		crop := CropFromDisplay(76.666, 0, 306.666, 600, 400)
		if err := a.SetPhoto(ctx, up.ID, crop); err != nil {
			t.Fatal(err)
		}
		sp := calls.get("users.setPhoto")
		if len(sp) != 1 || sp[0].Get("id") != up.ID || sp[0].Get("crop_x") != "100" || sp[0].Get("crop_y") != "0" || sp[0].Get("crop_w") != "400" {
			t.Fatalf("setPhoto %v", sp)
		}
		if !a.HasCustomPhoto(fakeslack.SelfID) {
			t.Fatal("no custom photo after setPhoto")
		}
		if u, _ := a.User(fakeslack.SelfID); !strings.Contains(u.Avatar192, "custom") {
			t.Errorf("avatar %q", u.Avatar192)
		}
		if err := a.DeletePhoto(ctx); err != nil {
			t.Fatal(err)
		}
		if a.HasCustomPhoto(fakeslack.SelfID) {
			t.Error("custom photo after deletePhoto")
		}
	})

	// The name recording in handleSubmit: a new recording's id goes into the
	// HEADER section's Name Recording element (setProfileHeaderFields: file
	// {fileId}); one that replaces the profile's first deletes the old file
	// (e5(ea), not awaited); a removed one is null. The recording unchanged,
	// a pronunciation edit leaves the element as the section has it.
	t.Run("SaveProfileFormNameRecording", func(t *testing.T) {
		a, _, calls := pwEnv(t)
		ctx := context.Background()
		ps, err := a.ProfileSections(ctx, fakeslack.SelfID)
		if err != nil {
			t.Fatal(err)
		}
		h := HeaderOf(ps)
		if h.Record == nil || h.Record.ElementID != "PeRECORD" {
			t.Fatalf("no Name Recording element: %+v", h)
		}
		def := a.ProfileFormDefaults(fakeslack.SelfID)
		base := ProfileFormSave{UserID: fakeslack.SelfID, Defaults: def, Changes: map[string]string{}, Header: h,
			Title: def["title"], TitleWas: def["title"]}
		record := func(t *testing.T, n int) string {
			t.Helper()
			ss := calls.get("users.profile.setSections")
			if len(ss) != n {
				t.Fatalf("%d setSections, want %d", len(ss), n)
			}
			var els []map[string]any
			if err := json.Unmarshal([]byte(ss[n-1].Get("elements")), &els); err != nil {
				t.Fatal(err)
			}
			for _, e := range els {
				if e["element_id"] == "PeRECORD" {
					b, _ := json.Marshal(e)
					return string(b)
				}
			}
			return ""
		}
		deleted := func(t *testing.T, id string) {
			t.Helper()
			for dl := time.Now().Add(5 * time.Second); time.Now().Before(dl); time.Sleep(10 * time.Millisecond) {
				for _, d := range calls.get("files.delete") {
					if d.Get("file") == id {
						return
					}
				}
			}
			t.Errorf("no files.delete of %s: %v", id, calls.get("files.delete"))
		}

		s := base
		s.Recording = "F0NEWREC0001"
		if !s.Dirty() {
			t.Fatal("a new recording isn't a change")
		}
		if r, err := a.SaveProfileForm(ctx, s); err != nil || !r.Closed {
			t.Fatalf("save: %+v %v", r, err)
		}
		if got := record(t, 1); got != `{"element_id":"PeRECORD","file":{"fileId":"F0NEWREC0001"}}` {
			t.Errorf("new recording: %s", got)
		}
		if d := calls.get("files.delete"); len(d) != 0 {
			t.Errorf("deleted %v with nothing replaced", d)
		}

		s = base
		s.Recording, s.RecordingWas = "F0NEWREC0002", "F0NEWREC0001"
		if _, err := a.SaveProfileForm(ctx, s); err != nil {
			t.Fatal(err)
		}
		if got := record(t, 2); got != `{"element_id":"PeRECORD","file":{"fileId":"F0NEWREC0002"}}` {
			t.Errorf("replacing recording: %s", got)
		}
		deleted(t, "F0NEWREC0001")

		s = base
		s.Recording, s.RecordingWas = "", "F0NEWREC0002"
		if _, err := a.SaveProfileForm(ctx, s); err != nil {
			t.Fatal(err)
		}
		if got := record(t, 3); got != `{"element_id":"PeRECORD","file":null}` {
			t.Errorf("removed recording: %s", got)
		}
		deleted(t, "F0NEWREC0002")

		// the recording unchanged: a pronunciation edit leaves it be
		s = base
		s.Recording, s.RecordingWas = "F0SAMEREC001", "F0SAMEREC001"
		s.Pronunciation = "AY-duh"
		if _, err := a.SaveProfileForm(ctx, s); err != nil {
			t.Fatal(err)
		}
		if got := record(t, 4); got != `{"element_id":"PeRECORD","file":null}` { // the section's own (fakeslack serves fileId null)
			t.Errorf("unchanged recording rewritten: %s", got)
		}
		for _, d := range calls.get("files.delete") {
			if d.Get("file") == "F0SAMEREC001" {
				t.Error("an unchanged recording was deleted")
			}
		}
	})

	// A header write that fails deletes nothing: the profile still names the
	// recording the form would have replaced. The delete waits for the header
	// (Slack's handleSubmit starts it first, and a failed setSections left the
	// profile on a deleted file).
	t.Run("SaveProfileFormKeepsRecordingWhenHeaderFails", func(t *testing.T) {
		a, fs, calls := pwEnv(t)
		ctx := context.Background()
		ps, err := a.ProfileSections(ctx, fakeslack.SelfID)
		if err != nil {
			t.Fatal(err)
		}
		def := a.ProfileFormDefaults(fakeslack.SelfID)
		s := ProfileFormSave{UserID: fakeslack.SelfID, Defaults: def, Changes: map[string]string{}, Header: HeaderOf(ps),
			Title: def["title"], TitleWas: def["title"], Recording: "F0NEWREC0009", RecordingWas: "F0OLDREC0009"}
		fs.SetFault("users.profile.setSections", fakeslack.Fault{Error: "fatal_error"})
		if _, err := a.SaveProfileForm(ctx, s); err == nil {
			t.Fatal("the save went through a failed header write")
		}
		time.Sleep(300 * time.Millisecond)
		for _, d := range calls.get("files.delete") {
			if d.Get("file") == "F0OLDREC0009" {
				t.Error("deleted the recording the profile still names")
			}
		}
	})

	// A 1.5 MB PNG of 1500×1000 (the report's was a 1.3 MB PNG), a 1600×1200
	// JPEG and a 640×480 JPEG: users.preparePhoto gets the workspace token and
	// the file as an "image" part typed as Chromium types the file by its
	// name; the prepared image, on Slack's avatar CDN, loads with no cookie,
	// and its size (the fake fits the big ones into 1024 px) is what the crop
	// counts in, so Save's users.setPhoto crop is the largest centred square
	// of the prepared image and the photo is set.
	t.Run("PhotoRequestLikeSlack", func(t *testing.T) {
		big := photoNoisePNG(t, 1500, 1000)
		if len(big) < 1<<20 {
			t.Fatalf("the big PNG is only %d bytes", len(big))
		}
		for _, c := range []struct {
			name, typ string
			data      []byte
			w, h      int
		}{
			{"big photo.png", "image/png", big, 1500, 1000},
			{"camera.jpg", "image/jpeg", photoJPEG(t, 1600, 1200), 1600, 1200},
			{"small.jpeg", "image/jpeg", photoJPEG(t, 640, 480), 640, 480},
		} {
			t.Run(c.name, func(t *testing.T) {
				a, fs, calls := photoEnvOn(t, fakeslack.PhotoBaseCDN)
				ctx := context.Background()
				up, err := a.PreparePhoto(ctx, c.name, PhotoFileType(c.name), c.data)
				if err != nil {
					t.Fatalf("PreparePhoto: %v", err)
				}
				pp := calls.get("users.preparePhoto")
				if len(pp) != 1 || fs.CallCount("users.preparePhoto") != 1 {
					t.Fatalf("users.preparePhoto calls: %d recorded, %d made", len(pp), fs.CallCount("users.preparePhoto"))
				}
				f := pp[0]
				if f.Get("token") != fakeslack.TeamToken {
					t.Errorf("users.preparePhoto token %q, want the workspace's", f.Get("token"))
				}
				if got := f.Get(fakeslack.PhotoTypeKey); got != c.typ {
					t.Errorf("image part Content-Type %q, want %q (FormData types a File as Chromium typed it)", got, c.typ)
				}
				if got := f.Get(fakeslack.PhotoFilenameKey); got != c.name {
					t.Errorf("image part filename %q, want %q", got, c.name)
				}
				if got := f.Get(fakeslack.PhotoBytesKey); got != strconv.Itoa(len(c.data)) {
					t.Errorf("image part %s bytes, want %d", got, len(c.data))
				}
				for k := range f {
					if k != "token" && !strings.HasPrefix(k, "_fake_") {
						// Slack's body is the token, the image and apiCall's
						// _x_reason, _x_mode, _x_sonic and _x_app_name, which
						// Clack sends for no call
						t.Errorf("users.preparePhoto sent a %q field Clack doesn't send", k)
					}
				}
				loads := fs.PhotoLoads()
				if len(loads) != 1 || loads[0].Host != "avatars.slack-edge.com" || loads[0].Cookie || loads[0].URL != up.URL {
					t.Errorf("prepared image loads %+v, want %s once, with no cookie", loads, up.URL)
				}
				pw, ph := fakeslack.PreparedPhotoSize(c.w, c.h)
				if up.Width != pw || up.Height != ph {
					t.Errorf("crop pane image %d×%d, want the prepared image's %d×%d (not the file's %d×%d)", up.Width, up.Height, pw, ph, c.w, c.h)
				}
				crop := cropPaneSquare(up.Width, up.Height)
				if side := min(pw, ph); crop.Size != side || crop.X+crop.Size > pw || crop.Y+crop.Size > ph {
					t.Errorf("first square %+v isn't the prepared %d×%d image's largest", crop, pw, ph)
				}
				if err := a.SetPhoto(ctx, up.ID, crop); err != nil {
					t.Fatalf("SetPhoto %+v: %v", crop, err)
				}
				sp := calls.get("users.setPhoto")
				// Slack's also carries _x_reason "edit-profile-set-photo" and
				// _x_mode, which Clack sends for no call
				want := url.Values{"token": {fakeslack.TeamToken}, "id": {up.ID}, "crop_x": {strconv.Itoa(crop.X)},
					"crop_y": {strconv.Itoa(crop.Y)}, "crop_w": {strconv.Itoa(crop.Size)}}
				if len(sp) != 1 || sp[0].Encode() != want.Encode() {
					t.Fatalf("users.setPhoto %v, want %v", sp, want)
				}
				if !a.HasCustomPhoto(fakeslack.SelfID) {
					t.Error("no custom photo after users.setPhoto")
				}
			})
		}
	})

	// The prepared image loads as an <img> of it would, under Clack's rules
	// for credentials: the session cookie to Slack's file host only, none to
	// its avatar CDN, and a host of nobody's through Slack's image proxy,
	// never directly.
	t.Run("PhotoImageRoutingLikeSlack", func(t *testing.T) {
		for _, c := range []struct {
			base, host string
			cookie     bool
			proxied    bool
		}{
			{fakeslack.PhotoBaseCDN, "avatars.slack-edge.com", false, false},
			{fakeslack.PhotoBaseFiles, "files.slack.com", true, false},
			{fakeslack.PhotoBaseOther, "slack-imgs.com", false, true},
		} {
			t.Run(c.host, func(t *testing.T) {
				a, fs, _ := photoEnvOn(t, c.base)
				up, err := a.PreparePhoto(context.Background(), "me.png", "image/png", pwPNG(t, 600, 400))
				if err != nil {
					t.Fatalf("PreparePhoto: %v", err)
				}
				if !strings.HasPrefix(up.URL, c.base) || up.Width != 600 || up.Height != 400 || len(up.Image) == 0 {
					t.Fatalf("prepared %q %d×%d, %d bytes", up.URL, up.Width, up.Height, len(up.Image))
				}
				loads := fs.PhotoLoads()
				if len(loads) != 1 || loads[0].Host != c.host || loads[0].Cookie != c.cookie {
					t.Fatalf("loads %+v, want one on %s, cookie %v", loads, c.host, c.cookie)
				}
				if c.proxied && loads[0].URL != slack.ImageProxyBase+url.QueryEscape(up.URL) {
					t.Errorf("proxied as %q", loads[0].URL)
				}
			})
		}
	})

	// The prepared image's size is the one Chromium gives it, which the crop
	// counts in: a JPEG kept with its EXIF Orientation 6 (a quarter turn) is
	// 768×1024, not its stored 1024×768; a GIF is its logical screen, not its
	// first frame. Save's square is in that size, and Slack's server (here the
	// fake, which measures the same way) takes it.
	t.Run("PhotoSizeLikeChromium", func(t *testing.T) {
		for _, c := range []struct {
			name string
			data []byte
			w, h int
		}{
			{"turned.jpg", exif.WithOrientation(photoJPEG(t, 1024, 768), 6), 768, 1024},
			{"partial.gif", photoGIF(t, 400, 300, image.Rect(100, 75, 300, 225)), 400, 300},
		} {
			t.Run(c.name, func(t *testing.T) {
				a, _, calls := photoEnvOn(t, fakeslack.PhotoBaseCDN)
				ctx := context.Background()
				up, err := a.PreparePhoto(ctx, c.name, PhotoFileType(c.name), c.data)
				if err != nil {
					t.Fatalf("PreparePhoto: %v", err)
				}
				if up.Width != c.w || up.Height != c.h {
					t.Errorf("prepared image %d×%d, want %d×%d", up.Width, up.Height, c.w, c.h)
				}
				crop := cropPaneSquare(up.Width, up.Height)
				if err := a.SetPhoto(ctx, up.ID, crop); err != nil {
					t.Fatalf("SetPhoto %+v: %v", crop, err)
				}
				if want := cropPaneSquare(c.w, c.h); crop != want {
					t.Errorf("square %+v, want %+v", crop, want)
				}
				if len(calls.get("users.setPhoto")) != 1 {
					t.Error("users.setPhoto wasn't sent once")
				}
			})
		}
	})

	// users.preparePhoto's id may come back as a JSON number: Slack's client
	// hands it to FormData either way, so setPhoto gets its digits.
	t.Run("PhotoNumericIDLikeSlack", func(t *testing.T) {
		a, fs, _ := pwEnv(t)
		var setID string
		fs.SetHook(func(method string, f url.Values) (any, bool) {
			switch method {
			case "users.preparePhoto":
				return map[string]any{"ok": true, "id": 1234567890123, "url": fs.URL + "img/600x400/prepared-number.png"}, true
			case "users.setPhoto":
				setID = f.Get("id")
				return map[string]any{"ok": true}, true
			}
			return nil, false
		})
		ctx := context.Background()
		up, err := a.PreparePhoto(ctx, "me.png", "image/png", pwPNG(t, 600, 400))
		if err != nil || up.ID != "1234567890123" {
			t.Fatalf("PreparePhoto %q %v", up.ID, err)
		}
		if err := a.SetPhoto(ctx, up.ID, cropPaneSquare(up.Width, up.Height)); err != nil || setID != "1234567890123" {
			t.Fatalf("SetPhoto id %q %v", setID, err)
		}
	})

	// Slack's API queue (P8AB, 3GCR) tries a photo call up to 3 times: again
	// after a 503, a 504, a dropped connection or internal_error, and not after
	// a 500, another error code or ok:false ratelimited (the queue's dummy).
	// Each retry is logged with what failed; the last failure as before.
	t.Run("PhotoRetriesLikeSlack", func(t *testing.T) {
		old := slack.RetryUnit
		slack.RetryUnit = time.Millisecond // the schedule's 60 s are 60 ms here
		t.Cleanup(func() { slack.RetryUnit = old })
		for _, c := range []struct {
			what, method string
			fault        fakeslack.Fault
			calls        int
			ok           bool
		}{
			{"503 once", "users.setPhoto", fakeslack.Fault{Status: 503, Times: 1}, 2, true},
			{"504 once", "users.deletePhoto", fakeslack.Fault{Status: 504, Times: 1}, 2, true},
			{"internal_error once", "users.setPhoto", fakeslack.Fault{Error: "internal_error", Times: 1}, 2, true},
			{"hang-up once", "users.preparePhoto", fakeslack.Fault{HangUp: true, Times: 1}, 2, true},
			{"503 always", "users.setPhoto", fakeslack.Fault{Status: 503}, 3, false},
			{"500", "users.setPhoto", fakeslack.Fault{Status: 500}, 1, false},
			{"bad_image", "users.setPhoto", fakeslack.Fault{Error: "bad_image"}, 1, false},
			{"ratelimited", "users.setPhoto", fakeslack.Fault{Error: "ratelimited"}, 1, false},
		} {
			t.Run(c.what, func(t *testing.T) {
				a, fs, _ := pwEnv(t)
				logs := capturePhotoLog(t)
				ctx := context.Background()
				var id string
				if c.method != "users.preparePhoto" {
					up, err := a.PreparePhoto(ctx, "me.png", "image/png", pwPNG(t, 600, 400))
					if err != nil {
						t.Fatalf("PreparePhoto: %v", err)
					}
					id = up.ID
				}
				fs.SetFault(c.method, c.fault)
				before := fs.CallCount(c.method)
				var err error
				switch c.method {
				case "users.preparePhoto":
					_, err = a.PreparePhoto(ctx, "me.png", "image/png", pwPNG(t, 600, 400))
				case "users.setPhoto":
					err = a.SetPhoto(ctx, id, cropPaneSquare(600, 400))
				default:
					err = a.DeletePhoto(ctx)
				}
				if (err == nil) != c.ok {
					t.Fatalf("error %v, want ok %v\nlog:\n%s", err, c.ok, logs.String())
				}
				if n := int(fs.CallCount(c.method) - before); n != c.calls {
					t.Errorf("%s sent %d times, want %d\nlog:\n%s", c.method, n, c.calls, logs.String())
				}
				retries := strings.Count(logs.String(), "slack: "+c.method+": ")
				if c.method == "users.preparePhoto" {
					retries = c.calls - 1 // a dead pooled connection is sent again at once, without a wait or a line
				}
				if retries != c.calls-1 {
					t.Errorf("%d retry lines for %d calls:\n%s", retries, c.calls, logs.String())
				}
				if !c.ok && !strings.Contains(logs.String(), "profile photo: "+c.method+" failed: ") {
					t.Errorf("no failure line:\n%s", logs.String())
				}
			})
		}
	})

	// A failed photo call leaves a line in clack.log with the method, Slack's
	// error code and the HTTP status, or what failed before an answer, and
	// nothing it sent or got back: not the file's name, the prepared id or
	// url, or a token.
	t.Run("PhotoFailuresLogged", func(t *testing.T) {
		const name = "secret-selfie.png"
		ctx := context.Background()
		for _, c := range []struct {
			what   string
			method string
			fault  fakeslack.Fault
			setup  func(t *testing.T, a *App, fs *fakeslack.Server)
			want   string
		}{
			{what: "prepare error", method: "users.preparePhoto", fault: fakeslack.Fault{Error: "too_large"},
				want: "profile photo: users.preparePhoto failed: error=too_large http=200"},
			{what: "prepare 500", method: "users.preparePhoto", fault: fakeslack.Fault{Status: 500},
				want: "profile photo: users.preparePhoto failed: http=500"},
			{what: "prepare not JSON", setup: func(t *testing.T, a *App, fs *fakeslack.Server) {
				fs.SetHook(func(method string, f url.Values) (any, bool) {
					if method == "users.preparePhoto" {
						return []byte("<html>be right back</html>"), true
					}
					return nil, false
				})
			}, want: "profile photo: users.preparePhoto failed: unexpected answer"},
			{what: "prepared image 404", setup: func(t *testing.T, a *App, fs *fakeslack.Server) {
				fs.SetHook(func(method string, f url.Values) (any, bool) {
					if method == "users.preparePhoto" {
						return map[string]any{"ok": true, "id": "1000000000042", "url": fs.URL + "missing/prepared-1000000000042.png"}, true
					}
					return nil, false
				})
			}, want: "profile photo: users.preparePhoto's image failed: http=404"},
			{what: "prepared image is a Slack page", setup: func(t *testing.T, a *App, fs *fakeslack.Server) {
				fs.SetPhotoBase(fakeslack.PhotoBaseFiles)
				t.Cleanup(fs.RouteSlackHosts(a.C))
				a.C.Creds.Cookie = "xoxd-expired" // files.slack.com sends it to sign-in
			}, want: "profile photo: users.preparePhoto's image failed: answered with a Slack page, not a file"},
			{what: "prepared image redirects off Slack", setup: func(t *testing.T, a *App, fs *fakeslack.Server) {
				fs.SetPhotoBase(fakeslack.PhotoBaseFiles)
				t.Cleanup(fs.RouteSlackHosts(a.C))
				a.C.HTTP.Transport = redirectTo{from: ".png", to: "https://bucket.example.net/prepared.png", next: a.C.HTTP.Transport}
			}, want: "profile photo: users.preparePhoto's image failed: redirect off Slack refused"},
			{what: "set error", method: "users.setPhoto", fault: fakeslack.Fault{Error: "bad_image"},
				want: "profile photo: users.setPhoto failed: error=bad_image http=200"},
			{what: "set 500", method: "users.setPhoto", fault: fakeslack.Fault{Status: 500},
				want: "profile photo: users.setPhoto failed: http=500"},
			{what: "delete error", method: "users.deletePhoto", fault: fakeslack.Fault{Error: "read_only_profile_field"},
				want: "profile photo: users.deletePhoto failed: error=read_only_profile_field http=200"},
		} {
			t.Run(c.what, func(t *testing.T) {
				a, fs, _ := pwEnv(t)
				logs := capturePhotoLog(t)
				var id, purl string
				if c.method == "users.setPhoto" || c.method == "users.deletePhoto" {
					up, err := a.PreparePhoto(ctx, name, "image/png", pwPNG(t, 600, 400))
					if err != nil {
						t.Fatalf("PreparePhoto: %v", err)
					}
					id, purl = up.ID, up.URL
				}
				if c.setup != nil {
					c.setup(t, a, fs)
				}
				if c.method != "" {
					fs.SetFault(c.method, c.fault)
				}
				var err error
				switch c.method {
				case "users.setPhoto":
					err = a.SetPhoto(ctx, id, cropPaneSquare(600, 400))
				case "users.deletePhoto":
					err = a.DeletePhoto(ctx)
				default:
					_, err = a.PreparePhoto(ctx, name, "image/png", pwPNG(t, 600, 400))
					if err != ErrPhotoAPI {
						t.Errorf("PreparePhoto: %v, want ErrPhotoAPI (the Eek pane)", err)
					}
				}
				if err == nil {
					t.Fatal("no error")
				}
				got := logs.String()
				if !strings.Contains(got, c.want+"\n") {
					t.Fatalf("log has no %q:\n%s", c.want, got)
				}
				for _, leak := range []string{name, "secret-selfie", fakeslack.TeamToken, fakeslack.OrgToken, "prepared-", "missing/",
					"xoxd", "files-tmb", "bucket.example"} {
					if strings.Contains(got, leak) {
						t.Errorf("the log carries %q:\n%s", leak, got)
					}
				}
				if id != "" && strings.Contains(got, id) {
					t.Errorf("the log carries the prepared id:\n%s", got)
				}
				if purl != "" && strings.Contains(got, purl) {
					t.Errorf("the log carries the prepared url:\n%s", got)
				}
			})
		}
	})
}
