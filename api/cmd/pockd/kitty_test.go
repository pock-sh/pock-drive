package main

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseKittyCSIuKeys(t *testing.T) {
	cases := []struct {
		in    string
		kind  string
		r     rune
		ctrl  bool
		shift bool
	}{
		{"\x1b[27u", "esc", 0, false, false},
		{"\x1b[13;5u", "enter", 0, true, false},
		{"\x1b[9;2u", "tab", 0, false, true},
		{"\x1b[102;5u", "char", 'f', true, false},
		{"\x1b[99;5u", "char", 'c', true, false},
		{"\x1b[127u", "backspace", 0, false, false},
		{"\x1b[103;2u", "char", 'G', false, true},
		{"\x1b[A", "up", 0, false, false},
		{"\x1b[Z", "tab", 0, false, true},
	}
	for _, tc := range cases {
		got := parseTermKey([]byte(tc.in))
		if got.Kind != tc.kind || got.Rune != tc.r || got.Ctrl != tc.ctrl || got.Shift != tc.shift {
			t.Fatalf("parseTermKey(%q) = %+v, want kind=%s rune=%q ctrl=%v shift=%v",
				tc.in, got, tc.kind, tc.r, tc.ctrl, tc.shift)
		}
	}
}

func TestKittyTransmitAndHalfBlocks(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 120, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 120; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 2), G: uint8(y * 4), B: 180, A: 255})
		}
	}
	pngBytes, err := encodePNGBytes(img, 120)
	if err != nil || len(pngBytes) == 0 {
		t.Fatalf("encodePNGBytes failed: %v", err)
	}
	seq := kittyTransmitSeq(pngBytes, 24, 6, 1, true)
	if !strings.HasPrefix(seq, "\033_Ga=T,f=100,i=1,c=24,r=6,C=1,q=2,m=") || !strings.HasSuffix(seq, "\033\\") {
		t.Fatalf("unexpected kitty transmit seq: %.80q", seq)
	}
	lines := renderHalfBlockLines(img, 24, 6)
	if len(lines) == 0 || !strings.Contains(lines[0], "\u2580") {
		t.Fatalf("unexpected half-block output: %d lines", len(lines))
	}
}

func TestSGRMouseAndDropPaths(t *testing.T) {
	click := parseTermKey([]byte("\x1b[<0;12;5M"))
	if click.Kind != "mouse" || click.MouseB != 0 || click.MouseX != 12 || click.MouseY != 5 {
		t.Fatalf("unexpected click: %+v", click)
	}
	wheel := parseTermKey([]byte("\x1b[<65;10;4M"))
	if wheel.Kind != "mouse" || wheel.MouseB != 65 {
		t.Fatalf("unexpected wheel: %+v", wheel)
	}
	paths := parseShellDroppedPaths("'/tmp/My Photo.png' /tmp/clip\\ 2.mov")
	if len(paths) != 2 || paths[0] != "/tmp/My Photo.png" || paths[1] != "/tmp/clip 2.mov" {
		t.Fatalf("unexpected dropped paths: %#v", paths)
	}
	it2 := iterm2TransmitSeq([]byte{1, 2, 3}, 20, 10)
	if !strings.Contains(it2, "\033]1337;File=inline=1;") {
		t.Fatalf("unexpected iterm2 seq: %q", it2)
	}
}

func TestPockVaultV1AndQR(t *testing.T) {
	key, err := deriveVaultKey("correct horse battery staple", "AQIDBAUGBwgJCgsMDQ4PEA")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := makeVaultVerifyToken(key, "folder-123")
	if err != nil {
		t.Fatal(err)
	}
	if !verifyVaultKey(key, "folder-123", tok) {
		t.Fatal("verifyVaultKey failed for valid key")
	}
	wrongKey, _ := deriveVaultKey("wrong passphrase", "AQIDBAUGBwgJCgsMDQ4PEA")
	if verifyVaultKey(wrongKey, "folder-123", tok) {
		t.Fatal("verifyVaultKey succeeded for wrong passphrase")
	}
	sealed, err := sealVaultFile(key, "folder-123", "secret.txt", []byte("top secret payload"))
	if err != nil {
		t.Fatal(err)
	}
	if string(sealed[:8]) != "POCKVLT\x01" {
		t.Fatalf("missing POCKVLT v1 magic: %q", sealed[:8])
	}
	plain, err := openVaultFile(key, "folder-123", "secret.txt", sealed)
	if err != nil || string(plain) != "top secret payload" {
		t.Fatalf("openVaultFile mismatch: err=%v plain=%q", err, plain)
	}
	if _, err := openVaultFile(key, "folder-123", "other.txt", sealed); err == nil {
		t.Fatal("expected AAD filename mismatch error")
	}
	qr := renderCompactQR("https://drive.pock.sh/drop/742-amber-fox")
	if len(qr) < 100 || !strings.Contains(qr, "\u2588") {
		t.Fatalf("unexpected QR output length=%d", len(qr))
	}
}

func TestParsePockdURIAndLocalPreview(t *testing.T) {
	u1, err := parsePockdURI("pockd://drop/742-amber-fox?lan=1&relay=https://custom.example")
	if err != nil || u1.Kind != "drop" || u1.Code != "742-amber-fox" || !u1.LANOnly || u1.Relay != "https://custom.example" {
		t.Fatalf("unexpected drop uri: %+v err=%v", u1, err)
	}
	u2, err := parsePockdURI("pockd://rex/harrison-work/tmp/claude-1000/headless.png")
	if err != nil || u2.Kind != "rex" || u2.Host != "harrison-work" || u2.RemotePath != "/tmp/claude-1000/headless.png" {
		t.Fatalf("unexpected rex uri: %+v err=%v", u2, err)
	}
	u3, err := parsePockdURI("pockd://file/mini/Photos/shot.png")
	if err != nil || u3.Kind != "drive" || u3.Profile != "mini" || u3.RemotePath != "/Photos/shot.png" {
		t.Fatalf("unexpected file uri: %+v err=%v", u3, err)
	}
	u4, err := parsePockdURI("pockd://f/node_12345")
	if err != nil || u4.Kind != "drive" || u4.NodeID != "node_12345" {
		t.Fatalf("unexpected node uri: %+v err=%v", u4, err)
	}
	if _, err := parsePockdURI("https://drive.pock.sh/drop/123"); err == nil {
		t.Fatal("expected error for non-pockd scheme")
	}

	// Local zero-auth preview test
	tmp := filepath.Join(t.TempDir(), "test.png")
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	f, err := os.Create(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := cmdPreview(context.Background(), nil, []string{"--kitty", "--cols", "10", "--rows", "5", tmp}); err != nil {
		t.Fatalf("local cmdPreview failed: %v", err)
	}
}

func TestContactSheetGridAndNaturalSort(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"10_screenshot.png", "2_screenshot.png", "0_screenshot.png", "1_screenshot.png"} {
		img := image.NewRGBA(image.Rect(0, 0, 320, 180))
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	paths, err := collectLocalImages([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 4 || filepath.Base(paths[0]) != "0_screenshot.png" || filepath.Base(paths[3]) != "10_screenshot.png" {
		t.Fatalf("unexpected natural sort order: %v", paths)
	}
	if got := tileLabelFromPath(paths[0]); got != "#0" {
		t.Fatalf("tileLabelFromPath = %q, want #0", got)
	}
	tiles := decodeLocalTiles(paths)
	sheet := composeContactSheet(tiles, 2)
	b := sheet.Bounds()
	if b.Dx() < 400 || b.Dy() < 200 {
		t.Fatalf("unexpected contact sheet dimensions: %dx%d", b.Dx(), b.Dy())
	}
	if err := cmdPreview(context.Background(), nil, []string{"--kitty", "--grid", "2", "--cols", "40", "--rows", "18", dir}); err != nil {
		t.Fatalf("grid cmdPreview failed: %v", err)
	}
}
