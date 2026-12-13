package pet

import (
	"encoding/json"
	"html"
	"strings"
	"sync"
	"whaleisle/internal/config"
	"whaleisle/internal/renderpolicy"
	"whaleisle/internal/store/storelocale"
)

// PresentationTheme carries resolved scheme, font, and light/dark token maps
// supplied by the UI theme layer without forcing desktop/pet to import ui/theme.
type PresentationTheme struct {
	Scheme string
	Font   string
	Light  any
	Dark   any
}

var (
	presentationResolverMu sync.RWMutex
	presentationResolver   func(themeID string) PresentationTheme
)

// RegisterPresentationResolver registers the UI-layer theme resolver used when
// rendering desktop pet HTML pages and status payloads.
func RegisterPresentationResolver(fn func(themeID string) PresentationTheme) {
	presentationResolverMu.Lock()
	presentationResolver = fn
	presentationResolverMu.Unlock()
}

type fallbackPresentationColors struct {
	BG     string
	FG     string
	Muted  string
	Border string
	Field  string
	Accent string
}

func fallbackColors(p renderpolicy.PreviewPalette) fallbackPresentationColors {
	return fallbackPresentationColors{
		BG:     p.Background,
		FG:     p.Text,
		Muted:  p.Secondary,
		Border: p.Border,
		Field:  p.Surface,
		Accent: p.Accent,
	}
}

func defaultPresentationTheme(themeID string) PresentationTheme {
	scheme := "system"
	id := strings.TrimSpace(strings.ToLower(themeID))
	if id == "dark" || strings.HasSuffix(id, ".dark") {
		scheme = "dark"
	} else if id == "light" || strings.HasSuffix(id, ".light") {
		scheme = "light"
	}
	return PresentationTheme{
		Scheme: scheme,
		Light:  fallbackColors(renderpolicy.DefaultLightPalette),
		Dark:   fallbackColors(renderpolicy.DefaultDarkPalette),
	}
}

type petPresentation struct {
	Locale, Scheme, Font string
	Light, Dark          any
}

func (p *Companion) presentation() petPresentation {
	cfg := config.Defaults()
	if p.Store != nil {
		cfg = p.Store.Get()
	}
	presentationResolverMu.RLock()
	resolver := presentationResolver
	presentationResolverMu.RUnlock()
	var t PresentationTheme
	if resolver != nil {
		t = resolver(cfg.Theme)
	} else {
		t = defaultPresentationTheme(cfg.Theme)
	}
	return petPresentation{Locale: cfg.Locale, Scheme: t.Scheme, Font: t.Font, Light: t.Light, Dark: t.Dark}
}

func renderPresentationPage(page []byte, v petPresentation) []byte {
	b, _ := json.Marshal(v)
	return []byte(strings.ReplaceAll(string(page), "{{PRESENTATION}}", html.EscapeString(string(b))))
}

func renderLangPage(page []byte, locale string) []byte {
	if strings.TrimSpace(locale) == "" {
		locale = storelocale.Locale()
	}
	return []byte(strings.Replace(string(page), `<html lang="zh-CN">`, `<html lang="`+storelocale.HTMLLang(locale)+`">`, 1))
}
