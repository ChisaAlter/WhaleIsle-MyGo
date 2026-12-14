package errcopy

import (
	"strings"
	"testing"

	"whaleisle/internal/ui/i18n"
)

type stubCodedErr struct {
	code string
	msg  string
}

func (e stubCodedErr) Error() string       { return e.msg }
func (e stubCodedErr) ErrCopyCode() string { return e.code }

func TestHostTerminalCodedErrors(t *testing.T) {
	cases := []struct {
		err  error
		want Cause
	}{
		{stubCodedErr{code: "HOST_TERMINAL_INPUT_TOO_LARGE", msg: "raw: maxInputBytes"}, CauseHostTerminalInputTooLarge},
		{stubCodedErr{code: "HOST_TERMINAL_UNAVAILABLE", msg: "raw: disconnected"}, CauseHostTerminalUnavailable},
	}

	defer i18n.SetLocale(i18n.DefaultLocale)
	for _, locale := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		i18n.SetLocale(locale)
		for _, tc := range cases {
			if got := Classify(tc.err); got != tc.want {
				t.Errorf("[%s] Classify(%v) = %v, want %v", locale, tc.err, got, tc.want)
			}
			s := Sentence(tc.err)
			if strings.TrimSpace(s) == "" {
				t.Errorf("[%s] Sentence(%v) is empty", locale, tc.err)
			}
			if strings.Contains(s, "raw:") {
				t.Errorf("[%s] Sentence(%v) leaked raw error: %q", locale, tc.err, s)
			}
		}
	}
}
