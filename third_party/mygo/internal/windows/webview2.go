//go:build windows && (amd64 || arm64)

package windows

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Vtable indices of the WebView2 interfaces used here, from WebView2.h
// (SDK 1.0.4191.47). Each interface extends the previous version, so the
// indices stay valid for newer runtimes.
const (
	// ICoreWebView2Environment
	envCreateController          = 3
	envCreateWebResourceResponse = 4

	// ICoreWebView2Controller, ICoreWebView2Controller2
	ctlPutIsVisible                      = 4
	ctlPutBounds                         = 6
	ctlGetZoomFactor                     = 7
	ctlPutZoomFactor                     = 8
	ctlMoveFocus                         = 12
	ctlAddMoveFocusRequested             = 13
	ctlAddAcceleratorKeyPressed          = 19
	ctlNotifyParentWindowPositionChanged = 23
	ctlClose                             = 24
	ctlGetCoreWebView2                   = 25
	ctl2PutDefaultBackgroundColor        = 27

	// ICoreWebView2
	wvGetSettings                         = 3
	wvGetSource                           = 4
	wvNavigate                            = 5
	wvNavigateToString                    = 6
	wvAddNavigationStarting               = 7
	wvAddContentLoading                   = 9
	wvAddPermissionRequested              = 23
	wvAddNavigationCompleted              = 15
	wvAddProcessFailed                    = 25
	wvAddScriptToExecuteOnDocumentCreated = 27
	wvExecuteScript                       = 29
	wvCapturePreview                      = 30
	wvReload                              = 31
	wvAddWebMessageReceived               = 34
	wvCallDevToolsProtocolMethod          = 36
	wvGetCanGoBack                        = 38
	wvGetCanGoForward                     = 39
	wvGoBack                              = 40
	wvGoForward                           = 41
	wvStop                                = 43
	wvAddNewWindowRequested               = 44
	wvAddDocumentTitleChanged             = 46
	wvGetDocumentTitle                    = 48
	wvOpenDevToolsWindow                  = 51
	wvAddWebResourceRequested             = 55
	wvAddWebResourceRequestedFilter       = 57
	wvRemoveWebResourceRequestedFilter    = 58
	wvAddWindowCloseRequested             = 59

	// ICoreWebView2Settings, ICoreWebView2Settings2
	setPutIsScriptEnabled                = 4
	setPutIsWebMessageEnabled            = 6
	setPutAreDefaultScriptDialogsEnabled = 8
	setPutIsStatusBarEnabled             = 10
	setPutAreDevToolsEnabled             = 12
	setPutAreDefaultContextMenusEnabled  = 14
	setPutIsZoomControlEnabled           = 18
	set2GetUserAgent                     = 21
	set2PutUserAgent                     = 22

	// Event arguments and helpers.
	navStartingGetURI             = 3
	navStartingGetIsUserInitiated = 4
	navStartingPutCancel          = 8
	navCompletedGetIsSuccess      = 3
	navCompletedGetWebErrorStatus = 4
	msgTryGetWebMessageAsString   = 5
	msg2GetAdditionalObjects      = 6
	objectsGetCount               = 3
	objectsGetValueAtIndex        = 4
	fileGetPath                   = 3
	newWinGetURI                  = 3
	newWinPutHandled              = 6
	newWinGetWindowFeatures       = 10
	featGetHasPosition            = 3
	featGetHasSize                = 4
	featGetLeft                   = 5
	featGetTop                    = 6
	featGetHeight                 = 7
	featGetWidth                  = 8
	resReqGetRequest              = 3
	resReqPutResponse             = 5
	resReqGetDeferral             = 6
	resReqGetResourceContext      = 7
	reqGetURI                     = 3
	reqGetMethod                  = 5
	reqGetContent                 = 7
	reqGetHeaders                 = 9
	headersGetIterator            = 8
	iterGetCurrentHeader          = 3
	iterGetHasCurrentHeader       = 4
	iterMoveNext                  = 5
	deferralComplete              = 3
	procFailedGetKind             = 3
	wv4AddDownloadStarting        = 75  // ICoreWebView2_4
	wv13GetProfile                = 105 // ICoreWebView2_13
	profile2ClearBrowsingDataAll  = 12  // ICoreWebView2Profile2
	dlStartGetOperation           = 3
	dlStartPutCancel              = 5
	dlStartGetResultFilePath      = 6
	dlStartPutResultFilePath      = 7
	dlStartPutHandled             = 9
	dlOpAddStateChanged           = 7
	dlOpGetURI                    = 9
	dlOpGetState                  = 16
	dlOpGetInterruptReason        = 17
	permGetURI                    = 3
	permGetKind                   = 4
	permPutState                  = 7
	accelGetKeyEventKind          = 3
	accelGetVirtualKey            = 4
	accelPutHandled               = 8
	moveFocusGetReason            = 3
	moveFocusPutHandled           = 5
)

var (
	iidICoreWebView2Controller2                  = guid("c979903e-d4ca-4228-92eb-47ee3fa96eab")
	iidICoreWebView2Settings2                    = guid("ee9a0f68-f46c-4e32-ac23-ef8cac224d2a")
	iidICoreWebView2WebMessageReceivedEventArgs2 = guid("06fc7ab7-c90c-4297-9389-33ca01cf6d5e")
	iidICoreWebView2File                         = guid("f2c19559-6bc1-4583-a757-90021be9afec")
	iidICoreWebView2_4                           = guid("20d02d59-6df2-42dc-bd06-f98a694b1302")
	iidICoreWebView2_13                          = guid("f75f09a8-667e-4983-88d6-c8773f315e84")
	iidICoreWebView2Profile2                     = guid("fa740d4b-5eae-4344-a8ad-74be31925397")
	iidICoreWebView2EnvironmentOptions           = guid("2fde08a8-1e9a-4766-8c05-95a9ceb9d1c5")
)

const (
	ePointer    = 0x80004003
	eInvalidArg = 0x80070057

	// webView2TargetCompatibleVersion is the minimum Evergreen WebView2 Runtime
	// version (first GA release). CreateWebViewEnvironmentWithOptionsInternal
	// rejects an options object whose TargetCompatibleBrowserVersion is empty
	// with E_INVALIDARG, while requiring installedVersion >= targetVersion.
	webView2TargetCompatibleVersion = "86.0.616.0"

	// webView2HighPerfGPUArg requests Chromium/Edge WebView2's GPU process to
	// select the high-performance hardware adapter on dual-GPU Windows laptops.
	// Applied lazily only when a WebView2 environment is explicitly created.
	webView2HighPerfGPUArg = "--force-high-performance-gpu"

	// webView2AppContainerPreviewArgs disables Chromium's OOPIF site-isolation
	// swap for sandboxed srcdoc iframes ONLY when IsolatedPreview runs inside a
	// zero-capability Windows AppContainer helper. Edge WebView2 158+ hits a
	// browser-process STATUS_BREAKPOINT (0x80000003) during IsolateSandboxedIframes
	// OOPIF creation from inside an AppContainer browser process. The AppContainer
	// + Job boundary, DOM sandbox="allow-scripts allow-forms" opaque origin, CSP,
	// and WebView2 navigation/resource denial all remain active.
	webView2AppContainerPreviewArgs = webView2HighPerfGPUArg + " --disable-features=IsolateSandboxedIframes"
)

func processIsAppContainer() bool {
	proc, err := syscall.GetCurrentProcess()
	if err != nil {
		return false
	}
	var token syscall.Token
	if err := syscall.OpenProcessToken(proc, syscall.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()
	const tokenIsAppContainer = 29
	var isAC, outLen uint32
	if err := syscall.GetTokenInformation(token, tokenIsAppContainer, (*byte)(unsafe.Pointer(&isAC)), uint32(unsafe.Sizeof(isAC)), &outLen); err != nil {
		return false
	}
	return isAC != 0
}

func previewEnvironmentArgs(isolated, appContainer bool) string {
	if isolated && appContainer {
		return webView2AppContainerPreviewArgs
	}
	return webView2HighPerfGPUArg
}

// envOptions implements Microsoft's ICoreWebView2EnvironmentOptions COM
// interface (WebView2.h, IID 2fde08a8-1e9a-4766-8c05-95a9ceb9d1c5) so on-demand
// WebView2 environments receive explicit AdditionalBrowserArguments without
// relying on global OS registry or process environment overrides.
type envOptions struct {
	vtbl          *[11]uintptr
	refs          int32
	args          string
	lang          string
	targetVersion string
	allowSSO      bool
}

var (
	envOptionsOnce sync.Once
	envOptionsVtbl [11]uintptr
	envOptionsMu   sync.Mutex
	envOptionsMap  = map[uintptr]*envOptions{}
)

func coTaskMemWstr(s string) (uintptr, uintptr) {
	if s == "" {
		return 0, sOK
	}
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return 0, eFail
	}
	mem, _, _ := procCoTaskMemAlloc.Call(uintptr(len(u)) * 2)
	if mem == 0 {
		return 0, eOutOfMemory
	}
	copy(unsafe.Slice((*uint16)(native(mem)), len(u)), u)
	return mem, sOK
}

func initEnvOptionsVtbl() {
	envOptionsOnce.Do(func() {
		getStr := func(this, out uintptr, pick func(*envOptions) string) uintptr {
			if out == 0 {
				return ePointer
			}
			envOptionsMu.Lock()
			o := envOptionsMap[this]
			var s string
			if o != nil {
				s = pick(o)
			}
			envOptionsMu.Unlock()
			mem, hr := coTaskMemWstr(s)
			*(*uintptr)(native(out)) = mem
			return hr
		}
		putStr := func(this, val uintptr, set func(*envOptions, string)) uintptr {
			s := wstr(val)
			envOptionsMu.Lock()
			if o := envOptionsMap[this]; o != nil {
				set(o, s)
			}
			envOptionsMu.Unlock()
			return sOK
		}
		envOptionsVtbl = [11]uintptr{
			// [0] QueryInterface
			syscall.NewCallback(func(this, riid, out uintptr) uintptr {
				if out == 0 {
					return ePointer
				}
				if riid == 0 {
					*(*uintptr)(native(out)) = 0
					return ePointer
				}
				iid := *(*GUID)(native(riid))
				if iid != iidIUnknown && iid != iidICoreWebView2EnvironmentOptions {
					*(*uintptr)(native(out)) = 0
					return eNoInterface
				}
				*(*uintptr)(native(out)) = this
				envOptionsRef(this, 1)
				return sOK
			}),
			// [1] AddRef
			syscall.NewCallback(func(this uintptr) uintptr { return uintptr(envOptionsRef(this, 1)) }),
			// [2] Release
			syscall.NewCallback(func(this uintptr) uintptr { return uintptr(envOptionsRef(this, -1)) }),
			// [3] get_AdditionalBrowserArguments
			syscall.NewCallback(func(this, out uintptr) uintptr {
				return getStr(this, out, func(o *envOptions) string { return o.args })
			}),
			// [4] put_AdditionalBrowserArguments
			syscall.NewCallback(func(this, val uintptr) uintptr {
				return putStr(this, val, func(o *envOptions, s string) { o.args = s })
			}),
			// [5] get_Language
			syscall.NewCallback(func(this, out uintptr) uintptr {
				return getStr(this, out, func(o *envOptions) string { return o.lang })
			}),
			// [6] put_Language
			syscall.NewCallback(func(this, val uintptr) uintptr {
				return putStr(this, val, func(o *envOptions, s string) { o.lang = s })
			}),
			// [7] get_TargetCompatibleBrowserVersion
			syscall.NewCallback(func(this, out uintptr) uintptr {
				return getStr(this, out, func(o *envOptions) string { return o.targetVersion })
			}),
			// [8] put_TargetCompatibleBrowserVersion
			syscall.NewCallback(func(this, val uintptr) uintptr {
				return putStr(this, val, func(o *envOptions, s string) { o.targetVersion = s })
			}),
			// [9] get_AllowSingleSignOnUsingOSPrimaryAccount
			syscall.NewCallback(func(this, out uintptr) uintptr {
				if out == 0 {
					return ePointer
				}
				envOptionsMu.Lock()
				o := envOptionsMap[this]
				var allow int32
				if o != nil && o.allowSSO {
					allow = 1
				}
				envOptionsMu.Unlock()
				*(*int32)(native(out)) = allow
				return sOK
			}),
			// [10] put_AllowSingleSignOnUsingOSPrimaryAccount
			syscall.NewCallback(func(this, val uintptr) uintptr {
				envOptionsMu.Lock()
				if o := envOptionsMap[this]; o != nil {
					o.allowSSO = val != 0
				}
				envOptionsMu.Unlock()
				return sOK
			}),
		}
	})
}

func envOptionsRef(this uintptr, delta int32) int32 {
	envOptionsMu.Lock()
	defer envOptionsMu.Unlock()
	o := envOptionsMap[this]
	if o == nil {
		return 0
	}
	o.refs += delta
	if o.refs <= 0 {
		delete(envOptionsMap, this)
		return 0
	}
	return o.refs
}

func newEnvOptions(args string) uintptr {
	initEnvOptionsVtbl()
	o := &envOptions{vtbl: &envOptionsVtbl, refs: 1, args: args, targetVersion: webView2TargetCompatibleVersion}
	p := uintptr(unsafe.Pointer(o))
	envOptionsMu.Lock()
	envOptionsMap[p] = o
	envOptionsMu.Unlock()
	return p
}

func withEnvOptions(args string, call func(opts uintptr) uintptr) uintptr {
	opts := newEnvOptions(args)
	defer release(opts)
	return call(opts)
}

// The WebView2 Runtime channels, most stable first.
var webView2Channels = []string{
	"{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}", // Stable (Evergreen)
	"{2CD8A007-E189-409D-A2C8-9AF4EF3C72AA}", // Beta
	"{0D50BFEC-CD6A-4F9A-964C-C7416E3ACB10}", // Dev
	"{65C35B14-6C1D-4122-AC46-7148CC9D6497}", // Canary
}

const (
	hkeyCurrentUser  = 0x80000001
	hkeyLocalMachine = 0x80000002
	keyQueryValue    = 0x0001
	keyWow6432Key    = 0x0200
)

// errNoWebView2 explains how to get the runtime.
var errNoWebView2 = errors.New("mygo: the Microsoft Edge WebView2 Runtime is not installed; get it from https://go.microsoft.com/fwlink/p/?LinkId=2124703")

// createEnvironment starts creating the WebView2 environment; done runs on
// the main thread with it, or with an error.
func createEnvironment(userData string, done func(env uintptr, err error)) error {
	return createEnvironmentWithArgs(userData, webView2HighPerfGPUArg, done)
}

func createEnvironmentWithArgs(userData, browserArgs string, done func(env uintptr, err error)) error {
	completed := func(hr, env uintptr) {
		if failed(hr) || env == 0 {
			done(0, hresultError("creating the WebView2 environment", hr))
			return
		}
		addRef(env)
		done(env, nil)
	}
	dataDir := u16(userData)

	// An official loader next to the executable wins.
	if exe, err := os.Executable(); err == nil {
		loader := filepath.Join(filepath.Dir(exe), "WebView2Loader.dll")
		if _, err := os.Stat(loader); err == nil {
			proc := syscall.NewLazyDLL(loader).NewProc("CreateCoreWebView2EnvironmentWithOptions")
			if proc.Find() == nil {
				hr := withEnvOptions(browserArgs, func(opts uintptr) uintptr {
					return withHandler(completed, func(h uintptr) uintptr {
						r, _, _ := proc.Call(0, uintptr(unsafe.Pointer(dataDir)), opts, h)
						return r
					})
				})
				if failed(hr) {
					return hresultError("CreateCoreWebView2EnvironmentWithOptions", hr)
				}
				return nil
			}
		}
	}

	// Otherwise the installed runtime's client library, as the loader
	// does: a fixed version runtime named by
	// WEBVIEW2_BROWSER_EXECUTABLE_FOLDER, else the Evergreen runtime.
	client, runtimeType := "", uintptr(0)
	if dir := os.Getenv("WEBVIEW2_BROWSER_EXECUTABLE_FOLDER"); dir != "" {
		client, runtimeType = clientDLL(dir), 1
	} else {
		client = installedClientDLL()
	}
	if client == "" {
		return errNoWebView2
	}
	dll := syscall.NewLazyDLL(client)
	proc := dll.NewProc("CreateWebViewEnvironmentWithOptionsInternal")
	if err := proc.Find(); err != nil {
		return fmt.Errorf("mygo: unsupported WebView2 Runtime at %s: %w", client, err)
	}
	hr := withEnvOptions(browserArgs, func(opts uintptr) uintptr {
		return withHandler(completed, func(h uintptr) uintptr {
			r, _, _ := proc.Call(1, runtimeType, uintptr(unsafe.Pointer(dataDir)), opts, h)
			return r
		})
	})
	if failed(hr) {
		return hresultError("creating the WebView2 environment", hr)
	}
	return nil
}

func clientDLL(runtimeDir string) string {
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	p := filepath.Join(runtimeDir, "EBWebView", arch, "EmbeddedBrowserWebView.dll")
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// installedClientDLL finds the newest installed runtime, per machine or
// per user, in the channel order.
func installedClientDLL() string {
	for _, channel := range webView2Channels {
		best, bestVersion := "", []int(nil)
		for _, root := range []uintptr{hkeyLocalMachine, hkeyCurrentUser} {
			dir := regString(root, `SOFTWARE\Microsoft\EdgeUpdate\ClientState\`+channel, "EBWebView")
			if dir == "" {
				continue
			}
			if p := clientDLL(dir); p != "" {
				if v := parseVersion(filepath.Base(dir)); best == "" || compareVersions(v, bestVersion) > 0 {
					best, bestVersion = p, v
				}
			}
		}
		if best != "" {
			return best
		}
	}
	return ""
}

func parseVersion(s string) []int {
	var v []int
	for _, part := range strings.Split(s, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		v = append(v, n)
	}
	return v
}

func compareVersions(a, b []int) int {
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// regString reads a string value from the 32-bit view of the registry,
// where EdgeUpdate records its clients.
func regString(root uintptr, path, name string) string {
	var key uintptr
	if r, _, _ := procRegOpenKeyExW.Call(root, uintptr(unsafe.Pointer(u16(path))), 0, keyQueryValue|keyWow6432Key, uintptr(unsafe.Pointer(&key))); r != 0 {
		return ""
	}
	defer procRegCloseKey.Call(key)
	var typ, size uint32
	if r, _, _ := procRegQueryValueExW.Call(key, uintptr(unsafe.Pointer(u16(name))), 0, uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size))); r != 0 || size == 0 {
		return ""
	}
	buf := make([]uint16, size/2+1)
	if r, _, _ := procRegQueryValueExW.Call(key, uintptr(unsafe.Pointer(u16(name))), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// regDWORD reads a DWORD value, reporting whether it exists.
func regDWORD(root uintptr, path, name string) (uint32, bool) {
	var key uintptr
	if r, _, _ := procRegOpenKeyExW.Call(root, uintptr(unsafe.Pointer(u16(path))), 0, keyQueryValue, uintptr(unsafe.Pointer(&key))); r != 0 {
		return 0, false
	}
	defer procRegCloseKey.Call(key)
	var typ, v uint32
	size := uint32(4)
	if r, _, _ := procRegQueryValueExW.Call(key, uintptr(unsafe.Pointer(u16(name))), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&size))); r != 0 {
		return 0, false
	}
	return v, true
}
