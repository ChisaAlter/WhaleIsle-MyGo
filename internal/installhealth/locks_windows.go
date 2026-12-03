//go:build windows

package installhealth

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"whaleisle/internal/paths"
)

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
