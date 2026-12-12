package sidebar

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

type sessionSearchTerm struct {
	label string
	runes []rune
	id    string
}

func sessionSearchTerms(query string) []sessionSearchTerm {
	var terms []sessionSearchTerm
	for _, word := range strings.Fields(query) {
		if label := foldSessionSearchLabel(word); label != "" {
			terms = append(terms, sessionSearchTerm{label: label, runes: []rune(label), id: strings.ToLower(word)})
		}
	}
	return terms
}

func foldSessionSearchLabel(label string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFKD.String(strings.TrimSpace(label)))
}

// The copied ID is an exact address, never a fuzzy name. Otherwise each term
// must match the title, workspace or contiguous ID, with name matches ranked
// ahead of ID fragments. Only use this after ordinary row admission.
func localSessionSearchScore(terms []sessionSearchTerm, id, title, workspace string) int {
	if len(terms) == 0 {
		return 0
	}
	id = strings.ToLower(id)
	if len(terms) == 1 && id == terms[0].id {
		return 5
	}
	title, workspace = foldSessionSearchLabel(title), foldSessionSearchLabel(workspace)
	total := 0
	for _, term := range terms {
		score := max(sessionSearchLabelScore(title, term), sessionSearchLabelScore(workspace, term))
		if score == 0 && strings.Contains(id, term.id) {
			score = 1
		}
		if score == 0 {
			return 0
		}
		total += score
	}
	return total
}

func sessionSearchLabelScore(label string, term sessionSearchTerm) int {
	if strings.HasPrefix(label, term.label) {
		return 4
	}
	if strings.Contains(label, term.label) {
		return 3
	}
	// Find an ordered abbreviation beginning at a word boundary, without
	// turning short queries into arbitrary matches starting mid-word.
	matched, atWordStart := 0, true
	for _, r := range label {
		if r == term.runes[matched] && (matched != 0 || atWordStart) {
			matched++
			if matched == len(term.runes) {
				return 2
			}
		}
		atWordStart = !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}
	return 0
}
