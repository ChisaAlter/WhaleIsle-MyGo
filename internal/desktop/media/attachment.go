package media

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"whaleisle/internal/desktop/imagepreview"
)

// AttachmentProbeInput describes one composer attachment whose metadata and
// media source should be resolved off the UI thread.
type AttachmentProbeInput struct {
	Path          string
	MediaType     string
	ImageData     string
	ReceiptID     string
	UploadedBytes int64
	Full          bool
	ThumbW        int
	ThumbH        int
}

// AttachmentMeta is the settled metadata and pixel source for one attachment.
type AttachmentMeta struct {
	Key       Key
	Source    Source
	Image     bool
	Bytes     int64
	MediaType string
	Err       error
}

var attachmentProbeSlots = make(chan struct{}, 2)

// ProbeAttachment reads attachment metadata only (a stat and a 512-byte sniff)
// and prepares the media request for its pixels. Callers run it off the UI
// thread.
func ProbeAttachment(in AttachmentProbeInput) AttachmentMeta {
	out := AttachmentMeta{MediaType: in.MediaType}
	if in.ReceiptID != "" && in.ImageData == "" && !strings.HasPrefix(in.MediaType, "image/") {
		out.Bytes = in.UploadedBytes
		if out.MediaType == "" {
			out.MediaType = mime.TypeByExtension(strings.ToLower(filepath.Ext(in.Path)))
		}
		return out
	}
	kind := strings.ToLower(filepath.Ext(in.Path))
	if in.ImageData != "" {
		if int64(base64.StdEncoding.DecodedLen(len(in.ImageData))) > imagepreview.MaxBytes+2 {
			out.Err = errors.New("image exceeds safe preview byte budget")
			return out
		}
		out.Bytes = int64(base64.StdEncoding.DecodedLen(len(in.ImageData)))
		encoded := in.ImageData
		out.Image = true
		out.Key = Key{ID: "attachment-b64:" + encoded}
		out.Source = Source{Kind: kind, MaxBytes: imagepreview.MaxBytes, Load: func(context.Context) ([]byte, error) {
			return base64.StdEncoding.DecodeString(encoded)
		}}
		if !in.Full && in.ThumbW > 0 && in.ThumbH > 0 {
			out.Key = out.Key.Sized(in.ThumbW, in.ThumbH)
		}
		return out
	}
	info, err := os.Stat(in.Path)
	if err != nil {
		out.Err = err
		return out
	}
	out.Bytes = info.Size()
	if !info.Mode().IsRegular() {
		out.Err = errors.New("preview requires a regular file")
		return out
	}
	if out.MediaType == "" {
		out.MediaType = mime.TypeByExtension(kind)
	}
	f, err := os.Open(in.Path)
	if err != nil {
		out.Err = err
		return out
	}
	var header [512]byte
	n, err := f.Read(header[:])
	_ = f.Close()
	if err != nil && err != io.EOF {
		out.Err = err
		return out
	}
	if detected := sniffImageType(header[:n]); detected != "" {
		out.MediaType = detected
	}
	if !strings.HasPrefix(out.MediaType, "image/") {
		return out
	}
	if info.Size() > imagepreview.MaxBytes {
		out.Err = errors.New("image exceeds safe preview byte budget")
		return out
	}
	out.Image = true
	// A file's content identity is its path, size and modification time.
	out.Key = Key{ID: "attachment-file:" + in.Path + "|" + strconv.FormatInt(info.Size(), 10) + "|" + strconv.FormatInt(info.ModTime().UnixNano(), 10)}
	out.Source = Source{Path: in.Path, Kind: kind, MaxBytes: imagepreview.MaxBytes}
	if !in.Full && in.ThumbW > 0 && in.ThumbH > 0 {
		out.Key = out.Key.Sized(in.ThumbW, in.ThumbH)
	}
	return out
}

// StartAttachmentProbe runs ProbeAttachment off the UI thread within a bounded
// concurrency budget and delivers the settled metadata to onDone.
func StartAttachmentProbe(in AttachmentProbeInput, onDone func(AttachmentMeta)) {
	go func() {
		attachmentProbeSlots <- struct{}{}
		meta := ProbeAttachment(in)
		<-attachmentProbeSlots
		if onDone != nil {
			onDone(meta)
		}
	}()
}

func sniffImageType(data []byte) string {
	if imagepreview.IsAnimatedAVIF(data) {
		return "image/avif"
	}
	typ := http.DetectContentType(data)
	if strings.HasPrefix(typ, "image/") {
		return typ
	}
	return ""
}
