package chat

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/imgcache"
	"whaleisle/internal/desktop/media"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

var attachmentFetcher struct {
	mu sync.Mutex
	fn func(ctx context.Context, attachmentID string) (string, error)
}

// SetAttachmentFetcher installs session/attachment resolver for attachment: refs.
func SetAttachmentFetcher(fn func(ctx context.Context, attachmentID string) (string, error)) {
	attachmentFetcher.mu.Lock()
	attachmentFetcher.fn = fn
	attachmentLoads.Reset()
	attachmentFetcher.mu.Unlock()
}

// chatImageCache keeps the decoded bitmaps of recently drawn local images
// bounded by count and decoded size, with off-UI singleflight decoding owned
// by internal/desktop/media.
const (
	chatImageCacheEntries      = media.DefaultChatImageCacheEntries
	localImagePathCacheEntries = media.DefaultLocalImagePathCacheEntries
)

type attachmentLoad = media.AttachmentLoad

var (
	chatImageCache      = media.NewChatBitmapCache(chatImageCacheEntries, media.DefaultChatImageCacheBytes)
	localImagePathCache = media.NewLocalImagePathCache(localImagePathCacheEntries)
	attachmentLoads     = media.NewAttachmentLoadCache()
)

var remoteImageCache struct {
	mu sync.Mutex
	c  *imgcache.Cache
}

// SetRemoteImageCache installs the shared http(s) image cache (userData/cache/images).
func SetRemoteImageCache(c *imgcache.Cache) {
	remoteImageCache.mu.Lock()
	remoteImageCache.c = c
	remoteImageCache.mu.Unlock()
}

func remoteCache() *imgcache.Cache {
	remoteImageCache.mu.Lock()
	defer remoteImageCache.mu.Unlock()
	return remoteImageCache.c
}

// DisplayImagePath returns a local raster path for ui.Image, or "" when unavailable.
func DisplayImagePath(ref string) string {
	ref = strings.TrimSpace(ref)
	if id, ok := strings.CutPrefix(ref, "attachment:"); ok && id != "" {
		if local := attachmentImageRead().Cached(id); local != "" {
			return local
		}
		return ""
	}
	if local := localImagePath(ref); local != "" {
		return local
	}
	if imgcache.IsHTTPURL(ref) {
		cache := remoteCache()
		if cache == nil {
			return ""
		}
		st, local, _ := cache.State(ref)
		if st == imgcache.StatusReady && local != "" {
			return local
		}
	}
	return ""
}

// cachedDisplayImagePath resolves ref for UI rendering without blocking on os.Stat.
func cachedDisplayImagePath(ref string, invalidate func()) (string, bool) {
	ref = strings.TrimSpace(ref)
	if id, ok := strings.CutPrefix(ref, "attachment:"); ok && id != "" {
		return attachmentImageRead().Cached(id), false
	}
	if imgcache.IsHTTPURL(ref) {
		cache := remoteCache()
		if cache == nil {
			return "", false
		}
		st, local, _ := cache.State(ref)
		if st == imgcache.StatusReady && local != "" {
			return local, false
		}
		return "", st == imgcache.StatusFetching
	}
	return cachedLocalImagePath(ref, invalidate)
}

func paintImageLoading(c *ui.Context, muted ui.Color) {
	t := design.For(c)
	frame := ui.Column(c).Width(240).Height(160).Radius(design.RadiusXL2).Background(t.Muted).Center()
	frame.Children(func() {
		ui.Text(c, i18n.T(i18n.KeyChatImageLoading)).FontSize(12).TextColor(t.MutedForeground)
	})
}

// ImageInlineView paints a local raster when path is a readable file.
// http(s) URLs use imgcache when configured; otherwise (and for data:) a muted label.
// When onOpen is set and a bitmap is shown, clicking opens the lightbox path.
func ImageInlineView(c *ui.Context, path string, fg, muted ui.Color, onOpen func(displayPath string)) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	if id, ok := strings.CutPrefix(path, "attachment:"); ok && id != "" {
		paintAttachmentImage(c, id, fg, muted, onOpen)
		return
	}
	if imgcache.IsHTTPURL(path) {
		paintRemoteImage(c, path, fg, muted, onOpen)
		return
	}
	if _, _, ok := parseLocalImageCandidate(path); ok {
		local, pending := cachedLocalImagePath(path, c.Services().Invalidate)
		if pending {
			paintImageLoading(c, muted)
			return
		}
		if local != "" {
			paintInlineImage(c, local, muted, onOpen)
			return
		}
	}
	if looksLikeImagePath(path) {
		// A missing or unreadable local file is a broken attachment, not raw
		// placeholder text: paint the Original danger card instead.
		paintImageFailure(c, i18n.T(i18n.KeyChatImageMissing)+": "+filepath.Base(path), nil)
		return
	}
	ui.Text(c, "[image] "+path).FontSize(12).TextColor(fg)
}

// looksLikeImagePath reports whether a ref names an image file by extension.
func looksLikeImagePath(path string) bool {
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(strings.TrimSpace(path)), ".")) {
	case "png", "jpg", "jpeg", "gif", "webp", "bmp", "avif", "heic", "tif", "tiff":
		return true
	}
	return false
}

func paintAttachmentImage(c *ui.Context, id string, fg, muted ui.Color, onOpen func(string)) {
	read := attachmentImageRead()
	svc := c.Services()
	if local := attachmentImageRead().Cached(id); local != "" {
		bmp, pending := cachedChatBitmap(local, svc.Invalidate)
		if bmp != nil {
			paintInlineImageBitmap(c, local, bmp, muted, onOpen)
			return
		}
		if pending {
			paintImageLoading(c, muted)
			return
		}
	}
	fn := read.Fetch
	if fn == nil {
		ui.Text(c, i18n.Pick("[图片] 附件：", "[image] attachment:")+id).FontSize(12).TextColor(fg)
		return
	}
	key := read.Identity(id)
	state := attachmentLoads.Ensure(key, func(ctx context.Context, _ string) (string, error) {
		path, err := fn(ctx, id)
		if err == nil && loadFetchedChatBitmap(path) == nil {
			return "", fmt.Errorf("invalid or unreadable image")
		}
		return path, err
	}, svc.Invalidate)
	if state.Err != nil {
		paintImageFailure(c, errcopy.Under(i18n.T(i18n.KeyChatImageFailed), state.Err), func() {
			read.Forget(id)
			attachmentLoads.Retry(key)
			svc.Invalidate()
		})
		return
	}
	if state.Path != "" {
		bmp, pending := cachedChatBitmap(state.Path, svc.Invalidate)
		if pending {
			paintImageLoading(c, muted)
			return
		}
		if bmp == nil {
			paintImageFailure(c, i18n.T(i18n.KeyChatImageInvalid), nil)
			return
		}
		paintInlineImageBitmap(c, state.Path, bmp, muted, onOpen)
		return
	}
	paintImageLoading(c, muted)
}

func paintRemoteImage(c *ui.Context, rawURL string, fg, muted ui.Color, onOpen func(string)) {
	cache := remoteCache()
	if cache == nil {
		ui.Text(c, "[image] "+rawURL).FontSize(12).TextColor(fg)
		return
	}
	st, local, _ := cache.State(rawURL)
	switch st {
	case imgcache.StatusReady:
		if local != "" {
			paintInlineImage(c, local, muted, func(p string) {
				if onOpen != nil {
					onOpen(p)
				}
			})
			return
		}
	case imgcache.StatusFetching:
		paintImageLoading(c, muted)
		return
	case imgcache.StatusError:
		paintImageFailure(c, i18n.T(i18n.KeyChatImageFailed)+": "+rawURL, nil)
		return
	}
	svc := c.Services()
	cache.Ensure(rawURL, func() { svc.Invalidate() })
	paintImageLoading(c, muted)
}

func paintInlineImage(c *ui.Context, local string, muted ui.Color, onOpen func(string)) {
	bmp, pending := cachedChatBitmap(local, c.Services().Invalidate)
	if pending {
		paintImageLoading(c, muted)
		return
	}
	if bmp == nil {
		ui.Text(c, "[image] "+local).FontSize(12).TextColor(muted)
		return
	}
	paintInlineImageBitmap(c, local, bmp, muted, onOpen)
}

func paintInlineImageBitmap(c *ui.Context, local string, bmp *ui.Bitmap, muted ui.Color, onOpen func(string)) {
	t := design.For(c)
	w, h := inlineImageBounds(bmp)
	ratio := w / h
	card := ui.Column(c).Width(w).MaxWidthPercent(100).AspectRatio(ratio).Radius(design.RadiusXL2).
		Border(0.5, t.Border).Clip()
	card.Children(func() {
		ui.Image(c, bmp).Fill().Fit(ui.Cover)
	})
	if card.Hovered() {
		card.DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(r, t.MutedForeground.Alpha(0.06), design.RadiusXL2)
		})
	}
	if onOpen != nil {
		card.Label(i18n.Pick("消息图片", "Message image")).Focusable().Role(ui.RoleButton).Cursor(ui.CursorPointer)
		if card.Clicked() {
			onOpen(local)
		}
	}
}

// inlineImageBounds implements the Original MessageImage sizing: the longer
// side caps at 240 DIP, the natural aspect ratio stays inside 0.25–4, and the
// short side follows from it.
func inlineImageBounds(bmp *ui.Bitmap) (w, h float32) {
	const (
		longEdge = float32(240)
		minRatio = float32(0.25)
		maxRatio = float32(4)
	)
	width, height := bmp.Size()
	if width <= 0 || height <= 0 {
		return longEdge, longEdge * .75
	}
	ratio := float32(width) / float32(height)
	if ratio < minRatio {
		ratio = minRatio
	}
	if ratio > maxRatio {
		ratio = maxRatio
	}
	if ratio >= 1 {
		return longEdge, longEdge / ratio
	}
	return longEdge * ratio, longEdge
}

// paintImageTile is the 64 DIP multi-image thumbnail the Original uses when a
// message carries more than one picture.
func paintImageTile(c *ui.Context, path string, muted ui.Color, onOpen func(string)) {
	const size = float32(64)
	svc := c.Services()
	local, pathPending := cachedDisplayImagePath(path, svc.Invalidate)
	read := attachmentImageRead()
	id, isAttachment := strings.CutPrefix(path, "attachment:")
	state := attachmentLoad{}
	if local == "" && !pathPending && isAttachment && read.Fetch != nil {
		state = attachmentLoads.Ensure(read.Identity(id), func(ctx context.Context, _ string) (string, error) {
			local, err := read.Fetch(ctx, id)
			if err == nil && loadFetchedChatBitmap(local) == nil {
				return "", fmt.Errorf("invalid or unreadable image")
			}
			return local, err
		}, svc.Invalidate)
		local = state.Path
	}
	if local == "" && imgcache.IsHTTPURL(path) {
		if cache := remoteCache(); cache != nil {
			cache.Ensure(path, svc.Invalidate)
		}
	}
	bmp := (*ui.Bitmap)(nil)
	if local != "" {
		bmp, _ = cachedChatBitmap(local, svc.Invalidate)
	}
	t := design.For(c)
	tile := ui.Column(c).Width(size).Height(size).Radius(design.RadiusLG).Border(0.5, t.Border).Clip()
	tile.Children(func() {
		switch {
		case state.Err != nil:
			ui.Box(c).Fill().Background(t.Destructive.Alpha(.10)).Center().Children(func() { ui.Text(c, i18n.T(i18n.KeyToolImageFailed)).FontSize(11).TextColor(t.DestructiveForeground) })
		case bmp != nil:
			ui.Image(c, bmp).Fill().Fit(ui.Cover)
		case path != "":
			ui.Box(c).Fill().Background(t.Muted).Center().Children(func() {
				ui.Icon(c, attachmentIconImage).Width(18).Height(18).TextColor(t.MutedForeground)
			})
		}
	})
	if state.Err != nil {
		tile.Label(i18n.T(i18n.KeyChatImageRetry)).Tooltip(errcopy.Sentence(state.Err)).Focusable().Role(ui.RoleButton).Cursor(ui.CursorPointer)
		if tile.Clicked() {
			read.Forget(id)
			attachmentLoads.Retry(read.Identity(id))
			c.Invalidate()
		}
	} else if onOpen != nil {
		tile.Label(i18n.Pick("消息图片", "Message image")).Focusable().Role(ui.RoleButton).Cursor(ui.CursorPointer)
		if tile.Clicked() && local != "" && bmp != nil {
			onOpen(local)
		}
	}
}

// paintImageFailure is the danger card the Original shows instead of a broken
// picture: a tinted panel, the reason and an explicit retry.
func paintImageFailure(c *ui.Context, message string, retry func()) {
	t := design.For(c)
	ui.Column(c).Width(240).MaxWidthPercent(100).MinWidth(0).Radius(design.RadiusXL2).Padding(design.Sp(2.5), design.Sp(3), design.Sp(2.5), design.Sp(3)).Gap(design.Sp(1.5)).
		Background(t.Destructive.Alpha(.10)).Border(0.5, t.Destructive.Alpha(.45)).Children(func() {
		ui.Text(c, message).FontSize(12).TextColor(t.DestructiveForeground)
		if retry != nil {
			if coss.Button(c, i18n.T(i18n.KeyChatImageRetry), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS}).Clicked() {
				retry()
			}
		}
	})
}

// ImageLightboxOverlay paints a full-window image viewer when displayPath is set.
func ImageLightboxOverlay(c *ui.Context, displayPath, themeID string, systemDark bool, onClose func()) {
	displayPath = strings.TrimSpace(displayPath)
	if displayPath == "" || onClose == nil {
		return
	}
	bmp, pending := cachedChatBitmap(displayPath, c.Services().Invalidate)
	t := design.For(c)
	width, height := c.Size()
	border := t.Border
	titleBar := c.TitleBar()
	caption := titleBar.Height
	closeRight := max(float32(20), titleBar.Right+12)
	var pw, ph float32
	if bmp != nil {
		pw, ph = imageLightboxSize(bmp, width, height-caption)
	}
	open := true
	ui.DialogBase(c.Key("image-lightbox"), &open, func(backdrop, panel ui.Element) {
		progress := float32(1)
		if !c.Preferences().ReduceMotion {
			progress = backdrop.AnimateWith("coss.dialog.mask", 1, design.DurationPanel, design.EaseInOut)
		}
		mask := design.TW.Black.Alpha(0.45)
		if t.IsDark() {
			mask = design.TW.Black.Alpha(0.65)
		}
		backdrop.Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X, Y: r.Y + caption, W: r.W, H: max(0, r.H-caption)}, mask.Alpha(progress), 0)
		})
		backdrop.Padding(design.Sp(10)+caption, design.Sp(10), design.Sp(10), design.Sp(10))
		if bmp != nil {
			chatPopupSurface(c, panel.Label(i18n.T(i18n.KeyToolImagePreview)).Size(pw, ph).Padding(0).
				Background(t.Card).Opacity(progress), design.RadiusXL2).Children(func() {
				ui.Image(c, bmp).Fill().Fit(ui.Contain).Radius(design.RadiusXL2).Label(filepath.Base(displayPath))
			})
		} else {
			statusLabel := i18n.T(i18n.KeyChatImageFailed)
			if pending {
				statusLabel = i18n.T(i18n.KeyChatImageLoading)
			}
			chatPopupSurface(c, panel.Label(statusLabel).MinWidth(design.Sp(60)).MaxWidth(design.Sp(100)).
				Padding(design.Sp(6)).Gap(design.Sp(3)).AlignItems(ui.Center).Justify(ui.Center).
				Background(t.Card).Opacity(progress), design.RadiusXL2).Children(func() {
				if pending {
					coss.Spinner(c, coss.SpinnerOptions{Size: design.IconMD, Color: t.MutedForeground})
					ui.Text(c, i18n.T(i18n.KeyChatImageLoading)).FontSize(design.TextSM.Size).TextColor(t.MutedForeground)
				} else {
					ui.Text(c, i18n.T(i18n.KeyChatImageFailed)).FontSize(design.TextSM.Size).TextColor(t.DestructiveForeground)
					if coss.Button(c, i18n.T(i18n.KeyToolImageClosePreview), coss.ButtonOptions{
						Variant: coss.ButtonOutline,
						Size:    coss.ButtonSM,
						Key:     "image-lightbox-error-close",
					}).Clicked() {
						open = false
					}
				}
			})
		}
		// A sibling of the centered image stays anchored to the window, and the
		// modal scope keeps Tab on this sole control and restores the opener.
		backdrop.Children(func() {
			close := ui.ButtonBase(c.Key("close")).Absolute().Top(20+caption).Right(closeRight).Size(36, 36).Padding(0).
				Radius(design.RadiusFull).Border(.5, border).Background(t.Card).TextColor(t.Foreground).
				Label(i18n.T(i18n.KeyToolImageClosePreview)).Cursor(ui.CursorPointer).Center().FocusRing(false).Opacity(progress)
			if close.Clicked() {
				open = false
			}
			focused := close.FocusVisible()
			close.DrawOver(func(p *ui.Painter, r ui.Rect) {
				if focused {
					p.Stroke(ui.Rect{X: r.X - 5, Y: r.Y - 5, W: r.W + 10, H: r.H + 10}, t.Ring, 23, 2)
				}
			})
			close.Children(func() { ui.Icon(c, messageIconCloseOutline).Size(16, 16).PassThrough() })
		})
	})
	if !open {
		onClose()
	}
}

func imageLightboxSize(bitmap *ui.Bitmap, width, height float32) (float32, float32) {
	bw, bh := bitmap.Size()
	scale := min(float32(1), max(0, min(width-80, 1600))/float32(bw), max(0, height-80)/float32(bh))
	return float32(bw) * scale, float32(bh) * scale
}

func parseLocalImageCandidate(raw string) (candidate string, hasPercent bool, ok bool) {
	return media.ParseLocalImageCandidate(raw)
}

func cachedLocalImagePath(raw string, invalidate func()) (string, bool) {
	return localImagePathCache.Cached(raw, invalidate)
}

func localImagePath(raw string) string {
	return localImagePathCache.Resolve(raw)
}

func loadFetchedChatBitmap(path string) *ui.Bitmap {
	return chatImageCache.ReloadFetched(path)
}

func cachedChatBitmap(path string, invalidate func()) (*ui.Bitmap, bool) {
	return chatImageCache.Cached(path, invalidate)
}

func loadChatBitmap(path string) *ui.Bitmap {
	return chatImageCache.Load(path)
}
