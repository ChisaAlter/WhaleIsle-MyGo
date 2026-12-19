package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"whaleisle/internal/rootio"
)

const partialModeFull = "full"

type partialIdentity struct {
	URL, SHA256 string
	Size        int64
	Mode        string `json:"Mode,omitempty"`
}

type stagedReuseOptions struct {
	stageRoot          *os.Root
	destLeaf           string
	workLeaf           string
	destPath           string
	expectSHA256       string
	expectSize         int64
	maxBytes           int64
	blockMap           *BlockMapInfo
	requireSignature   bool
	expectedPublisher  string
	onPhase            func(StagePhase)
	onProgress         func(int64, int64)
	preserveOnMismatch bool
}

func hashRootFileBounded(stageRoot *os.Root, leaf string, maxBytes int64) (string, int64, error) {
	f, err := stageRoot.Open(leaf)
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

func verifyRootBlockMap(stageRoot *os.Root, leaf string, info BlockMapInfo) error {
	f, err := stageRoot.Open(leaf)
	if err != nil {
		return err
	}
	defer f.Close()
	return verifyBlockMapFile(f, info)
}

func tryReuseStagedDest(ctx context.Context, opt stagedReuseOptions) (ApplyResult, bool, error) {
	if opt.stageRoot == nil || opt.expectSize <= 0 || opt.maxBytes <= 0 || opt.expectSize > opt.maxBytes {
		return ApplyResult{}, false, nil
	}
	expect := strings.ToLower(strings.TrimSpace(opt.expectSHA256))
	if opt.blockMap == nil && expect == "" {
		return ApplyResult{}, false, nil
	}
	st, err := opt.stageRoot.Lstat(opt.destLeaf)
	if err != nil {
		if os.IsNotExist(err) {
			return ApplyResult{}, false, nil
		}
		if !opt.preserveOnMismatch {
			_ = opt.stageRoot.Remove(opt.destLeaf)
		}
		return ApplyResult{}, false, nil
	}
	removeCorrupt := func() {
		if !opt.preserveOnMismatch {
			_ = opt.stageRoot.Remove(opt.destLeaf)
		}
	}
	if !st.Mode().IsRegular() || st.Size() != opt.expectSize {
		removeCorrupt()
		return ApplyResult{}, false, nil
	}
	reportStagePhase(ctx, opt.onPhase, StageVerifying)
	sum, n, err := hashRootFileBounded(opt.stageRoot, opt.destLeaf, opt.maxBytes)
	if err != nil || n != opt.expectSize || (expect != "" && expect != sum) {
		removeCorrupt()
		return ApplyResult{}, false, nil
	}
	if opt.blockMap != nil {
		if err := verifyRootBlockMap(opt.stageRoot, opt.destLeaf, *opt.blockMap); err != nil {
			removeCorrupt()
			return ApplyResult{}, false, nil
		}
	}
	sig, err := CheckSignature(ctx, opt.destPath, VerifyOptions{
		RequireSignature:  opt.requireSignature,
		ExpectedPublisher: opt.expectedPublisher,
	})
	if err != nil {
		if ctx.Err() != nil {
			return ApplyResult{}, false, ctx.Err()
		}
		removeCorrupt()
		return ApplyResult{}, false, nil
	}
	if err := ctx.Err(); err != nil {
		return ApplyResult{}, false, err
	}
	if opt.onProgress != nil {
		opt.onProgress(n, n)
	}
	if err := ctx.Err(); err != nil {
		return ApplyResult{}, false, err
	}
	if opt.workLeaf != "" && opt.workLeaf != opt.destLeaf {
		_ = opt.stageRoot.Remove(opt.workLeaf)
		_ = opt.stageRoot.Remove(opt.workLeaf + ".json")
	}
	out := ApplyResult{
		Path:      opt.destPath,
		Message:   "staged " + opt.destPath,
		SHA256:    sum,
		Size:      n,
		Signature: sig.Status,
		Publisher: sig.Publisher,
	}
	if opt.blockMap != nil {
		out.CopiedBlocks = len(opt.blockMap.Blocks)
		out.Message = fmt.Sprintf("staged %s; blockmap verified (reused staged installer)", opt.destPath)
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
	return out, true, nil
}

func receiveUpdatePayload(ctx context.Context, opt StageOptions, client *http.Client, stageRoot *os.Root, destDir, workLeaf string, maxBytes int64) (int64, string, error) {
	if stageRoot == nil {
		return 0, "", fmt.Errorf("staging root handle is required")
	}
	if _, err := rootio.ValidateSingleName(workLeaf); err != nil {
		return 0, "", err
	}
	metaLeaf := workLeaf + ".json"
	if _, err := rootio.ValidateSingleName(metaLeaf); err != nil {
		return 0, "", err
	}
	cleanDir := filepath.Clean(destDir)
	if err := ensurePathWithinDir(cleanDir, filepath.Join(cleanDir, workLeaf)); err != nil {
		return 0, "", err
	}
	if err := ensurePathWithinDir(cleanDir, filepath.Join(cleanDir, metaLeaf)); err != nil {
		return 0, "", err
	}

	var offset int64
	identity := partialIdentity{
		URL:    opt.ReleaseURL,
		SHA256: strings.ToLower(strings.TrimSpace(opt.ExpectSHA256)),
		Size:   opt.ExpectSize,
		Mode:   partialModeFull,
	}
	if opt.Resume {
		if identity.SHA256 == "" || identity.Size <= 0 {
			return 0, "", fmt.Errorf("resuming requires the exact installer digest and size")
		}
		var previous partialIdentity
		if raw, err := stageRoot.ReadFile(metaLeaf); err == nil && json.Unmarshal(raw, &previous) == nil && previous == identity {
			if st, err := stageRoot.Stat(workLeaf); err == nil && st.Mode().IsRegular() && st.Size() <= identity.Size {
				offset = st.Size()
			}
		}
		if offset == 0 {
			if err := stageRoot.Remove(workLeaf); err != nil && !os.IsNotExist(err) {
				return 0, "", err
			}
		}
		raw, _ := json.Marshal(identity)
		if err := stageRoot.WriteFile(metaLeaf, raw, 0600); err != nil {
			return 0, "", err
		}
	}
	var body io.ReadCloser
	if offset == 0 || offset != opt.ExpectSize {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, opt.ReleaseURL, nil)
		if err != nil {
			return 0, "", err
		}
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, "", err
		}
		body = resp.Body
		defer body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return 0, "", fmt.Errorf("download HTTP %d", resp.StatusCode)
		}
		if offset > 0 {
			if resp.StatusCode == http.StatusOK {
				offset = 0
			} else if resp.StatusCode != http.StatusPartialContent || !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", offset)) {
				return 0, "", fmt.Errorf("installer resume range mismatch")
			}
		}
	}
	h := sha256.New()
	if offset > 0 {
		f, err := stageRoot.Open(workLeaf)
		if err != nil {
			return 0, "", err
		}
		n, err := io.CopyN(h, f, offset)
		f.Close()
		if err != nil || n != offset {
			return 0, "", fmt.Errorf("partial installer changed while resuming")
		}
	}
	if opt.OnProgress != nil {
		opt.OnProgress(offset, opt.ExpectSize)
	}
	n := offset
	if body != nil {
		flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		if offset > 0 {
			flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
		}
		f, err := stageRoot.OpenFile(workLeaf, flags, 0600)
		if err != nil {
			return 0, "", err
		}
		progress := &stageProgressWriter{notify: func(received, total int64) {
			if opt.OnProgress != nil {
				opt.OnProgress(offset+received, total)
			}
		}, total: opt.ExpectSize}
		written, copyErr := io.Copy(io.MultiWriter(f, h, progress), io.LimitReader(body, maxBytes-offset+1))
		n += written
		closeErr := f.Close()
		if copyErr == nil {
			copyErr = closeErr
		}
		if copyErr == nil {
			copyErr = ctx.Err()
		}
		if copyErr == nil && n > maxBytes {
			copyErr = fmt.Errorf("installer exceeds download size limit")
		}
		if copyErr != nil {
			if !opt.Resume {
				_ = stageRoot.Remove(workLeaf)
			}
			return n, "", copyErr
		}
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}
