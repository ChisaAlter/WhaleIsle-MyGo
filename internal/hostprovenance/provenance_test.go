package hostprovenance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHostProvenanceMatchesRepoContracts(t *testing.T) {
	root := filepath.Join("..", "..")

	var runtimePin struct {
		Version string `json:"version"`
	}
	pinRaw, err := os.ReadFile(filepath.Join(root, "scripts", "runtime-pin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(pinRaw, &runtimePin); err != nil {
		t.Fatal(err)
	}
	if _, ok := SessionRuntimeByVersion(runtimePin.Version); !ok {
		t.Fatalf("runtime-pin.json version %q missing from host-provenance.json", runtimePin.Version)
	}

	var contract struct {
		Versions map[string]struct {
			HarnessPin struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"harnessPin"`
		} `json:"versions"`
	}
	contractRaw, err := os.ReadFile(filepath.Join(root, "scripts", "runtime-composition", "contract.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(contractRaw, &contract); err != nil {
		t.Fatal(err)
	}
	sessions := SessionRuntimes()
	if len(contract.Versions) != len(sessions) {
		t.Fatalf("contract.json has %d versions, host-provenance.json has %d", len(contract.Versions), len(sessions))
	}
	for _, rt := range sessions {
		entry, ok := contract.Versions[rt.Version]
		if !ok {
			t.Fatalf("contract.json missing version %s", rt.Version)
		}
		if entry.HarnessPin.Ref != rt.Ref || entry.HarnessPin.SHA != rt.Commit {
			t.Fatalf("version %s drift: contract=%+v provenance=(%s,%s)", rt.Version, entry.HarnessPin, rt.Ref, rt.Commit)
		}
	}

	var forkPin struct {
		Upstream struct {
			Repo string `json:"repo"`
			Tags []struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"tags"`
		} `json:"upstream"`
	}
	forkRaw, err := os.ReadFile(filepath.Join(root, "scripts", "harness-fork", "pin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(forkRaw, &forkPin); err != nil {
		t.Fatal(err)
	}
	if forkPin.Upstream.Repo != UpstreamRepo() {
		t.Fatalf("fork upstream repo = %q, want %q", forkPin.Upstream.Repo, UpstreamRepo())
	}
	for _, tag := range forkPin.Upstream.Tags {
		ver := strings.TrimPrefix(tag.Ref, "dsh-v")
		rt, ok := SessionRuntimeByVersion(ver)
		if !ok || rt.Ref != tag.Ref || rt.Commit != tag.SHA {
			t.Fatalf("harness-fork pin %+v disagrees with host-provenance.json (%+v, ok=%v)", tag, rt, ok)
		}
	}
}

func TestValidateCatalogHostProvenanceBoundaries(t *testing.T) {
	for _, src := range SourceBuilds() {
		for _, platform := range src.Platforms {
			if err := ValidateCatalogHostProvenance(platform, src.Commit, src.ReadinessGuard); err != nil {
				t.Fatalf("known source %s on %s failed: %v", src.Commit, platform, err)
			}
		}
		if err := ValidateCatalogHostProvenance("windows", src.Commit, SessionRuntimeGuard()); err == nil {
			t.Fatalf("source commit %s accepted session guard", src.Commit)
		}
		if err := ValidateCatalogHostProvenance("linux", src.Commit, src.ReadinessGuard); err == nil {
			t.Fatalf("source commit %s accepted unsupported platform linux", src.Commit)
		}
	}

	for _, rt := range SessionRuntimes() {
		for _, platform := range rt.Platforms {
			if err := ValidateCatalogHostProvenance(platform, rt.Commit, rt.ReadinessGuard); err != nil {
				t.Fatalf("known runtime %s (%s) on %s failed: %v", rt.Version, rt.Commit, platform, err)
			}
		}
		if err := ValidateCatalogHostProvenance("windows", rt.Commit, SourceBuildGuard()); err == nil {
			t.Fatalf("runtime %s accepted source guard", rt.Version)
		}
		if !slices.Contains(rt.Platforms, "darwin") {
			if err := ValidateCatalogHostProvenance("darwin", rt.Commit, rt.ReadinessGuard); err == nil {
				t.Fatalf("runtime %s accepted unlisted darwin platform", rt.Version)
			}
		}
	}

	unknownCommit := "0123456789abcdef0123456789abcdef01234567"
	for _, guard := range []string{"mygo-session-runtime-readiness-v1", "mygo-session-runtime-readiness-v2"} {
		for _, platform := range []string{"windows", "darwin"} {
			if err := ValidateCatalogHostProvenance(platform, unknownCommit, guard); err != nil {
				t.Fatalf("future session runtime (%s, %s) rejected: %v", platform, guard, err)
			}
		}
		if err := ValidateCatalogHostProvenance("linux", unknownCommit, guard); err == nil {
			t.Fatalf("unsupported platform linux accepted with %s", guard)
		}
	}

	for _, rejectedGuard := range []string{"", "unknown", SourceBuildGuard(), "mygo-visual-readiness-v2", "mygo-session-runtime-readiness-v0"} {
		if err := ValidateCatalogHostProvenance("windows", unknownCommit, rejectedGuard); err == nil {
			t.Fatalf("unknown commit accepted rejected guard %q", rejectedGuard)
		}
	}
	for _, badCommit := range []string{"", "old", "0123456789abcdef", "0123456789ABCDEF0123456789ABCDEF01234567"} {
		if err := ValidateCatalogHostProvenance("windows", badCommit, SessionRuntimeGuard()); err == nil {
			t.Fatalf("malformed commit %q accepted", badCommit)
		}
	}
}

func TestHostProvenanceDefensiveCopies(t *testing.T) {
	srcs := SourceBuilds()
	srcs[0].Platforms[0] = "mutated"
	if SourceBuilds()[0].Platforms[0] == "mutated" {
		t.Fatal("SourceBuilds leaked internal slice")
	}

	rts := SessionRuntimes()
	rts[len(rts)-1].ExtraEventTypes[0] = "mutated"
	rt, ok := SessionRuntimeByVersion(rts[len(rts)-1].Version)
	if !ok || rt.ExtraEventTypes[0] == "mutated" {
		t.Fatal("SessionRuntimes leaked internal ExtraEventTypes slice")
	}
}
