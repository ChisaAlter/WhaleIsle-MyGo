package projectbridge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const overlayServiceFixture = `import { checkedRoot } from './files.js';
import { ProjectQueue, queuePlugin } from './queue.js';

export class ProjectService {
  async command(endpoint, input = {}) {
    if (endpoint === 'directory/check') return this.desktop('check-directory', { workingDirectory: required(input.workingDirectory, 'working directory', 32768) });
    const project = this.project(input.projectId);
    if (endpoint === 'rename') return { project };
    fail('unknown_command', 'This Project command is unavailable.');
  }
}
`

func writeOverlayFixturePackage(t *testing.T, service string) (source, profile string) {
	t.Helper()
	root := t.TempDir()
	source = filepath.Join(root, "source")
	profile = filepath.Join(root, "profile")
	for _, dir := range []string{filepath.Join(source, "lib"), filepath.Join(source, "client")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"package.json":     `{"name":"dsh-project","private":true,"type":"module","main":"lib/index.js"}`,
		"lib/index.js":     `export const fixture = true;`,
		"lib/service.js":   service,
		"client/client.js": `export const client = true;`,
		"cordis.patch.yml": `[]`,
	}
	for name, contents := range files {
		if err := os.WriteFile(filepath.Join(source, filepath.FromSlash(name)), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return source, profile
}

func TestPrepareOverlayInstallsDirectoryUpdateWithoutBreakingUnpatchableProject(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	source, profile := writeOverlayFixturePackage(t, overlayServiceFixture)
	bridge := New(Options{NodeBin: node, Home: t.TempDir(), Workspace: t.TempDir()})
	preparation, err := bridge.PrepareOverlayDetailed(context.Background(), source, profile, t.TempDir())
	if err != nil {
		t.Fatalf("PrepareOverlayDetailed: %v", err)
	}
	if !preparation.DirectoryUpdateInstalled {
		t.Fatalf("directory/update install was not reported: %+v", preparation)
	}
	runtimeLib := filepath.Join(profile, "desktop-plugins", "dsh-project", "runtime", "lib")
	patched, err := os.ReadFile(filepath.Join(runtimeLib, "service.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(patched), "endpoint === 'directory/update'") || !strings.Contains(string(patched), "./dsh-project-directory-update.js") {
		t.Fatalf("directory/update patch missing from staged service:\n%s", patched)
	}
	module, err := os.ReadFile(filepath.Join(runtimeLib, "dsh-project-directory-update.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(module), "export async function updateProjectDirectory") {
		t.Fatal("desktop-owned directory update module missing from staged runtime")
	}

	unpatchableService := "export class ProjectService {}\n"
	unpatchableSource, unpatchableProfile := writeOverlayFixturePackage(t, unpatchableService)
	unpatchable, err := bridge.PrepareOverlayDetailed(context.Background(), unpatchableSource, unpatchableProfile, t.TempDir())
	if err != nil {
		t.Fatalf("unpatchable Project overlay must remain loadable: %v", err)
	}
	if unpatchable.DirectoryUpdateInstalled || unpatchable.DirectoryUpdateReason == "" {
		t.Fatalf("unpatchable directory/update report missing or dishonest: %+v", unpatchable)
	}
	copied, err := os.ReadFile(filepath.Join(unpatchableProfile, "desktop-plugins", "dsh-project", "runtime", "lib", "service.js"))
	if err != nil {
		t.Fatal(err)
	}
	if string(copied) != unpatchableService {
		t.Fatal("unpatchable service.js was partially rewritten")
	}
}
