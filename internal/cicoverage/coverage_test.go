package cicoverage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAllTestedPackagesCoveredByCI is the structural guard: every Go package
// that contains test files must be exercised by a full-package `go test` command
// in .github/workflows/main-quality.yml, or carry an explicit reason in
// UncoveredExemptions. Adding a test package without wiring it into a workflow
// job fails here with the missing list.
func TestAllTestedPackagesCoveredByCI(t *testing.T) {
	root := filepath.Join("..", "..")
	pkgs, err := TestPackages(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) == 0 {
		t.Fatal("scanner found no test packages; the repository root resolution is broken")
	}
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "main-quality.yml"))
	if err != nil {
		t.Fatal(err)
	}
	patterns, err := ParseCoveredPatterns(raw)
	if err != nil {
		t.Fatalf("ParseCoveredPatterns(main-quality.yml): %v", err)
	}
	if len(patterns) == 0 {
		t.Fatal("no `go test` package arguments parsed from main-quality.yml; the workflow parser is broken")
	}

	var b strings.Builder
	if missing := MissingCoverage(pkgs, patterns, UncoveredExemptions); len(missing) > 0 {
		b.WriteString("test packages not exercised by main-quality.yml:\n")
		for _, p := range missing {
			b.WriteString("  " + p + "\n")
		}
		b.WriteString("add each package to the fitting job (go-quality, ui-linux-race, desktop-linux-race, ui-windows, windows-native-packages, macos-native-packages, entry-whaleisle-race, or desktop-git-race), or record why it cannot run on a hosted runner in internal/cicoverage UncoveredExemptions\n")
	}
	if stale := StaleExemptions(pkgs, patterns, UncoveredExemptions); len(stale) > 0 {
		b.WriteString("stale UncoveredExemptions entries:\n")
		for _, s := range stale {
			b.WriteString("  " + s + "\n")
		}
	}
	staleSkips, err := StaleSkipPatterns(root, raw)
	if err != nil {
		t.Fatalf("StaleSkipPatterns(main-quality.yml): %v", err)
	}
	if len(staleSkips) > 0 {
		b.WriteString("stale -skip patterns in main-quality.yml:\n")
		for _, s := range staleSkips {
			b.WriteString("  " + s + "\n")
		}
	}
	if b.Len() > 0 {
		t.Fatal(b.String())
	}
}

// TestAllTestedPackagesRaceCoveredByCI is the structural guard: every Go
// package that contains test files must be exercised by a full-package
// `go test -race` command in .github/workflows/main-quality.yml, or carry an
// explicit reason in RaceUncoveredExemptions.
func TestAllTestedPackagesRaceCoveredByCI(t *testing.T) {
	root := filepath.Join("..", "..")
	pkgs, err := TestPackages(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) == 0 {
		t.Fatal("scanner found no test packages; the repository root resolution is broken")
	}
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "main-quality.yml"))
	if err != nil {
		t.Fatal(err)
	}
	racePatterns, err := ParseRaceCoveredPatterns(raw)
	if err != nil {
		t.Fatalf("ParseRaceCoveredPatterns(main-quality.yml): %v", err)
	}
	if len(racePatterns) == 0 {
		t.Fatal("no `go test -race` package arguments parsed from main-quality.yml; the workflow parser is broken")
	}

	var b strings.Builder
	if missing := MissingRaceCoverage(pkgs, racePatterns, RaceUncoveredExemptions); len(missing) > 0 {
		b.WriteString("test packages not exercised with `go test -race` by main-quality.yml:\n")
		for _, p := range missing {
			b.WriteString("  " + p + "\n")
		}
		b.WriteString("wire each package into a -race job (go-quality, ui-linux-race, desktop-linux-race, macos-native-packages, entry-whaleisle-race, or desktop-git-race), or record why it cannot run with -race in internal/cicoverage RaceUncoveredExemptions\n")
	}
	if stale := StaleRaceExemptions(pkgs, racePatterns, RaceUncoveredExemptions); len(stale) > 0 {
		b.WriteString("stale RaceUncoveredExemptions entries:\n")
		for _, s := range stale {
			b.WriteString("  " + s + "\n")
		}
	}
	if b.Len() > 0 {
		t.Fatal(b.String())
	}
}

// TestAllInternalPackagesHaveTests is the structural guard: every Go package
// under internal/ must contain at least one *_test.go file, or carry an
// explicit reason in UntestedInternalExemptions.
func TestAllInternalPackagesHaveTests(t *testing.T) {
	root := filepath.Join("..", "..")
	untested, err := InternalPackagesWithoutTests(root)
	if err != nil {
		t.Fatal(err)
	}

	var b strings.Builder
	if missing := MissingInternalTests(untested, UntestedInternalExemptions); len(missing) > 0 {
		b.WriteString("internal packages without *_test.go files:\n")
		for _, p := range missing {
			b.WriteString("  " + p + "\n")
		}
		b.WriteString("add unit tests for each package (and wire it into main-quality.yml), or record an explicit exemption in internal/cicoverage UntestedInternalExemptions\n")
	}
	if stale := StaleInternalTestExemptions(untested, UntestedInternalExemptions); len(stale) > 0 {
		b.WriteString("stale UntestedInternalExemptions entries:\n")
		for _, s := range stale {
			b.WriteString("  " + s + "\n")
		}
	}
	if b.Len() > 0 {
		t.Fatal(b.String())
	}
}

// TestAllCmdAndToolsPackagesHaveTests is the structural guard: every Go package
// under cmd/ or tools/ must contain at least one *_test.go file, or carry an
// explicit reason in UntestedCmdAndToolsExemptions.
func TestAllCmdAndToolsPackagesHaveTests(t *testing.T) {
	root := filepath.Join("..", "..")
	untested, err := CmdAndToolsPackagesWithoutTests(root)
	if err != nil {
		t.Fatal(err)
	}

	var b strings.Builder
	if missing := MissingInternalTests(untested, UntestedCmdAndToolsExemptions); len(missing) > 0 {
		b.WriteString("cmd/ or tools/ packages without *_test.go files:\n")
		for _, p := range missing {
			b.WriteString("  " + p + "\n")
		}
		b.WriteString("add unit tests for each package (and wire it into main-quality.yml), or record an explicit exemption in internal/cicoverage UntestedCmdAndToolsExemptions\n")
	}
	if stale := StaleInternalTestExemptions(untested, UntestedCmdAndToolsExemptions); len(stale) > 0 {
		b.WriteString("stale UntestedCmdAndToolsExemptions entries:\n")
		for _, s := range stale {
			b.WriteString("  " + s + "\n")
		}
	}
	if b.Len() > 0 {
		t.Fatal(b.String())
	}
}

func TestCmdAndToolsPackagesWithoutTests(t *testing.T) {
	root := t.TempDir()
	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("cmd/tested/main.go", "package main\n")
	writeFile("cmd/tested/main_test.go", "package main\n")
	writeFile("cmd/untested/main.go", "package main\n")
	writeFile("tools/tested/main.go", "package main\n")
	writeFile("tools/tested/main_test.go", "package main\n")
	writeFile("tools/untested/main.go", "package main\n")
	writeFile("tools/non-go/run.ps1", "Write-Host ok\n")
	writeFile("internal/untested/a.go", "package untested\n")

	untested, err := CmdAndToolsPackagesWithoutTests(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(untested) != 2 || untested[0] != "./cmd/untested" || untested[1] != "./tools/untested" {
		t.Fatalf("CmdAndToolsPackagesWithoutTests = %v, want [./cmd/untested ./tools/untested]", untested)
	}
}

func TestInternalPackagesWithoutTestsAndExemptions(t *testing.T) {
	root := t.TempDir()
	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("internal/tested/a.go", "package tested\n")
	writeFile("internal/tested/a_test.go", "package tested\n")
	writeFile("internal/untested/b.go", "package untested\n")
	writeFile("internal/exempt/c.go", "package exempt\n")
	writeFile("internal/tested/testdata/fixture.go", "package fixture\n")
	writeFile("internal/.hidden/h.go", "package hidden\n")
	writeFile("tools/ignored/main.go", "package main\n")

	untested, err := InternalPackagesWithoutTests(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(untested) != 2 || untested[0] != "./internal/exempt" || untested[1] != "./internal/untested" {
		t.Fatalf("InternalPackagesWithoutTests = %v, want [./internal/exempt ./internal/untested]", untested)
	}

	exemptions := map[string]string{
		"./internal/exempt": "documented reason",
		"./internal/tested": "now has tests",
		"./internal/gone":   "deleted package",
	}
	missing := MissingInternalTests(untested, exemptions)
	if len(missing) != 1 || missing[0] != "./internal/untested" {
		t.Fatalf("MissingInternalTests = %v, want [./internal/untested]", missing)
	}
	stale := StaleInternalTestExemptions(untested, exemptions)
	if len(stale) != 2 || !strings.Contains(stale[0], "./internal/gone") || !strings.Contains(stale[1], "./internal/tested") {
		t.Fatalf("StaleInternalTestExemptions = %v, want ./internal/gone and ./internal/tested", stale)
	}
}

func TestCoveredPatternsParsesBlockAndInlineRuns(t *testing.T) {
	workflow := `
jobs:
  a:
    steps:
      - uses: actions/checkout@0000000000000000000000000000000000000000
      - name: unit
        run: |
          set -euo pipefail
          # a comment mentioning go test ./should/not/count is still a comment
          go test -race -count=1 \
            ./internal/one \
            ./internal/tree/... \
            ./internal/two
      - name: wd
        working-directory: third_party/mygo
        run: go test -tags release .
      - name: inline
        run: go test -count=1 ./internal/three && echo ./not-a-pkg
      - name: subset
        run: go test -count=1 -run TestOnlyOne ./internal/partial
      - name: subset-eq
        run: go test -run=TestOnlyOne ./internal/partial2
`
	pats := CoveredPatterns([]byte(workflow))
	want := []string{
		"./internal/one",
		"./internal/tree/...",
		"./internal/two",
		"./third_party/mygo",
		"./internal/three",
	}
	for _, w := range want {
		if !pats[w] {
			t.Errorf("missing pattern %s (got %v)", w, pats)
		}
	}
	for _, bad := range []string{"./should/not/count", "./not-a-pkg", "./internal/partial", "./internal/partial2"} {
		if pats[bad] {
			t.Errorf("unexpected pattern %s leaked into %v", bad, pats)
		}
	}
}

func TestCoveredPatternsHonorsYAMLKeyOrderAndDefaults(t *testing.T) {
	t.Run("working-directory after run", func(t *testing.T) {
		wf := `
jobs:
  gate:
    runs-on: windows-latest
    steps:
      - name: Test the MyGo fork
        run: go test ./...
        working-directory: third_party/mygo
`
		pats := CoveredPatterns([]byte(wf))
		if !pats["./third_party/mygo/..."] {
			t.Fatalf("expected ./third_party/mygo/..., got %v", pats)
		}
		if pats["./..."] || len(MissingCoverage([]string{"./internal/state"}, pats, nil)) == 0 {
			t.Fatalf("mygo working-directory leaked root coverage: %v", pats)
		}
	})

	t.Run("job defaults working-directory", func(t *testing.T) {
		wf := `
jobs:
  gate:
    defaults:
      run:
        working-directory: third_party/mygo
    steps:
      - run: go test ./...
`
		pats := CoveredPatterns([]byte(wf))
		if !pats["./third_party/mygo/..."] || len(MissingCoverage([]string{"./internal/state"}, pats, nil)) == 0 {
			t.Fatalf("job defaults working-directory leaked root coverage: %v", pats)
		}
	})

	t.Run("workflow defaults with step override", func(t *testing.T) {
		wf := `
defaults:
  run:
    working-directory: third_party/mygo
jobs:
  gate:
    steps:
      - run: go test .
      - run: go test ./internal/ok
        working-directory: .
`
		pats := CoveredPatterns([]byte(wf))
		if !pats["./third_party/mygo"] || !pats["./internal/ok"] || pats["./"] {
			t.Fatalf("unexpected patterns from workflow defaults: %v", pats)
		}
	})
}

func TestCoveredPatternsRejectsNonExecutingAndFilteredCommands(t *testing.T) {
	cases := []struct {
		name string
		wf   string
	}{
		{
			name: "compile only -c verbatim voice-native-build",
			wf: `
jobs:
  voice:
    steps:
      - run: |
          GOARCH="$arch" go test -c -mod=readonly -o "$RUNNER_TEMP/voicecapture-$arch.test" ./internal/desktop/voicecapture
`,
		},
		{
			name: "compile only -c with -o",
			wf: `
jobs:
  a:
    steps:
      - run: go test -c -o /dev/null ./internal/state
`,
		},
		{
			name: "dry run -n",
			wf: `
jobs:
  a:
    steps:
      - run: go test -n ./internal/state
`,
		},
		{
			name: "list only space arg",
			wf: `
jobs:
  a:
    steps:
      - run: go test -list . ./internal/state
`,
		},
		{
			name: "list only equals",
			wf: `
jobs:
  a:
    steps:
      - run: go test -list=.* ./internal/state
`,
		},
		{
			name: "broad skip dot",
			wf: `
jobs:
  a:
    steps:
      - run: go test -skip . ./internal/state
`,
		},
		{
			name: "broad skip star",
			wf: `
jobs:
  a:
    steps:
      - run: go test -skip=.* ./internal/state
`,
		},
		{
			name: "broad skip anchored star",
			wf: `
jobs:
  a:
    steps:
      - run: go test -skip '^.*$' ./internal/state
`,
		},
		{
			name: "broad skip Test prefix",
			wf: `
jobs:
  a:
    steps:
      - run: go test -skip '^Test' ./internal/state
`,
		},
		{
			name: "invalid skip regex",
			wf: `
jobs:
  a:
    steps:
      - run: go test -skip='[' ./internal/state
`,
		},
		{
			name: "step if false",
			wf: `
jobs:
  a:
    steps:
      - if: false
        run: go test ./internal/state
`,
		},
		{
			name: "step if expression false",
			wf: `
jobs:
  a:
    steps:
      - if: ${{ false }}
        run: go test ./internal/state
`,
		},
		{
			name: "job if false",
			wf: `
jobs:
  a:
    if: false
    steps:
      - run: go test ./internal/state
`,
		},
		{
			name: "job if expression false",
			wf: `
jobs:
  a:
    if: ${{ false }}
    steps:
      - run: go test ./internal/state
`,
		},
		{
			name: "command substitution filter",
			wf: `
jobs:
  a:
    steps:
      - run: go test $(go list ./... | grep -v internal/state)
`,
		},
		{
			name: "backtick command substitution",
			wf:   "jobs:\n  a:\n    steps:\n      - run: go test `go list ./internal/state`\n",
		},
		{
			name: "echo mentioning go test",
			wf: `
jobs:
  a:
    steps:
      - run: echo go test ./internal/state
`,
		},
		{
			name: "boolean flag-only no package leaked from other args",
			wf: `
jobs:
  a:
    steps:
      - run: go test -o ./internal/state ./internal/other
`,
		},
		{
			name: "F1 -C escape rejected",
			wf: `
jobs:
  a:
    steps:
      - run: go test -C ../outside ./...
`,
		},
		{
			name: "F4 inline GOFLAGS",
			wf: `
jobs:
  a:
    steps:
      - run: GOFLAGS=-run=^$ go test ./internal/state
`,
		},
		{
			name: "F4 step env GOFLAGS",
			wf: `
jobs:
  a:
    steps:
      - env:
          GOFLAGS: -run=^$
        run: go test ./internal/state
`,
		},
		{
			name: "F4 job env GOFLAGS",
			wf: `
jobs:
  a:
    env:
      GOFLAGS: -run=^$
    steps:
      - run: go test ./internal/state
`,
		},
		{
			name: "F4 export GOFLAGS",
			wf: `
jobs:
  a:
    steps:
      - run: |
          export GOFLAGS=-run=^$
          go test ./internal/state
`,
		},
		{
			name: "F5 -exec rejected",
			wf: `
jobs:
  a:
    steps:
      - run: go test -exec 'cmd /c rem' ./internal/state
`,
		},
		{
			name: "F6 -count=0 rejected",
			wf: `
jobs:
  a:
    steps:
      - run: go test -count=0 ./internal/state
`,
		},
		{
			name: "F7 -skip slash skips all subtests",
			wf: `
jobs:
  a:
    steps:
      - run: go test -skip / ./internal/state
`,
		},
		{
			name: "F7 -skip subtest wildcard",
			wf: `
jobs:
  a:
    steps:
      - run: go test -skip '^TestFoo/.*' ./internal/state
`,
		},
		{
			name: "F8 if false then inline",
			wf: `
jobs:
  a:
    steps:
      - run: if false; then go test ./internal/state; fi
`,
		},
		{
			name: "F8 negated go test",
			wf: `
jobs:
  a:
    steps:
      - run: '! go test ./internal/state'
`,
		},
		{
			name: "F8 heredoc body",
			wf: `
jobs:
  a:
    steps:
      - run: |
          cat > never.sh <<'EOF'
          go test ./internal/state
          EOF
`,
		},
		{
			name: "F9 if !true",
			wf: `
jobs:
  a:
    steps:
      - if: ${{ !true }}
        run: go test ./internal/state
`,
		},
		{
			name: "F9 swallowed failure with || true",
			wf: `
jobs:
  a:
    steps:
      - run: go test ./internal/state || true
`,
		},
		{
			name: "F9 step continue-on-error",
			wf: `
jobs:
  a:
    steps:
      - continue-on-error: true
        run: go test ./internal/state
`,
		},
		{
			name: "F9 job continue-on-error",
			wf: `
jobs:
  a:
    continue-on-error: true
    steps:
      - run: go test ./internal/state
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pats := CoveredPatterns([]byte(tc.wf))
			for _, forbidden := range []string{"./internal/state", "./internal/desktop/voicecapture", "./"} {
				if pats[forbidden] || len(MissingCoverage([]string{forbidden}, pats, nil)) == 0 {
					if forbidden == "./" && len(pats) == 0 {
						continue
					}
					if pats[forbidden] {
						t.Fatalf("bypass leaked %s in patterns %v", forbidden, pats)
					}
				}
			}
			if len(MissingCoverage([]string{"./internal/state", "./internal/desktop/voicecapture"}, pats, nil)) != 2 {
				t.Fatalf("expected neither state nor voicecapture covered, got %v", pats)
			}
		})
	}
}

func TestCoveredPatternsHandlesArgsBoundaryFlagsSeparatorsAndBadYAML(t *testing.T) {
	t.Run("targeted skip and active condition remain covered", func(t *testing.T) {
		wf := `
jobs:
  a:
    if: ${{ !cancelled() }}
    steps:
      - if: ${{ !cancelled() && steps.go.outcome == 'success' }}
        run: go test -count=1 -skip '^TestSpecificFlakyCase$' ./internal/ui/settings
      - run: go test -skip '^TestFoo/specific_sub$' ./internal/ui/other
`
		pats := CoveredPatterns([]byte(wf))
		if !pats["./internal/ui/settings"] || !pats["./internal/ui/other"] || len(pats) != 2 {
			t.Fatalf("got %v, want ./internal/ui/settings and ./internal/ui/other", pats)
		}
	})

	t.Run("F1 -C resolves packages relative to subdir without leaking root", func(t *testing.T) {
		wf := `
jobs:
  a:
    steps:
      - run: go test -C third_party/mygo ./...
`
		pats := CoveredPatterns([]byte(wf))
		if !pats["./third_party/mygo/..."] || len(MissingCoverage([]string{"./internal/state"}, pats, nil)) == 0 {
			t.Fatalf("expected only ./third_party/mygo/..., got %v", pats)
		}
	})

	t.Run("F2 packages after -- are test binary args not packages", func(t *testing.T) {
		wf := `
jobs:
  a:
    steps:
      - run: go test ./internal/paths -- ./internal/state
`
		pats := CoveredPatterns([]byte(wf))
		if !pats["./internal/paths"] || pats["./internal/state"] || len(pats) != 1 {
			t.Fatalf("got %v, want only ./internal/paths", pats)
		}
	})

	t.Run("F3 packages after trailing flag are test binary args not packages", func(t *testing.T) {
		wf := `
jobs:
  a:
    steps:
      - run: go test ./internal/paths -count=1 ./internal/state
`
		pats := CoveredPatterns([]byte(wf))
		if !pats["./internal/paths"] || pats["./internal/state"] || len(pats) != 1 {
			t.Fatalf("got %v, want only ./internal/paths", pats)
		}
	})

	t.Run("F4 empty GOFLAGS override remains covered", func(t *testing.T) {
		wf := `
jobs:
  a:
    env:
      GOFLAGS: -run=^$
    steps:
      - env:
          GOFLAGS: ""
        run: go test ./internal/paths
`
		pats := CoveredPatterns([]byte(wf))
		if !pats["./internal/paths"] || len(pats) != 1 {
			t.Fatalf("got %v, want only ./internal/paths", pats)
		}
	})

	t.Run("args after -args do not count as packages", func(t *testing.T) {
		wf := `
jobs:
  a:
    steps:
      - run: go test ./internal/paths -args ./internal/state
`
		pats := CoveredPatterns([]byte(wf))
		if !pats["./internal/paths"] || pats["./internal/state"] || len(pats) != 1 {
			t.Fatalf("got %v, want only ./internal/paths", pats)
		}
	})

	t.Run("flag value starting with dot does not leak as package", func(t *testing.T) {
		wf := `
jobs:
  a:
    steps:
      - run: go test -o ./internal/fakeout -coverprofile ./cover.out ./internal/paths
`
		pats := CoveredPatterns([]byte(wf))
		if !pats["./internal/paths"] || pats["./internal/fakeout"] || pats["./cover.out"] || len(pats) != 1 {
			t.Fatalf("got %v, want only ./internal/paths", pats)
		}
	})

	t.Run("semicolon separates run subset from full test command", func(t *testing.T) {
		wf := `
jobs:
  a:
    steps:
      - run: go test -run X ./internal/paths; go test ./internal/state
`
		pats := CoveredPatterns([]byte(wf))
		if pats["./internal/paths"] || !pats["./internal/state"] || len(pats) != 1 {
			t.Fatalf("got %v, want only ./internal/state", pats)
		}
	})

	t.Run("malformed YAML returns error and CoveredPatterns fails closed", func(t *testing.T) {
		bad := []byte("jobs:\n  a:\n    steps: [unclosed\n")
		if _, err := ParseCoveredPatterns(bad); err == nil {
			t.Fatal("expected ParseCoveredPatterns error on malformed YAML")
		}
		if pats := CoveredPatterns(bad); len(pats) != 0 {
			t.Fatalf("expected empty patterns on malformed YAML, got %v", pats)
		}
	})
}

func TestCoversExpandsWildcardAndExact(t *testing.T) {
	cases := []struct {
		pattern, pkg string
		want         bool
	}{
		{"./internal/store/...", "./internal/store/session", true},
		{"./internal/store/...", "./internal/store/internal/storefs", true},
		{"./internal/store/...", "./internal/storex", false},
		{"./internal/store/...", "./internal/store", true},
		{"./internal/ui/chat", "./internal/ui/chat", true},
		{"./internal/ui/chat", "./internal/ui/chat/extra", false},
		{"./...", "./anything/at/all", true},
	}
	for _, tc := range cases {
		if got := Covers(tc.pattern, tc.pkg); got != tc.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", tc.pattern, tc.pkg, got, tc.want)
		}
	}
}

func TestMissingAndStaleExemptions(t *testing.T) {
	pkgs := []string{"./a", "./b", "./c", "./d"}
	patterns := map[string]bool{"./a": true, "./c": true}
	exemptions := map[string]string{
		"./b": "needs a real display",
		"./c": "covered but still listed",
		"./e": "no longer exists",
	}
	if missing := MissingCoverage(pkgs, patterns, exemptions); len(missing) != 1 || missing[0] != "./d" {
		t.Fatalf("MissingCoverage = %v, want [./d]", missing)
	}
	stale := StaleExemptions(pkgs, patterns, exemptions)
	if len(stale) != 2 {
		t.Fatalf("StaleExemptions = %v, want 2 entries", stale)
	}
	if !strings.Contains(stale[0], "./c") || !strings.Contains(stale[1], "./e") {
		t.Fatalf("unexpected stale entries: %v", stale)
	}
}

func TestTestPackagesFindsAndSkips(t *testing.T) {
	root := t.TempDir()
	mk := func(rel string) {
		t.Helper()
		dir := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "x_test.go"), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("internal/one")
	mk("deep/nested/two")
	mk("third_party/lib")
	mk("tmp/scratch")
	mk("node_modules/dep")
	mk(".toolchain/x")
	mk(".git/hooks")
	mk("internal/one/testdata") // testdata is not a package dir
	got, err := TestPackages(root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"./internal/one": true, "./deep/nested/two": true}
	if len(got) != len(want) {
		t.Fatalf("TestPackages = %v, want keys of %v", got, want)
	}
	for _, p := range got {
		if !want[p] {
			t.Fatalf("unexpected package %s in %v", p, got)
		}
	}
}

// TestAllMjsTestFilesCoveredByCI extends the structural guard to the Node
// script tests: every *.test.mjs in the repository must run in
// main-quality.yml or carry an explicit reason in MjsUncoveredExemptions.
func TestAllMjsTestFilesCoveredByCI(t *testing.T) {
	root := filepath.Join("..", "..")
	files, err := MjsTestFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("scanner found no .test.mjs files; the repository root resolution is broken")
	}
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "main-quality.yml"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := ParseCoveredMjsFiles(raw); err != nil {
		t.Fatalf("ParseCoveredMjsFiles(main-quality.yml): %v", err)
	}

	var b strings.Builder
	if missing := MissingMjsCoverage(files, raw, MjsUncoveredExemptions); len(missing) > 0 {
		b.WriteString(".test.mjs files not exercised by main-quality.yml:\n")
		for _, f := range missing {
			b.WriteString("  " + f + "\n")
		}
		b.WriteString("wire each file into the offline fixtures job, or record why it cannot run on a hosted runner in internal/cicoverage MjsUncoveredExemptions\n")
	}
	if stale := StaleMjsExemptions(files, raw, MjsUncoveredExemptions); len(stale) > 0 {
		b.WriteString("stale MjsUncoveredExemptions entries:\n")
		for _, s := range stale {
			b.WriteString("  " + s + "\n")
		}
	}
	missingWin, err := MissingWindowsMjsRunner(root, files, raw, MjsUncoveredExemptions)
	if err != nil {
		t.Fatalf("MissingWindowsMjsRunner(main-quality.yml): %v", err)
	}
	if len(missingWin) > 0 {
		b.WriteString(".test.mjs files with process.platform !== 'win32' skip guards not run on a Windows runner in main-quality.yml:\n")
		for _, f := range missingWin {
			b.WriteString("  " + f + "\n")
		}
	}
	if b.Len() > 0 {
		t.Fatal(b.String())
	}
}

func TestTestPackagesIncludesLocalGoModReplaces(t *testing.T) {
	root := t.TempDir()
	goMod := `module example.com/app

go 1.25.0

replace example.com/fork => ./third_party/fork

replace (
	example.com/other => ./third_party/other // inline comment
	example.com/remote => github.com/example/remote v1.0.0
	example.com/escape => ../outside
)
`
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	mk := func(rel string) {
		t.Helper()
		dir := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "x_test.go"), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("internal/core")
	mk("third_party/fork")
	mk("third_party/fork/ui")
	mk("third_party/fork/ui/testdata") // Go testdata still excluded
	mk("third_party/other/sub")
	mk("third_party/unreplaced/pkg") // unrelated third_party stays excluded

	got, err := TestPackages(root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"./internal/core":         true,
		"./third_party/fork":      true,
		"./third_party/fork/ui":   true,
		"./third_party/other/sub": true,
	}
	if len(got) != len(want) {
		t.Fatalf("TestPackages = %v, want keys of %v", got, want)
	}
	for _, p := range got {
		if !want[p] {
			t.Fatalf("unexpected package %s in %v", p, got)
		}
	}
}

func TestParseCoveredMjsFilesAndCoverage(t *testing.T) {
	wf := []byte(`
jobs:
  linux:
    runs-on: ubuntu-latest
    steps:
      - run: |
          # node --test scripts/commented.test.mjs
          echo node --test scripts/echoed.test.mjs
          node scripts/not-a-test-runner.test.mjs
          node --test scripts/active.test.mjs scripts/shared.test.mjs
          node --test --test-name-pattern foo scripts/filtered.test.mjs
          node --test scripts/swallowed.test.mjs || true
      - if: false
        run: node --test scripts/disabled-step.test.mjs
      - continue-on-error: true
        run: node --test scripts/continue-err.test.mjs
      - working-directory: scripts
        run: node --test in-workdir.test.mjs
  win:
    runs-on: windows-latest
    steps:
      - shell: pwsh
        run: |
          $ErrorActionPreference = 'Stop'
          node --test scripts/win-only.test.mjs scripts/shared.test.mjs
          if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
  disabled-job:
    if: ${{ false }}
    runs-on: windows-latest
    steps:
      - run: node --test scripts/disabled-job.test.mjs
`)
	covered, err := ParseCoveredMjsFiles(wf)
	if err != nil {
		t.Fatalf("ParseCoveredMjsFiles: %v", err)
	}
	wantCovered := []string{
		"scripts/active.test.mjs",
		"scripts/shared.test.mjs",
		"scripts/in-workdir.test.mjs",
		"scripts/win-only.test.mjs",
	}
	for _, f := range wantCovered {
		if _, ok := covered[f]; !ok {
			t.Errorf("expected %s to be covered, got %v", f, covered)
		}
	}
	if !covered["scripts/shared.test.mjs"]["ubuntu-latest"] || !covered["scripts/shared.test.mjs"]["windows-latest"] {
		t.Errorf("expected scripts/shared.test.mjs on both runners, got %v", covered["scripts/shared.test.mjs"])
	}
	for _, bad := range []string{
		"scripts/commented.test.mjs",
		"scripts/echoed.test.mjs",
		"scripts/not-a-test-runner.test.mjs",
		"scripts/filtered.test.mjs",
		"scripts/swallowed.test.mjs",
		"scripts/disabled-step.test.mjs",
		"scripts/continue-err.test.mjs",
		"scripts/disabled-job.test.mjs",
	} {
		if _, ok := covered[bad]; ok {
			t.Errorf("unexpected file %s leaked into covered set %v", bad, covered)
		}
	}

	files := []string{"scripts/active.test.mjs", "scripts/commented.test.mjs", "scripts/exempt.test.mjs"}
	exemptions := map[string]string{
		"scripts/exempt.test.mjs":  "requires local fixture",
		"scripts/active.test.mjs":  "now wired",
		"scripts/deleted.test.mjs": "removed",
	}
	if missing := MissingMjsCoverage(files, wf, exemptions); len(missing) != 1 || missing[0] != "scripts/commented.test.mjs" {
		t.Fatalf("MissingMjsCoverage = %v, want [scripts/commented.test.mjs]", missing)
	}
	stale := StaleMjsExemptions(files, wf, exemptions)
	if len(stale) != 2 || stale[0] != "scripts/active.test.mjs" || stale[1] != "scripts/deleted.test.mjs" {
		t.Fatalf("StaleMjsExemptions = %v, want [scripts/active.test.mjs scripts/deleted.test.mjs]", stale)
	}
}

func TestRequiresWindowsRunnerAndMissingWindowsMjsRunner(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("scripts/win-opt.test.mjs", `test('win', { skip: process.platform !== 'win32' }, () => {});`)
	write("scripts/win-ctx.test.mjs", `test('win', (t) => { if (process.platform !== "win32") t.skip('windows only'); });`)
	write("scripts/cross.test.mjs", `test('cross', () => { const mode = process.platform === 'win32' ? 'junction' : 'dir'; });`)
	write("scripts/comment-only.test.mjs", `// { skip: process.platform !== 'win32' }\ntest('ok', () => {});`)

	wf := []byte(`
jobs:
  linux:
    runs-on: ubuntu-latest
    steps:
      - run: node --test scripts/win-opt.test.mjs scripts/cross.test.mjs scripts/comment-only.test.mjs
  win:
    runs-on: windows-latest
    steps:
      - run: node --test scripts/win-ctx.test.mjs
`)
	files := []string{
		"scripts/win-opt.test.mjs",
		"scripts/win-ctx.test.mjs",
		"scripts/cross.test.mjs",
		"scripts/comment-only.test.mjs",
	}
	missing, err := MissingWindowsMjsRunner(root, files, wf, nil)
	if err != nil {
		t.Fatalf("MissingWindowsMjsRunner: %v", err)
	}
	if len(missing) != 1 || missing[0] != "scripts/win-opt.test.mjs" {
		t.Fatalf("MissingWindowsMjsRunner = %v, want [scripts/win-opt.test.mjs]", missing)
	}
}

func TestStaleSkipPatterns(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/pkg/a_test.go", `package pkg
import "testing"
func TestExistingCase(t *testing.T) {}
func TestWithSubtests(t *testing.T) {}
`)

	validWF := []byte(`
jobs:
  a:
    steps:
      - run: go test -skip '^TestExistingCase$' ./internal/pkg
      - run: go test -skip '^TestWithSubtests/sub_case$' ./internal/...
`)
	stale, err := StaleSkipPatterns(root, validWF)
	if err != nil {
		t.Fatalf("StaleSkipPatterns(valid): %v", err)
	}
	if len(stale) != 0 {
		t.Fatalf("expected no stale skip patterns, got %v", stale)
	}

	staleWF := []byte(`
jobs:
  a:
    steps:
      - run: go test -skip '^TestDeletedCase$' ./internal/pkg
`)
	stale, err = StaleSkipPatterns(root, staleWF)
	if err != nil {
		t.Fatalf("StaleSkipPatterns(stale): %v", err)
	}
	if len(stale) != 1 || !strings.Contains(stale[0], "TestDeletedCase") {
		t.Fatalf("StaleSkipPatterns = %v, want stale entry for TestDeletedCase", stale)
	}
}

func TestMjsTestFilesIncludesTestdata(t *testing.T) {
	root := t.TempDir()
	write := func(rel string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("test('ok', () => {});\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("scripts/a.test.mjs")
	write("internal/desktop/pet/testdata/b.test.mjs")
	write("third_party/x/c.test.mjs")
	write("runtime-rc4/d.test.mjs")
	write("node_modules/e.test.mjs")

	got, err := MjsTestFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "internal/desktop/pet/testdata/b.test.mjs" || got[1] != "scripts/a.test.mjs" {
		t.Fatalf("MjsTestFiles = %v, want [internal/desktop/pet/testdata/b.test.mjs scripts/a.test.mjs]", got)
	}
}

// TestDarwinVetAndMacOSPackagesCoveredByCI guards two macOS CI contracts in
// .github/workflows/main-quality.yml:
//  1. `go vet ./...` runs for darwin/amd64, darwin/arm64, and on a macOS runner.
//  2. Every package containing *_darwin.go files is exercised by a full-package
//     `go test` command on a macOS runner, unless explicitly exempted in
//     DarwinUncoveredExemptions.
func TestDarwinVetAndMacOSPackagesCoveredByCI(t *testing.T) {
	root := filepath.Join("..", "..")
	darwinPkgs, err := DarwinPackages(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(darwinPkgs) == 0 {
		t.Fatal("scanner found no *_darwin.go packages; the repository root resolution is broken")
	}
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "main-quality.yml"))
	if err != nil {
		t.Fatal(err)
	}

	vetTargets, err := ParseDarwinVetTargets(raw)
	if err != nil {
		t.Fatalf("ParseDarwinVetTargets(main-quality.yml): %v", err)
	}
	macPatterns, err := ParseMacOSCoveredPatterns(raw)
	if err != nil {
		t.Fatalf("ParseMacOSCoveredPatterns(main-quality.yml): %v", err)
	}

	var b strings.Builder
	for _, want := range []string{
		"darwin/amd64",
		"darwin/arm64",
		"macos-runner",
		"darwin/amd64+cgo",
		"darwin/amd64+release",
		"darwin/arm64+release",
		"macos-runner+release",
		"darwin/amd64+cgo+release",
	} {
		if !vetTargets[want] {
			b.WriteString("missing darwin `go vet ./...` coverage in main-quality.yml for target: " + want + "\n")
		}
	}
	if missing := MissingCoverage(darwinPkgs, macPatterns, DarwinUncoveredExemptions); len(missing) > 0 {
		b.WriteString("darwin-bearing packages not exercised on macos-latest by main-quality.yml:\n")
		for _, p := range missing {
			b.WriteString("  " + p + "\n")
		}
		b.WriteString("wire each package into the macos-native-packages job, or record why it cannot run on a hosted macOS runner in internal/cicoverage DarwinUncoveredExemptions\n")
	}
	if stale := StaleExemptions(darwinPkgs, macPatterns, DarwinUncoveredExemptions); len(stale) > 0 {
		b.WriteString("stale DarwinUncoveredExemptions entries:\n")
		for _, s := range stale {
			b.WriteString("  " + s + "\n")
		}
	}
	if b.Len() > 0 {
		t.Fatal(b.String())
	}
}

func TestDarwinPackagesFindsAndSkips(t *testing.T) {
	root := t.TempDir()
	mk := func(rel, file string) {
		t.Helper()
		dir := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("internal/macone", "impl_darwin.go")
	mk("internal/mactwo", "other.go")
	mk("internal/mactwo", "test_darwin_test.go")
	mk("third_party/maclib", "lib_darwin.go")
	mk("tmp/scratch", "scratch_darwin.go")

	got, err := DarwinPackages(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "./internal/macone" {
		t.Fatalf("DarwinPackages = %v, want [./internal/macone]", got)
	}
}

func TestDarwinPackagesIncludesLocalGoModReplaces(t *testing.T) {
	root := t.TempDir()
	goMod := `module example.com/app

go 1.25.0

replace example.com/fork => ./third_party/fork
`
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	mk := func(rel, file string) {
		t.Helper()
		dir := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("internal/macone", "impl_darwin.go")
	mk("third_party/fork", "backend_darwin.go")
	mk("third_party/fork/ui", "gpu_darwin.go")
	mk("third_party/fork/ui/testdata", "fixture_darwin.go")
	mk("third_party/unreplaced/pkg", "skip_darwin.go")

	got, err := DarwinPackages(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"./internal/macone", "./third_party/fork", "./third_party/fork/ui"}
	if len(got) != len(want) {
		t.Fatalf("DarwinPackages = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("DarwinPackages[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
}

func TestMacOSCoveredPatternsOnlyCountsMacOSJobs(t *testing.T) {
	wf := `
jobs:
  linux-job:
    runs-on: ubuntu-latest
    steps:
      - run: go test ./internal/credentials
  win-job:
    runs-on: windows-latest
    steps:
      - run: go test ./internal/desktop/previewprocess
  mac-job:
    runs-on: macos-latest
    steps:
      - run: go test -count=1 ./internal/desktop/voicecapture
      - run: go test -count=1 -skip '^TestWinOnly$' ./internal/desktop/update
  disabled-mac-job:
    runs-on: macos-latest
    if: false
    steps:
      - run: go test ./internal/ui/frame
`
	pats := MacOSCoveredPatterns([]byte(wf))
	if !pats["./internal/desktop/voicecapture"] || !pats["./internal/desktop/update"] || len(pats) != 2 {
		t.Fatalf("MacOSCoveredPatterns = %v, want only voicecapture and update", pats)
	}
}

func TestParseDarwinVetTargets(t *testing.T) {
	t.Run("matrix and macos runner vet", func(t *testing.T) {
		wf := `
jobs:
  cross-build:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        include:
          - goos: windows
            goarch: amd64
          - goos: darwin
            goarch: amd64
          - goos: darwin
            goarch: arm64
    steps:
      - name: Vet target
        env:
          CGO_ENABLED: "0"
          GOOS: ${{ matrix.goos }}
          GOARCH: ${{ matrix.goarch }}
        run: |
          go vet ./...
          go vet -tags release ./...
  mac:
    runs-on: macos-latest
    steps:
      - run: |
          go vet ./...
          go vet -tags=release ./...
      - env:
          GOARCH: amd64
          CGO_ENABLED: "1"
        run: |
          go vet ./...
          go vet -tags release ./...
`
		got, err := ParseDarwinVetTargets([]byte(wf))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"darwin/amd64",
			"darwin/arm64",
			"macos-runner",
			"darwin/amd64+cgo",
			"darwin/amd64+release",
			"darwin/arm64+release",
			"macos-runner+release",
			"darwin/amd64+cgo+release",
		} {
			if !got[want] {
				t.Fatalf("missing %s in %v", want, got)
			}
		}
		if got["darwin/arm64+cgo"] {
			t.Fatalf("CGO_ENABLED=0 matrix arm64 must not count as +cgo: %v", got)
		}
	})

	t.Run("rejects disabled, swallowed, dry-run, and non-darwin vet", func(t *testing.T) {
		wf := `
jobs:
  linux-only:
    runs-on: ubuntu-latest
    steps:
      - run: go vet ./...
  swallowed:
    runs-on: macos-latest
    steps:
      - run: go vet ./... || true
  dry-run:
    runs-on: macos-latest
    steps:
      - run: go vet -n ./...
  continue-err:
    runs-on: macos-latest
    continue-on-error: true
    steps:
      - run: go vet ./...
  disabled-step:
    runs-on: macos-latest
    steps:
      - if: false
        run: go vet ./...
  non-root-wd:
    runs-on: macos-latest
    steps:
      - working-directory: third_party/mygo
        run: go vet ./...
`
		got, err := ParseDarwinVetTargets([]byte(wf))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("expected no darwin vet targets, got %v", got)
		}
	})
}

func TestParseRaceCoveredPatterns(t *testing.T) {
	wf := `
jobs:
  race-job:
    runs-on: ubuntu-latest
    steps:
      - run: |
          go test -race -count=1 ./internal/a ./internal/b/...
          go test --race ./internal/c
          go test -race=true ./internal/d
          go test -race=1 ./internal/e
          go test -race -skip '^TestWinOnly$' ./internal/f
          go test -count=1 ./internal/no-race
          go test -race=false ./internal/race-false
          go test -race=0 ./internal/race-zero
          go test -race=invalid ./internal/race-invalid
          go test -race -run TestOnlyOne ./internal/subset
          go test -race -skip '.*' ./internal/broad-skip
      - if: false
        run: go test -race ./internal/disabled-step
  disabled-job:
    runs-on: ubuntu-latest
    if: false
    steps:
      - run: go test -race ./internal/disabled-job
`
	got, err := ParseRaceCoveredPatterns([]byte(wf))
	if err != nil {
		t.Fatalf("ParseRaceCoveredPatterns: %v", err)
	}
	for _, want := range []string{
		"./internal/a",
		"./internal/b/...",
		"./internal/c",
		"./internal/d",
		"./internal/e",
		"./internal/f",
	} {
		if !got[want] {
			t.Errorf("missing expected race-covered pattern %s in %v", want, got)
		}
	}
	for _, bad := range []string{
		"./internal/no-race",
		"./internal/race-false",
		"./internal/race-zero",
		"./internal/race-invalid",
		"./internal/subset",
		"./internal/broad-skip",
		"./internal/disabled-step",
		"./internal/disabled-job",
	} {
		if got[bad] {
			t.Errorf("unexpected pattern %s leaked into race-covered set %v", bad, got)
		}
	}

	pkgs := []string{"./internal/a", "./internal/b/sub", "./internal/no-race", "./internal/exempt"}
	exemptions := map[string]string{
		"./internal/exempt": "documented reason",
		"./internal/a":      "now race-covered",
		"./internal/gone":   "deleted package",
	}
	missing := MissingRaceCoverage(pkgs, got, exemptions)
	if len(missing) != 1 || missing[0] != "./internal/no-race" {
		t.Fatalf("MissingRaceCoverage = %v, want [./internal/no-race]", missing)
	}
	stale := StaleRaceExemptions(pkgs, got, exemptions)
	if len(stale) != 2 || !strings.Contains(stale[0], "./internal/a") || !strings.Contains(stale[1], "./internal/gone") {
		t.Fatalf("StaleRaceExemptions = %v, want ./internal/a and ./internal/gone", stale)
	}
}
