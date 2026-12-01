//go:build windows

package syslocale

import "syscall"

// IsChinese reports whether the Windows user default UI language is Chinese.
func IsChinese() bool {
	langID, _, _ := procGetUserDefaultUILanguage.Call()
	return isChineseLangID(langID)
}

var procGetUserDefaultUILanguage = syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage")
