package projectflow

import (
	"context"
	"fmt"
	"strings"
)

const (
	maxSearchPagesPerKind = 20
	maxSearchPageItems    = 100
	maxSearchVisibleHits  = 60
)

type RequestSearchHit struct {
	ID, Title, Kind string
	Revision        int
}

type RequestSearchResult struct {
	Hits    []RequestSearchHit
	Pages   int
	Partial bool
}

// RequestSearchText is shared with the preview's local filter. No hidden
// details or per-result request is needed for a title or goal match.
func RequestSearchText(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func RequestMatchesText(card RequestCard, query string) bool {
	return query == "" || strings.Contains(strings.ToLower(card.Title), query) ||
		strings.Contains(strings.ToLower(card.GoalPreview), query) || strings.Contains(strings.ToLower(card.Goal), query)
}

func ValidRequestSearch(query string) bool { return query != "" && len(query) <= 512 }

// SearchRequests visits the current project's admitted lists only. Nothing
// mutates or replaces the caller's per-category cursor. There is no versioned
// search snapshot on this Host; changing totals, overlapping IDs and caps
// therefore produce an explicitly partial result instead of claiming completeness.
func (c Client) SearchRequests(ctx context.Context, projectID, query string) (RequestSearchResult, error) {
	query = RequestSearchText(query)
	if projectID == "" || !ValidRequestSearch(query) {
		return RequestSearchResult{}, fmt.Errorf("select a Project and enter a short search")
	}
	var result RequestSearchResult
	seen := make(map[string]string)
	for _, kind := range [...]string{"current", "completed", "cancelled", "archived"} {
		cursor, total, read := "", -1, 0
		cursors := map[string]bool{"": true}
		for i := 0; i < maxSearchPagesPerKind; i++ {
			if err := ctx.Err(); err != nil {
				return RequestSearchResult{}, err
			}
			page, err := c.Requests(ctx, projectID, kind, cursor)
			if err != nil {
				return RequestSearchResult{}, err
			}
			read += len(page.Items)
			if len(page.Items) > maxSearchPageItems || page.Total < len(page.Items) {
				return RequestSearchResult{}, fmt.Errorf("invalid Project search page")
			}
			if total >= 0 && total != page.Total {
				result.Partial = true
			}
			total = page.Total
			result.Pages++
			for _, card := range page.Items {
				if card.ProjectID != projectID || card.ID == "" || len(card.ID) > 256 || card.Revision < 1 {
					return RequestSearchResult{}, fmt.Errorf("Project search item identity does not match")
				}
				if other, exists := seen[card.ID]; exists {
					if other == kind {
						return RequestSearchResult{}, fmt.Errorf("repeated item in Project search page")
					}
					result.Partial = true
					continue
				}
				seen[card.ID] = kind
				if RequestMatchesText(card, query) {
					if len(result.Hits) < maxSearchVisibleHits {
						result.Hits = append(result.Hits, RequestSearchHit{card.ID, card.Title, kind, card.Revision})
					} else {
						result.Partial = true
					}
				}
			}
			if page.NextCursor == nil {
				result.Partial = result.Partial || read != total
				break
			}
			cursor = *page.NextCursor
			if cursors[cursor] || len(cursor) > 256 || strings.TrimSpace(cursor) == "" || len(page.Items) == 0 {
				return RequestSearchResult{}, fmt.Errorf("Project search cursor did not advance")
			}
			cursors[cursor] = true
			if i == maxSearchPagesPerKind-1 {
				result.Partial = true
			}
		}
	}
	return result, nil
}
