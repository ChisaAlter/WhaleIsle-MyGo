//go:build unix

package launcherctl

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"whaleisle/internal/credentials"
	"whaleisle/internal/paths"
	"whaleisle/internal/ui/i18n"
)

const (
	envProfileGuardHelperMode    = "WHALEISLE_TEST_PROFILE_GUARD_HELPER"
	envProfileGuardHelperProfile = "WHALEISLE_TEST_PROFILE_GUARD_PROFILE"
	envProfileGuardHelperLocale  = "WHALEISLE_TEST_PROFILE_GUARD_LOCALE"
)

func TestProfileGuardHelperProcess(t *testing.T) {
	mode := os.Getenv(envProfileGuardHelperMode)
	if mode == "" {
		return
	}
	if loc := os.Getenv(envProfileGuardHelperLocale); loc != "" {
		i18n.SetLocale(loc)
	}
	switch mode {
	case "exit":
		os.Exit(0)
	case "hold":
		profile := os.Getenv(envProfileGuardHelperProfile)
		release, err := ClaimDesktopProfileAt(profile)
		if err != nil {
			if errors.Is(err, credentials.ErrSharedProfileBusy) {
				fmt.Fprintf(os.Stdout, "BUSY:%s\n", err.Error())
				os.Exit(10)
			}
			fmt.Fprintf(os.Stdout, "ERR:%s\n", err.Error())
			os.Exit(11)
		}
		fmt.Fprintln(os.Stdout, "CLAIMED")
		_, _ = io.ReadAll(os.Stdin)
		release()
		release()
		os.Exit(0)
	case "try":
		profile := os.Getenv(envProfileGuardHelperProfile)
		release, err := ClaimDesktopProfileAt(profile)
		if err != nil {
			if errors.Is(err, credentials.ErrSharedProfileBusy) {
				fmt.Fprintf(os.Stdout, "BUSY:%s\n", err.Error())
				os.Exit(10)
			}
			fmt.Fprintf(os.Stdout, "ERR:%s\n", err.Error())
			os.Exit(11)
		}
		release()
		fmt.Fprintln(os.Stdout, "CLAIMED")
		os.Exit(0)
	default:
		os.Exit(2)
	}
}

func startProfileGuardHelper(t *testing.T, mode, profile, locale string) (*exec.Cmd, io.WriteCloser, *bufio.Reader) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProfileGuardHelperProcess$")
	cmd.Env = append(os.Environ(),
		envProfileGuardHelperMode+"="+mode,
		envProfileGuardHelperProfile+"="+profile,
		envProfileGuardHelperLocale+"="+locale,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper %q: %v", mode, err)
	}
	return cmd, stdin, bufio.NewReader(stdout)
}

func TestClaimDesktopProfileAtCrossProcessMutualExclusionAndLocalization(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	profile := t.TempDir()
	lockPath := filepath.Join(profile, desktopProfileLockFileName)
	const marker = "preserve-lockfile-bytes-123"
	if err := os.WriteFile(lockPath, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}

	// Process 1 claims and holds the profile lock.
	cmd1, stdin1, stdout1 := startProfileGuardHelper(t, "hold", profile, i18n.LocaleEN)
	t.Cleanup(func() {
		_ = stdin1.Close()
		_ = cmd1.Wait()
	})
	line, err := stdout1.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "CLAIMED" {
		t.Fatalf("helper 1 failed to claim profile: line=%q err=%v", line, err)
	}

	// Process 2 (current process) fails with localized ZH error wrapping ErrSharedProfileBusy.
	i18n.SetLocale(i18n.LocaleZH)
	if release, err := ClaimDesktopProfileAt(profile); err == nil {
		release()
		t.Fatal("ClaimDesktopProfileAt succeeded while another process held flock")
	} else {
		if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected credentials.ErrSharedProfileBusy, got: %v", err)
		}
		if !strings.Contains(err.Error(), "此共享数据目录正由另一个鲸屿 MyGo") {
			t.Fatalf("expected ZH localized message, got: %v", err)
		}
	}

	// Process 2 (current process) fails with localized EN error wrapping ErrSharedProfileBusy.
	i18n.SetLocale(i18n.LocaleEN)
	if release, err := ClaimDesktopProfileAt(profile); err == nil {
		release()
		t.Fatal("ClaimDesktopProfileAt succeeded while another process held flock (EN)")
	} else {
		if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected credentials.ErrSharedProfileBusy (EN), got: %v", err)
		}
		if !strings.Contains(err.Error(), "This shared profile is in use by another Whale Isle MyGo") {
			t.Fatalf("expected EN localized message, got: %v", err)
		}
	}

	// Release Process 1 and verify Process 2 can now claim it.
	if err := stdin1.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cmd1.Wait(); err != nil {
		t.Fatalf("helper 1 wait: %v", err)
	}

	release, err := ClaimDesktopProfileAt(profile)
	if err != nil {
		t.Fatalf("ClaimDesktopProfileAt after helper release: %v", err)
	}

	// While current process holds lock, Process 3 must fail with ErrSharedProfileBusy.
	cmd3, stdin3, stdout3 := startProfileGuardHelper(t, "try", profile, i18n.LocaleEN)
	_ = stdin3.Close()
	out3, _ := io.ReadAll(stdout3)
	waitErr3 := cmd3.Wait()
	var exitErr *exec.ExitError
	if !errors.As(waitErr3, &exitErr) || exitErr.ExitCode() != 10 {
		t.Fatalf("expected helper 3 exit code 10 (busy), got err=%v output=%q", waitErr3, string(out3))
	}

	// Idempotent release preserves existing lockfile bytes.
	release()
	release()
	got, err := os.ReadFile(lockPath)
	if err != nil || string(got) != marker {
		t.Fatalf("lockfile bytes altered or deleted: got=%q err=%v", string(got), err)
	}
}

func TestClaimDesktopProfileAtIndependentProfilesNoContention(t *testing.T) {
	profileA := t.TempDir()
	profileB := t.TempDir()

	cmdA, stdinA, stdoutA := startProfileGuardHelper(t, "hold", profileA, i18n.LocaleEN)
	t.Cleanup(func() {
		_ = stdinA.Close()
		_ = cmdA.Wait()
	})
	line, err := stdoutA.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "CLAIMED" {
		t.Fatalf("helper A failed to claim profileA: line=%q err=%v", line, err)
	}

	releaseB, err := ClaimDesktopProfileAt(profileB)
	if err != nil {
		t.Fatalf("independent profileB blocked by profileA: %v", err)
	}
	releaseB()
}

func TestClaimDesktopProfileAtRejectsActiveLocalSingletonLockWithoutTouchingFiles(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	target := fmt.Sprintf("%s-%d", host, os.Getpid())
	if err := os.Symlink(target, filepath.Join(profile, chromiumSingletonLockName)); err != nil {
		t.Fatal(err)
	}

	release, err := ClaimDesktopProfileAt(profile)
	if err == nil {
		release()
		t.Fatal("ClaimDesktopProfileAt succeeded despite live local SingletonLock")
	}
	if !errors.Is(err, credentials.ErrSharedProfileBusy) {
		t.Fatalf("expected credentials.ErrSharedProfileBusy, got: %v", err)
	}
	if _, statErr := os.Lstat(filepath.Join(profile, desktopProfileLockFileName)); !os.IsNotExist(statErr) {
		t.Fatalf("lockfile was created despite active SingletonLock (statErr=%v)", statErr)
	}
}

func TestClaimDesktopProfileAtRejectsEPERMAndRemoteHostSingletonLock(t *testing.T) {
	t.Run("eperm-live-local-pid", func(t *testing.T) {
		host, err := os.Hostname()
		if err != nil {
			t.Fatal(err)
		}
		origKill := unixKillFn
		t.Cleanup(func() { unixKillFn = origKill })
		unixKillFn = func(int, unix.Signal) error { return unix.EPERM }

		profile := t.TempDir()
		if err := os.Symlink(fmt.Sprintf("%s-%d", host, 999999), filepath.Join(profile, chromiumSingletonLockName)); err != nil {
			t.Fatal(err)
		}
		if release, err := ClaimDesktopProfileAt(profile); err == nil {
			release()
			t.Fatal("ClaimDesktopProfileAt succeeded on EPERM SingletonLock")
		} else if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy, got: %v", err)
		}
		if _, statErr := os.Lstat(filepath.Join(profile, desktopProfileLockFileName)); !os.IsNotExist(statErr) {
			t.Fatalf("lockfile was created on EPERM SingletonLock (statErr=%v)", statErr)
		}
	})

	t.Run("remote-host-with-hyphens", func(t *testing.T) {
		profile := t.TempDir()
		if err := os.Symlink("remote-desktop-node.invalid-4242", filepath.Join(profile, chromiumSingletonLockName)); err != nil {
			t.Fatal(err)
		}
		if release, err := ClaimDesktopProfileAt(profile); err == nil {
			release()
			t.Fatal("ClaimDesktopProfileAt succeeded on remote host SingletonLock")
		} else if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy, got: %v", err)
		}
		if _, statErr := os.Lstat(filepath.Join(profile, desktopProfileLockFileName)); !os.IsNotExist(statErr) {
			t.Fatalf("lockfile was created on remote host SingletonLock (statErr=%v)", statErr)
		}
	})
}

func TestClaimDesktopProfileAtAllowsStaleSingletonLock(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	// Spawn a short-lived helper process and wait for it to exit so its PID is dead (ESRCH).
	cmd := exec.Command(os.Args[0], "-test.run=^TestProfileGuardHelperProcess$")
	cmd.Env = append(os.Environ(), envProfileGuardHelperMode+"=exit")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start exit helper: %v", err)
	}
	deadPID := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait exit helper: %v", err)
	}
	if killErr := unix.Kill(deadPID, 0); !errors.Is(killErr, unix.ESRCH) {
		t.Skipf("expected dead pid %d to return ESRCH, got %v", deadPID, killErr)
	}

	profile := t.TempDir()
	if err := os.Symlink(host+"-"+strconv.Itoa(deadPID), filepath.Join(profile, chromiumSingletonLockName)); err != nil {
		t.Fatal(err)
	}
	// Also place a stale/dangling SingletonSocket symlink to confirm unreachable sockets do not block.
	if err := os.Symlink(filepath.Join(profile, "missing.sock"), filepath.Join(profile, chromiumSingletonSockName)); err != nil {
		t.Fatal(err)
	}

	release, err := ClaimDesktopProfileAt(profile)
	if err != nil {
		t.Fatalf("stale SingletonLock unexpectedly blocked ClaimDesktopProfileAt: %v", err)
	}
	release()
}

func TestClaimDesktopProfileAtRejectsActiveSingletonSocket(t *testing.T) {
	t.Run("symlinked-socket", func(t *testing.T) {
		sockDir, err := os.MkdirTemp("", "wi-ss-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		sockTarget := filepath.Join(sockDir, "SS")
		ln, err := net.Listen("unix", sockTarget)
		if err != nil {
			t.Fatalf("listen unix socket: %v", err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		profile := t.TempDir()
		if err := os.Symlink(sockTarget, filepath.Join(profile, chromiumSingletonSockName)); err != nil {
			t.Fatal(err)
		}
		if release, err := ClaimDesktopProfileAt(profile); err == nil {
			release()
			t.Fatal("ClaimDesktopProfileAt succeeded despite active symlinked SingletonSocket")
		} else if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy, got: %v", err)
		}
		if _, statErr := os.Lstat(filepath.Join(profile, desktopProfileLockFileName)); !os.IsNotExist(statErr) {
			t.Fatalf("lockfile was created despite active SingletonSocket (statErr=%v)", statErr)
		}
	})

	t.Run("direct-socket", func(t *testing.T) {
		profile, err := os.MkdirTemp("", "wi-p-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(profile) })
		sockPath := filepath.Join(profile, chromiumSingletonSockName)
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatalf("listen direct unix socket: %v", err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		if release, err := ClaimDesktopProfileAt(profile); err == nil {
			release()
			t.Fatal("ClaimDesktopProfileAt succeeded despite active direct SingletonSocket")
		} else if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy, got: %v", err)
		}
		if _, statErr := os.Lstat(filepath.Join(profile, desktopProfileLockFileName)); !os.IsNotExist(statErr) {
			t.Fatalf("lockfile was created despite active direct SingletonSocket (statErr=%v)", statErr)
		}
	})
}

func TestClaimDesktopProfileIsolatedRootGuards(t *testing.T) {
	t.Run("unbound-isolated-fails", func(t *testing.T) {
		t.Cleanup(paths.ClearBoundIsolatedUserData)
		paths.ClearBoundIsolatedUserData()
		t.Setenv("WHALEISLE_ISOLATED", "1")
		t.Setenv(paths.EnvUserData, t.TempDir())
		if rel, err := ClaimDesktopProfile(); err == nil {
			rel()
			t.Fatal("ClaimDesktopProfile succeeded for unbound isolated profile")
		}
	})

	t.Run("hardlinked-lockfile-rejected", func(t *testing.T) {
		t.Cleanup(paths.ClearBoundIsolatedUserData)
		rootDir := t.TempDir()
		isoProfile := filepath.Join(rootDir, "hl-profile")
		if err := os.MkdirAll(isoProfile, 0o700); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(rootDir, "sentinel.txt")
		if err := os.WriteFile(sentinel, []byte("sentinel-keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("WHALEISLE_ISOLATED", "1")
		t.Setenv(paths.EnvUserData, isoProfile)
		if err := PrepareIsolatedDesktop(&fakePathSetter{}); err != nil {
			t.Fatalf("PrepareIsolatedDesktop: %v", err)
		}
		canon, err := ResolveCanonicalPath(isoProfile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Link(sentinel, filepath.Join(canon, desktopProfileLockFileName)); err != nil {
			t.Fatalf("os.Link sentinel->lockfile: %v", err)
		}
		if rel, err := ClaimDesktopProfile(); err == nil {
			rel()
			t.Fatal("ClaimDesktopProfile succeeded on hard-linked lockfile")
		}
		if got, err := os.ReadFile(sentinel); err != nil || string(got) != "sentinel-keep" {
			t.Fatalf("sentinel mutated: got=%q err=%v", string(got), err)
		}
	})

	t.Run("non-regular-lockfile-entries-rejected", func(t *testing.T) {
		cases := []struct {
			name  string
			setup func(t *testing.T, canon string)
		}{
			{
				name: "directory",
				setup: func(t *testing.T, canon string) {
					if err := os.Mkdir(filepath.Join(canon, desktopProfileLockFileName), 0o700); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name: "symlink",
				setup: func(t *testing.T, canon string) {
					target := filepath.Join(canon, "other.txt")
					if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(target, filepath.Join(canon, desktopProfileLockFileName)); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name: "fifo",
				setup: func(t *testing.T, canon string) {
					if err := unix.Mkfifo(filepath.Join(canon, desktopProfileLockFileName), 0o600); err != nil {
						t.Fatal(err)
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Cleanup(paths.ClearBoundIsolatedUserData)
				isoProfile := filepath.Join(t.TempDir(), "profile")
				if err := os.MkdirAll(isoProfile, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("WHALEISLE_ISOLATED", "1")
				t.Setenv(paths.EnvUserData, isoProfile)
				if err := PrepareIsolatedDesktop(&fakePathSetter{}); err != nil {
					t.Fatalf("PrepareIsolatedDesktop: %v", err)
				}
				canon, err := ResolveCanonicalPath(isoProfile)
				if err != nil {
					t.Fatal(err)
				}
				tc.setup(t, canon)
				if rel, err := ClaimDesktopProfile(); err == nil {
					rel()
					t.Fatalf("ClaimDesktopProfile succeeded when lockfile is %s", tc.name)
				}
			})
		}
	})

	t.Run("symlink-directories-rejected", func(t *testing.T) {
		t.Cleanup(paths.ClearBoundIsolatedUserData)
		swapRoot := t.TempDir()
		realProfile := filepath.Join(swapRoot, "real-profile")
		victimDirect := filepath.Join(swapRoot, "victim-direct")
		victimSub := filepath.Join(swapRoot, "victim-parent", "sub")
		victimNested := filepath.Join(swapRoot, "victim-nested")
		for _, d := range []string{realProfile, victimDirect, victimSub, victimNested} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		directLink := filepath.Join(swapRoot, "direct-link")
		ancLink := filepath.Join(swapRoot, "anc-link")
		if err := os.Symlink(victimDirect, directLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(swapRoot, "victim-parent"), ancLink); err != nil {
			t.Fatal(err)
		}

		// Direct symlink against bound *os.Root.
		realRoot, err := os.OpenRoot(realProfile)
		if err != nil {
			t.Fatal(err)
		}
		realInfo, err := realRoot.Stat(".")
		if err != nil {
			_ = realRoot.Close()
			t.Fatal(err)
		}
		paths.SetBoundIsolatedUserData(directLink, directLink, realRoot, realInfo, nil)
		t.Setenv("WHALEISLE_ISOLATED", "1")
		t.Setenv(paths.EnvUserData, directLink)
		if rel, err := ClaimDesktopProfile(); err == nil {
			rel()
			t.Fatal("ClaimDesktopProfile succeeded on direct symlink against bound root")
		}
		if _, statErr := os.Lstat(filepath.Join(victimDirect, desktopProfileLockFileName)); !os.IsNotExist(statErr) {
			t.Fatal("ClaimDesktopProfile created lockfile inside victimDirect")
		}

		// Ancestor symlink against bound *os.Root.
		realRoot2, err := os.OpenRoot(realProfile)
		if err != nil {
			t.Fatal(err)
		}
		realInfo2, err := realRoot2.Stat(".")
		if err != nil {
			_ = realRoot2.Close()
			t.Fatal(err)
		}
		ancSub := filepath.Join(ancLink, "sub")
		paths.SetBoundIsolatedUserData(ancSub, ancSub, realRoot2, realInfo2, nil)
		t.Setenv(paths.EnvUserData, ancSub)
		if rel, err := ClaimDesktopProfile(); err == nil {
			rel()
			t.Fatal("ClaimDesktopProfile succeeded on ancestor symlink against bound root")
		}
		if _, statErr := os.Lstat(filepath.Join(victimSub, desktopProfileLockFileName)); !os.IsNotExist(statErr) {
			t.Fatal("ClaimDesktopProfile created lockfile inside victimSub")
		}

		// Symlinked subdirectory inside bound *os.Root.
		if err := os.Symlink(victimNested, filepath.Join(realProfile, "nested")); err != nil {
			t.Fatal(err)
		}
		realRoot3, err := os.OpenRoot(realProfile)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = realRoot3.Close() })
		if rel, err := claimDesktopProfileInRoot(realRoot3, realProfile, "nested"); err == nil {
			rel()
			t.Fatal("claimDesktopProfileInRoot succeeded on symlinked subdirectory")
		}
		if _, statErr := os.Lstat(filepath.Join(victimNested, desktopProfileLockFileName)); !os.IsNotExist(statErr) {
			t.Fatal("claimDesktopProfileInRoot created lockfile inside victimNested")
		}
	})

	t.Run("valid-isolated-profile-mutual-exclusion", func(t *testing.T) {
		t.Cleanup(paths.ClearBoundIsolatedUserData)
		isoProfile := filepath.Join(t.TempDir(), "iso-valid")
		if err := os.MkdirAll(isoProfile, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("WHALEISLE_ISOLATED", "1")
		t.Setenv(paths.EnvUserData, isoProfile)
		if err := PrepareIsolatedDesktop(&fakePathSetter{}); err != nil {
			t.Fatalf("PrepareIsolatedDesktop: %v", err)
		}
		rel1, err := ClaimDesktopProfile()
		if err != nil {
			t.Fatalf("ClaimDesktopProfile: %v", err)
		}
		t.Cleanup(rel1)
		if rel2, err := ClaimDesktopProfile(); err == nil {
			rel2()
			t.Fatal("second ClaimDesktopProfile succeeded on already-claimed isolated profile")
		} else if !errors.Is(err, credentials.ErrSharedProfileBusy) {
			t.Fatalf("expected ErrSharedProfileBusy, got: %v", err)
		}
		rel1()
		rel3, err := ClaimDesktopProfile()
		if err != nil {
			t.Fatalf("ClaimDesktopProfile after release: %v", err)
		}
		rel3()
	})
}
