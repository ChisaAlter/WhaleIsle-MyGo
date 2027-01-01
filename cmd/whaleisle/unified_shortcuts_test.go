package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"whaleisle/internal/config"
	"whaleisle/internal/shortcutprefs"
	"whaleisle/internal/shortcuts"
	"whaleisle/internal/ui/i18n"
)

func TestUnifiedShortcutNativeProductPersistence(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = cfg.SavePageShortcuts(map[string]string{"session.search": "Mod+Alt+F11"}); err != nil {
		t.Fatal(err)
	}
	s := &mainState{cfgStore: cfg}
	prefs := s.pageShortcutPreferences()
	snap := prefs.Get()
	if snap.Status != "ready" {
		t.Fatalf("init %#v", snap)
	}
	if s.pageShortcutBindings()["session.search"] != "Mod+Alt+F11" {
		t.Fatal("legacy override not consumed")
	}
	// Product catalog and native catalog share the same command ID/default.
	profile := "desktop:" + shortcutPlatform()
	snap = prefs.SetDefinitions("product", []shortcutprefs.Definition{{ID: "session.search", Defaults: map[string]shortcutprefs.Binding{profile: {Code: "KeyK", Modifiers: []string{"primary"}}}}})
	e := s.pageShortcutEditor()
	*e.Draft("session.search") = "Mod+Alt+F12"
	product := prefs.Apply("product", snap.Revision, []shortcutprefs.Edit{{Type: "set", ID: "session.search", Binding: &shortcutprefs.Binding{Code: "KeyJ", Modifiers: []string{"primary", "alt"}}}})
	if product.Status != "saved" {
		t.Fatalf("product %#v", product)
	}
	if e.Save() {
		t.Fatal("native stale draft overwrote product")
	}
	e.Discard()
	e = s.pageShortcutEditor()
	if *e.Draft("session.search") != "Mod+Alt+J" {
		t.Fatalf("product edit not consumed %s", *e.Draft("session.search"))
	}
	*e.Draft("session.search") = "Mod+Alt+F12"
	if !e.Save() {
		t.Fatal(e.Err)
	}
	if got := prefs.Effective("product")[0].Binding; got.Code != "F12" {
		t.Fatalf("native edit not visible to product %#v", got)
	}
	// A normal settings update preserves the authoritative raw shortcut document.
	before, _ := cfg.ShortcutDocument()
	if err = cfg.Update(func(c *config.Config) { c.Theme = "deepseek" }); err != nil {
		t.Fatal(err)
	}
	after, _ := cfg.ShortcutDocument()
	if string(before) != string(after) {
		t.Fatal("ordinary config update clobbered preferences")
	}
	e.ResetDraft("session.search")
	if !e.Save() {
		t.Fatal(e.Err)
	}
	raw, _ := cfg.ShortcutDocument()
	var doc shortcutprefs.Document
	if json.Unmarshal(raw, &doc) != nil {
		t.Fatal("document")
	}
	if _, ok := doc.Profiles[profile][shortcuts.CanonicalID("session.search")]; ok {
		t.Fatal("reset stored default override")
	}
	// A fresh mainState must not resurrect the preserved legacy migration source.
	fresh := (&mainState{cfgStore: cfg}).pageShortcutPreferences()
	if _, ok := fresh.Get().Document.Profiles[profile]["session.search"]; ok {
		t.Fatal("legacy override resurrected")
	}
}

func TestDesktopShortcutCustomChordsResolveAndResetAll(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &mainState{cfgStore: cfg}
	e := s.pageShortcutEditor()

	custom := map[string]string{
		"settings.open":          "Alt+K",
		"window.refresh":         "Control+Shift+S",
		"session.rename":         "Control+M",
		"tools.toggle.alternate": "Control+U & Y",
	}
	for id, chord := range custom {
		*e.Draft(id) = chord
	}
	if !e.Save() {
		t.Fatalf("Save custom desktop chords failed: %s", e.Err)
	}

	resolved := s.pageShortcutChords()
	for id := range custom {
		if _, ok := resolved[id]; !ok {
			t.Fatalf("pageShortcutChords silently dropped %s (%q)", id, custom[id])
		}
	}

	e.RequestReset()
	if !e.ConfirmReset() {
		t.Fatalf("ConfirmReset failed: %s", e.Err)
	}
	profile := "desktop:" + shortcutPlatform()
	raw, err := cfg.ShortcutDocument()
	if err != nil {
		t.Fatal(err)
	}
	var doc shortcutprefs.Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for id := range custom {
		if _, ok := doc.Profiles[profile][shortcuts.CanonicalID(id)]; ok {
			t.Fatalf("ConfirmReset did not reset %s (%q)", id, custom[id])
		}
	}
}

func TestMacOSTerminalFindBindingNotClearedAndBatchResetSaves(t *testing.T) {
	var data []byte
	prefs := shortcutprefs.New(
		"desktop:macos",
		func() ([]byte, error) {
			if data == nil {
				return nil, nil
			}
			return append([]byte(nil), data...), nil
		},
		func(v []byte) error {
			data = append([]byte(nil), v...)
			return nil
		},
	)
	snap := prefs.SetDefinitions("native", shortcuts.SharedDefinitions("desktop:macos"))
	if snap.Status != "ready" || snap.Error != nil {
		t.Fatalf("SetDefinitions(desktop:macos) failed: %+v", snap)
	}
	values := shortcutBindingValues(prefs, snap)
	if values["terminal.find"] == "" {
		t.Fatal("desktop:macos terminal.find was silently cleared by shortcutBindingValues")
	}

	// Verify batch reset (mirroring UseShared reset callback) succeeds on desktop:macos.
	setRes := prefs.Apply("native", snap.Revision, []shortcutprefs.Edit{
		{Type: "set", ID: shortcuts.CanonicalID("terminal.find"), Binding: &shortcutprefs.Binding{Code: "KeyU", Modifiers: []string{"primary", "alt"}}},
	})
	if setRes.Status != "saved" {
		t.Fatalf("set override failed: %+v", setRes)
	}
	var edits []shortcutprefs.Edit
	for _, row := range prefs.Effective("native") {
		edits = append(edits, shortcutprefs.Edit{Type: "reset", ID: row.ID})
	}
	resetRes := prefs.Apply("native", setRes.Snapshot.Revision, edits)
	if resetRes.Status != "saved" {
		t.Fatalf("batch reset on desktop:macos failed: %+v", resetRes)
	}
}

func TestRestoreDefaultConflictFormatsLocalizedErrorAndRollsBackWithRealStore(t *testing.T) {
	for _, tc := range []struct {
		locale   string
		wantName string
	}{
		{locale: i18n.LocaleZH, wantName: "新建对话"},
		{locale: i18n.LocaleEN, wantName: "New conversation"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			prev := i18n.Locale()
			i18n.SetLocale(tc.locale)
			t.Cleanup(func() { i18n.SetLocale(prev) })

			cfg, err := config.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			s := &mainState{cfgStore: cfg}
			e := s.pageShortcutEditor()

			defaultSettings := e.Default("settings.open")
			*e.Draft("settings.open") = "Mod+Alt+F12"
			if !e.SaveRow("settings.open", false) {
				t.Fatalf("customize settings.open failed: %s", e.Err)
			}
			*e.Draft("session.new") = defaultSettings
			if !e.SaveRow("session.new", false) {
				t.Fatalf("bind session.new to settings.open default failed: %s", e.Err)
			}

			e.ResetDraft("settings.open")
			if e.SaveRow("settings.open", true) {
				t.Fatal("conflicting restore-default unexpectedly succeeded")
			}
			if !e.IsConflictError() || e.IsPersistenceError() {
				t.Fatalf("wrong error classification: kind=%v err=%q", e.ErrorKind(), e.Err)
			}
			if !strings.Contains(e.Err, tc.wantName) {
				t.Fatalf("conflict error missing localized command name %q: %q", tc.wantName, e.Err)
			}
			if strings.Contains(strings.ToLower(e.Err), "save failed; draft retained") || strings.Contains(e.Err, "conflict;") {
				t.Fatalf("conflict error leaked persistence wrapper or raw status: %q", e.Err)
			}
			if *e.Draft("settings.open") != "Mod+Alt+F12" {
				t.Fatalf("draft not rolled back: got %q, want Mod+Alt+F12", *e.Draft("settings.open"))
			}
			if e.Dirty() {
				t.Fatal("editor remained dirty after restore-default conflict")
			}
		})
	}
}

func TestRestoreAllDefaultsConflictReturnsTypedConflictAndPreservesSnapshot(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &mainState{cfgStore: cfg}
	e := s.pageShortcutEditor()

	// Move settings.open away from its default so we can install a cross-owner fixed reservation on Mod+,.
	*e.Draft("settings.open") = "Mod+Alt+F12"
	if !e.SaveRow("settings.open", false) {
		t.Fatalf("customize settings.open failed: %s", e.Err)
	}

	prefs := s.pageShortcutPreferences()
	snap := prefs.SetDefinitions("product", []shortcutprefs.Definition{
		{
			ID:       "product.fixed.comma",
			Defaults: map[string]shortcutprefs.Binding{},
			Fixed:    []shortcutprefs.Binding{{Code: "Comma", Modifiers: []string{"primary"}}},
		},
	})
	if snap.Status != "ready" {
		t.Fatalf("register product fixed reservation failed: %+v", snap)
	}
	// Reconcile editor revision so ConfirmReset hits conflict rather than stale.
	e = s.pageShortcutEditor()

	e.RequestReset()
	if e.ConfirmReset() {
		t.Fatal("ConfirmReset unexpectedly succeeded despite cross-owner fixed conflict")
	}
	if !e.IsConflictError() || e.IsPersistenceError() {
		t.Fatalf("ConfirmReset misclassified conflict: kind=%v err=%q", e.ErrorKind(), e.Err)
	}
	var ce *shortcuts.ConflictError
	if !errors.As(e.LastError(), &ce) || len(ce.Conflicts) == 0 {
		t.Fatalf("ConfirmReset lost typed ConflictError: %v", e.LastError())
	}
	if strings.Contains(e.Err, "conflict") {
		t.Fatalf("ConfirmReset leaked raw status string: %q", e.Err)
	}
	if got := s.pageShortcutBindings()["settings.open"]; got != "Mod+Alt+F12" {
		t.Fatalf("accepted snapshot mutated after failed reset-all: got %q, want Mod+Alt+F12", got)
	}
}

func TestShortcutApplyErrorClassifiesConflictVsPersistence(t *testing.T) {
	conflictErr := shortcutApplyError(shortcutprefs.Result{
		Status:    "conflict",
		Conflicts: []string{"session.new"},
	})
	var ce *shortcuts.ConflictError
	if !errors.As(conflictErr, &ce) {
		t.Fatalf("expected typed ConflictError, got %T (%v)", conflictErr, conflictErr)
	}
	if len(ce.Conflicts) != 1 || ce.Conflicts[0] != "session.new" {
		t.Fatalf("Conflicts not preserved: %+v", ce)
	}

	for _, status := range []string{"stale", "write-failed", "unreadable", "not-ready"} {
		err := shortcutApplyError(shortcutprefs.Result{Status: status})
		if err == nil {
			t.Fatalf("status %q returned nil error", status)
		}
		if shortcuts.IsConflictError(err) {
			t.Fatalf("persistence status %q misclassified as ConflictError", status)
		}
		if strings.Contains(err.Error(), status) {
			t.Fatalf("persistence status %q leaked raw status code in %q", status, err.Error())
		}
	}
}
