package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

func nativeVersionMatchesCurrent(currentVersion, baseVersion string) bool {
	if currentVersion == "" || baseVersion == "" {
		return false
	}
	return currentVersion == baseVersion || currentVersion == "v"+baseVersion || currentVersion == "mygo-v"+baseVersion
}

// Cache entries describe verified complete installers, including installers
// reconstructed by a delta. The installed executable is never used as a base.
func nativeCachedBase(release NativeRelease, currentVersion, cacheDir string, verify bool) (string, error) {
	d := release.Delta
	if !release.IsDelta() || d == nil {
		return "", fmt.Errorf("selected package has no native delta recipe")
	}
	if !nativeVersionMatchesCurrent(currentVersion, d.BaseVersion) {
		return "", fmt.Errorf("delta requires installed version %s", d.BaseVersion)
	}
	if cacheDir == "" {
		return "", fmt.Errorf("no verified native installer cache")
	}
	digest := strings.ToLower(d.BaseSHA256)
	raw, err := os.ReadFile(filepath.Join(cacheDir, digest+".json"))
	if err != nil {
		return "", fmt.Errorf("matching base installer is not cached")
	}
	var base NativeRelease
	if json.Unmarshal(raw, &base) != nil || base.IsDelta() || base.Validate(release.Platform, release.Arch, false) != nil || base.PackageKey() != d.BasePackageID || base.Version != d.BaseVersion || !strings.EqualFold(base.SHA256, d.BaseSHA256) || base.Size != d.BaseSize || base.RuntimeIncluded != release.RuntimeIncluded {
		return "", fmt.Errorf("cached installer identity does not match the delta base")
	}
	file := filepath.Join(cacheDir, digest+".exe")
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() != d.BaseSize {
		return "", fmt.Errorf("matching base installer bytes are unavailable")
	}
	if verify {
		sum, size, err := hashFileBounded(file, NativeMaxInstallerBytes)
		if err != nil {
			return "", err
		}
		if sum != digest || size != d.BaseSize {
			return "", fmt.Errorf("cached base installer SHA-256/size changed")
		}
	}
	return file, nil
}

type nativeCacheWriter struct {
	ctx    context.Context
	writer io.Writer
}

func (w nativeCacheWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.writer.Write(p)
}

func cacheNativeInstaller(ctx context.Context, release NativeRelease, result ApplyResult, cacheDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return err
	}
	base := release
	base.PackageKind = "full"
	base.Delta = nil
	base.PackageID = base.FullPackageKey()
	base.BlockMap, base.BlockMapURL = nil, ""
	digest := strings.ToLower(release.SHA256)
	suffix := ".exe"
	if release.Format == "dmg" {
		suffix = ".dmg"
	}
	dest := filepath.Join(cacheDir, digest+suffix)
	if sum, size, err := hashFileBounded(dest, NativeMaxInstallerBytes); err != nil || sum != digest || size != release.Size {
		in, err := os.Open(result.Path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.CreateTemp(cacheDir, "installer-*.part")
		if err != nil {
			return err
		}
		defer os.Remove(out.Name())
		h := sha256.New()
		n, copyErr := io.Copy(nativeCacheWriter{ctx, io.MultiWriter(out, h)}, io.LimitReader(in, release.Size+1))
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if n != release.Size || hex.EncodeToString(h.Sum(nil)) != digest {
			return fmt.Errorf("installer changed while saving the native base cache")
		}
		if err := os.Rename(out.Name(), dest); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(base)
	if err != nil {
		return err
	}
	meta, err := os.CreateTemp(cacheDir, "identity-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(meta.Name())
	_, writeErr := meta.Write(raw)
	closeErr := meta.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(meta.Name(), filepath.Join(cacheDir, digest+".json"))
}

// PruneNativeInstallerCache removes stale, incomplete, or orphaned native
// installer cache files in cacheDir. Only valid paired entries whose version
// matches currentVersion or whose SHA-256 matches keepDigest are retained.
func PruneNativeInstallerCache(cacheDir, currentVersion, keepDigest string) {
	if cacheDir == "" {
		return
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[update] prune native cache: %v", err)
		}
		return
	}
	keepDigest = strings.ToLower(strings.TrimSpace(keepDigest))

	payloadByLower := make(map[string]os.DirEntry, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		lower := strings.ToLower(entry.Name())
		if strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".dmg") {
			payloadByLower[lower] = entry
		}
	}

	kept := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		lower := strings.ToLower(entry.Name())
		if !strings.HasSuffix(lower, ".json") {
			continue
		}
		stem := strings.TrimSuffix(lower, ".json")
		if stem == "" {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(cacheDir, entry.Name()))
		if readErr != nil {
			continue
		}
		var meta NativeRelease
		if json.Unmarshal(raw, &meta) != nil || meta.IsDelta() || meta.Size <= 0 || !strings.EqualFold(meta.SHA256, stem) {
			continue
		}
		suffix := ".exe"
		if meta.Format == "dmg" {
			suffix = ".dmg"
		}
		payloadEntry, ok := payloadByLower[stem+suffix]
		if !ok {
			continue
		}
		info, statErr := payloadEntry.Info()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() != meta.Size {
			continue
		}
		if nativeVersionMatchesCurrent(currentVersion, meta.Version) || (keepDigest != "" && stem == keepDigest) {
			kept[entry.Name()] = true
			kept[payloadEntry.Name()] = true
		}
	}

	for _, entry := range entries {
		if entry.IsDir() || kept[entry.Name()] {
			continue
		}
		lower := strings.ToLower(entry.Name())
		if strings.HasSuffix(lower, ".part") || strings.HasSuffix(lower, ".json") || strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".dmg") {
			if rmErr := os.Remove(filepath.Join(cacheDir, entry.Name())); rmErr != nil && !os.IsNotExist(rmErr) {
				log.Printf("[update] prune native cache(%s): %v", entry.Name(), rmErr)
			}
		}
	}
}
