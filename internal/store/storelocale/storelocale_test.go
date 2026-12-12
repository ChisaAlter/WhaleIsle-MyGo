package storelocale

import (
	"errors"
	"testing"

	ui18n "whaleisle/internal/ui/i18n"
)

func TestLocaleResolutionAndPick(t *testing.T) {
	prev := Locale()
	t.Cleanup(func() { ui18n.SetLocale(prev) })

	ui18n.SetLocale(ui18n.LocaleZH)
	if got := Locale(); got != ui18n.LocaleZH {
		t.Fatalf("Locale() = %q, want %q", got, ui18n.LocaleZH)
	}
	if got := Pick("中文", "English"); got != "中文" {
		t.Fatalf("Pick(zh) = %q, want %q", got, "中文")
	}
	if got := T(KeyDesktopPetSavedFoodOnly); got != "（刷新不可用，仅使用已结算粮）" {
		t.Fatalf("T(zh) = %q, want zh copy", got)
	}

	ui18n.SetLocale(ui18n.LocaleEN)
	if got := Locale(); got != ui18n.LocaleEN {
		t.Fatalf("Locale() = %q, want %q", got, ui18n.LocaleEN)
	}
	if got := Pick("中文", "English"); got != "English" {
		t.Fatalf("Pick(en) = %q, want %q", got, "English")
	}
	if got := T(KeyDesktopPetSavedFoodOnly); got != " (saved food only)" {
		t.Fatalf("T(en) = %q, want en copy", got)
	}

	const unknownKey = "storelocale.test.missing.key"
	if got := T(unknownKey); got != unknownKey {
		t.Fatalf("T(unknown) = %q, want %q", got, unknownKey)
	}
}

func TestAuthoredErrors(t *testing.T) {
	prev := Locale()
	t.Cleanup(func() { ui18n.SetLocale(prev) })

	ui18n.SetLocale(ui18n.LocaleEN)

	err := Error(KeyStoreAssistantModeSaveFailed)
	var authored AuthoredError
	if !errors.As(err, &authored) {
		t.Fatalf("Error() returned %T, want AuthoredError", err)
	}
	want := "The assistant mode could not be saved; the previous mode returns after restart"
	if authored.Error() != want || authored.AuthoredCopy() != want {
		t.Fatalf("Error() = (%q, %q), want %q", authored.Error(), authored.AuthoredCopy(), want)
	}

	formatted := Errorf(KeyStoreRemoteDeletedMachine, "worker-1")
	if !errors.As(formatted, &authored) {
		t.Fatalf("Errorf() returned %T, want AuthoredError", formatted)
	}
	wantFormatted := `Deleted machine "worker-1"`
	if authored.Error() != wantFormatted || authored.AuthoredCopy() != wantFormatted {
		t.Fatalf("Errorf() = (%q, %q), want %q", authored.Error(), authored.AuthoredCopy(), wantFormatted)
	}

	ui18n.SetLocale(ui18n.LocaleZH)
	formattedZH := Errorf(KeyStoreRemoteDeletedMachine, "worker-1")
	if got := formattedZH.Error(); got != "已删除机器「worker-1」" {
		t.Fatalf("Errorf(zh) = %q, want %q", got, "已删除机器「worker-1」")
	}

	direct := Authored("custom curated copy")
	if !errors.As(direct, &authored) {
		t.Fatalf("Authored() returned %T, want AuthoredError", direct)
	}
	if authored.Error() != "custom curated copy" || authored.AuthoredCopy() != "custom curated copy" {
		t.Fatalf("Authored() = (%q, %q), want %q", authored.Error(), authored.AuthoredCopy(), "custom curated copy")
	}
}

func TestHTMLLangDelegatesToCatalog(t *testing.T) {
	orig := ui18n.Locale()
	t.Cleanup(func() { ui18n.SetLocale(orig) })

	ui18n.SetLocale("zh-CN")
	if got := HTMLLang(Locale()); got != "zh-CN" {
		t.Fatalf("HTMLLang(Locale()) for zh-CN = %q, want zh-CN", got)
	}

	ui18n.SetLocale("en")
	if got := HTMLLang(Locale()); got != "en" {
		t.Fatalf("HTMLLang(Locale()) for en = %q, want en", got)
	}

	if got := HTMLLang(`" onload="evil()`); got != "en" {
		t.Fatalf("HTMLLang(untrusted) = %q, want en", got)
	}
}
