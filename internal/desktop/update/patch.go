package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"whaleisle/internal/rootio"
)

// PatchOptions configures ApplyBlockPatch.
type PatchOptions struct {
	Resume bool
	// Zero retains the legacy 512 MiB bound. Native catalog downloads pass their
	// existing 8 GiB installer limit through reconstruction and full fallback.
	MaxBytes          int64
	OnProgress        func(int64, int64)
	OnPhase           func(StagePhase)
	OldPath           string
	Feed              Feed
	BlockMap          BlockMapInfo
	DestDir           string
	Start             bool
	HTTPClient        *http.Client
	RequireSignature  bool
	ExpectedPublisher string
}

// ApplyBlockPatch reconstructs Feed.URL into DestDir by copying unchanged
// blocks from oldPath (matched by offset + SHA-256 against blockMap) and
// fetching only missing/changed ranges via HTTP Range.
//
// If the origin does not honor Range, it falls back to a full GET of Feed.URL
// then VerifyBlockMap. Verification failure is fail-closed (staged file removed).
func ApplyBlockPatch(ctx context.Context, oldPath string, feed Feed, blockMap BlockMapInfo) (ApplyResult, error) {
	return ApplyBlockPatchOpts(ctx, PatchOptions{
		OldPath:  oldPath,
		Feed:     feed,
		BlockMap: blockMap,
	})
}

// ApplyBlockPatchOpts is ApplyBlockPatch with dest, client, and signature options.
func ApplyBlockPatchOpts(ctx context.Context, opt PatchOptions) (ApplyResult, error) {
	if ctx.Err() != nil {
		return ApplyResult{}, ctx.Err()
	}
	if err := validateBlockMap(opt.BlockMap); err != nil {
		return ApplyResult{}, err
	}
	oldPath := strings.TrimSpace(opt.OldPath)
	if oldPath == "" {
		return ApplyResult{}, fmt.Errorf("empty old installer path")
	}
	old, err := os.Open(oldPath)
	if err != nil {
		return ApplyResult{}, err
	}
	oldClosed := false
	closeOld := func() {
		if !oldClosed && old != nil {
			oldClosed = true
			_ = old.Close()
		}
	}
	defer closeOld()
	st, err := old.Stat()
	if err != nil {
		return ApplyResult{}, err
	}
	if !st.Mode().IsRegular() {
		return ApplyResult{}, fmt.Errorf("old installer is not a regular file")
	}
	oldSize := st.Size()
	releaseURL := strings.TrimSpace(opt.Feed.URL)
	if releaseURL == "" {
		return ApplyResult{}, fmt.Errorf("empty release URL")
	}
	if _, err := validateDownloadURL(releaseURL); err != nil {
		return ApplyResult{}, err
	}
	if bmURL := strings.TrimSpace(opt.Feed.BlockMapURL); bmURL != "" {
		if _, err := validateDownloadURL(bmURL); err != nil {
			return ApplyResult{}, err
		}
	}
	opt.HTTPClient = hardenDownloadClient(ctx, opt.HTTPClient, 5*time.Minute)
	client := opt.HTTPClient
	var partial *os.File
	var partialSize int64
	if opt.Resume {
		destDir, destLeaf, partLeaf, dest, _, err := resolveStagePaths(opt.DestDir, releaseURL, true)
		if err != nil {
			return ApplyResult{}, err
		}
		if root, err := os.OpenRoot(destDir); err == nil {
			maxBytes := opt.MaxBytes
			if maxBytes <= 0 {
				maxBytes = 512 << 20
			}
			expectSize := opt.Feed.Size
			if expectSize <= 0 {
				expectSize = opt.BlockMap.FileSize
			}
			if expectSize <= 0 {
				for _, b := range opt.BlockMap.Blocks {
					if end := b.Offset + b.Size; end > expectSize {
						expectSize = end
					}
				}
			}
			reused, ok, reuseErr := tryReuseStagedDest(ctx, stagedReuseOptions{
				stageRoot:          root,
				destLeaf:           destLeaf,
				workLeaf:           partLeaf,
				destPath:           dest,
				expectSHA256:       opt.Feed.SHA256,
				expectSize:         expectSize,
				maxBytes:           maxBytes,
				blockMap:           &opt.BlockMap,
				requireSignature:   opt.RequireSignature,
				expectedPublisher:  opt.ExpectedPublisher,
				onPhase:            opt.OnPhase,
				onProgress:         opt.OnProgress,
				preserveOnMismatch: sameFilePath(opt.OldPath, dest),
			})
			if reuseErr != nil {
				_ = root.Close()
				return ApplyResult{}, reuseErr
			}
			if ok {
				_ = root.Close()
				closeOld()
				if opt.Start && CanStartStaged(reused) {
					return StartStaged(reused)
				}
				return reused, nil
			}
			partial, _ = root.Open(partLeaf)
			_ = root.Close()
		}
		if partial != nil {
			defer partial.Close()
			if st, err := partial.Stat(); err == nil {
				partialSize = st.Size()
			}
		}
	}

	need := make([]int, 0, len(opt.BlockMap.Blocks))
	for i, b := range opt.BlockMap.Blocks {
		if ctx.Err() != nil {
			return ApplyResult{}, ctx.Err()
		}
		if partial != nil && blockReusable(partial, partialSize, b) {
			continue
		}
		if !blockReusable(old, oldSize, b) {
			need = append(need, i)
		}
	}
	if partial != nil {
		partial.Close()
		partial = nil
	}

	if len(need) > 0 {
		first := opt.BlockMap.Blocks[need[0]]
		reportStagePhase(ctx, opt.OnPhase, StageDownloading)
		data, err := FetchRange(ctx, releaseURL, first.Offset, first.Size, client)
		if errors.Is(err, ErrRangeUnsupported) {
			closeOld()
			return downloadFullAndVerify(ctx, opt)
		}
		if err != nil {
			return ApplyResult{}, err
		}
		return reconstructFromBlocks(ctx, opt, old, closeOld, oldSize, need, data)
	}
	return reconstructFromBlocks(ctx, opt, old, closeOld, oldSize, nil, nil)
}

func reconstructFromBlocks(ctx context.Context, opt PatchOptions, old *os.File, closeOld func(), oldSize int64, need []int, firstRange []byte) (ApplyResult, error) {
	info := opt.BlockMap
	if _, err := validateDownloadURL(opt.Feed.URL); err != nil {
		return ApplyResult{}, err
	}
	client := hardenDownloadClient(ctx, opt.HTTPClient, 5*time.Minute)
	releaseURL := strings.TrimSpace(opt.Feed.URL)

	destDir, destLeaf, _, dest, _, err := resolveStagePaths(opt.DestDir, releaseURL, false)
	if err != nil {
		return ApplyResult{}, err
	}
	usePart := opt.Resume || sameFilePath(opt.OldPath, dest)
	destDir, destLeaf, partLeaf, dest, part, err := resolveStagePaths(destDir, releaseURL, usePart)
	if err != nil {
		return ApplyResult{}, err
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return ApplyResult{}, err
	}
	stageRoot, err := os.OpenRoot(destDir)
	if err != nil {
		return ApplyResult{}, err
	}
	defer stageRoot.Close()

	outSize := info.FileSize
	if outSize <= 0 {
		for _, b := range info.Blocks {
			if end := b.Offset + b.Size; end > outSize {
				outSize = end
			}
		}
	}
	maxBytes := opt.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 512 << 20
	}
	if outSize > maxBytes {
		return ApplyResult{}, fmt.Errorf("reconstructed size %d exceeds limit", outSize)
	}

	if err := stageRoot.Remove(partLeaf + ".json"); err != nil && !os.IsNotExist(err) {
		return ApplyResult{}, err
	}
	var f *os.File
	if opt.Resume {
		f, err = stageRoot.OpenFile(partLeaf, os.O_CREATE|os.O_RDWR, 0600)
	} else {
		f, err = stageRoot.Create(partLeaf)
	}
	if err != nil {
		return ApplyResult{}, err
	}
	cleanup := true
	retainPartial := opt.Resume
	defer func() {
		_ = f.Close()
		if cleanup && !retainPartial {
			_ = stageRoot.Remove(partLeaf)
		}
	}()
	if err := f.Truncate(outSize); err != nil {
		return ApplyResult{}, err
	}

	needSet := make(map[int]struct{}, len(need))
	for _, i := range need {
		needSet[i] = struct{}{}
	}
	copied, fetched := 0, 0
	var completed int64
	var lastProgress time.Time
	progress := func(n int64) {
		completed += n
		done := outSize > 0 && completed >= outSize
		if opt.OnProgress != nil && (lastProgress.IsZero() || time.Since(lastProgress) >= 100*time.Millisecond || done) {
			lastProgress = time.Now()
			opt.OnProgress(completed, outSize)
		}
	}
	for i, b := range info.Blocks {
		if ctx.Err() != nil {
			return ApplyResult{}, ctx.Err()
		}
		isFirstNeeded := len(need) > 0 && i == need[0] && firstRange != nil
		if opt.Resume && !isFirstNeeded && blockReusable(f, outSize, b) {
			copied++
			progress(b.Size)
			continue
		}
		if _, err := f.Seek(b.Offset, io.SeekStart); err != nil {
			return ApplyResult{}, fmt.Errorf("block %d: seek dest: %w", i, err)
		}
		if _, ok := needSet[i]; !ok {
			if _, err := old.Seek(b.Offset, io.SeekStart); err != nil {
				return ApplyResult{}, fmt.Errorf("block %d: seek old: %w", i, err)
			}
			if _, err := io.CopyN(f, old, b.Size); err != nil {
				return ApplyResult{}, fmt.Errorf("block %d: copy old: %w", i, err)
			}
			copied++
			progress(b.Size)
			continue
		}
		var data []byte
		if isFirstNeeded {
			data = firstRange
			firstRange = nil
		} else {
			var err error
			data, err = FetchRange(ctx, releaseURL, b.Offset, b.Size, client)
			if err != nil {
				return ApplyResult{}, fmt.Errorf("block %d: %w", i, err)
			}
		}
		if int64(len(data)) != b.Size {
			return ApplyResult{}, fmt.Errorf("block %d: range length mismatch", i)
		}
		if _, err := f.Write(data); err != nil {
			return ApplyResult{}, fmt.Errorf("block %d: write: %w", i, err)
		}
		fetched++
		progress(b.Size)
	}
	if err := f.Close(); err != nil {
		return ApplyResult{}, err
	}
	// Release the source file handle before verifying/renaming so Windows allows
	// replacing opt.OldPath in place when sameFilePath(opt.OldPath, dest).
	if closeOld != nil {
		closeOld()
	}

	reportStagePhase(ctx, opt.OnPhase, StageVerifying)
	sum, n, err := hashFileBounded(part, maxBytes)
	if err != nil {
		return ApplyResult{}, err
	}
	if opt.Feed.Size > 0 && n != opt.Feed.Size {
		retainPartial = false
		return ApplyResult{}, fmt.Errorf("size mismatch: got %d want %d", n, opt.Feed.Size)
	}
	expect := strings.ToLower(strings.TrimSpace(opt.Feed.SHA256))
	if expect != "" && expect != sum {
		retainPartial = false
		return ApplyResult{}, fmt.Errorf("sha256 mismatch")
	}
	if err := VerifyBlockMap(part, info); err != nil {
		retainPartial = false
		return ApplyResult{}, fmt.Errorf("blockmap verify failed: %w", err)
	}

	sig, err := CheckSignature(ctx, part, VerifyOptions{
		RequireSignature:  opt.RequireSignature,
		ExpectedPublisher: opt.ExpectedPublisher,
	})
	if err != nil {
		retainPartial = opt.Resume && ctx.Err() != nil
		return ApplyResult{}, err
	}

	if err := ctx.Err(); err != nil {
		return ApplyResult{}, err
	}
	if partLeaf != destLeaf {
		if err := stageRoot.Rename(partLeaf, destLeaf); err != nil {
			return ApplyResult{}, err
		}
	}
	_ = stageRoot.Remove(partLeaf + ".json")
	cleanup = false
	out := ApplyResult{
		Path:          dest,
		Message:       fmt.Sprintf("staged %s; blockmap verified (block patch; copied %d, fetched %d", dest, copied, fetched),
		SHA256:        sum,
		Size:          n,
		Signature:     sig.Status,
		Publisher:     sig.Publisher,
		UsedRange:     fetched > 0,
		CopiedBlocks:  copied,
		FetchedBlocks: fetched,
	}
	if fetched > 0 {
		out.Message += " via Range)"
	} else {
		out.Message += ")"
	}
	if expect != "" {
		out.Message += "; sha256 ok"
	}
	if sig.Status == SignatureValid {
		label := "signature"
		if runtime.GOOS == "windows" {
			label = "authenticode"
		} else if runtime.GOOS == "darwin" {
			label = "codesign"
		}
		out.Message += "; " + label + " ok"
	}
	if opt.Start && CanStartStaged(out) {
		return StartStaged(out)
	}
	return out, nil
}

func downloadFullAndVerify(ctx context.Context, opt PatchOptions) (ApplyResult, error) {
	res, err := DownloadAndStageOpts(ctx, StageOptions{
		Resume:            opt.Resume,
		ReleaseURL:        opt.Feed.URL,
		DestDir:           opt.DestDir,
		Start:             false,
		HTTPClient:        opt.HTTPClient,
		ExpectSHA256:      opt.Feed.SHA256,
		ExpectSize:        opt.Feed.Size,
		MaxBytes:          opt.MaxBytes,
		OnProgress:        opt.OnProgress,
		OnPhase:           opt.OnPhase,
		RequireSignature:  opt.RequireSignature,
		ExpectedPublisher: opt.ExpectedPublisher,
	})
	if err != nil {
		return ApplyResult{}, err
	}
	if err := VerifyBlockMap(res.Path, opt.BlockMap); err != nil {
		_ = os.Remove(res.Path)
		return ApplyResult{}, fmt.Errorf("blockmap verify failed: %w", err)
	}
	res.Message += "; blockmap verified (full download; Range unsupported)"
	res.UsedRange = false
	if opt.Start && CanStartStaged(res) {
		return StartStaged(res)
	}
	return res, nil
}

func blockReusable(old *os.File, oldSize int64, b BlockEntry) bool {
	if b.Offset < 0 || b.Size <= 0 || b.Offset+b.Size > oldSize {
		return false
	}
	if _, err := old.Seek(b.Offset, io.SeekStart); err != nil {
		return false
	}
	h := sha256.New()
	if _, err := io.CopyN(h, old, b.Size); err != nil {
		return false
	}
	got := hex.EncodeToString(h.Sum(nil))
	want := strings.ToLower(strings.TrimSpace(b.SHA256))
	return got == want
}

func hashFileBounded(path string, maxBytes int64) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", 0, err
	}
	if n > maxBytes {
		return "", 0, fmt.Errorf("installer exceeds size limit")
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

const (
	defaultStageFileName = "WhaleIsle-update.exe"
	defaultStageExeName  = defaultStageFileName
	defaultStageDmgName  = "WhaleIsle-update.dmg"
	maxStageFileNameLen  = 128
)

func hasWindowsDrivePrefix(name string) bool {
	return len(name) >= 2 && name[1] == ':' && ((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= 'A' && name[0] <= 'Z'))
}

func fallbackStageFileName(candidate string) string {
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(candidate)), ".dmg") {
		return defaultStageDmgName
	}
	return defaultStageFileName
}

func isSafeStageFileName(name string) bool {
	if name == "" || len(name) > maxStageFileNameLen || name == "." || name == ".." {
		return false
	}
	if name[0] == '.' || name[len(name)-1] == '.' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func stageLeafName(releaseURL string) string {
	u, err := url.Parse(strings.TrimSpace(releaseURL))
	if err != nil || u.Path == "" || strings.HasSuffix(u.Path, "/") {
		return defaultStageFileName
	}
	candidate := path.Base(u.Path)
	if strings.ContainsRune(candidate, 0) || hasWindowsDrivePrefix(candidate) || !isSafeStageFileName(candidate) {
		return fallbackStageFileName(candidate)
	}
	leaf, err := rootio.ValidateSingleName(candidate)
	if err != nil || !isSafeStageFileName(leaf) {
		return fallbackStageFileName(candidate)
	}
	return leaf
}

func stageFileName(destDir, releaseURL string) string {
	return filepath.Join(filepath.Clean(destDir), stageLeafName(releaseURL))
}

func resolveStageDir(destDir string) string {
	if strings.TrimSpace(destDir) == "" {
		destDir = filepath.Join(os.TempDir(), "whaleisle-updates")
	}
	return filepath.Clean(destDir)
}

func ensurePathWithinDir(baseDir, targetPath string) error {
	absBase, err := filepath.Abs(filepath.Clean(baseDir))
	if err != nil {
		return fmt.Errorf("resolve staging directory: %w", err)
	}
	absTarget, err := filepath.Abs(filepath.Clean(targetPath))
	if err != nil {
		return fmt.Errorf("resolve staging target: %w", err)
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return fmt.Errorf("staging path escapes destination directory: %w", err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) || strings.ContainsAny(rel, `/\`) {
		return fmt.Errorf("staging path %q escapes destination directory %q", targetPath, baseDir)
	}
	if _, err := rootio.ValidateSingleName(rel); err != nil {
		return fmt.Errorf("staging path %q escapes destination directory %q: %w", targetPath, baseDir, err)
	}
	return nil
}

func resolveStagePaths(destDir, releaseURL string, usePart bool) (cleanDir, destLeaf, workLeaf, destPath, workPath string, err error) {
	cleanDir = resolveStageDir(destDir)
	destLeaf = stageLeafName(releaseURL)
	if _, err = rootio.ValidateSingleName(destLeaf); err != nil {
		return "", "", "", "", "", err
	}
	workLeaf = destLeaf
	if usePart {
		workLeaf = destLeaf + ".part"
	}
	if _, err = rootio.ValidateSingleName(workLeaf); err != nil {
		return "", "", "", "", "", err
	}
	metaLeaf := workLeaf + ".json"
	if _, err = rootio.ValidateSingleName(metaLeaf); err != nil {
		return "", "", "", "", "", err
	}
	destPath = filepath.Join(cleanDir, destLeaf)
	workPath = filepath.Join(cleanDir, workLeaf)
	metaPath := filepath.Join(cleanDir, metaLeaf)
	if err = ensurePathWithinDir(cleanDir, destPath); err != nil {
		return "", "", "", "", "", err
	}
	if err = ensurePathWithinDir(cleanDir, workPath); err != nil {
		return "", "", "", "", "", err
	}
	if err = ensurePathWithinDir(cleanDir, metaPath); err != nil {
		return "", "", "", "", "", err
	}
	return cleanDir, destLeaf, workLeaf, destPath, workPath, nil
}

func sameFilePath(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return strings.EqualFold(aa, bb)
}
