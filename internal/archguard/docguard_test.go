package archguard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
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
	reWinDrivePath           = regexp.MustCompile(`^[A-Za-z]:[/\\]`)
	reArchivedGitRef         = regexp.MustCompile(`^([0-9a-f]{7,40}):(.+)$`)
	reTrailingLineRange      = regexp.MustCompile(`:\d+(?:-\d+)?$`)
	reDocsArtifactRef        = regexp.MustCompile(`(?:[0-9a-f]{7,40}:)?docs/[A-Za-z0-9._/-]+\.(?:md|json)(?::\d+(?:-\d+)?)?`)
	reArchivedGitRefAnywhere = regexp.MustCompile(`\b[0-9a-f]{7,40}:(?:[A-Za-z0-9._-][A-Za-z0-9._/-]*[A-Za-z0-9_-]|[A-Za-z0-9_-])(?::\d+(?:-\d+)?)?`)
	reParityDocRef           = regexp.MustCompile(`(?:[0-9a-f]{7,40}:)?(?:(?:docs|tools|internal)/[A-Za-z0-9._/-]+\.md|(?:ACTIONS|AUDIT-CONTRACT|RUNTIME-ACCEPTANCE|IMPLEMENTATION|COMPATIBILITY|NATIVE-ACTIONS|YOUTUBE-MEDIA)\.md)(?::\d+(?:-\d+)?)?`)
	reRetainedPrunedDocRef   = regexp.MustCompile(`(?:docs/[A-Za-z0-9._/-]+\.md|(?:ARCHITECTURE|GLOSSARY|CLEANUP)\.md)`)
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
	hits = append(hits, checkRetainedReviewDocRefs(repoRoot, realRoot)...)

	return hits, nil
}

func checkRetainedReviewDocRefs(repoRoot, realRoot string) []string {
	var hits []string
	gitChecker := newGitRefChecker(repoRoot)
	seen := map[string]bool{}
	for _, sub := range []string{"docs/review-20261020", "docs/review-20261022"} {
		dir := filepath.Join(repoRoot, filepath.FromSlash(sub))
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
				return nil
			}
			rel, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				return relErr
			}
			rel = filepath.ToSlash(rel)
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				hits = append(hits, fmt.Sprintf("read %s: %v", rel, readErr))
				return nil
			}
			textStr := string(raw)
			var archSpans [][2]int
			for _, loc := range reArchivedGitRefAnywhere.FindAllStringIndex(textStr, -1) {
				m := textStr[loc[0]:loc[1]]
				subMatch := reArchivedGitRef.FindStringSubmatch(m)
				if len(subMatch) != 3 {
					continue
				}
				targetOnly := reTrailingLineRange.ReplaceAllString(strings.TrimSpace(subMatch[2]), "")
				if isDigitsOnly(targetOnly) {
					continue
				}
				archSpans = append(archSpans, [2]int{loc[0], loc[1]})
				key := rel + "\x00arch\x00" + m
				if !seen[key] {
					seen[key] = true
					if msg := checkParityJSONFileRef(repoRoot, realRoot, rel, "archived ref", m, gitChecker); msg != "" {
						hits = append(hits, msg)
					}
				}
			}
			for _, loc := range reRetainedPrunedDocRef.FindAllStringIndex(textStr, -1) {
				if loc[0] > 0 {
					prev := textStr[loc[0]-1]
					if prev == '/' || prev == '\\' || prev == ':' || prev == '-' || (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') {
						continue
					}
				}
				overlapsArch := false
				for _, sp := range archSpans {
					if loc[0] < sp[1] && loc[1] > sp[0] {
						overlapsArch = true
						break
					}
				}
				if overlapsArch {
					continue
				}
				ref := textStr[loc[0]:loc[1]]
				key := rel + "\x00pruned\x00" + ref
				if seen[key] {
					continue
				}
				seen[key] = true
				targetPath := filepath.Join(repoRoot, filepath.FromSlash(ref))
				if _, statErr := os.Stat(targetPath); statErr == nil {
					continue
				}
				knownPruned := ref == "ARCHITECTURE.md" ||
					ref == "GLOSSARY.md" ||
					ref == "CLEANUP.md" ||
					ref == "docs/status.md" ||
					ref == "docs/error-copy.md" ||
					ref == "docs/build-storage.md" ||
					ref == "docs/fix-plan-20261020.md" ||
					strings.HasPrefix(ref, "docs/parity/")
				archivedAtBase := gitChecker.hasGit && !gitChecker.shallow && gitChecker.verify("5ab76ecc", ref) == ""
				if knownPruned || archivedAtBase {
					hits = append(hits, fmt.Sprintf("%s references un-archived pruned doc %q", rel, ref))
				}
			}
			return nil
		})
		if err != nil {
			hits = append(hits, fmt.Sprintf("walk %s: %v", sub, err))
		}
	}
	return hits
}

type gitRefChecker struct {
	repoRoot string
	hasGit   bool
	shallow  bool
	commits  map[string]bool
	objects  map[string]bool
}

func newGitRefChecker(repoRoot string) *gitRefChecker {
	c := &gitRefChecker{
		repoRoot: repoRoot,
		commits:  map[string]bool{},
		objects:  map[string]bool{},
	}
	if _, err := os.Stat(filepath.Join(repoRoot, ".git")); err != nil {
		return c
	}
	c.hasGit = true
	if out, err := exec.Command("git", "-C", repoRoot, "rev-parse", "--is-shallow-repository").Output(); err == nil {
		c.shallow = strings.TrimSpace(string(out)) == "true"
	}
	return c
}

func (c *gitRefChecker) verify(sha, archPath string) string {
	if !c.hasGit {
		return ""
	}
	hasCommit, seenCommit := c.commits[sha]
	if !seenCommit {
		hasCommit = exec.Command("git", "-C", c.repoRoot, "cat-file", "-e", sha+"^{commit}").Run() == nil
		c.commits[sha] = hasCommit
	}
	if !hasCommit {
		if c.shallow {
			return ""
		}
		return fmt.Sprintf("commit %q not found in local git history", sha)
	}
	spec := sha + ":" + archPath
	hasObj, seenObj := c.objects[spec]
	if !seenObj {
		hasObj = exec.Command("git", "-C", c.repoRoot, "cat-file", "-e", spec).Run() == nil
		c.objects[spec] = hasObj
	}
	if !hasObj {
		return fmt.Sprintf("path %q not found at commit %q", archPath, sha)
	}
	return ""
}

func checkParityJSONFileRef(repoRoot, realRoot, sourceRel, fieldLabel, rawRef string, gitChecker *gitRefChecker) string {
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
		if gitChecker != nil {
			if reason := gitChecker.verify(m[1], cleanArch); reason != "" {
				return fmt.Sprintf("%s %s has broken archived ref %q (%s)", sourceRel, fieldLabel, rawRef, reason)
			}
		}
		return ""
	}
	if reWinDrivePath.MatchString(ref) {
		return fmt.Sprintf("%s %s contains non-portable drive path %q", sourceRel, fieldLabel, rawRef)
	}
	target := reTrailingLineRange.ReplaceAllString(ref, "")
	var candidate string
	if strings.HasPrefix(target, "docs/") || strings.HasPrefix(target, "tools/") || strings.HasPrefix(target, "internal/") {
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

func isParityRefSubpathPrefix(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '/' || b == '.' || b == '_' || b == '-'
}

func isASCIIAlphaNumOrDash(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func hasParityRefContinuation(s string, endIdx int) bool {
	if endIdx < 0 || endIdx >= len(s) {
		return false
	}
	b := s[endIdx]
	if isASCIIAlphaNumOrDash(b) || b == '/' {
		return true
	}
	if b == '.' && endIdx+1 < len(s) {
		return isASCIIAlphaNumOrDash(s[endIdx+1])
	}
	return false
}

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func checkParityJSONRefs(repoRoot, realRoot string) []string {
	var hits []string
	gitChecker := newGitRefChecker(repoRoot)
	seen := map[string]bool{}
	recordRef := func(sourceRel, fieldLabel, rawRef string) {
		key := sourceRel + "\x00" + fieldLabel + "\x00" + rawRef
		if seen[key] {
			return
		}
		seen[key] = true
		if msg := checkParityJSONFileRef(repoRoot, realRoot, sourceRel, fieldLabel, rawRef, gitChecker); msg != "" {
			hits = append(hits, msg)
		}
	}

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
			recordRef(covRel, "actionInventory.index", cov.ActionInventory.Index)
			for i, d := range cov.ActionInventory.Domains {
				recordRef(covRel, fmt.Sprintf("actionInventory.domains[%d].file", i), d.File)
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
		}
		if err := json.Unmarshal(raw, &metrics); err != nil {
			hits = append(hits, fmt.Sprintf("parse %s: %v", metricsRel, err))
		} else {
			recordRef(metricsRel, "matrix", metrics.Matrix)
			for i, w := range metrics.Repo.Writes {
				recordRef(metricsRel, fmt.Sprintf("repo.writes[%d]", i), w)
			}
		}
	}

	parityDir := filepath.Join(repoRoot, "docs", "parity")
	if _, err := os.Stat(parityDir); err != nil {
		return hits
	}
	skipKeys := map[string]bool{
		"currentOriginal":               true,
		"original":                      true,
		"originalEvidence":              true,
		"originalFeatureNotes":          true,
		"dirtyAtAuditStart":             true,
		"dirtyPaths":                    true,
		"originalContributionInventory": true,
		"currentOriginalSupplement":     true,
		"exclusions":                    true,
		"originalClientPackages":        true,
	}
	err := filepath.WalkDir(parityDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".json") {
			return nil
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		raw, err := os.ReadFile(path)
		if err != nil {
			hits = append(hits, fmt.Sprintf("read %s: %v", rel, err))
			return nil
		}
		raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
		var root any
		if err := json.Unmarshal(raw, &root); err != nil {
			hits = append(hits, fmt.Sprintf("parse %s: %v", rel, err))
			return nil
		}
		var walkVal func(v any, fieldPath, parentKey string)
		walkVal = func(v any, fieldPath, parentKey string) {
			switch node := v.(type) {
			case map[string]any:
				for k, child := range node {
					if skipKeys[k] {
						continue
					}
					nextPath := k
					if fieldPath != "" {
						nextPath = fieldPath + "." + k
					}
					walkVal(child, nextPath, k)
				}
			case []any:
				for i, child := range node {
					nextPath := fmt.Sprintf("%s[%d]", fieldPath, i)
					walkVal(child, nextPath, parentKey)
				}
			case string:
				seenInStr := map[string]bool{}
				var archSpans [][2]int
				for _, loc := range reArchivedGitRefAnywhere.FindAllStringIndex(node, -1) {
					m := node[loc[0]:loc[1]]
					sub := reArchivedGitRef.FindStringSubmatch(m)
					if len(sub) != 3 {
						continue
					}
					targetOnly := reTrailingLineRange.ReplaceAllString(strings.TrimSpace(sub[2]), "")
					if isDigitsOnly(targetOnly) {
						continue
					}
					archSpans = append(archSpans, [2]int{loc[0], loc[1]})
					if seenInStr[m] {
						continue
					}
					seenInStr[m] = true
					recordRef(rel, fieldPath, m)
				}
				for _, loc := range reParityDocRef.FindAllStringIndex(node, -1) {
					overlapsArch := false
					for _, sp := range archSpans {
						if loc[0] < sp[1] && loc[1] > sp[0] {
							overlapsArch = true
							break
						}
					}
					if overlapsArch || hasParityRefContinuation(node, loc[1]) {
						continue
					}
					ref := node[loc[0]:loc[1]]
					if !reArchivedGitRef.MatchString(ref) && loc[0] > 0 && isParityRefSubpathPrefix(node[loc[0]-1]) {
						continue
					}
					if parentKey == "nativeEvidence" && !reArchivedGitRef.MatchString(ref) &&
						!strings.HasPrefix(ref, "docs/acceptance-") && !strings.HasPrefix(ref, "docs/parity/") {
						continue
					}
					if seenInStr[ref] {
						continue
					}
					seenInStr[ref] = true
					recordRef(rel, fieldPath, ref)
				}
			}
		}
		walkVal(root, "", "")
		return nil
	})
	if err != nil {
		hits = append(hits, fmt.Sprintf("walk docs/parity: %v", err))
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

	t.Run("archived-git-ref-verified-with-git-cat-file", func(t *testing.T) {
		tmp := setupClean(t)
		revDir := filepath.Join(tmp, "docs", "review-20261022")
		parityDir := filepath.Join(tmp, "docs", "parity")
		if err := os.MkdirAll(revDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(parityDir, 0o755); err != nil {
			t.Fatal(err)
		}
		roundDoc := filepath.Join(revDir, "round133.md")
		if err := os.WriteFile(roundDoc, []byte("# round 133\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{
			"go.mod":     "module example.com/test\n\ngo 1.24\n",
			".gitignore": "*.tmp\n",
			"README.md":  "# Test\n",
		} {
			if err := os.WriteFile(filepath.Join(tmp, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if out, err := exec.Command("git", "-C", tmp, "init").CombinedOutput(); err != nil {
			t.Fatalf("git init failed: %v\n%s", err, string(out))
		}
		if out, err := exec.Command("git", "-C", tmp, "add", "-A").CombinedOutput(); err != nil {
			t.Fatalf("git add failed: %v\n%s", err, string(out))
		}
		if out, err := exec.Command("git", "-C", tmp, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-m", "init").CombinedOutput(); err != nil {
			t.Fatalf("git commit failed: %v\n%s", err, string(out))
		}
		shaBytes, err := exec.Command("git", "-C", tmp, "rev-parse", "--short=8", "HEAD").Output()
		if err != nil {
			t.Fatalf("git rev-parse failed: %v", err)
		}
		sha := strings.TrimSpace(string(shaBytes))
		if err := os.Remove(roundDoc); err != nil {
			t.Fatal(err)
		}

		okJSON := fmt.Sprintf(`{"tree":"%s:docs/review-20261022","file":"%s:docs/review-20261022/round133.md","gomod":"%s:go.mod","ignore":"%s:.gitignore","readme":"%s:README.md","port":"%s:8080"}`, sha, sha, sha, sha, sha, sha)
		if err := os.WriteFile(filepath.Join(parityDir, "ok.json"), []byte(okJSON), 0o644); err != nil {
			t.Fatal(err)
		}
		badJSON := fmt.Sprintf(`{"badTree":"%s:docs/review-20261022/round127-157","badCommit":"deadbeef:docs/status.md","badRootFile":"%s:MISSING-ROOT.md","badBackup":"%s:README.md.backup","badGoMod":"%s:go.mod.backup","badDot":"%s:.missing-dotfile","missingActions":"see ACTIONS.md","missingDeleted":"see docs/deleted.md"}`, sha, sha, sha, sha, sha)
		if err := os.WriteFile(filepath.Join(parityDir, "other.json"), []byte(badJSON), 0o644); err != nil {
			t.Fatal(err)
		}

		hits, err := checkDocSurface(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 8 {
			t.Fatalf("got %v, want 8 broken ref hits in other.json", hits)
		}
		for _, sub := range []string{"round127-157", "deadbeef:docs/status.md", "MISSING-ROOT.md", "README.md.backup", "go.mod.backup", ".missing-dotfile", "ACTIONS.md", "docs/deleted.md"} {
			found := false
			for _, h := range hits {
				if strings.Contains(h, sub) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("missing expected hit %q in %v", sub, hits)
			}
		}
	})

	t.Run("retained-review-doc-pruned-and-archived-refs", func(t *testing.T) {
		tmp := setupClean(t)
		revDir := filepath.Join(tmp, "docs", "review-20261022")
		if err := os.MkdirAll(revDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		statusFile := filepath.Join(tmp, "docs", "status.md")
		if err := os.WriteFile(statusFile, []byte("# old status\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{
			"go.mod":    "module example.com/test\n\ngo 1.24\n",
			"README.md": "# Test\n",
		} {
			if err := os.WriteFile(filepath.Join(tmp, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if out, err := exec.Command("git", "-C", tmp, "init").CombinedOutput(); err != nil {
			t.Fatalf("git init failed: %v\n%s", err, string(out))
		}
		if out, err := exec.Command("git", "-C", tmp, "add", "-A").CombinedOutput(); err != nil {
			t.Fatalf("git add failed: %v\n%s", err, string(out))
		}
		if out, err := exec.Command("git", "-C", tmp, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-m", "init").CombinedOutput(); err != nil {
			t.Fatalf("git commit failed: %v\n%s", err, string(out))
		}
		shaBytes, err := exec.Command("git", "-C", tmp, "rev-parse", "--short=8", "HEAD").Output()
		if err != nil {
			t.Fatalf("git rev-parse failed: %v", err)
		}
		sha := strings.TrimSpace(string(shaBytes))
		if err := os.Remove(statusFile); err != nil {
			t.Fatal(err)
		}

		// Valid archived ref passes.
		okDoc := filepath.Join(revDir, "round-ok.md")
		if err := os.WriteFile(okDoc, []byte("archived ref `"+sha+":docs/status.md` ok.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if hits, err := checkDocSurface(tmp); err != nil || len(hits) != 0 {
			t.Fatalf("valid archived ref produced unexpected hits: %v (err=%v)", hits, err)
		}

		// Bare pruned doc ref (including docs/fix-plan-20261020.md) and broken archived ref fail.
		badDoc := filepath.Join(revDir, "round-bad.md")
		if err := os.WriteFile(badDoc, []byte("see docs/status.md and docs/fix-plan-20261020.md and docs/parity/gap-matrix-20261024.md and "+sha+":docs/missing.md\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := checkDocSurface(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 4 {
			t.Fatalf("got %v, want 4 hits for bare pruned/missing refs", hits)
		}
	})
}
