//go:build linux

package update

import (
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

type gioProxyAPI struct {
	getDefault func() uintptr
	lookup     func(resolver uintptr, uri *byte, cancellable uintptr, gerr *uintptr) uintptr
	strfreev   func(uintptr)
	errorFree  func(uintptr)
}

type gioError struct {
	domain  uint32
	code    int32
	message uintptr
}

var loadGIOProxyAPI = sync.OnceValues(func() (_ *gioProxyAPI, err error) {
	gio, err := purego.Dlopen("libgio-2.0.so.0", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("update proxy: load libgio-2.0.so.0: %w", err)
	}
	var glib uintptr
	defer func() {
		if err != nil {
			if glib != 0 {
				_ = purego.Dlclose(glib)
			}
			_ = purego.Dlclose(gio)
		}
	}()

	a := &gioProxyAPI{}
	for _, b := range []struct {
		name string
		fn   any
	}{
		{"g_proxy_resolver_get_default", &a.getDefault},
		{"g_proxy_resolver_lookup", &a.lookup},
	} {
		addr, symErr := purego.Dlsym(gio, b.name)
		if symErr != nil || addr == 0 {
			return nil, fmt.Errorf("update proxy: resolve %s: %w", b.name, symErr)
		}
		purego.RegisterFunc(b.fn, addr)
	}

	// g_strfreev and g_error_free live in libglib-2.0.so.0, usually reachable
	// through libgio's DT_NEEDED graph; fall back to opening libglib explicitly.
	resolveGLib := func(name string, fn any) error {
		if addr, symErr := purego.Dlsym(gio, name); symErr == nil && addr != 0 {
			purego.RegisterFunc(fn, addr)
			return nil
		}
		if glib == 0 {
			h, openErr := purego.Dlopen("libglib-2.0.so.0", purego.RTLD_NOW|purego.RTLD_LOCAL)
			if openErr != nil {
				return fmt.Errorf("update proxy: load libglib-2.0.so.0: %w", openErr)
			}
			glib = h
		}
		addr, symErr := purego.Dlsym(glib, name)
		if symErr != nil || addr == 0 {
			return fmt.Errorf("update proxy: resolve %s: %w", name, symErr)
		}
		purego.RegisterFunc(fn, addr)
		return nil
	}
	if err = resolveGLib("g_strfreev", &a.strfreev); err != nil {
		return nil, err
	}
	if err = resolveGLib("g_error_free", &a.errorFree); err != nil {
		return nil, err
	}
	return a, nil
})

var linuxGIOProxyLookup = defaultLinuxGIOProxyLookup

func systemUpdateProxy(req *http.Request) (*url.URL, error) {
	uris, ok, err := linuxGIOProxyLookup(req.URL.String())
	if !ok {
		return http.ProxyFromEnvironment(req)
	}
	if err != nil {
		return nil, err
	}
	return selectLinuxProxyURI(req.URL, uris)
}

func defaultLinuxGIOProxyLookup(targetURL string) ([]string, bool, error) {
	api, err := loadGIOProxyAPI()
	if err != nil {
		return nil, false, nil
	}
	// g_proxy_resolver_get_default returns a GIO-owned singleton (transfer none).
	resolver := api.getDefault()
	if resolver == 0 {
		return nil, false, nil
	}
	uriBytes := append([]byte(targetURL), 0)
	var gerr uintptr
	urisPtr := api.lookup(resolver, &uriBytes[0], 0, &gerr)
	runtime.KeepAlive(uriBytes)
	if gerr != 0 {
		msg := gioErrorMessage(gerr)
		api.errorFree(gerr)
		if urisPtr != 0 {
			api.strfreev(urisPtr)
		}
		return nil, true, fmt.Errorf("resolve Linux system proxy: %s", msg)
	}
	if urisPtr == 0 {
		return nil, true, nil
	}
	defer api.strfreev(urisPtr)
	return copyCStringArray(urisPtr), true, nil
}

func selectLinuxProxyURI(target *url.URL, uris []string) (*url.URL, error) {
	for _, raw := range uris {
		entry := strings.TrimSpace(raw)
		if entry == "" || strings.EqualFold(entry, "direct://") || strings.EqualFold(entry, "direct") {
			return nil, nil
		}
		if strings.HasPrefix(strings.ToLower(entry), "socks://") {
			entry = "socks5://" + entry[len("socks://"):]
		}
		return proxyAddress(target, entry, "")
	}
	return nil, nil
}

func gioErrorMessage(ptr uintptr) string {
	if ptr == 0 {
		return "unknown GIO error"
	}
	ge := (*gioError)(*(*unsafe.Pointer)(unsafe.Pointer(&ptr)))
	if ge.message == 0 {
		return fmt.Sprintf("GIO error domain=%d code=%d", ge.domain, ge.code)
	}
	return copyCString(ge.message)
}

func copyCStringArray(arr uintptr) []string {
	if arr == 0 {
		return nil
	}
	base := *(*unsafe.Pointer)(unsafe.Pointer(&arr))
	ptrSize := unsafe.Sizeof(uintptr(0))
	var out []string
	for i := uintptr(0); ; i++ {
		elem := *(*uintptr)(unsafe.Add(base, i*ptrSize))
		if elem == 0 {
			break
		}
		out = append(out, copyCString(elem))
	}
	return out
}

func copyCString(p uintptr) string {
	if p == 0 {
		return ""
	}
	base := *(*unsafe.Pointer)(unsafe.Pointer(&p))
	n := 0
	for *(*byte)(unsafe.Add(base, n)) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(base), n))
}
