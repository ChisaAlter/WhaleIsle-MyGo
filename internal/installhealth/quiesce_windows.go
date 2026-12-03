//go:build windows

package installhealth

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"whaleisle/internal/paths"
	"whaleisle/internal/product"
)

// QuiesceMode controls whether owned processes are only asked politely to exit
// or forcefully stopped after the graceful drain window expires.
type QuiesceMode string

const (
	QuiesceGraceful QuiesceMode = "graceful"
	QuiesceForce    QuiesceMode = "force"
)

var (
	// ErrOwnedProcessesActive reports that an owned desktop shell process stayed
	// running after the graceful stop signal and drain timeout.
	ErrOwnedProcessesActive = errors.New("owned whaleisle processes still active")
	// ErrDirectParentOwned reports that the installer/uninstaller's direct parent
	// lives inside the target installation directory and cannot be retired safely.
	ErrDirectParentOwned = errors.New("direct parent process runs from target installation")
)

// QuiesceOptions configures quiescing of processes running from Installation.
type QuiesceOptions struct {
	Installation  string
	Mode          QuiesceMode
	ReportPath    string
	InitialWait   time.Duration
	AncestorWait  time.Duration
	GraceTimeout  time.Duration
	TerminateWait time.Duration
	ShellStopWait time.Duration
}

type processRole string

const (
	roleSelfOrDirectParent  processRole = "direct_parent"
	roleExitingAncestorStub processRole = "exiting_ancestor_stub"
	roleShell               processRole = "shell"
	roleManagedRuntime      processRole = "managed_runtime"
)

// OwnedProcess describes a process whose executable resides under the target root.
type OwnedProcess struct {
	PID       uint32 `json:"pid"`
	ImagePath string `json:"imagePath"`
	Role      string `json:"role"`
	Action    string `json:"action,omitempty"`
}

// QuiesceReport records what Quiesce observed and stopped under Installation.
type QuiesceReport struct {
	Schema       int            `json:"schema"`
	Installation string         `json:"installation"`
	Mode         string         `json:"mode"`
	Quiesced     bool           `json:"quiesced"`
	SignaledIPC  bool           `json:"signaledIpc"`
	ElapsedMS    int64          `json:"elapsedMs"`
	Initial      []OwnedProcess `json:"initial,omitempty"`
	Remaining    []OwnedProcess `json:"remaining,omitempty"`
	Error        string         `json:"error,omitempty"`
}

// LockHolder describes an active Windows Restart Manager lock holder.
type LockHolder struct {
	PID     uint32 `json:"pid"`
	AppName string `json:"appName"`
	ExePath string `json:"exePath,omitempty"`
	Owned   bool   `json:"owned"`
}

// LockReport records read-only lock diagnostics for Installation.
type LockReport struct {
	Schema       int          `json:"schema"`
	Installation string       `json:"installation"`
	ProbedFiles  []string     `json:"probedFiles,omitempty"`
	Holders      []LockHolder `json:"holders,omitempty"`
	Summary      string       `json:"summary,omitempty"`
	Error        string       `json:"error,omitempty"`
}

type ownedHandle struct {
	pid      uint32
	created  uint64
	rawPath  string
	canonImg string
	role     processRole
	handle   windows.Handle
}

func closeOwnedHandles(list []ownedHandle) {
	for i := range list {
		if list[i].handle != 0 {
			_ = windows.CloseHandle(list[i].handle)
			list[i].handle = 0
		}
	}
}

func withDefaults(opts QuiesceOptions) QuiesceOptions {
	if opts.Mode == "" {
		opts.Mode = QuiesceGraceful
	}
	if opts.InitialWait <= 0 {
		opts.InitialWait = 600 * time.Millisecond
	}
	if opts.AncestorWait <= 0 {
		opts.AncestorWait = 5 * time.Second
	}
	if opts.GraceTimeout <= 0 {
		opts.GraceTimeout = 5 * time.Second
	}
	if opts.TerminateWait <= 0 {
		opts.TerminateWait = 5 * time.Second
	}
	if opts.ShellStopWait <= 0 {
		opts.ShellStopWait = 300 * time.Millisecond
	}
	return opts
}

// Quiesce gracefully waits for or stops processes executing inside opts.Installation.
// Processes outside the canonical unlinked installation root are never terminated.
func Quiesce(opts QuiesceOptions) (report QuiesceReport, failure error) {
	opts = withDefaults(opts)
	started := time.Now()
	report = QuiesceReport{
		Schema:       1,
		Installation: opts.Installation,
		Mode:         string(opts.Mode),
	}
	defer func() {
		report.ElapsedMS = time.Since(started).Milliseconds()
		if failure != nil {
			report.Error = failure.Error()
		}
		report.Quiesced = failure == nil
		if opts.ReportPath != "" {
			if err := writeJSONAtomic(opts.ReportPath, report); err != nil {
				failure = errors.Join(failure, err)
			}
		}
	}()

	if opts.Mode != QuiesceGraceful && opts.Mode != QuiesceForce {
		return report, fmt.Errorf("invalid quiesce mode: %s", opts.Mode)
	}
	if !filepath.IsAbs(paths.StripExtendedPrefix(strings.TrimSpace(opts.Installation))) {
		return report, errors.New("installation must be absolute")
	}
	canonRoot, err := paths.CanonicalUnlinkedDir(opts.Installation)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// Nothing is installed there yet, so no owned processes can exist.
			report.Installation = paths.CanonicalLongPath(opts.Installation)
			return report, nil
		}
		return report, fmt.Errorf("installation must be an unlinked directory: %s", paths.CanonicalLongPath(opts.Installation))
	}
	report.Installation = canonRoot

	owned, err := snapshotOwned(canonRoot)
	if err != nil {
		return report, err
	}
	report.Initial = toPublicProcesses(owned)
	if len(owned) == 0 {
		return report, nil
	}
	if hasDirectParent(owned) {
		closeOwnedHandles(owned)
		return report, ErrDirectParentOwned
	}

	if onlyRole(owned, roleExitingAncestorStub) {
		waitHandlesExit(owned, opts.AncestorWait)
		closeOwnedHandles(owned)
		owned, err = snapshotOwned(canonRoot)
		if err != nil {
			return report, err
		}
		if len(owned) == 0 {
			return report, nil
		}
	} else {
		// Brief drain absorbs in-app handoff processes currently tearing down.
		waitHandlesExit(owned, opts.InitialWait)
		closeOwnedHandles(owned)
		owned, err = snapshotOwned(canonRoot)
		if err != nil {
			return report, err
		}
		if len(owned) == 0 {
			return report, nil
		}
	}

	if opts.Mode == QuiesceGraceful {
		if shellPaths := rawPathsForRole(owned, roleShell); len(shellPaths) > 0 {
			if signalManagedLauncherStop(canonRoot, shellPaths) {
				report.SignaledIPC = true
			}
		}
		owned, err = waitUntilDrained(canonRoot, owned, opts.GraceTimeout)
		if err != nil {
			closeOwnedHandles(owned)
			return report, err
		}
		if len(owned) == 0 {
			return report, nil
		}
		if hasRole(owned, roleShell) || hasDirectParent(owned) {
			report.Remaining = toPublicProcesses(owned)
			closeOwnedHandles(owned)
			if hasDirectParent(owned) {
				return report, ErrDirectParentOwned
			}
			return report, ErrOwnedProcessesActive
		}
		// Only orphaned child runtime processes or stale stub remain; terminate them directly.
		closeOwnedHandles(owned)
		if err := terminateOwnedTree(canonRoot, opts); err != nil {
			rem, _ := snapshotOwned(canonRoot)
			report.Remaining = toPublicProcesses(rem)
			closeOwnedHandles(rem)
			return report, err
		}
		return report, nil
	}

	closeOwnedHandles(owned)
	if err := terminateOwnedTree(canonRoot, opts); err != nil {
		rem, _ := snapshotOwned(canonRoot)
		report.Remaining = toPublicProcesses(rem)
		closeOwnedHandles(rem)
		return report, err
	}
	return report, nil
}

func waitUntilDrained(canonRoot string, current []ownedHandle, timeout time.Duration) ([]ownedHandle, error) {
	deadline := time.Now().Add(timeout)
	for len(current) > 0 {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		step := 150 * time.Millisecond
		if remaining < step {
			step = remaining
		}
		waitHandlesExit(current, step)
		closeOwnedHandles(current)
		var err error
		current, err = snapshotOwned(canonRoot)
		if err != nil {
			return nil, err
		}
	}
	return current, nil
}

// terminateOwnedTree retires RoleShell processes before child runtime processes so
// Supervisor restarts and recovery watchdogs cannot respawn stopped children.
func terminateOwnedTree(canonRoot string, opts QuiesceOptions) error {
	for round := 0; round < 3; round++ {
		owned, err := snapshotOwned(canonRoot)
		if err != nil {
			return err
		}
		if len(owned) == 0 {
			return nil
		}
		if hasDirectParent(owned) {
			closeOwnedHandles(owned)
			return ErrDirectParentOwned
		}

		shells := filterRole(owned, roleShell)
		if len(shells) > 0 {
			for _, proc := range shells {
				if err := terminateVerified(proc, canonRoot); err != nil {
					closeOwnedHandles(owned)
					return err
				}
			}
			if !waitHandlesExit(shells, opts.TerminateWait) {
				closeOwnedHandles(owned)
				return ErrOwnedProcessesActive
			}
			closeOwnedHandles(owned)
			time.Sleep(opts.ShellStopWait)
			continue
		}

		others := filterNotRole(owned, roleSelfOrDirectParent)
		for _, proc := range others {
			if err := terminateVerified(proc, canonRoot); err != nil {
				closeOwnedHandles(owned)
				return err
			}
		}
		if !waitHandlesExit(others, opts.TerminateWait) {
			closeOwnedHandles(owned)
			return fmt.Errorf("owned child processes did not exit cleanly")
		}
		closeOwnedHandles(owned)
	}
	rem, err := snapshotOwned(canonRoot)
	if err != nil {
		return err
	}
	defer closeOwnedHandles(rem)
	if len(rem) > 0 {
		return ErrOwnedProcessesActive
	}
	return nil
}

func terminateVerified(proc ownedHandle, canonRoot string) error {
	termHandle, err := windows.OpenProcess(
		windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE|windows.PROCESS_TERMINATE,
		false,
		proc.pid,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil
		}
		return fmt.Errorf("cannot open process %d for stop: %w", proc.pid, err)
	}
	defer windows.CloseHandle(termHandle)

	created, ok := queryCreationTime(termHandle)
	if !ok || created != proc.created {
		return nil
	}
	rawPath, ok := queryImagePath(termHandle)
	if !ok {
		return nil
	}
	canonPath := paths.CanonicalLongPath(rawPath)
	if !isStrictlyWithinDir(canonRoot, canonPath) {
		return nil
	}
	if err := windows.TerminateProcess(termHandle, 1); err != nil {
		if status, werr := windows.WaitForSingleObject(termHandle, 0); werr == nil && status == windows.WAIT_OBJECT_0 {
			return nil
		}
		return fmt.Errorf("cannot terminate process %d (%s): %w", proc.pid, canonPath, err)
	}
	return nil
}

func waitHandlesExit(list []ownedHandle, timeout time.Duration) bool {
	if len(list) == 0 {
		return true
	}
	deadline := time.Now().Add(timeout)
	for _, proc := range list {
		if proc.handle == 0 {
			continue
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			status, err := windows.WaitForSingleObject(proc.handle, 0)
			if err != nil || status != windows.WAIT_OBJECT_0 {
				return false
			}
			continue
		}
		ms := uint32(remaining.Milliseconds())
		if ms == 0 {
			ms = 1
		}
		status, err := windows.WaitForSingleObject(proc.handle, ms)
		if err != nil || status != windows.WAIT_OBJECT_0 {
			return false
		}
	}
	return true
}

func isStrictlyWithinDir(canonRoot, canonCandidate string) bool {
	root := strings.ToLower(paths.StripExtendedPrefix(filepath.Clean(canonRoot)))
	cand := strings.ToLower(paths.StripExtendedPrefix(filepath.Clean(canonCandidate)))
	if root == "" || cand == "" {
		return false
	}
	rel, err := filepath.Rel(root, cand)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func snapshotOwned(canonRoot string) ([]ownedHandle, error) {
	selfPID := uint32(os.Getpid())
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)

	parents := make(map[uint32]uint32, 256)
	var allPIDs []uint32
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		parents[entry.ProcessID] = entry.ParentProcessID
		if entry.ProcessID != 0 && entry.ProcessID != selfPID {
			allPIDs = append(allPIDs, entry.ProcessID)
		}
	}
	if err != windows.ERROR_NO_MORE_FILES {
		return nil, err
	}

	directParentPID, directParentCreated, higherAncestors := buildAncestorChain(selfPID, parents)
	shellTarget := filepath.Join(canonRoot, "whaleisle.exe")
	var owned []ownedHandle

	for _, pid := range allPIDs {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
		if err != nil {
			continue
		}
		rawPath, ok := queryImagePath(h)
		if !ok {
			_ = windows.CloseHandle(h)
			continue
		}
		canonPath := paths.CanonicalLongPath(rawPath)
		if !isStrictlyWithinDir(canonRoot, canonPath) {
			_ = windows.CloseHandle(h)
			continue
		}
		created, ok := queryCreationTime(h)
		if !ok {
			_ = windows.CloseHandle(h)
			continue
		}
		role := roleManagedRuntime
		if pid == directParentPID && (directParentCreated == 0 || created == directParentCreated) {
			role = roleSelfOrDirectParent
		} else if wantCreated, isAnc := higherAncestors[pid]; isAnc && created == wantCreated {
			role = roleExitingAncestorStub
		} else if strings.EqualFold(canonPath, shellTarget) {
			role = roleShell
		}
		owned = append(owned, ownedHandle{
			pid:      pid,
			created:  created,
			rawPath:  rawPath,
			canonImg: canonPath,
			role:     role,
			handle:   h,
		})
	}
	sort.Slice(owned, func(i, j int) bool { return owned[i].pid < owned[j].pid })
	return owned, nil
}

func buildAncestorChain(selfPID uint32, parents map[uint32]uint32) (directParent uint32, directCreated uint64, higher map[uint32]uint64) {
	higher = map[uint32]uint64{}
	childCreated, _ := queryCreationTime(windows.CurrentProcess())
	curPID := selfPID
	seen := map[uint32]bool{selfPID: true}
	for depth := 1; depth <= 64; depth++ {
		ppid := parents[curPID]
		if ppid == 0 || seen[ppid] {
			break
		}
		seen[ppid] = true
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, ppid)
		if err != nil {
			if depth == 1 {
				directParent = ppid
			}
			break
		}
		pCreated, ok := queryCreationTime(h)
		_ = windows.CloseHandle(h)
		if !ok || (childCreated > 0 && pCreated > childCreated) {
			break
		}
		if depth == 1 {
			directParent = ppid
			directCreated = pCreated
		} else {
			higher[ppid] = pCreated
		}
		childCreated = pCreated
		curPID = ppid
	}
	return directParent, directCreated, higher
}

func queryImagePath(h windows.Handle) (string, bool) {
	var buf [32768]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size == 0 {
		return "", false
	}
	return windows.UTF16ToString(buf[:size]), true
}

func queryCreationTime(h windows.Handle) (uint64, bool) {
	var created, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exit, &kernel, &user); err != nil {
		return 0, false
	}
	return uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime), true
}

func hasDirectParent(list []ownedHandle) bool { return hasRole(list, roleSelfOrDirectParent) }

func hasRole(list []ownedHandle, role processRole) bool {
	for _, p := range list {
		if p.role == role {
			return true
		}
	}
	return false
}

func onlyRole(list []ownedHandle, role processRole) bool {
	if len(list) == 0 {
		return false
	}
	for _, p := range list {
		if p.role != role {
			return false
		}
	}
	return true
}

func filterRole(list []ownedHandle, role processRole) []ownedHandle {
	var out []ownedHandle
	for _, p := range list {
		if p.role == role {
			out = append(out, p)
		}
	}
	return out
}

func filterNotRole(list []ownedHandle, role processRole) []ownedHandle {
	var out []ownedHandle
	for _, p := range list {
		if p.role != role {
			out = append(out, p)
		}
	}
	return out
}

func rawPathsForRole(list []ownedHandle, role processRole) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range list {
		if p.role == role && !seen[p.rawPath] {
			seen[p.rawPath] = true
			out = append(out, p.rawPath)
		}
	}
	return out
}

func toPublicProcesses(list []ownedHandle) []OwnedProcess {
	if len(list) == 0 {
		return nil
	}
	out := make([]OwnedProcess, 0, len(list))
	for _, p := range list {
		out = append(out, OwnedProcess{PID: p.pid, ImagePath: p.canonImg, Role: string(p.role)})
	}
	return out
}

// signalManagedLauncherStop contacts the MyGo single-instance AF_UNIX socket
// directly without spawning any executable from the target installation tree.
func signalManagedLauncherStop(canonRoot string, rawShellPaths []string) bool {
	if len(rawShellPaths) == 0 {
		return false
	}
	sockets := candidateSingleInstanceSockets()
	acked := false
	for _, rawExe := range rawShellPaths {
		targets := []string{rawExe}
		canonExe := paths.CanonicalLongPath(rawExe)
		if !strings.EqualFold(canonExe, rawExe) {
			targets = append(targets, canonExe)
		}
		for _, target := range targets {
			payload, err := json.Marshal(struct {
				Args       []string `json:"args"`
				WorkingDir string   `json:"workingDir"`
			}{
				Args:       []string{"--managed-launcher-stop", target},
				WorkingDir: canonRoot,
			})
			if err != nil {
				continue
			}
			for _, sock := range sockets {
				if handOverStopMessage(sock, payload) {
					acked = true
				}
			}
		}
	}
	return acked
}

func handOverStopMessage(sockPath string, payload []byte) bool {
	info, err := os.Lstat(sockPath)
	if err != nil || info.IsDir() {
		return false
	}
	conn, err := net.DialTimeout("unix", sockPath, 500*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write(payload); err != nil {
		return false
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		if err := uc.CloseWrite(); err != nil {
			return false
		}
	}
	const wantAck = "ok\n"
	ack := make([]byte, len(wantAck))
	if _, err := io.ReadFull(conn, ack); err != nil {
		return false
	}
	return string(ack) == wantAck
}

func candidateSingleInstanceSockets() []string {
	keys := []string{
		product.AppID + "\n" + product.Name,
		product.AppID + "\n" + product.LegacyNativeName,
		product.AppID + "\n" + product.EnglishName,
		product.Name,
		product.LegacyNativeName,
		product.EnglishName,
	}
	dirs := candidateSocketDirs()
	seen := map[string]bool{}
	var out []string
	uid := strconv.Itoa(os.Getuid())
	for _, key := range keys {
		sum := sha256.Sum256([]byte(key))
		file := "mygo-" + uid + "-" + hex.EncodeToString(sum[:6]) + ".sock"
		for _, dir := range dirs {
			p := filepath.Join(dir, file)
			if len(p) >= 108 || seen[strings.ToLower(p)] {
				continue
			}
			seen[strings.ToLower(p)] = true
			out = append(out, p)
		}
	}
	return out
}

func candidateSocketDirs() []string {
	var raw []string
	if v := os.Getenv("XDG_RUNTIME_DIR"); v != "" {
		raw = append(raw, v)
	}
	if tempDir := os.TempDir(); tempDir != "" {
		raw = append(raw, tempDir)
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		raw = append(raw, filepath.Join(local, "Temp"))
	}
	if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
		raw = append(raw, filepath.Join(sysRoot, "Temp"))
	}
	raw = append(raw, `\tmp`)

	seen := map[string]bool{}
	var out []string
	add := func(d string) {
		d = filepath.Clean(d)
		if d == "" || seen[strings.ToLower(d)] {
			return
		}
		seen[strings.ToLower(d)] = true
		out = append(out, d)
	}
	for _, d := range raw {
		add(d)
		if short := shortPath(d); short != "" {
			add(short)
		}
	}
	return out
}

func shortPath(p string) string {
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return ""
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) >= len(buf) {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

var (
	rstrtmgr             = windows.NewLazySystemDLL("rstrtmgr.dll")
	procRmStartSession   = rstrtmgr.NewProc("RmStartSession")
	procRmRegister       = rstrtmgr.NewProc("RmRegisterResources")
	procRmGetList        = rstrtmgr.NewProc("RmGetList")
	procRmEndSession     = rstrtmgr.NewProc("RmEndSession")
	rmCCHSessionKeyPlus1 = 33
	errRmMoreData        = uintptr(windows.ERROR_MORE_DATA)
)

type rmUniqueProcess struct {
	ProcessID        uint32
	ProcessStartTime windows.Filetime
}

type rmProcessInfo struct {
	Process       rmUniqueProcess
	AppName       [256]uint16
	ServiceName   [64]uint16
	AppType       uint32
	AppStatus     uint32
	TSSessionID   uint32
	IsRestartable int32
}

// DiagnoseLocks runs a read-only Windows Restart Manager query on binaries under
// installation to report lock holders without shutting down or killing any process.
func DiagnoseLocks(installation, reportPath, summaryPath string) (report LockReport, failure error) {
	report = LockReport{Schema: 1, Installation: installation}
	defer func() {
		if failure != nil {
			report.Error = failure.Error()
		}
		if reportPath != "" {
			if err := writeJSONAtomic(reportPath, report); err != nil {
				failure = errors.Join(failure, err)
			}
		}
		if summaryPath != "" {
			if err := writeUTF16LEAtomic(summaryPath, report.Summary); err != nil {
				failure = errors.Join(failure, err)
			}
		}
	}()

	if !filepath.IsAbs(paths.StripExtendedPrefix(strings.TrimSpace(installation))) {
		return report, errors.New("installation must be absolute")
	}
	canonRoot, err := paths.CanonicalUnlinkedDir(installation)
	if err != nil {
		return report, err
	}
	report.Installation = canonRoot
	files := collectProbeBinaries(canonRoot, 32)
	report.ProbedFiles = files
	if len(files) == 0 {
		return report, nil
	}

	holders, err := queryRestartManagerHolders(canonRoot, files)
	if err != nil {
		return report, err
	}
	report.Holders = holders
	report.Summary = formatLockSummary(holders, 240)
	return report, nil
}

func collectProbeBinaries(canonRoot string, limit int) []string {
	var files []string
	seen := map[string]bool{}
	add := func(rel string) {
		if len(files) >= limit {
			return
		}
		full := filepath.Join(canonRoot, filepath.FromSlash(rel))
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() {
			return
		}
		key := strings.ToLower(full)
		if seen[key] {
			return
		}
		seen[key] = true
		files = append(files, full)
	}
	for _, fixed := range []string{"whaleisle.exe", "whaleisle-preview.exe", "ghostty-vt.dll", "Uninstall.exe", "runtime/node/node.exe"} {
		add(fixed)
	}
	if entries, err := os.ReadDir(canonRoot); err == nil {
		for _, entry := range entries {
			if len(files) >= limit {
				break
			}
			if entry.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(entry.Name()))
			if ext == ".exe" || ext == ".dll" {
				add(entry.Name())
			}
		}
	}
	return files
}

func queryRestartManagerHolders(canonRoot string, files []string) ([]LockHolder, error) {
	if err := rstrtmgr.Load(); err != nil {
		return nil, err
	}
	var session uint32
	sessionKey := make([]uint16, rmCCHSessionKeyPlus1)
	rc, _, _ := procRmStartSession.Call(
		uintptr(unsafe.Pointer(&session)),
		0,
		uintptr(unsafe.Pointer(&sessionKey[0])),
	)
	if rc != 0 {
		return nil, syscall.Errno(rc)
	}
	defer procRmEndSession.Call(uintptr(session))

	ptrs := make([]*uint16, len(files))
	for i, f := range files {
		p, err := windows.UTF16PtrFromString(f)
		if err != nil {
			return nil, err
		}
		ptrs[i] = p
	}
	rc, _, _ = procRmRegister.Call(
		uintptr(session),
		uintptr(len(ptrs)),
		uintptr(unsafe.Pointer(&ptrs[0])),
		0, 0, 0, 0,
	)
	if rc != 0 {
		return nil, syscall.Errno(rc)
	}

	var needed, count, reasons uint32
	var infos []rmProcessInfo
	for attempt := 0; attempt < 4; attempt++ {
		var bufPtr uintptr
		if len(infos) > 0 {
			bufPtr = uintptr(unsafe.Pointer(&infos[0]))
		}
		rc, _, _ = procRmGetList.Call(
			uintptr(session),
			uintptr(unsafe.Pointer(&needed)),
			uintptr(unsafe.Pointer(&count)),
			bufPtr,
			uintptr(unsafe.Pointer(&reasons)),
		)
		if rc == 0 {
			break
		}
		if rc != errRmMoreData || needed == 0 {
			return nil, syscall.Errno(rc)
		}
		count = needed
		infos = make([]rmProcessInfo, needed)
	}
	if count == 0 {
		return nil, nil
	}

	selfPID := uint32(os.Getpid())
	seenPID := map[uint32]bool{}
	var holders []LockHolder
	for i := uint32(0); i < count && int(i) < len(infos); i++ {
		pid := infos[i].Process.ProcessID
		if pid == 0 || pid == selfPID || seenPID[pid] {
			continue
		}
		seenPID[pid] = true
		appName := strings.TrimSpace(windows.UTF16ToString(infos[i].AppName[:]))
		exePath := ""
		owned := false
		if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil {
			if raw, ok := queryImagePath(h); ok {
				exePath = paths.CanonicalLongPath(raw)
				owned = isStrictlyWithinDir(canonRoot, exePath)
				if appName == "" {
					appName = filepath.Base(exePath)
				}
			}
			_ = windows.CloseHandle(h)
		}
		holders = append(holders, LockHolder{
			PID:     pid,
			AppName: appName,
			ExePath: exePath,
			Owned:   owned,
		})
	}
	sort.Slice(holders, func(i, j int) bool { return holders[i].PID < holders[j].PID })
	return holders, nil
}

func formatLockSummary(holders []LockHolder, maxRunes int) string {
	if len(holders) == 0 {
		return ""
	}
	seen := map[string]bool{}
	var parts []string
	for _, h := range holders {
		name := strings.TrimSpace(h.AppName)
		if name == "" && h.ExePath != "" {
			name = filepath.Base(h.ExePath)
		}
		if name == "" {
			name = "unknown"
		}
		entry := fmt.Sprintf("%s (PID %d)", name, h.PID)
		if seen[entry] {
			continue
		}
		seen[entry] = true
		parts = append(parts, entry)
	}
	joined := strings.Join(parts, ", ")
	runes := []rune(joined)
	if maxRunes > 3 && len(runes) > maxRunes {
		return string(runes[:maxRunes-3]) + "..."
	}
	return joined
}

func writeJSONAtomic(targetPath string, value any) error {
	if !filepath.IsAbs(paths.StripExtendedPrefix(targetPath)) {
		return errors.New("report path must be absolute")
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeBytesAtomic(targetPath, append(raw, '\n'))
}

// writeUTF16LEAtomic writes a single-line BOM-free UTF-16LE file directly
// consumable by NSIS FileReadUTF16LE.
func writeUTF16LEAtomic(targetPath, text string) error {
	if !filepath.IsAbs(paths.StripExtendedPrefix(targetPath)) {
		return errors.New("summary path must be absolute")
	}
	line := strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " ") + "\r\n"
	units := utf16.Encode([]rune(line))
	raw := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(raw[i*2:], u)
	}
	return writeBytesAtomic(targetPath, raw)
}

func writeBytesAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-installhealth-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
