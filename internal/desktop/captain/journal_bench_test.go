package captain

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCaptainJournalCumulativeScaling(t *testing.T) {
	const totalWrites = 500
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var totalBytesWritten int64
	s.writeAppend = func(f *os.File, payload []byte) error {
		n, err := f.Write(payload)
		totalBytesWritten += int64(n)
		if err == nil && n != len(payload) {
			return io.ErrShortWrite
		}
		return err
	}

	var memBefore, memAfter runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	owner := OwnerPrincipal()
	for i := 0; i < totalWrites; i++ {
		title := fmt.Sprintf("item-%04d", i)
		if _, err := s.Apply(Command{
			Type:       CmdCreate,
			OwnerBotID: "bot-a",
			Title:      &title,
		}, owner); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}

	runtime.ReadMemStats(&memAfter)
	path := filepath.Join(dir, "assistant", "captain-items.ndjson")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	finalSize := info.Size()
	writeAmp := float64(totalBytesWritten) / float64(finalSize)
	allocBytes := memAfter.TotalAlloc - memBefore.TotalAlloc
	t.Logf("N=%d written=%dB final=%dB writeAmp=%.3fx totalAlloc=%.2fMB",
		totalWrites, totalBytesWritten, finalSize, writeAmp, float64(allocBytes)/(1024*1024))

	if writeAmp >= 1.2 {
		t.Fatalf("write amplification %.3fx >= 1.2x (written=%d final=%d)", writeAmp, totalBytesWritten, finalSize)
	}
}

func TestCaptainVersionStallUnderCommit(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const commits = 150
	owner := OwnerPrincipal()

	var done atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer done.Store(true)
		for i := 0; i < commits; i++ {
			title := fmt.Sprintf("concurrent-%04d", i)
			if _, err := s.Apply(Command{
				Type:       CmdCreate,
				OwnerBotID: "bot-a",
				Title:      &title,
			}, owner); err != nil {
				t.Errorf("commit %d: %v", i, err)
				return
			}
		}
	}()

	latencies := make([]time.Duration, 0, 4096)
	var prev uint64
	for !done.Load() {
		start := time.Now()
		v := s.Version()
		latencies = append(latencies, time.Since(start))
		if v < prev {
			t.Fatalf("Version went backwards: %d < %d", v, prev)
		}
		prev = v
		runtime.Gosched()
	}
	wg.Wait()

	if len(latencies) == 0 {
		t.Fatal("no Version() samples collected")
	}
	slices.Sort(latencies)
	p50 := latencies[len(latencies)/2]
	p99Idx := (len(latencies) * 99) / 100
	if p99Idx >= len(latencies) {
		p99Idx = len(latencies) - 1
	}
	p99 := latencies[p99Idx]
	maxLat := latencies[len(latencies)-1]
	t.Logf("Version() samples=%d p50=%v p99=%v max=%v finalVersion=%d", len(latencies), p50, p99, maxLat, s.Version())

	if p99 >= 100*time.Microsecond {
		t.Fatalf("Version() p99 latency %v >= 100µs", p99)
	}
	if s.Version() != commits {
		t.Fatalf("final version = %d want %d", s.Version(), commits)
	}
}

func BenchmarkCaptainCommitAtSize(b *testing.B) {
	for _, n := range []int{50, 200, 500} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			dir := b.TempDir()
			s, err := Open(dir)
			if err != nil {
				b.Fatal(err)
			}
			owner := OwnerPrincipal()
			for i := 0; i < n; i++ {
				title := fmt.Sprintf("seed-%04d", i)
				if _, err := s.Apply(Command{
					Type:       CmdCreate,
					OwnerBotID: "bot-a",
					Title:      &title,
				}, owner); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				title := fmt.Sprintf("bench-%04d", i)
				if _, err := s.Apply(Command{
					Type:       CmdCreate,
					OwnerBotID: "bot-a",
					Title:      &title,
				}, owner); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
