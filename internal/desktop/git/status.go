package git

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// FileStatusCode is a lightweight single-byte Git status code for a
// workspace-relative file path.
type FileStatusCode byte

const (
	FileStatusNone      FileStatusCode = 0
	FileStatusUntracked FileStatusCode = 'U'
	FileStatusCopied    FileStatusCode = 'C'
	FileStatusRenamed   FileStatusCode = 'R'
	FileStatusAdded     FileStatusCode = 'A'
	FileStatusModified  FileStatusCode = 'M'
	FileStatusDeleted   FileStatusCode = 'D'
	FileStatusConflict  FileStatusCode = '!'
)

// RepositoryStatus is the local titlebar status. No fetch, account lookup or
// change-request request runs as part of a status refresh.
type RepositoryStatus struct {
	Branch, Upstream, DefaultBranch string
	IsRepo, Dirty, HasOrigin        bool
	HasUpstream, IsDefault          bool
	Ahead, Behind, AheadOfDefault   int
	AheadUnreliable                 bool
	Files                           map[string]FileStatusCode
}

// Equal reports whether s and other represent identical repository and
// file-level status.
func (s RepositoryStatus) Equal(other RepositoryStatus) bool {
	return s.Branch == other.Branch &&
		s.Upstream == other.Upstream &&
		s.DefaultBranch == other.DefaultBranch &&
		s.IsRepo == other.IsRepo &&
		s.Dirty == other.Dirty &&
		s.HasOrigin == other.HasOrigin &&
		s.HasUpstream == other.HasUpstream &&
		s.IsDefault == other.IsDefault &&
		s.Ahead == other.Ahead &&
		s.Behind == other.Behind &&
		s.AheadOfDefault == other.AheadOfDefault &&
		s.AheadUnreliable == other.AheadUnreliable &&
		maps.Equal(s.Files, other.Files)
}

func (s RepositoryStatus) CanPush() bool {
	return s.IsRepo && s.Branch != "" && s.Behind == 0 && (s.Ahead > 0 || s.AheadUnreliable) && (s.HasUpstream || s.HasOrigin)
}

func (s RepositoryStatus) CanCreatePR() bool {
	return s.IsRepo && s.Branch != "" && !s.Dirty && s.Behind == 0 && s.AheadOfDefault > 0 && (s.HasUpstream || s.HasOrigin)
}

type statusTextRunner func(ctx context.Context, args ...string) (string, error)

func parseRefInventory(out string) (exists map[string]bool, symrefs map[string]string) {
	exists = map[string]bool{}
	symrefs = map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 2 || fields[0] == "" {
			continue
		}
		exists[fields[0]] = true
		if fields[1] != "" {
			symrefs[fields[0]] = fields[1]
		}
	}
	return exists, symrefs
}

func statusStdoutText(ctx context.Context, root string, args ...string) (string, error) {
	out, err := stdoutReadExecRunner(ctx, root, "git", args...)
	return strings.TrimSpace(string(out)), err
}

func ReadRepositoryStatus(ctx context.Context, root string) (RepositoryStatus, error) {
	return readRepositoryStatus(ctx, root, func(ctx context.Context, args ...string) (string, error) {
		return statusStdoutText(ctx, root, args...)
	})
}

func readRepositoryStatus(ctx context.Context, root string, run statusTextRunner) (RepositoryStatus, error) {
	var status RepositoryStatus
	if cleanWorkspaceRoot(root) == "" {
		return status, ErrNotRepo
	}
	if ctx == nil {
		ctx = context.Background()
	}
	porcelain, err := run(ctx, "status", "--porcelain=v2", "--branch", "-uall", "-z")
	if err != nil {
		if ctx.Err() != nil {
			return status, ctx.Err()
		}
		inside, insideErr := run(ctx, "rev-parse", "--is-inside-work-tree")
		if ctx.Err() != nil {
			return status, ctx.Err()
		}
		if insideErr != nil || inside != "true" {
			return status, ErrNotRepo
		}
		status.IsRepo = true
		return status, err
	}
	status.IsRepo = true
	parsePorcelainV2Status(&status, porcelain, workspaceRepoPrefix(root))
	if ctx.Err() != nil {
		return status, ctx.Err()
	}

	var (
		remotesText string
		refsText    string
		configured  string
		wg          sync.WaitGroup
	)
	prefetchMergeBase := status.Branch != "" && !status.HasUpstream
	wg.Add(2)
	go func() {
		defer wg.Done()
		remotesText, _ = run(ctx, "remote")
	}()
	go func() {
		defer wg.Done()
		refsText, _ = run(ctx, "for-each-ref", "--format=%(refname)%09%(symref)%09.", "refs/heads", "refs/remotes")
	}()
	if prefetchMergeBase {
		wg.Add(1)
		go func() {
			defer wg.Done()
			configured, _ = run(ctx, "config", "--get", "branch."+status.Branch+".gh-merge-base")
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return status, err
	}

	remotes := strings.Fields(remotesText)
	primary := ""
	if len(remotes) > 0 {
		primary = remotes[0]
	}
	for _, remote := range remotes {
		if remote == "origin" {
			status.HasOrigin, primary = true, remote
		}
	}
	exists, symrefs := parseRefInventory(refsText)
	defaultBranch := func(remote string) string {
		if remote != "" {
			if ref, ok := symrefs["refs/remotes/"+remote+"/HEAD"]; ok {
				return strings.TrimPrefix(ref, "refs/remotes/"+remote+"/")
			}
		}
		for _, candidate := range []string{"main", "master"} {
			if exists["refs/heads/"+candidate] {
				return candidate
			}
		}
		return ""
	}
	if status.HasOrigin {
		status.DefaultBranch = defaultBranch(primary)
	} else {
		status.DefaultBranch = defaultBranch("")
	}
	status.IsDefault = status.Branch != "" && (status.Branch == status.DefaultBranch || (status.DefaultBranch == "" && (status.Branch == "main" || status.Branch == "master")))
	if status.Branch != "" && (!status.IsDefault || !status.HasUpstream) {
		if !prefetchMergeBase {
			configured, _ = run(ctx, "config", "--get", "branch."+status.Branch+".gh-merge-base")
			if err := ctx.Err(); err != nil {
				return status, err
			}
		}
		baseDefault := status.DefaultBranch
		if !status.HasOrigin && primary != "" {
			baseDefault = defaultBranch(primary)
		}
		base := ""
		for _, candidate := range []string{configured, baseDefault, "main", "master"} {
			candidate = strings.TrimPrefix(candidate, "origin/")
			if primary != "" {
				candidate = strings.TrimPrefix(candidate, primary+"/")
			}
			if candidate == "" || candidate == status.Branch {
				continue
			}
			if primary != "" && exists["refs/remotes/"+primary+"/"+candidate] {
				base = primary + "/" + candidate
				break
			}
			if exists["refs/heads/"+candidate] {
				base = candidate
				break
			}
		}
		count := 0
		if base != "" {
			if rangeSpec, ok := safeRevisionRange(base + "..HEAD"); !ok {
				status.AheadUnreliable = true
			} else {
				value, e := run(ctx, "rev-list", "--count", "--end-of-options", rangeSpec)
				count, err = strconv.Atoi(value)
				status.AheadUnreliable = e != nil || err != nil
				count = max(0, count)
			}
		}
		if !status.HasUpstream {
			status.Ahead, status.Behind = count, 0
		}
		if !status.IsDefault {
			status.AheadOfDefault = count
		}
	}
	if err := ctx.Err(); err != nil {
		return status, err
	}
	return status, nil
}

func workspaceRepoPrefix(root string) string {
	clean := cleanWorkspaceRoot(root)
	if clean == "" {
		return ""
	}
	abs, err := filepath.Abs(clean)
	if err != nil {
		return ""
	}
	dir := abs
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			if dir == abs {
				return ""
			}
			rel, relErr := filepath.Rel(dir, abs)
			if relErr != nil || rel == "." || strings.HasPrefix(rel, "..") {
				return ""
			}
			return strings.TrimSuffix(filepath.ToSlash(rel), "/") + "/"
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func fileStatusPriority(code FileStatusCode) int {
	switch code {
	case FileStatusConflict:
		return 7
	case FileStatusDeleted:
		return 6
	case FileStatusModified:
		return 5
	case FileStatusAdded:
		return 4
	case FileStatusRenamed:
		return 3
	case FileStatusCopied:
		return 2
	case FileStatusUntracked:
		return 1
	default:
		return 0
	}
}

func porcelainByteStatus(b byte) FileStatusCode {
	switch b {
	case 'U':
		return FileStatusConflict
	case 'D':
		return FileStatusDeleted
	case 'M', 'T':
		return FileStatusModified
	case 'A':
		return FileStatusAdded
	case 'R':
		return FileStatusRenamed
	case 'C':
		return FileStatusCopied
	case '?':
		return FileStatusUntracked
	default:
		return FileStatusNone
	}
}

func porcelainXYStatus(xy string) FileStatusCode {
	if len(xy) < 2 {
		return FileStatusNone
	}
	x := porcelainByteStatus(xy[0])
	y := porcelainByteStatus(xy[1])
	if fileStatusPriority(y) > fileStatusPriority(x) {
		return y
	}
	return x
}

func recordFileStatus(files *map[string]FileStatusCode, rawPath, repoPrefix string, code FileStatusCode) {
	if code == FileStatusNone {
		return
	}
	p := strings.TrimPrefix(filepath.ToSlash(rawPath), "./")
	if repoPrefix != "" {
		if !strings.HasPrefix(p, repoPrefix) {
			return
		}
		p = strings.TrimPrefix(p, repoPrefix)
	}
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return
	}
	if *files == nil {
		*files = map[string]FileStatusCode{}
	}
	if prev, ok := (*files)[p]; !ok || fileStatusPriority(code) > fileStatusPriority(prev) {
		(*files)[p] = code
	}
}

func parsePorcelainV2Status(status *RepositoryStatus, porcelain, repoPrefix string) {
	nulDelimited := strings.ContainsRune(porcelain, 0)
	var records []string
	if nulDelimited {
		records = strings.Split(porcelain, "\x00")
	} else {
		records = strings.Split(porcelain, "\n")
	}
	sawCounts := false
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if !nulDelimited {
			rec = strings.TrimSuffix(rec, "\r")
		}
		if rec == "" {
			continue
		}
		switch {
		case strings.HasPrefix(rec, "# branch.head "):
			name := strings.TrimSpace(strings.TrimPrefix(rec, "# branch.head "))
			if !strings.HasPrefix(name, "(") {
				status.Branch = name
			}
		case strings.HasPrefix(rec, "# branch.upstream "):
			status.Upstream = strings.TrimSpace(strings.TrimPrefix(rec, "# branch.upstream "))
		case strings.HasPrefix(rec, "# branch.ab "):
			counts := strings.Fields(strings.TrimPrefix(rec, "# branch.ab "))
			if len(counts) == 2 {
				status.Ahead, _ = strconv.Atoi(strings.TrimPrefix(counts[0], "+"))
				status.Behind, _ = strconv.Atoi(strings.TrimPrefix(counts[1], "-"))
				sawCounts = true
			}
		case strings.HasPrefix(rec, "#"):
			continue
		case strings.HasPrefix(rec, "1 "):
			status.Dirty = true
			parts := strings.SplitN(rec, " ", 9)
			if len(parts) == 9 {
				recordFileStatus(&status.Files, parts[8], repoPrefix, porcelainXYStatus(parts[1]))
			}
		case strings.HasPrefix(rec, "2 "):
			status.Dirty = true
			parts := strings.SplitN(rec, " ", 10)
			if len(parts) == 10 {
				pathPart := parts[9]
				if nulDelimited {
					// In -z mode, the original path follows as the next NUL-delimited record.
					i++
				} else if tab := strings.IndexByte(pathPart, '\t'); tab >= 0 {
					pathPart = pathPart[:tab]
				}
				recordFileStatus(&status.Files, pathPart, repoPrefix, porcelainXYStatus(parts[1]))
			}
		case strings.HasPrefix(rec, "u "):
			status.Dirty = true
			parts := strings.SplitN(rec, " ", 11)
			if len(parts) == 11 {
				recordFileStatus(&status.Files, parts[10], repoPrefix, FileStatusConflict)
			}
		case strings.HasPrefix(rec, "? "):
			status.Dirty = true
			recordFileStatus(&status.Files, rec[2:], repoPrefix, FileStatusUntracked)
		case strings.HasPrefix(rec, "! "):
			// Ignored entries do not mark the repository dirty.
		default:
			status.Dirty = true
		}
	}
	status.HasUpstream = status.Upstream != "" && sawCounts
}
