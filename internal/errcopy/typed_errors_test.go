package errcopy

import (
	"errors"
	"net"
	"strings"
	"testing"

	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/dsh"
	"whaleisle/internal/ui/i18n"
)

func TestSentenceAndUnderUseTypedErrorsAndHTTPStatus(t *testing.T) {
	withLocale(t, i18n.LocaleEN)

	cases := []struct {
		name   string
		err    error
		wantIn string
	}{
		{
			name:   "endpoint not ready sentinel",
			err:    dsh.ErrEndpointNotReady,
			wantIn: "timed out",
		},
		{
			name:   "rpc missing credential code",
			err:    &dsh.Error{Code: "MISSING_CREDENTIAL", Message: "opaque backend msg"},
			wantIn: "API key",
		},
		{
			name:   "http 401",
			err:    &dsh.HTTPError{Op: "session/list", Status: 401, Body: "unauthorized raw"},
			wantIn: "401",
		},
		{
			name:   "http 429",
			err:    &dsh.HTTPError{Op: "session/prompt", Status: 429, Body: "slow down"},
			wantIn: "429",
		},
		{
			name:   "http 502",
			err:    &dsh.HTTPError{Op: "session/list", Status: 502, Body: "bad gateway"},
			wantIn: "502",
		},
		{
			name:   "local dsh http 403 directory access denied maps to permission",
			err:    &dsh.HTTPError{Op: "directoryPicker/list", Status: 403, Body: "directory access denied"},
			wantIn: "permission",
		},
		{
			name:   "pluginrpc archived code",
			err:    &pluginrpc.RPCError{Code: "PROJECT_ARCHIVED", Message: "opaque plugin detail"},
			wantIn: "archived",
		},
		{
			name:   "pluginrpc revert conflict code",
			err:    &pluginrpc.RPCError{Code: "revert_conflict", Message: "opaque conflict path"},
			wantIn: "Refresh",
		},
		{
			name:   "transport error",
			err:    &dsh.TransportError{Op: "session/list", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("opaque")}},
			wantIn: "network",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Sentence(tc.err)
			if !strings.Contains(strings.ToLower(s), strings.ToLower(tc.wantIn)) {
				t.Fatalf("Sentence(%T) = %q, want substring %q", tc.err, s, tc.wantIn)
			}
			u := Under("Loading sessions", tc.err)
			if !strings.Contains(u, "Loading sessions") || !strings.Contains(strings.ToLower(u), strings.ToLower(tc.wantIn)) {
				t.Fatalf("Under(%T) = %q, want lead + %q", tc.err, u, tc.wantIn)
			}
			if strings.Contains(u, "did not finish") {
				t.Fatalf("Under(%T) fell through to CauseUnknown: %q", tc.err, u)
			}
		})
	}
}

type testCodedError struct {
	code string
	raw  string
}

func (e testCodedError) Error() string       { return e.raw }
func (e testCodedError) ErrCopyCode() string { return e.code }

func TestErrCopyCodeInterfaceMapsAllUpdateCodes(t *testing.T) {
	codes := []string{
		"UPDATE_HOST_MISMATCH",
		"UPDATE_RUNTIME_REQUIRED",
		"UPDATE_PLATFORM_UNSUPPORTED",
		"UPDATE_ALREADY_INSTALLED",
		"UPDATE_DELTA_BASE_MISSING",
		"UPDATE_MIRROR_UNAVAILABLE",
		"UPDATE_METADATA_INVALID",
	}
	for _, code := range codes {
		err := testCodedError{code: code, raw: "RAW_SECRET_DETAIL_" + code}
		cause := Classify(err)
		if cause == CauseUnknown {
			t.Fatalf("code %s fell through to CauseUnknown", code)
		}
		withLocale(t, i18n.LocaleEN)
		en := Sentence(err)
		withLocale(t, i18n.LocaleZH)
		zh := Sentence(err)
		if en == "" || zh == "" || en == zh {
			t.Fatalf("code %s locale copy invalid: en=%q zh=%q", code, en, zh)
		}
		if strings.Contains(en, "RAW_SECRET_DETAIL") || strings.Contains(zh, "RAW_SECRET_DETAIL") {
			t.Fatalf("code %s leaked raw error detail: en=%q zh=%q", code, en, zh)
		}
		if got := CauseSentenceIn(i18n.LocaleZH, cause, code); got != zh {
			t.Fatalf("code %s CauseSentenceIn mismatch: %q != %q", code, got, zh)
		}
	}
}
