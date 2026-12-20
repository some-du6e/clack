package inspect

import (
	"bytes"
	"compress/zlib"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"

	"golang.org/x/image/font"
	"rsc.io/qr"
)

// The report image's panel holds the whole report in a QR code: what
// Text says, zlib-compressed after QRMagic, in binary mode at level L.
// The rows beside it are cut to one line each, so a report with long
// rows (within, classes, ids, experiments, patches) is about half as tall
// as when they wrapped, and nothing is lost: decode it with
//
//	zbarimg --raw -q -Sbinary report.png | tail -c +6 | zlib-flate -uncompress
//
// (or Python's zlib.decompress on the bytes after the magic).

// QRMagic starts the code's bytes.
const QRMagic = "clk1:"

// qrQuiet is the code's quiet zone, modules on each side.
const qrQuiet = 4

// QRPayload is the bytes the code holds for lines.
func QRPayload(lines []Line) []byte {
	var b bytes.Buffer
	b.WriteString(QRMagic)
	w, _ := zlib.NewWriterLevel(&b, zlib.BestCompression)
	w.Write([]byte(linesText(lines)))
	w.Close()
	return b.Bytes()
}

// reportQR is the code for lines, nil when it can't hold them (it never
// fails for a real report: QR's largest holds 2953 bytes, compressed
// reports are about 1.2 KB).
func reportQR(lines []Line) *qr.Code {
	c, err := qr.Encode(string(QRPayload(lines)), qr.L)
	if err != nil {
		return nil
	}
	return c
}

// drawQR draws code at at, mod px per module, dark on white with its
// quiet zone.
func drawQR(dst *image.RGBA, at image.Point, code *qr.Code, mod int) {
	side := (code.Size + 2*qrQuiet) * mod
	draw.Draw(dst, image.Rectangle{Min: at, Max: at.Add(image.Pt(side, side))}, image.White, image.Point{}, draw.Src)
	ink := image.NewUniform(color.Black)
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				p := at.Add(image.Pt((x+qrQuiet)*mod, (y+qrQuiet)*mod))
				draw.Draw(dst, image.Rectangle{Min: p, Max: p.Add(image.Pt(mod, mod))}, ink, image.Point{}, draw.Src)
			}
		}
	}
}

// ellipsize is s cut to at most w px in face, "…" where it was cut.
func ellipsize(face font.Face, s string, w int) string {
	if font.MeasureString(face, s).Ceil() <= w {
		return s
	}
	rs := []rune(strings.TrimSpace(s))
	lo, hi := 0, len(rs)
	for lo < hi { // the most runes that fit with the ellipsis
		mid := (lo + hi + 1) / 2
		if font.MeasureString(face, string(rs[:mid])+"…").Ceil() <= w {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return strings.TrimRight(string(rs[:lo]), " ·<") + "…"
}

// qrModule is the code's module in px for the panel's u px per dp: big
// enough for a phone or zbarimg to read off a screenshot of the paste.
func qrModule(u float32) int { return max(int(math.Round(float64(2.5*u))), 3) }

