package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"whaleisle/internal/paths"
	"whaleisle/internal/startuptrace"
)

const (
	officeOverlayFile     = "desktop-office.patch.yml"
	officeOverlayDir      = "office"
	officeReceiptFile     = "office-payload.json"
	officeHashDomain      = "whaleisle-office-payload-v1\x00"
	officeTreeMetaDomain  = "whaleisle-office-tree-meta-v1\x00"
	officeHostVersion     = "0.2.2-rc.5"
	envOfficeVerifyStrict = "WHALEISLE_OFFICE_VERIFY_STRICT"

	officeTreeMaxEntries             = 150_000
	officeHashMaxWorkers             = 4
	officeHashChunkSize              = 512 * 1024
	officeHashSmallFileLimit         = 64 * 1024
	officeHashMemoryBudget           = 16 << 20
	officeHashWindowSize             = 32
	officeTreeDiskCacheMax           = 16
	officeTreeDiskCacheSchemaVersion = 2
)

// Set only by the release build from the independently approved carrier hash.
// A receipt placed beside a modified payload cannot replace the compiled pin.
var bundledOfficeTreeSHA256 string

var (
	officeHex     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	officeVersion = regexp.MustCompile(`^\d+\.\d+\.\d+([+-][0-9A-Za-z.-]+)?$`)
)

type officeManifest struct {
	Platform       string            `json:"platform"`
	Arch           string            `json:"arch"`
	DesktopVersion string            `json:"desktopVersion"`
	PayloadDigest  string            `json:"payloadDigest"`
	Node           string            `json:"node"`
	Python         string            `json:"python"`
	Pnpm           string            `json:"pnpm"`
	PythonPackages map[string]string `json:"pythonPackages"`
	Components     json.RawMessage   `json:"components"` // prior incompatible manifests fail closed
}

type officeReceipt struct {
	SchemaVersion         int    `json:"schemaVersion"`
	Platform              string `json:"platform"`
	Arch                  string `json:"arch"`
	TreeSHA256            string `json:"treeSHA256"`
	RuntimeManifestSHA256 string `json:"runtimeManifestSHA256"`
	KitVersion            string `json:"kitVersion"`
}

func officeReadSmall(file string, dst any) ([]byte, error) {
	st, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 1<<20 {
		return nil, errors.New("not a bounded regular metadata file")
	}
	data, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(data, dst)
	}
	return data, err
}

func officePE64(file string) bool {
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	program, err := os.Open(file)
	if err != nil {
		return false
	}
	defer program.Close()
	var header [64]byte
	if _, err := program.ReadAt(header[:], 0); err != nil || binary.LittleEndian.Uint16(header[:]) != 0x5a4d {
		return false
	}
	offset := int64(binary.LittleEndian.Uint32(header[60:]))
	if offset < 64 || offset+26 > min(st.Size(), 1<<20) {
		return false
	}
	_, err = program.ReadAt(header[:26], offset)
	return err == nil && binary.LittleEndian.Uint32(header[:]) == 0x4550 &&
		binary.LittleEndian.Uint16(header[4:]) == 0x8664 && binary.LittleEndian.Uint16(header[24:]) == 0x20b
}

func officeUnder(base, candidate string) (string, error) {
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, resolved)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return "", errors.New("Office Host dependency escapes the verified runtime")
	}
	return resolved, nil
}

// Office plugins come from the already verified rc.5 graph, not from the
// primary payload's path, a user profile, cwd, or Node search path.
func verifyOfficeHost(harnessRoot, wantKit string) (string, error) {
	if !filepath.IsAbs(harnessRoot) {
		return "", errors.New("absolute verified Host root required")
	}
	hr, err := filepath.EvalSymlinks(harnessRoot)
	if err != nil {
		return "", err
	}
	pkg := func(rel, name, version string) (string, error) {
		dir, err := officeUnder(hr, filepath.Join(hr, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		var m struct{ Name, Version string }
		if _, err := officeReadSmall(filepath.Join(dir, "package.json"), &m); err != nil || m.Name != name || m.Version != version {
			return "", fmt.Errorf("Office Host package %s must match %s", name, version)
		}
		return dir, nil
	}
	for _, required := range []struct{ rel, name string }{
		{"packages/skill/tool-workspace-dependencies", "dsh-tool-workspace-dependencies"},
		{"packages/skill/skill-office", "dsh-skill-office"},
		{"packages/document/office-kit", "dsh-office-kit"},
	} {
		dir, err := pkg(required.rel, "@deepseek-ai/"+required.name, officeHostVersion)
		if err != nil {
			return "", err
		}
		js, err := os.Lstat(filepath.Join(dir, "lib", "index.js"))
		if err != nil || !js.Mode().IsRegular() || js.Size() < 1 {
			return "", fmt.Errorf("Office Host package is not built: %s", required.name)
		}
	}
	kit, err := pkg("packages/document/office-kit/node_modules/@deepseek-ai/libreoffice-kit", "@deepseek-ai/libreoffice-kit", wantKit)
	if err != nil {
		return "", err
	}
	engine, err := pkg(filepath.ToSlash(filepath.Join(mustRelative(hr, kit), "node_modules", "@deepseek-ai", "libreoffice-kit-win32-x64")),
		"@deepseek-ai/libreoffice-kit-win32-x64", wantKit)
	if err != nil {
		return "", errors.New("matching Windows x64 native LibreOffice Kit is required; WASM is not this carrier")
	}
	var pre struct {
		Status, Platform, Version string
		Engine                    struct{ Kind, Executable, ProgramDirectory string }
	}
	if _, err := officeReadSmall(filepath.Join(engine, "prebuilds.json"), &pre); err != nil ||
		pre.Status != "built" || pre.Platform != "win32-x64" || pre.Version != wantKit || pre.Engine.Kind != "native" ||
		!filepath.IsLocal(filepath.FromSlash(pre.Engine.Executable)) || !filepath.IsLocal(filepath.FromSlash(pre.Engine.ProgramDirectory)) {
		return "", errors.New("Office native engine metadata does not match the Kit")
	}
	exe, err := officeUnder(engine, filepath.Join(engine, filepath.FromSlash(pre.Engine.Executable)))
	if err != nil || !officePE64(exe) {
		return "", errors.New("Office native engine executable is not Windows x64")
	}
	program, err := officeUnder(engine, filepath.Join(engine, filepath.FromSlash(pre.Engine.ProgramDirectory)))
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(program); err != nil || !st.IsDir() {
		return "", errors.New("Office native engine program directory is absent")
	}
	assets, err := officeUnder(hr, filepath.Join(hr, "packages", "skill", "skill-office", "assets"))
	if err != nil {
		return "", err
	}
	for _, skill := range []string{"office", "office-docx", "office-pptx", "office-xlsx"} {
		skillPath, err := officeUnder(assets, filepath.Join(assets, skill, "SKILL.md"))
		if err != nil {
			return "", fmt.Errorf("bundled Office skill is missing: %s", skill)
		}
		if st, err := os.Lstat(skillPath); err != nil || !st.Mode().IsRegular() || st.Size() < 1 {
			return "", fmt.Errorf("bundled Office skill is unavailable: %s", skill)
		}
	}
	return assets, nil
}

func mustRelative(base, name string) string {
	// name was returned by officeUnder(base, …).
	rel, _ := filepath.Rel(base, name)
	return rel
}

type officeTreeFile struct {
	relPath   string
	info      fs.FileInfo
	size      int64
	mtimeNano int64
}

type officeTreeScan struct {
	files          []officeTreeFile
	treeMetaDigest string
	entryCount     int
	totalBytes     int64
}

type officeAnchorStamp struct {
	Size      int64 `json:"size"`
	MtimeNano int64 `json:"mtimeNano"`
}

type officeAnchorFingerprint struct {
	ReceiptSHA256   string            `json:"receiptSHA256"`
	ManifestSHA256  string            `json:"manifestSHA256"`
	Receipt         officeAnchorStamp `json:"receipt"`
	Manifest        officeAnchorStamp `json:"manifest"`
	PayloadDir      officeAnchorStamp `json:"payloadDir"`
	PayloadRootHash string            `json:"payloadRootHash"`
	NodeExe         officeAnchorStamp `json:"nodeExe"`
	PythonExe       officeAnchorStamp `json:"pythonExe"`
	NodeModulesDir  officeAnchorStamp `json:"nodeModulesDir"`
	SitePackagesDir officeAnchorStamp `json:"sitePackagesDir"`
	HasPnpm         bool              `json:"hasPnpm"`
	PnpmMjs         officeAnchorStamp `json:"pnpmMjs"`
}

func statOfficeRegularAnchor(path string, requireNonEmpty bool) (officeAnchorStamp, bool) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return officeAnchorStamp{}, false
	}
	if requireNonEmpty && st.Size() <= 0 {
		return officeAnchorStamp{}, false
	}
	return officeAnchorStamp{Size: st.Size(), MtimeNano: st.ModTime().UnixNano()}, true
}

func statOfficeDirAnchor(path string) (officeAnchorStamp, bool) {
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return officeAnchorStamp{}, false
	}
	return officeAnchorStamp{Size: st.Size(), MtimeNano: st.ModTime().UnixNano()}, true
}

// collectOfficeAnchorFingerprint captures a fixed-size O(1) metadata fingerprint
// of the critical carrier anchors so L1/L2 warm starts do not walk the entire
// primary-runtime tree before launching the Host.
func collectOfficeAnchorFingerprint(receiptPath, payload, receiptSHA256, manifestSHA256 string, hasPnpm bool) (officeAnchorFingerprint, bool) {
	fp := officeAnchorFingerprint{
		ReceiptSHA256:  receiptSHA256,
		ManifestSHA256: manifestSHA256,
		HasPnpm:        hasPnpm,
	}
	var ok bool
	if fp.Receipt, ok = statOfficeRegularAnchor(receiptPath, true); !ok {
		return officeAnchorFingerprint{}, false
	}
	if fp.Manifest, ok = statOfficeRegularAnchor(filepath.Join(payload, "runtime.json"), true); !ok {
		return officeAnchorFingerprint{}, false
	}
	if fp.PayloadDir, ok = statOfficeDirAnchor(payload); !ok {
		return officeAnchorFingerprint{}, false
	}
	rootEntries, err := os.ReadDir(payload)
	if err != nil {
		return officeAnchorFingerprint{}, false
	}
	rootHash := sha256.New()
	for _, entry := range rootEntries {
		_, _ = io.WriteString(rootHash, entry.Name())
		_, _ = rootHash.Write([]byte{0})
	}
	fp.PayloadRootHash = hex.EncodeToString(rootHash.Sum(nil))
	if fp.NodeExe, ok = statOfficeRegularAnchor(filepath.Join(payload, "dependencies", "node", "bin", "node.exe"), true); !ok {
		return officeAnchorFingerprint{}, false
	}
	if fp.PythonExe, ok = statOfficeRegularAnchor(filepath.Join(payload, "dependencies", "python", "python.exe"), true); !ok {
		return officeAnchorFingerprint{}, false
	}
	if fp.NodeModulesDir, ok = statOfficeDirAnchor(filepath.Join(payload, "dependencies", "node", "node_modules")); !ok {
		return officeAnchorFingerprint{}, false
	}
	if fp.SitePackagesDir, ok = statOfficeDirAnchor(filepath.Join(payload, "dependencies", "python", "Lib", "site-packages")); !ok {
		return officeAnchorFingerprint{}, false
	}
	if hasPnpm {
		if fp.PnpmMjs, ok = statOfficeRegularAnchor(filepath.Join(payload, "dependencies", "pnpm", "bin", "pnpm.mjs"), true); !ok {
			return officeAnchorFingerprint{}, false
		}
	}
	return fp, true
}

type verifiedOfficeRuntimeEntry struct {
	receiptRaw     string
	manifestRaw    string
	anchors        officeAnchorFingerprint
	treeMetaDigest string
	entryCount     int
	totalBytes     int64
	assets         string
}

// persistedOfficeTreeEntry records a full-tree SHA-256 verification together
// with the O(1) critical-anchor fingerprint and full-tree metadata summary.
//
// Trust boundary: on non-strict warm starts (L1/L2 fast path), critical anchors
// (office-payload.json, runtime.json, primary-runtime root, node.exe,
// python.exe, node_modules, site-packages, and declared pnpm.mjs) are checked
// synchronously before Host launch, whereas single-file tampering inside deep
// subdirectories is shifted from synchronous pre-launch blocking to a
// non-blocking background full-tree metadata audit that invalidates L1 and L2
// caches so the next start performs synchronous full re-verification. For high-
// security environments requiring synchronous full-tree tamper interception on
// every start, rely on OS directory ACLs or set WHALEISLE_OFFICE_VERIFY_STRICT=1
// (which bypasses L1, L2, and O(1) anchor fast paths and hashes every file byte
// unconditionally).
type persistedOfficeTreeEntry struct {
	SchemaVersion  int                     `json:"schemaVersion"`
	TrustedTree    string                  `json:"trustedTree"`
	PayloadPath    string                  `json:"payloadPath"`
	ReceiptSHA256  string                  `json:"receiptSHA256"`
	TreeMetaDigest string                  `json:"treeMetaDigest"`
	EntryCount     int                     `json:"entryCount"`
	TotalBytes     int64                   `json:"totalBytes"`
	Anchors        officeAnchorFingerprint `json:"anchors"`
}

var (
	verifiedOfficeRuntimeCache sync.Map // clean(parent)\x00clean(vendor)\x00clean(harness)\x00trustedTree -> verifiedOfficeRuntimeEntry

	officeTreeDiskMu      sync.Mutex
	officeTreeDiskPath    string
	officeTreeDiskEntries map[string]persistedOfficeTreeEntry

	officeBgAuditMu        sync.Mutex
	officeBgAuditScheduled = map[string]bool{}
	officeBgAuditWG        sync.WaitGroup

	// Test hook invoked whenever full-tree byte hashing executes.
	onOfficeTreeHashCall atomic.Pointer[func(string)]

	officeChunkPool = sync.Pool{
		New: func() any {
			b := make([]byte, officeHashChunkSize)
			return &b
		},
	}
)

func waitOfficeBackgroundAudits() {
	officeBgAuditWG.Wait()
}

func officeVerifyStrict() bool {
	v := strings.TrimSpace(os.Getenv(envOfficeVerifyStrict))
	return v == "1" || strings.EqualFold(v, "true")
}

func officeTreeDiskCacheFile() (userData string, cachePath string) {
	userData = paths.UserDataDir()
	// A test must never write the user's real data directory. Without an explicit
	// override the cache degrades to no cache in a test binary.
	if userData == "" || (testingProcess() && strings.TrimSpace(os.Getenv(paths.EnvUserData)) == "") {
		return "", ""
	}
	return userData, filepath.Join(userData, "cache", "office-runtime-tree-v1.json")
}

func officeTreeDiskKey(payloadPath, trustedTree string) string {
	return filepath.Clean(payloadPath) + "\x00" + trustedTree
}

func loadOfficeTreeDiskCacheLocked(cachePath string) {
	if officeTreeDiskPath == cachePath {
		return
	}
	officeTreeDiskPath = cachePath
	officeTreeDiskEntries = map[string]persistedOfficeTreeEntry{}
	if raw, err := os.ReadFile(cachePath); err == nil {
		var parsed map[string]persistedOfficeTreeEntry
		if json.Unmarshal(raw, &parsed) == nil && parsed != nil {
			officeTreeDiskEntries = parsed
		}
	}
}

func lookupOfficeTreeDiskCache(payloadPath, trustedTree string, anchors officeAnchorFingerprint) (persistedOfficeTreeEntry, string, bool) {
	_, cachePath := officeTreeDiskCacheFile()
	if cachePath == "" {
		return persistedOfficeTreeEntry{}, "", false
	}
	cleanPayload := filepath.Clean(payloadPath)
	key := officeTreeDiskKey(cleanPayload, trustedTree)
	officeTreeDiskMu.Lock()
	defer officeTreeDiskMu.Unlock()
	loadOfficeTreeDiskCacheLocked(cachePath)
	entry, ok := officeTreeDiskEntries[key]
	if !ok {
		return persistedOfficeTreeEntry{}, "", false
	}
	if entry.SchemaVersion != officeTreeDiskCacheSchemaVersion ||
		entry.TrustedTree != trustedTree ||
		entry.PayloadPath != cleanPayload ||
		entry.ReceiptSHA256 != anchors.ReceiptSHA256 ||
		entry.TreeMetaDigest == "" ||
		entry.Anchors != anchors {
		return persistedOfficeTreeEntry{}, "", false
	}
	return entry, cachePath, true
}

func saveOfficeTreeDiskCache(payloadPath, trustedTree string, scan officeTreeScan, anchors officeAnchorFingerprint) {
	userData, cachePath := officeTreeDiskCacheFile()
	if cachePath == "" || trustedTree == "" || anchors.ReceiptSHA256 == "" || scan.treeMetaDigest == "" {
		return
	}
	// Never create UserDataDir during preflight before desktop initialization.
	st, err := os.Stat(userData)
	if err != nil || !st.IsDir() {
		return
	}
	cleanPayload := filepath.Clean(payloadPath)
	key := officeTreeDiskKey(cleanPayload, trustedTree)
	officeTreeDiskMu.Lock()
	defer officeTreeDiskMu.Unlock()
	loadOfficeTreeDiskCacheLocked(cachePath)
	if len(officeTreeDiskEntries) >= officeTreeDiskCacheMax {
		clear(officeTreeDiskEntries)
	}
	officeTreeDiskEntries[key] = persistedOfficeTreeEntry{
		SchemaVersion:  officeTreeDiskCacheSchemaVersion,
		TrustedTree:    trustedTree,
		PayloadPath:    cleanPayload,
		ReceiptSHA256:  anchors.ReceiptSHA256,
		TreeMetaDigest: scan.treeMetaDigest,
		EntryCount:     scan.entryCount,
		TotalBytes:     scan.totalBytes,
		Anchors:        anchors,
	}
	encoded, err := json.Marshal(officeTreeDiskEntries)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		return
	}
	_ = writeFileAtomic(cachePath, encoded, 0o600)
}

func deleteOfficeTreeDiskCache(cachePath, payloadPath, trustedTree, expectedMetaDigest string) {
	if cachePath == "" {
		return
	}
	cleanPayload := filepath.Clean(payloadPath)
	key := officeTreeDiskKey(cleanPayload, trustedTree)
	officeTreeDiskMu.Lock()
	defer officeTreeDiskMu.Unlock()
	loadOfficeTreeDiskCacheLocked(cachePath)
	cur, ok := officeTreeDiskEntries[key]
	if !ok || (expectedMetaDigest != "" && cur.TreeMetaDigest != expectedMetaDigest) {
		return
	}
	delete(officeTreeDiskEntries, key)
	encoded, err := json.Marshal(officeTreeDiskEntries)
	if err != nil {
		return
	}
	if st, err := os.Stat(filepath.Dir(cachePath)); err != nil || !st.IsDir() {
		return
	}
	_ = writeFileAtomic(cachePath, encoded, 0o600)
}

func scheduleOfficeTreeBackgroundAudit(l1Key, cachePath, payload, trustedTree string, expected persistedOfficeTreeEntry) {
	auditKey := l1Key + "\x00" + expected.TreeMetaDigest
	officeBgAuditMu.Lock()
	if officeBgAuditScheduled[auditKey] {
		officeBgAuditMu.Unlock()
		return
	}
	officeBgAuditScheduled[auditKey] = true
	officeBgAuditWG.Add(1)
	officeBgAuditMu.Unlock()

	go func() {
		defer officeBgAuditWG.Done()
		endAudit := startuptrace.BeginWithDetail("runtime.verify.office.bg_audit")
		status := "ok"
		defer func() {
			endAudit("status=" + status)
		}()

		invalidate := func() {
			status = "invalidated"
			if cur, ok := verifiedOfficeRuntimeCache.Load(l1Key); ok {
				if entry, ok := cur.(verifiedOfficeRuntimeEntry); ok && entry.treeMetaDigest == expected.TreeMetaDigest {
					verifiedOfficeRuntimeCache.Delete(l1Key)
				}
			}
			deleteOfficeTreeDiskCache(cachePath, payload, trustedTree, expected.TreeMetaDigest)
			officeBgAuditMu.Lock()
			delete(officeBgAuditScheduled, auditKey)
			officeBgAuditMu.Unlock()
		}

		r, err := openOfficeTreeRoot(payload)
		if err != nil {
			invalidate()
			return
		}
		defer r.Close()
		scan, err := scanOfficeTreeRoot(r)
		if err != nil ||
			scan.treeMetaDigest != expected.TreeMetaDigest ||
			scan.entryCount != expected.EntryCount ||
			scan.totalBytes != expected.TotalBytes {
			invalidate()
		}
	}()
}

func openOfficeTreeRoot(source string) (*os.Root, error) {
	link, err := os.Lstat(source)
	if err != nil || !link.IsDir() || link.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("Office primary-runtime must be a plain directory")
	}
	return os.OpenRoot(source)
}

func scanOfficeTreeRoot(r *os.Root) (officeTreeScan, error) {
	metaHash := sha256.New()
	_, _ = io.WriteString(metaHash, officeTreeMetaDomain)
	seen := make(map[string]bool)
	var (
		files      []officeTreeFile
		totalBytes int64
		scratch    []byte
	)
	err := fs.WalkDir(r.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == "." {
			return nil
		}
		lower := strings.ToLower(name)
		if strings.ContainsAny(name, ":\\\x00\r\n") || seen[lower] || len(seen) >= officeTreeMaxEntries ||
			!filepath.IsLocal(filepath.FromSlash(name)) || entry.Type()&os.ModeSymlink != 0 {
			return errors.New("unsafe or ambiguous path in Office primary-runtime")
		}
		seen[lower] = true
		if entry.IsDir() {
			scratch = scratch[:0]
			scratch = append(scratch, 'D', 0)
			scratch = append(scratch, name...)
			scratch = append(scratch, 0)
			_, _ = metaHash.Write(scratch)
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("non-regular file in Office primary-runtime")
		}
		size := info.Size()
		mtimeNano := info.ModTime().UnixNano()
		scratch = scratch[:0]
		scratch = append(scratch, 'F', 0)
		scratch = append(scratch, name...)
		scratch = append(scratch, 0)
		scratch = strconv.AppendInt(scratch, size, 10)
		scratch = append(scratch, 0)
		scratch = strconv.AppendInt(scratch, mtimeNano, 10)
		scratch = append(scratch, 0)
		_, _ = metaHash.Write(scratch)

		files = append(files, officeTreeFile{
			relPath:   name,
			info:      info,
			size:      size,
			mtimeNano: mtimeNano,
		})
		totalBytes += size
		return nil
	})
	if err != nil {
		return officeTreeScan{}, err
	}
	return officeTreeScan{
		files:          files,
		treeMetaDigest: hex.EncodeToString(metaHash.Sum(nil)),
		entryCount:     len(files),
		totalBytes:     totalBytes,
	}, nil
}

type officeHashChunk struct {
	data    []byte
	bufPtr  *[]byte
	charged int64
}

type officeHashJob struct {
	idx    int
	file   officeTreeFile
	chunks chan officeHashChunk
}

type officeHashBudget struct {
	mu      sync.Mutex
	cond    *sync.Cond
	limit   int64
	used    int64
	headIdx int
}

func newOfficeHashBudget(limit int64) *officeHashBudget {
	b := &officeHashBudget{limit: limit}
	b.cond = sync.NewCond(&b.mu)
	return b
}

func (b *officeHashBudget) acquire(ctx context.Context, idx int, n int64) bool {
	if n <= 0 {
		return ctx.Err() == nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for b.used+n > b.limit && idx != b.headIdx && ctx.Err() == nil {
		b.cond.Wait()
	}
	if ctx.Err() != nil {
		return false
	}
	b.used += n
	return true
}

func (b *officeHashBudget) release(n int64) {
	if n <= 0 {
		return
	}
	b.mu.Lock()
	b.used -= n
	if b.used < 0 {
		b.used = 0
	}
	b.cond.Broadcast()
	b.mu.Unlock()
}

func (b *officeHashBudget) setHead(idx int) {
	b.mu.Lock()
	b.headIdx = idx
	b.cond.Broadcast()
	b.mu.Unlock()
}

func (b *officeHashBudget) broadcast() {
	b.mu.Lock()
	b.cond.Broadcast()
	b.mu.Unlock()
}

func readOfficeTreeFile(ctx context.Context, r *os.Root, job officeHashJob, budget *officeHashBudget, workerBuf []byte, setErr func(error)) {
	defer close(job.chunks)
	if ctx.Err() != nil {
		return
	}
	file, err := r.Open(job.file.relPath)
	if err != nil {
		setErr(err)
		return
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(job.file.info, actual) || actual.Size() != job.file.size || actual.ModTime().UnixNano() != job.file.mtimeNano {
		setErr(errors.New("Office payload changed during verification"))
		return
	}
	if job.file.size == 0 {
		var probe [1]byte
		n, rerr := file.Read(probe[:])
		if n != 0 || (rerr != nil && !errors.Is(rerr, io.EOF)) {
			setErr(errors.New("Office payload changed during hashing"))
		}
		return
	}
	var total int64
	if job.file.size <= officeHashSmallFileLimit {
		need := int(job.file.size)
		hitEOF := false
		for total < job.file.size {
			if ctx.Err() != nil {
				return
			}
			n, rerr := file.Read(workerBuf[total : need+1])
			if n > 0 {
				total += int64(n)
				if total > job.file.size {
					setErr(errors.New("Office payload changed during hashing"))
					return
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					hitEOF = true
					break
				}
				setErr(errors.New("Office payload changed during hashing"))
				return
			}
		}
		if !hitEOF && total == job.file.size {
			var probe [1]byte
			n, rerr := file.Read(probe[:])
			if n != 0 || (rerr != nil && !errors.Is(rerr, io.EOF)) {
				setErr(errors.New("Office payload changed during hashing"))
				return
			}
		}
		if total != job.file.size {
			setErr(errors.New("Office payload changed during hashing"))
			return
		}
		if !budget.acquire(ctx, job.idx, total) {
			return
		}
		data := make([]byte, total)
		copy(data, workerBuf[:total])
		select {
		case job.chunks <- officeHashChunk{data: data, charged: total}:
		case <-ctx.Done():
			budget.release(total)
		}
		return
	}

	for {
		if ctx.Err() != nil {
			return
		}
		if !budget.acquire(ctx, job.idx, officeHashChunkSize) {
			return
		}
		bufPtr := officeChunkPool.Get().(*[]byte)
		buf := *bufPtr
		n, rerr := file.Read(buf)
		if n > 0 {
			total += int64(n)
			if total > job.file.size {
				officeChunkPool.Put(bufPtr)
				budget.release(officeHashChunkSize)
				setErr(errors.New("Office payload changed during hashing"))
				return
			}
			chunk := officeHashChunk{
				data:    buf[:n],
				bufPtr:  bufPtr,
				charged: officeHashChunkSize,
			}
			select {
			case job.chunks <- chunk:
			case <-ctx.Done():
				officeChunkPool.Put(bufPtr)
				budget.release(officeHashChunkSize)
				return
			}
		} else {
			officeChunkPool.Put(bufPtr)
			budget.release(officeHashChunkSize)
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			setErr(errors.New("Office payload changed during hashing"))
			return
		}
	}
	if total != job.file.size {
		setErr(errors.New("Office payload changed during hashing"))
	}
}

func hashOfficeTreeFiles(r *os.Root, source string, files []officeTreeFile) (string, error) {
	if fn := onOfficeTreeHashCall.Load(); fn != nil && *fn != nil {
		(*fn)(source)
	}
	h := sha256.New()
	_, _ = io.WriteString(h, officeHashDomain)
	if len(files) == 0 {
		return hex.EncodeToString(h.Sum(nil)), nil
	}

	workers := min(runtime.GOMAXPROCS(0), officeHashMaxWorkers)
	if workers < 1 {
		workers = 1
	}
	if workers > len(files) {
		workers = len(files)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	budget := newOfficeHashBudget(officeHashMemoryBudget)
	var (
		errMu    sync.Mutex
		firstErr error
	)
	setErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
		cancel()
		budget.broadcast()
	}
	getErr := func() error {
		errMu.Lock()
		defer errMu.Unlock()
		return firstErr
	}

	windowSem := make(chan struct{}, officeHashWindowSize)
	jobCh := make(chan officeHashJob, officeHashWindowSize)
	slotCh := make(chan chan officeHashChunk, officeHashWindowSize)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(jobCh)
		defer close(slotCh)
		for i, f := range files {
			select {
			case windowSem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			ch := make(chan officeHashChunk, 2)
			slotCh <- ch
			jobCh <- officeHashJob{idx: i, file: f, chunks: ch}
		}
	}()

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			workerBuf := make([]byte, officeHashSmallFileLimit+1)
			for job := range jobCh {
				readOfficeTreeFile(ctx, r, job, budget, workerBuf, setErr)
			}
		}()
	}

	var headerBuf []byte
	for idx, f := range files {
		budget.setHead(idx)
		ch, ok := <-slotCh
		if !ok {
			break
		}
		headerBuf = headerBuf[:0]
		headerBuf = append(headerBuf, f.relPath...)
		headerBuf = append(headerBuf, 0)
		headerBuf = strconv.AppendInt(headerBuf, f.size, 10)
		headerBuf = append(headerBuf, 0)
		_, _ = h.Write(headerBuf)

		for chunk := range ch {
			if len(chunk.data) > 0 {
				_, _ = h.Write(chunk.data)
			}
			if chunk.bufPtr != nil {
				officeChunkPool.Put(chunk.bufPtr)
			}
			budget.release(chunk.charged)
		}
		<-windowSem
		if getErr() != nil {
			break
		}
	}

	if getErr() != nil {
		cancel()
		budget.broadcast()
	}
	wg.Wait()
	if err := getErr(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// The same UTF-8 order and domain-separated file stream are used by the
// candidate/installed preflight. The Host manifest's payloadDigest alone can
// describe build inputs rather than the actual unpacked bytes.
func officeTreeSHA256(source string) (string, error) {
	r, err := openOfficeTreeRoot(source)
	if err != nil {
		return "", err
	}
	defer r.Close()
	scan, err := scanOfficeTreeRoot(r)
	if err != nil {
		return "", err
	}
	return hashOfficeTreeFiles(r, source, scan.files)
}

func inspectOfficeRuntime(o PrepareOptions) (source, assets string, err error) {
	if value, explicit := os.LookupEnv("DSH_PRIMARY_RUNTIME"); explicit {
		if strings.TrimSpace(value) == "" {
			return "", "", nil
		}
		return "", "", errors.New("Office runtime: arbitrary DSH_PRIMARY_RUNTIME paths are disabled; stage a verified Windows carrier, or set it empty to turn Office off")
	}
	// Production only verifies the independent Windows x64 carrier; the private
	// o.officeRuntimeDir test seam is allowed on all platforms for unit tests.
	if o.officeRuntimeDir == "" && (runtime.GOOS != "windows" || runtime.GOARCH != "amd64") {
		return "", "", nil
	}
	parent := o.officeRuntimeDir
	if parent == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", "", fmt.Errorf("Office runtime installation path: %w", err)
		}
		parent = filepath.Join(filepath.Dir(exe), "runtime")
	}
	trustedTree := bundledOfficeTreeSHA256
	if o.officeRuntimeDir != "" {
		trustedTree = o.officeRuntimeDigest // private, inert-fixture seam
	}
	payload := filepath.Join(parent, "primary-runtime")
	receiptPath := filepath.Join(parent, officeReceiptFile)
	_, receiptErr := os.Lstat(receiptPath)
	_, payloadErr := os.Lstat(payload)
	if trustedTree == "" && errors.Is(receiptErr, fs.ErrNotExist) && errors.Is(payloadErr, fs.ErrNotExist) {
		return "", "", nil // This package did not opt into the independent carrier.
	}

	endOffice := startuptrace.BeginWithDetail("runtime.verify.office")
	cacheState := "miss"
	defer func() {
		endOffice("cache=" + cacheState)
	}()

	if !officeHex.MatchString(trustedTree) || receiptErr != nil || payloadErr != nil {
		return "", "", errors.New("Office runtime: missing carrier or independently embedded trust digest; use a verified Windows x64 package")
	}
	// A detached cwd, WHALEISLE_VENDOR override or unrelated dev tree cannot
	// pair its components with this installed carrier.
	expectedVendor, vendorErr := os.Stat(filepath.Join(parent, "vendor"))
	usedVendor, usedErr := os.Stat(o.VendorDir)
	expectedHost, hostErr := os.Stat(filepath.Join(parent, "vendor", "deepseek-harness"))
	usedHost, usedHostErr := os.Stat(o.HarnessRoot)
	if vendorErr != nil || usedErr != nil || !os.SameFile(expectedVendor, usedVendor) ||
		hostErr != nil || usedHostErr != nil || !os.SameFile(expectedHost, usedHost) {
		return "", "", errors.New("Office runtime: carrier must pair with the verified Host in the same installation")
	}
	var receipt officeReceipt
	receiptRaw, err := officeReadSmall(receiptPath, &receipt)
	if err != nil || receipt.SchemaVersion != 1 || receipt.Platform != "win32" ||
		receipt.Arch != "x64" || receipt.TreeSHA256 != trustedTree || !officeHex.MatchString(receipt.RuntimeManifestSHA256) ||
		!officeVersion.MatchString(receipt.KitVersion) {
		return "", "", errors.New("Office runtime: unverified or unsupported build receipt; use a verified Windows x64 package")
	}
	receiptSum := sha256.Sum256(receiptRaw)
	receiptSHA256 := hex.EncodeToString(receiptSum[:])

	var manifest officeManifest
	manifestRaw, manifestErr := officeReadSmall(filepath.Join(payload, "runtime.json"), &manifest)
	manifestSum := sha256.Sum256(manifestRaw)
	manifestSHA256 := hex.EncodeToString(manifestSum[:])

	strict := officeVerifyStrict()
	l1Key := filepath.Clean(parent) + "\x00" + filepath.Clean(o.VendorDir) + "\x00" + filepath.Clean(o.HarnessRoot) + "\x00" + trustedTree

	var (
		beforeAnchors    officeAnchorFingerprint
		hasBeforeAnchors bool
		diskHit          bool
		diskEntry        persistedOfficeTreeEntry
		diskCachePath    string
		beforeScan       officeTreeScan
	)

	if !strict && manifestErr == nil && manifestSHA256 == receipt.RuntimeManifestSHA256 {
		endAnchorStat := startuptrace.Begin("runtime.verify.office.anchor_stat")
		beforeAnchors, hasBeforeAnchors = collectOfficeAnchorFingerprint(receiptPath, payload, receiptSHA256, manifestSHA256, manifest.Pnpm != "")
		endAnchorStat()
		if hasBeforeAnchors {
			if cached, ok := verifiedOfficeRuntimeCache.Load(l1Key); ok {
				if prior, ok := cached.(verifiedOfficeRuntimeEntry); ok &&
					prior.receiptRaw == string(receiptRaw) &&
					prior.manifestRaw == string(manifestRaw) &&
					prior.anchors == beforeAnchors &&
					prior.assets != "" {
					cacheState = "memory"
					return payload, prior.assets, nil
				}
			}
			if entry, cachePath, ok := lookupOfficeTreeDiskCache(payload, trustedTree, beforeAnchors); ok {
				diskHit = true
				diskEntry = entry
				diskCachePath = cachePath
				cacheState = "disk"
			}
		}
	}

	if !diskHit {
		if strict && manifestErr == nil && manifestSHA256 == receipt.RuntimeManifestSHA256 {
			beforeAnchors, hasBeforeAnchors = collectOfficeAnchorFingerprint(receiptPath, payload, receiptSHA256, manifestSHA256, manifest.Pnpm != "")
		}
		r, err := openOfficeTreeRoot(payload)
		if err != nil {
			return "", "", errors.New("Office runtime: payload differs from the verified build receipt; use the exact candidate package")
		}
		defer r.Close()

		endTreeStat := startuptrace.Begin("runtime.verify.office.tree_stat")
		var scanErr error
		beforeScan, scanErr = scanOfficeTreeRoot(r)
		endTreeStat()
		if scanErr != nil {
			return "", "", errors.New("Office runtime: payload differs from the verified build receipt; use the exact candidate package")
		}

		endTreeHash := startuptrace.Begin("runtime.verify.office.tree_hash")
		actual, hashErr := hashOfficeTreeFiles(r, payload, beforeScan.files)
		endTreeHash()
		if hashErr != nil || actual != receipt.TreeSHA256 {
			return "", "", errors.New("Office runtime: payload differs from the verified build receipt; use the exact candidate package")
		}
	}

	if manifestErr != nil || manifestSHA256 != receipt.RuntimeManifestSHA256 || manifest.Platform != "win32" ||
		manifest.Arch != "x64" || !officeVersion.MatchString(manifest.DesktopVersion) || !officeVersion.MatchString(manifest.Node) ||
		!officeVersion.MatchString(manifest.Python) || !officeHex.MatchString(manifest.PayloadDigest) || len(manifest.PythonPackages) == 0 || len(manifest.Components) != 0 {
		return "", "", errors.New("Office runtime: unsupported or mismatched primary-runtime manifest")
	}
	if !officePE64(filepath.Join(payload, "dependencies", "node", "bin", "node.exe")) ||
		!officePE64(filepath.Join(payload, "dependencies", "python", "python.exe")) {
		return "", "", errors.New("Office runtime: bundled Node and Python must both be Windows x64")
	}
	for _, dir := range []string{"dependencies/node/node_modules", "dependencies/python/Lib/site-packages"} {
		if st, err := os.Lstat(filepath.Join(payload, filepath.FromSlash(dir))); err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return "", "", errors.New("Office runtime: required bundled library directory is absent")
		}
	}
	if manifest.Pnpm != "" {
		if st, err := os.Lstat(filepath.Join(payload, "dependencies", "pnpm", "bin", "pnpm.mjs")); err != nil ||
			!st.Mode().IsRegular() || st.Size() == 0 || !officeVersion.MatchString(manifest.Pnpm) {
			return "", "", errors.New("Office runtime: missing declared pnpm")
		}
	}
	endHost := startuptrace.Begin("runtime.verify.office.host")
	assets, err = verifyOfficeHost(o.HarnessRoot, receipt.KitVersion)
	endHost()
	if err != nil {
		return "", "", fmt.Errorf("Office runtime: %w", err)
	}

	if diskHit {
		verifiedOfficeRuntimeCache.Store(l1Key, verifiedOfficeRuntimeEntry{
			receiptRaw:     string(receiptRaw),
			manifestRaw:    string(manifestRaw),
			anchors:        beforeAnchors,
			treeMetaDigest: diskEntry.TreeMetaDigest,
			entryCount:     diskEntry.EntryCount,
			totalBytes:     diskEntry.TotalBytes,
			assets:         assets,
		})
		scheduleOfficeTreeBackgroundAudit(l1Key, diskCachePath, payload, trustedTree, diskEntry)
	} else {
		// Re-check critical anchors and receipt/manifest bytes after full
		// verification (individual file identity, size, and mtime were already
		// checked inline during readOfficeTreeFile) so concurrent mutations
		// never populate a dirty cache without paying a second full tree walk.
		afterAnchors, afterAnchorsOK := collectOfficeAnchorFingerprint(receiptPath, payload, receiptSHA256, manifestSHA256, manifest.Pnpm != "")
		afterReceipt, afterReceiptErr := os.ReadFile(receiptPath)
		afterManifest, afterManifestErr := os.ReadFile(filepath.Join(payload, "runtime.json"))
		if hasBeforeAnchors && afterAnchorsOK && afterAnchors == beforeAnchors &&
			afterReceiptErr == nil && afterManifestErr == nil &&
			bytes.Equal(afterReceipt, receiptRaw) &&
			bytes.Equal(afterManifest, manifestRaw) {
			verifiedOfficeRuntimeCache.Store(l1Key, verifiedOfficeRuntimeEntry{
				receiptRaw:     string(receiptRaw),
				manifestRaw:    string(manifestRaw),
				anchors:        afterAnchors,
				treeMetaDigest: beforeScan.treeMetaDigest,
				entryCount:     beforeScan.entryCount,
				totalBytes:     beforeScan.totalBytes,
				assets:         assets,
			})
			saveOfficeTreeDiskCache(payload, trustedTree, beforeScan, afterAnchors)
		}
	}
	return payload, assets, nil
}

// EnsureOfficeOverlay is called on ordinary and safe-recovery starts. A failed
// candidate is never mounted. No interpreter, document, or macro is started by
// this preflight; the known Host's provider retains its own install transaction.
func EnsureOfficeOverlay(o PrepareOptions) (string, error) {
	if o.ProfileDir == "" {
		return "", nil
	}
	overlayPath := filepath.Join(o.ProfileDir, "desktop-plugins", officeOverlayDir, officeOverlayFile)
	source, assets, err := inspectOfficeRuntime(o)
	if err != nil {
		return "", err
	}
	if source == "" {
		if err := os.Remove(overlayPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("Office runtime: clear only the generated overlay: %w", err)
		}
		return "", nil
	}
	dshHome := o.DshHome
	if dshHome == "" {
		dshHome = filepath.Dir(filepath.Dir(o.ProfileDir))
	}
	root := filepath.Join(dshHome, "dsh-runtimes", "dsh-primary-runtime")
	if !filepath.IsAbs(root) {
		return "", errors.New("Office runtime: absolute owned runtime directory required")
	}
	rows := []struct {
		id, pkg string
		config  []string
	}{
		{"workspace-dependencies", "dsh-tool-workspace-dependencies", []string{
			"source: " + quoteYAMLString(filepath.ToSlash(source)), "root: " + quoteYAMLString(filepath.ToSlash(root)),
		}},
		{"skill-office", "dsh-skill-office", []string{
			"assetRoot: " + quoteYAMLString(filepath.ToSlash(assets)), "pythonEnvironment: workspace-dependencies",
		}},
	}
	ids := baseBundleDeclaredIDs(o)
	var content bytes.Buffer
	content.WriteString("# Desktop-managed verified Office carrier, also used for safe recovery.\n")
	for _, row := range rows {
		indent := "  "
		if ids[row.id] {
			fmt.Fprintf(&content, "- id: %s\n", row.id)
		} else {
			fmt.Fprintf(&content, "- insert:\n    - id: %s\n", row.id)
			indent = "      "
		}
		fmt.Fprintf(&content, "%sname: \"@deepseek-ai/%s\"\n%sdisabled: false\n%sconfig:\n", indent, row.pkg, indent, indent)
		for _, value := range row.config {
			fmt.Fprintln(&content, indent+"  "+value)
		}
	}
	return writeRawOverlay(o.ProfileDir, officeOverlayDir, officeOverlayFile, content.String())
}
