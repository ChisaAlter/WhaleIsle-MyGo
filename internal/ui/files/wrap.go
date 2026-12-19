package files

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/theme"
)

type sourceViewState struct {
	scroll    ui.ScrollState
	viewport  float32
	caret     int
	caretText string
}

func previewPreferences(m Model) *PreviewPreferences {
	if m.Tabs == nil {
		return &PreviewPreferences{}
	}
	if m.Tabs.Preferences == nil {
		m.Tabs.Preferences = &PreviewPreferences{}
	}
	return m.Tabs.Preferences
}
func paintWrapToggle(c *ui.Context, m Model) {
	prefs := previewPreferences(m)
	caption := label("启用折行", "Wrap lines")
	if prefs.WordWrap {
		caption = label("关闭折行", "Unwrap lines")
	}
	if coss.Button(c, caption, coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Pressed: prefs.WordWrap}).Clicked() {
		prefs.WordWrap = !prefs.WordWrap
		if m.Tabs != nil && m.Tabs.floating != nil && m.Tabs.floating.win != nil {
			m.Tabs.floating.win.Invalidate()
		}
	}
}
func sourceView(m Model, key string) *sourceViewState {
	t := selectedTab(m)
	if t == nil {
		return &sourceViewState{}
	}
	if t.sourceViews == nil {
		t.sourceViews = map[string]*sourceViewState{}
	}
	v := t.sourceViews[key]
	if v == nil {
		v = &sourceViewState{caret: -1}
		t.sourceViews[key] = v
	}
	return v
}
func sourceMeasuredWidth(m Model, text string) float32 {
	font := theme.RenderPreferences().Code
	cacheKey := text + "\x00" + fmt.Sprint(font)
	t := selectedTab(m)
	if t != nil && t.sourceWidthValid && t.sourceWidthText == cacheKey {
		return t.sourceWidth
	}
	width, _ := ui.ShapeText(text, ui.Font{Family: theme.RenderPreferences().Code.Family, Size: theme.RenderPreferences().Code.Size}, 0).Size()
	if t != nil {
		t.sourceWidthText, t.sourceWidth, t.sourceWidthValid = cacheKey, width, true
	}
	return width
}

func sourceGutterWidth(text string) float32 {
	lines := strings.Count(text, "\n") + 1
	digits := 1
	for n := lines; n >= 10; n /= 10 {
		digits++
	}
	return max(float32(36), float32(digits+1)*8) + 10
}

// TextArea currently scrolls vertically only. Its unwrapped native text stays
// fully selectable inside a real horizontal scroll container of measured width.
// The editor keeps the same parent/key when wrap changes, retaining native edits.
func sourceTextArea(c *ui.Context, m Model, text *string, readOnly bool, key string, fg ui.Color) ui.Element {
	var tab *FileTab
	var buffer *ui.TextBuffer
	if !readOnly && text == m.EditDraft {
		tab = selectedTab(m)
		if tab != nil {
			buffer = tab.editableBuffer(text)
		}
	}
	view := sourceView(m, key)
	wrap := previewPreferences(m).WordWrap
	if wrap {
		view.scroll.X = 0
	}
	scroll := ui.ScrollHorizontal(c).Fill().MinWidth(0).MinHeight(0).TrackScroll(&view.scroll)
	viewport := scroll.Bounds().W
	if viewport <= 0 {
		viewport = max(240, paneWidthOf(m))
		c.Invalidate()
	}
	view.viewport = viewport
	gutterW := sourceGutterWidth(*text)
	width := viewport
	if !wrap {
		width = sourceAreaWidth(false, viewport, sourceMeasuredWidth(m, *text)+gutterW)
	}
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	activeLineBG := chrome.Color(colors.Accent).Alpha(0.08)
	var editor ui.Element
	scroll.Children(func() {
		if buffer != nil {
			editor = ui.TextAreaBuffer(c, buffer).CodeIndent(2)
		} else {
			ui.Box(c).Width(width).Shrink(0).FillHeight().MinHeight(0).Children(func() {
				editor = coss.Textarea(c, text, coss.TextareaOptions{
					ReadOnly: readOnly,
					Label:    label("文件内容", "File content"),
					Unstyled: true,
				})
			})
		}
		// FilePreview.module.css .code/.editor: the source paints straight on
		// the pane — no box, no border — at a 1.5 code leading (12/18).
		editor.Width(width).Shrink(0).FillHeight().MinHeight(0).Font(theme.RenderPreferences().Code.Family).FontSize(theme.RenderPreferences().Code.Size).TextColor(fg).Padding(0).Background(ui.Transparent).BorderWidth(0).Radius(0).LineHeight(1.5).ReadOnly(readOnly).Label(label("文件内容", "File content")).LineNumbers(true).ActiveLineColor(activeLineBG).GutterOffsetX(float32(view.scroll.X))
		if !wrap {
			editor.NoWrap()
		}
	})
	if tab != nil {
		// Changed processes queued keyboard input with the final control flags.
		editor.Changed()
		tab.syncDraftModel(text)
	}
	return editor
}
func revealSourceCaret(c *ui.Context, m Model, editor ui.Element, text, key string) {
	if !editor.Focused() || editor.Composing() || previewPreferences(m).WordWrap {
		return
	}
	view := sourceView(m, key)
	_, end := editor.TextSelection()
	if view.caret == end && view.caretText == text {
		return
	}
	view.caret, view.caretText = end, text
	runes := []rune(text)
	prefix := string(runes[:min(max(end, 0), len(runes))])
	if line := strings.LastIndexAny(prefix, "\r\n"); line >= 0 {
		prefix = prefix[line+1:]
	}
	x, _ := ui.ShapeText(prefix, ui.Font{Family: theme.RenderPreferences().Code.Family, Size: theme.RenderPreferences().Code.Size}, 0).Size()
	x += 8
	codeViewport := max(view.viewport-sourceGutterWidth(text), 48)
	next := view.scroll.X
	if x < next {
		next = x
	} else if x > next+codeViewport-24 {
		next = max(0, x-codeViewport+24)
	}
	if next != view.scroll.X {
		view.scroll.X = next
		c.Invalidate()
	}
}
