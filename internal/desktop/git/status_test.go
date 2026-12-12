package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// legacyReadRepositoryStatus preserves the pre-batching sequential probe
// implementation solely as a parity and benchmark baseline in tests.
func legacyReadRepositoryStatus(ctx context.Context, root string) (RepositoryStatus, error) {
	var status RepositoryStatus
	if cleanWorkspaceRoot(root) == "" {
		return status, ErrNotRepo
	}
	run := func(args ...string) (string, error) { return statusStdoutText(ctx, root, args...) }
	inside, err := run("rev-parse", "--is-inside-work-tree")
	if err != nil || inside != "true" {
		return status, ErrNotRepo
	}
	status.IsRepo = true
	porcelain, err := run("status", "--porcelain=v2", "--branch")
	if err != nil {
		return status, err
	}
	sawCounts := false
	for _, line := range strings.Split(porcelain, "\n") {
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			name := strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
			if !strings.HasPrefix(name, "(") {
				status.Branch = name
			}
		case strings.HasPrefix(line, "# branch.upstream "):
			status.Upstream = strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
		case strings.HasPrefix(line, "# branch.ab "):
			counts := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
			if len(counts) == 2 {
				status.Ahead, _ = strconv.Atoi(strings.TrimPrefix(counts[0], "+"))
				status.Behind, _ = strconv.Atoi(strings.TrimPrefix(counts[1], "-"))
				sawCounts = true
			}
		case line != "" && !strings.HasPrefix(line, "#"):
			status.Dirty = true
		}
	}
	status.HasUpstream = status.Upstream != "" && sawCounts
	if ctx.Err() != nil {
		return status, ctx.Err()
	}
	remotesText, _ := run("remote")
	if ctx.Err() != nil {
		return status, ctx.Err()
	}
	remotes := strings.Fields(remotesText)
	primary := ""
	if len(remotes) > 0 {
		primary = remotes[0]
	}
	for _, remote := range remotes {
		if remote == "origin" {
			status.HasOrigin, primary = true, remote
		}
	}
	defaultBranch := func(remote string) string {
		if remote != "" {
			if ref, e := run("symbolic-ref", "--quiet", "refs/remotes/"+remote+"/HEAD"); e == nil {
				return strings.TrimPrefix(ref, "refs/remotes/"+remote+"/")
			}
		}
		for _, candidate := range []string{"main", "master"} {
			if _, e := run("rev-parse", "--verify", "--quiet", "refs/heads/"+candidate); e == nil {
				return candidate
			}
		}
		return ""
	}
	if status.HasOrigin {
		status.DefaultBranch = defaultBranch(primary)
	} else {
		status.DefaultBranch = defaultBranch("")
	}
	status.IsDefault = status.Branch != "" && (status.Branch == status.DefaultBranch || (status.DefaultBranch == "" && (status.Branch == "main" || status.Branch == "master")))
	if status.Branch != "" && (!status.IsDefault || !status.HasUpstream) {
		configured, _ := run("config", "--get", "branch."+status.Branch+".gh-merge-base")
		baseDefault := status.DefaultBranch
		if !status.HasOrigin && primary != "" {
			baseDefault = defaultBranch(primary)
		}
		base := ""
		for _, candidate := range []string{configured, baseDefault, "main", "master"} {
			candidate = strings.TrimPrefix(candidate, "origin/")
			if primary != "" {
				candidate = strings.TrimPrefix(candidate, primary+"/")
			}
			if candidate == "" || candidate == status.Branch {
				continue
			}
			if primary != "" {
				if _, e := run("show-ref", "--verify", "--quiet", "refs/remotes/"+primary+"/"+candidate); e == nil {
					base = primary + "/" + candidate
					break
				}
			}
			if _, e := run("show-ref", "--verify", "--quiet", "refs/heads/"+candidate); e == nil {
				base = candidate
				break
			}
		}
		count := 0
		if base != "" {
			value, e := run("rev-list", "--count", base+"..HEAD")
			count, err = strconv.Atoi(value)
			status.AheadUnreliable = e != nil || err != nil
			count = max(0, count)
		}
		if !status.HasUpstream {
			status.Ahead, status.Behind = count, 0
		}
		if !status.IsDefault {
			status.AheadOfDefault = count
		}
	}
	if err := ctx.Err(); err != nil {
		return status, err
	}
	return status, nil
}

func runGitTB(tb testing.TB, dir string, args ...string) string {
	tb.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		tb.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initNamedBranchRepo(tb testing.TB, branch string) string {
	tb.Helper()
	dir := tb.TempDir()
	runGitTB(tb, dir, "init", "-b", branch)
	runGitTB(tb, dir, "config", "user.email", "test@test.local")
	runGitTB(tb, dir, "config", "user.name", "test")
	runGitTB(tb, dir, "config", "commit.gpgsign", "false")
	return dir
}

func commitFileTB(tb testing.TB, dir, name, content, msg string) {
	tb.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		tb.Fatal(err)
	}
	runGitTB(tb, dir, "add", name)
	runGitTB(tb, dir, "commit", "-m", msg)
}

func initRepoWithOrigin(tb testing.TB, defaultBranch string) (work string, remote string) {
	tb.Helper()
	remote = tb.TempDir()
	runGitTB(tb, remote, "init", "--bare", "-b", defaultBranch)

	work = initNamedBranchRepo(tb, defaultBranch)
	commitFileTB(tb, work, "README.md", "init\n", "initial commit")
	runGitTB(tb, work, "remote", "add", "origin", remote)
	runGitTB(tb, work, "push", "-u", "origin", defaultBranch)
	runGitTB(tb, work, "remote", "set-head", "origin", defaultBranch)
	return work, remote
}

func TestReadRepositoryStatusParityAndScenarios(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}

	type scenario struct {
		name      string
		setup     func(t *testing.T) string
		want      RepositoryStatus
		wantErr   error
		maxProbes int
	}

	scenarios := []scenario{
		{
			name: "default branch clean with upstream",
			setup: func(t *testing.T) string {
				work, _ := initRepoWithOrigin(t, "main")
				return work
			},
			want: RepositoryStatus{
				Branch:        "main",
				Upstream:      "origin/main",
				DefaultBranch: "main",
				IsRepo:        true,
				HasOrigin:     true,
				HasUpstream:   true,
				IsDefault:     true,
			},
			maxProbes: 3,
		},
		{
			name: "default branch dirty and ahead of upstream",
			setup: func(t *testing.T) string {
				work, _ := initRepoWithOrigin(t, "main")
				commitFileTB(t, work, "a.txt", "ahead\n", "ahead commit")
				if err := os.WriteFile(filepath.Join(work, "dirty.txt"), []byte("dirty\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				return work
			},
			want: RepositoryStatus{
				Branch:        "main",
				Upstream:      "origin/main",
				DefaultBranch: "main",
				IsRepo:        true,
				Dirty:         true,
				HasOrigin:     true,
				HasUpstream:   true,
				IsDefault:     true,
				Ahead:         1,
			},
			maxProbes: 3,
		},
		{
			name: "feature branch without upstream",
			setup: func(t *testing.T) string {
				work, _ := initRepoWithOrigin(t, "main")
				runGitTB(t, work, "checkout", "-b", "feature/batch")
				commitFileTB(t, work, "f1.txt", "1\n", "feat 1")
				commitFileTB(t, work, "f2.txt", "2\n", "feat 2")
				return work
			},
			want: RepositoryStatus{
				Branch:         "feature/batch",
				DefaultBranch:  "main",
				IsRepo:         true,
				HasOrigin:      true,
				HasUpstream:    false,
				IsDefault:      false,
				Ahead:          2,
				AheadOfDefault: 2,
			},
			maxProbes: 5,
		},
		{
			name: "feature branch with upstream and ahead of default",
			setup: func(t *testing.T) string {
				work, _ := initRepoWithOrigin(t, "main")
				runGitTB(t, work, "checkout", "-b", "feature/pushed")
				commitFileTB(t, work, "f1.txt", "1\n", "feat 1")
				runGitTB(t, work, "push", "-u", "origin", "feature/pushed")
				commitFileTB(t, work, "f2.txt", "2\n", "feat 2")
				return work
			},
			want: RepositoryStatus{
				Branch:         "feature/pushed",
				Upstream:       "origin/feature/pushed",
				DefaultBranch:  "main",
				IsRepo:         true,
				HasOrigin:      true,
				HasUpstream:    true,
				IsDefault:      false,
				Ahead:          1,
				AheadOfDefault: 2,
			},
			maxProbes: 5,
		},
		{
			name: "feature branch with configured gh-merge-base",
			setup: func(t *testing.T) string {
				work, _ := initRepoWithOrigin(t, "main")
				runGitTB(t, work, "checkout", "-b", "develop")
				commitFileTB(t, work, "dev.txt", "dev\n", "dev commit")
				runGitTB(t, work, "push", "-u", "origin", "develop")
				runGitTB(t, work, "checkout", "-b", "feature/stacked")
				commitFileTB(t, work, "stack.txt", "stack\n", "stack commit")
				runGitTB(t, work, "config", "branch.feature/stacked.gh-merge-base", "origin/develop")
				return work
			},
			want: RepositoryStatus{
				Branch:         "feature/stacked",
				DefaultBranch:  "main",
				IsRepo:         true,
				HasOrigin:      true,
				HasUpstream:    false,
				IsDefault:      false,
				Ahead:          1,
				AheadOfDefault: 1,
			},
			maxProbes: 5,
		},
		{
			name: "non-origin remote with custom default HEAD",
			setup: func(t *testing.T) string {
				remote := t.TempDir()
				runGitTB(t, remote, "init", "--bare", "-b", "trunk")

				work := initNamedBranchRepo(t, "trunk")
				commitFileTB(t, work, "README.md", "init\n", "initial")
				runGitTB(t, work, "remote", "add", "upstream", remote)
				runGitTB(t, work, "push", "-u", "upstream", "trunk")
				runGitTB(t, work, "remote", "set-head", "upstream", "trunk")
				runGitTB(t, work, "checkout", "-b", "topic")
				commitFileTB(t, work, "topic.txt", "topic\n", "topic commit")
				return work
			},
			want: RepositoryStatus{
				Branch:         "topic",
				DefaultBranch:  "",
				IsRepo:         true,
				HasOrigin:      false,
				HasUpstream:    false,
				IsDefault:      false,
				Ahead:          1,
				AheadOfDefault: 1,
			},
			maxProbes: 5,
		},
		{
			name: "remote configured without fetched refs",
			setup: func(t *testing.T) string {
				remote := t.TempDir()
				runGitTB(t, remote, "init", "--bare", "-b", "main")

				work := initNamedBranchRepo(t, "main")
				commitFileTB(t, work, "README.md", "init\n", "initial")
				runGitTB(t, work, "remote", "add", "origin", remote)
				return work
			},
			want: RepositoryStatus{
				Branch:        "main",
				DefaultBranch: "main",
				IsRepo:        true,
				HasOrigin:     true,
				HasUpstream:   false,
				IsDefault:     true,
			},
			maxProbes: 4,
		},
		{
			name: "detached HEAD",
			setup: func(t *testing.T) string {
				work, _ := initRepoWithOrigin(t, "main")
				runGitTB(t, work, "checkout", "--detach", "HEAD")
				return work
			},
			want: RepositoryStatus{
				Branch:        "",
				DefaultBranch: "main",
				IsRepo:        true,
				HasOrigin:     true,
				HasUpstream:   false,
				IsDefault:     false,
			},
			maxProbes: 3,
		},
		{
			name: "unborn repository",
			setup: func(t *testing.T) string {
				return initNamedBranchRepo(t, "main")
			},
			want: RepositoryStatus{
				Branch:        "main",
				DefaultBranch: "",
				IsRepo:        true,
				HasOrigin:     false,
				HasUpstream:   false,
				IsDefault:     true,
			},
			maxProbes: 4,
		},
		{
			name: "non-repository directory",
			setup: func(t *testing.T) string {
				return t.TempDir()
			},
			want:      RepositoryStatus{},
			wantErr:   ErrNotRepo,
			maxProbes: 2,
		},
		{
			name: "bare git directory",
			setup: func(t *testing.T) string {
				bare := t.TempDir()
				runGitTB(t, bare, "init", "--bare")
				return bare
			},
			want:      RepositoryStatus{},
			wantErr:   ErrNotRepo,
			maxProbes: 2,
		},
		{
			name: "dot-git metadata directory inside repository",
			setup: func(t *testing.T) string {
				work, _ := initRepoWithOrigin(t, "main")
				return filepath.Join(work, ".git")
			},
			want:      RepositoryStatus{},
			wantErr:   ErrNotRepo,
			maxProbes: 2,
		},
		{
			name: "empty root",
			setup: func(t *testing.T) string {
				return "   "
			},
			want:      RepositoryStatus{},
			wantErr:   ErrNotRepo,
			maxProbes: 0,
		},
	}

	for _, tc := range scenarios {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.setup(t)
			ctx := context.Background()

			var (
				count atomic.Int32
				mu    sync.Mutex
				cmds  []string
			)
			got, err := readRepositoryStatus(ctx, root, func(ctx context.Context, args ...string) (string, error) {
				count.Add(1)
				if len(args) > 0 {
					mu.Lock()
					cmds = append(cmds, args[0])
					mu.Unlock()
				}
				return statusStdoutText(ctx, root, args...)
			})

			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("status = %+v, want %+v", got, tc.want)
			}

			// Verify exact parity with the legacy sequential implementation.
			legacyGot, legacyErr := legacyReadRepositoryStatus(ctx, root)
			if (legacyErr == nil) != (err == nil) || (tc.wantErr != nil && !errors.Is(legacyErr, tc.wantErr)) {
				t.Fatalf("legacy parity err mismatch: got %v, legacy %v", err, legacyErr)
			}
			if got != legacyGot {
				t.Fatalf("legacy parity status mismatch:\n  got:    %+v\n  legacy: %+v", got, legacyGot)
			}
			if got.CanPush() != legacyGot.CanPush() || got.CanCreatePR() != legacyGot.CanCreatePR() {
				t.Fatalf("permission parity mismatch: got=(push:%v,pr:%v) legacy=(push:%v,pr:%v)",
					got.CanPush(), got.CanCreatePR(), legacyGot.CanPush(), legacyGot.CanCreatePR())
			}

			// Regression check on subprocess count and eliminated probe commands.
			if n := int(count.Load()); n > tc.maxProbes {
				t.Fatalf("spawned %d git subprocesses (%v), budget <= %d", n, cmds, tc.maxProbes)
			}
			for _, cmd := range cmds {
				if cmd == "symbolic-ref" || cmd == "show-ref" {
					t.Fatalf("unexpected legacy ref probe %q in %v", cmd, cmds)
				}
			}
		})
	}
}

func TestReadRepositoryStatusCancelledContext(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	work, _ := initRepoWithOrigin(t, "main")

	t.Run("already cancelled skips rev-parse fallback", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		var calls atomic.Int32
		_, err := readRepositoryStatus(ctx, work, func(ctx context.Context, args ...string) (string, error) {
			calls.Add(1)
			return statusStdoutText(ctx, work, args...)
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("calls = %d, want 1 (should not invoke rev-parse on cancelled context)", got)
		}
	})

	t.Run("cancelled during parallel wave exits cleanly", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		_, err := readRepositoryStatus(ctx, work, func(ctx context.Context, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "remote" {
				cancel()
			}
			return statusStdoutText(ctx, work, args...)
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}

func BenchmarkReadRepositoryStatus(b *testing.B) {
	if _, err := exec.LookPath("git"); err != nil {
		b.Skip("git unavailable")
	}

	defaultWork, _ := initRepoWithOrigin(b, "main")
	featureWork, _ := initRepoWithOrigin(b, "main")
	runGitTB(b, featureWork, "checkout", "-b", "feature/bench")
	commitFileTB(b, featureWork, "bench.txt", "bench\n", "bench commit")

	ctx := context.Background()

	b.Run("DefaultBranch/Batched", func(b *testing.B) {
		for b.Loop() {
			if _, err := ReadRepositoryStatus(ctx, defaultWork); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("DefaultBranch/LegacySequential", func(b *testing.B) {
		for b.Loop() {
			if _, err := legacyReadRepositoryStatus(ctx, defaultWork); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("FeatureBranch/Batched", func(b *testing.B) {
		for b.Loop() {
			if _, err := ReadRepositoryStatus(ctx, featureWork); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("FeatureBranch/LegacySequential", func(b *testing.B) {
		for b.Loop() {
			if _, err := legacyReadRepositoryStatus(ctx, featureWork); err != nil {
				b.Fatal(err)
			}
		}
	})
}
