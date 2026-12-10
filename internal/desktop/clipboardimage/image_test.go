package clipboardimage

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeValidPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeIHDRHeaderPNG(w, h uint32) []byte {
	var buf bytes.Buffer
	// PNG signature
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	// IHDR chunk (13 bytes payload)
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // RGB color type
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(ihdr)))
	chunkType := []byte("IHDR")
	buf.Write(chunkType)
	buf.Write(ihdr[:])
	crc := crc32.NewIEEE()
	_, _ = crc.Write(chunkType)
	_, _ = crc.Write(ihdr[:])
	_ = binary.Write(&buf, binary.BigEndian, crc.Sum32())
	return buf.Bytes()
}

func TestStorePNGRejectsEmptyAndOversized(t *testing.T) {
	dir := t.TempDir()

	if path, err := StorePNG(dir, nil); err == nil || path != "" {
		t.Fatalf("StorePNG(nil) = (%q, %v), want error", path, err)
	}

	oversized := make([]byte, MaxBytes+1)
	if path, err := StorePNG(dir, oversized); err == nil || path != "" {
		t.Fatalf("StorePNG(MaxBytes+1) = (%q, %v), want error", path, err)
	}
}

func TestStorePNGRejectsPixelBombAndCorruptPayloads(t *testing.T) {
	dir := t.TempDir()

	// 6000x6000 = 36,000,000 pixels > MaxPixels (24 * 1024 * 1024 = 25,165,824).
	pixelBomb := makeIHDRHeaderPNG(6000, 6000)
	if path, err := StorePNG(dir, pixelBomb); err == nil || path != "" || !strings.Contains(err.Error(), "24 megapixels") {
		t.Fatalf("StorePNG(pixelBomb) = (%q, %v), want pixel limit error", path, err)
	}

	// Non-PNG bytes.
	if path, err := StorePNG(dir, []byte("not a png")); err == nil || path != "" {
		t.Fatalf("StorePNG(garbage) = (%q, %v), want error", path, err)
	}

	// Valid IHDR header (passes DecodeConfig) but truncated before IDAT/IEND (fails Decode).
	truncated := makeIHDRHeaderPNG(4, 4)
	if path, err := StorePNG(dir, truncated); err == nil || path != "" || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("StorePNG(truncated) = (%q, %v), want incomplete PNG error", path, err)
	}
}

func TestStorePNGWritesValidImage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "clipboard")
	raw := makeValidPNG(t, 4, 3)

	writtenPath, err := StorePNG(dir, raw)
	if err != nil {
		t.Fatalf("StorePNG(valid) error: %v", err)
	}
	if filepath.Dir(writtenPath) != dir {
		t.Fatalf("written dir = %q, want %q", filepath.Dir(writtenPath), dir)
	}
	base := filepath.Base(writtenPath)
	if !strings.HasPrefix(base, "pasted-") || !strings.HasSuffix(base, ".png") {
		t.Fatalf("unexpected filename %q", base)
	}
	got, err := os.ReadFile(writtenPath)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", writtenPath, err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("stored PNG bytes differ from input (got %d bytes, want %d)", len(got), len(raw))
	}
}
