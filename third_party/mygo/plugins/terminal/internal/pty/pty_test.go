package pty

import (
	"bytes"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// readAll reads the output of p until the process exits and the output
// ends.
func readAll(t *testing.T, p *PTY) string {
	t.Helper()
	var out bytes.Buffer
	done := make(chan struct{})
	go func() {
		io.Copy(&out, p)
		close(done)
	}()
	select {
	case <-p.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("the process did not exit")
	}
	// What the process wrote before it exited is still to read.
	time.AfterFunc(200*time.Millisecond, func() { p.Close() })
	<-done
	return out.String()
}

func TestStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	p, err := Start(Options{Path: "/bin/sh", Args: []string{"sh", "-c", "echo hello; stty size; [ -t 0 ] && echo tty; exit 3"}, Cols: 100, Rows: 30, Env: []string{"TERM=dumb"}})
	if err != nil {
		t.Fatal(err)
	}
	out := readAll(t, p)
	for _, want := range []string{"hello\r\n", "30 100\r\n", "tty\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q lacks %q", out, want)
		}
	}
	if code, err := p.Wait(); code != 3 || err != nil {
		t.Errorf("exit = %d, %v", code, err)
	}
}

func TestResizeAndInput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	p, err := Start(Options{Path: "/bin/sh", Args: []string{"sh", "-c", "read line; echo got $line; stty size"}, Env: []string{"TERM=dumb"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Resize(120, 40, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write([]byte("typed\r")); err != nil {
		t.Fatal(err)
	}
	out := readAll(t, p)
	for _, want := range []string{"got typed\r\n", "40 120\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q lacks %q", out, want)
		}
	}
}

func TestClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	p, err := Start(Options{Path: "/bin/sh", Args: []string{"sh", "-c", "sleep 30"}})
	if err != nil {
		t.Fatal(err)
	}
	// Closing the terminal hangs up the process.
	p.Close()
	select {
	case <-p.Exited():
	case <-time.After(5 * time.Second):
		p.Kill()
		t.Fatal("the process outlived its terminal")
	}
}

func TestConPTY(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("ConPTY")
	}
	cmd := os.Getenv("COMSPEC")
	p, err := Start(Options{Path: cmd, Args: []string{"cmd", "/c", "echo hello& exit /b 3"}, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	if out := readAll(t, p); !strings.Contains(out, "hello") {
		t.Errorf("output %q lacks hello", out)
	}
	if code, err := p.Wait(); code != 3 || err != nil {
		t.Errorf("exit = %d, %v", code, err)
	}
}

func TestConPTYCloseWithoutReader(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("ConPTY")
	}
	cmd := os.Getenv("COMSPEC")
	if cmd == "" {
		cmd = "cmd.exe"
	}
	p, err := Start(Options{Path: cmd, Args: []string{"cmd", "/c", "(for /L %i in (1,1,50) do @echo line-%i) & ping -n 30 127.0.0.1 >nul"}, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	select {
	case <-p.Exited():
	case <-time.After(5 * time.Second):
		p.Kill()
		t.Fatal("the ConPTY process outlived Close without a reader")
	}
	buf := make([]byte, 64)
	if _, err := p.Read(buf); err == nil {
		t.Error("Read succeeded after Close without reader, want error")
	}
	if err := p.Kill(); err != nil {
		t.Errorf("Kill after exit = %v, want nil", err)
	}
}

func TestConcurrentKillDuringExit(t *testing.T) {
	var opts Options
	if runtime.GOOS == "windows" {
		cmd := os.Getenv("COMSPEC")
		if cmd == "" {
			cmd = "cmd.exe"
		}
		opts = Options{Path: cmd, Args: []string{"cmd", "/c", "echo bye"}}
	} else {
		opts = Options{Path: "/bin/sh", Args: []string{"sh", "-c", "echo bye"}}
	}
	for range 10 {
		p, err := Start(opts)
		if err != nil {
			t.Fatal(err)
		}
		drainDone := make(chan struct{})
		go func() {
			io.Copy(io.Discard, p)
			close(drainDone)
		}()
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					_ = p.Kill()
					select {
					case <-p.Exited():
						_ = p.Kill()
						return
					default:
						runtime.Gosched()
					}
				}
			}()
		}
		select {
		case <-p.Exited():
		case <-time.After(5 * time.Second):
			t.Fatal("process did not exit during concurrent Kill")
		}
		wg.Wait()
		if err := p.Close(); err != nil {
			t.Fatalf("first Close: %v", err)
		}
		if err := p.Close(); runtime.GOOS == "windows" && err != nil {
			t.Fatalf("second Close: %v", err)
		}
		select {
		case <-drainDone:
		case <-time.After(5 * time.Second):
			t.Fatal("output reader did not finish after Close")
		}
		if runtime.GOOS == "windows" {
			if err := p.Kill(); err != nil {
				t.Fatalf("Kill after exit = %v, want nil", err)
			}
		}
	}
}
