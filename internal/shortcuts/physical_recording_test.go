package shortcuts

import (
	"errors"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"whaleisle/internal/shortcutprefs"
)

func TestDesktopPhysicalGrammarPreservesExactModifiersAndPairs(t *testing.T) {
	displayPlatform := map[string]string{"windows": "windows", "darwin": "macos", "linux": "linux"}
	for _, platform := range []string{"windows", "darwin", "linux"} {
		for raw, want := range map[string]string{"Meta+Control+Shift+Alt+F24": "Control+Alt+Shift+Meta+F24", "Control+B & A": "Control+A & B", "F13": "F13", "Space": "Space", "Alt+F4": "Alt+F4"} {
			got, err := parseForPlatform(raw, platform)
			if err != nil || got.String() != want {
				t.Fatal(platform, raw, got, err)
			}
			binding := got.PhysicalBinding()
			restored := SharedDisplay(binding, displayPlatform[platform])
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

func TestRestoreDefaultConflictWithRealStoreRollsBackAndClassifiesError(t *testing.T) {
	platform := runtime.GOOS
	if platform == "darwin" {
		platform = "macos"
	}
	profile := "desktop:" + platform

	setup := func(t *testing.T) (*shortcutprefs.Store, *Editor, *int) {
		t.Helper()
		var data []byte
		prefs := shortcutprefs.New(
			profile,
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
		snap := prefs.SetDefinitions("native", SharedDefinitions(profile))
		if snap.Status != "ready" {
			t.Fatalf("store not ready: %+v", snap)
		}
		customA, err := SharedBinding("Mod+Alt+F12")
		if err != nil {
			t.Fatal(err)
		}
		defaultA, err := SharedBinding(SharedDefaults()["settings.open"])
		if err != nil {
			t.Fatal(err)
		}
		res := prefs.Apply("native", snap.Revision, []shortcutprefs.Edit{
			{Type: "set", ID: CanonicalID("settings.open"), Binding: customA},
			{Type: "set", ID: CanonicalID("session.new"), Binding: defaultA},
		})
		if res.Status != "saved" {
			t.Fatalf("setup apply failed: %+v", res)
		}
		rev := res.Snapshot.Revision
		persistCalls := 0
		values := SharedDefaults()
		values["settings.open"] = "Mod+Alt+F12"
		values["session.new"] = values["settings.open"]
		values["session.new"] = SharedDefaults()["settings.open"]
		e := NewEditor(values, nil, func(patch map[string]string) error {
			persistCalls++
			var edits []shortcutprefs.Edit
			for id, raw := range patch {
				if raw == "\x00reset" {
					edits = append(edits, shortcutprefs.Edit{Type: "reset", ID: CanonicalID(id)})
					continue
				}
				b, err := SharedBinding(raw)
				if err != nil {
					return err
				}
				edits = append(edits, shortcutprefs.Edit{Type: "set", ID: CanonicalID(id), Binding: b})
			}
			applyRes := prefs.Apply("native", rev, edits)
			if applyRes.Status == "conflict" {
				return &ConflictError{
					Issue:     applyRes.Issue,
					Conflicts: append([]string(nil), applyRes.Conflicts...),
					Message:   "conflict:" + strings.Join(applyRes.Conflicts, ","),
				}
			}
			if applyRes.Status != "saved" {
				return errors.New(applyRes.Status)
			}
			rev = applyRes.Snapshot.Revision
			return nil
		})
		e.UseShared(nil)
		return prefs, e, &persistCalls
	}

	t.Run("precheck-via-describe-reset", func(t *testing.T) {
		prefs, e, persistCalls := setup(t)
		e.SetDescribeReset(func(id string) string {
			issue, conflicts := prefs.DescribeReset("native", CanonicalID(id))
			if issue != "" {
				return issue
			}
			if len(conflicts) > 0 {
				return "conflict:" + strings.Join(conflicts, ",")
			}
			return ""
		})

		e.ResetDraft("settings.open")
		if e.SaveRow("settings.open", true) {
			t.Fatal("conflicting reset unexpectedly saved")
		}
		if *persistCalls != 0 {
			t.Fatalf("pre-check should prevent persist call, got %d", *persistCalls)
		}
		if !e.IsConflictError() || e.IsPersistenceError() {
			t.Fatalf("wrong error classification: kind=%v err=%q", e.ErrorKind(), e.Err)
		}
		if strings.HasPrefix(e.Err, "Save failed; draft retained:") {
			t.Fatalf("conflict error wrapped with persistence prefix: %q", e.Err)
		}
		if *e.Draft("settings.open") != "Mod+Alt+F12" {
			t.Fatalf("draft not rolled back: got %q, want Mod+Alt+F12", *e.Draft("settings.open"))
		}
		if e.resetDrafts["settings.open"] {
			t.Fatal("resetDrafts entry not cleared after conflict")
		}
		if e.Dirty() {
			t.Fatal("editor remained dirty after reset conflict rollback")
		}
		if issues := e.Issues(); len(issues) != 0 {
			t.Fatalf("stale issues remained after rollback: %v", issues)
		}
	})

	t.Run("concurrent-conflict-returned-by-persist", func(t *testing.T) {
		_, e, persistCalls := setup(t)
		// Deliberately do not set describeReset to simulate a concurrent conflict at Apply time.
		e.ResetDraft("settings.open")
		if e.SaveRow("settings.open", true) {
			t.Fatal("conflicting reset unexpectedly saved")
		}
		if *persistCalls != 1 {
			t.Fatalf("expected 1 persist call, got %d", *persistCalls)
		}
		if !e.IsConflictError() || e.IsPersistenceError() {
			t.Fatalf("wrong error classification: kind=%v err=%q", e.ErrorKind(), e.Err)
		}
		var ce *ConflictError
		if !errors.As(e.LastError(), &ce) || !reflect.DeepEqual(ce.Conflicts, []string{CanonicalID("session.new")}) {
			t.Fatalf("typed ConflictError not preserved: err=%v", e.LastError())
		}
		if strings.HasPrefix(e.Err, "Save failed; draft retained:") {
			t.Fatalf("conflict error wrapped with persistence prefix: %q", e.Err)
		}
		if *e.Draft("settings.open") != "Mod+Alt+F12" {
			t.Fatalf("draft not rolled back: got %q, want Mod+Alt+F12", *e.Draft("settings.open"))
		}
		if e.resetDrafts["settings.open"] {
			t.Fatal("resetDrafts entry not cleared after persist conflict")
		}
		if e.Dirty() {
			t.Fatal("editor remained dirty after persist conflict rollback")
		}
	})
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
