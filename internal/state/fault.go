package state

import (
	"errors"
	"fmt"
	"strings"

	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/dsh"
	"whaleisle/internal/errcopy"
)

// Fault is the classified, render-ready form of a failure. It never keeps
// the raw error text: the boundary that caught the error logs it, and the
// view renders Sentence. Code is the Host's stable code or the HTTP status
// when one was observed, so the sentence stays stable across locales.
type Fault struct {
	Cause     errcopy.Cause
	Code      string
	Transient bool
	// Text carries authored, curated copy (never raw error text) for
	// validation gates whose wording must reach the view verbatim.
	Text string
}

// Sentence renders the localized failure sentence for locale; "" follows
// the active catalog.
func (f *Fault) Sentence(locale string) string {
	if f == nil {
		return ""
	}
	if f.Text != "" {
		return f.Text
	}
	return errcopy.CauseSentenceIn(locale, f.Cause, f.Code)
}

// FaultText wraps authored copy that is already safe for the view; it is
// never fed from error.Error().
func FaultText(text string) *Fault {
	if text == "" {
		return nil
	}
	return &Fault{Text: text}
}

// SentenceText renders the sentence in the active catalog.
func (f *Fault) SentenceText() string {
	return f.Sentence("")
}

// FaultOf classifies err into a Fault, or returns nil for nil. Typed dsh
// carriers contribute their stable code, HTTP status and transience; the
// raw message stays with the caller's log line.
func FaultOf(err error) *Fault {
	if err == nil {
		return nil
	}
	var authored interface{ AuthoredCopy() string }
	if errors.As(err, &authored) {
		if text := authored.AuthoredCopy(); text != "" {
			return &Fault{Text: text}
		}
	}
	f := &Fault{Cause: errcopy.Classify(err)}
	var transport *dsh.TransportError
	if errors.As(err, &transport) {
		f.Transient = transport.Temporary()
	}
	var httpErr *dsh.HTTPError
	if errors.As(err, &httpErr) {
		f.Code = fmt.Sprintf("HTTP_%d", httpErr.Status)
		f.Transient = f.Transient || httpErr.Temporary()
	}
	var rpcErr *dsh.Error
	if errors.As(err, &rpcErr) && rpcErr.Code != "" {
		f.Code = rpcErr.Code
	}
	var pluginRPC *pluginrpc.RPCError
	if errors.As(err, &pluginRPC) && pluginRPC.Code != "" {
		f.Code = pluginRPC.Code
	}
	var coded errcopy.CodedError
	if errors.As(err, &coded) {
		if code := strings.ToUpper(strings.TrimSpace(coded.ErrCopyCode())); code != "" {
			f.Code = code
		}
	}
	if errors.Is(err, dsh.ErrEndpointNotReady) {
		f.Transient = true
	}
	if f.Cause == errcopy.CauseTimeout {
		f.Transient = true
	}
	return f
}
