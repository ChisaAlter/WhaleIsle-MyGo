//go:build (!windows && !linux) || (!amd64 && !arm64)

package main

import (
	"fmt"
	"io"
	"os"
)

func run(_ []string, _ io.Reader, _, errOut io.Writer) int {
	fmt.Fprintln(errOut, "interactive AppContainer preview requires Windows amd64 or arm64")
	return 1
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
