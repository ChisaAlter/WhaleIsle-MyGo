package update

import (
	"errors"
	"runtime"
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

func isInstallableRelease(row NativeRelease, requireRuntime bool) bool {
	return row.UnavailableKind == IncompatNone &&
		row.UnavailableReason == "" &&
		(!requireRuntime || row.RuntimeIncluded)
}

func releasePreferenceScore(row NativeRelease) int {
	sameHost := row.Platform == runtime.GOOS && row.Arch == runtime.GOARCH
	fullPkg := !row.IsDelta()
	switch {
	case sameHost && fullPkg:
		return 3
	case sameHost:
		return 2
	case fullPkg:
		return 1
	default:
		return 0
	}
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
		if !hasNewerStable {
			hasNewerStable = true
			latestPublished = row
		} else if cmp := CompareVersions(row.Version, latestPublished.Version); cmp > 0 ||
			(cmp == 0 && releasePreferenceScore(row) > releasePreferenceScore(latestPublished)) {
			latestPublished = row
		}

		if isInstallableRelease(row, requireRuntime) {
			if !hasInstallable {
				hasInstallable = true
				latestInstall = row
			} else if cmp := CompareVersions(row.Version, latestInstall.Version); cmp > 0 ||
				(cmp == 0 && releasePreferenceScore(row) > releasePreferenceScore(latestInstall)) {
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
