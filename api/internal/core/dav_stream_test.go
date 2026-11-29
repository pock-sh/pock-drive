package core

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"testing/iotest"
)

// A streamed save's part never exceeds maxStreamPart, whatever size the
// client claims, and 10,000 parts still cover MaxStreamSize.
func TestStreamPartSize(t *testing.T) {
	for _, expected := range []int64{-1, 0, 1, 100 << 20, MaxStreamSize, MaxUploadSize} {
		for _, i := range []int32{1, 1000, 1001, 5000, maxParts} {
			if p := streamPartSize(expected, i); p > maxStreamPart || p < minPartSize {
				t.Fatalf("streamPartSize(%d, %d) = %d", expected, i, p)
			}
		}
	}
	if PartSizeFor(MaxStreamSize)*maxParts < MaxStreamSize || PartSizeFor(MaxStreamSize) > maxStreamPart {
		t.Fatalf("MaxStreamSize doesn't fit in %d parts", maxParts)
	}
}

// fill reads exactly n bytes when there are enough, reports io.EOF with
// what there was otherwise, and grows only as bytes arrive.
func TestFill(t *testing.T) {
	src := bytes.Repeat([]byte("0123456789"), 300_000) // 3 MB
	buf, err := fill(nil, iotest.HalfReader(bytes.NewReader(src)), 2<<20)
	if err != nil || !bytes.Equal(buf, src[:2<<20]) || cap(buf) > 2<<20 {
		t.Fatalf("full part: %d bytes, cap %d, %v", len(buf), cap(buf), err)
	}
	small, err := fill(nil, bytes.NewReader([]byte("tiny")), 32<<20)
	if !errors.Is(err, io.EOF) || string(small) != "tiny" || cap(small) > 1<<20 {
		t.Fatalf("small: %q cap %d %v", small, cap(small), err)
	}
	again, err := fill(buf, bytes.NewReader(src[:10]), 2<<20)
	if !errors.Is(err, io.EOF) || !bytes.Equal(again, src[:10]) || &again[0] != &buf[0] {
		t.Fatal("fill didn't reuse the buffer")
	}
}
