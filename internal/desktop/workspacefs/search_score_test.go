package workspacefs

import "testing"

func TestScoreFileSearchRanking(t *testing.T) {
	t.Run("exact basename beats prefix beats substring beats scattered", func(t *testing.T) {
		exact, ok1 := ScoreFileSearch("internal/ui/files/tabs.go", "tabs.go")
		prefix, ok2 := ScoreFileSearch("internal/ui/files/tabs_test.go", "tabs.go")
		substr, ok3 := ScoreFileSearch("internal/ui/files/my_tabs.go", "tabs.go")
		scattered, ok4 := ScoreFileSearch("internal/tools/alpha/beta/s.go_helper.txt", "tabs.go")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			t.Fatalf("expected all candidates to match: ok=(%v,%v,%v,%v)", ok1, ok2, ok3, ok4)
		}
		if !(exact > substr && exact > prefix && substr > scattered) {
			t.Fatalf("unexpected score ordering: exact=%d substr=%d prefix=%d scattered=%d", exact, substr, prefix, scattered)
		}
	})

	t.Run("boundary acronym wpc beats scattered subsequence", func(t *testing.T) {
		boundary, ok1 := ScoreFileSearch("internal/ui/frame/workspace_page_commands.go", "wpc")
		scattered, ok2 := ScoreFileSearch("internal/ui/frame/raw_helper_cache.go", "wpc")
		if !ok1 || !ok2 {
			t.Fatalf("expected both to match: ok=(%v,%v)", ok1, ok2)
		}
		if boundary <= scattered {
			t.Fatalf("expected boundary match (%d) > scattered match (%d)", boundary, scattered)
		}
	})

	t.Run("shorter path wins tie", func(t *testing.T) {
		shortScore, ok1 := ScoreFileSearch("main.go", "main")
		longScore, ok2 := ScoreFileSearch("a/b/c/d/main.go", "main")
		if !ok1 || !ok2 {
			t.Fatalf("expected both to match")
		}
		if shortScore <= longScore {
			t.Fatalf("expected shorter path (%d) > longer path (%d)", shortScore, longScore)
		}
	})

	t.Run("non-match returns false and empty query matches", func(t *testing.T) {
		if _, ok := ScoreFileSearch("internal/ui/files/tabs.go", "zzz"); ok {
			t.Fatal("expected zzz not to match")
		}
		if score, ok := ScoreFileSearch("internal/ui/files/tabs.go", "   "); !ok || score != 0 {
			t.Fatalf("empty query = (%d, %v), want (0, true)", score, ok)
		}
	})
}
