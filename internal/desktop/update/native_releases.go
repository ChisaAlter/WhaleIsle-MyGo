package update

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"whaleisle/internal/hostprovenance"
)

const NativeApplication = "whaleisle-mygo"
const NativeCNBRepository = "ayasealter/WhaleIsleMyGo"
const NativeCatalogAsset = "WhaleIsle-MyGo-releases.json"
const nativeCNBReleasesAPI = "https://cnb.cool/" + NativeCNBRepository + "/-/releases?page_size=100"
const NativeMaxInstallerBytes int64 = 8 << 30

// NativeCatalog deliberately does not accept an Electron release, legacy feed,
// or portable candidate as a native installer. Its entries use the existing
// updater's URL/hash/size fields and add the required compatibility contract.
type NativeCatalog struct {
	SchemaVersion int             `json:"schemaVersion"`
	Application   string          `json:"application"`
	Releases      []NativeRelease `json:"releases"`
}

// NativeDelta is a pinned native range reconstruction recipe. It is separate
// from Feed.BlockMap, which belongs to the legacy untyped updater.
type NativeDelta struct {
	Algorithm     string       `json:"algorithm"`
	BasePackageID string       `json:"basePackageID"`
	BaseVersion   string       `json:"baseVersion"`
	BaseSHA256    string       `json:"baseSHA256"`
	BaseSize      int64        `json:"baseSize"`
	FullPackageID string       `json:"fullPackageID"`
	DownloadSize  int64        `json:"downloadSize"`
	BlockMap      BlockMapInfo `json:"blockMap"`
}

type NativeRelease struct {
	Feed
	PackageID          string              `json:"packageID,omitempty"`
	PackageKind        string              `json:"packageKind,omitempty"`
	DownloadURLs       map[string]string   `json:"downloadURLs,omitempty"`
	Delta              *NativeDelta        `json:"delta,omitempty"`
	DownloadRoute      string              `json:"-"`
	BasePath           string              `json:"-"`
	PublishedAt        string              `json:"publishedAt,omitempty"`
	NotesZH            string              `json:"notesZH,omitempty"`
	NotesEN            string              `json:"notesEN,omitempty"`
	Tag                string              `json:"tag"`
	Platform           string              `json:"platform"`
	Arch               string              `json:"arch"`
	Format             string              `json:"format"`
	Prerelease         bool                `json:"prerelease,omitempty"`
	RuntimeIncluded    bool                `json:"runtimeIncluded"`
	HostSourceCommit   string              `json:"hostSourceCommit,omitempty"`
	HostReadinessGuard string              `json:"hostReadinessGuard,omitempty"`
	UnavailableKind    IncompatibilityKind `json:"-"`
	UnavailableReason  string              `json:"-"`
}

var nativeTag = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func (r NativeRelease) IsDelta() bool { return r.PackageKind == "delta" }

func (r NativeRelease) FullPackageKey() string {
	variant := "desktop"
	if r.RuntimeIncluded {
		variant = "runtime"
	}
	return strings.Join([]string{r.Tag, r.Platform, r.Arch, "full", variant}, "/")
}

// PackageKey identifies the actual variant; a tag alone cannot distinguish a
// desktop installer, a runtime installer and recipes for different bases.
func (r NativeRelease) PackageKey() string {
	key := r.FullPackageKey()
	if r.IsDelta() && r.Delta != nil {
		return strings.Replace(key, "/full/", "/delta/", 1) + "/" + r.Delta.BaseVersion + "/" + strings.ToLower(r.Delta.BaseSHA256)
	}
	return key
}

func (r NativeRelease) DownloadBytes() int64 {
	if r.IsDelta() && r.Delta != nil {
		return r.Delta.DownloadSize
	}
	return r.Size
}

func nativeRoute(route string) string {
	switch strings.ToLower(strings.TrimSpace(route)) {
	case "", "github":
		return "github"
	case "gitee", "cnb":
		return "cnb"
	default:
		return strings.ToLower(strings.TrimSpace(route))
	}
}

func nativeInstallerURL(raw, tag, format string) error {
	u, err := nativeHTTPS(raw)
	if err != nil {
		return err
	}
	suffix := ".exe"
	if format == "dmg" {
		suffix = ".dmg"
	}
	if !strings.HasSuffix(strings.ToLower(u.Path), suffix) || u.RawQuery != "" {
		return fmt.Errorf("native release must reference a pinned installer")
	}
	host := normalizedURLHost(u)
	if host == "github.com" {
		prefix := "/ChisaAlter/WhaleIsle-MyGo/releases/download/" + tag + "/"
		if !strings.HasPrefix(u.Path, prefix) || path.Base(u.Path) == "." || strings.Contains(strings.TrimPrefix(u.Path, prefix), "/") {
			return fmt.Errorf("installer is not pinned to the selected MyGo release tag")
		}
	}
	if host == "cnb.cool" {
		prefix := "/" + NativeCNBRepository + "/-/releases/download/" + tag + "/"
		if !strings.HasPrefix(u.Path, prefix) || path.Base(u.Path) == "." || strings.Contains(strings.TrimPrefix(u.Path, prefix), "/") {
			return fmt.Errorf("installer is not pinned to the selected MyGo CNB release tag")
		}
	}
	return nil
}

// NativeCatalogURL honors explicit route configuration, never the Electron repo.
// An existing update-feed URL may supply this envelope too; legacy JSON is
// rejected rather than guessing that an arbitrary .exe contains MyGo/Host.
func NativeCatalogURL(route string) (string, error) {
	for _, key := range []string{"WHALEISLE_RELEASE_CATALOG", EnvFeedURL} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value, nil
		}
	}
	switch strings.ToLower(strings.TrimSpace(route)) {
	case "", "github":
		for _, key := range []string{"WHALEISLE_RELEASE_CATALOG_GITHUB", EnvFeedURLGithub} {
			if value := strings.TrimSpace(os.Getenv(key)); value != "" {
				return value, nil
			}
		}
		return "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/latest/download/" + NativeCatalogAsset, nil
	case "cnb", "gitee":
		for _, key := range []string{"WHALEISLE_RELEASE_CATALOG_CNB", EnvFeedURLCNB} {
			if value := strings.TrimSpace(os.Getenv(key)); value != "" {
				return value, nil
			}
		}
		return nativeCNBReleasesAPI, nil
	default:
		return "", fmt.Errorf("unsupported native release route")
	}
}

func nativeHTTPS(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("native release metadata and assets require HTTPS without credentials")
	}
	return u, nil
}

// Validate binds version, tag, architecture, installer and Host provenance. A
// first runtime installation must use the full native NSIS package, not an
// Electron setup, component binary, source ZIP or unverified portable candidate.
func (r NativeRelease) Validate(goos, arch string, requireRuntime bool) error {
	if !nativeTag.MatchString(r.Tag) || strings.TrimSpace(r.Version) == "" || strings.TrimSpace(r.Version) != r.Version {
		return &ValidationError{Kind: IncompatMetadata, Detail: "release is missing a valid tag or version"}
	}
	if r.Tag != r.Version && r.Tag != "v"+r.Version && r.Tag != "mygo-v"+r.Version {
		return &ValidationError{Kind: IncompatMetadata, Detail: "release tag does not identify its declared version"}
	}
	if r.Platform != goos || r.Arch != arch || !((r.Platform == "windows" && r.Format == "nsis") || (r.Platform == "darwin" && r.Format == "dmg")) {
		return &ValidationError{Kind: IncompatPlatform, Detail: fmt.Sprintf("no compatible MyGo native installer for %s/%s", goos, arch)}
	}
	if r.Arch != "amd64" && r.Arch != "arm64" {
		return &ValidationError{Kind: IncompatPlatform, Detail: "unsupported native installer architecture"}
	}
	hash, err := hex.DecodeString(r.SHA256)
	if err != nil || len(hash) != 32 || r.Size <= 0 || r.Size > NativeMaxInstallerBytes {
		return &ValidationError{Kind: IncompatMetadata, Detail: "native installer requires SHA-256 and a bounded exact size"}
	}
	if r.PackageKind != "" && r.PackageKind != "full" && r.PackageKind != "delta" {
		return &ValidationError{Kind: IncompatMetadata, Detail: "unsupported native package kind"}
	}
	if r.PackageID != "" && r.PackageID != r.PackageKey() {
		return &ValidationError{Kind: IncompatMetadata, Detail: "native package identity does not match its target and variant"}
	}
	if err := nativeInstallerURL(r.URL, r.Tag, r.Format); err != nil {
		return &ValidationError{Kind: IncompatMetadata, Detail: err.Error()}
	}
	for route, address := range r.DownloadURLs {
		if route != "github" && route != "cnb" {
			return &ValidationError{Kind: IncompatMetadata, Detail: "unsupported native mirror route"}
		}
		if err := nativeInstallerURL(address, r.Tag, r.Format); err != nil {
			return &ValidationError{Kind: IncompatMetadata, Detail: err.Error()}
		}
	}
	if r.IsDelta() {
		d := r.Delta
		if r.Platform != "windows" || d == nil || d.Algorithm != "sha256-range-v1" {
			return &ValidationError{Kind: IncompatMetadata, Detail: "unsupported native delta reconstruction contract"}
		}
		digest, err := hex.DecodeString(d.BaseSHA256)
		if err != nil || len(digest) != 32 || d.BaseSize <= 0 || d.BaseSize > NativeMaxInstallerBytes || strings.TrimSpace(d.BaseVersion) == "" || d.BaseVersion != strings.TrimSpace(d.BaseVersion) || d.BaseVersion == r.Version || d.BasePackageID == "" || d.FullPackageID != r.FullPackageKey() {
			return &ValidationError{Kind: IncompatMetadata, Detail: "native delta requires an exact base identity and matching full package"}
		}
		if d.BlockMap.FileSize != r.Size || len(d.BlockMap.Blocks) == 0 || d.DownloadSize < 0 || d.DownloadSize >= r.Size {
			return &ValidationError{Kind: IncompatMetadata, Detail: "native delta must reuse bytes and reconstruct the complete installer"}
		}
		var end int64
		for _, b := range d.BlockMap.Blocks {
			digest, err := hex.DecodeString(b.SHA256)
			if err != nil || len(digest) != 32 || b.Offset != end || b.Size <= 0 || b.Size > maxRangeBytes || b.Size > r.Size-end {
				return &ValidationError{Kind: IncompatMetadata, Detail: "native delta block map must cover the installer exactly"}
			}
			end += b.Size
		}
		if end != r.Size {
			return &ValidationError{Kind: IncompatMetadata, Detail: "native delta block map is incomplete"}
		}
	} else if r.Delta != nil {
		return &ValidationError{Kind: IncompatMetadata, Detail: "full package cannot carry a delta recipe"}
	}
	if requireRuntime && !r.RuntimeIncluded {
		return &ValidationError{Kind: IncompatRuntimeRequired, Detail: "selected release is shell-only and cannot install the Host runtime"}
	}
	if r.RuntimeIncluded {
		if err := hostprovenance.ValidateCatalogHostProvenance(r.Platform, r.HostSourceCommit, r.HostReadinessGuard); err != nil {
			return &ValidationError{Kind: IncompatHostMismatch, Detail: err.Error()}
		}
	}
	return nil
}

func DecodeNativeCatalog(body []byte, goos, arch string) ([]NativeRelease, error) {
	var catalog NativeCatalog
	if err := json.Unmarshal(body, &catalog); err != nil {
		return nil, fmt.Errorf("invalid native release catalog: %w", err)
	}
	if (catalog.SchemaVersion != 1 && catalog.SchemaVersion != 2) || catalog.Application != NativeApplication {
		return nil, fmt.Errorf("release manifest is not a WhaleIsle-MyGo native catalog; Electron and legacy feeds cannot install this runtime")
	}
	if len(catalog.Releases) > 500 {
		return nil, fmt.Errorf("native release catalog exceeds 500 entries")
	}
	seen := map[string]bool{}
	rows := append([]NativeRelease(nil), catalog.Releases...)
	for i := range rows {
		r := &rows[i]
		key := r.PackageKey()
		if catalog.SchemaVersion == 1 {
			key = r.Tag + "/" + r.Platform + "/" + r.Arch
		}
		if catalog.SchemaVersion == 2 && (r.PackageID == "" || r.PackageKind == "") {
			return nil, fmt.Errorf("native v2 catalog requires package identities and kinds")
		}
		if seen[key] {
			return nil, fmt.Errorf("native release catalog contains duplicate package %s", key)
		}
		seen[key] = true
		if err := r.Validate(goos, arch, false); err != nil {
			r.UnavailableKind = IncompatibilityOrDefault(err, IncompatMetadata)
			r.UnavailableReason = err.Error()
		}
	}
	// Each recipe must reconstruct the same pinned bytes and runtime variant as
	// an available full entry. If it cannot, the full entry remains usable.
	full := map[string]NativeRelease{}
	for _, r := range rows {
		if !r.IsDelta() {
			full[r.PackageKey()] = r
		}
	}
	for i := range rows {
		r := &rows[i]
		if !r.IsDelta() || !r.IsAvailable() {
			continue
		}
		target, ok := full[r.Delta.FullPackageID]
		matches := ok && target.Version == r.Version && target.Size == r.Size &&
			strings.EqualFold(target.SHA256, r.SHA256) && target.RuntimeIncluded == r.RuntimeIncluded &&
			target.HostSourceCommit == r.HostSourceCommit && target.HostReadinessGuard == r.HostReadinessGuard
		if !matches || !target.IsAvailable() {
			kind := IncompatMetadata
			if matches && !target.IsAvailable() && target.UnavailableKind != IncompatNone {
				kind = target.UnavailableKind
			}
			r.UnavailableKind = kind
			r.UnavailableReason = "native delta has no matching full installer"
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Prerelease != rows[j].Prerelease {
			return !rows[i].Prerelease
		}
		return compareInstallableOrder(rows[i], rows[j], goos, arch) > 0
	})
	return rows, nil
}

// CatalogHTTPError preserves the response class for background retry policy.
type CatalogHTTPError struct{ StatusCode int }

func (e *CatalogHTTPError) Error() string {
	return fmt.Sprintf("MyGo release catalog HTTP %d; a compatible published native installer is required", e.StatusCode)
}

type cnbReleaseAsset struct {
	Name        string `json:"name"`
	URL         string `json:"browser_download_url"`
	DownloadURL string `json:"download_url"`
	Size        int64  `json:"size"`
}

func (a cnbReleaseAsset) address() string {
	if v := strings.TrimSpace(a.URL); v != "" {
		return v
	}
	return strings.TrimSpace(a.DownloadURL)
}

type cnbRelease struct {
	Tag        string            `json:"tag_name"`
	Draft      bool              `json:"draft"`
	Prerelease bool              `json:"prerelease"`
	Assets     []cnbReleaseAsset `json:"assets"`
}

func isCNBCoolHost(u *url.URL) bool {
	host := normalizedURLHost(u)
	return host == "cnb.cool" || strings.HasSuffix(host, ".cnb.cool")
}

func cnbReleaseTagVersion(tag string) string {
	v := strings.TrimSpace(tag)
	v = strings.TrimPrefix(v, "mygo-v")
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return v
}

func cnbReleaseNewer(candidate, current cnbRelease) bool {
	if candidate.Prerelease != current.Prerelease {
		return !candidate.Prerelease
	}
	cv, cur := cnbReleaseTagVersion(candidate.Tag), cnbReleaseTagVersion(current.Tag)
	if isComparableVersion(cv) && isComparableVersion(cur) {
		return CompareVersions(cv, cur) > 0
	}
	return false
}

func discoverCNBCatalogURL(ctx context.Context, client *http.Client, endpoint string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.cnb.api+json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", &CatalogHTTPError{StatusCode: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil {
		return "", err
	}
	if len(body) > 2<<20 {
		return "", fmt.Errorf("native CNB releases list exceeds size limit")
	}
	var releases []cnbRelease
	if err := json.Unmarshal(body, &releases); err != nil {
		return "", fmt.Errorf("invalid CNB releases response: %w", err)
	}
	var picked *cnbRelease
	pickedURL := ""
	for i := range releases {
		r := &releases[i]
		if r.Draft {
			continue
		}
		assetURL := ""
		for _, a := range r.Assets {
			if a.Name == NativeCatalogAsset {
				if addr := a.address(); addr != "" {
					assetURL = addr
					break
				}
			}
		}
		if assetURL == "" {
			continue
		}
		if picked == nil || cnbReleaseNewer(*r, *picked) {
			picked = r
			pickedURL = assetURL
		}
	}
	if picked == nil || pickedURL == "" {
		return "", fmt.Errorf("no published MyGo native release catalog (%s) found on CNB", NativeCatalogAsset)
	}
	u, err := nativeHTTPS(pickedURL)
	if err != nil {
		return "", err
	}
	if !isCNBCoolHost(u) {
		return "", fmt.Errorf("CNB release catalog asset must be hosted on cnb.cool")
	}
	return pickedURL, nil
}

// ListNativeReleases fetches once and returns immutable pinned entries. Selection
// installs that exact entry; a subsequent moving "latest" cannot change it.
func ListNativeReleases(ctx context.Context, route string) ([]NativeRelease, error) {
	address, err := NativeCatalogURL(route)
	if err != nil {
		return nil, err
	}
	if _, err := nativeHTTPS(address); err != nil {
		return nil, err
	}
	client := nativeHTTPClient(20 * time.Second)
	if address == nativeCNBReleasesAPI {
		address, err = discoverCNBCatalogURL(ctx, client, address)
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &CatalogHTTPError{StatusCode: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(body) > 2<<20 {
		return nil, fmt.Errorf("native catalog exceeds size limit")
	}
	rows, err := DecodeNativeCatalog(body, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, err
	}
	selectedRoute := nativeRoute(route)
	for i := range rows {
		r := &rows[i]
		r.DownloadRoute = selectedRoute
		if len(r.DownloadURLs) == 0 {
			continue
		} // Legacy route-specific catalog.
		address, ok := r.DownloadURLs[selectedRoute]
		if !ok {
			if r.IsAvailable() {
				r.UnavailableKind = IncompatMissingMirror
				r.UnavailableReason = "selected route has no mirror for this exact native package"
			}
			continue
		}
		r.URL = address
	}
	return rows, nil
}

func nativeHTTPClient(timeout time.Duration) *http.Client {
	return hardenDownloadClient(nil, timeout)
}

// NativeStageOptions supplies the persisted base cache and running version.
// A missing/mismatched base never creates a delta-ready state.
type NativeStageOptions struct {
	Resume         bool
	CurrentVersion string
	CacheDir       string
	RequireRuntime bool
	DestDir        string
	OnProgress     func(int64, int64)
	// OnPhase runs on the staging goroutine. No ready phase is published after
	// cancellation or before size/hash/blockmap/signature checks complete.
	OnPhase func(StagePhase)
}

func StageNativeRelease(ctx context.Context, release NativeRelease, requireRuntime bool, destDir string, onProgress func(int64, int64)) (ApplyResult, error) {
	return StageNativeReleaseWithOptions(ctx, release, NativeStageOptions{RequireRuntime: requireRuntime, DestDir: destDir, OnProgress: onProgress})
}

func isComparableVersion(v string) bool {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	if v == "" {
		return false
	}
	hasDigit := false
	for i := 0; i < len(v); i++ {
		if v[i] >= '0' && v[i] <= '9' {
			hasDigit = true
		} else if v[i] != '.' {
			return false
		}
	}
	return hasDigit
}

func validateNativeVersionUpgrade(candidate, current string) error {
	if !isComparableVersion(current) || !isComparableVersion(candidate) {
		return nil
	}
	if CompareVersions(candidate, current) < 0 {
		return &ValidationError{
			Kind:   IncompatAlreadyInstalled,
			Detail: fmt.Sprintf("native release %s is older than current version %s; version downgrades are not allowed", candidate, current),
		}
	}
	return nil
}

func nativeSignatureRequired(publisher string) bool {
	if strings.TrimSpace(publisher) != "" {
		return true
	}
	raw, set := os.LookupEnv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE")
	v := strings.TrimSpace(raw)
	if set {
		if v == "0" || strings.EqualFold(v, "false") || strings.EqualFold(v, "no") {
			return false
		}
		if v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes") {
			return true
		}
		if v != "" {
			// An unrecognized explicit policy must not silently disable checks.
			return true
		}
	}
	// Windows releases intentionally ship without Authenticode. Exact size,
	// SHA-256, release identity and HTTPS source checks remain mandatory.
	// Other platform defaults and explicit signature policies stay unchanged.
	return runtime.GOOS != "windows"
}

func StageNativeReleaseWithOptions(ctx context.Context, release NativeRelease, opt NativeStageOptions) (ApplyResult, error) {
	if !release.IsAvailable() {
		kind := release.UnavailableKind
		if kind == IncompatNone {
			kind = IncompatMetadata
		}
		return ApplyResult{}, &ValidationError{Kind: kind, Detail: release.UnavailableReason}
	}
	if err := validateNativeVersionUpgrade(release.Version, opt.CurrentVersion); err != nil {
		return ApplyResult{}, err
	}
	if err := release.Validate(runtime.GOOS, runtime.GOARCH, opt.RequireRuntime); err != nil {
		return ApplyResult{}, err
	}
	publisher := strings.TrimSpace(os.Getenv("WHALEISLE_UPDATE_PUBLISHER"))
	requireSignature := nativeSignatureRequired(publisher)
	client := nativeHTTPClient(30 * time.Minute)
	var result ApplyResult
	var err error
	if release.IsDelta() {
		reportStagePhase(ctx, opt.OnPhase, StageVerifying)
		base, baseErr := nativeCachedBase(release, opt.CurrentVersion, opt.CacheDir, true)
		if baseErr != nil {
			return ApplyResult{}, &ValidationError{
				Kind:   IncompatDeltaBase,
				Detail: fmt.Sprintf("native delta unavailable: %v; select the full package", baseErr),
			}
		}
		result, err = ApplyBlockPatchOpts(ctx, PatchOptions{Resume: opt.Resume, OldPath: base, Feed: release.Feed, BlockMap: release.Delta.BlockMap, DestDir: opt.DestDir,
			HTTPClient: client, RequireSignature: requireSignature, ExpectedPublisher: publisher, MaxBytes: NativeMaxInstallerBytes, OnProgress: opt.OnProgress, OnPhase: opt.OnPhase})
	} else {
		result, err = DownloadAndStageOpts(ctx, StageOptions{Resume: opt.Resume, ReleaseURL: release.URL, DestDir: opt.DestDir, HTTPClient: client,
			ExpectSHA256: release.SHA256, ExpectSize: release.Size, MaxBytes: NativeMaxInstallerBytes, OnProgress: opt.OnProgress, OnPhase: opt.OnPhase, RequireSignature: requireSignature, ExpectedPublisher: publisher})
	}
	if err != nil {
		return ApplyResult{}, err
	}
	if err = ctx.Err(); err != nil {
		_ = os.Remove(result.Path)
		return ApplyResult{}, err
	}
	if opt.CacheDir != "" {
		if cacheErr := cacheNativeInstaller(ctx, release, result, opt.CacheDir); cacheErr != nil {
			result.Message += "; native base cache unavailable: " + cacheErr.Error() + "; future updates can use a full package"
		}
	}
	reportStagePhase(ctx, opt.OnPhase, StageReady)
	return result, nil
}

// PrepareNativeReleases annotates actual delta eligibility after reading a
// catalog. The complete cached base hash is checked again when staging begins.
func PrepareNativeReleases(rows []NativeRelease, currentVersion, cacheDir string) []NativeRelease {
	out := append([]NativeRelease(nil), rows...)
	for i := range out {
		r := &out[i]
		if err := validateNativeVersionUpgrade(r.Version, currentVersion); err != nil && r.IsAvailable() {
			r.UnavailableKind = IncompatibilityOrDefault(err, IncompatAlreadyInstalled)
			r.UnavailableReason = err.Error()
		}
		if !r.IsDelta() || !r.IsAvailable() {
			continue
		}
		base, err := nativeCachedBase(*r, currentVersion, cacheDir, false)
		if err != nil {
			r.UnavailableKind = IncompatDeltaBase
			r.UnavailableReason = err.Error() + "; use the full package"
		} else {
			r.BasePath = base
		}
	}
	return out
}

// SelectNativeReleaseForVersion selects a release matching selection while
// rejecting releases older than currentVersion.
func SelectNativeReleaseForVersion(rows []NativeRelease, selection, currentVersion, goos, arch string, requireRuntime bool) (NativeRelease, error) {
	rel, err := SelectNativeRelease(rows, selection, goos, arch, requireRuntime)
	if err != nil {
		return NativeRelease{}, err
	}
	if err := validateNativeVersionUpgrade(rel.Version, currentVersion); err != nil {
		return NativeRelease{}, err
	}
	return rel, nil
}

func SelectNativeRelease(rows []NativeRelease, selection, goos, arch string, requireRuntime bool) (NativeRelease, error) {
	var best NativeRelease
	found := false
	var matchErr error
	matchScore := -1
	matchVersion := ""
	for _, r := range rows {
		if selection != "" && selection != r.PackageKey() && selection != r.Tag {
			continue
		}
		if selection == "" && r.Prerelease {
			continue
		}
		var rowErr error
		if !r.IsAvailable() {
			kind := r.UnavailableKind
			if kind == IncompatNone {
				kind = IncompatMetadata
			}
			rowErr = &ValidationError{Kind: kind, Detail: r.UnavailableReason}
		} else {
			rowErr = r.Validate(goos, arch, requireRuntime)
		}
		if rowErr != nil {
			score := 0
			if selection != "" && r.PackageKey() == selection {
				score += 16
			}
			if IncompatibilityOf(rowErr) != IncompatAlreadyInstalled {
				score += 8
			}
			if r.Platform == goos && r.Arch == arch {
				score += 4
			}
			if requireRuntime && r.RuntimeIncluded {
				score += 2
			}
			if !r.IsDelta() {
				score++
			}
			if score > matchScore || (score == matchScore && CompareVersions(r.Version, matchVersion) > 0) {
				matchErr = rowErr
				matchScore = score
				matchVersion = r.Version
			}
			continue
		}
		if !found || compareInstallableOrder(r, best, goos, arch) > 0 {
			best = r
			found = true
		}
	}
	if found {
		return best, nil
	}
	if matchErr != nil {
		return NativeRelease{}, matchErr
	}
	return NativeRelease{}, fmt.Errorf("no compatible native package for this selection; a full runtime package is required when Host is missing")
}

func NativeInstallerCacheDir(updatesDir string) string {
	return filepath.Join(updatesDir, "native-cache")
}
