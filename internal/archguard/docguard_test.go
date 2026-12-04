package archguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const maxRootAgentsMarkdownBytes = 1024

var (
	reMarkdownLink = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)`)
	reHTMLAttrRef  = regexp.MustCompile(`\b(?:href|src)="([^"]+)"`)
)

func checkDocSurface(repoRoot string) ([]string, error) {
	var hits []string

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

	for _, doc := range []string{"AGENTS.md", "README.md", "README.en.md"} {
		raw, err := os.ReadFile(filepath.Join(repoRoot, doc))
		if err != nil {
			if os.IsNotExist(err) && strings.HasPrefix(doc, "README") {
				continue
			}
			hits = append(hits, fmt.Sprintf("read %s: %v", doc, err))
			continue
		}
		hits = append(hits, checkRelativeDocLinks(repoRoot, doc, string(raw))...)
	}

	return hits, nil
}

func checkRelativeDocLinks(repoRoot, docRel, body string) []string {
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
		}
	}

	for _, m := range reMarkdownLink.FindAllStringSubmatch(body, -1) {
		checkTarget(m[1])
	}
	for _, m := range reHTMLAttrRef.FindAllStringSubmatch(body, -1) {
		checkTarget(m[1])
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

	t.Run("broken-link", func(t *testing.T) {
		tmp := setupClean(t)
		if err := os.WriteFile(filepath.Join(tmp, "README.md"), []byte("[arch](ARCHITECTURE.md)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := checkDocSurface(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || !strings.Contains(hits[0], "broken relative link") {
			t.Fatalf("got %v, want broken relative link hit", hits)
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
}
