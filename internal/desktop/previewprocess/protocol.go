// Package previewprocess contains the opt-in, out-of-process HTML preview.
// It does not enable or replace the default static document preview.
package previewprocess

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"whaleisle/internal/desktop/htmlpreview"
	"whaleisle/internal/desktop/openui"
)

const (
	protocolVersion = 1
	maxHeaderBytes  = 4096
	maxHTMLBytes    = 25 * 1024 * 1024
)

var ErrDisabled = errors.New("interactive preview helper is disabled")

// Options is supplied by trusted application code, never by document content.
// HelperPath must identify the separately built, trusted whaleisle-preview.exe.
type Options struct {
	Enabled    bool
	HelperPath string
}

// Document contains an already authorized, resource-frozen snapshot. This
// package never opens workspace paths or resolves document resource URLs.
type Document struct {
	OpenUI        *openui.Render
	openUIShell   bool // Trusted parent-prepared shell, never set by document JavaScript.
	HTML          string
	Width         int
	InitialHeight int // 0 retains the existing viewport; otherwise 80..2000 native pixels.
	Appearance    string
	capture       bool
	Inline        bool
	InertImage    bool // Trusted fixed data-URL image shell; no document scripts.
}

// Session owns the entire helper job until Close, cancellation, process exit,
// a failed containment check, or the thirty-minute lifetime limit.
type Session struct {
	openUIEvents            *openUIEventQueue
	openUIUpdates           *openUIUpdateQueue
	openUIAPI               *openUIAPIQueue
	pixels                  *pixelSurface
	done                    chan struct{}
	once                    sync.Once
	closeFn                 func() error
	err                     error
	capture                 *htmlpreview.CaptureResult
	surfaceMu               sync.Mutex
	height                  atomic.Int64
	surfaceHandle           uintptr
	surfacePID              uint32
	theme                   string
	sendTheme               func(string, map[string]string) error
	imageWidth, imageHeight float64
}

func (s *Session) Done() <-chan struct{} { return s.done }
func (s *Session) Close() error {
	s.once.Do(func() {
		s.closeOpenUIAPI()
		s.closeOpenUIUpdates()
		s.closeOpenUIEvents()
		s.err = s.closeFn()
		close(s.done)
	})
	return s.err
}

// OpenExperimental requires explicit opt-in. Success means this particular
// process tree passed the OS token/job gate and loaded its document. It does
// not change htmlpreview.Readiness, nor authorize in-process script execution.
func OpenExperimental(ctx context.Context, opt Options, doc Document) (*Session, error) {
	if !opt.Enabled {
		return nil, ErrDisabled
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateDocument(doc); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opt.HelperPath) == "" {
		return nil, errors.New("missing trusted preview helper")
	}
	if doc.OpenUI != nil && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		return nil, errors.New("OpenUI event bridge is unavailable on this platform")
	}
	return openPlatform(ctx, opt, doc)
}

func validateDocument(d Document) error {
	if d.InertImage && (!d.Inline || d.capture || d.OpenUI != nil || d.openUIShell) {
		return errors.New("inert image requires an ordinary inline image session")
	}
	if d.OpenUI != nil {
		if err := openui.ValidateRender(*d.OpenUI); err != nil {
			return err
		}
	}
	if d.capture && (d.OpenUI != nil || d.openUIShell) {
		return errors.New("OpenUI requires an interactive session")
	}
	if len(d.HTML) == 0 || len(d.HTML) > maxHTMLBytes || !utf8.ValidString(d.HTML) || strings.TrimSpace(d.HTML) == "" {
		return errors.New("invalid prepared HTML snapshot")
	}
	if d.Width < 240 || d.Width > 1600 || (d.Appearance != "light" && d.Appearance != "dark") {
		return errors.New("invalid preview dimensions or appearance")
	}
	if d.InitialHeight != 0 && (d.InitialHeight < 80 || d.InitialHeight > 2000) {
		return errors.New("invalid initial preview height")
	}
	return nil
}

func initialViewportHeight(d Document) int {
	if d.InitialHeight != 0 {
		return d.InitialHeight
	}
	return interactiveHeight
}

type packet struct {
	OpenUI         bool              `json:"openUI,omitempty"`
	OpenUIAPIBytes int               `json:"openUIAPIBytes,omitempty"`
	OpenUIAPI      bool              `json:"openUIAPI,omitempty"`
	OpenUIUpdate   bool              `json:"openUIUpdate,omitempty"`
	Input          *interactiveInput `json:"input,omitempty"`
	Version        int               `json:"version"`
	Kind           string            `json:"kind"`
	FailureStage   string            `json:"failureStage,omitempty"`
	FailureCode    string            `json:"failureCode,omitempty"`
	Nonce          string            `json:"nonce"`
	SID            string            `json:"sid,omitempty"`
	HelperPID      uint32            `json:"helperPID,omitempty"`
	BrowserPID     uint32            `json:"browserPID,omitempty"`
	Bytes          int               `json:"bytes,omitempty"`
	Width          int               `json:"width,omitempty"`
	Appearance     string            `json:"appearance,omitempty"`
	Capture        bool              `json:"capture,omitempty"`
	Inline         bool              `json:"inline,omitempty"`
	InertImage     bool              `json:"inertImage,omitempty"`
	ImageWidth     float64           `json:"imageWidth,omitempty"`
	ImageHeight    float64           `json:"imageHeight,omitempty"`
	Variables      map[string]string `json:"variables,omitempty"`
	Height         int               `json:"height,omitempty"`
	WindowHandle   uint64            `json:"windowHandle,omitempty"`
}

func writePacket(w io.Writer, p packet) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if len(raw) == 0 || len(raw) > maxHeaderBytes {
		return errors.New("invalid preview protocol header")
	}
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(raw)))
	if err := writeAll(w, size[:]); err != nil {
		return err
	}
	return writeAll(w, raw)
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) != 0 {
		n, err := w.Write(data)
		if n < 0 || n > len(data) {
			return errors.New("invalid writer count")
		}
		data = data[n:]
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func readPacket(r io.Reader) (packet, error) {
	var p packet
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return p, err
	}
	n := binary.LittleEndian.Uint32(size[:])
	if n == 0 || n > maxHeaderBytes {
		return p, errors.New("invalid preview protocol header size")
	}
	raw := make([]byte, int(n))
	if _, err := io.ReadFull(r, raw); err != nil {
		return p, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return p, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return p, errors.New("trailing preview protocol data")
	}
	return p, nil
}

func expect(p packet, kind, nonce string) error {
	if p.Version == protocolVersion && p.Nonce == nonce && len(nonce) == 64 && p.Kind == "failure" {
		if !validFailureStage(p.FailureStage) || !validFailureCode(p.FailureCode) {
			return errors.New("invalid preview helper failure receipt")
		}
		return fmt.Errorf("preview helper %s: %s", p.FailureStage, p.FailureCode)
	}
	if p.FailureStage != "" || p.FailureCode != "" {
		return errors.New("unexpected preview helper failure fields")
	}
	if p.Version != protocolVersion || p.Kind != kind || p.Nonce != nonce || len(nonce) != 64 {
		return fmt.Errorf("unexpected preview protocol phase %q", p.Kind)
	}
	return nil
}

func validFailureStage(stage string) bool {
	switch stage {
	case "load-blank", "browser-identity", "receive-document", "document-shell", "document-eval", "document-ready", "image-size", "loaded-receipt":
		return true
	}
	return false
}

func validFailureCode(code string) bool {
	switch code {
	case "deadline-exceeded", "canceled", "input-closed", "initialization-error",
		"window-closed", "render-crashed", "render-browser-exited", "render-unresponsive", "render-process-gone":
		return true
	}
	return false
}

func sendDocument(w io.Writer, nonce string, d Document) error {
	var err error
	if d, err = prepareOpenUIDocument(d); err != nil {
		return err
	}
	if err := validateDocument(d); err != nil {
		return err
	}
	if err := writePacket(w, packet{Version: protocolVersion, Kind: "document", Nonce: nonce, Bytes: len(d.HTML), Width: d.Width, Height: d.InitialHeight, Appearance: d.Appearance, Capture: d.capture, Inline: d.Inline, InertImage: d.InertImage, OpenUI: d.openUIShell}); err != nil {
		return err
	}
	return writeAll(w, []byte(d.HTML))
}

func receiveDocument(r io.Reader, nonce string) (Document, error) {
	p, err := readPacket(r)
	if err != nil {
		return Document{}, err
	}
	if err := expect(p, "document", nonce); err != nil {
		return Document{}, err
	}
	if p.Bytes < 1 || p.Bytes > maxHTMLBytes {
		return Document{}, errors.New("invalid document byte count")
	}
	body := make([]byte, p.Bytes)
	if _, err := io.ReadFull(r, body); err != nil {
		return Document{}, err
	}
	d := Document{HTML: string(body), Width: p.Width, InitialHeight: p.Height, Appearance: p.Appearance, capture: p.Capture, Inline: p.Inline, InertImage: p.InertImage, openUIShell: p.OpenUI}
	return d, validateDocument(d)
}

func (s *Session) ContentHeight() int { return int(s.height.Load()) }
