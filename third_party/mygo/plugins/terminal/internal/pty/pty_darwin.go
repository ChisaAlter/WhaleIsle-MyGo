package pty

import (
	"bytes"
	"fmt"
	"os"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// The ioctls of grantpt, unlockpt and ptsname on macOS (sys/ttycom.h).
const (
	tiocptygrant = 0x20007454 // _IO('t', 84)
	tiocptyunlk  = 0x20007452 // _IO('t', 82)
	tiocptygname = 0x40807453 // _IOC(IOC_OUT, 't', 83, 128)
)

var (
	darwinProcOnce    sync.Once
	darwinListAllPIDs func(buffer unsafe.Pointer, buffersize int32) int32
	darwinGetSID      func(pid int32) int32
)

func initDarwinProc() {
	darwinProcOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			return
		}
		if sym, err := purego.Dlsym(lib, "proc_listallpids"); err == nil && sym != 0 {
			purego.RegisterFunc(&darwinListAllPIDs, sym)
		}
		if sym, err := purego.Dlsym(lib, "getsid"); err == nil && sym != 0 {
			purego.RegisterFunc(&darwinGetSID, sym)
		}
	})
}

func openMaster() (*os.File, string, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", fmt.Errorf("pty: %w", err)
	}
	var name [128]byte
	for _, step := range []struct {
		req uintptr
		arg unsafe.Pointer
	}{{tiocptygrant, nil}, {tiocptyunlk, nil}, {tiocptygname, unsafe.Pointer(&name[0])}} {
		if err := ioctl(master, step.req, step.arg); err != nil {
			master.Close()
			return nil, "", fmt.Errorf("pty: %w", err)
		}
	}
	n := bytes.IndexByte(name[:], 0)
	if n < 0 {
		n = len(name)
	}
	return master, string(name[:n]), nil
}

// sessionTargets returns the deduplicated process groups and process IDs
// belonging to POSIX session sid, excluding the host process and its group.
func sessionTargets(sid int) (pgids []int, pids []int) {
	if sid <= 0 {
		return nil, nil
	}
	initDarwinProc()
	if darwinListAllPIDs == nil || darwinGetSID == nil {
		return nil, nil
	}
	count := int(darwinListAllPIDs(nil, 0))
	if count <= 0 {
		return nil, nil
	}
	capPIDs := count + 64
	var rawPIDs []int32
	var got int
	for range 2 {
		rawPIDs = make([]int32, capPIDs)
		n := int(darwinListAllPIDs(unsafe.Pointer(&rawPIDs[0]), int32(len(rawPIDs)*int(unsafe.Sizeof(rawPIDs[0])))))
		if n <= 0 {
			return nil, nil
		}
		got = min(n, len(rawPIDs))
		if got < len(rawPIDs) {
			break
		}
		capPIDs *= 2
	}

	selfPID := os.Getpid()
	selfPGID := syscall.Getpgrp()
	seenPGID := make(map[int]struct{})
	for _, rawPID := range rawPIDs[:got] {
		pid := int(rawPID)
		if pid <= 0 || pid == selfPID {
			continue
		}
		if int(darwinGetSID(rawPID)) != sid {
			continue
		}
		pids = append(pids, pid)
		if pgid, err := syscall.Getpgid(pid); err == nil && pgid > 0 && pgid != selfPGID {
			if _, seen := seenPGID[pgid]; !seen {
				seenPGID[pgid] = struct{}{}
				pgids = append(pgids, pgid)
			}
		}
	}
	return pgids, pids
}
