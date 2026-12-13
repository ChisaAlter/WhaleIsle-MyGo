package components

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"whaleisle/internal/desktop/update"
	"whaleisle/internal/store/storelocale"
)

const bridgeAsset = "WhaleBridge-win32-x64.exe"
const bridgeManifest = "WhaleBridge-component.json"
const bridgeManifestSig = bridgeManifest + ".sig"
const bridgeGitHubReleases = "https://github.com/ChisaAlter/WhaleBridge/releases"

var componentInstallMu sync.Mutex
var bridgeVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
var bridgeHash = regexp.MustCompile(`^[a-f0-9]{64}$`)

type bridgeSpec struct {
	Asset  string `json:"asset"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type bridgeReleaseManifest struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Version     string                `json:"version"`
	Description string                `json:"description"`
	License     string                `json:"license"`
	Platforms   map[string]bridgeSpec `json:"platforms"`
}
type bridgeReleaseAsset struct {
	Name        string `json:"name"`
	URL         string `json:"browser_download_url"`
	DownloadURL string `json:"download_url"`
	Size        int64  `json:"size"`
}

func (a bridgeReleaseAsset) address() string {
	if a.URL != "" {
		return a.URL
	}
	return a.DownloadURL
}

type bridgeRelease struct {
	Tag        string               `json:"tag_name"`
	Draft      bool                 `json:"draft"`
	Prerelease bool                 `json:"prerelease"`
	Assets     []bridgeReleaseAsset `json:"assets"`
}

// InstallWhaleBridge installs verified bytes only. It never executes the component,
// edits credentials, or replaces an existing version. Starting remains explicit.
func InstallWhaleBridge(ctx context.Context, userData, route string) error {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return errors.New(storelocale.T(storelocale.KeyStoreComponentsTheFirstWhalebridgeReleaseSupportsWindo))
	}
	endpoint, err := bridgeReleaseEndpoint(route)
	if err != nil {
		return err
	}
	return installBridge(ctx, userData, endpoint, bridgeHardenedHTTPClient(&http.Client{Timeout: 5 * time.Minute}, 5*time.Minute), false)
}

func bridgeReleaseEndpoint(route string) (string, error) {
	endpoint := bridgeGitHubReleases + "/latest/download/" + bridgeManifest
	switch strings.ToLower(strings.TrimSpace(route)) {
	case "", "github":
	case "cnb", "gitee":
		endpoint = "https://cnb.cool/ayasealter/WhaleIsle/-/releases?page_size=100"
	default:
		return "", errors.New(storelocale.T(storelocale.KeyStoreComponentsUnknownComponentDownloadChannel))
	}
	return endpoint, nil
}

func installBridge(ctx context.Context, userData, endpoint string, client *http.Client, fixture bool) error {
	if !componentInstallMu.TryLock() {
		return errors.New(storelocale.T(storelocale.KeyStoreComponentsAComponentInstallIsAlreadyRunning))
	}
	defer componentInstallMu.Unlock()
	client = bridgeHardenedHTTPClient(client, 5*time.Minute)
	root := filepath.Join(userData, "components", "whalebridge")
	for _, dir := range []string{filepath.Join(userData, "components"), root, filepath.Join(root, "versions")} {
		if _, err := os.Lstat(dir); err == nil {
			if _, safeErr := lstatNotReparse(dir); safeErr != nil {
				return safeErr
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	// Do not use this first-install path to replace a Host-dependent running component.
	// Existing installs must go through the separately protected lifecycle workflow.
	for _, name := range []string{"installed.json", filepath.Join("data", "state.json")} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			return errors.New(storelocale.T(storelocale.KeyStoreComponentsWhalebridgeAlreadyHasInstallOrRunRecor))
		}
	}
	entries, err := os.ReadDir(filepath.Join(root, "versions"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			return errors.New(storelocale.T(storelocale.KeyStoreComponentsWhalebridgeAlreadyHasAVersionAFirstIn))
		}
	}
	m, binaryAsset, err := resolveBridgeRelease(ctx, endpoint, client, fixture)
	if err != nil {
		return err
	}
	target, err := stageBridgeRelease(ctx, root, m, binaryAsset, client, fixture)
	if err != nil {
		return err
	}

	record, err := json.Marshal(installedFile{Version: m.Version})
	if err != nil {
		_ = os.RemoveAll(target)
		return err
	}
	if err := bridgeWriteNewRecord(root, record); err != nil {
		_ = os.RemoveAll(target)
		return err
	}
	return nil
}

func resolveBridgeRelease(ctx context.Context, endpoint string, client *http.Client, fixture bool) (m bridgeReleaseManifest, binaryAsset bridgeReleaseAsset, err error) {
	latestSuffix := "/latest/download/" + bridgeManifest
	if strings.HasSuffix(endpoint, latestSuffix) {
		// Fetch latest metadata once, then pin payload to that validated version.
		// No GitHub REST quota is used and a moving latest cannot mix releases.
		if err := bridgeSignedManifest(ctx, client, endpoint, "", &m, fixture); err != nil {
			return m, binaryAsset, err
		}
		if err := validateBridgeManifest(m); err != nil {
			return m, binaryAsset, err
		}
		binaryAsset = bridgeReleaseAsset{Name: bridgeAsset, URL: strings.TrimSuffix(endpoint, latestSuffix) + "/download/whalebridge-v" + m.Version + "/" + bridgeAsset, Size: m.Platforms["win32-x64"].Size}
	} else {
		var releases []bridgeRelease
		if err := bridgeJSON(ctx, client, endpoint, &releases, fixture); err != nil {
			return m, binaryAsset, err
		}
		var selected *bridgeRelease
		for i := range releases {
			r := &releases[i]
			v := strings.TrimPrefix(r.Tag, "whalebridge-v")
			if r.Draft || r.Prerelease || !strings.HasPrefix(r.Tag, "whalebridge-v") || !bridgeVersion.MatchString(v) {
				continue
			}
			if selected == nil || compareVersions(v, strings.TrimPrefix(selected.Tag, "whalebridge-v")) > 0 {
				selected = r
			}
		}
		if selected == nil {
			return m, binaryAsset, errors.New(storelocale.T(storelocale.KeyStoreComponentsTheWhalebridgeComponentIsNotPublishedO))
		}
		var manifestAsset, manifestSigAsset bridgeReleaseAsset
		for _, a := range selected.Assets {
			switch a.Name {
			case bridgeManifest:
				manifestAsset = a
			case bridgeManifestSig:
				manifestSigAsset = a
			case bridgeAsset:
				binaryAsset = a
			}
		}
		if manifestAsset.address() == "" || binaryAsset.address() == "" {
			return m, binaryAsset, errors.New(storelocale.T(storelocale.KeyStoreComponentsTheWhalebridgeReleaseIsMissingComponent))
		}
		if err := bridgeSignedManifest(ctx, client, manifestAsset.address(), manifestSigAsset.address(), &m, fixture); err != nil {
			return m, binaryAsset, err
		}
		spec := m.Platforms["win32-x64"]
		if m.ID != "whalebridge" || !bridgeVersion.MatchString(m.Version) || selected.Tag != "whalebridge-v"+m.Version || spec.Asset != bridgeAsset || !bridgeHash.MatchString(spec.SHA256) || spec.Size <= 0 || spec.Size > 200<<20 || binaryAsset.Size != spec.Size || !strings.Contains(m.License, "MIT License") {
			return m, binaryAsset, errors.New(storelocale.T(storelocale.KeyStoreComponentsTheWhalebridgeReleaseManifestAndAssets))
		}
	}
	return m, binaryAsset, nil
}

func stageBridgeRelease(ctx context.Context, root string, m bridgeReleaseManifest, binaryAsset bridgeReleaseAsset, client *http.Client, fixture bool) (string, error) {
	spec := m.Platforms["win32-x64"]
	if err := bridgeURL(binaryAsset.address(), fixture); err != nil {
		return "", err
	}
	target := filepath.Join(root, "versions", m.Version)
	if _, err := os.Lstat(target); err == nil {
		got, err := verifyBridgeVersion(root, m.Version)
		if err != nil {
			return "", err
		}
		if got.Platforms["win32-x64"] != spec {
			return "", errors.New(storelocale.T(storelocale.KeyStoreComponentsTheTargetVersionExistsWithADifferentM))
		}
		return target, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	versions := filepath.Join(root, "versions")
	if err := os.MkdirAll(versions, 0755); err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(versions, ".staging-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	staged, err := update.DownloadAndStageOpts(ctx, update.StageOptions{
		ReleaseURL:        binaryAsset.address(),
		DestDir:           staging,
		HTTPClient:        client,
		ExpectSize:        spec.Size,
		ExpectSHA256:      spec.SHA256,
		RequireSignature:  true,
		ExpectedPublisher: bridgeExpectedPublisher(),
	})
	if err != nil {
		return "", err
	}
	fixed := filepath.Join(staging, bridgeAsset)
	if staged.Path != fixed {
		if err := os.Rename(staged.Path, fixed); err != nil {
			return "", err
		}
	}
	manifestBytes, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(staging, bridgeManifest), manifestBytes, 0600); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(staging, "LICENSE"), []byte(m.License), 0600); err != nil {
		return "", err
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		return "", errors.New(storelocale.T(storelocale.KeyStoreComponentsTheTargetVersionAlreadyExistsOverwrite))
	}
	if err := os.Rename(staging, target); err != nil {
		return "", err
	}
	return target, nil
}

func bridgeWriteNewRecord(root string, b []byte) error {
	if _, err := lstatNotReparse(root); err != nil {
		return err
	}
	f, err := os.CreateTemp(root, ".installed-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	dest := filepath.Join(root, "installed.json")
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return errors.New(storelocale.T(storelocale.KeyStoreComponentsAnInstallRecordAlreadyExistsOverwriteR))
	}
	var renameErr error
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 6
	}
	for attempt := 0; attempt < attempts; attempt++ {
		if _, statErr := os.Lstat(dest); !os.IsNotExist(statErr) {
			return errors.New(storelocale.T(storelocale.KeyStoreComponentsAnInstallRecordAlreadyExistsOverwriteR))
		}
		renameErr = os.Rename(name, dest)
		if renameErr == nil {
			return nil
		}
		if runtime.GOOS != "windows" || (!errors.Is(renameErr, os.ErrPermission) && !isWindowsSharingError(renameErr)) {
			break
		}
		time.Sleep(time.Duration(15*(attempt+1)) * time.Millisecond)
	}
	return renameErr
}
func bridgeURL(raw string, fixture bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if fixture && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost") {
		return nil
	}
	if u.Scheme != "https" || u.User != nil {
		return errors.New(storelocale.T(storelocale.KeyStoreComponentsTheComponentAddressMustUseAnOfficialH))
	}
	switch u.Hostname() {
	case "api.github.com", "github.com", "cnb.cool":
		return nil
	}
	return errors.New(storelocale.T(storelocale.KeyStoreComponentsTheComponentReleaseAddressIsNotASuppo))
}
func bridgeJSON(ctx context.Context, client *http.Client, raw string, out any, fixture bool) error {
	if err := bridgeURL(raw, fixture); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if u, err := url.Parse(raw); err == nil && u.Hostname() == "cnb.cool" {
		req.Header.Set("Accept", "application/vnd.cnb.api+json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(fmt.Sprintf(storelocale.T(storelocale.KeyStoreComponentsComponentMetadataHttpD), resp.StatusCode))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out)
}

func bridgeExpectedPublisher() string {
	return strings.TrimSpace(os.Getenv("WHALEISLE_UPDATE_PUBLISHER"))
}

func bridgeReadBytes(ctx context.Context, client *http.Client, raw, accept string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(fmt.Sprintf(storelocale.T(storelocale.KeyStoreComponentsComponentMetadataHttpD), resp.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("component metadata asset exceeds %d bytes", limit)
	}
	return data, nil
}

func bridgeSignedManifest(ctx context.Context, client *http.Client, manifestURL, sigURL string, out *bridgeReleaseManifest, fixture bool) error {
	if err := bridgeURL(manifestURL, fixture); err != nil {
		return err
	}
	var raw []byte
	var err error
	if strings.TrimSpace(sigURL) == "" {
		raw, err = update.FetchSignedJSON(ctx, client, manifestURL)
		if err != nil {
			return err
		}
	} else {
		if err := bridgeURL(sigURL, fixture); err != nil {
			return err
		}
		raw, err = bridgeReadBytes(ctx, client, manifestURL, "application/json", 2<<20)
		if err != nil {
			return err
		}
		sig, err := bridgeReadBytes(ctx, client, sigURL, "application/octet-stream, text/plain", 1024)
		if err != nil {
			return fmt.Errorf("release catalog signature unavailable: %w", err)
		}
		if err := update.VerifySignedCatalogBytes(raw, sig); err != nil {
			return err
		}
	}
	return json.Unmarshal(raw, out)
}

func validateBridgeManifest(m bridgeReleaseManifest) error {
	spec := m.Platforms["win32-x64"]
	if m.ID != "whalebridge" || !bridgeVersion.MatchString(m.Version) || spec.Asset != bridgeAsset || !bridgeHash.MatchString(spec.SHA256) || spec.Size <= 0 || spec.Size > 200<<20 || !strings.Contains(m.License, "MIT License") {
		return errors.New(storelocale.T(storelocale.KeyStoreComponentsTheWhalebridgeReleaseManifestIsInvalid))
	}
	return nil
}
