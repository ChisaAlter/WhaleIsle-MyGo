// Package cicoverage guards the structural contract that every Go package
// containing tests in this repository is exercised by
// .github/workflows/main-quality.yml. New test packages that are not added to
// a workflow job fail TestAllTestedPackagesCoveredByCI instead of silently
// shipping unverified.
package cicoverage

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// scanExcludedDirs are never treated as project packages at any depth.
var scanExcludedDirs = map[string]bool{
	"third_party":  true,
	"tmp":          true,
	".toolchain":   true,
	"node_modules": true,
	".git":         true,
	".devin":       true,
	".cursor":      true,
	".agents":      true,
	".claude":      true,
	".github":      true,
	".idea":        true,
	".vscode":      true,
	".t3":          true,
	"vendor":       true,
	"testdata":     true,
	"dist":         true,
	"runtime":      true,
	"reference":    true,
}

// UncoveredExemptions lists test packages that main-quality.yml deliberately
// does not run. Every entry needs a reason why the package cannot run on a
// hosted runner. An entry whose package becomes covered by the workflow, or
// whose directory stops containing test files, is stale: the guard fails so
// the table stays honest instead of quietly hiding coverage regressions.
var UncoveredExemptions = map[string]string{
	"./third_party/mygo/internal/gpu/metal":   "build tag darwin only; third_party/mygo Metal GPU tests are not wired into macos-native-packages",
	"./tools/functional-local-settings-check": "build tag functionalacceptance only; the tests require a staged desktop runtime (WHALEISLE_FUNCTIONAL_RUNTIME with bundled node and vendor/deepseek-harness) plus explicit owned roots, so they run in the manual functional-acceptance harness rather than on a hosted runner",
}

// RaceUncoveredExemptions lists test packages that main-quality.yml
// deliberately does not exercise with `go test -race`. Every entry needs a
// clear technical reason why the package is restricted to non-race runners
// (e.g. Windows-only assertions, CRLF checkout requirements, or upstream fork
// packages not yet wired into -race). Stale entries whose package gains full
// -race coverage or loses its tests fail TestAllTestedPackagesRaceCoveredByCI.
var RaceUncoveredExemptions = map[string]string{
	"./internal/desktop/editors":                           "Windows-only install path expansion and globbing assertions; runs on windows-latest without -race",
	"./internal/desktop/importer":                          "Windows Electron profile path layout assertions; runs on windows-latest without -race",
	"./internal/desktop/media":                             "Windows font-loading raster assertions fail on Linux fontconfig; runs on windows-latest without -race",
	"./internal/desktop/pet":                               "anime4k provenance test asserts CRLF checkout bytes produced by windows-latest core.autocrlf=true; runs on windows-latest without -race",
	"./internal/desktop/sshremote":                         "Windows DPAPI/credential tunnel secret migration assertions; runs on windows-latest without -race",
	"./internal/installhealth":                             "Windows installer health check setup fails on Linux; runs on windows-latest without -race",
	"./internal/ui/chat":                                   "Windows-only file:// path decoding, font metrics, and layout assertions (portability debt); runs on windows-latest without -race",
	"./internal/ui/files":                                  "Windows-only file:// path decoding and local path assertions (portability debt); runs on windows-latest without -race",
	"./internal/ui/market":                                 "Windows animated SVG static-frame rendering assertion fails on Linux; runs on windows-latest without -race",
	"./internal/ui/pluginmanager":                          "Windows dark-theme button pixel assertion fails on Linux; runs on windows-latest without -race",
	"./third_party/mygo":                                   "vendored third_party/mygo root package runs without -race in go-quality",
	"./third_party/mygo/cmd/mygo":                          "vendored third_party/mygo CLI package runs without -race in go-quality",
	"./third_party/mygo/examples/counter-native":           "vendored third_party/mygo example package runs without -race in go-quality",
	"./third_party/mygo/examples/effort-slider":            "vendored third_party/mygo example package runs without -race in go-quality",
	"./third_party/mygo/examples/gallery":                  "vendored third_party/mygo example package runs without -race in go-quality",
	"./third_party/mygo/examples/vibrancy":                 "vendored third_party/mygo example package runs without -race in go-quality",
	"./third_party/mygo/internal/accelerator":              "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/darwin":                   "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/e2e":                      "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/fake":                     "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/gamut":                    "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/gpu":                      "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/gpu/d3d11":                "Windows Direct3D 11 GPU tests run only on windows-latest without -race",
	"./third_party/mygo/internal/gpu/d3d11/device":         "Windows Direct3D 11 device tests run only on windows-latest without -race",
	"./third_party/mygo/internal/gpu/d3d11/roundclip":      "Windows Direct3D 11 roundclip tests run only on windows-latest without -race",
	"./third_party/mygo/internal/gpu/gl":                   "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/gpu/metal":                "build tag darwin only; third_party/mygo Metal GPU tests are not wired into macos-native-packages",
	"./third_party/mygo/internal/linux":                    "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/platform":                 "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/raster":                   "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/scene":                    "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/svg":                      "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/text":                     "Windows DirectWrite text invariants run on windows-latest without -race",
	"./third_party/mygo/internal/tsgen":                    "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/uimigrate":                "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/uivet":                    "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/update":                   "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/internal/windows":                  "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/plugins/fetch":                     "vendored third_party/mygo plugin package runs without -race in go-quality",
	"./third_party/mygo/plugins/glass":                     "vendored third_party/mygo plugin package runs without -race in go-quality",
	"./third_party/mygo/plugins/sqlite":                    "vendored third_party/mygo plugin package runs without -race in go-quality",
	"./third_party/mygo/plugins/terminal":                  "vendored third_party/mygo plugin package runs without -race in go-quality",
	"./third_party/mygo/plugins/terminal/internal/pty":     "vendored third_party/mygo plugin package runs without -race in go-quality",
	"./third_party/mygo/plugins/terminal/internal/vt":      "vendored third_party/mygo plugin package runs without -race in go-quality",
	"./third_party/mygo/plugins/updater":                   "vendored third_party/mygo plugin package runs without -race in go-quality",
	"./third_party/mygo/plugins/updater/internal/markdown": "vendored third_party/mygo plugin package runs without -race in go-quality",
	"./third_party/mygo/plugins/updater/native":            "vendored third_party/mygo plugin package runs without -race in go-quality",
	"./third_party/mygo/plugins/websocket":                 "vendored third_party/mygo plugin package runs without -race in go-quality",
	"./third_party/mygo/singleinstance":                    "vendored third_party/mygo package runs without -race in go-quality",
	"./third_party/mygo/transfer":                          "vendored third_party/mygo package runs without -race in go-quality",
	"./tools/functional-local-settings-check":              "build tag functionalacceptance only; requires staged desktop runtime outside hosted CI runners",
}

// UntestedInternalExemptions lists packages under internal/ that deliberately
// have no *_test.go files. Every entry needs a reason why the package cannot
// carry unit tests. An entry whose package gains a test file or stops existing
// is stale: the guard fails so the table stays honest.
var UntestedInternalExemptions = map[string]string{}

// UntestedCmdAndToolsExemptions lists packages under cmd/ or tools/ that
// deliberately have no *_test.go files. Every entry needs a reason why the
// package cannot carry unit tests. Stale entries fail
// TestAllCmdAndToolsPackagesHaveTests.
var UntestedCmdAndToolsExemptions = map[string]string{}

// InternalPackagesWithoutTests walks root/internal and returns every directory
// holding at least one non-test .go file and zero *_test.go files as sorted
// "./"-prefixed slash paths.
func InternalPackagesWithoutTests(root string) ([]string, error) {
	return PackagesWithoutTests(root, "internal")
}

// CmdAndToolsPackagesWithoutTests walks root/cmd and root/tools and returns
// every directory holding at least one non-test .go file and zero *_test.go
// files as sorted "./"-prefixed slash paths.
func CmdAndToolsPackagesWithoutTests(root string) ([]string, error) {
	return PackagesWithoutTests(root, "cmd", "tools")
}

// PackagesWithoutTests walks each top-level directory in topDirs under root
// and returns every directory holding at least one non-test .go file and zero
// *_test.go files as sorted "./"-prefixed slash paths.
func PackagesWithoutTests(root string, topDirs ...string) ([]string, error) {
	hasGo := map[string]bool{}
	hasTest := map[string]bool{}
	for _, topDir := range topDirs {
		scanRoot := filepath.Join(root, topDir)
		err := filepath.WalkDir(scanRoot, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != scanRoot {
					base := d.Name()
					if scanExcludedDirs[base] || strings.HasPrefix(base, ".") {
						return filepath.SkipDir
					}
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") {
				return nil
			}
			rel, err := filepath.Rel(root, filepath.Dir(p))
			if err != nil {
				return err
			}
			pkg := "./" + filepath.ToSlash(rel)
			if strings.HasSuffix(name, "_test.go") {
				hasTest[pkg] = true
			} else {
				hasGo[pkg] = true
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	var untested []string
	for pkg := range hasGo {
		if !hasTest[pkg] {
			untested = append(untested, pkg)
		}
	}
	sort.Strings(untested)
	return untested, nil
}

// MissingInternalTests returns sorted internal packages that have no test files
// and are not listed in exemptions.
func MissingInternalTests(untested []string, exemptions map[string]string) []string {
	var missing []string
	for _, p := range untested {
		if _, exempt := exemptions[p]; exempt {
			continue
		}
		missing = append(missing, p)
	}
	sort.Strings(missing)
	return missing
}

// StaleInternalTestExemptions returns exemption entries whose package now has
// tests or no longer exists under internal/.
func StaleInternalTestExemptions(untested []string, exemptions map[string]string) []string {
	untestedSet := map[string]bool{}
	for _, p := range untested {
		untestedSet[p] = true
	}
	var stale []string
	for p := range exemptions {
		if !untestedSet[p] {
			stale = append(stale, p+" (now has tests or no longer exists — delete the exemption)")
		}
	}
	sort.Strings(stale)
	return stale
}

// DarwinUncoveredExemptions lists packages containing *_darwin.go files that
// main-quality.yml deliberately does not test on macos-latest. Every entry
// needs a reason why the package cannot run on a hosted macOS runner. Stale
// entries fail TestDarwinVetAndMacOSPackagesCoveredByCI.
var DarwinUncoveredExemptions = map[string]string{}

// DarwinPackages walks root and any local directory replace targets declared in
// go.mod, returning every directory holding at least one *_darwin.go file as
// sorted "./"-prefixed slash paths.
func DarwinPackages(root string) ([]string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	walk := func(scanRoot string) error {
		return filepath.WalkDir(scanRoot, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != scanRoot {
					base := d.Name()
					if scanExcludedDirs[base] || strings.HasPrefix(base, ".") {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), "_darwin.go") {
				rel, err := filepath.Rel(absRoot, filepath.Dir(p))
				if err != nil {
					return err
				}
				relSlash := filepath.ToSlash(rel)
				if relSlash == "." {
					found["./"] = true
				} else {
					found["./"+relSlash] = true
				}
			}
			return nil
		})
	}
	if err := walk(absRoot); err != nil {
		return nil, err
	}
	replaceDirs, err := localReplaceDirs(absRoot)
	if err != nil {
		return nil, err
	}
	for _, dir := range replaceDirs {
		if err := walk(dir); err != nil {
			return nil, err
		}
	}
	pkgs := make([]string, 0, len(found))
	for p := range found {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	return pkgs, nil
}

// TestPackages walks root and any local directory replace targets declared in
// go.mod, returning every directory holding at least one *_test.go file as
// sorted "./"-prefixed slash paths.
func TestPackages(root string) ([]string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	walk := func(scanRoot string) error {
		return filepath.WalkDir(scanRoot, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != scanRoot {
					base := d.Name()
					if scanExcludedDirs[base] || strings.HasPrefix(base, ".") {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), "_test.go") {
				rel, err := filepath.Rel(absRoot, filepath.Dir(p))
				if err != nil {
					return err
				}
				relSlash := filepath.ToSlash(rel)
				if relSlash == "." {
					found["./"] = true
				} else {
					found["./"+relSlash] = true
				}
			}
			return nil
		})
	}
	if err := walk(absRoot); err != nil {
		return nil, err
	}
	replaceDirs, err := localReplaceDirs(absRoot)
	if err != nil {
		return nil, err
	}
	for _, dir := range replaceDirs {
		if err := walk(dir); err != nil {
			return nil, err
		}
	}
	pkgs := make([]string, 0, len(found))
	for p := range found {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	return pkgs, nil
}

// localReplaceDirs parses go.mod in root and returns sorted absolute paths of
// local directory replace targets that resolve inside root and exist on disk.
func localReplaceDirs(root string) ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var dirs []string
	inBlock := false
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if inBlock {
			if line == ")" {
				inBlock = false
				continue
			}
			if dir := resolveLocalReplaceLine(absRoot, line); dir != "" && !seen[dir] {
				seen[dir] = true
				dirs = append(dirs, dir)
			}
			continue
		}
		if strings.HasPrefix(line, "replace") {
			if len(line) > len("replace") && line[len("replace")] != ' ' && line[len("replace")] != '\t' && line[len("replace")] != '(' {
				continue
			}
			rest := strings.TrimSpace(strings.TrimPrefix(line, "replace"))
			if strings.HasPrefix(rest, "(") {
				inBlock = true
				inner := strings.TrimSpace(strings.TrimPrefix(rest, "("))
				if strings.HasSuffix(inner, ")") {
					inBlock = false
					inner = strings.TrimSpace(strings.TrimSuffix(inner, ")"))
				}
				if inner != "" {
					if dir := resolveLocalReplaceLine(absRoot, inner); dir != "" && !seen[dir] {
						seen[dir] = true
						dirs = append(dirs, dir)
					}
				}
				continue
			}
			if dir := resolveLocalReplaceLine(absRoot, rest); dir != "" && !seen[dir] {
				seen[dir] = true
				dirs = append(dirs, dir)
			}
		}
	}
	sort.Strings(dirs)
	return dirs, nil
}

func resolveLocalReplaceLine(absRoot, line string) string {
	_, rhs, ok := strings.Cut(line, "=>")
	if !ok {
		return ""
	}
	fields := strings.Fields(strings.TrimSpace(rhs))
	if len(fields) != 1 {
		return ""
	}
	target := fields[0]
	if unq, err := strconv.Unquote(target); err == nil {
		target = unq
	}
	target = filepath.ToSlash(target)
	if !strings.HasPrefix(target, "./") && !strings.HasPrefix(target, "../") {
		return ""
	}
	candidate := filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(target)))
	rel, err := filepath.Rel(absRoot, candidate)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	info, err := os.Stat(candidate)
	if err != nil || !info.IsDir() {
		return ""
	}
	return candidate
}

type workflowDoc struct {
	Env      map[string]string      `yaml:"env"`
	Defaults workflowDefaults       `yaml:"defaults"`
	Jobs     map[string]workflowJob `yaml:"jobs"`
}

type workflowDefaults struct {
	Run runDefaults `yaml:"run"`
}

type runDefaults struct {
	WorkingDirectory string `yaml:"working-directory"`
}

type workflowJob struct {
	RunsOn          yaml.Node         `yaml:"runs-on"`
	Strategy        workflowStrategy  `yaml:"strategy"`
	If              yaml.Node         `yaml:"if"`
	ContinueOnError yaml.Node         `yaml:"continue-on-error"`
	Env             map[string]string `yaml:"env"`
	Defaults        workflowDefaults  `yaml:"defaults"`
	Steps           []workflowStep    `yaml:"steps"`
}

type workflowStrategy struct {
	Matrix workflowMatrix `yaml:"matrix"`
}

type workflowMatrix struct {
	Include []map[string]string `yaml:"include"`
}

type workflowStep struct {
	If               yaml.Node         `yaml:"if"`
	ContinueOnError  yaml.Node         `yaml:"continue-on-error"`
	Env              map[string]string `yaml:"env"`
	Run              string            `yaml:"run"`
	WorkingDirectory string            `yaml:"working-directory"`
}

// GoTestCommand describes a full-package `go test` invocation parsed from an
// active workflow step, along with any targeted `-skip` patterns applied to it
// and whether the `-race` detector flag is enabled.
type GoTestCommand struct {
	Patterns     []string
	SkipPatterns []string
	Race         bool
}

// ParseGoTestCommands parses workflow with YAML semantics and extracts every
// full-package `go test` command in active jobs and steps, preserving each
// command's resolved package patterns and targeted `-skip` patterns.
func ParseGoTestCommands(workflow []byte) ([]GoTestCommand, error) {
	return parseGoTestCommands(workflow, nil)
}

func parseGoTestCommands(workflow []byte, includeJob func(workflowJob) bool) ([]GoTestCommand, error) {
	var doc workflowDoc
	if err := yaml.Unmarshal(workflow, &doc); err != nil {
		return nil, err
	}
	docGoFlags, _ := lookupEnvCI(doc.Env, "GOFLAGS")
	var cmds []GoTestCommand
	for _, job := range doc.Jobs {
		if isDisabledIf(job.If) || isContinueOnError(job.ContinueOnError) {
			continue
		}
		if includeJob != nil && !includeJob(job) {
			continue
		}
		jobWD := job.Defaults.Run.WorkingDirectory
		if jobWD == "" {
			jobWD = doc.Defaults.Run.WorkingDirectory
		}
		jobGoFlags := docGoFlags
		if v, ok := lookupEnvCI(job.Env, "GOFLAGS"); ok {
			jobGoFlags = v
		}
		for _, step := range job.Steps {
			if isDisabledIf(step.If) || isContinueOnError(step.ContinueOnError) || strings.TrimSpace(step.Run) == "" {
				continue
			}
			stepGoFlags := jobGoFlags
			if v, ok := lookupEnvCI(step.Env, "GOFLAGS"); ok {
				stepGoFlags = v
			}
			if strings.TrimSpace(stepGoFlags) != "" {
				continue
			}
			wd := step.WorkingDirectory
			if wd == "" {
				wd = jobWD
			}
			cmds = append(cmds, goTestCommands(step.Run, wd)...)
		}
	}
	return cmds, nil
}

// ParseCoveredPatterns parses workflow with YAML semantics and extracts the
// package arguments of every full-package `go test` command in active jobs and
// steps. It returns "./"-prefixed repo-relative patterns; a trailing "/..."
// marks a subtree wildcard.
func ParseCoveredPatterns(workflow []byte) (map[string]bool, error) {
	return parseCoveredPatterns(workflow, nil)
}

// ParseMacOSCoveredPatterns parses workflow with YAML semantics and extracts
// the package arguments of every full-package `go test` command in active jobs
// running on a macOS runner (runs-on: macos-*).
func ParseMacOSCoveredPatterns(workflow []byte) (map[string]bool, error) {
	return parseCoveredPatterns(workflow, func(job workflowJob) bool {
		return isMacOSRunner(job.RunsOn)
	})
}

// MacOSCoveredPatterns extracts full-package `go test` patterns from active
// macOS jobs, failing closed (empty map) if workflow is malformed YAML.
func MacOSCoveredPatterns(workflow []byte) map[string]bool {
	patterns, err := ParseMacOSCoveredPatterns(workflow)
	if err != nil {
		return map[string]bool{}
	}
	return patterns
}

// ParseRaceCoveredPatterns parses workflow with YAML semantics and extracts
// the package arguments of every full-package `go test` command in active jobs
// and steps that enables the `-race` detector.
func ParseRaceCoveredPatterns(workflow []byte) (map[string]bool, error) {
	cmds, err := parseGoTestCommands(workflow, nil)
	if err != nil {
		return nil, err
	}
	patterns := map[string]bool{}
	for _, cmd := range cmds {
		if !cmd.Race {
			continue
		}
		for _, pat := range cmd.Patterns {
			patterns[pat] = true
		}
	}
	return patterns, nil
}

// RaceCoveredPatterns extracts full-package `go test -race` patterns from
// active workflow jobs, failing closed (empty map) if workflow is malformed YAML.
func RaceCoveredPatterns(workflow []byte) map[string]bool {
	patterns, err := ParseRaceCoveredPatterns(workflow)
	if err != nil {
		return map[string]bool{}
	}
	return patterns
}

func parseCoveredPatterns(workflow []byte, includeJob func(workflowJob) bool) (map[string]bool, error) {
	cmds, err := parseGoTestCommands(workflow, includeJob)
	if err != nil {
		return nil, err
	}
	patterns := map[string]bool{}
	for _, cmd := range cmds {
		for _, pat := range cmd.Patterns {
			patterns[pat] = true
		}
	}
	return patterns, nil
}

func isMacOSRunner(node yaml.Node) bool {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = *node.Alias
	}
	switch node.Kind {
	case yaml.ScalarNode:
		return strings.HasPrefix(strings.ToLower(strings.TrimSpace(node.Value)), "macos-")
	case yaml.SequenceNode:
		for _, item := range node.Content {
			if item != nil && isMacOSRunner(*item) {
				return true
			}
		}
	}
	return false
}

// ParseDarwinVetTargets parses workflow with YAML semantics and returns the set
// of darwin targets verified by active repo-root `go vet ./...` commands.
// Matrix cross-vet jobs record "darwin/<goarch>" (or "darwin" if GOARCH is
// unset); active macOS-runner jobs running `go vet ./...` without a non-darwin
// GOOS override record "macos-runner". When CGO_ENABLED=1 is explicitly set for
// a darwin target, "+cgo" is also recorded; when `-tags` includes `release`,
// targets are recorded with a "+release" suffix instead of the non-release key.
func ParseDarwinVetTargets(workflow []byte) (map[string]bool, error) {
	var doc workflowDoc
	if err := yaml.Unmarshal(workflow, &doc); err != nil {
		return nil, err
	}
	docGoFlags, _ := lookupEnvCI(doc.Env, "GOFLAGS")
	docGOOS, _ := lookupEnvCI(doc.Env, "GOOS")
	docGOARCH, _ := lookupEnvCI(doc.Env, "GOARCH")
	docCGO, _ := lookupEnvCI(doc.Env, "CGO_ENABLED")
	targets := map[string]bool{}
	for _, job := range doc.Jobs {
		if isDisabledIf(job.If) || isContinueOnError(job.ContinueOnError) {
			continue
		}
		jobWD := job.Defaults.Run.WorkingDirectory
		if jobWD == "" {
			jobWD = doc.Defaults.Run.WorkingDirectory
		}
		jobGoFlags := docGoFlags
		if v, ok := lookupEnvCI(job.Env, "GOFLAGS"); ok {
			jobGoFlags = v
		}
		jobGOOS := docGOOS
		if v, ok := lookupEnvCI(job.Env, "GOOS"); ok {
			jobGOOS = v
		}
		jobGOARCH := docGOARCH
		if v, ok := lookupEnvCI(job.Env, "GOARCH"); ok {
			jobGOARCH = v
		}
		jobCGO := docCGO
		if v, ok := lookupEnvCI(job.Env, "CGO_ENABLED"); ok {
			jobCGO = v
		}
		macRunner := isMacOSRunner(job.RunsOn)
		for _, step := range job.Steps {
			if isDisabledIf(step.If) || isContinueOnError(step.ContinueOnError) || strings.TrimSpace(step.Run) == "" {
				continue
			}
			stepGoFlags := jobGoFlags
			if v, ok := lookupEnvCI(step.Env, "GOFLAGS"); ok {
				stepGoFlags = v
			}
			if strings.TrimSpace(stepGoFlags) != "" {
				continue
			}
			stepGOOS := jobGOOS
			if v, ok := lookupEnvCI(step.Env, "GOOS"); ok {
				stepGOOS = v
			}
			stepGOARCH := jobGOARCH
			if v, ok := lookupEnvCI(step.Env, "GOARCH"); ok {
				stepGOARCH = v
			}
			stepCGO := jobCGO
			if v, ok := lookupEnvCI(step.Env, "CGO_ENABLED"); ok {
				stepCGO = v
			}
			wd := step.WorkingDirectory
			if wd == "" {
				wd = jobWD
			}
			for _, inv := range goVetRootInvocations(step.Run, wd) {
				goos := stepGOOS
				if inv.hasGOOS {
					goos = inv.goos
				}
				goarch := stepGOARCH
				if inv.hasGOARCH {
					goarch = inv.goarch
				}
				cgo := stepCGO
				if inv.hasCGO {
					cgo = inv.cgoEnabled
				}
				recordDarwinVetTarget(targets, goos, goarch, cgo, inv.hasReleaseTag, macRunner, job.Strategy.Matrix.Include)
			}
		}
	}
	return targets, nil
}

// DarwinVetTargets extracts darwin `go vet ./...` targets from workflow,
// failing closed (empty map) if workflow is malformed YAML.
func DarwinVetTargets(workflow []byte) map[string]bool {
	targets, err := ParseDarwinVetTargets(workflow)
	if err != nil {
		return map[string]bool{}
	}
	return targets
}

type vetInvocation struct {
	goos          string
	hasGOOS       bool
	goarch        string
	hasGOARCH     bool
	cgoEnabled    string
	hasCGO        bool
	hasReleaseTag bool
}

func recordDarwinVetTarget(targets map[string]bool, goos, goarch, cgoEnabled string, hasReleaseTag, macRunner bool, matrixInclude []map[string]string) {
	add := func(base string) {
		if hasReleaseTag {
			targets[base+"+release"] = true
			return
		}
		targets[base] = true
	}
	recordDarwin := func(resolvedGOARCH, resolvedCGO string) {
		if resolvedGOARCH != "" {
			add("darwin/" + resolvedGOARCH)
			if resolvedCGO == "1" {
				add("darwin/" + resolvedGOARCH + "+cgo")
			}
			return
		}
		add("darwin")
		if resolvedCGO == "1" {
			add("darwin+cgo")
		}
	}
	if strings.Contains(goos, "${{") || strings.Contains(goarch, "${{") || strings.Contains(cgoEnabled, "${{") {
		for _, entry := range matrixInclude {
			resolvedGOOS := strings.ToLower(strings.TrimSpace(expandMatrixExpr(goos, entry)))
			resolvedGOARCH := strings.ToLower(strings.TrimSpace(expandMatrixExpr(goarch, entry)))
			resolvedCGO := strings.TrimSpace(expandMatrixExpr(cgoEnabled, entry))
			if resolvedGOOS == "darwin" {
				recordDarwin(resolvedGOARCH, resolvedCGO)
			}
		}
		return
	}
	resolvedGOOS := strings.ToLower(strings.TrimSpace(goos))
	resolvedGOARCH := strings.ToLower(strings.TrimSpace(goarch))
	resolvedCGO := strings.TrimSpace(cgoEnabled)
	if resolvedGOOS == "darwin" {
		recordDarwin(resolvedGOARCH, resolvedCGO)
		return
	}
	if resolvedGOOS == "" && macRunner {
		add("macos-runner")
		if resolvedGOARCH != "" {
			recordDarwin(resolvedGOARCH, resolvedCGO)
		}
	}
}

var matrixExprRe = regexp.MustCompile(`\$\{\{\s*matrix\.([A-Za-z0-9_-]+)\s*\}\}`)

func expandMatrixExpr(raw string, entry map[string]string) string {
	return matrixExprRe.ReplaceAllStringFunc(raw, func(match string) string {
		sub := matrixExprRe.FindStringSubmatch(match)
		if len(sub) != 2 {
			return ""
		}
		return entry[sub[1]]
	})
}

func goVetRootInvocations(runScript, workDir string) []vetInvocation {
	var out []vetInvocation
	stepGoFlagsActive := false
	for _, line := range joinShellLines(runScript) {
		for _, cmd := range splitShellCommands(line) {
			if updateStepGoFlags(cmd.tokens, &stepGoFlagsActive) {
				continue
			}
			if cmd.followedByOr || stepGoFlagsActive {
				continue
			}
			if inv, ok := parseGoVetRootCommand(cmd.tokens, workDir); ok {
				out = append(out, inv)
			}
		}
	}
	return out
}

func parseGoVetRootCommand(cmd []shellToken, workDir string) (vetInvocation, bool) {
	var inv vetInvocation
	idx := 0
	for idx < len(cmd) {
		v := cmd[idx].val
		if isShellEnvAssign(v) {
			k, val, _ := strings.Cut(v, "=")
			if strings.EqualFold(k, "GOFLAGS") && strings.TrimSpace(val) != "" {
				return vetInvocation{}, false
			}
			if strings.EqualFold(k, "GOOS") {
				inv.goos = val
				inv.hasGOOS = true
			}
			if strings.EqualFold(k, "GOARCH") {
				inv.goarch = val
				inv.hasGOARCH = true
			}
			if strings.EqualFold(k, "CGO_ENABLED") {
				inv.cgoEnabled = val
				inv.hasCGO = true
			}
			idx++
			continue
		}
		break
	}
	if idx+1 >= len(cmd) || cmd[idx].val != "go" || cmd[idx+1].val != "vet" {
		return vetInvocation{}, false
	}
	args := cmd[idx+2:]
	for _, tok := range args {
		if tok.hasCmdSubst {
			return vetInvocation{}, false
		}
	}

	effectiveWD := workDir
	seenRootAll := false
	for i := 0; i < len(args); i++ {
		tok := args[i].val
		if tok == "--" {
			break
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			flagPart := strings.TrimPrefix(strings.TrimPrefix(tok, "-"), "-")
			name, val, hasEq := strings.Cut(flagPart, "=")
			if (goTestValueFlags[name] || name == "vettool") && !hasEq {
				if i+1 >= len(args) {
					return vetInvocation{}, false
				}
				i++
				val = args[i].val
			}
			switch name {
			case "n":
				if !(hasEq && strings.EqualFold(val, "false")) {
					return vetInvocation{}, false
				}
			case "C":
				nextWD, ok := resolveSubdir(effectiveWD, val)
				if !ok {
					return vetInvocation{}, false
				}
				effectiveWD = nextWD
			case "tags":
				if hasBuildTag(val, "release") {
					inv.hasReleaseTag = true
				}
			}
			continue
		}
		if tok == "./..." && normalizeWorkDir(effectiveWD) == "" {
			seenRootAll = true
		}
	}
	return inv, seenRootAll
}

func hasBuildTag(raw, want string) bool {
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		if field == want {
			return true
		}
	}
	return false
}

func lookupEnvCI(env map[string]string, key string) (string, bool) {
	for k, v := range env {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

// CoveredPatterns extracts the package arguments of every full-package `go test`
// command in a GitHub Actions workflow document, failing closed (empty map) if
// workflow is malformed YAML.
func CoveredPatterns(workflow []byte) map[string]bool {
	patterns, err := ParseCoveredPatterns(workflow)
	if err != nil {
		return map[string]bool{}
	}
	return patterns
}

func isDisabledIf(node yaml.Node) bool {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = *node.Alias
	}
	if node.Kind != yaml.ScalarNode {
		return false
	}
	s := strings.TrimSpace(node.Value)
	if strings.HasPrefix(s, "${{") && strings.HasSuffix(s, "}}") {
		s = strings.TrimSpace(s[3 : len(s)-2])
	}
	for len(s) >= 2 && strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	s = strings.ToLower(s)
	return s == "false" || s == "0" || s == "!true" || s == "!1"
}

func isContinueOnError(node yaml.Node) bool {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = *node.Alias
	}
	if node.Kind == 0 || node.Kind != yaml.ScalarNode {
		return false
	}
	s := strings.TrimSpace(node.Value)
	if strings.HasPrefix(s, "${{") && strings.HasSuffix(s, "}}") {
		s = strings.TrimSpace(s[3 : len(s)-2])
	}
	for len(s) >= 2 && strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	s = strings.ToLower(s)
	return s != "" && s != "false" && s != "0" && s != "!true" && s != "!1"
}

type shellToken struct {
	val         string
	hasCmdSubst bool
}

type shellCommand struct {
	tokens       []shellToken
	followedByOr bool
}

// goTestValueFlags enumerates `go test` / `go build` flags that take a separate
// value argument when not written as `-flag=value`. Boolean flags (a, c, i, n,
// race, cover, short, v, work, etc.) must stay absent so the next package
// argument is not mistakenly consumed as a flag value.
var goTestValueFlags = map[string]bool{
	"C":                    true,
	"p":                    true,
	"asmflags":             true,
	"buildmode":            true,
	"buildvcs":             true,
	"compiler":             true,
	"gccgoflags":           true,
	"gcflags":              true,
	"installsuffix":        true,
	"ldflags":              true,
	"mod":                  true,
	"modfile":              true,
	"overlay":              true,
	"pgo":                  true,
	"pkgdir":               true,
	"tags":                 true,
	"toolexec":             true,
	"o":                    true,
	"exec":                 true,
	"vet":                  true,
	"bench":                true,
	"benchtime":            true,
	"blockprofile":         true,
	"blockprofilerate":     true,
	"count":                true,
	"covermode":            true,
	"coverpkg":             true,
	"coverprofile":         true,
	"cpu":                  true,
	"cpuprofile":           true,
	"fuzz":                 true,
	"fuzzcachedir":         true,
	"fuzzminimizetime":     true,
	"fuzztime":             true,
	"list":                 true,
	"memprofile":           true,
	"memprofilerate":       true,
	"mutexprofile":         true,
	"mutexprofilerate":     true,
	"mutexprofilefraction": true,
	"outputdir":            true,
	"parallel":             true,
	"run":                  true,
	"shuffle":              true,
	"skip":                 true,
	"timeout":              true,
	"trace":                true,
}

type heredocSpec struct {
	delim     string
	stripTabs bool
}

// goTestCommands finds full-package `go test` commands inside a step script
// and returns their resolved package patterns and targeted `-skip` flags.
func goTestCommands(runScript, workDir string) []GoTestCommand {
	var out []GoTestCommand
	stepGoFlagsActive := false
	for _, line := range joinShellLines(runScript) {
		for _, cmd := range splitShellCommands(line) {
			if updateStepGoFlags(cmd.tokens, &stepGoFlagsActive) {
				continue
			}
			if cmd.followedByOr || stepGoFlagsActive {
				continue
			}
			if parsed, ok := parseGoTestCommand(cmd.tokens, workDir); ok {
				out = append(out, parsed)
			}
		}
	}
	return out
}

func updateStepGoFlags(tokens []shellToken, active *bool) bool {
	if len(tokens) == 0 {
		return false
	}
	if tokens[0].val == "export" {
		for _, tok := range tokens[1:] {
			if isShellEnvAssign(tok.val) {
				k, v, _ := strings.Cut(tok.val, "=")
				if strings.EqualFold(k, "GOFLAGS") {
					*active = strings.TrimSpace(v) != ""
				}
			}
		}
		return true
	}
	if tokens[0].val == "unset" {
		for _, tok := range tokens[1:] {
			if strings.EqualFold(tok.val, "GOFLAGS") {
				*active = false
			}
		}
		return true
	}
	for _, tok := range tokens {
		if !isShellEnvAssign(tok.val) {
			return false
		}
	}
	for _, tok := range tokens {
		k, v, _ := strings.Cut(tok.val, "=")
		if strings.EqualFold(k, "GOFLAGS") {
			*active = strings.TrimSpace(v) != ""
		}
	}
	return true
}

func joinShellLines(runScript string) []string {
	norm := strings.ReplaceAll(runScript, "\r\n", "\n")
	raw := strings.Split(norm, "\n")
	var pending []heredocSpec
	filtered := make([]string, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		line := raw[i]
		if len(pending) > 0 {
			cand := line
			if pending[0].stripTabs {
				cand = strings.TrimLeft(cand, "\t")
			}
			if cand == pending[0].delim {
				pending = pending[1:]
			}
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		filtered = append(filtered, line)
		cur := strings.TrimRight(line, " \t")
		for strings.HasSuffix(cur, "\\") && !strings.HasSuffix(cur, "\\\\") && i+1 < len(raw) {
			i++
			next := raw[i]
			nextTrim := strings.TrimSpace(next)
			if nextTrim != "" && !strings.HasPrefix(nextTrim, "#") {
				filtered[len(filtered)-1] = strings.TrimRight(strings.TrimSuffix(cur, "\\"), " \t") + " " + nextTrim
			}
			cur = strings.TrimRight(filtered[len(filtered)-1], " \t")
		}
		pending = append(pending, scanHeredocs(filtered[len(filtered)-1])...)
	}
	return filtered
}

func scanHeredocs(line string) []heredocSpec {
	var specs []heredocSpec
	inSingle := false
	inDouble := false
	arithDepth := 0
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if ch == '\\' && i+1 < len(line) {
			i++
			continue
		}
		if inDouble {
			if ch == '"' {
				inDouble = false
			}
			continue
		}
		if arithDepth > 0 {
			if ch == '(' && i+1 < len(line) && line[i+1] == '(' {
				arithDepth++
				i++
			} else if ch == ')' && i+1 < len(line) && line[i+1] == ')' {
				arithDepth--
				i++
			}
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '#':
			if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' || line[i-1] == ';' || line[i-1] == '&' || line[i-1] == '|' {
				return specs
			}
		case '$':
			if i+2 < len(line) && line[i+1] == '(' && line[i+2] == '(' {
				arithDepth++
				i += 2
			}
		case '(':
			if i+1 < len(line) && line[i+1] == '(' {
				arithDepth++
				i++
			}
		case '<':
			if i+1 < len(line) && line[i+1] == '<' {
				if i+2 < len(line) && line[i+2] == '<' {
					i += 2
					continue
				}
				j := i + 2
				stripTabs := false
				if j < len(line) && line[j] == '-' {
					stripTabs = true
					j++
				}
				for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
					j++
				}
				delim, nextIdx := readHeredocDelim(line, j)
				if delim != "" {
					specs = append(specs, heredocSpec{delim: delim, stripTabs: stripTabs})
				}
				i = nextIdx - 1
			}
		}
	}
	return specs
}

func readHeredocDelim(line string, start int) (string, int) {
	var b strings.Builder
	inS := false
	inD := false
	i := start
	for i < len(line) {
		ch := line[i]
		if inS {
			if ch == '\'' {
				inS = false
			} else {
				b.WriteByte(ch)
			}
			i++
			continue
		}
		if inD {
			if ch == '\\' && i+1 < len(line) {
				b.WriteByte(line[i+1])
				i += 2
				continue
			}
			if ch == '"' {
				inD = false
			} else {
				b.WriteByte(ch)
			}
			i++
			continue
		}
		if ch == ' ' || ch == '\t' || ch == ';' || ch == '|' || ch == '&' || ch == '<' || ch == '>' || ch == ')' || ch == '(' {
			break
		}
		switch ch {
		case '\'':
			inS = true
		case '"':
			inD = true
		case '\\':
			if i+1 < len(line) {
				b.WriteByte(line[i+1])
				i += 2
				continue
			}
		default:
			b.WriteByte(ch)
		}
		i++
	}
	return b.String(), i
}

func splitShellCommands(line string) []shellCommand {
	var cmds []shellCommand
	var curCmd []shellToken
	var buf strings.Builder
	inToken := false
	hasCmdSubst := false
	inSingle := false
	inDouble := false

	flushToken := func() {
		if inToken {
			curCmd = append(curCmd, shellToken{val: buf.String(), hasCmdSubst: hasCmdSubst})
			buf.Reset()
			inToken = false
			hasCmdSubst = false
		}
	}
	flushCmd := func(followedByOr bool) {
		flushToken()
		if len(curCmd) > 0 {
			cmds = append(cmds, shellCommand{tokens: curCmd, followedByOr: followedByOr})
			curCmd = nil
		}
	}

	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inSingle {
			if ch == '\'' {
				inSingle = false
			} else {
				buf.WriteByte(ch)
			}
			continue
		}
		if ch == '\\' && i+1 < len(line) {
			inToken = true
			next := line[i+1]
			if !inDouble || next == '"' || next == '\\' || next == '$' || next == '`' {
				buf.WriteByte(next)
				i++
				continue
			}
			buf.WriteByte(ch)
			continue
		}
		if ch == '$' && i+1 < len(line) && line[i+1] == '(' {
			inToken = true
			hasCmdSubst = true
			end := scanParenSubst(line, i+2)
			buf.WriteString(line[i:end])
			i = end - 1
			continue
		}
		if ch == '`' {
			inToken = true
			hasCmdSubst = true
			end := scanBacktickSubst(line, i+1)
			buf.WriteString(line[i:end])
			i = end - 1
			continue
		}
		if inDouble {
			if ch == '"' {
				inDouble = false
			} else {
				buf.WriteByte(ch)
			}
			continue
		}
		switch ch {
		case ' ', '\t':
			flushToken()
		case '\'':
			inSingle = true
			inToken = true
		case '"':
			inDouble = true
			inToken = true
		case '#':
			if !inToken {
				flushCmd(false)
				return cmds
			}
			buf.WriteByte(ch)
		case ';', '|', '&':
			isOr := ch == '|' && i+1 < len(line) && line[i+1] == '|'
			flushCmd(isOr)
			if i+1 < len(line) && (ch == '&' || ch == '|') && line[i+1] == ch {
				i++
			}
		default:
			inToken = true
			buf.WriteByte(ch)
		}
	}
	flushCmd(false)
	return cmds
}

func scanParenSubst(s string, start int) int {
	depth := 1
	inSingle := false
	inDouble := false
	for i := start; i < len(s); i++ {
		ch := s[i]
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if ch == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = true
			continue
		}
		if ch == '"' {
			inDouble = !inDouble
			continue
		}
		if !inDouble {
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
	}
	return len(s)
}

func scanBacktickSubst(s string, start int) int {
	for i := start; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '`' {
			return i + 1
		}
	}
	return len(s)
}

func parseGoTestCommand(cmd []shellToken, workDir string) (GoTestCommand, bool) {
	idx := 0
	for idx < len(cmd) {
		v := cmd[idx].val
		if isShellEnvAssign(v) {
			k, val, _ := strings.Cut(v, "=")
			if strings.EqualFold(k, "GOFLAGS") && strings.TrimSpace(val) != "" {
				return GoTestCommand{}, false
			}
			idx++
			continue
		}
		break
	}
	if idx+1 >= len(cmd) || cmd[idx].val != "go" || cmd[idx+1].val != "test" {
		return GoTestCommand{}, false
	}
	args := cmd[idx+2:]
	for _, tok := range args {
		if tok.hasCmdSubst {
			return GoTestCommand{}, false
		}
	}

	var pats []string
	var skips []string
	race := false
	effectiveWD := workDir
	seenPkg := false
	stopPkgs := false
	for i := 0; i < len(args); i++ {
		tok := args[i].val
		if tok == "--" || tok == "-args" || tok == "--args" {
			break
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			if seenPkg {
				stopPkgs = true
			}
			flagPart := strings.TrimPrefix(strings.TrimPrefix(tok, "-"), "-")
			name, val, hasEq := strings.Cut(flagPart, "=")
			name = strings.TrimPrefix(name, "test.")
			if goTestValueFlags[name] && !hasEq {
				if i+1 >= len(args) {
					return GoTestCommand{}, false
				}
				i++
				val = args[i].val
			}
			switch name {
			case "run", "list", "exec":
				return GoTestCommand{}, false
			case "c", "n":
				if !(hasEq && strings.EqualFold(val, "false")) {
					return GoTestCommand{}, false
				}
			case "count":
				n, err := strconv.Atoi(strings.TrimSpace(val))
				if err != nil || n <= 0 {
					return GoTestCommand{}, false
				}
			case "race":
				if hasEq {
					b, err := strconv.ParseBool(strings.TrimSpace(val))
					if err != nil {
						return GoTestCommand{}, false
					}
					race = b
				} else {
					race = true
				}
			case "C":
				nextWD, ok := resolveSubdir(effectiveWD, val)
				if !ok {
					return GoTestCommand{}, false
				}
				effectiveWD = nextWD
			case "skip":
				if isBroadSkipPattern(val) {
					return GoTestCommand{}, false
				}
				if val != "" {
					skips = append(skips, val)
				}
			}
			continue
		}
		if !stopPkgs && (tok == "." || strings.HasPrefix(tok, "./")) {
			seenPkg = true
			if pat := resolvePattern(tok, effectiveWD); pat != "" {
				pats = append(pats, pat)
			}
		}
	}
	if len(pats) == 0 {
		return GoTestCommand{}, false
	}
	return GoTestCommand{Patterns: pats, SkipPatterns: skips, Race: race}, true
}

func resolveSubdir(baseWD, dirArg string) (string, bool) {
	dirArg = strings.TrimSpace(strings.ReplaceAll(dirArg, "\\", "/"))
	if dirArg == "" || strings.HasPrefix(dirArg, "/") || (len(dirArg) >= 2 && dirArg[1] == ':') {
		return "", false
	}
	wd := normalizeWorkDir(baseWD)
	var joined string
	if wd == "" {
		joined = path.Clean(dirArg)
	} else {
		joined = path.Clean(wd + "/" + dirArg)
	}
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return "", false
	}
	if joined == "." {
		return "", true
	}
	return joined, true
}

func normalizeWorkDir(workDir string) string {
	wd := strings.TrimSpace(strings.ReplaceAll(workDir, "\\", "/"))
	if wd == "" {
		return ""
	}
	wd = path.Clean(wd)
	wd = strings.TrimPrefix(wd, "./")
	wd = strings.Trim(wd, "/")
	if wd == "." {
		return ""
	}
	return wd
}

func isShellEnvAssign(tok string) bool {
	if tok == "" || strings.HasPrefix(tok, "-") {
		return false
	}
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func isBroadSkipPattern(pat string) bool {
	if pat == "" {
		return false
	}
	parts := strings.Split(pat, "/")
	if len(parts) > 1 {
		for _, p := range parts {
			re, err := regexp.Compile(p)
			if err != nil {
				return true
			}
			if re.MatchString("TestCicoverageSentinelAlpha") || re.MatchString("TestUnrelatedBehaviorBeta") || re.MatchString("subtest_alpha") {
				return true
			}
		}
		return false
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return true
	}
	return re.MatchString("TestCicoverageSentinelAlpha") || re.MatchString("TestUnrelatedBehaviorBeta")
}

// resolvePattern normalizes a package argument to a "./"-prefixed
// repo-relative pattern. A bare "." or "./x" inside a step with
// working-directory resolves relative to that directory.
func resolvePattern(tok, workDir string) string {
	wd := normalizeWorkDir(workDir)
	if wd == "" {
		if tok == "." {
			return "./"
		}
		cleaned := path.Clean(tok)
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return ""
		}
		if cleaned == "." {
			return "./"
		}
		return "./" + cleaned
	}
	joined := path.Join(wd, tok)
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return ""
	}
	if joined == "." {
		return "./"
	}
	return "./" + joined
}

// Covers reports whether pkg ("./a/b") matches a workflow pattern: an exact
// match, or a "./a/..." wildcard covering the directory and everything below.
func Covers(pattern, pkg string) bool {
	if pattern == pkg {
		return true
	}
	if strings.HasSuffix(pattern, "/...") {
		prefix := strings.TrimSuffix(pattern, "/...")
		return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
	}
	return false
}

// MissingCoverage returns the sorted test packages not covered by any
// workflow pattern and not listed in exemptions.
func MissingCoverage(pkgs []string, patterns map[string]bool, exemptions map[string]string) []string {
	var missing []string
	for _, p := range pkgs {
		if _, exempt := exemptions[p]; exempt {
			continue
		}
		covered := false
		for pat := range patterns {
			if Covers(pat, p) {
				covered = true
				break
			}
		}
		if !covered {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	return missing
}

// StaleExemptions returns exemption entries that no longer mean anything: the
// package is now covered by the workflow, or it no longer contains tests.
func StaleExemptions(pkgs []string, patterns map[string]bool, exemptions map[string]string) []string {
	pkgSet := map[string]bool{}
	for _, p := range pkgs {
		pkgSet[p] = true
	}
	var stale []string
	for p := range exemptions {
		switch {
		case !pkgSet[p]:
			stale = append(stale, p+" (no test files — delete the exemption)")
		default:
			for pat := range patterns {
				if Covers(pat, p) {
					stale = append(stale, p+" (now covered — delete the exemption)")
					break
				}
			}
		}
	}
	sort.Strings(stale)
	return stale
}

// MissingRaceCoverage returns the sorted test packages not covered by any
// full-package `go test -race` workflow pattern and not listed in exemptions.
func MissingRaceCoverage(pkgs []string, racePatterns map[string]bool, exemptions map[string]string) []string {
	return MissingCoverage(pkgs, racePatterns, exemptions)
}

// StaleRaceExemptions returns race-exemption entries that no longer mean
// anything: the package is now covered by a full-package `go test -race`
// command in the workflow, or it no longer contains tests.
func StaleRaceExemptions(pkgs []string, racePatterns map[string]bool, exemptions map[string]string) []string {
	return StaleExemptions(pkgs, racePatterns, exemptions)
}

// StaleSkipPatterns validates every targeted `-skip` flag on full-package
// `go test` commands in workflow against top-level `Test*` declarations in its
// target packages. Any `-skip` whose top-level regex matches no existing test
// function is returned so dead workflow exclusions are removed promptly.
func StaleSkipPatterns(root string, workflow []byte) ([]string, error) {
	cmds, err := ParseGoTestCommands(workflow)
	if err != nil {
		return nil, err
	}
	pkgs, err := TestPackages(root)
	if err != nil {
		return nil, err
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	cache := map[string][]string{}
	loadTests := func(pkg string) ([]string, error) {
		if names, ok := cache[pkg]; ok {
			return names, nil
		}
		rel := strings.TrimPrefix(pkg, "./")
		dir := absRoot
		if rel != "" && rel != "." {
			dir = filepath.Join(absRoot, filepath.FromSlash(rel))
		}
		names, err := packageTestFunctions(dir)
		if err != nil {
			return nil, err
		}
		cache[pkg] = names
		return names, nil
	}

	var stale []string
	for _, cmd := range cmds {
		if len(cmd.SkipPatterns) == 0 {
			continue
		}
		var targetPkgs []string
		for _, pkg := range pkgs {
			for _, pat := range cmd.Patterns {
				if Covers(pat, pkg) {
					targetPkgs = append(targetPkgs, pkg)
					break
				}
			}
		}
		for _, skipPat := range cmd.SkipPatterns {
			topPat := strings.Split(skipPat, "/")[0]
			re, err := regexp.Compile(topPat)
			if err != nil {
				stale = append(stale, fmt.Sprintf("-skip %q (invalid regex: %v)", skipPat, err))
				continue
			}
			matched := false
			for _, pkg := range targetPkgs {
				names, err := loadTests(pkg)
				if err != nil {
					return nil, err
				}
				for _, name := range names {
					if re.MatchString(name) {
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
			if !matched {
				stale = append(stale, fmt.Sprintf("-skip %q matches no Test* function in %s", skipPat, strings.Join(cmd.Patterns, ", ")))
			}
		}
	}
	sort.Strings(stale)
	return stale, nil
}

func packageTestFunctions(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var names []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		filePath := filepath.Join(dir, entry.Name())
		f, err := parser.ParseFile(fset, filePath, nil, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", filePath, err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			if strings.HasPrefix(fn.Name.Name, "Test") {
				names = append(names, fn.Name.Name)
			}
		}
	}
	return names, nil
}

// MjsUncoveredExemptions lists *.test.mjs files that main-quality.yml
// deliberately does not run. Every entry needs the reason the file cannot run
// on a hosted runner. An entry whose file becomes wired into the workflow, or
// that stops existing, is stale: the guard fails so the table stays honest.
var MjsUncoveredExemptions = map[string]string{
	"internal/desktop/pet/testdata/neural-boundary.test.mjs":    "compares against the local reference/electron checkout, which a CI checkout does not carry",
	"internal/desktop/pet/testdata/neural-cadence.test.mjs":     "compares against the local reference/electron checkout, which a CI checkout does not carry",
	"internal/desktop/pet/testdata/neural-pickup-body.test.mjs": "compares against the local reference/electron checkout, which a CI checkout does not carry",
	"internal/desktop/pet/testdata/neural-pickup-pose.test.mjs": "compares against the local reference/electron checkout, which a CI checkout does not carry",
	"internal/desktop/pet/testdata/neural-rest-pose.test.mjs":   "compares against the local reference/electron checkout, which a CI checkout does not carry",
	"internal/desktop/pet/testdata/neural-sleep.test.mjs":       "compares against the local reference/electron checkout, which a CI checkout does not carry",
	"internal/desktop/pet/testdata/neural-zzz.test.mjs":         "compares against the local reference/electron checkout, which a CI checkout does not carry",
	"internal/desktop/pet/testdata/reference-centre.test.mjs":   "compares against the local reference/electron checkout, which a CI checkout does not carry",
	"internal/harness/native-mcp-import.test.mjs":               "imports modules from the expanded runtime-rc4 vendor tree, which a CI checkout does not carry",
	"internal/harness/native-skill-import.test.mjs":             "imports modules from the expanded runtime-rc4 vendor tree, which a CI checkout does not carry",
	"scripts/session-runtime.test.mjs":                          "requires pinned WHALEISLE_SESSION_RUNTIME_STAGED_FIXTURE and WHALEISLE_SESSION_RUNTIME_VISUAL_FIXTURE from the release materials bundle; offline contract tests run in scripts/session-runtime-offline.test.mjs",
	"scripts/windows-background-runtime.test.mjs":               "reads the expanded runtime/vendor/dsh-remote tree, which a CI checkout does not carry",
}

// MjsTestFiles walks root and returns every *.test.mjs file as sorted slash
// paths relative to root. Machine-noise directories are skipped, plus runtime
// sibling checkouts (runtime-rc4 and friends, which carry their own vendored
// test files) and the untracked bin output dir. Unlike Go packages, testdata
// directories are scanned so Node test suites placed under testdata cannot
// silently escape CI coverage.
func MjsTestFiles(root string) ([]string, error) {
	found := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root {
				base := d.Name()
				if (base != "testdata" && scanExcludedDirs[base]) || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "runtime") || base == "bin" {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".test.mjs") {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			found[filepath.ToSlash(rel)] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, len(found))
	for f := range found {
		files = append(files, f)
	}
	sort.Strings(files)
	return files, nil
}

// nodeTestValueFlags enumerates Node CLI flags that consume the next argument
// when not written as `--flag=value`.
var nodeTestValueFlags = map[string]bool{
	"r":                         true,
	"require":                   true,
	"import":                    true,
	"loader":                    true,
	"experimental-loader":       true,
	"conditions":                true,
	"C":                         true,
	"env-file":                  true,
	"env-file-if-exists":        true,
	"test-reporter":             true,
	"test-reporter-destination": true,
	"test-concurrency":          true,
	"test-shard":                true,
	"test-timeout":              true,
	"test-global-setup":         true,
}

func jobRunners(node yaml.Node) []string {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = *node.Alias
	}
	switch node.Kind {
	case yaml.ScalarNode:
		if s := strings.TrimSpace(node.Value); s != "" {
			return []string{s}
		}
	case yaml.SequenceNode:
		var out []string
		for _, item := range node.Content {
			if item == nil {
				continue
			}
			out = append(out, jobRunners(*item)...)
		}
		return out
	}
	return nil
}

func isWindowsRunner(runner string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(runner)), "windows")
}

// ParseCoveredMjsFiles parses workflow with YAML semantics and extracts every
// `.test.mjs` file executed by an active `node --test` command, mapped to the
// set of job `runs-on` runner labels where it runs.
func ParseCoveredMjsFiles(workflow []byte) (map[string]map[string]bool, error) {
	var doc workflowDoc
	if err := yaml.Unmarshal(workflow, &doc); err != nil {
		return nil, err
	}
	covered := map[string]map[string]bool{}
	for _, job := range doc.Jobs {
		if isDisabledIf(job.If) || isContinueOnError(job.ContinueOnError) {
			continue
		}
		runners := jobRunners(job.RunsOn)
		jobWD := job.Defaults.Run.WorkingDirectory
		if jobWD == "" {
			jobWD = doc.Defaults.Run.WorkingDirectory
		}
		for _, step := range job.Steps {
			if isDisabledIf(step.If) || isContinueOnError(step.ContinueOnError) || strings.TrimSpace(step.Run) == "" {
				continue
			}
			wd := step.WorkingDirectory
			if wd == "" {
				wd = jobWD
			}
			for _, f := range nodeTestFileArgs(step.Run, wd) {
				if covered[f] == nil {
					covered[f] = map[string]bool{}
				}
				for _, r := range runners {
					covered[f][r] = true
				}
			}
		}
	}
	return covered, nil
}

func nodeTestFileArgs(runScript, workDir string) []string {
	var files []string
	for _, line := range joinShellLines(runScript) {
		for _, cmd := range splitShellCommands(line) {
			if cmd.followedByOr {
				continue
			}
			files = append(files, parseNodeTestCommand(cmd.tokens, workDir)...)
		}
	}
	return files
}

func parseNodeTestCommand(cmd []shellToken, workDir string) []string {
	idx := 0
	for idx < len(cmd) && isShellEnvAssign(cmd[idx].val) {
		idx++
	}
	if idx >= len(cmd) {
		return nil
	}
	bin := strings.ToLower(path.Base(strings.ReplaceAll(cmd[idx].val, "\\", "/")))
	if bin != "node" && bin != "node.exe" {
		return nil
	}
	args := cmd[idx+1:]
	for _, tok := range args {
		if tok.hasCmdSubst {
			return nil
		}
	}

	hasTestFlag := false
	stopFlags := false
	var files []string
	for i := 0; i < len(args); i++ {
		tok := args[i].val
		if !stopFlags && tok == "--" {
			stopFlags = true
			continue
		}
		if !stopFlags && strings.HasPrefix(tok, "-") && tok != "-" {
			flagPart := strings.TrimPrefix(strings.TrimPrefix(tok, "-"), "-")
			name, _, hasEq := strings.Cut(flagPart, "=")
			switch name {
			case "test":
				hasTestFlag = true
				continue
			case "test-name-pattern", "test-skip-pattern", "test-only", "e", "eval", "p", "print", "c", "check":
				return nil
			}
			if nodeTestValueFlags[name] && !hasEq {
				if i+1 >= len(args) {
					return nil
				}
				i++
			}
			continue
		}
		if strings.HasSuffix(tok, ".test.mjs") {
			if normalized := normalizeMjsPath(tok, workDir); normalized != "" {
				files = append(files, normalized)
			}
		}
	}
	if !hasTestFlag {
		return nil
	}
	return files
}

func normalizeMjsPath(tok, workDir string) string {
	cleanTok := strings.TrimSpace(strings.ReplaceAll(tok, "\\", "/"))
	if cleanTok == "" || strings.HasPrefix(cleanTok, "/") || (len(cleanTok) >= 2 && cleanTok[1] == ':') {
		return ""
	}
	wd := normalizeWorkDir(workDir)
	var joined string
	if wd == "" {
		joined = path.Clean(cleanTok)
	} else {
		joined = path.Clean(wd + "/" + cleanTok)
	}
	joined = strings.TrimPrefix(joined, "./")
	if joined == "" || joined == "." || joined == ".." || strings.HasPrefix(joined, "../") {
		return ""
	}
	return joined
}

var (
	win32SkipOptRe  = regexp.MustCompile(`skip\s*:\s*process\.platform\s*!==?\s*['"` + "`" + `]win32['"` + "`" + `]`)
	win32SkipCallRe = regexp.MustCompile(`if\s*\(\s*process\.platform\s*!==?\s*['"` + "`" + `]win32['"` + "`" + `]\s*\)\s*(?:\{\s*)?(?:return\s+)?[A-Za-z_$][\w$]*\.skip\s*\(`)
)

// RequiresWindowsRunner reports whether a `.test.mjs` file contains a
// `process.platform !== 'win32'` skip guard, meaning it must run on a Windows
// runner to avoid silently skipping tests on Linux/macOS.
func RequiresWindowsRunner(src []byte) bool {
	cleaned := stripJSComments(string(src))
	return win32SkipOptRe.MatchString(cleaned) || win32SkipCallRe.MatchString(cleaned)
}

func stripJSComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	inSingle := false
	inDouble := false
	inTemplate := false
	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inSingle {
			b.WriteByte(ch)
			if ch == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
			} else if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			b.WriteByte(ch)
			if ch == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
			} else if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inTemplate {
			b.WriteByte(ch)
			if ch == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
			} else if ch == '`' {
				inTemplate = false
			}
			continue
		}
		if ch == '/' && i+1 < len(src) && src[i+1] == '/' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			if i < len(src) {
				b.WriteByte('\n')
			}
			continue
		}
		if ch == '/' && i+1 < len(src) && src[i+1] == '*' {
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				if src[i] == '\n' {
					b.WriteByte('\n')
				}
				i++
			}
			i++
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '`':
			inTemplate = true
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// MissingMjsCoverage returns every file that is neither executed by an active
// `node --test` command in the workflow nor exempted. Malformed YAML fails
// closed (every non-exempt file is reported missing).
func MissingMjsCoverage(files []string, workflowRaw []byte, exemptions map[string]string) []string {
	covered, err := ParseCoveredMjsFiles(workflowRaw)
	if err != nil {
		covered = map[string]map[string]bool{}
	}
	var missing []string
	for _, f := range files {
		if _, exempt := exemptions[f]; exempt {
			continue
		}
		if _, ok := covered[f]; !ok {
			missing = append(missing, f)
		}
	}
	sort.Strings(missing)
	return missing
}

// StaleMjsExemptions returns exemption entries whose file no longer exists or
// is already executed by an active `node --test` command in the workflow.
func StaleMjsExemptions(files []string, workflowRaw []byte, exemptions map[string]string) []string {
	covered, err := ParseCoveredMjsFiles(workflowRaw)
	if err != nil {
		covered = map[string]map[string]bool{}
	}
	existing := map[string]bool{}
	for _, f := range files {
		existing[f] = true
	}
	var stale []string
	for f := range exemptions {
		if _, ok := covered[f]; !existing[f] || ok {
			stale = append(stale, f)
		}
	}
	sort.Strings(stale)
	return stale
}

// MissingWindowsMjsRunner returns non-exempt `.test.mjs` files that contain a
// `process.platform !== 'win32'` skip guard yet are not executed by any active
// Windows job in the workflow.
func MissingWindowsMjsRunner(root string, files []string, workflowRaw []byte, exemptions map[string]string) ([]string, error) {
	covered, err := ParseCoveredMjsFiles(workflowRaw)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, f := range files {
		if _, exempt := exemptions[f]; exempt {
			continue
		}
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			return nil, err
		}
		if !RequiresWindowsRunner(src) {
			continue
		}
		hasWindows := false
		for runner := range covered[f] {
			if isWindowsRunner(runner) {
				hasWindows = true
				break
			}
		}
		if !hasWindows {
			missing = append(missing, f)
		}
	}
	sort.Strings(missing)
	return missing, nil
}
