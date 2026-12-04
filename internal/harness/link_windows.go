package harness

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"syscall"
	"unicode/utf16"

	"whaleisle/internal/paths"
)

const (
	ioReparseTagMountPoint = 0xA0000003
	fsctlSetReparsePoint   = 0x000900A4
)

// Construct a mount-point reparse buffer directly so NTFS junction creation
// needs no cmd.exe subprocess, Developer Mode, or elevated privileges.
func symlinkDir(source, target string) error {
	absSource, err := filepath.Abs(paths.StripExtendedPrefix(source))
	if err != nil {
		return err
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(target)
		}
	}()

	printName := filepath.Clean(paths.StripExtendedPrefix(absSource))
	substitute := `\??\` + printName
	if len(printName) >= 2 && printName[0] == '\\' && printName[1] == '\\' {
		substitute = `\??\UNC\` + printName[2:]
	}
	sub := utf16.Encode([]rune(substitute))
	printed := utf16.Encode([]rune(printName))
	dataLen := 8 + (len(sub)+1+len(printed)+1)*2
	data := make([]byte, 8+dataLen)
	binary.LittleEndian.PutUint32(data, ioReparseTagMountPoint)
	binary.LittleEndian.PutUint16(data[4:], uint16(dataLen))
	binary.LittleEndian.PutUint16(data[10:], uint16(len(sub)*2))
	binary.LittleEndian.PutUint16(data[12:], uint16((len(sub)+1)*2))
	binary.LittleEndian.PutUint16(data[14:], uint16(len(printed)*2))
	for i, c := range sub {
		binary.LittleEndian.PutUint16(data[16+i*2:], c)
	}
	for i, c := range printed {
		binary.LittleEndian.PutUint16(data[16+(len(sub)+1+i)*2:], c)
	}

	name, err := syscall.UTF16PtrFromString(paths.WinExtendedPath(target))
	if err != nil {
		return err
	}
	handle, err := syscall.CreateFile(
		name,
		syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(handle)

	var returned uint32
	if err = syscall.DeviceIoControl(handle, fsctlSetReparsePoint, &data[0], uint32(len(data)), nil, 0, &returned, nil); err != nil {
		return err
	}
	ok = true
	return nil
}
