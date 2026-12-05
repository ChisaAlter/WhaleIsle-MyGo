//go:build windows

package rootio

import "os"

func openNonBlockingFlag() int {
	return 0
}

func clearNonBlocking(*os.File) error {
	return nil
}
