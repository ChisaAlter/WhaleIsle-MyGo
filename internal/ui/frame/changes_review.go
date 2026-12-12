package frame

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"strings"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/diffsurface"
	"whaleisle/internal/ui/widgets/diff"
)

type reviewPatchCache struct {
	source    *session.TurnFileDiff
	patch     string
	truncated bool
	hasAdd    bool
	hasDel    bool
	builds    int
}

// Only selectors/presentation survive layout persistence. Auth, snapshots,
// in-flight work and native-action outcomes stay in the session Store.
type ChangesReviewState struct {
	Host       string                 `json:"host"`
	SessionID  string                 `json:"sessionId"`
	Target     session.TurnFileTarget `json:"target"`
	Split      bool                   `json:"split"`
	Wrap       bool                   `json:"wrap"`
	scope      session.TurnFileScope
	requested  map[session.TurnFileRequest]bool
	patchCache reviewPatchCache
}

func (r *ChangesReviewState) cachedReviewPatch(content *session.TurnFileDiff) (string, bool, bool, bool) {
	if content == nil {
		return "", false, false, false
	}
	if r.patchCache.source == content {
		return r.patchCache.patch, r.patchCache.truncated, r.patchCache.hasAdd, r.patchCache.hasDel
	}
	patch, truncated, hasAdd, hasDel := reviewPatch(*content)
	r.patchCache = reviewPatchCache{
		source:    content,
		patch:     patch,
		truncated: truncated,
		hasAdd:    hasAdd,
		hasDel:    hasDel,
		builds:    r.patchCache.builds + 1,
	}
	return patch, truncated, hasAdd, hasDel
}

func (r *ChangesReviewState) bind(snapshot session.ViewState) bool {
	scope := snapshot.TurnFiles.Scope
	if scope.Binding == "" || scope.SessionID != r.SessionID || snapshot.SelectedID != r.SessionID || snapshot.TurnFiles.HostLabel != r.Host {
		return false
	}
	if r.scope.Binding != "" && r.scope != scope {
		return false
	}
	for _, d := range session.TurnDeliveries(snapshot.FlatMessages()) {
		if d.Changes != nil && d.Changes.Turn == r.Target.Turn && d.Changes.Seq == r.Target.Seq && r.Target.Kind == "changes" {
			r.scope = scope
			return true
		}
	}
	return false
}
func (w *WorkspacePanes) OpenChangesReview(snapshot session.ViewState, target session.TurnFileTarget) bool {
	r := &ChangesReviewState{Host: snapshot.TurnFiles.HostLabel, SessionID: snapshot.SelectedID, Target: target}
	if !r.bind(snapshot) {
		return false
	}
	if r.Target.Index < 0 {
		r.Target.Index = 0
	}
	if w.Root == nil {
		w.syncRoute("files")
	}
	var found *WorkspacePane
	w.Root.eachResource(func(n *WorkspacePane) {
		old := n.ChangesReview
		if found == nil && old != nil && old.Host == r.Host && old.SessionID == r.SessionID && old.Target.Seq == target.Seq && old.Target.Turn == target.Turn {
			found = n
		}
	})
	if found == nil {
		found = w.Root.find(w.Active)
		found.ChangesReview = r
	} else {
		found.ChangesReview.Target.Index = r.Target.Index
		found.ChangesReview.scope = r.scope
		found.ChangesReview.requested = nil
		found.ChangesReview.patchCache = reviewPatchCache{}
	}
	found = w.selectKind(found, "changes-review")
	w.focusPending = found.ID
	return true
}
func OpenChangesReview(m Model, scope session.TurnFileScope, target session.TurnFileTarget) {
	if m.Store == nil || m.Sizes == nil {
		return
	}
	snapshot := renderSnapshot(m)
	if scope != snapshot.TurnFiles.Scope {
		return
	}
	if m.Sizes.Workspace == nil {
		m.Sizes.Workspace = &WorkspacePanes{}
	}
	if !m.Sizes.Workspace.OpenChangesReview(snapshot, target) {
		return
	}
	if m.RightPaneTab != nil {
		*m.RightPaneTab = "changes-review"
	}
	if !m.RightPaneOpen && m.OnToggleTools != nil {
		m.OnToggleTools()
	}
}
func copyChangesReviewPane(target, source *WorkspacePane) {
	if target.Kind != "changes-review" || source.Kind != "changes-review" || source.ChangesReview == nil {
		return
	}
	copy := *source.ChangesReview
	copy.requested = nil
	copy.patchCache = reviewPatchCache{}
	target.ChangesReview = &copy
}
func changesReviewTitle(m Model) string {
	if m.workspacePane != nil && m.workspacePane.ChangesReview != nil {
		return fmt.Sprintf(paneLabel("第 %d 轮改动", "Turn %d changes"), m.workspacePane.ChangesReview.Target.Turn)
	}
	return paneLabel("本轮变更", "Turn changes")
}
func changesReviewPane(c *ui.Context, m Model) {
	if m.Store == nil || m.workspacePane == nil || m.workspacePane.ChangesReview == nil {
		ui.Text(c, paneLabel("从本轮交付卡打开变更", "Open changes from a turn delivery card"))
		return
	}
	r := m.workspacePane.ChangesReview
	snapshot := renderSnapshot(m)
	if !r.bind(snapshot) {
		ui.Text(c, paneLabel("请返回此变更所属的 Host 与会话并重新打开", "Return to the source Host and session and reopen this review"))
		return
	}
	t := tk(c)
	st := diff.Style{FontSize: 11, FG: t.Foreground, Muted: t.MutedForeground, Hunk: t.Primary, Add: t.Success, Del: t.Destructive}
	scope := r.scope
	run := func(target session.TurnFileTarget, action string) {
		m.Store.StartTurnFileAction(context.Background(), scope, session.TurnFileRequest{Target: target, Action: action})
	}
	ensure := func(target session.TurnFileTarget, action string) session.TurnFileResult {
		key := session.TurnFileRequest{Target: target, Action: action}
		result, exists := snapshot.TurnFiles.Results[key]
		if r.requested == nil {
			r.requested = map[session.TurnFileRequest]bool{}
		}
		if !exists && !r.requested[key] {
			r.requested[key] = true
			run(target, action)
		}
		return result
	}
	base := r.Target
	base.Index = -1
	summary := ensure(base, "summary")
	host := ensure(base, "host")
	status := func(result session.TurnFileResult, target session.TurnFileTarget, action string) bool {
		if result.Error != "" {
			ui.Text(c, result.Error).TextColor(st.Muted)
			if coss.Button(c, paneLabel("重试", "Retry"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Disabled: result.Busy}).Clicked() {
				run(target, action)
			}
			return false
		}
		if result.Busy || !result.Ready {
			ui.Text(c, paneLabel("正在读取改动…", "Loading…")).TextColor(st.Muted)
			return false
		}
		return true
	}
	if !status(summary, base, "summary") || summary.Summary == nil {
		return
	}
	files := summary.Summary.Files
	if len(files) == 0 {
		ui.Text(c, paneLabel("本轮没有文件变更", "No changed files in this turn"))
		return
	}
	if r.Target.Index < 0 || r.Target.Index >= len(files) {
		r.Target.Index = 0
	}
	target := r.Target
	nativeMenuError := ""
	ui.Row(c).Height(36).Shrink(0).MinWidth(0).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
		file := files[r.Target.Index]
		selector := coss.Button(c, "", coss.ButtonOptions{
			Variant: coss.ButtonGhost,
			Size:    coss.ButtonSM,
			Label:   paneLabel("选择要查看的文件", "Choose file"),
			Content: func() {
				ui.Text(c, file.Display).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(12).PassThrough()
				ui.Icon(c, reviewChevronIcon).Size(12, 12).Shrink(0).PassThrough()
			},
		}).Grow(1).MinWidth(0).Padding(0, design.Sp(1)).Gap(design.Sp(1.5)).Radius(design.RadiusSM).AlignItems(ui.Center).
			Tooltip(fmt.Sprintf("%s\n%s · %s · event %d\n%s", file.Display, r.Host, r.SessionID, r.Target.Seq, paneLabel("本轮起止快照，并非当前文件", "Turn-start/end snapshot, not current file contents")))
		selector.Menu(func(menu *ui.Menu) {
			for i, f := range files {
				counts := fmt.Sprintf("+%d −%d", f.Added, f.Deleted)
				if f.Binary {
					counts = paneLabel("二进制", "Binary")
				} else if f.Oversized {
					counts = paneLabel("文件过大，无法显示改动", "Too large")
				}
				if menu.Item(f.Display + "  " + counts).Checked(i == r.Target.Index).Chosen() {
					r.Target.Index = i
				}
			}
		})
		if file.Binary || file.Oversized {
			caption := paneLabel("二进制", "Binary")
			if file.Oversized && !file.Binary {
				caption = paneLabel("文件过大，无法显示改动", "Too large")
			}
			ui.Text(c, caption).Shrink(0).FontSize(11).TextColor(st.Muted)
		} else {
			ui.Text(c, fmt.Sprintf("+%d", file.Added)).Shrink(0).FontSize(11).TextColor(st.Add)
			ui.Text(c, fmt.Sprintf("−%d", file.Deleted)).Shrink(0).FontSize(11).TextColor(st.Del)
		}
		label := paneLabel("切换为左右对比", "Split view")
		if r.Split {
			label = paneLabel("切换为单栏对比", "Unified view")
		}
		if reviewToolbarButton(c, label, reviewSplitIcon).Selected(r.Split).Clicked() {
			r.Split = !r.Split
		}
		label = paneLabel("开启自动换行", "Wrap lines")
		if r.Wrap {
			label = paneLabel("关闭自动换行", "No wrap")
		}
		wrapIcon := reviewWrapIcon
		if r.Wrap {
			wrapIcon = reviewNowrapIcon
		}
		if reviewToolbarButton(c, label, wrapIcon).Selected(r.Wrap).Clicked() {
			r.Wrap = !r.Wrap
		}
		if reviewToolbarButton(c, paneLabel("在侧边栏打开整个文件", "Open full file"), reviewInspectIcon).Disabled(m.OnOpenDeliverable == nil).Clicked() {
			if path, ok := m.Store.ChangesReviewPath(r.scope, target); ok {
				m.OnOpenDeliverable(path)
			}
		}
		nativeMenuError = changesReviewNativeMenu(c, r.Target, snapshot.TurnFiles, host.Host != nil && host.Host.Available, ensure, run)
	})
	target = r.Target
	if host.Error != "" {
		frameErrorAlert(c, frameAlertOptions{
			ID:       "changes-review-host",
			Message:  paneLabel("没能读取 Host 的文件信息，可以再试一次。", "Host file information could not be read. Try again."),
			Detail:   host.Error,
			Action:   paneLabel("重试 Host 信息", "Retry Host info"),
			OnAction: func() { run(base, "host") },
		})
	}
	if nativeMenuError != "" {
		frameErrorAlert(c, frameAlertOptions{
			ID:      "changes-review-native",
			Message: paneLabel("Host 文件操作没有完成，请再试一次。", "The Host file action did not finish. Try it again."),
			Detail:  nativeMenuError,
		})
	}
	result := ensure(target, "diff")
	if !status(result, target, "diff") || result.Diff == nil {
		return
	}
	content := result.Diff
	if content.Kind != "text" {
		ui.Text(c, content.Kind+paneLabel("：没有文本对比", ": no text comparison"))
		return
	}
	if content.Before != nil && !*content.Before {
		ui.Text(c, paneLabel("本轮新建的文件", "File created this turn"))
	}
	if content.After != nil && !*content.After {
		ui.Text(c, paneLabel("本轮删除的文件", "File deleted this turn"))
	}
	if content.Coarse != nil && *content.Coarse {
		ui.Text(c, paneLabel("逐行对比超时，按整个文件替换显示", "Host supplied whole-file replacement"))
	}
	patch, truncated, hasAdd, hasDel := r.cachedReviewPatch(content)
	if truncated {
		ui.Text(c, paneLabel("只显示前 5000 行", "Showing the first 5000 lines"))
	}
	if patch == "" {
		ui.Text(c, paneLabel("两侧内容相同", "No text changes"))
		return
	}
	ui.Column(c.Key("changes-review-patch")).Fill().MinWidth(0).MinHeight(0).Children(func() {
		diffsurface.RecordedPatchView(c, patch, r.Split && hasAdd && hasDel, r.Wrap, st)
	})
}
func reviewPatch(content session.TurnFileDiff) (string, bool, bool, bool) {
	var b strings.Builder
	count := 0
	added, deleted := false, false
	for _, h := range content.Hunks {
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		for _, line := range h.Lines {
			if count == 5000 {
				return b.String(), true, added, deleted
			}
			count++
			added = added || strings.HasPrefix(line, "+")
			deleted = deleted || strings.HasPrefix(line, "-")
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String(), false, added, deleted
}
