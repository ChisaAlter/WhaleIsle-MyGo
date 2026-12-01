package workspacefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	// ErrDeliveryUnavailable reports a declared local file path that is missing,
	// outside the workspace root, or rejected by canonical path policy.
	ErrDeliveryUnavailable = errors.New("delivery preview source is unavailable")
	// ErrDeliverySourceChanged reports that the file or workspace root changed
	// identity after the delivery preview was admitted.
	ErrDeliverySourceChanged = errors.New("delivery preview source changed")
	// ErrDeliveryPreviewTooLarge reports that a delivered file exceeds the
	// read-only preview byte limit.
	ErrDeliveryPreviewTooLarge = errors.New("delivery preview exceeds size limit")
)

// DeliverySource is the runtime-only rooted authority for one declared saved
// local file. Every read reopens through os.OpenRoot and verifies file/root
// identity via os.SameFile so symlink or junction replacements are rejected.
type DeliverySource struct {
	root      string
	relPath   string
	fullPath  string
	canonical string
	file      os.FileInfo
	rootFile  os.FileInfo
}

// OpenDeliverySource validates and pins one saved local file under root using
// the workspace canonical path policy (including .git and symlink exclusions).
func OpenDeliverySource(root, path string) (*DeliverySource, error) {
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, 0) {
		return nil, ErrDeliveryUnavailable
	}
	if u, err := url.Parse(path); strings.Contains(path, "://") || (err == nil && u.Scheme != "" && len(u.Scheme) != 1) {
		return nil, ErrDeliveryUnavailable
	}
	if !filepath.IsAbs(root) || (!filepath.IsAbs(path) && (strings.HasPrefix(path, `\`) || (len(path) > 1 && path[1] == ':'))) {
		return nil, ErrDeliveryUnavailable
	}
	full := path
	if !filepath.IsAbs(full) {
		full = filepath.Join(root, full)
	}
	rel, err := filepath.Rel(root, full)
	if err != nil || isOutsideRoot(rel) || rel == "." {
		return nil, ErrDeliveryUnavailable
	}
	selected := filepath.ToSlash(rel)
	if _, err := JoinRoot(root, selected); err != nil {
		return nil, ErrDeliveryUnavailable
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, ErrDeliveryUnavailable
	}
	realFile, err := filepath.EvalSymlinks(full)
	if err != nil {
		return nil, ErrDeliveryUnavailable
	}
	realRel, err := filepath.Rel(realRoot, realFile)
	if err != nil || isOutsideRoot(realRel) {
		return nil, ErrDeliveryUnavailable
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrDeliveryUnavailable
	}
	rootInfo, err := os.Stat(root)
	if err != nil || !rootInfo.IsDir() {
		return nil, ErrDeliveryUnavailable
	}
	return &DeliverySource{
		root:      root,
		relPath:   selected,
		fullPath:  full,
		canonical: realFile,
		file:      info,
		rootFile:  rootInfo,
	}, nil
}

// RelPath returns the slash-normalized workspace-relative path.
func (s *DeliverySource) RelPath() string {
	if s == nil {
		return ""
	}
	return s.relPath
}

// FullPath returns the resolved local absolute path checked at admission.
func (s *DeliverySource) FullPath() string {
	if s == nil {
		return ""
	}
	return s.fullPath
}

// Root returns the workspace root pinned at admission.
func (s *DeliverySource) Root() string {
	if s == nil {
		return ""
	}
	return s.root
}

// FileInfo returns the regular file identity pinned at admission.
func (s *DeliverySource) FileInfo() os.FileInfo {
	if s == nil {
		return nil
	}
	return s.file
}

// Open opens the pinned file through os.OpenRoot and verifies both workspace
// root and file identity via os.SameFile.
func (s *DeliverySource) Open() (*os.Root, *os.File, os.FileInfo, error) {
	if s == nil {
		return nil, nil, nil, ErrDeliverySourceChanged
	}
	return s.open()
}

// Resolve re-verifies canonical identity and returns the resolved path for
// policy/error presentation. Delivered bytes are read only via open().
func (s *DeliverySource) Resolve() (string, error) {
	if s == nil {
		return "", ErrDeliverySourceChanged
	}
	full, err := JoinRoot(s.root, s.relPath)
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || canonical != s.canonical || !os.SameFile(s.file, info) {
		return "", ErrDeliverySourceChanged
	}
	return full, nil
}

func (s *DeliverySource) open() (*os.Root, *os.File, os.FileInfo, error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, nil, nil, err
	}
	reject := func(err error) (*os.Root, *os.File, os.FileInfo, error) {
		_ = root.Close()
		return nil, nil, nil, err
	}
	info, err := root.Stat(".")
	if err != nil {
		return reject(err)
	}
	if !os.SameFile(s.rootFile, info) {
		return reject(ErrDeliverySourceChanged)
	}
	file, err := root.Open(filepath.FromSlash(s.relPath))
	if err != nil {
		return reject(err)
	}
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(s.file, info) {
		_ = file.Close()
		if err == nil {
			err = ErrDeliverySourceChanged
		}
		return reject(err)
	}
	return root, file, info, nil
}

// ReadRange reads up to limit+1 bytes from offset using the rooted handle and
// confirms the file identity did not change during the read.
func (s *DeliverySource) ReadRange(ctx context.Context, offset, limit int64) ([]byte, os.FileInfo, error) {
	if s == nil {
		return nil, nil, ErrDeliverySourceChanged
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	root, file, before, err := s.open()
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	defer file.Close()
	if offset < 0 || offset > before.Size() {
		return nil, nil, errors.New("local preview offset is outside the file")
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return nil, nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, nil, err
	}
	after, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	current, err := root.Stat(filepath.FromSlash(s.relPath))
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(before, after) || !os.SameFile(before, current) ||
		before.Size() != after.Size() || before.Size() != current.Size() ||
		!before.ModTime().Equal(after.ModTime()) || !before.ModTime().Equal(current.ModTime()) ||
		before.Mode() != current.Mode() {
		return nil, nil, ErrDeliverySourceChanged
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return data, before, nil
}

// ReadBytes reads the full delivered file if it fits within limit bytes.
func (s *DeliverySource) ReadBytes(ctx context.Context, limit int64) ([]byte, error) {
	data, info, err := s.ReadRange(ctx, 0, limit)
	if err == nil && (int64(len(data)) > limit || info.Size() > limit) {
		return data, ErrDeliveryPreviewTooLarge
	}
	return data, err
}

// ReadTextPage reads one UTF-8 text preview page from offset.
func (s *DeliverySource) ReadTextPage(ctx context.Context, offset int64) (TextPage, error) {
	data, info, err := s.ReadRange(ctx, offset, TextPreviewLimit)
	if err != nil {
		return TextPage{}, err
	}
	overflow := len(data) > TextPreviewLimit
	if overflow {
		data = data[:TextPreviewLimit]
	}
	for _, b := range data {
		if b == 0 {
			return TextPage{}, ErrBinary
		}
	}
	if !utf8.Valid(data) && overflow {
		for n := 1; n < utf8.UTFMax && n <= len(data); n++ {
			prefix, tail := data[:len(data)-n], data[len(data)-n:]
			if !utf8.FullRune(tail) && utf8.Valid(prefix) {
				data = prefix
				break
			}
		}
	}
	if !utf8.Valid(data) {
		return TextPage{}, ErrBinary
	}
	next := offset + int64(len(data))
	return TextPage{
		Text:    string(data),
		Next:    next,
		EOF:     !overflow && next >= info.Size(),
		Version: fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano()),
	}, nil
}

// ReadTable reads and paginates a delivered spreadsheet/CSV file.
func (s *DeliverySource) ReadTable(ctx context.Context, request XLSXPageRequest) (*XLSXPage, error) {
	data, err := s.ReadBytes(ctx, 16<<20)
	if err != nil {
		return nil, err
	}
	return ReadNamedWorkbookBytesPage(ctx, s.relPath, data, request)
}

func (s *DeliverySource) probe() (os.FileInfo, error) {
	root, file, info, err := s.open()
	if err != nil {
		return nil, err
	}
	_ = file.Close()
	_ = root.Close()
	return info, nil
}

// Watch polls only this saved local file and invokes changed on identity,
// metadata, or reachability transitions until ctx is canceled.
func (s *DeliverySource) Watch(ctx context.Context, changed func()) error {
	if s == nil {
		return ErrDeliverySourceChanged
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	previous, previousErr := s.probe()
	// Re-read after establishing the baseline: the initial observer read may
	// have completed before this watcher goroutine started its first probe.
	if ctx.Err() == nil && changed != nil {
		changed()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			next, err := s.probe()
			changedState := (previousErr == nil) != (err == nil)
			if err == nil && previous != nil {
				changedState = changedState ||
					!os.SameFile(previous, next) ||
					previous.Size() != next.Size() ||
					!previous.ModTime().Equal(next.ModTime()) ||
					previous.Mode() != next.Mode()
			}
			if changedState && ctx.Err() == nil && changed != nil {
				changed()
			}
			previous, previousErr = next, err
		}
	}
}

func isOutsideRoot(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel)
}
