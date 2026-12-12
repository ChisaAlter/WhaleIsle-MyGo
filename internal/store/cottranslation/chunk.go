package cottranslation

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// DefaultMaxTextChars is used when the Host reports a non-positive limit.
const DefaultMaxTextChars = 2000

// Segment is one contiguous slice of a reasoning body. Verbatim segments
// (fenced code blocks, inline code spans, whitespace separators, or streaming
// tails) are kept untouched; Translatable segments are sent to the Host
// translation RPC and cached by content hash.
type Segment struct {
	Text         string
	Translatable bool
}

// SegmentText splits body into verbatim and translatable Markdown segments.
//
// Fenced code blocks (``` or ~~~) and inline code spans (`...`) are always
// preserved verbatim. Each translatable segment is bounded to at most maxChars
// UTF-16 code units (matching JavaScript string.length on the Host).
//
// When streaming is true, only completed paragraphs (before the last "\n\n"
// outside an unclosed fence) produce translatable segments; any trailing
// incomplete line or paragraph is emitted verbatim so token-by-token streaming
// never triggers repeated paid translation RPCs.
func SegmentText(body string, maxChars int, streaming bool) []Segment {
	if body == "" {
		return nil
	}
	if maxChars <= 0 {
		maxChars = DefaultMaxTextChars
	}

	prefix, tail := splitStreamingBoundary(body, streaming)
	var out []Segment
	if prefix != "" {
		blocks := splitFencedCodeBlocks(prefix)
		for _, blk := range blocks {
			if !blk.Translatable {
				out = appendSegment(out, blk)
				continue
			}
			for _, tok := range splitInlineCode(blk.Text) {
				if !tok.Translatable {
					out = appendSegment(out, tok)
					continue
				}
				for _, piece := range splitProseMaxChars(tok.Text, maxChars) {
					out = appendSegment(out, piece)
				}
			}
		}
	}
	if tail != "" {
		out = appendSegment(out, Segment{Text: tail, Translatable: false})
	}
	return out
}

func appendSegment(dst []Segment, seg Segment) []Segment {
	if seg.Text == "" {
		return dst
	}
	if !seg.Translatable && len(dst) > 0 && !dst[len(dst)-1].Translatable {
		dst[len(dst)-1].Text += seg.Text
		return dst
	}
	return append(dst, seg)
}

// splitStreamingBoundary separates the settled, completed-paragraph prefix from
// the still-streaming tail. When streaming is false, the entire body is settled.
func splitStreamingBoundary(body string, streaming bool) (prefix, tail string) {
	if !streaming {
		return body, ""
	}
	// Walk line-by-line tracking fenced code state so a "\n\n" inside an
	// unclosed fence never splits the fence in half.
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	lastBoundary := 0
	pos := 0
	n := len(body)
	for pos < n {
		lineStart := pos
		nl := strings.IndexByte(body[pos:], '\n')
		var lineEnd int
		if nl < 0 {
			lineEnd = n
		} else {
			lineEnd = pos + nl + 1
		}
		line := strings.TrimRight(body[lineStart:lineEnd], "\r\n")
		pos = lineEnd

		if !inFence {
			if ch, flen, ok := parseFenceOpen(line); ok {
				inFence = true
				fenceChar = ch
				fenceLen = flen
				continue
			}
			// A blank line that ends with '\n' completes the preceding paragraph.
			if strings.TrimSpace(line) == "" && strings.HasSuffix(body[lineStart:lineEnd], "\n") {
				lastBoundary = lineEnd
			}
		} else if isFenceClose(line, fenceChar, fenceLen) {
			inFence = false
			fenceChar = 0
			fenceLen = 0
		}
	}
	if lastBoundary <= 0 {
		return "", body
	}
	return body[:lastBoundary], body[lastBoundary:]
}

// splitFencedCodeBlocks separates fenced code blocks (``` / ~~~) from prose.
func splitFencedCodeBlocks(s string) []Segment {
	var out []Segment
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	segStart := 0
	pos := 0
	n := len(s)

	for pos < n {
		lineStart := pos
		nl := strings.IndexByte(s[pos:], '\n')
		var lineEnd int
		if nl < 0 {
			lineEnd = n
		} else {
			lineEnd = pos + nl + 1
		}
		line := strings.TrimRight(s[lineStart:lineEnd], "\r\n")
		pos = lineEnd

		if !inFence {
			if ch, flen, ok := parseFenceOpen(line); ok {
				if lineStart > segStart {
					out = appendSegment(out, Segment{Text: s[segStart:lineStart], Translatable: true})
				}
				inFence = true
				fenceChar = ch
				fenceLen = flen
				segStart = lineStart
			}
		} else if isFenceClose(line, fenceChar, fenceLen) {
			out = appendSegment(out, Segment{Text: s[segStart:lineEnd], Translatable: false})
			inFence = false
			fenceChar = 0
			fenceLen = 0
			segStart = lineEnd
		}
	}
	if segStart < n {
		out = appendSegment(out, Segment{Text: s[segStart:], Translatable: !inFence})
	}
	return out
}

func parseFenceOpen(line string) (char byte, length int, ok bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	i := 0
	for i < len(trimmed) && trimmed[i] == ch {
		i++
	}
	if i < 3 {
		return 0, 0, false
	}
	// Per CommonMark, backtick info strings cannot contain backticks.
	if ch == '`' && strings.IndexByte(trimmed[i:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, i, true
}

func isFenceClose(line string, char byte, openLen int) bool {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) < openLen {
		return false
	}
	i := 0
	for i < len(trimmed) && trimmed[i] == char {
		i++
	}
	if i < openLen {
		return false
	}
	return strings.TrimSpace(trimmed[i:]) == ""
}

// splitInlineCode separates Markdown inline code spans (`...`) from prose.
func splitInlineCode(s string) []Segment {
	var out []Segment
	pos := 0
	segStart := 0
	n := len(s)

	for pos < n {
		if s[pos] != '`' {
			pos++
			continue
		}
		tickStart := pos
		for pos < n && s[pos] == '`' {
			pos++
		}
		tickLen := pos - tickStart
		closeIdx := findMatchingBackticks(s, pos, tickLen)
		if closeIdx < 0 {
			// Unmatched backticks stay in prose.
			continue
		}
		if tickStart > segStart {
			out = appendSegment(out, Segment{Text: s[segStart:tickStart], Translatable: true})
		}
		end := closeIdx + tickLen
		out = appendSegment(out, Segment{Text: s[tickStart:end], Translatable: false})
		pos = end
		segStart = end
	}
	if segStart < n {
		out = appendSegment(out, Segment{Text: s[segStart:], Translatable: true})
	}
	return out
}

func findMatchingBackticks(s string, start, tickLen int) int {
	n := len(s)
	pos := start
	for pos < n {
		if s[pos] != '`' {
			pos++
			continue
		}
		runStart := pos
		for pos < n && s[pos] == '`' {
			pos++
		}
		if pos-runStart == tickLen {
			return runStart
		}
	}
	return -1
}

// splitProseMaxChars trims surrounding whitespace into verbatim segments and
// splits prose into translatable chunks bounded by maxChars UTF-16 code units.
func splitProseMaxChars(s string, maxChars int) []Segment {
	if s == "" {
		return nil
	}
	// First split on paragraph boundaries ("\n\n") so caching works per
	// paragraph and streaming appends hit cached earlier paragraphs.
	var out []Segment
	rem := s
	for rem != "" {
		idx := strings.Index(rem, "\n\n")
		var part, sep string
		if idx >= 0 {
			part = rem[:idx]
			end := idx + 2
			for end < len(rem) && rem[end] == '\n' {
				end++
			}
			sep = rem[idx:end]
			rem = rem[end:]
		} else {
			part = rem
			rem = ""
		}
		out = appendProsePart(out, part, maxChars)
		if sep != "" {
			out = appendSegment(out, Segment{Text: sep, Translatable: false})
		}
	}
	return out
}

func appendProsePart(dst []Segment, part string, maxChars int) []Segment {
	if part == "" {
		return dst
	}
	lead, core, trail := splitOuterWhitespace(part)
	if lead != "" {
		dst = appendSegment(dst, Segment{Text: lead, Translatable: false})
	}
	if core != "" {
		if !hasTranslatableContent(core) {
			dst = appendSegment(dst, Segment{Text: core, Translatable: false})
		} else if utf16Len(core) <= maxChars {
			dst = appendSegment(dst, Segment{Text: core, Translatable: true})
		} else {
			for _, chunk := range chunkString(core, maxChars) {
				cLead, cCore, cTrail := splitOuterWhitespace(chunk)
				if cLead != "" {
					dst = appendSegment(dst, Segment{Text: cLead, Translatable: false})
				}
				if cCore != "" {
					dst = appendSegment(dst, Segment{Text: cCore, Translatable: hasTranslatableContent(cCore)})
				}
				if cTrail != "" {
					dst = appendSegment(dst, Segment{Text: cTrail, Translatable: false})
				}
			}
		}
	}
	if trail != "" {
		dst = appendSegment(dst, Segment{Text: trail, Translatable: false})
	}
	return dst
}

func splitOuterWhitespace(s string) (lead, core, trail string) {
	start := 0
	for start < len(s) {
		r, size := utf8.DecodeRuneInString(s[start:])
		if !unicode.IsSpace(r) {
			break
		}
		start += size
	}
	end := len(s)
	for end > start {
		r, size := utf8.DecodeLastRuneInString(s[:end])
		if !unicode.IsSpace(r) {
			break
		}
		end -= size
	}
	return s[:start], s[start:end], s[end:]
}

func hasTranslatableContent(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return true
		}
	}
	return false
}

// utf16Len returns the UTF-16 code unit length matching JavaScript string.length.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func chunkString(s string, maxChars int) []string {
	var chunks []string
	rem := s
	for rem != "" {
		if utf16Len(rem) <= maxChars {
			chunks = append(chunks, rem)
			break
		}
		cut := findCutIndex(rem, maxChars)
		if cut <= 0 {
			// Single rune larger than maxChars (only possible if maxChars == 1 and surrogate pair).
			_, size := utf8.DecodeRuneInString(rem)
			cut = size
		}
		chunks = append(chunks, rem[:cut])
		rem = rem[cut:]
	}
	return chunks
}

func findCutIndex(s string, maxChars int) int {
	limitByte := 0
	units := 0
	for i, r := range s {
		u := 1
		if r > 0xFFFF {
			u = 2
		}
		if units+u > maxChars {
			break
		}
		units += u
		limitByte = i + utf8.RuneLen(r)
	}
	if limitByte == 0 {
		return 0
	}
	window := s[:limitByte]
	// Prefer newline boundary.
	if idx := strings.LastIndexByte(window, '\n'); idx > 0 {
		return idx + 1
	}
	// Prefer sentence boundary.
	for _, sep := range []string{"。", "！", "？", ". ", "! ", "? "} {
		if idx := strings.LastIndex(window, sep); idx > 0 {
			return idx + len(sep)
		}
	}
	// Prefer whitespace boundary.
	if idx := strings.LastIndexFunc(window, unicode.IsSpace); idx > 0 {
		_, size := utf8.DecodeRuneInString(window[idx:])
		return idx + size
	}
	return limitByte
}
