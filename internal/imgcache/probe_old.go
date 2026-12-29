package imgcache

import (
	"compress/lzw"
	"io"
	"sync/atomic"
)

// ProbeOldGIF (a throwaway probe) unpacks and scales GIF frames as before.
var ProbeOldGIF atomic.Bool

func (r *blockReader) Read(p []byte) (int, error) {
	for i := range p {
		c, err := r.ReadByte()
		if err != nil {
			if i > 0 {
				return i, nil
			}
			return 0, err
		}
		p[i] = c
	}
	return len(p), nil
}

type probeLZW struct {
	br blockReader
	lz *lzw.Reader
}

func (o *probeLZW) reset(b []byte, off, lit int) {
	o.br = blockReader{b: b, off: off}
	if o.lz == nil {
		o.lz = lzw.NewReader(&o.br, lzw.LSB, lit).(*lzw.Reader)
		return
	}
	o.lz.Reset(&o.br, lzw.LSB, lit)
}

func (o *probeLZW) row(p []byte) bool { _, err := io.ReadFull(o.lz, p); return err == nil }
