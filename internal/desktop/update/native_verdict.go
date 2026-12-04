package update

import (
	"errors"
	"runtime"
	"strings"
)

// IncompatibilityKind classifies why a native release cannot be installed
// automatically by the current build.
type IncompatibilityKind uint8

const (
	IncompatNone IncompatibilityKind = iota
	IncompatHostMismatch
	IncompatRuntimeRequired
	IncompatPlatform
	IncompatAlreadyInstalled
	IncompatDeltaBase
	IncompatMissingMirror
	IncompatMetadata
)

// ErrCopyCode returns the stable errcopy code for k, or "" for IncompatNone.
func (k IncompatibilityKind) ErrCopyCode() string {
	switch k {
	case IncompatHostMismatch:
		return "UPDATE_HOST_MISMATCH"
	case IncompatRuntimeRequired:
		return "UPDATE_RUNTIME_REQUIRED"
	case IncompatPlatform:
		return "UPDATE_PLATFORM_UNSUPPORTED"
	case IncompatAlreadyInstalled:
		return "UPDATE_ALREADY_INSTALLED"
	case IncompatDeltaBase:
		return "UPDATE_DELTA_BASE_MISSING"
	case IncompatMissingMirror:
		return "UPDATE_MIRROR_UNAVAILABLE"
	case IncompatMetadata:
		return "UPDATE_METADATA_INVALID"
	default:
		return ""
	}
}

// ValidationError is a structured validation failure whose ErrCopyCode allows
// errcopy and state.FaultOf to map it to localized copy without leaking raw
// validation diagnostics to the UI.
type ValidationError struct {
	Kind   IncompatibilityKind
	Detail string
}

func (e *ValidationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail != "" {
		return e.Detail
	}
	return e.Kind.ErrCopyCode()
}

// ErrCopyCode returns the machine failure code for this validation error.
func (e *ValidationError) ErrCopyCode() string {
	if e == nil {
		return ""
	}
	return e.Kind.ErrCopyCode()
}

// IncompatibilityOf extracts the typed IncompatibilityKind from err, or returns
// IncompatNone if err is nil or carries another error type.
func IncompatibilityOf(err error) IncompatibilityKind {
	var ve *ValidationError
	if errors.As(err, &ve) && ve != nil {
		return ve.Kind
	}
	return IncompatNone
}

// IncompatibilityOrDefault extracts err's typed IncompatibilityKind or falls
// back to fallback when err is non-nil without a typed ValidationError.
func IncompatibilityOrDefault(err error, fallback IncompatibilityKind) IncompatibilityKind {
	if kind := IncompatibilityOf(err); kind != IncompatNone {
		return kind
	}
	if err != nil {
		return fallback
	}
	return IncompatNone
}

// CatalogKind summarizes the overall state of a native release catalog relative
// to the running build.
type CatalogKind string

const (
	CatalogEmpty        CatalogKind = "empty"
	CatalogUpToDate     CatalogKind = "up_to_date"
	CatalogAvailable    CatalogKind = "available"
	CatalogIncompatible CatalogKind = "incompatible"
)

// CatalogVerdict captures the highest published stable release, the highest
// installable stable release (if any), and the primary incompatibility reason
// when newer stable releases exist but cannot be installed automatically.
type CatalogVerdict struct {
	Kind              CatalogKind
	LatestPublished   NativeRelease
	LatestInstallable NativeRelease
	IncompatibleKind  IncompatibilityKind
}

// IsAvailable reports whether this release passed catalog, route, and local
// prerequisite checks and can be selected for download or install.
func (r NativeRelease) IsAvailable() bool {
	return r.UnavailableKind == IncompatNone && r.UnavailableReason == ""
}

func isInstallableRelease(row NativeRelease, requireRuntime bool) bool {
	return row.IsAvailable() && (!requireRuntime || row.RuntimeIncluded)
}

func publishedPreferenceScore(row NativeRelease, requireRuntime bool) int {
	score := 0
	if row.Platform == runtime.GOOS && row.Arch == runtime.GOARCH {
		score += 4
	}
	if !requireRuntime || row.RuntimeIncluded {
		score += 2
	}
	if !row.IsDelta() {
		score++
	}
	return score
}

func betterPublishedCandidate(candidate, current NativeRelease, requireRuntime bool) bool {
	cmp := CompareVersions(candidate.Version, current.Version)
	return cmp > 0 || (cmp == 0 && publishedPreferenceScore(candidate, requireRuntime) > publishedPreferenceScore(current, requireRuntime))
}

func compareInstallableOrder(a, b NativeRelease, goos, arch string) int {
	if cmp := CompareVersions(a.Version, b.Version); cmp != 0 {
		return cmp
	}
	aHost := a.Platform == goos && a.Arch == arch
	bHost := b.Platform == goos && b.Arch == arch
	if aHost != bHost {
		if aHost {
			return 1
		}
		return -1
	}
	if a.RuntimeIncluded != b.RuntimeIncluded {
		if !a.RuntimeIncluded {
			return 1
		}
		return -1
	}
	if aBytes, bBytes := a.DownloadBytes(), b.DownloadBytes(); aBytes != bBytes {
		if aBytes < bBytes {
			return 1
		}
		return -1
	}
	if a.IsDelta() != b.IsDelta() {
		if !a.IsDelta() {
			return 1
		}
		return -1
	}
	return strings.Compare(b.PackageKey(), a.PackageKey())
}

// SummarizeNativeCatalog computes the verdict for pre-annotated catalog rows
// without invoking row.Validate or performing network/disk I/O.
func SummarizeNativeCatalog(rows []NativeRelease, currentVersion string, requireRuntime bool) CatalogVerdict {
	if len(rows) == 0 {
		return CatalogVerdict{Kind: CatalogEmpty}
	}

	var (
		hasNewerStable  bool
		latestPublished NativeRelease
		hasInstallable  bool
		latestInstall   NativeRelease
	)

	for _, row := range rows {
		if row.Prerelease || CompareVersions(row.Version, currentVersion) <= 0 {
			continue
		}
		if !hasNewerStable || betterPublishedCandidate(row, latestPublished, requireRuntime) {
			hasNewerStable = true
			latestPublished = row
		}

		if isInstallableRelease(row, requireRuntime) {
			if !hasInstallable || compareInstallableOrder(row, latestInstall, runtime.GOOS, runtime.GOARCH) > 0 {
				hasInstallable = true
				latestInstall = row
			}
		}
	}

	if !hasNewerStable {
		return CatalogVerdict{Kind: CatalogUpToDate}
	}
	if hasInstallable {
		return CatalogVerdict{
			Kind:              CatalogAvailable,
			LatestPublished:   latestPublished,
			LatestInstallable: latestInstall,
		}
	}

	kind := latestPublished.UnavailableKind
	if kind == IncompatNone {
		if requireRuntime && !latestPublished.RuntimeIncluded {
			kind = IncompatRuntimeRequired
		} else {
			kind = IncompatMetadata
		}
	}
	return CatalogVerdict{
		Kind:             CatalogIncompatible,
		LatestPublished:  latestPublished,
		IncompatibleKind: kind,
	}
}
