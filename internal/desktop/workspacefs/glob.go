package workspacefs

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrInvalidGlob is returned when an include or exclude glob pattern has invalid syntax.
var ErrInvalidGlob = errors.New("workspacefs: invalid glob pattern")

type compiledGlob struct {
	raw        string
	fileRe     *regexp.Regexp
	dirPruneRe *regexp.Regexp
}

// GlobFilter evaluates session-level include and exclude glob patterns against
// slash-normalized workspace-relative paths.
type GlobFilter struct {
	include []compiledGlob
	exclude []compiledGlob
}

// ParseGlobList splits a comma-separated glob input into trimmed, slash-normalized
// patterns. Commas inside character classes [...] are preserved.
func ParseGlobList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	var buf strings.Builder
	inClass := false
	escaped := false
	flush := func() {
		pat := normalizeGlobPattern(buf.String())
		buf.Reset()
		if pat != "" {
			out = append(out, pat)
		}
	}
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if escaped {
			buf.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && inClass {
			buf.WriteByte(ch)
			escaped = true
			continue
		}
		switch ch {
		case '[':
			inClass = true
			buf.WriteByte(ch)
		case ']':
			inClass = false
			buf.WriteByte(ch)
		case ',':
			if !inClass {
				flush()
				continue
			}
			buf.WriteByte(ch)
		default:
			buf.WriteByte(ch)
		}
	}
	flush()
	return out
}

func normalizeGlobPattern(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	p = strings.TrimLeft(p, "/")
	return p
}

func normalizeRelForGlob(rel string) string {
	p := strings.ReplaceAll(rel, "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	p = strings.Trim(p, "/")
	return p
}

// CompileGlobFilter validates and compiles include and exclude glob pattern lists.
func CompileGlobFilter(include, exclude []string) (*GlobFilter, error) {
	f := &GlobFilter{}
	for _, raw := range include {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		pat := normalizeGlobPattern(raw)
		if pat == "" {
			return nil, fmt.Errorf("%w: %s", ErrInvalidGlob, raw)
		}
		cg, err := compileGlobPattern(pat)
		if err != nil {
			return nil, err
		}
		f.include = append(f.include, cg)
	}
	for _, raw := range exclude {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		pat := normalizeGlobPattern(raw)
		if pat == "" {
			return nil, fmt.Errorf("%w: %s", ErrInvalidGlob, raw)
		}
		cg, err := compileGlobPattern(pat)
		if err != nil {
			return nil, err
		}
		f.exclude = append(f.exclude, cg)
	}
	return f, nil
}

// Empty reports whether no include or exclude patterns are configured.
func (f *GlobFilter) Empty() bool {
	return f == nil || (len(f.include) == 0 && len(f.exclude) == 0)
}

// MatchFile reports whether a workspace-relative file path passes both exclude
// and include glob rules.
func (f *GlobFilter) MatchFile(rel string) bool {
	if f == nil || (len(f.include) == 0 && len(f.exclude) == 0) {
		return true
	}
	norm := normalizeRelForGlob(rel)
	if norm == "" {
		return false
	}
	for _, ex := range f.exclude {
		if ex.fileRe.MatchString(norm) {
			return false
		}
	}
	if len(f.include) == 0 {
		return true
	}
	for _, inc := range f.include {
		if inc.fileRe.MatchString(norm) {
			return true
		}
	}
	return false
}

// PruneDir reports whether a workspace-relative directory is deterministically
// excluded by an exclude glob (e.g., "dist/**", "vendor/", "**/node_modules/**")
// and can be skipped during traversal.
func (f *GlobFilter) PruneDir(rel string) bool {
	if f == nil || len(f.exclude) == 0 {
		return false
	}
	norm := normalizeRelForGlob(rel)
	if norm == "" {
		return false
	}
	for _, ex := range f.exclude {
		if ex.dirPruneRe != nil && ex.dirPruneRe.MatchString(norm) {
			return true
		}
	}
	return false
}

func compileGlobPattern(pat string) (compiledGlob, error) {
	dirOnly := strings.HasSuffix(pat, "/")
	clean := strings.TrimRight(pat, "/")
	if clean == "" {
		return compiledGlob{}, fmt.Errorf("%w: %s", ErrInvalidGlob, pat)
	}

	effective := clean
	if dirOnly {
		effective = clean + "/**"
	}

	fileRegexStr, err := globToRegex(effective)
	if err != nil {
		return compiledGlob{}, fmt.Errorf("%w: %s", ErrInvalidGlob, pat)
	}
	fileRe, err := regexp.Compile(fileRegexStr)
	if err != nil {
		return compiledGlob{}, fmt.Errorf("%w: %s", ErrInvalidGlob, pat)
	}

	var dirPruneRe *regexp.Regexp
	if dirOnly {
		dirRegexStr, err := globToRegex(clean)
		if err == nil {
			dirPruneRe, _ = regexp.Compile(dirRegexStr)
		}
	} else if strings.HasSuffix(clean, "/**") {
		prefix := strings.TrimSuffix(clean, "/**")
		if prefix != "" {
			dirRegexStr, err := globToRegex(prefix)
			if err == nil {
				dirPruneRe, _ = regexp.Compile(dirRegexStr)
			}
		} else {
			// Standalone "/**" excludes everything.
			dirPruneRe = regexp.MustCompile(`^.*$`)
		}
	} else if clean == "**" {
		dirPruneRe = regexp.MustCompile(`^.*$`)
	}

	return compiledGlob{
		raw:        pat,
		fileRe:     fileRe,
		dirPruneRe: dirPruneRe,
	}, nil
}

// globToRegex converts a normalized slash-separated glob pattern into an
// anchored RE2 regular expression.
func globToRegex(pat string) (string, error) {
	var b strings.Builder
	b.WriteByte('^')
	if !strings.Contains(pat, "/") {
		// Patterns without a path separator match the basename at any depth
		// (e.g. "*_test.go" matches "a/b/foo_test.go" and "foo_test.go").
		b.WriteString(`(?:.*/)?`)
	}

	i := 0
	n := len(pat)
	for i < n {
		ch := pat[i]
		switch ch {
		case '*':
			if i+1 < n && pat[i+1] == '*' {
				// Consume consecutive '*' (e.g. "**").
				for i+1 < n && pat[i+1] == '*' {
					i++
				}
				if i+1 < n && pat[i+1] == '/' {
					// "**/" matches zero or more directory segments.
					b.WriteString(`(?:.*/)?`)
					i += 2
					continue
				}
				// "**" at end or before non-slash matches anything including '/'.
				b.WriteString(`.*`)
				i++
				continue
			}
			b.WriteString(`[^/]*`)
			i++
		case '?':
			b.WriteString(`[^/]`)
			i++
		case '[':
			end, classExpr, err := parseGlobCharClass(pat, i)
			if err != nil {
				return "", err
			}
			b.WriteString(classExpr)
			i = end
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '\\':
			b.WriteByte('\\')
			b.WriteByte(ch)
			i++
		default:
			b.WriteByte(ch)
			i++
		}
	}
	b.WriteByte('$')
	return b.String(), nil
}

func parseGlobCharClass(pat string, start int) (int, string, error) {
	n := len(pat)
	i := start + 1
	if i >= n {
		return 0, "", ErrInvalidGlob
	}
	var b strings.Builder
	b.WriteByte('[')
	negated := false
	if pat[i] == '!' || pat[i] == '^' {
		negated = true
		b.WriteByte('^')
		i++
	}
	first := true
	closed := false
	for i < n {
		ch := pat[i]
		if ch == ']' && !first {
			closed = true
			i++
			break
		}
		if ch == '/' {
			return 0, "", ErrInvalidGlob
		}
		if ch == '\\' && i+1 < n {
			b.WriteByte('\\')
			b.WriteByte(pat[i+1])
			i += 2
			first = false
			continue
		}
		if ch == '\\' {
			return 0, "", ErrInvalidGlob
		}
		b.WriteByte(ch)
		i++
		first = false
	}
	if !closed || first {
		return 0, "", ErrInvalidGlob
	}
	if negated {
		// Negated character class must not match path separator '/'.
		b.WriteByte('/')
	}
	b.WriteByte(']')
	expr := b.String()
	if _, err := regexp.Compile(expr); err != nil {
		return 0, "", ErrInvalidGlob
	}
	return i, expr, nil
}
