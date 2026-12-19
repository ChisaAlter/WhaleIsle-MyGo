package projectlegacy

import (
	"fmt"
	"sort"
	"strings"

	"whaleisle/internal/desktop/captain"
)

// LegacyLinkRef is the idempotency identity of one imported revision.
func LegacyLinkRef(projectID, requestID string, revision int) string {
	return fmt.Sprintf("legacy-project:%s/%s@%d", projectID, requestID, revision)
}

// legacyLinkPrefix matches every imported revision of one request.
func legacyLinkPrefix(projectID, requestID string) string {
	return fmt.Sprintf("legacy-project:%s/%s@", projectID, requestID)
}

// ImportResult reports one import action's outcome per request.
type ImportResult struct {
	ItemUID    string `json:"itemUid,omitempty"`
	ItemNumber int    `json:"itemNumber,omitempty"`
	Existing   bool   `json:"existing,omitempty"`
	Supersedes string `json:"supersedes,omitempty"`
	Skipped    bool   `json:"skipped,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// ImportRequest converts one legacy request into a Captain work item owned by
// botID, applying the mapping decided for phase 6f-1:
//
//   - queue state discussing|queued → planned, active → working; a request
//     with no queue row (discussing never queued) maps to planned
//   - cancelled → skipped unless includeCancelled, then created and
//     immediately cancelled with the fixed legacy reason
//   - an open humanAsk on the current revision → needs_you with the question
//     and its options
//   - title ← request title (or the current version's), description ← goal +
//     constraints, doneMeans ← 验收条件 lines
//   - idempotent per (project, request, revision): a re-import returns the
//     existing item; a newer revision creates a new item carrying a
//     supersedes link at the previous import
//
// Writes go through captain.Service.Apply as the owner principal — execCreate
// only restricts bot actors, so owner-created bot-owned items need no new
// path (captain/exec.go:13-17).
func ImportRequest(service *captain.Service, project Project, request Request, botID string, includeCancelled bool) (ImportResult, error) {
	if service == nil {
		return ImportResult{}, fmt.Errorf("projectlegacy: captain service is unavailable")
	}
	if strings.TrimSpace(botID) == "" {
		return ImportResult{}, fmt.Errorf("projectlegacy: no target bot selected")
	}
	ref := LegacyLinkRef(project.ID, request.ID, request.Revision)
	prefix := legacyLinkPrefix(project.ID, request.ID)
	var existing, superseded *captain.Item
	items := service.FindByLink(captain.LinkLegacyProject, legacyLinkPrefix(project.ID, request.ID)+"*")
	for i := range items {
		item := &items[i]
		for _, link := range item.Links {
			if link.Kind != captain.LinkLegacyProject {
				continue
			}
			if link.Ref == ref {
				existing = item
			} else if strings.HasPrefix(link.Ref, prefix) {
				if superseded == nil || item.Number > superseded.Number {
					superseded = item
				}
			}
		}
	}
	if existing != nil {
		return ImportResult{ItemUID: existing.UID, ItemNumber: existing.Number, Existing: true}, nil
	}

	state := "discussing"
	if request.Queue != nil && request.Queue.State != "" {
		state = request.Queue.State
	}
	if state == "cancelled" && !includeCancelled {
		return ImportResult{Skipped: true, Reason: "legacy project cancelled"}, nil
	}

	version := currentVersion(request)
	status := captain.StatusPlanned
	var ask *captain.Ask
	switch {
	case request.Ask != nil && request.Ask.RequestRevision == request.Revision && strings.TrimSpace(request.Ask.Question) != "":
		status = captain.StatusNeedsYou
		ask = &captain.Ask{Questions: []captain.AskQuestion{{
			Prompt:  request.Ask.Question,
			Options: askOptions(request.Ask.Options),
		}}}
	case state == "active":
		status = captain.StatusWorking
	}

	title := strings.TrimSpace(request.Title)
	if version != nil && strings.TrimSpace(version.Title) != "" {
		title = strings.TrimSpace(version.Title)
	}
	description := ""
	doneMeans := ""
	if version != nil {
		description = legacyDescription(version)
		doneMeans = strings.Join(version.Conditions, "\n")
	}
	links := []captain.Link{{Kind: captain.LinkLegacyProject, Ref: ref}}
	if superseded != nil {
		links = append(links, captain.Link{Kind: captain.LinkSupersedes, Ref: superseded.UID})
	}

	cmd := captain.Command{
		Type:        captain.CmdCreate,
		OwnerBotID:  botID,
		Title:       &title,
		Description: &description,
		DoneMeans:   &doneMeans,
		Status:      &status,
		Links:       links,
		Ask:         ask,
		RequestID:   "legacy-import-" + ref,
	}
	result, err := service.Apply(cmd, captain.OwnerPrincipal())
	if err != nil {
		return ImportResult{}, err
	}
	out := ImportResult{Supersedes: ""}
	if result.Item != nil {
		out.ItemUID = result.Item.UID
		out.ItemNumber = result.Item.Number
	}
	if superseded != nil {
		out.Supersedes = superseded.UID
	}

	if state == "cancelled" {
		reason := "legacy project cancelled"
		cancel := captain.Command{
			Type:      captain.CmdCancel,
			UID:       out.ItemUID,
			Reason:    &reason,
			RequestID: "legacy-import-cancel-" + ref,
		}
		if _, err := service.Apply(cancel, captain.OwnerPrincipal()); err != nil {
			return out, fmt.Errorf("projectlegacy: imported but could not cancel: %w", err)
		}
	}
	return out, nil
}

// ImportProjectOpenRequests imports every non-archived, non-cancelled request
// of one project in queue order (active first, then queued by order, then
// discussing). Returns one result per request in input order; per-request
// failures are captured in Reason instead of failing the batch.
func ImportProjectOpenRequests(service *captain.Service, project Project, requests []Request, botID string) []ImportResult {
	ordered := append([]Request(nil), requests...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return importRank(ordered[i]) < importRank(ordered[j])
	})
	byID := map[string]ImportResult{}
	for _, request := range ordered {
		if request.ArchivedAt != 0 {
			byID[request.ID] = ImportResult{Skipped: true, Reason: "archived"}
			continue
		}
		result, err := ImportRequest(service, project, request, botID, false)
		if err != nil {
			result = ImportResult{Skipped: true, Reason: err.Error()}
		}
		byID[request.ID] = result
	}
	out := make([]ImportResult, len(requests))
	for i, request := range requests {
		out[i] = byID[request.ID]
	}
	return out
}

func importRank(request Request) int {
	state := ""
	if request.Queue != nil {
		state = request.Queue.State
	}
	order := 0
	if request.Queue != nil && request.Queue.Order != nil {
		order = *request.Queue.Order
	}
	switch state {
	case "active":
		return order
	case "queued":
		return 1000 + order
	default:
		return 2000 + order
	}
}

func currentVersion(request Request) *RequestVersion {
	for i := range request.Versions {
		if request.Versions[i].Revision == request.Revision {
			return &request.Versions[i]
		}
	}
	if len(request.Versions) == 0 {
		return nil
	}
	return &request.Versions[len(request.Versions)-1]
}

func legacyDescription(version *RequestVersion) string {
	parts := []string{strings.TrimSpace(version.Goal)}
	if len(version.Constraints) > 0 {
		parts = append(parts, "约束：\n"+strings.Join(version.Constraints, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

func askOptions(labels []string) []captain.AskOption {
	out := make([]captain.AskOption, 0, len(labels))
	for _, label := range labels {
		out = append(out, captain.AskOption{Label: label})
	}
	return out
}
