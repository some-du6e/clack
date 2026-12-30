package imgcache

import "encoding/binary"

// gifLZW reads a GIF frame's LZW data a row at a time. compress/lzw asks an
// interface for each byte and copies each run twice, and every frame of a
// playing GIF goes through it. This one takes the sub-blocks' bytes as they
// lie in the file, and knowing how long each code's run is, writes the run
// where it goes. It gives the bytes compress/lzw gives, up to the same end,
// for broken data too (TestGIFLZW).
type gifLZW struct {
	br    blockReader
	bits  uint64
	nbits uint

	lit              int
	width            uint
	clear, eof       uint16
	hi, overflow     uint16 // the code the next run adds, and the one that widens codes
	last             uint16 // the code before, lzwNone for none
	head             byte   // its run's first byte
	done             bool
	pend             []byte // what a run left for the next row (in run)
	suffix           [1 << lzwMaxWidth]byte
	prefix, runBytes [1 << lzwMaxWidth]uint16 // runBytes: a code's run, in bytes
	run              [1 << lzwMaxWidth]byte
}

const (
	lzwMaxWidth = 12
	lzwNone     = 0xffff
)

// reset starts on the data at off in b, of literal codes lit bits wide (2 to
// 8: the index takes no other).
func (z *gifLZW) reset(b []byte, off, lit int) {
	z.br = blockReader{b: b, off: off}
	z.bits, z.nbits, z.lit = 0, 0, lit
	z.clear = 1 << lit
	z.eof = z.clear + 1
	z.done, z.pend = false, nil
	z.restart()
}

// restart is a clear code: no runs yet.
func (z *gifLZW) restart() {
	z.width = uint(z.lit) + 1
	z.hi, z.overflow, z.last = z.eof, 1<<z.width, lzwNone
}

// next is the next code; false when the data ends first.
func (z *gifLZW) next() (uint16, bool) {
	if z.nbits < z.width {
		if r := &z.br; r.n >= 8 && r.off+8 <= len(r.b) {
			// whole bytes until 64 bits are in. The bits above nbits are the
			// next byte's first, and come again with it
			k := (64 - z.nbits) / 8
			z.bits |= binary.LittleEndian.Uint64(r.b[r.off:]) << z.nbits
			z.nbits += 8 * k
			r.off += int(k)
			r.n -= int(k)
		}
		for z.nbits < z.width {
			c, err := z.br.ReadByte()
			if err != nil {
				break
			}
			z.bits |= uint64(c) << z.nbits
			z.nbits += 8
		}
		if z.nbits < z.width {
			return 0, false
		}
	}
	code := uint16(z.bits & (1<<z.width - 1))
	z.bits >>= z.width
	z.nbits -= z.width
	return code, true
}

// row fills dst with the frame's next pixels; false when the data ends, or
// makes no sense, before it is full.
func (z *gifLZW) row(dst []byte) bool {
	n := copy(dst, z.pend)
	z.pend = z.pend[n:]
	dst = dst[n:]
	for len(dst) > 0 {
		if z.done {
			return false
		}
		code, ok := z.next()
		switch {
		case !ok || code == z.eof || code > z.hi:
			z.done = true
			return false
		case code == z.clear:
			z.restart()
			continue
		case code < z.clear:
			dst[0] = byte(code)
			z.head = byte(code)
			dst = dst[1:]
		default:
			c, n := code, 0
			again := code == z.hi && z.last != lzwNone // the run before and its first byte
			if again {
				c = z.last
				n = 1
			}
			if c < z.clear {
				n++
			} else {
				n += int(z.runBytes[c])
			}
			out := z.run[:n]
			if n <= len(dst) {
				out = dst[:n]
			}
			i := n - 1
			if again {
				out[i] = z.head
				i--
			}
			for ; c >= z.clear && i > 0; i-- {
				out[i] = z.suffix[c]
				c = z.prefix[c]
			}
			out[0] = byte(c)
			z.head = byte(c)
			if n <= len(dst) {
				dst = dst[n:]
			} else {
				m := copy(dst, out)
				z.pend, dst = out[m:], nil
			}
		}
		z.add(code)
	}
	return true
}

// add makes the run before code with code's first byte (head) a run of its
// own, and notes code.
func (z *gifLZW) add(code uint16) {
	if z.last != lzwNone {
		z.suffix[z.hi], z.prefix[z.hi] = z.head, z.last
		z.runBytes[z.hi] = 2
		if z.last >= z.clear {
			z.runBytes[z.hi] = z.runBytes[z.last] + 1
		}
	}
	z.last = code
	if z.hi++; z.hi < z.overflow {
		return
	}
	if z.width == lzwMaxWidth {
		z.last = lzwNone // full: as it is until a clear code
		z.hi--
		return
	}
	z.width++
	z.overflow = 1 << z.width
}
