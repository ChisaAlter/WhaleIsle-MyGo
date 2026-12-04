package harness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"whaleisle/internal/desktop/openui"
	"whaleisle/internal/paths"
	"whaleisle/internal/startuptrace"
)

// StartPlan combines desktop plugin preparation with launcher resolution.
type StartPlan struct {
	Plan
	PatchFiles []string
	// ACPMounted reports whether the dsh-acp-agents overlay is part of this launch.
	ACPMounted bool
}

func hasACPOverlay(patches []string) bool {
	for _, p := range patches {
		if filepath.Base(p) == "desktop-acp.patch.yml" {
			return true
		}
	}
	return false
}

// PlanStart prepares overlays/junctions under the web profile and resolves
// a vendored (or fallback) launch plan for the given port in a single Resolve pass.
func PlanStart(o LaunchOptions, prep PrepareOptions, port int) (StartPlan, error) {
	return planStartWithLaunchPatches(context.Background(), o, prep, port, nil)
}

func planStartWithLaunchPatches(ctx context.Context, o LaunchOptions, prep PrepareOptions, port int, readPatches func(context.Context) ([]string, error)) (StartPlan, error) {
	if o.Home == "" {
		o.Home = paths.DshHome()
	}
	if o.VendorDir == "" {
		o.VendorDir = paths.VendorDir()
	}
	if o.HarnessRoot == "" {
		o.HarnessRoot = paths.HarnessRoot()
	}
	if prep.VendorDir == "" {
		prep.VendorDir = o.VendorDir
	}
	if prep.ProfileDir == "" {
		prep.ProfileDir = paths.WebProfileDir()
	}
	if prep.DshHome == "" {
		prep.DshHome = o.Home
	}
	if prep.HarnessRoot == "" {
		prep.HarnessRoot = o.HarnessRoot
	}
	prep.SkipUserPlugins = prep.SkipUserPlugins || o.SkipUserPlugins
	// Reject a stale or mixed reader before preparing anything in the shared
	// desktop profile. Resolving once validates the launcher/runtime; patches and
	// desktop environment entries are then applied to the resolved plan without
	// re-running runtime hashing or registry verification.
	endValidate := startuptrace.Begin("runtime.validate")
	plan, resolvedOpts, err := resolveLaunchPlanWithOptions(o, port, nil)
	endValidate()
	if err != nil {
		return StartPlan{}, err
	}
	if err := paths.EnsureDshHome(); err != nil {
		return StartPlan{}, fmt.Errorf("dsh-home: %w", err)
	}

	var (
		wg            sync.WaitGroup
		patchedLaunch LaunchOptions
		patchErr      error
	)
	if readPatches != nil && !resolvedOpts.SkipUserPlugins {
		wg.Add(1)
		go func(base LaunchOptions) {
			defer wg.Done()
			patchedLaunch, patchErr = readLaunchPatches(ctx, base, readPatches)
		}(resolvedOpts)
	} else {
		patchedLaunch = resolvedOpts
	}

	endPrepare := startuptrace.Begin("runtime.profile_prepare")
	patches, prepErr := Prepare(prep)
	endPrepare()
	var whaleUIHost string
	var whaleUIErr error
	if prepErr == nil {
		whaleUIHost, whaleUIErr = prepareWhaleUIHost(resolvedOpts.Home)
	}
	wg.Wait()

	if patchErr != nil {
		return StartPlan{}, patchErr
	}
	if prepErr != nil {
		return StartPlan{}, prepErr
	}
	if whaleUIErr != nil {
		return StartPlan{}, fmt.Errorf("Whale UI host: %w", whaleUIErr)
	}

	o = patchedLaunch
	for i, p := range o.PatchFiles {
		if p == "" {
			continue
		}
		abs, absErr := filepath.Abs(p)
		if absErr != nil {
			return StartPlan{}, fmt.Errorf("resolve patch path: %w", absErr)
		}
		o.PatchFiles[i] = abs
	}
	for _, p := range patches {
		if p == "" {
			continue
		}
		abs, absErr := filepath.Abs(p)
		if absErr != nil {
			return StartPlan{}, fmt.Errorf("resolve patch path: %w", absErr)
		}
		o.PatchFiles = append(o.PatchFiles, abs)
	}
	o.DesktopDefaults = true
	o.WhaleUIHost = whaleUIHost
	plan.Args = buildLaunchArgs(o, port, plan.prefixArgs, plan.preloadRoot)
	plan.Env = childEnv(o)
	acpMounted := hasACPOverlay(o.PatchFiles)
	if !acpMounted {
		if _, ok := resolveVendorACP(prep.VendorDir); ok && baseBundleDeclaredIDs(prep)["dsh-acp-agents"] {
			acpMounted = true
		}
	}
	return StartPlan{Plan: plan, PatchFiles: o.PatchFiles, ACPMounted: acpMounted}, nil
}

func prepareWhaleUIHost(home string) (string, error) {
	path := filepath.Join(home, "runtime", "whale-ui", "host.cjs")
	data := openui.WhaleHostValidator()
	if old, err := os.ReadFile(path); err == nil && string(old) == string(data) {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return "", err
	}
	return path, nil
}
