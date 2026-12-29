package imgcache

import (
	"bytes"
	"compress/lzw"
	"io"
	"math/rand"
	"testing"
)

// blockBytes is a blockReader as compress/lzw reads one.
type blockBytes struct{ blockReader }

func (b *blockBytes) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c, err := b.ReadByte()
	if err != nil {
		return 0, err
	}
	p[0] = c
	return 1, nil
}

// subBlocks is data as a GIF holds it, in sub-blocks of up to size bytes.
func subBlocks(data []byte, size int) []byte {
	var out []byte
	for len(data) > 0 {
		n := min(size, len(data))
		out = append(append(out, byte(n)), data[:n]...)
		data = data[n:]
	}
	return append(out, 0)
}

func lzwData(tb testing.TB, pix []byte, lit int) []byte {
	tb.Helper()
	var b bytes.Buffer
	w := lzw.NewWriter(&b, lzw.LSB, lit)
	if _, err := w.Write(pix); err != nil {
		tb.Fatal(err)
	}
	if err := w.Close(); err != nil {
		tb.Fatal(err)
	}
	return b.Bytes()
}

// lzwPixels is n indices of up to lit bits: runs, repeats and noise.
func lzwPixels(rnd *rand.Rand, n, lit int) []byte {
	p := make([]byte, 0, n+400)
	for len(p) < n {
		c := byte(rnd.Intn(1 << lit))
		switch rnd.Intn(4) {
		case 0:
			p = append(p, bytes.Repeat([]byte{c}, 1+rnd.Intn(300))...)
		case 1:
			if k := min(len(p), 1+rnd.Intn(200)); k > 0 {
				p = append(p, p[len(p)-k:]...)
			}
		default:
			for range 1 + rnd.Intn(40) {
				p = append(p, byte(rnd.Intn(1<<lit)))
			}
		}
	}
	return p[:n]
}

// gifLZW gives the rows compress/lzw gives, and ends at the same row: whole
// frames, ones cut short, with bytes changed, and noise.
func TestGIFLZW(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	z := new(gifLZW) // one for all, as a decoder has: nothing of a frame reaches the next
	whole, broken := 0, 0
	for i := range 4000 {
		lit := 2 + i%7
		w, h := 1+rnd.Intn(400), 1+rnd.Intn(60)
		data := lzwData(t, lzwPixels(rnd, w*h, lit), lit)
		kind := i % 4
		switch kind {
		case 1:
			data = data[:rnd.Intn(len(data)+1)]
		case 2:
			for range 1 + rnd.Intn(4) {
				data[rnd.Intn(len(data))] ^= byte(1 << rnd.Intn(8))
			}
		case 3:
			if i%8 == 3 {
				rnd.Read(data)
			}
		}
		b := append([]byte("before"), subBlocks(data, 1+rnd.Intn(255))...)
		off := len("before")
		switch rnd.Intn(6) {
		case 0: // the file ends inside a sub-block
			b = b[:off+rnd.Intn(len(b)-off+1)]
		case 1: // more follows the frame
			b = append(b, 7, 1, 2, 3, 4, 5, 6, 7, 0)
		}
		ref := lzw.NewReader(&blockBytes{blockReader{b: b, off: off}}, lzw.LSB, lit)
		z.reset(b, off, lit)
		want, got := make([]byte, w), make([]byte, w)
		for y := range h + 1 { // and one past the frame
			_, err := io.ReadFull(ref, want)
			ok := z.row(got)
			if ok != (err == nil) {
				t.Fatalf("case %d (lit %d, %d×%d, kind %d), row %d: read %v, compress/lzw %v", i, lit, w, h, kind, y, ok, err)
			}
			if !ok {
				if y < h {
					broken++
				} else {
					whole++
				}
				break
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("case %d (lit %d, %d×%d, kind %d), row %d differs", i, lit, w, h, kind, y)
			}
		}
	}
	if whole < 1000 || broken < 1000 {
		t.Errorf("%d whole frames and %d broken ones: the test shows little", whole, broken)
	}
}

func BenchmarkGIFLZW(b *testing.B) {
	const w, h, lit = 480, 270, 8
	data := subBlocks(lzwData(b, lzwPixels(rand.New(rand.NewSource(2)), w*h, lit), lit), 255)
	row := make([]byte, w)
	b.Run("gifLZW", func(b *testing.B) {
		z := new(gifLZW)
		for range b.N {
			z.reset(data, 0, lit)
			for range h {
				if !z.row(row) {
					b.Fatal("cut short")
				}
			}
		}
	})
	b.Run("compress-lzw", func(b *testing.B) {
		br := new(blockBytes)
		r := lzw.NewReader(br, lzw.LSB, lit).(*lzw.Reader)
		for range b.N {
			br.blockReader = blockReader{b: data}
			r.Reset(br, lzw.LSB, lit)
			for range h {
				if _, err := io.ReadFull(r, row); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
}
