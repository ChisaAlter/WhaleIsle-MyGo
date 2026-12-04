package archguard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	gmast "github.com/yuin/goldmark/ast"
	gmparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"golang.org/x/net/html"
)

const maxRootAgentsMarkdownBytes = 1024

var (
	reWinDrivePath      = regexp.MustCompile(`^[A-Za-z]:[/\\]`)
	reArchivedGitRef    = regexp.MustCompile(`^([0-9a-f]{7,40}):(.+)$`)
	reTrailingLineRange = regexp.MustCompile(`:\d+(?:-\d+)?$`)
	reDocsArtifactRef   = regexp.MustCompile(`(?:[0-9a-f]{7,40}:)?docs/[A-Za-z0-9._/-]+\.(?:md|json)(?::\d+(?:-\d+)?)?`)
)

func extractHTMLRefTargets(raw []byte) []string {
	var targets []string
	tk := html.NewTokenizer(bytes.NewReader(raw))
	for {
		switch tk.Next() {
		case html.ErrorToken:
			return targets
		case html.StartTagToken, html.SelfClosingTagToken:
			_, hasAttr := tk.TagName()
			for hasAttr {
				key, val, more := tk.TagAttr()
				hasAttr = more
				if strings.EqualFold(string(key), "href") || strings.EqualFold(string(key), "src") {
					targets = append(targets, string(val))
				}
			}
		}
	}
}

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

	hits = append(hits, checkParityJSONRefs(repoRoot, realRoot)...)

	return hits, nil
}

func checkParityJSONFileRef(repoRoot, realRoot, sourceRel, fieldLabel, rawRef string) string {
	ref := strings.TrimSpace(rawRef)
	if ref == "" {
		return fmt.Sprintf("%s %s is empty", sourceRel, fieldLabel)
	}
	if m := reArchivedGitRef.FindStringSubmatch(ref); m != nil {
		archTarget := reTrailingLineRange.ReplaceAllString(strings.TrimSpace(m[2]), "")
		if archTarget == "" || reWinDrivePath.MatchString(archTarget) {
			return fmt.Sprintf("%s %s has invalid archived ref %q", sourceRel, fieldLabel, rawRef)
		}
		cleanArch := filepath.ToSlash(filepath.Clean(filepath.FromSlash(archTarget)))
		if strings.HasPrefix(cleanArch, "..") || filepath.IsAbs(archTarget) {
			return fmt.Sprintf("%s %s has escaping archived ref %q", sourceRel, fieldLabel, rawRef)
		}
		return ""
	}
	if reWinDrivePath.MatchString(ref) {
		return fmt.Sprintf("%s %s contains non-portable drive path %q", sourceRel, fieldLabel, rawRef)
	}
	target := reTrailingLineRange.ReplaceAllString(ref, "")
	var candidate string
	if strings.HasPrefix(target, "docs/") {
		candidate = filepath.Join(repoRoot, filepath.FromSlash(target))
	} else {
		candidate = filepath.Join(repoRoot, filepath.Dir(filepath.FromSlash(sourceRel)), filepath.FromSlash(target))
	}
	clean := filepath.Clean(candidate)
	rel, err := filepath.Rel(repoRoot, clean)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Sprintf("%s %s references %q outside repository root", sourceRel, fieldLabel, rawRef)
	}
	if _, err := os.Stat(clean); err != nil {
		return fmt.Sprintf("%s %s references missing file %q", sourceRel, fieldLabel, rawRef)
	}
	realTarget, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return fmt.Sprintf("%s %s failed realpath resolution for %q: %v", sourceRel, fieldLabel, rawRef, err)
	}
	realRel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || realRel == ".." || strings.HasPrefix(realRel, ".."+string(filepath.Separator)) {
		return fmt.Sprintf("%s %s references %q resolving outside repository root", sourceRel, fieldLabel, rawRef)
	}
	return ""
}

func checkParityJSONRefs(repoRoot, realRoot string) []string {
	var hits []string

	readOptional := func(rel string) ([]byte, bool) {
		raw, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			if os.IsNotExist(err) {
				return nil, false
			}
			hits = append(hits, fmt.Sprintf("read %s: %v", rel, err))
			return nil, false
		}
		return raw, true
	}

	const covRel = "docs/parity/full-audit-20261102/coverage.json"
	if raw, ok := readOptional(covRel); ok {
		var cov struct {
			ActionInventory struct {
				Index   string `json:"index"`
				Domains []struct {
					File string `json:"file"`
				} `json:"domains"`
			} `json:"actionInventory"`
		}
		if err := json.Unmarshal(raw, &cov); err != nil {
			hits = append(hits, fmt.Sprintf("parse %s: %v", covRel, err))
		} else {
			if msg := checkParityJSONFileRef(repoRoot, realRoot, covRel, "actionInventory.index", cov.ActionInventory.Index); msg != "" {
				hits = append(hits, msg)
			}
			for i, d := range cov.ActionInventory.Domains {
				if msg := checkParityJSONFileRef(repoRoot, realRoot, covRel, fmt.Sprintf("actionInventory.domains[%d].file", i), d.File); msg != "" {
					hits = append(hits, msg)
				}
			}
		}
	}

	const metricsRel = "docs/parity/chrome-metrics-20261024.json"
	if raw, ok := readOptional(metricsRel); ok {
		var metrics struct {
			Matrix string `json:"matrix"`
			Repo   struct {
				Writes []string `json:"writes"`
			} `json:"repo"`
			EvidenceLimits string `json:"evidenceLimits"`
		}
		if err := json.Unmarshal(raw, &metrics); err != nil {
			hits = append(hits, fmt.Sprintf("parse %s: %v", metricsRel, err))
		} else {
			if msg := checkParityJSONFileRef(repoRoot, realRoot, metricsRel, "matrix", metrics.Matrix); msg != "" {
				hits = append(hits, msg)
			}
			for i, w := range metrics.Repo.Writes {
				if msg := checkParityJSONFileRef(repoRoot, realRoot, metricsRel, fmt.Sprintf("repo.writes[%d]", i), w); msg != "" {
					hits = append(hits, msg)
				}
			}
			for _, ref := range reDocsArtifactRef.FindAllString(metrics.EvidenceLimits, -1) {
				if msg := checkParityJSONFileRef(repoRoot, realRoot, metricsRel, "evidenceLimits", ref); msg != "" {
					hits = append(hits, msg)
				}
			}
		}
	}

	const gap25Rel = "docs/parity/gap-matrix-20261025.json"
	if raw, ok := readOptional(gap25Rel); ok {
		var gm struct {
			Method []string `json:"method"`
			Rows   []struct {
				ID             string `json:"id"`
				NativeEvidence string `json:"nativeEvidence"`
				MyGoEvidence   string `json:"mygoEvidence"`
				RoundEvidence  string `json:"roundEvidence"`
			} `json:"rows"`
		}
		if err := json.Unmarshal(raw, &gm); err != nil {
			hits = append(hits, fmt.Sprintf("parse %s: %v", gap25Rel, err))
		} else {
			for i, m := range gm.Method {
				for _, ref := range reDocsArtifactRef.FindAllString(m, -1) {
					if msg := checkParityJSONFileRef(repoRoot, realRoot, gap25Rel, fmt.Sprintf("method[%d]", i), ref); msg != "" {
						hits = append(hits, msg)
					}
				}
			}
			for _, row := range gm.Rows {
				for field, val := range map[string]string{
					"nativeEvidence": row.NativeEvidence,
					"mygoEvidence":   row.MyGoEvidence,
					"roundEvidence":  row.RoundEvidence,
				} {
					for _, ref := range reDocsArtifactRef.FindAllString(val, -1) {
						if msg := checkParityJSONFileRef(repoRoot, realRoot, gap25Rel, fmt.Sprintf("rows[%s].%s", row.ID, field), ref); msg != "" {
							hits = append(hits, msg)
						}
					}
				}
			}
		}
	}

	return hits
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
		unescaped, err := url.PathUnescape(target)
		if err != nil {
			hits = append(hits, fmt.Sprintf("%s contains invalid URL escape in link %q: %v", docRel, rawTarget, err))
			return
		}
		target = unescaped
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
			for _, refTarget := range extractHTMLRefTargets(buf.Bytes()) {
				checkTarget(refTarget)
			}
		case *gmast.RawHTML:
			var buf bytes.Buffer
			for i := 0; i < node.Segments.Len(); i++ {
				seg := node.Segments.At(i)
				buf.Write(seg.Value(raw))
			}
			for _, refTarget := range extractHTMLRefTargets(buf.Bytes()) {
				checkTarget(refTarget)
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

	t.Run("url-unescape-and-html-variants", func(t *testing.T) {
		tmp := setupClean(t)
		if err := os.WriteFile(filepath.Join(tmp, "spaced note.md"), []byte("# spaced\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "unquoted.png"), []byte("png"), 0o644); err != nil {
			t.Fatal(err)
		}
		body := strings.Join([]string{
			"[valid-escaped](spaced%20note.md)",
			"<IMG SRC=unquoted.png>",
			"<!-- <A HREF=ignored-comment.md>ignored</A> -->",
			"<A HREF=missing%20upper.md>broken-upper</A>",
			"[bad-escape](bad%ZZescape.md)",
		}, "\n")
		if err := os.WriteFile(filepath.Join(tmp, "README.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := checkDocSurface(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 2 {
			t.Fatalf("got %v, want exactly 2 hits (missing%%20upper.md and invalid URL escape)", hits)
		}
	})

	t.Run("parity-json-broken-and-archived-refs", func(t *testing.T) {
		tmp := setupClean(t)
		auditDir := filepath.Join(tmp, "docs", "parity", "full-audit-20261102")
		if err := os.MkdirAll(auditDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(auditDir, "supplement-ok.json"), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "docs", "acceptance-ui-parity.md"), []byte("# ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		covBad := `{"actionInventory":{"index":"ACTIONS.md","domains":[{"file":"supplement-ok.json"},{"file":"missing.json"}]}}`
		if err := os.WriteFile(filepath.Join(auditDir, "coverage.json"), []byte(covBad), 0o644); err != nil {
			t.Fatal(err)
		}
		gmBad := `{"method":["see 5ab76ecc:docs/status.md:10 and docs/deleted.md"],"rows":[{"id":"S31","nativeEvidence":"docs/acceptance-ui-parity.md","mygoEvidence":"docs/missing2.md","roundEvidence":""}]}`
		if err := os.WriteFile(filepath.Join(tmp, "docs", "parity", "gap-matrix-20261025.json"), []byte(gmBad), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := checkDocSurface(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 4 {
			t.Fatalf("got %v, want 4 broken parity JSON reference hits (ACTIONS.md, missing.json, docs/deleted.md, docs/missing2.md)", hits)
		}
	})
}
