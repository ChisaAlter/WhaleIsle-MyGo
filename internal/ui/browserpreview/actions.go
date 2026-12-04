package browserpreview

import (
	"context"
	"errors"

	"github.com/egoist/mygo"
	desktop "whaleisle/internal/desktop/webview"
)

// ActionTarget is captured on the UI thread at the user's gesture. Valid and
// Append are called only on that thread, never from a capture goroutine.
type ActionTarget struct {
	Valid            func() bool
	Append           func(string) bool
	AppendAnnotation func(text, screenshotPath string) bool
}

type previewOperation struct {
	pageCurrent    func() bool
	tab            *Tab
	host           *desktop.Host
	target         ActionTarget
	ctx            context.Context
	cancel         context.CancelFunc
	kind           string
	annotation     string
	attachmentPath string
	ready          bool
}

// SetActionTarget wires the owning session's draft without giving web pages
// access to it. Each operation captures a fresh target before any async work.
func (b *Controller) SetActionTarget(target func() ActionTarget) {
	b.actionTarget = target
}

// BeginFrame/EndFrame bracket the owner's actual paint. A docked page must not
// be hidden and re-shown every frame; missing/occluded/narrow panes are hidden.
func (b *Controller) BeginFrame() {
	if !b.developerToolsEnabled() {
		b.cancelInteractivePreviews()
	}
	b.rendered = false
	b.frameContext = nil
	if b.mini != nil {
		b.mini.rendered = false
	}
	b.PruneActions()
}
func (b *Controller) EndFrame() {
	if b.frameContext != nil && b.frameContext.HasForegroundModal() {
		for _, tab := range b.Tabs {
			if tab.Host != nil {
				tab.Host.SetVisible(false)
			}
		}
	}
	if p := b.mini; p != nil && p.rendered && p.context.HasForegroundModal() {
		p.host.SetVisible(false)
	}
	if !b.rendered {
		if b.mini != nil && b.mini.rendered {
			for _, t := range b.Tabs {
				if t.Host != nil && t.Host != b.mini.host {
					t.Host.SetVisible(false)
				}
			}
		} else {
			b.Hide()
		}
	}
}

// CancelAction is also called by Hide, navigation, tab changes and Close.
func (b *Controller) CancelAction() {
	b.cancelBrowserRecording(browserChromeLabel("录制已取消，未导出", "Recording cancelled; nothing exported"))
	b.cancelBrowserTools()
	if op := b.operation; op != nil {
		b.operation = nil
		op.cancel()
		desktop.RemoveBrowserArtifact(op.attachmentPath)
		op.tab.ActionMessage = ""
	}
}

// PruneActions is called each owning-window frame, including session/Host
// changes when this browser's chrome is not being painted.
func (b *Controller) PruneActions() {
	if b.mini != nil && !b.miniPlayerCurrent() {
		b.CloseMiniPlayer()
	}
	b.prunePictureInPicture()
	b.pruneBrowserRecording()
	b.pruneBrowserTools()
	if op := b.operation; op != nil && !b.actionCurrent(op) {
		b.CancelAction()
	}
}

func (b *Controller) actionCurrent(op *previewOperation) bool {
	return op != nil && b.operation == op && b.current() == op.tab &&
		op.tab.Host == op.host && op.host.Alive() && op.ctx.Err() == nil &&
		op.target.Valid != nil && op.target.Valid() && (op.pageCurrent == nil || op.pageCurrent())
}

func (b *Controller) startAction(t *Tab, kind string) {
	if b.operation != nil || b.parent == nil || t == nil || t.Host == nil {
		return
	}
	target := ActionTarget{}
	if b.actionTarget != nil {
		target = b.actionTarget()
	}
	if target.Valid == nil || !target.Valid() {
		t.Error = browserChromeLabel("当前窗口或会话已变化，请重试", "The window or session changed; try again")
		return
	}
	if kind == "pick" && target.Append == nil {
		t.Error = browserChromeLabel("请先选择会话，再把网页元素加入该会话草稿", "Select a session before adding webpage elements to its draft")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	op := &previewOperation{tab: t, host: t.Host, target: target, ctx: ctx, cancel: cancel, kind: kind}
	b.operation = op
	t.Error = ""
	t.ActionMessage = browserChromeLabel("正在截取当前网页可见区域…", "Capturing the visible webpage…")
	if kind == "pick" {
		t.ActionMessage = browserChromeLabel("点击网页元素加入当前会话草稿；Esc 或「取消」退出", "Click a webpage element to add it to the current draft; press Esc or Cancel to exit")
	}
	b.update()
	finish := func(annotation, path string, err error) {
		b.parent.Update(func() {
			if !b.actionCurrent(op) {
				desktop.RemoveBrowserArtifact(path)
				// Do not clear an operation started after this result.
				if b.operation == op {
					b.CancelAction()
				}
				return
			}
			b.operation = nil
			op.cancel()
			t.ActionMessage = ""
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				t.fail("", err)
				return
			}
			if kind == "pick" {
				if !target.Append(annotation) {
					t.Error = browserChromeLabel("草稿已发送、进入编辑或所属会话变化；本次选取未写入", "The draft was sent, entered edit mode or changed session; the selection was not added")
					return
				}
				t.ActionMessage = browserChromeLabel("网页元素已加入发起会话草稿，请返回工作区检查后发送", "Webpage element added to the initiating session’s draft; review it in the workspace before sending")
				return
			}
			if path != "" {
				t.ArtifactPath = path
				t.ActionMessage = browserChromeLabel("截图已保存：", "Screenshot saved: ") + path
				mygo.Shell.ShowItemInFolder(path)
			}
		})
	}
	if kind == "pick" {
		op.host.StartPickElement(ctx, func(picked desktop.PickedElement, err error) {
			annotation := ""
			if err == nil {
				annotation = picked.Markdown()
			}
			finish(annotation, "", err)
		})
		return
	}
	op.host.StartCaptureScreenshot(ctx, func(path string, err error) {
		finish("", path, err)
	})
}
