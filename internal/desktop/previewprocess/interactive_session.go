package previewprocess

import (
	"context"
	"errors"
	"os"
)

// ErrHelperNotInstalled indicates that the companion isolated preview helper
// binary is absent beside the running application executable.
var ErrHelperNotInstalled = errors.New("isolation helper is not installed")

// InstalledHelper locates the companion helper executable shipped beside the
// current application and verifies it is a regular file.
func InstalledHelper() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	path := HelperPath(executable)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", ErrHelperNotInstalled
	}
	return path, nil
}

// WatchDocumentLease cancels ctx as soon as docDone closes so isolated helper
// jobs stop promptly even when the owning window is not repainting.
func WatchDocumentLease(ctx context.Context, docDone <-chan struct{}, cancel context.CancelFunc) {
	select {
	case <-ctx.Done():
	case <-docDone:
		cancel()
	}
}

// InteractiveConfig configures one isolated experimental HTML preview session.
type InteractiveConfig struct {
	DocDone    <-chan struct{}
	Appearance string
	Width      int
	Prepare    func(context.Context) (html string, resources string, err error)
	OnReady    func(resources string, err error)
	OnEnded    func()
}

// StartInteractive owns the background helper-launch and lease-bound lifecycle
// for an experimental isolated HTML preview session.
func StartInteractive(ctx context.Context, cancel context.CancelFunc, cfg InteractiveConfig) {
	if ctx == nil || cancel == nil {
		return
	}
	width := cfg.Width
	if width <= 0 {
		width = 900
	}
	go WatchDocumentLease(ctx, cfg.DocDone, cancel)
	go func() {
		defer cancel()
		helper, err := InstalledHelper()
		var prepared, resources string
		if err == nil && ctx.Err() == nil && cfg.Prepare != nil {
			prepared, resources, err = cfg.Prepare(ctx)
		}
		var session *Session
		if err == nil && ctx.Err() == nil {
			session, err = OpenExperimental(ctx, Options{Enabled: true, HelperPath: helper},
				Document{HTML: prepared, Width: width, Appearance: cfg.Appearance})
		}
		if ctx.Err() != nil && err == nil {
			err = ctx.Err()
		}
		if cfg.OnReady != nil {
			cfg.OnReady(resources, err)
		}
		if session == nil {
			return
		}
		defer session.Close()
		select {
		case <-ctx.Done():
		case <-cfg.DocDone:
		case <-session.Done():
		}
		if cfg.OnEnded != nil {
			cfg.OnEnded()
		}
	}()
}
