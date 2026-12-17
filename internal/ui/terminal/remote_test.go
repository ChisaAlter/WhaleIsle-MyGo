package terminal

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
	"testing"

	myterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/i18n"
)

type fakeRemoteConn struct {
	writes   chan []byte
	done     chan struct{}
	closeOne sync.Once
	resizes  chan [2]int
}

func newFakeRemoteConn() *fakeRemoteConn {
	return &fakeRemoteConn{writes: make(chan []byte, 8), resizes: make(chan [2]int, 8), done: make(chan struct{})}
}
func (c *fakeRemoteConn) Read([]byte) (int, error) {
	<-c.done
	return 0, io.EOF
}
func (c *fakeRemoteConn) Write(p []byte) (int, error) {
	c.writes <- append([]byte(nil), p...)
	return len(p), nil
}
func (c *fakeRemoteConn) Close() error {
	c.closeOne.Do(func() { close(c.done) })
	return nil
}
func (c *fakeRemoteConn) Resize(cols, rows int) error {
	c.resizes <- [2]int{cols, rows}
	return nil
}

func TestRemoteShellPickerEntryAppearsOnlyWhenTargetExists(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(old) })

	render := func(remote *RemoteShellTarget) *ui.Tester {
		p := paneStripPanel(1)
		m := Model{Panel: p, Shells: []ShellOption{{ID: "bash", Name: "bash", Path: "/bin/bash"}}, RemoteShell: remote}
		return ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				terminalTabs(c, m, ui.RGB(24, 24, 24), ui.RGB(120, 120, 120))
			})
		}, 720, 140)
	}

	without := render(nil)
	if err := without.Click("Choose shell"); err != nil {
		t.Fatalf("open shell menu: %v", err)
	}
	if err := without.ChooseMenuItem("SSH: buildbox"); err == nil {
		t.Fatal("SSH entry appeared without a mirror target")
	}
	without.CloseMenu()

	target := &RemoteShellTarget{MachineName: "buildbox", Open: func(context.Context, int, int) (io.ReadWriteCloser, error) {
		return newFakeRemoteConn(), nil
	}}
	with := render(target)
	if err := with.Click("Choose shell"); err != nil {
		t.Fatalf("open shell menu: %v", err)
	}
	if err := with.ChooseMenuItem("SSH: buildbox"); err != nil {
		t.Fatalf("SSH entry missing for mirror target: %v", err)
	}
}

func TestCreateRemotePaneUsesConnBackend(t *testing.T) {
	dir := t.TempDir()
	var captured []myterm.Options
	stubNativeTerminalOpen(t, func(opts myterm.Options) (*myterm.Terminal, error) {
		captured = append(captured, opts)
		return &myterm.Terminal{}, nil
	})
	conn := newFakeRemoteConn()
	opened := make(chan struct{})
	target := RemoteShellTarget{MachineName: "buildbox", Open: func(ctx context.Context, cols, rows int) (io.ReadWriteCloser, error) {
		defer close(opened)
		if cols != 80 || rows != 24 {
			t.Errorf("initial size = %dx%d", cols, rows)
		}
		return conn, nil
	}}
	p := &Panel{cwd: dir}
	if err := p.createRemotePane(true, false, false, target); err != nil {
		t.Fatal(err)
	}
	<-opened
	p.pollRemotePane(p.panes[0], true)
	if len(captured) != 1 || captured[0].Conn != conn || len(captured[0].Command) != 0 {
		t.Fatalf("captured options = %+v", captured)
	}
	if p.panes[0].term == nil || p.panes[0].err != nil {
		t.Fatalf("pane state term=%v err=%v", p.panes[0].term != nil, p.panes[0].err)
	}
	if label := terminalTabLabel(p.panes[0], 1); !strings.HasPrefix(label, "SSH") || !strings.Contains(label, "buildbox") {
		t.Fatalf("remote chip label = %q", label)
	}
}

func TestRemotePaneFailureShowsInlineErrorAndRetry(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(old) })
	dir := t.TempDir()
	attempts := make(chan chan error, 2)
	first, second := make(chan error), make(chan error)
	attempts <- first
	attempts <- second
	target := RemoteShellTarget{MachineName: "buildbox", Open: func(ctx context.Context, cols, rows int) (io.ReadWriteCloser, error) {
		attempt := <-attempts
		return nil, <-attempt
	}}
	p := &Panel{cwd: dir}
	if err := p.createRemotePane(false, false, false, target); err != nil {
		t.Fatal(err)
	}
	m := Model{Panel: p, ThemeID: "deepseek-dark"}
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 720, 320)
	if !tt.HasText("Connecting to the remote terminal") {
		t.Fatalf("connecting state missing: %v", tt.Texts())
	}
	first <- errors.New("authentication failed")
	deadline := time.Now().Add(2 * time.Second)
	for !tt.HasText("Retry") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		tt.Frame()
	}
	if !tt.HasText("Try again") || !tt.HasText("Retry") {
		t.Fatalf("inline error/retry missing: %v", tt.Texts())
	}
	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("retry not clickable: %v", err)
	}
	if !p.panes[0].remote.Pending() {
		t.Fatal("retry did not restart the connection")
	}
	second <- errors.New("still failing")
	deadline = time.Now().Add(2 * time.Second)
	for p.panes[0].err == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		tt.Frame()
	}
	if p.panes[0].err == nil || p.panes[0].remote.Pending() {
		t.Fatal("second failure did not land in the pane error state")
	}
}
