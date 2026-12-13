// stage-terminal copies a locally supplied pinned library into build output.
// It intentionally has no fetch or library-loading path.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"whaleisle/internal/desktop/terminalruntime"
)

func main() {
	if err := run(os.Args[1:], os.Getenv("WHALEISLE_TERMINAL_LIBRARY"), os.Stdout); err != nil {
		fail(err)
	}
}

func run(args []string, defaultSource string, stdout io.Writer) error {
	fs := flag.NewFlagSet("stage-terminal", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	source := fs.String("source", defaultSource, "local pinned native library (no downloads)")
	out := fs.String("out", "", "directory containing whaleisle.exe")
	target := fs.String("target", runtime.GOOS+"-"+runtime.GOARCH, "packaged GOOS-GOARCH")
	root := fs.String("root", ".", "project source root")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("-out is required")
	}
	spec, err := terminalruntime.Specification(*target)
	if err != nil {
		return err
	}
	binding, err := os.ReadFile(filepath.Join(*root, "third_party", "mygo", "plugins", "terminal", "mygo-plugin.json"))
	if err != nil {
		return err
	}
	if err := terminalruntime.CheckBinding(binding, *target); err != nil {
		return err
	}
	path, err := terminalruntime.Resolve(spec, *source, []string{filepath.Join(*root, ".toolchain", "natives", *target), filepath.Join(*root, "resources", *target), terminalruntime.CacheDirectory(spec)})
	if err != nil {
		return fmt.Errorf("%w\nSupply WHALEISLE_TERMINAL_LIBRARY from %s (SHA256 %s)", err, spec.URL, spec.SHA256)
	}
	if err := terminalruntime.Stage(path, *out, spec); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Staged verified %s for %s, license and provenance; no code executed.\n", spec.Name, *target)
	return err
}
func fail(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
