package settings

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	store "whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
)

func TestCotTranslationSettingsSectionCopyNoticesAndSave(t *testing.T) {
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })

	var patchedNS string
	var patchedValues map[string]string
	var savedProvider, savedLang string

	host := &BodySettingsAccess{
		Owner: 1,
		Snapshot: store.ViewState{
			ClientReady: true,
			Described:   true,
			Writable:    true,
			Namespaces: []store.Namespace{
				{
					NS: "cot-translation",
					Fields: []store.Field{
						{Key: "provider", Kind: store.FieldEnum, EnumOptions: []string{"bing", "google", "deepseek-account", "deepseek-official"}},
						{Key: "targetLanguage", Kind: store.FieldString},
					},
					Value: json.RawMessage(`{"provider":"deepseek-account","targetLanguage":"auto"}`),
				},
			},
		},
		OnPatch: func(ns string, values map[string]string) {
			patchedNS = ns
			patchedValues = values
		},
	}
	access := &CotTranslationAccess{
		Available:          true,
		Provider:           "deepseek-account",
		TargetLanguage:     "auto",
		AvailableProviders: []string{"bing", "google", "deepseek-account"},
		OnSaved: func(provider, targetLanguage string) {
			savedProvider = provider
			savedLang = targetLanguage
		},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(24).Children(func() {
			conversationPane(c, Model{Conversation: &ConversationAccess{Host: host, CotTranslation: access}}, c.Theme().Text, c.Theme().TextMuted)
		})
	}, 900, 1400)

	for _, want := range []string{
		cotLocale("provider"),
		cotLocale("paidNotice"),
		cotLocale("targetLanguage"),
		cotLocale("targetLanguageHint"),
		cotLocale("privacy"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected CoT settings text %q\n%v", want, tt.Texts())
		}
	}

	if err := tt.Click("CoT " + cotLocale("targetLanguage")); err != nil {
		t.Fatalf("Click targetLanguage input: %v", err)
	}
	tt.Key(ui.Ctrl, ui.KeyA)
	tt.Type("ja")
	tt.Frame()
	if err := tt.Click("Save CoT translation settings"); err != nil {
		t.Fatalf("click Save: %v", err)
	}
	if patchedNS != "cot-translation" {
		t.Fatalf("patchedNS = %q, want cot-translation", patchedNS)
	}
	if patchedValues["provider"] != "deepseek-account" || patchedValues["targetLanguage"] != "ja" {
		t.Fatalf("patchedValues = %#v", patchedValues)
	}
	if savedProvider != "deepseek-account" || savedLang != "ja" {
		t.Fatalf("OnSaved got (%q, %q), want (deepseek-account, ja)", savedProvider, savedLang)
	}
}

func TestCotTranslationSettingsValidation(t *testing.T) {
	if !cotValidTargetLanguage("auto") || !cotValidTargetLanguage("zh") || !cotValidTargetLanguage("en") || !cotValidTargetLanguage("zh-CN") {
		t.Fatal("valid language codes rejected")
	}
	if cotValidTargetLanguage("123-bad!") || cotValidTargetLanguage("not a language code") {
		t.Fatal("invalid language codes accepted")
	}
}
