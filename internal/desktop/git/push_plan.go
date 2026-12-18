package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// PushPlan binds the explicit review to a branch, destination and one push URL.
type PushPlan struct {
	Branch, Remote, Target, URL string
	DefaultBranch               bool
}

func PreparePush(root string) (PushPlan, error) {
	return PreparePushContext(context.Background(), root)
}

func PreparePushContext(ctx context.Context, root string) (PushPlan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	branch, err := localReadCommandContext(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || branch == "" {
		if ctx.Err() != nil {
			return PushPlan{}, ctx.Err()
		}
		return PushPlan{}, errors.New("cannot push from detached HEAD")
	}
	return preparePushBranchContext(ctx, root, branch)
}

// PreparePushForNewBranch previews an explicit destination without checking out
// or creating the branch. The same destination is rechecked after commit.
func PreparePushForNewBranch(root, branch string) (PushPlan, error) {
	return PreparePushForNewBranchContext(context.Background(), root, branch)
}

func PreparePushForNewBranchContext(ctx context.Context, root, branch string) (PushPlan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := checkBranchNameContext(ctx, root, branch); err != nil {
		return PushPlan{}, err
	}
	if _, err := localReadCommandContext(ctx, root, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		return PushPlan{}, errors.New("new branch already exists; review again")
	} else if ctx.Err() != nil {
		return PushPlan{}, ctx.Err()
	}
	return preparePushBranchContext(ctx, root, branch)
}

func preparePushBranchContext(ctx context.Context, root, branch string) (PushPlan, error) {
	if err := checkBranchNameContext(ctx, root, branch); err != nil {
		return PushPlan{}, err
	}
	remotesText, err := localReadCommandContext(ctx, root, "remote")
	if err != nil {
		return PushPlan{}, err
	}
	remotes := strings.Fields(remotesText)
	remote, _ := localReadCommandContext(ctx, root, "config", "--get", "branch."+branch+".remote")
	if ctx.Err() != nil {
		return PushPlan{}, ctx.Err()
	}
	merge, _ := localReadCommandContext(ctx, root, "config", "--get", "branch."+branch+".merge")
	if ctx.Err() != nil {
		return PushPlan{}, ctx.Err()
	}
	target := branch
	known := false
	for _, name := range remotes {
		if name == remote {
			known = true
		}
	}
	if known && strings.HasPrefix(merge, "refs/heads/") {
		target = strings.TrimPrefix(merge, "refs/heads/")
	} else {
		remote = ""
		for _, name := range remotes {
			if name == "origin" {
				remote = name
				break
			}
		}
		if remote == "" && len(remotes) == 1 {
			remote = remotes[0]
		}
	}
	if _, ok := safeRefArg(remote); !ok {
		return PushPlan{}, errors.New("configure one unambiguous push remote, or publish this repository first")
	}
	if err := checkBranchNameContext(ctx, root, target); err != nil {
		return PushPlan{}, err
	}
	urls, err := localReadCommandContext(ctx, root, "remote", "get-url", "--push", "--all", "--end-of-options", remote)
	if err != nil {
		return PushPlan{}, err
	}
	list := strings.Split(strings.TrimSpace(urls), "\n")
	if len(list) != 1 || strings.TrimSpace(list[0]) == "" {
		return PushPlan{}, errors.New("multiple push destinations require explicit Git configuration before using this action")
	}
	defaultRef, _ := localReadCommandContext(ctx, root, "symbolic-ref", "--quiet", "refs/remotes/"+remote+"/HEAD")
	if ctx.Err() != nil {
		return PushPlan{}, ctx.Err()
	}
	isDefault := defaultRef == "refs/remotes/"+remote+"/"+target
	if defaultRef == "" {
		isDefault = target == "main" || target == "master"
	}
	return PushPlan{Branch: branch, Remote: remote, Target: target, URL: strings.TrimSpace(list[0]), DefaultBranch: isDefault}, nil
}

// PushCurrent establishes an upstream on the explicitly selected current branch.
func PushCurrent(root string) (string, error) {
	plan, err := PreparePush(root)
	if err != nil {
		return "", err
	}
	return PushReviewed(root, plan)
}

// PushReviewed rechecks its destination immediately before an ordinary, non-force push.
func PushReviewed(root string, reviewed PushPlan) (string, error) {
	release, err := acquireBackgroundWrite(root, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	return pushReviewed(root, reviewed)
}

func pushReviewed(root string, reviewed PushPlan) (string, error) {
	current, err := PreparePush(root)
	if err != nil {
		return "", err
	}
	if current != reviewed {
		return "", errors.New("branch or push destination changed; review again")
	}
	return runGitCommand(root, DefaultCommandTimeout, combinedExecRunner, "push", "--set-upstream", "--end-of-options", current.Remote, "HEAD:refs/heads/"+current.Target)
}

type CommitPushResult struct {
	Output    string
	Committed bool
}

// CommitPushReviewed never stages files and never repeats a successful commit
// after a push failure. The caller can offer the separate Push action to retry.
func CommitPushReviewed(root, message, token string, plan PushPlan) (CommitPushResult, error) {
	release, err := acquireBackgroundWrite(root, ReferenceWrite)
	if err != nil {
		return CommitPushResult{}, err
	}
	defer release()
	current, err := PreparePush(root)
	if err != nil {
		return CommitPushResult{}, err
	}
	if current != plan {
		return CommitPushResult{}, errors.New("branch or push destination changed; review again")
	}
	out, err := commitReviewed(root, message, token)
	if err != nil {
		return CommitPushResult{}, err
	}
	result := CommitPushResult{Output: out, Committed: true}
	pushed, err := pushReviewed(root, plan)
	if err != nil {
		return result, fmt.Errorf("committed locally, but push failed. Use Push to retry without making another commit: %w", err)
	}
	result.Output += "\n" + pushed
	return result, nil
}
