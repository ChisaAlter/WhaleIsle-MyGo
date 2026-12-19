package importer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"whaleisle/internal/config"
)

// firstRunFixture builds a legacy profile with the three artifacts the
// migration treats differently: config.json published as bytes, credentials
// through the credentials package, and dsh-home through the import catalog.
func firstRunFixture(t *testing.T) (source, dest string) {
	t.Helper()
	root := t.TempDir()
	source = filepath.Join(root, "Deepseek-Harness-Desktop")
	dest = filepath.Join(root, "WhaleIsle-MyGo", "data")
	for _, dir := range []string{source, filepath.Join(source, "dsh-home")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFileAll(t, filepath.Join(source, config.FileName), `{"locale":"zh","workspace":"C:\\work"}`)
	writeFileAll(t, filepath.Join(source, "credentials.json"), `{"apiKey":"fixture-key","baseUrl":"https://fixture.invalid"}`)
	sessionDir := filepath.Join(source, "dsh-home", "sessions", "fixture-cwd", "fixture-session")
	writeFileAll(t, filepath.Join(sessionDir, "session.jsonl"), `{"type":"session","title":"Fixture session"}`+"\n")
	writeFileAll(t, filepath.Join(source, "dsh-home", "settings.yaml"), "ui-theme:\n  mode: dark\n")
	return source, dest
}

func writeFileAll(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, body)
}

func TestDetectFirstRunOffersOnlyForAnEmptyDestination(t *testing.T) {
	source, dest := firstRunFixture(t)

	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("an empty destination next to a populated legacy profile was not offered")
	}
	if plan.Source != filepath.Clean(source) || plan.Dest != filepath.Clean(dest) {
		t.Fatalf("plan paths: %q -> %q", plan.Source, plan.Dest)
	}

	if _, offered := DetectFirstRun(source, source); offered {
		t.Fatal("the legacy directory was offered as its own destination")
	}
	if _, offered := DetectFirstRun(dest, filepath.Join(t.TempDir(), "absent")); offered {
		t.Fatal("a missing legacy directory was offered")
	}

	// Once MyGo has written its own profile the offer is over.
	if err := os.MkdirAll(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dest, config.FileName), `{}`)
	if _, offered := DetectFirstRun(dest, source); offered {
		t.Fatal("a populated destination was offered the legacy import again")
	}
}

func TestDetectFirstRunHonoursSkipAndDone(t *testing.T) {
	source, dest := firstRunFixture(t)
	if err := SkipFirstRun(dest); err != nil {
		t.Fatalf("SkipFirstRun: %v", err)
	}
	if got := FirstRunStatus(dest); got != FirstRunSkipped {
		t.Fatalf("status = %q, want %q", got, FirstRunSkipped)
	}
	if _, offered := DetectFirstRun(dest, source); offered {
		t.Fatal("a skipped offer came back on the next launch")
	}
	// A skipped marker is not one of the artifacts that make a profile used.
	if !isEmptyProfile(dest) {
		t.Fatal("the skip marker made the destination count as populated")
	}
}

func TestPartialImportIsOfferedAgain(t *testing.T) {
	source, dest := firstRunFixture(t)
	if err := os.MkdirAll(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	// A run that stopped after copying the profile: the destination is no
	// longer empty, and the marker says the migration is unfinished.
	writeFile(t, filepath.Join(dest, config.FileName), `{}`)
	if err := writeFirstRunMarker(dest, firstRunMarker{Status: FirstRunPartial}); err != nil {
		t.Fatal(err)
	}
	if got := FirstRunStatus(dest); got != FirstRunPartial {
		t.Fatalf("status = %q, want %q", got, FirstRunPartial)
	}
	if _, offered := DetectFirstRun(dest, source); !offered {
		t.Fatal("a partial import was not offered again")
	}
	// A finished or skipped one never comes back.
	for _, status := range []string{FirstRunDone, FirstRunSkipped} {
		if err := writeFirstRunMarker(dest, firstRunMarker{Status: status}); err != nil {
			t.Fatal(err)
		}
		if _, offered := DetectFirstRun(dest, source); offered {
			t.Fatalf("%s import was offered again", status)
		}
	}
}

func TestRunFirstRunCopiesWithoutTouchingTheSource(t *testing.T) {
	source, dest := firstRunFixture(t)
	originalConfig, err := os.ReadFile(filepath.Join(source, config.FileName))
	if err != nil {
		t.Fatal(err)
	}
	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("offer missing")
	}
	result, err := RunFirstRun(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunFirstRun: %v (%+v)", err, result.Journal)
	}
	copiedConfig, err := os.ReadFile(filepath.Join(dest, config.FileName))
	if err != nil {
		t.Fatalf("config.json not imported: %v", err)
	}
	if string(copiedConfig) != string(originalConfig) {
		t.Fatalf("config.json changed in transit: %q", copiedConfig)
	}
	if _, err := os.Stat(filepath.Join(dest, "dsh-home", "sessions", "fixture-cwd", "fixture-session", "session.jsonl")); err != nil {
		t.Fatalf("session not imported: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "dsh-home", "settings.yaml")); err != nil {
		t.Fatalf("settings not imported: %v", err)
	}
	// Credentials go through the credentials package: a platform that
	// refuses the write reports it instead of failing the migration.
	_, credErr := os.Stat(filepath.Join(dest, "credentials.json"))
	journal := strings.Join(result.Journal, "\n")
	if credErr != nil && !strings.Contains(journal, "credentials.json: skipped") {
		t.Fatalf("credentials were neither written nor reported: %v\n%s", credErr, journal)
	}
	if got := FirstRunStatus(dest); got != FirstRunDone {
		t.Fatalf("marker = %q, want done", got)
	}
	// The legacy profile is untouched: copy, never move.
	for _, name := range []string{config.FileName, "credentials.json"} {
		if _, err := os.Stat(filepath.Join(source, name)); err != nil {
			t.Fatalf("source %s disappeared: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(source, "dsh-home", "sessions", "fixture-cwd", "fixture-session")); err != nil {
		t.Fatalf("source session disappeared: %v", err)
	}
}

func TestRunFirstRunIsReentrant(t *testing.T) {
	source, dest := firstRunFixture(t)
	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("offer missing")
	}
	if _, err := RunFirstRun(context.Background(), plan); err != nil {
		t.Fatalf("first run: %v", err)
	}
	// A second run over the same plan keeps what exists and reports it as
	// skipped rather than replacing or duplicating anything.
	second, err := RunFirstRun(context.Background(), plan)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if second.Copied != 0 || second.Skipped == 0 {
		t.Fatalf("second run copied %d, skipped %d", second.Copied, second.Skipped)
	}
	if _, err := os.Stat(filepath.Join(dest, "first-run-import.json.tmp")); !os.IsNotExist(err) {
		t.Fatalf("a temporary marker file was left behind: %v", err)
	}
}

func TestRunFirstRunRejectsRecursiveRoots(t *testing.T) {
	source, dest := firstRunFixture(t)
	// A destination inside the source would copy the source into itself.
	plan := FirstRunPlan{Source: source, Dest: filepath.Join(source, "nested", "data")}
	if _, err := RunFirstRun(context.Background(), plan); err == nil {
		t.Fatal("accepted a destination inside the source")
	}
	if _, err := os.Stat(plan.Dest); !os.IsNotExist(err) {
		t.Fatalf("refused plan still created %q", plan.Dest)
	}
	if dest == "" {
		t.Fatal("fixture destination missing")
	}
}

func TestFirstRunMarkerTreatsIncompleteRunsAsPartial(t *testing.T) {
	cases := []struct {
		name   string
		result FirstRunResult
		err    error
		want   string
	}{
		{"clean run", FirstRunResult{Copied: 3}, nil, FirstRunDone},
		{"profile file failed", FirstRunResult{Copied: 2, Failed: 1}, nil, FirstRunPartial},
		{"stopped run", FirstRunResult{Copied: 1}, context.Canceled, FirstRunPartial},
	}
	for _, tc := range cases {
		marker := firstRunMarkerFor(tc.result, tc.err)
		if marker.Status != tc.want {
			t.Fatalf("%s: status = %q, want %q", tc.name, marker.Status, tc.want)
		}
		if marker.Copied != tc.result.Copied || marker.Failed != tc.result.Failed {
			t.Fatalf("%s: counts = %+v for %+v", tc.name, marker, tc.result)
		}
	}
}

func TestRunFirstRunWritesPartialWhenItStops(t *testing.T) {
	source, dest := firstRunFixture(t)
	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("offer missing")
	}
	// The copy stops part way: a file holds the directory the session needs.
	// Recording that as partial is what makes the next launch finish the copy
	// instead of treating the destination as a profile the user chose.
	blocked := filepath.Join(dest, "dsh-home", "sessions", "fixture-cwd")
	if err := os.MkdirAll(filepath.Dir(blocked), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, blocked, "in the way")

	if result, err := RunFirstRun(context.Background(), plan); err == nil {
		t.Fatalf("an import whose session could not be published reported success: %+v", result)
	}
	if got := FirstRunStatus(dest); got != FirstRunPartial {
		t.Fatalf("marker = %q, want %q", got, FirstRunPartial)
	}
	if _, offered := DetectFirstRun(dest, source); !offered {
		t.Fatal("a stopped import was not offered again")
	}
}

// Planning a copy must not read a session log: the offer is drawn from the
// profile's shape, and the catalog that decides what to copy belongs to the
// run. Reading a log used to mean one decoder process per session, which put a
// whole profile's worth of spawns inside the frame that offered the copy.
func TestFirstRunPlanningReadsNoSessionLog(t *testing.T) {
	source, dest := firstRunFixture(t)
	frame := func(s string) []byte {
		n := len(s)
		h := uint32(n<<3 | 1)
		return append([]byte{0x28, 0xb5, 0x2f, 0xfd, 0x20, byte(n), byte(h), byte(h >> 8), byte(h >> 16)}, []byte(s)...)
	}
	writeFileAll(t, filepath.Join(source, "dsh-home", "sessions", "packed-cwd", "packed-session", "session.v4.jsonl.zstd"),
		string(frame(`{"type":"session","title":"Packed","cwd":"/packed"}`+"\n")))

	var decoders atomic.Int32
	previous := readCompressedSessionMeta
	readCompressedSessionMeta = func(context.Context, []string) map[string]sessionMeta {
		decoders.Add(1)
		return nil
	}
	t.Cleanup(func() { readCompressedSessionMeta = previous })

	plan, offered := FirstRunOffer(dest, source)
	if !offered {
		t.Fatal("the legacy profile was not offered as an import source")
	}
	if _, offered := DetectFirstRun(dest, source); !offered {
		t.Fatal("the first-run offer was not planned")
	}
	if got := decoders.Load(); got != 0 {
		t.Fatalf("planning a copy opened %d session decoders on the caller", got)
	}

	if _, err := RunFirstRun(context.Background(), plan); err != nil {
		t.Fatalf("RunFirstRun: %v", err)
	}
	if got := decoders.Load(); got != 1 {
		t.Fatalf("the copy opened %d session decoders, want one for the whole profile", got)
	}
	if _, err := os.Stat(filepath.Join(dest, "dsh-home", "sessions", "packed-cwd", "packed-session")); err != nil {
		t.Fatalf("the packed session was not copied: %v", err)
	}
}

// TestDismissedOfferIsItsOwnOutcome covers AYA-28: closing the first-run
// dialog used to be recorded as a skip, so a dismissal was indistinguishable
// from a decision. It is recorded on its own, the first-run dialog does not
// come back, and Settings still offers the import.
func TestDismissedOfferIsItsOwnOutcome(t *testing.T) {
	source, dest := firstRunFixture(t)
	if err := DismissFirstRun(dest); err != nil {
		t.Fatalf("DismissFirstRun: %v", err)
	}
	if got := FirstRunStatus(dest); got != FirstRunDismissed {
		t.Fatalf("status = %q, want %q", got, FirstRunDismissed)
	}
	if _, offered := DetectFirstRun(dest, source); offered {
		t.Fatal("a dismissed offer came back on the next launch")
	}
	if _, offered := FirstRunOffer(dest, source); !offered {
		t.Fatal("Settings lost the import offer after a dismissal")
	}
	// The marker is not one of the artifacts that make a profile used.
	if !isEmptyProfile(dest) {
		t.Fatal("the dismissal marker made the destination count as populated")
	}
}

// TestSettingsOfferHonoursTheRecordedOutcome is the AYA-28 follow-up: the
// marker was written by the first-run dialog and read by nobody in Settings, so
// a profile that had answered 导入 was still offered the import. The record now
// decides both places: the launch prompt for every answer, and the Settings
// action for a completed one.
func TestSettingsOfferHonoursTheRecordedOutcome(t *testing.T) {
	source, dest := firstRunFixture(t)
	if _, offered := FirstRunOffer(dest, source); !offered {
		t.Fatal("an unanswered profile was not offered the import")
	}
	for _, answer := range []struct {
		name string
		run  func(string) error
	}{
		{"skipped", SkipFirstRun},
		{"dismissed", DismissFirstRun},
	} {
		if err := answer.run(dest); err != nil {
			t.Fatalf("%s: %v", answer.name, err)
		}
		if _, offered := DetectFirstRun(dest, source); offered {
			t.Fatalf("a %s offer came back on the next launch", answer.name)
		}
		if _, offered := FirstRunOffer(dest, source); !offered {
			t.Fatalf("Settings lost the import after a %s answer", answer.name)
		}
	}
	if err := writeFirstRunMarker(dest, firstRunMarker{Status: FirstRunPartial}); err != nil {
		t.Fatal(err)
	}
	if _, offered := FirstRunOffer(dest, source); !offered {
		t.Fatal("Settings stopped offering an import that stopped halfway")
	}
	if err := writeFirstRunMarker(dest, firstRunMarker{Status: FirstRunDone}); err != nil {
		t.Fatal(err)
	}
	if _, offered := FirstRunOffer(dest, source); offered {
		t.Fatal("Settings offered the import again after it completed")
	}
}

// TestRecordedMarkerBytesDecideBothOffers feeds the read side the exact marker
// documents the earlier launches recorded, so the decision this change adds is
// proven against real files rather than a constructed status string.
func TestRecordedMarkerBytesDecideBothOffers(t *testing.T) {
	source, dest := firstRunFixture(t)
	for _, recorded := range []struct {
		status          string
		body            string
		prompt, setting bool
	}{
		{"done", `{
  "status": "done",
  "at": "2026-11-19T03:40:39Z",
  "copied": 6,
  "skipped": 0,
  "failed": 0
}
`, false, false},
		{"skipped", `{
  "status": "skipped",
  "at": "2026-11-19T03:40:59Z",
  "copied": 0,
  "skipped": 0,
  "failed": 0
}
`, false, true},
		{"dismissed", `{
  "status": "dismissed",
  "at": "2026-11-19T03:36:50Z",
  "copied": 0,
  "skipped": 0,
  "failed": 0
}
`, false, true},
		{"partial", `{
  "status": "partial",
  "at": "2026-11-19T03:41:00Z",
  "copied": 2,
  "skipped": 0,
  "failed": 1
}
`, true, true},
	} {
		if err := os.MkdirAll(dest, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(FirstRunMarkerPath(dest), []byte(recorded.body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, offered := DetectFirstRun(dest, source); offered != recorded.prompt {
			t.Fatalf("%s marker: launch offer = %v, want %v", recorded.status, offered, recorded.prompt)
		}
		if _, offered := FirstRunOffer(dest, source); offered != recorded.setting {
			t.Fatalf("%s marker: settings offer = %v, want %v", recorded.status, offered, recorded.setting)
		}
	}
}

func TestPublishCreateOnlyNeverReplacesAnExistingDestination(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "config.json")
	original := []byte("concurrent creator bytes")
	if err := os.WriteFile(dst, original, 0o600); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, ".config.json.1.tmp")
	if err := os.WriteFile(tmp, []byte("importer bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := publishCreateOnly(tmp, dst)
	if err != nil {
		t.Fatalf("publishCreateOnly: %v", err)
	}
	if created {
		t.Fatal("publishCreateOnly reported creation over an existing file")
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Fatalf("destination bytes replaced: %q", got)
	}
}

func TestCopyFileCreateOnlyPublishesAndReportsCreation(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.json")
	if err := os.WriteFile(src, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "config.json")
	created, err := copyFileCreateOnly(src, dst)
	if err != nil {
		t.Fatalf("copyFileCreateOnly: %v", err)
	}
	if !created {
		t.Fatal("copyFileCreateOnly did not report creation on a fresh destination")
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"a":1}` {
		t.Fatalf("copied bytes differ: %q", got)
	}
	// A second copy onto the same destination neither replaces nor errors.
	created, err = copyFileCreateOnly(src, dst)
	if err != nil {
		t.Fatalf("copyFileCreateOnly over existing: %v", err)
	}
	if created {
		t.Fatal("copyFileCreateOnly reported creation over an existing file")
	}
}

func TestRunFirstRunTracksOmittedPluginsAndPersistsHandoff(t *testing.T) {
	source, dest := firstRunFixture(t)
	pluginFixture(t, filepath.Join(source, "dsh-home"), `{
		"dependencies": {
			"fixture-git": "github:fixture/plugin#v1",
			"@fixture/npm": "^1.2.3",
			"@deepseek-ai/dsh-base": "1.0.0",
			"dshmarket": "1.0.0",
			"fixture-local": "file:../local",
			"fixture-tag": "latest"
		}
	}`)

	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("expected first-run offer")
	}
	result, err := RunFirstRun(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunFirstRun: %v", err)
	}
	if result.OmittedReinstallablePlugins != 2 || result.OmittedManualPlugins != 4 {
		t.Fatalf("omitted plugins = (%d reinstallable, %d manual), want (2, 4)",
			result.OmittedReinstallablePlugins, result.OmittedManualPlugins)
	}
	journal := strings.Join(result.Journal, "\n")
	for _, want := range []string{"fixture-git", "@fixture/npm", "@deepseek-ai/dsh-base", "dshmarket", "fixture-local", "fixture-tag"} {
		if !strings.Contains(journal, want) {
			t.Fatalf("journal missing omitted plugin %q:\n%s", want, journal)
		}
	}
	if got := FirstRunStatus(dest); got != FirstRunDone {
		t.Fatalf("FirstRunStatus = %q, want %q", got, FirstRunDone)
	}
	handoff, ok := ReadPendingPluginHandoff(dest)
	if !ok {
		t.Fatal("expected persisted PendingPluginHandoff")
	}
	wantDshHome := filepath.Clean(filepath.Join(source, "dsh-home"))
	if filepath.Clean(handoff.SourceDshHome) != wantDshHome || handoff.Reinstallable != 2 || handoff.Manual != 4 {
		t.Fatalf("handoff = %+v, want SourceDshHome=%q Reinstallable=2 Manual=4", handoff, wantDshHome)
	}

	// Clearing for an unrelated source leaves the handoff intact.
	if err := ClearPendingPluginHandoffForSource(dest, filepath.Join(t.TempDir(), "other-dsh")); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadPendingPluginHandoff(dest); !ok {
		t.Fatal("clearing unrelated source removed the pending handoff")
	}

	// Clearing for the matching source removes the handoff while keeping FirstRunDone.
	if err := ClearPendingPluginHandoffForSource(dest, wantDshHome); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadPendingPluginHandoff(dest); ok {
		t.Fatal("pending handoff remained after clearing matching source")
	}
	if got := FirstRunStatus(dest); got != FirstRunDone {
		t.Fatalf("FirstRunStatus after clear = %q, want %q", got, FirstRunDone)
	}
}

func TestRunFirstRunWithNoPluginsWritesNoHandoff(t *testing.T) {
	source, dest := firstRunFixture(t)
	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("expected first-run offer")
	}
	result, err := RunFirstRun(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunFirstRun: %v", err)
	}
	if result.OmittedPlugins() != 0 {
		t.Fatalf("unexpected omitted plugins: %+v", result)
	}
	if handoff, ok := ReadPendingPluginHandoff(dest); ok {
		t.Fatalf("unexpected pending plugin handoff when source has no plugins: %+v", handoff)
	}
}

func TestRunFirstRunTreatsMissingCredentialRefAsSkipped(t *testing.T) {
	source, dest := firstRunFixture(t)
	writeFileAll(t, filepath.Join(source, "dsh-home", "settings.yaml"), "llm-deepseek:\n  model: deepseek-chat\n")

	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("offer missing")
	}
	result, err := RunFirstRun(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunFirstRun: %v (%+v)", err, result.Journal)
	}
	if result.Failed != 0 {
		t.Fatalf("result.Failed = %d, want 0 (journal: %v)", result.Failed, result.Journal)
	}
	if result.Skipped == 0 {
		t.Fatalf("result.Skipped = 0, want missing DEEPSEEK_API_KEY counted as skipped")
	}
	journal := strings.Join(result.Journal, "\n")
	if !strings.Contains(journal, "DEEPSEEK_API_KEY") || !strings.Contains(journal, "source-ref-missing") {
		t.Fatalf("journal did not record missing credential ref:\n%s", journal)
	}
	if _, err := os.Stat(filepath.Join(dest, "dsh-home", "settings.yaml")); err != nil {
		t.Fatalf("settings.yaml not imported: %v", err)
	}
	if got := FirstRunStatus(dest); got != FirstRunDone {
		t.Fatalf("marker = %q, want %q", got, FirstRunDone)
	}
	if _, offered := DetectFirstRun(dest, source); offered {
		t.Fatal("completed first-run import was offered again on next launch")
	}
	if _, offered := FirstRunOffer(dest, source); offered {
		t.Fatal("Settings offered legacy import again after FirstRunDone")
	}
}

func TestRunFirstRunTreatsUnsupportedCredentialEntryAsSkipped(t *testing.T) {
	cases := []struct {
		name      string
		settings  string
		credsBody string
		wantRef   string
		secret    string
	}{
		{
			name:      "encrypted_value_object",
			settings:  "llm-pi-ai:\n  providers:\n    encrypted:\n      apiKeyEnv: ENCRYPTED_KEY\n",
			credsBody: "version: 1\nrefs:\n  ENCRYPTED_KEY: {ciphertext: fixture-encrypted-secret}\n",
			wantRef:   "ENCRYPTED_KEY",
			secret:    "fixture-encrypted-secret",
		},
		{
			name:      "unsupported_document_version",
			settings:  "llm-deepseek:\n  model: deepseek-chat\n",
			credsBody: "version: encrypted-v2\nrefs:\n  DEEPSEEK_API_KEY: fixture-v2-secret\n",
			wantRef:   "DEEPSEEK_API_KEY",
			secret:    "fixture-v2-secret",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source, dest := firstRunFixture(t)
			writeFileAll(t, filepath.Join(source, "dsh-home", "settings.yaml"), tc.settings)
			writeFileAll(t, filepath.Join(source, "dsh-home", ".credentials.yaml"), tc.credsBody)

			plan, offered := DetectFirstRun(dest, source)
			if !offered {
				t.Fatal("offer missing")
			}
			result, err := RunFirstRun(context.Background(), plan)
			if err != nil {
				t.Fatalf("RunFirstRun: %v (%+v)", err, result.Journal)
			}
			if result.Failed != 0 {
				t.Fatalf("result.Failed = %d, want 0 (journal: %v)", result.Failed, result.Journal)
			}
			if result.Skipped == 0 {
				t.Fatalf("result.Skipped = 0, want unsupported credential counted as skipped")
			}
			journal := strings.Join(result.Journal, "\n")
			if !strings.Contains(journal, tc.wantRef) || !strings.Contains(journal, "unsupported") {
				t.Fatalf("journal did not record unsupported credential ref:\n%s", journal)
			}
			if strings.Contains(journal, tc.secret) || strings.Contains(result.Message, tc.secret) {
				t.Fatal("credential value leaked into FirstRunResult")
			}
			markerRaw, err := os.ReadFile(FirstRunMarkerPath(dest))
			if err != nil {
				t.Fatalf("read marker: %v", err)
			}
			if strings.Contains(string(markerRaw), tc.secret) {
				t.Fatal("credential value leaked into first-run-import.json")
			}
			if got := FirstRunStatus(dest); got != FirstRunDone {
				t.Fatalf("marker = %q, want %q", got, FirstRunDone)
			}
			if _, offered := DetectFirstRun(dest, source); offered {
				t.Fatal("completed first-run import was offered again on next launch")
			}
			if _, offered := FirstRunOffer(dest, source); offered {
				t.Fatal("Settings offered legacy import again after FirstRunDone")
			}
		})
	}
}

func TestRunFirstRunClearsPartialWhenOnlyMissingOrUnsupportedCredentialsRemain(t *testing.T) {
	source, dest := firstRunFixture(t)
	settingsBody := "llm-deepseek:\n  model: deepseek-chat\n"
	writeFileAll(t, filepath.Join(source, "dsh-home", "settings.yaml"), settingsBody)

	// Simulate a profile already stuck in FirstRunPartial from an earlier version
	// where all eligible files were copied and only the absent DEEPSEEK_API_KEY
	// credential reference kept failing.
	writeFileAll(t, filepath.Join(dest, config.FileName), `{"locale":"zh","workspace":"C:\\work"}`)
	writeFileAll(t, filepath.Join(dest, "dsh-home", "sessions", "fixture-cwd", "fixture-session", "session.jsonl"), `{"type":"session","title":"Fixture session"}`+"\n")
	writeFileAll(t, filepath.Join(dest, "dsh-home", "settings.yaml"), settingsBody)
	if err := writeFirstRunMarker(dest, firstRunMarker{Status: FirstRunPartial, Copied: 3, Failed: 1}); err != nil {
		t.Fatal(err)
	}

	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("partial profile was not offered migration")
	}
	result, err := RunFirstRun(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunFirstRun: %v (%+v)", err, result.Journal)
	}
	if result.Failed != 0 {
		t.Fatalf("result.Failed = %d, want 0 (journal: %v)", result.Failed, result.Journal)
	}
	if result.Skipped == 0 {
		t.Fatalf("result.Skipped = 0, want existing files and missing credential counted as skipped")
	}
	if got := FirstRunStatus(dest); got != FirstRunDone {
		t.Fatalf("marker = %q, want %q", got, FirstRunDone)
	}
	if _, offered := DetectFirstRun(dest, source); offered {
		t.Fatal("cleared partial profile was offered again on next launch")
	}
	if _, offered := FirstRunOffer(dest, source); offered {
		t.Fatal("Settings offered legacy import again after partial profile completed")
	}
}

func TestRunFirstRunKeepsUnsafeCredentialFailureAsPartial(t *testing.T) {
	source, dest := firstRunFixture(t)
	writeFileAll(t, filepath.Join(source, "dsh-home", "settings.yaml"), "llm-deepseek:\n  model: deepseek-chat\n")

	external := filepath.Join(t.TempDir(), "external-credentials.yaml")
	const secret = "fixture-symlink-secret"
	writeFile(t, external, "version: 1\nrefs:\n  DEEPSEEK_API_KEY: "+secret+"\n")
	if err := os.Symlink(external, filepath.Join(source, "dsh-home", ".credentials.yaml")); err != nil {
		t.Skip("symlinks unavailable")
	}

	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("offer missing")
	}
	result, err := RunFirstRun(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunFirstRun: %v (%+v)", err, result.Journal)
	}
	if result.Failed == 0 {
		t.Fatalf("result.Failed = 0, want > 0 for symlinked .credentials.yaml (journal: %v)", result.Journal)
	}
	journal := strings.Join(result.Journal, "\n")
	if !strings.Contains(journal, "DEEPSEEK_API_KEY") || !strings.Contains(journal, "source-unreadable-or-unsafe") {
		t.Fatalf("journal did not record unsafe credential failure:\n%s", journal)
	}
	if strings.Contains(journal, secret) || strings.Contains(result.Message, secret) {
		t.Fatal("credential value leaked into FirstRunResult")
	}
	markerRaw, err := os.ReadFile(FirstRunMarkerPath(dest))
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if strings.Contains(string(markerRaw), secret) {
		t.Fatal("credential value leaked into first-run-import.json")
	}
	if got := FirstRunStatus(dest); got != FirstRunPartial {
		t.Fatalf("marker = %q, want %q", got, FirstRunPartial)
	}
	if _, offered := DetectFirstRun(dest, source); !offered {
		t.Fatal("partial profile with failed credential was not offered again on next launch")
	}
	if _, offered := FirstRunOffer(dest, source); !offered {
		t.Fatal("Settings stopped offering migration for partial profile")
	}
}

func TestRunFirstRunRecordsPartialOnCatalogScanCancellation(t *testing.T) {
	source, dest := firstRunFixture(t)
	writeFileAll(t, filepath.Join(source, "dsh-home", "sessions", "packed-cwd", "packed-session", "session.v4.jsonl.zstd"), "packed")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	previous := readCompressedSessionMeta
	readCompressedSessionMeta = func(context.Context, []string) map[string]sessionMeta {
		cancel()
		return nil
	}
	t.Cleanup(func() { readCompressedSessionMeta = previous })

	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("offer missing")
	}

	result, err := RunFirstRun(ctx, plan)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunFirstRun error = %v, want %v", err, context.Canceled)
	}
	if result.Message == "" || !strings.Contains(result.Message, context.Canceled.Error()) {
		t.Fatalf("result.Message = %q, want cancellation detail", result.Message)
	}
	if journal := strings.Join(result.Journal, "\n"); !strings.Contains(journal, context.Canceled.Error()) {
		t.Fatalf("result.Journal missing cancellation detail:\n%s", journal)
	}
	if got := FirstRunStatus(dest); got != FirstRunPartial {
		t.Fatalf("marker = %q, want %q", got, FirstRunPartial)
	}
	if _, err := os.Stat(filepath.Join(dest, config.FileName)); err != nil {
		t.Fatalf("already-copied config.json did not stay on disk: %v", err)
	}
	if _, offered := DetectFirstRun(dest, source); !offered {
		t.Fatal("launch offer disappeared after catalog scan cancellation")
	}
	if _, offered := FirstRunOffer(dest, source); !offered {
		t.Fatal("Settings offer disappeared after catalog scan cancellation")
	}
}

func TestRunFirstRunRecordsPartialOnInvalidCatalogYAMLAndAllowsRetry(t *testing.T) {
	cases := []struct {
		name     string
		file     string
		badBody  string
		goodBody string
	}{
		{
			name:     "invalid settings.yaml",
			file:     "settings.yaml",
			badBody:  "not valid yaml\n",
			goodBody: "ui-theme:\n  mode: dark\n",
		},
		{
			name:     "invalid mcp-servers.yaml",
			file:     "mcp-servers.yaml",
			badBody:  "servers:\n  - command: echo\n",
			goodBody: "servers:\n  - id: demo\n    command: echo\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source, dest := firstRunFixture(t)
			target := filepath.Join(source, "dsh-home", tc.file)
			writeFileAll(t, target, tc.badBody)

			plan, offered := DetectFirstRun(dest, source)
			if !offered {
				t.Fatal("offer missing")
			}

			result, err := RunFirstRun(context.Background(), plan)
			if err == nil {
				t.Fatalf("RunFirstRun succeeded despite %s: %+v", tc.name, result)
			}
			if result.Message == "" || !strings.Contains(result.Message, err.Error()) {
				t.Fatalf("result.Message = %q, want %q", result.Message, err.Error())
			}
			if journal := strings.Join(result.Journal, "\n"); !strings.Contains(journal, err.Error()) {
				t.Fatalf("result.Journal missing scan error %q:\n%s", err.Error(), journal)
			}
			if got := FirstRunStatus(dest); got != FirstRunPartial {
				t.Fatalf("marker = %q, want %q", got, FirstRunPartial)
			}
			if _, statErr := os.Stat(filepath.Join(dest, config.FileName)); statErr != nil {
				t.Fatalf("already-copied config.json did not stay on disk: %v", statErr)
			}
			if _, offered := DetectFirstRun(dest, source); !offered {
				t.Fatal("launch offer disappeared after invalid YAML")
			}
			if _, offered := FirstRunOffer(dest, source); !offered {
				t.Fatal("Settings offer disappeared after invalid YAML")
			}

			// Fixing the source YAML lets the retry complete cleanly as FirstRunDone.
			writeFileAll(t, target, tc.goodBody)
			retry, retryErr := RunFirstRun(context.Background(), plan)
			if retryErr != nil {
				t.Fatalf("retry RunFirstRun failed after fixing %s: %v (%+v)", tc.file, retryErr, retry.Journal)
			}
			if got := FirstRunStatus(dest); got != FirstRunDone {
				t.Fatalf("marker after retry = %q, want %q", got, FirstRunDone)
			}
		})
	}
}

func TestRunFirstRunRecordsPartialOnSymlinkedDshHome(t *testing.T) {
	source, dest := firstRunFixture(t)
	dshHome := filepath.Join(source, "dsh-home")
	outside := filepath.Join(t.TempDir(), "outside-dsh-home")
	if err := os.Rename(dshHome, outside); err != nil {
		t.Fatal(err)
	}

	createdLink := false
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", dshHome, outside).CombinedOutput(); err == nil {
			createdLink = true
		} else {
			t.Logf("mklink /J unavailable: %v (%s)", err, out)
		}
	}
	if !createdLink {
		if err := os.Symlink(outside, dshHome); err == nil {
			createdLink = true
		} else {
			t.Skipf("symlinks and junctions unavailable: %v", err)
		}
	}

	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("offer missing")
	}

	result, err := RunFirstRun(context.Background(), plan)
	if err == nil {
		t.Fatalf("RunFirstRun succeeded despite symlinked dsh-home: %+v", result)
	}
	if result.Message == "" || !strings.Contains(result.Message, err.Error()) {
		t.Fatalf("result.Message = %q, want %q", result.Message, err.Error())
	}
	if journal := strings.Join(result.Journal, "\n"); !strings.Contains(journal, err.Error()) {
		t.Fatalf("result.Journal missing unsafe dsh-home error %q:\n%s", err.Error(), journal)
	}
	if got := FirstRunStatus(dest); got != FirstRunPartial {
		t.Fatalf("marker = %q, want %q", got, FirstRunPartial)
	}
	if _, statErr := os.Stat(filepath.Join(dest, config.FileName)); statErr != nil {
		t.Fatalf("already-copied config.json did not stay on disk: %v", statErr)
	}
	if _, offered := DetectFirstRun(dest, source); !offered {
		t.Fatal("launch offer disappeared after symlinked dsh-home error")
	}
	if _, offered := FirstRunOffer(dest, source); !offered {
		t.Fatal("Settings offer disappeared after symlinked dsh-home error")
	}
}

func TestRunFirstRunCompletesDoneWhenDshHomeIsAbsent(t *testing.T) {
	source, dest := firstRunFixture(t)
	if err := os.RemoveAll(filepath.Join(source, "dsh-home")); err != nil {
		t.Fatal(err)
	}

	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("offer missing")
	}

	result, err := RunFirstRun(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunFirstRun failed when dsh-home is absent: %v (%+v)", err, result.Journal)
	}
	if got := FirstRunStatus(dest); got != FirstRunDone {
		t.Fatalf("marker = %q, want %q", got, FirstRunDone)
	}
	if _, err := os.Stat(filepath.Join(dest, config.FileName)); err != nil {
		t.Fatalf("config.json not copied: %v", err)
	}
}

func TestRunFirstRunDeduplicatesConflictingAgentsSkillAndPrefersHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	source, dest := firstRunFixture(t)
	writeFileAll(t, filepath.Join(source, "dsh-home", "skills", "demo-skill", "SKILL.md"), "# home demo skill\n")
	writeFileAll(t, filepath.Join(home, ".agents", "skills", "demo-skill", "SKILL.md"), "# agents demo skill\n")
	writeFileAll(t, filepath.Join(home, ".agents", "skills", "agents-only", "SKILL.md"), "# agents only skill\n")

	plan, offered := DetectFirstRun(dest, source)
	if !offered {
		t.Fatal("offer missing")
	}

	result, err := RunFirstRun(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunFirstRun failed with conflicting skills: %v\n%s", err, strings.Join(result.Journal, "\n"))
	}

	if _, err := os.Stat(filepath.Join(dest, "dsh-home", "sessions", "fixture-cwd", "fixture-session", "session.jsonl")); err != nil {
		t.Fatalf("session not imported: %v", err)
	}
	copiedDemo, err := os.ReadFile(filepath.Join(dest, "dsh-home", "skills", "demo-skill", "SKILL.md"))
	if err != nil {
		t.Fatalf("home:demo-skill not imported: %v", err)
	}
	if string(copiedDemo) != "# home demo skill\n" {
		t.Fatalf("demo-skill content = %q, want legacy home content", string(copiedDemo))
	}
	copiedAgentsOnly, err := os.ReadFile(filepath.Join(dest, "dsh-home", "skills", "agents-only", "SKILL.md"))
	if err != nil {
		t.Fatalf("non-conflicting agents skill not imported: %v", err)
	}
	if string(copiedAgentsOnly) != "# agents only skill\n" {
		t.Fatalf("agents-only content = %q, want agents content", string(copiedAgentsOnly))
	}

	journal := strings.Join(result.Journal, "\n")
	if !strings.Contains(journal, "agents:demo-skill") || !strings.Contains(journal, "home:demo-skill") {
		t.Fatalf("result.Journal missing duplicate skill diagnostic:\n%s", journal)
	}

	if got := FirstRunStatus(dest); got != FirstRunDone {
		t.Fatalf("FirstRunStatus = %q, want %q", got, FirstRunDone)
	}
	if _, offered := DetectFirstRun(dest, source); offered {
		t.Fatal("DetectFirstRun still offered after done")
	}
	if _, offered := FirstRunOffer(dest, source); offered {
		t.Fatal("FirstRunOffer still offered after done")
	}
}
