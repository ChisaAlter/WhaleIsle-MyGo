package skills

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"unicode/utf8"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/settings"
)

type skillTestTransport func(*http.Request) (*http.Response, error)

func (f skillTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type skillTestCall struct {
	method  string
	request map[string]any
	ctx     context.Context
}

type skillTestRPC struct {
	mu           sync.Mutex
	calls        []skillTestCall
	holdMethod   string
	holdName     string
	release      chan struct{}
	resultName   string
	listSnapshot *api.SkillInventorySnapshot
	getDetails   map[string]api.SkillInventoryDetail
	getErrors    map[string]string
}

func (f *skillTestRPC) roundTrip(r *http.Request) (*http.Response, error) {
	var envelope struct {
		RPCID   string `json:"rpcId"`
		Method  string `json:"method"`
		Payload struct {
			Args struct {
				Request map[string]any `json:"request"`
			} `json:"args"`
		} `json:"payload"`
	}
	if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
		return nil, err
	}
	reqName, _ := envelope.Payload.Args.Request["name"].(string)
	f.mu.Lock()
	f.calls = append(f.calls, skillTestCall{method: envelope.Method, request: envelope.Payload.Args.Request, ctx: r.Context()})
	name := f.resultName
	held := envelope.Method == f.holdMethod && (f.holdName == "" || f.holdName == reqName)
	release := f.release
	listSnap := f.listSnapshot
	detail, hasDetail := f.getDetails[reqName]
	errMsg := f.getErrors[reqName]
	f.mu.Unlock()
	if held {
		// Deliberately deliver a late response even after context cancellation.
		<-release
	}
	if envelope.Method == "skillInventory/get" && errMsg != "" {
		raw, err := json.Marshal(map[string]any{
			"type":  "server-response",
			"rpcId": envelope.RPCID,
			"result": map[string]any{
				"ok":    false,
				"error": map[string]any{"code": "E_INTERNAL", "message": errMsg},
			},
		})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	}
	var value any
	switch envelope.Method {
	case "skillInventory/searchHub":
		value = api.SearchHubResult{{SkillName: name, Repo: "owned/repository", Path: "skills/" + name}}
	case "skillInventory/installHub":
		value = api.SkillHubInstallResult{Status: "installed", SkillName: name, Directory: "owned-result"}
	case "skillInventory/list":
		if listSnap != nil {
			value = *listSnap
		} else {
			value = api.SkillInventorySnapshot{}
		}
	case "skillInventory/get":
		if hasDetail {
			value = detail
		} else {
			value = api.SkillInventoryDetail{Name: reqName}
		}
	default:
		value = map[string]any{}
	}
	raw, err := json.Marshal(map[string]any{"type": "server-response", "rpcId": envelope.RPCID, "result": map[string]any{"ok": true, "value": value}})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
}

func (f *skillTestRPC) unblock() {
	if f.release != nil {
		select {
		case <-f.release:
		default:
			close(f.release)
		}
	}
}

func (f *skillTestRPC) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, call := range f.calls {
		if call.method == method {
			n++
		}
	}
	return n
}

func (f *skillTestRPC) callsSnapshot() []skillTestCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]skillTestCall(nil), f.calls...)
}

type hubHarness struct {
	ctl      *Controller
	sessions *session.Store
	mu       sync.Mutex
	client   *dsh.Client
	cancel   context.CancelFunc
}

func newSkillHubHarness(t *testing.T, f *skillTestRPC) *hubHarness {
	t.Helper()
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://owned-fixture.invalid"}, HTTP: &http.Client{Transport: skillTestTransport(f.roundTrip)}}
	source := session.New()
	source.Attach(client, nil)
	source.SetWorkspaceCwd(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := &hubHarness{sessions: source, client: client, cancel: cancel}
	h.ctl = NewController(HostDeps{
		LifecycleContext: func() context.Context { return ctx },
		Sessions:         func() *session.Store { return h.sessions },
		Client: func() *dsh.Client {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.client
		},
	})
	h.ctl.OpenHub()
	return h
}

func TestSkillHubReviewBusyAndWireScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &skillTestRPC{resultName: "owned-skill", holdMethod: "skillInventory/searchHub", release: make(chan struct{})}
		defer f.unblock()
		h := newSkillHubHarness(t, f)
		h.ctl.SelectHubRoot(session.SkillRootProject)
		h.ctl.SearchHub(" synthetic ")
		synctest.Wait()
		calls := f.callsSnapshot()
		if !h.ctl.HubAccess().Searching || len(calls) != 1 {
			t.Fatalf("search did not enter its busy state: %+v calls=%d", h.ctl.HubAccess(), len(calls))
		}
		h.ctl.CloseHub()
		h.ctl.SelectHubRoot(session.SkillRootUser)
		h.ctl.SearchHub("duplicate")
		synctest.Wait()
		if !h.ctl.HubAccess().Open || h.ctl.Snapshot().Root != session.SkillRootProject || len(f.callsSnapshot()) != 1 {
			t.Fatal("pending search admitted close, scope switch or duplicate request")
		}
		search := calls[0].request
		if search["root"] != session.SkillRootProject || search["cwd"] == "" || search["query"] != "synthetic" || search["limit"] != float64(15) {
			t.Fatalf("search lost its selected scope/limit: %v", search)
		}
		close(f.release)
		synctest.Wait()
		h.ctl.SelectHubRoot(session.SkillRootUser)
		if len(h.ctl.Snapshot().HubHits) != 0 || h.ctl.HubAccess().Confirming != nil {
			t.Fatal("changing roots retained actionable results")
		}
		f.mu.Lock()
		f.holdMethod = ""
		f.mu.Unlock()
		h.ctl.SearchHub("synthetic")
		synctest.Wait()
		hits := h.ctl.Snapshot().HubHits
		calls = f.callsSnapshot()
		if len(hits) != 1 || calls[1].request["root"] != session.SkillRootUser {
			t.Fatal("user-root search was not independently reachable")
		}
		hit := hits[0]
		h.ctl.RequestHubInstall(hit.Repo, hit.Path, hit.SkillName)
		if h.ctl.HubAccess().Confirming == nil || f.count("skillInventory/installHub") != 0 {
			t.Fatal("selecting Install wrote before review confirmation")
		}
		h.ctl.CancelHubInstall()
		if h.ctl.HubAccess().Confirming != nil || f.count("skillInventory/installHub") != 0 {
			t.Fatal("cancelled review wrote a skill")
		}
		h.ctl.RequestHubInstall(hit.Repo, hit.Path, hit.SkillName)
		f.mu.Lock()
		f.holdMethod, f.release = "skillInventory/installHub", make(chan struct{})
		f.mu.Unlock()
		h.ctl.ConfirmHubInstall()
		synctest.Wait()
		h.ctl.ConfirmHubInstall()
		h.ctl.RequestHubInstall(hit.Repo, hit.Path, hit.SkillName)
		h.ctl.CloseHub()
		h.ctl.SelectHubRoot(session.SkillRootProject)
		h.ctl.SearchHub("duplicate")
		synctest.Wait()
		if f.count("skillInventory/installHub") != 1 || !h.ctl.HubAccess().Installing || !h.ctl.HubAccess().Open || h.ctl.Snapshot().Root != session.SkillRootUser {
			t.Fatal("pending installation admitted a duplicate, closure or scope change")
		}
		calls = f.callsSnapshot()
		last := calls[len(calls)-1].request
		if last["root"] != session.SkillRootUser || last["repo"] != hit.Repo || last["path"] != hit.Path || last["skillName"] != hit.SkillName {
			t.Fatalf("confirmation changed the reviewed source/scope: %v", last)
		}
		close(f.release)
		synctest.Wait()
		snap := h.ctl.Snapshot()
		if h.ctl.HubAccess().Installing || h.ctl.HubAccess().Confirming != nil || snap.HubHits[0].Status != "installed" || f.count("skillInventory/installHub") != 1 || f.count("skillInventory/list") == 0 {
			t.Fatal("confirmed install did not settle, mark the result and refresh inventory once admitted")
		}
	})
}

func TestSkillHubRetiresLateCompletionsOnScopeOrHostChange(t *testing.T) {
	for _, operation := range []string{"searchHub", "installHub"} {
		for _, change := range []string{"workspace", "host"} {
			t.Run(operation+"/"+change, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := &skillTestRPC{resultName: "stale"}
					defer f.unblock()
					h := newSkillHubHarness(t, f)
					h.ctl.SearchHub("synthetic")
					synctest.Wait()
					f.mu.Lock()
					f.holdMethod, f.release = "skillInventory/"+operation, make(chan struct{})
					f.mu.Unlock()
					if operation == "installHub" {
						hit := h.ctl.Snapshot().HubHits[0]
						h.ctl.RequestHubInstall(hit.Repo, hit.Path, hit.SkillName)
						h.ctl.ConfirmHubInstall()
					} else {
						h.ctl.SearchHub("held")
					}
					synctest.Wait()
					calls := f.callsSnapshot()
					old := calls[len(calls)-1]
					if change == "workspace" {
						h.sessions.SetWorkspaceCwd(t.TempDir())
					} else {
						h.mu.Lock()
						oldClient := h.client
						client := &dsh.Client{Endpoint: oldClient.Endpoint, HTTP: oldClient.HTTP}
						h.client = client
						h.mu.Unlock()
						h.sessions.Attach(client, nil)
					}
					if access := h.ctl.HubAccess(); access.Open || access.Confirming != nil || access.Searching || access.Installing || len(h.ctl.Snapshot().HubHits) != 0 || old.ctx.Err() == nil {
						t.Fatalf("scope change did not retire the pending dialog/context: %+v context=%v", access, old.ctx.Err())
					}
					f.mu.Lock()
					f.holdMethod, f.resultName = "", "current"
					f.mu.Unlock()
					h.ctl.OpenHub()
					h.ctl.SearchHub("new scope")
					synctest.Wait()
					h.ctl.SetLastAction("current scope")
					close(f.release)
					synctest.Wait()
					snap := h.ctl.Snapshot()
					if len(snap.HubHits) != 1 || snap.HubHits[0].SkillName != "current" || snap.HubHits[0].Status != "" || snap.LastAction != "current scope" || h.ctl.HubAccess().Error != "" {
						t.Fatalf("late %s completion changed the new scope: hits=%+v action=%q", operation, snap.HubHits, snap.LastAction)
					}
				})
			})
		}
	}
}

func TestSkillHubTimeoutAndLifecycleCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &skillTestRPC{resultName: "owned-skill", holdMethod: "skillInventory/searchHub", release: make(chan struct{})}
		defer f.unblock()
		h := newSkillHubHarness(t, f)
		h.ctl.SearchHub("synthetic")
		synctest.Wait()
		calls := f.callsSnapshot()
		if len(calls) != 1 {
			t.Fatalf("expected 1 search call, got %d", len(calls))
		}
		if _, ok := calls[0].ctx.Deadline(); !ok {
			t.Fatal("skill hub search RPC lacked bounded timeout")
		}
		h.cancel()
		synctest.Wait()
		if calls[0].ctx.Err() != context.Canceled {
			t.Fatalf("expected lifecycle cancel to cancel in-flight search RPC, got %v", calls[0].ctx.Err())
		}
		f.unblock()
		synctest.Wait()
	})
}

func TestCreateAndHubReportDisconnectedLocaleError(t *testing.T) {
	old := i18n.Locale()
	defer i18n.SetLocale(old)
	for _, locale := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		t.Run(locale, func(t *testing.T) {
			i18n.SetLocale(locale)
			ctl := NewController(HostDeps{})
			ctl.OpenCreate()
			if got := ctl.CreateAccess().Error; got != i18n.T(i18n.KeyCmdRuntimeDisconnected) {
				t.Fatalf("CreateAccess.Error = %q, want %q", got, i18n.T(i18n.KeyCmdRuntimeDisconnected))
			}
			ctl.OpenHub()
			if got := ctl.HubAccess().Error; got != i18n.T(i18n.KeyCmdRuntimeDisconnected) {
				t.Fatalf("HubAccess.Error = %q, want %q", got, i18n.T(i18n.KeyCmdRuntimeDisconnected))
			}
		})
	}
}

func TestStopDSHInvalidatesCreateAndHub(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &skillTestRPC{resultName: "owned-skill", holdMethod: "skillInventory/searchHub", release: make(chan struct{})}
		defer f.unblock()
		h := newSkillHubHarness(t, f)
		h.ctl.OpenCreate()
		h.ctl.SearchHub("synthetic")
		synctest.Wait()
		if !h.ctl.CreateAccess().Open || !h.ctl.HubAccess().Searching {
			t.Fatal("expected create open and hub searching before StopDSH")
		}
		h.ctl.StopDSH()
		synctest.Wait()
		if h.ctl.CreateAccess().Open || h.ctl.HubAccess().Open || h.ctl.HubAccess().Searching {
			t.Fatal("StopDSH did not clear create and hub state")
		}
		calls := f.callsSnapshot()
		if len(calls) != 1 || calls[0].ctx.Err() != context.Canceled {
			t.Fatalf("StopDSH did not cancel in-flight hub search: calls=%d err=%v", len(calls), calls[0].ctx.Err())
		}
		f.unblock()
		synctest.Wait()
	})
}

func TestAccessProjectsSkillRowsAndCancelsEdit(t *testing.T) {
	path := "/skills/demo/SKILL.md"
	dir := "/skills/demo"
	when := "when testing"
	ctl := NewController(HostDeps{})
	ctl.SetLastAction("saved demo")
	ctl.CancelEdit()

	var createName string
	acc := ctl.Access(AccessInput{
		Snapshot: session.ViewState{
			SelectedID: "sess-1",
			SkillCatalog: session.SkillCatalog{
				Skills: []api.SkillInventorySnapshotSkillsItem{{
					Name:           "demo",
					Source:         "user",
					Path:           &path,
					Directory:      &dir,
					Description:    "demo skill",
					WhenToUse:      &when,
					ModelInvocable: true,
					UserInvocable:  true,
					Writable:       true,
					Groups:         []string{"dev"},
				}},
				Errors: map[string]string{"demo": "warn"},
				Action: "catalog ready",
			},
		},
		CreateName:    &createName,
		SessionAction: "skill updated",
	})
	if len(acc.Skills) != 1 {
		t.Fatalf("got %d rows, want 1", len(acc.Skills))
	}
	row := acc.Skills[0]
	if row.Name != "demo" || row.Path != path || row.Directory != dir || row.WhenToUse != when || row.Error != "warn" {
		t.Fatalf("unexpected row projection: %+v", row)
	}
	wantAction := "saved demo\nskill updated\ncatalog ready"
	if acc.LastAction != wantAction {
		t.Fatalf("LastAction = %q, want %q", acc.LastAction, wantAction)
	}
	if acc.Create == nil || acc.Hub == nil || acc.Query == nil || acc.SourceFilter == nil || acc.HubQuery == nil {
		t.Fatal("Access returned nil sub-access or input pointers")
	}
	// Verify CancelCreate closes a non-busy create dialog cleanly.
	ctl.OpenCreate()
	if !ctl.CreateAccess().Open {
		t.Fatal("OpenCreate did not open create state")
	}
	ctl.CancelCreate()
	if ctl.CreateAccess().Open {
		t.Fatal("CancelCreate did not close create state")
	}
	// Verify SetVisibleGroupInvocation ignores nil/mismatched store cleanly.
	ctl.SetVisibleGroupInvocation(nil, session.SkillCatalog{}, []settings.SkillRow{row}, true)
}

func TestInspectReadOnlySkillPreservesFullUTF8AndClearsOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := "/bundled/code-review/SKILL.md"
		dir := "/bundled/code-review"
		when := "在提交 Pull Request 前使用"
		longBody := "# code-review\n\n" + strings.Repeat("审查代码变更并指出潜在缺陷、并发竞态与边界条件。", 50) + "\n结尾标记"
		if len(longBody) <= 800 {
			t.Fatalf("test fixture body must exceed 800 bytes, got %d", len(longBody))
		}
		f := &skillTestRPC{
			holdMethod: "skillInventory/get",
			release:    make(chan struct{}),
			listSnapshot: &api.SkillInventorySnapshot{
				Skills: []api.SkillInventorySnapshotSkillsItem{{
					Name:           "code-review",
					Source:         "bundled",
					Path:           &path,
					Directory:      &dir,
					Description:    "审查代码变更",
					WhenToUse:      &when,
					Groups:         []string{"quality"},
					ModelInvocable: true,
					UserInvocable:  true,
					Writable:       false,
				}},
			},
			getDetails: map[string]api.SkillInventoryDetail{
				"code-review": {
					Name:           "code-review",
					Source:         "bundled",
					Path:           &path,
					Description:    "审查代码变更",
					WhenToUse:      &when,
					Groups:         []string{"quality"},
					ModelInvocable: true,
					UserInvocable:  true,
					Writable:       false,
					Content:        longBody,
				},
			},
		}
		defer f.unblock()

		h := newSkillHubHarness(t, f)
		h.sessions.RefreshSkills(context.Background())
		synctest.Wait()

		h.ctl.Inspect("code-review")
		synctest.Wait()

		loading := h.ctl.Snapshot()
		if !loading.InspectLoading || loading.InspectLoaded || loading.InspectErr != "" || loading.EditName != "code-review" {
			t.Fatalf("unexpected loading snapshot: %+v", loading)
		}
		if loading.EditSource != "bundled" || loading.EditPath != path {
			t.Fatalf("expected source/path during loading, got source=%q path=%q", loading.EditSource, loading.EditPath)
		}

		f.unblock()
		synctest.Wait()

		loaded := h.ctl.Snapshot()
		if loaded.InspectLoading || !loaded.InspectLoaded || loaded.InspectErr != "" {
			t.Fatalf("unexpected loaded flags: %+v", loaded)
		}
		if loaded.EditWritable {
			t.Fatal("bundled skill must remain read-only")
		}
		if !utf8.ValidString(loaded.EditContent) || loaded.EditContent != longBody {
			t.Fatalf("read-only body truncated or invalid UTF-8: len=%d want=%d valid=%v", len(loaded.EditContent), len(longBody), utf8.ValidString(loaded.EditContent))
		}
		if loaded.EditDesc != "审查代码变更" || loaded.EditWhen != when || !loaded.EditModel || !loaded.EditUser {
			t.Fatalf("unexpected loaded metadata: %+v", loaded)
		}
		if len(loaded.EditGroups) != 1 || loaded.EditGroups[0] != "quality" {
			t.Fatalf("unexpected loaded groups: %+v", loaded.EditGroups)
		}

		acc := h.ctl.Access(AccessInput{Sessions: h.sessions, Snapshot: h.sessions.Snapshot()})
		if !acc.InspectLoaded || acc.InspectLoading || acc.InspectErr != "" || acc.EditWritable {
			t.Fatalf("unexpected Access inspect projection: %+v", acc)
		}
		if acc.EditContent == nil || *acc.EditContent != longBody || acc.EditSource != "bundled" || acc.EditPath != path {
			t.Fatalf("Access did not project full read-only content/metadata")
		}

		h.ctl.CancelEdit()
		cleared := h.ctl.Snapshot()
		if cleared.EditName != "" || cleared.InspectLoaded || cleared.InspectLoading || cleared.InspectErr != "" || cleared.EditContent != "" || cleared.EditSource != "" || cleared.EditPath != "" {
			t.Fatalf("CancelEdit did not clear inspect state: %+v", cleared)
		}
	})
}

func TestInspectDiscardsStaleResponseAndReportsErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pathA := "/bundled/alpha/SKILL.md"
		pathB := "/bundled/beta/SKILL.md"
		f := &skillTestRPC{
			holdMethod: "skillInventory/get",
			holdName:   "alpha",
			release:    make(chan struct{}),
			listSnapshot: &api.SkillInventorySnapshot{
				Skills: []api.SkillInventorySnapshotSkillsItem{
					{Name: "alpha", Source: "bundled", Path: &pathA, Description: "alpha desc", Writable: false, UserInvocable: true},
					{Name: "beta", Source: "bundled", Path: &pathB, Description: "beta desc", Writable: false, UserInvocable: false},
				},
			},
			getDetails: map[string]api.SkillInventoryDetail{
				"alpha": {Name: "alpha", Source: "bundled", Path: &pathA, Description: "alpha desc", Writable: false, Content: "alpha body"},
				"beta":  {Name: "beta", Source: "bundled", Path: &pathB, Description: "beta desc", Writable: false, Content: "beta body"},
			},
			getErrors: map[string]string{},
		}
		defer f.unblock()

		h := newSkillHubHarness(t, f)
		h.sessions.RefreshSkills(context.Background())
		synctest.Wait()

		// Start inspecting alpha (held), then quickly switch to beta.
		h.ctl.Inspect("alpha")
		synctest.Wait()
		h.ctl.Inspect("beta")
		synctest.Wait()

		// Release stale alpha response and verify beta remains active.
		f.unblock()
		synctest.Wait()

		snap := h.ctl.Snapshot()
		if snap.EditName != "beta" || snap.EditContent != "beta body" || !snap.InspectLoaded || snap.InspectLoading {
			t.Fatalf("stale alpha response overwrote beta: %+v", snap)
		}

		// Verify skillInventory/get error transitions cleanly to InspectErr.
		f.mu.Lock()
		f.holdMethod = ""
		f.getErrors["alpha"] = "permission denied reading bundled skill"
		f.mu.Unlock()

		h.ctl.Inspect("alpha")
		synctest.Wait()

		errSnap := h.ctl.Snapshot()
		if errSnap.InspectLoading || errSnap.InspectLoaded || errSnap.InspectErr == "" {
			t.Fatalf("expected InspectErr on skillInventory/get failure, got %+v", errSnap)
		}

		// Verify disconnected controller reports localized disconnected error without staying loading.
		disconnected := NewController(HostDeps{})
		disconnected.Inspect("alpha")
		discSnap := disconnected.Snapshot()
		if discSnap.InspectLoading || discSnap.InspectLoaded || discSnap.InspectErr != i18n.T(i18n.KeyCmdRuntimeDisconnected) {
			t.Fatalf("unexpected disconnected inspect snapshot: %+v", discSnap)
		}
	})
}
