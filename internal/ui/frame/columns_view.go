package frame

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/projects"
)

var rightDrawerChevronLeftSVG = ui.MustParseSVG([]byte(`<svg width="12" height="12" viewBox="0 0 16 16" fill="none" xmlns="http://www.w3.org/2000/svg" stroke-width="1"><path d="M10 3.5L5.5 8L10 12.5" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round"/></svg>`))

type paneDrag struct {
	active      bool
	base, delta float32
}

// centerRightColumns keeps the center mounted while the right track concedes.
// Its divider uses a frozen rendered-width base for the whole pointer gesture:
// the solved center floor cannot feed a new base into the next pointer delta.
func centerRightColumns(c *ui.Context, m Model, center, right func(), header ...func()) {
	if len(header) > 0 && header[0] != nil {
		ui.Column(c).Key("workspace-shared-rows").Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			workspaceHeaderBand(c, header[0])
			centerRightBodyColumns(c, m, center, right, true)
			rightDrawerExpandButton(c, m)
		})
		return
	}
	centerRightBodyColumns(c, m, center, right, false)
}

func rightDrawerExpandButton(c *ui.Context, m Model) {
	details := float32(0)
	if m.FilePaneWidth != nil {
		details = *m.FilePaneWidth
	}
	if m.RightPaneOpen || details >= DetailsMin || m.OnToggleTools == nil {
		return
	}
	t := tk(c)
	label := paneLabel("展开右侧栏", "Expand right sidebar")
	btn := ui.ButtonBase(c.Key("right-drawer-expand")).
		Absolute().Right(0).Top(56).Width(20).Height(32).
		Radius(design.RadiusMD, 0, 0, design.RadiusMD).Padding(0).
		Background(t.Accent).Border(design.BorderWidth/2, t.Border).
		Center().Label(label).Tooltip(label)
	if !btn.Hovered() && !btn.FocusVisible() {
		btn.Opacity(0)
	}
	btn.Children(func() {
		ui.Icon(c, rightDrawerChevronLeftSVG).Size(12, 12).TextColor(t.MutedForeground)
	})
	if btn.Clicked() {
		m.OnToggleTools()
	}
}

// workspaceHeaderBand is AppFrame row 1 shared by the center's header and the
// right titlebar seat. Its auto height follows the center header, with the 48-DIP
// caption floor even for a sessionless or blank center. Conversation tabs,
// when present, take their own row rather than overlapping window controls.
func workspaceHeaderBand(c *ui.Context, header func()) {
	ui.Box(c).Key("workspace-shared-titlebar-row").Column().FillWidth().MinHeight(workspaceCaptionHeight).Shrink(0).Children(header)
}

func centerRightBodyColumns(c *ui.Context, m Model, center, right func(), hasSharedHeader bool) {
	viewport, _ := viewportDIP(c)
	details := float32(0)
	if m.FilePaneWidth != nil {
		details = *m.FilePaneWidth
	}
	observerOverlay := projectObserverNarrowOverlay(m, viewport)
	if observerOverlay != nil {
		details = 0
	}
	row := ui.Row(c).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).
		Padding(0, maxf(0, m.RightOverlayReserve), 0, 0)
	drag := ui.Local(row, "right-drag", func() paneDrag { return paneDrag{} })
	row.Children(func() {
		parentDragging := m.Sizes.dragging
		m.Sizes.dragging = parentDragging || drag.active
		defer func() { m.Sizes.dragging = parentDragging }()
		// The conversation column takes the room the other tracks leave instead of
		// an absolute resolved width: a Center that lags a frame (a resize, a
		// dragged sidebar, the drawer band) would otherwise push the column past
		// the window edge and clip the hero headline with it.
		conversation := ui.Box(c).Key("conversation-column").Grow(1).MinWidth(0).Clip()
		if frameSplitBackdropColumns(m) {
			conversation.Background(frameCanvasFill(tk(c)))
		}
		if !drag.active && !m.Sizes.dragging {
			conversation.Transition(shellTrackTransition)
		}
		conversation.Children(func() {
			if center != nil {
				center()
			}
			if observerOverlay != nil {
				ui.Box(c).Key("project-observer-narrow-overlay").Absolute().Right(0).Top(0).Bottom(0).
					Width(projects.WorkbenchDrawerDefaultWidth + 24).Label(paneLabel("项目上下文浮层", "Project context overlay")).Children(func() {
					local := m
					local.workspacePane = observerOverlay
					workspaceProjectRequirements(c, local)
				})
			}
			if !hasSharedHeader {
				rightDrawerExpandButton(c, m)
			}
		})
		open := details >= DetailsMin
		dividerWidth := SplitterWidth
		if !open {
			dividerWidth = 0
		}
		div := ui.Box(c).Key("right-divider").Width(dividerWidth).Shrink(0)
		if !drag.active && !m.Sizes.dragging {
			div.Transition(shellTrackTransition)
		}
		resource := ui.Box(c).Key("right-column").Width(details).Shrink(0).MinWidth(0).Clip()
		if !drag.active && !m.Sizes.dragging {
			resource.Transition(shellTrackTransition)
		}
		// Closed resources stop building immediately: no hidden keyboard owner
		// or native child survives under an animated canvas/exit ghost.
		if open {
			resource.Children(right)
		}
		if !open {
			drag.active = false
			return
		}
		maxDetails := maxf(DetailsMin, viewport*DetailsMaxRatio)
		div.Focusable().Role(ui.RoleSplitter).
			Label(archiveText("右侧面板分隔条", "Right pane divider")).Range(float64(DetailsMin), float64(maxDetails), float64(details)).Step(10)
		if div.Shortcut(0, ui.KeyLeft) {
			m.Sizes.Right = clampDetailsWidth(details+10, viewport)
		}
		if div.Shortcut(0, ui.KeyRight) {
			m.Sizes.Right = clampDetailsWidth(details-10, viewport)
		}
		grip := float32(6)
		handle := ui.Box(c).Absolute().Top(0).Bottom(0).Left(m.Sizes.Center - (grip-SplitterWidth)/2).
			Width(grip).Cursor(ui.CursorResizeEW)
		if !drag.active && !m.Sizes.dragging {
			handle.Transition(shellTrackTransition)
		}
		dx, _, held := handle.Dragged()
		if held {
			div.Focus()
			if !drag.active {
				drag.active = true
				drag.base = details
				drag.delta = 0
			}
			if dx != 0 {
				drag.delta += dx
				m.Sizes.Right = clampDetailsWidth(drag.base-drag.delta, viewport)
			}
		} else {
			drag.active = false
		}
		t := tk(c)
		splitBackdrop := frameSplitBackdropColumns(m)
		canvasFill := frameCanvasFill(t)
		div.Draw(func(p *ui.Painter, r ui.Rect) {
			if splitBackdrop && canvasFill.A > 0 {
				p.Fill(r, canvasFill, 0)
			}
			color := t.Border
			if held || handle.Hovered() {
				color = t.Primary
			}
			design.DrawHairline(p, r, true, color)
		})
		handle.Draw(func(p *ui.Painter, r ui.Rect) {
			if div.FocusVisible() {
				p.FocusRing(r, [4]float32{})
			}
		})
	})
}

// centerTerminalColumn keeps chat at one stable parent/identity whether the
// terminal is mounted or hidden. It never requests focus unless its divider
// itself is being dragged, so an existing input selection survives toggles.
func centerTerminalColumn(c *ui.Context, m Model, chat, terminal func()) {
	centerTerminalColumnPtr(c, &m, chat, terminal)
}

func centerTerminalColumnPtr(c *ui.Context, m *Model, chat, terminal func()) {
	col := ui.Column(c).Fill().MinWidth(0).MinHeight(0).AlignItems(ui.Stretch)
	_, viewportHeight := viewportDIP(c)
	previousViewportHeight := ui.Local(col, "terminal-viewport-height", func() float32 { return 0 })
	// Bounds belongs to the previous layout. The shell's resolved allocation
	// already reflects a resized viewport and its shared caption; an old small
	// Bounds.H must not keep conceding the saved split after the window grows.
	height := m.centerHeight
	if height <= 0 {
		height = col.Bounds().H
		if height <= 0 || *previousViewportHeight != viewportHeight {
			height = maxf(0, viewportHeight-col.Bounds().Y)
		}
	}
	// A consumed action can rebuild several passes before any layout commits.
	// Keep every pass on the resized allocation, then publish the viewport only
	// after painting; publishing here would let pass two reuse the old Bounds.H.
	col.DrawOver(func(_ *ui.Painter, _ ui.Rect) { *previousViewportHeight = viewportHeight })
	open := m.Sizes.Bottom > 40
	main := height
	// The drawer floor is 180 DIP (TERMINAL_DRAWER_MIN), so the centre column
	// concedes at most height-180 to it; the old 81 reserved an 80 DIP pane that
	// could shrink the terminal past its own minimum.
	maxMain := maxf(0, height-terminalDrawerMin)
	if open {
		main = m.Sizes.Main
		if main < 80 {
			main = DefaultLayout().Main
		}
		main = min(main, maxMain)
		if m.Terminal != nil && m.Terminal.Maximized {
			main = min(maxMain, maxf(min(float32(80), maxMain), height*0.25))
		}
	}
	drag := ui.Local(col, "terminal-drag", func() paneDrag { return paneDrag{} })
	col.Children(func() {
		conversation := ui.Box(c).Key("chat-column").Clip()
		if open {
			conversation.Height(main).Shrink(1).MinHeight(0)
		} else {
			// With no terminal split, inherit the actual parent allocation.
			// A first-frame viewport height has not yet subtracted the caption;
			// fixing and transitioning that stale height clips the footer.
			conversation.Grow(1).MinHeight(0)
		}
		if !drag.active && !m.Sizes.dragging {
			conversation.Transition(shellTrackTransition)
		}
		conversation.Children(chat)
		dividerHeight := SplitterWidth
		if !open {
			dividerHeight = 0
		}
		div := ui.Box(c).Key("terminal-divider").Height(dividerHeight).Shrink(0)
		if !drag.active && !m.Sizes.dragging {
			div.Transition(shellTrackTransition)
		}
		drawer := ui.Box(c).Key("terminal-column").Height(maxf(0, height-main-dividerHeight)).Shrink(1).MinHeight(0).Clip()
		if !drag.active && !m.Sizes.dragging {
			drawer.Transition(shellTrackTransition)
		}
		drawer.Children(func() {
			if open && terminal != nil {
				terminal()
			}
		})
		if !open {
			drag.active = false
			if m.Terminal != nil {
				m.Terminal.ClearFocus()
			}
			return
		}
		minMain := min(float32(80), maxMain)
		div.Focusable().Role(ui.RoleSplitter).
			Label(archiveText("终端面板分隔条", "Terminal pane divider")).Range(float64(minMain), float64(maxMain), float64(main)).Step(10)
		setMain := func(value float32) {
			if m.Terminal != nil {
				m.Terminal.Maximized = false
			}
			m.Sizes.Main = min(maxf(minMain, value), maxMain)
		}
		if div.Shortcut(0, ui.KeyUp) {
			setMain(main - 10)
		}
		if div.Shortcut(0, ui.KeyDown) {
			setMain(main + 10)
		}
		grip := float32(6)
		handle := ui.Box(c).Absolute().Left(0).Right(0).Top(main - (grip-SplitterWidth)/2).
			Height(grip).Cursor(ui.CursorResizeNS)
		if !drag.active && !m.Sizes.dragging {
			handle.Transition(shellTrackTransition)
		}
		_, dy, held := handle.Dragged()
		if held {
			div.Focus()
			if !drag.active {
				drag.active = true
				drag.base = main
				drag.delta = 0
			}
			if dy != 0 {
				drag.delta += dy
				setMain(drag.base + drag.delta)
			}
		} else {
			drag.active = false
		}
		t := tk(c)
		div.Draw(func(p *ui.Painter, r ui.Rect) {
			color := t.Border
			if held || handle.Hovered() {
				color = t.Primary
			}
			design.DrawHairline(p, r, false, color)
		})
		handle.Draw(func(p *ui.Painter, r ui.Rect) {
			if div.FocusVisible() {
				p.FocusRing(r, [4]float32{})
			}
		})
	})
}

func projectObserverNarrowOverlay(m Model, viewport float32) *WorkspacePane {
	if viewport <= 0 || viewport >= projects.WorkbenchDockMinWidth || !m.RightPaneOpen || m.Sizes == nil || m.Sizes.Workspace == nil || m.Sizes.Workspace.Root == nil {
		return nil
	}
	pane := m.Sizes.Workspace.Root.dockedLeaf()
	if pane == nil || pane.Kind != "project-observer" || pane.ProjectObserver == nil || pane.Float != nil {
		return nil
	}
	return pane
}
