package projectlegacy

import (
	"strings"
	"testing"

	"whaleisle/internal/desktop/captain"
)

func openCaptain(t *testing.T) *captain.Service {
	t.Helper()
	s, err := captain.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func fixtureProject() Project {
	return Project{ID: "p1", Title: "网站重构", StorageRoot: "root", Lifecycle: "ready"}
}

func fixtureRequest(id string, revision int, state string) Request {
	return Request{
		ID: id, ProjectID: "p1", Title: "需求" + id, Revision: revision,
		Versions: []RequestVersion{{Revision: revision, Goal: "目标" + id, Constraints: []string{"约束一"}, Conditions: []string{"条件一", "条件二"}, Scope: "worker"}},
		Queue:    &RequestQueue{State: state},
	}
}

func TestImportRequestMapping(t *testing.T) {
	svc := openCaptain(t)
	project := fixtureProject()

	active, err := ImportRequest(svc, project, fixtureRequest("r1", 1, "active"), "bot-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if active.ItemUID == "" || active.Existing {
		t.Fatalf("active = %+v", active)
	}
	item, err := svc.Get(active.ItemUID)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != captain.StatusWorking {
		t.Fatalf("active → %s", item.Status)
	}
	if item.OwnerBotID != "bot-1" {
		t.Fatalf("owner = %s", item.OwnerBotID)
	}
	if item.DoneMeans != "条件一\n条件二" {
		t.Fatalf("doneMeans = %q", item.DoneMeans)
	}
	if !strings.Contains(item.Description, "目标r1") || !strings.Contains(item.Description, "约束一") {
		t.Fatalf("description = %q", item.Description)
	}
	found := false
	for _, link := range item.Links {
		if link.Kind == captain.LinkLegacyProject && link.Ref == "legacy-project:p1/r1@1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("links = %+v", item.Links)
	}

	queued, err := ImportRequest(svc, project, fixtureRequest("r2", 1, "queued"), "bot-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if item, _ := svc.Get(queued.ItemUID); item.Status != captain.StatusPlanned {
		t.Fatalf("queued → %s", item.Status)
	}
}

func TestImportRequestAskBecomesNeedsYou(t *testing.T) {
	svc := openCaptain(t)
	request := fixtureRequest("r2", 3, "discussing")
	request.Ask = &HumanAsk{ID: "a1", RequestRevision: 3, Question: "深色还是浅色？", Options: []string{"深色", "浅色"}, By: "coordinator"}
	result, err := ImportRequest(svc, fixtureProject(), request, "bot-1", false)
	if err != nil {
		t.Fatal(err)
	}
	item, _ := svc.Get(result.ItemUID)
	if item.Status != captain.StatusNeedsYou {
		t.Fatalf("ask → %s", item.Status)
	}
	if item.QuestionEvent == 0 {
		t.Fatal("needs_you import must carry a question event")
	}
	show, err := svc.ShowItem(result.ItemUID, "")
	if err != nil {
		t.Fatal(err)
	}
	asked := false
	for _, ev := range show.Events {
		if ev.ID != item.QuestionEvent {
			continue
		}
		if ask, ok := ev.Data["ask"].(*captain.Ask); ok && len(ask.Questions) == 1 && ask.Questions[0].Prompt == "深色还是浅色？" && len(ask.Questions[0].Options) == 2 {
			asked = true
		}
	}
	if !asked {
		t.Fatalf("question event missing or malformed: %+v", show.Events)
	}

	// An ask against an older revision is stale and must not resurface.
	request.Ask.RequestRevision = 2
	request.ID = "r2b"
	result, err = ImportRequest(svc, fixtureProject(), request, "bot-1", false)
	if err != nil {
		t.Fatal(err)
	}
	item, _ = svc.Get(result.ItemUID)
	if item.Status == captain.StatusNeedsYou {
		t.Fatal("stale ask must not produce needs_you")
	}
}

func TestImportCancelledSkippedUnlessExplicit(t *testing.T) {
	svc := openCaptain(t)
	project := fixtureProject()
	request := fixtureRequest("r3", 1, "cancelled")

	result, err := ImportRequest(svc, project, request, "bot-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Skipped {
		t.Fatalf("cancelled default = %+v", result)
	}

	result, err = ImportRequest(svc, project, request, "bot-1", true)
	if err != nil {
		t.Fatal(err)
	}
	if result.Skipped || result.ItemUID == "" {
		t.Fatalf("cancelled explicit = %+v", result)
	}
	item, _ := svc.Get(result.ItemUID)
	if item.Status != captain.StatusCanceled {
		t.Fatalf("cancelled import → %s", item.Status)
	}
}

func TestImportIdempotentAndSupersedes(t *testing.T) {
	svc := openCaptain(t)
	project := fixtureProject()
	v1 := fixtureRequest("r1", 1, "active")

	first, err := ImportRequest(svc, project, v1, "bot-1", false)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ImportRequest(svc, project, v1, "bot-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Existing || again.ItemUID != first.ItemUID {
		t.Fatalf("re-import = %+v want existing %s", again, first.ItemUID)
	}
	// Re-import to a different bot still returns the same item: the identity
	// is the revision, not the owner.
	other, err := ImportRequest(svc, project, v1, "bot-2", false)
	if err != nil {
		t.Fatal(err)
	}
	if !other.Existing || other.ItemUID != first.ItemUID {
		t.Fatalf("cross-bot re-import = %+v", other)
	}

	// A newer revision creates a new item that supersedes the old one.
	v2 := fixtureRequest("r1", 2, "active")
	newer, err := ImportRequest(svc, project, v2, "bot-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if newer.Existing || newer.ItemUID == first.ItemUID {
		t.Fatalf("newer = %+v", newer)
	}
	if newer.Supersedes != first.ItemUID {
		t.Fatalf("supersedes = %q want %q", newer.Supersedes, first.ItemUID)
	}
	item, _ := svc.Get(newer.ItemUID)
	supersedeLink := false
	for _, link := range item.Links {
		if link.Kind == captain.LinkSupersedes && link.Ref == first.ItemUID {
			supersedeLink = true
		}
	}
	if !supersedeLink {
		t.Fatalf("links = %+v", item.Links)
	}
}

func TestImportProjectOpenRequestsOrderingAndSkip(t *testing.T) {
	svc := openCaptain(t)
	project := fixtureProject()
	order := 1
	queued := fixtureRequest("rq", 1, "queued")
	queued.Queue.Order = &order
	active := fixtureRequest("ra", 1, "active")
	discussing := fixtureRequest("rd", 1, "discussing")
	cancelled := fixtureRequest("rc", 1, "cancelled")
	archived := fixtureRequest("rx", 1, "queued")
	archived.ArchivedAt = 1000

	results := ImportProjectOpenRequests(svc, project, []Request{cancelled, discussing, active, queued, archived}, "bot-1")
	if len(results) != 5 {
		t.Fatalf("results = %d", len(results))
	}
	if !results[0].Skipped { // cancelled
		t.Fatalf("cancelled = %+v", results[0])
	}
	if results[1].Skipped || results[1].ItemUID == "" { // discussing
		t.Fatalf("discussing = %+v", results[1])
	}
	if item, _ := svc.Get(results[2].ItemUID); item.Status != captain.StatusWorking {
		t.Fatalf("active status = %s", item.Status)
	}
	if item, _ := svc.Get(results[3].ItemUID); item.Status != captain.StatusPlanned {
		t.Fatalf("queued status = %s", item.Status)
	}
	if !results[4].Skipped || results[4].Reason != "archived" {
		t.Fatalf("archived = %+v", results[4])
	}
}
