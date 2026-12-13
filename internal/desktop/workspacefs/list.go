package workspacefs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"whaleisle/internal/processutil"
)

// ListWorkspaceDir lists authorized immediate children. Dotfiles are visible;
// .git and gitignored entries follow the original desktop workspace contract.
// Symbolic-link directories are never traversed by the recursive index.
func ListWorkspaceDir(ctx context.Context, root, rel string) ([]Entry, error) {
	listed, err := listWorkspaceDirs(ctx, root, []string{rel})
	if err != nil {
		return nil, err
	}
	return listed[0], nil
}

// listWorkspaceDirs lists several directories with a single gitignore query.
// Whether a path is ignored depends only on the path, so asking about the
// children of many directories at once answers exactly what one query per
// directory would; the recursive index used to start one git process for each
// directory of the tree, which took half a minute on a few hundred of them.
func listWorkspaceDirs(ctx context.Context, root string, rels []string) ([][]Entry, error) {
	return listWorkspaceDirsWithOptions(ctx, root, rels, true, true, nil)
}

func listWorkspaceDirsWithOptions(ctx context.Context, root string, rels []string, includeHidden, respectGitignore bool, excluded []string) ([][]Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	read := make([][]os.DirEntry, len(rels))
	var paths []string
	for i, rel := range rels {
		dir, err := JoinRoot(root, rel)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		read[i] = entries
		if respectGitignore {
			for _, entry := range entries {
				name := entry.Name()
				if strings.EqualFold(name, ".git") {
					continue
				}
				if !includeHidden && strings.HasPrefix(name, ".") {
					continue
				}
				p := filepath.ToSlash(filepath.Join(rel, name))
				if isExcludedSearchPath(p, name, excluded) {
					continue
				}
				paths = append(paths, p)
			}
		}
	}
	var ignored map[string]bool
	if respectGitignore {
		var err error
		ignored, err = gitIgnoredPaths(ctx, root, paths)
		if err != nil {
			return nil, err
		}
	}
	out := make([][]Entry, len(rels))
	for i, rel := range rels {
		list := make([]Entry, 0, len(read[i]))
		for _, entry := range read[i] {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name := entry.Name()
			if strings.EqualFold(name, ".git") {
				continue
			}
			if !includeHidden && strings.HasPrefix(name, ".") {
				continue
			}
			path := filepath.ToSlash(filepath.Join(rel, name))
			if isExcludedSearchPath(path, name, excluded) || ignored[path] {
				continue
			}
			// Keep normal internal links visible as files, but never expose escape or
			// metadata aliases. Entry.IsDir deliberately does not follow symlinks.
			if entry.Type()&os.ModeSymlink != 0 {
				if _, err := JoinRoot(root, path); err != nil {
					continue
				}
			}
			list = append(list, Entry{Name: name, IsDir: entry.IsDir()})
		}
		sort.Slice(list, func(a, b int) bool {
			if list[a].IsDir != list[b].IsDir {
				return list[a].IsDir
			}
			return strings.ToLower(list[a].Name) < strings.ToLower(list[b].Name)
		})
		out[i] = list
	}
	return out, nil
}

func isExcludedSearchPath(rel, name string, excluded []string) bool {
	if len(excluded) == 0 {
		return false
	}
	for _, rule := range excluded {
		if rule == "" {
			continue
		}
		if !strings.Contains(rule, "/") {
			if name == rule {
				return true
			}
			continue
		}
		if rel == rule || strings.HasPrefix(rel, rule+"/") {
			return true
		}
	}
	return false
}

func gitIgnoreChildEnv() []string {
	var env []string
	for _, value := range os.Environ() {
		key := strings.ToUpper(strings.SplitN(value, "=", 2)[0])
		if strings.HasPrefix(key, "NPM_CONFIG_ELECTRON") ||
			strings.HasPrefix(key, "GIT_CONFIG_KEY_") ||
			strings.HasPrefix(key, "GIT_CONFIG_VALUE_") {
			continue
		}
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_CEILING_DIRECTORIES", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS",
			"GIT_OPTIONAL_LOCKS", "GIT_TERMINAL_PROMPT", "GIT_ASKPASS", "GCM_INTERACTIVE", "SSH_ASKPASS", "SSH_ASKPASS_REQUIRE", "LC_ALL":
			continue
		}
		env = append(env, value)
	}
	return append(env,
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"GCM_INTERACTIVE=never",
		"SSH_ASKPASS=",
		"SSH_ASKPASS_REQUIRE=never",
		"LC_ALL=C",
	)
}

func gitIgnoredPaths(ctx context.Context, root string, paths []string) (map[string]bool, error) {
	ignored := map[string]bool{}
	if len(paths) == 0 {
		return ignored, nil
	}
	command := processutil.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "-C", root, "check-ignore", "--no-index", "--stdin", "-z")
	processutil.Background(command)
	command.Env = gitIgnoreChildEnv()
	command.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	output, err := command.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		// Git missing, non-repository and unsupported Git all fall back to the
		// unfiltered listing, as the original workspace implementation does.
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return ignored, nil
		}
	}
	for _, path := range strings.Split(string(output), "\x00") {
		if path != "" {
			ignored[path] = true
		}
	}
	return ignored, nil
}
