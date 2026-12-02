package main

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type failingLogWriter struct{ err error }

func (w failingLogWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestAppLogWriterContinuesWhenMirrorFails(t *testing.T) {
	var primary bytes.Buffer
	w := appLogWriter{
		primary: &primary,
		mirror:  failingLogWriter{err: errors.New("write /dev/stderr: The handle is invalid.")},
	}
	const msg = "boot handoff settled\n"
	n, err := w.Write([]byte(msg))
	if err != nil {
		t.Fatalf("Write() error = %v, want nil", err)
	}
	if n != len(msg) {
		t.Fatalf("Write() bytes = %d, want %d", n, len(msg))
	}
	if primary.String() != msg {
		t.Fatalf("primary = %q, want %q", primary.String(), msg)
	}
}

func TestStartAppLogWritesFile(t *testing.T) {
	prevWriter := log.Writer()
	prevFlags := log.Flags()
	prevFile := appLogFile
	t.Cleanup(func() {
		log.SetOutput(prevWriter)
		log.SetFlags(prevFlags)
		if appLogFile != nil && appLogFile != prevFile {
			_ = appLogFile.Close()
		}
		appLogFile = prevFile
	})

	t.Setenv("WHALEISLE_LOG_FILE", "")
	dir := t.TempDir()
	if err := startAppLog(dir); err != nil {
		t.Fatalf("startAppLog: %v", err)
	}
	log.Print("app-log-probe-line")

	if appLogFile != nil && appLogFile != prevFile {
		_ = appLogFile.Close()
		appLogFile = prevFile
		log.SetOutput(prevWriter)
	}

	entries, err := filepath.Glob(filepath.Join(dir, "logs", "app-*.log"))
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 app log file, got %v", entries)
	}
	data, err := os.ReadFile(entries[0])
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "app log:") || !strings.Contains(content, "app-log-probe-line") {
		t.Fatalf("unexpected log contents: %q", content)
	}
}
