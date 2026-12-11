// Package hostprovenance embeds the authoritative MyGo Host provenance pins
// and enforces both the closed local launch/packaging plane and the
// forward-compatible bundled installer catalog plane.
package hostprovenance

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

//go:embed host-provenance.json
var rawManifest []byte

// ReadinessGuards names the canonical guard IDs for the two runtime lines.
type ReadinessGuards struct {
	SourceBuild    string `json:"sourceBuild"`
	SessionRuntime string `json:"sessionRuntime"`
}

// SourceBuildProfile describes a pinned official source-build Host assembly.
type SourceBuildProfile struct {
	ID                 string   `json:"id"`
	Default            bool     `json:"default,omitempty"`
	Commit             string   `json:"commit"`
	ReadinessGuard     string   `json:"readinessGuard"`
	ReadinessPatchSHA  string   `json:"readinessPatchSHA256"`
	ReadinessSourceSHA string   `json:"readinessSourceSHA256"`
	Platforms          []string `json:"platforms"`
}

// SafetyPatchHashes holds the byte-pinned visual-readiness patch hashes for an
// installed session runtime.
type SafetyPatchHashes struct {
	ID           string `json:"id"`
	BaseSHA256   string `json:"baseSHA256"`
	PatchSHA256  string `json:"patchSHA256"`
	OutputSHA256 string `json:"outputSHA256"`
}

// SessionRuntimeProfile describes a pinned released/forked session runtime.
type SessionRuntimeProfile struct {
	Version         string            `json:"version"`
	Ref             string            `json:"ref"`
	Commit          string            `json:"commit"`
	BuildProfile    string            `json:"buildProfile"`
	ReadinessGuard  string            `json:"readinessGuard"`
	Platforms       []string          `json:"platforms"`
	Safety          SafetyPatchHashes `json:"safety"`
	ExtraEventTypes []string          `json:"extraEventTypes"`
}

// DshProjectProfile describes a pinned bundled dsh-project runtime package.
type DshProjectProfile struct {
	Version   string            `json:"version"`
	Platforms []string          `json:"platforms"`
	Artifacts map[string]string `json:"artifacts"`
}

// Manifest is the embedded Host provenance registry.
type Manifest struct {
	SchemaVersion   int                     `json:"schemaVersion"`
	UpstreamRepo    string                  `json:"upstreamRepo"`
	ReadinessGuards ReadinessGuards         `json:"readinessGuards"`
	SourceBuilds    []SourceBuildProfile    `json:"sourceBuilds"`
	SessionRuntimes []SessionRuntimeProfile `json:"sessionRuntimes"`
	DshProjects     []DshProjectProfile     `json:"dshProjects"`
}

var dshProjectRequiredArtifacts = []string{
	"package.json",
	"lib/index.js",
	"lib/service.js",
	"lib/presets.js",
	"lib/requirements.js",
	"lib/transport.js",
	"client/client.js",
}

var (
	hexSHA1Pattern               = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hexSHA256Pattern             = regexp.MustCompile(`^[0-9a-f]{64}$`)
	sessionReadinessGuardPattern = regexp.MustCompile(`^mygo-session-runtime-readiness-v[1-9][0-9]*$`)

	registry             Manifest
	defaultSource        SourceBuildProfile
	sourceBuildsByCommit map[string]SourceBuildProfile
	sessionByVersion     map[string]SessionRuntimeProfile
	dshProjectByVersion  map[string]DshProjectProfile
)

func validateDshProjects(projects []DshProjectProfile) (map[string]DshProjectProfile, error) {
	if len(projects) == 0 {
		return nil, fmt.Errorf("hostprovenance: missing dshProjects")
	}
	byVersion := make(map[string]DshProjectProfile, len(projects))
	for _, dp := range projects {
		if strings.TrimSpace(dp.Version) == "" {
			return nil, fmt.Errorf("hostprovenance: missing dsh-project version")
		}
		if len(dp.Platforms) == 0 {
			return nil, fmt.Errorf("hostprovenance: missing dsh-project platforms for %q", dp.Version)
		}
		for _, p := range dp.Platforms {
			if strings.TrimSpace(p) == "" {
				return nil, fmt.Errorf("hostprovenance: empty dsh-project platform for %q", dp.Version)
			}
		}
		if _, dup := byVersion[dp.Version]; dup {
			return nil, fmt.Errorf("hostprovenance: duplicate dsh-project version %s", dp.Version)
		}
		if len(dp.Artifacts) != len(dshProjectRequiredArtifacts) {
			return nil, fmt.Errorf("hostprovenance: invalid dsh-project artifact set for %q", dp.Version)
		}
		for _, rel := range dshProjectRequiredArtifacts {
			digest, ok := dp.Artifacts[rel]
			if !ok || !hexSHA256Pattern.MatchString(digest) {
				return nil, fmt.Errorf("hostprovenance: invalid dsh-project artifact %q for %q", rel, dp.Version)
			}
		}
		byVersion[dp.Version] = cloneDshProject(dp)
	}
	return byVersion, nil
}

func init() {
	if err := json.Unmarshal(rawManifest, &registry); err != nil {
		panic(fmt.Sprintf("hostprovenance: decode embedded manifest: %v", err))
	}
	if registry.SchemaVersion != 1 || registry.UpstreamRepo == "" ||
		registry.ReadinessGuards.SourceBuild == "" || registry.ReadinessGuards.SessionRuntime == "" {
		panic("hostprovenance: invalid embedded manifest header")
	}
	sourceBuildsByCommit = make(map[string]SourceBuildProfile, len(registry.SourceBuilds))
	defaultCount := 0
	for _, src := range registry.SourceBuilds {
		if src.ID == "" || !hexSHA1Pattern.MatchString(src.Commit) || src.ReadinessGuard == "" ||
			!hexSHA256Pattern.MatchString(src.ReadinessPatchSHA) || !hexSHA256Pattern.MatchString(src.ReadinessSourceSHA) ||
			len(src.Platforms) == 0 {
			panic(fmt.Sprintf("hostprovenance: invalid source build %q", src.ID))
		}
		if _, dup := sourceBuildsByCommit[src.Commit]; dup {
			panic(fmt.Sprintf("hostprovenance: duplicate source commit %s", src.Commit))
		}
		sourceBuildsByCommit[src.Commit] = cloneSourceBuild(src)
		if src.Default {
			defaultSource = cloneSourceBuild(src)
			defaultCount++
		}
	}
	if defaultCount != 1 {
		panic(fmt.Sprintf("hostprovenance: expected 1 default source build, got %d", defaultCount))
	}

	sessionByVersion = make(map[string]SessionRuntimeProfile, len(registry.SessionRuntimes))
	seenCommits := make(map[string]bool, len(registry.SessionRuntimes))
	seenProfiles := make(map[string]bool, len(registry.SessionRuntimes))
	seenRefs := make(map[string]bool, len(registry.SessionRuntimes))
	for _, rt := range registry.SessionRuntimes {
		if rt.Version == "" || rt.Ref == "" || !hexSHA1Pattern.MatchString(rt.Commit) ||
			rt.BuildProfile == "" || rt.ReadinessGuard == "" || len(rt.Platforms) == 0 ||
			rt.Safety.ID != rt.ReadinessGuard ||
			!hexSHA256Pattern.MatchString(rt.Safety.BaseSHA256) ||
			!hexSHA256Pattern.MatchString(rt.Safety.PatchSHA256) ||
			!hexSHA256Pattern.MatchString(rt.Safety.OutputSHA256) {
			panic(fmt.Sprintf("hostprovenance: invalid session runtime %q", rt.Version))
		}
		if _, dup := sessionByVersion[rt.Version]; dup {
			panic(fmt.Sprintf("hostprovenance: duplicate session runtime version %s", rt.Version))
		}
		if seenCommits[rt.Commit] {
			panic(fmt.Sprintf("hostprovenance: duplicate session runtime commit %s", rt.Commit))
		}
		if seenProfiles[rt.BuildProfile] || seenRefs[rt.Ref] {
			panic(fmt.Sprintf("hostprovenance: duplicate profile or ref on %s", rt.Version))
		}
		if _, overlap := sourceBuildsByCommit[rt.Commit]; overlap {
			panic(fmt.Sprintf("hostprovenance: commit %s overlaps source and session lists", rt.Commit))
		}
		seenCommits[rt.Commit] = true
		seenProfiles[rt.BuildProfile] = true
		seenRefs[rt.Ref] = true
		sessionByVersion[rt.Version] = cloneSessionRuntime(rt)
	}

	var err error
	dshProjectByVersion, err = validateDshProjects(registry.DshProjects)
	if err != nil {
		panic(err.Error())
	}
}

func cloneDshProject(dp DshProjectProfile) DshProjectProfile {
	dp.Platforms = slices.Clone(dp.Platforms)
	dp.Artifacts = maps.Clone(dp.Artifacts)
	return dp
}

func cloneSourceBuild(src SourceBuildProfile) SourceBuildProfile {
	src.Platforms = slices.Clone(src.Platforms)
	return src
}

func cloneSessionRuntime(rt SessionRuntimeProfile) SessionRuntimeProfile {
	rt.Platforms = slices.Clone(rt.Platforms)
	rt.ExtraEventTypes = slices.Clone(rt.ExtraEventTypes)
	return rt
}

// UpstreamRepo returns the canonical upstream Harness Git repository URL.
func UpstreamRepo() string { return registry.UpstreamRepo }

// SourceBuildGuard returns the readiness guard ID for official source builds.
func SourceBuildGuard() string { return registry.ReadinessGuards.SourceBuild }

// SessionRuntimeGuard returns the readiness guard ID for session runtime builds.
func SessionRuntimeGuard() string { return registry.ReadinessGuards.SessionRuntime }

// DefaultSourceBuild returns a defensive copy of the default source build pin.
func DefaultSourceBuild() SourceBuildProfile { return cloneSourceBuild(defaultSource) }

// SourceBuilds returns a defensive copy of all registered source builds.
func SourceBuilds() []SourceBuildProfile {
	out := make([]SourceBuildProfile, len(registry.SourceBuilds))
	for i, src := range registry.SourceBuilds {
		out[i] = cloneSourceBuild(src)
	}
	return out
}

// SessionRuntimes returns a defensive copy of all registered session runtimes.
func SessionRuntimes() []SessionRuntimeProfile {
	out := make([]SessionRuntimeProfile, len(registry.SessionRuntimes))
	for i, rt := range registry.SessionRuntimes {
		out[i] = cloneSessionRuntime(rt)
	}
	return out
}

// SourceBuildByCommit looks up an official source-build pin by exact commit SHA.
func SourceBuildByCommit(commit string) (SourceBuildProfile, bool) {
	src, ok := sourceBuildsByCommit[commit]
	if !ok {
		return SourceBuildProfile{}, false
	}
	return cloneSourceBuild(src), true
}

// IsSourceBuildCommit reports whether commit is a registered source-build pin.
func IsSourceBuildCommit(commit string) bool {
	_, ok := sourceBuildsByCommit[commit]
	return ok
}

// SessionRuntimeByVersion looks up a session runtime profile by CLI version.
func SessionRuntimeByVersion(version string) (SessionRuntimeProfile, bool) {
	rt, ok := sessionByVersion[version]
	if !ok {
		return SessionRuntimeProfile{}, false
	}
	return cloneSessionRuntime(rt), true
}

// DshProjectArtifacts returns a defensive copy of the canonical relative paths
// pinned for every bundled dsh-project package.
func DshProjectArtifacts() []string {
	return slices.Clone(dshProjectRequiredArtifacts)
}

// DshProjects returns a defensive copy of all registered dsh-project pins.
func DshProjects() []DshProjectProfile {
	out := make([]DshProjectProfile, len(registry.DshProjects))
	for i, dp := range registry.DshProjects {
		out[i] = cloneDshProject(dp)
	}
	return out
}

// DshProjectByVersion looks up a pinned dsh-project profile by package version.
func DshProjectByVersion(version string) (DshProjectProfile, bool) {
	dp, ok := dshProjectByVersion[version]
	if !ok {
		return DshProjectProfile{}, false
	}
	return cloneDshProject(dp), true
}

// ValidateCatalogHostProvenance validates the Host provenance metadata declared by a
// self-contained (runtimeIncluded=true) release catalog entry. Known commits must
// match their exact recorded readiness guard and supported platform. Unknown
// 40-char lowercase commits carrying a versioned mygo-session-runtime-readiness-v<N>
// guard are accepted on windows/darwin so older builds can discover future
// releases that upgrade Host, while frozen legacy source-build guards remain closed.
func ValidateCatalogHostProvenance(platform, hostCommit, readinessGuard string) error {
	if !hexSHA1Pattern.MatchString(hostCommit) {
		return fmt.Errorf("bundled Host does not match this MyGo build's source and readiness guard")
	}
	if src, ok := sourceBuildsByCommit[hostCommit]; ok {
		if readinessGuard != src.ReadinessGuard || !slices.Contains(src.Platforms, platform) {
			return fmt.Errorf("bundled Host does not match this MyGo build's source and readiness guard")
		}
		return nil
	}
	for _, rt := range registry.SessionRuntimes {
		if rt.Commit == hostCommit {
			if readinessGuard != rt.ReadinessGuard || !slices.Contains(rt.Platforms, platform) {
				return fmt.Errorf("bundled Host does not match this MyGo build's source and readiness guard")
			}
			return nil
		}
	}
	if (platform == "windows" || platform == "darwin") && sessionReadinessGuardPattern.MatchString(readinessGuard) {
		return nil
	}
	return fmt.Errorf("bundled Host does not match this MyGo build's source and readiness guard")
}
