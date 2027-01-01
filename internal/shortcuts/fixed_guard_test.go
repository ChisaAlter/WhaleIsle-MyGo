package shortcuts

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

func TestFixedCommandsAndDefinitionsIDConsistency(t *testing.T) {
	cmds := FixedCommands()
	defs := FixedDefinitions()
	if len(cmds) != len(defs) {
		t.Fatalf("FixedCommands() count = %d, FixedDefinitions() count = %d", len(cmds), len(defs))
	}

	defByID := make(map[string][]string, len(defs))
	for i, d := range defs {
		if d.ID == "" {
			t.Fatalf("FixedDefinitions()[%d] has empty ID", i)
		}
		if _, dup := defByID[d.ID]; dup {
			t.Fatalf("duplicate ID %q in FixedDefinitions()", d.ID)
		}
		if len(d.Fixed) == 0 {
			t.Fatalf("FixedDefinitions() entry %q has no fixed bindings", d.ID)
		}
		sigs := make([]string, 0, len(d.Fixed))
		for _, b := range d.Fixed {
			sigs = append(sigs, fixedBindingSignature(b.Modifiers, b.Code))
		}
		defByID[d.ID] = sigs
	}

	seenCmd := make(map[string]bool, len(cmds))
	for i, c := range cmds {
		if c.ID == "" || c.ZH == "" || c.EN == "" || c.Default == "" {
			t.Fatalf("FixedCommands()[%d] has incomplete fields: %+v", i, c)
		}
		if seenCmd[c.ID] {
			t.Fatalf("duplicate ID %q in FixedCommands()", c.ID)
		}
		seenCmd[c.ID] = true
		sigs, ok := defByID[c.ID]
		if !ok {
			t.Fatalf("FixedCommands() ID %q missing from FixedDefinitions()", c.ID)
		}
		if defs[i].ID != c.ID {
			t.Fatalf("FixedCommands()[%d].ID = %q != FixedDefinitions()[%d].ID = %q", i, c.ID, i, defs[i].ID)
		}
		b, err := SharedBinding(c.Default)
		if err != nil || b == nil {
			t.Fatalf("FixedCommands() %q default %q failed to parse: %v", c.ID, c.Default, err)
		}
		wantSig := fixedBindingSignature(b.Modifiers, b.Code)
		if !slices.Contains(sigs, wantSig) {
			t.Fatalf("FixedCommands() %q default %q (%s) not present in FixedDefinitions() bindings %v", c.ID, c.Default, wantSig, sigs)
		}
	}
}

type panelShortcutCall struct {
	file string
	line int
	mods []string
	code string
}

func fixedBindingSignature(mods []string, code string) string {
	norm := make([]string, len(mods))
	copy(norm, mods)
	sort.Strings(norm)
	return strings.Join(norm, "+") + ":" + code
}

func standardEditingShortcut(mods []string, code string) bool {
	if len(mods) == 0 {
		return true
	}
	// Shift-only Enter/Arrow/Navigation keys are standard inline text/control editing.
	if len(mods) == 1 && mods[0] == "shift" {
		switch code {
		case "Enter", "Tab", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight":
			return true
		}
	}
	// Standard text-editing chords (copy, cut, paste, select-all, undo, redo).
	if len(mods) == 1 && mods[0] == "primary" {
		switch code {
		case "KeyA", "KeyC", "KeyV", "KeyX", "KeyY", "KeyZ":
			return true
		}
	}
	if len(mods) == 2 && slices.Contains(mods, "primary") && slices.Contains(mods, "shift") && code == "KeyZ" {
		return true
	}
	return false
}

func resolveUIModifierExpr(expr ast.Expr) (mods []string, skip bool, err error) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.INT && e.Value == "0" {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("unsupported modifier literal %q", e.Value)
	case *ast.SelectorExpr:
		if pkg, ok := e.X.(*ast.Ident); ok && pkg.Name == "ui" {
			switch e.Sel.Name {
			case "Cmd":
				return []string{"primary"}, false, nil
			case "Ctrl":
				return []string{"control"}, false, nil
			case "Alt":
				return []string{"alt"}, false, nil
			case "Shift":
				return []string{"shift"}, false, nil
			case "Meta":
				return []string{"meta"}, false, nil
			}
		}
		return nil, false, fmt.Errorf("unsupported modifier selector %s", e.Sel.Name)
	case *ast.BinaryExpr:
		if e.Op == token.OR {
			left, leftSkip, err := resolveUIModifierExpr(e.X)
			if err != nil {
				return nil, false, err
			}
			right, rightSkip, err := resolveUIModifierExpr(e.Y)
			if err != nil {
				return nil, false, err
			}
			if leftSkip && rightSkip {
				return nil, true, nil
			}
			out := append([]string{}, left...)
			for _, m := range right {
				if !slices.Contains(out, m) {
					out = append(out, m)
				}
			}
			sort.Strings(out)
			return out, false, nil
		}
		return nil, false, fmt.Errorf("unsupported modifier binary op %s", e.Op)
	case *ast.Ident:
		// Dynamic modifier loop variable (e.g. for _, mods := range []ui.Modifiers{0, ui.Shift} on arrow keys).
		return nil, false, fmt.Errorf("dynamic modifier ident %s", e.Name)
	default:
		return nil, false, fmt.Errorf("unsupported modifier expression %T", expr)
	}
}

func resolveUIKeyExpr(expr ast.Expr) (string, error) {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", fmt.Errorf("unsupported key expression %T", expr)
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "ui" {
		return "", fmt.Errorf("unsupported key package selector")
	}
	name := sel.Sel.Name
	switch name {
	case "KeyEnter":
		return "Enter", nil
	case "KeyEscape":
		return "Escape", nil
	case "KeyTab":
		return "Tab", nil
	case "KeySpace":
		return "Space", nil
	case "KeyBackspace":
		return "Backspace", nil
	case "KeyDelete":
		return "Delete", nil
	case "KeyLeft":
		return "ArrowLeft", nil
	case "KeyRight":
		return "ArrowRight", nil
	case "KeyUp":
		return "ArrowUp", nil
	case "KeyDown":
		return "ArrowDown", nil
	case "KeyEqual":
		return "Equal", nil
	case "KeyMinus":
		return "Minus", nil
	}
	if strings.HasPrefix(name, "Key") {
		suffix := strings.TrimPrefix(name, "Key")
		if code := PhysicalCode(suffix); code != "" {
			return code, nil
		}
	}
	return "", fmt.Errorf("unmapped ui key constant %s", name)
}

func scanPanelShortcutFile(fset *token.FileSet, filename string, file *ast.File) ([]panelShortcutCall, []string) {
	var found []panelShortcutCall
	var unknown []string
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "PageShortcut" && sel.Sel.Name != "Shortcut") {
			return true
		}
		code, keyErr := resolveUIKeyExpr(call.Args[1])
		mods, skip, modErr := resolveUIModifierExpr(call.Args[0])
		pos := fset.Position(call.Pos())
		if skip {
			return true
		}
		if modErr != nil {
			// Allow dynamic modifier loops over arrow navigation keys (e.g. resize_rails.go {0, ui.Shift} + Arrow*).
			if keyErr == nil && strings.HasPrefix(code, "Arrow") {
				return true
			}
			unknown = append(unknown, fmt.Sprintf("%s:%d: cannot resolve %s(%v)", filename, pos.Line, sel.Sel.Name, modErr))
			return true
		}
		if keyErr != nil {
			unknown = append(unknown, fmt.Sprintf("%s:%d: cannot resolve %s key (%v)", filename, pos.Line, sel.Sel.Name, keyErr))
			return true
		}
		if standardEditingShortcut(mods, code) {
			return true
		}
		found = append(found, panelShortcutCall{
			file: filename,
			line: pos.Line,
			mods: mods,
			code: code,
		})
		return true
	})
	return found, unknown
}

func checkUnregisteredPanelShortcuts(calls []panelShortcutCall) []string {
	registered := make(map[string]string)
	for _, fd := range FixedDefinitions() {
		for _, b := range fd.Fixed {
			registered[fixedBindingSignature(b.Modifiers, b.Code)] = fd.ID
		}
	}
	var missing []string
	for _, c := range calls {
		sig := fixedBindingSignature(c.mods, c.code)
		if _, ok := registered[sig]; !ok {
			missing = append(missing, fmt.Sprintf("%s:%d: modified panel shortcut %s not registered in FixedDefinitions()", c.file, c.line, sig))
		}
	}
	return missing
}

func TestPanelModifiedShortcutsRegisteredInFixedDefinitions(t *testing.T) {
	dirs := []string{
		filepath.Join("..", "ui", "files"),
		filepath.Join("..", "ui", "browserpreview"),
	}
	fset := token.NewFileSet()
	var allCalls []panelShortcutCall
	var parseProblems []string
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			fullPath := filepath.Join(dir, entry.Name())
			parsed, err := parser.ParseFile(fset, fullPath, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", fullPath, err)
			}
			calls, unknown := scanPanelShortcutFile(fset, filepath.ToSlash(fullPath), parsed)
			allCalls = append(allCalls, calls...)
			parseProblems = append(parseProblems, unknown...)
		}
	}
	if len(parseProblems) > 0 {
		t.Fatalf("unresolved modified shortcut calls:\n  %s", strings.Join(parseProblems, "\n  "))
	}
	if len(allCalls) == 0 {
		t.Fatal("expected to find modified panel shortcuts in files/browserpreview, found 0")
	}
	if missing := checkUnregisteredPanelShortcuts(allCalls); len(missing) > 0 {
		t.Fatalf("unregistered modified panel shortcuts:\n  %s", strings.Join(missing, "\n  "))
	}
}

func TestPanelShortcutGuardDetectsUnregisteredShortcut(t *testing.T) {
	src := `package sample
import "github.com/egoist/mygo/ui"
func demo(c *ui.Context, el ui.Element) {
	_ = c.PageShortcut(ui.Cmd, ui.KeyK)
	_ = el.Shortcut(ui.Alt, ui.KeyP)
	_ = el.Shortcut(0, ui.KeyEscape)
	_ = el.Shortcut(ui.Shift, ui.KeyEnter)
	_ = el.Shortcut(ui.Cmd, ui.KeyH)
}
`
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, "sample.go", src, 0)
	if err != nil {
		t.Fatalf("parse synthetic sample: %v", err)
	}
	calls, unknown := scanPanelShortcutFile(fset, "sample.go", parsed)
	if len(unknown) > 0 {
		t.Fatalf("unexpected parse problems: %v", unknown)
	}
	missing := checkUnregisteredPanelShortcuts(calls)
	if len(missing) != 2 {
		t.Fatalf("expected 2 unregistered shortcuts (Cmd+K, Alt+P), got %d: %v", len(missing), missing)
	}
}
