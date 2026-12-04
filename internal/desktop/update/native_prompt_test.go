package update

import (
	"strings"
	"testing"
)

func TestNativeReleasePromptReviewOnly(t *testing.T) {
	full := NativeRelease{Feed: Feed{Version: "2.0", Notes: "fixture release notes", Size: 2 << 20}, Tag: "v2", Platform: "windows", Arch: "amd64", PackageKind: "full", RuntimeIncluded: true}
	shellOnly := full
	shellOnly.RuntimeIncluded = false
	delta := full
	delta.PackageKind = "delta"
	delta.Delta = &NativeDelta{BaseVersion: "1.0", DownloadSize: 1 << 20}
	blocked := delta
	blocked.Delta = &NativeDelta{BaseVersion: "blocked"}
	blocked.UnavailableReason = "missing base"
	kindBlocked := delta
	kindBlocked.Delta = &NativeDelta{BaseVersion: "kindblocked"}
	kindBlocked.UnavailableKind = IncompatDeltaBase
	got := NativeReleasePrompt("1.0", full, []NativeRelease{full, shellOnly, delta, blocked, kindBlocked}, true, false)
	for _, want := range []string{"Current version: 1.0", "Available version: 2.0", "Full", "Delta (from 1.0)", "2.0 MiB", "fixture release notes", "Nothing is downloaded or installed now"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if strings.Contains(got, "desktop only") {
		t.Fatal("shell-only option advertised while runtime required")
	}
	for _, rejected := range []string{"blocked", "kindblocked"} {
		if strings.Contains(got, rejected) {
			t.Fatalf("unavailable delta advertised: %s", rejected)
		}
	}
	if gotBoth := NativeReleasePrompt("1.0", full, []NativeRelease{full, shellOnly}, false, false); !strings.Contains(gotBoth, "desktop only") {
		t.Fatal("shell-only option omitted when runtime not required")
	}
	full.Notes = strings.Repeat("鲸", 3100)
	got = NativeReleasePrompt("1.0", full, nil, false, true)
	if !strings.Contains(got, "完整说明见版本页") {
		t.Fatal("long notes truncation not disclosed")
	}
}
