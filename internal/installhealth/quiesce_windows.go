//go:build windows

package installhealth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unsafe"

	"github.com/egoist/mygo/singleinstance"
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
	canonRoot, err := paths.CanonicalUnlinkedDir(opts.Installation)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			report.Installation = paths.CanonicalLongPath(opts.Installation)
			return report, nil
		}
		if strings.TrimSpace(opts.Installation) != "" && !filepath.IsAbs(paths.StripExtendedPrefix(strings.TrimSpace(opts.Installation))) {
			return report, errors.New("installation must be absolute")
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
	hasDirect := slices.ContainsFunc(owned, func(p ownedHandle) bool { return p.role == roleSelfOrDirectParent })
	if hasDirect {
		closeOwnedHandles(owned)
		return report, ErrDirectParentOwned
	}

	onlyStub := !slices.ContainsFunc(owned, func(p ownedHandle) bool { return p.role != roleExitingAncestorStub })
	if opts.Mode == QuiesceForce {
		if onlyStub {
			waitHandlesExit(owned, opts.AncestorWait)
		}
		closeOwnedHandles(owned)
		rem, stopErr := terminateShellsBeforeChildren(canonRoot, opts)
		report.Remaining = rem
		return report, stopErr
	}

	drainWait := opts.InitialWait
	if onlyStub {
		drainWait = opts.AncestorWait
	}
	waitHandlesExit(owned, drainWait)
	closeOwnedHandles(owned)
	owned, err = snapshotOwned(canonRoot)
	if err != nil {
		return report, err
	}
	if len(owned) == 0 {
		return report, nil
	}

	if shellPaths := rawPathsForRole(owned, roleShell); len(shellPaths) > 0 {
		if sendSingleInstanceStopViaSocket(canonRoot, shellPaths) {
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
	report.Remaining = toPublicProcesses(owned)
	hasDirect = slices.ContainsFunc(owned, func(p ownedHandle) bool { return p.role == roleSelfOrDirectParent })
	closeOwnedHandles(owned)
	if hasDirect {
		return report, ErrDirectParentOwned
	}
	return report, ErrOwnedProcessesActive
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

func terminateShellsBeforeChildren(canonRoot string, opts QuiesceOptions) ([]OwnedProcess, error) {
	for round := 0; round < 3; round++ {
		owned, err := snapshotOwned(canonRoot)
		if err != nil {
			return nil, err
		}
		if len(owned) == 0 {
			return nil, nil
		}
		if slices.ContainsFunc(owned, func(p ownedHandle) bool { return p.role == roleSelfOrDirectParent }) {
			rem := toPublicProcesses(owned)
			closeOwnedHandles(owned)
			return rem, ErrDirectParentOwned
		}

		var targets []ownedHandle
		hasShells := false
		for _, p := range owned {
			if p.role == roleShell {
				hasShells = true
				targets = append(targets, p)
			}
		}
		if !hasShells {
			targets = owned
		}
		for _, proc := range targets {
			if err := terminateVerified(proc, canonRoot); err != nil {
				rem := toPublicProcesses(owned)
				closeOwnedHandles(owned)
				return rem, err
			}
		}
		if !waitHandlesExit(targets, opts.TerminateWait) {
			closeOwnedHandles(owned)
			rem, snapErr := snapshotOwned(canonRoot)
			if snapErr != nil {
				return nil, ErrOwnedProcessesActive
			}
			pub := toPublicProcesses(rem)
			closeOwnedHandles(rem)
			return pub, ErrOwnedProcessesActive
		}
		closeOwnedHandles(owned)
		if hasShells {
			time.Sleep(opts.ShellStopWait)
		}
	}
	rem, err := snapshotOwned(canonRoot)
	if err != nil {
		return nil, err
	}
	defer closeOwnedHandles(rem)
	if len(rem) > 0 {
		return toPublicProcesses(rem), ErrOwnedProcessesActive
	}
	return nil, nil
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
	if !paths.IsStrictlyWithinDir(canonRoot, canonPath) {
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
		if !paths.IsStrictlyWithinDir(canonRoot, canonPath) {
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
		} else if strings.EqualFold(canonPath, shellTarget) {
			role = roleShell
		} else if wantCreated, isAnc := higherAncestors[pid]; isAnc && created == wantCreated {
			role = roleExitingAncestorStub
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

func sendSingleInstanceStopViaSocket(canonRoot string, rawShellPaths []string) bool {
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
			msg := singleinstance.Message{
				Args:       []string{"--managed-launcher-stop", target},
				WorkingDir: canonRoot,
			}
			for _, sock := range sockets {
				if singleinstance.HandOver(sock, msg, 500*time.Millisecond, singleinstance.HandshakeTimeout) {
					acked = true
				}
			}
		}
	}
	return acked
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
	seen := map[string]bool{}
	var out []string
	for _, key := range keys {
		for _, candidate := range singleinstance.CandidateSocketPaths(key) {
			lower := strings.ToLower(candidate)
			if !seen[lower] {
				seen[lower] = true
				out = append(out, candidate)
			}
		}
	}
	return out
}
