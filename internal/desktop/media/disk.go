package media

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"whaleisle/internal/rootio"
)

// diskCache keeps rasterised outputs (PNG bytes) under dir/<2 hex>/<hex>.png
// within a byte budget, least recently used first out: a hit refreshes the
// file's modification time, and pruning removes the oldest files.
type diskCache struct {
	dir    string
	root   *os.Root
	budget int64

	mu       sync.Mutex
	scanned  bool
	total    int64
	accessed map[string]time.Time
}

func newDiskCache(dir string, budget int64) *diskCache {
	return &diskCache{dir: dir, budget: budget}
}

func newDiskCacheInRoot(dir string, root *os.Root, budget int64) *diskCache {
	return &diskCache{dir: dir, root: root, budget: budget}
}

func (d *diskCache) path(name string) string {
	return filepath.Join(d.dir, name[:2], name+".png")
}

func (d *diskCache) get(name string) []byte {
	if d == nil || len(name) < 3 {
		return nil
	}
	if d.root != nil {
		shardRoot, err := rootio.StepIntoVerifiedSubdir(d.root, name[:2], false, 0o700)
		if err != nil {
			return nil
		}
		defer shardRoot.Close()
		leafName := name + ".png"
		writable := true
		f, err := rootio.OpenVerifiedExclusiveRegularLeaf(shardRoot, leafName, os.O_RDWR, 0)
		if err != nil && (errors.Is(err, fs.ErrPermission) || isReadOnlyFSError(err)) {
			writable = false
			f, err = rootio.OpenVerifiedExclusiveRegularLeaf(shardRoot, leafName, os.O_RDONLY, 0)
		}
		if err != nil {
			return nil
		}
		data, readErr := io.ReadAll(f)
		if readErr == nil {
			now := time.Now()
			if !writable || rootio.SetOpenFileTimes(f, now, now) != nil {
				d.mu.Lock()
				if d.accessed == nil {
					d.accessed = map[string]time.Time{}
				}
				d.accessed[name[:2]+"/"+leafName] = now
				d.mu.Unlock()
			}
		}
		_ = f.Close()
		if readErr != nil {
			return nil
		}
		return data
	}
	p := d.path(name)
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now)
	return data
}

func (d *diskCache) put(name string, data []byte) {
	if d == nil || len(name) < 3 || int64(len(data)) > d.budget/4 {
		return
	}
	if d.root != nil {
		shardRoot, err := rootio.StepIntoVerifiedSubdir(d.root, name[:2], true, 0o700)
		if err != nil {
			return
		}
		wErr := rootio.WriteFileAtomic(shardRoot, name+".png", data, 0o600)
		_ = shardRoot.Close()
		if wErr != nil {
			return
		}
	} else {
		p := d.path(name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return
		}
		tmp, err := os.CreateTemp(filepath.Dir(p), ".media-*")
		if err != nil {
			return
		}
		_, werr := tmp.Write(data)
		cerr := tmp.Close()
		if werr != nil || cerr != nil || os.Rename(tmp.Name(), p) != nil {
			_ = os.Remove(tmp.Name())
			return
		}
	}
	d.mu.Lock()
	d.total += int64(len(data))
	over := !d.scanned || d.total > d.budget
	d.mu.Unlock()
	if over {
		d.prune()
	}
}

// prune measures the cache and removes the least recently used files until
// it fits. Only files this cache names (.png, .media-* leftovers) are touched.
func (d *diskCache) prune() {
	type file struct {
		path  string
		shard string
		name  string
		size  int64
		mod   time.Time
	}
	var files []file
	var total int64
	if d.root != nil {
		rf, err := d.root.Open(".")
		if err != nil {
			return
		}
		entries, err := rf.ReadDir(-1)
		_ = rf.Close()
		if err != nil {
			return
		}
		for _, shard := range entries {
			if !shard.IsDir() || shard.Type()&os.ModeSymlink != 0 || len(shard.Name()) != 2 {
				continue
			}
			sr, err := rootio.StepIntoVerifiedSubdir(d.root, shard.Name(), false, 0o700)
			if err != nil {
				continue
			}
			sf, sErr := sr.Open(".")
			var items []os.DirEntry
			if sErr == nil {
				items, err = sf.ReadDir(-1)
				_ = sf.Close()
			} else {
				err = sErr
			}
			if err != nil {
				_ = sr.Close()
				continue
			}
			for _, item := range items {
				name := item.Name()
				if item.IsDir() || item.Type()&os.ModeSymlink != 0 || !(strings.HasSuffix(name, ".png") || strings.HasPrefix(name, ".media-")) {
					continue
				}
				info, err := item.Info()
				if err != nil || !info.Mode().IsRegular() {
					continue
				}
				if strings.HasPrefix(name, ".media-") && time.Since(info.ModTime()) > time.Hour {
					_ = sr.Remove(name)
					continue
				}
				modTime := info.ModTime()
				d.mu.Lock()
				if tAcc, ok := d.accessed[shard.Name()+"/"+name]; ok && tAcc.After(modTime) {
					modTime = tAcc
				}
				d.mu.Unlock()
				files = append(files, file{shard: shard.Name(), name: name, size: info.Size(), mod: modTime})
				total += info.Size()
			}
			_ = sr.Close()
		}
		sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
		for _, f := range files {
			if total <= d.budget*9/10 {
				break
			}
			sr, err := rootio.StepIntoVerifiedSubdir(d.root, f.shard, false, 0o700)
			if err != nil {
				continue
			}
			rmErr := sr.Remove(f.name)
			_ = sr.Close()
			if rmErr == nil {
				d.mu.Lock()
				delete(d.accessed, f.shard+"/"+f.name)
				d.mu.Unlock()
				total -= f.size
			}
		}
		d.mu.Lock()
		d.scanned, d.total = true, total
		d.mu.Unlock()
		return
	}
	entries, err := os.ReadDir(d.dir)
	if err != nil {
		return
	}
	for _, shard := range entries {
		if !shard.IsDir() || len(shard.Name()) != 2 {
			continue
		}
		dir := filepath.Join(d.dir, shard.Name())
		items, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, item := range items {
			name := item.Name()
			if item.IsDir() || item.Type()&os.ModeSymlink != 0 || !(strings.HasSuffix(name, ".png") || strings.HasPrefix(name, ".media-")) {
				continue
			}
			info, err := item.Info()
			if err != nil {
				continue
			}
			if strings.HasPrefix(name, ".media-") && time.Since(info.ModTime()) > time.Hour {
				_ = os.Remove(filepath.Join(dir, name))
				continue
			}
			files = append(files, file{path: filepath.Join(dir, name), size: info.Size(), mod: info.ModTime()})
			total += info.Size()
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for _, f := range files {
		if total <= d.budget*9/10 {
			break
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
	}
	d.mu.Lock()
	d.scanned, d.total = true, total
	d.mu.Unlock()
}
