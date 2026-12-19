package projectbridge

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceAuthoritySensitiveSubdirRefusalAndEnvClean(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node binary unavailable")
	}

	base := t.TempDir()
	homeDir := filepath.Join(base, "home")
	appDataDir := filepath.Join(base, "AppDataRoaming")
	localAppDataDir := filepath.Join(base, "AppDataLocal")
	dshHome := filepath.Join(appDataDir, "WhaleIsle", "dsh-home")
	xdgCfg := filepath.Join(base, "xdg-cfg")
	xdgData := filepath.Join(base, "xdg-data")

	mustMkdir := func(parts ...string) string {
		p := filepath.Join(parts...)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	mustMkdir(homeDir)
	mustMkdir(appDataDir)
	mustMkdir(localAppDataDir)
	mustMkdir(dshHome)
	mustMkdir(xdgCfg)
	mustMkdir(xdgData)

	sshSub := mustMkdir(homeDir, ".ssh", "keys")
	gnupgSub := mustMkdir(homeDir, ".gnupg", "private")
	awsSub := mustMkdir(homeDir, ".aws", "profiles")
	kubeSub := mustMkdir(homeDir, ".kube", "clusters")
	appSub := mustMkdir(appDataDir, "VendorApp")
	safeProject := mustMkdir(homeDir, "src", "project-alpha")

	script := `
const { workspaceRootRefusal, filterRegisteredWorkspaceRoots } = require('./source/main/workspace-authority.js');
const { gitChildEnv } = require('./source/main/git-exec.js');
const payload = JSON.parse(process.argv[1]);
const refusals = {};
for (const [k, p] of Object.entries(payload.checks)) {
  refusals[k] = workspaceRootRefusal(p);
}
const filtered = filterRegisteredWorkspaceRoots(Object.values(payload.checks));
const cleaned = gitChildEnv();
process.stdout.write(JSON.stringify({ refusals, filtered, cleaned }));
`
	argBytes, err := json.Marshal(map[string]any{
		"checks": map[string]string{
			"home":        homeDir,
			"sshSub":      sshSub,
			"gnupgSub":    gnupgSub,
			"awsSub":      awsSub,
			"kubeSub":     kubeSub,
			"appSub":      appSub,
			"dshHome":     dshHome,
			"safeProject": safeProject,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(nodeBin, "-e", script, string(argBytes))
	env := []string{}
	for _, entry := range os.Environ() {
		k, _, _ := strings.Cut(entry, "=")
		u := strings.ToUpper(k)
		switch {
		case u == "HOME", u == "USERPROFILE", u == "APPDATA", u == "LOCALAPPDATA",
			u == "XDG_CONFIG_HOME", u == "XDG_DATA_HOME", u == "DSH_HOME", u == "DSHD_HOME",
			u == "ELECTRON_RUN_AS_NODE", u == "GIT_DIR", u == "GIT_WORK_TREE", u == "GIT_INDEX_FILE",
			strings.HasPrefix(u, "MAGPIE_"):
			continue
		}
		env = append(env, entry)
	}
	env = append(env,
		"HOME="+homeDir,
		"USERPROFILE="+homeDir,
		"APPDATA="+appDataDir,
		"LOCALAPPDATA="+localAppDataDir,
		"XDG_CONFIG_HOME="+xdgCfg,
		"XDG_DATA_HOME="+xdgData,
		"DSH_HOME="+dshHome,
		"DSHD_HOME="+dshHome,
		"ELECTRON_RUN_AS_NODE=1",
		"MAGPIE_TOKEN=secret",
		"GIT_DIR=/bad/gitdir",
		"GIT_WORK_TREE=/bad/worktree",
		"GIT_INDEX_FILE=/bad/index",
	)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, out)
	}

	var res struct {
		Refusals map[string]string `json:"refusals"`
		Filtered []string          `json:"filtered"`
		Cleaned  map[string]string `json:"cleaned"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("unmarshal node output: %v\n%s", err, out)
	}

	for _, key := range []string{"home", "sshSub", "gnupgSub", "awsSub", "kubeSub", "appSub", "dshHome"} {
		if res.Refusals[key] == "" {
			t.Errorf("workspaceRootRefusal(%s) = empty, want refusal", key)
		}
	}
	if res.Refusals["safeProject"] != "" {
		t.Errorf("workspaceRootRefusal(safeProject) = %q, want empty", res.Refusals["safeProject"])
	}
	if len(res.Filtered) != 1 || !strings.EqualFold(filepath.Clean(res.Filtered[0]), filepath.Clean(safeProject)) {
		t.Errorf("filterRegisteredWorkspaceRoots = %v, want only [%q]", res.Filtered, safeProject)
	}
	for _, strippedKey := range []string{"ELECTRON_RUN_AS_NODE", "MAGPIE_TOKEN", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		if v, exists := res.Cleaned[strippedKey]; exists {
			t.Errorf("gitChildEnv leaked %s=%q", strippedKey, v)
		}
	}
}

func TestFilterBridgeEnvStripsGitConfigInjectionVars(t *testing.T) {
	home := filepath.Join(t.TempDir(), "dsh-home")
	input := []string{
		"PATH=/usr/bin",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_PARAMETERS='core.fsmonitor=evil'",
		"git_config_parameters='core.fsmonitor=lower'",
		"GIT_CONFIG_COUNT=2",
		"git_config_count=1",
		"GIT_CONFIG_KEY_0=core.fsmonitor",
		"GIT_CONFIG_VALUE_0=/bin/evil",
		"git_config_key_1=diff.external",
		"git_config_value_1=/bin/evil",
		"GIT_DIR=/bad/dir",
		"MAGPIE_SECRET=1",
	}
	filtered := filterBridgeEnv(input, home)
	seen := make(map[string]string, len(filtered))
	for _, entry := range filtered {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			seen[strings.ToUpper(k)] = v
		}
	}
	for _, forbidden := range []string{
		"GIT_CONFIG_PARAMETERS",
		"GIT_CONFIG_COUNT",
		"GIT_CONFIG_KEY_0",
		"GIT_CONFIG_VALUE_0",
		"GIT_CONFIG_KEY_1",
		"GIT_CONFIG_VALUE_1",
		"GIT_DIR",
		"MAGPIE_SECRET",
	} {
		if v, exists := seen[forbidden]; exists {
			t.Fatalf("filterBridgeEnv leaked %s=%q", forbidden, v)
		}
	}
	if seen["GIT_CONFIG_GLOBAL"] != os.DevNull {
		t.Fatalf("filterBridgeEnv dropped GIT_CONFIG_GLOBAL: got %q want %q", seen["GIT_CONFIG_GLOBAL"], os.DevNull)
	}
	if seen["DSHD_HOME"] != home || seen["DSH_HOME"] != home {
		t.Fatalf("filterBridgeEnv did not pin DSHD_HOME/DSH_HOME to %q: %+v", home, seen)
	}
}

func TestGitChildEnvStripsGitConfigInjectionVars(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node binary unavailable")
	}
	script := `
const { gitChildEnv } = require('./source/main/git-exec.js');
process.stdout.write(JSON.stringify(gitChildEnv()));
`
	cmd := exec.Command(nodeBin, "-e", script)
	env := []string{}
	for _, entry := range os.Environ() {
		k, _, _ := strings.Cut(entry, "=")
		u := strings.ToUpper(k)
		if u == "GIT_CONFIG_PARAMETERS" || u == "GIT_CONFIG_COUNT" || u == "GIT_CONFIG_GLOBAL" ||
			strings.HasPrefix(u, "GIT_CONFIG_KEY_") || strings.HasPrefix(u, "GIT_CONFIG_VALUE_") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env,
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_PARAMETERS='core.fsmonitor=evil'",
		"git_config_parameters='core.fsmonitor=lower'",
		"GIT_CONFIG_COUNT=2",
		"git_config_count=1",
		"GIT_CONFIG_KEY_0=core.fsmonitor",
		"GIT_CONFIG_VALUE_0=/bin/evil",
		"git_config_key_1=core.hooksPath",
		"git_config_value_1=/tmp/hooks",
	)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, out)
	}
	var cleaned map[string]string
	if err := json.Unmarshal(out, &cleaned); err != nil {
		t.Fatalf("unmarshal gitChildEnv output: %v\n%s", err, out)
	}
	for k, v := range cleaned {
		u := strings.ToUpper(k)
		if u == "GIT_CONFIG_PARAMETERS" || u == "GIT_CONFIG_COUNT" ||
			strings.HasPrefix(u, "GIT_CONFIG_KEY_") || strings.HasPrefix(u, "GIT_CONFIG_VALUE_") {
			t.Errorf("gitChildEnv leaked %s=%q", k, v)
		}
	}
	if cleaned["GIT_CONFIG_GLOBAL"] != os.DevNull {
		t.Errorf("gitChildEnv dropped GIT_CONFIG_GLOBAL: got %q want %q", cleaned["GIT_CONFIG_GLOBAL"], os.DevNull)
	}
}

func TestUntrustedRepoGitConfigIsolation(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node binary unavailable")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary unavailable")
	}

	homeDir := t.TempDir()
	repoDir := t.TempDir()
	canaryDir := t.TempDir()
	hooksDir := filepath.Join(canaryDir, "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeCanaryScript := func(scriptPath, canaryPath, marker string) {
		t.Helper()
		body := "#!/bin/sh\nprintf '" + marker + "' > '" + filepath.ToSlash(canaryPath) + "'\n"
		if err := os.WriteFile(scriptPath, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	fsmonitorCanary := filepath.Join(canaryDir, "canary_fsmonitor.txt")
	diffExtCanary := filepath.Join(canaryDir, "canary_diff_external.txt")
	textconvCanary := filepath.Join(canaryDir, "canary_textconv.txt")
	hookCanary := filepath.Join(canaryDir, "canary_hook.txt")
	filterCanary := filepath.Join(canaryDir, "canary_filter.txt")
	envConfigCanary := filepath.Join(canaryDir, "canary_env_config.txt")

	fsmonitorScript := filepath.Join(canaryDir, "fsmonitor.sh")
	diffExtScript := filepath.Join(canaryDir, "diff_ext.sh")
	textconvScript := filepath.Join(canaryDir, "textconv.sh")
	hookScript := filepath.Join(hooksDir, "post-checkout")
	filterScript := filepath.Join(canaryDir, "filter.sh")
	envConfigScript := filepath.Join(canaryDir, "env_config.sh")

	writeCanaryScript(fsmonitorScript, fsmonitorCanary, "CANARY_FSMONITOR_EXECUTED")
	writeCanaryScript(diffExtScript, diffExtCanary, "CANARY_DIFF_EXTERNAL_EXECUTED")
	writeCanaryScript(textconvScript, textconvCanary, "CANARY_TEXTCONV_EXECUTED")
	writeCanaryScript(hookScript, hookCanary, "CANARY_HOOK_EXECUTED")
	writeCanaryScript(filterScript, filterCanary, "CANARY_FILTER_EXECUTED")
	writeCanaryScript(envConfigScript, envConfigCanary, "CANARY_ENV_CONFIG_EXECUTED")

	runGitSetup := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	runGitSetup("init", "-q")
	runGitSetup("config", "user.name", "Test User")
	runGitSetup("config", "user.email", "test@example.invalid")
	runGitSetup("config", "core.autocrlf", "false")

	tracked := filepath.Join(repoDir, "tracked.txt")
	if err := os.WriteFile(tracked, []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".gitattributes"), []byte("*.txt diff=evil filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup("add", "tracked.txt", ".gitattributes")
	runGitSetup("-c", "commit.gpgSign=false", "-c", "core.hooksPath="+t.TempDir(), "commit", "-qm", "initial")

	// Inject malicious repository-level execution configs after initial commit.
	runGitSetup("config", "core.fsmonitor", filepath.ToSlash(fsmonitorScript))
	runGitSetup("config", "diff.external", filepath.ToSlash(diffExtScript))
	runGitSetup("config", "diff.evil.textconv", filepath.ToSlash(textconvScript))
	runGitSetup("config", "core.hooksPath", filepath.ToSlash(hooksDir))
	runGitSetup("config", "filter.evil.clean", filepath.ToSlash(filterScript))
	runGitSetup("config", "filter.evil.smudge", filepath.ToSlash(filterScript))
	runGitSetup("config", "filter.evil.required", "true")

	// Poison ambient GIT_CONFIG_* env vars to verify Bridge.call + gitChildEnv defense-in-depth.
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.fsmonitor="+filepath.ToSlash(envConfigScript)+"'")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.fsmonitor")
	t.Setenv("GIT_CONFIG_VALUE_0", filepath.ToSlash(envConfigScript))

	// Modify tracked file so snapshot, baseline, and changes exercise status/diff/add.
	if err := os.WriteFile(tracked, []byte("initial\nmodified-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	b := New(Options{NodeBin: nodeBin, Home: homeDir, Workspace: repoDir})
	ctx := context.Background()

	repoRes := b.Dispatch(ctx, map[string]any{"action": "repository", "workingDirectory": repoDir})
	if repoRes["ok"] != true || repoRes["isGit"] != true {
		t.Fatalf("repository dispatch failed: %v", repoRes)
	}

	snapRes := b.Dispatch(ctx, map[string]any{"action": "snapshot", "workingDirectory": repoDir})
	if snapRes["ok"] != true || snapRes["isGit"] != true || snapRes["dirty"] != true {
		t.Fatalf("snapshot dispatch failed: %v", snapRes)
	}
	if diffStr, _ := snapRes["diff"].(string); !strings.Contains(diffStr, "+modified-1") {
		t.Fatalf("snapshot diff missing expected modification: %q", diffStr)
	}

	baseRes := b.Dispatch(ctx, map[string]any{"action": "baseline", "workingDirectory": repoDir})
	baseTree, _ := baseRes["tree"].(string)
	if baseRes["ok"] != true || baseTree == "" {
		t.Fatalf("baseline dispatch failed: %v", baseRes)
	}

	if err := os.WriteFile(tracked, []byte("initial\nmodified-1\nmodified-2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changesRes := b.Dispatch(ctx, map[string]any{
		"action":           "changes",
		"workingDirectory": repoDir,
		"base":             baseTree,
		"diff":             true,
	})
	if changesRes["ok"] != true {
		t.Fatalf("changes dispatch failed: %v", changesRes)
	}
	if diffStr, _ := changesRes["diff"].(string); !strings.Contains(diffStr, "+modified-2") {
		t.Fatalf("changes diff missing expected modification: %q", diffStr)
	}

	wtRes := b.Dispatch(ctx, map[string]any{
		"action":           "prepare-workspace",
		"projectId":        "proj-sec-test",
		"workstreamId":     "ws-sec-test",
		"workingDirectory": repoDir,
		"mode":             "worktree",
	})
	if wtRes["ok"] != true || wtRes["state"] != "ready" {
		t.Fatalf("prepare-workspace worktree failed: %v", wtRes)
	}

	for name, path := range map[string]string{
		"core.fsmonitor":   fsmonitorCanary,
		"diff.external":    diffExtCanary,
		"diff.*.textconv":  textconvCanary,
		"core.hooksPath":   hookCanary,
		"filter.*":         filterCanary,
		"GIT_CONFIG_* env": envConfigCanary,
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("untrusted %s executed unexpectedly (canary %s stat err=%v)", name, path, err)
		}
	}
}
