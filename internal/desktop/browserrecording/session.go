package browserrecording

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// ErrProgressTimeout is returned when the owning UI fails to acknowledge a
// recording progress update within the configured deadline.
var ErrProgressTimeout = errors.New("recording window did not respond; cancelled")

// RegularFileExists reports whether path currently refers to a regular file.
func RegularFileExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// SessionOptions configures a background capture-and-autosave recording session.
type SessionOptions struct {
	CaptureFrame    func(context.Context) ([]byte, error)
	Current         func() bool
	Stop            <-chan struct{}
	ProgressTimeout time.Duration
	SaveDir         string
	ReportProgress  func(p Progress, reply func(accepted bool))
	OnFinished      func(result Artifact, savedPath string, saveErr error, err error)
}

// StartSession runs Capture in the background with bounded UI progress handoffs
// and saves the finished video into SaveDir when the source remains current.
func StartSession(ctx context.Context, opts SessionOptions) {
	if ctx == nil {
		return
	}
	timeout := opts.ProgressTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	go func() {
		result, err := Capture(ctx, opts.CaptureFrame, opts.Current, opts.Stop, func(p Progress) error {
			if opts.ReportProgress == nil {
				return nil
			}
			accepted := make(chan bool, 1)
			opts.ReportProgress(p, func(ok bool) {
				select {
				case accepted <- ok:
				default:
				}
			})
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return ErrProgressTimeout
			case ok := <-accepted:
				if !ok {
					return context.Canceled
				}
				return nil
			}
		})
		var savedPath string
		var saveErr error
		if err == nil && (opts.Current == nil || opts.Current()) && opts.SaveDir != "" {
			savedPath, saveErr = result.Save(ctx, opts.SaveDir)
		}
		if opts.OnFinished != nil {
			opts.OnFinished(result, savedPath, saveErr, err)
		}
	}()
}

// StartExport runs a save-dialog path selection and artifact export off the UI
// thread, coordinating ownership checks through confirmPath before writing.
func StartExport(
	ctx context.Context,
	artifact Artifact,
	choosePath func() (string, error),
	confirmPath func(path string, pickErr error, reply func(exportPath string, ok bool)),
	onDone func(path string, err error),
) {
	if ctx == nil || choosePath == nil || confirmPath == nil {
		return
	}
	go func() {
		path, pickErr := choosePath()
		if pickErr == nil && path != "" && filepath.Ext(path) == "" {
			path += artifact.Extension()
		}
		type decision struct {
			path string
			ok   bool
		}
		decided := make(chan decision, 1)
		confirmPath(path, pickErr, func(exportPath string, ok bool) {
			select {
			case decided <- decision{path: exportPath, ok: ok}:
			default:
			}
		})
		var d decision
		select {
		case <-ctx.Done():
			return
		case d = <-decided:
		}
		if !d.ok || d.path == "" {
			return
		}
		err := artifact.Export(ctx, d.path)
		if onDone != nil {
			onDone(d.path, err)
		}
	}()
}
