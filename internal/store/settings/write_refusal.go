package settings

import (
	"errors"
	"fmt"
	"log"

	"whaleisle/internal/store/storelocale"
)

// writeRefusal is a settings write the Host did not store. Error is the
// sentence a page shows: the reader's language, and the next step. Raw keeps
// the Host's own words, which belong in the log and a collapsed details block,
// never in that sentence.
type writeRefusal struct {
	method     string
	ns         string
	cause      error
	receiptNS  string
	receiptRev any
}

func newWriteRefusal(method, ns string, cause error) *writeRefusal {
	log.Printf("[settings] %s %s: %v", method, ns, cause)
	return &writeRefusal{method: method, ns: ns, cause: cause}
}

func newWriteReceiptRefusal(method, ns, receiptNS string, receiptRev any) *writeRefusal {
	log.Printf("[settings] %s %s: the receipt reports namespace %q at revision %v without the submitted values", method, ns, receiptNS, receiptRev)
	return &writeRefusal{method: method, ns: ns, receiptNS: receiptNS, receiptRev: receiptRev}
}

func (e *writeRefusal) Error() string {
	return storelocale.T(storelocale.KeyStoreSettingsWriteNotStored)
}

// AuthoredCopy lets state.FaultOf preserve the localized refusal sentence.
func (e *writeRefusal) AuthoredCopy() string {
	return e.Error()
}

func (e *writeRefusal) Unwrap() error { return e.cause }

// Raw is the unlocalized text behind the refusal.
func (e *writeRefusal) Raw() string {
	if e.cause != nil {
		return fmt.Sprintf("%s %s: %v", e.method, e.ns, e.cause)
	}
	return fmt.Sprintf("%s %s: the receipt reports namespace %q at revision %v without the submitted values", e.method, e.ns, e.receiptNS, e.receiptRev)
}

// writeRefusalDetail is the raw text behind a refusal, "" for any other error.
func writeRefusalDetail(err error) string {
	if err == nil {
		return ""
	}
	var refusal *writeRefusal
	if errors.As(err, &refusal) {
		return refusal.Raw()
	}
	return ""
}
