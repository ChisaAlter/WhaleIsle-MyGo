package media

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProbeAttachmentSniffsFileAndRespectsSizes(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "photo.data")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	thumb := ProbeAttachment(AttachmentProbeInput{Path: path, ThumbW: 240, ThumbH: 160})
	if thumb.Err != nil || !thumb.Image || thumb.MediaType != "image/png" || thumb.Bytes != int64(buf.Len()) {
		t.Fatalf("unexpected thumb probe: %+v", thumb)
	}
	if thumb.Key.W != 240 || thumb.Key.H != 160 {
		t.Fatalf("thumbnail dimensions lost: %+v", thumb.Key)
	}
	full := ProbeAttachment(AttachmentProbeInput{Path: path, Full: true, ThumbW: 240, ThumbH: 160})
	if full.Err != nil || !full.Image || full.Key.W != 0 || full.Key.H != 0 {
		t.Fatalf("full probe altered intrinsic dimensions: %+v", full)
	}
	b64 := ProbeAttachment(AttachmentProbeInput{
		Path:      "inline.png",
		ImageData: base64.StdEncoding.EncodeToString(buf.Bytes()),
		ThumbW:    240,
		ThumbH:    160,
	})
	if b64.Err != nil || !b64.Image || b64.Source.Load == nil {
		t.Fatalf("unexpected base64 probe: %+v", b64)
	}
	receipt := ProbeAttachment(AttachmentProbeInput{
		Path:          "notes.txt",
		ReceiptID:     "rcpt-1",
		UploadedBytes: 42,
	})
	if receipt.Err != nil || receipt.Image || receipt.Bytes != 42 {
		t.Fatalf("unexpected uploaded non-image probe: %+v", receipt)
	}
}

func TestStartAttachmentProbeDeliversMetadataAsync(t *testing.T) {
	path := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan AttachmentMeta, 1)
	StartAttachmentProbe(AttachmentProbeInput{Path: path}, func(meta AttachmentMeta) {
		done <- meta
	})
	select {
	case meta := <-done:
		if meta.Err != nil || meta.Image || meta.Bytes != 5 {
			t.Fatalf("unexpected async probe: %+v", meta)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("async attachment probe timed out")
	}
}
