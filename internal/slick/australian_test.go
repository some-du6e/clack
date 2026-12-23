package slick

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/taut"
)

// Australian: the message and its images go upside down, a custom emoji with
// an Australian version is swapped for it, and the composer gets its button.
func init() {
	enableWith["Australian"] = map[string]any{"active": true}
	before["Australian"] = func(h *harness) {
		h.api.set("emoji.list", map[string]any{"ok": true, "emoji": map[string]any{"probe_aussie": "https://emoji.invalid/probe.png"}})
	}
	checks["Australian"] = func(t *testing.T, h *harness) {
		eventually(t, 3*time.Second, "flipped text", func() bool {
			return strings.Contains(string(h.tt.TransformSendBlocks(h.ctx(), richText("hello"))), "oꞁꞁǝɥ")
		})

		// an edit keeps its text the right way up (Slick passes {edit: true})
		type editArgs struct {
			Blocks json.RawMessage `json:"blocks"`
		}
		var edited string
		if _, err := taut.Dispatch(h.ctx(), h.tt, "commitMessageEdit", editArgs{richText("hello")},
			func(ctx context.Context, a editArgs) (any, error) {
				edited = string(h.tt.TransformSendBlocks(ctx, a.Blocks))
				return nil, nil
			}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(edited, "hello") {
			t.Errorf("an edit was flipped: %s", edited)
		}

		emoji, err := json.Marshal([]any{map[string]any{"type": "rich_text", "elements": []any{
			map[string]any{"type": "rich_text_section", "elements": []any{map[string]any{"type": "emoji", "name": "probe"}}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, 3*time.Second, "the Australian emoji", func() bool {
			return strings.Contains(string(h.tt.TransformSendBlocks(h.ctx(), emoji)), "probe_aussie")
		})

		img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
		red, blue := color.NRGBA{R: 255, A: 255}, color.NRGBA{B: 255, A: 255}
		img.SetNRGBA(0, 0, red)
		img.SetNRGBA(1, 0, blue)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		type args struct {
			File taut.File `json:"file"`
		}
		var sent taut.File
		eventually(t, 3*time.Second, "a flipped upload", func() bool {
			_, err := taut.Dispatch(h.ctx(), h.tt, "addAndUploadPendingFile", args{taut.File{Name: "probe.png", Type: "image/png", Data: buf.Bytes()}},
				func(_ context.Context, a args) (any, error) { sent = a.File; return nil, nil })
			if err != nil {
				t.Fatal(err)
			}
			return !bytes.Equal(sent.Data, buf.Bytes())
		})
		got, err := png.Decode(bytes.NewReader(sent.Data))
		if err != nil {
			t.Fatal(err)
		}
		if c := color.NRGBAModel.Convert(got.At(0, 0)); c != blue || sent.Name != "probe.png" {
			t.Errorf("uploaded %q with %v on the left, want probe.png with blue", sent.Name, c)
		}

		tree, err := json.Marshal(h.render(1, "TextyButtonOverflow", map[string]any{}))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"slick-australian-button", "Stop sending upside down", "M1.3 11.2"} {
			if !strings.Contains(string(tree), want) {
				t.Errorf("the composer button's tree lacks %q: %s", want, tree)
			}
		}
	}
}
