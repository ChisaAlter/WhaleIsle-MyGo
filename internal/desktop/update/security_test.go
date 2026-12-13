package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRejectsNonLoopbackHTTPAndUserinfoURLs(t *testing.T) {
	ctx := context.Background()
	dest := t.TempDir()

	badURLs := []string{
		"http://example.com/setup.exe",
		"http://8.8.8.8/setup.exe",
		"https://user:pass@example.com/setup.exe",
		"http://user:pass@127.0.0.1:8080/setup.exe",
		"file:///C:/temp/setup.exe",
	}
	for _, raw := range badURLs {
		if _, err := validateDownloadURL(raw); err == nil {
			t.Fatalf("validateDownloadURL(%q) unexpectedly succeeded", raw)
		}
		if _, err := DownloadAndStageOpts(ctx, StageOptions{ReleaseURL: raw, DestDir: dest}); err == nil {
			t.Fatalf("DownloadAndStageOpts(%q) unexpectedly succeeded", raw)
		}
		if _, err := FetchRange(ctx, raw, 0, 16, nil); err == nil {
			t.Fatalf("FetchRange(%q) unexpectedly succeeded", raw)
		}
		if _, err := DownloadBlockMap(ctx, raw, nil); err == nil {
			t.Fatalf("DownloadBlockMap(%q) unexpectedly succeeded", raw)
		}
		if _, err := ApplyBlockPatchOpts(ctx, PatchOptions{
			Feed:    Feed{Version: "1.2.0", URL: raw},
			DestDir: dest,
		}); err == nil {
			t.Fatalf("ApplyBlockPatchOpts(%q) unexpectedly succeeded", raw)
		}
	}
}

func TestDownloadRedirectsBlockDowngradeAndCrossHost(t *testing.T) {
	ctx := context.Background()

	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("plain-http-payload"))
	}))
	defer httpTarget.Close()

	tlsDowngrade := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, httpTarget.URL+"/setup.exe", http.StatusFound)
	}))
	defer tlsDowngrade.Close()

	tlsSameHost := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/final.exe", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("ok-tls-payload"))
	}))
	defer tlsSameHost.Close()

	client := tlsDowngrade.Client()
	dest := t.TempDir()

	if _, err := DownloadAndStageOpts(ctx, StageOptions{
		ReleaseURL: tlsDowngrade.URL + "/setup.exe",
		DestDir:    dest,
		HTTPClient: client,
	}); err == nil || !strings.Contains(err.Error(), "downgrade") {
		t.Fatalf("expected HTTPS->HTTP downgrade rejection, got %v", err)
	}
	if _, err := FetchRange(ctx, tlsDowngrade.URL+"/setup.exe", 0, 10, client); err == nil {
		t.Fatalf("FetchRange accepted HTTPS->HTTP downgrade")
	}
	if _, err := DownloadBlockMap(ctx, tlsDowngrade.URL+"/map.json", client); err == nil {
		t.Fatalf("DownloadBlockMap accepted HTTPS->HTTP downgrade")
	}

	// Same-host HTTPS redirect must continue to work cleanly.
	staged, err := DownloadAndStageOpts(ctx, StageOptions{
		ReleaseURL: tlsSameHost.URL + "/redirect",
		DestDir:    dest,
		HTTPClient: tlsSameHost.Client(),
	})
	if err != nil {
		t.Fatalf("same-host HTTPS redirect failed: %v", err)
	}
	if got, err := os.ReadFile(staged.Path); err != nil || string(got) != "ok-tls-payload" {
		t.Fatalf("unexpected staged payload %q err=%v", got, err)
	}

	// Redirect policy unit checks for CDN allowlist, cross-host denial, and internal SSRF denial.
	parse := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	ghInit := parse("https://github.com/org/repo/releases/download/v1.0.0/setup.exe")
	if err := validateRedirectTarget(ghInit, ghInit, parse("https://objects.githubusercontent.com/abc/setup.exe")); err != nil {
		t.Fatalf("expected GitHub CDN redirect allowed, got %v", err)
	}
	if err := validateRedirectTarget(ghInit, ghInit, parse("https://evil.example/setup.exe")); err == nil {
		t.Fatal("expected unknown cross-host redirect rejected")
	}
	if err := validateRedirectTarget(ghInit, ghInit, parse("http://objects.githubusercontent.com/abc/setup.exe")); err == nil {
		t.Fatal("expected GitHub CDN HTTPS->HTTP downgrade rejected")
	}
	pubInit := parse("https://updates.example.com/setup.exe")
	if err := validateRedirectTarget(pubInit, pubInit, parse("https://127.0.0.1/setup.exe")); err == nil {
		t.Fatal("expected public->loopback redirect rejected")
	}
	if err := validateRedirectTarget(parse("http://127.0.0.1:8080/a"), parse("http://127.0.0.1:8080/a"), parse("http://localhost:8080/b")); err == nil {
		t.Fatal("expected cross-host loopback redirect rejected")
	}

	// Cross-host header stripping verification via hardened client.
	hardened := hardenDownloadClient(context.Background(), nil, time.Second)
	req := httptest.NewRequest(http.MethodGet, "https://objects.githubusercontent.com/asset", nil)
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Cookie", "sid=123")
	prevReq := httptest.NewRequest(http.MethodGet, "https://github.com/org/repo/releases/download/v1/asset", nil)
	if err := hardened.CheckRedirect(req, []*http.Request{prevReq}); err != nil {
		t.Fatalf("expected allowed GitHub CDN hop, got %v", err)
	}
	if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
		t.Fatalf("expected sensitive headers stripped on cross-host redirect")
	}
}

func TestPublisherRDNStrictMatching(t *testing.T) {
	positives := []struct {
		publisher string
		expected  string
	}{
		{"CN=WhaleIsle Inc, O=WhaleIsle", "whaleisle"},
		{"CN=WhaleIsle Inc, O=WhaleIsle", "CN=WhaleIsle Inc"},
		{"CN=WhaleIsle Inc, O=WhaleIsle", "O=whaleisle"},
		{"CN=Acme", "Acme"},
		{`CN="WhaleIsle, Inc.", O=Other`, "WhaleIsle, Inc."},
		{"Authority=Developer ID Application: WhaleIsle Inc (TEAM123); TeamID=TEAM123", "TEAM123"},
		{"Authority=Developer ID Application: WhaleIsle Inc (TEAM123); TeamID=TEAM123", "Developer ID Application: WhaleIsle Inc (TEAM123)"},
	}
	for _, tc := range positives {
		if !publisherMatches(tc.publisher, tc.expected) {
			t.Fatalf("expected publisher %q to match %q", tc.publisher, tc.expected)
		}
	}

	spoofs := []struct {
		publisher string
		expected  string
	}{
		{"CN=Evil (WhaleIsle)", "whaleisle"},
		{"CN=WhaleIsle Fake, O=Fake Corp", "whaleisle"},
		{"CN=Attacker, OU=WhaleIsle", "whaleisle"},
		{`CN=Evil\, O=WhaleIsle`, "whaleisle"},
		{`CN="Evil, O=WhaleIsle"`, "whaleisle"},
		{"CN=Evil, O=WhaleIsle", "CN=WhaleIsle"},
		{"CN=Evil, O=WhaleIsleCorp", "whaleisle"},
		{"Authority=Developer ID Application: Evil (WhaleIsle); TeamID=EVIL1", "whaleisle"},
	}
	for _, tc := range spoofs {
		if publisherMatches(tc.publisher, tc.expected) {
			t.Fatalf("spoofed publisher %q matched %q", tc.publisher, tc.expected)
		}
	}
}

func TestNativeReleasesRejectDowngradeAndHonorSignaturePolicy(t *testing.T) {
	makeRows := func(platform, arch, format, file string) []NativeRelease {
		return []NativeRelease{
			{Feed: Feed{Version: "1.2.1", URL: "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.2.1/" + file, SHA256: strings.Repeat("a", 64), Size: 16}, Tag: "v1.2.1", Platform: platform, Arch: arch, Format: format, DownloadRoute: "github"},
			{Feed: Feed{Version: "1.2.2", URL: "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.2.2/" + file, SHA256: strings.Repeat("b", 64), Size: 16}, Tag: "v1.2.2", Platform: platform, Arch: arch, Format: format, DownloadRoute: "github"},
			{Feed: Feed{Version: "1.2.3", URL: "https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.2.3/" + file, SHA256: strings.Repeat("c", 64), Size: 16}, Tag: "v1.2.3", Platform: platform, Arch: arch, Format: format, DownloadRoute: "github"},
		}
	}

	var rows []NativeRelease
	switch runtime.GOOS {
	case "windows":
		rows = makeRows("windows", runtime.GOARCH, "nsis", "setup.exe")
	case "darwin":
		rows = makeRows("darwin", runtime.GOARCH, "dmg", "WhaleIsle.dmg")
	default:
		// Linux has no native installer format; exercise cross-platform
		// downgrade rejection against explicit Windows and macOS targets.
		for _, tc := range []struct {
			platform, arch, format, file string
		}{
			{"windows", "amd64", "nsis", "setup.exe"},
			{"darwin", "arm64", "dmg", "WhaleIsle.dmg"},
		} {
			targetRows := makeRows(tc.platform, tc.arch, tc.format, tc.file)
			if _, err := SelectNativeReleaseForVersion(targetRows, "v1.2.1", "1.2.2", tc.platform, tc.arch, false); err == nil {
				t.Fatalf("expected SelectNativeReleaseForVersion to reject downgrade for %s/%s", tc.platform, tc.arch)
			}
			if _, err := SelectNativeReleaseForVersion(targetRows, "v1.2.3", "1.2.2", tc.platform, tc.arch, false); err != nil {
				t.Fatalf("expected newer release allowed for %s/%s, got %v", tc.platform, tc.arch, err)
			}
		}
		rows = makeRows("windows", "amd64", "nsis", "setup.exe")
	}

	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		prepared := PrepareNativeReleases(rows, "1.2.2", t.TempDir())
		if prepared[0].UnavailableReason == "" {
			t.Fatal("expected downgrade release 1.2.1 < 1.2.2 to have UnavailableReason")
		}
		if prepared[1].UnavailableReason != "" || prepared[2].UnavailableReason != "" {
			t.Fatalf("unexpected UnavailableReason on same/newer versions: %+v", prepared)
		}
		if _, err := SelectNativeReleaseForVersion(rows, "v1.2.1", "1.2.2", runtime.GOOS, runtime.GOARCH, false); err == nil {
			t.Fatal("expected SelectNativeReleaseForVersion to reject downgrade")
		}
		if _, err := SelectNativeReleaseForVersion(rows, "v1.2.3", "1.2.2", runtime.GOOS, runtime.GOARCH, false); err != nil {
			t.Fatalf("expected newer release allowed, got %v", err)
		}
	}

	if _, err := StageNativeReleaseWithOptions(context.Background(), rows[0], NativeStageOptions{
		CurrentVersion: "1.2.2",
		DestDir:        t.TempDir(),
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "downgrade") {
		t.Fatalf("expected downgrade rejection error, got %v", err)
	}

	// Windows unsigned releases are normal production artifacts. Other platform
	// defaults remain strict; explicit policy and publisher constraints still win.
	t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "1")
	_ = os.Unsetenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE")
	if got := nativeSignatureRequired(""); got != (runtime.GOOS != "windows") {
		t.Fatalf("unexpected platform default: %v", got)
	}
	for _, raw := range []string{"0", "false", "no"} {
		t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", raw)
		if nativeSignatureRequired("") {
			t.Fatalf("explicit opt-out %q ignored", raw)
		}
	}
	for _, raw := range []string{"1", "true", "yes", "invalid"} {
		t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", raw)
		if !nativeSignatureRequired("") {
			t.Fatalf("explicit strict policy %q ignored", raw)
		}
	}
	t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "")
	if got := nativeSignatureRequired(""); got != (runtime.GOOS != "windows") {
		t.Fatal("empty policy differs between tests and production")
	}
	t.Setenv("WHALEISLE_UPDATE_REQUIRE_SIGNATURE", "0")
	if !nativeSignatureRequired("WhaleIsle") {
		t.Fatal("expected explicit publisher to enforce signature verification")
	}
}

func TestStageFileNameSanitizesDisallowedCharacters(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		url  string
		want string
	}{
		{
			name: "clean exe preserved",
			url:  "https://example.com/releases/WhaleIsle-1.2.3_x64.exe?sig=abc",
			want: "WhaleIsle-1.2.3_x64.exe",
		},
		{
			name: "clean dmg preserved",
			url:  "https://example.com/releases/WhaleIsle-1.2.3-arm64.dmg",
			want: "WhaleIsle-1.2.3-arm64.dmg",
		},
		{
			name: "left single smart quote U+2018 with semicolon",
			url:  "https://example.com/releases/setup\u2018;calc.exe",
			want: defaultStageExeName,
		},
		{
			name: "right single smart quote U+2019 with semicolon",
			url:  "https://example.com/releases/setup\u2019;whoami.exe",
			want: defaultStageExeName,
		},
		{
			name: "single low-9 quote U+201A with semicolon",
			url:  "https://example.com/releases/setup\u201a;cmd.exe",
			want: defaultStageExeName,
		},
		{
			name: "single high-reversed-9 quote U+201B with semicolon",
			url:  "https://example.com/releases/setup\u201b;powershell.exe",
			want: defaultStageExeName,
		},
		{
			name: "percent-encoded U+2019 and semicolon",
			url:  "https://example.com/releases/setup%E2%80%99%3Bcalc.exe",
			want: defaultStageExeName,
		},
		{
			name: "malicious dmg falls back to default dmg",
			url:  "https://example.com/releases/setup\u2019;id.dmg",
			want: defaultStageDmgName,
		},
		{
			name: "ascii single quote and spaces rejected",
			url:  "https://example.com/releases/Whale'Isle setup.exe",
			want: defaultStageExeName,
		},
		{
			name: "control character rejected",
			url:  "https://example.com/releases/setup%00evil.exe",
			want: defaultStageExeName,
		},
		{
			name: "trailing dot rejected",
			url:  "https://example.com/releases/setup.exe.",
			want: defaultStageExeName,
		},
		{
			name: "empty path falls back",
			url:  "https://example.com/",
			want: defaultStageExeName,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stageFileName(dir, tc.url)
			want := filepath.Join(dir, tc.want)
			if got != want {
				t.Fatalf("stageFileName(%q) = %q, want %q", tc.url, got, want)
			}
			// Must be deterministic across resume attempts.
			if again := stageFileName(dir, tc.url); again != got {
				t.Fatalf("stageFileName not deterministic: %q != %q", again, got)
			}
		})
	}
}

func TestDownloadAndStageOptsSanitizesMaliciousURLFilename(t *testing.T) {
	payload := []byte("installer-bytes")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	var probedPath string
	origProbe := authenticodeProbe
	authenticodeProbe = func(ctx context.Context, path string) (SignatureInfo, error) {
		probedPath = path
		return SignatureInfo{Status: SignatureValid, Publisher: "CN=WhaleIsle"}, nil
	}
	t.Cleanup(func() { authenticodeProbe = origProbe })

	dir := t.TempDir()
	maliciousURL := srv.URL + "/WhaleIsle%E2%80%99%3Bcalc.exe"
	res, err := DownloadAndStageOpts(context.Background(), StageOptions{
		ReleaseURL:       maliciousURL,
		DestDir:          dir,
		HTTPClient:       srv.Client(),
		RequireSignature: true,
	})
	if err != nil {
		t.Fatalf("DownloadAndStageOpts failed: %v", err)
	}
	wantPath := filepath.Join(dir, defaultStageExeName)
	if res.Path != wantPath {
		t.Fatalf("staged path = %q, want %q", res.Path, wantPath)
	}
	if res.Path != stageFileName(dir, maliciousURL) {
		t.Fatalf("DownloadAndStageOpts path %q != stageFileName %q", res.Path, stageFileName(dir, maliciousURL))
	}
	if probedPath != wantPath {
		t.Fatalf("CheckSignature received %q, want sanitized %q", probedPath, wantPath)
	}
}

func assertNoFilesOutsideDestDir(t *testing.T, workDir, destDir string) {
	t.Helper()
	absDest, err := filepath.Abs(filepath.Clean(destDir))
	if err != nil {
		t.Fatalf("resolve destDir: %v", err)
	}
	err = filepath.WalkDir(workDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		absPath, err := filepath.Abs(filepath.Clean(p))
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(absDest, absPath)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Errorf("unexpected file created outside DestDir (%s): %s", absDest, absPath)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk workDir: %v", err)
	}
}

func TestStageFileNameSanitizationAndContainment(t *testing.T) {
	destDir := filepath.Join(t.TempDir(), "parent", "staging")
	cases := []struct {
		url      string
		wantLeaf string
	}{
		{"https://example.com/release/..", defaultStageFileName},
		{"https://example.com/release/..?q=1", defaultStageFileName},
		{"https://example.com/release/..#frag", defaultStageFileName},
		{"https://example.com/release/.", defaultStageFileName},
		{"https://example.com/", defaultStageFileName},
		{"https://example.com/release/", defaultStageFileName},
		{"https://example.com/C:", defaultStageFileName},
		{"https://example.com/C:setup.exe", defaultStageFileName},
		{"https://example.com/release/%2e%2e", defaultStageFileName},
		{"https://example.com/release/WhaleIsle-Setup.exe", "WhaleIsle-Setup.exe"},
		{"https://example.com/release/WhaleIsle.dmg?sig=1#top", "WhaleIsle.dmg"},
	}
	for _, tc := range cases {
		if got := stageLeafName(tc.url); got != tc.wantLeaf {
			t.Errorf("stageLeafName(%q) = %q, want %q", tc.url, got, tc.wantLeaf)
		}
		wantPath := filepath.Join(destDir, tc.wantLeaf)
		if gotPath := stageFileName(destDir, tc.url); gotPath != wantPath {
			t.Errorf("stageFileName(%q, %q) = %q, want %q", destDir, tc.url, gotPath, wantPath)
		}
		if err := ensurePathWithinDir(destDir, wantPath); err != nil {
			t.Errorf("ensurePathWithinDir(%q, %q) unexpected error: %v", destDir, wantPath, err)
		}
	}

	// Containment helper must reject parent escapes, DestDir itself, and nested subpaths.
	for _, bad := range []string{
		destDir,
		filepath.Join(destDir, ".."),
		filepath.Join(destDir, "..", "parent.part"),
		filepath.Join(destDir, "nested", "installer.exe"),
	} {
		if err := ensurePathWithinDir(destDir, bad); err == nil {
			t.Errorf("ensurePathWithinDir(%q, %q) unexpectedly succeeded", destDir, bad)
		}
	}

	// receiveUpdatePayload must fail before any filesystem read/write on escaping leaf names.
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(destDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, badLeaf := range []string{"..", "../parent.part", ".", "sub/file.part"} {
		if _, _, err := receiveUpdatePayload(context.Background(), StageOptions{
			Resume:       true,
			ReleaseURL:   "http://127.0.0.1/release/..",
			ExpectSHA256: strings.Repeat("a", 64),
			ExpectSize:   16,
		}, nil, root, destDir, badLeaf, 1024); err == nil {
			t.Errorf("receiveUpdatePayload with bad leaf %q unexpectedly succeeded", badLeaf)
		}
	}
	assertNoFilesOutsideDestDir(t, filepath.Dir(filepath.Dir(destDir)), destDir)
}

func TestDownloadAndStageOptsResumeConfinesTraversalURLs(t *testing.T) {
	payload := []byte("first-8!remaining-staged-payload")
	sum := sha256.Sum256(payload)
	sumHex := hex.EncodeToString(sum[:])

	suffixes := []string{
		"/release/..",
		"/release/..?q=1",
		"/release/..#frag",
		"/release/.",
		"/release/",
		"/C:",
	}
	for _, suffix := range suffixes {
		t.Run(suffix, func(t *testing.T) {
			var interrupt bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if interrupt {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(payload[:8])
					if f, ok := w.(http.Flusher); ok {
						f.Flush()
					}
					<-r.Context().Done()
					return
				}
				if rng := r.Header.Get("Range"); rng == "bytes=8-" {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes 8-%d/%d", len(payload)-1, len(payload)))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(payload[8:])
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			}))
			defer srv.Close()

			workDir := t.TempDir()
			destDir := filepath.Join(workDir, "parent", "staging")
			releaseURL := srv.URL + suffix

			// First pass: interrupt mid-download with Resume: true to verify .part and .part.json stay inside destDir.
			interrupt = true
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := DownloadAndStageOpts(ctx, StageOptions{
				ReleaseURL:   releaseURL,
				DestDir:      destDir,
				Resume:       true,
				HTTPClient:   srv.Client(),
				ExpectSHA256: sumHex,
				ExpectSize:   int64(len(payload)),
				OnProgress: func(received, _ int64) {
					if received >= 8 {
						cancel()
					}
				},
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled on interrupted download, got %v", err)
			}
			assertNoFilesOutsideDestDir(t, workDir, destDir)
			wantPart := filepath.Join(destDir, defaultStageFileName+".part")
			if st, err := os.Stat(wantPart); err != nil || st.Size() != 8 {
				t.Fatalf("expected 8-byte partial inside destDir at %s, got st=%v err=%v", wantPart, st, err)
			}
			if _, err := os.Stat(wantPart + ".json"); err != nil {
				t.Fatalf("expected resume metadata inside destDir at %s.json, got err=%v", wantPart, err)
			}

			// Second pass: resume and complete staging strictly inside destDir.
			interrupt = false
			res, err := DownloadAndStageOpts(context.Background(), StageOptions{
				ReleaseURL:   releaseURL,
				DestDir:      destDir,
				Resume:       true,
				HTTPClient:   srv.Client(),
				ExpectSHA256: sumHex,
				ExpectSize:   int64(len(payload)),
			})
			if err != nil {
				t.Fatalf("DownloadAndStageOpts(%q) failed: %v", releaseURL, err)
			}
			wantDest := filepath.Join(destDir, defaultStageFileName)
			if res.Path != wantDest {
				t.Fatalf("staged path = %q, want %q", res.Path, wantDest)
			}
			got, err := os.ReadFile(res.Path)
			if err != nil || string(got) != string(payload) {
				t.Fatalf("staged payload = %q err=%v, want %q", got, err, payload)
			}
			assertNoFilesOutsideDestDir(t, workDir, destDir)
		})
	}
}

func TestApplyBlockPatchOptsResumeConfinesTraversalURLs(t *testing.T) {
	payload := []byte("AAAAAAAA" + "BBBBBBBB" + "CCCCCCCC")
	whole := sha256.Sum256(payload)
	wholeHex := hex.EncodeToString(whole[:])
	info := BlockMapInfo{FileSize: int64(len(payload))}
	for off := 0; off < len(payload); off += 8 {
		blk := sha256.Sum256(payload[off : off+8])
		info.Blocks = append(info.Blocks, BlockEntry{
			Offset: int64(off),
			Size:   8,
			SHA256: hex.EncodeToString(blk[:]),
		})
	}

	suffixes := []string{
		"/release/..",
		"/release/..?q=1",
		"/release/.",
	}
	for _, suffix := range suffixes {
		t.Run(suffix, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				start, end, ok := parseBytesRange(r.Header.Get("Range"), int64(len(payload)))
				if !ok {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(payload)
					return
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start : end+1])
			}))
			defer srv.Close()

			oldPath := filepath.Join(t.TempDir(), "base.exe")
			if err := os.WriteFile(oldPath, []byte("ZZZZZZZZZZZZZZZZZZZZZZZZ"), 0o600); err != nil {
				t.Fatal(err)
			}

			workDir := t.TempDir()
			patchDestDir := filepath.Join(workDir, "parent", "staging")
			releaseURL := srv.URL + suffix

			// Interrupt after the first block to verify .part stays strictly inside patchDestDir.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			opt := PatchOptions{
				Resume:  true,
				OldPath: oldPath,
				Feed: Feed{
					URL:    releaseURL,
					Size:   int64(len(payload)),
					SHA256: wholeHex,
				},
				BlockMap:   info,
				DestDir:    patchDestDir,
				HTTPClient: srv.Client(),
				OnProgress: func(n, _ int64) {
					if n >= 8 {
						cancel()
					}
				},
			}
			if _, err := ApplyBlockPatchOpts(ctx, opt); !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled on paused block patch, got %v", err)
			}
			assertNoFilesOutsideDestDir(t, workDir, patchDestDir)
			wantPart := filepath.Join(patchDestDir, defaultStageFileName+".part")
			if _, err := os.Stat(wantPart); err != nil {
				t.Fatalf("expected partial file inside patchDestDir at %s, got err=%v", wantPart, err)
			}

			// Resume and complete block patch strictly inside patchDestDir.
			opt.OnProgress = nil
			res, err := ApplyBlockPatchOpts(context.Background(), opt)
			if err != nil {
				t.Fatalf("ApplyBlockPatchOpts(%q) failed: %v", releaseURL, err)
			}
			wantDest := filepath.Join(patchDestDir, defaultStageFileName)
			if res.Path != wantDest {
				t.Fatalf("patched path = %q, want %q", res.Path, wantDest)
			}
			got, err := os.ReadFile(res.Path)
			if err != nil || string(got) != string(payload) {
				t.Fatalf("patched payload = %q err=%v, want %q", got, err, payload)
			}
			assertNoFilesOutsideDestDir(t, workDir, patchDestDir)
		})
	}
}
