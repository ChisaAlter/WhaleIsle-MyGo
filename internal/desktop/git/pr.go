package git

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// MsgMissingGH is returned when the GitHub CLI is not on PATH.
const MsgMissingGH = "未找到 GitHub CLI (gh)"

// PRCheckSummary classifies a PR's aggregate CI check state.
type PRCheckSummary string

const (
	PRChecksNone    PRCheckSummary = "none"
	PRChecksPassing PRCheckSummary = "pass"
	PRChecksFailing PRCheckSummary = "fail"
	PRChecksPending PRCheckSummary = "pending"
)

// PRStatusCheckRollupItem is one item from gh's statusCheckRollup JSON array
// (either a GitHub CheckRun or StatusContext).
type PRStatusCheckRollupItem struct {
	TypeName   string `json:"__typename,omitempty"`
	Name       string `json:"name,omitempty"`
	Context    string `json:"context,omitempty"`
	Status     string `json:"status,omitempty"`
	State      string `json:"state,omitempty"`
	Conclusion string `json:"conclusion,omitempty"`
	DetailsURL string `json:"detailsUrl,omitempty"`
	TargetURL  string `json:"targetUrl,omitempty"`
	Workflow   string `json:"workflowName,omitempty"`
}

// PRCheck is one item from `gh pr checks <number> --json name,state,bucket,link,workflow`.
type PRCheck struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Bucket   string `json:"bucket"`
	Link     string `json:"link"`
	Workflow string `json:"workflow"`
}

// PRStatus is a lightweight pull-request summary from `gh` when available.
type PRStatus struct {
	OK               bool
	Summary          string
	URL              string
	Host, Repository string
	Info             *PRInfo
	Err              string
}

// PRInfo is one pull request from gh JSON (status / list / view).
type PRInfo struct {
	Number            int                       `json:"number"`
	Title             string                    `json:"title"`
	Body              string                    `json:"body,omitempty"`
	URL               string                    `json:"url"`
	State             string                    `json:"state"`
	IsDraft           bool                      `json:"isDraft"`
	ReviewDecision    string                    `json:"reviewDecision"`
	Mergeable         string                    `json:"mergeable"`
	StatusCheckRollup []PRStatusCheckRollupItem `json:"statusCheckRollup"`
	HeadRefName       string                    `json:"headRefName"`
	BaseRefName       string                    `json:"baseRefName"`
	UpdatedAt         string                    `json:"updatedAt"`
}

// CheckSummary returns the aggregate CI check classification for this PR.
func (p PRInfo) CheckSummary() PRCheckSummary {
	return SummarizePRChecks(p.StatusCheckRollup)
}

// PRReport aggregates `gh pr status` plus a short `gh pr list`.
type PRReport struct {
	OK          bool
	MissingGH   bool
	Current     *PRInfo
	CreatedBy   []PRInfo
	NeedsReview []PRInfo
	Recent      []PRInfo
	Err         string
}

// PRDiffResult holds the unified diff returned by `gh pr diff <number>`.
type PRDiffResult struct {
	OK        bool
	Patch     string
	Truncated bool
	Err       string
}

// PRChecksResult holds per-check details returned by `gh pr checks <number>`.
type PRChecksResult struct {
	OK         bool
	Checks     []PRCheck
	Summary    PRCheckSummary
	Host       string
	Repository string
	Err        string
}

// DefaultPRTimeout bounds gh pr view / create / status / list / checkout / checks / ready / edit.
const DefaultPRTimeout = 20 * time.Second

// DefaultPRDiffTimeout bounds `gh pr diff` reads independently.
const DefaultPRDiffTimeout = 30 * time.Second

// MaxPRDiffBytes caps PR diff payload size to protect memory and UI responsiveness.
const MaxPRDiffBytes = 4 * 1024 * 1024

// DefaultPRListLimit is used by PRStatusReport for `gh pr list --limit`.
const DefaultPRListLimit = 5

const (
	prMetadataJSONFields = "number,title,url,state,isDraft,reviewDecision,mergeable,statusCheckRollup,headRefName,baseRefName,updatedAt"
	prDetailJSONFields   = "number,title,body,url,state,isDraft,reviewDecision,mergeable,statusCheckRollup,headRefName,baseRefName,updatedAt"
	prChecksJSONFields   = "name,state,bucket,link,workflow"
)

// PathLooker locates an executable (overridden in tests).
type PathLooker func(file string) (string, error)

// SummarizePRChecks classifies statusCheckRollup items into pass/fail/pending/none.
func SummarizePRChecks(items []PRStatusCheckRollupItem) PRCheckSummary {
	if len(items) == 0 {
		return PRChecksNone
	}
	hasPending := false
	for _, it := range items {
		conclusion := strings.ToUpper(strings.TrimSpace(it.Conclusion))
		state := strings.ToUpper(strings.TrimSpace(it.State))
		status := strings.ToUpper(strings.TrimSpace(it.Status))

		switch conclusion {
		case "FAILURE", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE", "STALE", "ERROR":
			return PRChecksFailing
		case "SUCCESS", "NEUTRAL", "SKIPPED":
			continue
		}
		switch state {
		case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE", "STALE":
			return PRChecksFailing
		case "PENDING", "EXPECTED", "QUEUED", "IN_PROGRESS", "WAITING", "REQUESTED":
			hasPending = true
			continue
		case "SUCCESS", "NEUTRAL", "SKIPPED":
			continue
		}
		switch status {
		case "QUEUED", "IN_PROGRESS", "WAITING", "PENDING", "REQUESTED":
			hasPending = true
		case "COMPLETED":
			if conclusion == "" && state == "" {
				hasPending = true
			}
		default:
			if conclusion == "" && state == "" {
				hasPending = true
			}
		}
	}
	if hasPending {
		return PRChecksPending
	}
	return PRChecksPassing
}

// SummarizePRCheckDetails classifies `gh pr checks` items into pass/fail/pending/none.
func SummarizePRCheckDetails(checks []PRCheck) PRCheckSummary {
	if len(checks) == 0 {
		return PRChecksNone
	}
	hasPending := false
	for _, ch := range checks {
		bucket := strings.ToLower(strings.TrimSpace(ch.Bucket))
		state := strings.ToUpper(strings.TrimSpace(ch.State))
		switch bucket {
		case "fail", "cancel":
			return PRChecksFailing
		case "pending":
			hasPending = true
			continue
		case "pass", "skipping":
			continue
		}
		switch state {
		case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE", "STALE", "FAIL":
			return PRChecksFailing
		case "PENDING", "EXPECTED", "QUEUED", "IN_PROGRESS", "WAITING", "REQUESTED":
			hasPending = true
		}
	}
	if hasPending {
		return PRChecksPending
	}
	return PRChecksPassing
}

// ValidPRCheckURLForHost verifies that a CI check link is an https URL on the
// selected repository's GitHub host and repository path prefix.
func ValidPRCheckURLForHost(raw, host, repository string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	if host == "" {
		host = "github.com"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, host) || u.User != nil || !githubRepositoryPattern.MatchString(repository) {
		return false
	}
	prefix := "/" + strings.ToLower(repository) + "/"
	return strings.HasPrefix(strings.ToLower(u.Path), prefix)
}

// PRNumberFromURL extracts a positive PR number from a GitHub pull request URL.
func PRNumberFromURL(raw string) int {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" {
		return 0
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 || !strings.EqualFold(parts[2], "pull") {
		return 0
	}
	n, err := strconv.Atoi(parts[3])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// ViewPR runs `gh pr view --json ...` in root when gh is on PATH.
func ViewPR(ctx context.Context, root string) PRStatus {
	return viewPR(ctx, root, nil, combinedExecRunner)
}

func viewPR(ctx context.Context, root string, look PathLooker, run combinedRunner) PRStatus {
	if err := requireGH(look); err != "" {
		return PRStatus{Err: err}
	}
	ctx, cancel := ensurePRContext(ctx)
	defer cancel()
	repo, host, err := resolvePRRepository(ctx, root, run)
	if err != nil {
		return PRStatus{Err: err.Error()}
	}
	// Let gh resolve the current branch, including its fork/upstream metadata.
	// --repo requires an explicit PR selector and disables that lookup.
	out, err := run(ctx, root, "gh", "pr", "view", "--json", prMetadataJSONFields)
	if err != nil {
		return PRStatus{Err: prErrText(out, err)}
	}
	info, err := parsePRInfoJSON(out)
	if err != nil || !ValidPullRequestURLForHost(info.URL, host, repo.NameWithOwner) {
		return PRStatus{Err: "GitHub returned an unexpected PR URL"}
	}
	infoCopy := info
	return PRStatus{
		OK:         true,
		Summary:    FormatPRInfo(info),
		URL:        info.URL,
		Host:       host,
		Repository: repo.NameWithOwner,
		Info:       &infoCopy,
	}
}

// FetchPRDetail reads structured metadata (including body) for pull request number
// and validates its URL against the selected repository host.
func FetchPRDetail(ctx context.Context, root string, number int) PRStatus {
	return fetchPRDetail(ctx, root, number, nil, combinedExecRunner)
}

func fetchPRDetail(ctx context.Context, root string, number int, look PathLooker, run combinedRunner) PRStatus {
	if number <= 0 {
		return PRStatus{Err: "invalid PR number"}
	}
	if err := requireGH(look); err != "" {
		return PRStatus{Err: err}
	}
	ctx, cancel := ensurePRContext(ctx)
	defer cancel()
	repo, host, err := resolvePRRepository(ctx, root, run)
	if err != nil {
		return PRStatus{Err: prErrText(nil, err)}
	}
	out, err := run(ctx, root, "gh", "pr", "view", strconv.Itoa(number), "--json", prDetailJSONFields)
	if err != nil {
		return PRStatus{Err: prErrText(out, err)}
	}
	info, err := parsePRInfoJSON(out)
	if err != nil || !ValidPullRequestURLForHost(info.URL, host, repo.NameWithOwner) {
		return PRStatus{Err: "GitHub returned an unexpected PR URL"}
	}
	infoCopy := info
	return PRStatus{
		OK:         true,
		Summary:    FormatPRInfo(info),
		URL:        info.URL,
		Host:       host,
		Repository: repo.NameWithOwner,
		Info:       &infoCopy,
	}
}

// FetchPRDiff reads the unified diff for pull request number via `gh pr diff`,
// bounded by DefaultPRDiffTimeout and MaxPRDiffBytes.
func FetchPRDiff(ctx context.Context, root string, number int) PRDiffResult {
	return fetchPRDiff(ctx, root, number, MaxPRDiffBytes, nil, boundedStdoutExecRunner(MaxPRDiffBytes))
}

func fetchPRDiff(ctx context.Context, root string, number int, maxBytes int, look PathLooker, run combinedRunner) PRDiffResult {
	if number <= 0 {
		return PRDiffResult{Err: "invalid PR number"}
	}
	if err := requireGH(look); err != "" {
		return PRDiffResult{Err: err}
	}
	if maxBytes <= 0 {
		maxBytes = MaxPRDiffBytes
	}
	ctx, cancel := ensurePRContextWithTimeout(ctx, DefaultPRDiffTimeout)
	defer cancel()
	out, err := run(ctx, root, "gh", "pr", "diff", strconv.Itoa(number))
	if err != nil {
		return PRDiffResult{Err: prErrText(out, err)}
	}
	truncated := false
	if len(out) > maxBytes {
		out = out[:maxBytes]
		truncated = true
	}
	return PRDiffResult{
		OK:        true,
		Patch:     string(out),
		Truncated: truncated,
	}
}

// FetchPRChecks reads per-check details via `gh pr checks <number> --json ...`
// and validates check links against the selected repository host.
func FetchPRChecks(ctx context.Context, root string, number int) PRChecksResult {
	return fetchPRChecks(ctx, root, number, nil, stdoutReadExecRunner)
}

func fetchPRChecks(ctx context.Context, root string, number int, look PathLooker, run combinedRunner) PRChecksResult {
	if number <= 0 {
		return PRChecksResult{Err: "invalid PR number"}
	}
	if err := requireGH(look); err != "" {
		return PRChecksResult{Err: err}
	}
	ctx, cancel := ensurePRContext(ctx)
	defer cancel()
	repo, host, err := resolvePRRepository(ctx, root, run)
	if err != nil {
		return PRChecksResult{Err: prErrText(nil, err)}
	}
	out, runErr := run(ctx, root, "gh", "pr", "checks", strconv.Itoa(number), "--json", prChecksJSONFields)
	// `gh pr checks` exits with non-zero status (e.g. 1 or 8) when checks fail or
	// are pending, even though stdout contains valid JSON. Parse stdout first.
	checks, parseErr := ParsePRChecksJSON(out)
	if parseErr != nil {
		if runErr != nil {
			return PRChecksResult{Err: prErrText(out, runErr)}
		}
		return PRChecksResult{Err: prErrText(nil, parseErr)}
	}
	for i := range checks {
		if checks[i].Link != "" && !ValidPRCheckURLForHost(checks[i].Link, host, repo.NameWithOwner) {
			checks[i].Link = ""
		}
	}
	return PRChecksResult{
		OK:         true,
		Checks:     checks,
		Summary:    SummarizePRCheckDetails(checks),
		Host:       host,
		Repository: repo.NameWithOwner,
	}
}

// ParsePRChecksJSON parses `gh pr checks --json name,state,bucket,link,workflow` output.
func ParsePRChecksJSON(data []byte) ([]PRCheck, error) {
	trimmed := bytesTrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty checks JSON")
	}
	var checks []PRCheck
	if err := json.Unmarshal(trimmed, &checks); err != nil {
		return nil, err
	}
	if checks == nil {
		checks = []PRCheck{}
	}
	return checks, nil
}

// MarkPRReady runs `gh pr ready <number>` when gh is available.
func MarkPRReady(ctx context.Context, root string, number int) PRStatus {
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return PRStatus{Err: prErrText(nil, err)}
	}
	defer release()
	return markPRReady(ctx, root, number, nil, combinedExecRunner)
}

func markPRReady(ctx context.Context, root string, number int, look PathLooker, run combinedRunner) PRStatus {
	if number <= 0 {
		return PRStatus{Err: "invalid PR number"}
	}
	if err := requireGH(look); err != "" {
		return PRStatus{Err: err}
	}
	ctx, cancel := ensurePRContext(ctx)
	defer cancel()
	out, err := run(ctx, root, "gh", "pr", "ready", strconv.Itoa(number))
	text := strings.TrimSpace(string(out))
	if err != nil {
		msg := prErrText(out, err)
		return PRStatus{Err: fmt.Sprintf("标记 PR 为可审阅失败：%s", msg)}
	}
	if text == "" {
		text = fmt.Sprintf("#%d ready for review", number)
	}
	return PRStatus{OK: true, Summary: text}
}

// EditPR runs `gh pr edit <number> --title ... --body ...` when gh is available.
func EditPR(ctx context.Context, root string, number int, title, body string) PRStatus {
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return PRStatus{Err: prErrText(nil, err)}
	}
	defer release()
	return editPR(ctx, root, number, title, body, nil, combinedExecRunner)
}

func editPR(ctx context.Context, root string, number int, title, body string, look PathLooker, run combinedRunner) PRStatus {
	if number <= 0 {
		return PRStatus{Err: "invalid PR number"}
	}
	title = strings.TrimSpace(title)
	if title == "" || strings.ContainsAny(title, "\r\n") {
		return PRStatus{Err: "enter a one-line PR title"}
	}
	if err := requireGH(look); err != "" {
		return PRStatus{Err: err}
	}
	ctx, cancel := ensurePRContext(ctx)
	defer cancel()
	out, err := run(ctx, root, "gh", "pr", "edit", strconv.Itoa(number), "--title", title, "--body", body)
	text := strings.TrimSpace(string(out))
	if err != nil {
		msg := prErrText(out, err)
		return PRStatus{Err: fmt.Sprintf("更新 PR 失败：%s", msg)}
	}
	if text == "" {
		text = fmt.Sprintf("#%d updated", number)
	}
	return PRStatus{OK: true, Summary: text, URL: firstHTTPURL(text)}
}

// CreatePRDraft runs `gh pr create --draft --fill` when gh is available.
func CreatePRDraft(ctx context.Context, root string) PRStatus {
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return PRStatus{Err: err.Error()}
	}
	defer release()
	return createPRDraft(ctx, root, nil, combinedExecRunner)
}

func createPRDraft(ctx context.Context, root string, look PathLooker, run combinedRunner) PRStatus {
	if err := requireGH(look); err != "" {
		return PRStatus{Err: err}
	}
	ctx, cancel := ensurePRContext(ctx)
	defer cancel()
	out, err := run(ctx, root, "gh", "pr", "create", "--draft", "--fill")
	text := strings.TrimSpace(string(out))
	if err != nil {
		msg := text
		if msg == "" {
			msg = err.Error()
		}
		return PRStatus{Err: fmt.Sprintf("创建 PR 失败：%s", msg)}
	}
	return PRStatus{OK: true, Summary: text, URL: firstHTTPURL(text)}
}

// CheckoutPR runs `gh pr checkout <number>` when gh is available.
func CheckoutPR(ctx context.Context, root string, number int) PRStatus {
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return PRStatus{Err: err.Error()}
	}
	defer release()
	return checkoutPR(ctx, root, number, nil, combinedExecRunner)
}

func checkoutPR(ctx context.Context, root string, number int, look PathLooker, run combinedRunner) PRStatus {
	if number <= 0 {
		return PRStatus{Err: "invalid PR number"}
	}
	if err := requireGH(look); err != "" {
		return PRStatus{Err: err}
	}
	ctx, cancel := ensurePRContext(ctx)
	defer cancel()
	out, err := run(ctx, root, "gh", "pr", "checkout", fmt.Sprintf("%d", number))
	text := strings.TrimSpace(string(out))
	if err != nil {
		msg := text
		if msg == "" {
			msg = err.Error()
		}
		return PRStatus{Err: fmt.Sprintf("checkout PR 失败：%s", msg)}
	}
	if text == "" {
		text = fmt.Sprintf("checked out #%d", number)
	}
	return PRStatus{OK: true, Summary: text}
}

// PRStatusReport runs `gh pr status` and `gh pr list --limit 5` (JSON).
func PRStatusReport(ctx context.Context, root string) PRReport {
	return prStatusReport(ctx, root, DefaultPRListLimit, nil, combinedExecRunner)
}

func prStatusReport(ctx context.Context, root string, limit int, look PathLooker, run combinedRunner) PRReport {
	if err := requireGH(look); err != "" {
		return PRReport{MissingGH: true, Err: err}
	}
	if limit <= 0 {
		limit = DefaultPRListLimit
	}
	ctx, cancel := ensurePRContext(ctx)
	defer cancel()

	statusOut, err := run(ctx, root, "gh", "pr", "status", "--json", prMetadataJSONFields)
	if err != nil {
		msg := strings.TrimSpace(string(statusOut))
		if msg == "" {
			msg = err.Error()
		}
		return PRReport{Err: msg}
	}
	current, createdBy, needsReview, perr := ParsePRStatusJSON(statusOut)
	if perr != nil {
		return PRReport{Err: perr.Error()}
	}

	rep := PRReport{
		OK:          true,
		Current:     current,
		CreatedBy:   createdBy,
		NeedsReview: needsReview,
	}

	listOut, lerr := run(ctx, root, "gh", "pr", "list", "--limit", fmt.Sprintf("%d", limit), "--json", prMetadataJSONFields)
	if lerr != nil {
		// Status succeeded; keep it and surface list error softly.
		msg := strings.TrimSpace(string(listOut))
		if msg == "" {
			msg = lerr.Error()
		}
		rep.Err = msg
		return rep
	}
	recent, lperr := ParsePRListJSON(listOut)
	if lperr != nil {
		rep.Err = lperr.Error()
		return rep
	}
	rep.Recent = recent
	return rep
}

// ParsePRStatusJSON parses `gh pr status --json ...` output.
func ParsePRStatusJSON(data []byte) (current *PRInfo, createdBy, needsReview []PRInfo, err error) {
	var payload struct {
		CurrentBranch json.RawMessage `json:"currentBranch"`
		CreatedBy     []PRInfo        `json:"createdBy"`
		NeedsReview   []PRInfo        `json:"needsReview"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, nil, nil, err
	}
	createdBy = payload.CreatedBy
	if createdBy == nil {
		createdBy = []PRInfo{}
	}
	needsReview = payload.NeedsReview
	if needsReview == nil {
		needsReview = []PRInfo{}
	}
	raw := bytesTrimSpace(payload.CurrentBranch)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, createdBy, needsReview, nil
	}
	info, err := parsePRInfoJSON(raw)
	if err != nil {
		return nil, createdBy, needsReview, err
	}
	if info.Number == 0 && info.Title == "" && info.URL == "" {
		return nil, createdBy, needsReview, nil
	}
	return &info, createdBy, needsReview, nil
}

// ParsePRListJSON parses `gh pr list --json ...` output.
func ParsePRListJSON(data []byte) ([]PRInfo, error) {
	var list []PRInfo
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	if list == nil {
		list = []PRInfo{}
	}
	return list, nil
}

// FormatPRInfo returns a compact label like "#12 Fix login [OPEN]".
func FormatPRInfo(p PRInfo) string {
	var b strings.Builder
	if p.Number > 0 {
		fmt.Fprintf(&b, "#%d", p.Number)
	}
	if t := strings.TrimSpace(p.Title); t != "" {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(t)
	}
	if s := strings.TrimSpace(p.State); s != "" {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "[%s]", s)
	}
	return b.String()
}

func parsePRInfoJSON(data []byte) (PRInfo, error) {
	var info PRInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return PRInfo{}, err
	}
	return info, nil
}

func requireGH(look PathLooker) string {
	if look == nil {
		look = exec.LookPath
	}
	if _, err := look("gh"); err != nil {
		return MsgMissingGH
	}
	return ""
}

func ensurePRContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return ensurePRContextWithTimeout(ctx, DefaultPRTimeout)
}

func ensurePRContextWithTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx != nil {
		if _, hasDeadline := ctx.Deadline(); hasDeadline {
			return ctx, func() {}
		}
		return context.WithTimeout(ctx, timeout)
	}
	return context.WithTimeout(context.Background(), timeout)
}

func boundedStdoutExecRunner(maxBytes int) combinedRunner {
	return func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		cmd := gitCommand(ctx, name, args...)
		cmd.Dir = dir
		cmd.Env = append(gitChildEnv(), "GIT_OPTIONAL_LOCKS=0")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdoutPipe, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		// Read up to maxBytes+1 so fetchPRDiff can detect truncation cleanly.
		limited, readErr := io.ReadAll(io.LimitReader(stdoutPipe, int64(maxBytes)+1))
		// Drain remaining stdout so the child does not block on a full pipe.
		_, _ = io.Copy(io.Discard, stdoutPipe)
		waitErr := cmd.Wait()
		if readErr != nil && waitErr == nil {
			waitErr = readErr
		}
		if waitErr != nil && stderr.Len() > 0 {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return limited, fmt.Errorf("%w: %s", waitErr, msg)
			}
		}
		return limited, waitErr
	}
}

func prErrText(out []byte, err error) string {
	if text := strings.TrimSpace(string(out)); text != "" {
		return text
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func firstHTTPURL(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
			return line
		}
	}
	return ""
}
