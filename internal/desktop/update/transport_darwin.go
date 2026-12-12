//go:build darwin

package update

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	cfStringEncodingUTF8 = 0x08000100
	cfNumberSInt64Type   = 4
	macPACTimeout        = 10 * time.Second
)

type cfStreamClientContext struct {
	version         int64
	info            uintptr
	retain          uintptr
	release         uintptr
	copyDescription uintptr
}

type macProxyEntry struct {
	proxyType string
	host      string
	port      int
	pacURL    uintptr // borrowed only while the owning CFArray is alive
	pacURLStr string
}

type macProxyAPI struct {
	// CoreFoundation functions
	cfRelease              func(uintptr)
	cfGetTypeID            func(uintptr) uintptr
	cfStringGetTypeID      func() uintptr
	cfNumberGetTypeID      func() uintptr
	cfDictionaryGetTypeID  func() uintptr
	cfArrayGetTypeID       func() uintptr
	cfURLGetTypeID         func() uintptr
	cfStringCreateWithByte func(alloc uintptr, bytes *byte, numBytes int, encoding uint32, isExternal uint8) uintptr
	cfStringGetLength      func(uintptr) int
	cfStringGetMaxSize     func(int, uint32) int
	cfStringGetCString     func(str uintptr, buf *byte, bufSize int, encoding uint32) uint8
	cfNumberGetValue       func(num uintptr, numType int, valuePtr unsafe.Pointer) uint8
	cfURLCreateWithString  func(alloc, urlStr, baseURL uintptr) uintptr
	cfURLGetString         func(uintptr) uintptr
	cfDictionaryGetValue   func(dict, key uintptr) uintptr
	cfArrayGetCount        func(uintptr) int
	cfArrayGetValueAtIndex func(arr uintptr, idx int) uintptr
	cfRunLoopGetCurrent    func() uintptr
	cfRunLoopAddSource     func(rl, src, mode uintptr)
	cfRunLoopRemoveSource  func(rl, src, mode uintptr)
	cfRunLoopRunInMode     func(mode uintptr, seconds float64, returnAfterSourceHandled uint8) int32
	cfRunLoopStop          func(uintptr)
	cfRunLoopSourceInval   func(uintptr)

	// CFNetwork functions
	copySystemProxySettings func() uintptr
	copyProxiesForURL       func(targetURL, settings uintptr) uintptr
	executePACURL           func(pacURL, targetURL, cb uintptr, clientCtx *cfStreamClientContext) uintptr

	// Exported CFStringRef constants
	kCFRunLoopDefaultMode     uintptr
	kCFProxyTypeKey           uintptr
	kCFProxyTypeNone          uintptr
	kCFProxyTypeHTTP          uintptr
	kCFProxyTypeHTTPS         uintptr
	kCFProxyTypeSOCKS         uintptr
	kCFProxyTypeAutoConfigURL uintptr
	kCFProxyHostNameKey       uintptr
	kCFProxyPortNumberKey     uintptr
	kCFProxyAutoConfigURLKey  uintptr

	// Cached type IDs
	stringTypeID uintptr
	numberTypeID uintptr
	dictTypeID   uintptr
	arrayTypeID  uintptr
	urlTypeID    uintptr
}

type macPACRequest struct {
	mu      sync.Mutex
	runLoop uintptr
	api     *macProxyAPI
	entries []macProxyEntry
	failed  bool
	done    bool
}

var (
	macPACRequests  sync.Map
	macNextPACToken atomic.Uintptr
	macPACCallback  = purego.NewCallback(func(client, proxyList, cfErr uintptr) uintptr {
		val, ok := macPACRequests.Load(client)
		if !ok {
			return 0
		}
		req := val.(*macPACRequest)
		req.mu.Lock()
		if !req.done {
			if cfErr != 0 {
				req.failed = true
			} else if proxyList != 0 {
				req.entries = req.api.parseProxyArray(proxyList)
			}
			req.done = true
		}
		rl := req.runLoop
		req.mu.Unlock()
		if rl != 0 {
			req.api.cfRunLoopStop(rl)
		}
		return 0
	})
)

var loadMacProxyAPI = sync.OnceValues(func() (_ *macProxyAPI, err error) {
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("update proxy: load CoreFoundation: %w", err)
	}
	cfn, err := purego.Dlopen("/System/Library/Frameworks/CFNetwork.framework/CFNetwork", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		_ = purego.Dlclose(cf)
		return nil, fmt.Errorf("update proxy: load CFNetwork: %w", err)
	}
	defer func() {
		if err != nil {
			_ = purego.Dlclose(cfn)
			_ = purego.Dlclose(cf)
		}
	}()

	a := &macProxyAPI{}
	for _, b := range []struct {
		lib  uintptr
		name string
		fn   any
	}{
		{cf, "CFRelease", &a.cfRelease},
		{cf, "CFGetTypeID", &a.cfGetTypeID},
		{cf, "CFStringGetTypeID", &a.cfStringGetTypeID},
		{cf, "CFNumberGetTypeID", &a.cfNumberGetTypeID},
		{cf, "CFDictionaryGetTypeID", &a.cfDictionaryGetTypeID},
		{cf, "CFArrayGetTypeID", &a.cfArrayGetTypeID},
		{cf, "CFURLGetTypeID", &a.cfURLGetTypeID},
		{cf, "CFStringCreateWithBytes", &a.cfStringCreateWithByte},
		{cf, "CFStringGetLength", &a.cfStringGetLength},
		{cf, "CFStringGetMaximumSizeForEncoding", &a.cfStringGetMaxSize},
		{cf, "CFStringGetCString", &a.cfStringGetCString},
		{cf, "CFNumberGetValue", &a.cfNumberGetValue},
		{cf, "CFURLCreateWithString", &a.cfURLCreateWithString},
		{cf, "CFURLGetString", &a.cfURLGetString},
		{cf, "CFDictionaryGetValue", &a.cfDictionaryGetValue},
		{cf, "CFArrayGetCount", &a.cfArrayGetCount},
		{cf, "CFArrayGetValueAtIndex", &a.cfArrayGetValueAtIndex},
		{cf, "CFRunLoopGetCurrent", &a.cfRunLoopGetCurrent},
		{cf, "CFRunLoopAddSource", &a.cfRunLoopAddSource},
		{cf, "CFRunLoopRemoveSource", &a.cfRunLoopRemoveSource},
		{cf, "CFRunLoopRunInMode", &a.cfRunLoopRunInMode},
		{cf, "CFRunLoopStop", &a.cfRunLoopStop},
		{cf, "CFRunLoopSourceInvalidate", &a.cfRunLoopSourceInval},
		{cfn, "CFNetworkCopySystemProxySettings", &a.copySystemProxySettings},
		{cfn, "CFNetworkCopyProxiesForURL", &a.copyProxiesForURL},
		{cfn, "CFNetworkExecuteProxyAutoConfigurationURL", &a.executePACURL},
	} {
		addr, symErr := purego.Dlsym(b.lib, b.name)
		if symErr != nil || addr == 0 {
			return nil, fmt.Errorf("update proxy: resolve %s: %w", b.name, symErr)
		}
		purego.RegisterFunc(b.fn, addr)
	}

	for _, c := range []struct {
		lib  uintptr
		name string
		dst  *uintptr
	}{
		{cf, "kCFRunLoopDefaultMode", &a.kCFRunLoopDefaultMode},
		{cfn, "kCFProxyTypeKey", &a.kCFProxyTypeKey},
		{cfn, "kCFProxyTypeNone", &a.kCFProxyTypeNone},
		{cfn, "kCFProxyTypeHTTP", &a.kCFProxyTypeHTTP},
		{cfn, "kCFProxyTypeHTTPS", &a.kCFProxyTypeHTTPS},
		{cfn, "kCFProxyTypeSOCKS", &a.kCFProxyTypeSOCKS},
		{cfn, "kCFProxyTypeAutoConfigurationURL", &a.kCFProxyTypeAutoConfigURL},
		{cfn, "kCFProxyHostNameKey", &a.kCFProxyHostNameKey},
		{cfn, "kCFProxyPortNumberKey", &a.kCFProxyPortNumberKey},
		{cfn, "kCFProxyAutoConfigurationURLKey", &a.kCFProxyAutoConfigURLKey},
	} {
		addr, symErr := purego.Dlsym(c.lib, c.name)
		if symErr != nil || addr == 0 {
			return nil, fmt.Errorf("update proxy: resolve %s: %w", c.name, symErr)
		}
		val := **(**uintptr)(unsafe.Pointer(&addr))
		if val == 0 {
			return nil, fmt.Errorf("update proxy: null constant %s", c.name)
		}
		*c.dst = val
	}

	a.stringTypeID = a.cfStringGetTypeID()
	a.numberTypeID = a.cfNumberGetTypeID()
	a.dictTypeID = a.cfDictionaryGetTypeID()
	a.arrayTypeID = a.cfArrayGetTypeID()
	a.urlTypeID = a.cfURLGetTypeID()
	return a, nil
})

var macSystemProxyResolver = defaultMacSystemProxy

func systemUpdateProxy(req *http.Request) (*url.URL, error) {
	return macSystemProxyResolver(req)
}

func defaultMacSystemProxy(req *http.Request) (*url.URL, error) {
	api, err := loadMacProxyAPI()
	if err != nil {
		return http.ProxyFromEnvironment(req)
	}
	return api.resolve(req.URL)
}

func (a *macProxyAPI) resolve(target *url.URL) (*url.URL, error) {
	settings := a.copySystemProxySettings()
	if settings == 0 {
		return nil, nil
	}
	defer a.cfRelease(settings)

	targetCFURL := a.createCFURL(target.String())
	if targetCFURL == 0 {
		return nil, nil
	}
	defer a.cfRelease(targetCFURL)

	proxies := a.copyProxiesForURL(targetCFURL, settings)
	if proxies == 0 {
		return nil, nil
	}
	defer a.cfRelease(proxies)

	entries := a.parseProxyArray(proxies)
	return a.selectProxy(target, targetCFURL, entries, true)
}

func (a *macProxyAPI) selectProxy(target *url.URL, targetCFURL uintptr, entries []macProxyEntry, allowPAC bool) (*url.URL, error) {
	for _, entry := range entries {
		switch entry.proxyType {
		case "none":
			return nil, nil
		case "http", "https", "socks":
			if entry.host == "" {
				continue
			}
			hostPort := entry.host
			if entry.port > 0 {
				hostPort = net.JoinHostPort(entry.host, strconv.Itoa(entry.port))
			}
			scheme := "http"
			if entry.proxyType == "socks" {
				scheme = "socks5"
			}
			return proxyAddress(target, scheme+"://"+hostPort, "")
		case "pac":
			if !allowPAC {
				continue
			}
			pacEntries, err := a.evalPAC(entry.pacURL, entry.pacURLStr, targetCFURL, macPACTimeout)
			if err != nil {
				return nil, err
			}
			return a.selectProxy(target, targetCFURL, pacEntries, false)
		}
	}
	return nil, nil
}

func (a *macProxyAPI) evalPAC(pacCFURL uintptr, pacURLStr string, targetCFURL uintptr, timeout time.Duration) ([]macProxyEntry, error) {
	ownedPACURL := uintptr(0)
	if pacCFURL == 0 && pacURLStr != "" {
		ownedPACURL = a.createCFURL(pacURLStr)
		pacCFURL = ownedPACURL
	}
	if ownedPACURL != 0 {
		defer a.cfRelease(ownedPACURL)
	}
	if pacCFURL == 0 {
		return nil, fmt.Errorf("resolve macOS PAC: missing PAC URL")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	rl := a.cfRunLoopGetCurrent()
	token := macNextPACToken.Add(1)
	pending := &macPACRequest{
		runLoop: rl,
		api:     a,
	}
	macPACRequests.Store(token, pending)

	clientCtx := cfStreamClientContext{
		version: 0,
		info:    token,
	}
	src := a.executePACURL(pacCFURL, targetCFURL, macPACCallback, &clientCtx)
	runtime.KeepAlive(&clientCtx)
	if src == 0 {
		macPACRequests.Delete(token)
		return nil, fmt.Errorf("resolve macOS PAC: CFNetworkExecuteProxyAutoConfigurationURL returned nil")
	}
	defer func() {
		a.cfRunLoopRemoveSource(rl, src, a.kCFRunLoopDefaultMode)
		a.cfRunLoopSourceInval(src)
		a.cfRelease(src)
		macPACRequests.Delete(token)
	}()

	a.cfRunLoopAddSource(rl, src, a.kCFRunLoopDefaultMode)
	deadline := time.Now().Add(timeout)
	for {
		pending.mu.Lock()
		done := pending.done
		failed := pending.failed
		entries := pending.entries
		pending.mu.Unlock()
		if done {
			if failed {
				return nil, fmt.Errorf("resolve macOS PAC: evaluation failed")
			}
			return entries, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("resolve macOS PAC: timed out after %s", timeout)
		}
		a.cfRunLoopRunInMode(a.kCFRunLoopDefaultMode, remaining.Seconds(), 1)
	}
}

func (a *macProxyAPI) createCFString(s string) uintptr {
	b := []byte(s)
	var ptr *byte
	if len(b) > 0 {
		ptr = &b[0]
	}
	ref := a.cfStringCreateWithByte(0, ptr, len(b), cfStringEncodingUTF8, 0)
	runtime.KeepAlive(b)
	return ref
}

func (a *macProxyAPI) createCFURL(raw string) uintptr {
	str := a.createCFString(raw)
	if str == 0 {
		return 0
	}
	defer a.cfRelease(str)
	return a.cfURLCreateWithString(0, str, 0)
}

func (a *macProxyAPI) goString(cfStr uintptr) string {
	if cfStr == 0 || a.cfGetTypeID(cfStr) != a.stringTypeID {
		return ""
	}
	length := a.cfStringGetLength(cfStr)
	if length <= 0 {
		return ""
	}
	maxSize := a.cfStringGetMaxSize(length, cfStringEncodingUTF8) + 1
	if maxSize <= 1 {
		return ""
	}
	buf := make([]byte, maxSize)
	if a.cfStringGetCString(cfStr, &buf[0], maxSize, cfStringEncodingUTF8) == 0 {
		return ""
	}
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

func (a *macProxyAPI) goInt(cfNum uintptr) int {
	if cfNum == 0 || a.cfGetTypeID(cfNum) != a.numberTypeID {
		return 0
	}
	var v int64
	if a.cfNumberGetValue(cfNum, cfNumberSInt64Type, unsafe.Pointer(&v)) == 0 {
		return 0
	}
	return int(v)
}

func (a *macProxyAPI) parseProxyArray(arr uintptr) []macProxyEntry {
	if arr == 0 || a.cfGetTypeID(arr) != a.arrayTypeID {
		return nil
	}
	count := a.cfArrayGetCount(arr)
	if count <= 0 {
		return nil
	}
	entries := make([]macProxyEntry, 0, count)
	for i := 0; i < count; i++ {
		dict := a.cfArrayGetValueAtIndex(arr, i)
		if dict == 0 || a.cfGetTypeID(dict) != a.dictTypeID {
			continue
		}
		pType := a.cfDictionaryGetValue(dict, a.kCFProxyTypeKey)
		if pType == 0 {
			continue
		}
		var entry macProxyEntry
		switch {
		case pType == a.kCFProxyTypeNone:
			entry.proxyType = "none"
		case pType == a.kCFProxyTypeHTTP:
			entry.proxyType = "http"
		case pType == a.kCFProxyTypeHTTPS:
			entry.proxyType = "https"
		case pType == a.kCFProxyTypeSOCKS:
			entry.proxyType = "socks"
		case pType == a.kCFProxyTypeAutoConfigURL:
			entry.proxyType = "pac"
		default:
			// Fallback to string comparison in case CFNetwork returned a non-interned CFString.
			switch strings.ToLower(a.goString(pType)) {
			case "kcfproxytypenone":
				entry.proxyType = "none"
			case "kcfproxytypehttp":
				entry.proxyType = "http"
			case "kcfproxytypehttps":
				entry.proxyType = "https"
			case "kcfproxytypesocks":
				entry.proxyType = "socks"
			case "kcfproxytypeautoconfigurationurl":
				entry.proxyType = "pac"
			default:
				continue
			}
		}
		if entry.proxyType == "pac" {
			pacVal := a.cfDictionaryGetValue(dict, a.kCFProxyAutoConfigURLKey)
			if pacVal != 0 {
				switch a.cfGetTypeID(pacVal) {
				case a.urlTypeID:
					entry.pacURL = pacVal
					entry.pacURLStr = a.goString(a.cfURLGetString(pacVal))
				case a.stringTypeID:
					entry.pacURLStr = a.goString(pacVal)
				}
			}
		} else if entry.proxyType != "none" {
			entry.host = a.goString(a.cfDictionaryGetValue(dict, a.kCFProxyHostNameKey))
			entry.port = a.goInt(a.cfDictionaryGetValue(dict, a.kCFProxyPortNumberKey))
		}
		entries = append(entries, entry)
	}
	return entries
}
