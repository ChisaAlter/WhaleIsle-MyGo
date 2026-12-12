package storelocale

import (
	"testing"

	ui18n "whaleisle/internal/ui/i18n"
)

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
