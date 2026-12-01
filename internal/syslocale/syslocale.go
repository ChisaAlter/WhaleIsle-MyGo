// Package syslocale detects the host operating system's preferred UI language
// without importing UI packages.
package syslocale

import "strings"

// detectFromEnv resolves whether the session environment prefers Chinese using
// standard POSIX precedence (LC_ALL > LC_MESSAGES > LANG).
func detectFromEnv(lookup func(string) string) bool {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		value := strings.ToLower(strings.TrimSpace(lookup(name)))
		if value == "" {
			continue
		}
		return strings.HasPrefix(value, "zh")
	}
	return false
}

// isChineseLangID reports whether a Windows LANGID has the Chinese primary
// language identifier (low 10 bits == 0x04).
func isChineseLangID(langID uintptr) bool {
	return uint16(langID)&0x3ff == 0x04
}
