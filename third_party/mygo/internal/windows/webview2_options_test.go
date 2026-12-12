//go:build windows && (amd64 || arm64)

package windows

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo/internal/platform"
)

func TestWebView2EnvironmentOptionsCOMContract(t *testing.T) {
	opts := newEnvOptions(webView2HighPerfGPUArg)

	envOptionsMu.Lock()
	_, exists := envOptionsMap[opts]
	envOptionsMu.Unlock()
	if !exists {
		t.Fatal("newEnvOptions did not register COM object")
	}

	// QueryInterface succeeds for IUnknown and ICoreWebView2EnvironmentOptions.
	for _, tc := range []struct {
		name string
		iid  GUID
	}{
		{"IUnknown", iidIUnknown},
		{"ICoreWebView2EnvironmentOptions", iidICoreWebView2EnvironmentOptions},
	} {
		var queried uintptr
		if hr := comCall(opts, 0, uintptr(unsafe.Pointer(&tc.iid)), uintptr(unsafe.Pointer(&queried))); hr != sOK || queried != opts {
			t.Fatalf("QueryInterface(%s) = hr=%#x out=%#x; want S_OK and %#x", tc.name, uint32(hr), queried, opts)
		}
		release(queried)
	}

	// QueryInterface rejects unsupported interfaces (e.g. IMarshal, Options2).
	unknownIID := guid("00000003-0000-0000-c000-000000000046") // IMarshal
	options2IID := guid("ff85c98a-1ba7-4a6b-90c8-2b752c89e9e2")
	for _, iid := range []GUID{unknownIID, options2IID} {
		queried := uintptr(0xdeadbeef)
		if hr := comCall(opts, 0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&queried))); hr != eNoInterface || queried != 0 {
			t.Fatalf("QueryInterface(unsupported) = hr=%#x out=%#x; want E_NOINTERFACE and 0", uint32(hr), queried)
		}
	}

	// Null out pointer returns E_POINTER.
	if hr := comCall(opts, 3, 0); hr != ePointer {
		t.Fatalf("get_AdditionalBrowserArguments(nil) = %#x; want E_POINTER", uint32(hr))
	}

	// get_AdditionalBrowserArguments returns a CoTaskMemAlloc'd UTF-16 string.
	var rawArgs uintptr
	if hr := comCall(opts, 3, uintptr(unsafe.Pointer(&rawArgs))); hr != sOK {
		t.Fatalf("get_AdditionalBrowserArguments failed: %#x", uint32(hr))
	}
	if got := takeWstr(rawArgs); got != webView2HighPerfGPUArg {
		t.Fatalf("get_AdditionalBrowserArguments = %q; want %q", got, webView2HighPerfGPUArg)
	}

	// Language defaults to empty (NULL); TargetCompatibleBrowserVersion defaults to webView2TargetCompatibleVersion.
	var rawLang, rawVer uintptr
	if hr := comCall(opts, 5, uintptr(unsafe.Pointer(&rawLang))); hr != sOK || rawLang != 0 {
		t.Fatalf("get_Language = hr=%#x ptr=%#x; want S_OK and 0", uint32(hr), rawLang)
	}
	if hr := comCall(opts, 7, uintptr(unsafe.Pointer(&rawVer))); hr != sOK {
		t.Fatalf("get_TargetCompatibleBrowserVersion failed: hr=%#x", uint32(hr))
	}
	if got := takeWstr(rawVer); got != webView2TargetCompatibleVersion {
		t.Fatalf("get_TargetCompatibleBrowserVersion = %q; want %q", got, webView2TargetCompatibleVersion)
	}

	// AllowSingleSignOnUsingOSPrimaryAccount defaults to false (0).
	allowSSO := int32(1)
	if hr := comCall(opts, 9, uintptr(unsafe.Pointer(&allowSSO))); hr != sOK || allowSSO != 0 {
		t.Fatalf("get_AllowSingleSignOnUsingOSPrimaryAccount = hr=%#x allow=%d; want S_OK and 0", uint32(hr), allowSSO)
	}

	// Setters round-trip cleanly through getters.
	if hr := comCall(opts, 4, uintptr(unsafe.Pointer(u16("--custom-flag")))); hr != sOK {
		t.Fatalf("put_AdditionalBrowserArguments failed: %#x", uint32(hr))
	}
	if hr := comCall(opts, 3, uintptr(unsafe.Pointer(&rawArgs))); hr != sOK {
		t.Fatalf("get_AdditionalBrowserArguments after put failed: %#x", uint32(hr))
	}
	if got := takeWstr(rawArgs); got != "--custom-flag" {
		t.Fatalf("round-trip AdditionalBrowserArguments = %q; want %q", got, "--custom-flag")
	}
	if hr := comCall(opts, 6, uintptr(unsafe.Pointer(u16("zh-CN")))); hr != sOK {
		t.Fatalf("put_Language failed: %#x", uint32(hr))
	}
	if hr := comCall(opts, 5, uintptr(unsafe.Pointer(&rawLang))); hr != sOK {
		t.Fatalf("get_Language after put failed: %#x", uint32(hr))
	}
	if got := takeWstr(rawLang); got != "zh-CN" {
		t.Fatalf("round-trip Language = %q; want zh-CN", got)
	}
	if hr := comCall(opts, 8, uintptr(unsafe.Pointer(u16("141.0.3537.50")))); hr != sOK {
		t.Fatalf("put_TargetCompatibleBrowserVersion failed: %#x", uint32(hr))
	}
	if hr := comCall(opts, 7, uintptr(unsafe.Pointer(&rawVer))); hr != sOK {
		t.Fatalf("get_TargetCompatibleBrowserVersion after put failed: %#x", uint32(hr))
	}
	if got := takeWstr(rawVer); got != "141.0.3537.50" {
		t.Fatalf("round-trip TargetCompatibleBrowserVersion = %q; want 141.0.3537.50", got)
	}
	if hr := comCall(opts, 10, 1); hr != sOK {
		t.Fatalf("put_AllowSingleSignOnUsingOSPrimaryAccount failed: %#x", uint32(hr))
	}
	if hr := comCall(opts, 9, uintptr(unsafe.Pointer(&allowSSO))); hr != sOK || allowSSO != 1 {
		t.Fatalf("round-trip AllowSingleSignOnUsingOSPrimaryAccount = hr=%#x allow=%d; want S_OK and 1", uint32(hr), allowSSO)
	}
	if hr := comCall(opts, 9, 0); hr != ePointer {
		t.Fatalf("get_AllowSingleSignOnUsingOSPrimaryAccount(nil) = %#x; want E_POINTER", uint32(hr))
	}
	if hr := comCall(opts, 0, uintptr(unsafe.Pointer(&iidIUnknown)), 0); hr != ePointer {
		t.Fatalf("QueryInterface(nil out) = %#x; want E_POINTER", uint32(hr))
	}

	// Final Release removes the COM object from the pin map.
	release(opts)
	envOptionsMu.Lock()
	_, stillExists := envOptionsMap[opts]
	envOptionsMu.Unlock()
	if stillExists {
		t.Fatal("Release did not remove COM object from envOptionsMap")
	}
}

func TestPreviewEnvironmentArgsScope(t *testing.T) {
	if got := previewEnvironmentArgs(true, true); got != webView2AppContainerPreviewArgs {
		t.Fatalf("previewEnvironmentArgs(true, true) = %q; want %q", got, webView2AppContainerPreviewArgs)
	}
	for _, tc := range []struct {
		isolated, appContainer bool
	}{
		{true, false},
		{false, true},
		{false, false},
	} {
		if got := previewEnvironmentArgs(tc.isolated, tc.appContainer); got != webView2HighPerfGPUArg {
			t.Fatalf("previewEnvironmentArgs(%v, %v) = %q; want %q", tc.isolated, tc.appContainer, got, webView2HighPerfGPUArg)
		}
	}
}

// TestWebView2NativeHighPerfGPUArgument is an opt-in live WebView2 test that
// verifies on-demand WebView2 environments launch with the high-performance GPU
// argument propagated to the browser and GPU child process.
func TestWebView2NativeHighPerfGPUArgument(t *testing.T) {
	if os.Getenv("MYGO_WEBVIEW2_GPU_TEST") != "1" {
		t.Skip("set MYGO_WEBVIEW2_GPU_TEST=1 to exercise live WebView2 environment options")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previousThread, previousBackend := mainThreadID, theBackend
	mainThreadID = currentThreadID()
	defer func() { mainThreadID = previousThread; theBackend = previousBackend }()

	root := t.TempDir()
	t.Setenv("TEMP", root)
	t.Setenv("TMP", root)

	b := New()
	if err := b.Init(previewNativeApp{}, platform.AppOptions{Name: "MyGoWebView2GPUFixture"}); err != nil {
		t.Fatal(err)
	}
	defer procDestroyWindow.Call(b.appHwnd)

	h := &previewNativeWindow{}
	opts := &platform.WindowOptions{
		TransientProfile: true,
		Title:            "MyGo WebView2 GPU Fixture",
		Width:            320,
		Height:           180,
	}
	created, err := b.NewWindow(opts, h)
	if err != nil {
		t.Fatal(err)
	}
	w := created.(*window)
	defer func() {
		w.destroy()
		deadline := time.Now().Add(30 * time.Second)
		for w.isolated != nil && (w.isolated.creating || w.isolated.events != 0 || w.isolated.env != 0 || w.isolated.identityHandle != 0) && time.Now().Before(deadline) {
			b.Step()
		}
	}()

	deadline := time.Now().Add(30 * time.Second)
	for !w.ready && !w.closed && w.webViewErr == nil {
		if time.Now().After(deadline) {
			t.Fatal("WebView2 controller did not become ready")
		}
		b.Step()
	}
	if !w.ready {
		t.Fatalf("WebView2 failed to initialize: %v", w.webViewErr)
	}
	pid, err := w.BrowserProcessID()
	if err != nil || pid == 0 {
		t.Fatalf("missing WebView2 BrowserProcessID: pid=%d err=%v", pid, err)
	}
	// Query command lines of the browser process and its direct children (including gpu-process).
	psCmd := fmt.Sprintf(`Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -eq %d -or $_.ParentProcessId -eq %d } | ForEach-Object { "PID=$($_.ProcessId) PPID=$($_.ParentProcessId) CMD=$($_.CommandLine)" }`, pid, pid)
	out, err := exec.Command("powershell", "-NoProfile", "-Command", psCmd).CombinedOutput()
	if err != nil {
		t.Fatalf("inspecting WebView2 process tree failed: %v\n%s", err, out)
	}
	text := string(out)
	t.Logf("WebView2 process tree:\n%s", text)
	if !strings.Contains(text, webView2HighPerfGPUArg) {
		t.Fatalf("expected browser switch %q in WebView2 command line, got:\n%s", webView2HighPerfGPUArg, text)
	}
	if strings.Contains(text, "--type=gpu-process") && !strings.Contains(text, "--force_high_performance_gpu") {
		t.Fatalf("expected GPU workaround --force_high_performance_gpu on --type=gpu-process, got:\n%s", text)
	}
	envOptionsMu.Lock()
	leaked := len(envOptionsMap)
	envOptionsMu.Unlock()
	if leaked != 0 {
		t.Fatalf("envOptionsMap leaked %d COM references after environment creation", leaked)
	}
}
