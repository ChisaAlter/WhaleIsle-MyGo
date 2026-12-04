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
	reMarkdownLink      = regexp.MustCompile(`\[[^\]]*\]\((?:<([^>]+)>|([^)\s]+))`)
	reMarkdownRefDef    = regexp.MustCompile(`(?m)^\s{0,3}\[[^\]]+\]:\s*<?([^>\s]+)>?`)
	reHTMLAttrRefDouble = regexp.MustCompile(`\b(?:href|src)\s*=\s*"([^"]+)"`)
	reHTMLAttrRefSingle = regexp.MustCompile(`\b(?:href|src)\s*=\s*'([^']+)'`)
	reInlineCodeSpan    = regexp.MustCompile("`+[^`\n]*`+")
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
		hits = append(hits, checkRelativeDocLinks(repoRoot, realRoot, doc.rel, string(raw))...)
	}

	return hits, nil
}

func leadingFenceRun(line string) (char byte, count int) {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0
	}
	ch := trimmed[0]
	for count < len(trimmed) && trimmed[count] == ch {
		count++
	}
	return ch, count
}

func stripMarkdownCode(body string) string {
	var out strings.Builder
	var fenceChar byte
	var fenceLen int
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		ch, count := leadingFenceRun(trimmed)
		if fenceChar == 0 {
			if count >= 3 {
				fenceChar, fenceLen = ch, count
				out.WriteByte('\n')
				continue
			}
			out.WriteString(reInlineCodeSpan.ReplaceAllString(line, ""))
			out.WriteByte('\n')
		} else {
			if ch == fenceChar && count >= fenceLen && strings.TrimSpace(trimmed[count:]) == "" {
				fenceChar, fenceLen = 0, 0
			}
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func checkRelativeDocLinks(repoRoot, realRoot, docRel, body string) []string {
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

	stripped := stripMarkdownCode(body)
	for _, m := range reMarkdownLink.FindAllStringSubmatch(stripped, -1) {
		if m[1] != "" {
			checkTarget(m[1])
		} else {
			checkTarget(m[2])
		}
	}
	for _, pat := range []*regexp.Regexp{reMarkdownRefDef, reHTMLAttrRefDouble, reHTMLAttrRefSingle} {
		for _, m := range pat.FindAllStringSubmatch(stripped, -1) {
			checkTarget(m[1])
		}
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

	t.Run("broken-link-ref-spaced-html-drive-and-fence", func(t *testing.T) {
		tmp := setupClean(t)
		body := strings.Join([]string{
			"[arch](ARCHITECTURE.md)",
			"[ref]: missing-ref.md",
			"<img src = 'missing-single.png' />",
			"[drive](<C:/AI/WhaleIsle-MyGo/docs/parity/chrome-metrics-20261024.md>)",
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
		if len(hits) != 4 {
			t.Fatalf("got %v, want 4 broken link hits (inline, ref-def, spaced single-quote HTML, drive path; none inside 4-tick fence or inline code)", hits)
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
