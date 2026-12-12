//go:build windows && projectvisualacceptance && !release && !nativeacceptance && !appearanceacceptance && !livedesktopacceptance && !sidebaracceptance && !sessionrecoveryacceptance && !settingsacceptance && !richhistoryacceptance && !composerflowacceptance && !nativetextacceptance

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
	launcherctl "whaleisle/internal/app/launcher"
	projectctl "whaleisle/internal/app/project"
	"whaleisle/internal/desktop/previewprocess"
	"whaleisle/internal/dsh"
	"whaleisle/internal/paths"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/projects"
)

var projectVisualAcceptanceError error

func TestMain(m *testing.M) {
	flag.Parse()
	mode := os.Getenv("WHALEISLE_PROJECT_VISUAL_MODE")
	if mode != "hidden-close" && mode != "visible" && os.Getenv("WHALEISLE_PROJECT_VISUAL_PRIVATE_CHILD") != "1" {
		code, err := runProjectVisualInPrivateDesktopSubprocess()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(code)
	}
	budget := 100 * time.Second
	if mode == "hidden-close" && os.Getenv("WHALEISLE_PROJECT_VISUAL_CYCLES") == "50" {
		budget = 6 * time.Minute
	}
	watchdog := time.AfterFunc(budget, func() {
		fmt.Fprintln(os.Stderr, "Project visual acceptance exceeded", budget)
		os.Exit(124)
	})
	projectVisualAcceptanceError = runProjectVisualAcceptance()
	watchdog.Stop()
	os.Exit(m.Run())
}

// runProjectVisualInPrivateDesktopSubprocess creates an unswitched private
// desktop in the parent process and spawns this test executable via
// CreateProcessW with STARTUPINFO.lpDesktop bound to "<station>\<desktop>".
// Binding at process creation ensures the child's PEB desktop and every nested
// helper/WebView2 process inherit the same desktop, avoiding cross-desktop
// HWND E_INVALIDARG (0x80070057) failures.
func runProjectVisualInPrivateDesktopSubprocess() (int, error) {
	user := windows.NewLazySystemDLL("user32.dll")
	objectName := func(handle uintptr) (string, error) {
		var value [256]uint16
		var needed uint32
		ok, _, err := user.NewProc("GetUserObjectInformationW").Call(handle, 2, uintptr(unsafe.Pointer(&value[0])), unsafe.Sizeof(value), uintptr(unsafe.Pointer(&needed)))
		if ok == 0 {
			return "", err
		}
		return windows.UTF16ToString(value[:]), nil
	}
	winsta, _, err := user.NewProc("GetProcessWindowStation").Call()
	if winsta == 0 {
		return 1, fmt.Errorf("GetProcessWindowStation: %w", err)
	}
	stationName, err := objectName(winsta)
	if err != nil || stationName == "" {
		return 1, fmt.Errorf("station name: %w", err)
	}
	input, _, err := user.NewProc("OpenInputDesktop").Call(0, 0, 1)
	if input == 0 {
		return 1, fmt.Errorf("OpenInputDesktop: %w", err)
	}
	inputName, nameErr := objectName(input)
	user.NewProc("CloseDesktop").Call(input)
	if nameErr != nil {
		return 1, nameErr
	}
	name := fmt.Sprintf("WhaleIsleProjectVisual-%d-%d", os.Getpid(), time.Now().UnixNano())
	if strings.EqualFold(name, inputName) {
		return 1, fmt.Errorf("private desktop name collided with input desktop %q", inputName)
	}
	text, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 1, err
	}
	// DESKTOP_READOBJECTS|CREATEWINDOW|CREATEMENU|HOOKCONTROL|ENUMERATE|WRITEOBJECTS
	const desktopAccess = 0x00cf
	const createAccess = desktopAccess | windows.READ_CONTROL | windows.WRITE_DAC
	desktop, _, err := user.NewProc("CreateDesktopW").Call(uintptr(unsafe.Pointer(text)), 0, 0, 0, createAccess, 0)
	if desktop == 0 {
		return 1, fmt.Errorf("CreateDesktopW: %w", err)
	}
	defer user.NewProc("CloseDesktop").Call(desktop)
	// AppContainer preview helpers (S-1-15-2-*) inherit STARTUPINFO.lpDesktop and
	// need ALL APPLICATION PACKAGES (S-1-15-2-1) granted on this private desktop
	// just as Windows grants on WinSta0\Default, otherwise user32.dll fails init
	// with STATUS_DLL_INIT_FAILED (0xC0000142).
	if err := grantDesktopAccessToAppContainers(desktop, desktopAccess); err != nil {
		return 1, err
	}

	exe, err := os.Executable()
	if err != nil {
		return 1, err
	}
	app, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 1, err
	}
	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(os.Args))
	if err != nil {
		return 1, err
	}
	fullDesktop := stationName + `\` + name
	desktopUTF16, err := windows.UTF16PtrFromString(fullDesktop)
	if err != nil {
		return 1, err
	}
	envList := append(os.Environ(),
		"WHALEISLE_PROJECT_VISUAL_PRIVATE_CHILD=1",
		"WHALEISLE_PROJECT_VISUAL_PRIVATE_DESKTOP="+name,
		"WHALEISLE_PROJECT_VISUAL_INPUT_DESKTOP="+inputName,
	)
	envBlock := utf16EnvBlock(envList)

	var startup windows.StartupInfo
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Desktop = desktopUTF16
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput = windows.Handle(os.Stdin.Fd())
	startup.StdOutput = windows.Handle(os.Stdout.Fd())
	startup.StdErr = windows.Handle(os.Stderr.Fd())

	var procInfo windows.ProcessInformation
	err = windows.CreateProcess(app, cmdLine, nil, nil, true, windows.CREATE_UNICODE_ENVIRONMENT, &envBlock[0], nil, &startup, &procInfo)
	runtime.KeepAlive(desktopUTF16)
	runtime.KeepAlive(envBlock)
	if err != nil {
		return 1, fmt.Errorf("CreateProcessW(lpDesktop=%q): %w", fullDesktop, err)
	}
	defer windows.CloseHandle(procInfo.Process)
	defer windows.CloseHandle(procInfo.Thread)
	if _, err := windows.WaitForSingleObject(procInfo.Process, windows.INFINITE); err != nil {
		return 1, fmt.Errorf("WaitForSingleObject: %w", err)
	}
	var exitCode uint32
	if err := windows.GetExitCodeProcess(procInfo.Process, &exitCode); err != nil {
		return 1, fmt.Errorf("GetExitCodeProcess: %w", err)
	}
	return int(exitCode), nil
}

func grantDesktopAccessToAppContainers(desktop uintptr, access windows.ACCESS_MASK) error {
	allApps, err := windows.CreateWellKnownSid(windows.WinBuiltinAnyPackageSid)
	if err != nil {
		return fmt.Errorf("CreateWellKnownSid(ALL APPLICATION PACKAGES): %w", err)
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(desktop), windows.SE_WINDOW_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("GetSecurityInfo(desktop): %w", err)
	}
	existingDACL, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("DACL(desktop): %w", err)
	}
	entries := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: access,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(allApps),
		},
	}}
	merged, err := windows.ACLFromEntries(entries, existingDACL)
	if err != nil {
		return fmt.Errorf("ACLFromEntries(desktop): %w", err)
	}
	if err := windows.SetSecurityInfo(windows.Handle(desktop), windows.SE_WINDOW_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, merged, nil); err != nil {
		return fmt.Errorf("SetSecurityInfo(desktop): %w", err)
	}
	return nil
}

func utf16EnvBlock(env []string) []uint16 {
	var block []uint16
	for _, entry := range env {
		u, err := windows.UTF16FromString(entry)
		if err != nil {
			continue
		}
		block = append(block, u...)
	}
	block = append(block, 0)
	return block
}

func TestProjectVisualNativeLifecycle(t *testing.T) {
	if projectVisualAcceptanceError != nil {
		t.Fatal(projectVisualAcceptanceError)
	}
}

// projectVisualPrivateDesktop verifies that this child process was spawned
// directly onto the unswitched private desktop via STARTUPINFO.lpDesktop.
func projectVisualPrivateDesktop() (string, error) {
	user := windows.NewLazySystemDLL("user32.dll")
	objectName := func(handle uintptr) (string, error) {
		var value [256]uint16
		var needed uint32
		ok, _, err := user.NewProc("GetUserObjectInformationW").Call(handle, 2, uintptr(unsafe.Pointer(&value[0])), unsafe.Sizeof(value), uintptr(unsafe.Pointer(&needed)))
		if ok == 0 {
			return "", err
		}
		return windows.UTF16ToString(value[:]), nil
	}
	wantName := os.Getenv("WHALEISLE_PROJECT_VISUAL_PRIVATE_DESKTOP")
	inputName := os.Getenv("WHALEISLE_PROJECT_VISUAL_INPUT_DESKTOP")
	if wantName == "" {
		return "", errors.New("private desktop child missing WHALEISLE_PROJECT_VISUAL_PRIVATE_DESKTOP")
	}
	current, _, _ := user.NewProc("GetThreadDesktop").Call(uintptr(windows.GetCurrentThreadId()))
	currentName, err := objectName(current)
	if err != nil || currentName != wantName || (inputName != "" && strings.EqualFold(currentName, inputName)) {
		return "", fmt.Errorf("private desktop verification failed: current=%q want=%q input=%q error=%v", currentName, wantName, inputName, err)
	}
	return currentName, nil
}

type projectVisualProcess struct {
	PID    uint32 `json:"pid"`
	Name   string `json:"name"`
	Alive  bool   `json:"alive"`
	handle windows.Handle
}
type projectVisualProcessAudit struct {
	mu         sync.Mutex
	known      map[uint32]bool
	processes  map[uint32]*projectVisualProcess
	err        error
	stop, done chan struct{}
}

func projectVisualResources() (map[string]any, error) {
	var memory struct {
		Size, PageFaults                                                                                                      uint32
		PeakWorkingSet, WorkingSet, PeakPagedPool, PagedPool, PeakNonpagedPool, NonpagedPool, PageFile, PeakPageFile, Private uintptr
	}
	memory.Size = uint32(unsafe.Sizeof(memory))
	proc := windows.CurrentProcess()
	ok, _, err := windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo").Call(uintptr(proc), uintptr(unsafe.Pointer(&memory)), uintptr(memory.Size))
	if ok == 0 {
		return nil, fmt.Errorf("GetProcessMemoryInfo: %w", err)
	}
	var handles uint32
	ok, _, err = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount").Call(uintptr(proc), uintptr(unsafe.Pointer(&handles)))
	if ok == 0 {
		return nil, fmt.Errorf("GetProcessHandleCount: %w", err)
	}
	return map[string]any{"privateBytes": memory.Private, "workingSetBytes": memory.WorkingSet, "handles": handles, "goroutines": runtime.NumGoroutine()}, nil
}

func newProjectVisualProcessAudit() *projectVisualProcessAudit {
	a := &projectVisualProcessAudit{known: map[uint32]bool{uint32(os.Getpid()): true}, processes: map[uint32]*projectVisualProcess{}, stop: make(chan struct{}), done: make(chan struct{})}
	a.sample()
	go func() {
		defer close(a.done)
		tick := time.NewTicker(25 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-a.stop:
				return
			case <-tick.C:
				a.sample()
			}
		}
	}()
	return a
}
func (a *projectVisualProcessAudit) sample() {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		a.mu.Lock()
		a.err = err
		a.mu.Unlock()
		return
	}
	defer windows.CloseHandle(snapshot)
	var rows []windows.ProcessEntry32
	var row windows.ProcessEntry32
	row.Size = uint32(unsafe.Sizeof(row))
	for err = windows.Process32First(snapshot, &row); err == nil; err = windows.Process32Next(snapshot, &row) {
		rows = append(rows, row)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for changed := true; changed; {
		changed = false
		for _, row := range rows {
			if !a.known[row.ParentProcessID] {
				continue
			}
			if !a.known[row.ProcessID] {
				a.known[row.ProcessID] = true
				changed = true
			}
			name := strings.ToLower(windows.UTF16ToString(row.ExeFile[:]))
			if a.processes[row.ProcessID] != nil || name != "whaleisle-preview.exe" && name != "msedgewebview2.exe" {
				continue
			}
			handle, e := windows.OpenProcess(windows.SYNCHRONIZE, false, row.ProcessID)
			if e == nil {
				a.processes[row.ProcessID] = &projectVisualProcess{PID: row.ProcessID, Name: name, handle: handle}
			}
		}
	}
}
func (a *projectVisualProcessAudit) facts() ([]projectVisualProcess, int, error) {
	a.sample()
	a.mu.Lock()
	defer a.mu.Unlock()
	var facts []projectVisualProcess
	alive := 0
	for _, process := range a.processes {
		fact := *process
		result, err := windows.WaitForSingleObject(fact.handle, 0)
		if err != nil {
			return facts, alive, err
		}
		fact.Alive = result == uint32(windows.WAIT_TIMEOUT)
		if fact.Alive {
			alive++
		}
		facts = append(facts, fact)
	}
	return facts, alive, a.err
}
func (a *projectVisualProcessAudit) close() {
	close(a.stop)
	<-a.done
	for _, process := range a.processes {
		windows.CloseHandle(process.handle)
	}
}

func runProjectVisualAcceptance() (failure error) {
	root, output := os.Getenv("WHALEISLE_PROJECT_VISUAL_ROOT"), os.Getenv("WHALEISLE_PROJECT_VISUAL_OUTPUT")
	hiddenClose := os.Getenv("WHALEISLE_PROJECT_VISUAL_MODE") == "hidden-close"
	visible := os.Getenv("WHALEISLE_PROJECT_VISUAL_MODE") == "visible"
	cycles := 2
	if raw := os.Getenv("WHALEISLE_PROJECT_VISUAL_CYCLES"); raw != "" {
		if !hiddenClose || raw != "50" {
			return errors.New("only the fixed 50-cycle hidden-close workload is supported")
		}
		cycles, _ = strconv.Atoi(raw)
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(output) || os.Getenv("WHALEISLE_ISOLATED") != "1" {
		return errors.New("absolute owned root/output and WHALEISLE_ISOLATED=1 required")
	}
	userConfigBase, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	root, err = launcherctl.ValidateIsolatedOwnedPath(root, userConfigBase)
	if err != nil {
		return err
	}
	outDir, err := launcherctl.ValidateIsolatedOwnedPath(filepath.Dir(output), userConfigBase)
	if err != nil {
		return err
	}
	output, err = launcherctl.ValidatePathWithinRoot(output, outDir)
	if err != nil {
		return err
	}
	userData, err := launcherctl.ValidateIsolatedUserDataDir(filepath.Join(root, "user-data"), userConfigBase)
	if err != nil {
		return err
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		return errors.New("Project visual root must be fresh and absent")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	helper := previewprocess.HelperPath(exe)
	if _, err = os.Stat(helper); err != nil {
		return fmt.Errorf("candidate companion helper: %w", err)
	}
	record := map[string]any{"schemaVersion": 1, "appPID": os.Getpid(), "helper": helper,
		"scope": "production Project Manager, ObserverView, mainProjectDeps renderer, publishedHTMLSurface and real AppContainer/WebView2",
		"host":  "loopback synthetic Project/readVisualReply responses", "modelRequests": 0,
		"visibility":         "native ShowInactive/Hide on a private desktop that is never switched to",
		"processObservation": "owned helper/WebView2 descendants sampled every 25 ms with retained process handles"}
	var stages []map[string]any
	defer func() {
		record["passed"], record["stages"] = failure == nil, stages
		if failure != nil {
			record["error"] = failure.Error()
		}
		body, err := json.MarshalIndent(record, "", "  ")
		if err == nil {
			err = os.WriteFile(output, append(body, '\n'), 0600)
		}
		failure = errors.Join(failure, err)
	}()
	if hiddenClose {
		record["visibility"] = "ordinary desktop; parent stays Hidden for its entire life; hidden child attachment and Close only"
		record["osHideShowExercised"] = false
	} else if visible {
		if os.Getenv("WHALEISLE_ISOLATED_VISIBLE") != "1" {
			return errors.New("visible acceptance requires WHALEISLE_ISOLATED_VISIBLE=1")
		}
		record["visibility"] = "authorized visible synthetic window on the ordinary input desktop"
		record["osHideShowExercised"] = true
	} else {
		desktop, err := projectVisualPrivateDesktop()
		if err != nil {
			return err
		}
		record["privateDesktop"] = desktop
		record["osHideShowExercised"] = true
	}
	record["plannedCycles"] = cycles
	if err = os.Mkdir(root, 0700); err != nil {
		return err
	}
	if err = os.MkdirAll(userData, 0700); err != nil {
		return err
	}
	prevUserData, hadUserData := os.LookupEnv(paths.EnvUserData)
	if err = os.Setenv(paths.EnvUserData, userData); err != nil {
		return err
	}
	defer func() {
		var rErr error
		if hadUserData {
			rErr = os.Setenv(paths.EnvUserData, prevUserData)
		} else {
			rErr = os.Unsetenv(paths.EnvUserData)
		}
		failure = errors.Join(failure, rErr)
	}()
	mygo.App.SetName("Project visual lifecycle acceptance")
	mygo.App.SetPath(mygo.PathUserData, filepath.Join(root, "native"))
	mygo.App.SetPath(mygo.PathCache, filepath.Join(root, "cache"))
	mygo.App.SetPath(mygo.PathLogs, filepath.Join(root, "logs"))
	i18n.SetLocale("en")

	const html = "<!doctype html><html><body><h1>Owned Project page</h1><button onclick=\"this.textContent='Clicked'\">Local action</button></body></html>"
	var card projectflow.RequestCard
	if err = json.Unmarshal([]byte(`{"id":"A","projectId":"project","revision":1,"title":"Owned request","status":"completed","delivery":{"id":"delivery-A","applicable":true,"outcome":"completed","pages":[{"sessionId":"lead","callId":"page-A","title":"Owned published page","height":180,"file":{"attachmentId":"owned-html","name":"owned.html"}}]}}`), &card); err != nil {
		return err
	}
	card.Delivery.Pages[0].File.Bytes = int64(len(html))
	project := projectflow.Project{ID: "project", CoordinatorSessionID: "lead", Lifecycle: "ready", Title: "Owned Project", CanonicalWorkingDirectory: root}
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			RPCID   string         `json:"rpcId"`
			Payload map[string]any `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var value any
		switch r.URL.Path {
		case "/dsh-project/list":
			value = projectflow.Listing{Available: true, Projects: []projectflow.Project{project}}
		case "/dsh-project/detail":
			value = map[string]any{"project": project}
		case "/dsh-project/requests/list":
			page := projectflow.RequestPage{}
			if request.Payload["kind"] == "completed" {
				page.Items, page.Total = []projectflow.RequestCard{card}, 1
			}
			value = page
		case "/dsh-project/requests/attention":
			value = projectflow.RequestPage{}
		case "/dsh-project/requests/get":
			value = map[string]any{"card": card}
		case "/api/session/projections":
			value = map[string]any{"values": map[string]any{"agentTeam": map[string]any{"members": []any{}, "tasks": []any{}}}}
		case "/api/session/list":
			value = map[string]any{"items": []any{}}
		case "/api/session/readVisualReply":
			reads.Add(1)
			value = map[string]any{"attachment": map[string]any{"attachmentId": "owned-html", "name": "owned.html", "bytes": len(html)}, "html": html}
		default:
			http.Error(w, "unexpected Project acceptance endpoint", 404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": request.RPCID, "result": map[string]any{"ok": true, "value": value}})
	}))
	defer server.Close()
	s := &mainState{dshClient: &dsh.Client{Endpoint: dsh.Endpoint{Origin: server.URL}, HTTP: server.Client()}}
	deps := mainProjectDeps{s: s}.hostDeps()
	deps.VisualReaderAvailable = func() (bool, string) { return true, "" } // Fixture supplies this Host capability only.
	origNewVisualSurface := deps.NewVisualSurface
	deps.NewVisualSurface = func(ctx context.Context, win any, opts projectctl.VisualSurfaceOptions) (projectctl.VisualSurface, error) {
		surf, err := origNewVisualSurface(ctx, win, opts)
		if err != nil {
			record["rawVisualSurfaceError"] = err.Error()
		}
		return surf, err
	}
	mgr := projectctl.NewManager(deps)
	s.projectCtl = mgr
	defer mgr.Close()
	audit := newProjectVisualProcessAudit()
	defer audit.close()
	completed := make(chan error, 1)
	mygo.App.OnReady(func() {
		var win *mygo.Window
		var model projects.Model
		var presented projects.VisualPagePreview
		var presentedWidth int
		observer := &projects.ObserverState{ProjectID: "project", CoordinatorSessionID: "lead", Section: "tasks",
			RequestModes: map[string]projects.RequestMode{"A": {Mode: "card", Completed: true, Tab: "results"}}}
		win = mygo.NewWindow(mygo.WindowOptions{Title: "WhaleIsle Project lifecycle QA", Width: 900, Height: 800, Hidden: true, Content: ui.View(func(c *ui.Context) {
			presented = projects.VisualPagePreview{}
			if win == nil {
				return
			}
			defer mgr.BeginPresentationFrame()()
			base := mgr.BindModel(win, "", false)
			if !base.Loaded || !base.Listing.Available {
				ui.Text(c, "Loading Project")
				return
			}
			observer.Host = base.ObserverHost
			model = base.ObserverModel(observer)
			model.SelectedSession = "lead"
			visual := model.VisualPage
			model.VisualPage = func(source string, page projectflow.DeliveryPageReference, width int) projects.VisualPagePreview {
				result := visual(source, page, width)
				if source == "request:A" && page == card.Delivery.Pages[0] {
					presented, presentedWidth = result, width
				}
				return result
			}
			projects.ObserverView(c, model, observer)
		})})
		s.win = win
		var hides, shows int
		win.OnHide(func() { hides++; mgr.SetWindowHidden(true) })
		win.OnShow(func() { shows++; mgr.SetWindowHidden(false); win.Invalidate() })
		driver := ui.DriveWindow(win)
		go func() {
			err := func() error {
				if driver == nil {
					return errors.New("native WindowDriver unavailable")
				}
				call := func(fn func() error) error {
					var err error
					mygo.RunOnMain(func() {
						err = fn()
						driver.Frame()
						if hiddenClose && win.IsVisible() {
							err = errors.Join(err, errors.New("hidden acceptance parent became visible"))
						}
					})
					return err
				}
				wait := func(timeout time.Duration, fn func() (bool, error)) error {
					deadline := time.Now().Add(timeout)
					for {
						done, err := fn()
						if err != nil || done {
							return err
						}
						if time.Now().After(deadline) {
							return errors.New("Project native lifecycle condition timed out")
						}
						time.Sleep(40 * time.Millisecond)
					}
				}
				preview := func() projects.VisualPagePreview {
					// Observe the actual rendered snapshot. Calling VisualPage here
					// would mutate width/presentation ownership during the wait.
					return presented
				}
				checkInactive := func(stage string, expectedReads int32) error {
					facts, alive, err := audit.facts()
					if err != nil {
						return err
					}
					resources, resourceErr := projectVisualResources()
					if resourceErr != nil {
						return resourceErr
					}
					resources["retainedAuditHandles"] = len(facts)
					resources["handlesWithoutAudit"] = resources["handles"].(uint32) - uint32(len(facts))
					stages = append(stages, map[string]any{"stage": stage, "active": alive, "htmlReads": reads.Load(), "resources": resources})
					if alive != 0 || reads.Load() != expectedReads || expectedReads == 0 && len(facts) != 0 {
						return fmt.Errorf("%s: active=%d HTML reads=%d expected=%d", stage, alive, reads.Load(), expectedReads)
					}
					return call(func() error {
						p := preview()
						if p.Open == nil || p.Opened || p.Loading || p.Surface != nil || model.RequestCard == nil || model.RequestCard.ID != "A" {
							return fmt.Errorf("%s lost the card/open entry or reopened its renderer", stage)
						}
						return nil
					})
				}
				if err := call(func() error {
					if hiddenClose {
						return nil
					}
					win.ShowInactive()
					if !win.IsVisible() || shows != 1 {
						return errors.New("private window did not enter real visible state")
					}
					return nil
				}); err != nil {
					return err
				}
				if err := wait(8*time.Second, func() (bool, error) {
					ready := false
					err := call(func() error {
						if model.Error != "" {
							return errors.New(model.Error)
						}
						ready = preview().Open != nil
						return nil
					})
					return ready, err
				}); err != nil {
					return err
				}
				if err := checkInactive("default-awaiting-open", 0); err != nil {
					return err
				}
				for cycle := 0; cycle < cycles; cycle++ {
					if err := call(func() error {
						rect, _ := driver.Find("Open interactive page")
						record["lastOpenButtonBounds"] = rect
						return driver.Click("Open interactive page")
					}); err != nil {
						return err
					}
					if err := call(func() error {
						if !presented.Opened {
							record["clickFailureTexts"], record["clickFailureWidth"] = driver.Texts(), presentedWidth
							return errors.New("native Open interactive page click did not open its presented page")
						}
						return nil
					}); err != nil {
						return err
					}
					var surface *publishedHTMLSurface
					if err := wait(35*time.Second, func() (bool, error) {
						err := call(func() error {
							p := preview()
							if p.Error != "" || p.InteractiveError != "" {
								return fmt.Errorf("Project renderer: %s %s", p.Error, p.InteractiveError)
							}
							if p.Surface != nil {
								var ok bool
								surface, ok = p.Surface.(*publishedHTMLSurface)
								if !ok {
									return errors.New("Project did not use the production publishedHTMLSurface")
								}
							}
							return nil
						})
						return surface != nil, err
					}); err != nil {
						return err
					}
					facts, alive, err := audit.facts()
					if err != nil {
						return err
					}
					helperAlive, webAlive := false, false
					for _, p := range facts {
						helperAlive = helperAlive || p.Alive && p.Name == "whaleisle-preview.exe"
						webAlive = webAlive || p.Alive && p.Name == "msedgewebview2.exe"
					}
					stages = append(stages, map[string]any{"stage": fmt.Sprintf("explicit-open-%d", cycle+1), "active": alive, "htmlReads": reads.Load()})
					if !helperAlive || !webAlive {
						surface.mu.Lock()
						paintFailure := surface.failure
						surface.mu.Unlock()
						if paintFailure != nil {
							record["nativeSurfaceFailure"] = paintFailure.Error()
						}
						return errors.Join(errors.New("opened Project page has no observed live helper and WebView2 tree"), paintFailure)
					}
					if visible && cycle == 0 {
						// Leave the actual interactive render available for inspection;
						// the existing lifecycle checks resume without external input.
						fmt.Fprintln(os.Stdout, "VISIBLE_PROJECT_PAGE_READY")
						time.Sleep(15 * time.Second)
					}
					closedAt := time.Now()
					if cycle == 0 && !hiddenClose {
						err = call(func() error {
							win.Hide()
							if win.IsVisible() || hides != 1 {
								return errors.New("Hide did not invoke the real native visibility callback")
							}
							return nil
						})
					} else {
						err = call(func() error { return driver.Click("Close page preview") })
					}
					if err != nil {
						return err
					}
					if err = wait(8*time.Second, func() (bool, error) {
						select {
						case <-surface.Done():
						default:
							return false, nil
						}
						_, alive, e := audit.facts()
						return alive == 0, e
					}); err != nil {
						return err
					}
					if err = surface.Close(); err != nil {
						return fmt.Errorf("production renderer cleanup: %w", err)
					}
					stages = append(stages, map[string]any{"stage": fmt.Sprintf("close-completed-%d", cycle+1), "releaseMilliseconds": time.Since(closedAt).Milliseconds(), "goroutines": runtime.NumGoroutine()})
					if cycle == 0 && !hiddenClose {
						if err = call(func() error {
							win.ShowInactive()
							if !win.IsVisible() || shows != 2 {
								return errors.New("native restore did not fire")
							}
							return nil
						}); err != nil {
							return err
						}
					}
					if err = checkInactive(fmt.Sprintf("released-and-restored-%d", cycle+1), int32(cycle+1)); err != nil {
						return err
					}
					// Exercise subsequent real UI frames to catch an automatic restart.
					for frame := 0; frame < 6; frame++ {
						if err = call(func() error { return nil }); err != nil {
							return err
						}
						time.Sleep(50 * time.Millisecond)
					}
					if err = checkInactive(fmt.Sprintf("remained-closed-%d", cycle+1), int32(cycle+1)); err != nil {
						return err
					}
				}
				record["hideEvents"], record["showEvents"] = hides, shows
				record["completedCycles"] = cycles
				return nil
			}()
			mgr.Close()
			// Cancellation owns renderer teardown even when a scenario fails.
			// Do not report an exited job solely from a cancelled UI context.
			deadline := time.Now().Add(8 * time.Second)
			for {
				facts, alive, auditErr := audit.facts()
				if alive == 0 || auditErr != nil || time.Now().After(deadline) {
					record["finalProcesses"] = facts
					err = errors.Join(err, auditErr)
					if alive != 0 {
						err = errors.Join(err, errors.New("owned renderer processes remained after manager teardown"))
					}
					break
				}
				time.Sleep(40 * time.Millisecond)
			}
			mygo.RunOnMain(func() { win.Destroy(); mygo.App.Quit() })
			completed <- err
		}()
	})
	runErr := mygo.App.Run()
	select {
	case err := <-completed:
		return errors.Join(runErr, err)
	case <-time.After(time.Second):
		return errors.Join(runErr, errors.New("native acceptance ended without completion"))
	}
}
