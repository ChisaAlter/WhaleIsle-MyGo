package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	launcherctl "whaleisle/internal/app/launcher"
)

// appLogFile holds the log's file open for the life of the process; without a
// reference the finalizer would close it under the writers.
var appLogFile *os.File

// appLogPath is where a launch writes its process log.
func appLogPath(userData string) string {
	return filepath.Join(userData, "logs", "app-"+time.Now().Format("2006-01-02")+".log")
}

// appLogWriter writes every log record to the persistent primary log file
// first and treats the console mirror as best-effort so a detached stderr handle
// (such as a Windows -H windowsgui launch) cannot prevent disk logging.
type appLogWriter struct {
	primary io.Writer
	mirror  io.Writer
}

func (w appLogWriter) Write(p []byte) (int, error) {
	n, err := w.primary.Write(p)
	if w.mirror != nil {
		_, _ = w.mirror.Write(p)
	}
	return n, err
}

// startAppLog sends the process log to the profile's logs folder, the same
// directory 设置 → 关于 → 打开日志目录 opens. A GUI launch has no console, so
// without this the copy a failure sentence points at does not exist.
func startAppLog(userData string) error {
	if strings.TrimSpace(os.Getenv("WHALEISLE_LOG_FILE")) != "" {
		return nil
	}
	relPath := filepath.Join("logs", "app-"+time.Now().Format("2006-01-02")+".log")
	var (
		f    *os.File
		path string
		err  error
	)
	if launcherctl.IsolatedDesktopRun() {
		f, path, err = launcherctl.OpenIsolatedFileWithinRoot(userData, relPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
	} else {
		path = filepath.Join(userData, relPath)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
	}
	appLogFile = f
	log.SetOutput(appLogWriter{primary: f, mirror: os.Stderr})
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Printf("app log: %s", path)
	return nil
}
