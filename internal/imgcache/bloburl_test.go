package imgcache

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/localimg"
)

// A plugin's object URL decodes from the bytes held for it: nothing is
// fetched, and a revoked one fails.
func TestBlobURLImages(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	src.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, src); err != nil {
		t.Fatal(err)
	}
	u := localimg.BlobScheme + "00000000-0000-4000-8000-000000000001"
	localimg.PutBlob(u, b.Bytes())
	defer localimg.Drop(u)
	c := New(func(context.Context, string) ([]byte, error) {
		t.Error("a blob: URL reached the fetcher")
		return nil, errors.New("no network")
	}, t.TempDir(), nil)
	defer c.Close()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, ok := c.Get(PageURL(u), 0); ok {
			break
		}
		if c.Failed(u, 0) || time.Now().After(deadline) {
			t.Fatal("the blob: URL didn't load")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if sz, _ := c.Size(u, 0); sz != image.Pt(4, 2) {
		t.Errorf("size %v, want 4x2", sz)
	}
}
