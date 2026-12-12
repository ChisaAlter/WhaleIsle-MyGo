package installctrl

import (
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
)

func decodeReparseBuffer(t *testing.T, buf []byte) (tag uint32, substitute, printName string) {
	t.Helper()
	if len(buf) < 16 {
		t.Fatalf("reparse buffer too short: %d", len(buf))
	}
	tag = binary.LittleEndian.Uint32(buf[0:4])
	dataLen := int(binary.LittleEndian.Uint16(buf[4:6]))
	if len(buf) != 8+dataLen {
		t.Fatalf("buffer len = %d, header 8+dataLen = %d", len(buf), 8+dataLen)
	}
	subOff := int(binary.LittleEndian.Uint16(buf[8:10]))
	subLen := int(binary.LittleEndian.Uint16(buf[10:12]))
	printOff := int(binary.LittleEndian.Uint16(buf[12:14]))
	printLen := int(binary.LittleEndian.Uint16(buf[14:16]))
	pathBuf := buf[16:]

	decodeUTF16 := func(raw []byte) string {
		if len(raw)%2 != 0 {
			t.Fatalf("odd utf-16 byte length: %d", len(raw))
		}
		u := make([]uint16, len(raw)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(raw[i*2:])
		}
		return string(utf16.Decode(u))
	}

	if subOff+subLen+2 > len(pathBuf) || printOff+printLen+2 > len(pathBuf) {
		t.Fatalf("reparse offsets out of bounds: sub=(%d,%d) print=(%d,%d) pathBuf=%d", subOff, subLen, printOff, printLen, len(pathBuf))
	}
	if binary.LittleEndian.Uint16(pathBuf[subOff+subLen:]) != 0 {
		t.Fatalf("substitute name not NUL-terminated")
	}
	if binary.LittleEndian.Uint16(pathBuf[printOff+printLen:]) != 0 {
		t.Fatalf("print name not NUL-terminated")
	}
	return tag, decodeUTF16(pathBuf[subOff : subOff+subLen]), decodeUTF16(pathBuf[printOff : printOff+printLen])
}

func TestBuildMountPointReparseBuffer(t *testing.T) {
	tests := []struct {
		name           string
		input          string
		wantSubstitute string
		wantPrint      string
	}{
		{
			name:           "drive path",
			input:          `C:\Users\dev\node_modules\pkg`,
			wantSubstitute: `\??\C:\Users\dev\node_modules\pkg`,
			wantPrint:      `C:\Users\dev\node_modules\pkg`,
		},
		{
			name:           "UNC path",
			input:          `\\fileserver\share\plugins\pkg`,
			wantSubstitute: `\??\UNC\fileserver\share\plugins\pkg`,
			wantPrint:      `\\fileserver\share\plugins\pkg`,
		},
		{
			name:           "shell metacharacters preserved verbatim",
			input:          `C:\tmp\pkg&mkdir;pwn^%TEMP%`,
			wantSubstitute: `\??\C:\tmp\pkg&mkdir;pwn^%TEMP%`,
			wantPrint:      `C:\tmp\pkg&mkdir;pwn^%TEMP%`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf, err := buildMountPointReparseBuffer(tc.input)
			if err != nil {
				t.Fatalf("buildMountPointReparseBuffer(%q): %v", tc.input, err)
			}
			tag, gotSub, gotPrint := decodeReparseBuffer(t, buf)
			if tag != ioReparseTagMountPoint {
				t.Fatalf("tag = 0x%X, want 0x%X", tag, ioReparseTagMountPoint)
			}
			if gotSub != tc.wantSubstitute {
				t.Fatalf("substitute = %q, want %q", gotSub, tc.wantSubstitute)
			}
			if gotPrint != tc.wantPrint {
				t.Fatalf("print = %q, want %q", gotPrint, tc.wantPrint)
			}
		})
	}
}

func TestBuildMountPointReparseBufferValidation(t *testing.T) {
	if _, err := buildMountPointReparseBuffer(""); err == nil {
		t.Fatal("expected error for empty target path")
	}
	if _, err := buildMountPointReparseBuffer("C:\\bad\x00target"); err == nil {
		t.Fatal("expected error for NUL byte in target path")
	}
	// Exact boundary check:
	// totalLen = 16 + (len(sub) + 1 + len(print) + 1) * 2
	// For drive path of N ASCII chars: len(sub) = N + 4, len(print) = N.
	// totalLen = 16 + (2*N + 6)*2 = 28 + 4*N.
	// Max N with totalLen <= 16384 is (16384 - 28) / 4 = 4089.
	maxPath := `C:\` + strings.Repeat("a", 4086)
	buf, err := buildMountPointReparseBuffer(maxPath)
	if err != nil {
		t.Fatalf("expected 16384-byte buffer to succeed, got: %v", err)
	}
	if len(buf) != maxReparseDataBufferSize {
		t.Fatalf("len(buf) = %d, want %d", len(buf), maxReparseDataBufferSize)
	}
	if _, err := buildMountPointReparseBuffer(maxPath + "b"); err == nil {
		t.Fatal("expected error when reparse buffer exceeds 16 KB")
	}
}
