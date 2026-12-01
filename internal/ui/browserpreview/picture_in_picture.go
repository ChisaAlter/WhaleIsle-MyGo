package browserpreview

import (
	"context"
	"errors"
	"image"
	"time"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	desktop "whaleisle/internal/desktop/webview"
)

type browserPictureInPicture struct {
	tab            *Tab
	host           *desktop.Host
	epoch          uint64
	win            *mygo.Window
	ctx            context.Context
	cancel         context.CancelFunc
	bitmap         *ui.Bitmap
	source, status string
}

// Picture-in-picture is a view-only window fed from a pinned WebView, not screen
// recording, media encoding, a second browser navigation or a native JS bridge.
func (b *Controller) openPictureInPicture(t *Tab) {
	if t == nil || b.current() != t || t.Host == nil || !t.Host.Alive() || t.Document != nil || t.HTML != nil || t.Media != nil || b.parent == nil {
		return
	}
	if t.Host.State().Loading {
		return
	}
	b.stopPictureInPicture()
	ctx, cancel := context.WithCancel(context.Background())
	p := &browserPictureInPicture{tab: t, host: t.Host, epoch: t.Host.BrowserPageVersion(), ctx: ctx, cancel: cancel, source: t.Host.State().URL, status: browserChromeLabel("正在读取来源网页画面…", "Reading source webpage frames…")}
	b.pip = p
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: browserChromeLabel("Browser · 画中画", "Browser · Picture-in-picture"), Width: 480, Height: 320, MinWidth: 240, MinHeight: 180,
		Parent: b.parent, AlwaysOnTop: true, SkipTaskbar: true, DisableMaximize: true, DisableFullScreen: true,
		Page: mygo.PageOptions{DevTools: mygo.DevToolsDisabled},
		Content: ui.View(func(c *ui.Context) {
			fonttheme.ApplyInterface(c)
			ui.Column(c).Fill().MinHeight(0).Padding(design.Sp(2)).Gap(design.Sp(1.5)).Children(func() {
				ui.Row(c).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
					ui.Text(c, browserChromeLabel("网页画中画 · 最多 4 帧/秒 · 无音频", "Webpage picture-in-picture · Up to 4 frames/second · No audio")).FontSize(fonttheme.InterfaceSize(11)).Grow(1)
					if coss.Button(c, browserChromeLabel("关闭", "Close"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonSM}).Clicked() {
						b.stopPictureInPicture()
					}
				})
				ui.Text(c, truncate(p.source, 90)).FontSize(fonttheme.InterfaceSize(10)).Tooltip(p.source)
				if p.bitmap != nil {
					ui.Image(c, p.bitmap).Fill().Grow(1).MinHeight(0).Fit(ui.Contain)
				} else {
					ui.Text(c, p.status).FontSize(fonttheme.InterfaceSize(12))
				}
			})
		}),
	})
	p.win = w
	if w == nil || w.IsDestroyed() {
		b.stopPictureInPicture()
		t.Error = browserChromeLabel("画中画窗口创建失败", "Could not create picture-in-picture window")
		return
	}
	w.OnClosed(func() {
		p.cancel()
		p.bitmap = nil
		if b.pip == p {
			b.pip = nil
			b.update()
		}
	})
	w.ShowInactive()
	b.update()
	p.host.StartPictureInPicture(p.ctx, p.epoch, 250*time.Millisecond, func(img image.Image, err error, done func()) {
		var bitmap *ui.Bitmap
		if err == nil && img != nil {
			// Build the premultiplied bitmap on the background worker so the UI
			// thread only swaps the pointer at up to 4 Hz.
			bitmap = ui.NewBitmap(img)
		}
		p.win.Update(func() {
			defer done()
			if !b.pictureInPictureCurrent(p) {
				if b.pip == p {
					b.stopPictureInPicture()
				}
				return
			}
			if err != nil {
				p.bitmap = nil
				if errors.Is(err, desktop.ErrPictureInPictureFrameTooLarge) {
					err = errors.New(browserChromeLabel("画中画帧超过内存上限", "Picture-in-picture frame exceeds the memory limit"))
				}
				p.status = errcopy.Under(browserChromeLabel("画中画已停止", "Picture-in-picture stopped"), err)
				p.cancel()
				if errors.Is(err, context.Canceled) {
					b.stopPictureInPicture()
				}
				return
			}
			p.bitmap = bitmap
			p.status = ""
		})
	})
}
func (b *Controller) pictureInPictureCurrent(p *browserPictureInPicture) bool {
	if p == nil || b.pip != p || p.tab.Host != p.host || !p.host.Alive() || p.host.BrowserPageVersion() != p.epoch {
		return false
	}
	for _, tab := range b.Tabs {
		if tab == p.tab {
			return true
		}
	}
	return false
}
func (b *Controller) prunePictureInPicture() {
	if b.pip != nil && !b.pictureInPictureCurrent(b.pip) {
		b.stopPictureInPicture()
	}
}
func (b *Controller) stopPictureInPicture() {
	p := b.pip
	if p == nil {
		return
	}
	b.pip = nil
	p.cancel()
	p.bitmap = nil
	if p.win != nil && !p.win.IsDestroyed() {
		p.win.Destroy()
	}
	b.update()
}
