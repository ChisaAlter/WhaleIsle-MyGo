package settings

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
)

const cotTranslationVendorModule = "dsh-experimental-client-ui-cot-translation"

// CotTranslationAccess exposes live CoT translation capability and cache
// invalidation to the Conversation settings page.
type CotTranslationAccess struct {
	Available          bool
	Provider           string
	TargetLanguage     string
	AvailableProviders []string
	// OnSaved notifies the CoT translation store after a Host settings update
	// so stale cached block states are invalidated immediately.
	OnSaved func(provider, targetLanguage string)
}

var cotLanguageCodePattern = regexp.MustCompile(`^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$`)

func cotLocale(key string) string {
	return settingsVendorLocale(cotTranslationVendorModule, key)
}

func cotProviderLabel(id string) string {
	switch strings.TrimSpace(id) {
	case "bing":
		return cotLocale("bing")
	case "google":
		return cotLocale("google")
	case "deepseek-account", "deepseekAccount":
		return cotLocale("deepseekAccount")
	case "deepseek-official", "deepseekOfficial":
		return cotLocale("deepseekOfficial")
	default:
		return id
	}
}

func cotProviderIsPaid(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	return strings.Contains(lower, "deepseek")
}

func cotProviderIsAnonymous(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	return lower == "bing" || lower == "google"
}

func cotValidTargetLanguage(v string) bool {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		return true
	}
	return cotLanguageCodePattern.MatchString(trimmed)
}

// findCotTranslationNamespace locates the Host-described CoT translation
// settings namespace when the Host exposes one.
func findCotTranslationNamespace(host *BodySettingsAccess) (nsName, provider, targetLang string, providerOptions []string, found bool) {
	if host == nil {
		return "", "", "", nil, false
	}
	candidates := []string{
		"cot-translation",
		"ui-cot-translation",
		"cotTranslation",
		cotTranslationVendorModule,
	}
	for _, cand := range candidates {
		if field, provVal, ok := bodyHostValue(host, cand, "provider"); ok {
			_, langVal, _ := bodyHostValue(host, cand, "targetLanguage")
			return cand, provVal, langVal, field.EnumOptions, true
		}
	}
	for _, ns := range host.Snapshot.Namespaces {
		lower := strings.ToLower(ns.NS)
		if !strings.Contains(lower, "cot") || !strings.Contains(lower, "translat") {
			continue
		}
		if field, provVal, ok := bodyHostValue(host, ns.NS, "provider"); ok {
			_, langVal, _ := bodyHostValue(host, ns.NS, "targetLanguage")
			return ns.NS, provVal, langVal, field.EnumOptions, true
		}
	}
	return "", "", "", nil, false
}

type cotSettingsDraft struct {
	Provider       string
	TargetLanguage string
	BaseProvider   string
	BaseLanguage   string
	ErrorText      string
}

func cotTranslationSettingsSection(c *ui.Context, host *BodySettingsAccess, access *CotTranslationAccess, fg, muted ui.Color) {
	nsName, hostProv, hostLang, hostEnumOptions, hasNamespace := findCotTranslationNamespace(host)
	if !hasNamespace && (access == nil || !access.Available) {
		return
	}

	effectiveProv := hostProv
	effectiveLang := hostLang
	var availableProviders []string
	if access != nil {
		if effectiveProv == "" {
			effectiveProv = access.Provider
		}
		if effectiveLang == "" {
			effectiveLang = access.TargetLanguage
		}
		availableProviders = access.AvailableProviders
	}
	if effectiveLang == "" {
		effectiveLang = "auto"
	}

	// Build ordered provider list from standard providers, Host schema enums, and live availableProviders.
	providerIDs := []string{}
	addProvider := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(providerIDs, id) {
			providerIDs = append(providerIDs, id)
		}
	}
	for _, id := range hostEnumOptions {
		addProvider(id)
	}
	for _, id := range []string{"bing", "google", "deepseek-account", "deepseek-official"} {
		addProvider(id)
	}
	for _, id := range availableProviders {
		addProvider(id)
	}
	if effectiveProv != "" {
		addProvider(effectiveProv)
	}
	if effectiveProv == "" && len(providerIDs) > 0 {
		effectiveProv = providerIDs[0]
	}

	owner := uint64(0)
	if host != nil {
		owner = host.Owner
	}
	anchor := ui.Column(c.Key(fmt.Sprintf("cot-translation-settings-%d", owner))).FillWidth().MinWidth(0).Gap(design.Sp(2)).Padding(design.Sp(4), 0)
	draft := ui.Local(anchor, "draft", func() cotSettingsDraft {
		return cotSettingsDraft{
			Provider:       effectiveProv,
			TargetLanguage: effectiveLang,
			BaseProvider:   effectiveProv,
			BaseLanguage:   effectiveLang,
		}
	})
	if draft.BaseProvider != effectiveProv || draft.BaseLanguage != effectiveLang {
		draft.Provider = effectiveProv
		draft.TargetLanguage = effectiveLang
		draft.BaseProvider = effectiveProv
		draft.BaseLanguage = effectiveLang
		draft.ErrorText = ""
	}

	readOnly := host != nil && host.Snapshot.ClientReady && !host.Snapshot.Writable
	saving := host != nil && (host.Snapshot.PreferencePending[nsName+".provider"] || host.Snapshot.PreferencePending[nsName+".targetLanguage"])
	canPatch := hasNamespace && host != nil && host.OnPatch != nil && host.Snapshot.ClientReady && host.Snapshot.Writable && !host.Snapshot.Loading
	canSave := canPatch || (access != nil && access.OnSaved != nil && !readOnly)

	providerAvailable := func(id string) bool {
		if len(availableProviders) == 0 {
			return true
		}
		return slices.Contains(availableProviders, id)
	}

	optionLabels := make([]string, len(providerIDs))
	for i, id := range providerIDs {
		label := cotProviderLabel(id)
		if !providerAvailable(id) {
			label = strings.ReplaceAll(cotLocale("providerUnavailableOption"), "{provider}", label)
		}
		optionLabels[i] = label
	}

	selectedIdx := slices.Index(providerIDs, draft.Provider)
	selectedDisplay := ""
	if selectedIdx >= 0 {
		selectedDisplay = optionLabels[selectedIdx]
	}

	anchor.Children(func() {
		bodyHeading(c, providerCopy("思考过程机器翻译", "Machine translation of reasoning"), cotLocale("privacy"), fg, muted)

		if readOnly {
			coss.Alert(c, "", cotLocale("readOnly"), coss.AlertOptions{Variant: coss.AlertWarning, Key: "cot-translation-readonly"})
		}

		// Provider selection row.
		providerHint := ""
		switch {
		case draft.Provider != "" && !providerAvailable(draft.Provider):
			providerHint = cotLocale("providerUnavailable")
		case cotProviderIsPaid(draft.Provider):
			providerHint = cotLocale("paidNotice")
		case cotProviderIsAnonymous(draft.Provider):
			providerHint = cotLocale("anonymousNotice")
		}
		bodyPreferenceRow(c, fmt.Sprintf("cot-translation-provider-%d", owner), cotLocale("provider"), providerHint, fg, muted, func() {
			if settingsPreferenceSelect(c, &selectedDisplay, optionLabels).Label(cotLocale("provider")).Disabled(!canSave || saving).Changed() {
				if idx := hostEnumIndex(optionLabels, selectedDisplay); idx >= 0 {
					draft.Provider = providerIDs[idx]
					draft.ErrorText = ""
				}
			}
		})

		// Target language row.
		bodyPreferenceRow(c, fmt.Sprintf("cot-translation-target-lang-%d", owner), cotLocale("targetLanguage"), cotLocale("targetLanguageHint"), fg, muted, func() {
			kInputRow(c, &draft.TargetLanguage, coss.InputOptions{
				Key:         "cot-translation-target-language-input",
				Label:       "CoT " + cotLocale("targetLanguage"),
				Placeholder: "auto",
				Disabled:    !canSave || saving,
				Invalid:     !cotValidTargetLanguage(draft.TargetLanguage),
			}).Width(design.Sp(52)).MaxWidthPercent(100)
		})

		if draft.ErrorText != "" {
			kError(c, draft.ErrorText)
		}

		if hasNamespace && host != nil {
			bodyPreferenceFieldAlert(c, host, nsName, "provider", cotLocale("provider"))
			bodyPreferenceFieldAlert(c, host, nsName, "targetLanguage", cotLocale("targetLanguage"))
		}

		dirty := strings.TrimSpace(draft.Provider) != strings.TrimSpace(draft.BaseProvider) ||
			strings.TrimSpace(draft.TargetLanguage) != strings.TrimSpace(draft.BaseLanguage)

		ui.Row(c).FillWidth().Justify(ui.End).Gap(design.Sp(2)).Children(func() {
			saveLabel := cotLocale("save")
			if saving {
				saveLabel = cotLocale("saving")
			}
			if kPrimary(c, saveLabel, !canSave || saving || !dirty).Label(providerCopy("保存思考翻译设置", "Save CoT translation settings")).Clicked() {
				prov := strings.TrimSpace(draft.Provider)
				lang := strings.TrimSpace(draft.TargetLanguage)
				if lang == "" {
					lang = "auto"
				}
				if prov == "" {
					draft.ErrorText = cotLocale("invalidProvider")
					return
				}
				if !cotValidTargetLanguage(lang) {
					draft.ErrorText = cotLocale("invalidLanguage")
					return
				}
				draft.ErrorText = ""
				draft.TargetLanguage = lang
				if canPatch {
					host.OnPatch(nsName, map[string]string{
						"provider":       prov,
						"targetLanguage": lang,
					})
				}
				if access != nil && access.OnSaved != nil {
					access.OnSaved(prov, lang)
				}
				draft.BaseProvider = prov
				draft.BaseLanguage = lang
			}
		})
	})
}
