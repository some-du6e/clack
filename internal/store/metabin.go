package store

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/some-du6e/clack/internal/slack"
)

// meta.bin is a fast-read sidecar for meta.json: it stores the base metadata
// as JSON (small) and emoji_packed as raw length-prefixed UTF-8 bytes (zero
// JSON escaping/scanning/unescaping on the 6+ MB custom emoji map). Its header
// records meta.json's size and mtime so any external edit to meta.json
// transparently falls back to reading meta.json.

const (
	metaBinFile  = "meta.bin"
	metaBinMagic = "CLAKMB01"
	metaBinHdr   = 8 + 8 + 8 // magic + meta.json size + meta.json mtime
)

func writeMetaBin(dir string, d *diskCache, users []*slack.User) {
	fi, err := os.Stat(filepath.Join(dir, "meta.json"))
	if err != nil {
		return
	}
	var baseBuf bytes.Buffer
	baseCopy := *d
	baseCopy.Emoji = nil
	baseCopy.EmojiPacked = ""
	baseCopy.EmojiAt = 0
	baseCopy.Usergroups = nil
	if err := writeDiskCache(&baseBuf, &baseCopy, users); err != nil {
		return
	}
	var ugBytes []byte
	if len(d.Usergroups) > 0 {
		ugBytes, err = json.Marshal(d.Usergroups)
		if err != nil {
			return
		}
	}
	_ = writeAtomicStream(dir, metaBinFile, func(w io.Writer) error {
		bw := bufio.NewWriterSize(w, 64<<10)
		var hdr [metaBinHdr]byte
		copy(hdr[0:8], metaBinMagic)
		binary.LittleEndian.PutUint64(hdr[8:16], uint64(fi.Size()))
		binary.LittleEndian.PutUint64(hdr[16:24], uint64(fi.ModTime().UnixNano()))
		if _, err := bw.Write(hdr[:]); err != nil {
			return err
		}
		var u32 [4]byte
		binary.LittleEndian.PutUint32(u32[:], uint32(baseBuf.Len()))
		if _, err := bw.Write(u32[:]); err != nil {
			return err
		}
		if _, err := bw.Write(baseBuf.Bytes()); err != nil {
			return err
		}
		var i64 [8]byte
		binary.LittleEndian.PutUint64(i64[:], uint64(d.EmojiAt))
		if _, err := bw.Write(i64[:]); err != nil {
			return err
		}
		binary.LittleEndian.PutUint32(u32[:], uint32(len(d.EmojiPacked)))
		if _, err := bw.Write(u32[:]); err != nil {
			return err
		}
		if _, err := bw.WriteString(d.EmojiPacked); err != nil {
			return err
		}
		binary.LittleEndian.PutUint32(u32[:], uint32(len(ugBytes)))
		if _, err := bw.Write(u32[:]); err != nil {
			return err
		}
		if _, err := bw.Write(ugBytes); err != nil {
			return err
		}
		return bw.Flush()
	})
}

type metaBinReader struct {
	f *os.File
	r *bufio.Reader
}

func openMetaBin(dir string) (*metaBinReader, bool) {
	fi, err := os.Stat(filepath.Join(dir, "meta.json"))
	if err != nil {
		return nil, false
	}
	f, err := os.Open(filepath.Join(dir, metaBinFile))
	if err != nil {
		return nil, false
	}
	r := bufio.NewReaderSize(f, 64<<10)
	var hdr [metaBinHdr]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		f.Close()
		return nil, false
	}
	if string(hdr[0:8]) != metaBinMagic ||
		int64(binary.LittleEndian.Uint64(hdr[8:16])) != fi.Size() ||
		int64(binary.LittleEndian.Uint64(hdr[16:24])) != fi.ModTime().UnixNano() {
		f.Close()
		return nil, false
	}
	return &metaBinReader{f: f, r: r}, true
}

func (m *metaBinReader) readBase(d *diskCache, user func(*slack.User)) error {
	var u32 [4]byte
	if _, err := io.ReadFull(m.r, u32[:]); err != nil {
		return err
	}
	n := binary.LittleEndian.Uint32(u32[:])
	if n > 128<<20 {
		return errors.New("meta.bin: base too large")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(m.r, buf); err != nil {
		return err
	}
	return readDiskCache(bytes.NewReader(buf), d, user)
}

func (m *metaBinReader) readRest(d *diskCache) error {
	var i64 [8]byte
	if _, err := io.ReadFull(m.r, i64[:]); err != nil {
		return err
	}
	d.EmojiAt = int64(binary.LittleEndian.Uint64(i64[:]))

	var u32 [4]byte
	if _, err := io.ReadFull(m.r, u32[:]); err != nil {
		return err
	}
	en := binary.LittleEndian.Uint32(u32[:])
	if en > 128<<20 {
		return errors.New("meta.bin: emoji too large")
	}
	if en > 0 {
		ebuf := make([]byte, en)
		if _, err := io.ReadFull(m.r, ebuf); err != nil {
			return err
		}
		d.EmojiPacked = unsafe.String(unsafe.SliceData(ebuf), len(ebuf))
	}

	if _, err := io.ReadFull(m.r, u32[:]); err != nil {
		return err
	}
	un := binary.LittleEndian.Uint32(u32[:])
	if un > 64<<20 {
		return errors.New("meta.bin: usergroups too large")
	}
	if un > 0 {
		ubuf := make([]byte, un)
		if _, err := io.ReadFull(m.r, ubuf); err != nil {
			return err
		}
		if err := json.Unmarshal(ubuf, &d.Usergroups); err != nil {
			return err
		}
	}
	return nil
}

func (m *metaBinReader) close() { _ = m.f.Close() }
