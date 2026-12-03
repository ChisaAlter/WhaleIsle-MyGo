// The installer runs its own embedded helper from $PLUGINSDIR, never an old
// installation executable. The graph stores only vendor-relative targets.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

type linkSpec struct {
	Target string `json:"target"`
	Kind   string `json:"kind"`
}
type graph struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Files         map[string]string   `json:"files"`
	Links         map[string]linkSpec `json:"links"`
}

func within(root, target string) bool {
	relative, err := filepath.Rel(root, target)
	return err == nil && !filepath.IsAbs(relative) && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
func child(root, relative string) (string, error) {
	if relative == "" || strings.ContainsAny(relative, "\\:<>\"|?*\r\n\x00") || filepath.IsAbs(relative) {
		return "", errors.New("unsafe runtime graph path")
	}
	for _, part := range strings.Split(relative, "/") {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return "", errors.New("unsafe runtime graph component")
		}
		name := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if name == "CON" || name == "PRN" || name == "AUX" || name == "NUL" || len(name) == 4 && (strings.HasPrefix(name, "COM") || strings.HasPrefix(name, "LPT")) && name[3] >= '1' && name[3] <= '9' {
			return "", errors.New("reserved runtime graph component")
		}
	}
	result := filepath.Join(root, filepath.FromSlash(relative))
	if result == root || !within(root, result) {
		return "", errors.New("runtime graph path escapes root")
	}
	return result, nil
}
func isLink(info os.FileInfo) bool { return info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 }
func ordinaryParents(root, filename string, include bool) error {
	return checkParents(root, filename, include, false)
}
func checkParents(root, filename string, include, allowMissing bool) error {
	current := filepath.Dir(filename)
	if include {
		current = filename
	}
	for {
		if !within(root, current) {
			return errors.New("runtime ancestor escapes root")
		}
		info, err := os.Lstat(current)
		if err != nil && !(allowMissing && os.IsNotExist(err)) {
			return err
		}
		if err == nil {
			_, reparse, tagErr := runtimeReparseTag(current)
			if tagErr != nil {
				return tagErr
			}
			if reparse || !info.IsDir() {
				return fmt.Errorf("redirected runtime ancestor: %s", current)
			}
		}
		if strings.EqualFold(current, root) {
			return nil
		}
		current = filepath.Dir(current)
	}
}
func load(root string) (graph, error) {
	var g graph
	absolute, err := filepath.Abs(root)
	if err != nil {
		return g, err
	}
	root = absolute
	if err = ordinaryParents(filepath.VolumeName(root)+string(filepath.Separator), root, true); err != nil {
		return g, err
	}
	filename := filepath.Join(root, "runtime-graph.json")
	info, err := os.Lstat(filename)
	if err != nil {
		return g, err
	}
	_, reparse, tagErr := runtimeReparseTag(filename)
	if tagErr != nil {
		return g, tagErr
	}
	if reparse || !info.Mode().IsRegular() || info.Size() > 64<<20 {
		return g, errors.New("invalid runtime graph file")
	}
	file, err := os.Open(filename)
	if err != nil {
		return g, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&g); err != nil {
		return g, err
	}
	if g.SchemaVersion != 1 || g.Files == nil || g.Links == nil || len(g.Files) > 500000 || len(g.Links) > 50000 {
		return g, errors.New("unsupported runtime graph")
	}
	seen := map[string]bool{}
	for name, digest := range g.Files {
		if _, err = child(root, name); err != nil {
			return g, err
		}
		if seen[strings.ToLower(name)] {
			return g, errors.New("duplicate runtime graph path")
		}
		seen[strings.ToLower(name)] = true
		bytes, e := hex.DecodeString(digest)
		if e != nil || len(bytes) != 32 {
			return g, errors.New("invalid runtime graph hash")
		}
	}
	for name, spec := range g.Links {
		origin, e := child(root, name)
		if e != nil {
			return g, e
		}
		target, e := child(root, spec.Target)
		if e != nil {
			return g, e
		}
		if spec.Kind != "directory" && spec.Kind != "file" || within(target, origin) || within(origin, target) {
			return g, errors.New("invalid self/ancestor runtime link")
		}
		if seen[strings.ToLower(name)] {
			return g, errors.New("duplicate runtime graph path")
		}
		seen[strings.ToLower(name)] = true
	}
	for name := range g.Links {
		for parent := filepath.ToSlash(filepath.Dir(filepath.FromSlash(name))); parent != "."; parent = filepath.ToSlash(filepath.Dir(filepath.FromSlash(parent))) {
			if _, ok := g.Links[parent]; ok {
				return g, errors.New("link has redirected declared ancestor")
			}
		}
	}
	return g, nil
}

var digestFn = digest

func digest(filename string) (string, error) {
	f, err := os.Open(filename)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hasLegacyPhoneRuntime(g graph) bool {
	for name := range g.Files {
		if strings.HasPrefix(strings.ToLower(name), "dshd-remote/") {
			return true
		}
	}
	for name := range g.Links {
		if strings.HasPrefix(strings.ToLower(name), "dshd-remote/") {
			return true
		}
	}
	return false
}

func isExemptUntrackedFile(name string, legacyPhone bool) bool {
	if name == "runtime-graph.json" {
		return true
	}
	return legacyPhone && strings.EqualFold(name, "dshd-remote/debug.log")
}

type verifyItem struct {
	name, filename, expected string
}

// preflight checks the graph's structure before any mutation. full keeps the
// per-file SHA-256 pass for verify; requireLinks makes a missing alias an
// error; tolerateGone is detach's partial-cleanup retry: only it lets an
// already-absent alias stand for possibly-removed targets and parent
// subtrees. Every other command still checks the target's ancestors and the
// physical target itself, so a half-deleted tree can never pass check or be
// half-relinked by restore.
func preflight(root string, g graph, full, requireLinks, tolerateGone bool) error {
	for name, spec := range g.Links {
		origin, _ := child(root, name)
		target, _ := child(root, spec.Target)
		if err := checkParents(root, origin, false, tolerateGone); err != nil {
			return err
		}
		existing, originErr := os.Lstat(origin)
		if originErr != nil && !os.IsNotExist(originErr) {
			return originErr
		}
		if tolerateGone && os.IsNotExist(originErr) {
			if err := checkParents(root, target, false, true); err != nil {
				return err
			}
			continue
		}
		if err := ordinaryParents(root, target, false); err != nil {
			return err
		}
		info, err := os.Lstat(target)
		if err != nil {
			return err
		}
		_, reparse, tagErr := runtimeReparseTag(target)
		if tagErr != nil {
			return tagErr
		}
		if reparse || (spec.Kind == "directory") != info.IsDir() {
			return fmt.Errorf("runtime link target is not physical: %s", name)
		}
		err = originErr
		if os.IsNotExist(err) {
			if requireLinks {
				return fmt.Errorf("runtime link missing: %s", name)
			}
			continue
		}
		if err != nil {
			return err
		}
		tag, reparse, tagErr := runtimeReparseTag(origin)
		if tagErr != nil {
			return tagErr
		}
		if spec.Kind == "file" {
			if reparse || !existing.Mode().IsRegular() {
				return errors.New("invalid runtime file alias")
			}
			same, err := os.Stat(target)
			if err != nil || !os.SameFile(existing, same) {
				return errors.New("runtime file alias changed")
			}
			continue
		}
		if !reparse || tag != 0xA0000003 {
			return fmt.Errorf("refuse non-junction runtime alias: %s", name)
		}
		resolved, err := resolveDirectoryLink(origin)
		if err != nil || !strings.EqualFold(resolved, target) {
			return fmt.Errorf("runtime link target changed: %s resolved=%q expected=%q: %v", name, resolved, target, err)
		}
	}
	legacyPhone := hasLegacyPhoneRuntime(g)
	var seenFiles map[string]bool
	var verifyQueue []verifyItem
	if full {
		seenFiles = make(map[string]bool, len(g.Files))
		verifyQueue = make([]verifyItem, 0, len(g.Files))
	}
	// Scan physical entries only. An unlisted link blocks the entire operation
	// before even one declared junction is removed or created.
	err := filepath.WalkDir(root, func(filename string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if filename == root {
			return nil
		}
		name, _ := filepath.Rel(root, filename)
		name = filepath.ToSlash(name)
		info, err := os.Lstat(filename)
		if err != nil {
			return err
		}
		_, reparse, tagErr := runtimeReparseTag(filename)
		if tagErr != nil {
			return tagErr
		}
		if reparse {
			if _, ok := g.Links[name]; !ok {
				return fmt.Errorf("unknown runtime reparse point: %s", name)
			}
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported runtime entry: %s", name)
		}
		if info.Mode().IsRegular() && full {
			if alias, ok := g.Links[name]; ok && alias.Kind == "file" {
				return nil
			}
			expected, inFiles := g.Files[name]
			if !inFiles {
				if isExemptUntrackedFile(name, legacyPhone) {
					return nil
				}
				return fmt.Errorf("untracked runtime file: %s", name)
			}
			seenFiles[name] = true
			verifyQueue = append(verifyQueue, verifyItem{name: name, filename: filename, expected: expected})
		}
		return nil
	})
	if err != nil {
		return err
	}
	if full {
		if err := verifyFileDigests(verifyQueue); err != nil {
			return err
		}
		if len(seenFiles) != len(g.Files) {
			missing := make([]string, 0, len(g.Files)-len(seenFiles))
			for name := range g.Files {
				if !seenFiles[name] {
					missing = append(missing, name)
				}
			}
			sort.Strings(missing)
			first := missing[0]
			filename, _ := child(root, first)
			if err := ordinaryParents(root, filename, false); err != nil {
				return err
			}
			return fmt.Errorf("runtime file missing or changed: %s", first)
		}
	}
	return nil
}

func verifyFileDigests(items []verifyItem) error {
	if len(items) == 0 {
		return nil
	}
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > 8 {
		workers = 8
	}
	if len(items) < workers {
		workers = len(items)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errs := make([]error, len(items))
	jobs := make(chan int, workers*2)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				item := items[idx]
				actual, err := digestFn(item.filename)
				if err != nil || actual != item.expected {
					errs[idx] = fmt.Errorf("runtime file changed: %s", item.name)
					cancel()
					return
				}
			}
		}()
	}
enqueue:
	for i := range items {
		select {
		case <-ctx.Done():
			break enqueue
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
func operate(command, root string) error {
	if strings.HasPrefix(root, `\\?\UNC\`) {
		root = `\\` + strings.TrimPrefix(root, `\\?\UNC\`)
	} else {
		root = strings.TrimPrefix(root, `\\?\`)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	g, err := load(root)
	if err != nil {
		return err
	}
	root, err = resolveDirectoryLink(root)
	if err != nil {
		return err
	}
	// Restore runs against the tree the installer has just written from its own
	// verified include, and it must create the missing links before they exist.
	// Checking every payload digest there made the step cost the whole 1.1 GB
	// before the first link appeared, which is the one part of promotion whose
	// work grows with payload size. Structure is checked for every command;
	// content is verified by verify, which the upgrade and uninstall paths run.
	if err = preflight(root, g, command == "verify", command == "verify", command == "detach"); err != nil {
		return err
	}
	if command == "verify" || command == "check" {
		return nil
	}
	if command != "restore" && command != "detach" {
		return errors.New("expected verify, check, restore or detach")
	}
	names := make([]string, 0, len(g.Links))
	for name := range g.Links {
		names = append(names, name)
	}
	sort.Strings(names)
	created := []string{}
	detached := []string{}
	restoreDetached := func() error {
		for _, previous := range detached {
			spec := g.Links[previous]
			origin, _ := child(root, previous)
			target, _ := child(root, spec.Target)
			var restoreErr error
			if spec.Kind == "directory" {
				restoreErr = createDirectoryLink(target, origin)
			} else {
				restoreErr = os.Link(target, origin)
			}
			if restoreErr != nil {
				return fmt.Errorf("cannot restore detached runtime link %s: %w", previous, restoreErr)
			}
		}
		return nil
	}
	for _, name := range names {
		spec := g.Links[name]
		origin, _ := child(root, name)
		target, _ := child(root, spec.Target)
		_, err := os.Lstat(origin)
		if command == "detach" {
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return errors.Join(err, restoreDetached())
			}
			if spec.Kind == "directory" {
				err = removeDirectoryLink(origin)
			} else {
				err = os.Remove(origin)
			}
			if err != nil {
				return errors.Join(err, restoreDetached())
			}
			detached = append(detached, name)
			continue
		}
		if err == nil {
			continue
		}
		if !os.IsNotExist(err) {
			return err
		}
		if spec.Kind == "directory" {
			err = createDirectoryLink(target, origin)
		} else {
			err = os.Link(target, origin)
		}
		if err != nil {
			for i := len(created) - 1; i >= 0; i-- {
				previous := created[i]
				if g.Links[previous].Kind == "directory" {
					_ = removeDirectoryLink(filepath.Join(root, filepath.FromSlash(previous)))
				} else {
					_ = os.Remove(filepath.Join(root, filepath.FromSlash(previous)))
				}
			}
			return err
		}
		created = append(created, name)
	}
	return nil
}
func main() {
	os.Exit(run(os.Args))
}

// The installer runs this helper from $PLUGINSDIR during a silent install, where
// a failed exit and a helper that never started look identical from outside.
// The optional fourth argument is that trace file: the entry line proves the
// process ran, and the outcome line records why it stopped.
func run(args []string) int {
	if len(args) != 3 && len(args) != 4 {
		return 2
	}
	trace := ""
	if len(args) == 4 {
		trace = args[3]
	}
	appendTrace(trace, fmt.Sprintf("%s entry %s", args[1], args[2]))
	if err := operate(args[1], args[2]); err != nil {
		appendTrace(trace, fmt.Sprintf("%s failed %s: %v", args[1], args[2], err))
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	appendTrace(trace, fmt.Sprintf("%s done %s", args[1], args[2]))
	return 0
}

func appendTrace(filename, line string) {
	if filename == "" {
		return
	}
	file, err := os.OpenFile(filename, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = file.WriteString(line + "\n")
}
