package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"whaleisle/internal/hostprovenance"
	"whaleisle/internal/startuptrace"
)

var (
	CurrentHostReadinessGuardID     = hostprovenance.SourceBuildGuard()
	CurrentHostReadinessPatchSHA256 = hostprovenance.DefaultSourceBuild().ReadinessPatchSHA

	CurrentHostSourceCommit   = hostprovenance.DefaultSourceBuild().Commit
	CurrentHostE9SourceCommit = mustSourceBuildCommitByID("e9")
)

func mustSourceBuildCommitByID(id string) string {
	for _, src := range hostprovenance.SourceBuilds() {
		if src.ID == id {
			return src.Commit
		}
	}
	panic("missing hostprovenance source build " + id)
}

func supportedCurrentHostSource(commit string) bool {
	return hostprovenance.IsSourceBuildCommit(commit)
}

// Bridge readiness must come from the running desktop implementation, not a
// server setting or a package's shared version number. Overlay readiness means
// the original Project adapter successfully resolved peers in this profile.
type CurrentHostBridges struct {
	Project              bool
	ProjectOverlay       bool
	HTMLPreview          bool
	VisualReplyIsolation bool
}

type CurrentHostCapabilities struct {
	SourceCommit          string `json:"sourceCommit,omitempty"`
	ArtifactsReady        bool   `json:"artifactsReady"`
	ProjectArtifactsReady bool   `json:"projectArtifactsReady"`
	ReadinessGuardReady   bool   `json:"readinessGuardReady"`
	VisualReplyReader     bool   `json:"visualReplyReader"`
	Project               bool   `json:"project"`
	Team                  bool   `json:"team"`
	VisualReplies         bool   `json:"visualReplies"`
	Reason                string `json:"reason,omitempty"`
	ProjectReason         string `json:"projectReason,omitempty"`
}

var currentHostArtifacts = []string{
	"deepseek-harness/apps/cli/lib/bin.js", "deepseek-harness/apps/web/dist/index.html",
	"deepseek-harness/packages/experimental/agent-team/lib/index.js",
	"deepseek-harness/packages/experimental/agent-team-profile/lib/index.js",
	"deepseek-harness/packages/experimental/tool-agent-team/lib/index.js",
	"deepseek-harness/packages/experimental/client-ui-agent-team/lib/index.js",
	"deepseek-harness/packages/client/ui-visual-replies/lib/index.js",
	"deepseek-harness/packages/api/session-controller/lib/index.js",
	"deepseek-harness/packages/client/ui-visual-replies/lib/client.js",
	"dsh-project/lib/index.js", "dsh-project/lib/transport.js", "dsh-project/client/client.js",
}

// The installed rc.2 runtime ships no source-build manifest. Its own staged-
// session proof is at least as strict: the rc.2 pins and artifact hashes in
// host-session-runtime.json (validated by validateStagedSessionRuntime, which
// already requires the visual-readiness output hash), the readiness record that
// names the same pinned triple, the gate marker inside that bundle, and the
// Project package the desktop bridge stages into the profile.
const installedReadinessRecordName = "session-runtime-readiness.json"
const installedVisualRepliesBundle = "deepseek-harness/packages/client/ui-visual-replies/lib/index.js"

// installedVisualReplyGateMarkers are the strings the rc.2 readiness stage adds
// to the released bundle (round146 §10.2). A hash alone proves the bytes are the
// pinned build; the markers prove we know which build that is.
var installedVisualReplyGateMarkers = []string{
	"MyGo visual reply readiness gate v1",
	"/desktop/html-preview/status",
}

// installedProjectArtifacts are all pinned dsh-project files verified by
// version and SHA-256 against host-session-runtime.json and hostprovenance.
var installedProjectArtifacts = func() []string {
	rels := hostprovenance.DshProjectArtifacts()
	out := make([]string, len(rels))
	for i, rel := range rels {
		out[i] = "dsh-project/" + rel
	}
	return out
}()

type dshProjectManifest struct {
	Version   string            `json:"version"`
	Artifacts map[string]string `json:"artifacts"`
}

var dshProjectProfileLookup = hostprovenance.DshProjectByVersion

func validateDshProjectArtifacts(vendorDir string, recorded *dshProjectManifest) error {
	if recorded == nil {
		return fmt.Errorf("dsh-project provenance record is missing from Host manifest")
	}
	pkgPath := filepath.Join(vendorDir, "dsh-project", "package.json")
	pkgBytes, err := os.ReadFile(pkgPath)
	if err != nil {
		return fmt.Errorf("Installed Host Project package is incomplete: dsh-project/package.json")
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(pkgBytes, &pkg); err != nil || strings.TrimSpace(pkg.Version) == "" {
		return fmt.Errorf("Installed Host dsh-project/package.json is invalid or missing version")
	}
	pin, ok := dshProjectProfileLookup(pkg.Version)
	if !ok {
		return fmt.Errorf("Installed Host dsh-project version %q is unsupported", pkg.Version)
	}
	if recorded.Version != pkg.Version {
		return fmt.Errorf("Installed Host dsh-project version mismatch: manifest=%q package=%q", recorded.Version, pkg.Version)
	}
	required := hostprovenance.DshProjectArtifacts()
	if len(recorded.Artifacts) != len(required) {
		return fmt.Errorf("Installed Host dsh-project manifest artifact hashes are incomplete")
	}
	for _, rel := range required {
		filePath := filepath.Join(vendorDir, "dsh-project", filepath.FromSlash(rel))
		if st, err := os.Stat(filePath); err != nil || st.IsDir() {
			return fmt.Errorf("Installed Host Project package is incomplete: dsh-project/%s", rel)
		}
		digest, err := fileSHA256(filePath)
		if err != nil {
			return fmt.Errorf("Installed Host dsh-project artifact unreadable: dsh-project/%s", rel)
		}
		if pin.Artifacts[rel] != digest {
			return fmt.Errorf("Installed Host dsh-project artifact hash mismatch: dsh-project/%s", rel)
		}
		if recorded.Artifacts[rel] != digest {
			return fmt.Errorf("Installed Host dsh-project manifest hash mismatch: dsh-project/%s", rel)
		}
	}
	return nil
}

type installedCapabilitiesEntry struct {
	stamps           [15]fileStamp
	manifestRaw      string
	readinessRaw     string
	dshProjectPkgRaw string
	sourceCommit     string
	projectReady     bool
	projectReason    string
}

var verifiedInstalledCapsCache sync.Map // string(clean vendorDir) -> installedCapabilitiesEntry

func installedCapabilitiesStamps(vendorDir string) ([15]fileStamp, bool) {
	var stamps [15]fileStamp
	staged, ok := stagedSessionRuntimeStamps(vendorDir)
	if !ok {
		return stamps, false
	}
	copy(stamps[:7], staged[:])
	if stamps[7], ok = statFileStamp(filepath.Join(vendorDir, installedReadinessRecordName)); !ok {
		return stamps, false
	}
	for i, name := range installedProjectArtifacts {
		if stamps[8+i], ok = statFileStamp(filepath.Join(vendorDir, filepath.FromSlash(name))); !ok {
			return stamps, false
		}
	}
	return stamps, true
}

func buildInstalledCapabilities(commit string, projectReady bool, projectReason string, bridges CurrentHostBridges) CurrentHostCapabilities {
	c := CurrentHostCapabilities{
		SourceCommit:          commit,
		ArtifactsReady:        true,
		ProjectArtifactsReady: projectReady,
		VisualReplyReader:     true,
		ReadinessGuardReady:   true,
		Project:               projectReady && bridges.Project && bridges.ProjectOverlay,
		ProjectReason:         projectReason,
	}
	c.Team = c.Project
	c.VisualReplies = c.ReadinessGuardReady && bridges.HTMLPreview && bridges.VisualReplyIsolation
	if !projectReady && projectReason != "" {
		c.Reason = projectReason
	} else if !c.Project || !c.VisualReplies {
		c.Reason = "Installed Host artifacts are staged; desktop bridge, Project overlay, or HTML isolation is not ready"
	}
	return c
}

// readInstalledRuntimeCapabilities proves an installed rc.2 runtime. Every check
// fails closed with a Reason; nothing here trusts a self-declared file alone.
func readInstalledRuntimeCapabilities(vendorDir string, bridges CurrentHostBridges) CurrentHostCapabilities {
	cleanVendor := filepath.Clean(vendorDir)
	beforeStamps, hasBefore := installedCapabilitiesStamps(cleanVendor)
	if hasBefore {
		if cached, ok := verifiedInstalledCapsCache.Load(cleanVendor); ok {
			if prior, ok := cached.(installedCapabilitiesEntry); ok && prior.stamps == beforeStamps {
				manifestNow, errM := os.ReadFile(filepath.Join(cleanVendor, sessionRuntimeManifestName))
				readinessNow, errR := os.ReadFile(filepath.Join(cleanVendor, installedReadinessRecordName))
				pkgNow, errP := os.ReadFile(filepath.Join(cleanVendor, "dsh-project", "package.json"))
				if errM == nil && errR == nil && errP == nil &&
					string(manifestNow) == prior.manifestRaw &&
					string(readinessNow) == prior.readinessRaw &&
					string(pkgNow) == prior.dshProjectPkgRaw {
					return buildInstalledCapabilities(prior.sourceCommit, prior.projectReady, prior.projectReason, bridges)
				}
			}
		}
	}
	c := CurrentHostCapabilities{}
	fail := func(reason string) CurrentHostCapabilities { c.Reason = reason; return c }
	// 1. The staged session runtime: release pins, bundled Node, its five hashed
	// artifacts (ui-visual-replies must be the pinned readiness output) and the
	// desktop session event vocabulary. Reused, never duplicated.
	if err := validateStagedSessionRuntime(cleanVendor); err != nil {
		return fail("Installed Host runtime does not prove a supported release assembly: " + err.Error())
	}
	manifestBytes, err := os.ReadFile(filepath.Join(cleanVendor, sessionRuntimeManifestName))
	var manifest struct {
		CLIVersion string              `json:"cliVersion"`
		DshProject *dshProjectManifest `json:"dshProject"`
	}
	if err != nil || json.Unmarshal(manifestBytes, &manifest) != nil {
		return fail("Installed Host runtime manifest is unavailable")
	}
	commit, safety, supported := sessionRuntimeProfile(manifest.CLIVersion)
	if !supported {
		return fail("Installed Host release is unsupported")
	}
	// 2. The readiness record must name the same pinned triple.
	raw, err := os.ReadFile(filepath.Join(cleanVendor, installedReadinessRecordName))
	if err != nil {
		return fail("Installed Host readiness record is missing: " + installedReadinessRecordName)
	}
	var record sessionRuntimeSafety
	if err := json.Unmarshal(raw, &record); err != nil || record != safety {
		return fail("Installed Host readiness record does not pin the visual-readiness gate")
	}
	// 3. The hashed bundle must still carry the gate itself.
	bundle, err := os.ReadFile(filepath.Join(cleanVendor, filepath.FromSlash(installedVisualRepliesBundle)))
	if err != nil {
		return fail("Installed Host visual-replies bundle is missing")
	}
	for _, marker := range installedVisualReplyGateMarkers {
		if !bytes.Contains(bundle, []byte(marker)) {
			return fail("Installed Host visual-replies bundle lacks the readiness gate: " + marker)
		}
	}
	// 4. The Project package the desktop bridge stages into the profile.
	// Provenance failures here are decoupled from core chat readiness so standard
	// non-project sessions can still start while the Project overlay is skipped.
	projectReady := true
	projectReason := ""
	if err := validateDshProjectArtifacts(cleanVendor, manifest.DshProject); err != nil {
		projectReady = false
		projectReason = err.Error()
	}
	if hasBefore && projectReady {
		pkgBytes, errP := os.ReadFile(filepath.Join(cleanVendor, "dsh-project", "package.json"))
		if afterStamps, hasAfter := installedCapabilitiesStamps(cleanVendor); errP == nil && hasAfter && afterStamps == beforeStamps {
			verifiedInstalledCapsCache.Store(cleanVendor, installedCapabilitiesEntry{
				stamps:           beforeStamps,
				manifestRaw:      string(manifestBytes),
				readinessRaw:     string(raw),
				dshProjectPkgRaw: string(pkgBytes),
				sourceCommit:     commit,
				projectReady:     projectReady,
				projectReason:    projectReason,
			})
		}
	}
	// Provenance is the release commit the session runtime pins; the source
	// build's sourceCommit is not claimed here.
	return buildInstalledCapabilities(commit, projectReady, projectReason, bridges)
}

// ReadCurrentHostCapabilities reports only the pinned, successfully built
// assembly. It does not start Host or assume that a bridge is available.
// Call at startup/selection, not once per render: hashes intentionally fail
// closed when an installed artifact differs from the selected build.
//
// A source build is proven by current-host-build.json. Without it, an installed
// rc.2 runtime is proven by its own staged-session record (round146 §10.5), so
// Project mounts on the installed runtime too.
func ReadCurrentHostCapabilities(vendorDir string, bridges CurrentHostBridges) CurrentHostCapabilities {
	endCaps := startuptrace.Begin("runtime.read_capabilities")
	defer endCaps()
	if _, err := os.Stat(filepath.Join(vendorDir, "current-host-build.json")); os.IsNotExist(err) {
		return readInstalledRuntimeCapabilities(vendorDir, bridges)
	}
	c := CurrentHostCapabilities{}
	fail := func(reason string) CurrentHostCapabilities { c.Reason = reason; return c }
	raw, err := os.ReadFile(filepath.Join(vendorDir, "current-host-build.json"))
	if err != nil {
		return fail("Matching current Host build is not staged")
	}
	var m struct {
		SchemaVersion int    `json:"schemaVersion"`
		SourceCommit  string `json:"sourceCommit"`
		Platform      string `json:"platform"`
		Arch          string `json:"arch"`
		SafetyPatch   struct {
			ID           string `json:"id"`
			PatchSHA256  string `json:"patchSHA256"`
			SourceSHA256 string `json:"sourceSHA256"`
		} `json:"safetyPatch"`
		BuildProfile string              `json:"buildProfile"`
		Artifacts    map[string]string   `json:"artifacts"`
		DshProject   *dshProjectManifest `json:"dshProject"`
	}
	if err = json.Unmarshal(raw, &m); err != nil || m.SchemaVersion != 1 || !supportedCurrentHostSource(m.SourceCommit) || m.BuildProfile != "official" {
		return fail("Current Host build provenance is unsupported")
	}
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	if m.Platform != platform || m.Arch != arch {
		return fail("Current Host artifacts were built for a different platform or architecture")
	}
	for _, name := range currentHostArtifacts {
		digest, err := fileSHA256(filepath.Join(vendorDir, filepath.FromSlash(name)))
		if err != nil {
			return fail(fmt.Sprintf("Current Host artifact missing: %s", name))
		}
		if m.Artifacts[name] != digest {
			return fail(fmt.Sprintf("Current Host artifact changed: %s", name))
		}
	}
	c.SourceCommit = m.SourceCommit
	c.ArtifactsReady = true
	c.VisualReplyReader = true
	if err := validateDshProjectArtifacts(vendorDir, m.DshProject); err != nil {
		c.ProjectArtifactsReady = false
		c.ProjectReason = err.Error()
	} else {
		c.ProjectArtifactsReady = true
	}
	c.Project = c.ProjectArtifactsReady && bridges.Project && bridges.ProjectOverlay
	c.Team = c.Project
	srcPin, ok := hostprovenance.SourceBuildByCommit(m.SourceCommit)
	c.ReadinessGuardReady = ok && m.SafetyPatch.ID == srcPin.ReadinessGuard && m.SafetyPatch.PatchSHA256 == srcPin.ReadinessPatchSHA && m.SafetyPatch.SourceSHA256 == srcPin.ReadinessSourceSHA
	c.VisualReplies = c.ReadinessGuardReady && bridges.HTMLPreview && bridges.VisualReplyIsolation
	if !c.ProjectArtifactsReady && c.ProjectReason != "" {
		c.Reason = c.ProjectReason
	} else if !c.Project || !c.VisualReplies {
		c.Reason = "Matching Host artifacts are staged; desktop bridge, Project overlay, or HTML isolation is not ready"
	}
	return c
}

// ValidateCurrentHostForLaunch prevents a saved enabled=true from executing in
// an old current-source runtime that predates the per-operation readiness gate.
// Legacy customized runtimes without visual-replies are left unchanged.
func ValidateCurrentHostForLaunch(harnessRoot string) error {
	_, err := validateCurrentHostForLaunch(harnessRoot, nil)
	return err
}

// currentLaunchValidationReceipt is consumed only by the adjacent vocabulary
// check in one Resolve. Only a fully validated installed assembly issues one,
// and it names the actual root whose registry was read, not its caller's alias.
// It is neither retained across Prepare nor shared with another Resolve call.
type currentLaunchValidationReceipt struct {
	sessionRoot string
}

func validateCurrentHostForLaunch(harnessRoot string, read sessionRuntimeRegistryReader) (currentLaunchValidationReceipt, error) {
	endValidate := startuptrace.Begin("runtime.validate.current_host")
	defer endValidate()
	vendorDir := filepath.Dir(harnessRoot)
	_, manifestErr := os.Stat(filepath.Join(vendorDir, "current-host-build.json"))
	_, visualErr := os.Stat(filepath.Join(harnessRoot, "packages", "client", "ui-visual-replies", "package.json"))
	if os.IsNotExist(manifestErr) {
		if _, err := os.Stat(filepath.Join(vendorDir, sessionRuntimeManifestName)); err == nil {
			if err := validateStagedSessionRuntimeWithReader(vendorDir, read); err != nil {
				return currentLaunchValidationReceipt{}, err
			}
			return currentLaunchValidationReceipt{sessionRoot: filepath.Join(vendorDir, "deepseek-harness")}, nil
		}
	}
	if os.IsNotExist(manifestErr) && os.IsNotExist(visualErr) {
		return currentLaunchValidationReceipt{}, nil
	}
	c := ReadCurrentHostCapabilities(vendorDir, CurrentHostBridges{})
	if !c.ArtifactsReady || !c.ReadinessGuardReady {
		return currentLaunchValidationReceipt{}, fmt.Errorf("current Host cannot start: rebuild with the MyGo visual-readiness safety patch; %s", c.Reason)
	}
	return currentLaunchValidationReceipt{}, nil
}

func validateLaunchRuntime(harnessRoot string, read sessionRuntimeRegistryReader) error {
	receipt, err := validateCurrentHostForLaunch(harnessRoot, read)
	if err != nil {
		return err
	}
	if receipt.sessionRoot != "" && receipt.sessionRoot == filepath.Clean(harnessRoot) {
		return nil
	}
	return validateSessionRuntimeForLaunchWithReader(harnessRoot, read)
}
