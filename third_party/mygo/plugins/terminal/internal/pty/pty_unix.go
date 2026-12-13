//go:build darwin || linux

package pty

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

type sys struct {
	master *os.File
	cmd    *exec.Cmd
}

func (p *PTY) start(o Options) error {
	master, slaveName, err := openMaster()
	if err != nil {
		return err
	}
	slave, err := os.OpenFile(slaveName, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return fmt.Errorf("pty: opening %s: %w", slaveName, err)
	}
	defer slave.Close() // the child has its own copies
	if err := setSize(master, o.Cols, o.Rows, o.Width, o.Height); err != nil {
		master.Close()
		return err
	}
	cmd := &exec.Cmd{Path: o.Path, Args: o.Args, Dir: o.Dir, Env: o.Env, Stdin: slave, Stdout: slave, Stderr: slave}
	// A session of its own, whose controlling terminal is the slave (the
	// child's descriptor 0), so that the terminal's signals reach the
	// process group in the foreground.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		master.Close()
		return err
	}
	p.master, p.cmd = master, cmd
	return nil
}

func (p *PTY) wait() (int, error) {
	err := p.cmd.Wait()
	if e, ok := errors.AsType[*exec.ExitError](err); ok {
		if ws, ok := e.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return e.ExitCode(), nil
	}
	return 0, err
}

// Read reads the output of the process; it returns io.EOF once no process
// has the terminal open any more, or after Close.
func (p *PTY) Read(b []byte) (int, error) {
	n, err := p.master.Read(b)
	if err != nil && n == 0 {
		// Linux reports EIO when the last process with the terminal
		// open closes it.
		if errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrClosed) {
			err = io.EOF
		}
	}
	return n, err
}

// Write types b into the terminal.
func (p *PTY) Write(b []byte) (int, error) {
	n, err := p.master.Write(b)
	if errors.Is(err, os.ErrClosed) {
		err = ErrClosed
	}
	return n, err
}

// Resize sets the size of the terminal, which sends the process SIGWINCH.
func (p *PTY) Resize(cols, rows, width, height int) error {
	return setSize(p.master, cols, rows, width, height)
}

// Pid returns the process's ID.
func (p *PTY) Pid() int { return p.cmd.Process.Pid }

// Close closes the terminal, which hangs up the processes that have it:
// they get SIGHUP. It does not wait for them to exit.
func (p *PTY) Close() error { return p.master.Close() }

const killRescanDelay = 10 * time.Millisecond

func (p *PTY) isExited() bool {
	if p == nil || p.exited == nil {
		return false
	}
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

// Kill kills the process and every process group and process in its POSIX session.
func (p *PTY) Kill() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	sid := p.cmd.Process.Pid
	if sid <= 0 {
		return nil
	}

	exited := p.isExited()
	found, firstErr := killSessionOnce(sid, !exited)
	if !exited {
		if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if found {
		time.Sleep(killRescanDelay)
		if _, err := killSessionOnce(sid, !p.isExited()); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func killSessionOnce(sid int, includeLeader bool) (foundTargets bool, firstErr error) {
	pgids, pids := sessionTargets(sid)
	foundTargets = len(pgids) > 0 || len(pids) > 0

	selfPID := os.Getpid()
	selfPGID := syscall.Getpgrp()
	sentPGID := make(map[int]struct{}, len(pgids)+1)

	if includeLeader && sid > 0 && sid != selfPGID {
		sentPGID[sid] = struct{}{}
		if err := syscall.Kill(-sid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, pgid := range pgids {
		if pgid <= 0 || pgid == selfPGID {
			continue
		}
		if _, seen := sentPGID[pgid]; seen {
			continue
		}
		sentPGID[pgid] = struct{}{}
		if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, pid := range pids {
		if pid <= 0 || pid == selfPID {
			continue
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return foundTargets, firstErr
}

func setSize(f *os.File, cols, rows, width, height int) error {
	ws := struct{ row, col, xpixel, ypixel uint16 }{clamp(rows), clamp(cols), clamp(width), clamp(height)}
	return ioctl(f, syscall.TIOCSWINSZ, unsafe.Pointer(&ws))
}

func clamp(v int) uint16 { return uint16(max(0, min(v, 0xFFFF))) }

// ioctl calls ioctl on f with a pointer, which it converts in the system
// call, so that what it points to stays put meanwhile.
func ioctl(f *os.File, req uintptr, arg unsafe.Pointer) error {
	c, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	err = c.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	})
	if err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}
