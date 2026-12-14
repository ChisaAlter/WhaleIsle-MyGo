package diffsurface

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/git"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
)

type commitListResult struct {
	entries    []git.CommitEntry
	hasMore    bool
	appendPage bool
	err        error
}

type commitListRequest struct {
	root   string
	gen    uint64
	cancel context.CancelFunc
	exited <-chan struct{}
	done   chan commitListResult
}

func (w *Workbench) cancelCommitHistory() {
	if w.historyRequest != nil {
		w.historyRequest.cancel()
		w.historyRequest = nil
	}
}

func (w *Workbench) requestCommitHistory(appendPage, force bool) {
	if w == nil || !w.Repository || strings.TrimSpace(w.Root) == "" {
		return
	}
	gen := w.bindRoot(w.Root)
	if !force && !appendPage && w.historyRequest != nil && w.historyRequest.root == w.Root && (w.historyRequest.gen == 0 || w.historyRequest.gen == gen) {
		return
	}
	if !force && !appendPage && w.HistoryLoaded && w.HistoryError == "" {
		return
	}
	w.cancelCommitHistory()
	skip := 0
	if appendPage {
		skip = len(w.HistoryCommits)
	}
	request := &commitListRequest{root: w.Root, gen: gen, done: make(chan commitListResult, 1)}
	w.historyRequest = request
	root, loader, invalidate := w.Root, w.loader, w.invalidate
	ops := gitOps
	w.HistoryError = ""
	task := git.StartCommitListRead(10*time.Second, root, git.DefaultCommitLogLimit, skip, ops.listCommits, true, func(entries []git.CommitEntry, hasMore bool, err error) {
		request.done <- commitListResult{entries: entries, hasMore: hasMore, appendPage: appendPage, err: err}
		if loader != nil {
			loader.notify()
		} else if invalidate != nil {
			invalidate()
		}
	})
	request.cancel = task.Cancel
	request.exited = task.Done()
	w.trackTask(task)
}

func (w *Workbench) finishCommitHistory() {
	request := w.historyRequest
	if request == nil {
		return
	}
	if request.root != w.Root || (request.gen != 0 && request.gen != w.currentGen()) {
		w.cancelCommitHistory()
		return
	}
	select {
	case result := <-request.done:
		w.historyRequest = nil
		w.HistoryLoaded = true
		if result.err != nil {
			w.HistoryError = errcopy.Under(word("提交历史加载失败。", "Failed to load commit history."), result.err)
		} else {
			w.HistoryError = ""
			if result.appendPage {
				w.HistoryCommits = append(w.HistoryCommits, result.entries...)
			} else {
				w.HistoryCommits = result.entries
			}
			w.HistoryHasMore = result.hasMore
		}
	default:
	}
}

func paintCommitHistory(c *ui.Context, m Model, fg, muted ui.Color) {
	w := m.Workbench
	if w == nil || !w.HistoryOpen {
		return
	}
	w.finishCommitHistory()
	ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Padding(design.Sp(2)).Radius(design.RadiusMD).Border(0.5, c.Theme().Border).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, word("提交历史", "Commit history")).FontSize(fonttheme.InterfaceSize(11)).FontWeight(500).TextColor(fg).Shrink(0)
			ui.Box(c).Grow(1).MinWidth(110).Children(func() {
				coss.Input(c, &w.HistoryQuery, coss.InputOptions{
					Size:        coss.InputSM,
					Placeholder: word("筛选提交…", "Filter commits…"),
					Key:         "commit-history-filter",
				})
			})
			if coss.Button(c, word("刷新", "Refresh"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Key: "commit-history-refresh"}).Shrink(0).Clicked() {
				w.requestCommitHistory(false, true)
			}
		})
		if w.HistoryError != "" {
			ui.Text(c, w.HistoryError).FontSize(fonttheme.InterfaceSize(11)).TextColor(c.Theme().Danger)
			return
		}
		if w.historyRequest != nil && len(w.HistoryCommits) == 0 {
			ui.Text(c, word("正在加载提交历史…", "Loading commit history…")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			return
		}
		if len(w.HistoryCommits) == 0 {
			ui.Text(c, word("暂无提交记录", "No commits yet")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			return
		}
		needle := strings.ToLower(strings.TrimSpace(w.HistoryQuery))
		ui.Scroll(c).FillWidth().MaxHeight(180).Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(0.5)).Children(func() {
				matches := 0
				for _, commit := range w.HistoryCommits {
					item := commit
					if needle != "" &&
						!strings.Contains(strings.ToLower(item.ShortHash), needle) &&
						!strings.Contains(strings.ToLower(item.Hash), needle) &&
						!strings.Contains(strings.ToLower(item.Subject), needle) &&
						!strings.Contains(strings.ToLower(item.Author), needle) {
						continue
					}
					matches++
					selected := w.CommitRef == item.Hash
					row := ui.ButtonBase(c.Key("commit-history-row-"+item.Hash)).
						FillWidth().MinWidth(0).MinHeight(26).Padding(design.Sp(1), design.Sp(2)).
						Radius(design.RadiusSM).AlignItems(ui.Stretch).
						Cursor(ui.CursorPointer).Selected(selected).Label(item.ShortHash + " " + item.Subject).
						Tooltip(commitHistoryTooltip(item))
					if selected {
						row.Background(c.Theme().SurfaceHover)
					} else if row.Hovered() {
						row.Background(c.Theme().SurfaceHover)
					}
					hashColor := muted
					if selected {
						hashColor = c.Theme().Accent
					}
					row.Children(func() {
						ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(0.5)).Children(func() {
							ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
								ui.Text(c, item.ShortHash).Shrink(0).Font("monospace").FontSize(fonttheme.InterfaceSize(11)).TextColor(hashColor)
								ui.Text(c, item.Subject).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(fonttheme.InterfaceSize(11)).TextColor(fg)
							})
							if item.Author != "" || item.RelativeTime != "" {
								ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
									if item.Author != "" {
										ui.Text(c, item.Author).Grow(1).MinWidth(0).MaxWidth(160).SingleLine().Ellipsis("…").FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
									}
									if item.RelativeTime != "" {
										ui.Text(c, item.RelativeTime).Shrink(0).MaxWidth(96).SingleLine().Ellipsis("…").FontSize(fonttheme.InterfaceSize(10)).TextColor(muted)
									}
								})
							}
						})
					})
					if row.Clicked() {
						w.CancelComparison()
						w.BaseRef = ""
						w.StashRef = ""
						w.CommitRef = item.Hash
						w.CommitShortHash = item.ShortHash
						if m.PathFilter != nil {
							*m.PathFilter = ""
						}
						refreshWithForce(m, true)
					}
				}
				if matches == 0 {
					ui.Text(c, word("没有匹配的提交", "No matching commits")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
				}
				if w.HistoryHasMore {
					loadingMore := w.historyRequest != nil
					label := word("加载更多", "Load more")
					if loadingMore {
						label = word("正在加载…", "Loading…")
					}
					if coss.Button(c, label, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Disabled: loadingMore, Key: "commit-history-load-more"}).Clicked() {
						w.requestCommitHistory(true, true)
					}
				}
			})
		})
	})
}

func commitHistoryTooltip(item git.CommitEntry) string {
	hash := strings.TrimSpace(item.Hash)
	if hash == "" {
		hash = strings.TrimSpace(item.ShortHash)
	}
	firstLine := strings.TrimSpace(strings.TrimSpace(hash + " " + strings.TrimSpace(item.Subject)))
	metaParts := make([]string, 0, 2)
	if author := strings.TrimSpace(item.Author); author != "" {
		metaParts = append(metaParts, author)
	}
	if rel := strings.TrimSpace(item.RelativeTime); rel != "" {
		metaParts = append(metaParts, rel)
	}
	secondLine := strings.Join(metaParts, " · ")
	if firstLine == "" {
		return secondLine
	}
	if secondLine == "" {
		return firstLine
	}
	return firstLine + "\n" + secondLine
}
