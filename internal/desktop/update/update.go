package update

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// EnvFeedURL is the optional JSON update feed URL (replaces electron-updater).
const EnvFeedURL = "WHALEISLE_UPDATE_FEED"

// EnvFeedURLGithub / EnvFeedURLCNB are optional route-specific feeds (Electron downloadRoute).
const (
	EnvFeedURLGithub = "WHALEISLE_UPDATE_FEED_GITHUB"
	EnvFeedURLCNB    = "WHALEISLE_UPDATE_FEED_CNB"
)

// Status is the outcome of a single update check.
type Status string

const (
	// StatusNotConfigured means no update feed or channel is configured yet.
	StatusNotConfigured Status = "not_configured"
	// StatusUpToDate means the running build matches the latest published version.
	StatusUpToDate Status = "up_to_date"
	// StatusUpdateAvailable means a newer signed build is available to install.
	StatusUpdateAvailable Status = "update_available"
	// StatusError means the feed was configured but the check failed.
	StatusError Status = "error"
)

// Result is returned by CheckForUpdates.
type Result struct {
	Status     Status
	Message    string
	Version    string
	ReleaseURL string
	SHA256     string
	Size       int64
	// IncrementalPossible is true when CanIncremental(current, feed) — heuristic
	// for ApplyIncremental / ApplyBlockPatch (Range patch when a previous installer exists).
	IncrementalPossible bool
	// Feed is the parsed feed document (for ApplyIncremental); zero when not configured.
	Feed Feed
}

// Options configures a networked update check.
type Options struct {
	CurrentVersion string
	FeedURL        string
	HTTPClient     *http.Client
}

// Feed is the JSON update feed document served at WHALEISLE_UPDATE_FEED.
//
// Optional incremental fields (M11 — ApplyBlockPatch when a previous installer
// exists; otherwise ApplyIncremental full-downloads then VerifyBlockMap):
//
//	blockMapURL — URL of a blockmap JSON document (see BlockMapInfo)
//	blockMap    — inline blockmap with the same schema
type Feed struct {
	Version     string        `json:"version"`
	URL         string        `json:"url"`
	Notes       string        `json:"notes"`
	SHA256      string        `json:"sha256"`
	Size        int64         `json:"size"`
	BlockMapURL string        `json:"blockMapURL,omitempty"`
	BlockMap    *BlockMapInfo `json:"blockMap,omitempty"`
}

// CheckForUpdates uses Options from the environment when feed/version are empty.
func CheckForUpdates(ctx context.Context) (Result, error) {
	return Check(ctx, Options{
		CurrentVersion: os.Getenv("WHALEISLE_VERSION"),
		FeedURL:        strings.TrimSpace(os.Getenv(EnvFeedURL)),
	})
}

// CheckForUpdatesVersion is like CheckForUpdates but pins the running version.
func CheckForUpdatesVersion(ctx context.Context, currentVersion string) (Result, error) {
	return CheckForUpdatesVersionRoute(ctx, currentVersion, "")
}

// CheckForUpdatesVersionRoute pins the running version and selects a feed by
// Electron downloadRoute ("", "github", "cnb"). Explicit WHALEISLE_UPDATE_FEED wins.
func CheckForUpdatesVersionRoute(ctx context.Context, currentVersion, route string) (Result, error) {
	return Check(ctx, Options{
		CurrentVersion: currentVersion,
		FeedURL:        FeedURLForRoute(route),
	})
}

// FeedURLForRoute resolves the update feed for a launcher download route.
func FeedURLForRoute(route string) string {
	if u := strings.TrimSpace(os.Getenv(EnvFeedURL)); u != "" {
		return u
	}
	switch strings.ToLower(strings.TrimSpace(route)) {
	case "cnb":
		if u := strings.TrimSpace(os.Getenv(EnvFeedURLCNB)); u != "" {
			return u
		}
	case "github":
		if u := strings.TrimSpace(os.Getenv(EnvFeedURLGithub)); u != "" {
			return u
		}
	}
	if u := strings.TrimSpace(os.Getenv(EnvFeedURLGithub)); u != "" {
		return u
	}
	return strings.TrimSpace(os.Getenv(EnvFeedURLCNB))
}

// Check performs a feed lookup when FeedURL is set; otherwise returns not_configured.
func Check(ctx context.Context, opt Options) (Result, error) {
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	feed := strings.TrimSpace(opt.FeedURL)
	if feed == "" {
		return Result{
			Status:  StatusNotConfigured,
			Message: "MyGo updater feed not configured (set " + EnvFeedURL + ")",
		}, nil
	}
	if err := validateUpdateURL(feed); err != nil {
		return Result{Status: StatusError, Message: err.Error()}, err
	}
	client := opt.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second, Transport: updateTransport(defaultUpdateProxy(ctx))}
	} else {
		clone := *client
		if clone.Timeout <= 0 {
			clone.Timeout = 12 * time.Second
		}
		if clone.Transport == nil {
			clone.Transport = updateTransport(defaultUpdateProxy(ctx))
		}
		client = &clone
	}
	client.CheckRedirect = func(next *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feed, nil)
	if err != nil {
		return Result{Status: StatusError, Message: err.Error()}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return Result{Status: StatusError, Message: err.Error()}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Result{Status: StatusError, Message: err.Error()}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("update feed HTTP %d", resp.StatusCode)
		return Result{Status: StatusError, Message: err.Error()}, err
	}
	return parseLegacyFeed(body, opt.CurrentVersion, false)
}

// CheckLegacyInstallableFeed requires a signed, content-pinned artifact even on
// the explicit compatibility route. The lightweight launcher version probe
// never authorizes installation and its Result is not reused here.
func CheckLegacyInstallableFeed(ctx context.Context, currentVersion, route string) (Result, error) {
	body, err := fetchSignedNativeCatalog(ctx, nativeHTTPClient(ctx, 12*time.Second), FeedURLForRoute(route), nativeCatalogPublicKeys)
	if err != nil {
		return Result{Status: StatusError, Message: err.Error()}, err
	}
	return parseLegacyFeed(body, currentVersion, true)
}

func parseLegacyFeed(body []byte, currentVersion string, installable bool) (Result, error) {
	var payload Feed
	if err := json.Unmarshal(body, &payload); err != nil {
		return Result{Status: StatusError, Message: "invalid update feed JSON"}, err
	}
	latest := strings.TrimSpace(payload.Version)
	if latest == "" {
		err := fmt.Errorf("update feed missing version")
		return Result{Status: StatusError, Message: err.Error()}, err
	}
	current := strings.TrimSpace(currentVersion)
	if current == "" {
		current = "dev"
	}
	rel := strings.TrimSpace(payload.URL)
	sha := strings.TrimSpace(payload.SHA256)
	if installable && rel != "" {
		sum, err := hex.DecodeString(sha)
		if err != nil || len(sum) != 32 || payload.Size <= 0 || payload.Size > NativeMaxInstallerBytes {
			err := fmt.Errorf("signed update feed must pin the installer by SHA-256 and exact size")
			return Result{Status: StatusError, Message: err.Error()}, err
		}
		if _, err := nativeHTTPS(rel); err != nil {
			return Result{Status: StatusError, Message: err.Error()}, err
		}
	}
	inc := CanIncremental(current, payload)
	if CompareVersions(latest, current) > 0 {
		msg := "Update available: " + latest
		if notes := strings.TrimSpace(payload.Notes); notes != "" {
			msg += "\n" + notes
		}
		if inc {
			msg += "\n(blockmap present; block patch when a previous installer is available)"
		}
		return Result{
			Status:              StatusUpdateAvailable,
			Message:             msg,
			Version:             latest,
			ReleaseURL:          rel,
			SHA256:              sha,
			Size:                payload.Size,
			IncrementalPossible: inc,
			Feed:                payload,
		}, nil
	}
	return Result{
		Status:              StatusUpToDate,
		Message:             "Up to date (" + current + ")",
		Version:             latest,
		ReleaseURL:          rel,
		SHA256:              sha,
		Size:                payload.Size,
		IncrementalPossible: inc,
		Feed:                payload,
	}, nil
}

func validateUpdateURL(raw string) error {
	_, err := validateDownloadURL(raw)
	return err
}

// CompareVersions orders release and prerelease versions using SemVer precedence.
// The existing v prefix and short dotted versions remain accepted. Build metadata
// does not affect precedence; legacy core segments keep their numeric prefix.
func CompareVersions(a, b string) int {
	as := versionParts(a)
	bs := versionParts(b)
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var av, bv int
		if i < len(as) {
			av = as[i]
		}
		if i < len(bs) {
			bv = bs[i]
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	return comparePrerelease(versionPrerelease(a), versionPrerelease(b))
}

func versionPrerelease(v string) []string {
	v = strings.TrimSpace(v)
	v, _, _ = strings.Cut(v, "+")
	_, prerelease, found := strings.Cut(v, "-")
	if !found || prerelease == "" {
		return nil
	}
	return strings.Split(prerelease, ".")
}

func comparePrerelease(a, b []string) int {
	if len(a) == 0 && len(b) == 0 {
		return 0
	}
	if len(a) == 0 {
		return 1
	}
	if len(b) == 0 {
		return -1
	}
	for i := 0; i < min(len(a), len(b)); i++ {
		an, bn := numericVersionIdentifier(a[i]), numericVersionIdentifier(b[i])
		if an && !bn {
			return -1
		}
		if !an && bn {
			return 1
		}
		av, bv := a[i], b[i]
		if an {
			// Compare decimal strings without an integer-width limit. Trimming
			// leading zeroes also preserves accepted historical version inputs.
			av, bv = strings.TrimLeft(av, "0"), strings.TrimLeft(bv, "0")
			if len(av) < len(bv) {
				return -1
			}
			if len(av) > len(bv) {
				return 1
			}
		}
		if order := strings.Compare(av, bv); order != 0 {
			return order
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func numericVersionIdentifier(v string) bool {
	if v == "" {
		return false
	}
	for _, ch := range v {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func versionParts(v string) []int {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.ToLower(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n := 0
		for _, ch := range p {
			if ch < '0' || ch > '9' {
				break
			}
			n = n*10 + int(ch-'0')
		}
		out = append(out, n)
	}
	return out
}
