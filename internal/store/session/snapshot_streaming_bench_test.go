package session

import (
	"encoding/json"
	"fmt"
	"testing"
)

// streamingRow is the row applyAssistantChunkLocked keeps for a reply that is
// still arriving: no journal sequence, no raw record, and a body that grows.
func streamingRow() Message {
	return Message{ID: "stream-row", Role: "assistant", Kind: MessageKindText, Streaming: true, Body: "partial"}
}

func streamTick(s *Store) {
	s.mu.Lock()
	last := len(s.messages) - 1
	s.messages[last].Body += "x"
	s.invalidateViewLocked()
	s.mu.Unlock()
}

// BenchmarkSnapshotWhileStreaming is the per-frame cost of reading the view while
// the last row grows, against the same store read with nothing changing between
// frames. The ratio is what streaming costs on top of an idle frame.
func BenchmarkSnapshotWhileStreaming(b *testing.B) {
	for _, size := range []int{500, 2000, 8000} {
		b.Run(fmt.Sprintf("messages_%d_streaming_row", size), func(b *testing.B) {
			s := benchmarkStore(size)
			s.messages = append(s.messages, streamingRow())
			_ = s.Snapshot()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				streamTick(s)
				_ = s.Snapshot()
			}
		})
		// A real stream also has an active attempt, which makes the store re-run its
		// whole message projection on every read.
		b.Run(fmt.Sprintf("messages_%d_live_attempt", size), func(b *testing.B) {
			s := benchmarkStore(size)
			s.messages = append(s.messages, streamingRow())
			s.assistantStream.active = &assistantStreamAttempt{AttemptID: "bench", Turn: 1, Step: 1}
			_ = s.Snapshot()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				streamTick(s)
				_ = s.Snapshot()
			}
		})
		b.Run(fmt.Sprintf("messages_%d_frame_live_attempt", size), func(b *testing.B) {
			s := benchmarkStore(size)
			s.messages = append(s.messages, streamingRow())
			s.assistantStream.active = &assistantStreamAttempt{AttemptID: "bench", Turn: 1, Step: 1}
			frame := s.BeginFrame()
			defer frame.EndFrame()
			_ = frame.Snapshot()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				streamTick(s)
				_ = frame.Snapshot()
			}
		})
		b.Run(fmt.Sprintf("messages_%d_nothing_changed", size), func(b *testing.B) {
			s := benchmarkStore(size)
			_ = s.Snapshot()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				s.fire()
				_ = s.Snapshot()
			}
		})
	}
}

// BenchmarkSplitExtraBoundaries measures per-tick FrameSnapshot cost on an
// 8000-message session with SetStreamingSplitEnabled(true) when extra
// boundaries (system/message, request/header, llm/retry, unmapped compactions)
// and active-step live patching are present.
func BenchmarkSplitExtraBoundaries(b *testing.B) {
	const size = 8000
	newSplitBenchStore := func(trajEnabled bool) *Store {
		s := benchmarkStore(size)
		s.SetStreamingSplitEnabled(true)
		s.SetTrajectoryEnabled(trajEnabled)
		s.trajectoryBoundaries[2.5] = json.RawMessage(`{"type":"system/message","seq":2.5,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"content":[{"type":"text","text":"System rules for long session"}]}}}`)
		s.trajectoryBoundaries[3.5] = json.RawMessage(`{"type":"request/header","seq":3.5,"data":{"turn":1,"step":1,"reason":"initial"}}`)
		return s
	}

	b.Run("split_with_system_prompt", func(b *testing.B) {
		s := newSplitBenchStore(false)
		s.messages = append(s.messages, streamingRow())
		s.assistantStream.active = &assistantStreamAttempt{AttemptID: "bench-sp", Turn: 999, Step: 1, StartedAfterSeq: size}
		frame := s.BeginFrame()
		defer frame.EndFrame()
		_ = frame.Snapshot()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			streamTick(s)
			_ = frame.Snapshot()
		}
	})

	b.Run("split_with_system_prompt_and_retry", func(b *testing.B) {
		s := newSplitBenchStore(false)
		s.trajectoryBoundaries[100.5] = json.RawMessage(`{"type":"llm/retry","seq":100.5,"data":{"turn":9,"step":1,"retryId":"bench-r1","retry":1,"maxRetries":3,"mode":"backoff","delayMs":500}}`)
		s.messages = append(s.messages, streamingRow())
		s.assistantStream.active = &assistantStreamAttempt{AttemptID: "bench-sp-retry", Turn: 999, Step: 1, StartedAfterSeq: size}
		frame := s.BeginFrame()
		defer frame.EndFrame()
		_ = frame.Snapshot()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			streamTick(s)
			_ = frame.Snapshot()
		}
	})

	b.Run("split_with_all_boundaries_and_live_patch", func(b *testing.B) {
		s := newSplitBenchStore(false)
		s.trajectoryBoundaries[100.5] = json.RawMessage(`{"type":"llm/retry","seq":100.5,"data":{"turn":9,"step":1,"retryId":"bench-r1","retry":1,"maxRetries":3,"mode":"backoff","delayMs":500}}`)
		s.trajectoryBoundaries[size+10] = json.RawMessage(fmt.Sprintf(`{"type":"compaction/start","seq":%d,"time":9000,"data":{"compactionId":"cmp-bench-1"}}`, size+10))
		s.trajectoryBoundaries[size+11] = json.RawMessage(fmt.Sprintf(`{"type":"compaction/end","seq":%d,"time":9100,"data":{"compactionId":"cmp-bench-1"}}`, size+11))
		live := streamingRow()
		s.messages = append(s.messages, live)
		ft := float64(123456)
		// Turn 1, Step 2 hits existing durable rows in benchmarkStore, exercising steady-state live patch caching.
		s.assistantStream.active = &assistantStreamAttempt{
			AttemptID:            "bench-all-lp",
			Turn:                 1,
			Step:                 2,
			StartedAfterSeq:      size,
			rows:                 map[int]string{0: live.ID},
			trajectoryFirstToken: &ft,
		}
		frame := s.BeginFrame()
		defer frame.EndFrame()
		_ = frame.Snapshot()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			streamTick(s)
			_ = frame.Snapshot()
		}
	})

	b.Run("split_trajectory_enabled_with_system_prompt", func(b *testing.B) {
		s := newSplitBenchStore(true)
		s.messages = append(s.messages, streamingRow())
		s.assistantStream.active = &assistantStreamAttempt{AttemptID: "bench-traj-sp", Turn: 999, Step: 1, StartedAfterSeq: size}
		frame := s.BeginFrame()
		defer frame.EndFrame()
		_ = frame.Snapshot()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			streamTick(s)
			_ = frame.Snapshot()
		}
	})
}
