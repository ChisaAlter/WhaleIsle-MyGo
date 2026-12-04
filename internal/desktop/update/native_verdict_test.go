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

	availFullRuntime := NativeRelease{
		Feed:            Feed{Version: "0.4.0", Size: 800 << 20},
		Tag:             "v0.4.0",
		Platform:        runtime.GOOS,
		Arch:            runtime.GOARCH,
		PackageKind:     "full",
		RuntimeIncluded: true,
	}
	availShellFull := NativeRelease{
		Feed:            Feed{Version: "0.4.0", Size: 40 << 20},
		Tag:             "v0.4.0",
		Platform:        runtime.GOOS,
		Arch:            runtime.GOARCH,
		PackageKind:     "full",
		RuntimeIncluded: false,
	}
	availShellDelta := NativeRelease{
		Feed:            Feed{Version: "0.4.0", Size: 40 << 20},
		Tag:             "v0.4.0",
		Platform:        runtime.GOOS,
		Arch:            runtime.GOARCH,
		PackageKind:     "delta",
		RuntimeIncluded: false,
		Delta:           &NativeDelta{DownloadSize: 8 << 20},
	}
	gotReady := SummarizeNativeCatalog([]NativeRelease{availFullRuntime, availShellFull, availShellDelta}, "0.3.0", false)
	if gotReady.Kind != CatalogAvailable || gotReady.LatestInstallable.PackageKey() != availShellDelta.PackageKey() {
		t.Fatalf("vendor-ready installable = %+v, want desktop-only delta %q", gotReady.LatestInstallable, availShellDelta.PackageKey())
	}
	gotNoRuntime := SummarizeNativeCatalog([]NativeRelease{availFullRuntime, availShellFull, availShellDelta}, "0.3.0", true)
	if gotNoRuntime.Kind != CatalogAvailable || gotNoRuntime.LatestInstallable.PackageKey() != availFullRuntime.PackageKey() {
		t.Fatalf("require-runtime installable = %+v, want runtime-included %q", gotNoRuntime.LatestInstallable, availFullRuntime.PackageKey())
	}

	delta512 := availShellDelta
	delta512.Size = 40 << 20
	delta512.Delta = &NativeDelta{DownloadSize: 512}
	full512 := availShellFull
	full512.Size = 512
	tieInMem := SummarizeNativeCatalog([]NativeRelease{delta512, full512}, "0.3.0", false)
	if tieInMem.Kind != CatalogAvailable || tieInMem.LatestInstallable.PackageKey() != full512.PackageKey() {
		t.Fatalf("SummarizeNativeCatalog tie picked %q, want full %q", tieInMem.LatestInstallable.PackageKey(), full512.PackageKey())
	}

	equalBytesJSON := []byte(`{
		"schemaVersion": 2,
		"application": "whaleisle-mygo",
		"releases": [
			{
				"version": "0.4.0",
				"packageID": "0.4.0/windows/amd64/delta/desktop/0.3.0/` + strings.Repeat("b", 64) + `",
				"packageKind": "delta",
				"tag": "0.4.0",
				"url": "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/0.4.0/setup.exe",
				"sha256": "` + strings.Repeat("a", 64) + `",
				"size": 1024,
				"platform": "windows",
				"arch": "amd64",
				"format": "nsis",
				"runtimeIncluded": false,
				"delta": {
					"algorithm": "sha256-range-v1",
					"basePackageID": "v0.3.0/windows/amd64/full/desktop",
					"baseVersion": "0.3.0",
					"baseSHA256": "` + strings.Repeat("b", 64) + `",
					"baseSize": 1024,
					"fullPackageID": "0.4.0/windows/amd64/full/desktop",
					"downloadSize": 512,
					"blockMap": {
						"fileSize": 1024,
						"blocks": [
							{"offset": 0, "size": 512, "sha256": "` + strings.Repeat("b", 64) + `"},
							{"offset": 512, "size": 512, "sha256": "` + strings.Repeat("a", 64) + `"}
						]
					}
				}
			},
			{
				"version": "0.4.0",
				"packageID": "0.4.0/windows/amd64/full/desktop",
				"packageKind": "full",
				"tag": "0.4.0",
				"url": "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/0.4.0/setup.exe",
				"sha256": "` + strings.Repeat("a", 64) + `",
				"size": 1024,
				"platform": "windows",
				"arch": "amd64",
				"format": "nsis",
				"runtimeIncluded": false
			},
			{
				"version": "0.4.0",
				"packageID": "v0.4.0/windows/amd64/full/desktop",
				"packageKind": "full",
				"tag": "v0.4.0",
				"url": "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe",
				"sha256": "` + strings.Repeat("c", 64) + `",
				"size": 512,
				"platform": "windows",
				"arch": "amd64",
				"format": "nsis",
				"runtimeIncluded": false
			}
		]
	}`)
	decoded, err := DecodeNativeCatalog(equalBytesJSON, "windows", "amd64")
	if err != nil {
		t.Fatalf("DecodeNativeCatalog equal-bytes catalog failed: %v", err)
	}
	if len(decoded) != 3 {
		t.Fatalf("decoded len = %d, want 3", len(decoded))
	}
	for _, row := range decoded {
		if !row.IsAvailable() {
			t.Fatalf("decoded row %q should be available, got %+v (%s)", row.PackageKey(), row.UnavailableKind, row.UnavailableReason)
		}
	}
	wantKey := "v0.4.0/windows/amd64/full/desktop"
	selectedEqual, err := SelectNativeRelease(decoded, "", "windows", "amd64", false)
	if err != nil {
		t.Fatalf("SelectNativeRelease equal-bytes catalog failed: %v", err)
	}
	if selectedEqual.PackageKey() != wantKey {
		t.Fatalf("SelectNativeRelease picked %q, want %q", selectedEqual.PackageKey(), wantKey)
	}
	reversed := []NativeRelease{decoded[2], decoded[1], decoded[0]}
	selectedReversed, err := SelectNativeRelease(reversed, "", "windows", "amd64", false)
	if err != nil {
		t.Fatalf("SelectNativeRelease on unsorted slice failed: %v", err)
	}
	if selectedReversed.PackageKey() != wantKey {
		t.Fatalf("SelectNativeRelease on unsorted slice picked %q, want %q", selectedReversed.PackageKey(), wantKey)
	}
	verdictEqual := SummarizeNativeCatalog(reversed, "0.3.0", false)
	if verdictEqual.Kind != CatalogAvailable || verdictEqual.LatestInstallable.PackageKey() != wantKey {
		t.Fatalf("SummarizeNativeCatalog picked %q, want %q on equal DownloadBytes tie", verdictEqual.LatestInstallable.PackageKey(), wantKey)
	}

	sameKindA := NativeRelease{
		Feed:        Feed{Version: "0.4.0", URL: "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/0.4.0/setup.exe", SHA256: strings.Repeat("a", 64), Size: 512},
		Tag:         "0.4.0",
		Platform:    "windows",
		Arch:        "amd64",
		Format:      "nsis",
		PackageKind: "full",
	}
	sameKindB := sameKindA
	sameKindB.Tag = "v0.4.0"
	sameKindB.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe"
	wantTieKey := sameKindA.PackageKey()
	for name, perm := range map[string][]NativeRelease{
		"a-first": {sameKindA, sameKindB},
		"b-first": {sameKindB, sameKindA},
	} {
		sel, err := SelectNativeRelease(perm, "", "windows", "amd64", false)
		if err != nil {
			t.Fatalf("%s SelectNativeRelease failed: %v", name, err)
		}
		if sel.PackageKey() != wantTieKey {
			t.Fatalf("%s SelectNativeRelease = %q, want %q", name, sel.PackageKey(), wantTieKey)
		}
		sum := SummarizeNativeCatalog(perm, "0.3.0", false)
		if sum.Kind != CatalogAvailable || sum.LatestInstallable.PackageKey() != wantTieKey {
			t.Fatalf("%s SummarizeNativeCatalog = %q, want %q", name, sum.LatestInstallable.PackageKey(), wantTieKey)
		}
	}
}

func TestStageNativeReleaseReturnsTypedDeltaBaseAndKindOnlyErrors(t *testing.T) {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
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

func TestDecodeNativeCatalogBrokenDeltaPairingIsMetadata(t *testing.T) {
	shaA := strings.Repeat("a", 64)
	shaB := strings.Repeat("b", 64)
	shaC := strings.Repeat("c", 64)

	missingFullJSON := []byte(`{
		"schemaVersion": 2,
		"application": "whaleisle-mygo",
		"releases": [
			{
				"version": "0.4.0",
				"packageID": "v0.4.0/windows/amd64/delta/desktop/0.3.0/` + shaB + `",
				"packageKind": "delta",
				"tag": "v0.4.0",
				"url": "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe",
				"sha256": "` + shaA + `",
				"size": 1024,
				"platform": "windows",
				"arch": "amd64",
				"format": "nsis",
				"runtimeIncluded": false,
				"delta": {
					"algorithm": "sha256-range-v1",
					"basePackageID": "v0.3.0/windows/amd64/full/desktop",
					"baseVersion": "0.3.0",
					"baseSHA256": "` + shaB + `",
					"baseSize": 1024,
					"fullPackageID": "v0.4.0/windows/amd64/full/desktop",
					"downloadSize": 512,
					"blockMap": {
						"fileSize": 1024,
						"blocks": [
							{"offset": 0, "size": 512, "sha256": "` + shaB + `"},
							{"offset": 512, "size": 512, "sha256": "` + shaA + `"}
						]
					}
				}
			}
		]
	}`)
	rows, err := DecodeNativeCatalog(missingFullJSON, "windows", "amd64")
	if err != nil {
		t.Fatalf("DecodeNativeCatalog missing-full delta failed: %v", err)
	}
	if len(rows) != 1 || rows[0].IsAvailable() || rows[0].UnavailableKind != IncompatMetadata {
		t.Fatalf("missing-full delta kind = %+v, want IncompatMetadata", rows)
	}

	mismatchedFullJSON := []byte(`{
		"schemaVersion": 2,
		"application": "whaleisle-mygo",
		"releases": [
			{
				"version": "0.4.0",
				"packageID": "v0.4.0/windows/amd64/full/desktop",
				"packageKind": "full",
				"tag": "v0.4.0",
				"url": "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe",
				"sha256": "` + shaC + `",
				"size": 1024,
				"platform": "windows",
				"arch": "amd64",
				"format": "nsis",
				"runtimeIncluded": false
			},
			{
				"version": "0.4.0",
				"packageID": "v0.4.0/windows/amd64/delta/desktop/0.3.0/` + shaB + `",
				"packageKind": "delta",
				"tag": "v0.4.0",
				"url": "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe",
				"sha256": "` + shaA + `",
				"size": 1024,
				"platform": "windows",
				"arch": "amd64",
				"format": "nsis",
				"runtimeIncluded": false,
				"delta": {
					"algorithm": "sha256-range-v1",
					"basePackageID": "v0.3.0/windows/amd64/full/desktop",
					"baseVersion": "0.3.0",
					"baseSHA256": "` + shaB + `",
					"baseSize": 1024,
					"fullPackageID": "v0.4.0/windows/amd64/full/desktop",
					"downloadSize": 512,
					"blockMap": {
						"fileSize": 1024,
						"blocks": [
							{"offset": 0, "size": 512, "sha256": "` + shaB + `"},
							{"offset": 512, "size": 512, "sha256": "` + shaA + `"}
						]
					}
				}
			}
		]
	}`)
	rowsMismatch, err := DecodeNativeCatalog(mismatchedFullJSON, "windows", "amd64")
	if err != nil {
		t.Fatalf("DecodeNativeCatalog mismatched-full delta failed: %v", err)
	}
	var deltaRow *NativeRelease
	for i := range rowsMismatch {
		if rowsMismatch[i].IsDelta() {
			deltaRow = &rowsMismatch[i]
			break
		}
	}
	if deltaRow == nil || deltaRow.IsAvailable() || deltaRow.UnavailableKind != IncompatMetadata {
		t.Fatalf("mismatched-full delta kind = %+v, want IncompatMetadata", deltaRow)
	}

	platformMismatchJSON := []byte(`{
		"schemaVersion": 2,
		"application": "whaleisle-mygo",
		"releases": [
			{
				"version": "0.4.0",
				"packageID": "v0.4.0/windows/amd64/full/desktop",
				"packageKind": "full",
				"tag": "v0.4.0",
				"url": "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.dmg",
				"sha256": "` + shaA + `",
				"size": 1024,
				"platform": "windows",
				"arch": "amd64",
				"format": "dmg",
				"runtimeIncluded": false
			},
			{
				"version": "0.4.0",
				"packageID": "v0.4.0/windows/amd64/delta/desktop/0.3.0/` + shaB + `",
				"packageKind": "delta",
				"tag": "v0.4.0",
				"url": "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe",
				"sha256": "` + shaA + `",
				"size": 1024,
				"platform": "windows",
				"arch": "amd64",
				"format": "nsis",
				"runtimeIncluded": false,
				"delta": {
					"algorithm": "sha256-range-v1",
					"basePackageID": "v0.3.0/windows/amd64/full/desktop",
					"baseVersion": "0.3.0",
					"baseSHA256": "` + shaB + `",
					"baseSize": 1024,
					"fullPackageID": "v0.4.0/windows/amd64/full/desktop",
					"downloadSize": 512,
					"blockMap": {
						"fileSize": 1024,
						"blocks": [
							{"offset": 0, "size": 512, "sha256": "` + shaB + `"},
							{"offset": 512, "size": 512, "sha256": "` + shaA + `"}
						]
					}
				}
			}
		]
	}`)
	rowsProp, err := DecodeNativeCatalog(platformMismatchJSON, "windows", "amd64")
	if err != nil {
		t.Fatalf("DecodeNativeCatalog propagated-mismatch delta failed: %v", err)
	}
	deltaProp := &NativeRelease{}
	foundProp := false
	for i := range rowsProp {
		if rowsProp[i].IsDelta() {
			*deltaProp = rowsProp[i]
			foundProp = true
			break
		}
	}
	if !foundProp || deltaProp.IsAvailable() || deltaProp.UnavailableKind != IncompatPlatform {
		t.Fatalf("matching unavailable full did not propagate IncompatPlatform: %+v", deltaProp)
	}
}

func TestSelectNativeReleasePreservesTypedValidationError(t *testing.T) {
	shellOnly := nativeFixture()
	shellOnly.RuntimeIncluded = false
	shellOnly.HostSourceCommit = ""
	shellOnly.HostReadinessGuard = ""

	for _, sel := range []string{shellOnly.PackageKey(), ""} {
		_, err := SelectNativeRelease([]NativeRelease{shellOnly}, sel, "windows", "amd64", true)
		if IncompatibilityOf(err) != IncompatRuntimeRequired {
			t.Fatalf("selection %q expected IncompatRuntimeRequired, got %d (%v)", sel, IncompatibilityOf(err), err)
		}
		var coded interface{ ErrCopyCode() string }
		if !errors.As(err, &coded) || coded.ErrCopyCode() != "UPDATE_RUNTIME_REQUIRED" {
			t.Fatalf("selection %q expected UPDATE_RUNTIME_REQUIRED code, got %v", sel, err)
		}
	}

	olderFull := nativeFixture()
	olderFull.Version = "0.2.0"
	olderFull.Tag = "v0.2.0"
	olderFull.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.2.0/setup.exe"
	olderFull.PackageID = olderFull.PackageKey()
	olderFull.UnavailableKind = IncompatAlreadyInstalled
	olderFull.UnavailableReason = "version 0.2.0 is older than 0.3.0"

	newerShell := nativeFixture()
	newerShell.Version = "0.4.0"
	newerShell.Tag = "v0.4.0"
	newerShell.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/setup.exe"
	newerShell.RuntimeIncluded = false
	newerShell.HostSourceCommit = ""
	newerShell.HostReadinessGuard = ""
	newerShell.PackageID = newerShell.PackageKey()

	_, err := SelectNativeRelease([]NativeRelease{olderFull, newerShell}, "", "windows", "amd64", true)
	if IncompatibilityOf(err) != IncompatRuntimeRequired {
		t.Fatalf("competing older full vs newer shell-only expected IncompatRuntimeRequired, got %d (%v)", IncompatibilityOf(err), err)
	}
}
