package workspacefs

import (
	"path"
	"strings"
	"unicode"
)

// Match the original project file picker: ignore a leading mention/path prefix
// and whitespace, then find the query characters in order within the path.
func normalizeFileSearch(query string) string {
	query = strings.TrimLeft(strings.TrimSpace(query), "@./")
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, query)
}

func matchesFileSearch(path, query string) bool {
	needle := []rune(query)
	if len(needle) == 0 {
		return true
	}
	at := 0
	for _, ch := range path {
		if unicode.ToLower(ch) == needle[at] {
			at++
			if at == len(needle) {
				return true
			}
		}
	}
	return false
}

// ScoreFileSearch evaluates whether relPath matches query as an ordered
// subsequence and returns a relevance score. Higher scores indicate better
// matches, rewarding exact/prefix basename hits, path/word/camelCase segment
// boundaries, consecutive character runs, and shorter relative paths.
func ScoreFileSearch(relPath, query string) (int, bool) {
	needle := []rune(normalizeFileSearch(query))
	if len(needle) == 0 {
		return 0, true
	}
	raw := []rune(relPath)
	if len(raw) == 0 {
		return 0, false
	}
	lower := make([]rune, len(raw))
	for i, r := range raw {
		lower[i] = unicode.ToLower(r)
	}

	// Quick subsequence check to reject non-matches in O(N).
	at := 0
	for _, ch := range lower {
		if ch == needle[at] {
			at++
			if at == len(needle) {
				break
			}
		}
	}
	if at != len(needle) {
		return 0, false
	}

	baseStart := 0
	for i := len(raw) - 1; i >= 0; i-- {
		if raw[i] == '/' || raw[i] == '\\' {
			baseStart = i + 1
			break
		}
	}

	// Score best subsequence alignment. Prefer matching inside the basename
	// when the entire query matches the basename, and compare against full-path
	// alignment so path-qualified queries (e.g. "frame/wpc") also score well.
	best := scoreSubsequence(raw, lower, needle, 0, baseStart)
	if baseStart > 0 && baseStart < len(raw) {
		if baseScore, ok := scoreSubsequenceFrom(raw, lower, needle, baseStart, baseStart); ok && baseScore > best {
			best = baseScore
		}
	}

	// Basename exact / prefix / contiguous substring bonuses.
	baseLower := strings.ToLower(path.Base(strings.ReplaceAll(relPath, `\`, "/")))
	needleStr := string(needle)
	switch {
	case baseLower == needleStr:
		best += 2000
	case strings.HasPrefix(baseLower, needleStr):
		best += 1200
	case strings.Contains(baseLower, needleStr):
		best += 650
	}

	// Prefer shorter relative paths when match quality is otherwise tied.
	best -= len(raw)
	return best, true
}

func scoreSubsequence(raw, lower, needle []rune, start, baseStart int) int {
	score, _ := scoreSubsequenceFrom(raw, lower, needle, start, baseStart)
	return score
}

func scoreSubsequenceFrom(raw, lower, needle []rune, start, baseStart int) (int, bool) {
	// DP over needle positions to find the highest-scoring alignment (bounded by
	// practical path lengths; fallback to greedy for huge paths).
	n := len(raw) - start
	m := len(needle)
	if m == 0 {
		return 0, true
	}
	if n < m {
		return 0, false
	}
	if n*m > 4096 {
		return scoreSubsequenceGreedy(raw, lower, needle, start, baseStart)
	}

	const negInf = -1 << 28
	// prevBest[i] = best score matching needle[0..k-1] ending at raw[start+i]
	// prevStreak[i] = consecutive streak length at that position
	prevScore := make([]int, n)
	currScore := make([]int, n)
	for i := range prevScore {
		prevScore[i] = negInf
	}

	for k := 0; k < m; k++ {
		for i := range currScore {
			currScore[i] = negInf
		}
		bestPrefix := negInf
		bestPrefixIdx := -1
		for i := k; i < n; i++ {
			if k > 0 && prevScore[i-1] > negInf/2 {
				cand := prevScore[i-1]
				if bestPrefixIdx < 0 || cand-(i-1)*2 > bestPrefix-bestPrefixIdx*2 {
					bestPrefix = cand
					bestPrefixIdx = i - 1
				}
			}
			pos := start + i
			if lower[pos] != needle[k] {
				continue
			}
			charBonus := charMatchBonus(raw, pos, baseStart)
			if k == 0 {
				currScore[i] = charBonus
				if pos == baseStart {
					currScore[i] += 120
				}
				continue
			}
			bestHere := negInf
			// Consecutive match from i-1.
			if prevScore[i-1] > negInf/2 {
				bestHere = prevScore[i-1] + charBonus + 75
			}
			// Non-consecutive match from best prior position.
			if bestPrefixIdx >= 0 {
				gap := i - bestPrefixIdx - 1
				cand := bestPrefix + charBonus - gap*2
				if cand > bestHere {
					bestHere = cand
				}
			}
			currScore[i] = bestHere
		}
		prevScore, currScore = currScore, prevScore
	}

	best := negInf
	for _, s := range prevScore {
		if s > best {
			best = s
		}
	}
	if best <= negInf/2 {
		return 0, false
	}
	return best, true
}

func scoreSubsequenceGreedy(raw, lower, needle []rune, start, baseStart int) (int, bool) {
	score := 0
	prevPos := -1
	k := 0
	for pos := start; pos < len(raw) && k < len(needle); pos++ {
		if lower[pos] != needle[k] {
			continue
		}
		score += charMatchBonus(raw, pos, baseStart)
		if prevPos >= 0 {
			if pos == prevPos+1 {
				score += 75
			} else {
				score -= (pos - prevPos - 1) * 2
			}
		} else if pos == baseStart {
			score += 120
		}
		prevPos = pos
		k++
	}
	if k != len(needle) {
		return 0, false
	}
	return score, true
}

func charMatchBonus(raw []rune, pos, baseStart int) int {
	bonus := 10
	if pos >= baseStart {
		bonus += 45
	}
	if isSearchBoundary(raw, pos) {
		bonus += 90
	}
	return bonus
}

func isSearchBoundary(raw []rune, pos int) bool {
	if pos == 0 {
		return true
	}
	prev := raw[pos-1]
	switch prev {
	case '/', '\\', '_', '-', '.', ' ':
		return true
	}
	return unicode.IsLower(prev) && unicode.IsUpper(raw[pos])
}
