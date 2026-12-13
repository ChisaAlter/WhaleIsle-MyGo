package shortcuts

import (
	"errors"
	"sort"
	"strings"
	"testing"
)

func TestDesktopPhysicalGrammarPreservesExactModifiersAndPairs(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		for raw, want := range map[string]string{"Meta+Control+Shift+Alt+F24": "Control+Alt+Shift+Meta+F24", "Control+B & A": "Control+A & B", "F13": "F13", "Space": "Space", "Alt+F4": "Alt+F4"} {
			got, err := parseForPlatform(raw, platform)
			if err != nil || got.String() != want {
				t.Fatal(platform, raw, got, err)
			}
			binding := got.PhysicalBinding()
			restored := SharedDisplay(binding, map[string]string{"windows": "windows", "darwin": "macos"}[platform])
			round, err := parseForPlatform(restored, platform)
			if err != nil || binding.Code != round.PhysicalBinding().Code || binding.SecondCode != round.PhysicalBinding().SecondCode || physicalModifierSet(binding.Modifiers, platform) != physicalModifierSet(round.PhysicalBinding().Modifiers, platform) {
				t.Fatal("physical roundtrip lost modifiers or second code", raw, restored, err)
			}
		}
		for _, raw := range []string{"Control+A & A", "Control+A & B & C", "Alt+Alt+F9", "Control+Unknown"} {
			if _, err := parseForPlatform(raw, platform); err == nil {
				t.Fatal("invalid physical grammar accepted", platform, raw)
			}
		}
	}
	for _, raw := range []string{"F13", "Alt+F4", "Mod+A & B", "Mod+S"} {
		if _, err := parseForPlatform(raw, "linux"); err == nil {
			t.Fatal("legacy platform grammar broadened", raw)
		}
	}
}

func TestRecordedInlineSaveRetainsCandidateThroughReviewAndNarrowRetry(t *testing.T) {
	calls := []map[string]string{}
	stale := true
	e := NewEditor(nil, nil, func(p map[string]string) error {
		copy := map[string]string{}
		for k, v := range p {
			copy[k] = v
		}
		calls = append(calls, copy)
		if stale {
			return errors.New("stale revision")
		}
		return nil
	})
	e.UseShared(nil)
	*e.Draft("session.search") = "Mod+Alt+F11"
	e.BeginRecording("window.refresh")
	if e.RecordAndSave("Mod+Shift+F9") || e.Err == "" || e.Recording != "window.refresh" {
		t.Fatal("stale save lost recording state", e.Err)
	}
	if e.Active()["window.refresh"] != "Mod+F5" || *e.Draft("window.refresh") != "Mod+Shift+F9" {
		t.Fatal("failed write changed accepted binding or lost candidate")
	}
	e.SetReload(func() (map[string]string, error) {
		values := e.Active()
		values["window.refresh"] = "Mod+F8"
		return values, nil
	})
	if !e.Review() || len(calls) != 1 || *e.Draft("window.refresh") != "Mod+Shift+F9" {
		t.Fatal("review saved or discarded the candidate")
	}
	stale = false
	if !e.SaveRow("window.refresh", false) || len(calls) != 2 {
		t.Fatal("explicit retry failed", e.Err)
	}
	for _, patch := range calls {
		if len(patch) != 1 || patch["window.refresh"] != "Mod+Shift+F9" {
			t.Fatal("row save included another draft", patch)
		}
	}
	if e.Active()["session.search"] == "Mod+Alt+F11" || *e.Draft("session.search") != "Mod+Alt+F11" {
		t.Fatal("narrow save committed or erased unrelated draft")
	}
	e.SetDescribe(func(id, raw string) string { return "conflicts with product owner" })
	e.BeginRecording("window.refresh")
	if e.RecordAndSave("Mod+Shift+F10") || len(calls) != 2 || e.Err == "" {
		t.Fatal("cross-owner conflict reached persistence")
	}
	if *e.Draft("window.refresh") != "Mod+Shift+F9" {
		t.Fatalf("validation failure polluted draft: got %q, want %q", *e.Draft("window.refresh"), "Mod+Shift+F9")
	}
}

func TestRecordAndSaveValidationFailurePreservesDraftAndDirtyState(t *testing.T) {
	writes := 0
	e := NewEditor(nil, nil, func(map[string]string) error {
		writes++
		return nil
	})
	e.SetDescribe(func(id, raw string) string {
		if id == "settings.open" && raw == "Mod+F9" {
			return "conflicts with another command"
		}
		return ""
	})
	orig := *e.Draft("settings.open")
	e.BeginRecording("settings.open")
	if e.RecordAndSave("Mod+F9") {
		t.Fatal("conflicting chord unexpectedly saved")
	}
	if writes != 0 {
		t.Fatalf("conflicting chord reached persist: %d", writes)
	}
	if *e.Draft("settings.open") != orig {
		t.Fatalf("validation failure mutated draft: got %q, want %q", *e.Draft("settings.open"), orig)
	}
	if e.Err != "conflicts with another command" {
		t.Fatalf("validation error not preserved: %q", e.Err)
	}
	e.DiscardRow("settings.open")
	if e.Dirty() || e.Recording != "" || e.Err != "" {
		t.Fatalf("DiscardRow did not clean state: dirty=%v recording=%q err=%q", e.Dirty(), e.Recording, e.Err)
	}
}

func TestDiscardRowRollsBackOnlyTargetRow(t *testing.T) {
	e := NewEditor(map[string]string{"settings.open": "Mod+Alt+F12"}, nil, func(map[string]string) error {
		return errors.New("write failed")
	})
	e.UseShared(nil)
	*e.Draft("session.search") = "Mod+Alt+F11"

	e.BeginRecording("settings.open")
	e.ResetDraft("settings.open")
	if e.SaveRow("settings.open", true) {
		t.Fatal("expected persistence failure")
	}
	if !e.Dirty() || *e.Draft("settings.open") != e.Default("settings.open") {
		t.Fatal("failed reset did not retain draft")
	}

	// Discarding another row must not clear settings.open's recording or draft.
	e.DiscardRow("window.refresh")
	if e.Recording != "settings.open" || *e.Draft("settings.open") != e.Default("settings.open") {
		t.Fatalf("DiscardRow on unrelated row affected settings.open: recording=%q draft=%q", e.Recording, *e.Draft("settings.open"))
	}

	e.DiscardRow("settings.open")
	if *e.Draft("settings.open") != "Mod+Alt+F12" {
		t.Fatalf("DiscardRow did not restore active binding: got %q", *e.Draft("settings.open"))
	}
	if e.Recording != "" || e.Err != "" {
		t.Fatalf("DiscardRow left recording=%q err=%q", e.Recording, e.Err)
	}
	if e.resetDrafts["settings.open"] {
		t.Fatal("DiscardRow did not clear resetDrafts entry")
	}
	if *e.Draft("session.search") != "Mod+Alt+F11" {
		t.Fatalf("DiscardRow clobbered unrelated row draft: got %q", *e.Draft("session.search"))
	}

	// Once the unrelated row is also discarded, Editor.Dirty() is false.
	e.DiscardRow("session.search")
	if e.Dirty() {
		t.Fatal("Editor remained dirty after all modified rows were discarded")
	}
}

func TestSaveRowRetryRetainsResetSentinelAndRecordAndSaveClearsResetDraft(t *testing.T) {
	calls := []map[string]string{}
	failWrite := true
	e := NewEditor(map[string]string{"settings.open": "Mod+Alt+F12"}, nil, func(p map[string]string) error {
		cp := map[string]string{}
		for k, v := range p {
			cp[k] = v
		}
		calls = append(calls, cp)
		if failWrite {
			return errors.New("stale revision")
		}
		return nil
	})
	e.UseShared(nil)
	// Return a conflict for any non-reset validation to verify reset retry skips validation.
	e.SetDescribe(func(id, raw string) string {
		if id == "settings.open" && raw == e.Default("settings.open") {
			return "default conflicts if validated as custom"
		}
		return ""
	})

	e.BeginRecording("settings.open")
	e.ResetDraft("settings.open")
	if e.SaveRow("settings.open", true) {
		t.Fatal("expected initial reset write to fail")
	}
	if len(calls) != 1 || calls[0]["settings.open"] != "\x00reset" {
		t.Fatalf("initial reset patch mismatch: %v", calls)
	}

	// Retrying via SaveRow(id, false) must still send "\x00reset" and bypass describe.
	failWrite = false
	if !e.SaveRow("settings.open", false) {
		t.Fatalf("retry after failed reset failed: %q", e.Err)
	}
	if len(calls) != 2 || calls[1]["settings.open"] != "\x00reset" {
		t.Fatalf("retry reset patch mismatch: %v", calls)
	}
	if e.Dirty() || e.resetDrafts["settings.open"] {
		t.Fatal("successful retry left dirty or resetDrafts state")
	}

	// If a reset fails persistence and the user records a new chord instead,
	// RecordAndSave must clear resetDrafts so the new chord is sent, not "\x00reset".
	failWrite = true
	e.BeginRecording("settings.open")
	e.ResetDraft("settings.open")
	if e.SaveRow("settings.open", true) {
		t.Fatal("expected second reset write to fail")
	}
	failWrite = false
	if !e.RecordAndSave("Mod+Shift+F9") {
		t.Fatalf("recording new chord after failed reset failed: %q", e.Err)
	}
	last := calls[len(calls)-1]
	if last["settings.open"] != "Mod+Shift+F9" {
		t.Fatalf("new recording after failed reset sent %q instead of Mod+Shift+F9", last["settings.open"])
	}
}

// Primary is a platform alias; all other explicit modifiers retain their owner.
func physicalModifierSet(modifiers []string, platform string) string {
	out := append([]string(nil), modifiers...)
	for i, m := range out {
		if m == "primary" {
			out[i] = "control"
			if platform == "darwin" {
				out[i] = "meta"
			}
		}
	}
	sort.Strings(out)
	return strings.Join(out, "+")
}
