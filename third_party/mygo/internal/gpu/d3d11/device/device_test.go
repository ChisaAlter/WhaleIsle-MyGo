//go:build windows

package device

import (
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// call calls method i of the COM interface obj.
func call(obj uintptr, i int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&obj)))
	fn := *(*uintptr)(unsafe.Add(*(*unsafe.Pointer)(unsafe.Pointer(&vtbl)), i*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func makeDesc1(name string, vendor, device uint32, vram, sysMem, shared uintptr, luidHigh int32, luidLow, flags uint32) dxgiAdapterDesc1 {
	var d dxgiAdapterDesc1
	u, _ := syscall.UTF16FromString(name)
	copy(d.Description[:], u)
	d.VendorID = vendor
	d.DeviceID = device
	d.DedicatedVideoMemory = vram
	d.DedicatedSystemMemory = sysMem
	d.SharedSystemMemory = shared
	d.AdapterLuid = luid{LowPart: luidLow, HighPart: luidHigh}
	d.Flags = flags
	return d
}

// TestDXGIAdapterDesc1Layout verifies dxgiAdapterDesc1 matches Windows SDK
// DXGI_ADAPTER_DESC1 offsets and size on both 64-bit and 32-bit targets.
func TestDXGIAdapterDesc1Layout(t *testing.T) {
	var d dxgiAdapterDesc1
	ptrSize := unsafe.Sizeof(uintptr(0))
	if got := unsafe.Offsetof(d.VendorID); got != 256 {
		t.Fatalf("VendorID offset = %d; want 256", got)
	}
	if got := unsafe.Offsetof(d.DedicatedVideoMemory); got != 272 {
		t.Fatalf("DedicatedVideoMemory offset = %d; want 272", got)
	}
	wantLUID := 272 + 3*ptrSize
	if got := unsafe.Offsetof(d.AdapterLuid); got != wantLUID {
		t.Fatalf("AdapterLuid offset = %d; want %d", got, wantLUID)
	}
	wantFlags := wantLUID + 8
	if got := unsafe.Offsetof(d.Flags); got != wantFlags {
		t.Fatalf("Flags offset = %d; want %d", got, wantFlags)
	}
	wantSize := uintptr(312)
	if ptrSize == 4 {
		wantSize = 296
	}
	if got := unsafe.Sizeof(d); got != wantSize {
		t.Fatalf("sizeof(dxgiAdapterDesc1) = %d; want %d", got, wantSize)
	}

	raw := makeDesc1("  NVIDIA GeForce RTX 5070 Ti Laptop GPU  ", 0x10de, 0x2c00, 12<<30, 0, 16<<30, 0x1, 0xabcd, 0)
	info := adapterInfoFromDesc1(raw, SourceDXGIFactory6)
	if info.Description != "NVIDIA GeForce RTX 5070 Ti Laptop GPU" || info.VendorID != 0x10de || info.DeviceID != 0x2c00 || info.DedicatedVideoMemory != 12<<30 || info.LUIDHigh != 1 || info.LUIDLow != 0xabcd || info.Software || info.Source != SourceDXGIFactory6 {
		t.Fatalf("unexpected decoded AdapterInfo: %+v", info)
	}
	if s := info.String(); !strings.Contains(s, "RTX 5070 Ti") || !strings.Contains(s, "luid=0x00000001:0000abcd") || !strings.Contains(s, "vram=12288 MiB") || !strings.Contains(s, string(SourceDXGIFactory6)) {
		t.Fatalf("unexpected AdapterInfo.String(): %s", s)
	}
}

func TestFilterHardwareCandidatesPreservesHighPerfOrderAndSkipsSoftware(t *testing.T) {
	all := []adapterCandidate{
		{ptr: 0x10, info: AdapterInfo{Description: "Microsoft Basic Render Driver", Flags: dxgiAdapterFlagSoftware}},
		{ptr: 0x20, info: AdapterInfo{Description: "NVIDIA RTX", DedicatedVideoMemory: 8 << 30}},
		{ptr: 0, info: AdapterInfo{Description: "Nil Adapter"}},
		{ptr: 0x30, info: AdapterInfo{Description: "Intel UHD", DedicatedVideoMemory: 128 << 20}},
		{ptr: 0x40, info: AdapterInfo{Description: "Remote SW", Flags: dxgiAdapterFlagSoftware | 1}},
	}
	got := filterHardwareCandidates(all)
	if len(got) != 2 || got[0].ptr != 0x20 || got[1].ptr != 0x30 {
		t.Fatalf("filterHardwareCandidates = %+v; want [0x20, 0x30]", got)
	}
}

func TestRankLegacyHardwareCandidatesPrefersMaxVRAMAndSkipsSoftware(t *testing.T) {
	all := []adapterCandidate{
		{ptr: 0x10, info: AdapterInfo{Description: "Intel UHD", DedicatedVideoMemory: 128 << 20}},
		{ptr: 0x20, info: AdapterInfo{Description: "Bogus Huge SW", DedicatedVideoMemory: 64 << 30, Flags: dxgiAdapterFlagSoftware}},
		{ptr: 0x30, info: AdapterInfo{Description: "AMD Radeon 4G", DedicatedVideoMemory: 4 << 30}},
		{ptr: 0x40, info: AdapterInfo{Description: "NVIDIA RTX 12G", DedicatedVideoMemory: 12 << 30}},
		{ptr: 0x50, info: AdapterInfo{Description: "Tie A", DedicatedVideoMemory: 4 << 30, DedicatedSystemMemory: 512 << 20}},
		{ptr: 0x60, info: AdapterInfo{Description: "Tie B", DedicatedVideoMemory: 4 << 30, DedicatedSystemMemory: 512 << 20}},
	}
	got := rankLegacyHardwareCandidates(all)
	wantPtrs := []uintptr{0x40, 0x50, 0x60, 0x30, 0x10}
	if len(got) != len(wantPtrs) {
		t.Fatalf("len = %d; want %d (%+v)", len(got), len(wantPtrs), got)
	}
	for i, want := range wantPtrs {
		if got[i].ptr != want {
			t.Fatalf("rank[%d] = %#x (%s); want %#x", i, got[i].ptr, got[i].info.Description, want)
		}
	}
}

func TestEnumerateDXGIWithFallbackAndReleases(t *testing.T) {
	const (
		hFactory1 = uintptr(0x1001)
		hFactory6 = uintptr(0x1006)
		hDGPU     = uintptr(0x2001)
		hIGPU     = uintptr(0x2002)
		hSW       = uintptr(0x2003)
		eNoIface  = uintptr(0x80004002)
		eNotImpl  = uintptr(0x80004001)
		eFail     = uintptr(0x80004005)
	)
	descs := map[uintptr]dxgiAdapterDesc1{
		hDGPU: makeDesc1("NVIDIA RTX", 0x10de, 0x2520, 6<<30, 0, 16<<30, 0, 1, 0),
		hIGPU: makeDesc1("Intel UHD", 0x8086, 0x9a49, 128<<20, 0, 16<<30, 0, 2, 0),
		hSW:   makeDesc1("Microsoft Basic Render Driver", 0x1414, 0x8c, 0, 0, 16<<30, 0, 3, dxgiAdapterFlagSoftware),
	}

	t.Run("factory6_high_performance", func(t *testing.T) {
		refs := map[uintptr]int{}
		ops := dxgiOps{
			createFactory1: func() (uintptr, uintptr) { refs[hFactory1]++; return hFactory1, 0 },
			queryFactory6:  func(uintptr) (uintptr, uintptr) { refs[hFactory6]++; return hFactory6, 0 },
			enumByPref: func(_ uintptr, idx uint32) (uintptr, uintptr) {
				list := []uintptr{hDGPU, hIGPU, hSW}
				if int(idx) >= len(list) {
					return 0, dxgiErrorNotFound
				}
				refs[list[idx]]++
				return list[idx], 0
			},
			enumAdapters1: func(uintptr, uint32) (uintptr, uintptr) {
				t.Fatal("should not fall back to EnumAdapters1 when IDXGIFactory6 succeeds")
				return 0, dxgiErrorNotFound
			},
			getDesc1: func(a uintptr) (dxgiAdapterDesc1, uintptr) { return descs[a], 0 },
			release:  func(obj uintptr) { refs[obj]-- },
		}
		got, src, ok := enumerateDXGIWith(ops)
		if !ok || src != SourceDXGIFactory6 || len(got) != 3 {
			t.Fatalf("enumerateDXGIWith = (len=%d, src=%q, ok=%v); want (3, %q, true)", len(got), src, ok, SourceDXGIFactory6)
		}
		if refs[hFactory1] != 0 || refs[hFactory6] != 0 {
			t.Fatalf("factory leak: refs=%v", refs)
		}
		releaseCandidates(ops.release, got)
		for obj, count := range refs {
			if count != 0 {
				t.Fatalf("COM ref leak on %#x: count=%d", obj, count)
			}
		}
	})

	t.Run("factory6_qi_fails_falls_back_to_factory1", func(t *testing.T) {
		refs := map[uintptr]int{}
		ops := dxgiOps{
			createFactory1: func() (uintptr, uintptr) { refs[hFactory1]++; return hFactory1, 0 },
			queryFactory6:  func(uintptr) (uintptr, uintptr) { return 0, eNoIface },
			enumByPref:     func(uintptr, uint32) (uintptr, uintptr) { t.Fatal("unexpected enumByPref"); return 0, eFail },
			enumAdapters1: func(_ uintptr, idx uint32) (uintptr, uintptr) {
				list := []uintptr{hIGPU, hDGPU}
				if int(idx) >= len(list) {
					return 0, dxgiErrorNotFound
				}
				refs[list[idx]]++
				return list[idx], 0
			},
			getDesc1: func(a uintptr) (dxgiAdapterDesc1, uintptr) { return descs[a], 0 },
			release:  func(obj uintptr) { refs[obj]-- },
		}
		got, src, ok := enumerateDXGIWith(ops)
		if !ok || src != SourceDXGIFactory1 || len(got) != 2 {
			t.Fatalf("enumerateDXGIWith = (len=%d, src=%q, ok=%v); want (2, %q, true)", len(got), src, ok, SourceDXGIFactory1)
		}
		releaseCandidates(ops.release, got)
		for obj, count := range refs {
			if count != 0 {
				t.Fatalf("COM ref leak on %#x: count=%d", obj, count)
			}
		}
	})

	t.Run("factory6_enum_error_falls_back_to_factory1", func(t *testing.T) {
		refs := map[uintptr]int{}
		ops := dxgiOps{
			createFactory1: func() (uintptr, uintptr) { refs[hFactory1]++; return hFactory1, 0 },
			queryFactory6:  func(uintptr) (uintptr, uintptr) { refs[hFactory6]++; return hFactory6, 0 },
			enumByPref:     func(uintptr, uint32) (uintptr, uintptr) { return 0, eNotImpl },
			enumAdapters1: func(_ uintptr, idx uint32) (uintptr, uintptr) {
				if idx == 0 {
					refs[hDGPU]++
					return hDGPU, 0
				}
				return 0, dxgiErrorNotFound
			},
			getDesc1: func(a uintptr) (dxgiAdapterDesc1, uintptr) { return descs[a], 0 },
			release:  func(obj uintptr) { refs[obj]-- },
		}
		got, src, ok := enumerateDXGIWith(ops)
		if !ok || src != SourceDXGIFactory1 || len(got) != 1 {
			t.Fatalf("enumerateDXGIWith = (len=%d, src=%q, ok=%v); want (1, %q, true)", len(got), src, ok, SourceDXGIFactory1)
		}
		releaseCandidates(ops.release, got)
		for obj, count := range refs {
			if count != 0 {
				t.Fatalf("COM ref leak on %#x: count=%d", obj, count)
			}
		}
	})

	t.Run("factory6_empty_falls_back_to_factory1", func(t *testing.T) {
		refs := map[uintptr]int{}
		ops := dxgiOps{
			createFactory1: func() (uintptr, uintptr) { refs[hFactory1]++; return hFactory1, 0 },
			queryFactory6:  func(uintptr) (uintptr, uintptr) { refs[hFactory6]++; return hFactory6, 0 },
			enumByPref:     func(uintptr, uint32) (uintptr, uintptr) { return 0, dxgiErrorNotFound },
			enumAdapters1: func(_ uintptr, idx uint32) (uintptr, uintptr) {
				if idx == 0 {
					refs[hDGPU]++
					return hDGPU, 0
				}
				return 0, dxgiErrorNotFound
			},
			getDesc1: func(a uintptr) (dxgiAdapterDesc1, uintptr) { return descs[a], 0 },
			release:  func(obj uintptr) { refs[obj]-- },
		}
		got, src, ok := enumerateDXGIWith(ops)
		if !ok || src != SourceDXGIFactory1 || len(got) != 1 || got[0].ptr != hDGPU {
			t.Fatalf("enumerateDXGIWith = (len=%d, src=%q, ok=%v); want (1, %q, true)", len(got), src, ok, SourceDXGIFactory1)
		}
		releaseCandidates(ops.release, got)
		for obj, count := range refs {
			if count != 0 {
				t.Fatalf("COM ref leak on %#x: count=%d", obj, count)
			}
		}
	})

	t.Run("get_desc1_error_releases_adapter", func(t *testing.T) {
		refs := map[uintptr]int{}
		ops := dxgiOps{
			createFactory1: func() (uintptr, uintptr) { refs[hFactory1]++; return hFactory1, 0 },
			queryFactory6:  func(uintptr) (uintptr, uintptr) { return 0, eNoIface },
			enumByPref:     func(uintptr, uint32) (uintptr, uintptr) { return 0, eFail },
			enumAdapters1: func(_ uintptr, idx uint32) (uintptr, uintptr) {
				list := []uintptr{hIGPU, hDGPU}
				if int(idx) >= len(list) {
					return 0, dxgiErrorNotFound
				}
				refs[list[idx]]++
				return list[idx], 0
			},
			getDesc1: func(a uintptr) (dxgiAdapterDesc1, uintptr) {
				if a == hIGPU {
					return dxgiAdapterDesc1{}, eFail
				}
				return descs[a], 0
			},
			release: func(obj uintptr) { refs[obj]-- },
		}
		got, src, ok := enumerateDXGIWith(ops)
		if !ok || src != SourceDXGIFactory1 || len(got) != 1 || got[0].ptr != hDGPU {
			t.Fatalf("unexpected enumerate result: len=%d src=%q ok=%v", len(got), src, ok)
		}
		if refs[hIGPU] != 0 {
			t.Fatalf("failed GetDesc1 adapter leaked: refs=%v", refs)
		}
		releaseCandidates(ops.release, got)
		for obj, count := range refs {
			if count != 0 {
				t.Fatalf("COM ref leak on %#x: count=%d", obj, count)
			}
		}
	})

	t.Run("create_factory1_fails_marks_unavailable", func(t *testing.T) {
		ops := dxgiOps{
			createFactory1: func() (uintptr, uintptr) { return 0, eFail },
			release:        func(uintptr) {},
		}
		got, src, ok := enumerateDXGIWith(ops)
		if ok || src != "" || len(got) != 0 {
			t.Fatalf("expected unavailable, got len=%d src=%q ok=%v", len(got), src, ok)
		}
	})
}

func TestCreateWithBackendContractAndFallbacks(t *testing.T) {
	const (
		hDGPU  = uintptr(0x3001)
		hIGPU  = uintptr(0x3002)
		hSW    = uintptr(0x3003)
		hDev   = uintptr(0x4001)
		hCtx   = uintptr(0x4002)
		eUnsup = uintptr(0x887A0004) // DXGI_ERROR_UNSUPPORTED
		eInv   = uintptr(0x80070057) // E_INVALIDARG
	)

	type createCall struct {
		adapter    uintptr
		driverType uintptr
	}

	assertDriverContract := func(t *testing.T, c createCall) {
		t.Helper()
		if c.adapter != 0 && c.driverType != d3dDriverTypeUnknown {
			t.Fatalf("D3D11 contract violation: non-NULL adapter %#x passed with driverType=%d (must be D3D_DRIVER_TYPE_UNKNOWN=0)", c.adapter, c.driverType)
		}
		if c.adapter == 0 && c.driverType == d3dDriverTypeUnknown {
			t.Fatalf("D3D11 contract violation: NULL adapter passed with D3D_DRIVER_TYPE_UNKNOWN")
		}
	}

	t.Run("factory6_selects_high_perf_unknown_driver_and_releases_all", func(t *testing.T) {
		refs := map[uintptr]int{hSW: 1, hDGPU: 1, hIGPU: 1}
		var calls []createCall
		dev, ctx, info, err := createWithBackend(deviceBackend{
			enumerate: func() ([]adapterCandidate, SelectionSource, bool) {
				return []adapterCandidate{
					{ptr: hSW, info: AdapterInfo{Description: "Microsoft Basic Render Driver", Flags: dxgiAdapterFlagSoftware, Source: SourceDXGIFactory6}},
					{ptr: hDGPU, info: AdapterInfo{Description: "NVIDIA RTX 5070 Ti", VendorID: 0x10de, DedicatedVideoMemory: 12 << 30, LUIDLow: 0xaa, Source: SourceDXGIFactory6}},
					{ptr: hIGPU, info: AdapterInfo{Description: "Intel UHD", VendorID: 0x8086, DedicatedVideoMemory: 128 << 20, LUIDLow: 0xbb, Source: SourceDXGIFactory6}},
				}, SourceDXGIFactory6, true
			},
			createDevice: func(adapter, driverType uintptr) (uintptr, uintptr, uintptr) {
				call := createCall{adapter, driverType}
				assertDriverContract(t, call)
				calls = append(calls, call)
				if adapter == hDGPU {
					return hDev, hCtx, 0
				}
				return 0, 0, eInv
			},
			releaseCOM: func(obj uintptr) { refs[obj]-- },
		})
		if err != nil {
			t.Fatal(err)
		}
		if dev != hDev || ctx != hCtx || info.Software || info.Description != "NVIDIA RTX 5070 Ti" || info.Source != SourceDXGIFactory6 {
			t.Fatalf("unexpected result: dev=%#x ctx=%#x info=%+v", dev, ctx, info)
		}
		if len(calls) != 1 || calls[0] != (createCall{hDGPU, d3dDriverTypeUnknown}) {
			t.Fatalf("createDevice calls = %+v; want single call on dGPU with UNKNOWN", calls)
		}
		for obj, count := range refs {
			if count != 0 {
				t.Fatalf("DXGI adapter %#x refcount=%d; want 0", obj, count)
			}
		}
	})

	t.Run("factory1_selects_max_vram_with_unknown_driver", func(t *testing.T) {
		refs := map[uintptr]int{hIGPU: 1, hSW: 1, hDGPU: 1}
		var calls []createCall
		_, _, info, err := createWithBackend(deviceBackend{
			enumerate: func() ([]adapterCandidate, SelectionSource, bool) {
				return []adapterCandidate{
					{ptr: hIGPU, info: AdapterInfo{Description: "Intel UHD", DedicatedVideoMemory: 128 << 20, Source: SourceDXGIFactory1}},
					{ptr: hSW, info: AdapterInfo{Description: "WARP", DedicatedVideoMemory: 32 << 30, Flags: dxgiAdapterFlagSoftware, Source: SourceDXGIFactory1}},
					{ptr: hDGPU, info: AdapterInfo{Description: "NVIDIA RTX 3060", DedicatedVideoMemory: 6 << 30, Source: SourceDXGIFactory1}},
				}, SourceDXGIFactory1, true
			},
			createDevice: func(adapter, driverType uintptr) (uintptr, uintptr, uintptr) {
				call := createCall{adapter, driverType}
				assertDriverContract(t, call)
				calls = append(calls, call)
				return hDev, hCtx, 0
			},
			releaseCOM: func(obj uintptr) { refs[obj]-- },
		})
		if err != nil {
			t.Fatal(err)
		}
		if info.Description != "NVIDIA RTX 3060" || info.Source != SourceDXGIFactory1 || info.Software {
			t.Fatalf("unexpected info: %+v", info)
		}
		if len(calls) != 1 || calls[0] != (createCall{hDGPU, d3dDriverTypeUnknown}) {
			t.Fatalf("createDevice calls = %+v; want dGPU first", calls)
		}
		for obj, count := range refs {
			if count != 0 {
				t.Fatalf("adapter %#x leaked: count=%d", obj, count)
			}
		}
	})

	t.Run("first_hardware_fails_falls_over_to_second_hardware", func(t *testing.T) {
		refs := map[uintptr]int{hDGPU: 1, hIGPU: 1}
		var calls []createCall
		_, _, info, err := createWithBackend(deviceBackend{
			enumerate: func() ([]adapterCandidate, SelectionSource, bool) {
				return []adapterCandidate{
					{ptr: hDGPU, info: AdapterInfo{Description: "Broken dGPU"}},
					{ptr: hIGPU, info: AdapterInfo{Description: "Working iGPU"}},
				}, SourceDXGIFactory6, true
			},
			createDevice: func(adapter, driverType uintptr) (uintptr, uintptr, uintptr) {
				call := createCall{adapter, driverType}
				assertDriverContract(t, call)
				calls = append(calls, call)
				if adapter == hDGPU {
					return 0, 0, eUnsup
				}
				return hDev, hCtx, 0
			},
			releaseCOM: func(obj uintptr) { refs[obj]-- },
		})
		if err != nil {
			t.Fatal(err)
		}
		if info.Description != "Working iGPU" || info.Software || info.Source != SourceDXGIFactory6 {
			t.Fatalf("unexpected info: %+v", info)
		}
		if len(calls) != 2 || calls[0].adapter != hDGPU || calls[1].adapter != hIGPU {
			t.Fatalf("unexpected call order: %+v", calls)
		}
		for obj, count := range refs {
			if count != 0 {
				t.Fatalf("adapter %#x leaked: count=%d", obj, count)
			}
		}
	})

	t.Run("all_dxgi_hardware_fail_skips_default_hardware_and_uses_warp", func(t *testing.T) {
		refs := map[uintptr]int{hDGPU: 1, hIGPU: 1}
		var calls []createCall
		_, _, info, err := createWithBackend(deviceBackend{
			enumerate: func() ([]adapterCandidate, SelectionSource, bool) {
				return []adapterCandidate{
					{ptr: hDGPU, info: AdapterInfo{Description: "dGPU"}},
					{ptr: hIGPU, info: AdapterInfo{Description: "iGPU"}},
				}, SourceDXGIFactory6, true
			},
			createDevice: func(adapter, driverType uintptr) (uintptr, uintptr, uintptr) {
				call := createCall{adapter, driverType}
				assertDriverContract(t, call)
				calls = append(calls, call)
				if driverType == d3dDriverTypeWARP {
					return hDev, hCtx, 0
				}
				return 0, 0, eUnsup
			},
			releaseCOM: func(obj uintptr) { refs[obj]-- },
			describeDev: func(dev uintptr) (AdapterInfo, bool) {
				return AdapterInfo{Description: "Microsoft Basic Render Driver", Flags: dxgiAdapterFlagSoftware}, true
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !info.Software || info.Source != SourceWARP || info.Description != "Microsoft Basic Render Driver" {
			t.Fatalf("unexpected WARP info: %+v", info)
		}
		want := []createCall{
			{hDGPU, d3dDriverTypeUnknown},
			{hIGPU, d3dDriverTypeUnknown},
			{0, d3dDriverTypeWARP},
		}
		if len(calls) != len(want) {
			t.Fatalf("calls = %+v; want %+v", calls, want)
		}
		for i := range want {
			if calls[i] != want[i] {
				t.Fatalf("calls[%d] = %+v; want %+v", i, calls[i], want[i])
			}
		}
		for obj, count := range refs {
			if count != 0 {
				t.Fatalf("adapter %#x leaked: count=%d", obj, count)
			}
		}
	})

	t.Run("dxgi_only_software_adapters_uses_warp", func(t *testing.T) {
		refs := map[uintptr]int{hSW: 1}
		var calls []createCall
		_, _, info, err := createWithBackend(deviceBackend{
			enumerate: func() ([]adapterCandidate, SelectionSource, bool) {
				return []adapterCandidate{
					{ptr: hSW, info: AdapterInfo{Description: "Microsoft Basic Render Driver", Flags: dxgiAdapterFlagSoftware}},
				}, SourceDXGIFactory6, true
			},
			createDevice: func(adapter, driverType uintptr) (uintptr, uintptr, uintptr) {
				call := createCall{adapter, driverType}
				assertDriverContract(t, call)
				calls = append(calls, call)
				if driverType == d3dDriverTypeWARP {
					return hDev, hCtx, 0
				}
				return 0, 0, eUnsup
			},
			releaseCOM: func(obj uintptr) { refs[obj]-- },
		})
		if err != nil {
			t.Fatal(err)
		}
		if !info.Software || info.Source != SourceWARP {
			t.Fatalf("unexpected info: %+v", info)
		}
		if len(calls) != 1 || calls[0] != (createCall{0, d3dDriverTypeWARP}) {
			t.Fatalf("calls = %+v; want single WARP call", calls)
		}
		if refs[hSW] != 0 {
			t.Fatalf("software adapter leaked: refs=%v", refs)
		}
	})

	t.Run("dxgi_unavailable_falls_back_to_default_hardware", func(t *testing.T) {
		var calls []createCall
		_, _, info, err := createWithBackend(deviceBackend{
			enumerate: func() ([]adapterCandidate, SelectionSource, bool) {
				return nil, "", false
			},
			createDevice: func(adapter, driverType uintptr) (uintptr, uintptr, uintptr) {
				call := createCall{adapter, driverType}
				assertDriverContract(t, call)
				calls = append(calls, call)
				if driverType == d3dDriverTypeHardware {
					return hDev, hCtx, 0
				}
				return 0, 0, eUnsup
			},
			releaseCOM: func(uintptr) {},
			describeDev: func(dev uintptr) (AdapterInfo, bool) {
				return AdapterInfo{Description: "Default Hardware GPU", VendorID: 0x10de}, true
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if info.Software || info.Source != SourceDefaultHardware || info.Description != "Default Hardware GPU" {
			t.Fatalf("unexpected fallback info: %+v", info)
		}
		if len(calls) != 1 || calls[0] != (createCall{0, d3dDriverTypeHardware}) {
			t.Fatalf("calls = %+v; want single default hardware call", calls)
		}
	})

	t.Run("dxgi_unavailable_and_default_hardware_fails_uses_warp", func(t *testing.T) {
		var calls []createCall
		_, _, info, err := createWithBackend(deviceBackend{
			enumerate: func() ([]adapterCandidate, SelectionSource, bool) {
				return nil, "", false
			},
			createDevice: func(adapter, driverType uintptr) (uintptr, uintptr, uintptr) {
				call := createCall{adapter, driverType}
				assertDriverContract(t, call)
				calls = append(calls, call)
				if driverType == d3dDriverTypeWARP {
					return hDev, hCtx, 0
				}
				return 0, 0, eUnsup
			},
			releaseCOM: func(uintptr) {},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !info.Software || info.Source != SourceWARP {
			t.Fatalf("unexpected info: %+v", info)
		}
		want := []createCall{{0, d3dDriverTypeHardware}, {0, d3dDriverTypeWARP}}
		if len(calls) != 2 || calls[0] != want[0] || calls[1] != want[1] {
			t.Fatalf("calls = %+v; want %+v", calls, want)
		}
	})

	t.Run("partial_return_released_and_all_fail_reports_hresult", func(t *testing.T) {
		const partialDev = uintptr(0x9001)
		released := map[uintptr]int{}
		_, _, _, err := createWithBackend(deviceBackend{
			enumerate: func() ([]adapterCandidate, SelectionSource, bool) { return nil, "", false },
			createDevice: func(adapter, driverType uintptr) (uintptr, uintptr, uintptr) {
				if driverType == d3dDriverTypeHardware {
					return partialDev, 0, 0 // malformed partial success (missing ctx)
				}
				return 0, 0, eUnsup
			},
			releaseCOM: func(obj uintptr) { released[obj]++ },
		})
		if err == nil || !strings.Contains(err.Error(), "0x887a0004") {
			t.Fatalf("err = %v; want error containing 0x887a0004", err)
		}
		if released[partialDev] != 1 {
			t.Fatalf("partial device was not released: %v", released)
		}
	})
}

// TestNew checks that New gives a device and a context, and that the device
// is a DXGI device, which DirectComposition needs.
func TestNew(t *testing.T) {
	dev, ctx, software, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer call(dev, 2)
	defer call(ctx, 2)
	if dev == 0 || ctx == 0 {
		t.Fatalf("device %#x, context %#x", dev, ctx)
	}
	var dxgi uintptr
	if hr := call(dev, 0, uintptr(unsafe.Pointer(&iidIDXGIDevice)), uintptr(unsafe.Pointer(&dxgi))); int32(uint32(hr)) < 0 {
		t.Fatalf("the device is no DXGI device: %#x", uint32(hr))
	}
	call(dxgi, 2)
	t.Logf("software (WARP): %v", software)
}

// TestNewWithInfoLiveMachine exercises real Windows DXGI enumeration and
// D3D11 device creation on the host machine and logs selected adapter details.
func TestNewWithInfoLiveMachine(t *testing.T) {
	raw, src, avail := enumerateDXGIWith(realDXGIOps())
	defer releaseCandidates(comReleaseObj, raw)
	t.Logf("host DXGI enumeration: available=%v source=%s totalAdapters=%d", avail, src, len(raw))
	hasHardware := false
	for i, c := range raw {
		t.Logf("  adapter[%d]: %s", i, c.info)
		if c.info.Flags&dxgiAdapterFlagSoftware == 0 {
			hasHardware = true
		}
	}

	dev, ctx, info, err := NewWithInfo()
	if err != nil {
		t.Fatal(err)
	}
	defer comReleaseObj(dev)
	defer comReleaseObj(ctx)

	t.Logf("selected D3D11 device adapter: %s", info)

	described, ok := DescribeDevice(dev)
	if !ok {
		t.Fatal("DescribeDevice failed for live D3D11 device")
	}
	t.Logf("DescribeDevice ground truth: %s", described)

	if info.Description != "" && described.Description != info.Description {
		t.Fatalf("selected description %q != actual device description %q", info.Description, described.Description)
	}
	if described.LUIDHigh != info.LUIDHigh || described.LUIDLow != info.LUIDLow {
		t.Fatalf("selected LUID %#x:%#x != actual device LUID %#x:%#x",
			uint32(info.LUIDHigh), info.LUIDLow, uint32(described.LUIDHigh), described.LUIDLow)
	}

	last, ok := LastSelected()
	if !ok || last.LUIDHigh != info.LUIDHigh || last.LUIDLow != info.LUIDLow || last.Source != info.Source {
		t.Fatalf("LastSelected() = (%+v, %v); want match with %+v", last, ok, info)
	}

	if hasHardware {
		if info.Software {
			t.Fatalf("host has hardware GPU(s), but selected software WARP: %s", info)
		}
		if info.Flags&dxgiAdapterFlagSoftware != 0 {
			t.Fatalf("selected adapter has DXGI_ADAPTER_FLAG_SOFTWARE set: %s", info)
		}
		if info.Source != SourceDXGIFactory6 && info.Source != SourceDXGIFactory1 {
			t.Fatalf("expected DXGI selection source when host DXGI has hardware, got %q", info.Source)
		}
	}
}
