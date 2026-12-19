package workspacefs

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func buildTestXLSXBytes(t *testing.T, cellValue string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writePart := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	writePart("[Content_Types].xml", `<?xml version="1.0"?><Types></Types>`)
	writePart("xl/sharedStrings.xml", `<?xml version="1.0"?><sst><si><t>`+cellValue+`</t></si></sst>`)
	writePart("xl/worksheets/sheet1.xml", `<?xml version="1.0"?><worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c></row></sheetData></worksheet>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestXLSBytes(cellNumber float64) []byte {
	const free, end = uint32(0xffffffff), uint32(0xfffffffe)
	out := make([]byte, 11*512)
	u16 := func(at int, value uint16) { binary.LittleEndian.PutUint16(out[at:], value) }
	u32 := func(at int, value uint32) { binary.LittleEndian.PutUint32(out[at:], value) }
	copy(out, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1})
	u16(24, 0x3e)
	u16(26, 3)
	u16(28, 0xfffe)
	u16(30, 9)
	u16(32, 6)
	u32(44, 1)
	u32(48, 0)
	u32(56, 4096)
	u32(60, end)
	u32(68, end)
	for at := 76; at < 512; at += 4 {
		u32(at, free)
	}
	u32(76, 1)
	directory := func(at int, name string, kind byte, start, size, child uint32) {
		for i, r := range name {
			u16(at+i*2, uint16(r))
		}
		u16(at+64, uint16((len(name)+1)*2))
		out[at+66], out[at+67] = kind, 1
		u32(at+68, free)
		u32(at+72, free)
		u32(at+76, child)
		u32(at+116, start)
		u32(at+120, size)
	}
	directory(512, "Root Entry", 5, end, 0, 1)
	directory(640, "Workbook", 2, 2, 4096, free)
	for sector := 0; sector < 128; sector++ {
		u32(1024+sector*4, free)
	}
	u32(1024, end)
	u32(1028, 0xfffffffd)
	for sector := 2; sector < 9; sector++ {
		u32(1024+sector*4, uint32(sector+1))
	}
	u32(1024+9*4, end)
	var stream bytes.Buffer
	record := func(id uint16, data []byte) {
		_ = binary.Write(&stream, binary.LittleEndian, id)
		_ = binary.Write(&stream, binary.LittleEndian, uint16(len(data)))
		stream.Write(data)
	}
	bof := make([]byte, 16)
	binary.LittleEndian.PutUint16(bof, 0x600)
	binary.LittleEndian.PutUint16(bof[2:], 5)
	record(0x809, bof)
	bound := make([]byte, 13)
	binary.LittleEndian.PutUint32(bound, 41)
	bound[6] = 5
	copy(bound[8:], "Sheet")
	record(0x85, bound)
	record(0x0a, nil)
	binary.LittleEndian.PutUint16(bof[2:], 0x10)
	record(0x809, bof)
	number := make([]byte, 14)
	binary.LittleEndian.PutUint64(number[6:], math.Float64bits(cellNumber))
	record(0x203, number)
	record(0x0a, nil)
	copy(out[1536:], stream.Bytes())
	return out
}

func TestPreviewReadersRejectSymlinksAndGit(t *testing.T) {
	wsDir := t.TempDir()
	outsideDir := t.TempDir()
	ctx := context.Background()

	outsideText := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideText, []byte("OUTSIDE_SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideXLSX := filepath.Join(outsideDir, "secret.xlsx")
	if err := os.WriteFile(outsideXLSX, buildTestXLSXBytes(t, "OUTSIDE_SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideXLS := filepath.Join(outsideDir, "secret.xls")
	if err := os.WriteFile(outsideXLS, buildTestXLSBytes(999999), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideCSV := filepath.Join(outsideDir, "secret.csv")
	if err := os.WriteFile(outsideCSV, []byte("a,OUTSIDE_SECRET\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(wsDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, ".git", "config"), []byte("[core]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wsDir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}

	// .git metadata must be rejected by all workspace-rooted readers.
	if _, err := ReadWorkspaceImage(ctx, wsDir, ".git/config", 1<<20); !errors.Is(err, ErrGitMetadata) {
		t.Fatalf("ReadWorkspaceImage .git err = %v, want ErrGitMetadata", err)
	}
	if _, err := ReadWorkspaceFileTextPreview(wsDir, ".git/config"); !errors.Is(err, ErrGitMetadata) {
		t.Fatalf("ReadWorkspaceFileTextPreview .git err = %v, want ErrGitMetadata", err)
	}
	if _, err := ReadWorkspaceFileTextPage(wsDir, ".git/config", 0); !errors.Is(err, ErrGitMetadata) {
		t.Fatalf("ReadWorkspaceFileTextPage .git err = %v, want ErrGitMetadata", err)
	}
	if _, err := ReadWorkspaceXLSXPage(ctx, wsDir, ".git/config", XLSXPageRequest{}); !errors.Is(err, ErrGitMetadata) {
		t.Fatalf("ReadWorkspaceXLSXPage .git err = %v, want ErrGitMetadata", err)
	}
	if _, err := ReadWorkspaceWorkbookPage(ctx, wsDir, ".git/book.xlsx", XLSXPageRequest{}); !errors.Is(err, ErrGitMetadata) {
		t.Fatalf("ReadWorkspaceWorkbookPage .git err = %v, want ErrGitMetadata", err)
	}

	// Non-regular directory target must be rejected.
	if _, err := ReadWorkspaceImage(ctx, wsDir, "subdir", 1<<20); !errors.Is(err, ErrImageNotRegular) {
		t.Fatalf("ReadWorkspaceImage dir err = %v, want ErrImageNotRegular", err)
	}
	if _, err := ReadWorkspaceFileTextPreview(wsDir, "subdir"); !errors.Is(err, ErrNotFile) {
		t.Fatalf("ReadWorkspaceFileTextPreview dir err = %v, want ErrNotFile", err)
	}
	if _, err := ReadWorkspaceFileTextPage(wsDir, "subdir", 0); !errors.Is(err, ErrNotFile) {
		t.Fatalf("ReadWorkspaceFileTextPage dir err = %v, want ErrNotFile", err)
	}

	// Missing file preserves os.ErrNotExist / ErrImageUnavailable.
	if _, err := ReadWorkspaceImage(ctx, wsDir, "missing.png", 1<<20); !errors.Is(err, ErrImageUnavailable) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadWorkspaceImage missing err = %v, want ErrImageUnavailable+ErrNotExist", err)
	}

	// Leaf symlinks and parent-dir symlinks must be rejected.
	leafTxt := filepath.Join(wsDir, "link.txt")
	if err := os.Symlink(outsideText, leafTxt); err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}
	leafPNG := filepath.Join(wsDir, "link.png")
	if err := os.Symlink(outsideText, leafPNG); err != nil {
		t.Fatal(err)
	}
	leafXLSX := filepath.Join(wsDir, "link.xlsx")
	if err := os.Symlink(outsideXLSX, leafXLSX); err != nil {
		t.Fatal(err)
	}
	leafXLS := filepath.Join(wsDir, "link.xls")
	if err := os.Symlink(outsideXLS, leafXLS); err != nil {
		t.Fatal(err)
	}
	leafCSV := filepath.Join(wsDir, "link.csv")
	if err := os.Symlink(outsideCSV, leafCSV); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(wsDir, "outside-link")
	if err := os.Symlink(outsideDir, dirLink); err != nil {
		t.Fatal(err)
	}

	if _, err := ReadWorkspaceImage(ctx, wsDir, "link.png", 1<<20); !errors.Is(err, ErrImageOutsideWorkspace) {
		t.Fatalf("ReadWorkspaceImage leaf symlink err = %v, want ErrImageOutsideWorkspace", err)
	}
	if _, err := ReadWorkspaceImage(ctx, wsDir, "outside-link/secret.txt", 1<<20); !errors.Is(err, ErrImageOutsideWorkspace) {
		t.Fatalf("ReadWorkspaceImage dir symlink err = %v, want ErrImageOutsideWorkspace", err)
	}
	if _, err := ReadFileTextPreview(leafTxt); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("ReadFileTextPreview leaf symlink err = %v, want ErrSymlinkEscape", err)
	}
	if _, err := ReadWorkspaceFileTextPreview(wsDir, "outside-link/secret.txt"); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("ReadWorkspaceFileTextPreview dir symlink err = %v, want ErrSymlinkEscape", err)
	}
	if _, err := ReadFileTextPage(leafTxt, 0); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("ReadFileTextPage leaf symlink err = %v, want ErrSymlinkEscape", err)
	}
	if _, err := ReadWorkspaceFileTextPage(wsDir, "outside-link/secret.txt", 0); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("ReadWorkspaceFileTextPage dir symlink err = %v, want ErrSymlinkEscape", err)
	}
	if _, err := ReadXLSXPage(ctx, leafXLSX, XLSXPageRequest{}); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("ReadXLSXPage leaf symlink err = %v, want ErrSymlinkEscape", err)
	}
	if _, err := ReadWorkspaceXLSXPage(ctx, wsDir, "outside-link/secret.xlsx", XLSXPageRequest{}); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("ReadWorkspaceXLSXPage dir symlink err = %v, want ErrSymlinkEscape", err)
	}
	if _, err := ReadWorkbookPage(ctx, leafXLS, XLSXPageRequest{}); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("ReadWorkbookPage xls leaf symlink err = %v, want ErrSymlinkEscape", err)
	}
	if _, err := ReadWorkspaceWorkbookPage(ctx, wsDir, "outside-link/secret.xls", XLSXPageRequest{}); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("ReadWorkspaceWorkbookPage xls dir symlink err = %v, want ErrSymlinkEscape", err)
	}
	if _, err := ReadWorkbookPage(ctx, leafCSV, XLSXPageRequest{}); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("ReadWorkbookPage csv leaf symlink err = %v, want ErrSymlinkEscape", err)
	}
	if _, err := ReadWorkspaceWorkbookPage(ctx, wsDir, "outside-link/secret.csv", XLSXPageRequest{}); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("ReadWorkspaceWorkbookPage csv dir symlink err = %v, want ErrSymlinkEscape", err)
	}
}

func runSymlinkTOCTOURace(t *testing.T, wsDir, rel string, benignContent, canaryContent []byte, readAndCheck func(wsDir, rel string)) {
	t.Helper()
	outsideDir := t.TempDir()
	outsideTarget := filepath.Join(outsideDir, "outside-"+rel)
	if err := os.WriteFile(outsideTarget, canaryContent, 0o600); err != nil {
		t.Fatal(err)
	}
	targetPath := filepath.Join(wsDir, rel)
	if err := os.WriteFile(targetPath, benignContent, 0o600); err != nil {
		t.Fatal(err)
	}
	tmpReg := filepath.Join(wsDir, ".tmp-reg-"+rel)
	tmpSym := filepath.Join(wsDir, ".tmp-sym-"+rel)

	// Probe symlink support before spawning the race goroutine.
	if err := os.Symlink(outsideTarget, tmpSym); err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}
	_ = os.Remove(tmpSym)

	var stop atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for !stop.Load() {
			_ = os.WriteFile(tmpReg, benignContent, 0o600)
			_ = os.Rename(tmpReg, targetPath)
			_ = os.Remove(tmpSym)
			_ = os.Symlink(outsideTarget, tmpSym)
			_ = os.Rename(tmpSym, targetPath)
			runtime.Gosched()
		}
	}()
	defer func() {
		stop.Store(true)
		<-done
		_ = os.Remove(tmpReg)
		_ = os.Remove(tmpSym)
	}()

	for range 300 {
		readAndCheck(wsDir, rel)
	}
}

func TestPreviewReadersConcurrentSymlinkTOCTOU(t *testing.T) {
	ctx := context.Background()

	t.Run("ReadWorkspaceImage", func(t *testing.T) {
		wsDir := t.TempDir()
		benign := []byte("BENIGN_PNG_PAYLOAD")
		canary := []byte("OUTSIDE_CANARY_IMAGE_SECRET")
		runSymlinkTOCTOURace(t, wsDir, "sample.png", benign, canary, func(root, rel string) {
			data, err := ReadWorkspaceImage(ctx, root, rel, 1<<20)
			if err == nil && bytes.Contains(data, []byte("OUTSIDE_CANARY")) {
				t.Fatalf("ReadWorkspaceImage leaked outside canary: %q", string(data))
			}
		})
	})

	t.Run("ReadFileTextPreview", func(t *testing.T) {
		wsDir := t.TempDir()
		benign := []byte("benign text preview\n")
		canary := []byte("OUTSIDE_CANARY_TEXT_PREVIEW\n")
		runSymlinkTOCTOURace(t, wsDir, "sample.txt", benign, canary, func(root, rel string) {
			if res, err := ReadWorkspaceFileTextPreview(root, rel); err == nil && strings.Contains(res.Text, "OUTSIDE_CANARY") {
				t.Fatalf("ReadWorkspaceFileTextPreview leaked outside canary: %q", res.Text)
			}
			if full, err := JoinRoot(root, rel); err == nil {
				if res, err := ReadFileTextPreview(full); err == nil && strings.Contains(res.Text, "OUTSIDE_CANARY") {
					t.Fatalf("ReadFileTextPreview leaked outside canary: %q", res.Text)
				}
			}
		})
	})

	t.Run("ReadFileTextPage", func(t *testing.T) {
		wsDir := t.TempDir()
		benign := []byte("benign text page\n")
		canary := []byte("OUTSIDE_CANARY_TEXT_PAGE\n")
		runSymlinkTOCTOURace(t, wsDir, "page.txt", benign, canary, func(root, rel string) {
			if page, err := ReadWorkspaceFileTextPage(root, rel, 0); err == nil && strings.Contains(page.Text, "OUTSIDE_CANARY") {
				t.Fatalf("ReadWorkspaceFileTextPage leaked outside canary: %q", page.Text)
			}
			if full, err := JoinRoot(root, rel); err == nil {
				if page, err := ReadFileTextPage(full, 0); err == nil && strings.Contains(page.Text, "OUTSIDE_CANARY") {
					t.Fatalf("ReadFileTextPage leaked outside canary: %q", page.Text)
				}
			}
		})
	})

	t.Run("ReadXLSXPage", func(t *testing.T) {
		wsDir := t.TempDir()
		benign := buildTestXLSXBytes(t, "benign-xlsx-cell")
		canary := buildTestXLSXBytes(t, "OUTSIDE_CANARY_XLSX")
		runSymlinkTOCTOURace(t, wsDir, "book.xlsx", benign, canary, func(root, rel string) {
			if page, err := ReadWorkspaceXLSXPage(ctx, root, rel, XLSXPageRequest{}); err == nil && strings.Contains(page.Text, "OUTSIDE_CANARY") {
				t.Fatalf("ReadWorkspaceXLSXPage leaked outside canary: %q", page.Text)
			}
			if full, err := JoinRoot(root, rel); err == nil {
				if page, err := ReadXLSXPage(ctx, full, XLSXPageRequest{}); err == nil && strings.Contains(page.Text, "OUTSIDE_CANARY") {
					t.Fatalf("ReadXLSXPage leaked outside canary: %q", page.Text)
				}
			}
		})
	})

	t.Run("ReadWorkbookPage_XLS", func(t *testing.T) {
		wsDir := t.TempDir()
		benign := buildTestXLSBytes(42)
		canary := buildTestXLSBytes(999999)
		runSymlinkTOCTOURace(t, wsDir, "book.xls", benign, canary, func(root, rel string) {
			if page, err := ReadWorkspaceWorkbookPage(ctx, root, rel, XLSXPageRequest{}); err == nil && strings.Contains(page.Text, "999999") {
				t.Fatalf("ReadWorkspaceWorkbookPage(.xls) leaked outside canary: %q", page.Text)
			}
			if full, err := JoinRoot(root, rel); err == nil {
				if page, err := ReadWorkbookPage(ctx, full, XLSXPageRequest{}); err == nil && strings.Contains(page.Text, "999999") {
					t.Fatalf("ReadWorkbookPage(.xls) leaked outside canary: %q", page.Text)
				}
			}
		})
	})

	t.Run("ReadWorkbookPage_CSV", func(t *testing.T) {
		wsDir := t.TempDir()
		benign := []byte("col\nbenign-csv\n")
		canary := []byte("col\nOUTSIDE_CANARY_CSV\n")
		runSymlinkTOCTOURace(t, wsDir, "table.csv", benign, canary, func(root, rel string) {
			if page, err := ReadWorkspaceWorkbookPage(ctx, root, rel, XLSXPageRequest{}); err == nil && strings.Contains(page.Text, "OUTSIDE_CANARY") {
				t.Fatalf("ReadWorkspaceWorkbookPage(.csv) leaked outside canary: %q", page.Text)
			}
			if full, err := JoinRoot(root, rel); err == nil {
				if page, err := ReadWorkbookPage(ctx, full, XLSXPageRequest{}); err == nil && strings.Contains(page.Text, "OUTSIDE_CANARY") {
					t.Fatalf("ReadWorkbookPage(.csv) leaked outside canary: %q", page.Text)
				}
			}
		})
	})

	t.Run("ReadWorkbookPage_TSV", func(t *testing.T) {
		wsDir := t.TempDir()
		benign := []byte("col\nbenign-tsv\n")
		canary := []byte("col\nOUTSIDE_CANARY_TSV\n")
		runSymlinkTOCTOURace(t, wsDir, "table.tsv", benign, canary, func(root, rel string) {
			if page, err := ReadWorkspaceWorkbookPage(ctx, root, rel, XLSXPageRequest{}); err == nil && strings.Contains(page.Text, "OUTSIDE_CANARY") {
				t.Fatalf("ReadWorkspaceWorkbookPage(.tsv) leaked outside canary: %q", page.Text)
			}
			if full, err := JoinRoot(root, rel); err == nil {
				if page, err := ReadWorkbookPage(ctx, full, XLSXPageRequest{}); err == nil && strings.Contains(page.Text, "OUTSIDE_CANARY") {
					t.Fatalf("ReadWorkbookPage(.tsv) leaked outside canary: %q", page.Text)
				}
			}
		})
	})
}
