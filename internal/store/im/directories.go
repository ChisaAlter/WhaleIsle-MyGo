package im

import (
	"context"
	"errors"
	"strings"
	"time"
	"whaleisle/internal/dsh/api"
)

// DirectoryBrowseResult holds the outcome of StartDirectoryBrowse.
type DirectoryBrowseResult struct {
	Listing        *api.DirectoryListing
	Picked         string
	NativeFallback bool
	Err            error
}

// StartDirectoryBrowse queries the Host directory picker asynchronously with a
// 30-second timeout, handling native-picker and unreadable-path fallbacks in
// the store rather than the view package.
func (s *Store) StartDirectoryBrowse(path string, onDone func(DirectoryBrowseResult)) {
	if s == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		listing, err := s.ListDirectories(ctx, path)
		picked := ""
		nativeFallback := false
		if err != nil && strings.Contains(err.Error(), "directory-picker-unavailable") {
			nativeFallback = true
			picked, err = s.PickDirectory(ctx)
		}
		if err != nil && path != "" && strings.Contains(err.Error(), "directory-unreadable") {
			listing, err = s.ListDirectories(ctx, "")
		}
		res := DirectoryBrowseResult{
			Picked:         picked,
			NativeFallback: nativeFallback,
			Err:            err,
		}
		if err == nil && picked == "" && !nativeFallback {
			res.Listing = &listing
		}
		if onDone != nil {
			onDone(res)
		}
	}()
}

// Directory navigation uses the current Host's actual directory picker. It
// never scans the desktop filesystem or changes the application's workspace.
func (s *Store) ListDirectories(ctx context.Context, path string) (api.DirectoryListing, error) {
	s.mu.Lock()
	client, connLease := s.client, s.connLease
	s.mu.Unlock()
	var out api.DirectoryListing
	if client == nil {
		return out, errors.New("Host is not connected")
	}
	args := map[string]any{}
	if strings.TrimSpace(path) != "" {
		args["path"] = strings.TrimSpace(path)
	}
	err := client.Call(ctx, "directoryPicker/list", args, &out)
	s.mu.Lock()
	current := s.client == client && connLease.Valid()
	s.mu.Unlock()
	if !current {
		return api.DirectoryListing{}, errors.New("Host changed; reopen the directory picker")
	}
	return out, err
}

func (s *Store) PickDirectory(ctx context.Context) (string, error) {
	s.mu.Lock()
	client, connLease := s.client, s.connLease
	s.mu.Unlock()
	if client == nil {
		return "", errors.New("Host is not connected")
	}
	var out api.PickResult
	err := client.Call(ctx, "directoryPicker/pick", map[string]any{}, &out)
	s.mu.Lock()
	current := s.client == client && connLease.Valid()
	s.mu.Unlock()
	if !current {
		return "", errors.New("Host changed; reopen the directory picker")
	}
	return strings.TrimSpace(out), err
}
