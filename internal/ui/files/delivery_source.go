package files

import (
	"context"
	"errors"

	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/errcopy"
)

// Runtime-only authority for one declared saved local file. A tab can retain its
// draft across Host changes, but neither an old read nor a new frame may silently
// reinterpret this declaration using another Host, session, or replacement file.
type deliveryPreviewSource struct {
	binding string
	session string
	source  *workspacefs.DeliverySource
}

func (s *deliveryPreviewSource) current(m Model) bool {
	return s != nil && s.source != nil && s.binding == m.BindingID && s.session == m.SessionID && s.source.Root() == m.WorkspaceRoot &&
		(m.Tabs == nil || m.Tabs.binding == m.BindingID && m.Tabs.boundRoot == m.WorkspaceRoot)
}

func deliverySourceChanged() error {
	return errors.New(label("本地预览来源已更改，请从当前会话的文件卡重新打开。", "Local preview source changed; reopen it from the current session's file card."))
}

func mapDeliveryError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, workspacefs.ErrDeliverySourceChanged) {
		return deliverySourceChanged()
	}
	if errors.Is(err, workspacefs.ErrDeliveryPreviewTooLarge) {
		return errors.New(label("文件超过只读预览大小限制", "File exceeds the read-only preview size limit"))
	}
	return err
}

func (s *deliveryPreviewSource) resolve() (string, error) {
	if s == nil || s.source == nil {
		return "", deliverySourceChanged()
	}
	full, err := s.source.Resolve()
	return full, mapDeliveryError(err)
}

func (s *deliveryPreviewSource) readBytes(ctx context.Context, limit int64) ([]byte, error) {
	if s == nil || s.source == nil {
		return nil, deliverySourceChanged()
	}
	data, err := s.source.ReadBytes(ctx, limit)
	return data, mapDeliveryError(err)
}

func (s *deliveryPreviewSource) readTextPage(ctx context.Context, offset int64) (workspacefs.TextPage, error) {
	if s == nil || s.source == nil {
		return workspacefs.TextPage{}, deliverySourceChanged()
	}
	page, err := s.source.ReadTextPage(ctx, offset)
	return page, mapDeliveryError(err)
}

func (s *deliveryPreviewSource) readTable(ctx context.Context, request workspacefs.XLSXPageRequest) (*workspacefs.XLSXPage, error) {
	if s == nil || s.source == nil {
		return nil, deliverySourceChanged()
	}
	table, err := s.source.ReadTable(ctx, request)
	return table, mapDeliveryError(err)
}

func previewPathResolver(m Model, tab *FileTab) func() (string, error) {
	if tab != nil && tab.deliverySource != nil {
		source := tab.deliverySource
		if !source.current(m) {
			return func() (string, error) { return "", deliverySourceChanged() }
		}
		return source.resolve
	}
	root, path := m.WorkspaceRoot, tab.Path
	return func() (string, error) { return workspacefs.JoinRoot(root, path) }
}

// Strip every alternate reader on each operation, not just the admission frame.
// The source remains on the tab when it is revisited, paged, observed or reloaded.
func deliveryReadModel(m Model, tab *FileTab) (Model, error) {
	if tab == nil || tab.deliverySource == nil {
		return m, nil
	}
	m.ReadRemote, m.ReadRemoteContext, m.ReadTextPageContext = nil, nil, nil
	m.ReadImageContext = nil
	m.ReadTableContext, m.StatRemote, m.StatRemoteContext = nil, nil, nil
	m.OpenDocumentViewer = nil
	m.WatchRemoteContext = nil
	if !tab.deliverySource.current(m) {
		return m, deliverySourceChanged()
	}
	source := tab.deliverySource.source
	m.WatchRemoteContext = func(ctx context.Context, _ string, changed func()) error {
		// Poll only this saved local file. Host directory subscriptions must never
		// turn a local delivery into a Host-owned resource.
		return source.Watch(ctx, changed)
	}
	return m, nil
}

func rejectDeliveryRead(m Model, tab *FileTab, err error) {
	if m.Tabs != nil {
		m.Tabs.stopTextRead(false, false)
		m.Tabs.stopResourceObserver()
		m.Tabs.stopImageRead(false)
	}
	if !tab.Dirty() {
		tab.Preview, tab.Draft = "", ""
	}
	tab.Error = errcopy.Sentence(err)
	tab.readLoading, tab.readResume, tab.readBlocked = false, false, true
	tab.Editing = false
	tab.image = nil
	tab.closeDocumentSurface()
	restore(m, tab)
}

func syncDeliveryPreview(m Model) {
	if tab := selectedTab(m); tab != nil && tab.deliverySource != nil && !tab.deliverySource.current(m) {
		rejectDeliveryRead(m, tab, deliverySourceChanged())
	}
}
