package main

import (
	"bytes"
	"runtime"
	"strings"
	"testing"
)

func TestRunRejectsInvalidInvocation(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"--invalid-flag-for-test"}, strings.NewReader(""), &out, &errOut)
	if code != 1 {
		t.Fatalf("run(invalid flag) = %d, want 1 (stdout=%q stderr=%q)", code, out.String(), errOut.String())
	}
	if strings.TrimSpace(errOut.String()) == "" {
		t.Fatal("expected diagnostic error message on stderr")
	}
	if (runtime.GOOS != "windows" && runtime.GOOS != "linux") || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		if !strings.Contains(errOut.String(), "interactive AppContainer preview requires Windows amd64 or arm64") {
			t.Fatalf("unexpected unsupported-platform message: %q", errOut.String())
		}
	}
}
