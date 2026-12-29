package popups

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"log"
	"math/rand/v2"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/exif"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// The Edit profile modal and the section editor against Slack's
// EditProfileModal / EditProfileSectionForm (boot-shared eNqz, vIit; CDN
// build d3de3a487b1c) on internal/fakeslack, whose writes round-trip
// (fakeslack/profile.go). Synthetic only: nothing here talks to Slack.

// epEnv is pfEnv with the team's pronouns on and a display-name policy.
func epEnv(t *testing.T, dark bool) (*tzHost, *fakeslack.Server) {
	t.Helper()
	h, fs := pfEnv(t)
	fs.TeamPrefs = map[string]any{"display_pronouns": true, "username_policy": "Use the name people call you at the club."}
	if err := h.a.LoadTeamPrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.a.S.Lock()
	h.a.S.TeamName = "Fake Club"
	h.a.S.Unlock()
	h.th.SetDark(dark)
	return h, fs
}

// epFrame lays o out once at 1440×900 and runs posted results.
func epFrame(o Overlay) {
	ops := new(op.Ops)
	gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1440, 900)), Now: time.Now()}
	o.Layout(gtx)
	drain()
}

func epUntil(t *testing.T, o Overlay, what string, cond func() bool) {
	t.Helper()
	for dl := time.Now().Add(10 * time.Second); !cond(); {
		if time.Now().After(dl) {
			t.Fatalf("timed out waiting for %s", what)
		}
		epFrame(o)
		time.Sleep(5 * time.Millisecond)
	}
}

func epPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{R: uint8(255 * x / w), G: uint8(180 * y / h), B: 0xc0, A: 0xff})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestEditProfileEdit(t *testing.T) {
	t.Run("editProfileFormLikeSlack", testEditProfileFormLikeSlack)
	t.Run("editProfileHeaderFields", testEditProfileHeaderFields)
	t.Run("editProfileSectionLikeSlack", testEditProfileSectionLikeSlack)
	t.Run("editProfilePhotoLikeSlack", testEditProfilePhotoLikeSlack)
	t.Run("editProfileLocksLikeSlack", testEditProfileLocksLikeSlack)
	t.Run("editProfilePhotoCompTitles", testEditProfilePhotoCompTitles)
	t.Run("editProfileShots", testEditProfileShots)
}

func TestEditProfileEditRecording(t *testing.T) {
	t.Run("editProfileRecordsNameRecording", testEditProfileRecordsNameRecording)
	t.Run("editProfileNameRecordingLimitRemoveCancel", testEditProfileNameRecordingLimitRemoveCancel)
	t.Run("editProfileNameRecordingReplacesTheProfiles", testEditProfileNameRecordingReplacesTheProfiles)
	t.Run("editProfileNameRecordingMicError", testEditProfileNameRecordingMicError)
	t.Run("editProfileNameRecordingUploadFails", testEditProfileNameRecordingUploadFails)
	t.Run("editProfileNameRecordingPluginProps", testEditProfileNameRecordingPluginProps)
	t.Run("editProfileTabOrder", testEditProfileTabOrder)
	t.Run("editProfileNameRecordingSaveFailures", testEditProfileNameRecordingSaveFailures)
}

func TestEditProfileEditPhoto(t *testing.T) {
	t.Run("editProfilePhotoLargeLikeSlack", testEditProfilePhotoLargeLikeSlack)
	t.Run("editProfilePhotoSizeLikeChromium", testEditProfilePhotoSizeLikeChromium)
	t.Run("editProfilePhotoTypeLikeSlack", testEditProfilePhotoTypeLikeSlack)
	t.Run("editProfilePhotoWaitsPastRunsLimit", testEditProfilePhotoWaitsPastRunsLimit)
	t.Run("editProfilePhotoLoadingLikeSlack", testEditProfilePhotoLoadingLikeSlack)
	t.Run("editProfilePhotoRetriesLikeSlack", testEditProfilePhotoRetriesLikeSlack)
	t.Run("editProfilePhotoErrorsLogged", testEditProfilePhotoErrorsLogged)
}

// The form pane: BEl1's fields in order (Pronouns with display_pronouns,
// Name recording and Name pronunciation from the header section), the
// title unlocked once the header says so, validation on typing with
// Slack's messages, Save disabled on an error, then users.profile.set and
// the cache updated; Cancel closes without the speed bump, Escape with
// unsaved changes shows it and Escape again cancels it.
func testEditProfileFormLikeSlack(t *testing.T) {
	h, _ := epEnv(t, false)
	m := NewEditProfileModal(h, EditProfileOpts{Focus: "pronouns"})
	f := m.Form()
	epUntil(t, m, "the header section", func() bool { return !f.secsLoading })
	if got, want := f.Fields(), []string{"real_name", "display_name", "title", "pronouns", "name_recording", "name_pronunciation", "tz"}; !slices.Equal(got, want) {
		t.Fatalf("fields %v, want %v", got, want)
	}
	if f.byName["title"].disabled || f.byName["title"].ed.Text() != fakeslack.SelfTitle {
		t.Errorf("title disabled %v text %q", f.byName["title"].disabled, f.byName["title"].ed.Text())
	}
	if f.byName["display_name"].rules == "" {
		t.Error("the workspace's username_policy isn't under Display name")
	}
	if tz := f.byName["tz"]; tz.options[0].label != "Please select an option" || tz.value != "America/New_York" {
		t.Errorf("tz first %q value %q", tz.options[0].label, tz.value)
	}
	if f.dirty() {
		t.Fatal("dirty before any edit")
	}
	f.SetField("real_name", "")
	if got := f.FieldError("real_name"); got != "Unfortunately, you can’t leave this blank." || f.canSave() {
		t.Errorf("empty name: %q, can save %v", got, f.canSave())
	}
	f.SetField("real_name", "@ada")
	if got := f.FieldError("real_name"); !strings.HasPrefix(got, "Names can’t start with the @ sign") {
		t.Errorf("@ name: %q", got)
	}
	f.SetField("real_name", "Ada Fixture")
	f.SetField("display_name", "everyone")
	if got := f.FieldError("display_name"); got != "That name’s already being used by Slack." {
		t.Errorf("reserved display name: %q", got)
	}
	f.SetField("display_name", "ada")
	f.SetField("pronouns", "they/them")
	if !f.canSave() || !f.dirty() {
		t.Fatalf("can save %v dirty %v", f.canSave(), f.dirty())
	}
	// Escape: the speed bump, Escape again: back to the form
	m.Dismiss()
	if m.Dismissed() || !f.SpeedBump() {
		t.Fatalf("Escape with changes: dismissed %v bump %v", m.Dismissed(), f.SpeedBump())
	}
	epFrame(m)
	m.Dismiss()
	if m.Dismissed() || f.SpeedBump() {
		t.Fatalf("Escape on the bump: dismissed %v bump %v", m.Dismissed(), f.SpeedBump())
	}
	f.Save()
	epUntil(t, m, "the save", func() bool { return m.Dismissed() })
	u, _ := h.a.User(fakeslack.SelfID)
	if u.RealName != "Ada Fixture" || u.Pronouns != "they/them" || u.DisplayName != "ada" {
		t.Errorf("after save: %q %q %q", u.RealName, u.Pronouns, u.DisplayName)
	}

	// Cancel closes at once (handleCancel: closeModal({force: true}))
	m = NewEditProfileModal(h, EditProfileOpts{})
	epUntil(t, m, "the header section", func() bool { return !m.Form().secsLoading })
	m.Form().SetField("title", "Something else")
	m.Form().m.press(m.Form().m.o.Buttons[0])
	if !m.Dismissed() || m.Form().SpeedBump() {
		t.Errorf("Cancel: dismissed %v bump %v", m.Dismissed(), m.Form().SpeedBump())
	}
}

// A title and a pronunciation go to the header section first
// (setProfileHeaderFields), and the pane is refetched.
func testEditProfileHeaderFields(t *testing.T) {
	h, _ := epEnv(t, false)
	refetched := 0
	m := NewEditProfileModal(h, EditProfileOpts{Refetch: func() { refetched++ }})
	f := m.Form()
	epUntil(t, m, "the header section", func() bool { return !f.secsLoading })
	f.SetField("title", "Chief Fixture Officer")
	f.SetField("name_pronunciation", "AY-duh")
	f.Save()
	epUntil(t, m, "the save", func() bool { return m.Dismissed() })
	if refetched != 1 {
		t.Errorf("refetched %d times", refetched)
	}
	ps, err := h.a.ProfileSections(context.Background(), fakeslack.SelfID)
	if err != nil {
		t.Fatal(err)
	}
	hd := core.HeaderOf(ps)
	if hd.Pronunciation.Text != "AY-duh" || hd.Title.Text != "Chief Fixture Officer" {
		t.Errorf("header after save: %q %q", hd.Pronunciation.Text, hd.Title.Text)
	}
}

// The section editor: "Edit Contact information" with the email locked
// and the phone editable; the URL rule on a link; Save writes
// users.profile.setSections and refetches; Escape with changes shows the
// speed bump.
func testEditProfileSectionLikeSlack(t *testing.T) {
	h, _ := epEnv(t, false)
	ctx := context.Background()
	ps, err := h.a.ProfileSections(ctx, fakeslack.SelfID)
	if err != nil {
		t.Fatal(err)
	}
	contact, _ := ps.Section("CONTACT")
	refetched := 0
	s := NewEditSectionModal(h, contact, "", func() { refetched++ })
	epFrame(s)
	if s.Title() != "Edit Contact information" {
		t.Errorf("title %q", s.Title())
	}
	if got := s.Editable(); !slices.Equal(got, []string{"Email Address", "Phone"}) {
		t.Errorf("elements %v", got)
	}
	if !s.els[0].disabled || s.els[1].disabled {
		t.Errorf("email locked %v, phone locked %v", s.els[0].disabled, s.els[1].disabled)
	}
	s.Set("Phone", "+1 555 0100", "")
	m := s
	m.Dismiss()
	if s.Dismissed() || !s.SpeedBump() {
		t.Fatalf("Escape with changes: dismissed %v bump %v", s.Dismissed(), s.SpeedBump())
	}
	m.Dismiss() // Escape again cancels the bump
	s.Save()
	epUntil(t, s, "the save", func() bool { return s.Dismissed() })
	if refetched != 1 {
		t.Errorf("refetched %d", refetched)
	}
	ps, _ = h.a.ProfileSections(ctx, fakeslack.SelfID)
	contact, _ = ps.Section("CONTACT")
	if e := contact.Elements[1]; e.Text != "+1 555 0100" || e.IsMissing {
		t.Errorf("phone after save: %+v", e)
	}

	about, _ := ps.Section("ADDITIONAL_INFO")
	s = NewEditSectionModal(h, about, "", nil)
	epFrame(s)
	if got := s.Editable(); !slices.Equal(got, []string{"Start Date", "Website", "GitHub", "Favorite emoji"}) {
		t.Errorf("about me elements %v", got)
	}
	s.Set("GitHub", "me", "github.com/me")
	if got := s.Error("GitHub"); got != "This doesn’t seem like a proper link. Sorry!" || s.canSave() {
		t.Errorf("bad URL: %q, can save %v", got, s.canSave())
	}
	s.Set("GitHub", "me", "https://github.com/me")
	if !s.canSave() {
		t.Error("can't save a good URL")
	}
}

// The photo: Upload Photo's file goes through users.preparePhoto to the
// crop pane, whose first square is the largest centred one; Save sends it
// (users.setPhoto) and returns to the form, now with Remove Photo; the
// remove pane deletes it. A tiny image stops at "Try a larger image".
func testEditProfilePhotoLikeSlack(t *testing.T) {
	h, _ := epEnv(t, false)
	h.a.SetExperimentGroup(ExpProfilePhotoComp, "") // unassigned: "Uploading your photo…" (core's defaults hold the account's on)
	m := NewEditProfileModal(h, EditProfileOpts{})
	f := m.Form()
	if f.hasPhoto() {
		t.Fatal("custom photo before the upload")
	}
	m.UploadPhoto(core.UploadFile{Name: "me.png", Data: epPNG(t, 600, 400)})
	if m.Pane() != "uploadPane" || m.upl.title() != "Uploading your photo…" {
		t.Fatalf("pane %q title %q", m.Pane(), m.upl.title())
	}
	epUntil(t, m, "the crop pane", func() bool { return m.Pane() == "cropPane" })
	if c := m.crop.Crop(); c != (core.PhotoCrop{X: 100, Y: 0, Size: 400}) {
		t.Errorf("first square %+v", c)
	}
	m.crop.Save()
	epUntil(t, m, "back on the form", func() bool { return m.Pane() == "formPane" })
	if !f.hasPhoto() {
		t.Fatal("no custom photo after Save")
	}
	m.switchPane("removePane")
	m.rm.Remove()
	epUntil(t, m, "back on the form", func() bool { return m.Pane() == "formPane" })
	if f.hasPhoto() {
		t.Error("photo still custom after Yes, Remove Photo")
	}
	if m.Dismissed() {
		t.Error("the modal closed")
	}

	m.UploadPhoto(core.UploadFile{Name: "tiny.png", Data: epPNG(t, 20, 20)})
	epUntil(t, m, "the size error", func() bool { return m.upl.Status() == "error" })
	if m.upl.title() != "Try a larger image" || !strings.Contains(m.upl.ErrorText(), "36px tall by 36px wide") {
		t.Errorf("tiny: %q %q", m.upl.title(), m.upl.ErrorText())
	}
	m.UploadPhoto(core.UploadFile{Name: "notes.txt", Data: []byte("hello")})
	epUntil(t, m, "the type error", func() bool { return m.upl.Status() == "error" })
	if m.upl.title() != "Try another photo" || m.upl.ErrorText() != "Profile photos must be GIFs, JPGs or PNGs." {
		t.Errorf("text file: %q %q", m.upl.title(), m.upl.ErrorText())
	}
}

// The admin locks (eNqz mapStateToProps): without UPDATE_NAME Full name is
// locked ("Locked by an Admin"); without UPDATE_DISPLAY_NAME Display name
// is locked, says "Display names are automatically set by your
// organization." and loses the workspace's rules; without
// EDIT_PROFILE_PHOTO the photo's label gets the lock and Upload Photo and
// Remove Photo do nothing and take no focus. The title's spinner stays up
// until permissions/info answers.
func testEditProfileLocksLikeSlack(t *testing.T) {
	h, fs := epEnv(t, false)
	fs.Permissions = map[string][]string{"": {}}
	m := NewEditProfileModal(h, EditProfileOpts{})
	f := m.Form()
	if !f.grantsLoading {
		t.Error("no spinner while the grants load")
	}
	epUntil(t, m, "the grants", func() bool { return !f.grantsLoading && !f.secsLoading })
	if !f.Locked("real_name") || !f.Locked("display_name") || !f.PhotoLocked() {
		t.Fatalf("locked: name %v display %v photo %v", f.Locked("real_name"), f.Locked("display_name"), f.PhotoLocked())
	}
	if fd := f.byName["real_name"]; fd.disabledTip != "Locked by an Admin" {
		t.Errorf("Full name tip %q", fd.disabledTip)
	}
	if fd := f.byName["display_name"]; fd.disabledTip != "Display names are automatically set by your organization." || fd.rules != "" {
		t.Errorf("Display name tip %q rules %q", fd.disabledTip, fd.rules)
	}
	for _, tag := range f.stops() {
		if tag == &f.upload || tag == &f.remove || tag == &f.byName["real_name"].ed || tag == &f.byName["display_name"].ed {
			t.Errorf("a locked control takes the focus: %T", tag)
		}
	}
	f.upload.Click()
	epFrame(m)
	if m.Pane() != "formPane" {
		t.Errorf("Upload Photo while locked went to %q", m.Pane())
	}

	// a second open reads the cached answer: no spinner
	m2 := NewEditProfileModal(h, EditProfileOpts{})
	if m2.Form().grantsLoading || !m2.Form().PhotoLocked() {
		t.Errorf("second open: loading %v photo locked %v", m2.Form().grantsLoading, m2.Form().PhotoLocked())
	}

	// the fake's default grants: nothing locked, the rules back
	h2, _ := epEnv(t, false)
	m3 := NewEditProfileModal(h2, EditProfileOpts{})
	f3 := m3.Form()
	epUntil(t, m3, "the grants", func() bool { return !f3.grantsLoading })
	if f3.Locked("real_name") || f3.Locked("display_name") || f3.PhotoLocked() || f3.byName["display_name"].rules == "" {
		t.Errorf("default grants: name %v display %v photo %v rules %q", f3.Locked("real_name"), f3.Locked("display_name"), f3.PhotoLocked(), f3.byName["display_name"].rules)
	}
}

// profile_photo_comp: any group (eNqz tests getGroupForUser's string)
// titles the crop pane and the upload's spinner "Add a profile photo";
// unassigned, "Crop your photo" and "Uploading your photo…".
func testEditProfilePhotoCompTitles(t *testing.T) {
	h, _ := epEnv(t, false)
	for _, c := range []struct{ group, crop, upload string }{
		{"", "Crop your photo", "Uploading your photo…"},
		{"on", "Add a profile photo", "Add a profile photo"},
		{"off", "Add a profile photo", "Add a profile photo"},
	} {
		h.a.SetExperimentGroup(ExpProfilePhotoComp, c.group)
		m := NewEditProfileModal(h, EditProfileOpts{})
		m.UploadPhoto(core.UploadFile{Name: "me.png", Data: epPNG(t, 600, 400)})
		if got := m.upl.title(); got != c.upload {
			t.Errorf("group %q: upload title %q, want %q", c.group, got, c.upload)
		}
		epUntil(t, m, "the crop pane", func() bool { return m.Pane() == "cropPane" })
		if got := m.crop.m.o.TitleFunc(); got != c.crop {
			t.Errorf("group %q: crop title %q, want %q", c.group, got, c.crop)
		}
	}
}

// Screenshots, light and dark (PROFILE_SHOTS_DIR, own-profile.yml): the
// form with an error, the speed bump, the section editor, the crop pane,
// the remove pane and an upload error; no tofu in any of them.
func testEditProfileShots(t *testing.T) {
	dir := os.Getenv("PROFILE_SHOTS_DIR")
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		h, _ := epEnv(t, dark)
		m := NewEditProfileModal(h, EditProfileOpts{})
		f := m.Form()
		epUntil(t, m, "the header section", func() bool { return !f.secsLoading })
		f.SetField("display_name", "@ada")
		epShot(t, h, dir, "edit-profile-form-"+mode, m, func() *Modal { return m.m })
		f.bump = true
		epShot(t, h, dir, "edit-profile-speedbump-"+mode, m, func() *Modal { return m.m })
		f.bump = false

		m.UploadPhoto(core.UploadFile{Name: "me.png", Data: epPNG(t, 600, 400)})
		epUntil(t, m, "the crop pane", func() bool { return m.Pane() == "cropPane" })
		epShot(t, h, dir, "edit-profile-crop-"+mode, m, func() *Modal { return m.m })
		m.switchPane("removePane")
		epShot(t, h, dir, "edit-profile-remove-"+mode, m, func() *Modal { return m.m })
		m.UploadPhoto(core.UploadFile{Name: "tiny.png", Data: epPNG(t, 20, 20)})
		epUntil(t, m, "the size error", func() bool { return m.upl.Status() == "error" })
		epShot(t, h, dir, "edit-profile-upload-error-"+mode, m, func() *Modal { return m.m })

		// profile_photo_comp on (the account's group): "Add a profile photo"
		h.a.SetExperimentGroup(ExpProfilePhotoComp, "on")
		m.UploadPhoto(core.UploadFile{Name: "me.png", Data: epPNG(t, 600, 400)})
		epUntil(t, m, "the crop pane", func() bool { return m.Pane() == "cropPane" })
		epShot(t, h, dir, "edit-profile-crop-photo-comp-"+mode, m, func() *Modal { return m.m })
		h.a.ClearExperimentGroup(ExpProfilePhotoComp)

		// the admin locks: Full name, Display name and the photo
		hl, fsl := epEnv(t, dark)
		fsl.Permissions = map[string][]string{"": {}}
		ml := NewEditProfileModal(hl, EditProfileOpts{})
		epUntil(t, ml, "the grants", func() bool { return !ml.Form().grantsLoading && !ml.Form().secsLoading })
		epShot(t, hl, dir, "edit-profile-locked-"+mode, ml, func() *Modal { return ml.m })

		ps, err := h.a.ProfileSections(context.Background(), fakeslack.SelfID)
		if err != nil {
			t.Fatal(err)
		}
		about, _ := ps.Section("ADDITIONAL_INFO")
		s := NewEditSectionModal(h, about, "", nil)
		s.Set("GitHub", "me", "github.com/me")
		epShot(t, h, dir, "edit-profile-section-"+mode, s, func() *Modal { return s.m })
	}
}

const epShotScale = 2

// epShot lays o out at 1100×1000 dp (scale 2) until it settles, checks
// the frame for tofu and saves the card (with 8dp around it) as name.png.
func epShot(t *testing.T, h *tzHost, dir, name string, o Overlay, m func() *Modal) {
	t.Helper()
	win := image.Pt(1100*epShotScale, 1000*epShotScale)
	var ops op.Ops
	frame := func() {
		ops.Reset()
		bg := colorsOf(h.th).Bg
		if h.th.Dark {
			bg = rgb(0x1a1d21)
		}
		paint.Fill(&ops, bg)
		gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: epShotScale, PxPerSp: epShotScale}, Constraints: layout.Exact(win)}
		o.Layout(gtx)
	}
	for i := 0; i < 6; i++ {
		frame()
		Pump()
		time.Sleep(20 * time.Millisecond)
	}
	stop := theme.StartTofuScan()
	frame()
	if st := stop(); st.Notdef > 0 {
		t.Errorf("%s: %d .notdef glyphs", name, st.Notdef)
	}
	img := pixeltest.Render(t, win.X, win.Y, &ops)
	epSaveShot(t, dir, name, stCrop(img, m().rect.Inset(-8*epShotScale)))
}

// The profile photo through the Edit profile modal as Slack's client takes
// it (eNqz EditProfileUploadPane and EditProfileCropPane, web client build
// 2c0d02ca130f), against fakeslack's users.preparePhoto and
// users.setPhoto, which check the request and answer with a prepared image
// of their own (kept as uploaded when it fits in 1024×1024, fitted into it
// as a PNG otherwise; fakeslack/photo.go), on Slack's avatar CDN when the
// test routes it to the fake. Synthetic only: nothing here talks to Slack.

// epNoisePNG is a w×h PNG that doesn't compress well (one channel is
// noise), like a photo: about a byte a pixel.
func epNoisePNG(t *testing.T, w, h int) []byte {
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

// epJPEG is a w×h baseline JPEG.
func epJPEG(t *testing.T, w, h int) []byte {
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

// epHalvesJPEG is a w×h JPEG whose left half is red and right half blue.
func epHalvesJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{R: 0xff, A: 0xff}
			if x >= w/2 {
				c = color.RGBA{B: 0xff, A: 0xff}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// epGIF is a GIF with a sw×sh logical screen and one orange frame covering
// only fr.
func epGIF(t *testing.T, sw, sh int, fr image.Rectangle) []byte {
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

// epSquare is the crop pane's first square on an image of w×h, as Save
// sends it.
func epSquare(w, h int) core.PhotoCrop {
	dw, dh := core.PhotoDisplaySize(float64(w), float64(h), core.PhotoCropMaxSize)
	x, y, side := core.DefaultPhotoCrop(dw, dh)
	return core.CropFromDisplay(x, y, side, w, h)
}

// epPhotoEnv is epEnv with the prepared images on Slack's avatar CDN, the
// client's and the credential-less fetches routed to the fake.
func epPhotoEnv(t *testing.T) (*tzHost, *fakeslack.Server) {
	t.Helper()
	h, fs := epEnv(t, false)
	fs.SetPhotoBase(fakeslack.PhotoBaseCDN)
	t.Cleanup(fs.RouteSlackHosts(h.a.C))
	return h, fs
}

// epToCrop uploads f and waits for the crop pane.
func epToCrop(t *testing.T, m *EditProfileModal, f core.UploadFile) {
	t.Helper()
	m.UploadPhoto(f)
	epUntil(t, m, "the crop pane", func() bool { return m.Pane() == "cropPane" || m.upl.Status() == "error" })
	if m.Pane() != "cropPane" {
		t.Fatalf("the upload stopped at %q: %q", m.upl.title(), m.upl.ErrorText())
	}
}

// epSave presses Save and waits for the form (or the alert).
func epSave(t *testing.T, m *EditProfileModal) {
	t.Helper()
	m.crop.Save()
	epUntil(t, m, "back on the form", func() bool { return m.Pane() == "formPane" || m.crop.Failed() })
	if m.crop.Failed() {
		t.Fatal("Save showed Sorry! Something went wrong. Please try again.")
	}
}

// Upload Photo with a 1.5 MB PNG of 1500×1000 (the report's was a 1.3 MB
// PNG) and a 1600×1200 JPEG: the crop pane shows the image
// users.preparePhoto answered with (the fake fits big ones into 1024 px;
// served from Slack's avatar CDN), its first square is that image's
// largest centred one, and Save sets the photo and goes back to the form.
func testEditProfilePhotoLargeLikeSlack(t *testing.T) {
	big := epNoisePNG(t, 1500, 1000)
	if len(big) < 1<<20 {
		t.Fatalf("the big PNG is only %d bytes", len(big))
	}
	for _, c := range []struct {
		name string
		data []byte
		w, h int
	}{
		{"big photo.png", big, 1500, 1000},
		{"camera.jpg", epJPEG(t, 1600, 1200), 1600, 1200},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, fs := epPhotoEnv(t)
			m := NewEditProfileModal(h, EditProfileOpts{})
			f := m.Form()
			epToCrop(t, m, core.UploadFile{Name: c.name, Data: c.data})
			pw, ph := fakeslack.PreparedPhotoSize(c.w, c.h)
			if m.crop.up.Width != pw || m.crop.up.Height != ph {
				t.Errorf("crop pane image %d×%d, want the prepared image's %d×%d (not the file's %d×%d)", m.crop.up.Width, m.crop.up.Height, pw, ph, c.w, c.h)
			}
			if dw, dh := core.PhotoDisplaySize(float64(pw), float64(ph), core.PhotoCropMaxSize); m.crop.dw != dw || m.crop.dh != dh {
				t.Errorf("crop pane shows %v×%v, want the prepared image fitted into 460: %v×%v", m.crop.dw, m.crop.dh, dw, dh)
			}
			crop := m.crop.Crop()
			if crop.Size != min(pw, ph) || crop.X+crop.Size > pw || crop.Y+crop.Size > ph {
				t.Errorf("first square %+v isn't the prepared %d×%d image's largest", crop, pw, ph)
			}
			if loads := fs.PhotoLoads(); len(loads) != 1 || loads[0].Host != "avatars.slack-edge.com" || loads[0].Cookie {
				t.Errorf("prepared image loads %+v", loads)
			}
			epSave(t, m)
			if !f.hasPhoto() {
				t.Fatal("no custom photo after Save")
			}
		})
	}
}

// The crop pane measures and shows the prepared image as Chromium's <img>
// has it: a JPEG with EXIF Orientation 6 stored 1024×768 is 768×1024, a
// GIF is its logical screen; Save's square is in that size, and the
// photo is set.
func testEditProfilePhotoSizeLikeChromium(t *testing.T) {
	for _, c := range []struct {
		name string
		data []byte
		w, h int
	}{
		{"turned.jpg", exif.WithOrientation(epJPEG(t, 1024, 768), 6), 768, 1024},
		{"partial.gif", epGIF(t, 400, 300, image.Rect(100, 75, 300, 225)), 400, 300},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _ := epPhotoEnv(t)
			m := NewEditProfileModal(h, EditProfileOpts{})
			epToCrop(t, m, core.UploadFile{Name: c.name, Data: c.data})
			if m.crop.up.Width != c.w || m.crop.up.Height != c.h {
				t.Errorf("crop pane image %d×%d, want %d×%d", m.crop.up.Width, m.crop.up.Height, c.w, c.h)
			}
			if got, want := m.crop.Crop(), epSquare(c.w, c.h); got != want {
				t.Errorf("first square %+v, want %+v", got, want)
			}
			epSave(t, m)
		})
	}
}

// cropImage turns a JPEG by its EXIF Orientation and draws a GIF's first
// frame on its logical screen, at its offset: what the crop pane shows.
func TestCropImageLikeChromium(t *testing.T) {
	ctx := context.Background()
	// stored 64×32, left half red: a quarter turn clockwise shows it 32×64
	// with the red half on top
	disp, size, err := cropImage(ctx, exif.WithOrientation(epHalvesJPEG(t, 64, 32), 6))
	if err != nil {
		t.Fatal(err)
	}
	if size != image.Pt(32, 64) || disp.Bounds().Size() != image.Pt(32, 64) {
		t.Fatalf("turned JPEG: size %v, shown %v", size, disp.Bounds().Size())
	}
	if c := disp.RGBAAt(16, 8); c.R < 0xc0 || c.B > 0x40 {
		t.Errorf("turned JPEG's top is %v, want red", c)
	}
	if c := disp.RGBAAt(16, 56); c.B < 0xc0 || c.R > 0x40 {
		t.Errorf("turned JPEG's bottom is %v, want blue", c)
	}
	disp, size, err = cropImage(ctx, epGIF(t, 40, 30, image.Rect(10, 10, 30, 20)))
	if err != nil {
		t.Fatal(err)
	}
	if size != image.Pt(40, 30) || disp.Bounds().Size() != image.Pt(40, 30) {
		t.Fatalf("GIF: size %v, shown %v", size, disp.Bounds().Size())
	}
	if c := disp.RGBAAt(4, 4); c.A != 0 {
		t.Errorf("GIF screen outside the frame is %v, want transparent", c)
	}
	if c := disp.RGBAAt(20, 15); c.R != 0xff || c.G != 0x80 || c.A != 0xff {
		t.Errorf("GIF frame at its offset is %v, want orange", c)
	}
}

// processUpload checks the File's type, which Chromium takes from its
// name's extension, before it loads it; and that type is the part's
// Content-Type. A PNG named photo.webp or a JPEG named x.heic is "Try
// another photo" with nothing sent; a PNG named photo.jpg goes up as
// image/jpeg; a WebP named saved.png goes up as image/png (the fake, like a
// server that takes GIF, PNG and JPEG only, answers it bad_image: Eek).
func testEditProfilePhotoTypeLikeSlack(t *testing.T) {
	webp, err := os.ReadFile("../../imgcache/testdata/blue-purple-pink.lossy.webp")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		data  []byte
		sent  string // the part's Content-Type, "" for nothing sent
		title string // the upload pane's, "" for the crop pane
	}{
		{"photo.webp", epPNG(t, 600, 400), "", "Try another photo"},
		{"x.heic", epJPEG(t, 600, 400), "", "Try another photo"},
		{"photo.jpg", epPNG(t, 600, 400), "image/jpeg", ""},
		{"saved.png", webp, "image/png", "Eek"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, fs := epEnv(t, false)
			var mu sync.Mutex
			var sent []string
			fs.SetHook(func(method string, f url.Values) (any, bool) {
				if method == "users.preparePhoto" {
					mu.Lock()
					sent = append(sent, f.Get(fakeslack.PhotoTypeKey))
					mu.Unlock()
				}
				return nil, false
			})
			m := NewEditProfileModal(h, EditProfileOpts{})
			m.UploadPhoto(core.UploadFile{Name: c.name, Data: c.data})
			epUntil(t, m, "the upload's end", func() bool { return m.Pane() == "cropPane" || m.upl.Status() == "error" })
			if c.title == "" && m.Pane() != "cropPane" || c.title != "" && (m.Pane() == "cropPane" || m.upl.title() != c.title) {
				t.Errorf("pane %q, title %q, want %q", m.Pane(), m.upl.title(), c.title)
			}
			mu.Lock()
			defer mu.Unlock()
			if c.sent == "" && len(sent) != 0 || c.sent != "" && (len(sent) != 1 || sent[0] != c.sent) {
				t.Errorf("sent %q, want %q", sent, c.sent)
			}
		})
	}
}

// The photo calls aren't held to run's limit: with it shortened to 200 ms,
// an upload and a Save that each take 600 ms still reach the crop pane and
// the form.
func testEditProfilePhotoWaitsPastRunsLimit(t *testing.T) {
	h, fs := epEnv(t, false)
	m := NewEditProfileModal(h, EditProfileOpts{})
	f := m.Form()
	epUntil(t, m, "the form's loads", func() bool { return !f.grantsLoading && !f.secsLoading })
	old := asyncTimeout
	asyncTimeout = 200 * time.Millisecond
	t.Cleanup(func() { asyncTimeout = old })
	fs.SetFault("users.preparePhoto", fakeslack.Fault{Delay: 600 * time.Millisecond})
	epToCrop(t, m, core.UploadFile{Name: "me.png", Data: epPNG(t, 600, 400)})
	fs.SetFault("users.preparePhoto", fakeslack.Fault{})
	fs.SetFault("users.setPhoto", fakeslack.Fault{Delay: 600 * time.Millisecond})
	epSave(t, m)
	if !f.hasPhoto() {
		t.Error("no custom photo after Save")
	}
}

// While its call runs, Save, and then Yes, Remove Photo, is Slack's
// LoadingButton loading: not pressable, and its label out of the flow, so
// the button is its 80px min-width around the spinner.
func testEditProfilePhotoLoadingLikeSlack(t *testing.T) {
	h, fs := epEnv(t, false)
	m := NewEditProfileModal(h, EditProfileOpts{})
	epToCrop(t, m, core.UploadFile{Name: "me.png", Data: epPNG(t, 600, 400)})
	save := m.crop.m.o.Buttons[1]
	epFrame(m)
	if save.loading() || !save.enabled() {
		t.Fatal("Save loading before it's pressed")
	}
	fs.SetFault("users.setPhoto", fakeslack.Fault{Delay: time.Second})
	m.crop.Save()
	epFrame(m)
	if !save.loading() || save.enabled() {
		t.Error("Save isn't loading while users.setPhoto runs")
	}
	if w := save.Rect().Dx(); w != 80 {
		t.Errorf("loading Save is %dpx wide, want 80", w)
	}
	epUntil(t, m, "back on the form", func() bool { return m.Pane() == "formPane" })

	m.switchPane("removePane")
	yes := m.rm.m.o.Buttons[1]
	epFrame(m)
	w0 := yes.Rect().Dx()
	fs.SetFault("users.deletePhoto", fakeslack.Fault{Delay: time.Second})
	m.rm.Remove()
	epFrame(m)
	if !yes.loading() || yes.enabled() {
		t.Error("Yes, Remove Photo isn't loading while users.deletePhoto runs")
	}
	if w := yes.Rect().Dx(); w != 80 || w0 <= 80 {
		t.Errorf("Yes, Remove Photo is %dpx wide, %dpx loading; want wider than 80, then 80", w0, w)
	}
	epUntil(t, m, "back on the form", func() bool { return m.Pane() == "formPane" })
	epFrame(m)
	if yes.loading() {
		t.Error("still loading after the call")
	}
}

// Slack's API queue tries the photo calls again: an upload whose
// connection is dropped and a Save answered 503 once both go through.
func testEditProfilePhotoRetriesLikeSlack(t *testing.T) {
	old := slack.RetryUnit
	slack.RetryUnit = time.Millisecond
	t.Cleanup(func() { slack.RetryUnit = old })
	h, fs := epEnv(t, false)
	m := NewEditProfileModal(h, EditProfileOpts{})
	fs.SetFault("users.preparePhoto", fakeslack.Fault{HangUp: true, Times: 1})
	p0 := fs.CallCount("users.preparePhoto")
	epToCrop(t, m, core.UploadFile{Name: "me.png", Data: epPNG(t, 600, 400)})
	if n := fs.CallCount("users.preparePhoto") - p0; n != 2 {
		t.Errorf("users.preparePhoto sent %d times, want 2", n)
	}
	fs.SetFault("users.setPhoto", fakeslack.Fault{Status: 503, Times: 1})
	s0 := fs.CallCount("users.setPhoto")
	epSave(t, m)
	if n := fs.CallCount("users.setPhoto") - s0; n != 2 {
		t.Errorf("users.setPhoto sent %d times, want 2", n)
	}
}

// epLog is the standard logger's output (clack.log) while a test runs.
type epLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *epLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *epLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Save failing keeps the crop pane with Slack's alert ("Sorry! Something
// went wrong. Please try again.") and logs the method, Slack's error code
// and the HTTP status; pressing Save again sends it again (Slack's client
// sends every press: here past a backoff of a minute) and, the fault
// gone, sets the photo. Yes, Remove Photo does the same. An upload
// failing shows the Eek pane and is logged too. No line carries the
// file's name.
func testEditProfilePhotoErrorsLogged(t *testing.T) {
	const name = "private-name.png"
	logs := &epLog{}
	prev := log.Writer()
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(prev) })
	oldBase, oldMax := slack.BackoffBase, slack.BackoffMax
	slack.BackoffBase, slack.BackoffMax = time.Minute, time.Minute
	t.Cleanup(func() { slack.BackoffBase, slack.BackoffMax = oldBase, oldMax })

	h, fs := epEnv(t, false)
	m := NewEditProfileModal(h, EditProfileOpts{})
	epToCrop(t, m, core.UploadFile{Name: name, Data: epPNG(t, 600, 400)})
	fs.SetFault("users.setPhoto", fakeslack.Fault{Error: "bad_image"})
	s0 := fs.CallCount("users.setPhoto")
	m.crop.Save()
	epUntil(t, m, "the error alert", func() bool { return m.crop.Failed() })
	if m.Pane() != "cropPane" {
		t.Fatalf("pane %q after a failed Save", m.Pane())
	}
	if want := "profile photo: users.setPhoto failed: error=bad_image http=200\n"; !strings.Contains(logs.String(), want) {
		t.Fatalf("log has no %q:\n%s", want, logs.String())
	}
	fs.SetFault("users.setPhoto", fakeslack.Fault{})
	epSave(t, m)
	if n := fs.CallCount("users.setPhoto") - s0; n != 2 {
		t.Errorf("users.setPhoto sent %d times for two Saves, want 2", n)
	}

	m.switchPane("removePane")
	fs.SetFault("users.deletePhoto", fakeslack.Fault{Error: "read_only_profile_field"})
	d0 := fs.CallCount("users.deletePhoto")
	m.rm.Remove()
	epUntil(t, m, "the remove pane's alert", func() bool { return m.rm.failed })
	if want := "profile photo: users.deletePhoto failed: error=read_only_profile_field http=200\n"; !strings.Contains(logs.String(), want) {
		t.Fatalf("log has no %q:\n%s", want, logs.String())
	}
	fs.SetFault("users.deletePhoto", fakeslack.Fault{})
	m.rm.Remove()
	epUntil(t, m, "back on the form", func() bool { return m.Pane() == "formPane" })
	if n := fs.CallCount("users.deletePhoto") - d0; n != 2 {
		t.Errorf("users.deletePhoto sent %d times for two presses, want 2", n)
	}

	fs.SetFault("users.preparePhoto", fakeslack.Fault{Status: 500})
	m.UploadPhoto(core.UploadFile{Name: name, Data: epPNG(t, 600, 400)})
	epUntil(t, m, "the upload error", func() bool { return m.upl.Status() == "error" })
	if m.upl.title() != "Eek" || m.upl.ErrorText() != "Sorry! Something went wrong. Please try again." {
		t.Errorf("upload error pane %q %q", m.upl.title(), m.upl.ErrorText())
	}
	if want := "profile photo: users.preparePhoto failed: http=500\n"; !strings.Contains(logs.String(), want) {
		t.Fatalf("log has no %q:\n%s", want, logs.String())
	}
	if got := logs.String(); strings.Contains(got, "private-name") || strings.Contains(got, fakeslack.TeamToken) {
		t.Errorf("the log carries the file's name or the token:\n%s", got)
	}
}
