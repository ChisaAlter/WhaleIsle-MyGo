package importer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func restoreWritableForCleanup(root string) {
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, lerr := os.Lstat(path)
		if lerr != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return nil
		}
		if info.IsDir() {
			_ = os.Chmod(path, info.Mode().Perm()|0o700)
		} else if info.Mode().IsRegular() {
			_ = os.Chmod(path, info.Mode().Perm()|0o200)
		}
		return nil
	})
}

func createTestDirLink(t *testing.T, linkPath, target string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", linkPath, target).CombinedOutput(); err == nil {
			return
		} else {
			t.Logf("mklink /J unavailable: %v (%s)", err, out)
		}
	}
	if err := os.Symlink(target, linkPath); err != nil {
		t.Skipf("symlinks and junctions unavailable: %v", err)
	}
}

func TestApplyCatalogCleansReadOnlySkillsOverwriteAndAttachmentsMerge(t *testing.T) {
	tmp := t.TempDir()
	srcHome := filepath.Join(tmp, "src-home")
	dstHome := filepath.Join(tmp, "dst-home")
	t.Cleanup(func() { restoreWritableForCleanup(dstHome) })

	// Source skill & attachments.
	srcSkill := filepath.Join(srcHome, "skills", "demo-skill")
	if err := os.MkdirAll(filepath.Join(srcSkill, "ro-dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcSkill, "SKILL.md"), []byte("# Updated Skill\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcSkill, "ro-dir", "data.txt"), []byte("new-skill-data\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srcAttach := filepath.Join(srcHome, "attachments")
	if err := os.MkdirAll(filepath.Join(srcAttach, "ro-dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcAttach, "new-attachment.txt"), []byte("added\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcAttach, "ro-dir", "ro-file.txt"), []byte("updated-attachment\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Destination skill & attachments with 0500 read-only subdirectories and 0444 read-only files.
	dstSkill := filepath.Join(dstHome, "skills", "demo-skill")
	dstSkillRODir := filepath.Join(dstSkill, "ro-dir")
	if err := os.MkdirAll(dstSkillRODir, 0o700); err != nil {
		t.Fatal(err)
	}
	dstSkillMD := filepath.Join(dstSkill, "SKILL.md")
	dstSkillROFile := filepath.Join(dstSkillRODir, "old.txt")
	if err := os.WriteFile(dstSkillMD, []byte("# Old Skill\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstSkillROFile, []byte("old-skill-data\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dstSkillMD, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dstSkillROFile, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dstSkillRODir, 0o500); err != nil {
		t.Fatal(err)
	}

	dstAttach := filepath.Join(dstHome, "attachments")
	dstAttachRODir := filepath.Join(dstAttach, "ro-dir")
	if err := os.MkdirAll(dstAttachRODir, 0o700); err != nil {
		t.Fatal(err)
	}
	dstAttachKeep := filepath.Join(dstAttach, "keep.txt")
	dstAttachROFile := filepath.Join(dstAttachRODir, "ro-file.txt")
	if err := os.WriteFile(dstAttachKeep, []byte("keep-existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstAttachROFile, []byte("old-attachment\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dstAttachKeep, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dstAttachROFile, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dstAttachRODir, 0o500); err != nil {
		t.Fatal(err)
	}

	cat, err := BuildCatalog(srcHome, dstHome)
	if err != nil {
		t.Fatalf("BuildCatalog failed: %v", err)
	}
	if len(cat.Skills) != 1 {
		t.Fatalf("expected 1 skill in catalog, got %d", len(cat.Skills))
	}

	res, err := ApplyCatalog(cat, ApplySelection{
		SelectedSkillIDs:  []string{cat.Skills[0].ID},
		ImportAttachments: true,
		Overwrite:         true,
	})
	if err != nil || !res.OK {
		t.Fatalf("ApplyCatalog failed: res=%+v err=%v", res, err)
	}

	// Control directory must be completely removed.
	if _, err := os.Lstat(filepath.Join(dstHome, transactionDirectory)); !os.IsNotExist(err) {
		t.Fatalf("expected %s removed after ApplyCatalog, lstat err=%v", transactionDirectory, err)
	}

	// Verify overwritten skill and merged attachments content.
	if got, err := os.ReadFile(filepath.Join(dstSkill, "SKILL.md")); err != nil || !bytes.Equal(got, []byte("# Updated Skill\n")) {
		t.Fatalf("unexpected overwritten skill SKILL.md: %q err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dstSkill, "ro-dir", "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected old skill file removed on overwrite, stat err=%v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dstAttach, "keep.txt")); err != nil || !bytes.Equal(got, []byte("keep-existing\n")) {
		t.Fatalf("expected merged attachment keep.txt preserved: %q err=%v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dstAttach, "new-attachment.txt")); err != nil || !bytes.Equal(got, []byte("added\n")) {
		t.Fatalf("expected new attachment copied: %q err=%v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dstAttach, "ro-dir", "ro-file.txt")); err != nil || !bytes.Equal(got, []byte("updated-attachment\n")) {
		t.Fatalf("expected overwritten attachment updated: %q err=%v", got, err)
	}

	// Verify admission and maintenance gates all succeed.
	if recovered, err := RecoverInterrupted(dstHome); err != nil || recovered {
		t.Fatalf("expected clean RecoverInterrupted, got recovered=%v err=%v", recovered, err)
	}
	if err := CheckImportReady(dstHome); err != nil {
		t.Fatalf("expected CheckImportReady success, got %v", err)
	}
	release, err := AcquireExternalMaintenance(dstHome)
	if err != nil {
		t.Fatalf("expected AcquireExternalMaintenance success, got %v", err)
	}
	release()
}

func TestRecoverInterruptedCommittedPhaseAllowsEditedTarget(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { restoreWritableForCleanup(home) })

	dst := filepath.Join(home, "skills", "demo-skill")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "SKILL.md"), []byte("committed-v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	afterFP, err := treeFingerprint(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}

	control := filepath.Join(home, transactionDirectory)
	backupRODir := filepath.Join(control, "old", "ro-sub")
	if err := os.MkdirAll(backupRODir, 0o700); err != nil {
		t.Fatal(err)
	}
	backupROFile := filepath.Join(backupRODir, "old.txt")
	if err := os.WriteFile(backupROFile, []byte("old-backup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeFP, err := treeFingerprint(context.Background(), filepath.Join(control, "old"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(backupROFile, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(backupRODir, 0o500); err != nil {
		t.Fatal(err)
	}

	if err := saveDirectoryTransaction(control, directoryTransaction{
		Version: 1,
		Target:  "skills/demo-skill",
		Phase:   "committed",
		Before:  beforeFP,
		After:   afterFP,
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate user editing the committed directory while .mygo-import/old is still present.
	if err := os.WriteFile(filepath.Join(dst, "SKILL.md"), []byte("user-edited-after-commit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "notes.txt"), []byte("user-added-note\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	recovered, err := RecoverInterrupted(home)
	if err != nil || !recovered {
		t.Fatalf("expected RecoverInterrupted to succeed for committed phase, got recovered=%v err=%v", recovered, err)
	}
	if _, err := os.Lstat(control); !os.IsNotExist(err) {
		t.Fatalf("expected control directory removed, lstat err=%v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "SKILL.md")); err != nil || !bytes.Equal(got, []byte("user-edited-after-commit\n")) {
		t.Fatalf("expected user-edited file preserved, got %q err=%v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "notes.txt")); err != nil || !bytes.Equal(got, []byte("user-added-note\n")) {
		t.Fatalf("expected user-added file preserved, got %q err=%v", got, err)
	}
	if err := CheckImportReady(home); err != nil {
		t.Fatalf("expected CheckImportReady success after recovery, got %v", err)
	}
	release, err := AcquireExternalMaintenance(home)
	if err != nil {
		t.Fatalf("expected AcquireExternalMaintenance success after recovery, got %v", err)
	}
	release()
}

func TestRecoverInterruptedRestoredPhaseAllowsEditedTarget(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() { restoreWritableForCleanup(home) })

	dst := filepath.Join(home, "sessions", "s1")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "log.jsonl"), []byte("restored-original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeFP, err := treeFingerprint(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}

	control := filepath.Join(home, transactionDirectory)
	stagedRODir := filepath.Join(control, "new", "ro-sub")
	if err := os.MkdirAll(stagedRODir, 0o700); err != nil {
		t.Fatal(err)
	}
	stagedROFile := filepath.Join(stagedRODir, "staged.txt")
	if err := os.WriteFile(stagedROFile, []byte("discarded-stage\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	afterFP, err := treeFingerprint(context.Background(), filepath.Join(control, "new"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stagedROFile, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stagedRODir, 0o500); err != nil {
		t.Fatal(err)
	}

	if err := saveDirectoryTransaction(control, directoryTransaction{
		Version: 1,
		Target:  "sessions/s1",
		Phase:   "restored",
		Before:  beforeFP,
		After:   afterFP,
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate user editing the restored target before recovery finishes cleanup.
	if err := os.WriteFile(filepath.Join(dst, "log.jsonl"), []byte("user-continued-session\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	recovered, err := RecoverInterrupted(home)
	if err != nil || !recovered {
		t.Fatalf("expected RecoverInterrupted to succeed for restored phase, got recovered=%v err=%v", recovered, err)
	}
	if _, err := os.Lstat(control); !os.IsNotExist(err) {
		t.Fatalf("expected control directory removed, lstat err=%v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "log.jsonl")); err != nil || !bytes.Equal(got, []byte("user-continued-session\n")) {
		t.Fatalf("expected user-edited restored content preserved, got %q err=%v", got, err)
	}
	if err := CheckImportReady(home); err != nil {
		t.Fatalf("expected CheckImportReady success after recovery, got %v", err)
	}
	release, err := AcquireExternalMaintenance(home)
	if err != nil {
		t.Fatalf("expected AcquireExternalMaintenance success after recovery, got %v", err)
	}
	release()
}

func TestRecoverInterruptedBlocksSymlinkAndUnknownArtifactInTerminalCleanup(t *testing.T) {
	t.Run("symlink_in_backup_blocked_without_modifying_outside", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		outside := filepath.Join(tmp, "outside")
		outsideRODir := filepath.Join(outside, "ro-sub")
		t.Cleanup(func() {
			restoreWritableForCleanup(outside)
			restoreWritableForCleanup(home)
		})

		if err := os.MkdirAll(outsideRODir, 0o700); err != nil {
			t.Fatal(err)
		}
		outsideFile := filepath.Join(outsideRODir, "secret.txt")
		if err := os.WriteFile(outsideFile, []byte("do-not-touch\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(outsideFile, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(outsideRODir, 0o500); err != nil {
			t.Fatal(err)
		}

		dst := filepath.Join(home, "skills", "demo-skill")
		if err := os.MkdirAll(dst, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, "SKILL.md"), []byte("live\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		afterFP, err := treeFingerprint(context.Background(), dst)
		if err != nil {
			t.Fatal(err)
		}

		control := filepath.Join(home, transactionDirectory)
		backup := filepath.Join(control, "old")
		if err := os.MkdirAll(backup, 0o700); err != nil {
			t.Fatal(err)
		}
		createTestDirLink(t, filepath.Join(backup, "escape"), outside)
		if err := saveDirectoryTransaction(control, directoryTransaction{
			Version: 1,
			Target:  "skills/demo-skill",
			Phase:   "committed",
			Before:  afterFP,
			After:   afterFP,
		}); err != nil {
			t.Fatal(err)
		}

		_, err = RecoverInterrupted(home)
		if !errors.Is(err, ErrRecoveryBlocked) {
			t.Fatalf("expected ErrRecoveryBlocked when backup contains symlink/junction, got %v", err)
		}

		// Direct removeImportTree must also refuse symlinks/junctions without touching target.
		if err := removeImportTree(backup); err == nil {
			t.Fatal("expected removeImportTree to reject symlink/junction inside backup")
		}

		if got, err := os.ReadFile(outsideFile); err != nil || !bytes.Equal(got, []byte("do-not-touch\n")) {
			t.Fatalf("expected outside file untouched, got %q err=%v", got, err)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Lstat(outsideRODir)
			if err != nil {
				t.Fatalf("stat outsideRODir: %v", err)
			}
			if info.Mode().Perm() != 0o500 {
				t.Fatalf("expected outsideRODir mode 0500 untouched, got %o", info.Mode().Perm())
			}
		}
	})

	t.Run("unknown_control_artifact_blocked_in_committed_phase", func(t *testing.T) {
		home := t.TempDir()
		dst := filepath.Join(home, "skills", "demo-skill")
		if err := os.MkdirAll(dst, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, "SKILL.md"), []byte("live\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		afterFP, err := treeFingerprint(context.Background(), dst)
		if err != nil {
			t.Fatal(err)
		}

		control := filepath.Join(home, transactionDirectory)
		if err := os.MkdirAll(control, 0o700); err != nil {
			t.Fatal(err)
		}
		foreign := filepath.Join(control, "unknown-artifact.txt")
		if err := os.WriteFile(foreign, []byte("preserve-me\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := saveDirectoryTransaction(control, directoryTransaction{
			Version: 1,
			Target:  "skills/demo-skill",
			Phase:   "committed",
			Before:  afterFP,
			After:   afterFP,
		}); err != nil {
			t.Fatal(err)
		}

		_, err = RecoverInterrupted(home)
		if !errors.Is(err, ErrRecoveryBlocked) {
			t.Fatalf("expected ErrRecoveryBlocked on unknown control artifact, got %v", err)
		}
		if got, err := os.ReadFile(foreign); err != nil || !bytes.Equal(got, []byte("preserve-me\n")) {
			t.Fatalf("expected unknown control artifact preserved, got %q err=%v", got, err)
		}
	})
}
