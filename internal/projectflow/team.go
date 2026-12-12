package projectflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"whaleisle/internal/dsh"
)

const teamEnrichMaxConcurrency = 6

// TeamEnrichOptions configures optional shortcuts for team member enrichment.
// The zero value preserves full default enrichment (fetching session/list and
// session/projections for all non-Lead members).
type TeamEnrichOptions struct {
	// RunningBySession provides pre-populated session running status (for
	// example from a ready local session store). When non-nil, enrichTeamMembers
	// skips the session/list RPC and marks TeamProjection.StatusKnown = true.
	RunningBySession map[string]bool
	// KnownModelLabels holds previously resolved non-empty ModelLabel values
	// keyed by member session ID.
	KnownModelLabels map[string]string
	// SkipInactiveModels reuses KnownModelLabels for inactive members (outside
	// active/running/provisioning/CurrentTeam scope) instead of fetching
	// session/projections for them on background polls.
	SkipInactiveModels bool
}

type modelSelectionProjection struct {
	Next struct {
		Provider string          `json:"provider"`
		Model    json.RawMessage `json:"model"`
	} `json:"next"`
}

func decodeModelLabel(rawModel json.RawMessage) string {
	if len(rawModel) == 0 {
		return ""
	}
	var modelName string
	if err := json.Unmarshal(rawModel, &modelName); err == nil {
		return strings.TrimSpace(modelName)
	}
	var nested struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if err := json.Unmarshal(rawModel, &nested); err == nil && nested.Model != "" {
		if nested.Provider != "" {
			return nested.Provider + " / " + nested.Model
		}
		return nested.Model
	}
	return ""
}

type TeamMember struct {
	ModelLabel, ModelError string
	Running                bool   `json:"-"`
	ID                     string `json:"id"`
	Name                   string `json:"name"`
	Description            string `json:"description"`
	Role                   string `json:"role"`
	Phase                  string `json:"phase"`
	Error                  string `json:"error"`
}
type TeamTask struct {
	ID                 string   `json:"id"`
	Subject            string   `json:"subject"`
	Description        string   `json:"description"`
	Status             string   `json:"status"`
	OwnerName          string   `json:"ownerName"`
	BlockedBy          []string `json:"blockedBy"`
	WriteScopes        []string `json:"writeScopes"`
	WriteScopeWarnings []string `json:"writeScopeWarnings"`
	Ready              bool     `json:"ready"`
}
type TeamProjection struct {
	StatusKnown bool         `json:"-"`
	Members     []TeamMember `json:"members"`
	Tasks       []TeamTask   `json:"tasks"`
	Failure     string       `json:"failure"`
}
type Worker struct {
	SessionID   string `json:"sessionId"`
	Phase       string `json:"phase"`
	Stopped     bool   `json:"stopped"`
	ActiveRunID string `json:"activeRunId"`
	Error       string `json:"error"`
	Jobs        []struct {
		ID string `json:"id"`
	} `json:"jobs"`
}

// WaitingReason is the Host-provided reason a queued assignment cannot start.
type WaitingReason struct {
	Kind       string   `json:"kind"`
	WorkTitles []string `json:"workTitles"`
	Code       string   `json:"code"`
}

type Workstream struct {
	Group                string            `json:"group"`
	ID                   string            `json:"id"`
	Title                string            `json:"title"`
	Status               string            `json:"status"`
	WorkerSessionID      string            `json:"workerSessionId"`
	BlockedReason        string            `json:"blockedReason"`
	PendingSummary       bool              `json:"pendingSummary"`
	HasReport            bool              `json:"hasReport"`
	PrerequisitesChanged bool              `json:"prerequisitesChanged"`
	CurrentDelegationRef string            `json:"currentDelegationRef"`
	Ask                  *RequestAsk       `json:"ask,omitempty"`
	AutoRetry            *RequestAutoRetry `json:"autoRetry,omitempty"`
	Delegation           struct {
		Phase         string         `json:"phase"`
		WaitingReason *WaitingReason `json:"waitingReason"`
	} `json:"delegation"`
	SummaryFailure *struct {
		DelegationRef string  `json:"delegationRef"`
		RunID         string  `json:"runId"`
		At            float64 `json:"at"`
		Error         struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	} `json:"summaryFailure"`
}
type WorkPage struct {
	Workstreams []Workstream `json:"workstreams"`
	Workers     []Worker     `json:"workers"`
	NextCursor  *string      `json:"nextCursor"`
	HasMore     bool         `json:"hasMore"`
	Total       int          `json:"total"`
}
type Overview struct {
	Project     Project      `json:"project"`
	Workstreams []Workstream `json:"workstreams"`
	Workers     []Worker     `json:"workers"`
	WorkPage    struct {
		CurrentTotal      int     `json:"currentTotal"`
		CurrentCursor     *string `json:"currentCursor"`
		CurrentNextCursor *string `json:"currentNextCursor"`
	} `json:"workPage"`
	Team *TeamProjection `json:"-"`
	// CurrentCursors is local replacement-page navigation; it is never sent to the Host.
	CurrentCursors []string `json:"-"`
}

func (c Client) TeamOverview(ctx context.Context, id string) (Overview, error) {
	return c.TeamOverviewPageWithOptions(ctx, id, "", TeamEnrichOptions{})
}

func (c Client) TeamOverviewWithOptions(ctx context.Context, id string, opts TeamEnrichOptions) (Overview, error) {
	return c.TeamOverviewPageWithOptions(ctx, id, "", opts)
}

// TeamOverviewPage lets detail resolve a retired page anchor back to page one.
// Refreshing a page also refreshes the authoritative Project and native roster.
func (c Client) TeamOverviewPage(ctx context.Context, id, cursor string) (Overview, error) {
	return c.TeamOverviewPageWithOptions(ctx, id, cursor, TeamEnrichOptions{})
}

func (c Client) TeamOverviewPageWithOptions(ctx context.Context, id, cursor string, opts TeamEnrichOptions) (Overview, error) {
	var out Overview
	if id == "" {
		return out, fmt.Errorf("select a Project")
	}
	payload := map[string]any{"projectId": id}
	if cursor != "" {
		payload["currentCursor"] = cursor
	}
	if err := c.call(ctx, "detail", payload, &out); err != nil {
		return out, err
	}
	if out.Project.ID != id || out.Project.CoordinatorSessionID == "" {
		return out, fmt.Errorf("Project Lead session is unavailable")
	}
	if out.WorkPage.CurrentCursor != nil && *out.WorkPage.CurrentCursor != "" && *out.WorkPage.CurrentCursor != cursor {
		return out, fmt.Errorf("Project current-work page identity does not match")
	}
	out.CurrentCursors = []string{""}
	if out.WorkPage.CurrentCursor != nil && *out.WorkPage.CurrentCursor != "" {
		out.CurrentCursors = append(out.CurrentCursors, *out.WorkPage.CurrentCursor)
	}
	var projection struct {
		Values struct {
			Team           *TeamProjection          `json:"agentTeam"`
			ModelSelection modelSelectionProjection `json:"modelSelection"`
		} `json:"values"`
	}
	api := dsh.Client{Endpoint: dsh.Endpoint{Origin: c.Origin, Cookie: c.Cookie}, HTTP: c.HTTP}
	if err := api.Call(ctx, "session/projections", map[string]any{"request": map[string]any{"sessionId": out.Project.CoordinatorSessionID}}, &projection); err != nil {
		return out, err
	}
	out.Team = projection.Values.Team
	if out.Team == nil {
		return out, fmt.Errorf("native Team projection is unavailable on this Host")
	}
	if out.Team.Failure != "" {
		return out, fmt.Errorf("native Team projection is invalid: %s", out.Team.Failure)
	}
	leadModel := decodeModelLabel(projection.Values.ModelSelection.Next.Model)
	c.enrichTeamMembers(ctx, &out, out.Team, out.Project.CoordinatorSessionID, leadModel, opts)
	return out, nil
}

// SessionTeam is the ordinary shared Team projection. It is deliberately not
// the subagent directory and does not invent a Project around an ordinary Lead.
func (c Client) SessionTeam(ctx context.Context, sessionID string) (*TeamProjection, error) {
	return c.SessionTeamWithOptions(ctx, sessionID, TeamEnrichOptions{})
}

func (c Client) SessionTeamWithOptions(ctx context.Context, sessionID string, opts TeamEnrichOptions) (*TeamProjection, error) {
	var projection struct {
		Values struct {
			Team           *TeamProjection          `json:"agentTeam"`
			ModelSelection modelSelectionProjection `json:"modelSelection"`
		} `json:"values"`
	}
	client := dsh.Client{Endpoint: dsh.Endpoint{Origin: c.Origin, Cookie: c.Cookie}, HTTP: c.HTTP}
	if sessionID == "" {
		return nil, fmt.Errorf("select a Team Lead")
	}
	if err := client.Call(ctx, "session/projections", map[string]any{"request": map[string]any{"sessionId": sessionID}}, &projection); err != nil {
		return nil, err
	}
	if projection.Values.Team == nil {
		return nil, fmt.Errorf("Team projection is unavailable")
	}
	if projection.Values.Team.Failure != "" {
		return nil, fmt.Errorf("%s", projection.Values.Team.Failure)
	}
	leadModel := decodeModelLabel(projection.Values.ModelSelection.Next.Model)
	c.enrichTeamMembers(ctx, nil, projection.Values.Team, sessionID, leadModel, opts)
	return projection.Values.Team, nil
}

func fetchSessionRunningMap(ctx context.Context, client dsh.Client) (map[string]bool, bool) {
	var sessions struct {
		Items []struct {
			SessionID string `json:"sessionId"`
			Running   bool   `json:"running"`
		} `json:"items"`
	}
	if err := client.Call(ctx, "session/list", map[string]any{"_request": map[string]any{}}, &sessions); err != nil {
		return nil, false
	}
	running := make(map[string]bool, len(sessions.Items))
	for _, item := range sessions.Items {
		running[item.SessionID] = item.Running
	}
	return running, true
}

func activeTeamMemberIDs(overview *Overview, team *TeamProjection, running map[string]bool) map[string]bool {
	active := make(map[string]bool, len(team.Members))
	live := map[string]bool{}
	if overview != nil {
		for _, id := range overview.Project.Activity.RunningJobSessionIDs {
			live[id] = true
		}
		for _, w := range overview.Workers {
			if w.ActiveRunID != "" || len(w.Jobs) > 0 {
				live[w.SessionID] = true
			}
		}
	}
	owners := map[string]bool{}
	for _, m := range team.Members {
		if live[m.ID] || running[m.ID] || m.Phase == "provisioning" {
			if m.Name != "" {
				owners[m.Name] = true
			}
		}
	}
	currentOwners := map[string]bool{}
	if overview != nil {
		taskByID := make(map[string]TeamTask, len(team.Tasks))
		for _, t := range team.Tasks {
			taskByID[t.ID] = t
		}
		seen := make(map[string]bool, len(team.Tasks))
		for _, t := range team.Tasks {
			if t.OwnerName != "" && owners[t.OwnerName] {
				currentOwners[t.OwnerName] = true
				seen[t.ID] = true
			}
		}
		for _, id := range overview.Project.CurrentTaskIDs {
			if t, ok := taskByID[id]; ok && !seen[id] {
				if t.OwnerName != "" {
					currentOwners[t.OwnerName] = true
				}
				seen[id] = true
			}
		}
	}
	for _, m := range team.Members {
		if m.Role == "lead" || (m.Name != "" && currentOwners[m.Name]) || live[m.ID] || running[m.ID] || m.Phase == "provisioning" {
			active[m.ID] = true
		}
	}
	return active
}

func (c Client) enrichTeamMembers(ctx context.Context, overview *Overview, team *TeamProjection, leadSessionID, leadModelLabel string, opts TeamEnrichOptions) {
	if team == nil {
		return
	}
	client := dsh.Client{Endpoint: dsh.Endpoint{Origin: c.Origin, Cookie: c.Cookie}, HTTP: c.HTTP}

	running := opts.RunningBySession
	statusKnown := running != nil
	fetchListConcurrently := false
	if running == nil {
		if opts.SkipInactiveModels {
			running, statusKnown = fetchSessionRunningMap(ctx, client)
		} else {
			fetchListConcurrently = true
		}
	}

	var active map[string]bool
	if opts.SkipInactiveModels {
		active = activeTeamMemberIDs(overview, team, running)
	}

	type memberResult struct {
		label string
		err   string
	}
	results := make([]memberResult, len(team.Members))
	toFetch := make([]int, 0, len(team.Members))
	for i := range team.Members {
		member := &team.Members[i]
		if leadSessionID != "" && member.ID == leadSessionID {
			results[i].label = leadModelLabel
			continue
		}
		if opts.SkipInactiveModels && !active[member.ID] {
			if known := opts.KnownModelLabels[member.ID]; known != "" {
				results[i].label = known
				continue
			}
		}
		toFetch = append(toFetch, i)
	}

	sem := make(chan struct{}, teamEnrichMaxConcurrency)
	var wg sync.WaitGroup

	if fetchListConcurrently {
		select {
		case <-ctx.Done():
		case sem <- struct{}{}:
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				running, statusKnown = fetchSessionRunningMap(ctx, client)
			}()
		}
	}

	for pos, idx := range toFetch {
		select {
		case <-ctx.Done():
			errText := ctx.Err().Error()
			for _, rem := range toFetch[pos:] {
				results[rem].err = errText
			}
			goto wait
		case sem <- struct{}{}:
		}
		if err := ctx.Err(); err != nil {
			<-sem
			errText := err.Error()
			for _, rem := range toFetch[pos:] {
				results[rem].err = errText
			}
			break
		}
		memberID := team.Members[idx].ID
		wg.Add(1)
		go func(i int, sessionID string) {
			defer wg.Done()
			defer func() { <-sem }()
			var p struct {
				Values struct {
					ModelSelection modelSelectionProjection `json:"modelSelection"`
				} `json:"values"`
			}
			if err := client.Call(ctx, "session/projections", map[string]any{"request": map[string]any{"sessionId": sessionID}}, &p); err != nil {
				results[i].err = err.Error()
				return
			}
			results[i].label = decodeModelLabel(p.Values.ModelSelection.Next.Model)
		}(idx, memberID)
	}

wait:
	wg.Wait()

	team.StatusKnown = statusKnown
	for i := range team.Members {
		member := &team.Members[i]
		member.Running = running[member.ID]
		member.ModelLabel = results[i].label
		member.ModelError = results[i].err
	}
}

// CurrentTeam mirrors the Project's explicit requirement scope plus actually
// running/provisioning members. History retains the complete durable roster.
func (o Overview) CurrentTeam(history bool) ([]TeamMember, []TeamTask) {
	if o.Team == nil {
		return nil, nil
	}
	members := o.Members()
	if history {
		tasks := append([]TeamTask(nil), o.Team.Tasks...)
		for i, j := 0, len(tasks)-1; i < j; i, j = i+1, j-1 {
			tasks[i], tasks[j] = tasks[j], tasks[i]
		}
		for i, j := 0, len(members)-1; i < j; i, j = i+1, j-1 {
			members[i], members[j] = members[j], members[i]
		}
		return members, tasks
	}
	live := map[string]bool{}
	for _, id := range o.Project.Activity.RunningJobSessionIDs {
		live[id] = true
	}
	for _, w := range o.Workers {
		if w.ActiveRunID != "" || len(w.Jobs) > 0 {
			live[w.SessionID] = true
		}
	}
	owners := map[string]bool{}
	for _, m := range members {
		if live[m.ID] || m.Running || m.Phase == "provisioning" {
			owners[m.Name] = true
		}
	}
	taskByID := map[string]TeamTask{}
	for _, t := range o.Team.Tasks {
		taskByID[t.ID] = t
	}
	tasks := []TeamTask{}
	seen := map[string]bool{}
	for _, t := range o.Team.Tasks {
		if t.OwnerName != "" && owners[t.OwnerName] {
			tasks = append(tasks, t)
			seen[t.ID] = true
		}
	}
	for _, id := range o.Project.CurrentTaskIDs {
		if t, ok := taskByID[id]; ok && !seen[id] {
			tasks = append(tasks, t)
			seen[id] = true
		}
	}
	currentOwners := map[string]bool{}
	for _, t := range tasks {
		currentOwners[t.OwnerName] = true
	}
	current := []TeamMember{}
	for _, m := range members {
		if m.Role == "lead" || currentOwners[m.Name] || live[m.ID] || m.Running || m.Phase == "provisioning" {
			current = append(current, m)
		}
	}
	return current, tasks
}
func (c Client) CurrentWork(ctx context.Context, id, cursor string) (WorkPage, error) {
	var out WorkPage
	payload := map[string]any{"projectId": id, "kind": "current"}
	if cursor != "" {
		payload["cursor"] = cursor
	}
	err := c.call(ctx, "workstreams/list", payload, &out)
	return out, err
}

// Control deliberately excludes Team task CRUD and model-only provenance tools.
func (c Client) Control(ctx context.Context, id, action, workID string) (string, error) {
	if id == "" || (action != "stop" && action != "pause" && action != "resume") || (workID != "" && action != "stop") {
		return "", fmt.Errorf("unsupported Project control")
	}
	payload := map[string]any{"projectId": id}
	if workID != "" {
		payload["workstreamId"] = workID
	}
	var out struct {
		Note  string `json:"note"`
		State string `json:"state"`
	}
	err := c.call(ctx, action, payload, &out)
	if out.Note != "" {
		return out.Note, err
	}
	return out.State, err
}

// MemberState never treats durable active/idle lifecycle as proof of execution or completion.
func (o Overview) MemberState(m TeamMember) string {
	if m.Role == "lead" {
		if o.Project.Activity.CoordinatorRunning {
			return "running"
		}
		switch o.Project.Activity.State {
		case "idle":
			return "ready"
		case "done":
			return "delivered"
		case "":
			return "unavailable"
		default:
			return o.Project.Activity.State
		}
	}
	var worker *Worker
	var work *Workstream
	for i := range o.Workers {
		if o.Workers[i].SessionID == m.ID {
			worker = &o.Workers[i]
			break
		}
	}
	for i := range o.Workstreams {
		if o.Workstreams[i].WorkerSessionID == m.ID {
			work = &o.Workstreams[i]
			break
		}
	}
	if worker != nil && worker.Phase == "stopping" {
		return "stopping"
	}
	if m.Phase == "failed" || worker != nil && worker.Phase == "failed" {
		return "failed"
	}
	if worker != nil && (worker.ActiveRunID != "" || len(worker.Jobs) > 0) {
		return "running"
	}
	if worker != nil && worker.Stopped && (work == nil || work.Status != "done") {
		return "paused"
	}
	if m.Phase == "provisioning" || work != nil && work.Delegation.Phase == "preparing" {
		return "provisioning"
	}
	if work != nil {
		if work.Delegation.Phase == "queued" {
			return "queued"
		}
		if work.SummaryFailure != nil && (work.CurrentDelegationRef == "" || work.SummaryFailure.DelegationRef == work.CurrentDelegationRef) {
			return "summaryFailed"
		}
		if work.PendingSummary && !o.Project.Paused && (worker == nil || !worker.Stopped) {
			return "pendingSummary"
		}
		if work.PrerequisitesChanged {
			return "needsReview"
		}
		if work.Status == "blocked" {
			return "blocked"
		}
		if work.HasReport {
			return "reported"
		}
		if work.Status == "done" {
			return "completed"
		}
	}
	assigned := false
	allComplete := true
	if o.Team != nil {
		for _, task := range o.Team.Tasks {
			if m.Name != "" && task.OwnerName == m.Name || work != nil && task.ID == work.ID {
				assigned = true
				allComplete = allComplete && task.Status == "completed"
			}
		}
	}
	if assigned && allComplete {
		return "completed"
	}
	if assigned || work != nil && work.Status == "running" {
		return "assigned"
	}
	if worker != nil {
		return "ready"
	}
	return "unavailable"
}

// Members includes Host workers that do not yet have a native roster row.
// Their original Session identities remain the only targets for inspection.
func (o Overview) Members() []TeamMember {
	if o.Team == nil {
		return nil
	}
	members := append([]TeamMember(nil), o.Team.Members...)
	seen := make(map[string]bool, len(members))
	for _, member := range members {
		seen[member.ID] = true
	}
	for _, worker := range o.Workers {
		if worker.SessionID == "" || seen[worker.SessionID] {
			continue
		}
		member := TeamMember{ID: worker.SessionID, Role: "member", Phase: worker.Phase, Error: worker.Error}
		for _, work := range o.Workstreams {
			if work.WorkerSessionID == worker.SessionID {
				member.Description = work.Title
				break
			}
		}
		members = append(members, member)
		seen[member.ID] = true
	}
	return members
}
