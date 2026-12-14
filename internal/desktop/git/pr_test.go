package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestViewPR_missingGH(t *testing.T) {
	st := viewPR(context.Background(), t.TempDir(), func(string) (string, error) {
		return "", errors.New("not found")
	}, combinedExecRunner)
	if st.OK || st.Err != MsgMissingGH {
		t.Fatalf("%+v", st)
	}
}

func TestCreatePRDraft_missingGH(t *testing.T) {
	st := createPRDraft(context.Background(), t.TempDir(), func(string) (string, error) {
		return "", errors.New("not found")
	}, combinedExecRunner)
	if st.OK || st.Err != MsgMissingGH {
		t.Fatalf("%+v", st)
	}
}

func TestFirstHTTPURL(t *testing.T) {
	if got := firstHTTPURL("ok\nhttps://example.com/pr/1\n"); got != "https://example.com/pr/1" {
		t.Fatalf("got %q", got)
	}
}

func TestParsePRStatusJSON_currentAndLists(t *testing.T) {
	raw := []byte(`{
		"currentBranch":{"number":12,"title":"Fix login","url":"https://example.com/p/12","state":"OPEN"},
		"createdBy":[{"number":9,"title":"Mine","url":"https://example.com/p/9","state":"OPEN"}],
		"needsReview":[{"number":8,"title":"Review me","url":"https://example.com/p/8","state":"OPEN"}]
	}`)
	cur, created, review, err := ParsePRStatusJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cur == nil || cur.Number != 12 || cur.Title != "Fix login" || cur.State != "OPEN" {
		t.Fatalf("current = %+v", cur)
	}
	if len(created) != 1 || created[0].Number != 9 {
		t.Fatalf("createdBy = %+v", created)
	}
	if len(review) != 1 || review[0].Number != 8 {
		t.Fatalf("needsReview = %+v", review)
	}
}

func TestParsePRStatusJSON_nullCurrent(t *testing.T) {
	raw := []byte(`{"createdBy":[],"needsReview":[]}`)
	cur, created, review, err := ParsePRStatusJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cur != nil {
		t.Fatalf("current = %+v", cur)
	}
	if len(created) != 0 || len(review) != 0 {
		t.Fatalf("lists = %v %v", created, review)
	}
}

func TestParsePRListJSON(t *testing.T) {
	raw := []byte(`[
		{"number":3,"title":"A","url":"https://example.com/p/3","state":"OPEN"},
		{"number":2,"title":"B","url":"https://example.com/p/2","state":"MERGED"}
	]`)
	list, err := ParsePRListJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Number != 3 || list[1].State != "MERGED" {
		t.Fatalf("%+v", list)
	}
}

func TestFormatPRInfo(t *testing.T) {
	got := FormatPRInfo(PRInfo{Number: 12, Title: "Fix login", State: "OPEN"})
	if got != "#12 Fix login [OPEN]" {
		t.Fatalf("got %q", got)
	}
}

func TestPRStatusReport_fakeRunner(t *testing.T) {
	root := t.TempDir()
	var calls []string
	run := func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if name != "gh" {
			t.Fatalf("name = %q", name)
		}
		if dir != root {
			t.Fatalf("dir = %q", dir)
		}
		key := strings.Join(args, " ")
		calls = append(calls, key)
		switch {
		case strings.HasPrefix(key, "pr status"):
			return []byte(`{"currentBranch":{"number":7,"title":"Ship","url":"https://example.com/p/7","state":"OPEN"},"createdBy":[],"needsReview":[]}`), nil
		case strings.HasPrefix(key, "pr list"):
			if !strings.Contains(key, "--limit 5") {
				t.Fatalf("list args = %v", args)
			}
			return []byte(`[{"number":7,"title":"Ship","url":"https://example.com/p/7","state":"OPEN"}]`), nil
		default:
			return nil, fmt.Errorf("unexpected %v", args)
		}
	}
	rep := prStatusReport(context.Background(), root, 5, func(string) (string, error) {
		return "gh", nil
	}, run)
	if !rep.OK || rep.MissingGH || rep.Err != "" {
		t.Fatalf("%+v", rep)
	}
	if rep.Current == nil || rep.Current.Number != 7 {
		t.Fatalf("current = %+v", rep.Current)
	}
	if len(rep.Recent) != 1 || rep.Recent[0].Title != "Ship" {
		t.Fatalf("recent = %+v", rep.Recent)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %v", calls)
	}
}

func TestPRStatusReport_missingGH(t *testing.T) {
	rep := prStatusReport(context.Background(), t.TempDir(), 5, func(string) (string, error) {
		return "", errors.New("not found")
	}, combinedExecRunner)
	if rep.OK || !rep.MissingGH || rep.Err != MsgMissingGH {
		t.Fatalf("%+v", rep)
	}
}

func TestCheckoutPR_fakeRunner(t *testing.T) {
	root := t.TempDir()
	var seen []string
	run := func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		seen = append([]string(nil), args...)
		return []byte("Switched to branch fix\n"), nil
	}
	st := checkoutPR(context.Background(), root, 42, func(string) (string, error) {
		return "gh", nil
	}, run)
	if !st.OK || st.Err != "" {
		t.Fatalf("%+v", st)
	}
	if len(seen) != 3 || seen[0] != "pr" || seen[1] != "checkout" || seen[2] != "42" {
		t.Fatalf("args = %v", seen)
	}
}

func TestViewPR_fakeRunnerJSON(t *testing.T) {
	root := t.TempDir()
	run := func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if args[0] == "repo" {
			return []byte(`{"nameWithOwner":"example/project","url":"https://github.com/example/project","defaultBranchRef":{"name":"main"}}`), nil
		}
		if got := strings.Join(args, " "); got != "pr view --json "+prMetadataJSONFields {
			t.Fatalf("current-branch PR lookup must preserve gh branch resolution: %s", got)
		}
		return []byte(`{
			"number":1,
			"title":"Hi",
			"url":"https://github.com/example/project/pull/1",
			"state":"OPEN",
			"isDraft":true,
			"reviewDecision":"REVIEW_REQUIRED",
			"mergeable":"MERGEABLE",
			"headRefName":"feat/hi",
			"baseRefName":"main",
			"updatedAt":"2026-12-13T10:00:00Z",
			"statusCheckRollup":[{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SUCCESS"}]
		}`), nil
	}
	st := viewPR(context.Background(), root, func(string) (string, error) {
		return "gh", nil
	}, run)
	if !st.OK || st.URL != "https://github.com/example/project/pull/1" || st.Summary != "#1 Hi [OPEN]" {
		t.Fatalf("%+v", st)
	}
	if st.Info == nil || !st.Info.IsDraft || st.Info.ReviewDecision != "REVIEW_REQUIRED" || st.Info.Mergeable != "MERGEABLE" || st.Info.HeadRefName != "feat/hi" || st.Info.BaseRefName != "main" || st.Info.CheckSummary() != PRChecksPassing {
		t.Fatalf("info = %+v", st.Info)
	}
}

func TestParsePRStatusJSON_extendedMetadataAndNulls(t *testing.T) {
	raw := []byte(`{
		"currentBranch":{
			"number":42,
			"title":"Inline PR review",
			"url":"https://github.com/org/repo/pull/42",
			"state":"OPEN",
			"isDraft":true,
			"reviewDecision":"APPROVED",
			"mergeable":"CONFLICTING",
			"headRefName":"feat/pr-review",
			"baseRefName":"main",
			"updatedAt":"2026-12-13T12:00:00Z",
			"statusCheckRollup":[
				{"__typename":"CheckRun","name":"lint","status":"COMPLETED","conclusion":"SUCCESS"},
				{"__typename":"CheckRun","name":"unit","status":"IN_PROGRESS","conclusion":""}
			]
		},
		"createdBy":[
			{"number":40,"title":"Null fields","url":"https://github.com/org/repo/pull/40","state":"OPEN","reviewDecision":null,"statusCheckRollup":null}
		],
		"needsReview":[]
	}`)
	cur, created, review, err := ParsePRStatusJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cur == nil || !cur.IsDraft || cur.ReviewDecision != "APPROVED" || cur.Mergeable != "CONFLICTING" || cur.HeadRefName != "feat/pr-review" || cur.BaseRefName != "main" || cur.CheckSummary() != PRChecksPending {
		t.Fatalf("cur = %+v", cur)
	}
	if len(created) != 1 || created[0].ReviewDecision != "" || created[0].CheckSummary() != PRChecksNone {
		t.Fatalf("created = %+v", created)
	}
	if len(review) != 0 {
		t.Fatalf("review = %+v", review)
	}
}

func TestSummarizePRChecks(t *testing.T) {
	if got := SummarizePRChecks(nil); got != PRChecksNone {
		t.Fatalf("empty = %q", got)
	}
	if got := SummarizePRChecks([]PRStatusCheckRollupItem{
		{Status: "COMPLETED", Conclusion: "SUCCESS"},
		{State: "SUCCESS"},
	}); got != PRChecksPassing {
		t.Fatalf("passing = %q", got)
	}
	if got := SummarizePRChecks([]PRStatusCheckRollupItem{
		{Status: "COMPLETED", Conclusion: "SUCCESS"},
		{Status: "IN_PROGRESS"},
	}); got != PRChecksPending {
		t.Fatalf("pending = %q", got)
	}
	if got := SummarizePRChecks([]PRStatusCheckRollupItem{
		{Status: "IN_PROGRESS"},
		{Status: "COMPLETED", Conclusion: "FAILURE"},
	}); got != PRChecksFailing {
		t.Fatalf("failing = %q", got)
	}
	if got := SummarizePRChecks([]PRStatusCheckRollupItem{
		{State: "ERROR"},
	}); got != PRChecksFailing {
		t.Fatalf("status context error = %q", got)
	}
}

func TestFetchPRDetail_fakeRunner(t *testing.T) {
	root := t.TempDir()
	run := func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if args[0] == "repo" {
			return []byte(`{"nameWithOwner":"org/repo","url":"https://github.com/org/repo","defaultBranchRef":{"name":"main"}}`), nil
		}
		if got := strings.Join(args, " "); got != "pr view 15 --json "+prDetailJSONFields {
			t.Fatalf("unexpected args: %s", got)
		}
		return []byte(`{"number":15,"title":"Detail","body":"Full body","url":"https://github.com/org/repo/pull/15","state":"OPEN","isDraft":false}`), nil
	}
	st := fetchPRDetail(context.Background(), root, 15, func(string) (string, error) { return "gh", nil }, run)
	if !st.OK || st.Info == nil || st.Info.Body != "Full body" || st.Repository != "org/repo" {
		t.Fatalf("%+v", st)
	}
	bad := fetchPRDetail(context.Background(), root, 0, func(string) (string, error) { return "gh", nil }, run)
	if bad.OK || bad.Err == "" {
		t.Fatalf("expected invalid number error: %+v", bad)
	}
}

func TestFetchPRDiff_truncationAndErrors(t *testing.T) {
	root := t.TempDir()
	var seen []string
	run := func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		seen = append([]string(nil), args...)
		return []byte("diff --git a/a.go b/a.go\n+hello world\n"), nil
	}
	res := fetchPRDiff(context.Background(), root, 9, 1024, func(string) (string, error) { return "gh", nil }, run)
	if !res.OK || res.Truncated || !strings.Contains(res.Patch, "+hello world") {
		t.Fatalf("res = %+v", res)
	}
	if strings.Join(seen, " ") != "pr diff 9" {
		t.Fatalf("args = %v", seen)
	}

	trunc := fetchPRDiff(context.Background(), root, 9, 10, func(string) (string, error) { return "gh", nil }, run)
	if !trunc.OK || !trunc.Truncated || len(trunc.Patch) != 10 {
		t.Fatalf("trunc = %+v", trunc)
	}

	errRes := fetchPRDiff(context.Background(), root, 9, 1024, func(string) (string, error) { return "gh", nil }, func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		return []byte("not found"), errors.New("exit status 1")
	})
	if errRes.OK || errRes.Err != "not found" {
		t.Fatalf("errRes = %+v", errRes)
	}
}

func TestFetchPRChecks_parsesNonZeroExitAndValidatesLinks(t *testing.T) {
	root := t.TempDir()
	run := func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		if args[0] == "repo" {
			return []byte(`{"nameWithOwner":"org/repo","url":"https://github.com/org/repo","defaultBranchRef":{"name":"main"}}`), nil
		}
		if got := strings.Join(args, " "); got != "pr checks 7 --json "+prChecksJSONFields {
			t.Fatalf("unexpected args: %s", got)
		}
		// gh pr checks returns exit status 1 when a check fails while still printing JSON.
		return []byte(`[
			{"name":"unit","state":"FAILURE","bucket":"fail","link":"https://github.com/org/repo/actions/runs/1","workflow":"CI"},
			{"name":"external","state":"SUCCESS","bucket":"pass","link":"https://evil.example/phish","workflow":"Ext"}
		]`), errors.New("exit status 1")
	}
	res := fetchPRChecks(context.Background(), root, 7, func(string) (string, error) { return "gh", nil }, run)
	if !res.OK || res.Summary != PRChecksFailing || len(res.Checks) != 2 {
		t.Fatalf("res = %+v", res)
	}
	if res.Checks[0].Link != "https://github.com/org/repo/actions/runs/1" {
		t.Fatalf("valid check link stripped: %+v", res.Checks[0])
	}
	if res.Checks[1].Link != "" {
		t.Fatalf("untrusted check link was not stripped: %+v", res.Checks[1])
	}
}

func TestMarkPRReadyAndEditPR(t *testing.T) {
	root := t.TempDir()
	var calls []string
	run := func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return []byte("https://github.com/org/repo/pull/12\n"), nil
	}
	ready := markPRReady(context.Background(), root, 12, func(string) (string, error) { return "gh", nil }, run)
	if !ready.OK || len(calls) != 1 || calls[0] != "pr ready 12" {
		t.Fatalf("ready = %+v calls=%v", ready, calls)
	}

	edited := editPR(context.Background(), root, 12, "New title", "Updated body", func(string) (string, error) { return "gh", nil }, run)
	if !edited.OK || edited.URL != "https://github.com/org/repo/pull/12" || len(calls) != 2 || calls[1] != "pr edit 12 --title New title --body Updated body" {
		t.Fatalf("edited = %+v calls=%v", edited, calls)
	}

	badTitle := editPR(context.Background(), root, 12, "line1\nline2", "body", func(string) (string, error) { return "gh", nil }, run)
	if badTitle.OK || badTitle.Err == "" {
		t.Fatalf("expected multiline title error: %+v", badTitle)
	}
}

func TestValidPRCheckURLForHostAndPRNumberFromURL(t *testing.T) {
	if !ValidPRCheckURLForHost("https://github.com/org/repo/actions/runs/123", "github.com", "org/repo") {
		t.Fatal("expected valid github actions URL")
	}
	if ValidPRCheckURLForHost("https://other.example/org/repo/actions/runs/123", "github.com", "org/repo") {
		t.Fatal("expected host mismatch to fail")
	}
	if ValidPRCheckURLForHost("http://github.com/org/repo/actions/runs/123", "github.com", "org/repo") {
		t.Fatal("expected non-https URL to fail")
	}
	if got := PRNumberFromURL("https://github.com/org/repo/pull/88"); got != 88 {
		t.Fatalf("PRNumberFromURL = %d, want 88", got)
	}
	if got := PRNumberFromURL("https://github.com/org/repo/issues/88"); got != 0 {
		t.Fatalf("PRNumberFromURL issue = %d, want 0", got)
	}
}
