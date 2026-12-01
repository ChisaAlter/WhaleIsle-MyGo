package openui

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxDownloadBytes = 24 << 20

var downloadMIME = regexp.MustCompile(`^[\w.+-]+/[\w.+-]+(?:;[\w=.+ -]+)*$`)
var badFilename = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f\x7f]`)
var deviceFilename = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(?:\.|$)`)

func ValidateDownload(e Event) error {
	if e.Filename == "" || len(e.Filename) > 240 || !utf8.ValidString(e.Filename) || badFilename.MatchString(e.Filename) || deviceFilename.MatchString(e.Filename) || e.Filename == "." || e.Filename == ".." || strings.HasSuffix(e.Filename, ".") || strings.HasSuffix(e.Filename, " ") || !downloadMIME.MatchString(e.MIME) || len(e.Content) > MaxDownloadBytes || !utf8.ValidString(e.Content) {
		return errors.New("invalid Whale UI download filename, media type or content")
	}
	return nil
}
func ValidateDownloadPart(e Event) error {
	if !e.UserGesture || e.Sequence == 0 || e.Sequence > 9007199254740991 || e.RequestID != "native-action-"+strconv.FormatUint(e.Sequence, 10) || e.Part < 0 || e.Parts < 1 || e.Parts > 3000 || e.Part >= e.Parts || len(e.Content) > 48000 {
		return errors.New("invalid Whale UI download part")
	}
	return ValidateDownload(e)
}
func DownloadBytes(e Event) ([]byte, error) {
	if err := ValidateDownload(e); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(e.Content, "data:") {
		return []byte(e.Content), nil
	}
	header, payload, ok := strings.Cut(e.Content, ",")
	if !ok {
		return nil, errors.New("invalid Whale UI download data URL")
	}
	var b []byte
	var err error
	if strings.HasSuffix(header, ";base64") {
		b, err = base64.StdEncoding.DecodeString(payload)
	} else {
		var text string
		text, err = url.PathUnescape(payload)
		b = []byte(text)
	}
	if err != nil || len(b) > MaxDownloadBytes {
		return nil, errors.New("invalid or oversized Whale UI download data")
	}
	return b, nil
}

// WriteDownloadExport writes content exclusively (O_EXCL) to an absolute path
// selected by the native save dialog so existing files are never overwritten.
func WriteDownloadExport(path string, content []byte) error {
	if !filepath.IsAbs(path) {
		return errors.New("export dialog returned a relative path")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("save export: %w (choose a new filename to preserve existing files)", err)
	}
	_, writeErr := file.Write(content)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// ResolvedCurrent reports whether a viewer "resolved" event matches the block's
// current program and revision generation.
func ResolvedCurrent(e Event, program string, revision uint64) bool {
	return (e.Revision == 0 && e.Program == program) || (e.Revision > 0 && e.Revision == revision && (e.Program == "" || e.Program == program))
}

// ActionResponse encodes an action result into an OpenUI API reply envelope.
func ActionResponse(e Event, err error) APIResponse {
	body := map[string]any{"ok": err == nil}
	status := 200
	if err != nil {
		body["error"] = err.Error()
		status = 409
	}
	raw, _ := json.Marshal(body)
	return APIResponse{InstanceID: e.InstanceID, RequestID: e.RequestID, Status: status, Body: raw}
}

type downloadBuffer struct {
	filename, mime     string
	parts, next, bytes int
	content            strings.Builder
}

// DownloadAssembler accumulates ordered Whale UI export fragments for one
// active download request and enforces bounds and ordering.
type DownloadAssembler map[string]*downloadBuffer

// NewDownloadAssembler creates an empty DownloadAssembler.
func NewDownloadAssembler() DownloadAssembler { return make(DownloadAssembler) }

// Add appends one validated download-part event in strict part order.
func (d DownloadAssembler) Add(e Event) error {
	if err := ValidateDownloadPart(e); err != nil {
		return err
	}
	p := d[e.RequestID]
	if p == nil {
		if e.Part != 0 || len(d) != 0 {
			return errors.New("unexpected Whale UI export fragment")
		}
		p = &downloadBuffer{filename: e.Filename, mime: e.MIME, parts: e.Parts}
		d[e.RequestID] = p
	}
	if p.next != e.Part || p.parts != e.Parts || p.filename != e.Filename || p.mime != e.MIME || p.bytes+len(e.Content) > MaxDownloadBytes {
		return errors.New("out-of-order or oversized Whale UI export")
	}
	p.content.WriteString(e.Content)
	p.bytes += len(e.Content)
	p.next++
	return nil
}

// Complete finalizes the download event by attaching the assembled content and
// re-validating the completed download payload.
func (d DownloadAssembler) Complete(e *Event) error {
	p := d[e.RequestID]
	delete(d, e.RequestID)
	if p == nil || p.next != p.parts || p.parts != e.Parts || p.filename != e.Filename || p.mime != e.MIME {
		return errors.New("incomplete Whale UI export")
	}
	e.Content = p.content.String()
	return ValidateDownload(*e)
}
