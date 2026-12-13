package errcopy

import (
	"strings"
	"testing"

	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/ui/i18n"
)

func TestWorkspaceFSTypedErrors(t *testing.T) {
	cases := []struct {
		err  error
		want Cause
	}{
		{workspacefs.ErrInvalidPath, CauseWorkspaceFSInvalidPath},
		{workspacefs.ErrGitMetadata, CauseWorkspaceFSGitMetadata},
		{workspacefs.ErrRootTarget, CauseWorkspaceFSRootTarget},
		{workspacefs.ErrRootChanged, CauseWorkspaceFSRootChanged},
		{workspacefs.ErrAlreadyExists, CauseWorkspaceFSAlreadyExists},
		{workspacefs.ErrNotFound, CauseNotFound},
		{workspacefs.ErrSymlinkEscape, CauseWorkspaceFSSymlinkEscape},
		{workspacefs.ErrRenameIntoSelf, CauseWorkspaceFSRenameIntoSelf},
		{workspacefs.ErrPermission, CausePermission},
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
			if strings.Contains(s, "workspacefs:") {
				t.Errorf("[%s] Sentence(%v) leaked raw error: %q", locale, tc.err, s)
			}
		}
	}
}
