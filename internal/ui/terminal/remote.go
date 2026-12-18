package terminal

import (
	"context"
	"errors"
	"io"

	"whaleisle/internal/errcopy"
	"whaleisle/internal/state"
)

// RemoteShellTarget describes one SSH shell offered for the current workspace.
// Open runs off the UI thread and must return a live interactive shell Conn.
type RemoteShellTarget struct {
	MachineName string
	Open        func(ctx context.Context, cols, rows int) (io.ReadWriteCloser, error)
}

func (t RemoteShellTarget) label() string {
	name := t.MachineName
	if name == "" {
		name = terminalLabel("远程主机", "remote host")
	}
	return terminalLabel("SSH：", "SSH: ") + name
}

// createRemotePane opens a new group whose backend is an SSH shell. The network
// connection runs asynchronously; the pane paints its connecting and failure
// states until a frame consumes the result.
func (p *Panel) createRemotePane(dark, split, vertical bool, target RemoteShellTarget) error {
	group := p.activeGroup()
	if split && (group == nil || len(group.panes) >= maxPanesPerGroup) {
		return errors.New(terminalLabel("每组最多四个终端", "A split group supports up to four terminals"))
	}
	if target.Open == nil {
		return errors.New(terminalLabel("远程终端不可用", "The remote terminal is unavailable"))
	}
	p.nextID++
	pane := &terminalPane{id: p.nextID, remoteTarget: &target, shellName: target.MachineName}
	p.panes = append(p.panes, pane)
	if split {
		group.panes = append(group.panes, pane.id)
		group.vertical = vertical
	} else {
		p.groups = append(p.groups, &terminalGroup{id: pane.id, panes: []uint64{pane.id}})
	}
	p.notice = ""
	p.activate(pane.id)
	p.startRemoteOpen(pane)
	return nil
}

func (p *Panel) startRemoteOpen(pane *terminalPane) {
	if pane == nil || pane.remoteTarget == nil {
		return
	}
	if pane.remote == nil {
		pane.remote = &state.AsyncConn{}
	}
	pane.err = nil
	target := *pane.remoteTarget
	var invalidate func()
	if stored := p.invalidate.Load(); stored != nil {
		invalidate = *stored
	}
	pane.remote.Start(func(ctx context.Context) (io.ReadWriteCloser, error) {
		return target.Open(ctx, 80, 24)
	}, invalidate)
}

func (p *Panel) retryRemotePane(id uint64) bool {
	pane := p.pane(id)
	if pane == nil || pane.remoteTarget == nil || pane.remote.Pending() {
		return false
	}
	p.startRemoteOpen(pane)
	p.activate(id)
	return true
}

// pollRemotePane consumes at most one completed connection attempt on the UI
// thread, where the terminal object is created.
func (p *Panel) pollRemotePane(pane *terminalPane, dark bool) {
	if pane == nil || pane.remote == nil {
		return
	}
	result, done := pane.remote.Poll()
	if !done {
		return
	}
	pane.remote.Cancel()
	if result.Err != nil {
		if result.Conn != nil {
			_ = result.Conn.Close()
		}
		pane.err = result.Err
		pane.term = nil
		return
	}
	term, err := openRemoteTerminal(p.cwd, dark, result.Conn)
	if err != nil {
		_ = result.Conn.Close()
		pane.err = err
		pane.term = nil
		return
	}
	pane.term = term
	pane.err = nil
}

func remoteErrorText(err error) string {
	if err == nil {
		return ""
	}
	return errcopy.Sentence(err)
}
