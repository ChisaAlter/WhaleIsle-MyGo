package projects

import (
	"strings"

	"whaleisle/internal/errcopy"
)

// projectFailureText renders a Project Host failure field without letting a
// stable machine code become the visible sentence. Some Host fields already
// contain authored human copy ("Waiting for source approval"); those strings
// stay verbatim. Machine-shaped codes, structured code carriers and messages
// the classifier recognizes go through errcopy.
func projectFailureText(code, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errcopy.SentenceFor(code, raw)
	}
	if strings.TrimSpace(code) != "" || errcopy.FailureCode(raw) != "" || errcopy.ClassifyCode(code, raw) != errcopy.CauseUnknown || errcopy.ProviderEnvelope(raw) {
		return errcopy.SentenceFor(code, raw)
	}
	if _, rejected := errcopy.HTTPStatus(code, raw); rejected {
		return errcopy.SentenceFor(code, raw)
	}
	return raw
}
