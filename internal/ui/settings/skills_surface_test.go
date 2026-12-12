package settings

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/i18n"
)

// skillsSurfaceFixture renders the skills page with two rows, one of them bundled,
// so the header actions, the group count and the row chrome all paint for real.
func skillsSurfaceFixture(t *testing.T, a *SkillsAccess) *ui.Tester {
	t.Helper()
	return ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Gap(12).Children(func() {
			skillsPane(c, Model{Skills: a}, c.Theme().Text, c.Theme().TextMuted)
		})
	}, 780, 900)
}

func skillsSurfaceAccess() *SkillsAccess {
	query := ""
	source := ""
	toggled := map[string]bool{}
	a := &SkillsAccess{
		Skills: []SkillRow{
			{Name: "research", Description: "Read and summarize source material", Source: "bundled", Writable: true, ModelInvocable: true},
			{Name: "writer", Description: "Draft and revise prose", Source: "user-dsh", Writable: true},
		},
		Query:               &query,
		SourceFilter:        &source,
		OnSetModelInvocable: func(name string, value bool) { toggled[name] = value },
		OnRefresh:           func() {},
	}
	return a
}

// TestSkillsHeaderOffersThreeActionsAndFilters covers the page chrome: the three
// header actions, the two filter controls and the per-group count line.
func TestSkillsHeaderOffersThreeActionsAndFilters(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	a := skillsSurfaceAccess()
	tt := skillsSurfaceFixture(t, a)
	if !tt.HasText(i18n.T(i18n.KeySurfacesSkillsBrowseHub)) {
		t.Fatalf("browse action missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("Skill source filter"); !ok {
		t.Fatalf("source dropdown missing: %v", tt.Texts())
	}
	if !tt.HasText("2 workspace and personal skills") {
		t.Fatalf("group count line missing: %v", tt.Texts())
	}
	if !tt.HasText("Bundled") {
		t.Fatalf("bundled badge missing: %v", tt.Texts())
	}
}

// TestSkillsRowSwitchIsTheHarnessSizeAndToggles keeps the row control honest: the
// 44×24 switch flips the model-invocation value of its own skill only.
func TestSkillsRowSwitchIsTheHarnessSizeAndToggles(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	toggled := map[string]bool{}
	a := skillsSurfaceAccess()
	a.OnSetModelInvocable = func(name string, value bool) { toggled[name] = value }
	tt := skillsSurfaceFixture(t, a)
	rect, ok := tt.Find("Model invocation · writer")
	if !ok {
		t.Fatalf("row switch missing: %v", tt.Texts())
	}
	if rect.W != toggleWidth || rect.H != toggleHeight {
		t.Fatalf("row switch is %v×%v, want %v×%v", rect.W, rect.H, toggleWidth, toggleHeight)
	}
	if err := tt.Click("Model invocation · writer"); err != nil {
		t.Fatalf("row switch is not clickable: %v", err)
	}
	if value, seen := toggled["writer"]; !seen || !value {
		t.Fatalf("row switch did not report its own row: %v", toggled)
	}
}

func TestSkillsReadOnlyRowClickAndWriteProtection(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	var inspected []string
	toggled := 0
	deleted := 0
	a := &SkillsAccess{
		Skills: []SkillRow{
			{Name: "code-review", Description: "Review diffs", Source: "bundled", Writable: false, ModelInvocable: true, UserInvocable: true},
			{Name: "custom-skill", Description: "Editable user skill", Source: "user-dsh", Writable: true, ModelInvocable: false, UserInvocable: true},
		},
		OnInspect:           func(name string) { inspected = append(inspected, name) },
		OnSetModelInvocable: func(string, bool) { toggled++ },
		OnDelete:            func(string) { deleted++ },
	}
	tt := skillsSurfaceFixture(t, a)

	if err := tt.Click("Inspect skill · code-review"); err != nil {
		t.Fatalf("read-only skill row is not clickable: %v", err)
	}
	if len(inspected) != 1 || inspected[0] != "code-review" {
		t.Fatalf("read-only row inspect = %v, want [code-review]", inspected)
	}

	// Write protection: model-invocation switch stays disabled and delete button is absent for read-only rows.
	if _, ok := tt.Find("Delete skill · code-review"); ok {
		t.Fatal("read-only skill must not render delete button")
	}
	if _, ok := tt.Find("Delete skill · custom-skill"); !ok {
		t.Fatal("writable skill missing delete button")
	}
	_ = tt.Click("Model invocation · code-review")
	if toggled != 0 {
		t.Fatalf("read-only skill toggle fired %d times, want 0", toggled)
	}
	if deleted != 0 {
		t.Fatalf("unexpected delete call: %d", deleted)
	}

	// Busy disables row inspection.
	a.Busy = true
	tt.Frame()
	_ = tt.Click("Inspect skill · code-review")
	if len(inspected) != 1 {
		t.Fatalf("busy state admitted row click: %v", inspected)
	}
}

func TestSkillsInlineAndModalInsertVisibilityAndAction(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	var inserted []string
	canceled := 0
	desc := "Review diffs"
	body := "# code-review\nCheck edge cases."
	userTrue := true
	modelTrue := true
	a := &SkillsAccess{
		Skills: []SkillRow{
			{Name: "code-review", Description: desc, Source: "bundled", Path: "/bundled/code-review/SKILL.md", Writable: false, ModelInvocable: true, UserInvocable: true},
			{Name: "auto-only", Description: "Model only", Source: "bundled", Writable: false, ModelInvocable: true, UserInvocable: false},
		},
		OnInsert:     func(name string) { inserted = append(inserted, name) },
		OnCancelEdit: func() { canceled++ },
	}
	tt := skillsSurfaceFixture(t, a)

	if _, ok := tt.Find("Insert into chat · auto-only"); ok {
		t.Fatal("UserInvocable=false skill must not show inline insert button")
	}
	if err := tt.Click("Insert into chat · code-review"); err != nil {
		t.Fatalf("inline insert button not clickable: %v", err)
	}
	if len(inserted) != 1 || inserted[0] != "code-review" {
		t.Fatalf("inline insert = %v, want [code-review]", inserted)
	}

	// Busy disables inline insert.
	a.Busy = true
	tt.Frame()
	_ = tt.Click("Insert into chat · code-review")
	if len(inserted) != 1 {
		t.Fatalf("busy state admitted inline insert: %v", inserted)
	}
	a.Busy = false

	// Modal insert button for UserInvocable=true clears dialog and invokes OnInsert.
	a.EditName = "code-review"
	a.EditSource = "bundled"
	a.EditPath = "/bundled/code-review/SKILL.md"
	a.EditDesc = &desc
	a.EditContent = &body
	a.EditModelInvocable = &modelTrue
	a.EditUserInvocable = &userTrue
	a.InspectLoaded = true
	tt.Frame()

	if err := tt.Click("Insert into chat"); err != nil {
		t.Fatalf("modal insert button not clickable: %v", err)
	}
	if canceled != 1 || len(inserted) != 2 || inserted[1] != "code-review" {
		t.Fatalf("modal insert did not close and insert: canceled=%d inserted=%v", canceled, inserted)
	}

	// Modal hides insert button for UserInvocable=false.
	userFalse := false
	a.EditName = "auto-only"
	a.EditUserInvocable = &userFalse
	tt.Frame()
	if _, ok := tt.Find("Insert into chat"); ok {
		t.Fatal("modal must not show insert button when UserInvocable=false")
	}
}

func TestSkillsReadOnlyDetailDialogStatesAndUTF8Pagination(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	// Pure UTF-8 boundary pagination check across multi-byte Chinese runes.
	longUTF8 := strings.Repeat("审查代码变更与边界条件。", skillReadOnlyPageLimit/3+10) + "\nEND-MARKER"
	var rebuilt strings.Builder
	pageCount := 0
	for start := 0; start < len(longUTF8); {
		chunk, next := skillReadOnlyDocumentPage(longUTF8, start, skillReadOnlyPageLimit)
		if !utf8.ValidString(chunk) {
			t.Fatalf("page %d produced invalid UTF-8 at start=%d next=%d", pageCount, start, next)
		}
		if next <= start {
			t.Fatalf("pagination failed to advance: start=%d next=%d", start, next)
		}
		rebuilt.WriteString(chunk)
		start = next
		pageCount++
	}
	if pageCount < 2 || rebuilt.String() != longUTF8 {
		t.Fatalf("pagination did not preserve full UTF-8 content: pages=%d match=%v", pageCount, rebuilt.String() == longUTF8)
	}

	// Loading state -> Close calls OnCancelEdit.
	canceled := 0
	a := &SkillsAccess{
		EditName:       "code-review",
		InspectLoading: true,
		OnCancelEdit:   func() { canceled++ },
	}
	tt := skillsSurfaceFixture(t, a)
	if !tt.HasText(i18n.T(i18n.KeyCmdSkillLoading)) {
		t.Fatalf("loading state text missing: %v", tt.Texts())
	}
	if tt.HasText(i18n.T(i18n.KeySettingsSkillsSaveUpdate)) {
		t.Fatal("read-only dialog must not render save button")
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatalf("close button not clickable in loading state: %v", err)
	}
	if canceled != 1 {
		t.Fatalf("close button did not call OnCancelEdit: %d", canceled)
	}

	// Error state.
	a.InspectLoading = false
	a.InspectErr = "Host returned an error."
	tt.Frame()
	if !tt.HasText("Skill details could not be read. Try again.") {
		t.Fatalf("error state fallback text missing: %v", tt.Texts())
	}

	// Loaded state with metadata, groups, and paginated UTF-8 body.
	desc := "审查代码变更并指出潜在缺陷。"
	when := "在提交 Pull Request 前使用。"
	groups := []string{"quality", "review"}
	modelTrue := true
	userTrue := true
	a.InspectErr = ""
	a.InspectLoaded = true
	a.InspectVersion = 2
	a.EditSource = "bundled"
	a.EditPath = "~/.whaleisle/bundled/code-review/SKILL.md"
	a.EditDesc = &desc
	a.EditWhenToUse = &when
	a.EditContent = &longUTF8
	a.EditGroups = &groups
	a.EditModelInvocable = &modelTrue
	a.EditUserInvocable = &userTrue
	tt.Frame()

	for _, want := range []string{
		"Skill details · code-review",
		"Bundled · Read-only",
		"Model invocable",
		"User invocable",
		"~/.whaleisle/bundled/code-review/SKILL.md",
		desc,
		when,
		"quality",
		"Next page",
	} {
		if !tt.HasText(want) {
			t.Fatalf("read-only detail dialog missing %q; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText(i18n.T(i18n.KeySettingsSkillsSaveUpdate)) {
		t.Fatal("read-only detail dialog must not render save button")
	}
	if err := tt.Click("Next page"); err != nil {
		t.Fatalf("Next page button not clickable: %v", err)
	}
	if err := tt.Click("Previous page"); err != nil {
		t.Fatalf("Previous page button not clickable: %v", err)
	}

	// Pressing Escape calls OnCancelEdit.
	tt.Key(0, ui.KeyEscape)
	if canceled != 2 {
		t.Fatalf("Escape did not invoke OnCancelEdit: canceled=%d", canceled)
	}
}
