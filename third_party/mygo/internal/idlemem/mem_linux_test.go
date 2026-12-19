//go:build linux

package main

import (
	"os"
	"slices"
	"testing"
)

func TestParsePss(t *testing.T) {
	sample := "55b2c0000000-7fff00000000 ---p 00000000 00:00 0 [rollup]\nRss:               12340 kB\nPss:                4096 kB\nPss_Anon:           2048 kB\n"
	got, ok, err := parsePss(sample)
	if err != nil || !ok || got != 4096<<10 {
		t.Fatalf("parsePss(sample) = (%d, %v, %v), want (%d, true, nil)", got, ok, err, uint64(4096<<10))
	}

	if _, ok, err := parsePss("Rss: 100 kB\n"); err != nil || ok {
		t.Fatalf("parsePss(missing) = (_, %v, %v), want (_, false, nil)", ok, err)
	}

	if _, _, err := parsePss("Pss: not-a-number kB\n"); err == nil {
		t.Fatal("expected parse error for malformed Pss line")
	}
}

func TestParseStatPPIDAndCollectDescendants(t *testing.T) {
	// Process names in /proc/<pid>/stat may contain spaces and parentheses.
	ppid, ok := parseStatPPID("42 (WebKit (Web) Process) S 10 10 10 0 -1\n")
	if !ok || ppid != 10 {
		t.Fatalf("parseStatPPID = (%d, %v), want (10, true)", ppid, ok)
	}
	if _, ok := parseStatPPID("malformed-stat-without-paren"); ok {
		t.Fatal("expected malformed stat to return ok=false")
	}

	tree := map[int][]int{
		10: {20, 30},
		20: {40},
		30: {50, 60},
		50: {70},
	}
	got := collectDescendants(10, tree)
	want := []int{20, 30, 40, 50, 60, 70}
	if !slices.Equal(got, want) {
		t.Fatalf("collectDescendants(10) = %v, want %v", got, want)
	}
	if empty := collectDescendants(999, tree); len(empty) != 0 {
		t.Fatalf("collectDescendants(999) = %v, want empty", empty)
	}
}

func TestLinuxProcSelfPss(t *testing.T) {
	pss, err := pssOf(os.Getpid())
	if err != nil {
		t.Skipf("skipping live /proc/self/smaps_rollup check: %v", err)
	}
	if pss == 0 {
		t.Fatal("expected non-zero Pss for current process")
	}
}
