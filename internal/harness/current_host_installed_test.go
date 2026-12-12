package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"whaleisle/internal/hostprovenance"
	"whaleisle/internal/paths"
)

// installedProofFixture writes a temp vendor tree shaped like the staged rc.2
// runtime: the session manifest with its five hashed artifacts, the readiness
// record, the gated visual-replies bundle and the dsh-project package. The pin
// is overridden so the fixture's inert bytes can stand in for the release
// bundle; the production pins are restored after the test.
func installedProofFixture(t *testing.T) (vendor string, safety sessionRuntimeSafety, manifest map[string]any) {
	t.Helper()
	previous := rc2SessionRuntimeSafety
	prevDshProjectLookup := dshProjectProfileLookup
	t.Cleanup(func() {
		rc2SessionRuntimeSafety = previous
		dshProjectProfileLookup = prevDshProjectLookup
	})

	base := t.TempDir()
	vendor = filepath.Join(base, "vendor")
	if err := os.MkdirAll(filepath.Join(base, "node"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(vendor, 0700); err != nil {
		t.Fatal(err)
	}
	nodeBytes := []byte("inert bundled Node fixture")
	if err := os.WriteFile(filepath.Join(base, "node", "node.exe"), nodeBytes, 0600); err != nil {
		t.Fatal(err)
	}

	writeFile := func(rel string, data []byte) {
		t.Helper()
		file := filepath.Join(vendor, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	digest := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}
	bundle := []byte("// " + installedVisualReplyGateMarkers[0] + "\n// POST " + installedVisualReplyGateMarkers[1] + "\n")
	events, err := json.Marshal(desktopSessionEventTypes)
	if err != nil {
		t.Fatal(err)
	}
	artifacts := map[string]string{}
	for i, name := range sessionRuntimeArtifacts {
		var data []byte
		switch i {
		case 0:
			data = []byte(`{"upstream":"rc.2"}`)
		case 2:
			data = append(append([]byte("const KNOWN_SESSION_EVENT_TYPES = new Set("), events...), []byte(");")...)
		case 4:
			data = bundle
		default:
			data = []byte("// inert " + name)
		}
		writeFile(name, data)
		artifacts[name] = digest(data)
	}
	safety = sessionRuntimeSafety{
		ID:           previous.ID,
		BaseSHA256:   digest([]byte("base")),
		PatchSHA256:  digest([]byte("patch")),
		OutputSHA256: artifacts[sessionRuntimeArtifacts[4]],
	}
	rc2SessionRuntimeSafety = safety

	dshProjectVersion := hostprovenance.DshProjects()[0].Version
	dshProjectHashes := map[string]string{}
	for _, rel := range hostprovenance.DshProjectArtifacts() {
		var data []byte
		if rel == "package.json" {
			data = []byte(`{"name":"dsh-project","version":"` + dshProjectVersion + `"}`)
		} else {
			data = []byte("// inert dsh-project/" + rel)
		}
		writeFile("dsh-project/"+rel, data)
		dshProjectHashes[rel] = digest(data)
	}
	dshProjectProfileLookup = func(version string) (hostprovenance.DshProjectProfile, bool) {
		if version != dshProjectVersion {
			return hostprovenance.DshProjectProfile{}, false
		}
		cloned := make(map[string]string, len(dshProjectHashes))
		for k, v := range dshProjectHashes {
			cloned[k] = v
		}
		return hostprovenance.DshProjectProfile{
			Version:   version,
			Platforms: []string{"windows", "darwin"},
			Artifacts: cloned,
		}, true
	}

	manifest = map[string]any{
		"schemaVersion": 1, "cliVersion": "0.2.1-rc.2",
		"harnessPin": map[string]string{
			"repo": "https://github.com/deepseek-ai/deepseek-harness.git",
			"ref":  "dsh-v0.2.1-rc.2", "sha": sessionRuntimeHarnessCommit, "npm": "0.2.1-rc.2",
		},
		"requiredEventTypes": desktopSessionEventTypes,
		"artifacts":          artifacts,
		"safetyPatch":        safety,
		"dshProject": map[string]any{
			"version":   dshProjectVersion,
			"artifacts": dshProjectHashes,
		},
		"node": map[string]string{"path": "node/node.exe", "sha256": digest(nodeBytes)},
	}
	writeManifest := func() {
		t.Helper()
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(sessionRuntimeManifestName, raw)
	}
	writeManifest()
	raw, err := json.Marshal(safety)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(installedReadinessRecordName, raw)
	return vendor, safety, manifest
}

func TestInstalledRuntimeProofAcceptsTheStagedRc2(t *testing.T) {
	vendor, _, _ := installedProofFixture(t)
	// The source-build manifest must be absent for this path.
	if _, err := os.Stat(filepath.Join(vendor, "current-host-build.json")); !os.IsNotExist(err) {
		t.Fatal("fixture must not carry a source-build manifest")
	}
	c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
	if !c.ArtifactsReady || !c.ProjectArtifactsReady || !c.ReadinessGuardReady || !c.VisualReplyReader {
		t.Fatalf("installed proof rejected: %+v", c)
	}
	if c.SourceCommit != sessionRuntimeHarnessCommit {
		t.Fatalf("source commit = %q, want the rc.2 pin", c.SourceCommit)
	}
	if c.Project || c.Team || c.VisualReplies || c.Reason == "" {
		t.Fatalf("bridges were not reported from the caller: %+v", c)
	}
	full := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{Project: true, ProjectOverlay: true, HTMLPreview: true, VisualReplyIsolation: true})
	if !full.Project || !full.Team || !full.VisualReplies || full.Reason != "" {
		t.Fatalf("full bridges on a proven runtime: %+v", full)
	}
	// The launch check still passes for the installed runtime, unchanged.
	if err := ValidateCurrentHostForLaunch(filepath.Join(vendor, "deepseek-harness")); err != nil {
		t.Fatalf("installed runtime rejected for launch: %v", err)
	}
}

func TestInstalledRuntimeProofRC4KeepsVersionAndGateTogether(t *testing.T) {
	vendor, safety, manifest := installedProofFixture(t)
	previous := rc4SessionRuntimeSafety
	rc4SessionRuntimeSafety = safety
	t.Cleanup(func() { rc4SessionRuntimeSafety = previous })
	manifest["cliVersion"] = "0.2.1-rc.4"
	pin := manifest["harnessPin"].(map[string]string)
	pin["ref"], pin["npm"], pin["sha"] = "dsh-v0.2.1-rc.4", "0.2.1-rc.4", sessionRuntimeRC4Commit
	write := func() {
		t.Helper()
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(vendor, sessionRuntimeManifestName), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
	if !c.ArtifactsReady || c.SourceCommit != sessionRuntimeRC4Commit {
		t.Fatalf("rc.4 capability identity: %+v", c)
	}
	if err := ValidateCurrentHostForLaunch(filepath.Join(vendor, "deepseek-harness")); err != nil {
		t.Fatal(err)
	}
	pin["sha"] = sessionRuntimeHarnessCommit
	write()
	if err := ValidateCurrentHostForLaunch(filepath.Join(vendor, "deepseek-harness")); err == nil {
		t.Fatal("rc.4 accepted an rc.2 provenance pin")
	}
	pin["sha"] = sessionRuntimeRC4Commit
	manifest["safetyPatch"] = previous
	write()
	if err := ValidateCurrentHostForLaunch(filepath.Join(vendor, "deepseek-harness")); err == nil {
		t.Fatal("rc.4 accepted a gate that differs from the bundled bytes")
	}
}

func TestInstalledRuntimeProofFailsClosed(t *testing.T) {
	t.Run("corrupted readiness record", func(t *testing.T) {
		vendor, safety, _ := installedProofFixture(t)
		safety.OutputSHA256 = strings.Repeat("0", 64)
		raw, _ := json.Marshal(safety)
		if err := os.WriteFile(filepath.Join(vendor, installedReadinessRecordName), raw, 0600); err != nil {
			t.Fatal(err)
		}
		c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
		if c.ArtifactsReady || !strings.Contains(c.Reason, "readiness record") {
			t.Fatalf("corrupted readiness record accepted: %+v", c)
		}
	})
	t.Run("missing readiness record", func(t *testing.T) {
		vendor, _, _ := installedProofFixture(t)
		if err := os.Remove(filepath.Join(vendor, installedReadinessRecordName)); err != nil {
			t.Fatal(err)
		}
		c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
		if c.ArtifactsReady || !strings.Contains(c.Reason, "readiness record is missing") {
			t.Fatalf("missing readiness record accepted: %+v", c)
		}
	})
	t.Run("missing gate marker", func(t *testing.T) {
		vendor, safety, manifest := installedProofFixture(t)
		// Keep the pin honest for the marker-less bytes, so only the marker check
		// can reject it.
		plain := []byte("// no gate here\n")
		bundle := filepath.Join(vendor, filepath.FromSlash(installedVisualRepliesBundle))
		if err := os.WriteFile(bundle, plain, 0600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(plain)
		digest := hex.EncodeToString(sum[:])
		safety.OutputSHA256 = digest
		rc2SessionRuntimeSafety = safety
		manifest["safetyPatch"] = safety
		manifest["artifacts"].(map[string]string)[installedVisualRepliesBundle] = digest
		raw, _ := json.Marshal(manifest)
		if err := os.WriteFile(filepath.Join(vendor, sessionRuntimeManifestName), raw, 0600); err != nil {
			t.Fatal(err)
		}
		record, _ := json.Marshal(safety)
		if err := os.WriteFile(filepath.Join(vendor, installedReadinessRecordName), record, 0600); err != nil {
			t.Fatal(err)
		}
		c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
		if c.ArtifactsReady || !strings.Contains(c.Reason, "lacks the readiness gate") {
			t.Fatalf("marker-less bundle accepted: %+v", c)
		}
	})
	t.Run("missing dsh-project package", func(t *testing.T) {
		vendor, _, _ := installedProofFixture(t)
		if err := os.Remove(filepath.Join(vendor, filepath.FromSlash(installedProjectArtifacts[0]))); err != nil {
			t.Fatal(err)
		}
		c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{Project: true, ProjectOverlay: true, HTMLPreview: true, VisualReplyIsolation: true})
		if !c.ArtifactsReady || !c.ReadinessGuardReady || !c.VisualReplies {
			t.Fatalf("dsh-project failure should not block core chat readiness: %+v", c)
		}
		if c.ProjectArtifactsReady || c.Project || c.Team || !strings.Contains(c.Reason, "Project package is incomplete") {
			t.Fatalf("incomplete Project package accepted: %+v", c)
		}
	})
	t.Run("modified pinned dsh-project file", func(t *testing.T) {
		for _, rel := range hostprovenance.DshProjectArtifacts() {
			t.Run(rel, func(t *testing.T) {
				vendor, _, _ := installedProofFixture(t)
				target := filepath.Join(vendor, "dsh-project", filepath.FromSlash(rel))
				var modified []byte
				if rel == "package.json" {
					modified = []byte(`{"name":"dsh-project","version":"` + hostprovenance.DshProjects()[0].Version + `","tampered":true}`)
				} else {
					modified = []byte("// tampered " + rel)
				}
				if err := os.WriteFile(target, modified, 0600); err != nil {
					t.Fatal(err)
				}
				c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{Project: true, ProjectOverlay: true, HTMLPreview: true, VisualReplyIsolation: true})
				if !c.ArtifactsReady || !c.ReadinessGuardReady || !c.VisualReplies {
					t.Fatalf("dsh-project tamper should not block core chat: %+v", c)
				}
				if c.ProjectArtifactsReady || c.Project || c.Team || !strings.Contains(c.Reason, "hash mismatch") {
					t.Fatalf("tampered dsh-project/%s accepted: %+v", rel, c)
				}
				if err := ValidateCurrentHostForLaunch(filepath.Join(vendor, "deepseek-harness")); err != nil {
					t.Fatalf("core Host launch blocked by dsh-project tamper: %v", err)
				}
			})
		}
	})
	t.Run("downgraded dsh-project package version", func(t *testing.T) {
		vendor, _, _ := installedProofFixture(t)
		pkgPath := filepath.Join(vendor, "dsh-project", "package.json")
		if err := os.WriteFile(pkgPath, []byte(`{"name":"dsh-project","version":"0.3.12"}`), 0600); err != nil {
			t.Fatal(err)
		}
		c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{Project: true, ProjectOverlay: true, HTMLPreview: true, VisualReplyIsolation: true})
		if !c.ArtifactsReady || !c.ReadinessGuardReady {
			t.Fatalf("dsh-project downgrade should not block core chat: %+v", c)
		}
		if c.ProjectArtifactsReady || c.Project || c.Team || !strings.Contains(c.Reason, "unsupported") {
			t.Fatalf("downgraded dsh-project version accepted: %+v", c)
		}
		if err := ValidateCurrentHostForLaunch(filepath.Join(vendor, "deepseek-harness")); err != nil {
			t.Fatalf("core Host launch blocked by dsh-project downgrade: %v", err)
		}
	})
	t.Run("missing dshProject section in manifest", func(t *testing.T) {
		vendor, _, manifest := installedProofFixture(t)
		delete(manifest, "dshProject")
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(vendor, sessionRuntimeManifestName), raw, 0600); err != nil {
			t.Fatal(err)
		}
		c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{Project: true, ProjectOverlay: true})
		if !c.ArtifactsReady || c.ProjectArtifactsReady || c.Project || c.Team || !strings.Contains(c.Reason, "dsh-project provenance record is missing") {
			t.Fatalf("manifest without dshProject accepted for Project: %+v", c)
		}
	})
	t.Run("no manifest at all", func(t *testing.T) {
		vendor := t.TempDir()
		c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
		if c.ArtifactsReady || c.Reason == "" {
			t.Fatalf("empty vendor accepted: %+v", c)
		}
	})
	t.Run("changed session artifact", func(t *testing.T) {
		vendor, _, _ := installedProofFixture(t)
		file := filepath.Join(vendor, filepath.FromSlash(sessionRuntimeArtifacts[1]))
		if err := os.WriteFile(file, []byte("// changed"), 0600); err != nil {
			t.Fatal(err)
		}
		c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
		if c.ArtifactsReady || !strings.Contains(c.Reason, "artifact changed") {
			t.Fatalf("changed artifact accepted: %+v", c)
		}
	})
	t.Run("same-size same-mtime replaced readiness record invalidates cache", func(t *testing.T) {
		vendor, safety, _ := installedProofFixture(t)
		first := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
		if !first.ArtifactsReady {
			t.Fatalf("initial proof unexpectedly failed: %+v", first)
		}
		recordPath := filepath.Join(vendor, installedReadinessRecordName)
		origInfo, err := os.Stat(recordPath)
		if err != nil {
			t.Fatal(err)
		}
		origBytes, err := os.ReadFile(recordPath)
		if err != nil {
			t.Fatal(err)
		}
		// Replace the outputSha256 byte-for-byte with an equal-length digest and restore mtime.
		replacedSHA := strings.Repeat("0", len(safety.OutputSHA256))
		if replacedSHA == safety.OutputSHA256 {
			replacedSHA = strings.Repeat("1", len(safety.OutputSHA256))
		}
		tampered := strings.Replace(string(origBytes), safety.OutputSHA256, replacedSHA, 1)
		if len(tampered) != len(origBytes) || tampered == string(origBytes) {
			t.Fatalf("fixture failed to build equal-length tampered record")
		}
		if err := os.WriteFile(recordPath, []byte(tampered), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(recordPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
			t.Fatal(err)
		}
		second := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
		if second.ArtifactsReady || !strings.Contains(second.Reason, "readiness record") {
			t.Fatalf("same-size/same-mtime tampered readiness record was accepted from cache: %+v", second)
		}
	})
	t.Run("same-size same-mtime replaced manifest invalidates staged runtime cache", func(t *testing.T) {
		vendor, _, manifest := installedProofFixture(t)
		first := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
		if !first.ArtifactsReady {
			t.Fatalf("initial proof unexpectedly failed: %+v", first)
		}
		manifestPath := filepath.Join(vendor, sessionRuntimeManifestName)
		origInfo, err := os.Stat(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		origBytes, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		pinSHA, _ := manifest["harnessPin"].(map[string]string)["sha"]
		tamperedSHA := strings.Repeat("f", len(pinSHA))
		if tamperedSHA == pinSHA {
			tamperedSHA = strings.Repeat("e", len(pinSHA))
		}
		tampered := strings.Replace(string(origBytes), pinSHA, tamperedSHA, 1)
		if len(tampered) != len(origBytes) || tampered == string(origBytes) {
			t.Fatalf("fixture failed to build equal-length tampered manifest")
		}
		if err := os.WriteFile(manifestPath, []byte(tampered), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(manifestPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
			t.Fatal(err)
		}
		second := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
		if second.ArtifactsReady || !strings.Contains(second.Reason, "unsupported provenance") {
			t.Fatalf("same-size/same-mtime tampered manifest was accepted via staged cache: %+v", second)
		}
	})
}

// TestSourceBuildManifestKeepsItsBranch makes sure an installed proof never
// speaks for a source build: when current-host-build.json is present, only that
// manifest decides, exactly as before.
func TestSourceBuildManifestKeepsItsBranch(t *testing.T) {
	vendor, _, _ := installedProofFixture(t)
	raw, err := json.Marshal(map[string]any{
		"schemaVersion": 1, "sourceCommit": "unsupported", "buildProfile": "official",
		"platform": "win32", "arch": "x64", "artifacts": map[string]string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vendor, "current-host-build.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	c := ReadCurrentHostCapabilities(vendor, CurrentHostBridges{})
	if c.ArtifactsReady || !strings.Contains(c.Reason, "provenance is unsupported") {
		t.Fatalf("installed proof overrode the source-build manifest: %+v", c)
	}
}

// TestHarnessTestsNeverReachTheRealProfileCache pins the isolation this file
// relies on. The digest cache resolves through paths.UserDataDir(), which falls
// back to the user's real data directory whenever no override is set, so a test
// that clears the override must still be unable to reach it.
func TestHarnessTestsNeverReachTheRealProfileCache(t *testing.T) {
	t.Setenv(paths.EnvUserData, "")
	if userData, cachePath := diskDigestCacheFile(); userData != "" || cachePath != "" {
		t.Fatalf("test binary resolved the real profile cache at %s", cachePath)
	}
}

// TestHarnessTestsRunAgainstAnIsolatedProfile checks the isolation the package
// installs once, for every test: each capability read hashes artifacts through
// paths.UserDataDir(), and none of them may land in the user profile.
func TestHarnessTestsRunAgainstAnIsolatedProfile(t *testing.T) {
	current, isolated := paths.UserDataDir(), paths.DefaultUserDataDir()
	if current == "" || current == isolated {
		t.Fatalf("harness tests run against the user profile: %s", current)
	}
}

func TestInstalledRuntimeProofMemoizesStampsWithoutRehashing(t *testing.T) {
	vendor, _, _ := installedProofFixture(t)
	var hashCalls atomic.Int32
	counter := func(string) { hashCalls.Add(1) }
	prev := onFileSHA256Call.Swap(&counter)
	t.Cleanup(func() { onFileSHA256Call.Store(prev) })

	bridges := CurrentHostBridges{Project: true, ProjectOverlay: true, HTMLPreview: true, VisualReplyIsolation: true}
	first := ReadCurrentHostCapabilities(vendor, bridges)
	if !first.ArtifactsReady || !first.ProjectArtifactsReady || !first.Project || !first.Team || !first.VisualReplies || first.Reason != "" {
		t.Fatalf("first valid capability read failed: %+v", first)
	}
	if hashCalls.Load() == 0 {
		t.Fatal("expected initial capability read to compute file hashes")
	}

	hashCalls.Store(0)
	second := ReadCurrentHostCapabilities(vendor, bridges)
	if !second.ArtifactsReady || !second.ProjectArtifactsReady || !second.Project || !second.Team || !second.VisualReplies || second.Reason != "" {
		t.Fatalf("second cached capability read failed: %+v", second)
	}
	if got := hashCalls.Load(); got != 0 {
		t.Fatalf("repeated ReadCurrentHostCapabilities re-hashed %d files instead of hitting memoized stamp cache", got)
	}

	// Mutating a pinned dsh-project file must invalidate the stamp cache.
	if err := os.WriteFile(filepath.Join(vendor, "dsh-project", "lib", "service.js"), []byte("// mutated after cache"), 0600); err != nil {
		t.Fatal(err)
	}
	third := ReadCurrentHostCapabilities(vendor, bridges)
	if !third.ArtifactsReady || third.ProjectArtifactsReady || third.Project || third.Team || !strings.Contains(third.Reason, "hash mismatch") {
		t.Fatalf("mutated dsh-project file was not detected after cache hit: %+v", third)
	}
}
