package composer

import (
	"math"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

func contrastRatio(a, b ui.Color) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + .05) / (lb + .05)
}

func relativeLuminance(c ui.Color) float64 {
	channel := func(v uint8) float64 {
		s := float64(v) / 255
		if s <= .04045 {
			return s / 12.92
		}
		return math.Pow((s+.055)/1.055, 2.4)
	}
	return .2126*channel(c.R) + .7152*channel(c.G) + .0722*channel(c.B)
}

func paintDraftTextInput(c *ui.Context, m Model, fg, placeholderInk ui.Color, selectUTF16Start, selectUTF16End int) ui.Element {
	client := m.TextInput
	t := design.For(c)
	services := c.Services()
	client.readClipboard, client.writeClipboard = services.ReadClipboard, services.WriteClipboard
	client.syncFont(theme.FontForSkin(theme.RenderPreferences(), theme.ResolvedSkin(m.ThemeID, m.SystemDark), theme.SkinComposerFont))
	client.configureTyping(m, c.Preferences().ReduceMotion)
	_, _, textInk := client.typing.colors(fg, t.Primary)
	if selectUTF16Start >= 0 {
		client.SetSelectionUTF16(selectUTF16Start, selectUTF16End)
	}
	placeholder := composerPlaceholder(m)
	client.accessPlaceholder = placeholder
	left, right, top := draftInsets(m.Hero)
	client.setInsets(left, right, top)
	minH := float32(36)
	if m.Hero {
		// `.hero .input` is 52 DIP tall in the reference; the card's own
		// 20 DIP padding frames it.
		minH = 52
	}
	inputDisabled := m.Inert || m.Disabled || composerParentOffline(m)
	box := ui.Box(c.Key("composer-draft-input")).FillWidth().Role(ui.RoleTextField).Label(composerText("输入草稿", "Composer draft")).Disabled(inputDisabled).
		// The original composer textarea draws no ring of its own; the card
		// carries any focus treatment.
		FocusRing(false)
	client.syncStop(m, box.Focused())
	// Previous-frame width is available before sizing. On a first mount/resize,
	// the draw pass updates wrapping once and requests the matching height frame.
	if width := box.Bounds().W; width > 0 {
		client.setWrapWidth(max(0, width-left-right))
	}
	height := min(draftInputMaxHeight, max(minH, client.visualHeight()+top))
	height = resizeInputHeight(c, m, height)
	client.setViewport(height)
	box.Height(height).Clip()
	if m.Inert {
		box.PassThrough()
	} else {
		box.HandleTextInput(client.textInputHandle()).HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape && !c.EscapeSequenceAvailable() {
				client.stop.reset()
				return false
			}
			if ev.Kind == ui.InputScroll {
				return client.scrollBy(ev.DY)
			}
			return draftInputEvent(client, m, ev)
		})
	}
	selectionFill := t.Primary.Alpha(0.3)
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		width := max(0, r.W-left-right)
		if width != client.wrapWidth {
			client.setWrapWidth(width)
			c.Services().Invalidate()
		}
		if m.Inert {
			return
		}
		p.Clip(r, 0, func() {
			for _, b := range client.visualSelectionRects(client.selection.Range) {
				b.X += r.X + left
				b.Y += r.Y + top - client.scrollY
				p.Fill(b, selectionFill, 0)
			}
		})
	}).DrawOver(func(p *ui.Painter, r ui.Rect) {
		if client.text() != "" {
			p.Clip(r, 0, func() { client.paintProjectedText(p, r, textInk) })
		}
		if !inputDisabled {
			client.paintTyping(p, r, fg, t.Primary, box.Focused())
		}
	})
	box.Children(func() {
		text := client.text()
		if text == "" {
			ui.Box(c).Label(composerText("输入占位提示", "Composer placeholder")).Absolute().Left(left).Right(right).
				Top(top).Children(func() {
				if paintNextPrompt(c, m, placeholderInk) {
					return
				}
				display := ui.Text(c, placeholder).FillWidth().Font(client.font.Family).FontSize(client.font.Size).
					FixedLineHeight(client.lineHeight()).TextColor(placeholderInk).PassThrough()
				if m.Hero {
					display.MaxLines(2)
				} else {
					display.SingleLine()
				}
			})
			return
		}
		paintInlineDraftChips(c, client, m, fg, t.MutedForeground, t.Primary)
	})

	return box
}

func draftInputEvent(client *DraftClient, m Model, ev ui.InputEvent) bool {
	if m.Inert {
		return false
	}
	if m.State != nil {
		m.State.syncPromptHistory(m.Snapshot.Messages)
	}
	switch ev.Kind {
	case ui.InputKeyUp:
		client.noteIMEKeyUp(ev.Key, ev.Code)
	case ui.InputBlur:
		client.clearIMEKeyLatch()
	case ui.InputPointerDown:
		if client.marked == nil {
			client.clearIMEKeyLatch()
		}
	case ui.InputKeyDown:
		if ev.Key == ui.KeyUnknown && ev.ShortcutBlocked {
			client.noteIMEProcessKey(ev.Code)
			return false
		}
		if client.marked == nil && ev.Key != ui.KeyUnknown {
			sameProcessKey := client.imeProcessActive && ev.Code != "" && ev.Code == client.imeProcessKey
			if ev.Key != ui.KeyEnter && !sameProcessKey {
				client.imeClosingEnter = false
			}
			if ev.Key != ui.KeyEscape && !sameProcessKey {
				client.imeClosingEscape = false
			}
			if ev.Key != ui.KeyEnter && ev.Key != ui.KeyEscape && !sameProcessKey {
				client.imeProcessActive = false
				client.imeProcessKey = ""
			}
		}
	}
	// Key-up separates independent presses without discarding the first. All
	// other intervening input, repeated/modifier Esc and local UI ownership reset.
	if ev.Kind != ui.InputKeyUp && (ev.Kind != ui.InputKeyDown || ev.Key != ui.KeyEscape || ev.Mods != 0 || ev.Repeat) {
		client.stop.reset()
	}
	if m.Disabled || composerParentOffline(m) {
		if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape {
			target, eligible := composerStopTarget(m)
			if !eligible || client.composing() || ev.Mods != 0 || ev.Repeat {
				client.stop.reset()
				client.consumeClosingEscape()
				return false
			}
			if client.stop.press(target, time.Now(), time.Duration(m.Snapshot.StopSequenceMS)*time.Millisecond) {
				m.OnStop()
			}
			return true
		}
		return false
	}

	switch ev.Kind {
	case ui.InputPointerDown, ui.InputPointerMove, ui.InputPointerUp, ui.InputBlur:
		if ev.Kind != ui.InputBlur && nextPromptVisible(m) {
			return false
		}
		return client.pointerEvent(m, ev)
	case ui.InputKeyDown:
		if !client.composing() && ev.Mods == ui.Cmd && ev.Key == ui.KeyA {
			client.selection = ui.TextInputSelection{Range: ui.TextInputRange{End: ui.UTF16Len(client.text())}}
			return true
		}
		if !client.composing() && (ev.Mods == ui.Cmd || ev.Mods == ui.Cmd|ui.Shift) {
			switch ev.Key {
			case ui.KeyZ:
				if ev.Mods&ui.Shift != 0 {
					if client.Redo() {
						if m.State != nil {
							m.State.exitPromptHistory()
						}
						return true
					}
					return false
				}
				if client.Undo() {
					if m.State != nil {
						m.State.exitPromptHistory()
					}
					return true
				}
				return false
			case ui.KeyY:
				if ev.Mods == ui.Cmd {
					if client.Redo() {
						if m.State != nil {
							m.State.exitPromptHistory()
						}
						return true
					}
					return false
				}
			}
		}
		if claimLeadingSpace(client, m, ev) {
			return true
		}
		if handleSuggestKey(client, m, ev) {
			client.stop.reset()
			return true
		}
		if handlePromptHistoryKey(client, m, ev) {
			return true
		}
		if client.navigate(ev) {
			return true
		}
		switch ev.Key {
		case ui.KeyTab:
			if ev.Mods == 0 && !client.composing() {
				return acceptNextPrompt(m)
			}
			return false
		case ui.KeyEscape:
			target, eligible := composerStopTarget(m)
			if !eligible || client.composing() || ev.Mods != 0 || ev.Repeat {
				client.stop.reset()
			}
			if m.State != nil && m.State.PermissionCommand.Visible(m.Snapshot.SelectedID) && !client.composing() {
				m.State.PermissionCommand.Open = false
				return true
			}
			if m.State != nil && m.State.ModelCommand.Visible(m.Snapshot.SelectedID) && !client.composing() {
				m.State.ModelCommand.Open = false
				return true
			}
			if cancelVoiceOnEscape(client, m, ev) {
				return true
			}
			if m.Editing && !client.composing() && m.OnCancelEdit != nil {
				m.OnCancelEdit()
				return true
			}
			if eligible && !client.composing() && ev.Mods == 0 && !ev.Repeat {
				if client.stop.press(target, time.Now(), time.Duration(m.Snapshot.StopSequenceMS)*time.Millisecond) {
					m.OnStop()
				}
				return true
			}
			client.consumeClosingEscape()
			return false
		case ui.KeyBackspace, ui.KeyDelete:
			if client.composing() {
				return false
			}
			r := client.Selection().Range
			if r.Start == r.End && client.layout != nil {
				next := client.previousBoundary(r.Start)
				if ev.Key == ui.KeyDelete {
					next = client.nextBoundary(r.End)
				}
				r = ui.TextInputRange{Start: min(next, r.Start), End: max(next, r.End)}
			}
			client.ReplaceText(&r, "")
			return true
		case ui.KeyEnter:
			if client.consumeClosingEnter() || client.composing() || ev.Repeat {
				return false
			}
			// Only plain Enter and exactly Mod+Enter (Cmd on macOS, Ctrl on
			// Windows/Linux) submit. Other chords remain with application
			// shortcuts, never send a draft.
			if ev.Mods != 0 && ev.Mods != ui.Shift && ev.Mods != ui.Cmd {
				return false
			}
			if ev.Mods == ui.Shift {
				client.ReplaceText(nil, "\n")
				return true
			}
			if ev.Repeat || m.Draft == nil || m.State != nil && (m.State.Sending || m.State.Preparing > 0) {
				return true
			}
			if handleModelCommand(m) || refuseCommandAttachments(m, *m.Draft) {
				return true
			}
			if m.OnSubmitGesture != nil {
				m.OnSubmitGesture(ev.Mods == ui.Cmd)
				return true
			}
			if m.OnSubmit != nil {
				m.OnSubmit()
				return true
			}
			text := *m.Draft
			if handleSlashSend(m, text) {
				if m.State == nil || m.State.Error == "" {
					if m.State != nil {
						m.State.RecordPromptHistory(text)
					}
					*m.Draft = ""
					client.ClearHistory()
				}
				return true
			}
			if m.OnSend != nil {
				if m.State != nil {
					m.State.RecordPromptHistory(text)
				}
				*m.Draft = ""
				client.ClearHistory()
				m.OnSend(text)
			}
			return true
		}
	case ui.InputCommand:
		if client.composing() {
			return false
		}
		switch ev.Text {
		case "undo", "redo":
			if ev.Text == "redo" {
				if client.Redo() {
					if m.State != nil {
						m.State.exitPromptHistory()
					}
					return true
				}
				return false
			}
			if client.Undo() {
				if m.State != nil {
					m.State.exitPromptHistory()
				}
				return true
			}
			return false
		case "selectAll":
			client.selection = ui.TextInputSelection{Range: ui.TextInputRange{End: ui.UTF16Len(client.text())}}
		case "copy", "cut":
			s, _ := client.TextForRange(client.selection.Range)
			if client.writeClipboard != nil {
				client.writeClipboard(s)
			} else {
				mygo.Clipboard.WriteText(s)
			}
			if ev.Text == "cut" {
				client.ReplaceText(nil, "")
			}
		case "paste":
			if pasteNativeFiles(m, mygo.Clipboard.ReadFiles) {
				return true
			}
			if m.OnPasteImage != nil {
				m.OnPasteImage(false)
			}
			readText := client.readClipboard
			if readText == nil {
				readText = mygo.Clipboard.ReadText
			}
			if text := readText(); text != "" {
				r := client.target(nil)
				client.ReplaceText(&r, text)
			}
		case "delete":
			client.ReplaceText(nil, "")
		default:
			return false
		}
		return true
	}
	return false
}
