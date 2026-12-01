//go:build !windows

package syslocale

import "os"

// IsChinese reports whether the host session prefers Chinese over English.
func IsChinese() bool {
	return detectFromEnv(os.Getenv)
}
