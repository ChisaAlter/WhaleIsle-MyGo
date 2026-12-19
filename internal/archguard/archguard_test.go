package archguard

import (
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"whaleisle/internal/product"
)

var (
	updateUIImports          = flag.Bool("update-ui-imports", false, "rewrite testdata/ui_import_baseline.txt with current file-level edges")
	updateAppImports         = flag.Bool("update-app-imports", false, "rewrite testdata/app_import_baseline.txt with current file-level edges")
	updateDesktopUIImports   = flag.Bool("update-desktop-ui-imports", false, "rewrite testdata/desktop_ui_import_baseline.txt with current file-level edges")
	updateCoreDesktopImports = flag.Bool("update-core-desktop-imports", false, "rewrite testdata/core_desktop_import_baseline.txt with current file-level edges")
	updateManagedImports     = flag.Bool("update-managed-imports", false, "rewrite testdata/managed_import_baseline.txt with current file-level edges")
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("resolve repo root %s: %v", root, err)
	}
	return root
}

func TestRetiredPackagesNeverReturn(t *testing.T) {
	hits, err := CheckRetiredImports(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("retired subsystems must not return:\n  %s", strings.Join(hits, "\n  "))
	}
}

func TestLayerImportBoundaries(t *testing.T) {
	rep, err := CheckLayerImportsReport(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Hard) > 0 {
		lines := make([]string, len(rep.Hard))
		for i, v := range rep.Hard {
			lines[i] = v.String()
		}
		t.Fatalf("forbidden cross-layer imports:\n  %s", strings.Join(lines, "\n  "))
	}

	checkImportBaseline(
		t,
		rep.UIRatchet,
		filepath.Join("testdata", "ui_import_baseline.txt"),
		*updateUIImports,
		"-update-ui-imports",
		"new UI-to-platform coupling added (orchestrate in internal/app instead)",
		"UI-to-platform coupling shrank",
	)
	checkImportBaseline(
		t,
		rep.AppRatchet,
		filepath.Join("testdata", "app_import_baseline.txt"),
		*updateAppImports,
		"-update-app-imports",
		"new non-i18n app-to-UI coupling added (keep presentation types in internal/ui instead)",
		"app-to-UI coupling shrank",
	)
	checkImportBaseline(
		t,
		rep.DesktopRatchet,
		filepath.Join("testdata", "desktop_ui_import_baseline.txt"),
		*updateDesktopUIImports,
		"-update-desktop-ui-imports",
		"new desktop-to-UI reverse coupling added (keep views in internal/ui instead)",
		"desktop-to-UI reverse coupling shrank",
	)
	checkImportBaseline(
		t,
		rep.CoreDesktopRatchet,
		filepath.Join("testdata", "core_desktop_import_baseline.txt"),
		*updateCoreDesktopImports,
		"-update-core-desktop-imports",
		"new store/state/harness-to-desktop coupling added (invert dependency via narrow interface instead)",
		"store/state/harness-to-desktop coupling shrank",
	)
	checkImportBaseline(
		t,
		rep.ManagedRatchet,
		filepath.Join("testdata", "managed_import_baseline.txt"),
		*updateManagedImports,
		"-update-managed-imports",
		"new cross-layer coupling added in managed internal/* package",
		"managed internal/* cross-layer coupling shrank",
	)
}

func diffImportBaseline(violations []ImportViolation, baseSet map[string]bool) (grew, shrank []string) {
	edgeSet := map[string]bool{}
	for _, v := range violations {
		edgeSet[v.Key()] = true
	}
	edges := make([]string, 0, len(edgeSet))
	for k := range edgeSet {
		edges = append(edges, k)
	}
	sort.Strings(edges)

	for _, k := range edges {
		if !baseSet[k] {
			grew = append(grew, k)
		}
	}
	for k := range baseSet {
		if !edgeSet[k] {
			shrank = append(shrank, k)
		}
	}
	sort.Strings(shrank)
	return grew, shrank
}

func checkImportBaseline(t *testing.T, violations []ImportViolation, baselinePath string, update bool, updateFlag, growthLabel, shrinkLabel string) {
	t.Helper()
	edgeSet := map[string]bool{}
	for _, v := range violations {
		edgeSet[v.Key()] = true
	}
	edges := make([]string, 0, len(edgeSet))
	for k := range edgeSet {
		edges = append(edges, k)
	}
	sort.Strings(edges)

	if update {
		if err := os.MkdirAll(filepath.Dir(baselinePath), 0o755); err != nil {
			t.Fatal(err)
		}
		body := strings.Join(edges, "\n")
		if body != "" {
			body += "\n"
		}
		if err := os.WriteFile(baselinePath, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("updated %s with %d edges", baselinePath, len(edges))
		return
	}

	raw, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatalf("read %s: %v", baselinePath, err)
	}
	baseSet := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			baseSet[line] = true
		}
	}

	grew, shrank := diffImportBaseline(violations, baseSet)
	if len(grew) > 0 {
		t.Fatalf("%s:\n  %s", growthLabel, strings.Join(grew, "\n  "))
	}
	if len(shrank) > 0 {
		t.Fatalf("%s — lock the improvement with `go test ./internal/archguard -run TestLayerImportBoundaries %s`:\n  %s", shrinkLabel, updateFlag, strings.Join(shrank, "\n  "))
	}
}

func TestFileLevelImportRatchetRejectsNewFileInExistingPackage(t *testing.T) {
	tmp := t.TempDir()
	mustWrite := func(rel, body string) {
		t.Helper()
		p := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("internal/ui/settings/existing.go", "package settings\nimport _ \"whaleisle/internal/desktop/media\"\n")
	mustWrite("internal/ui/settings/new_leak.go", "package settings\nimport _ \"whaleisle/internal/desktop/media\"\n")

	_, uiRatchet, _, _, err := CheckLayerImports(tmp)
	if err != nil {
		t.Fatal(err)
	}
	base := map[string]bool{
		"internal/ui/settings/existing.go -> whaleisle/internal/desktop/media": true,
	}
	grew, shrank := diffImportBaseline(uiRatchet, base)
	if len(shrank) != 0 {
		t.Fatalf("unexpected shrank edges: %v", shrank)
	}
	want := "internal/ui/settings/new_leak.go -> whaleisle/internal/desktop/media"
	if len(grew) != 1 || grew[0] != want {
		t.Fatalf("got grew=%v, want [%q]", grew, want)
	}
}

func TestLayerRegistryRejectsUnregisteredDirectory(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "internal", "brandnewpkg", "pkg.go")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("package brandnewpkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := CheckLayerImportsReport(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Hard) != 1 {
		t.Fatalf("got hard=%v, want 1 unregistered-directory violation", rep.Hard)
	}
	if rep.Hard[0].File != "internal/brandnewpkg" || rep.Hard[0].ToPkg != "<unregistered-layer>" {
		t.Fatalf("unexpected violation: %+v", rep.Hard[0])
	}
}

func TestLayerRegistryInterceptsCoreDesktopAndManagedCrossLayerImports(t *testing.T) {
	tmp := t.TempDir()
	mustWrite := func(rel, body string) {
		t.Helper()
		p := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// store/state/harness -> internal/desktop must land in CoreDesktopRatchet.
	mustWrite("internal/store/sample/new.go", "package sample\nimport _ \"whaleisle/internal/desktop/media\"\n")
	mustWrite("internal/state/new.go", "package state\nimport _ \"whaleisle/internal/desktop/openui\"\n")
	mustWrite("internal/harness/new.go", "package harness\nimport _ \"whaleisle/internal/desktop/update\"\n")

	// infra packages (e.g. internal/config) importing ui or desktop must be hard violations.
	mustWrite("internal/config/bad_ui.go", "package config\nimport _ \"whaleisle/internal/ui/theme\"\n")
	mustWrite("internal/config/bad_desktop.go", "package config\nimport _ \"whaleisle/internal/desktop/wallpapers\"\n")

	// newly-managed domain packages importing desktop/ui/i18n/store/harness must land in ManagedRatchet
	// (including ui/i18n, which is NOT exempted for lower-layer packages).
	mustWrite("internal/openui/card/new_leak.go", "package card\nimport _ \"whaleisle/internal/desktop/media\"\n")
	mustWrite("internal/projectflow/new_i18n.go", "package projectflow\nimport _ \"whaleisle/internal/ui/i18n\"\n")
	mustWrite("internal/renderpolicy/new_store.go", "package renderpolicy\nimport _ \"whaleisle/internal/store/settings\"\n")

	rep, err := CheckLayerImportsReport(tmp)
	if err != nil {
		t.Fatal(err)
	}

	hardKeys := map[string]bool{}
	for _, v := range rep.Hard {
		hardKeys[v.Key()] = true
	}
	for _, want := range []string{
		"internal/config/bad_ui.go -> whaleisle/internal/ui/theme",
		"internal/config/bad_desktop.go -> whaleisle/internal/desktop/wallpapers",
	} {
		if !hardKeys[want] {
			t.Fatalf("missing expected hard violation %q; got %v", want, rep.Hard)
		}
	}

	grewCore, shrankCore := diffImportBaseline(rep.CoreDesktopRatchet, map[string]bool{})
	if len(shrankCore) != 0 {
		t.Fatalf("unexpected shrank core-desktop edges: %v", shrankCore)
	}
	wantCore := []string{
		"internal/harness/new.go -> whaleisle/internal/desktop/update",
		"internal/state/new.go -> whaleisle/internal/desktop/openui",
		"internal/store/sample/new.go -> whaleisle/internal/desktop/media",
	}
	if strings.Join(grewCore, "\n") != strings.Join(wantCore, "\n") {
		t.Fatalf("got core-desktop grew=%v, want %v", grewCore, wantCore)
	}

	grewManaged, shrankManaged := diffImportBaseline(rep.ManagedRatchet, map[string]bool{})
	if len(shrankManaged) != 0 {
		t.Fatalf("unexpected shrank managed edges: %v", shrankManaged)
	}
	wantManaged := []string{
		"internal/openui/card/new_leak.go -> whaleisle/internal/desktop/media",
		"internal/projectflow/new_i18n.go -> whaleisle/internal/ui/i18n",
		"internal/renderpolicy/new_store.go -> whaleisle/internal/store/settings",
	}
	if strings.Join(grewManaged, "\n") != strings.Join(wantManaged, "\n") {
		t.Fatalf("got managed grew=%v, want %v", grewManaged, wantManaged)
	}
}

func TestInstallIdentityConsistency(t *testing.T) {
	root := repoRoot(t)
	if product.AppID != "ai.deepseek.harness.gui.mygo" {
		t.Fatalf("product.AppID = %q, want ai.deepseek.harness.gui.mygo", product.AppID)
	}
	if product.InstallDir == "Deepseek-Harness-Desktop" || product.InstallDir != "WhaleIsle-MyGo" {
		t.Fatalf("product.InstallDir = %q, must stay isolated from Electron", product.InstallDir)
	}

	var mygoManifest struct {
		Identifier string `json:"identifier"`
	}
	rawManifest, err := os.ReadFile(filepath.Join(root, "mygo.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawManifest, &mygoManifest); err != nil {
		t.Fatal(err)
	}
	if mygoManifest.Identifier != product.AppID {
		t.Fatalf("mygo.json identifier = %q, want %q", mygoManifest.Identifier, product.AppID)
	}

	checks := []struct {
		rel     string
		comment string
		want    string
	}{
		{"scripts/nsis/whaleisle.nsi", ";", `!define APP_ID "` + product.AppID + `"`},
		{"scripts/nsis/whaleisle.nsi", ";", `InstallDir "$LOCALAPPDATA\Programs\` + product.InstallDir + `"`},
		{"scripts/macos-native-artifacts.mjs", "//", `export const macOSBundleIdentifier = '` + product.AppID + `';`},
	}
	for _, tc := range checks {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(tc.rel)))
		if err != nil {
			t.Fatalf("read %s: %v", tc.rel, err)
		}
		if !hasActiveDeclaration(string(data), tc.comment, tc.want) {
			t.Fatalf("%s missing active declaration %q", tc.rel, tc.want)
		}
	}
	darwinData, err := os.ReadFile(filepath.Join(root, "internal", "desktop", "previewprocess", "identity_darwin.go"))
	if err != nil {
		t.Fatalf("read identity_darwin.go: %v", err)
	}
	if !hasActiveDarwinHostReq(darwinData, `anchor apple generic and identifier "`+product.AppID+`"`) {
		t.Fatal("identity_darwin.go missing active AST hostReq assignment for product.AppID")
	}
}

var reBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

func hasActiveDeclaration(src, lineComment, want string) bool {
	cleaned := reBlockComment.ReplaceAllString(src, "")
	for _, line := range strings.Split(cleaned, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, lineComment) || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == want {
			return true
		}
	}
	return false
}

type darwinScope struct {
	parent     *darwinScope
	strVars    map[string]string
	hostVars   map[string]bool
	declared   map[string]bool
	pendingErr map[string]bool
	errNonNil  map[string]bool
	verified   bool
}

func newDarwinScope(parent *darwinScope) *darwinScope {
	return &darwinScope{
		parent:     parent,
		strVars:    map[string]string{},
		hostVars:   map[string]bool{},
		declared:   map[string]bool{},
		pendingErr: map[string]bool{},
		errNonNil:  map[string]bool{},
	}
}

func (s *darwinScope) cloneTree() *darwinScope {
	if s == nil {
		return nil
	}
	out := &darwinScope{
		parent:     s.parent.cloneTree(),
		strVars:    make(map[string]string, len(s.strVars)),
		hostVars:   make(map[string]bool, len(s.hostVars)),
		declared:   make(map[string]bool, len(s.declared)),
		pendingErr: make(map[string]bool, len(s.pendingErr)),
		errNonNil:  make(map[string]bool, len(s.errNonNil)),
		verified:   s.verified,
	}
	for k, v := range s.strVars {
		out.strVars[k] = v
	}
	for k, v := range s.hostVars {
		out.hostVars[k] = v
	}
	for k, v := range s.declared {
		out.declared[k] = v
	}
	for k, v := range s.pendingErr {
		out.pendingErr[k] = v
	}
	for k, v := range s.errNonNil {
		out.errNonNil[k] = v
	}
	return out
}

func (s *darwinScope) adoptValues(other *darwinScope) {
	if s == nil || other == nil {
		return
	}
	s.strVars = other.strVars
	s.hostVars = other.hostVars
	s.declared = other.declared
	s.pendingErr = other.pendingErr
	s.errNonNil = other.errNonNil
	s.verified = other.verified
	if s.parent != nil && other.parent != nil {
		s.parent.adoptValues(other.parent)
	}
}

func (s *darwinScope) lookupHost(name string) bool {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.declared[name] {
			return cur.hostVars[name]
		}
	}
	return s != nil && s.hostVars[name]
}

func (s *darwinScope) lookupStr(name string) string {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.declared[name] {
			return cur.strVars[name]
		}
	}
	return ""
}

func (s *darwinScope) lookupPendingErr(name string) bool {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.declared[name] {
			return cur.pendingErr[name]
		}
		if cur.pendingErr[name] {
			return true
		}
	}
	return false
}

func (s *darwinScope) isVerified() bool {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.verified {
			return true
		}
	}
	return false
}

func (s *darwinScope) collectErrNonNil() map[string]bool {
	out := map[string]bool{}
	var frames []*darwinScope
	for cur := s; cur != nil; cur = cur.parent {
		frames = append(frames, cur)
	}
	for i := len(frames) - 1; i >= 0; i-- {
		for k := range frames[i].declared {
			delete(out, k)
		}
		for k, v := range frames[i].errNonNil {
			if v {
				out[k] = true
			}
		}
	}
	return out
}

func (s *darwinScope) ownerOf(name string) *darwinScope {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.declared[name] {
			return cur
		}
	}
	root := s
	for root.parent != nil {
		root = root.parent
	}
	return root
}

func (s *darwinScope) intersectBranches(tBranch, eBranch *darwinScope) {
	if s == nil || tBranch == nil || eBranch == nil {
		return
	}
	s.intersectBranchSlice([]*darwinScope{tBranch, eBranch})
}

func (s *darwinScope) equal(other *darwinScope) bool {
	if s == nil || other == nil {
		return s == other
	}
	if s.verified != other.verified ||
		len(s.strVars) != len(other.strVars) ||
		len(s.hostVars) != len(other.hostVars) ||
		len(s.declared) != len(other.declared) ||
		len(s.pendingErr) != len(other.pendingErr) ||
		len(s.errNonNil) != len(other.errNonNil) {
		return false
	}
	for k, v := range s.strVars {
		if ov, ok := other.strVars[k]; !ok || ov != v {
			return false
		}
	}
	eqBoolMap := func(a, b map[string]bool) bool {
		for k, v := range a {
			if b[k] != v {
				return false
			}
		}
		return true
	}
	if !eqBoolMap(s.hostVars, other.hostVars) ||
		!eqBoolMap(s.declared, other.declared) ||
		!eqBoolMap(s.pendingErr, other.pendingErr) ||
		!eqBoolMap(s.errNonNil, other.errNonNil) {
		return false
	}
	return s.parent.equal(other.parent)
}

func (s *darwinScope) intersectBranchSlice(branches []*darwinScope) {
	if s == nil || len(branches) == 0 {
		return
	}
	if len(branches) == 1 {
		s.adoptValues(branches[0])
		return
	}
	allVerified := true
	for _, b := range branches {
		if b == nil || !b.isVerified() {
			allVerified = false
			break
		}
	}
	var rec func(cur *darwinScope, curBranches []*darwinScope)
	rec = func(cur *darwinScope, curBranches []*darwinScope) {
		if cur == nil || len(curBranches) == 0 || curBranches[0] == nil {
			return
		}
		first := curBranches[0]
		nextStr := make(map[string]string)
		for k, v := range first.strVars {
			matchAll := true
			for _, b := range curBranches[1:] {
				if b == nil {
					matchAll = false
					break
				}
				if bv, ok := b.strVars[k]; !ok || bv != v {
					matchAll = false
					break
				}
			}
			if matchAll {
				nextStr[k] = v
			}
		}
		cur.strVars = nextStr

		intersectBoolMap := func(pick func(*darwinScope) map[string]bool) map[string]bool {
			out := make(map[string]bool)
			for k, v := range pick(first) {
				if !v {
					continue
				}
				matchAll := true
				for _, b := range curBranches[1:] {
					if b == nil || !pick(b)[k] {
						matchAll = false
						break
					}
				}
				if matchAll {
					out[k] = true
				}
			}
			return out
		}
		cur.hostVars = intersectBoolMap(func(sc *darwinScope) map[string]bool { return sc.hostVars })
		cur.declared = intersectBoolMap(func(sc *darwinScope) map[string]bool { return sc.declared })
		cur.pendingErr = intersectBoolMap(func(sc *darwinScope) map[string]bool { return sc.pendingErr })
		cur.errNonNil = intersectBoolMap(func(sc *darwinScope) map[string]bool { return sc.errNonNil })

		if !cur.verified {
			frameVerified := true
			for _, b := range curBranches {
				if b == nil || !b.verified {
					frameVerified = false
					break
				}
			}
			cur.verified = frameVerified
		}
		if cur.parent != nil {
			parents := make([]*darwinScope, len(curBranches))
			for i, b := range curBranches {
				if b != nil {
					parents[i] = b.parent
				}
			}
			rec(cur.parent, parents)
		}
	}
	rec(s, branches)
	s.verified = s.verified || allVerified
}

func scopeDepth(sc *darwinScope) int {
	d := 0
	for cur := sc; cur != nil; cur = cur.parent {
		d++
	}
	return d
}

func snapshotAtDepth(sc *darwinScope, targetDepth int) *darwinScope {
	snap := sc.cloneTree()
	verified := snap.isVerified()
	cur := snap
	for scopeDepth(cur) > targetDepth && cur.parent != nil {
		cur = cur.parent
	}
	if verified {
		cur.verified = true
	}
	return cur
}

type darwinCFKind int

const (
	darwinCFLoop darwinCFKind = iota
	darwinCFSwitchOrSelect
)

type darwinCFTarget struct {
	kind           darwinCFKind
	exitDepth      int
	continueDepth  int
	breakExits     []*darwinScope
	continueStates []*darwinScope
}

func hasActiveDarwinHostReq(src []byte, want string) bool {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "identity_darwin.go", src, 0)
	if err != nil {
		return false
	}
	isExecutableCall := func(expr ast.Expr) bool {
		call, ok := expr.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		pkg, ok := sel.X.(*ast.Ident)
		return ok && pkg.Name == "os" && sel.Sel.Name == "Executable"
	}
	lookupStrOK := func(sc *darwinScope, name string) (string, bool) {
		for cur := sc; cur != nil; cur = cur.parent {
			if val, ok := cur.strVars[name]; ok {
				return val, true
			}
			if cur.declared[name] {
				return "", false
			}
		}
		return "", false
	}
	var evalDarwinStr func(expr ast.Expr, sc *darwinScope) (string, bool)
	evalDarwinStr = func(expr ast.Expr, sc *darwinScope) (string, bool) {
		switch node := expr.(type) {
		case *ast.BasicLit:
			if node.Kind == token.STRING {
				val, err := strconv.Unquote(node.Value)
				return val, err == nil
			}
		case *ast.ParenExpr:
			return evalDarwinStr(node.X, sc)
		case *ast.Ident:
			return lookupStrOK(sc, node.Name)
		case *ast.BinaryExpr:
			if node.Op == token.ADD {
				l, okL := evalDarwinStr(node.X, sc)
				r, okR := evalDarwinStr(node.Y, sc)
				if okL && okR {
					return l + r, true
				}
			}
		}
		return "", false
	}
	isHostDerived := func(expr ast.Expr, sc *darwinScope) bool {
		if isExecutableCall(expr) {
			return true
		}
		switch node := expr.(type) {
		case *ast.Ident:
			return sc.lookupHost(node.Name)
		case *ast.CallExpr:
			sel, ok := node.Fun.(*ast.SelectorExpr)
			if !ok {
				return false
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "filepath" || (sel.Sel.Name != "EvalSymlinks" && sel.Sel.Name != "Clean") || len(node.Args) == 0 {
				return false
			}
			argID, ok := node.Args[0].(*ast.Ident)
			return ok && sc.lookupHost(argID.Name)
		}
		return false
	}
	matchesCodesignCall := func(call *ast.CallExpr, sc *darwinScope) bool {
		if call == nil {
			return false
		}
		id, ok := call.Fun.(*ast.Ident)
		if !ok || id.Name != "macCodesign" || len(call.Args) < 4 {
			return false
		}
		target, ok := call.Args[len(call.Args)-1].(*ast.Ident)
		if !ok || !sc.lookupHost(target.Name) {
			return false
		}
		hasVerify := false
		for _, arg := range call.Args[:len(call.Args)-1] {
			if flagLit, ok := arg.(*ast.BasicLit); ok && flagLit.Kind == token.STRING {
				if flagVal, err := strconv.Unquote(flagLit.Value); err == nil && flagVal == "--verify" {
					hasVerify = true
					break
				}
			}
		}
		if !hasVerify {
			return false
		}
		for i := 0; i+1 < len(call.Args)-1; i++ {
			flagLit, ok := call.Args[i].(*ast.BasicLit)
			if !ok || flagLit.Kind != token.STRING {
				continue
			}
			flagVal, err := strconv.Unquote(flagLit.Value)
			if err != nil || flagVal != "-R" {
				continue
			}
			argVal, _ := evalDarwinStr(call.Args[i+1], sc)
			if argVal == want {
				return true
			}
		}
		return false
	}
	applyAssign := func(tok token.Token, lhs, rhs []ast.Expr, sc *darwinScope) {
		if tok == token.ADD_ASSIGN {
			if len(lhs) != 1 || len(rhs) != 1 {
				return
			}
			id, ok := lhs[0].(*ast.Ident)
			if !ok || id.Name == "_" {
				return
			}
			target := sc.ownerOf(id.Name)
			target.declared[id.Name] = true
			delete(target.hostVars, id.Name)
			delete(target.pendingErr, id.Name)
			delete(target.errNonNil, id.Name)
			cur, okCur := lookupStrOK(sc, id.Name)
			add, okAdd := evalDarwinStr(rhs[0], sc)
			if okCur && okAdd {
				target.strVars[id.Name] = cur + add
			} else {
				delete(target.strVars, id.Name)
			}
			return
		}
		// Snapshot all RHS evaluations from the pre-assignment state before mutating LHS.
		rhsHost := make([]bool, len(lhs))
		rhsStr := make([]string, len(lhs))
		rhsHasStr := make([]bool, len(lhs))
		rhsPendingErr := make([]bool, len(lhs))
		if len(lhs) == len(rhs) {
			for i := range lhs {
				rhsHost[i] = isHostDerived(rhs[i], sc)
				rhsStr[i], rhsHasStr[i] = evalDarwinStr(rhs[i], sc)
				if call, ok := rhs[i].(*ast.CallExpr); ok && matchesCodesignCall(call, sc) {
					rhsPendingErr[i] = true
				}
			}
		} else if len(rhs) == 1 && len(lhs) >= 1 {
			rhsHost[0] = isHostDerived(rhs[0], sc)
			if call, ok := rhs[0].(*ast.CallExpr); ok && matchesCodesignCall(call, sc) {
				rhsPendingErr[len(lhs)-1] = true
			}
		}
		for i, l := range lhs {
			id, ok := l.(*ast.Ident)
			if !ok || id.Name == "_" {
				continue
			}
			target := sc
			if tok == token.DEFINE {
				sc.declared[id.Name] = true
			} else {
				target = sc.ownerOf(id.Name)
				target.declared[id.Name] = true
			}
			delete(target.errNonNil, id.Name)
			if rhsHost[i] {
				target.hostVars[id.Name] = true
			} else {
				delete(target.hostVars, id.Name)
			}
			if rhsHasStr[i] {
				target.strVars[id.Name] = rhsStr[i]
			} else {
				delete(target.strVars, id.Name)
			}
			if rhsPendingErr[i] {
				target.pendingErr[id.Name] = true
			} else {
				delete(target.pendingErr, id.Name)
			}
		}
	}

	sawVerified := false
	unverifiedSuccess := false
	var walkStmts func(stmts []ast.Stmt, sc *darwinScope, cfStack []*darwinCFTarget) bool
	walkStmtOrBlock := func(s ast.Stmt, sc *darwinScope, cfStack []*darwinCFTarget) bool {
		switch node := s.(type) {
		case *ast.BlockStmt:
			return walkStmts(node.List, newDarwinScope(sc), cfStack)
		case *ast.IfStmt:
			return walkStmts([]ast.Stmt{node}, newDarwinScope(sc), cfStack)
		}
		return false
	}
	walkStmts = func(stmts []ast.Stmt, sc *darwinScope, cfStack []*darwinCFTarget) bool {
		for _, s := range stmts {
			if unverifiedSuccess {
				return true
			}
			switch stmt := s.(type) {
			case *ast.LabeledStmt:
				if walkStmts([]ast.Stmt{stmt.Stmt}, sc, cfStack) {
					return true
				}
				continue
			case *ast.BranchStmt:
				if stmt.Label != nil || stmt.Tok == token.GOTO {
					unverifiedSuccess = true
					return true
				}
				switch stmt.Tok {
				case token.BREAK:
					if len(cfStack) == 0 {
						unverifiedSuccess = true
						return true
					}
					tgt := cfStack[len(cfStack)-1]
					tgt.breakExits = append(tgt.breakExits, snapshotAtDepth(sc, tgt.exitDepth))
					return true
				case token.CONTINUE:
					var loopTgt *darwinCFTarget
					for idx := len(cfStack) - 1; idx >= 0; idx-- {
						if cfStack[idx].kind == darwinCFLoop {
							loopTgt = cfStack[idx]
							break
						}
					}
					if loopTgt == nil {
						unverifiedSuccess = true
						return true
					}
					loopTgt.continueStates = append(loopTgt.continueStates, snapshotAtDepth(sc, loopTgt.continueDepth))
					return true
				}
				unverifiedSuccess = true
				return true
			case *ast.BlockStmt:
				if walkStmts(stmt.List, newDarwinScope(sc), cfStack) {
					return true
				}
				continue
			case *ast.DeclStmt:
				if gd, ok := stmt.Decl.(*ast.GenDecl); ok {
					for _, spec := range gd.Specs {
						vs, ok := spec.(*ast.ValueSpec)
						if !ok {
							continue
						}
						lhs := make([]ast.Expr, len(vs.Names))
						for i, name := range vs.Names {
							lhs[i] = name
						}
						applyAssign(token.DEFINE, lhs, vs.Values, sc)
					}
				}
			case *ast.AssignStmt:
				applyAssign(stmt.Tok, stmt.Lhs, stmt.Rhs, sc)
			case *ast.ReturnStmt:
				nonNilErrs := sc.collectErrNonNil()
				if returnStmtErrMask(stmt, nonNilErrs) == 0 && !sc.isVerified() {
					unverifiedSuccess = true
				}
				return true
			case *ast.IfStmt:
				ifScope := newDarwinScope(sc)
				if stmt.Init != nil {
					if walkStmts([]ast.Stmt{stmt.Init}, ifScope, cfStack) {
						return true
					}
				}
				if isConstBoolIdent(stmt.Cond, "false") {
					if stmt.Else != nil {
						if walkStmtOrBlock(stmt.Else, ifScope, cfStack) {
							return true
						}
					}
					continue
				}
				if isConstBoolIdent(stmt.Cond, "true") {
					if walkStmts(stmt.Body.List, newDarwinScope(ifScope), cfStack) {
						return true
					}
					continue
				}
				errVar, isErrCheck := extractErrNilCheckVar(stmt.Cond)
				failsClosedOnCodesign := false
				if isErrCheck && errVar != "_" && ifScope.lookupPendingErr(errVar) {
					delete(ifScope.pendingErr, errVar)
					delete(sc.ownerOf(errVar).pendingErr, errVar)
					if stmtReturnErrMask(stmt.Body, map[string]bool{errVar: true}) != 0 || stmtAbortKind(stmt.Body) == abortCaller {
						failsClosedOnCodesign = true
					}
				}
				tRoot := sc.cloneTree()
				tIf := newDarwinScope(tRoot)
				tIf.strVars, tIf.hostVars, tIf.declared = cloneMapStr(ifScope.strVars), cloneMapBool(ifScope.hostVars), cloneMapBool(ifScope.declared)
				tIf.pendingErr, tIf.errNonNil = cloneMapBool(ifScope.pendingErr), cloneMapBool(ifScope.errNonNil)
				if isErrCheck && errVar != "_" {
					tIf.errNonNil[errVar] = true
				}
				tAborts := walkStmts(stmt.Body.List, newDarwinScope(tIf), cfStack)
				eRoot := sc.cloneTree()
				eIf := newDarwinScope(eRoot)
				eIf.strVars, eIf.hostVars, eIf.declared = cloneMapStr(ifScope.strVars), cloneMapBool(ifScope.hostVars), cloneMapBool(ifScope.declared)
				eIf.pendingErr, eIf.errNonNil = cloneMapBool(ifScope.pendingErr), cloneMapBool(ifScope.errNonNil)
				if failsClosedOnCodesign {
					eRoot.verified = true
					eIf.verified = true
					sawVerified = true
				}
				eAborts := false
				if stmt.Else != nil {
					eAborts = walkStmtOrBlock(stmt.Else, eIf, cfStack)
				}
				switch {
				case tAborts && eAborts:
					return true
				case !tAborts && eAborts:
					sc.adoptValues(tRoot)
				case tAborts && !eAborts:
					sc.adoptValues(eRoot)
				default:
					sc.intersectBranches(tRoot, eRoot)
				}
				continue
			case *ast.SwitchStmt:
				swSc := newDarwinScope(sc)
				if stmt.Init != nil {
					if walkStmts([]ast.Stmt{stmt.Init}, swSc, cfStack) {
						return true
					}
				}
				if stmt.Body == nil {
					continue
				}
				swCF := &darwinCFTarget{kind: darwinCFSwitchOrSelect, exitDepth: scopeDepth(sc)}
				nextStack := append(cfStack, swCF)
				var surviving []*darwinScope
				hasDefault := false
				for _, clauseStmt := range stmt.Body.List {
					cc, ok := clauseStmt.(*ast.CaseClause)
					if !ok {
						continue
					}
					if len(cc.List) == 0 {
						hasDefault = true
					}
					cRoot := sc.cloneTree()
					cSc := newDarwinScope(cRoot)
					cSc.strVars, cSc.hostVars, cSc.declared = cloneMapStr(swSc.strVars), cloneMapBool(swSc.hostVars), cloneMapBool(swSc.declared)
					cSc.pendingErr, cSc.errNonNil = cloneMapBool(swSc.pendingErr), cloneMapBool(swSc.errNonNil)
					if !walkStmts(cc.Body, cSc, nextStack) {
						if cSc.isVerified() {
							cRoot.verified = true
						}
						surviving = append(surviving, cRoot)
					}
				}
				surviving = append(surviving, swCF.breakExits...)
				if !hasDefault {
					surviving = append(surviving, sc.cloneTree())
				}
				if len(surviving) == 0 {
					return true
				}
				sc.intersectBranchSlice(surviving)
				continue
			case *ast.TypeSwitchStmt:
				swSc := newDarwinScope(sc)
				if stmt.Init != nil {
					if walkStmts([]ast.Stmt{stmt.Init}, swSc, cfStack) {
						return true
					}
				}
				if stmt.Assign != nil {
					if walkStmts([]ast.Stmt{stmt.Assign}, swSc, cfStack) {
						return true
					}
				}
				if stmt.Body == nil {
					continue
				}
				swCF := &darwinCFTarget{kind: darwinCFSwitchOrSelect, exitDepth: scopeDepth(sc)}
				nextStack := append(cfStack, swCF)
				var surviving []*darwinScope
				hasDefault := false
				for _, clauseStmt := range stmt.Body.List {
					cc, ok := clauseStmt.(*ast.CaseClause)
					if !ok {
						continue
					}
					if len(cc.List) == 0 {
						hasDefault = true
					}
					cRoot := sc.cloneTree()
					cSc := newDarwinScope(cRoot)
					cSc.strVars, cSc.hostVars, cSc.declared = cloneMapStr(swSc.strVars), cloneMapBool(swSc.hostVars), cloneMapBool(swSc.declared)
					cSc.pendingErr, cSc.errNonNil = cloneMapBool(swSc.pendingErr), cloneMapBool(swSc.errNonNil)
					if !walkStmts(cc.Body, cSc, nextStack) {
						if cSc.isVerified() {
							cRoot.verified = true
						}
						surviving = append(surviving, cRoot)
					}
				}
				surviving = append(surviving, swCF.breakExits...)
				if !hasDefault {
					surviving = append(surviving, sc.cloneTree())
				}
				if len(surviving) == 0 {
					return true
				}
				sc.intersectBranchSlice(surviving)
				continue
			case *ast.SelectStmt:
				if stmt.Body == nil {
					continue
				}
				selCF := &darwinCFTarget{kind: darwinCFSwitchOrSelect, exitDepth: scopeDepth(sc)}
				nextStack := append(cfStack, selCF)
				var surviving []*darwinScope
				hasDefault := false
				for _, clauseStmt := range stmt.Body.List {
					cc, ok := clauseStmt.(*ast.CommClause)
					if !ok {
						continue
					}
					if cc.Comm == nil {
						hasDefault = true
					}
					cRoot := sc.cloneTree()
					cSc := newDarwinScope(cRoot)
					if cc.Comm != nil {
						if walkStmts([]ast.Stmt{cc.Comm}, cSc, nextStack) {
							continue
						}
					}
					if !walkStmts(cc.Body, cSc, nextStack) {
						if cSc.isVerified() {
							cRoot.verified = true
						}
						surviving = append(surviving, cRoot)
					}
				}
				surviving = append(surviving, selCF.breakExits...)
				if !hasDefault {
					surviving = append(surviving, sc.cloneTree())
				}
				if len(surviving) == 0 {
					return true
				}
				sc.intersectBranchSlice(surviving)
				continue
			case *ast.ForStmt:
				forSc := newDarwinScope(sc)
				if stmt.Init != nil {
					if walkStmts([]ast.Stmt{stmt.Init}, forSc, cfStack) {
						return true
					}
				}
				if isConstBoolIdent(stmt.Cond, "false") {
					continue
				}
				entryDepth := scopeDepth(forSc)
				exitDepth := scopeDepth(sc)
				entry := forSc.cloneTree()
				converged := false
				var finalBreakExits []*darwinScope
				var prevBreakSummary *darwinScope
				for iter := 0; iter < 16; iter++ {
					loopRoot := entry.cloneTree()
					loopCF := &darwinCFTarget{
						kind:          darwinCFLoop,
						exitDepth:     exitDepth,
						continueDepth: entryDepth,
					}
					nextStack := append(cfStack, loopCF)
					var backCandidates []*darwinScope
					if stmt.Body != nil {
						bodySc := newDarwinScope(loopRoot)
						if !walkStmts(stmt.Body.List, bodySc, nextStack) {
							backCandidates = append(backCandidates, snapshotAtDepth(bodySc, entryDepth))
						}
					} else {
						backCandidates = append(backCandidates, loopRoot.cloneTree())
					}
					backCandidates = append(backCandidates, loopCF.continueStates...)
					var postEdges []*darwinScope
					for _, cand := range backCandidates {
						postState := cand.cloneTree()
						if stmt.Post != nil {
							if walkStmts([]ast.Stmt{stmt.Post}, postState, cfStack) {
								continue
							}
						}
						postEdges = append(postEdges, postState)
					}
					next := entry.cloneTree()
					if len(postEdges) > 0 {
						next.intersectBranchSlice(append([]*darwinScope{entry}, postEdges...))
					}
					var breakSummary *darwinScope
					if len(loopCF.breakExits) > 0 {
						breakSummary = snapshotAtDepth(sc, exitDepth)
						breakSummary.intersectBranchSlice(loopCF.breakExits)
					}
					entryStable := next.equal(entry)
					breaksStable := (breakSummary == nil && prevBreakSummary == nil) || (breakSummary != nil && prevBreakSummary != nil && breakSummary.equal(prevBreakSummary))
					entry = next
					finalBreakExits = loopCF.breakExits
					if entryStable && (iter == 0 || breaksStable) {
						converged = true
						break
					}
					prevBreakSummary = breakSummary
				}
				if !converged {
					unverifiedSuccess = true
					return true
				}
				var exitStates []*darwinScope
				if stmt.Cond != nil && !isConstBoolIdent(stmt.Cond, "true") {
					exitStates = append(exitStates, snapshotAtDepth(entry, exitDepth))
				}
				exitStates = append(exitStates, finalBreakExits...)
				if len(exitStates) == 0 {
					return true
				}
				sc.intersectBranchSlice(exitStates)
				continue
			case *ast.RangeStmt:
				if stmt.Body == nil {
					continue
				}
				entryDepth := scopeDepth(sc)
				entry := sc.cloneTree()
				converged := false
				var finalBreakExits []*darwinScope
				var prevBreakSummary *darwinScope
				for iter := 0; iter < 16; iter++ {
					loopRoot := entry.cloneTree()
					loopSc := newDarwinScope(loopRoot)
					if stmt.Tok == token.DEFINE {
						for _, lhs := range []ast.Expr{stmt.Key, stmt.Value} {
							if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
								loopSc.declared[id.Name] = true
							}
						}
					}
					loopCF := &darwinCFTarget{
						kind:          darwinCFLoop,
						exitDepth:     entryDepth,
						continueDepth: scopeDepth(loopSc),
					}
					nextStack := append(cfStack, loopCF)
					bodySc := newDarwinScope(loopSc)
					var backEdges []*darwinScope
					if !walkStmts(stmt.Body.List, bodySc, nextStack) {
						backEdges = append(backEdges, snapshotAtDepth(bodySc, entryDepth))
					}
					for _, cs := range loopCF.continueStates {
						backEdges = append(backEdges, snapshotAtDepth(cs, entryDepth))
					}
					next := entry.cloneTree()
					if len(backEdges) > 0 {
						next.intersectBranchSlice(append([]*darwinScope{entry}, backEdges...))
					}
					var breakSummary *darwinScope
					if len(loopCF.breakExits) > 0 {
						breakSummary = snapshotAtDepth(sc, entryDepth)
						breakSummary.intersectBranchSlice(loopCF.breakExits)
					}
					entryStable := next.equal(entry)
					breaksStable := (breakSummary == nil && prevBreakSummary == nil) || (breakSummary != nil && prevBreakSummary != nil && breakSummary.equal(prevBreakSummary))
					entry = next
					finalBreakExits = loopCF.breakExits
					if entryStable && (iter == 0 || breaksStable) {
						converged = true
						break
					}
					prevBreakSummary = breakSummary
				}
				if !converged {
					unverifiedSuccess = true
					return true
				}
				exitStates := append([]*darwinScope{entry}, finalBreakExits...)
				sc.intersectBranchSlice(exitStates)
				continue
			}
			if stmtAlwaysAborts(s) {
				return true
			}
		}
		return false
	}

	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "verifyMacBundle" || fn.Body == nil {
			continue
		}
		sawVerified = false
		unverifiedSuccess = false
		root := newDarwinScope(nil)
		if fn.Type != nil && fn.Type.Params != nil {
			for _, field := range fn.Type.Params.List {
				for _, name := range field.Names {
					if name.Name != "_" {
						root.declared[name.Name] = true
					}
				}
			}
		}
		ab := walkStmts(fn.Body.List, root, nil)
		if !ab && !root.isVerified() {
			unverifiedSuccess = true
		}
		if sawVerified && !unverifiedSuccess {
			return true
		}
	}
	return false
}

func cloneMapStr(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneMapBool(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func TestProtectedStructuralFilesExist(t *testing.T) {
	root := repoRoot(t)
	required := []string{
		"tmp/go.mod",
		"reference/go.mod",
		"third_party/mygo/cmd/mygo/testdata/dmg.DS_Store",
	}
	for _, rel := range required {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("protected structural file %s missing: %v", rel, err)
		}
	}
}

func TestNoUpstreamRepoWritesInProductionCode(t *testing.T) {
	hits, err := CheckUpstreamReadOnly(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("upstream repo read-only boundary violated:\n  %s", strings.Join(hits, "\n  "))
	}
}

func TestAcceptanceHarnessesAreBuildTaggedAndIsolated(t *testing.T) {
	exemptions := map[string]string{
		"cmd/whaleisle/application_commands_acceptance_windows_test.go": "uses in-memory mainState, t.TempDir(), and ui.NewTester without launching a Host or live desktop",
	}
	hits, err := CheckRepoAcceptanceHarnesses(repoRoot(t), exemptions)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("acceptance harness contract failed:\n  %s", strings.Join(hits, "\n  "))
	}
}

func TestNoStrayScriptsAtRepoRoot(t *testing.T) {
	hits, err := CheckStrayRootScripts(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("stray script(s) at repository root (move to scripts/ or a task temp dir outside the repo): %v", hits)
	}
}

func TestArchguardNegativesCatchViolations(t *testing.T) {
	t.Run("retired-import-and-dir", func(t *testing.T) {
		tmp := t.TempDir()
		if err := os.MkdirAll(filepath.Join(tmp, "internal", "pad"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "cmd", "x"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "cmd", "x", "x.go"), []byte("package x\nimport _ \"whaleisle/internal/desktop/pluginui\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := CheckRetiredImports(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 2 {
			t.Fatalf("got %v, want 2 retired-path hits", hits)
		}
	})

	t.Run("layer-boundary-and-ratchet", func(t *testing.T) {
		tmp := t.TempDir()
		mustWrite := func(rel, body string) {
			t.Helper()
			p := filepath.Join(tmp, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		mustWrite("internal/dsh/bad.go", "package dsh\nimport _ \"whaleisle/internal/ui/chat\"\n")
		mustWrite("internal/ui/sample/bad.go", "package sample\nimport (\n\t_ \"whaleisle/internal/harness\"\n\t_ \"whaleisle/internal/desktop/update\"\n\t_ \"whaleisle/internal/desktop/pluginslots\"\n)\n")
		mustWrite("internal/ui/sample/second.go", "package sample\nimport _ \"whaleisle/internal/desktop/update\"\n")
		mustWrite("internal/app/sample/bad.go", "package sample\nimport (\n\t_ \"whaleisle/internal/ui/theme\"\n\t_ \"whaleisle/internal/ui/i18n\"\n)\n")
		mustWrite("internal/desktop/sample/view.go", "package sample\nimport (\n\t_ \"github.com/egoist/mygo/ui\"\n\t_ \"whaleisle/internal/ui/theme\"\n\t_ \"whaleisle/internal/ui/i18n\"\n\t_ \"whaleisle/internal/app/project\"\n)\n")
		mustWrite("internal/state/bad.go", "package state\nimport _ \"github.com/egoist/mygo/ui\"\n")
		mustWrite("internal/harness/bad.go", "package harness\nimport _ \"whaleisle/internal/ui/chat\"\n")
		hard, uiRatchet, appRatchet, desktopRatchet, err := CheckLayerImports(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hard) != 5 {
			t.Fatalf("got hard=%v, want 5 (dsh->ui, ui->pluginslots, desktop->app, state->mygo/ui, harness->ui)", hard)
		}
		if len(uiRatchet) != 3 {
			t.Fatalf("got uiRatchet=%v, want 3 (bad.go->harness, bad.go->desktop/update, second.go->desktop/update)", uiRatchet)
		}
		uiKeys := map[string]bool{}
		for _, v := range uiRatchet {
			uiKeys[v.Key()] = true
		}
		for _, wantKey := range []string{
			"internal/ui/sample/bad.go -> whaleisle/internal/desktop/update",
			"internal/ui/sample/second.go -> whaleisle/internal/desktop/update",
		} {
			if !uiKeys[wantKey] {
				t.Fatalf("expected file-level key %q in uiRatchet keys %v", wantKey, uiKeys)
			}
		}
		if len(appRatchet) != 1 || appRatchet[0].Key() != "internal/app/sample/bad.go -> whaleisle/internal/ui/theme" {
			t.Fatalf("got appRatchet=%v, want 1 file-level edge (app->ui/theme, with i18n exempt)", appRatchet)
		}
		if len(desktopRatchet) != 2 {
			t.Fatalf("got desktopRatchet=%v, want 2 (desktop->mygo/ui and desktop->ui/theme, with i18n exempt)", desktopRatchet)
		}
		desktopKeys := map[string]bool{}
		for _, v := range desktopRatchet {
			desktopKeys[v.Key()] = true
		}
		for _, wantKey := range []string{
			"internal/desktop/sample/view.go -> github.com/egoist/mygo/ui",
			"internal/desktop/sample/view.go -> whaleisle/internal/ui/theme",
		} {
			if !desktopKeys[wantKey] {
				t.Fatalf("expected desktop file-level key %q in %v", wantKey, desktopKeys)
			}
		}
	})

	t.Run("repo-acceptance-scan-tools-and-exemption-scoping", func(t *testing.T) {
		tmp := t.TempDir()
		mustWrite := func(rel, body string) {
			t.Helper()
			p := filepath.Join(tmp, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		mustWrite("cmd/whaleisle/application_commands_acceptance_windows_test.go", "//go:build windows\npackage main\nimport \"testing\"\nfunc TestExemptOK(t *testing.T) {}\n")
		mustWrite("tools/sample-check/untagged_acceptance_test.go", "package main\nimport \"testing\"\nfunc TestToolsUntagged(t *testing.T) {}\n")
		mustWrite("tools/sample-check/application_commands_acceptance_windows_test.go", "//go:build windows\npackage main\nimport \"testing\"\nfunc TestCollidingName(t *testing.T) {}\n")
		mustWrite("tools/ok-check/tagged_acceptance_test.go", "//go:build mytoolsacc\npackage main\nimport \"testing\"\nfunc TestToolsOK(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n}\n")

		exemptions := map[string]string{
			"cmd/whaleisle/application_commands_acceptance_windows_test.go": "exempt only under cmd/whaleisle",
		}
		hits, err := CheckRepoAcceptanceHarnesses(tmp, exemptions)
		if err != nil {
			t.Fatal(err)
		}
		wantHits := []string{
			"tools/sample-check/untagged_acceptance_test.go: acceptance harness",
			"tools/sample-check/untagged_acceptance_test.go (TestToolsUntagged):",
			"tools/sample-check/application_commands_acceptance_windows_test.go: acceptance harness",
			"tools/sample-check/application_commands_acceptance_windows_test.go (TestCollidingName):",
		}
		for _, want := range wantHits {
			found := false
			for _, h := range hits {
				if strings.Contains(h, want) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("missing expected repo acceptance hit %q in %v", want, hits)
			}
		}
		for _, forbid := range []string{"cmd/whaleisle/application_commands_acceptance_windows_test.go", "tools/ok-check/tagged_acceptance_test.go", "stale acceptance exemption"} {
			for _, h := range hits {
				if strings.Contains(h, forbid) {
					t.Fatalf("unexpected false-positive repo acceptance hit for %q: %v", forbid, h)
				}
			}
		}
		if len(hits) != len(wantHits) {
			t.Fatalf("got %d repo acceptance hits (%v), want %d", len(hits), hits, len(wantHits))
		}
	})

	t.Run("upstream-write-and-stray-script", func(t *testing.T) {
		tmp := t.TempDir()
		if err := os.MkdirAll(filepath.Join(tmp, "scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "bad.ps1"), []byte("Copy-Item x 'reference/electron/foo'\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "multiline_bad.ps1"), []byte("$target = Join-Path $root 'reference\\electron'\nRemove-Item -Recurse -Force $target\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "safe_copy.ps1"), []byte("$src = Join-Path $root 'reference\\electron'\nCopy-Item $src $work\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "literalpath_copy_bad.ps1"), []byte("Copy-Item -LiteralPath $src 'reference/electron/foo'\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "cp_nested_bad.mjs"), []byte("fs.cpSync(path.join(base, 'a'), 'reference/electron/out')\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "cp_nested_safe.mjs"), []byte("fs.cpSync(path.join(base, 'reference/electron'), safeOut)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "literal_ident_safe.mjs"), []byte("const reference = 'reference/electron/foo';\nfs.writeFileSync('docs/inspector-reference-picks.json', 'ok')\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "template_ident_bad.mjs"), []byte("const reference = 'reference/electron/foo';\nfs.writeFileSync(`${reference}/out.txt`, 'bad')\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "ps_singlequote_safe.ps1"), []byte("$reference = 'reference/electron'\nSet-Content -Path 'out-$reference.txt' -Value 'ok'\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "cp_multiline_bad.mjs"), []byte("fs.cpSync(\n  path.join(base, 'a'),\n  'reference/electron/out'\n)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "ps_multiline_bad.ps1"), []byte("Copy-Item `\n  -LiteralPath $src `\n  'reference/electron/foo'\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "quoted_call_safe.mjs"), []byte("console.log(\"fs.rmSync('reference/electron')\")\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "ps_quoted_call_safe.ps1"), []byte("Write-Host \"Remove-Item 'reference/electron'\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_newline_paren_bad.mjs"), []byte("const out = 'reference/electron/out.txt';\nfs.writeFileSync\n  (out, 'bad')\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_newline_paren_safe.mjs"), []byte("const out = 'reference/electron/out.txt';\nfs.openSync\n  (out, 'r')\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_async_open_bad.mjs"), []byte("const out = 'reference/electron/out.txt';\nfs.open(out, 'w', () => {});\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_promises_open_bad.mjs"), []byte("const out = 'reference/electron/out.txt';\nfs.promises.open(out, 'r+');\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_async_open_dyn_bad.mjs"), []byte("const out = 'reference/electron/out.txt';\nfs.promises.open(out, mode);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_async_open_safe.mjs"), []byte("import fs from 'node:fs';\nconst out = 'reference/electron/out.txt';\nfs.open(out, 'r', () => {});\nfs.open(out, () => {});\nfs.promises.open(out, 'r');\nfs.promises.open(out);\nfs.openSync(out, fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_cjs_const_alias_safe.mjs"), []byte("const nFs = require('node:fs');\nconst fc = nFs.constants;\nconst { O_RDONLY: roFlag } = require('fs').constants;\nconst out = 'reference/electron/out.txt';\nnFs.openSync(out, fc.O_RDONLY | roFlag | fc.O_NOFOLLOW);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_open_creat_rdonly_bad.mjs"), []byte("import fs from 'node:fs';\nconst out = 'reference/electron/out.txt';\nfs.openSync(out, fs.constants.O_CREAT | fs.constants.O_RDONLY);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_open_num_rdonly_bad.mjs"), []byte("import fs from 'node:fs';\nconst out = 'reference/electron/out.txt';\nfs.openSync(out, 64 | fs.constants.O_RDONLY);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_open_dyn_rdonly_bad.mjs"), []byte("import fs from 'node:fs';\nconst out = 'reference/electron/out.txt';\nfs.open(out, extraFlags | fs.constants.O_RDONLY, () => {});\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_fake_obj_rdonly_bad.mjs"), []byte("import fs from 'node:fs';\nconst out = 'reference/electron/out.txt';\nconst customObj = { O_RDONLY: 64 };\nfs.openSync(out, customObj.O_RDONLY);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_local_const_rdonly_bad.mjs"), []byte("import fs from 'node:fs';\nconst out = 'reference/electron/out.txt';\nconst O_RDONLY = 64;\nfs.openSync(out, O_RDONLY);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_reassigned_fs_rdonly_bad.mjs"), []byte("import fs from 'node:fs';\nconst out = 'reference/electron/out.txt';\nfs = fakeFS;\nfs.openSync(out, fs.constants.O_RDONLY);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_block_shadow_fs_bad.mjs"), []byte("const out = 'reference/electron/out.txt';\nif (cond) {\n  const fs = require('node:fs');\n}\nfs.openSync(out, fs.constants.O_RDONLY);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_branch_reassign_fs_bad.mjs"), []byte("import fs from 'node:fs';\nconst out = 'reference/electron/out.txt';\nif (cond) fs = fakeFS;\nfs.openSync(out, fs.constants.O_RDONLY);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_obj_method_param_shadow_bad.mjs"), []byte("import fs from 'node:fs';\nconst obj = {\n  run(fs) {\n    const out = 'reference/electron/out.txt';\n    fs.openSync(out, fs.constants.O_RDONLY);\n  },\n};\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_func_decl_shadow_fs_bad.mjs"), []byte("import fs from 'node:fs';\nconst out = 'reference/electron/out.txt';\nfunction fs() {}\nfs.openSync(out, fs.constants.O_RDONLY);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_shadowed_require_const_bad.mjs"), []byte("const require = fakeRequire;\nconst fs = require('node:fs');\nconst out = 'reference/electron/out.txt';\nfs.openSync(out, fs.constants.O_RDONLY);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_reassigned_require_destruct_bad.mjs"), []byte("import fs from 'node:fs';\nrequire = fakeRequire;\nconst { O_RDONLY } = require('fs').constants;\nconst out = 'reference/electron/out.txt';\nfs.openSync(out, O_RDONLY);\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "js_obj_method_write_bad.mjs"), []byte("const obj = {\n  run() {\n    const out = 'reference/electron/x';\n    fs.writeFileSync(out, 'bad');\n  },\n};\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "ps_singlequote_var_bad.ps1"), []byte("$p = 'reference/electron/foo'\nSet-Content -Path $p -Value 'bad'\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "ps_singlequote_var_safe.ps1"), []byte("$p = 'reference/electron/foo'\nGet-Content -Path $p\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "copyfile_bad.mjs"), []byte("fs.copyFileSync(localSrc, 'reference/electron/out.txt')\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "copyfile_safe.mjs"), []byte("fs.copyFileSync('reference/electron/in.txt', localDest)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "scripts", "nsis"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "nsis", "bad_inc.nsh"), []byte("!define UP \"$repo\\reference\\electron\"\nDelete \"${UP}\\foo.dll\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "internal", "demo"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "internal", "plusbuild"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "internal", "manytags"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "internal", "ninetags"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "internal", "deepchain"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "internal", "budgetsat"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "internal", "satfailclosed"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "internal", "subsetbudget"), 0o755); err != nil {
			t.Fatal(err)
		}
		var safeAssigns strings.Builder
		var fragSafeAssigns strings.Builder
		for i := 0; i < 36; i++ {
			idx := strconv.Itoa(i)
			safeAssigns.WriteString("\tm = \"safe-" + idx + "\"\n")
			fragSafeAssigns.WriteString("\tp = \"safe-" + idx + "\"\n\tq = \"safe-q-" + idx + "\"\n")
		}
		goBad := "package demo\nimport (\n\tmyos \"os\"\n\t\"path/filepath\"\n)\nconst (\n\ta = \"reference\"\n\tb = \"electron\"\n)\nvar (\n\tsharedUpstream string\n\tcrossFileUpstream string\n\tshadowAfter = filepath.Join(a, b)\n)\nfunc init() {\n\tsharedUpstream = filepath.Join(a, b)\n}\nfunc useShared() {\n\t_ = myos.RemoveAll(sharedUpstream)\n}\nfunc shadowAfterUse() {\n\t_ = myos.RemoveAll(shadowAfter)\n\t{\n\t\tshadowAfter := \"tmp\"\n\t\t_ = myos.RemoveAll(shadowAfter)\n\t}\n}\nfunc typeSwitchTarget(x any) {\n\tswitch x.(type) {\n\tcase int:\n\t\t_ = myos.RemoveAll(crossFileUpstream)\n\t}\n}\nfunc bad() {\n\tp1 := filepath.Join(a, b)\n\tp2 := p1\n\tp3 := p2\n\tp4 := p3\n\tp5 := p4\n\t_ = myos.RemoveAll(p5)\n}\nfunc tempBad() {\n\t_, _ = myos.CreateTemp(filepath.Join(a, b), \"x\")\n\t_, _ = myos.MkdirTemp(filepath.Join(a, b), \"y\")\n}\nfunc capBypass() {\n\tm := \"safe-init\"\n" + safeAssigns.String() + "\tm = filepath.Join(a, b)\n\tq := m\n\t_ = myos.RemoveAll(q)\n}\nfunc addAssignAfterCap() {\n\tm := \"safe-init\"\n" + safeAssigns.String() + "\tm = \"reference\"\n\tm += \"/electron\"\n\t_ = myos.RemoveAll(m)\n}\nfunc crossVarFragAfterCap() {\n\tp := \"init-p\"\n\tq := \"init-q\"\n" + fragSafeAssigns.String() + "\tp = \"reference\"\n\tq = \"/electron\"\n\tp += q\n\t_ = myos.RemoveAll(p)\n}\nfunc safeOne() {\n\tp := filepath.Join(a, b)\n\t_, _ = myos.OpenFile(p, myos.O_RDONLY, 0)\n\t_ = myos.WriteFile(\"safe.txt\", []byte(\"reference/electron\"), 0o644)\n}\nfunc safeTwo() {\n\tp := filepath.Join(\"temp\", \"ok\")\n\t_ = myos.RemoveAll(p)\n}\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "bad.go"), []byte(goBad), 0o644); err != nil {
			t.Fatal(err)
		}
		goCrossInit := "package demo\nimport \"path/filepath\"\nfunc init() {\n\tcrossFileUpstream = filepath.Join(\"reference\", \"electron\")\n}\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "cross_init.go"), []byte(goCrossInit), 0o644); err != nil {
			t.Fatal(err)
		}
		goCrossUse := "package demo\nimport myos \"os\"\nfunc useCrossFile() {\n\t_ = myos.RemoveAll(crossFileUpstream)\n}\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "cross_use.go"), []byte(goCrossUse), 0o644); err != nil {
			t.Fatal(err)
		}
		goWinOnly := "package demo\nimport \"path/filepath\"\nvar platPath = filepath.Join(\"reference\", \"electron\")\nfunc winRead() string { return platPath }\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "plat_windows.go"), []byte(goWinOnly), 0o644); err != nil {
			t.Fatal(err)
		}
		goLinuxOnly := "package demo\nimport myos \"os\"\nvar platPath = \"safe-local.txt\"\nfunc linuxClean() { _ = myos.RemoveAll(platPath) }\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "plat_linux.go"), []byte(goLinuxOnly), 0o644); err != nil {
			t.Fatal(err)
		}
		goOptA := "//go:build windows && optin\n\npackage demo\nimport \"path/filepath\"\nvar optInPath = filepath.Join(\"reference\", \"electron\")\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "opt_a.go"), []byte(goOptA), 0o644); err != nil {
			t.Fatal(err)
		}
		goOptB := "//go:build windows && optin\n\npackage demo\nimport myos \"os\"\nfunc optClean() { _ = myos.RemoveAll(optInPath) }\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "opt_b.go"), []byte(goOptB), 0o644); err != nil {
			t.Fatal(err)
		}
		goAmd64Only := "package demo\nimport \"path/filepath\"\nvar archPath = filepath.Join(\"reference\", \"electron\")\nfunc amd64Read() string { return archPath }\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "arch_windows_amd64.go"), []byte(goAmd64Only), 0o644); err != nil {
			t.Fatal(err)
		}
		goArm64Only := "package demo\nimport myos \"os\"\nvar archPath = \"safe-local.txt\"\nfunc arm64Clean() { _ = myos.RemoveAll(archPath) }\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "arch_windows_arm64.go"), []byte(goArm64Only), 0o644); err != nil {
			t.Fatal(err)
		}
		goCgoOnly := "package demo\nimport \"C\"\nimport \"path/filepath\"\nvar cgoPath = filepath.Join(\"reference\", \"electron\")\nfunc cgoRead() string { return cgoPath }\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "cgo_only.go"), []byte(goCgoOnly), 0o644); err != nil {
			t.Fatal(err)
		}
		goNoCgo := "//go:build !cgo\n\npackage demo\nimport myos \"os\"\nvar cgoPath = \"safe-local.txt\"\nfunc noCgoClean() { _ = myos.RemoveAll(cgoPath) }\n"
		if err := os.WriteFile(filepath.Join(tmp, "internal", "demo", "nocgo.go"), []byte(goNoCgo), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "manytags", "decl.go"), []byte("//go:build t1 && t2\n\npackage manytags\nimport \"path/filepath\"\nvar mtPath = filepath.Join(\"reference\", \"electron\")\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "manytags", "use.go"), []byte("//go:build t1 && t2 && !t3\n\npackage manytags\nimport myos \"os\"\nfunc mtClean() { _ = myos.RemoveAll(mtPath) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "manytags", "extra.go"), []byte("//go:build t3 && t4 && t5\n\npackage manytags\nfunc mtExtra() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "ninetags", "decl.go"), []byte("//go:build a && (b || c) && (e || f || g || h || i)\n\npackage ninetags\nimport \"path/filepath\"\nvar ntPath = filepath.Join(\"reference\", \"electron\")\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "ninetags", "write.go"), []byte("//go:build a && b && !c && !d\n\npackage ninetags\nimport myos \"os\"\nfunc ntClean() { _ = myos.RemoveAll(ntPath) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "ninetags", "extra.go"), []byte("//go:build z1 && z2\n\npackage ninetags\nfunc ntExtra() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "deepchain", "src.go"), []byte("//go:build c1 && c2 && c3\n\npackage deepchain\nimport \"path/filepath\"\nvar dc1 = filepath.Join(\"reference\", \"electron\")\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "deepchain", "mid.go"), []byte("//go:build c4 && (c5 || c6)\n\npackage deepchain\nvar dc2 = dc1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "deepchain", "sink.go"), []byte("//go:build c7 && !c8 && (c9 || c10)\n\npackage deepchain\nimport myos \"os\"\nfunc dcClean() { _ = myos.RemoveAll(dc2) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "plusbuild", "decl.go"), []byte("// +build pbtag1\n\npackage plusbuild\nimport \"path/filepath\"\nvar pbPath = filepath.Join(\"reference\", \"electron\")\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "plusbuild", "use.go"), []byte("// +build pbtag1\n\npackage plusbuild\nimport myos \"os\"\nfunc pbClean() { _ = myos.RemoveAll(pbPath) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "budgetsat", "decl.go"), []byte("//go:build (k1 || !k1) && (k2 || !k2) && (k3 || !k3) && (k4 || !k4) && (k5 || !k5) && (k6 || !k6) && (k7 || !k7) && (k8 || !k8) && (k9 || !k9) && (k10 || !k10) && (k11 || !k11) && (k12 || !k12) && badtag\n\npackage budgetsat\nimport \"path/filepath\"\nvar bsPath = filepath.Join(\"reference\", \"electron\")\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "budgetsat", "use.go"), []byte("//go:build !badtag\n\npackage budgetsat\nimport myos \"os\"\nfunc bsClean() { _ = myos.RemoveAll(bsPath) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "satfailclosed", "decl.go"), []byte("//go:build (s1 || !s1) && (s2 || !s2) && (s3 || !s3) && (s4 || !s4) && (s5 || !s5) && (s6 || !s6) && (s7 || !s7) && (s8 || !s8) && (s9 || !s9) && (s10 || !s10) && (s11 || !s11) && (s12 || !s12) && stopt\n\npackage satfailclosed\nvar sfcToken = \"ok\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "internal", "satfailclosed", "use.go"), []byte("//go:build !stopt\n\npackage satfailclosed\nfunc sfcRead() string { return sfcToken }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// 10 custom tags + fanout of 10 sibling helpers referenced by entry.go exceeds the 64-subset DFS limit and must fail closed.
		var entryBody strings.Builder
		entryBody.WriteString("//go:build sb0 && !sb9\n\npackage subsetbudget\nfunc sbEntry() {\n")
		for i := 1; i <= 9; i++ {
			idx := strconv.Itoa(i)
			entryBody.WriteString("\tsbHelper" + idx + "()\n")
			hSrc := fmt.Sprintf("//go:build sb%s\n\npackage subsetbudget\nfunc sbHelper%s() {}\n", idx, idx)
			if err := os.WriteFile(filepath.Join(tmp, "internal", "subsetbudget", "h"+idx+".go"), []byte(hSrc), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		entryBody.WriteString("}\n")
		if err := os.WriteFile(filepath.Join(tmp, "internal", "subsetbudget", "entry.go"), []byte(entryBody.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		eDecl, _, errD := parseGoHeaderBuildConstraint([]byte("//go:build (k1 || !k1) && (k2 || !k2) && (k3 || !k3) && (k4 || !k4) && (k5 || !k5) && (k6 || !k6) && (k7 || !k7) && (k8 || !k8) && (k9 || !k9) && (k10 || !k10) && (k11 || !k11) && (k12 || !k12) && badtag\npackage x\n"))
		eUse, _, errU := parseGoHeaderBuildConstraint([]byte("//go:build !badtag\npackage x\n"))
		if errD != nil || errU != nil {
			t.Fatalf("parse SAT fixture failed: %v / %v", errD, errU)
		}
		if _, st := solveConstraintCoexistence([]constraint.Expr{eDecl, eUse}, "windows", "amd64", true, currentGoMinorVersion()); st != satIndeterminate {
			t.Fatalf("solveConstraintCoexistence returned %v, want satIndeterminate on exhausted search budget", st)
		}
		if err := os.WriteFile(filepath.Join(tmp, "codemod.mjs"), []byte("console.log(1)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		uHits, err := CheckUpstreamReadOnly(tmp)
		if err != nil {
			t.Fatal(err)
		}
		wantUpstream := []string{
			"scripts/bad.ps1:1",
			"scripts/multiline_bad.ps1:2",
			"scripts/literalpath_copy_bad.ps1:1",
			"scripts/ps_multiline_bad.ps1:1",
			"scripts/ps_singlequote_var_bad.ps1:2",
			"scripts/cp_nested_bad.mjs:1",
			"scripts/cp_multiline_bad.mjs:1",
			"scripts/template_ident_bad.mjs:2",
			"scripts/js_newline_paren_bad.mjs:2",
			"scripts/js_async_open_bad.mjs:2",
			"scripts/js_promises_open_bad.mjs:2",
			"scripts/js_async_open_dyn_bad.mjs:2",
			"scripts/js_open_creat_rdonly_bad.mjs:3",
			"scripts/js_open_num_rdonly_bad.mjs:3",
			"scripts/js_open_dyn_rdonly_bad.mjs:3",
			"scripts/js_fake_obj_rdonly_bad.mjs:4",
			"scripts/js_local_const_rdonly_bad.mjs:4",
			"scripts/js_reassigned_fs_rdonly_bad.mjs:4",
			"scripts/js_block_shadow_fs_bad.mjs:5",
			"scripts/js_branch_reassign_fs_bad.mjs:4",
			"scripts/js_obj_method_param_shadow_bad.mjs:5",
			"scripts/js_func_decl_shadow_fs_bad.mjs:4",
			"scripts/js_shadowed_require_const_bad.mjs:4",
			"scripts/js_reassigned_require_destruct_bad.mjs:5",
			"scripts/js_obj_method_write_bad.mjs:4",
			"scripts/copyfile_bad.mjs:1",
			"scripts/nsis/bad_inc.nsh:2",
			"internal/demo/cross_use.go:4",
			"internal/demo/opt_b.go:5",
			"internal/plusbuild/use.go:5",
			"internal/manytags/use.go:5",
			"internal/ninetags/write.go:5",
			"internal/deepchain/sink.go:5",
			"internal/budgetsat/use.go:5",
			"internal/budgetsat: build-constraint SAT solver exceeded budget",
			"internal/satfailclosed: build-constraint SAT solver exceeded budget",
			"internal/subsetbudget: transitive build-subset search exceeded budget",
		}
		for _, want := range wantUpstream {
			found := false
			for _, h := range uHits {
				if strings.Contains(h, want) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("missing expected upstream hit %q in %v", want, uHits)
			}
		}
		badDemoCount := 0
		for _, h := range uHits {
			if strings.HasPrefix(h, "internal/demo/bad.go:") {
				badDemoCount++
			}
		}
		if badDemoCount != 9 {
			t.Fatalf("got %d hits in internal/demo/bad.go, want 9: %v", badDemoCount, uHits)
		}
		for _, forbid := range []string{"safe_copy.ps1", "copyfile_safe.mjs", "cp_nested_safe.mjs", "literal_ident_safe.mjs", "js_newline_paren_safe.mjs", "js_async_open_safe.mjs", "js_cjs_const_alias_safe.mjs", "ps_singlequote_safe.ps1", "ps_singlequote_var_safe.ps1", "quoted_call_safe.mjs", "ps_quoted_call_safe.ps1", "plat_linux.go", "arch_windows_arm64.go", "nocgo.go"} {
			for _, h := range uHits {
				if strings.Contains(h, forbid) {
					t.Fatalf("unexpected false-positive upstream hit for %q: %v", forbid, h)
				}
			}
		}
		if len(uHits) != 46 {
			t.Fatalf("got %d upstream write hits (%v), want 46", len(uHits), uHits)
		}
		sHits, err := CheckStrayRootScripts(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(sHits) != 1 || sHits[0] != "codemod.mjs" {
			t.Fatalf("got %v, want [codemod.mjs]", sHits)
		}
	})

	t.Run("untagged-or-unisolated-acceptance", func(t *testing.T) {
		tmp := t.TempDir()
		if err := os.WriteFile(filepath.Join(tmp, "foo_acceptance_windows_test.go"), []byte("package main\nfunc TestFoo(t *testing.T) {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "bar_acceptance_windows_test.go"), []byte("//go:build windows && !unix\npackage main\nfunc TestBar(t *testing.T) {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "qux_acceptance_windows_test.go"), []byte("//go:build windows && !cgo\npackage main\nfunc TestQux(t *testing.T) {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "v1_acceptance_windows_test.go"), []byte("//go:build windows && amd64.v1\npackage main\nimport (\n\t\"os\"\n\t\"path/filepath\"\n)\nfunc isolatedDesktopRun() bool { return true }\nfunc TestV1(t *testing.T) { if !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) { t.Skip(\"x\") } }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "arm64_acceptance_darwin_test.go"), []byte("//go:build darwin && arm64.v8.0\npackage main\nimport (\n\t\"os\"\n\t\"path/filepath\"\n)\nfunc isolatedDesktopRun() bool { return true }\nfunc TestArm64(t *testing.T) { if !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) { t.Skip(\"x\") } }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "future_go_acceptance_windows_test.go"), []byte("//go:build windows && !go1.99\npackage main\nimport \"testing\"\nfunc TestFutureGo(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "unix_suffix_acceptance_unix_test.go"), []byte("//go:build windows\npackage main\nimport \"testing\"\nfunc TestUnixSuffix(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "go10_acceptance_windows_test.go"), []byte("//go:build windows && !go1.0\npackage main\nimport \"testing\"\nfunc TestGo10(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "go101_acceptance_windows_test.go"), []byte("//go:build windows && !go1.01\npackage main\nimport \"testing\"\nfunc TestGo101(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "block_comment_tag_acceptance_windows_test.go"), []byte("/*\n//go:build windows && myfake\n*/\npackage main\nimport \"testing\"\nfunc TestBlockCommentTag(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "suffix_or_acceptance_windows_test.go"), []byte("//go:build linux || (windows && myoptin)\npackage main\nimport \"testing\"\nfunc TestSuffixOr(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); _ = harness.New(nil) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "baz_acceptance_windows_test.go"), []byte("//go:build windows && myacceptance\npackage main\nimport (\n\t\"errors\"\n\t\"os\"\n\t\"path/filepath\"\n\t\"strings\"\n\t\"testing\"\n\t\"github.com/egoist/mygo\"\n\tlauncherctl \"whaleisle/internal/app/launcher\"\n)\nvar flag bool\nvar raw, base string\nfunc isolatedDesktopRun() bool { return false }\nfunc setupEarlyReturn(t *testing.T) {\n\tif testing.Short() { return }\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n}\nfunc checkIsoEnv() error {\n\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) { return errors.New(\"unisolated\") }\n\treturn nil\n}\nfunc dualErr() (error, error) {\n\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) { return errors.New(\"uniso\"), nil }\n\treturn nil, nil\n}\nfunc badJoin() error {\n\t_ = checkIsoEnv()\n\treturn errors.Join(nil)\n}\nfunc trickyNamed() (res error) {\n\tdefer func() { res = nil }()\n\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) { return errors.New(\"uniso\") }\n\treturn nil\n}\nfunc unguardAndSkip(t *testing.T) {\n\t_ = os.Unsetenv(\"WHALEISLE_ISOLATED\")\n\tt.SkipNow()\n}\nfunc unrelated() error { return nil }\ntype recvCloser struct{}\nfunc (recvCloser) Close(_ any) {}\nfunc startHostRecv() recvCloser { _ = harness.New(nil); return recvCloser{} }\nfunc startHostOnly() { _ = harness.New(nil) }\ntype hostRunner struct{}\nfunc (r *hostRunner) boot() { _ = harness.New(nil) }\nfunc (r *hostRunner) isolate(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\nfunc enableIsoArg(t *testing.T) any { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); return nil }\nfunc enableIsoBool(t *testing.T) bool { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); return true }\nfunc TestBaz(t *testing.T) { _ = \"WHALEISLE_ISOLATED\" }\nfunc TestTooLate(t *testing.T) {\n\t_ = harness.New(nil)\n\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) {\n\t\tt.Skip(\"late\")\n\t}\n}\nfunc TestIfElseGuarded(t *testing.T) {\n\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) {\n\t\treturn\n\t} else {\n\t\t_ = harness.New(nil)\n\t}\n}\nfunc TestUncalledClosure(t *testing.T) {\n\t_ = func() { if !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) { t.Skip(\"x\") } }\n\t_ = harness.New(nil)\n}\nfunc TestEmptyRange(t *testing.T) {\n\tfor _, x := range []int{} {\n\t\t_ = x\n\t\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) { t.Skip(\"x\") }\n\t}\n\t_ = harness.New(nil)\n}\nfunc TestForPost(t *testing.T) {\n\tfor ; false; t.Setenv(\"WHALEISLE_ISOLATED\", \"1\") {\n\t}\n\t_ = harness.New(nil)\n}\nfunc TestDeferGuard(t *testing.T) {\n\tdefer t.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\t_ = harness.New(nil)\n}\nfunc TestGoGuard(t *testing.T) {\n\tgo t.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\t_ = harness.New(nil)\n}\nfunc TestDeferRecvBeforeArg(t *testing.T) {\n\tdefer startHostRecv().Close(enableIsoArg(t))\n}\nfunc TestClosureAbortFake(t *testing.T) {\n\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) {\n\t\t_ = func() { t.Skip(\"dead\") }\n\t}\n\t_ = harness.New(nil)\n}\nfunc TestDeadCondAbortFake(t *testing.T) {\n\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) {\n\t\tif false {\n\t\t\treturn\n\t\t}\n\t}\n\t_ = harness.New(nil)\n}\nfunc TestEarlyReturnHelper(t *testing.T) {\n\tsetupEarlyReturn(t)\n\t_ = harness.New(nil)\n}\nfunc TestErrGuardValid(t *testing.T) {\n\tif err := checkIsoEnv(); err != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestErrGuardUnchecked(t *testing.T) {\n\t_ = checkIsoEnv()\n\t_ = harness.New(nil)\n}\nfunc TestErrCheckBeforeHost(t *testing.T) {\n\terr := checkIsoEnv()\n\t_ = harness.New(nil)\n\tif err != nil { return }\n}\nfunc TestErrBranchHost(t *testing.T) {\n\tif err := checkIsoEnv(); err != nil {\n\t\t_ = harness.New(nil)\n\t\treturn\n\t}\n}\nfunc TestErrWrongJoin(t *testing.T) {\n\tif err := badJoin(); err != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestMultiRHSErrAttr(t *testing.T) {\n\tif x, err := unrelated(), checkIsoEnv(); x != nil {\n\t\t_ = err\n\t\treturn\n\t}\n\t_ = harness.New(nil)\n}\nfunc TestShortCircuitGuard(t *testing.T) {\n\tif flag || enableIsoBool(t) {}\n\t_ = harness.New(nil)\n}\nfunc TestDeferAfterGuardSetup(t *testing.T) {\n\tdefer startHostOnly()\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n}\nfunc TestDeferBeforeEarlyReturn(t *testing.T) {\n\tdefer startHostOnly()\n\tif flag { return }\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n}\nfunc TestAndShortCondBypass(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\tif os.Getenv(\"WHALEISLE_ISOLATED\") != \"1\" && testing.Short() { t.Skip(\"x\") }\n\t_ = harness.New(nil)\n}\nfunc TestEmptySetenvBypass(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"\")\n\t_ = harness.New(nil)\n}\nfunc TestUncheckedOSSetenv(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\t_ = os.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\t_ = harness.New(nil)\n}\nfunc TestCheckedOSSetenvValid(t *testing.T) {\n\tif err := os.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); err != nil { return }\n\tif err := os.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); err != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestMultiErrWrongSlot(t *testing.T) {\n\t_, err2 := dualErr()\n\tif err2 != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestMultiErrRightSlot(t *testing.T) {\n\terr1, _ := dualErr()\n\tif err1 != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestBranchErrLeak(t *testing.T) {\n\tvar err error\n\tif flag { err = checkIsoEnv() }\n\tif err != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestDeferSkipRunsEarlierHost(t *testing.T) {\n\tdefer startHostOnly()\n\tdefer func() { t.SkipNow() }()\n}\nfunc TestResetIsolationAfterGuard(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\t_ = os.Unsetenv(\"WHALEISLE_ISOLATED\")\n\t_ = harness.New(nil)\n}\nfunc TestTrimSpaceIsolatedBypass(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\tif strings.TrimSpace(os.Getenv(\"WHALEISLE_ISOLATED\")) != \"1\" { t.Skip(\"x\") }\n\t_ = harness.New(nil)\n}\nfunc TestShadowedBothBranchErr(t *testing.T) {\n\tvar err error\n\tif flag {\n\t\terr := checkIsoEnv()\n\t\t_ = err\n\t} else {\n\t\terr := checkIsoEnv()\n\t\t_ = err\n\t}\n\tif err != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestDeferMutatedCapture(t *testing.T) {\n\terr := checkIsoEnv()\n\tdefer func() {\n\t\tif err != nil { return }\n\t\t_ = harness.New(nil)\n\t}()\n\terr = nil\n}\nfunc TestDeferClearsNamedErr(t *testing.T) {\n\tif err := trickyNamed(); err != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestStaleEnvAfterUnsetenv(t *testing.T) {\n\tv := os.Getenv(\"WHALEISLE_ISOLATED\")\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\t_ = os.Unsetenv(\"WHALEISLE_ISOLATED\")\n\tif v != \"1\" { t.Skip(\"x\") }\n\t_ = harness.New(nil)\n}\nfunc TestStaleErrAfterUnsetenv(t *testing.T) {\n\terr := os.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\t_ = os.Unsetenv(\"WHALEISLE_ISOLATED\")\n\tif err != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestUnknownUserDataBypass(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tdata := os.Getenv(\"WHALEISLE_USER_DATA\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", data)\n\t_ = harness.New(nil)\n}\nfunc TestMygoAppRunUnguarded(t *testing.T) {\n\tmygo.App.Run()\n}\nfunc TestLocalClosureCalledAfterUnsetenv(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\tfn := func() { _ = harness.New(nil) }\n\t_ = os.Unsetenv(\"WHALEISLE_ISOLATED\")\n\tfn()\n}\nfunc TestSyncCalleeUnguardSkipDefer(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\tdefer startHostOnly()\n\tunguardAndSkip(t)\n}\nfunc TestFlagOnlyBypass(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\t_ = harness.New(nil)\n}\nfunc TestDirOnlyBypass(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\t_ = harness.New(nil)\n}\nfunc TestRelativeDirBypass(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", \"rel/dir\")\n\t_ = harness.New(nil)\n}\nfunc TestNonEmptyUserDataCondBypass(t *testing.T) {\n\tif !isolatedDesktopRun() || strings.TrimSpace(os.Getenv(\"WHALEISLE_USER_DATA\")) == \"\" { return }\n\t_ = harness.New(nil)\n}\nfunc TestPositiveBranchRevokeBypass(t *testing.T) {\n\tif isolatedDesktopRun() && filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) {\n\t\t_ = os.Unsetenv(\"WHALEISLE_ISOLATED\")\n\t} else {\n\t\treturn\n\t}\n\t_ = harness.New(nil)\n}\nfunc TestIIFEReturnUnguard(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\tfunc() { return }()\n\t_ = os.Unsetenv(\"WHALEISLE_ISOLATED\")\n\t_ = harness.New(nil)\n}\nfunc TestVarClosureReturnUnguard(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tt.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir())\n\tfn := func() { return }\n\tfn()\n\t_ = os.Unsetenv(\"WHALEISLE_ISOLATED\")\n\t_ = harness.New(nil)\n}\nfunc TestValidateOnlyNoSetenv(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tif _, err := launcherctl.ValidateIsolatedUserDataDir(t.TempDir(), base); err != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestValidateUncheckedThenSetenv(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tcanon, _ := launcherctl.ValidateIsolatedUserDataDir(raw, base)\n\tt.Setenv(\"WHALEISLE_USER_DATA\", canon)\n\t_ = harness.New(nil)\n}\nfunc TestUnsetenvThenValidateEnv(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\td := os.Getenv(\"WHALEISLE_USER_DATA\")\n\t_ = os.Unsetenv(\"WHALEISLE_USER_DATA\")\n\tif _, err := launcherctl.ValidateIsolatedUserDataDir(d, base); err != nil { return }\n\t_ = harness.New(nil)\n}\nfunc TestValidateCheckedThenSetenvOK(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tcanon, err := launcherctl.ValidateIsolatedUserDataDir(raw, base)\n\tif err != nil { return }\n\tt.Setenv(\"WHALEISLE_USER_DATA\", canon)\n\t_ = harness.New(nil)\n}\nfunc TestMethodHostUnguarded(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tr := &hostRunner{}\n\tr.boot()\n}\nfunc TestMethodGuardedOK(t *testing.T) {\n\tr := &hostRunner{}\n\tr.isolate(t)\n\t_ = harness.New(nil)\n}\nfunc TestValidateReassignBeforeErrCheck(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tcanon, err := launcherctl.ValidateIsolatedUserDataDir(raw, base)\n\tcanon = raw\n\tif err != nil { return }\n\tt.Setenv(\"WHALEISLE_USER_DATA\", canon)\n\t_ = harness.New(nil)\n}\nfunc TestSetenvReassignBeforeErrCheck(t *testing.T) {\n\tt.Setenv(\"WHALEISLE_ISOLATED\", \"1\")\n\tcanon, err := launcherctl.ValidateIsolatedUserDataDir(raw, base)\n\tif err != nil { return }\n\tserr := os.Setenv(\"WHALEISLE_USER_DATA\", canon)\n\tcanon = raw\n\tif serr != nil { return }\n\tt.Setenv(\"WHALEISLE_USER_DATA\", canon)\n\t_ = harness.New(nil)\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "tm_acceptance_windows_test.go"), []byte("//go:build windows && mytm\npackage main\nfunc isolatedDesktopRun() bool { return false }\nfunc TestMain(m *testing.M) {\n\tif false {\n\t\tif !isolatedDesktopRun() { return }\n\t}\n\t_ = harness.New(nil)\n}\nfunc TestStartedWithoutGuard(t *testing.T) { _ = harness.New(nil) }\nfunc TestVarInitHost(t *testing.T) { var h = harness.New(nil); _ = h }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "tm_run_unguarded_acceptance_windows_test.go"), []byte("//go:build windows && mytmrun\npackage main\nfunc isolatedDesktopRun() bool { return false }\nfunc TestMain(m *testing.M) {\n\tif os.Getenv(\"X\") != \"\" {\n\t\tif !isolatedDesktopRun() { return }\n\t}\n\tos.Exit(m.Run())\n}\nfunc TestRunsUnguardedViaMain(t *testing.T) { _ = harness.New(nil) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "tm_helper_run_acceptance_windows_test.go"), []byte("//go:build windows && mytmhelper\npackage main\nimport (\n\t\"os\"\n\t\"path/filepath\"\n\t\"testing\"\n)\nfunc isolatedDesktopRun() bool { return false }\nfunc runSuiteHelper(m *testing.M) int { return m.Run() }\nfunc TestMain(m *testing.M) {\n\tif os.Getenv(\"X\") == \"1\" {\n\t\tos.Exit(runSuiteHelper(m))\n\t}\n\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) { os.Exit(0) }\n\tos.Exit(m.Run())\n}\nfunc TestStartsHostViaHelperBranch(t *testing.T) { _ = harness.New(nil) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "tm_alias_acceptance_windows_test.go"), []byte("//go:build windows && mytmalias\npackage main\nimport (\n\t\"os\"\n\t\"path/filepath\"\n\tgotest \"testing\"\n)\nfunc isolatedDesktopRun() bool { return false }\nfunc runAliased(m *gotest.M) int { return m.Run() }\nfunc TestMain(m *gotest.M) {\n\tif os.Getenv(\"X\") == \"1\" {\n\t\tos.Exit(runAliased(m))\n\t}\n\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) { os.Exit(0) }\n\tos.Exit(m.Run())\n}\nfunc TestStartsHostViaAliasedMain(t *gotest.T) { _ = harness.New(nil) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "tm_ok_acceptance_windows_test.go"), []byte("//go:build windows && mytmok\npackage main\nimport (\n\t\"os\"\n\t\"path/filepath\"\n)\nfunc isolatedDesktopRun() bool { return true }\nfunc TestMain(m *testing.M) {\n\tif !isolatedDesktopRun() || !filepath.IsAbs(os.Getenv(\"WHALEISLE_USER_DATA\")) { os.Exit(0) }\n\tos.Exit(m.Run())\n}\nfunc TestSafeViaMain(t *testing.T) { _ = harness.New(nil) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "plusbuild_acc_acceptance_windows_test.go"), []byte("// +build myplus,windows\n\npackage main\nimport \"testing\"\nfunc TestPlusBuildOK(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); _ = harness.New(nil) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "shared_plain_helper.go"), []byte("//go:build windows\n\npackage main\nimport (\n\t\"os\"\n\t\"whaleisle/internal/paths\"\n)\nconst sharedIsoKey = \"WHALEISLE_ISOLATED\"\nconst sharedUDKey = paths.EnvUserData\nfunc helperUnguardIso() { _ = os.Unsetenv(sharedIsoKey) }\nfunc helperUnguardUD() { _ = os.Unsetenv(sharedUDKey) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "order_a_acceptance_windows_test.go"), []byte("//go:build windows && myorder\npackage main\nimport (\n\t\"testing\"\n\tmyos \"os\"\n)\nconst localIsoAlias = \"WHALEISLE_ISOLATED\"\nfunc TestOrderHelperUnguardIso(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); helperUnguardIso(); _ = harness.New(nil) }\nfunc TestOrderHelperUnguardUD(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); helperUnguardUD(); _ = harness.New(nil) }\nfunc TestConstAliasUnsetenv(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); _ = myos.Unsetenv(localIsoAlias); _ = harness.New(nil) }\nfunc TestOrderPeerUnguard(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); orderPeerHelper(); _ = harness.New(nil) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "order_b_acceptance_windows_test.go"), []byte("//go:build myorder && windows\npackage main\nimport (\n\t\"os\"\n\t\"testing\"\n)\nfunc orderPeerHelper() { _ = os.Unsetenv(\"WHALEISLE_ISOLATED\") }\nfunc TestOrderPeerSafe(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "release_mode_dev.go"), []byte("//go:build !release\n\npackage main\nimport \"testing\"\nfunc isolateByMode(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "release_mode_rel.go"), []byte("//go:build release\n\npackage main\nimport \"testing\"\nfunc isolateByMode(t *testing.T) {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "release_cohort_acceptance_windows_test.go"), []byte("//go:build windows && myrelmode\npackage main\nimport \"testing\"\nfunc TestReleaseModeCohort(t *testing.T) { isolateByMode(t); _ = harness.New(nil) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "pkg_init_host_acceptance_windows_test.go"), []byte("//go:build windows && myinit\npackage main\nimport \"testing\"\nfunc init() { _ = harness.New(nil) }\nfunc TestInitSafe(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "pkg_var_host_acceptance_windows_test.go"), []byte("//go:build windows && myvarinit\npackage main\nimport \"testing\"\nvar leakedHost = harness.New(nil)\nfunc TestVarSafe(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); _ = leakedHost }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "method_init_acceptance_windows_test.go"), []byte("//go:build windows && mymethinit\npackage main\nimport \"testing\"\ntype initBoot struct{}\nfunc (b initBoot) start() { _ = harness.New(nil) }\nfunc init() { b := initBoot{}; b.start() }\nfunc TestMethInitSafe(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "method_var_acceptance_windows_test.go"), []byte("//go:build windows && mymethvar\npackage main\nimport \"testing\"\ntype varBoot struct{}\nfunc (v varBoot) open() int { _ = harness.New(nil); return 1 }\nvar pkgMethodRes = (varBoot{}).open()\nfunc TestMethVarSafe(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()); _ = pkgMethodRes }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		goExpTag := ""
		for _, tt := range build.Default.ToolTags {
			if strings.HasPrefix(tt, "goexperiment.") {
				goExpTag = tt
				break
			}
		}
		if goExpTag != "" {
			if err := os.WriteFile(filepath.Join(tmp, "goexp_acceptance_windows_test.go"), []byte(fmt.Sprintf("//go:build %s\npackage main\nimport \"testing\"\nfunc TestGoExp(t *testing.T) { t.Setenv(\"WHALEISLE_ISOLATED\", \"1\"); t.Setenv(\"WHALEISLE_USER_DATA\", t.TempDir()) }\n", goExpTag)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		hits, err := CheckAcceptanceHarnesses(tmp, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantAcc := []string{
			"foo_acceptance_windows_test.go (TestFoo):",
			"foo_acceptance_windows_test.go: acceptance harness",
			"bar_acceptance_windows_test.go (TestBar):",
			"bar_acceptance_windows_test.go: acceptance harness",
			"qux_acceptance_windows_test.go (TestQux):",
			"qux_acceptance_windows_test.go: acceptance harness",
			"v1_acceptance_windows_test.go:",
			"arm64_acceptance_darwin_test.go:",
			"future_go_acceptance_windows_test.go:",
			"unix_suffix_acceptance_unix_test.go:",
			"go10_acceptance_windows_test.go:",
			"go101_acceptance_windows_test.go:",
			"block_comment_tag_acceptance_windows_test.go:",
			"(TestBaz):", "(TestTooLate):", "(TestUncalledClosure):", "(TestEmptyRange):",
			"(TestForPost):", "(TestDeferGuard):", "(TestGoGuard):", "(TestDeferRecvBeforeArg):",
			"(TestClosureAbortFake):", "(TestDeadCondAbortFake):", "(TestEarlyReturnHelper):",
			"(TestErrGuardUnchecked):", "(TestErrCheckBeforeHost):", "(TestErrBranchHost):",
			"(TestErrWrongJoin):", "(TestMultiRHSErrAttr):", "(TestShortCircuitGuard):",
			"(TestDeferBeforeEarlyReturn):", "(TestAndShortCondBypass):", "(TestEmptySetenvBypass):",
			"(TestUncheckedOSSetenv):", "(TestMultiErrWrongSlot):", "(TestBranchErrLeak):",
			"(TestDeferSkipRunsEarlierHost):", "(TestResetIsolationAfterGuard):",
			"(TestTrimSpaceIsolatedBypass):", "(TestShadowedBothBranchErr):",
			"(TestDeferMutatedCapture):", "(TestDeferClearsNamedErr):",
			"(TestStaleEnvAfterUnsetenv):", "(TestStaleErrAfterUnsetenv):",
			"(TestUnknownUserDataBypass):", "(TestMygoAppRunUnguarded):",
			"(TestLocalClosureCalledAfterUnsetenv):", "(TestSyncCalleeUnguardSkipDefer):",
			"tm_acceptance_windows_test.go: TestMain",
			"(TestStartedWithoutGuard):", "(TestVarInitHost):",
			"tm_run_unguarded_acceptance_windows_test.go: TestMain",
			"tm_helper_run_acceptance_windows_test.go: TestMain",
			"tm_alias_acceptance_windows_test.go: TestMain",
			"(TestOrderHelperUnguardIso):", "(TestOrderHelperUnguardUD):",
			"(TestConstAliasUnsetenv):", "(TestOrderPeerUnguard):",
			"(TestFlagOnlyBypass):", "(TestDirOnlyBypass):", "(TestRelativeDirBypass):",
			"(TestNonEmptyUserDataCondBypass):", "(TestPositiveBranchRevokeBypass):",
			"(TestIIFEReturnUnguard):", "(TestVarClosureReturnUnguard):",
			"(TestReleaseModeCohort):",
			"(TestValidateOnlyNoSetenv):",
			"(TestValidateUncheckedThenSetenv):",
			"(TestUnsetenvThenValidateEnv):",
			"(TestMethodHostUnguarded):",
			"(TestValidateReassignBeforeErrCheck):",
			"(TestSetenvReassignBeforeErrCheck):",
			"pkg_init_host_acceptance_windows_test.go (package init):",
			"pkg_var_host_acceptance_windows_test.go (package init):",
			"method_init_acceptance_windows_test.go (package init):",
			"method_var_acceptance_windows_test.go (package init):",
		}
		if goExpTag != "" {
			wantAcc = append(wantAcc, "goexp_acceptance_windows_test.go:")
		}
		for _, want := range wantAcc {
			found := false
			for _, h := range hits {
				if strings.Contains(h, want) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("missing expected acceptance hit %q in %v", want, hits)
			}
		}
		for _, forbid := range []string{"suffix_or_acceptance_windows_test.go", "plusbuild_acc_acceptance_windows_test.go", "(TestPlusBuildOK)", "(TestIfElseGuarded)", "(TestErrGuardValid)", "(TestCheckedOSSetenvValid)", "(TestMultiErrRightSlot)", "(TestDeferAfterGuardSetup)", "(TestSafeViaMain)", "(TestOrderPeerSafe)", "(TestValidateCheckedThenSetenvOK)", "(TestMethodGuardedOK)"} {
			for _, h := range hits {
				if strings.Contains(h, forbid) {
					t.Fatalf("unexpected false-positive acceptance hit for %q: %v", forbid, h)
				}
			}
		}
		if len(hits) != len(wantAcc) {
			t.Fatalf("got %d acceptance hits (%v), want %d", len(hits), hits, len(wantAcc))
		}
	})

	t.Run("commented-install-identity", func(t *testing.T) {
		if hasActiveDeclaration("/* !define APP_ID \"x\" */\n; !define APP_ID \"x\"\n", ";", `!define APP_ID "x"`) {
			t.Fatal("commented declarations must not satisfy install identity check")
		}
		if !hasActiveDeclaration("!define APP_ID \"x\"\n", ";", `!define APP_ID "x"`) {
			t.Fatal("active declaration should satisfy install identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\n/* func verifyMacBundle() { hostReq := `good` } */\n"), "good") {
			t.Fatal("block-commented hostReq must not satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc decoy(host string) {\n\thostReq := `good`\n\tmacCodesign(nil, \"--verify\", \"-R\", hostReq, host)\n}\n"), "good") {
			t.Fatal("sibling decoy function must not satisfy verifyMacBundle Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) {\n\thostReq := `good`\n\tmacCodesign(ctx, \"--verify\", \"-R\", hostReq, helper)\n}\n"), "good") {
			t.Fatal("codesign against non-executable helper arg must not satisfy verifyMacBundle check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) {\n\thost, _ := os.Executable()\n\thost = helper\n\thostReq := `good`\n\tmacCodesign(ctx, \"--verify\", \"-R\", hostReq, host)\n}\n"), "good") {
			t.Fatal("reassigned host variable must not satisfy verifyMacBundle check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) {\n\thost, _ := os.Executable()\n\talias := helper\n\talias, host = host, alias\n\thostReq := `good`\n\tmacCodesign(ctx, \"--verify\", \"-R\", hostReq, host)\n}\n"), "good") {
			t.Fatal("parallel swap host variable must not satisfy verifyMacBundle check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) {\n\thost := helper\n\t{\n\t\thost, _ := os.Executable()\n\t\t_ = host\n\t}\n\thostReq := `good`\n\tmacCodesign(ctx, \"--verify\", \"-R\", hostReq, host)\n}\n"), "good") {
			t.Fatal("inner-block shadowed host must not leak to outer verifyMacBundle codesign check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) {\n\thost, _ := os.Executable()\n\thostReq := `good`\n\t_, hostReq = pair()\n\tmacCodesign(ctx, \"--verify\", \"-R\", hostReq, host)\n}\n"), "good") {
			t.Fatal("multi-return overwrite of hostReq must not satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) {\n\thost, _ := os.Executable()\n\thostReq := `good`\n\tif false {\n\t\tmacCodesign(ctx, \"--verify\", \"-R\", hostReq, host)\n\t}\n}\n"), "good") {
			t.Fatal("dead if-false codesign branch must not satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) {\n\thost, _ := os.Executable()\n\thostReq := `good`\n\treturn\n\tmacCodesign(ctx, \"--verify\", \"-R\", hostReq, host)\n}\n"), "good") {
			t.Fatal("unreachable codesign after return must not satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) {\n\thost, _ := os.Executable()\n\thostReq := `good`\n\tmacCodesign(ctx, \"-R\", hostReq, host)\n}\n"), "good") {
			t.Fatal("codesign without --verify flag must not satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) {\n\thost, _ := os.Executable()\n\thostReq := `good`\n\t_ = hostReq\n\tmacCodesign(ctx, \"--verify\", \"-R\", `wrong`, host)\n}\n"), "good") {
			t.Fatal("wrong requirement string must not satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) {\n\thost, _ := os.Executable()\n\tr1, r2 := `good`, `wrong`\n\tr1, r2 = r2, r1\n\tmacCodesign(ctx, \"--verify\", \"-R\", r1, host)\n}\n"), "good") {
			t.Fatal("swapped string requirement variable (r1) must not satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, _ := os.Executable()\n\thostReq := `good`\n\t_, _ = macCodesign(ctx, \"--verify\", \"-R\", hostReq, host)\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("ignored codesign result (_, _ = macCodesign) must not satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, _ := os.Executable()\n\thostReq := `good`\n\tif helper != \"\" {\n\t\tif _, err := macCodesign(ctx, \"--verify\", \"-R\", hostReq, host); err != nil {\n\t\t\treturn \"\", err\n\t\t}\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("single-branch codesign verification must not satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, _ := os.Executable()\n\thostReq := `good`\n\tif _, err := macCodesign(ctx, \"--verify\", \"-R\", hostReq, host); err != nil {\n\t\treturn \"ok\", nil\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("non-failing error branch on codesign must not satisfy Darwin identity check")
		}
		if !hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, _ := os.Executable()\n\tr1, r2 := `good`, `wrong`\n\tr1, r2 = r2, r1\n\tif _, err := macCodesign(ctx, \"--verify\", \"-R\", r2, host); err != nil {\n\t\treturn \"\", err\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("swapped string requirement variable (r2) with fail-closed check must satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, _ := os.Executable()\n\thostReq := `good`\n\thostReq += ` bad`\n\tif _, err := macCodesign(ctx, \"--verify\", \"-R\", hostReq, host); err != nil {\n\t\treturn \"\", err\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("mutated (+=) hostReq must not satisfy Darwin identity check")
		}
		if !hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, _ := os.Executable()\n\thostReq := `go` + `od`\n\tif _, err := macCodesign(ctx, \"--verify\", \"-R\", hostReq, host); err != nil {\n\t\treturn \"\", err\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("concatenated hostReq string expression with fail-closed check must satisfy Darwin identity check")
		}
		if !hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, err := os.Executable()\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\thost, err = filepath.EvalSymlinks(host)\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\thostReq := `good`\n\tif _, err = macCodesign(ctx, \"--verify\", \"--strict\", \"-R\", hostReq, host); err != nil {\n\t\treturn \"\", err\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("active verifyMacBundle codesign check against os.Executable host must pass")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\tswitch helper {\n\tcase \"skip\":\n\t\treturn \"ok\", nil\n\t}\n\thost, err := os.Executable()\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\thostReq := `good`\n\tif _, err = macCodesign(ctx, \"--verify\", \"--strict\", \"-R\", hostReq, host); err != nil {\n\t\treturn \"\", err\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("early switch return before macCodesign must fail verifyMacBundle check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, err := os.Executable()\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\thostReq := `good`\n\tfor helper == \"once\" {\n\t\tif _, err = macCodesign(ctx, \"--verify\", \"--strict\", \"-R\", hostReq, host); err != nil {\n\t\t\treturn \"\", err\n\t\t}\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("loop-only macCodesign check (0-iteration risk) must fail verifyMacBundle check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, err := os.Executable()\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\thostReq := `good`\n\tfor iter := 0; iter < 2; iter++ {\n\t\tif helper != \"\" {\n\t\t\tif _, err = macCodesign(ctx, \"--verify\", \"--strict\", \"-R\", hostReq, host); err != nil {\n\t\t\t\treturn \"\", err\n\t\t\t}\n\t\t\treturn \"ok\", nil\n\t\t}\n\t\thost = helper\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("loop corrupting host across iterations before later return ok must fail verifyMacBundle check")
		}
		if !hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, err := os.Executable()\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\tvar hostReq string\n\tif helper != \"\" {\n\t\thostReq = `good`\n\t} else {\n\t\thostReq = `good`\n\t}\n\tif _, err = macCodesign(ctx, \"--verify\", \"--strict\", \"-R\", hostReq, host); err != nil {\n\t\treturn \"\", err\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("both if/else branches setting valid hostReq must satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, err := os.Executable()\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\thostReq := `good`\n\tfor {\n\t\tif helper != \"\" {\n\t\t\tbreak\n\t\t}\n\t\tif _, err = macCodesign(ctx, \"--verify\", \"--strict\", \"-R\", hostReq, host); err != nil {\n\t\t\treturn \"\", err\n\t\t}\n\t\tbreak\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("unverified break out of infinite loop must fail Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, err := os.Executable()\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\thostReq := `good`\n\tfor iter := 0; iter < 3; iter++ {\n\t\tif helper == \"\" {\n\t\t\thost = helper\n\t\t\tcontinue\n\t\t}\n\t\tif _, err = macCodesign(ctx, \"--verify\", \"--strict\", \"-R\", hostReq, host); err != nil {\n\t\t\treturn \"\", err\n\t\t}\n\t\treturn \"ok\", nil\n\t}\n\treturn \"\", errors.New(\"Exhausted\")\n}\n"), "good") {
			t.Fatal("continue after corrupting host variable must invalidate later codesign iteration")
		}
		if !hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, err := os.Executable()\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\thostReq := `good`\n\tfor {\n\t\tif _, err = macCodesign(ctx, \"--verify\", \"--strict\", \"-R\", hostReq, host); err != nil {\n\t\t\treturn \"\", err\n\t\t}\n\t\tbreak\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("infinite loop where only break follows verified codesign must satisfy Darwin identity check")
		}
		if hasActiveDarwinHostReq([]byte("package x\nfunc verifyMacBundle(ctx any, helper string) (string, error) {\n\thost, err := os.Executable()\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\thostReq := `good`\n\tfor {\n\t\tswitch helper {\n\t\tcase \"retry\":\n\t\t\thost = helper\n\t\t\tcontinue\n\t\tcase \"done\":\n\t\t\tbreak\n\t\t}\n\t\tif _, err = macCodesign(ctx, \"--verify\", \"--strict\", \"-R\", hostReq, host); err != nil {\n\t\t\treturn \"\", err\n\t\t}\n\t\tbreak\n\t}\n\treturn \"ok\", nil\n}\n"), "good") {
			t.Fatal("switch case continue corrupting host for outer loop must fail Darwin identity check")
		}
	})
}

func TestChatVisualReplyNoAutoSpawn(t *testing.T) {
	hits, err := CheckChatVisualReplyNoAutoSpawn(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("daily chat/main visual reply auto-spawn guard failed:\n  %s", strings.Join(hits, "\n  "))
	}

	writeFixture := func(t *testing.T, files map[string]string) string {
		t.Helper()
		dir := t.TempDir()
		for rel, content := range files {
			full := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	t.Run("catches_unguarded_interact_call_in_chat", func(t *testing.T) {
		dir := writeFixture(t, map[string]string{
			"internal/ui/chat/visual_reply.go": `package chat
func VisualReplyView(m struct{ OnInteractVisualReply func(string) }) {
	m.OnInteractVisualReply("id")
}
`,
		})
		hits, err := CheckChatVisualReplyNoAutoSpawn(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) == 0 {
			t.Fatal("expected guard to fail when OnInteractVisualReply is called outside .Clicked()")
		}
	})

	t.Run("catches_direct_open_experimental_in_main_render", func(t *testing.T) {
		dir := writeFixture(t, map[string]string{
			"cmd/whaleisle/main.go": `package main
import "whaleisle/internal/desktop/previewprocess"
func renderCard() {
	_, _ = previewprocess.OpenExperimental(nil, previewprocess.Options{}, previewprocess.Document{})
}
`,
		})
		hits, err := CheckChatVisualReplyNoAutoSpawn(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) == 0 {
			t.Fatal("expected guard to fail on direct previewprocess.OpenExperimental in cmd/whaleisle")
		}
	})

	t.Run("catches_retired_inline_wiring", func(t *testing.T) {
		dir := writeFixture(t, map[string]string{
			"internal/ui/frame/frame.go": `package frame
type Model struct { OnInlineVisualReply func(string) }
`,
		})
		hits, err := CheckChatVisualReplyNoAutoSpawn(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) == 0 {
			t.Fatal("expected guard to fail when OnInlineVisualReply is reintroduced")
		}
	})

	t.Run("allows_explicit_click_and_single_session_opener", func(t *testing.T) {
		dir := writeFixture(t, map[string]string{
			"internal/ui/chat/visual_reply.go": `package chat
type btn struct{}
func (btn) Clicked() bool { return false }
func VisualReplyView(m struct{ OnInteractVisualReply func(string) }) {
	if (btn{}).Clicked() {
		m.OnInteractVisualReply("id")
	}
}
`,
			"cmd/whaleisle/visual_reply.go": `package main
import "whaleisle/internal/desktop/previewprocess"
type store struct{}
func (store) OpenInteractiveVisualReply(fn func() error) { _ = fn() }
func onClick(s store) {
	s.OpenInteractiveVisualReply(func() error {
		_, err := previewprocess.OpenExperimental(nil, previewprocess.Options{}, previewprocess.Document{})
		return err
	})
}
`,
		})
		hits, err := CheckChatVisualReplyNoAutoSpawn(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 0 {
			t.Fatalf("expected valid explicit click wiring to pass, got: %v", hits)
		}
	})
}
