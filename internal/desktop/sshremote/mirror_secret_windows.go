//go:build windows

package sshremote

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var (
	mirrorCrypt32                = syscall.NewLazyDLL("crypt32.dll")
	procMirrorCryptUnprotectData = mirrorCrypt32.NewProc("CryptUnprotectData")
)

type mirrorDataBlob struct {
	cbData uint32
	pbData *byte
}

// readDshMachineSecret mirrors dsh-remote's Windows backend: a base64 DPAPI
// blob in remote-workspaces/.secrets/<account>.bin. Failures are deliberately
// quiet here; authentication simply lacks that secret.
func readDshMachineSecret(key, secretsDir string) string {
	account := secretAccountName(key)
	if account == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(secretsDir, account+".bin"))
	if err != nil {
		return ""
	}
	blob, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(blob) == 0 {
		return ""
	}
	in := mirrorDataBlob{cbData: uint32(len(blob)), pbData: &blob[0]}
	var out mirrorDataBlob
	ret, _, _ := procMirrorCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&out)),
	)
	runtime.KeepAlive(in)
	if ret == 0 {
		return ""
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(out.pbData)))
	plain := make([]byte, out.cbData)
	copy(plain, unsafe.Slice(out.pbData, out.cbData))
	return string(plain)
}
