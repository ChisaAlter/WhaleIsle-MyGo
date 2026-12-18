package git

import (
	"context"
	"strconv"
	"strings"
	"sync"
)

// RepositoryStatus is the local titlebar status. No fetch, account lookup or
// change-request request runs as part of a status refresh.
type RepositoryStatus struct {
	Branch, Upstream, DefaultBranch string
	IsRepo, Dirty, HasOrigin        bool
	HasUpstream, IsDefault          bool
	Ahead, Behind, AheadOfDefault   int
	AheadUnreliable                 bool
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
	porcelain, err := run(ctx, "status", "--porcelain=v2", "--branch")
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
	sawCounts := false
	for _, line := range strings.Split(porcelain, "\n") {
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			name := strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
			if !strings.HasPrefix(name, "(") {
				status.Branch = name
			}
		case strings.HasPrefix(line, "# branch.upstream "):
			status.Upstream = strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
		case strings.HasPrefix(line, "# branch.ab "):
			counts := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
			if len(counts) == 2 {
				status.Ahead, _ = strconv.Atoi(strings.TrimPrefix(counts[0], "+"))
				status.Behind, _ = strconv.Atoi(strings.TrimPrefix(counts[1], "-"))
				sawCounts = true
			}
		case line != "" && !strings.HasPrefix(line, "#"):
			status.Dirty = true
		}
	}
	status.HasUpstream = status.Upstream != "" && sawCounts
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
