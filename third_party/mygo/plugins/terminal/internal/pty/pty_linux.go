package pty

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

func openMaster() (*os.File, string, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", fmt.Errorf("pty: %w", err)
	}
	var unlock int32
	if err := ioctl(master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		master.Close()
		return nil, "", fmt.Errorf("pty: unlocking: %w", err)
	}
	var n uint32
	if err := ioctl(master, syscall.TIOCGPTN, unsafe.Pointer(&n)); err != nil {
		master.Close()
		return nil, "", fmt.Errorf("pty: %w", err)
	}
	return master, "/dev/pts/" + strconv.Itoa(int(n)), nil
}

// sessionTargets returns the deduplicated process groups and process IDs
// belonging to POSIX session sid, excluding the host process and its group.
func sessionTargets(sid int) (pgids []int, pids []int) {
	if sid <= 0 {
		return nil, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, nil
	}
	selfPID := os.Getpid()
	selfPGID := syscall.Getpgrp()
	seenPGID := make(map[int]struct{})
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		pid, err := strconv.Atoi(name)
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}
		data, err := os.ReadFile("/proc/" + name + "/stat")
		if err != nil {
			continue
		}
		pgrp, session, ok := parseLinuxProcStat(data)
		if !ok || session != sid {
			continue
		}
		pids = append(pids, pid)
		if pgrp > 0 && pgrp != selfPGID {
			if _, seen := seenPGID[pgrp]; !seen {
				seenPGID[pgrp] = struct{}{}
				pgids = append(pgids, pgrp)
			}
		}
	}
	return pgids, pids
}

// parseLinuxProcStat parses pgrp and session from /proc/<pid>/stat.
// It slices after the last ')' so process names containing spaces or ')'
// cannot shift field indices.
func parseLinuxProcStat(data []byte) (pgrp, session int, ok bool) {
	idx := bytes.LastIndexByte(data, ')')
	if idx < 0 || idx+1 >= len(data) {
		return 0, 0, false
	}
	fields := bytes.Fields(data[idx+1:])
	// Fields after ')': 0=state, 1=ppid, 2=pgrp, 3=session.
	if len(fields) < 4 {
		return 0, 0, false
	}
	pgrp, err := strconv.Atoi(string(fields[2]))
	if err != nil {
		return 0, 0, false
	}
	session, err = strconv.Atoi(string(fields[3]))
	if err != nil {
		return 0, 0, false
	}
	return pgrp, session, true
}
