package workspacefs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// buildSimulatedRemoteTree creates a deterministic 64-directory tree (root + 7
// top-level dirs * 9 subdirs = 64 directories total, or 64 subdirectories under
// root) with mixed-case files, dotfiles, ignored .git dirs, and Other entries.
func buildSimulatedRemoteTree(dirCount int) map[string][]Entry {
	tree := make(map[string][]Entry, dirCount+1)
	// Build a 2-level hierarchy: 8 top-level dirs, each with 7 child dirs
	// (8 + 56 = 64 subdirectories + root = 65 total directories).
	const topDirs = 8
	perTop := (dirCount - topDirs) / topDirs
	rem := (dirCount - topDirs) % topDirs

	rootEntries := []Entry{
		{Name: "README.md"},
		{Name: ".env"},
		{Name: ".git", IsDir: true},
		{Name: "socket", Other: true},
	}
	for i := 0; i < topDirs; i++ {
		top := fmt.Sprintf("pkg%02d", i)
		rootEntries = append(rootEntries, Entry{Name: top, IsDir: true})
		children := perTop
		if i < rem {
			children++
		}
		topEntries := []Entry{
			{Name: fmt.Sprintf("Main%02d.go", i)},
			{Name: fmt.Sprintf("helper_%02d.go", i)},
		}
		for j := 0; j < children; j++ {
			subName := fmt.Sprintf("sub%02d", j)
			subRel := top + "/" + subName
			topEntries = append(topEntries, Entry{Name: subName, IsDir: true})
			tree[subRel] = []Entry{
				{Name: fmt.Sprintf("file_%02d_%02d.go", i, j)},
				{Name: fmt.Sprintf("notes_%02d_%02d.md", i, j)},
				{Name: ".hidden"},
			}
		}
		tree[top] = topEntries
	}
	tree[""] = rootEntries
	return tree
}

func sequentialRemoteWalkReference(ctx context.Context, tree map[string][]Entry, needle string, includeDirs bool) ([]string, error) {
	var out []string
	pending := []string{""}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rel := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entries, err := validatedEntries(tree[rel])
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.Other {
				continue
			}
			path := entry.Name
			if rel != "" {
				path = rel + "/" + entry.Name
			}
			if entry.IsDir {
				pending = append(pending, path)
			}
			if (includeDirs || !entry.IsDir) && matchesFileSearch(path, needle) {
				out = append(out, path)
			}
		}
	}
	sortPaths(out)
	return out, nil
}

func TestRemoteWalkConcurrentMatchesSequentialAndBoundsWorkers(t *testing.T) {
	tree := buildSimulatedRemoteTree(64)
	want, err := sequentialRemoteWalkReference(context.Background(), tree, "", false)
	if err != nil {
		t.Fatal(err)
	}

	var (
		rpcCalls    atomic.Int64
		inFlight    atomic.Int64
		maxInFlight atomic.Int64
	)
	remote := func(ctx context.Context, rel string) ([]Entry, error) {
		rpcCalls.Add(1)
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer inFlight.Add(-1)
		// Small sleep so workers overlap and exercise bounded concurrency.
		select {
		case <-time.After(2 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return tree[rel], nil
	}

	got, err := walkRelPathsWithSource(context.Background(), "remote-root", "", remote, false, true)
	if err != nil {
		t.Fatalf("concurrent remote walk failed: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("concurrent remote walk mismatch:\n got len=%d\nwant len=%d", len(got), len(want))
	}
	if calls := rpcCalls.Load(); calls != int64(len(tree)) {
		t.Fatalf("rpc calls = %d, want %d", calls, len(tree))
	}
	if peak := maxInFlight.Load(); peak < 2 || peak > remoteWalkWorkers {
		t.Fatalf("max concurrent RPCs = %d, want in [2, %d]", peak, remoteWalkWorkers)
	}
}

func TestRemoteWalkConcurrentStopsOnFirstFatalError(t *testing.T) {
	tree := buildSimulatedRemoteTree(64)
	boom := errors.New("host rpc failed")
	var rpcCalls atomic.Int64

	remote := func(ctx context.Context, rel string) ([]Entry, error) {
		rpcCalls.Add(1)
		if rel == "pkg03" {
			return nil, boom
		}
		select {
		case <-time.After(5 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return tree[rel], nil
	}

	_, err := walkRelPathsWithSource(context.Background(), "remote-root", "", remote, false, true)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	if calls := rpcCalls.Load(); calls >= int64(len(tree)) {
		t.Fatalf("expected early abort on fatal error, got %d/%d calls", calls, len(tree))
	}
}

func TestRemoteWalkConcurrentHonorsContextCancellation(t *testing.T) {
	tree := buildSimulatedRemoteTree(64)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var started atomic.Int64
	remote := func(callCtx context.Context, rel string) ([]Entry, error) {
		if rel != "" && started.Add(1) == 2 {
			cancel()
		}
		if rel == "" {
			return tree[rel], nil
		}
		select {
		case <-time.After(50 * time.Millisecond):
			return tree[rel], nil
		case <-callCtx.Done():
			return nil, callCtx.Err()
		}
	}

	_, err := walkRelPathsWithSource(ctx, "remote-root", "", remote, false, true)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestSearchCachesIndexAcrossMultiKeystrokeQueries(t *testing.T) {
	tree := buildSimulatedRemoteTree(64)
	var rpcCalls atomic.Int64
	remote := func(ctx context.Context, rel string) ([]Entry, error) {
		rpcCalls.Add(1)
		return tree[rel], nil
	}

	var search Search
	done := make(chan struct{}, 4)
	notify := func() { done <- struct{}{} }

	queries := []string{"m", "ma", "mai", "main", "main0"}
	search.EnsureHostOnly("host/s1", "/remote", queries[0], remote, notify, true)
	<-done

	initialCalls := rpcCalls.Load()
	if initialCalls != int64(len(tree)) {
		t.Fatalf("initial walk rpc calls = %d, want %d", initialCalls, len(tree))
	}

	for _, q := range queries[1:] {
		search.EnsureHostOnly("host/s1", "/remote", q, remote, notify, true)
		snap := search.View()
		if snap.Busy {
			t.Fatalf("query %q unexpectedly busy on warm cache", q)
		}
		want, err := sequentialRemoteWalkReference(context.Background(), tree, normalizeFileSearch(q), false)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Total != len(want) || !slices.Equal(snap.Paths, want[:min(len(want), SearchPageSize)]) {
			t.Fatalf("query %q mismatch: got total=%d paths=%v, want total=%d", q, snap.Total, snap.Paths, len(want))
		}
	}

	if afterCalls := rpcCalls.Load(); afterCalls != initialCalls {
		t.Fatalf("subsequent keystrokes triggered extra RPCs: before=%d after=%d", initialCalls, afterCalls)
	}
}

func TestSearchCachesLocalIndexAcrossKeystrokes(t *testing.T) {
	root := gitIsolatedRoot(t)
	for _, rel := range []string{"main.go", "cmd/main_test.go", "pkg/util.go", "README.md"} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var search Search
	done := make(chan struct{}, 2)
	search.Ensure("local/s1", root, "m", nil, func() { done <- struct{}{} })
	<-done

	// Add a new file on disk after the index is cached; subsequent queries within
	// TTL must serve from the cached index without re-walking disk.
	if err := os.WriteFile(filepath.Join(root, "main_added_after_cache.go"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, q := range []string{"ma", "mai", "main", "main."} {
		search.Ensure("local/s1", root, q, nil, nil)
		snap := search.View()
		if snap.Busy {
			t.Fatalf("local query %q unexpectedly busy", q)
		}
		if slices.Contains(snap.Paths, "main_added_after_cache.go") {
			t.Fatalf("local query %q re-walked disk instead of using warm cache", q)
		}
	}

	snap := search.View()
	if !slices.Equal(snap.Paths, []string{"cmd/main_test.go", "main.go"}) {
		t.Fatalf("final local query paths = %v, want [cmd/main_test.go main.go]", snap.Paths)
	}
}

func TestSearchQueryEditDuringInFlightWalkDoesNotCancel(t *testing.T) {
	walkStarted := make(chan struct{})
	release := make(chan struct{})
	var rootCalls atomic.Int64
	var cancelled atomic.Bool

	remote := func(ctx context.Context, rel string) ([]Entry, error) {
		if rel == "" {
			if rootCalls.Add(1) == 1 {
				close(walkStarted)
			}
			select {
			case <-release:
			case <-ctx.Done():
				cancelled.Store(true)
				return nil, ctx.Err()
			}
			return []Entry{
				{Name: "main.go"},
				{Name: "manager.go"},
				{Name: "readme.md"},
			}, nil
		}
		return nil, nil
	}

	var search Search
	done := make(chan struct{}, 2)
	notify := func() { done <- struct{}{} }

	search.EnsureHostOnly("host/s1", "/remote", "m", remote, notify, true)
	<-walkStarted

	// Update query several times while the initial walk is still in flight.
	search.EnsureHostOnly("host/s1", "/remote", "ma", remote, notify, true)
	search.EnsureHostOnly("host/s1", "/remote", "main", remote, notify, true)

	if snap := search.View(); !snap.Busy {
		t.Fatalf("expected Busy=true while walk is in flight: %+v", snap)
	}

	close(release)
	<-done

	if cancelled.Load() {
		t.Fatal("in-flight walk was unexpectedly cancelled on query edit")
	}
	if calls := rootCalls.Load(); calls != 1 {
		t.Fatalf("walk count = %d, want 1", calls)
	}
	snap := search.View()
	if snap.Busy || snap.Error != "" || !slices.Equal(snap.Paths, []string{"main.go"}) {
		t.Fatalf("expected latest query results [main.go], got %+v", snap)
	}
}

func TestSearchClearRetainsWarmIndexAndCancelOrSwitchInvalidates(t *testing.T) {
	var rootCalls atomic.Int64
	var version atomic.Int64
	version.Store(1)

	remote := func(ctx context.Context, rel string) ([]Entry, error) {
		if rel == "" {
			rootCalls.Add(1)
			v := version.Load()
			return []Entry{
				{Name: fmt.Sprintf("alpha_v%d.go", v)},
				{Name: fmt.Sprintf("beta_v%d.go", v)},
			}, nil
		}
		return nil, nil
	}

	var search Search
	done := make(chan struct{}, 4)
	notify := func() { done <- struct{}{} }

	// 1. Initial walk populates cache.
	search.EnsureHostOnly("host/s1", "/remote-a", "alpha", remote, notify, true)
	<-done
	if rootCalls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", rootCalls.Load())
	}

	// 2. Clearing query sets Busy=false, Total=0, while retaining warm index.
	search.EnsureHostOnly("host/s1", "/remote-a", "", remote, notify, true)
	if snap := search.View(); snap.Busy || snap.Total != 0 || len(snap.Paths) != 0 {
		t.Fatalf("clear snapshot = %+v, want empty non-busy", snap)
	}
	version.Store(2)
	search.EnsureHostOnly("host/s1", "/remote-a", "beta", remote, notify, true)
	if snap := search.View(); snap.Busy || !slices.Equal(snap.Paths, []string{"beta_v1.go"}) {
		t.Fatalf("post-clear query should reuse warm index, got %+v", snap)
	}
	if rootCalls.Load() != 1 {
		t.Fatalf("calls after clear+reuse = %d, want 1", rootCalls.Load())
	}

	// 3. Cancel() invalidates the cached index and forces a fresh walk.
	search.Cancel()
	if snap := search.View(); snap.Busy || snap.Total != 0 {
		t.Fatalf("cancel snapshot = %+v, want empty non-busy", snap)
	}
	search.EnsureHostOnly("host/s1", "/remote-a", "beta", remote, notify, true)
	<-done
	if rootCalls.Load() != 2 {
		t.Fatalf("calls after Cancel = %d, want 2", rootCalls.Load())
	}
	if snap := search.View(); !slices.Equal(snap.Paths, []string{"beta_v2.go"}) {
		t.Fatalf("post-cancel snapshot = %+v, want [beta_v2.go]", snap)
	}

	// 4. Switching binding invalidates the cached index.
	version.Store(3)
	search.EnsureHostOnly("host/s2", "/remote-a", "beta", remote, notify, true)
	<-done
	if rootCalls.Load() != 3 {
		t.Fatalf("calls after binding switch = %d, want 3", rootCalls.Load())
	}
	if snap := search.View(); !slices.Equal(snap.Paths, []string{"beta_v3.go"}) {
		t.Fatalf("post-binding-switch snapshot = %+v, want [beta_v3.go]", snap)
	}

	// 5. Switching root invalidates the cached index.
	version.Store(4)
	search.EnsureHostOnly("host/s2", "/remote-b", "beta", remote, notify, true)
	<-done
	if rootCalls.Load() != 4 {
		t.Fatalf("calls after root switch = %d, want 4", rootCalls.Load())
	}
	if snap := search.View(); !slices.Equal(snap.Paths, []string{"beta_v4.go"}) {
		t.Fatalf("post-root-switch snapshot = %+v, want [beta_v4.go]", snap)
	}

	// 6. Switching hostOnly invalidates the cached index.
	version.Store(5)
	search.EnsureHostOnly("host/s2", "/remote-b", "beta", remote, notify, false)
	<-done
	if rootCalls.Load() != 5 {
		t.Fatalf("calls after hostOnly switch = %d, want 5", rootCalls.Load())
	}
}

func TestSearchIndexExpiresAfterTTL(t *testing.T) {
	var (
		mu      sync.Mutex
		nowTime = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	)
	advance := func(d time.Duration) {
		mu.Lock()
		nowTime = nowTime.Add(d)
		mu.Unlock()
	}

	var calls atomic.Int64
	remote := func(ctx context.Context, rel string) ([]Entry, error) {
		if rel == "" {
			n := calls.Add(1)
			return []Entry{{Name: fmt.Sprintf("file_v%d.go", n)}}, nil
		}
		return nil, nil
	}

	search := Search{
		now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return nowTime
		},
		indexTTL: 30 * time.Second,
	}
	done := make(chan struct{}, 2)
	notify := func() { done <- struct{}{} }

	search.EnsureHostOnly("host/s1", "/remote", "file", remote, notify, true)
	<-done
	if calls.Load() != 1 {
		t.Fatalf("initial calls = %d, want 1", calls.Load())
	}

	// Before TTL expiry, warm cache is reused.
	advance(29 * time.Second)
	search.EnsureHostOnly("host/s1", "/remote", "file_v", remote, notify, true)
	if calls.Load() != 1 {
		t.Fatalf("calls before TTL expiry = %d, want 1", calls.Load())
	}
	if snap := search.View(); !slices.Equal(snap.Paths, []string{"file_v1.go"}) {
		t.Fatalf("before TTL expiry paths = %+v, want [file_v1.go]", snap.Paths)
	}

	// After TTL expiry, next Ensure triggers a fresh walk.
	advance(2 * time.Second)
	search.EnsureHostOnly("host/s1", "/remote", "file_v", remote, notify, true)
	<-done
	if calls.Load() != 2 {
		t.Fatalf("calls after TTL expiry = %d, want 2", calls.Load())
	}
	if snap := search.View(); !slices.Equal(snap.Paths, []string{"file_v2.go"}) {
		t.Fatalf("after TTL expiry paths = %+v, want [file_v2.go]", snap.Paths)
	}
}

// BenchmarkSearchMultiKeystrokeRemote compares before (sequential uncached
// per-keystroke remote DFS) against after (cached Search index + bounded
// parallel remote walk) on a 64-directory simulated remote tree with artificial
// per-RPC latency.
func BenchmarkSearchMultiKeystrokeRemote(b *testing.B) {
	tree := buildSimulatedRemoteTree(64)
	queries := []string{"m", "ma", "mai", "main", "main0"}
	const rpcDelay = 500 * time.Microsecond

	b.Run("BeforeSequentialUncached", func(b *testing.B) {
		var totalRPCs atomic.Int64
		remote := func(ctx context.Context, rel string) ([]Entry, error) {
			totalRPCs.Add(1)
			time.Sleep(rpcDelay)
			return tree[rel], nil
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			for _, q := range queries {
				// Sequential uncached DFS per keystroke (previous behavior).
				var out []string
				pending := []string{""}
				needle := normalizeFileSearch(q)
				for len(pending) > 0 {
					rel := pending[len(pending)-1]
					pending = pending[:len(pending)-1]
					entries, err := remote(context.Background(), rel)
					if err != nil {
						b.Fatal(err)
					}
					entries, err = validatedEntries(entries)
					if err != nil {
						b.Fatal(err)
					}
					for _, entry := range entries {
						if entry.Other {
							continue
						}
						path := entry.Name
						if rel != "" {
							path = rel + "/" + entry.Name
						}
						if entry.IsDir {
							pending = append(pending, path)
						}
						if !entry.IsDir && matchesFileSearch(path, needle) {
							out = append(out, path)
						}
					}
				}
				sortPaths(out)
				if len(out) == 0 {
					b.Fatalf("expected matches for %q", q)
				}
			}
		}
		b.StopTimer()
		b.ReportMetric(float64(totalRPCs.Load())/float64(b.N), "rpcs/op")
	})

	b.Run("AfterCachedParallel", func(b *testing.B) {
		var totalRPCs atomic.Int64
		remote := func(ctx context.Context, rel string) ([]Entry, error) {
			totalRPCs.Add(1)
			time.Sleep(rpcDelay)
			return tree[rel], nil
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var search Search
			done := make(chan struct{}, 1)
			notify := func() { done <- struct{}{} }
			search.EnsureHostOnly("host/bench", "/remote", queries[0], remote, notify, true)
			<-done
			for _, q := range queries[1:] {
				search.EnsureHostOnly("host/bench", "/remote", q, remote, notify, true)
			}
			if snap := search.View(); snap.Total == 0 {
				b.Fatalf("expected matches for %q", queries[len(queries)-1])
			}
		}
		b.StopTimer()
		b.ReportMetric(float64(totalRPCs.Load())/float64(b.N), "rpcs/op")
	})
}
