package archguard

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	gmast "github.com/yuin/goldmark/ast"
	gmparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

const maxRootAgentsMarkdownBytes = 1024

var (
	reHTMLAttrRefDouble = regexp.MustCompile(`\b(?:href|src)\s*=\s*"([^"]+)"`)
	reHTMLAttrRefSingle = regexp.MustCompile(`\b(?:href|src)\s*=\s*'([^']+)'`)
	reWinDrivePath      = regexp.MustCompile(`^[A-Za-z]:[/\\]`)
)

func checkDocSurface(repoRoot string) ([]string, error) {
	var hits []string
	realRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve repo root: %w", err)
	}

	agentsPath := filepath.Join(repoRoot, "AGENTS.md")
	agentsRaw, err := os.ReadFile(agentsPath)
	if err != nil {
		return nil, fmt.Errorf("read AGENTS.md: %w", err)
	}
	if len(agentsRaw) > maxRootAgentsMarkdownBytes {
		hits = append(hits, fmt.Sprintf("AGENTS.md is %d bytes (budget <= %d); replace prose with executable checks", len(agentsRaw), maxRootAgentsMarkdownBytes))
	}

	for _, pointer := range []string{"CLAUDE.md", "GEMINI.md"} {
		raw, err := os.ReadFile(filepath.Join(repoRoot, pointer))
		if err != nil {
			hits = append(hits, fmt.Sprintf("%s is missing (%v)", pointer, err))
			continue
		}
		if strings.TrimSpace(string(raw)) != "@AGENTS.md" {
			hits = append(hits, fmt.Sprintf("%s must contain only @AGENTS.md, got %q", pointer, strings.TrimSpace(string(raw))))
		}
	}

	for _, pruned := range []string{
		"ARCHITECTURE.md",
		"GLOSSARY.md",
		"CLEANUP.md",
		".github/copilot-instructions.md",
		"docs/error-copy.md",
		"docs/build-storage.md",
	} {
		if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(pruned))); err == nil {
			hits = append(hits, fmt.Sprintf("pruned agent-facing doc %s must not return", pruned))
		}
	}

	cursorRulesDir := filepath.Join(repoRoot, ".cursor", "rules")
	if entries, err := os.ReadDir(cursorRulesDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				hits = append(hits, fmt.Sprintf(".cursor/rules/%s must not exist (keep executable checks instead)", entry.Name()))
			}
		}
	}

	checkedDocs := []struct {
		rel      string
		required bool
	}{
		{"AGENTS.md", true},
		{"README.md", false},
		{"README.en.md", false},
		{"docs/review-20261020/CLOSURE-AUDIT.md", false},
		{"docs/review-20261022/round133-caption-and-motion.md", false},
		{"docs/review-20261022/round136-caption-inset-and-easing.md", false},
	}
	for _, doc := range checkedDocs {
		raw, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(doc.rel)))
		if err != nil {
			if os.IsNotExist(err) && !doc.required {
				continue
			}
			hits = append(hits, fmt.Sprintf("read %s: %v", doc.rel, err))
			continue
		}
		hits = append(hits, checkRelativeDocLinks(repoRoot, realRoot, doc.rel, raw)...)
	}

	return hits, nil
}

func checkRelativeDocLinks(repoRoot, realRoot, docRel string, raw []byte) []string {
	var hits []string
	checkTarget := func(rawTarget string) {
		target := strings.TrimSpace(rawTarget)
		if target == "" || strings.HasPrefix(target, "#") {
			return
		}
		lower := strings.ToLower(target)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
			return
		}
		if reWinDrivePath.MatchString(target) {
			hits = append(hits, fmt.Sprintf("%s contains non-portable drive path link %q", docRel, rawTarget))
			return
		}
		if idx := strings.IndexAny(target, "#?"); idx >= 0 {
			target = target[:idx]
		}
		target = strings.TrimSpace(target)
		if target == "" {
			return
		}
		resolved := filepath.Clean(filepath.Join(repoRoot, filepath.Dir(filepath.FromSlash(docRel)), filepath.FromSlash(target)))
		rel, err := filepath.Rel(repoRoot, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			hits = append(hits, fmt.Sprintf("%s references %q outside repository root", docRel, rawTarget))
			return
		}
		if _, err := os.Stat(resolved); err != nil {
			hits = append(hits, fmt.Sprintf("%s contains broken relative link %q", docRel, rawTarget))
			return
		}
		realTarget, err := filepath.EvalSymlinks(resolved)
		if err != nil {
			hits = append(hits, fmt.Sprintf("%s target %q failed realpath resolution: %v", docRel, rawTarget, err))
			return
		}
		realRel, err := filepath.Rel(realRoot, realTarget)
		if err != nil || realRel == ".." || strings.HasPrefix(realRel, ".."+string(filepath.Separator)) {
			hits = append(hits, fmt.Sprintf("%s references %q resolving outside repository root", docRel, rawTarget))
		}
	}

	pc := gmparser.NewContext()
	doc := goldmark.New().Parser().Parse(text.NewReader(raw), gmparser.WithContext(pc))
	_ = gmast.Walk(doc, func(n gmast.Node, entering bool) (gmast.WalkStatus, error) {
		if !entering {
			return gmast.WalkContinue, nil
		}
		switch node := n.(type) {
		case *gmast.Link:
			checkTarget(string(node.Destination))
		case *gmast.Image:
			checkTarget(string(node.Destination))
		case *gmast.AutoLink:
			checkTarget(string(node.URL(raw)))
		case *gmast.HTMLBlock:
			var buf bytes.Buffer
			for i := 0; i < node.Lines().Len(); i++ {
				seg := node.Lines().At(i)
				buf.Write(seg.Value(raw))
			}
			for _, pat := range []*regexp.Regexp{reHTMLAttrRefDouble, reHTMLAttrRefSingle} {
				for _, m := range pat.FindAllSubmatch(buf.Bytes(), -1) {
					checkTarget(string(m[1]))
				}
			}
		case *gmast.RawHTML:
			var buf bytes.Buffer
			for i := 0; i < node.Segments.Len(); i++ {
				seg := node.Segments.At(i)
				buf.Write(seg.Value(raw))
			}
			for _, pat := range []*regexp.Regexp{reHTMLAttrRefDouble, reHTMLAttrRefSingle} {
				for _, m := range pat.FindAllSubmatch(buf.Bytes(), -1) {
					checkTarget(string(m[1]))
				}
			}
		}
		return gmast.WalkContinue, nil
	})
	for _, ref := range pc.References() {
		checkTarget(string(ref.Destination()))
	}
	return hits
}

func TestDocSurfaceBudgetAndLinks(t *testing.T) {
	hits, err := checkDocSurface(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("documentation surface guard failed:\n  %s", strings.Join(hits, "\n  "))
	}
}

func TestDocSurfaceGuardNegatives(t *testing.T) {
	setupClean := func(t *testing.T) string {
		t.Helper()
		tmp := t.TempDir()
		for _, f := range []struct {
			rel, body string
		}{
			{"AGENTS.md", "# rules\n- concise\n"},
			{"CLAUDE.md", "@AGENTS.md\n"},
			{"GEMINI.md", "@AGENTS.md\n"},
			{"README.md", "[ok](LICENSE)\n"},
			{"LICENSE", "MIT\n"},
		} {
			p := filepath.Join(tmp, filepath.FromSlash(f.rel))
			if err := os.WriteFile(p, []byte(f.body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return tmp
	}

	t.Run("broken-link-ref-spaced-html-drive-and-indented-code", func(t *testing.T) {
		tmp := setupClean(t)
		body := strings.Join([]string{
			"[arch](ARCHITECTURE.md)",
			"",
			"[ref]: missing-ref.md",
			"",
			"<img src = 'missing-single.png' />",
			"",
			"[drive](<C:/AI/WhaleIsle-MyGo/docs/parity/chrome-metrics-20261024.md>)",
			"",
			"    ```",
			"    [inside-indented-code](missing-ignored.md)",
			"",
			"[after-indented](missing-after.md)",
			"````markdown",
			"```",
			"[ignored-after-short-fence](not-a-real-file.md)",
			"```",
			"````",
			"`[ignored-inline](also-not-real.md)`",
		}, "\n")
		if err := os.WriteFile(filepath.Join(tmp, "README.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := checkDocSurface(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 5 {
			t.Fatalf("got %v, want 5 broken link hits (inline, ref-def, spaced single-quote HTML, drive path, link after 4-space indented fence-lookalike)", hits)
		}
	})

	t.Run("bloated-agents-md", func(t *testing.T) {
		tmp := setupClean(t)
		bloat := strings.Repeat("rule prose ", 120)
		if err := os.WriteFile(filepath.Join(tmp, "AGENTS.md"), []byte(bloat), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := checkDocSurface(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || !strings.Contains(hits[0], "AGENTS.md is") {
			t.Fatalf("got %v, want AGENTS.md byte budget hit", hits)
		}
	})

	t.Run("drifted-pointer-and-pruned-files", func(t *testing.T) {
		tmp := setupClean(t)
		if err := os.WriteFile(filepath.Join(tmp, "CLAUDE.md"), []byte("# duplicated prose\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, ".cursor", "rules"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, ".cursor", "rules", "extra.mdc"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "ARCHITECTURE.md"), []byte("# back\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := checkDocSurface(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 3 {
			t.Fatalf("got %v, want 3 hits", hits)
		}
	})

	t.Run("symlink-escape-outside-repo", func(t *testing.T) {
		tmp := setupClean(t)
		outside := t.TempDir()
		secret := filepath.Join(outside, "secret.txt")
		if err := os.WriteFile(secret, []byte("outside\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(tmp, "escape")
		if err := os.Symlink(outside, linkPath); err != nil {
			t.Skipf("symlink creation unavailable in environment: %v", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "README.md"), []byte("[leak](escape/secret.txt)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := checkDocSurface(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || !strings.Contains(hits[0], "outside repository root") {
			t.Fatalf("got %v, want outside-repository realpath hit", hits)
		}
	})
}
