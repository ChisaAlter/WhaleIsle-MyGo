//go:build windows && (amd64 || arm64)

// whaleisle-preview is a dedicated helper, never a general file/URL opener.
// Build separately; the application does not launch it by default.
package main

import (
	"fmt"
	"io"
	"os"

	"whaleisle/internal/desktop/previewprocess"
)

func run(args []string, in io.Reader, out, errOut io.Writer) int {
	if err := previewprocess.RunHelper(args, in, out); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}

func main() {
	if code := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}
