//go:build windows

// Package device creates Direct3D 11 devices: the device of package d3d11's
// renderer, and that of the Windows backend, which shows the controls of
// windows with a material through DirectComposition without the renderer.
// It depends on nothing of MyGo, so apps that draw no native UI link none
// of the renderer.
//
// On hybrid/dual-GPU Windows systems, passing a NULL adapter to
// D3D11CreateDevice lets the OS pick the default (typically integrated) GPU.
// Instead, New prefers IDXGIFactory6::EnumAdapterByGpuPreference with
// DXGI_GPU_PREFERENCE_HIGH_PERFORMANCE, falling back to
// IDXGIFactory1::EnumAdapters1 (skipping software adapters and preferring the
// largest DedicatedVideoMemory). This vendor-neutral DXGI path works across
// NVIDIA, AMD and Intel under pure Go (CGO_ENABLED=0), where Go's internal PE
// linker cannot emit NvOptimusEnablement / AmdPowerXpressRequestHighPerformance
// export directory symbols.
package device

import (
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	procD3D11CreateDevice  = syscall.NewLazyDLL(SystemDir() + `\d3d11.dll`).NewProc("D3D11CreateDevice")
	procCreateDXGIFactory1 = syscall.NewLazyDLL(SystemDir() + `\dxgi.dll`).NewProc("CreateDXGIFactory1")
)

// SelectionSource describes how the adapter backing a D3D11 device was chosen.
type SelectionSource string

const (
	SourceDXGIFactory6    SelectionSource = "dxgi-factory6-high-performance"
	SourceDXGIFactory1    SelectionSource = "dxgi-factory1-max-vram"
	SourceDefaultHardware SelectionSource = "d3d11-default-hardware"
	SourceWARP            SelectionSource = "d3d11-warp"
)

// AdapterInfo describes the DXGI adapter selected for a D3D11 device.
type AdapterInfo struct {
	Description           string
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uint64
	DedicatedSystemMemory uint64
	SharedSystemMemory    uint64
	LUIDLow               uint32
	LUIDHigh              int32
	Flags                 uint32
	Software              bool
	Source                SelectionSource
}

// String formats diagnostic details for logs and tests.
func (a AdapterInfo) String() string {
	name := a.Description
	if name == "" {
		name = "<unknown>"
	}
	return fmt.Sprintf("%s (vendor=0x%04x device=0x%04x luid=0x%08x:%08x vram=%d MiB shared=%d MiB flags=0x%x source=%s software=%v)",
		name, a.VendorID, a.DeviceID, uint32(a.LUIDHigh), a.LUIDLow,
		a.DedicatedVideoMemory>>20, a.SharedSystemMemory>>20, a.Flags, a.Source, a.Software)
}

type adapterIdentity struct {
	description string
	vendorID    uint32
	deviceID    uint32
	luidLow     uint32
	luidHigh    int32
	software    bool
	source      SelectionSource
}

func (a AdapterInfo) identity() adapterIdentity {
	return adapterIdentity{
		description: a.Description,
		vendorID:    a.VendorID,
		deviceID:    a.DeviceID,
		luidLow:     a.LUIDLow,
		luidHigh:    a.LUIDHigh,
		software:    a.Software,
		source:      a.Source,
	}
}

var (
	selectedMu      sync.Mutex
	hasLastSelected bool
	lastSelected    AdapterInfo
)

// LastSelected returns the AdapterInfo of the most recently created D3D11
// device in this process, if any.
func LastSelected() (AdapterInfo, bool) {
	selectedMu.Lock()
	defer selectedMu.Unlock()
	return lastSelected, hasLastSelected
}

func recordSelected(info AdapterInfo) {
	selectedMu.Lock()
	changed := !hasLastSelected || lastSelected.identity() != info.identity()
	lastSelected = info
	hasLastSelected = true
	selectedMu.Unlock()
	if changed {
		log.Printf("mygo: d3d11 adapter: %s", info)
	}
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// COM IIDs from Windows SDK dxgi.h / dxgi1_6.h.
var (
	iidIDXGIDevice   = guid{0x54ec77fa, 0x1377, 0x44e6, [8]byte{0x8c, 0x32, 0x88, 0xfd, 0x5f, 0x44, 0xc8, 0x4c}}
	iidIDXGIFactory1 = guid{0x770aae78, 0xf26f, 0x4dba, [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	iidIDXGIFactory6 = guid{0xc1b6694f, 0xff09, 0x44a9, [8]byte{0xb0, 0x3c, 0x77, 0x90, 0x0a, 0x0a, 0x1d, 0x17}}
	iidIDXGIAdapter1 = guid{0x29038f61, 0x3839, 0x4626, [8]byte{0x91, 0xfd, 0x08, 0x68, 0x79, 0x01, 0x1a, 0x05}}
)

// Vtable slots and ABI constants from Windows SDK dxgi.h, dxgi1_6.h, d3dcommon.h and d3d11.h.
const (
	comQueryInterface = 0
	comRelease        = 2

	dxgiDevGetAdapter                     = 7
	dxgiAdapterGetDesc1                   = 10
	dxgiFactoryEnumAdapters1              = 12
	dxgiFactoryEnumAdapterByGPUPreference = 29

	dxgiGPUPreferenceHighPerformance = 2
	dxgiAdapterFlagSoftware          = 2
	dxgiErrorNotFound                = 0x887A0002

	d3dDriverTypeUnknown  = 0
	d3dDriverTypeHardware = 1
	d3dDriverTypeWARP     = 5

	d3d11CreateDeviceBGRASupport = 0x20
	d3d11SDKVersion              = 7
)

type luid struct {
	LowPart  uint32
	HighPart int32
}

// dxgiAdapterDesc1 matches DXGI_ADAPTER_DESC1 from Windows SDK dxgi.h.
type dxgiAdapterDesc1 struct {
	Description           [128]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLuid           luid
	Flags                 uint32
}

func adapterInfoFromDesc1(d dxgiAdapterDesc1, source SelectionSource) AdapterInfo {
	return AdapterInfo{
		Description:           strings.TrimSpace(syscall.UTF16ToString(d.Description[:])),
		VendorID:              d.VendorID,
		DeviceID:              d.DeviceID,
		SubSysID:              d.SubSysID,
		Revision:              d.Revision,
		DedicatedVideoMemory:  uint64(d.DedicatedVideoMemory),
		DedicatedSystemMemory: uint64(d.DedicatedSystemMemory),
		SharedSystemMemory:    uint64(d.SharedSystemMemory),
		LUIDLow:               d.AdapterLuid.LowPart,
		LUIDHigh:              d.AdapterLuid.HighPart,
		Flags:                 d.Flags,
		Software:              d.Flags&dxgiAdapterFlagSoftware != 0,
		Source:                source,
	}
}

func comPtr(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }

func comMethod(obj uintptr, slot int) uintptr {
	vtbl := *(*uintptr)(comPtr(obj))
	return *(*uintptr)(unsafe.Add(comPtr(vtbl), slot*int(unsafe.Sizeof(uintptr(0)))))
}

//go:uintptrescapes
func comCall0(obj uintptr, slot int) uintptr {
	r, _, _ := syscall.SyscallN(comMethod(obj, slot), obj)
	return r
}

//go:uintptrescapes
func comCall1(obj uintptr, slot int, a1 uintptr) uintptr {
	r, _, _ := syscall.SyscallN(comMethod(obj, slot), obj, a1)
	return r
}

//go:uintptrescapes
func comCall2(obj uintptr, slot int, a1, a2 uintptr) uintptr {
	r, _, _ := syscall.SyscallN(comMethod(obj, slot), obj, a1, a2)
	return r
}

//go:uintptrescapes
func comCall4(obj uintptr, slot int, a1, a2, a3, a4 uintptr) uintptr {
	r, _, _ := syscall.SyscallN(comMethod(obj, slot), obj, a1, a2, a3, a4)
	return r
}

func comReleaseObj(obj uintptr) {
	if obj != 0 {
		comCall0(obj, comRelease)
	}
}

func hresultFailed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

// SystemDir returns the system directory, which system DLLs load from,
// never from the application directory or the search path.
func SystemDir() string {
	buf := make([]uint16, 260)
	n, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) > len(buf) {
		return `C:\Windows\System32`
	}
	return syscall.UTF16ToString(buf[:n])
}

// New creates a Direct3D 11 device and its immediate context, preferring the
// high-performance hardware GPU via DXGI or, when none can be used, Windows'
// software rasterizer (WARP), which software reports. The caller releases the
// device and the context.
func New() (device, context uintptr, software bool, err error) {
	device, context, info, err := NewWithInfo()
	if err != nil {
		return 0, 0, false, err
	}
	return device, context, info.Software, nil
}

// NewWithInfo creates a Direct3D 11 device and immediate context, returning
// diagnostic details about the selected DXGI adapter. The caller releases the
// device and the context.
func NewWithInfo() (device, context uintptr, info AdapterInfo, err error) {
	if err := procD3D11CreateDevice.Find(); err != nil {
		return 0, 0, AdapterInfo{}, err
	}
	device, context, info, err = createWithBackend(realDeviceBackend())
	if err != nil {
		return 0, 0, AdapterInfo{}, err
	}
	recordSelected(info)
	return device, context, info, nil
}

// DescribeDevice queries DXGI for the adapter backing an existing ID3D11Device.
func DescribeDevice(dev uintptr) (AdapterInfo, bool) {
	if dev == 0 {
		return AdapterInfo{}, false
	}
	var dxgiDev uintptr
	if hresultFailed(comCall2(dev, comQueryInterface, uintptr(unsafe.Pointer(&iidIDXGIDevice)), uintptr(unsafe.Pointer(&dxgiDev)))) || dxgiDev == 0 {
		return AdapterInfo{}, false
	}
	defer comReleaseObj(dxgiDev)

	var adapter uintptr
	if hresultFailed(comCall1(dxgiDev, dxgiDevGetAdapter, uintptr(unsafe.Pointer(&adapter)))) || adapter == 0 {
		return AdapterInfo{}, false
	}
	defer comReleaseObj(adapter)

	var adapter1 uintptr
	if hresultFailed(comCall2(adapter, comQueryInterface, uintptr(unsafe.Pointer(&iidIDXGIAdapter1)), uintptr(unsafe.Pointer(&adapter1)))) || adapter1 == 0 {
		return AdapterInfo{}, false
	}
	defer comReleaseObj(adapter1)

	var desc dxgiAdapterDesc1
	if hresultFailed(comCall1(adapter1, dxgiAdapterGetDesc1, uintptr(unsafe.Pointer(&desc)))) {
		return AdapterInfo{}, false
	}
	return adapterInfoFromDesc1(desc, ""), true
}

type adapterCandidate struct {
	ptr  uintptr
	info AdapterInfo
}

type dxgiOps struct {
	createFactory1 func() (uintptr, uintptr)
	queryFactory6  func(factory1 uintptr) (uintptr, uintptr)
	enumByPref     func(factory6 uintptr, index uint32) (uintptr, uintptr)
	enumAdapters1  func(factory1 uintptr, index uint32) (uintptr, uintptr)
	getDesc1       func(adapter uintptr) (dxgiAdapterDesc1, uintptr)
	release        func(obj uintptr)
}

type deviceBackend struct {
	enumerate    func() (raw []adapterCandidate, source SelectionSource, available bool)
	createDevice func(adapter uintptr, driverType uintptr) (dev, ctx, hr uintptr)
	releaseCOM   func(obj uintptr)
	describeDev  func(dev uintptr) (AdapterInfo, bool)
}

func realDeviceBackend() deviceBackend {
	return deviceBackend{
		enumerate: func() ([]adapterCandidate, SelectionSource, bool) {
			return enumerateDXGIWith(realDXGIOps())
		},
		createDevice: realD3D11CreateDevice,
		releaseCOM:   comReleaseObj,
		describeDev:  DescribeDevice,
	}
}

func realDXGIOps() dxgiOps {
	return dxgiOps{
		createFactory1: func() (uintptr, uintptr) {
			if err := procCreateDXGIFactory1.Find(); err != nil {
				return 0, 0x80004005 // E_FAIL
			}
			var factory1 uintptr
			hr, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory1)))
			return factory1, hr
		},
		queryFactory6: func(factory1 uintptr) (uintptr, uintptr) {
			var factory6 uintptr
			hr := comCall2(factory1, comQueryInterface, uintptr(unsafe.Pointer(&iidIDXGIFactory6)), uintptr(unsafe.Pointer(&factory6)))
			return factory6, hr
		},
		enumByPref: func(factory6 uintptr, index uint32) (uintptr, uintptr) {
			var adapter uintptr
			hr := comCall4(factory6, dxgiFactoryEnumAdapterByGPUPreference, uintptr(index), dxgiGPUPreferenceHighPerformance, uintptr(unsafe.Pointer(&iidIDXGIAdapter1)), uintptr(unsafe.Pointer(&adapter)))
			return adapter, hr
		},
		enumAdapters1: func(factory1 uintptr, index uint32) (uintptr, uintptr) {
			var adapter uintptr
			hr := comCall2(factory1, dxgiFactoryEnumAdapters1, uintptr(index), uintptr(unsafe.Pointer(&adapter)))
			return adapter, hr
		},
		getDesc1: func(adapter uintptr) (dxgiAdapterDesc1, uintptr) {
			var desc dxgiAdapterDesc1
			hr := comCall1(adapter, dxgiAdapterGetDesc1, uintptr(unsafe.Pointer(&desc)))
			return desc, hr
		},
		release: comReleaseObj,
	}
}

func realD3D11CreateDevice(adapter uintptr, driverType uintptr) (dev, ctx, hr uintptr) {
	levels := [3]uint32{0xb000, 0xa100, 0xa000} // 11_0, 10_1, 10_0
	var level uint32
	hr, _, _ = procD3D11CreateDevice.Call(adapter, driverType, 0, d3d11CreateDeviceBGRASupport,
		uintptr(unsafe.Pointer(&levels[0])), uintptr(len(levels)), d3d11SDKVersion,
		uintptr(unsafe.Pointer(&dev)), uintptr(unsafe.Pointer(&level)), uintptr(unsafe.Pointer(&ctx)))
	return dev, ctx, hr
}

func releaseCandidates(release func(uintptr), list []adapterCandidate) {
	for _, c := range list {
		if c.ptr != 0 {
			release(c.ptr)
		}
	}
}

// enumerateDXGIWith enumerates DXGI adapters, preferring IDXGIFactory6's
// high-performance order and falling back to IDXGIFactory1::EnumAdapters1.
// All returned adapter pointers are owned by the caller and must be released.
func enumerateDXGIWith(ops dxgiOps) ([]adapterCandidate, SelectionSource, bool) {
	factory1, hr := ops.createFactory1()
	if hresultFailed(hr) || factory1 == 0 {
		if factory1 != 0 {
			ops.release(factory1)
		}
		return nil, "", false
	}
	defer ops.release(factory1)

	collect := func(source SelectionSource, next func(uint32) (uintptr, uintptr)) ([]adapterCandidate, bool) {
		var out []adapterCandidate
		for idx := uint32(0); ; idx++ {
			adapter, hr := next(idx)
			if uint32(hr) == dxgiErrorNotFound {
				return out, true
			}
			if hresultFailed(hr) || adapter == 0 {
				if adapter != 0 {
					ops.release(adapter)
				}
				if idx == 0 {
					releaseCandidates(ops.release, out)
					return nil, false
				}
				return out, true
			}
			desc, dhr := ops.getDesc1(adapter)
			if hresultFailed(dhr) {
				ops.release(adapter)
				continue
			}
			out = append(out, adapterCandidate{
				ptr:  adapter,
				info: adapterInfoFromDesc1(desc, source),
			})
		}
	}

	if factory6, qhr := ops.queryFactory6(factory1); !hresultFailed(qhr) && factory6 != 0 {
		raw, ok := collect(SourceDXGIFactory6, func(idx uint32) (uintptr, uintptr) {
			return ops.enumByPref(factory6, idx)
		})
		ops.release(factory6)
		if ok && len(raw) > 0 {
			return raw, SourceDXGIFactory6, true
		}
		releaseCandidates(ops.release, raw)
	} else if factory6 != 0 {
		ops.release(factory6)
	}

	raw, ok := collect(SourceDXGIFactory1, func(idx uint32) (uintptr, uintptr) {
		return ops.enumAdapters1(factory1, idx)
	})
	if ok && len(raw) > 0 {
		return raw, SourceDXGIFactory1, true
	}
	releaseCandidates(ops.release, raw)
	return nil, "", false
}

// filterHardwareCandidates removes software adapters while preserving input order.
func filterHardwareCandidates(all []adapterCandidate) []adapterCandidate {
	out := make([]adapterCandidate, 0, len(all))
	for _, c := range all {
		if c.ptr == 0 || c.info.Flags&dxgiAdapterFlagSoftware != 0 {
			continue
		}
		out = append(out, c)
	}
	return out
}

// rankLegacyHardwareCandidates filters out software adapters and orders hardware
// adapters by DedicatedVideoMemory descending (tie-breaking by
// DedicatedSystemMemory descending, then original enumeration order).
func rankLegacyHardwareCandidates(all []adapterCandidate) []adapterCandidate {
	hw := filterHardwareCandidates(all)
	slices.SortStableFunc(hw, func(a, b adapterCandidate) int {
		if a.info.DedicatedVideoMemory != b.info.DedicatedVideoMemory {
			if a.info.DedicatedVideoMemory > b.info.DedicatedVideoMemory {
				return -1
			}
			return 1
		}
		if a.info.DedicatedSystemMemory != b.info.DedicatedSystemMemory {
			if a.info.DedicatedSystemMemory > b.info.DedicatedSystemMemory {
				return -1
			}
			return 1
		}
		return 0
	})
	return hw
}

func createWithBackend(b deviceBackend) (dev, ctx uintptr, info AdapterInfo, err error) {
	tryCreate := func(adapter, driverType uintptr) (uintptr, uintptr, uintptr, bool) {
		d, c, hr := b.createDevice(adapter, driverType)
		if !hresultFailed(hr) && d != 0 && c != 0 {
			return d, c, hr, true
		}
		if d != 0 {
			b.releaseCOM(d)
		}
		if c != 0 {
			b.releaseCOM(c)
		}
		return 0, 0, hr, false
	}

	var lastHR uintptr

	raw, source, dxgiAvailable := b.enumerate()
	defer releaseCandidates(b.releaseCOM, raw)

	if dxgiAvailable {
		var ranked []adapterCandidate
		if source == SourceDXGIFactory1 {
			ranked = rankLegacyHardwareCandidates(raw)
		} else {
			ranked = filterHardwareCandidates(raw)
		}
		for _, cand := range ranked {
			// D3D11 contract: non-NULL pAdapter requires D3D_DRIVER_TYPE_UNKNOWN.
			d, c, hr, ok := tryCreate(cand.ptr, d3dDriverTypeUnknown)
			lastHR = hr
			if ok {
				selected := cand.info
				selected.Software = false
				selected.Source = source
				return d, c, selected, nil
			}
		}
	} else {
		// Fall back to default hardware creation only when DXGI enumeration is unavailable.
		if d, c, hr, ok := tryCreate(0, d3dDriverTypeHardware); ok {
			var selected AdapterInfo
			if b.describeDev != nil {
				selected, _ = b.describeDev(d)
			}
			selected.Software = false
			selected.Source = SourceDefaultHardware
			return d, c, selected, nil
		} else {
			lastHR = hr
		}
	}

	if d, c, hr, ok := tryCreate(0, d3dDriverTypeWARP); ok {
		var selected AdapterInfo
		if b.describeDev != nil {
			selected, _ = b.describeDev(d)
		}
		selected.Software = true
		selected.Source = SourceWARP
		return d, c, selected, nil
	} else {
		lastHR = hr
	}

	return 0, 0, AdapterInfo{}, fmt.Errorf("d3d11: cannot create a device: %#x", uint32(lastHR))
}
