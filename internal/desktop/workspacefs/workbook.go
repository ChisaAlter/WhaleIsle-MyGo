package workspacefs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ReadWorkbookPage reads XLS, XLSX, CSV, or TSV through the existing read-only page model.
// Prefer ReadWorkspaceWorkbookPage when the workspace root and relative path are known.
func ReadWorkbookPage(ctx context.Context, filePath string, request XLSXPageRequest) (*XLSXPage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".xlsx":
		return ReadXLSXPage(ctx, filePath, request)
	case ".xls":
		return readXLSFilePage(ctx, filePath, request)
	case ".csv", ".tsv":
		opened, err := openParentRootRegularReadOnly(filePath)
		if err != nil {
			return nil, err
		}
		defer opened.Close()
		data, err := io.ReadAll(io.LimitReader(opened.file, xlsxMaxFileBytes+1))
		if err != nil {
			return nil, err
		}
		return ReadNamedWorkbookBytesPage(ctx, filePath, data, request)
	default:
		return nil, errors.New("Native workbook reader supports XLSX, XLS, CSV and TSV files")
	}
}

// ReadWorkspaceWorkbookPage reads XLS, XLSX, CSV, or TSV confined within root
// via *os.Root without following symlinks.
func ReadWorkspaceWorkbookPage(ctx context.Context, root, rel string, request XLSXPageRequest) (*XLSXPage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".xlsx":
		return ReadWorkspaceXLSXPage(ctx, root, rel, request)
	case ".xls":
		return readWorkspaceXLSFilePage(ctx, root, rel, request)
	case ".csv", ".tsv":
		opened, err := openWorkspaceRegularReadOnly(root, rel)
		if err != nil {
			return nil, err
		}
		defer opened.Close()
		data, err := io.ReadAll(io.LimitReader(opened.file, xlsxMaxFileBytes+1))
		if err != nil {
			return nil, err
		}
		return ReadNamedWorkbookBytesPage(ctx, rel, data, request)
	default:
		return nil, errors.New("Native workbook reader supports XLSX, XLS, CSV and TSV files")
	}
}

// ReadWorkbookBytesPage is shared by remote Host and child-session snapshots.
// OLE compound workbooks use the XLS reader; XLSX retains its existing reader.
func ReadWorkbookBytesPage(ctx context.Context, data []byte, request XLSXPageRequest) (*XLSXPage, error) {
	if !bytes.HasPrefix(data, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) {
		return ReadXLSXBytesPage(ctx, data, request)
	}
	if int64(len(data)) > xlsxMaxFileBytes {
		return nil, errors.New("XLS exceeds the 16 MiB native reader limit")
	}
	version := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	return readXLSPage(ctx, bytes.NewReader(data), version, request)
}

func readXLSFilePage(ctx context.Context, filePath string, request XLSXPageRequest) (*XLSXPage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	opened, err := openParentRootRegularReadOnly(filePath)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	return readXLSOpenedPage(ctx, opened, request)
}

func readWorkspaceXLSFilePage(ctx context.Context, root, rel string, request XLSXPageRequest) (*XLSXPage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	opened, err := openWorkspaceRegularReadOnly(root, rel)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	return readXLSOpenedPage(ctx, opened, request)
}

func readXLSOpenedPage(ctx context.Context, opened *openedRegularFile, request XLSXPageRequest) (*XLSXPage, error) {
	st := opened.info
	if st.Size() > xlsxMaxFileBytes {
		return nil, errors.New("XLS exceeds the 16 MiB native reader limit; use Open external")
	}
	version := fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
	page, err := readXLSPage(ctx, io.NewSectionReader(opened.file, 0, st.Size()), version, request)
	if err != nil {
		return nil, err
	}
	after, err := opened.file.Stat()
	if err != nil {
		return nil, err
	}
	current, err := opened.parent.Lstat(opened.leaf)
	if err != nil {
		return nil, err
	}
	if current.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !current.Mode().IsRegular() ||
		!os.SameFile(st, current) || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return nil, errors.New("Workbook changed during reading; choose Reload")
	}
	return page, nil
}

// ReadNamedWorkbookBytesPage dispatches text tables by extension, preserving the
// delimiter even for a one-column or empty remote file.
func ReadNamedWorkbookBytesPage(ctx context.Context, name string, data []byte, request XLSXPageRequest) (*XLSXPage, error) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".csv":
		return readDelimitedPage(ctx, data, ',', request)
	case ".tsv":
		return readDelimitedPage(ctx, data, '\t', request)
	default:
		return ReadWorkbookBytesPage(ctx, data, request)
	}
}
