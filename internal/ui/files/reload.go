package files

import "whaleisle/internal/errcopy"

// ReloadSelectedFile is the page command's explicit refresh, sharing all draft,
// save, delivery-source and document checks with the visible toolbar action.
func ReloadSelectedFile(m Model) { reloadSelectedFile(m) }

// RefreshExplorer reuses the Files tree toolbar without activating an editor.
func RefreshExplorer(m Model) {
	if m.Tabs == nil {
		return
	}
	if m.Tabs.Tree != nil {
		m.Tabs.Tree.Refresh()
	}
	if m.Tabs.Search != nil {
		m.Tabs.Search.Cancel()
	}
	if m.Tabs.ContentSearch != nil {
		m.Tabs.ContentSearch.Cancel()
	}
	m.Tabs.explorerError = ""
}

// reloadSelectedFile follows the original Files activation/Refresh contract:
// reread clean tabs while preserving both the draft and its original save base
// when an unsaved tab encounters new, missing, binary or truncated disk bytes.
func reloadSelectedFile(m Model) {
	if tab := selectedTab(m); tab != nil && tab.deliverySource != nil {
		var err error
		m, err = deliveryReadModel(m, tab)
		if err != nil {
			rejectDeliveryRead(m, tab, err)
			return
		}
	}
	if tab := selectedTab(m); tab != nil && tab.document.enabled && tab.document.surface != nil {
		tab.document.surface.Reload()
		return
	}
	if m.SelectedFile == nil || *m.SelectedFile == "" {
		return
	}
	capture(m)
	if tab := selectedTab(m); tab != nil {
		applySaveResult(m, tab)
		if tab.save != nil && tab.save.View().Running {
			setFileStatus(m, label("保存正在进行，暂不重新载入。草稿已保留。", "Save in progress; reload paused and draft kept."))
			capture(m)
			return
		}
		disposeSave(tab)
	}
	rel := *m.SelectedFile
	if tab := selectedTab(m); tab != nil {
		if m.Tabs != nil {
			m.Tabs.stopImageRead(false)
		}
		tab.image = nil
		tab.selectionText = ""
		tab.selectionStart, tab.selectionEnd = 0, 0
	}
	if tab := selectedTab(m); tab != nil && isTablePreviewPath(rel) {
		tab.tableRequest.Version = "" // Explicit Reload permits a new file version.
	}
	if m.Tabs != nil && isAsyncPreviewPath(rel) {
		beginTextRead(m)
		return
	}
	dirty := m.EditDraft != nil && m.Preview != nil && *m.EditDraft != *m.Preview
	remotePreview := false
	text, errMsg, truncated := "", "", false
	if tab := selectedTab(m); tab != nil && tab.deliverySource != nil {
		if _, err := previewPathResolver(m, tab)(); err != nil {
			errMsg = errcopy.Sentence(err)
		} else {
			text, errMsg, truncated = loadPreview(m.WorkspaceRoot, rel)
		}
	} else {
		text, errMsg, truncated = loadPreview(m.WorkspaceRoot, rel)
	}
	if truncated && m.Tabs == nil {
		errMsg = truncatedPreviewNotice()
	}
	if errMsg != "" && m.ReadRemote != nil && !isTablePreviewPath(rel) {
		if remote, remoteErr := LoadPreviewRemote(m.ReadRemote, rel); remoteErr == "" {
			text, errMsg = remote, ""
			remotePreview = true
			truncated = false
		}
	}
	if tab := selectedTab(m); tab != nil && errMsg == "" {
		tab.Truncated = truncated
	}
	if dirty {
		tab := selectedTab(m)
		if errMsg == "" && !truncated && tab != nil {
			if text != *m.Preview {
				tab.hasConflict = true
				tab.conflictContent = text
				tab.conflictTruncated = false
				tab.externalChanged = true
				tab.readBlocked = true
			} else {
				tab.hasConflict = false
				tab.conflictContent = ""
				tab.conflictTruncated = false
				tab.externalChanged = false
				tab.readBlocked = false
			}
		}
		if m.EditStatus != nil {
			switch {
			case errMsg != "":
				*m.EditStatus = label("重新载入失败，草稿保留：", "Reload failed; draft kept: ") + errMsg
			case truncated:
				*m.EditStatus = label("磁盘文件已超出完整预览上限，草稿保留且停止保存。请复制草稿并在外部编辑器核对。", "File now exceeds the complete preview limit. Draft kept and saving stopped. Copy it and reconcile in an external editor.")
			case text != *m.Preview:
				*m.EditStatus = label("磁盘文件已变化且与当前草稿冲突；请复制草稿或解决冲突。", "File changed on disk and conflicts with your draft. Copy the draft or resolve the conflict.")
			default:
				*m.EditStatus = label("文件未变化，未保存草稿已保留", "File unchanged; unsaved draft kept")
			}
		}
		capture(m)
		return
	}
	if (truncated || isPreviewImage(rel) || mediaMode(m, rel)) && m.Editing != nil {
		*m.Editing = false
	}
	if m.PreviewErr != nil {
		*m.PreviewErr = errMsg
	}
	if errMsg == "" {
		if tab := selectedTab(m); tab != nil {
			tab.Remote = remotePreview
		}
		if m.Preview != nil {
			*m.Preview = text
		}
		if m.EditDraft != nil {
			*m.EditDraft = text
		}
	}
	if m.EditStatus != nil {
		*m.EditStatus = ""
	}
	if m.StatNote != nil && m.StatRemote != nil {
		*m.StatNote = m.StatRemote(rel)
	}
	capture(m)
}
