package files

import (
	"context"
	"errors"
	"time"

	"whaleisle/internal/desktop/mediapreview"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/i18n"
)

func isAsyncTextPath(path string) bool {
	kind := workspacefs.ClassifyDoc(path)
	return !isPreviewImage(path) && !mediapreview.Supports(path) && (kind == workspacefs.DocNone || kind == workspacefs.DocHTML)
}

func isAsyncPreviewPath(path string) bool {
	return isAsyncTextPath(path) || isTablePreviewPath(path)
}

func textReadBlocked(m Model) bool {
	t := selectedTab(m)
	return t != nil && t.readBlocked
}

func textReadOwnerFor(m Model, t *FileTab) textReadOwner {
	return textReadOwner{binding: m.BindingID, root: m.WorkspaceRoot, session: m.SessionID, path: t.Path, tab: t.readID}
}

func (t *Tabs) stopTextRead(resume, closeQueue bool) {
	if t == nil {
		return
	}
	if t.readTab != nil {
		if resume && t.readTab.textPaged && t.readTab.pendingLine.line > 0 {
			t.readTab.pendingLine.resume = true
		}
		t.readTab.readLoading = false
		t.readTab.readResume = resume && !t.readTab.textPaged
		t.readTab = nil
	}
	if t.textReader != nil {
		t.textReader.stop(closeQueue)
	}
}

func beginTextRead(m Model) {
	tab := selectedTab(m)
	if m.Tabs == nil || tab == nil || !isAsyncPreviewPath(tab.Path) {
		return
	}
	var sourceErr error
	m, sourceErr = deliveryReadModel(m, tab)
	if sourceErr != nil {
		rejectDeliveryRead(m, tab, sourceErr)
		return
	}
	resolve := previewPathResolver(m, tab)
	localSource := tab.deliverySource
	capture(m)
	applySaveResult(m, tab)
	tab.readBlocked = true
	tab.pendingLine.begin()
	if tab.revealLine > 0 {
		tab.pendingLine.deferRequest(tab.revealLine)
		tab.revealLine = 0
	}
	if tab.save != nil && tab.save.View().Running {
		tab.readResume = true
		return // Preserve the in-flight save receipt before rereading its baseline.
	}
	disposeSave(tab)
	t := m.Tabs
	t.stopTextRead(true, false)
	if t.textReader == nil {
		t.textReader = &textReadQueue{}
	}
	if m.notify != nil {
		t.textReader.setNotify(m.notify)
	}
	if tab.readID == 0 {
		t.readSerial++
		tab.readID = t.readSerial
	}
	tab.readBlocked, tab.readLoading, tab.readResume = true, true, false
	t.readTab = tab
	root, path := m.WorkspaceRoot, tab.Path
	tableRequest := tab.tableRequest
	if isTablePreviewPath(path) && !tab.Dirty() {
		tab.Preview, tab.Draft, tab.Error = "", "", ""
		tab.Editing = false
		restore(m, tab)
	}
	remote, stat := m.ReadRemoteContext, m.StatRemoteContext
	remotePage := m.ReadTextPageContext
	remoteTable := m.ReadTableContext
	hostOnly := m.HostOnly
	// Capture immutable values and context-capable, frame-bound Host readers.
	// Legacy callbacks may resolve a different Host at invocation time and must
	// never run on this worker.
	t.textReader.request(textReadOwnerFor(m, tab), func(ctx context.Context) textReadResult {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		out := textReadResult{}
		if ctx.Err() != nil {
			return out
		}
		if hostOnly && localSource == nil {
			if isTablePreviewPath(path) {
				if remoteTable == nil {
					out.err = errors.New("Host workbook reader is unavailable")
				} else {
					out.table, out.err = remoteTable(ctx, path, tableRequest)
					out.remote = true
					if out.table != nil {
						out.text = out.table.Text
					}
				}
			} else if remotePage != nil {
				page, e := remotePage(ctx, path, 0)
				out.text, out.err, out.remote, out.truncated, out.page = page.Text, e, true, !page.EOF, &page
			} else if remote != nil {
				out.text, out.err = remote(ctx, path)
				out.remote = true
			} else {
				out.err = errors.New("Host resource reader is unavailable")
			}
			if ctx.Err() != nil {
				out.err = ctx.Err()
			}
			return out
		}
		full, err := resolve()
		out.fullPath = full
		if (err == nil || (isTablePreviewPath(path) && remoteTable != nil)) && ctx.Err() == nil {
			if isTablePreviewPath(path) {
				if localSource != nil {
					out.table, err = localSource.readTable(ctx, tableRequest)
				} else if remoteTable != nil {
					out.table, err = remoteTable(ctx, path, tableRequest)
					out.remote = true
				} else {
					out.table, err = readWorkspaceTablePreview(ctx, root, path, tableRequest)
				}
				if out.table != nil {
					out.text = out.table.Text
				}
			} else {
				var page workspacefs.TextPage
				if localSource != nil {
					page, err = localSource.readTextPage(ctx, 0)
				} else {
					page, err = workspacefs.ReadWorkspaceFileTextPage(root, path, 0)
				}
				out.text, out.truncated, out.page = page.Text, !page.EOF, &page
			}
		}
		out.err = err
		if out.err != nil && (remote != nil || remotePage != nil) && ctx.Err() == nil && !isTablePreviewPath(path) {
			if remotePage != nil {
				page, pageErr := remotePage(ctx, path, 0)
				out.text, out.err, out.remote, out.truncated, out.page = page.Text, pageErr, true, !page.EOF, &page
			} else if body, remoteErr := remote(ctx, path); remoteErr == nil {
				out.text, out.err, out.remote, out.truncated = body, nil, true, false
			}
		}
		if stat != nil && ctx.Err() == nil {
			out.stat = stat(ctx, path)
		}
		if ctx.Err() != nil {
			out.err = ctx.Err()
		}
		return out
	})
}

// Runs only on the UI thread with the current frame's binding and tab pointers.
func syncTextRead(m Model) {
	if m.Tabs == nil {
		return
	}
	tab := selectedTab(m)
	if tab == nil || !isAsyncPreviewPath(tab.Path) {
		return
	}
	if tab.readResume {
		beginTextRead(m)
	}
	if tab.pendingLine.resume && !tab.readLoading {
		tab.pendingLine.resume = false
		continueTextLine(m)
	}
	t := m.Tabs
	if t.textReader == nil || t.readTab != tab || t.binding != m.BindingID || t.boundRoot != m.WorkspaceRoot {
		return
	}
	t.textReader.setNotify(m.notify)
	result, ready := t.textReader.take(textReadOwnerFor(m, tab))
	if !ready {
		return
	}
	t.readTab = nil
	tab.readLoading, tab.readResume = false, false
	tab.readBlocked = result.err != nil
	t.stopResourceObserver() // Retire probes begun before this explicit read completed.
	applyTextRead(m, result)
}

func applyTextRead(m Model, result textReadResult) {
	capture(m)
	tab := selectedTab(m)
	if tab == nil {
		return
	}
	problem := ""
	if result.err != nil {
		problem = errcopy.Sentence(result.err)
		if errors.Is(result.err, workspacefs.ErrBinary) {
			problem = i18n.T(i18n.KeyFilesBinary)
		}
	}
	if result.appendPage {
		applyNextTextPage(m, tab, result)
		return
	}
	dirty := tab.Dirty()
	next := reconcileTextRead(textReadState{
		preview:         tab.Preview,
		draft:           tab.Draft,
		conflictContent: tab.conflictContent,
		truncated:       tab.Truncated,
		remote:          tab.Remote,
		hasConflict:     tab.hasConflict,
		conflictTrunc:   tab.conflictTruncated,
	}, result)
	tab.Preview, tab.Draft = next.preview, next.draft
	tab.Truncated, tab.Remote, tab.readBlocked = next.truncated, next.remote, next.blocked
	tab.hasConflict, tab.conflictContent, tab.conflictTruncated = next.hasConflict, next.conflictContent, next.conflictTrunc
	tab.readFullPath = result.fullPath
	if result.err == nil && !dirty && result.page != nil {
		tab.textPage = *result.page
		tab.textPaged = !result.page.EOF
	}
	if isTablePreviewPath(tab.Path) && result.err == nil {
		tab.tablePage = result.table
		if result.table != nil {
			tab.tableRequest = result.table.Request
		}
		tab.Editing = false
	}
	if dirty {
		switch {
		case problem != "":
			tab.Status = label("重新载入失败，草稿保留：", "Reload failed; draft kept: ") + problem
		case result.truncated:
			tab.Status = label("磁盘文件超出完整预览上限，草稿已保留；可显式保存草稿。", "File exceeds the complete preview limit. Draft kept; explicit Save remains available.")
		case next.hasConflict:
			tab.externalChanged = true
			tab.Status = label("磁盘文件已修改且与当前草稿冲突；已保留草稿与磁盘版本，请选择应用磁盘版本或以当前草稿覆盖磁盘。", "File changed on disk and conflicts with your draft. Both versions were kept; apply the disk version or overwrite the disk file.")
		default:
			tab.Status = label("文件未变化，未保存草稿已保留", "File unchanged; unsaved draft kept")
			if !result.remote && !tab.Remote {
				tab.externalChanged = false
			}
		}
	} else {
		if problem == "" {
			tab.externalChanged = false
			tab.hasConflict = false
			tab.conflictContent = ""
			tab.conflictTruncated = false
		}
		tab.Error = problem
		tab.Status = ""
		if problem == "" {
			if result.truncated {
				tab.Editing = false
			}
		}
	}
	tab.Stat = result.stat
	restore(m, tab)
	if problem == "" {
		continueTextLine(m)
	}
}

// A text toolbar reuses only the path already authorized by its completed read.
// Revalidate on explicit filesystem actions, not on every UI paint.
func textPreviewPath(m Model, path string) string {
	if t := selectedTab(m); t != nil && isAsyncPreviewPath(path) {
		return t.readFullPath
	}
	full, _ := workspacefs.JoinRoot(m.WorkspaceRoot, path)
	return full
}

func withPreviewPath(m Model, rel, full string, action func(string)) {
	if isAsyncPreviewPath(rel) {
		var err error
		full, err = workspacefs.JoinRoot(m.WorkspaceRoot, rel)
		if err != nil {
			setFileError(m, err)
			return
		}
	}
	action(full)
}
