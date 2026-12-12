//go:build windows

package main

import (
	"os"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

func holdResumeLockForTest(t *testing.T, lockPath string) func() {
	t.Helper()
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	var overlap windows.Overlapped
	if err := windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1,
		0,
		&overlap,
	); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &overlap)
			_ = f.Close()
		})
	}
	t.Cleanup(release)
	return release
}
