package zipx

import (
	"archive/zip"
	"bytes"
	"context"
	"hash/crc32"
	"io"
	"math/rand/v2"
	"testing"
	"time"
)

type store map[string][]byte

func (s store) open(_ context.Context, key string, off, n int64) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(s[key][off : off+n])), nil
}

func sample(t *testing.T) (store, []Entry) {
	t.Helper()
	rnd := rand.New(rand.NewPCG(1, 2))
	s := store{}
	mod := time.Date(2026, 10, 26, 9, 30, 12, 0, time.UTC)
	entries := []Entry{{Name: "Project/", Dir: true, Modified: mod}}
	for i, size := range []int{0, 1, 4096, 70_001} {
		b := make([]byte, size)
		for j := range b {
			b[j] = byte(rnd.IntN(256))
		}
		key := string(rune('a' + i))
		s[key] = b
		entries = append(entries, Entry{Name: "Project/ünïcode " + key + ".bin", Size: int64(size), CRC32: crc32.ChecksumIEEE(b), Modified: mod, Key: key})
	}
	entries = append(entries, Entry{Name: "Project/Empty/", Dir: true, Modified: mod})
	return s, entries
}

func whole(t *testing.T, l *Layout, s store) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := l.WriteRange(context.Background(), &buf, 0, l.Size-1, s.open); err != nil {
		t.Fatal(err)
	}
	if int64(buf.Len()) != l.Size {
		t.Fatalf("wrote %d bytes, layout says %d", buf.Len(), l.Size)
	}
	return buf.Bytes()
}

func check(t *testing.T, data []byte, s store, entries []Entry) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("archive/zip can't read it: %v", err)
	}
	if len(zr.File) != len(entries) {
		t.Fatalf("%d entries, want %d", len(zr.File), len(entries))
	}
	for i, f := range zr.File {
		e := entries[i]
		if f.Name != e.Name || f.Mode().IsDir() != e.Dir || !f.Modified.Equal(e.Modified) {
			t.Fatalf("entry %d: %s dir=%v mod=%v", i, f.Name, f.Mode().IsDir(), f.Modified)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(rc) // checks the CRC at EOF
		rc.Close()
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		if !e.Dir && !bytes.Equal(got, s[e.Key]) {
			t.Fatalf("%s: contents differ", f.Name)
		}
	}
}

func TestArchiveReadsBack(t *testing.T) {
	s, entries := sample(t)
	l := Build(entries)
	check(t, whole(t, l, s), s, entries)
	if again := Build(entries); again.Size != l.Size || !bytes.Equal(whole(t, again, s), whole(t, l, s)) {
		t.Fatal("layout is not deterministic")
	}
}

func TestRangesConcatenateToWhole(t *testing.T) {
	s, entries := sample(t)
	l := Build(entries)
	want := whole(t, l, s)
	rnd := rand.New(rand.NewPCG(3, 4))
	for range 200 {
		a := rnd.Int64N(l.Size)
		b := a + rnd.Int64N(l.Size-a)
		var buf bytes.Buffer
		if err := l.WriteRange(context.Background(), &buf, a, b, s.open); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(buf.Bytes(), want[a:b+1]) {
			t.Fatalf("range %d-%d differs", a, b)
		}
	}
	// A resume in three pieces is the same archive.
	var buf bytes.Buffer
	for _, r := range [][2]int64{{0, 99}, {100, l.Size / 2}, {l.Size/2 + 1, l.Size - 1}} {
		if err := l.WriteRange(context.Background(), &buf, r[0], r[1], s.open); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatal("pieced-together archive differs")
	}
	if err := l.WriteRange(context.Background(), io.Discard, 0, l.Size, s.open); err == nil {
		t.Fatal("range past the end should fail")
	}
}

func TestZip64Fields(t *testing.T) {
	old := zip64At
	zip64At = 1000 // force zip64 sizes, offsets and end records on small files
	defer func() { zip64At = old }()
	s, entries := sample(t)
	l := Build(entries)
	check(t, whole(t, l, s), s, entries)
}

func TestShortReadFails(t *testing.T) {
	s, entries := sample(t)
	l := Build(entries)
	s["d"] = s["d"][:10] // storage returns fewer bytes than the plan
	short := func(ctx context.Context, key string, off, n int64) (io.ReadCloser, error) {
		b := s[key]
		if off+n > int64(len(b)) {
			return io.NopCloser(bytes.NewReader(b[min(off, int64(len(b))):])), nil
		}
		return io.NopCloser(bytes.NewReader(b[off : off+n])), nil
	}
	if err := l.WriteRange(context.Background(), io.Discard, 0, l.Size-1, short); err == nil {
		t.Fatal("a short object read must fail the download")
	}
}
