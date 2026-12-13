package workspacefs

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

func waitForSignal(t *testing.T, ch <-chan struct{}, desc string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", desc)
	}
}

func TestSearchEnsureScopedDebounceCoalescesRapidTyping(t *testing.T) {
	var search Search
	search.setDebounce(35 * time.Millisecond)

	var mu sync.Mutex
	var queries []string
	done := make(chan struct{}, 4)

	remote := func(_ context.Context, req api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
		mu.Lock()
		queries = append(queries, req.Query)
		mu.Unlock()
		return api.WorkspaceFileSearchResult{
			Matches: []api.WorkspaceFileSearchResultMatchesItem{
				{Path: "internal/ui/files/" + req.Query + ".go", Type: "file"},
			},
		}, nil
	}
	notify := func() { done <- struct{}{} }

	full := "search_opt"
	for i := 1; i <= len(full); i++ {
		req := api.WorkspaceFileSearchRequest{Query: full[:i], RespectGitignore: true}
		search.EnsureScoped("host/session", "/workspace", 1, req, remote, notify)
		time.Sleep(2 * time.Millisecond)
	}

	waitForSignal(t, done, "debounced scoped search")
	// Allow any stray timer to fire if debounce failed to cancel previous timers.
	time.Sleep(60 * time.Millisecond)

	mu.Lock()
	gotQueries := append([]string(nil), queries...)
	mu.Unlock()
	if !reflect.DeepEqual(gotQueries, []string{full}) {
		t.Fatalf("expected 1 coalesced RPC for %q, got %v", full, gotQueries)
	}
	snap := search.View()
	if snap.Busy || snap.Problem != nil || !reflect.DeepEqual(snap.Paths, []string{"internal/ui/files/" + full + ".go"}) {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}

func TestSearchEnsureScopedCacheHitOnRepeatAndBackspace(t *testing.T) {
	var search Search
	search.setDebounce(20 * time.Millisecond)

	var calls atomic.Int32
	done := make(chan struct{}, 4)
	remote := func(_ context.Context, req api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
		calls.Add(1)
		switch req.Query {
		case "sea":
			return api.WorkspaceFileSearchResult{
				Truncated:  true,
				Incomplete: true,
				Matches: []api.WorkspaceFileSearchResultMatchesItem{
					{Path: "src/search.go", Type: "file"},
					{Path: "src", Type: "directory"},
				},
			}, nil
		case "search":
			return api.WorkspaceFileSearchResult{
				Matches: []api.WorkspaceFileSearchResultMatchesItem{
					{Path: "src/search.go", Type: "file"},
				},
			}, nil
		default:
			return api.WorkspaceFileSearchResult{}, nil
		}
	}
	notify := func() { done <- struct{}{} }

	reqSea := api.WorkspaceFileSearchRequest{Query: "sea", RespectGitignore: true}
	search.EnsureScoped("b1", "/root", 7, reqSea, remote, notify)
	waitForSignal(t, done, "first scoped query")

	reqSearch := api.WorkspaceFileSearchRequest{Query: "search", RespectGitignore: true}
	search.EnsureScoped("b1", "/root", 7, reqSearch, remote, notify)
	waitForSignal(t, done, "second scoped query")

	if got := calls.Load(); got != 2 {
		t.Fatalf("expected 2 RPCs before cache hits, got %d", got)
	}

	// Backspace back to "sea": must hit cache synchronously with 0 new RPCs.
	search.EnsureScoped("b1", "/root", 7, reqSea, remote, notify)
	snap := search.View()
	if snap.Busy {
		t.Fatalf("cache hit should not be busy: %+v", snap)
	}
	if !reflect.DeepEqual(snap.Paths, []string{"src/search.go", "src"}) || !snap.Folders["src"] || !snap.Truncated || !snap.Incomplete {
		t.Fatalf("cache hit lost metadata: %+v", snap)
	}

	// Repeat "search": also hits cache synchronously.
	search.EnsureScoped("b1", "/root", 7, reqSearch, remote, notify)
	snap = search.View()
	if snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"src/search.go"}) || snap.Truncated || snap.Incomplete {
		t.Fatalf("repeat cache hit mismatch: %+v", snap)
	}

	time.Sleep(40 * time.Millisecond)
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected 0 additional RPCs on cache hits, total calls = %d", got)
	}
}

func TestSearchEnsureScopedClearQueryPreservesCacheForSameScope(t *testing.T) {
	var search Search
	search.setDebounce(15 * time.Millisecond)

	var calls atomic.Int32
	done := make(chan struct{}, 2)
	remote := func(_ context.Context, req api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
		calls.Add(1)
		return api.WorkspaceFileSearchResult{
			Matches: []api.WorkspaceFileSearchResultMatchesItem{{Path: "a.go", Type: "file"}},
		}, nil
	}
	notify := func() { done <- struct{}{} }

	req := api.WorkspaceFileSearchRequest{Query: "a", RespectGitignore: true}
	search.EnsureScoped("b1", "/root", 3, req, remote, notify)
	waitForSignal(t, done, "initial scoped query")

	// Matches internal/ui/files/search_options.go when filter is cleared to "".
	search.EnsureHostOnly("b1", "/root", "", nil, nil, false)
	if snap := search.View(); snap.Busy || snap.Total != 0 {
		t.Fatalf("clearing query should reset view: %+v", snap)
	}

	// Re-typing the same query in the same scope hits cache synchronously.
	search.EnsureScoped("b1", "/root", 3, req, remote, notify)
	snap := search.View()
	if snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"a.go"}) {
		t.Fatalf("expected cache hit after clear, got %+v", snap)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 RPC total, got %d", calls.Load())
	}
}

func TestSearchEnsureScopedCacheEvictionErrorsAndScopeInvalidation(t *testing.T) {
	var search Search
	search.setDebounce(0)

	var calls atomic.Int32
	failNext := true
	done := make(chan struct{}, 64)
	remote := func(_ context.Context, req api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
		calls.Add(1)
		if failNext && req.Query == "err-query" {
			return api.WorkspaceFileSearchResult{}, &dsh.HTTPError{Status: http.StatusNotFound}
		}
		return api.WorkspaceFileSearchResult{
			Matches: []api.WorkspaceFileSearchResultMatchesItem{{Path: req.Query + ".go", Type: "file"}},
		}, nil
	}
	notify := func() { done <- struct{}{} }

	// Error responses must not be cached and must still map 404 -> ErrSearchUnavailable.
	errReq := api.WorkspaceFileSearchRequest{Query: "err-query", RespectGitignore: true}
	search.EnsureScoped("b1", "/root", 1, errReq, remote, notify)
	waitForSignal(t, done, "error query")
	if snap := search.View(); !errors.Is(snap.Problem, ErrSearchUnavailable) {
		t.Fatalf("expected ErrSearchUnavailable, got %+v", snap)
	}
	failNext = false
	// Switch away and back; since error was not cached, it must re-issue RPC.
	search.EnsureScoped("b1", "/root", 1, api.WorkspaceFileSearchRequest{Query: "other", RespectGitignore: true}, remote, notify)
	waitForSignal(t, done, "other query")
	search.EnsureScoped("b1", "/root", 1, errReq, remote, notify)
	waitForSignal(t, done, "retried error query")
	if snap := search.View(); snap.Problem != nil || !reflect.DeepEqual(snap.Paths, []string{"err-query.go"}) {
		t.Fatalf("expected recovered result after non-cached error, got %+v", snap)
	}

	// Fill past maxScopedCacheEntries (32) and verify LRU eviction.
	search.Cancel()
	calls.Store(0)
	for i := 0; i < maxScopedCacheEntries+1; i++ {
		q := fmt.Sprintf("q%02d", i)
		search.EnsureScoped("b1", "/root", 1, api.WorkspaceFileSearchRequest{Query: q, RespectGitignore: true}, remote, notify)
		waitForSignal(t, done, "fill cache "+q)
	}
	if calls.Load() != int32(maxScopedCacheEntries+1) {
		t.Fatalf("expected %d RPCs, got %d", maxScopedCacheEntries+1, calls.Load())
	}
	// q01 should still be cached (synchronous hit).
	search.EnsureScoped("b1", "/root", 1, api.WorkspaceFileSearchRequest{Query: "q01", RespectGitignore: true}, remote, notify)
	if snap := search.View(); snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"q01.go"}) {
		t.Fatalf("expected q01 cache hit, got %+v", snap)
	}
	// q00 was evicted as LRU, so it must trigger a new RPC.
	search.EnsureScoped("b1", "/root", 1, api.WorkspaceFileSearchRequest{Query: "q00", RespectGitignore: true}, remote, notify)
	waitForSignal(t, done, "evicted q00 refetch")
	if calls.Load() != int32(maxScopedCacheEntries+2) {
		t.Fatalf("expected q00 to be evicted and refetched, calls = %d", calls.Load())
	}

	// Scope change (e.g. IncludeHidden or generation) invalidates cache.
	before := calls.Load()
	search.EnsureScoped("b1", "/root", 2, api.WorkspaceFileSearchRequest{Query: "q00", RespectGitignore: true}, remote, notify)
	waitForSignal(t, done, "generation change")
	if calls.Load() != before+1 {
		t.Fatalf("generation change must invalidate cache")
	}

	before = calls.Load()
	search.EnsureScoped("b1", "/root", 2, api.WorkspaceFileSearchRequest{Query: "q00", IncludeHidden: true, RespectGitignore: true}, remote, notify)
	waitForSignal(t, done, "hidden option change")
	if calls.Load() != before+1 {
		t.Fatalf("search option change must invalidate cache")
	}

	// Cancel clears cache.
	before = calls.Load()
	search.Cancel()
	search.EnsureScoped("b1", "/root", 2, api.WorkspaceFileSearchRequest{Query: "q00", IncludeHidden: true, RespectGitignore: true}, remote, notify)
	waitForSignal(t, done, "post-cancel query")
	if calls.Load() != before+1 {
		t.Fatalf("Cancel must invalidate cache")
	}
}

func TestSearchEnsureHostOnlyIndexesOnceAndFiltersInMemory(t *testing.T) {
	t.Run("remote_host_only", func(t *testing.T) {
		var search Search
		search.setDebounce(20 * time.Millisecond)

		var listCalls atomic.Int32
		done := make(chan struct{}, 4)
		remote := func(_ context.Context, rel string) ([]Entry, error) {
			listCalls.Add(1)
			switch rel {
			case "":
				return []Entry{
					{Name: "src", IsDir: true},
					{Name: "README.md"},
				}, nil
			case "src":
				return []Entry{
					{Name: "search_options.go"},
					{Name: "explorer.go"},
					{Name: "files.go"},
				}, nil
			default:
				return nil, nil
			}
		}
		notify := func() { done <- struct{}{} }

		search.EnsureHostOnly("b1", "/remote-root", "s", remote, notify, true)
		waitForSignal(t, done, "initial hostOnly index")

		initialCalls := listCalls.Load()
		if initialCalls != 2 {
			t.Fatalf("expected 2 directory list calls (root + src), got %d", initialCalls)
		}
		snap := search.View()
		if snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"src/explorer.go", "src/files.go", "src/search_options.go"}) {
			t.Fatalf("unexpected initial hits: %+v", snap)
		}

		// Subsequent typing and backspacing must filter synchronously in memory with 0 new lister calls.
		for _, tc := range []struct {
			query string
			want  []string
		}{
			{"sopt", []string{"src/search_options.go"}},
			{"src/file", []string{"src/files.go"}},
			{"rm", []string{"README.md"}},
			{"sopt", []string{"src/search_options.go"}},
			{"@./", []string{"README.md", "src/explorer.go", "src/files.go", "src/search_options.go"}},
		} {
			search.EnsureHostOnly("b1", "/remote-root", tc.query, remote, notify, true)
			snap = search.View()
			if snap.Busy {
				t.Fatalf("indexed hostOnly query %q should not be busy", tc.query)
			}
			if !reflect.DeepEqual(snap.Paths, tc.want) {
				t.Fatalf("query %q: got %v, want %v", tc.query, snap.Paths, tc.want)
			}
		}
		if listCalls.Load() != initialCalls {
			t.Fatalf("expected 0 additional remote list calls after indexing, got %d -> %d", initialCalls, listCalls.Load())
		}

		// Cancel clears the path index cache and forces a fresh walk on the next query.
		search.Cancel()
		search.EnsureHostOnly("b1", "/remote-root", "sopt", remote, notify, true)
		waitForSignal(t, done, "post-cancel hostOnly re-walk")
		if listCalls.Load() != initialCalls*2 {
			t.Fatalf("expected re-walk after Cancel, got %d calls (want %d)", listCalls.Load(), initialCalls*2)
		}
		if snap = search.View(); snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"src/search_options.go"}) {
			t.Fatalf("unexpected post-cancel hits: %+v", snap)
		}
	})

	t.Run("local_workspace_parity", func(t *testing.T) {
		root := gitIsolatedRoot(t)
		if err := os.MkdirAll(filepath.Join(root, "pkg", "ui"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, rel := range []string{"pkg/ui/explorer.go", "pkg/ui/search_options.go", "notes.txt"} {
			if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		var search Search
		search.setDebounce(15 * time.Millisecond)
		done := make(chan struct{}, 2)
		search.Ensure("local", root, "pkg", nil, func() { done <- struct{}{} })
		waitForSignal(t, done, "local index build")

		// Add a new file on disk after indexing: cached search should still use the in-memory index until Cancel().
		if err := os.WriteFile(filepath.Join(root, "pkg", "ui", "added_after.go"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		search.Ensure("local", root, "added_after", nil, func() { done <- struct{}{} })
		if snap := search.View(); snap.Busy || len(snap.Paths) != 0 {
			t.Fatalf("expected in-memory cache hit without disk re-walk, got %+v", snap)
		}

		// Verify parity with SearchRelPaths for existing files.
		want, err := SearchRelPaths(context.Background(), root, "ui/so", nil)
		if err != nil {
			t.Fatal(err)
		}
		search.Ensure("local", root, "ui/so", nil, nil)
		if snap := search.View(); snap.Busy || !reflect.DeepEqual(snap.Paths, want) {
			t.Fatalf("local cached filter mismatch: got %v, want %v", snap.Paths, want)
		}

		// After Cancel(), fresh walk sees added_after.go.
		search.Cancel()
		search.Ensure("local", root, "added_after", nil, func() { done <- struct{}{} })
		waitForSignal(t, done, "local post-cancel re-walk")
		if snap := search.View(); snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"pkg/ui/added_after.go"}) {
			t.Fatalf("expected fresh walk after Cancel to find added_after.go, got %+v", snap)
		}
	})
}

func TestSearchEnsureHostOnlyUpdatesQueryWhileIndexLoading(t *testing.T) {
	var search Search
	search.setDebounce(10 * time.Millisecond)

	var walkCalls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{}, 4)

	remote := func(ctx context.Context, rel string) ([]Entry, error) {
		if rel == "" {
			walkCalls.Add(1)
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []Entry{
				{Name: "alpha.go"},
				{Name: "alphabet.go"},
				{Name: "beta.go"},
			}, nil
		}
		return nil, nil
	}
	notify := func() { done <- struct{}{} }

	search.EnsureHostOnly("b1", "/remote", "a", remote, notify, true)
	waitForSignal(t, started, "in-flight index walk start")

	// While the walk is running, user keeps typing in the same scope.
	// This must NOT cancel or restart the walk.
	search.EnsureHostOnly("b1", "/remote", "alp", remote, notify, true)
	search.EnsureHostOnly("b1", "/remote", "alphabet", remote, notify, true)

	close(release)
	waitForSignal(t, done, "in-flight index walk completion")

	if got := walkCalls.Load(); got != 1 {
		t.Fatalf("expected 1 walk while typing during load, got %d", got)
	}
	snap := search.View()
	if snap.Busy || snap.Problem != nil || !reflect.DeepEqual(snap.Paths, []string{"alphabet.go"}) {
		t.Fatalf("expected results filtered by latest query 'alphabet', got %+v", snap)
	}
}

func TestSearchCancelStopsPendingDebounceTimer(t *testing.T) {
	var search Search
	search.setDebounce(40 * time.Millisecond)

	var rpcCalls atomic.Int32
	var listCalls atomic.Int32

	search.EnsureScoped("b1", "/root", 1, api.WorkspaceFileSearchRequest{Query: "abc"}, func(context.Context, api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
		rpcCalls.Add(1)
		return api.WorkspaceFileSearchResult{}, nil
	}, nil)
	search.Cancel()

	search.EnsureHostOnly("b1", "/root", "abc", func(context.Context, string) ([]Entry, error) {
		listCalls.Add(1)
		return nil, nil
	}, nil, true)
	search.Cancel()

	time.Sleep(80 * time.Millisecond)
	if rpcCalls.Load() != 0 || listCalls.Load() != 0 {
		t.Fatalf("Cancel failed to stop pending debounce timers: rpc=%d list=%d", rpcCalls.Load(), listCalls.Load())
	}
}

func TestSearchInvalidateIndexRefreshesHostOnlyAndScoped(t *testing.T) {
	t.Run("host_only_discovers_created_and_deleted_files", func(t *testing.T) {
		var search Search
		search.setDebounce(0)

		var mu sync.Mutex
		files := []Entry{{Name: "old.go"}}
		var walks atomic.Int32
		done := make(chan struct{}, 8)
		remote := func(_ context.Context, rel string) ([]Entry, error) {
			if rel != "" {
				return nil, nil
			}
			walks.Add(1)
			mu.Lock()
			out := append([]Entry(nil), files...)
			mu.Unlock()
			return out, nil
		}
		notify := func() { done <- struct{}{} }

		search.EnsureHostOnly("b1", "/root", "go", remote, notify, true)
		waitForSignal(t, done, "initial index")
		if snap := search.View(); !reflect.DeepEqual(snap.Paths, []string{"old.go"}) {
			t.Fatalf("unexpected initial hits: %+v", snap)
		}

		// Mutate workspace entries and invalidate index.
		mu.Lock()
		files = []Entry{{Name: "created.go"}}
		mu.Unlock()
		search.InvalidateIndex()

		// View preserves previous hits until the next Ensure triggers a fresh walk.
		if snap := search.View(); !reflect.DeepEqual(snap.Paths, []string{"old.go"}) {
			t.Fatalf("InvalidateIndex should not flash empty snapshot before re-query: %+v", snap)
		}

		// Re-running the same active query re-walks and sees created.go (and drops old.go).
		search.EnsureHostOnly("b1", "/root", "go", remote, notify, true)
		waitForSignal(t, done, "post-invalidate re-walk")
		if walks.Load() != 2 {
			t.Fatalf("expected 2 walks after InvalidateIndex, got %d", walks.Load())
		}
		if snap := search.View(); snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"created.go"}) {
			t.Fatalf("expected refreshed hits [created.go], got %+v", snap)
		}
	})

	t.Run("scoped_cache_invalidated_with_unchanged_generation", func(t *testing.T) {
		var search Search
		search.setDebounce(0)

		var calls atomic.Int32
		done := make(chan struct{}, 4)
		remote := func(_ context.Context, req api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
			n := calls.Add(1)
			name := "v1.go"
			if n > 1 {
				name = "v2.go"
			}
			return api.WorkspaceFileSearchResult{
				Matches: []api.WorkspaceFileSearchResultMatchesItem{{Path: name, Type: "file"}},
			}, nil
		}
		notify := func() { done <- struct{}{} }

		req := api.WorkspaceFileSearchRequest{Query: "v", RespectGitignore: true}
		search.EnsureScoped("b1", "/root", 5, req, remote, notify)
		waitForSignal(t, done, "initial scoped")
		if snap := search.View(); !reflect.DeepEqual(snap.Paths, []string{"v1.go"}) {
			t.Fatalf("unexpected initial scoped hits: %+v", snap)
		}

		search.InvalidateIndex()
		search.EnsureScoped("b1", "/root", 5, req, remote, notify)
		waitForSignal(t, done, "post-invalidate scoped")
		if calls.Load() != 2 {
			t.Fatalf("expected 2 RPC calls after InvalidateIndex, got %d", calls.Load())
		}
		if snap := search.View(); snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"v2.go"}) {
			t.Fatalf("expected refreshed scoped hits [v2.go], got %+v", snap)
		}
	})
}

func TestSearchHostOnlyTTLExpiryAndEmptyQueryRefresh(t *testing.T) {
	var search Search
	search.setDebounce(0)
	search.setCacheTTL(5*time.Second, 5*time.Second)

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	search.setClock(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var mu sync.Mutex
	files := []Entry{{Name: "alpha.go"}}
	var walks atomic.Int32
	done := make(chan struct{}, 8)
	remote := func(_ context.Context, rel string) ([]Entry, error) {
		if rel != "" {
			return nil, nil
		}
		walks.Add(1)
		mu.Lock()
		out := append([]Entry(nil), files...)
		mu.Unlock()
		return out, nil
	}
	notify := func() { done <- struct{}{} }

	// Build initial index.
	search.EnsureHostOnly("b1", "/root", "a", remote, notify, true)
	waitForSignal(t, done, "initial index")
	if walks.Load() != 1 {
		t.Fatalf("expected 1 walk, got %d", walks.Load())
	}

	// Clearing query to "" marks index for refresh on next search even within TTL.
	mu.Lock()
	files = []Entry{{Name: "alpha.go"}, {Name: "added_on_clear.go"}}
	mu.Unlock()
	search.EnsureHostOnly("b1", "/root", "", remote, notify, true)
	advance(1 * time.Second)

	search.EnsureHostOnly("b1", "/root", "added", remote, notify, true)
	waitForSignal(t, done, "refresh after empty query")
	if walks.Load() != 2 {
		t.Fatalf("expected background refresh walk after empty-query transition, got %d", walks.Load())
	}
	if snap := search.View(); snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"added_on_clear.go"}) {
		t.Fatalf("expected newly created file after empty-query refresh, got %+v", snap)
	}

	// Advancing past TTL triggers a fresh walk on the next query change.
	mu.Lock()
	files = []Entry{{Name: "alpha.go"}, {Name: "after_ttl.go"}}
	mu.Unlock()
	advance(6 * time.Second)

	search.EnsureHostOnly("b1", "/root", "after", remote, notify, true)
	waitForSignal(t, done, "refresh after TTL expiry")
	if walks.Load() != 3 {
		t.Fatalf("expected re-walk after TTL expiry, got %d", walks.Load())
	}
	if snap := search.View(); snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"after_ttl.go"}) {
		t.Fatalf("expected newly created file after TTL expiry, got %+v", snap)
	}
}

func TestSearchEnsureScopedTTLExpiryRefetchesWithSameGeneration(t *testing.T) {
	var search Search
	search.setDebounce(0)
	search.setCacheTTL(5*time.Second, 5*time.Second)

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	search.setClock(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var calls atomic.Int32
	done := make(chan struct{}, 8)
	remote := func(_ context.Context, req api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
		n := calls.Add(1)
		return api.WorkspaceFileSearchResult{
			Matches: []api.WorkspaceFileSearchResultMatchesItem{{Path: fmt.Sprintf("%s_%d.go", req.Query, n), Type: "file"}},
		}, nil
	}
	notify := func() { done <- struct{}{} }

	reqA := api.WorkspaceFileSearchRequest{Query: "item", RespectGitignore: true}
	reqB := api.WorkspaceFileSearchRequest{Query: "other", RespectGitignore: true}

	search.EnsureScoped("b1", "/root", 9, reqA, remote, notify)
	waitForSignal(t, done, "initial scoped A")
	search.EnsureScoped("b1", "/root", 9, reqB, remote, notify)
	waitForSignal(t, done, "initial scoped B")

	// Within TTL, returning to reqA hits cache synchronously.
	advance(2 * time.Second)
	search.EnsureScoped("b1", "/root", 9, reqA, remote, notify)
	if snap := search.View(); snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"item_1.go"}) || calls.Load() != 2 {
		t.Fatalf("expected cache hit within TTL, got %+v calls=%d", snap, calls.Load())
	}

	// Switch away, advance past TTL, and return to reqA with the same generation: must refetch.
	search.EnsureScoped("b1", "/root", 9, reqB, remote, notify)
	advance(6 * time.Second)
	search.EnsureScoped("b1", "/root", 9, reqA, remote, notify)
	waitForSignal(t, done, "scoped A refetch after TTL")
	if calls.Load() != 3 {
		t.Fatalf("expected refetch after scoped TTL expiry, got %d calls", calls.Load())
	}
	if snap := search.View(); snap.Busy || !reflect.DeepEqual(snap.Paths, []string{"item_3.go"}) {
		t.Fatalf("expected fresh scoped result after TTL, got %+v", snap)
	}
}

func BenchmarkSearchEnsureScopedRapidTyping10Chars(b *testing.B) {
	const full = "search_opt"
	var totalRPCs atomic.Int64
	remote := func(_ context.Context, req api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
		totalRPCs.Add(1)
		return api.WorkspaceFileSearchResult{
			Matches: []api.WorkspaceFileSearchResultMatchesItem{{Path: "internal/ui/files/search_options.go", Type: "file"}},
		}, nil
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var search Search
		search.setDebounce(5 * time.Millisecond)
		done := make(chan struct{}, 1)
		notify := func() { done <- struct{}{} }
		for c := 1; c <= len(full); c++ {
			search.EnsureScoped("b1", "/root", 1, api.WorkspaceFileSearchRequest{Query: full[:c], RespectGitignore: true}, remote, notify)
		}
		<-done
		search.Cancel()
	}
	b.StopTimer()
	b.ReportMetric(float64(totalRPCs.Load())/float64(b.N), "rpcs/op")
}

func BenchmarkSearchEnsureHostOnlyRapidTyping10Chars(b *testing.B) {
	const full = "search_opt"
	var totalWalks atomic.Int64
	entries := make([]Entry, 0, 200)
	for i := 0; i < 199; i++ {
		entries = append(entries, Entry{Name: fmt.Sprintf("file_%03d.go", i)})
	}
	entries = append(entries, Entry{Name: "search_options.go"})

	remote := func(_ context.Context, rel string) ([]Entry, error) {
		if rel == "" {
			totalWalks.Add(1)
			return entries, nil
		}
		return nil, nil
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var search Search
		search.setDebounce(0)
		done := make(chan struct{}, 1)
		notify := func() { done <- struct{}{} }
		// First keystroke builds index, remaining 9 keystrokes filter in memory.
		search.EnsureHostOnly("b1", "/root", full[:1], remote, notify, true)
		<-done
		for c := 2; c <= len(full); c++ {
			search.EnsureHostOnly("b1", "/root", full[:c], remote, notify, true)
		}
		search.Cancel()
	}
	b.StopTimer()
	b.ReportMetric(float64(totalWalks.Load())/float64(b.N), "walks/op")
}
