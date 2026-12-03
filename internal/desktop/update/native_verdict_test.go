package update

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
)

func TestIncompatibilityKindErrCopyCodes(t *testing.T) {
	cases := []struct {
		kind IncompatibilityKind
		code string
	}{
		{IncompatNone, ""},
		{IncompatHostMismatch, "UPDATE_HOST_MISMATCH"},
		{IncompatRuntimeRequired, "UPDATE_RUNTIME_REQUIRED"},
		{IncompatPlatform, "UPDATE_PLATFORM_UNSUPPORTED"},
		{IncompatAlreadyInstalled, "UPDATE_ALREADY_INSTALLED"},
		{IncompatDeltaBase, "UPDATE_DELTA_BASE_MISSING"},
		{IncompatMissingMirror, "UPDATE_MIRROR_UNAVAILABLE"},
		{IncompatMetadata, "UPDATE_METADATA_INVALID"},
	}
	for _, tc := range cases {
		if got := tc.kind.ErrCopyCode(); got != tc.code {
			t.Fatalf("kind %d ErrCopyCode() = %q, want %q", tc.kind, got, tc.code)
		}
	}

	err := &ValidationError{Kind: IncompatHostMismatch, Detail: "raw detail"}
	if IncompatibilityOf(err) != IncompatHostMismatch {
		t.Fatalf("IncompatibilityOf = %d, want IncompatHostMismatch", IncompatibilityOf(err))
	}
	if err.ErrCopyCode() != "UPDATE_HOST_MISMATCH" || err.Error() != "raw detail" {
		t.Fatalf("unexpected ValidationError methods: code=%q err=%q", err.ErrCopyCode(), err.Error())
	}
	if IncompatibilityOf(errors.New("plain")) != IncompatNone {
		t.Fatal("plain error must return IncompatNone")
	}
}

func TestValidateAssignsTypedIncompatibilityKinds(t *testing.T) {
	r := nativeFixture()
	r.HostSourceCommit = "not-a-sha"
	err := r.Validate("windows", "amd64", true)
	if IncompatibilityOf(err) != IncompatHostMismatch {
		t.Fatalf("expected IncompatHostMismatch, got %d (%v)", IncompatibilityOf(err), err)
	}

	r = nativeFixture()
	r.RuntimeIncluded = false
	err = r.Validate("windows", "amd64", true)
	if IncompatibilityOf(err) != IncompatRuntimeRequired {
		t.Fatalf("expected IncompatRuntimeRequired, got %d (%v)", IncompatibilityOf(err), err)
	}

	r = nativeFixture()
	r.Platform = "darwin"
	r.Format = "dmg"
	err = r.Validate("windows", "amd64", false)
	if IncompatibilityOf(err) != IncompatPlatform {
		t.Fatalf("expected IncompatPlatform, got %d (%v)", IncompatibilityOf(err), err)
	}

	err = validateNativeVersionUpgrade("0.2.0", "0.3.0")
	if IncompatibilityOf(err) != IncompatAlreadyInstalled || !strings.Contains(err.Error(), "downgrade") {
		t.Fatalf("unexpected downgrade validation error: kind=%d err=%v", IncompatibilityOf(err), err)
	}
}

func TestSummarizeNativeCatalogVerdicts(t *testing.T) {
	if got := SummarizeNativeCatalog(nil, "0.2.2", false); got.Kind != CatalogEmpty {
		t.Fatalf("empty catalog = %s, want empty", got.Kind)
	}

	preOnly := NativeRelease{Feed: Feed{Version: "0.4.0-rc.1"}, Tag: "v0.4.0-rc.1", Prerelease: true, Platform: runtime.GOOS, Arch: runtime.GOARCH, RuntimeIncluded: true}
	older := NativeRelease{Feed: Feed{Version: "0.2.0"}, Tag: "v0.2.0", Platform: runtime.GOOS, Arch: runtime.GOARCH, RuntimeIncluded: true}
	if got := SummarizeNativeCatalog([]NativeRelease{preOnly, older}, "0.2.2", true); got.Kind != CatalogUpToDate {
		t.Fatalf("older + prerelease = %s, want up_to_date", got.Kind)
	}

	final := NativeRelease{Feed: Feed{Version: "0.3.0"}, Tag: "v0.3.0", Platform: runtime.GOOS, Arch: runtime.GOARCH, Format: "nsis", RuntimeIncluded: false}
	if got := SummarizeNativeCatalog([]NativeRelease{final}, "0.3.0-rc.1", false); got.Kind != CatalogAvailable || got.LatestInstallable.Version != "0.3.0" {
		t.Fatalf("prerelease->final verdict = %+v, want available v0.3.0", got)
	}

	if got := SummarizeNativeCatalog([]NativeRelease{final}, "0.2.2", true); got.Kind != CatalogIncompatible || got.IncompatibleKind != IncompatRuntimeRequired || got.LatestPublished.Version != "0.3.0" {
		t.Fatalf("runtime required verdict = %+v", got)
	}

	delta := NativeRelease{
		Feed:              Feed{Version: "0.4.0"},
		Tag:               "v0.4.0",
		Platform:          runtime.GOOS,
		Arch:              runtime.GOARCH,
		PackageKind:       "delta",
		RuntimeIncluded:   true,
		UnavailableKind:   IncompatDeltaBase,
		UnavailableReason: "no base",
		Delta:             &NativeDelta{Algorithm: "sha256-range-v1"},
	}
	fullHostMismatch := NativeRelease{
		Feed:              Feed{Version: "0.4.0"},
		Tag:               "v0.4.0",
		Platform:          runtime.GOOS,
		Arch:              runtime.GOARCH,
		PackageKind:       "full",
		RuntimeIncluded:   true,
		UnavailableKind:   IncompatHostMismatch,
		UnavailableReason: "host mismatch",
	}
	fullShellOnly := NativeRelease{
		Feed:              Feed{Version: "0.4.0"},
		Tag:               "v0.4.0",
		Platform:          runtime.GOOS,
		Arch:              runtime.GOARCH,
		PackageKind:       "full",
		RuntimeIncluded:   false,
		UnavailableKind:   IncompatRuntimeRequired,
		UnavailableReason: "shell only",
	}
	otherPlatform := NativeRelease{
		Feed:              Feed{Version: "0.4.0"},
		Tag:               "v0.4.0",
		Platform:          "darwin",
		Arch:              "arm64",
		UnavailableKind:   IncompatPlatform,
		UnavailableReason: "wrong os",
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		otherPlatform.Platform = "windows"
		otherPlatform.Arch = "amd64"
	}

	verdict := SummarizeNativeCatalog([]NativeRelease{otherPlatform, delta, fullHostMismatch}, "0.3.0", true)
	if verdict.Kind != CatalogIncompatible || verdict.IncompatibleKind != IncompatHostMismatch || verdict.LatestPublished.PackageKind != "full" {
		t.Fatalf("incompatible priority verdict = %+v", verdict)
	}

	dualVerdict := SummarizeNativeCatalog([]NativeRelease{fullShellOnly, fullHostMismatch}, "0.3.0", true)
	if dualVerdict.Kind != CatalogIncompatible || dualVerdict.IncompatibleKind != IncompatHostMismatch || !dualVerdict.LatestPublished.RuntimeIncluded {
		t.Fatalf("runtime-included package must beat shell-only on requireRuntime=true tie: %+v", dualVerdict)
	}

	if got := SummarizeNativeCatalog([]NativeRelease{otherPlatform, delta}, "0.3.0", true); got.Kind != CatalogIncompatible || got.IncompatibleKind != IncompatDeltaBase {
		t.Fatalf("delta priority verdict = %+v", got)
	}
	if got := SummarizeNativeCatalog([]NativeRelease{otherPlatform}, "0.3.0", true); got.Kind != CatalogIncompatible || got.IncompatibleKind != IncompatPlatform {
		t.Fatalf("platform verdict = %+v", got)
	}
	noMirror := NativeRelease{
		Feed:              Feed{Version: "0.4.0"},
		Tag:               "v0.4.0",
		Platform:          runtime.GOOS,
		Arch:              runtime.GOARCH,
		RuntimeIncluded:   true,
		UnavailableKind:   IncompatMissingMirror,
		UnavailableReason: "no mirror",
	}
	if got := SummarizeNativeCatalog([]NativeRelease{noMirror}, "0.3.0", true); got.Kind != CatalogIncompatible || got.IncompatibleKind != IncompatMissingMirror {
		t.Fatalf("missing mirror verdict = %+v", got)
	}
}

func TestStageNativeReleaseReturnsTypedDeltaBaseAndKindOnlyErrors(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("delta staging test targets windows/amd64")
	}
	kindOnly := nativeFixture()
	kindOnly.UnavailableKind = IncompatHostMismatch
	_, err := StageNativeReleaseWithOptions(context.Background(), kindOnly, NativeStageOptions{DestDir: t.TempDir()})
	if IncompatibilityOf(err) != IncompatHostMismatch {
		t.Fatalf("expected IncompatHostMismatch for kind-only unavailable row, got %v", err)
	}

	delta := nativeFixture()
	delta.PackageKind = "delta"
	delta.PackageID = delta.FullPackageKey()
	delta.Delta = &NativeDelta{
		Algorithm:     "sha256-range-v1",
		BaseVersion:   "1.2.2",
		BaseSHA256:    strings.Repeat("b", 64),
		BaseSize:      512,
		BasePackageID: "v1.2.2/windows/amd64/full/runtime",
		FullPackageID: delta.FullPackageKey(),
		DownloadSize:  128,
		BlockMap:      BlockMapInfo{FileSize: delta.Size, Blocks: []BlockEntry{{Offset: 0, Size: delta.Size, SHA256: strings.Repeat("a", 64)}}},
	}
	delta.PackageID = delta.PackageKey()
	_, err = StageNativeReleaseWithOptions(context.Background(), delta, NativeStageOptions{
		CurrentVersion: "1.2.2",
		CacheDir:       t.TempDir(),
		DestDir:        t.TempDir(),
		RequireRuntime: true,
	})
	if IncompatibilityOf(err) != IncompatDeltaBase {
		t.Fatalf("expected IncompatDeltaBase on missing cached base, got %d (%v)", IncompatibilityOf(err), err)
	}
	var coded interface{ ErrCopyCode() string }
	if !errors.As(err, &coded) || coded.ErrCopyCode() != "UPDATE_DELTA_BASE_MISSING" {
		t.Fatalf("expected UPDATE_DELTA_BASE_MISSING code, got %v", err)
	}
}
