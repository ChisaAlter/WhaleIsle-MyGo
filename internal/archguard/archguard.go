// Package archguard enforces repository architectural boundaries, retired-package
// guards, install-identity alignment, upstream read-only protection, acceptance
// harness isolation tags, and repo-root cleanliness in code rather than prose.
package archguard

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// RetiredPaths lists removed legacy subsystems and paths that must never be
// re-introduced or imported by production Go code.
var RetiredPaths = []string{
	"internal/desktop/pluginui",
	"internal/pad",
	"internal/ui/pad",
	"internal/harness/warmup.go",
}

// ImportViolation records one disallowed cross-layer package import.
type ImportViolation struct {
	FromPkg string
	File    string
	ToPkg   string
	Reason  string
}

func (v ImportViolation) Key() string {
	return v.FromPkg + " -> " + v.ToPkg
}

func (v ImportViolation) String() string {
	return fmt.Sprintf("%s (%s) -> %s: %s", v.FromPkg, v.File, v.ToPkg, v.Reason)
}

func hasPrefixOrExact(imp, prefix string) bool {
	return imp == prefix || strings.HasPrefix(imp, prefix+"/")
}

// CheckLayerImports inspects production Go files under internal/{dsh,app,store,ui}
// in repoRoot and returns hard violations (forbidden unconditionally) plus
// ratcheted UI-to-platform imports (tracked in testdata/ui_import_baseline.txt).
func CheckLayerImports(repoRoot string) (hard []ImportViolation, uiRatchet []ImportViolation, err error) {
	const modPrefix = "whaleisle/"
	type layerCheck struct {
		dir     string
		layer   string
		forbid  []string
		ratchet []string
	}
	checks := []layerCheck{
		{
			dir:   filepath.Join(repoRoot, "internal", "dsh"),
			layer: "dsh",
			forbid: []string{
				modPrefix + "internal/ui",
				modPrefix + "internal/store",
				modPrefix + "internal/app",
				modPrefix + "internal/harness",
				modPrefix + "cmd",
			},
		},
		{
			dir:   filepath.Join(repoRoot, "internal", "app"),
			layer: "app",
			forbid: []string{
				modPrefix + "cmd",
			},
		},
		{
			dir:   filepath.Join(repoRoot, "internal", "store"),
			layer: "store",
			forbid: []string{
				modPrefix + "internal/app",
				modPrefix + "cmd",
				modPrefix + "internal/ui",
			},
		},
		{
			dir:   filepath.Join(repoRoot, "internal", "ui"),
			layer: "ui",
			forbid: []string{
				modPrefix + "internal/app",
				modPrefix + "cmd",
				modPrefix + "internal/desktop/pluginslots",
			},
			ratchet: []string{
				modPrefix + "internal/harness",
				modPrefix + "internal/desktop/webview",
				modPrefix + "internal/desktop/git",
				modPrefix + "internal/desktop/importer",
				modPrefix + "internal/credentials",
			},
		},
	}

	fset := token.NewFileSet()
	for _, lc := range checks {
		if _, statErr := os.Stat(lc.dir); os.IsNotExist(statErr) {
			continue
		}
		walkErr := filepath.WalkDir(lc.dir, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			f, parseErr := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
			if parseErr != nil {
				return parseErr
			}
			relDir, relErr := filepath.Rel(repoRoot, filepath.Dir(p))
			if relErr != nil {
				return relErr
			}
			fromPkg := modPrefix + filepath.ToSlash(relDir)
			relFile, _ := filepath.Rel(repoRoot, p)
			relFile = filepath.ToSlash(relFile)

			for _, spec := range f.Imports {
				imp, unqErr := strconv.Unquote(spec.Path.Value)
				if unqErr != nil {
					continue
				}
				for _, forbid := range lc.forbid {
					if !hasPrefixOrExact(imp, forbid) {
						continue
					}
					if lc.layer == "store" && imp == modPrefix+"internal/ui/i18n" {
						continue
					}
					hard = append(hard, ImportViolation{
						FromPkg: fromPkg,
						File:    relFile,
						ToPkg:   imp,
						Reason:  fmt.Sprintf("layer %s must not import %s", lc.layer, forbid),
					})
				}
				for _, rat := range lc.ratchet {
					if hasPrefixOrExact(imp, rat) {
						uiRatchet = append(uiRatchet, ImportViolation{
							FromPkg: fromPkg,
							File:    relFile,
							ToPkg:   imp,
							Reason:  "UI layer must not grow direct platform/harness coupling; move orchestration into internal/app",
						})
					}
				}
			}
			return nil
		})
		if walkErr != nil {
			return nil, nil, walkErr
		}
	}
	return hard, uiRatchet, nil
}

// CheckRetiredImports scans production Go files under repoRoot for imports of
// retired packages or existence of retired paths on disk.
func CheckRetiredImports(repoRoot string) ([]string, error) {
	var hits []string
	for _, rel := range RetiredPaths {
		if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(rel))); err == nil {
			hits = append(hits, "retired path exists: "+rel)
		}
	}

	retiredImports := []string{
		"whaleisle/internal/desktop/pluginui",
		"whaleisle/internal/pad",
		"whaleisle/internal/ui/pad",
	}
	fset := token.NewFileSet()
	err := walkProductionGoFiles(repoRoot, func(p, rel string) error {
		f, parseErr := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, spec := range f.Imports {
			imp, unqErr := strconv.Unquote(spec.Path.Value)
			if unqErr != nil {
				continue
			}
			for _, r := range retiredImports {
				if hasPrefixOrExact(imp, r) {
					hits = append(hits, rel+" imports retired package "+imp)
				}
			}
		}
		return nil
	})
	sort.Strings(hits)
	return hits, err
}

// CheckUpstreamReadOnly scans production Go files and build/packaging scripts
// to verify nothing writes, deletes, or installs into Deepseek-Harness-Desktop
// or reference/electron.
func CheckUpstreamReadOnly(repoRoot string) ([]string, error) {
	var hits []string
	writeSignals := []string{
		"os.WriteFile", "os.Create", "os.Mkdir", "os.Remove", "os.Rename",
		"WriteAllText", "WriteAllBytes", "Set-Content", "Out-File", "Add-Content",
		"Remove-Item", "Copy-Item", "New-Item", "Move-Item", "robocopy",
		"writeFile", "rmSync", "mkdirSync", "InstallDir",
	}

	checkLines := func(rel string, src string) {
		for idx, line := range strings.Split(src, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "throw ") {
				continue
			}
			if strings.Contains(line, `C:\AI\Deepseek-Harness-Desktop`) || strings.Contains(line, `C:/AI/Deepseek-Harness-Desktop`) {
				hits = append(hits, fmt.Sprintf("%s:%d hardcodes local upstream repo path", rel, idx+1))
				continue
			}
			touchesUpstream := strings.Contains(line, "Deepseek-Harness-Desktop") || strings.Contains(line, "reference/electron") || strings.Contains(line, `reference\electron`)
			if !touchesUpstream {
				continue
			}
			for _, sig := range writeSignals {
				if strings.Contains(line, sig) {
					hits = append(hits, fmt.Sprintf("%s:%d mixes upstream target with write operation %s", rel, idx+1, sig))
				}
			}
		}
	}

	if err := walkProductionGoFiles(repoRoot, func(p, rel string) error {
		if strings.HasPrefix(rel, "internal/archguard/") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		checkLines(rel, string(raw))
		fset := token.NewFileSet()
		f, parseErr := parser.ParseFile(fset, p, raw, 0)
		if parseErr != nil {
			return parseErr
		}
		osAliases := map[string]bool{}
		joinAliases := map[string]bool{}
		for _, imp := range f.Imports {
			pVal, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			local := filepath.Base(pVal)
			if imp.Name != nil && imp.Name.Name != "" {
				if imp.Name.Name == "." || imp.Name.Name == "_" {
					continue
				}
				local = imp.Name.Name
			}
			switch pVal {
			case "os":
				osAliases[local] = true
			case "path/filepath", "path":
				joinAliases[local] = true
			}
		}
		if len(osAliases) == 0 {
			return nil
		}
		strBindings := collectStringBindings(f, joinAliases)
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkgIdent, ok := sel.X.(*ast.Ident)
			if !ok || !osAliases[pkgIdent.Name] {
				return true
			}
			switch sel.Sel.Name {
			case "WriteFile", "Create", "Mkdir", "MkdirAll", "Remove", "RemoveAll", "Rename", "OpenFile":
			default:
				return true
			}
			callee := pkgIdent.Name + "." + sel.Sel.Name
			for _, arg := range call.Args {
				if exprTouchesUpstream(arg, strBindings, joinAliases) {
					pos := fset.Position(call.Pos())
					hits = append(hits, fmt.Sprintf("%s:%d calls %s with upstream path", rel, pos.Line, callee))
					break
				}
			}
			return true
		})
		return nil
	}); err != nil {
		return nil, err
	}

	scriptRoots := []string{"scripts", "tools"}
	for _, sub := range scriptRoots {
		dir := filepath.Join(repoRoot, sub)
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			switch ext {
			case ".ps1", ".nsi", ".mjs", ".cjs", ".js":
			default:
				return nil
			}
			if strings.HasSuffix(d.Name(), ".test.mjs") || strings.HasSuffix(d.Name(), ".test.cjs") {
				return nil
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repoRoot, p)
			checkLines(filepath.ToSlash(rel), string(raw))
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	sort.Strings(hits)
	return hits, nil
}

// CheckAcceptanceHarnesses verifies every *_acceptance*_test.go file under
// cmd/whaleisle carries a dedicated opt-in //go:build tag (never satisfied by
// default Windows/Linux/macOS Go build profiles) and every non-exempt
// acceptance entrypoint passes an executable isolation guard before starting
// any Host or desktop App instance.
func CheckAcceptanceHarnesses(cmdDir string, liveDesktopExemptions map[string]string) ([]string, error) {
	entries, err := os.ReadDir(cmdDir)
	if err != nil {
		return nil, err
	}
	var hits []string
	seen := map[string]bool{}
	type fnInfo struct {
		file                string
		directIsolate       bool
		directHost          bool
		hostBeforeIsolation bool
		callsBeforeHost     []string
		calls               []string
	}
	type cohort struct {
		files     []string
		funcs     map[string]*fnInfo
		testMains []string
		tests     []string
	}
	cohorts := map[string]*cohort{}
	var helperClusterIsolated func(c *cohort, roots []string) bool

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, "_test.go") || !strings.Contains(name, "acceptance") {
			continue
		}
		seen[name] = true
		fullPath := filepath.Join(cmdDir, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, err
		}
		src := string(raw)
		var buildExpr constraint.Expr
		for _, line := range strings.Split(src, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//go:build ") {
				expr, parseErr := constraint.Parse(trimmed)
				if parseErr != nil {
					hits = append(hits, fmt.Sprintf("%s: invalid //go:build constraint: %v", name, parseErr))
					break
				}
				buildExpr = expr
				break
			}
		}
		if reason := liveDesktopExemptions[name]; reason != "" {
			if buildExpr == nil {
				hits = append(hits, name+": acceptance test missing //go:build tag (must declare platform constraint)")
			}
			continue
		}
		if buildExpr == nil || satisfiesAnyDefaultBuildProfile(buildExpr) {
			hits = append(hits, name+": acceptance harness must require a dedicated opt-in //go:build tag (cannot run under default Go build tags)")
		}

		fset := token.NewFileSet()
		fileAST, parseErr := parser.ParseFile(fset, fullPath, raw, 0)
		if parseErr != nil {
			return nil, parseErr
		}
		tagKey := "<untagged:" + name + ">"
		if buildExpr != nil {
			tagKey = buildExpr.String()
		}
		c := cohorts[tagKey]
		if c == nil {
			c = &cohort{funcs: map[string]*fnInfo{}}
			cohorts[tagKey] = c
		}
		c.files = append(c.files, name)
		for _, decl := range fileAST.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil {
				continue
			}
			directIso, directHost, hostBeforeIso, callsBeforeHost, calls := analyzeAcceptanceFunc(fn.Body)
			c.funcs[fn.Name.Name] = &fnInfo{
				file:                name,
				directIsolate:       directIso,
				directHost:          directHost,
				hostBeforeIsolation: hostBeforeIso,
				callsBeforeHost:     callsBeforeHost,
				calls:               calls,
			}
			if fn.Name.Name == "TestMain" {
				c.testMains = append(c.testMains, fn.Name.Name)
			} else if strings.HasPrefix(fn.Name.Name, "Test") {
				c.tests = append(c.tests, fn.Name.Name)
			}
		}
	}

	reachesIsolation := func(c *cohort, start string) (isolated, startsHost, badOrder bool) {
		queue := []string{start}
		visited := map[string]bool{start: true}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			info := c.funcs[cur]
			if info == nil {
				continue
			}
			if info.directIsolate {
				isolated = true
			}
			if info.directHost {
				startsHost = true
				if info.hostBeforeIsolation && !isolated && !helperClusterIsolated(c, info.callsBeforeHost) {
					badOrder = true
				}
			}
			for _, next := range info.calls {
				if !visited[next] {
					visited[next] = true
					queue = append(queue, next)
				}
			}
		}
		return isolated, startsHost, badOrder
	}

	helperClusterIsolated = func(c *cohort, roots []string) bool {
		queue := append([]string(nil), roots...)
		visited := map[string]bool{}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if visited[cur] {
				continue
			}
			visited[cur] = true
			info := c.funcs[cur]
			if info == nil {
				continue
			}
			if info.directIsolate {
				return true
			}
			queue = append(queue, info.calls...)
		}
		return false
	}

	for _, c := range cohorts {
		if len(c.testMains) > 0 {
			for _, tm := range c.testMains {
				isolated, _, badOrder := reachesIsolation(c, tm)
				if !isolated || badOrder {
					hits = append(hits, c.funcs[tm].file+": TestMain does not enforce executable WHALEISLE_ISOLATED / WHALEISLE_USER_DATA isolation before startup")
				}
			}
			for _, tn := range c.tests {
				isolated, startsHost, badOrder := reachesIsolation(c, tn)
				if startsHost && (!isolated || badOrder) {
					hits = append(hits, fmt.Sprintf("%s (%s): starts Host/App without executable isolation guard", c.funcs[tn].file, tn))
				}
			}
			continue
		}
		for _, tn := range c.tests {
			isolated, _, badOrder := reachesIsolation(c, tn)
			if !isolated || badOrder {
				hits = append(hits, fmt.Sprintf("%s (%s): acceptance test must enforce executable WHALEISLE_ISOLATED / WHALEISLE_USER_DATA isolation before startup", c.funcs[tn].file, tn))
			}
		}
	}
	for name, reason := range liveDesktopExemptions {
		if strings.TrimSpace(reason) == "" || !seen[name] {
			hits = append(hits, "stale acceptance exemption: "+name)
		}
	}
	sort.Strings(hits)
	return hits, nil
}

func satisfiesAnyDefaultBuildProfile(expr constraint.Expr) bool {
	profiles := []map[string]bool{
		{"windows": true, "amd64": true, "gc": true, "cgo": true},
		{"windows": true, "arm64": true, "gc": true, "cgo": true},
		{"linux": true, "unix": true, "amd64": true, "gc": true, "cgo": true},
		{"darwin": true, "unix": true, "arm64": true, "gc": true, "cgo": true},
		{"darwin": true, "unix": true, "amd64": true, "gc": true, "cgo": true},
	}
	for _, profile := range profiles {
		if expr.Eval(func(tag string) bool {
			return profile[tag] || strings.HasPrefix(tag, "go1.")
		}) {
			return true
		}
	}
	return false
}

func analyzeAcceptanceFunc(body *ast.BlockStmt) (directIsolate, directHost, hostBeforeIsolation bool, callsBeforeHost, calls []string) {
	envVars := map[string]bool{}
	isolatedSeen := false
	hostSeen := false

	var walkStmts func(stmts []ast.Stmt)
	walkStmts = func(stmts []ast.Stmt) {
		for _, s := range stmts {
			switch stmt := s.(type) {
			case *ast.AssignStmt:
				for i, lhs := range stmt.Lhs {
					id, ok := lhs.(*ast.Ident)
					if !ok || i >= len(stmt.Rhs) {
						continue
					}
					if isIsolationEnvCall(stmt.Rhs[i]) {
						envVars[id.Name] = true
					}
				}
			case *ast.IfStmt:
				if stmt.Init != nil {
					walkStmts([]ast.Stmt{stmt.Init})
				}
				if condChecksIsolation(stmt.Cond, envVars) && bodyAbortsExecution(stmt.Body) {
					isolatedSeen = true
					directIsolate = true
				}
				walkStmts(stmt.Body.List)
				if stmt.Else != nil {
					switch els := stmt.Else.(type) {
					case *ast.BlockStmt:
						walkStmts(els.List)
					case *ast.IfStmt:
						walkStmts([]ast.Stmt{els})
					}
				}
			case *ast.BlockStmt:
				walkStmts(stmt.List)
			}

			// Collect calls and detect Host/App creation order in this statement.
			stmtStartsHost := false
			ast.Inspect(s, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch callee := call.Fun.(type) {
				case *ast.Ident:
					calls = append(calls, callee.Name)
					if !hostSeen {
						callsBeforeHost = append(callsBeforeHost, callee.Name)
					}
				case *ast.SelectorExpr:
					if selName := callee.Sel.Name; selName == "Setenv" && callSetsIsolationEnv(call.Args) {
						isolatedSeen = true
						directIsolate = true
					}
					if pkg, ok := callee.X.(*ast.Ident); ok {
						if (pkg.Name == "harness" && callee.Sel.Name == "New") || (pkg.Name == "mygo" && callee.Sel.Name == "NewApp") {
							stmtStartsHost = true
						}
					}
				}
				return true
			})
			if stmtStartsHost {
				if !isolatedSeen {
					hostBeforeIsolation = true
				}
				hostSeen = true
				directHost = true
			}
		}
	}
	walkStmts(body.List)
	return directIsolate, directHost, hostBeforeIsolation, callsBeforeHost, calls
}

func isIsolationEnvCall(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Getenv" {
		return false
	}
	return isIsolationEnvKey(call.Args[0])
}

func callSetsIsolationEnv(args []ast.Expr) bool {
	return len(args) >= 1 && isIsolationEnvKey(args[0])
}

func isIsolationEnvKey(arg ast.Expr) bool {
	switch node := arg.(type) {
	case *ast.SelectorExpr:
		if pkg, ok := node.X.(*ast.Ident); ok && pkg.Name == "paths" && node.Sel.Name == "EnvUserData" {
			return true
		}
	case *ast.BasicLit:
		if node.Kind == token.STRING {
			if val, err := strconv.Unquote(node.Value); err == nil && (val == "WHALEISLE_ISOLATED" || val == "WHALEISLE_USER_DATA") {
				return true
			}
		}
	}
	return false
}

func condChecksIsolation(cond ast.Expr, envVars map[string]bool) bool {
	hit := false
	ast.Inspect(cond, func(n ast.Node) bool {
		if hit {
			return false
		}
		switch node := n.(type) {
		case *ast.CallExpr:
			if id, ok := node.Fun.(*ast.Ident); ok && (id.Name == "isolatedDesktopRun" || id.Name == "isolatedDesktopHidden") {
				hit = true
				return false
			}
			if isIsolationEnvCall(node) {
				hit = true
				return false
			}
		case *ast.Ident:
			if envVars[node.Name] {
				hit = true
				return false
			}
		case *ast.SelectorExpr:
			if pkg, ok := node.X.(*ast.Ident); ok && pkg.Name == "paths" && node.Sel.Name == "EnvUserData" {
				hit = true
				return false
			}
		}
		return true
	})
	return hit
}

func bodyAbortsExecution(body *ast.BlockStmt) bool {
	if body == nil {
		return false
	}
	aborts := false
	ast.Inspect(body, func(n ast.Node) bool {
		if aborts {
			return false
		}
		switch node := n.(type) {
		case *ast.ReturnStmt:
			aborts = true
			return false
		case *ast.CallExpr:
			switch fn := node.Fun.(type) {
			case *ast.Ident:
				if fn.Name == "panic" {
					aborts = true
					return false
				}
			case *ast.SelectorExpr:
				switch fn.Sel.Name {
				case "Fatal", "Fatalf", "FailNow", "Skip", "Skipf", "SkipNow", "Exit":
					aborts = true
					return false
				}
			}
		}
		return true
	})
	return aborts
}

func isUpstreamSnippet(s string) bool {
	return strings.Contains(s, "Deepseek-Harness-Desktop") || strings.Contains(s, "reference/electron") || strings.Contains(s, `reference\electron`)
}

const maxStringValuesPerVar = 8

func evalStringExprs(expr ast.Expr, bindings map[string]map[string]bool, joinAliases map[string]bool) []string {
	var out []string
	add := func(s string) {
		for _, existing := range out {
			if existing == s {
				return
			}
		}
		if len(out) < maxStringValuesPerVar {
			out = append(out, s)
		}
	}
	switch node := expr.(type) {
	case *ast.BasicLit:
		if node.Kind == token.STRING {
			if val, err := strconv.Unquote(node.Value); err == nil {
				add(val)
			}
		}
	case *ast.ParenExpr:
		return evalStringExprs(node.X, bindings, joinAliases)
	case *ast.Ident:
		for s := range bindings[node.Name] {
			add(s)
		}
	case *ast.BinaryExpr:
		if node.Op == token.ADD {
			ls := evalStringExprs(node.X, bindings, joinAliases)
			rs := evalStringExprs(node.Y, bindings, joinAliases)
			for _, l := range ls {
				for _, r := range rs {
					add(l + r)
				}
				if isUpstreamSnippet(l) {
					add(l)
				}
			}
			for _, r := range rs {
				if isUpstreamSnippet(r) {
					add(r)
				}
			}
		}
	case *ast.CallExpr:
		if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && joinAliases[pkg.Name] && sel.Sel.Name == "Join" {
				combos := []string{""}
				for _, a := range node.Args {
					parts := evalStringExprs(a, bindings, joinAliases)
					if len(parts) == 0 {
						parts = []string{""}
					}
					next := make([]string, 0, len(combos)*len(parts))
					for _, prefix := range combos {
						for _, part := range parts {
							if part == "" && prefix == "" {
								continue
							}
							joined := part
							if prefix != "" && part != "" {
								joined = prefix + "/" + part
							} else if prefix != "" {
								joined = prefix
							}
							next = append(next, joined)
							if len(next) >= maxStringValuesPerVar {
								break
							}
						}
						if len(next) >= maxStringValuesPerVar {
							break
						}
					}
					if len(next) > 0 {
						combos = next
					}
				}
				for _, c := range combos {
					if c != "" {
						add(c)
					}
				}
			}
		}
	}
	return out
}

func exprTouchesUpstream(expr ast.Expr, bindings map[string]map[string]bool, joinAliases map[string]bool) bool {
	for _, s := range evalStringExprs(expr, bindings, joinAliases) {
		if isUpstreamSnippet(s) {
			return true
		}
	}
	var hit bool
	ast.Inspect(expr, func(n ast.Node) bool {
		if hit {
			return false
		}
		if subExpr, ok := n.(ast.Expr); ok {
			for _, s := range evalStringExprs(subExpr, bindings, joinAliases) {
				if isUpstreamSnippet(s) {
					hit = true
					return false
				}
			}
		}
		return true
	})
	return hit
}

func collectStringBindings(f *ast.File, joinAliases map[string]bool) map[string]map[string]bool {
	bindings := map[string]map[string]bool{}
	record := func(name string, expr ast.Expr) bool {
		added := false
		set := bindings[name]
		if set == nil {
			set = map[string]bool{}
			bindings[name] = set
		}
		if len(set) >= maxStringValuesPerVar {
			return false
		}
		for _, val := range evalStringExprs(expr, bindings, joinAliases) {
			if !set[val] {
				set[val] = true
				added = true
				if len(set) >= maxStringValuesPerVar {
					break
				}
			}
		}
		return added
	}
	for changed := true; changed; {
		changed = false
		ast.Inspect(f, func(n ast.Node) bool {
			switch stmt := n.(type) {
			case *ast.ValueSpec:
				for i, name := range stmt.Names {
					if name.Name == "_" || i >= len(stmt.Values) {
						continue
					}
					if record(name.Name, stmt.Values[i]) {
						changed = true
					}
				}
			case *ast.AssignStmt:
				for i, lhs := range stmt.Lhs {
					ident, ok := lhs.(*ast.Ident)
					if !ok || ident.Name == "_" || i >= len(stmt.Rhs) {
						continue
					}
					if record(ident.Name, stmt.Rhs[i]) {
						changed = true
					}
				}
			}
			return true
		})
	}
	return bindings
}

// CheckStrayRootScripts returns script filenames placed directly in repoRoot.
func CheckStrayRootScripts(repoRoot string) ([]string, error) {
	entries, err := os.ReadDir(repoRoot)
	if err != nil {
		return nil, err
	}
	var hits []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		switch ext {
		case ".mjs", ".cjs", ".js", ".py", ".ps1", ".sh", ".bat", ".cmd":
			hits = append(hits, e.Name())
		}
	}
	sort.Strings(hits)
	return hits, nil
}

func walkProductionGoFiles(repoRoot string, fn func(absPath, relSlash string) error) error {
	skipDirs := map[string]bool{
		".git": true, ".toolchain": true, "third_party": true, "tmp": true,
		"node_modules": true, "dist": true, "runtime": true, "reference": true,
		"testdata": true,
	}
	return filepath.WalkDir(repoRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != repoRoot && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(repoRoot, p)
		if err != nil {
			return err
		}
		return fn(p, filepath.ToSlash(rel))
	})
}
