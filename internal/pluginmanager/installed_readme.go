package pluginmanager

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

const installedReadmeLimit = 128 << 10

// ReadmeView contains no filesystem paths or active document resources.
type ReadmeView struct {
	Package, Version, Status, Filename, Text string
}

var localPackageName = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)

func (s State) CanReadInstalledReadme(pkg Package) bool {
	return s.LocalReadme && s.Connected && s.Tab == "installed" && s.View.Kind == "package" &&
		s.View.Name == pkg.Name && pkg.Availability == "profile" && pkg.Installed && pkg.Version != "" &&
		len(pkg.Name) <= 214 && localPackageName.MatchString(pkg.Name)
}

func (s State) currentReadme(r ReadmeView) bool {
	for _, pkg := range s.Packages {
		if pkg.Name == r.Package && pkg.Version == r.Version {
			return s.CanReadInstalledReadme(pkg) && !s.ActionBusy(pkg.Name)
		}
	}
	return false
}

func (a Actions) ReadInstalledReadme(name, version string) {
	c := a.c
	c.mu.Lock()
	r := ReadmeView{Package: name, Version: version, Status: "reading"}
	if a.owner != c.state.Owner || c.state.Status != "ready" || c.state.Loading ||
		c.state.Readme.Status == "reading" || !c.state.currentReadme(r) || c.docProfile == "" {
		c.mu.Unlock()
		return
	}
	c.docSerial++
	serial, profile, lease := c.docSerial, c.docProfile, c.ownerL
	c.state.Readme = r
	c.unlockPublish()
	c.fire()
	go func() {
		if !lease.Valid() {
			return
		}
		r.Filename, r.Text, r.Status = readProfileReadme(profile, name, version)
		c.mu.Lock()
		if a.owner != c.state.Owner || !lease.Valid() || c.docSerial != serial ||
			!c.state.currentReadme(r) {
			c.mu.Unlock()
			return
		}
		c.state.Readme = r
		c.unlockPublish()
		c.fire()
	}()
}

func (c *Controller) retireReadmeLocked() {
	if c.state.Readme.Status != "" && !c.state.currentReadme(c.state.Readme) {
		c.docSerial++
		c.state.Readme = ReadmeView{}
	}
}

var readmeTooLarge = errors.New("local readme exceeds its size limit")

func openBoundedPackageFile(root *os.Root, name string, limit int64) ([]byte, error) {
	// Do not open a README or manifest that is itself a symlink or a special
	// file. OpenRoot confines intermediates and the final operation as well.
	st, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fs.ErrInvalid
	}
	if st.Size() > limit {
		return nil, readmeTooLarge
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(st, actual) {
		return nil, fs.ErrInvalid
	}
	out, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(out)) > limit {
		return nil, readmeTooLarge
	}
	return out, err
}

func readProfileReadme(profile, name, version string) (filename, text, status string) {
	if !filepath.IsAbs(profile) || version == "" || len(name) > 214 || !localPackageName.MatchString(name) {
		return "", "", "unavailable"
	}
	profile = filepath.Clean(profile)
	// The nearest trusted root is the app's owned profile, not a globally
	// installed environment or a server-supplied directory.
	root, err := openReadmeProfile(profile)
	if err != nil {
		return "", "", "unavailable"
	}
	defer root.Close()
	modules, err := openReadmePlainRoot(root, "node_modules")
	if err != nil {
		return "", "", "unavailable"
	}
	defer modules.Close()
	pkg, err := openReadmePackage(modules, filepath.Join(profile, "node_modules"), name)
	if err != nil {
		return "", "", "unavailable"
	}
	defer pkg.Close()
	manifest, err := openBoundedPackageFile(pkg, "package.json", 256<<10)
	var identity struct{ Name, Version string }
	if err != nil || json.Unmarshal(manifest, &identity) != nil || identity.Name != name || identity.Version != version {
		return "", "", "unavailable"
	}
	for _, fixed := range []string{"README.md", "README.markdown", "README"} {
		raw, err := openBoundedPackageFile(pkg, fixed, installedReadmeLimit)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if errors.Is(err, readmeTooLarge) {
			return "", "", "too_large"
		}
		if err != nil {
			return "", "", "unavailable"
		}
		body := plainReadme(string(raw))
		if body != "" {
			return fixed, body, "ready"
		}
	}
	return "", "", "none"
}

func plainReadme(raw string) string {
	raw = strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, raw))
}
