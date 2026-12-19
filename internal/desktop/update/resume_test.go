package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func payloadDigest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestNativeFullPayloadPauseResumeAndRangeFallback(t *testing.T) {
	for _, honorRange := range []bool{true, false} {
		t.Run(fmt.Sprint(honorRange), func(t *testing.T) {
			payload := []byte("first-8!remaining-installer-bytes")
			var calls atomic.Int32
			var resumedRange string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.WriteHeader(200)
					_, _ = w.Write(payload[:8])
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					return
				}
				resumedRange = r.Header.Get("Range")
				if honorRange {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes 8-%d/%d", len(payload)-1, len(payload)))
					w.WriteHeader(206)
					_, _ = w.Write(payload[8:])
				} else {
					_, _ = w.Write(payload)
				}
			}))
			defer srv.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			opt := StageOptions{Resume: true, ReleaseURL: srv.URL + "/fixture.exe", DestDir: t.TempDir(), HTTPClient: srv.Client(), ExpectSHA256: payloadDigest(payload), ExpectSize: int64(len(payload)), OnProgress: func(n, _ int64) {
				if n >= 8 {
					cancel()
				}
			}}
			if _, err := DownloadAndStageOpts(ctx, opt); !errors.Is(err, context.Canceled) {
				t.Fatalf("pause=%v", err)
			}
			part := filepath.Join(opt.DestDir, "fixture.exe.part")
			if st, err := os.Stat(part); err != nil || st.Size() != 8 {
				t.Fatalf("partial=%v %v", st, err)
			}
			opt.OnProgress = nil
			got, err := DownloadAndStageOpts(context.Background(), opt)
			if err != nil {
				t.Fatal(err)
			}
			if resumedRange != "bytes=8-" {
				t.Fatalf("resume did not reuse bytes: %q", resumedRange)
			}
			if b, err := os.ReadFile(got.Path); err != nil || string(b) != string(payload) {
				t.Fatalf("recovered bytes %q %v", b, err)
			}
			if _, err := os.Stat(part); !os.IsNotExist(err) {
				t.Fatal("verified partial was not promoted")
			}
		})
	}
}

func TestNativePartialIdentityAndIntegrityRemainBound(t *testing.T) {
	payload := []byte("exact verified package")
	var gotRange string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange = r.Header.Get("Range")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	dir := t.TempDir()
	part := filepath.Join(dir, "fixture.exe.part")
	if err := os.WriteFile(part, []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part+".json", []byte(`{"URL":"https://different.example.test/fixture.exe","SHA256":"different","Size":5}`), 0600); err != nil {
		t.Fatal(err)
	}
	opt := StageOptions{Resume: true, ReleaseURL: srv.URL + "/fixture.exe", DestDir: dir, HTTPClient: srv.Client(), ExpectSHA256: payloadDigest(payload), ExpectSize: int64(len(payload))}
	if _, err := DownloadAndStageOpts(context.Background(), opt); err != nil {
		t.Fatal(err)
	}
	if gotRange != "" {
		t.Fatal("different installer partial reused")
	}
	opt.ExpectSHA256 = payloadDigest([]byte("wrong"))
	if _, err := DownloadAndStageOpts(context.Background(), opt); err == nil {
		t.Fatal("bad digest staged")
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatal("failed integrity left reusable bytes")
	}
}

func TestNativeDeltaResumeReusesVerifiedPartialBlocks(t *testing.T) {
	payload := []byte("AAAAAAAA" + "BBBBBBBB" + "CCCCCCCC")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, ok := parseBytesRange(r.Header.Get("Range"), int64(len(payload)))
		if !ok {
			t.Error("expected bounded Range")
			w.WriteHeader(400)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(206)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()
	old := filepath.Join(t.TempDir(), "base.exe")
	if err := os.WriteFile(old, []byte("ZZZZZZZZZZZZZZZZZZZZZZZZ"), 0600); err != nil {
		t.Fatal(err)
	}
	info := BlockMapInfo{FileSize: int64(len(payload))}
	for off := 0; off < len(payload); off += 8 {
		info.Blocks = append(info.Blocks, BlockEntry{Offset: int64(off), Size: 8, SHA256: payloadDigest(payload[off : off+8])})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opt := PatchOptions{Resume: true, OldPath: old, Feed: Feed{URL: srv.URL + "/fixture.exe", Size: int64(len(payload)), SHA256: payloadDigest(payload)}, BlockMap: info, DestDir: t.TempDir(), HTTPClient: srv.Client(), OnProgress: func(n, _ int64) {
		if n == 8 {
			cancel()
		}
	}}
	if _, err := ApplyBlockPatchOpts(ctx, opt); !errors.Is(err, context.Canceled) {
		t.Fatalf("pause=%v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("first attempt fetched %d blocks", calls.Load())
	}
	opt.OnProgress = nil
	got, err := ApplyBlockPatchOpts(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 || got.CopiedBlocks != 1 || got.FetchedBlocks != 2 {
		t.Fatalf("partial block not reused: hits=%d result=%+v", calls.Load(), got)
	}
	if b, _ := os.ReadFile(got.Path); string(b) != string(payload) {
		t.Fatal("bad reconstructed installer")
	}
}

func TestNativeDeltaResumeZeroFirstNeededBlockWithSecondNeededBlock(t *testing.T) {
	payload := append(make([]byte, 8), []byte("BBBBBBBB")...)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, ok := parseBytesRange(r.Header.Get("Range"), int64(len(payload)))
		if !ok {
			t.Error("expected bounded Range")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()

	old := filepath.Join(t.TempDir(), "base.exe")
	if err := os.WriteFile(old, []byte("ZZZZZZZZZZZZZZZZ"), 0600); err != nil {
		t.Fatal(err)
	}
	info := BlockMapInfo{FileSize: int64(len(payload))}
	for off := 0; off < len(payload); off += 8 {
		info.Blocks = append(info.Blocks, BlockEntry{Offset: int64(off), Size: 8, SHA256: payloadDigest(payload[off : off+8])})
	}
	opt := PatchOptions{
		Resume:     true,
		OldPath:    old,
		Feed:       Feed{URL: srv.URL + "/fixture.exe", Size: int64(len(payload)), SHA256: payloadDigest(payload)},
		BlockMap:   info,
		DestDir:    t.TempDir(),
		HTTPClient: srv.Client(),
	}
	got, err := ApplyBlockPatchOpts(context.Background(), opt)
	if err != nil {
		t.Fatalf("ApplyBlockPatchOpts failed: %v", err)
	}
	if !got.UsedRange || got.CopiedBlocks != 0 || got.FetchedBlocks != 2 || calls.Load() != 2 {
		t.Fatalf("unexpected result: hits=%d result=%+v", calls.Load(), got)
	}
	if b, err := os.ReadFile(got.Path); err != nil || string(b) != string(payload) {
		t.Fatalf("bad reconstructed installer: err=%v got=%x want=%x", err, b, payload)
	}
}

func TestNativeDeltaResumeSingleAllZeroNeededBlock(t *testing.T) {
	payload := append([]byte("AAAAAAAA"), make([]byte, 8)...)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, ok := parseBytesRange(r.Header.Get("Range"), int64(len(payload)))
		if !ok {
			t.Error("expected bounded Range")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()

	old := filepath.Join(t.TempDir(), "base.exe")
	if err := os.WriteFile(old, []byte("AAAAAAAA"+"ZZZZZZZZ"), 0600); err != nil {
		t.Fatal(err)
	}
	info := BlockMapInfo{FileSize: int64(len(payload))}
	for off := 0; off < len(payload); off += 8 {
		info.Blocks = append(info.Blocks, BlockEntry{Offset: int64(off), Size: 8, SHA256: payloadDigest(payload[off : off+8])})
	}
	opt := PatchOptions{
		Resume:     true,
		OldPath:    old,
		Feed:       Feed{URL: srv.URL + "/fixture.exe", Size: int64(len(payload)), SHA256: payloadDigest(payload)},
		BlockMap:   info,
		DestDir:    t.TempDir(),
		HTTPClient: srv.Client(),
	}
	got, err := ApplyBlockPatchOpts(context.Background(), opt)
	if err != nil {
		t.Fatalf("ApplyBlockPatchOpts failed: %v", err)
	}
	if !got.UsedRange || got.CopiedBlocks != 1 || got.FetchedBlocks != 1 || calls.Load() != 1 {
		t.Fatalf("unexpected result: hits=%d result=%+v", calls.Load(), got)
	}
	if b, err := os.ReadFile(got.Path); err != nil || string(b) != string(payload) {
		t.Fatalf("bad reconstructed installer: err=%v got=%x want=%x", err, b, payload)
	}
}

func TestNativeDeltaResumePausedZeroBlock(t *testing.T) {
	payload := append(make([]byte, 8), []byte("BBBBBBBB"+"CCCCCCCC")...)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, ok := parseBytesRange(r.Header.Get("Range"), int64(len(payload)))
		if !ok {
			t.Error("expected bounded Range")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()

	old := filepath.Join(t.TempDir(), "base.exe")
	if err := os.WriteFile(old, []byte("ZZZZZZZZZZZZZZZZZZZZZZZZ"), 0600); err != nil {
		t.Fatal(err)
	}
	info := BlockMapInfo{FileSize: int64(len(payload))}
	for off := 0; off < len(payload); off += 8 {
		info.Blocks = append(info.Blocks, BlockEntry{Offset: int64(off), Size: 8, SHA256: payloadDigest(payload[off : off+8])})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opt := PatchOptions{
		Resume:     true,
		OldPath:    old,
		Feed:       Feed{URL: srv.URL + "/fixture.exe", Size: int64(len(payload)), SHA256: payloadDigest(payload)},
		BlockMap:   info,
		DestDir:    t.TempDir(),
		HTTPClient: srv.Client(),
		OnProgress: func(n, _ int64) {
			if n == 8 {
				cancel()
			}
		},
	}
	if _, err := ApplyBlockPatchOpts(ctx, opt); !errors.Is(err, context.Canceled) {
		t.Fatalf("pause=%v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("first attempt fetched %d blocks", calls.Load())
	}
	opt.OnProgress = nil
	got, err := ApplyBlockPatchOpts(context.Background(), opt)
	if err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	if !got.UsedRange || calls.Load() != 3 || got.CopiedBlocks != 1 || got.FetchedBlocks != 2 {
		t.Fatalf("paused zero-block resume mismatch: hits=%d result=%+v", calls.Load(), got)
	}
	if b, err := os.ReadFile(got.Path); err != nil || string(b) != string(payload) {
		t.Fatalf("bad reconstructed installer: err=%v got=%x want=%x", err, b, payload)
	}
}

func TestResumeReusesVerifiedDestWithoutHTTP(t *testing.T) {
	payload := []byte("AAAAAAAA" + "BBBBBBBB" + "CCCCCCCC")
	digest := payloadDigest(payload)
	info := BlockMapInfo{FileSize: int64(len(payload))}
	for off := 0; off < len(payload); off += 8 {
		info.Blocks = append(info.Blocks, BlockEntry{Offset: int64(off), Size: 8, SHA256: payloadDigest(payload[off : off+8])})
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	t.Run("full", func(t *testing.T) {
		hits.Store(0)
		dir := t.TempDir()
		dest := filepath.Join(dir, "fixture.exe")
		part := dest + ".part"
		if err := os.WriteFile(dest, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(part, []byte("stale"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(part+".json", []byte(`{"Mode":"full"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		var phases []StagePhase
		var lastRecv, lastTotal int64
		got, err := DownloadAndStageOpts(context.Background(), StageOptions{
			Resume:       true,
			ReleaseURL:   srv.URL + "/fixture.exe",
			DestDir:      dir,
			HTTPClient:   srv.Client(),
			ExpectSHA256: digest,
			ExpectSize:   int64(len(payload)),
			OnPhase:      func(p StagePhase) { phases = append(phases, p) },
			OnProgress:   func(r, tot int64) { lastRecv, lastTotal = r, tot },
		})
		if err != nil {
			t.Fatalf("DownloadAndStageOpts reuse failed: %v", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 HTTP hits, got %d", hits.Load())
		}
		if got.Path != dest || got.SHA256 != digest || got.Size != int64(len(payload)) {
			t.Fatalf("unexpected reuse result: %+v", got)
		}
		if len(phases) != 1 || phases[0] != StageVerifying {
			t.Fatalf("phases = %v, want [verifying]", phases)
		}
		if lastRecv != int64(len(payload)) || lastTotal != int64(len(payload)) {
			t.Fatalf("progress = (%d, %d), want (%d, %d)", lastRecv, lastTotal, len(payload), len(payload))
		}
		if _, err := os.Stat(part); !os.IsNotExist(err) {
			t.Fatalf("expected stale .part removed, err=%v", err)
		}
		if _, err := os.Stat(part + ".json"); !os.IsNotExist(err) {
			t.Fatalf("expected stale .part.json removed, err=%v", err)
		}
	})

	t.Run("patch", func(t *testing.T) {
		hits.Store(0)
		dir := t.TempDir()
		dest := filepath.Join(dir, "fixture.exe")
		part := dest + ".part"
		if err := os.WriteFile(dest, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(part, []byte("stale"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(part+".json", []byte(`{"Mode":"full"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		old := filepath.Join(t.TempDir(), "base.exe")
		if err := os.WriteFile(old, []byte("ZZZZZZZZZZZZZZZZZZZZZZZZ"), 0o600); err != nil {
			t.Fatal(err)
		}

		var phases []StagePhase
		var lastRecv, lastTotal int64
		got, err := ApplyBlockPatchOpts(context.Background(), PatchOptions{
			Resume:     true,
			OldPath:    old,
			Feed:       Feed{URL: srv.URL + "/fixture.exe", Size: int64(len(payload)), SHA256: digest},
			BlockMap:   info,
			DestDir:    dir,
			HTTPClient: srv.Client(),
			OnPhase:    func(p StagePhase) { phases = append(phases, p) },
			OnProgress: func(r, tot int64) { lastRecv, lastTotal = r, tot },
		})
		if err != nil {
			t.Fatalf("ApplyBlockPatchOpts reuse failed: %v", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 HTTP hits, got %d", hits.Load())
		}
		if got.Path != dest || got.SHA256 != digest || got.Size != int64(len(payload)) || got.CopiedBlocks != len(info.Blocks) || got.FetchedBlocks != 0 {
			t.Fatalf("unexpected patch reuse result: %+v", got)
		}
		if len(phases) != 1 || phases[0] != StageVerifying {
			t.Fatalf("phases = %v, want [verifying]", phases)
		}
		if lastRecv != int64(len(payload)) || lastTotal != int64(len(payload)) {
			t.Fatalf("progress = (%d, %d), want (%d, %d)", lastRecv, lastTotal, len(payload), len(payload))
		}
		if _, err := os.Stat(part); !os.IsNotExist(err) {
			t.Fatalf("expected stale .part removed, err=%v", err)
		}
		if _, err := os.Stat(part + ".json"); !os.IsNotExist(err) {
			t.Fatalf("expected stale .part.json removed, err=%v", err)
		}
	})
}

func TestResumeSelfHealsCorruptOrTruncatedDest(t *testing.T) {
	payload := []byte("AAAAAAAA" + "BBBBBBBB" + "CCCCCCCC")
	digest := payloadDigest(payload)
	info := BlockMapInfo{FileSize: int64(len(payload))}
	for off := 0; off < len(payload); off += 8 {
		info.Blocks = append(info.Blocks, BlockEntry{Offset: int64(off), Size: 8, SHA256: payloadDigest(payload[off : off+8])})
	}

	cases := []struct {
		name    string
		corrupt []byte
	}{
		{name: "tampered-same-size", corrupt: []byte("XXXXXXXX" + "BBBBBBBB" + "CCCCCCCC")},
		{name: "truncated", corrupt: []byte("AAAAAAAA")},
	}

	for _, tc := range cases {
		t.Run("full/"+tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				_, _ = w.Write(payload)
			}))
			defer srv.Close()

			dir := t.TempDir()
			dest := filepath.Join(dir, "fixture.exe")
			if err := os.WriteFile(dest, tc.corrupt, 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := DownloadAndStageOpts(context.Background(), StageOptions{
				Resume:       true,
				ReleaseURL:   srv.URL + "/fixture.exe",
				DestDir:      dir,
				HTTPClient:   srv.Client(),
				ExpectSHA256: digest,
				ExpectSize:   int64(len(payload)),
			})
			if err != nil {
				t.Fatalf("DownloadAndStageOpts failed to self-heal %s: %v", tc.name, err)
			}
			if hits.Load() != 1 {
				t.Fatalf("expected 1 HTTP redownload, got %d", hits.Load())
			}
			if b, err := os.ReadFile(got.Path); err != nil || string(b) != string(payload) {
				t.Fatalf("self-healed bytes mismatch: got=%q err=%v", b, err)
			}
		})

		t.Run("patch/"+tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				start, end, ok := parseBytesRange(r.Header.Get("Range"), int64(len(payload)))
				if !ok {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(payload)
					return
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start : end+1])
			}))
			defer srv.Close()

			dir := t.TempDir()
			dest := filepath.Join(dir, "fixture.exe")
			if err := os.WriteFile(dest, tc.corrupt, 0o600); err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(t.TempDir(), "base.exe")
			if err := os.WriteFile(old, []byte("ZZZZZZZZZZZZZZZZZZZZZZZZ"), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ApplyBlockPatchOpts(context.Background(), PatchOptions{
				Resume:     true,
				OldPath:    old,
				Feed:       Feed{URL: srv.URL + "/fixture.exe", Size: int64(len(payload)), SHA256: digest},
				BlockMap:   info,
				DestDir:    dir,
				HTTPClient: srv.Client(),
			})
			if err != nil {
				t.Fatalf("ApplyBlockPatchOpts failed to self-heal %s: %v", tc.name, err)
			}
			if hits.Load() == 0 {
				t.Fatalf("expected HTTP fetch after corrupt dest removal")
			}
			if b, err := os.ReadFile(got.Path); err != nil || string(b) != string(payload) {
				t.Fatalf("self-healed patch bytes mismatch: got=%q err=%v", b, err)
			}
		})
	}
}

func TestCrossModeResumeFullToPatchTruncateToFull(t *testing.T) {
	payload := []byte("AAAAAAAA" + "BBBBBBBB" + "CCCCCCCC")
	digest := payloadDigest(payload)
	info := BlockMapInfo{FileSize: int64(len(payload))}
	for off := 0; off < len(payload); off += 8 {
		info.Blocks = append(info.Blocks, BlockEntry{Offset: int64(off), Size: 8, SHA256: payloadDigest(payload[off : off+8])})
	}

	var mode atomic.Int32 // 1 = full fallback (interrupt after 8B), 2 = range 206, 3 = full fallback (complete)
	var fullPass3Hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1:
			// Ignore Range (force full fallback) and stall after 8 bytes.
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload[:8])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		case 2:
			// Honor Range so ApplyBlockPatchOpts enters reconstructFromBlocks and calls Truncate(outSize).
			start, end, ok := parseBytesRange(r.Header.Get("Range"), int64(len(payload)))
			if !ok {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start : end+1])
		case 3:
			// Ignore Range again (force full fallback) and return full payload.
			fullPass3Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}
	}))
	defer srv.Close()

	old := filepath.Join(t.TempDir(), "base.exe")
	if err := os.WriteFile(old, []byte("ZZZZZZZZZZZZZZZZZZZZZZZZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	destDir := t.TempDir()
	baseOpt := PatchOptions{
		Resume:     true,
		OldPath:    old,
		Feed:       Feed{URL: srv.URL + "/fixture.exe", Size: int64(len(payload)), SHA256: digest},
		BlockMap:   info,
		DestDir:    destDir,
		HTTPClient: srv.Client(),
	}

	// Pass 1: Range unsupported -> full fallback -> interrupted at 8 bytes.
	mode.Store(1)
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	opt1 := baseOpt
	opt1.OnProgress = func(n, _ int64) {
		if n >= 8 {
			cancel1()
		}
	}
	if _, err := ApplyBlockPatchOpts(ctx1, opt1); !errors.Is(err, context.Canceled) {
		t.Fatalf("pass 1 expected context.Canceled, got %v", err)
	}
	partPath := filepath.Join(destDir, "fixture.exe.part")
	if _, err := os.Stat(partPath + ".json"); err != nil {
		t.Fatalf("pass 1 expected .part.json to exist: %v", err)
	}

	// Pass 2: Range supported -> reconstructFromBlocks removes .part.json and truncates .part to 24B -> interrupted after first block.
	mode.Store(2)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	opt2 := baseOpt
	opt2.OnProgress = func(n, _ int64) {
		if n >= 8 {
			cancel2()
		}
	}
	if _, err := ApplyBlockPatchOpts(ctx2, opt2); !errors.Is(err, context.Canceled) {
		t.Fatalf("pass 2 expected context.Canceled, got %v", err)
	}
	if st, err := os.Stat(partPath); err != nil || st.Size() != int64(len(payload)) {
		t.Fatalf("pass 2 expected truncated %d-byte .part, got st=%v err=%v", len(payload), st, err)
	}
	if _, err := os.Stat(partPath + ".json"); !os.IsNotExist(err) {
		t.Fatalf("pass 2 expected .part.json removed before Truncate, err=%v", err)
	}

	// Pass 3: Range unsupported again -> full fallback must not treat sparse .part as complete; must issue HTTP GET and succeed.
	mode.Store(3)
	got, err := ApplyBlockPatchOpts(context.Background(), baseOpt)
	if err != nil {
		t.Fatalf("pass 3 cross-mode full fallback failed: %v", err)
	}
	if fullPass3Hits.Load() < 2 {
		// 1 probe Range request (returns 200 -> ErrRangeUnsupported) + 1 full GET in receiveUpdatePayload.
		t.Fatalf("expected full GET after sparse .part reset, got %d requests", fullPass3Hits.Load())
	}
	if b, err := os.ReadFile(got.Path); err != nil || string(b) != string(payload) {
		t.Fatalf("pass 3 payload mismatch: got=%q err=%v", b, err)
	}
}
