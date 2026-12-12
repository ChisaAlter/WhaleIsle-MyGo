package installctrl

import (
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf16"
)

const (
	ioReparseTagMountPoint   = 0xA0000003
	maxReparseDataBufferSize = 16 * 1024 // Windows MAXIMUM_REPARSE_DATA_BUFFER_SIZE
)

// buildMountPointReparseBuffer encodes an NTFS IO_REPARSE_TAG_MOUNT_POINT
// REPARSE_DATA_BUFFER for printName without invoking any shell.
func buildMountPointReparseBuffer(printName string) ([]byte, error) {
	if printName == "" {
		return nil, fmt.Errorf("create windows junction: empty target path")
	}
	if strings.IndexByte(printName, 0) >= 0 {
		return nil, fmt.Errorf("create windows junction: target path contains NUL byte")
	}

	substitute := `\??\` + printName
	if len(printName) >= 2 && printName[0] == '\\' && printName[1] == '\\' {
		substitute = `\??\UNC\` + printName[2:]
	}

	sub := utf16.Encode([]rune(substitute))
	printed := utf16.Encode([]rune(printName))
	dataLen := 8 + (len(sub)+1+len(printed)+1)*2
	totalLen := 8 + dataLen
	if totalLen > maxReparseDataBufferSize {
		return nil, fmt.Errorf("create windows junction: reparse buffer size %d exceeds %d-byte limit", totalLen, maxReparseDataBufferSize)
	}

	data := make([]byte, totalLen)
	binary.LittleEndian.PutUint32(data[0:], ioReparseTagMountPoint)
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
	return data, nil
}
