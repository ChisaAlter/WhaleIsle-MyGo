package pty

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	kernel32                              = syscall.NewLazyDLL("kernel32.dll") // a KnownDLL
	procCreatePseudoConsole               = kernel32.NewProc("CreatePseudoConsole")
	procResizePseudoConsole               = kernel32.NewProc("ResizePseudoConsole")
	procClosePseudoConsole                = kernel32.NewProc("ClosePseudoConsole")
	procInitializeProcThreadAttributeList = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttribute         = kernel32.NewProc("UpdateProcThreadAttribute")
	procDeleteProcThreadAttributeList     = kernel32.NewProc("DeleteProcThreadAttributeList")
	procCreateJobObjectW                  = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject           = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject          = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject                = kernel32.NewProc("TerminateJobObject")
	procResumeThread                      = kernel32.NewProc("ResumeThread")
)

const (
	procThreadAttributePseudoConsole  = 0x00020016
	extendedStartupInfoPresent        = 0x00080000
	createUnicodeEnvironment          = 0x00000400
	createSuspended                   = 0x00000004
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
)

type startupInfoEx struct {
	syscall.StartupInfo
	attributes uintptr
}

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformationStruct struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type sys struct {
	mu          sync.Mutex
	console     uintptr // the HPCON, 0 once closed
	in          *os.File
	out         *os.File
	readStarted atomic.Bool
	procMu      sync.Mutex
	process     syscall.Handle // guarded by procMu for Kill vs wait handle closure
	job         syscall.Handle // guarded by procMu; closed after process exit
	pid         int
	closeDone   chan struct{} // closed once ClosePseudoConsole and p.out.Close complete
}

func (p *PTY) start(o Options) error {
	if err := procCreatePseudoConsole.Find(); err != nil {
		return errors.New("pty: ConPTY needs Windows 10 1809 or later")
	}
	// The console reads what is typed from inR and writes the output to
	// outW; this side writes to inW and reads outR.
	var inR, inW, outR, outW syscall.Handle
	if err := syscall.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return fmt.Errorf("pty: %w", err)
	}
	if err := syscall.CreatePipe(&outR, &outW, nil, 0); err != nil {
		syscall.CloseHandle(inR)
		syscall.CloseHandle(inW)
		return fmt.Errorf("pty: %w", err)
	}
	var console uintptr
	r, _, _ := procCreatePseudoConsole.Call(coord(o.Cols, o.Rows), uintptr(inR), uintptr(outW), 0, uintptr(unsafe.Pointer(&console)))
	// The console has its own copies of its ends.
	syscall.CloseHandle(inR)
	syscall.CloseHandle(outW)
	if r != 0 {
		syscall.CloseHandle(inW)
		syscall.CloseHandle(outR)
		return fmt.Errorf("pty: CreatePseudoConsole: %w", syscall.Errno(r&0xFFFF))
	}
	p.console = console
	p.closeDone = make(chan struct{})
	p.in, p.out = os.NewFile(uintptr(inW), "conpty-in"), os.NewFile(uintptr(outR), "conpty-out")
	if err := p.spawn(o); err != nil {
		p.Close()
		p.out.Close()
		return err
	}
	return nil
}

func createKillOnCloseJob(proc syscall.Handle) syscall.Handle {
	job, _, _ := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return 0
	}
	var limits jobObjectExtendedLimitInformationStruct
	limits.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	if r, _, _ := procSetInformationJobObject.Call(
		job,
		jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)),
		unsafe.Sizeof(limits),
	); r == 0 {
		syscall.CloseHandle(syscall.Handle(job))
		return 0
	}
	if r, _, _ := procAssignProcessToJobObject.Call(job, uintptr(proc)); r == 0 {
		syscall.CloseHandle(syscall.Handle(job))
		return 0
	}
	return syscall.Handle(job)
}

func (p *PTY) spawn(o Options) error {
	var size uintptr
	procInitializeProcThreadAttributeList.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	list := make([]byte, size)
	if r, _, err := procInitializeProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&list[0])), 1, 0, uintptr(unsafe.Pointer(&size))); r == 0 {
		return fmt.Errorf("pty: InitializeProcThreadAttributeList: %w", err)
	}
	defer procDeleteProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&list[0])))
	if r, _, err := procUpdateProcThreadAttribute.Call(uintptr(unsafe.Pointer(&list[0])), 0, procThreadAttributePseudoConsole, p.console, unsafe.Sizeof(p.console), 0, 0); r == 0 {
		return fmt.Errorf("pty: UpdateProcThreadAttribute: %w", err)
	}
	si := startupInfoEx{attributes: uintptr(unsafe.Pointer(&list[0]))}
	si.Cb = uint32(unsafe.Sizeof(si))
	// The console's own standard handles: without invalid ones, a child of
	// a process whose output is redirected would write there instead.
	si.Flags = syscall.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = syscall.InvalidHandle, syscall.InvalidHandle, syscall.InvalidHandle

	cmdline, err := syscall.UTF16PtrFromString(commandLine(o.Path, o.Args))
	if err != nil {
		return err
	}
	var dir *uint16
	if o.Dir != "" {
		if dir, err = syscall.UTF16PtrFromString(o.Dir); err != nil {
			return err
		}
	}
	var env *uint16
	if o.Env != nil {
		block := environmentBlock(o.Env)
		env = &block[0]
	}
	var pi syscall.ProcessInformation
	flags := uint32(extendedStartupInfoPresent | createUnicodeEnvironment | createSuspended)
	err = syscall.CreateProcess(nil, cmdline, nil, nil, false, flags, env, dir, &si.StartupInfo, &pi)
	if err != nil {
		return fmt.Errorf("pty: starting %s: %w", o.Path, err)
	}
	job := createKillOnCloseJob(pi.Process)
	if r, _, resumeErr := procResumeThread.Call(uintptr(pi.Thread)); r == ^uintptr(0) {
		syscall.CloseHandle(pi.Thread)
		if job != 0 {
			procTerminateJobObject.Call(uintptr(job), 1)
			syscall.CloseHandle(job)
		} else {
			syscall.TerminateProcess(pi.Process, 1)
		}
		syscall.CloseHandle(pi.Process)
		return fmt.Errorf("pty: ResumeThread: %w", resumeErr)
	}
	syscall.CloseHandle(pi.Thread)
	p.procMu.Lock()
	p.process, p.job = pi.Process, job
	p.procMu.Unlock()
	p.pid = int(pi.ProcessId)
	return nil
}

func (p *PTY) wait() (int, error) {
	p.procMu.Lock()
	proc := p.process
	p.procMu.Unlock()
	defer func() {
		p.procMu.Lock()
		procHandle := p.process
		jobHandle := p.job
		p.process = 0
		p.job = 0
		if procHandle != 0 {
			syscall.CloseHandle(procHandle)
		}
		if jobHandle != 0 {
			syscall.CloseHandle(jobHandle)
		}
		p.procMu.Unlock()
	}()
	if proc == 0 {
		return 0, nil
	}
	if _, err := syscall.WaitForSingleObject(proc, syscall.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	err := syscall.GetExitCodeProcess(proc, &code)
	return int(code), err
}

// Read reads the output of the process; it returns io.EOF after Close, once
// the console wrote what it had.
func (p *PTY) Read(b []byte) (int, error) {
	p.readStarted.Store(true)
	return p.out.Read(b)
}

// Write types b into the terminal.
func (p *PTY) Write(b []byte) (int, error) {
	n, err := p.in.Write(b)
	if errors.Is(err, os.ErrClosed) {
		err = ErrClosed
	}
	return n, err
}

// Resize sets the size of the terminal.
func (p *PTY) Resize(cols, rows, width, height int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.console == 0 {
		return ErrClosed
	}
	if r, _, _ := procResizePseudoConsole.Call(p.console, coord(cols, rows)); r != 0 {
		return fmt.Errorf("pty: ResizePseudoConsole: %w", syscall.Errno(r&0xFFFF))
	}
	return nil
}

// Pid returns the process's ID.
func (p *PTY) Pid() int { return p.pid }

// Close closes the console, which ends the processes attached to it. Read
// returns io.EOF once it wrote what it had.
func (p *PTY) Close() error {
	p.mu.Lock()
	console := p.console
	p.console = 0
	done := p.closeDone
	if console != 0 && done == nil {
		done = make(chan struct{})
		p.closeDone = done
	}
	p.mu.Unlock()
	if console == 0 {
		return nil
	}
	if p.in != nil {
		p.in.Close()
	}
	if !p.readStarted.Load() && p.out != nil {
		p.out.Close()
	}
	// ClosePseudoConsole waits for the output to be read on Windows
	// before 11 24H2: Read keeps reading meanwhile, until the end of the
	// output, then the pipe goes.
	go func() {
		defer close(done)
		procClosePseudoConsole.Call(console)
		if p.out != nil {
			p.out.Close()
		}
	}()
	return nil
}

// closeDoneChan returns a channel closed once ClosePseudoConsole and p.out.Close complete.
func (p *PTY) closeDoneChan() <-chan struct{} {
	p.mu.Lock()
	done := p.closeDone
	p.mu.Unlock()
	return done
}

// Kill terminates the shell process tree via its Job Object, falling back to
// TerminateProcess only if Job Object creation or termination failed.
func (p *PTY) Kill() error {
	p.procMu.Lock()
	defer p.procMu.Unlock()
	if p.job != 0 {
		if r, _, err := procTerminateJobObject.Call(uintptr(p.job), 1); r != 0 {
			return nil
		} else if p.process == 0 {
			return err
		}
	}
	if p.process == 0 {
		return nil
	}
	return syscall.TerminateProcess(p.process, 1)
}

// coord packs a COORD, which ConPTY takes by value.
func coord(cols, rows int) uintptr {
	return uintptr(uint16(max(1, min(cols, 0x7FFF)))) | uintptr(uint16(max(1, min(rows, 0x7FFF))))<<16
}

// commandLine joins a program and its arguments as the C runtime splits
// them; args[0] is the program's name.
func commandLine(path string, args []string) string {
	parts := []string{syscall.EscapeArg(path)}
	if len(args) > 1 {
		for _, a := range args[1:] {
			parts = append(parts, syscall.EscapeArg(a))
		}
	}
	return strings.Join(parts, " ")
}

// environmentBlock encodes env as CreateProcess takes it: NUL-terminated
// UTF-16 strings, then another NUL.
func environmentBlock(env []string) []uint16 {
	var b []uint16
	for _, kv := range env {
		b = append(b, utf16.Encode([]rune(kv))...)
		b = append(b, 0)
	}
	if len(b) == 0 {
		b = append(b, 0)
	}
	return append(b, 0)
}
