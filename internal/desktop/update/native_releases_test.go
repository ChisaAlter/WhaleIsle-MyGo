package update

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"whaleisle/internal/hostprovenance"
)

func nativeFixture() NativeRelease {
	src := hostprovenance.DefaultSourceBuild()
	return NativeRelease{Feed: Feed{Version: "1.2.3", URL: "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.2.3/WhaleIsle-MyGo-Setup-1.2.3.exe", SHA256: strings.Repeat("a", 64), Size: 1024},
		Tag: "v1.2.3", Platform: "windows", Arch: "amd64", Format: "nsis", RuntimeIncluded: true,
		HostSourceCommit: src.Commit, HostReadinessGuard: src.ReadinessGuard}
}

func TestNativeCatalogRejectsLegacyAndDuplicates(t *testing.T) {
	for _, body := range []string{
		`{"version":"1.2.3","url":"https://github.com/ChisaAlter/WhaleIsle/releases/download/v1.2.3/setup.exe"}`,
		`{"schemaVersion":1,"application":"electron","releases":[]}`,
	} {
		if _, err := DecodeNativeCatalog([]byte(body), "windows", "amd64"); err == nil {
			t.Fatal("accepted a non-MyGo catalog")
		}
	}
	r := nativeFixture()
	raw, _ := json.Marshal(NativeCatalog{SchemaVersion: 1, Application: NativeApplication, Releases: []NativeRelease{r, r}})
	if _, err := DecodeNativeCatalog(raw, "windows", "amd64"); err == nil {
		t.Fatal("accepted an ambiguous tag")
	}
}

func TestNativeReleaseCompatibilityAndRuntime(t *testing.T) {
	r := nativeFixture()
	if err := r.Validate("windows", "amd64", true); err != nil {
		t.Fatal(err)
	}
	r.RuntimeIncluded = false
	if err := r.Validate("windows", "amd64", true); err == nil {
		t.Fatal("shell-only release accepted for runtime install")
	}
	if err := r.Validate("windows", "amd64", false); err != nil {
		t.Fatal(err)
	}
	r = nativeFixture()
	r.HostSourceCommit = "old"
	if err := r.Validate("windows", "amd64", true); err == nil {
		t.Fatal("old Host accepted")
	}
	r = nativeFixture()
	if err := r.Validate("linux", "amd64", false); err == nil {
		t.Fatal("Windows installer accepted on Linux")
	}
	r.URL = "https://github.com/ChisaAlter/WhaleIsle/releases/download/v1.2.3/setup.exe"
	if err := r.Validate("windows", "amd64", false); err == nil {
		t.Fatal("Electron source accepted")
	}
}

func TestStageProgressCancellationRemovesPartial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 128<<10)))
	}))
	defer server.Close()
	seen := false
	_, err := DownloadAndStageOpts(ctx, StageOptions{ReleaseURL: server.URL + "/setup.exe", DestDir: t.TempDir(), OnProgress: func(n, total int64) { seen = true; cancel() }})
	if !seen || err == nil {
		t.Fatal("cancellation must prevent staging success")
	}
}

func mustSessionRuntimePin(t *testing.T, version string) hostprovenance.SessionRuntimeProfile {
	t.Helper()
	rt, ok := hostprovenance.SessionRuntimeByVersion(version)
	if !ok {
		t.Fatalf("missing session runtime pin for %s", version)
	}
	return rt
}

func TestNativeReleaseInstalledRC2ProvenancePair(t *testing.T) {
	rc2 := mustSessionRuntimePin(t, "0.2.1-rc.2")
	src := hostprovenance.DefaultSourceBuild()
	r := nativeFixture()
	r.HostSourceCommit = rc2.Commit
	r.HostReadinessGuard = rc2.ReadinessGuard
	if err := r.Validate("windows", "amd64", true); err != nil {
		t.Fatal(err)
	}
	for _, guard := range []string{"", hostprovenance.SourceBuildGuard(), "unknown"} {
		r.HostReadinessGuard = guard
		if err := r.Validate("windows", "amd64", true); err == nil {
			t.Fatalf("installed rc2 accepted mismatched readiness guard %q", guard)
		}
	}
	r.HostSourceCommit, r.HostReadinessGuard = src.Commit, hostprovenance.SessionRuntimeGuard()
	if err := r.Validate("windows", "amd64", true); err == nil {
		t.Fatal("source build accepted installed rc2 guard")
	}
}

// Explicit local release output only: this never downloads, installs or starts
// the artifact. The publisher has already hashed the actual staged installer.
func TestNativeReleaseRC4MatchesItsReadinessGuard(t *testing.T) {
	rc4 := mustSessionRuntimePin(t, "0.2.1-rc.4")
	r := nativeFixture()
	r.HostSourceCommit = rc4.Commit
	r.HostReadinessGuard = hostprovenance.SessionRuntimeGuard()
	if err := r.Validate("windows", "amd64", true); err != nil {
		t.Fatal(err)
	}
	r.HostReadinessGuard = hostprovenance.SourceBuildGuard()
	if err := r.Validate("windows", "amd64", true); err == nil {
		t.Fatal("rc.4 accepted source-build guard")
	}
}

func TestNativeReleaseCatalogBuiltFixture(t *testing.T) {
	filename := os.Getenv("WHALEISLE_NATIVE_RELEASE_FIXTURE_CATALOG")
	if filename == "" {
		t.Skip("set WHALEISLE_NATIVE_RELEASE_FIXTURE_CATALOG to the actual emitted local catalog")
	}
	body, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := DecodeNativeCatalog(body, "windows", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("want one real installer, got %d", len(rows))
	}
	row := rows[0]
	if err := row.Validate("windows", "amd64", true); err != nil {
		t.Fatal(err)
	}
	rc2 := mustSessionRuntimePin(t, "0.2.1-rc.2")
	if !row.RuntimeIncluded || row.HostSourceCommit != rc2.Commit || row.HostReadinessGuard != rc2.ReadinessGuard || row.Size <= 0 {
		t.Fatalf("unexpected real installed runtime release: %+v", row)
	}
}

func TestNativeReleaseExactSourcePins(t *testing.T) {
	for _, pin := range []string{hostprovenance.DefaultSourceBuild().Commit, "e9f584be6d3b491ce777bb6823f30bc2bbc6f195"} {
		r := nativeFixture()
		r.HostSourceCommit = pin
		if err := r.Validate("windows", "amd64", true); err != nil {
			t.Fatalf("pin %s: %v", pin, err)
		}
		r.HostReadinessGuard = ""
		if err := r.Validate("windows", "amd64", true); err == nil {
			t.Fatal("missing guard accepted")
		}
	}
	r := nativeFixture()
	r.HostSourceCommit = strings.Repeat("f", 40)
	if err := r.Validate("windows", "amd64", true); err == nil {
		t.Fatal("unknown source accepted")
	}
}

func TestNativeReleaseAcceptsLiveV030RC5AndRC2Pins(t *testing.T) {
	cases := []struct {
		version string
		commit  string
	}{
		{version: "0.3.0", commit: "9c2670d3bce5275e0d1610272958121af87787bb"},
		{version: "0.2.2", commit: "ddac96760b6edf8fa0fe17cbdcf0b512f4c12b2c"},
	}
	for _, tc := range cases {
		rel := NativeRelease{
			Feed: Feed{
				Version: tc.version,
				URL:     "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v" + tc.version + "/WhaleIsle-MyGo-Setup-" + tc.version + ".exe",
				SHA256:  strings.Repeat("a", 64),
				Size:    187509619,
			},
			Tag:                "v" + tc.version,
			Platform:           "windows",
			Arch:               "amd64",
			Format:             "nsis",
			RuntimeIncluded:    true,
			HostSourceCommit:   tc.commit,
			HostReadinessGuard: "mygo-session-runtime-readiness-v1",
			PackageKind:        "full",
			PackageID:          "v" + tc.version + "/windows/amd64/full/runtime",
		}
		raw, err := json.Marshal(NativeCatalog{SchemaVersion: 2, Application: NativeApplication, Releases: []NativeRelease{rel}})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := DecodeNativeCatalog(raw, "windows", "amd64")
		if err != nil {
			t.Fatalf("%s decode failed: %v", tc.version, err)
		}
		if len(rows) != 1 || rows[0].UnavailableReason != "" {
			t.Fatalf("%s rejected in catalog: %+v", tc.version, rows)
		}
		if err := rows[0].Validate("windows", "amd64", true); err != nil {
			t.Fatalf("%s validate failed: %v", tc.version, err)
		}

		badGuard := rel
		badGuard.HostReadinessGuard = "mygo-visual-readiness-v1"
		if err := badGuard.Validate("windows", "amd64", true); err == nil {
			t.Fatalf("%s accepted mismatched visual guard", tc.version)
		}

		wrongPlatform := rel
		wrongPlatform.Platform = "darwin"
		wrongPlatform.Format = "dmg"
		wrongPlatform.URL = "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v" + tc.version + "/WhaleIsle-MyGo-" + tc.version + ".dmg"
		wrongPlatform.PackageID = "v" + tc.version + "/darwin/amd64/full/runtime"
		if err := wrongPlatform.Validate("darwin", "amd64", true); err == nil {
			t.Fatalf("%s Windows session-runtime commit accepted on darwin", tc.version)
		}
	}
}

func TestNativeReleaseAcceptsFutureSessionRuntimeCommitForwardCompat(t *testing.T) {
	futureCommit := "0123456789abcdef0123456789abcdef01234567"
	for _, guard := range []string{"mygo-session-runtime-readiness-v1", "mygo-session-runtime-readiness-v2"} {
		full := NativeRelease{
			Feed: Feed{
				Version: "0.4.0",
				URL:     "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/WhaleIsle-MyGo-Setup-0.4.0.exe",
				SHA256:  strings.Repeat("d", 64),
				Size:    2048,
			},
			Tag:                "v0.4.0",
			Platform:           "windows",
			Arch:               "amd64",
			Format:             "nsis",
			RuntimeIncluded:    true,
			HostSourceCommit:   futureCommit,
			HostReadinessGuard: guard,
			PackageKind:        "full",
			PackageID:          "v0.4.0/windows/amd64/full/runtime",
		}
		if err := full.Validate("windows", "amd64", true); err != nil {
			t.Fatalf("future windows full (%s) rejected: %v", guard, err)
		}

		delta := full
		delta.PackageKind = "delta"
		delta.Delta = &NativeDelta{
			Algorithm:     "sha256-range-v1",
			BasePackageID: "v0.3.0/windows/amd64/full/runtime",
			BaseVersion:   "0.3.0",
			BaseSHA256:    strings.Repeat("c", 64),
			BaseSize:      2048,
			FullPackageID: full.FullPackageKey(),
			DownloadSize:  512,
			BlockMap: BlockMapInfo{
				FileSize: 2048,
				Blocks:   []BlockEntry{{Offset: 0, Size: 2048, SHA256: strings.Repeat("b", 64)}},
			},
		}
		delta.PackageID = delta.PackageKey()
		if err := delta.Validate("windows", "amd64", true); err != nil {
			t.Fatalf("future windows delta (%s) rejected: %v", guard, err)
		}

		mac := NativeRelease{
			Feed: Feed{
				Version: "0.4.0",
				URL:     "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v0.4.0/WhaleIsle-MyGo-0.4.0.dmg",
				SHA256:  strings.Repeat("e", 64),
				Size:    4096,
			},
			Tag:                "v0.4.0",
			Platform:           "darwin",
			Arch:               "arm64",
			Format:             "dmg",
			RuntimeIncluded:    true,
			HostSourceCommit:   futureCommit,
			HostReadinessGuard: guard,
			PackageKind:        "full",
			PackageID:          "v0.4.0/darwin/arm64/full/runtime",
		}
		if err := mac.Validate("darwin", "arm64", true); err != nil {
			t.Fatalf("future darwin dmg (%s) rejected: %v", guard, err)
		}
	}

	for _, badCommit := range []string{"old", "", "0123456789abcdef0123456789abcdef0123456", "0123456789ABCDEF0123456789ABCDEF01234567"} {
		bad := nativeFixture()
		bad.HostSourceCommit = badCommit
		bad.HostReadinessGuard = "mygo-session-runtime-readiness-v1"
		if err := bad.Validate("windows", "amd64", true); err == nil {
			t.Fatalf("malformed commit %q accepted", badCommit)
		}
	}
	for _, badGuard := range []string{"", "unknown", "mygo-visual-readiness-v1"} {
		bad := nativeFixture()
		bad.HostSourceCommit = futureCommit
		bad.HostReadinessGuard = badGuard
		if err := bad.Validate("windows", "amd64", true); err == nil {
			t.Fatalf("invalid or frozen guard %q accepted for unknown commit", badGuard)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func clearNativeCatalogEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"WHALEISLE_RELEASE_CATALOG",
		EnvFeedURL,
		"WHALEISLE_RELEASE_CATALOG_GITHUB",
		EnvFeedURLGithub,
		"WHALEISLE_RELEASE_CATALOG_CNB",
		EnvFeedURLCNB,
	} {
		t.Setenv(key, "")
	}
}

func TestNativeCatalogURLCNBDefaultAndOverrides(t *testing.T) {
	clearNativeCatalogEnv(t)
	want := "https://cnb.cool/ayasealter/WhaleIsleMyGo/-/releases?page_size=100"
	for _, route := range []string{"cnb", "CNB", "gitee", " gitee "} {
		got, err := NativeCatalogURL(route)
		if err != nil {
			t.Fatalf("NativeCatalogURL(%q) error: %v", route, err)
		}
		if got != want {
			t.Fatalf("NativeCatalogURL(%q) = %q, want %q", route, got, want)
		}
	}

	for _, envKey := range []string{
		"WHALEISLE_RELEASE_CATALOG",
		EnvFeedURL,
		"WHALEISLE_RELEASE_CATALOG_CNB",
		EnvFeedURLCNB,
	} {
		t.Run(envKey, func(t *testing.T) {
			clearNativeCatalogEnv(t)
			custom := "https://mirror.example.com/" + strings.ToLower(envKey) + ".json"
			t.Setenv(envKey, custom)
			got, err := NativeCatalogURL("cnb")
			if err != nil || got != custom {
				t.Fatalf("NativeCatalogURL(cnb) with %s=%q -> (%q, %v)", envKey, custom, got, err)
			}
		})
	}
}

func TestNativeInstallerURLCNBPathPinning(t *testing.T) {
	r := nativeFixture()
	validCNB := "https://cnb.cool/ayasealter/WhaleIsleMyGo/-/releases/download/v1.2.3/WhaleIsle-MyGo-Setup-1.2.3.exe"
	r.URL = validCNB
	r.DownloadURLs = map[string]string{
		"github": "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.2.3/WhaleIsle-MyGo-Setup-1.2.3.exe",
		"cnb":    validCNB,
	}
	if err := r.Validate("windows", "amd64", true); err != nil {
		t.Fatalf("valid pinned cnb.cool URL rejected: %v", err)
	}

	badCNBURLs := []string{
		"https://cnb.cool/ayasealter/WhaleIsle/-/releases/download/v1.2.3/WhaleIsle-Setup-1.2.3.exe",
		"https://cnb.cool/other/WhaleIsleMyGo/-/releases/download/v1.2.3/WhaleIsle-MyGo-Setup-1.2.3.exe",
		"https://cnb.cool/ayasealter/WhaleIsleMyGo/-/releases/download/v9.9.9/WhaleIsle-MyGo-Setup-1.2.3.exe",
		"https://cnb.cool/ayasealter/WhaleIsleMyGo/-/releases/download/v1.2.3/nested/setup.exe",
		"https://cnb.cool./ayasealter/WhaleIsle/-/releases/download/v1.2.3/setup.exe",
		"https://cnb.cool/ayasealter/WhaleIsleMyGo/releases/download/v1.2.3/setup.exe",
	}
	for _, bad := range badCNBURLs {
		rr := nativeFixture()
		rr.URL = bad
		if err := rr.Validate("windows", "amd64", true); err == nil {
			t.Fatalf("unpinned cnb.cool primary URL accepted: %s", bad)
		}
		rr = nativeFixture()
		rr.DownloadURLs = map[string]string{"cnb": bad}
		if err := rr.Validate("windows", "amd64", true); err == nil {
			t.Fatalf("unpinned cnb.cool mirror URL accepted: %s", bad)
		}
	}
}

func TestListNativeReleasesCNBDiscoveryAndOverrides(t *testing.T) {
	cnbInstaller := "https://cnb.cool/ayasealter/WhaleIsleMyGo/-/releases/download/v1.2.3/WhaleIsle-MyGo-Setup-1.2.3.exe"
	ghInstaller := "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.2.3/WhaleIsle-MyGo-Setup-1.2.3.exe"
	rel := nativeFixture()
	rel.PackageKind = "full"
	rel.PackageID = rel.PackageKey()
	rel.DownloadURLs = map[string]string{
		"github": ghInstaller,
		"cnb":    cnbInstaller,
	}
	catalogJSON, err := json.Marshal(NativeCatalog{
		SchemaVersion: 2,
		Application:   NativeApplication,
		Releases:      []NativeRelease{rel},
	})
	if err != nil {
		t.Fatal(err)
	}

	interceptCNB := func(t *testing.T, srv *httptest.Server) {
		t.Helper()
		prev := http.DefaultTransport
		t.Cleanup(func() { http.DefaultTransport = prev })
		srvURL, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		base := srv.Client().Transport
		http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = srvURL.Scheme
			cloned.URL.Host = srvURL.Host
			cloned.Host = req.URL.Host
			return base.RoundTrip(cloned)
		})
	}

	t.Run("discovers_latest_non_draft_and_selects_cnb_mirror", func(t *testing.T) {
		clearNativeCatalogEnv(t)
		var apiCalls, catalogCalls atomic.Int32
		var seenAccept string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/ayasealter/WhaleIsleMyGo/-/releases":
				apiCalls.Add(1)
				seenAccept = r.Header.Get("Accept")
				_ = json.NewEncoder(w).Encode([]cnbRelease{
					{
						Tag:   "v9.9.9",
						Draft: true,
						Assets: []cnbReleaseAsset{{
							Name: NativeCatalogAsset,
							URL:  "https://cnb.cool/ayasealter/WhaleIsleMyGo/-/releases/download/v9.9.9/" + NativeCatalogAsset,
						}},
					},
					{
						Tag: "v1.2.2",
						Assets: []cnbReleaseAsset{{
							Name:        NativeCatalogAsset,
							DownloadURL: "https://cnb.cool/ayasealter/WhaleIsleMyGo/-/releases/download/v1.2.2/" + NativeCatalogAsset,
						}},
					},
					{
						Tag: "v1.2.3",
						Assets: []cnbReleaseAsset{{
							Name:        NativeCatalogAsset,
							DownloadURL: "https://cnb.cool/ayasealter/WhaleIsleMyGo/-/releases/download/v1.2.3/" + NativeCatalogAsset,
						}},
					},
				})
			case "/ayasealter/WhaleIsleMyGo/-/releases/download/v1.2.3/" + NativeCatalogAsset:
				catalogCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(catalogJSON)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		interceptCNB(t, srv)

		rows, err := ListNativeReleases(context.Background(), "cnb")
		if err != nil {
			t.Fatalf("ListNativeReleases(cnb) failed: %v", err)
		}
		if apiCalls.Load() != 1 || catalogCalls.Load() != 1 {
			t.Fatalf("expected 1 API call and 1 catalog call, got api=%d catalog=%d", apiCalls.Load(), catalogCalls.Load())
		}
		if seenAccept != "application/vnd.cnb.api+json" {
			t.Fatalf("CNB API Accept header = %q", seenAccept)
		}
		if len(rows) != 1 || rows[0].DownloadRoute != "cnb" || rows[0].URL != cnbInstaller {
			t.Fatalf("unexpected resolved rows: %+v", rows)
		}
	})

	t.Run("missing_catalog_asset_returns_error", func(t *testing.T) {
		clearNativeCatalogEnv(t)
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode([]cnbRelease{
				{
					Tag:    "v1.2.3",
					Assets: []cnbReleaseAsset{{Name: "WhaleIsle-MyGo-Setup-1.2.3.exe", URL: cnbInstaller}},
				},
			})
		}))
		defer srv.Close()
		interceptCNB(t, srv)

		if _, err := ListNativeReleases(context.Background(), "cnb"); err == nil {
			t.Fatal("expected error when CNB releases have no catalog asset")
		}
	})

	t.Run("rejects_non_cnb_catalog_asset_host", func(t *testing.T) {
		clearNativeCatalogEnv(t)
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode([]cnbRelease{
				{
					Tag: "v1.2.3",
					Assets: []cnbReleaseAsset{{
						Name: NativeCatalogAsset,
						URL:  "https://evil.example.com/" + NativeCatalogAsset,
					}},
				},
			})
		}))
		defer srv.Close()
		interceptCNB(t, srv)

		if _, err := ListNativeReleases(context.Background(), "cnb"); err == nil || !strings.Contains(err.Error(), "cnb.cool") {
			t.Fatalf("expected cnb.cool host rejection, got %v", err)
		}
	})

	t.Run("http_error_returns_CatalogHTTPError", func(t *testing.T) {
		clearNativeCatalogEnv(t)
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		}))
		defer srv.Close()
		interceptCNB(t, srv)

		_, err := ListNativeReleases(context.Background(), "cnb")
		var httpErr *CatalogHTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("expected CatalogHTTPError 503, got %v", err)
		}
	})

	t.Run("env_override_fetches_directly_without_cnb_api", func(t *testing.T) {
		clearNativeCatalogEnv(t)
		var apiCalls, directCalls atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/ayasealter/WhaleIsleMyGo/-/releases":
				apiCalls.Add(1)
				http.Error(w, "should not be called", http.StatusInternalServerError)
			case "/custom/catalog.json":
				directCalls.Add(1)
				_, _ = w.Write(catalogJSON)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		prev := http.DefaultTransport
		t.Cleanup(func() { http.DefaultTransport = prev })
		http.DefaultTransport = srv.Client().Transport

		t.Setenv("WHALEISLE_RELEASE_CATALOG_CNB", srv.URL+"/custom/catalog.json")
		rows, err := ListNativeReleases(context.Background(), "cnb")
		if err != nil {
			t.Fatalf("ListNativeReleases(cnb) with override failed: %v", err)
		}
		if apiCalls.Load() != 0 || directCalls.Load() != 1 {
			t.Fatalf("override did not bypass CNB API: api=%d direct=%d", apiCalls.Load(), directCalls.Load())
		}
		if len(rows) != 1 || rows[0].URL != cnbInstaller {
			t.Fatalf("unexpected rows from override: %+v", rows)
		}
	})
}
