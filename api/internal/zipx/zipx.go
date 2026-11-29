// Package zipx lays out a store-only (uncompressed) zip whose every byte is
// known before any file is read: the CRC-32 and size of each file come from
// the database. That gives the archive an exact length, so a zip download
// can send Content-Length and serve byte ranges, and an interrupted
// download resumes instead of starting over.
//
// Entries switch to zip64 fields only when a size or offset needs them, as
// archive/zip does, so small archives open everywhere.
package zipx

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"time"
)

// Entry is one file or folder. Folder names end in "/".
type Entry struct {
	Name     string
	Dir      bool
	Size     int64
	CRC32    uint32
	Modified time.Time
	Key      string // object key of the file's bytes
}

// Opener reads n bytes of an object starting at off.
type Opener func(ctx context.Context, key string, off, n int64) (io.ReadCloser, error)

// Layout is a planned archive: static header bytes interleaved with file data.
type Layout struct {
	Size int64
	segs []seg
}

type seg struct {
	off  int64
	data []byte // header bytes, or nil for file data
	key  string
	n    int64
}

// zip64At is the size/offset from which zip64 fields are used (a variable
// so tests can exercise the zip64 path with small files).
var zip64At uint64 = 0xFFFFFFFF

const (
	sigLocal     = 0x04034b50
	sigCentral   = 0x02014b50
	sigEnd       = 0x06054b50
	sigEnd64     = 0x06064b50
	sigLocator64 = 0x07064b50
	flagUTF8     = 0x0800
	madeByUnix   = 3 << 8
)

// Build lays out the archive for entries, in order.
func Build(entries []Entry) *Layout {
	l := &Layout{}
	var cd bytes.Buffer
	var off uint64
	for _, e := range entries {
		size := uint64(e.Size)
		if e.Dir {
			size = 0
		}
		big := size >= zip64At
		dt, dd := dosTime(e.Modified)
		version := uint16(20)
		if big || off >= zip64At {
			version = 45
		}
		ts := timestampExtra(e.Modified)

		// Local header. Sizes go in a zip64 extra when they overflow.
		var lh bytes.Buffer
		w32(&lh, sigLocal)
		w16(&lh, version)
		w16(&lh, flagUTF8)
		w16(&lh, 0) // stored
		w16(&lh, dt)
		w16(&lh, dd)
		w32(&lh, e.CRC32)
		var lextra bytes.Buffer
		if big {
			w32(&lh, 0xFFFFFFFF)
			w32(&lh, 0xFFFFFFFF)
			w16(&lextra, 0x0001)
			w16(&lextra, 16)
			w64(&lextra, size)
			w64(&lextra, size)
		} else {
			w32(&lh, uint32(size))
			w32(&lh, uint32(size))
		}
		lextra.Write(ts)
		w16(&lh, uint16(len(e.Name)))
		w16(&lh, uint16(lextra.Len()))
		lh.WriteString(e.Name)
		lh.Write(lextra.Bytes())
		l.add(lh.Bytes())
		if size > 0 {
			l.segs = append(l.segs, seg{off: l.Size, key: e.Key, n: int64(size)})
			l.Size += int64(size)
		}

		// Central directory record.
		var z64 bytes.Buffer
		csize, coff := uint32(size), uint32(off)
		if big {
			csize = 0xFFFFFFFF
			w64(&z64, size) // uncompressed
			w64(&z64, size) // compressed
		}
		if off >= zip64At {
			coff = 0xFFFFFFFF
			w64(&z64, off)
		}
		var cextra bytes.Buffer
		if z64.Len() > 0 {
			w16(&cextra, 0x0001)
			w16(&cextra, uint16(z64.Len()))
			cextra.Write(z64.Bytes())
		}
		cextra.Write(ts)
		attrs := uint32(0o100644) << 16
		if e.Dir {
			attrs = uint32(0o40755)<<16 | 0x10
		}
		w32(&cd, sigCentral)
		w16(&cd, madeByUnix|version)
		w16(&cd, version)
		w16(&cd, flagUTF8)
		w16(&cd, 0)
		w16(&cd, dt)
		w16(&cd, dd)
		w32(&cd, e.CRC32)
		w32(&cd, csize)
		w32(&cd, csize)
		w16(&cd, uint16(len(e.Name)))
		w16(&cd, uint16(cextra.Len()))
		w16(&cd, 0) // comment
		w16(&cd, 0) // disk
		w16(&cd, 0) // internal attrs
		w32(&cd, attrs)
		w32(&cd, coff)
		cd.WriteString(e.Name)
		cd.Write(cextra.Bytes())

		off += uint64(lh.Len()) + size
	}

	cdOff, cdSize, count := off, uint64(cd.Len()), uint64(len(entries))
	var end bytes.Buffer
	end.Write(cd.Bytes())
	if count >= 0xFFFF || cdSize >= zip64At || cdOff >= zip64At {
		end64 := cdOff + cdSize
		w32(&end, sigEnd64)
		w64(&end, 44)
		w16(&end, madeByUnix|45)
		w16(&end, 45)
		w32(&end, 0)
		w32(&end, 0)
		w64(&end, count)
		w64(&end, count)
		w64(&end, cdSize)
		w64(&end, cdOff)
		w32(&end, sigLocator64)
		w32(&end, 0)
		w64(&end, end64)
		w32(&end, 1)
		w32(&end, sigEnd)
		w16(&end, 0)
		w16(&end, 0)
		w16(&end, 0xFFFF)
		w16(&end, 0xFFFF)
		w32(&end, 0xFFFFFFFF)
		w32(&end, 0xFFFFFFFF)
		w16(&end, 0)
	} else {
		w32(&end, sigEnd)
		w16(&end, 0)
		w16(&end, 0)
		w16(&end, uint16(count))
		w16(&end, uint16(count))
		w32(&end, uint32(cdSize))
		w32(&end, uint32(cdOff))
		w16(&end, 0)
	}
	l.add(end.Bytes())
	return l
}

func (l *Layout) add(b []byte) {
	// Merge adjacent header runs (folders, empty files) into one segment.
	if n := len(l.segs); n > 0 && l.segs[n-1].data != nil {
		l.segs[n-1].data = append(l.segs[n-1].data, b...)
	} else {
		l.segs = append(l.segs, seg{off: l.Size, data: append([]byte(nil), b...)})
	}
	l.Size += int64(len(b))
}

// WriteRange writes archive bytes [start, end] (inclusive) to w.
func (l *Layout) WriteRange(ctx context.Context, w io.Writer, start, end int64, open Opener) error {
	if start < 0 || end >= l.Size || start > end {
		return fmt.Errorf("range %d-%d outside archive of %d bytes", start, end, l.Size)
	}
	for _, s := range l.segs {
		segLen := s.n
		if s.data != nil {
			segLen = int64(len(s.data))
		}
		segEnd := s.off + segLen - 1
		if segEnd < start || s.off > end {
			continue
		}
		from, to := max(start, s.off)-s.off, min(end, segEnd)-s.off // within the segment
		if s.data != nil {
			if _, err := w.Write(s.data[from : to+1]); err != nil {
				return err
			}
			continue
		}
		r, err := open(ctx, s.key, from, to-from+1)
		if err != nil {
			return fmt.Errorf("open %s: %w", s.key, err)
		}
		n, err := io.Copy(w, r)
		r.Close()
		if err != nil {
			return err
		}
		if n != to-from+1 {
			return fmt.Errorf("short read of %s: %d of %d bytes", s.key, n, to-from+1)
		}
	}
	return nil
}

func w16(b *bytes.Buffer, v uint16) { _ = binary.Write(b, binary.LittleEndian, v) }
func w32(b *bytes.Buffer, v uint32) { _ = binary.Write(b, binary.LittleEndian, v) }
func w64(b *bytes.Buffer, v uint64) { _ = binary.Write(b, binary.LittleEndian, v) }

// dosTime is the MS-DOS time and date fields, in UTC (the extended
// timestamp extra carries the exact instant).
func dosTime(t time.Time) (uint16, uint16) {
	t = t.UTC()
	if t.Year() < 1980 {
		t = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if t.Year() > 2107 {
		t = time.Date(2107, 12, 31, 23, 59, 58, 0, time.UTC)
	}
	return uint16(t.Hour()<<11 | t.Minute()<<5 | t.Second()/2),
		uint16((t.Year()-1980)<<9 | int(t.Month())<<5 | t.Day())
}

// timestampExtra is the "UT" extra field (0x5455) with the modified time.
func timestampExtra(t time.Time) []byte {
	var b bytes.Buffer
	w16(&b, 0x5455)
	w16(&b, 5)
	b.WriteByte(1)
	u := max(t.Unix(), 0)
	w32(&b, uint32(min(u, 0xFFFFFFFF)))
	return b.Bytes()
}
