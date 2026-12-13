package uipurity

import (
	"go/ast"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCountSourceRules(t *testing.T) {
	src := `package sample

import (
	"fmt"
	"net/http"
	"os"
	"time"

	xsys "golang.org/x/sys/windows"
)

var _ = fmt.Sprint
var _ = http.DefaultClient
var _ = os.Getenv
var _ = xsys.Beep

type store struct{}

func (s *store) Snapshot() int { return 0 }

func build(s *store, other interface {
	Snapshot(int) int
	After(int)
	Sleep(int)
}) {
	s.Snapshot()
	s.Snapshot()
	other.Snapshot(1)        // one arg does not count
	other.After(1)           // non-time selector does not count
	other.Sleep(1)           // non-time selector does not count
	go helper()
	go func() {}()
	_ = time.After(0)
	time.AfterFunc(0, helper)
	t := time.NewTicker(0)
	_ = time.NewTimer(0)
	time.Sleep(0)
	_ = time.Tick(0)
	_ = t
	// s.Snapshot() in a comment is not a call.
	text := "store.Snapshot() and time.NewTimer in a string are not calls"
	_ = text
}

func helper() {}
`
	counts, err := countSource("sample.go", src)
	if err != nil {
		t.Fatal(err)
	}
	want := Counts{RuleImport: 3, RuleSnapshot: 2, RuleGo: 2, RuleTimer: 6}
	for rule, n := range want {
		if counts[rule] != n {
			t.Errorf("%s: got %d, want %d", rule, counts[rule], n)
		}
	}
}

func TestCountSourceTimeImportForms(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		wantTimer int
	}{
		{
			name: "aliased time import",
			src: `package sample
import clk "time"
type fake struct{}
func (fake) After(int) {}
func (fake) Sleep(int) {}
func f(time fake) {
	_ = clk.After(0)
	clk.Sleep(0)
	_ = clk.NewTimer(0)
	time.After(0)
	time.Sleep(0)
}
`,
			wantTimer: 3,
		},
		{
			name: "dot time import",
			src: `package sample
import . "time"
func f() {
	_ = After(0)
	Sleep(0)
	_ = NewTicker(0)
}
`,
			wantTimer: 3,
		},
		{
			name: "blank time import ignored",
			src: `package sample
import _ "time"
type fake struct{}
func (fake) After(int) {}
func (fake) Sleep(int) {}
func f(time fake) {
	time.After(0)
	time.Sleep(0)
}
`,
			wantTimer: 0,
		},
		{
			name: "non-time After and Sleep ignored without time import",
			src: `package sample
type fake struct{}
func (fake) After(int) {}
func (fake) Sleep(int) {}
func f(other fake) {
	other.After(0)
	other.Sleep(0)
}
`,
			wantTimer: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			counts, err := countSource("sample.go", tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if counts[RuleTimer] != tc.wantTimer {
				t.Fatalf("timer count = %d, want %d (all counts: %v)", counts[RuleTimer], tc.wantTimer, counts)
			}
		})
	}
}

func TestScanFilteredByUIImport(t *testing.T) {
	dir := t.TempDir()
	uiSrc := `package p
import (
	"time"
	"github.com/egoist/mygo/ui"
)
func view(c *ui.Context) {
	_ = ui.Box(c)
	time.Sleep(0)
}
`
	nonUISrc := `package p
import "time"
func boot() {
	time.Sleep(0)
}
`
	if err := os.WriteFile(filepath.Join(dir, "view.go"), []byte(uiSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "boot.go"), []byte(nonUISrc), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := ScanFiltered(dir, func(f *ast.File) bool {
		return ImportsPackage(f, mygoUIImportPath)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].File, "/view.go") || entries[0].Rule != RuleTimer || entries[0].Count != 1 {
		t.Fatalf("ScanFiltered = %+v, want single timer entry for view.go", entries)
	}
}

func TestCountSourceStringsAndCommentsDoNotCount(t *testing.T) {
	src := `package sample

// m.Snapshot() time.NewTimer(0) go run() — all in a comment.
var text = ` + "`s.Snapshot() go f() time.AfterFunc(0,nil)`" + `

func build() {}
`
	counts, err := countSource("sample.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 0 {
		t.Fatalf("expected zero counts, got %v", counts)
	}
}

func TestFormatParseRoundTrip(t *testing.T) {
	entries := []Entry{
		{File: "internal/ui/a.go", Rule: RuleGo, Count: 1},
		{File: "internal/ui/a.go", Rule: RuleSnapshot, Count: 3},
		{File: "internal/ui/b.go", Rule: RuleImport, Count: 2},
	}
	parsed, err := Parse(Format(entries))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != len(entries) {
		t.Fatalf("parsed %d entries, want %d", len(parsed), len(entries))
	}
	for _, e := range entries {
		got, ok := parsed[e.File+"\x00"+e.Rule]
		if !ok || got != e {
			t.Errorf("round trip lost %+v", e)
		}
	}
	if !strings.HasSuffix(Format(entries), "\n") {
		t.Error("format must end with a newline")
	}
}

func TestCountSourceCrossPlatformDeniedImports(t *testing.T) {
	src := `package sample

import (
	"io/fs"
	"net"

	"golang.org/x/sys/unix"
)

var (
	_ fs.File
	_ net.Conn
	_ = unix.Kill
)
`
	counts, err := countSource("sample_unix.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if counts[RuleImport] != 3 {
		t.Fatalf("import count = %d, want 3 (io/fs, net, golang.org/x/sys/unix); counts=%v", counts[RuleImport], counts)
	}
}

func TestScanRepoIncludesUIEntrypointAndDesktopMyGoUI(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, src string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("internal/ui/sample/view.go", "package sample\nfunc f() { go func() {}() }\n")
	mustWrite("cmd/whaleisle/helper_without_ui_import.go", "package main\nfunc helper() { go func() {}() }\n")
	mustWrite("internal/desktop/pet/quickchat_view.go", "package pet\nimport \"github.com/egoist/mygo/ui\"\nvar _ = ui.Box\nfunc f() { go func() {}() }\n")
	mustWrite("internal/desktop/worker/bg.go", "package worker\nfunc bg() { go func() {}() }\n")

	entries, err := ScanRepo(root, mygoUIImportPath)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range entries {
		got[e.File+"\t"+e.Rule] = true
	}
	for _, want := range []string{
		"cmd/whaleisle/helper_without_ui_import.go\tgo",
		"internal/desktop/pet/quickchat_view.go\tgo",
		"internal/ui/sample/view.go\tgo",
	} {
		if !got[want] {
			t.Errorf("missing expected entry %q in %+v", want, entries)
		}
	}
	if got["internal/desktop/worker/bg.go\tgo"] {
		t.Errorf("non-UI desktop file should not be scanned: %+v", entries)
	}
}
