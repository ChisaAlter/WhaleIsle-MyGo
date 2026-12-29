package bots

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBotsJournalCumulativeScaling(t *testing.T) {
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

	for i := 0; i < totalWrites; i++ {
		if err := s.AppendAudit(AuditEntry{
			ID:     fmt.Sprintf("audit-%04d", i),
			Type:   "task.update",
			FromID: "bot-a",
		}); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}

	runtime.ReadMemStats(&memAfter)
	path := filepath.Join(Dir(dir), "bots-catalog.ndjson")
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

func BenchmarkBotsCommitAtSize(b *testing.B) {
	for _, n := range []int{50, 200, 500} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			dir := b.TempDir()
			s, err := Open(dir)
			if err != nil {
				b.Fatal(err)
			}
			for i := 0; i < n; i++ {
				if err := s.AppendAudit(AuditEntry{
					ID:     fmt.Sprintf("seed-%04d", i),
					Type:   "task.update",
					FromID: "bot-a",
				}); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.AppendAudit(AuditEntry{
					ID:     fmt.Sprintf("bench-%04d", i),
					Type:   "task.update",
					FromID: "bot-a",
				}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
