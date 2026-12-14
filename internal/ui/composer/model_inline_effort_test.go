package composer

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh"
	"whaleisle/internal/store/session"
)

func inlineEffortSelection(provider, model, effort string) session.ModelSelection {
	selection := session.ModelSelection{Provider: provider, Model: model}
	if effort != "" {
		selection.ReasoningEffort = &effort
	}
	return selection
}

func inlineEffortChoices(provider, model string) map[string]session.ModelSelection {
	return map[string]session.ModelSelection{
		"Light": inlineEffortSelection(provider, model, "adapter-light"),
		"Deep":  inlineEffortSelection(provider, model, "adapter-deep"),
	}
}

func inlineEffortACPFixture() session.ViewState {
	return session.ViewState{
		NativeContributions: dsh.NativeContributions{Known: true, ModelCommand: true},
		SelectedID:          "s",
		SelectedModel:       "ACP Fast",
		SelectedModelEffort: "Light",
		ModelEffortLabels:   []string{"Light", "Deep"},
		ModelLabels:         []string{"Provider — Two", "ACP Fast", "ACP Strong", "ACP Plain"},
		ModelChoices: map[string]session.ModelSelection{
			"Provider — Two": inlineEffortSelection("deepseek-official", "two", "adapter-deep"),
			"ACP Fast":       inlineEffortSelection("acp:local", "fast", "adapter-light"),
			"ACP Strong":     inlineEffortSelection("acp:local", "strong", "adapter-deep"),
			"ACP Plain":      inlineEffortSelection("acp:local", "plain", ""),
		},
		ModelCatalogChoices: []session.ModelCatalogChoice{
			{Label: "Provider — Two", Name: "Two", Provider: "deepseek-official", ProviderName: "Provider", EffortLabels: []string{"Light", "Deep"}},
			{Label: "ACP Fast", Name: "Fast", Provider: "acp:local", ProviderName: "Local ACP", EffortLabels: []string{"Light", "Deep"}},
			{Label: "ACP Strong", Name: "Strong", Provider: "acp:local", ProviderName: "Local ACP", EffortLabels: []string{"Light", "Deep"}},
			{Label: "ACP Plain", Name: "Plain", Provider: "acp:local", ProviderName: "Local ACP"},
		},
		ModelCatalogEffortChoices: map[string]map[string]session.ModelSelection{
			"Provider — Two": inlineEffortChoices("deepseek-official", "two"),
			"ACP Fast":       inlineEffortChoices("acp:local", "fast"),
			"ACP Strong":     inlineEffortChoices("acp:local", "strong"),
		},
	}
}

func openInlineEffortModelPane(t *testing.T, tt *ui.Tester, snap session.ViewState) {
	t.Helper()
	if err := tt.Click(composerText("模型目录", "Model catalog")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(composerText("模型", "Model") + "  " + snap.SelectedModel + "  ›"); err != nil {
		t.Fatal("model submenu absent:", err)
	}
}

func TestACPInlineEffortChipsVisiblePerModel(t *testing.T) {
	snap := inlineEffortACPFixture()
	tt := ui.NewTester(func(c *ui.Context) {
		paintModelPicker(c, &Model{Snapshot: snap}, 24)
	}, 800, 600)
	if err := tt.Click(composerText("模型目录", "Model catalog")); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find(composerText("思考强度", "Effort") + "  Light  ›"); ok {
		t.Fatal("ACP catalog retained the nested effort pane")
	}
	if err := tt.Click(composerText("模型", "Model") + "  " + snap.SelectedModel + "  ›"); err != nil {
		t.Fatal("model submenu absent:", err)
	}
	for _, label := range []string{
		composerText("选择推理强度 ", "Choose effort ") + "Light" + composerText("，用于 ", " for ") + "ACP Fast",
		composerText("选择推理强度 ", "Choose effort ") + "Deep" + composerText("，用于 ", " for ") + "ACP Fast",
		composerText("选择推理强度 ", "Choose effort ") + "Light" + composerText("，用于 ", " for ") + "ACP Strong",
		composerText("选择推理强度 ", "Choose effort ") + "Deep" + composerText("，用于 ", " for ") + "ACP Strong",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("inline effort chip %q missing", label)
		}
	}
	if _, ok := tt.Find(composerText("选择推理强度 ", "Choose effort ") + "Light" + composerText("，用于 ", " for ") + "ACP Plain"); ok {
		t.Fatal("model without reasoning efforts gained inline chips")
	}
}

func TestACPInlineEffortChipOnDifferentModelAppliesAndCloses(t *testing.T) {
	snap := inlineEffortACPFixture()
	modelChanged := ""
	var combined [2]string
	tt := ui.NewTester(func(c *ui.Context) {
		paintModelPicker(c, &Model{
			Snapshot:               snap,
			OnModelChange:          func(label string) { modelChanged = label },
			OnModelAndEffortChange: func(modelLabel, effortLabel string) { combined = [2]string{modelLabel, effortLabel} },
		}, 24)
	}, 800, 600)
	openInlineEffortModelPane(t, tt, snap)
	if err := tt.Click(composerText("选择推理强度 ", "Choose effort ") + "Deep" + composerText("，用于 ", " for ") + "ACP Strong"); err != nil {
		t.Fatal("inline effort chip missing:", err)
	}
	if combined != [2]string{"ACP Strong", "Deep"} || modelChanged != "" {
		t.Fatalf("effort chip dispatched model=%q combined=%v", modelChanged, combined)
	}
	if snap.SelectedModel != "ACP Fast" {
		t.Fatal("fixture selection mutated before Host confirmation")
	}
	if _, ok := tt.Find(composerText("选择模型 ", "Choose model ") + "ACP Strong"); ok {
		t.Fatal("picker stayed open after an inline effort choice")
	}
	if !tt.Focused(composerText("模型目录", "Model catalog")) {
		t.Fatal("inline effort choice did not restore trigger focus")
	}
}

func TestACPInlineEffortChipOnSelectedModelAppliesAndCloses(t *testing.T) {
	snap := inlineEffortACPFixture()
	var combined [2]string
	tt := ui.NewTester(func(c *ui.Context) {
		paintModelPicker(c, &Model{
			Snapshot:               snap,
			OnModelAndEffortChange: func(modelLabel, effortLabel string) { combined = [2]string{modelLabel, effortLabel} },
		}, 24)
	}, 800, 600)
	openInlineEffortModelPane(t, tt, snap)
	if err := tt.Click(composerText("选择推理强度 ", "Choose effort ") + "Deep" + composerText("，用于 ", " for ") + "ACP Fast"); err != nil {
		t.Fatal("selected model effort chip missing:", err)
	}
	if combined != [2]string{"ACP Fast", "Deep"} {
		t.Fatalf("selected model effort dispatched %v", combined)
	}
	if _, ok := tt.Find(composerText("选择模型 ", "Choose model ") + "ACP Fast"); ok {
		t.Fatal("picker stayed open after choosing effort on the selected model")
	}
	if !tt.Focused(composerText("模型目录", "Model catalog")) {
		t.Fatal("selected model effort choice did not restore trigger focus")
	}
}

func TestACPInlineEffortHarnessRowAppliesModelAndEffort(t *testing.T) {
	snap := inlineEffortACPFixture()
	var combined [2]string
	tt := ui.NewTester(func(c *ui.Context) {
		paintModelPicker(c, &Model{
			Snapshot:               snap,
			OnModelAndEffortChange: func(modelLabel, effortLabel string) { combined = [2]string{modelLabel, effortLabel} },
		}, 24)
	}, 800, 600)
	if err := tt.Click(composerText("模型目录", "Model catalog")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Agent  Local ACP  ›"); err != nil {
		t.Fatal("agent submenu absent:", err)
	}
	if err := tt.Click(composerText("选择智能体 ", "Choose agent ") + "DeepSeek Harness"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(composerText("选择推理强度 ", "Choose effort ") + "Light" + composerText("，用于 ", " for ") + "Provider — Two"); err != nil {
		t.Fatal("Harness inline effort chip missing:", err)
	}
	if combined != [2]string{"Provider — Two", "Light"} {
		t.Fatalf("Harness effort chip dispatched %v", combined)
	}
	if snap.SelectedModel != "ACP Fast" || !tt.Focused(composerText("模型目录", "Model catalog")) {
		t.Fatal("Harness effort choice mutated the fixture or lost focus")
	}
}

func TestACPInlineEffortModelRowStillChoosesModel(t *testing.T) {
	snap := inlineEffortACPFixture()
	modelChanged := ""
	var combined [2]string
	tt := ui.NewTester(func(c *ui.Context) {
		paintModelPicker(c, &Model{
			Snapshot:               snap,
			OnModelChange:          func(label string) { modelChanged = label },
			OnModelAndEffortChange: func(modelLabel, effortLabel string) { combined = [2]string{modelLabel, effortLabel} },
		}, 24)
	}, 800, 600)
	openInlineEffortModelPane(t, tt, snap)
	if err := tt.Click(composerText("选择模型 ", "Choose model ") + "ACP Strong"); err != nil {
		t.Fatal(err)
	}
	if modelChanged != "ACP Strong" || combined != [2]string{} {
		t.Fatalf("model row dispatched model=%q combined=%v", modelChanged, combined)
	}
	if _, ok := tt.Find(composerText("选择模型 ", "Choose model ") + "ACP Strong"); ok {
		t.Fatal("picker stayed open after a model row choice")
	}
	if !tt.Focused(composerText("模型目录", "Model catalog")) {
		t.Fatal("model row choice did not restore trigger focus")
	}
}

func TestACPInlineEffortChipUnavailableApplyDoesNotCollapse(t *testing.T) {
	for _, tc := range []struct {
		name        string
		busy        bool
		withHandler bool
	}{
		{name: "missing handler"},
		{name: "busy", busy: true, withHandler: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := inlineEffortACPFixture()
			snap.ModelSelectionBusy = tc.busy
			var combined [2]string
			tt := ui.NewTester(func(c *ui.Context) {
				model := Model{Snapshot: snap}
				if tc.withHandler {
					model.OnModelAndEffortChange = func(modelLabel, effortLabel string) { combined = [2]string{modelLabel, effortLabel} }
				}
				paintModelPicker(c, &model, 24)
			}, 800, 600)
			openInlineEffortModelPane(t, tt, snap)
			if err := tt.Click(composerText("选择推理强度 ", "Choose effort ") + "Deep" + composerText("，用于 ", " for ") + "ACP Strong"); err != nil {
				t.Fatal("inline effort chip missing:", err)
			}
			if combined != [2]string{} {
				t.Fatalf("unavailable apply dispatched %v", combined)
			}
			if _, ok := tt.Find(composerText("选择模型 ", "Choose model ") + "ACP Strong"); !ok {
				t.Fatal("unavailable apply collapsed the picker")
			}
		})
	}
}

func TestACPInlineEffortKeyboardChoosesRowsNotChips(t *testing.T) {
	snap := inlineEffortACPFixture()
	modelChanged := ""
	var combined [2]string
	tt := ui.NewTester(func(c *ui.Context) {
		paintModelPicker(c, &Model{
			Snapshot:               snap,
			OnModelChange:          func(label string) { modelChanged = label },
			OnModelAndEffortChange: func(modelLabel, effortLabel string) { combined = [2]string{modelLabel, effortLabel} },
		}, 24)
	}, 800, 600)
	openInlineEffortModelPane(t, tt, snap)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if modelChanged != "ACP Strong" || combined != [2]string{} {
		t.Fatalf("keyboard navigated to model=%q combined=%v", modelChanged, combined)
	}
	if !tt.Focused(composerText("模型目录", "Model catalog")) {
		t.Fatal("keyboard model choice did not restore trigger focus")
	}
}

func TestAPIKeyModelPickerKeepsNestedEffortPane(t *testing.T) {
	snap := session.ViewState{
		NativeContributions: dsh.NativeContributions{Known: true, ModelCommand: true},
		SelectedID:          "s",
		SelectedModel:       "Provider — One",
		SelectedModelEffort: "Light",
		ModelEffortLabels:   []string{"Light", "Deep"},
		ModelLabels:         []string{"Provider — One", "Provider — Two"},
		ModelChoices: map[string]session.ModelSelection{
			"Provider — One": inlineEffortSelection("deepseek-official", "one", "adapter-light"),
			"Provider — Two": inlineEffortSelection("deepseek-official", "two", "adapter-deep"),
		},
		ModelCatalogChoices: []session.ModelCatalogChoice{
			{Label: "Provider — One", Name: "One", Provider: "deepseek-official", ProviderName: "Provider", EffortLabels: []string{"Light", "Deep"}},
			{Label: "Provider — Two", Name: "Two", Provider: "deepseek-official", ProviderName: "Provider", EffortLabels: []string{"Light", "Deep"}},
		},
	}
	effortChanged := ""
	var combined [2]string
	tt := ui.NewTester(func(c *ui.Context) {
		paintModelPicker(c, &Model{
			Snapshot:               snap,
			OnModelEffortChange:    func(label string) { effortChanged = label },
			OnModelAndEffortChange: func(modelLabel, effortLabel string) { combined = [2]string{modelLabel, effortLabel} },
		}, 24)
	}, 800, 600)
	if err := tt.Click(composerText("模型目录", "Model catalog")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(composerText("模型", "Model") + "  " + snap.SelectedModel + "  ›"); err != nil {
		t.Fatal("model submenu absent:", err)
	}
	if _, ok := tt.Find(composerText("选择推理强度 ", "Choose effort ") + "Light" + composerText("，用于 ", " for ") + "Provider — One"); ok {
		t.Fatal("API-key catalog gained inline effort chips")
	}
	tt.Key(0, ui.KeyEscape)
	if err := tt.Click(composerText("思考强度", "Effort") + "  Light  ›"); err != nil {
		t.Fatal("nested effort pane absent:", err)
	}
	if err := tt.Click(composerText("选择推理强度 ", "Choose effort ") + "Deep"); err != nil {
		t.Fatal("nested effort choice absent:", err)
	}
	if effortChanged != "Deep" || combined != [2]string{} {
		t.Fatalf("nested effort dispatched effort=%q combined=%v", effortChanged, combined)
	}
	if _, ok := tt.Find(composerText("选择推理强度 ", "Choose effort ") + "Deep"); ok {
		t.Fatal("picker stayed open after the nested effort choice")
	}
	if !tt.Focused(composerText("模型目录", "Model catalog")) {
		t.Fatal("nested effort choice did not restore trigger focus")
	}
}
