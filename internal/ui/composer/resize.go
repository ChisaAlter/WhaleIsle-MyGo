package composer

import "github.com/egoist/mygo/ui"

// ResizeState keeps the current gesture local; only a released axis is persisted.
type ResizeState struct {
	Binding                     string
	Height, Width               float32
	savedHeight, savedWidth     float32
	heightPending, widthPending bool
	dragging                    string
	origin, originSize          float32
	handles                     map[string]*ui.Handle
}

// handle returns the stable ui.Handle of one resize axis. Input callbacks run
// outside the build pass, where ui.Element queries panic, so the handle keeps
// the control addressable for focus across passes.
func (s *ResizeState) handle(axis string) *ui.Handle {
	if s.handles == nil {
		s.handles = map[string]*ui.Handle{}
	}
	if h := s.handles[axis]; h != nil {
		return h
	}
	h := &ui.Handle{}
	s.handles[axis] = h
	return h
}

func (s *ResizeState) Adopt(binding string, height, width float32) {
	if s.Binding != binding {
		handles := s.handles
		*s = ResizeState{Binding: binding, Height: height, Width: width, savedHeight: height, savedWidth: width}
		s.handles = handles
		return
	}
	if height != s.savedHeight {
		s.savedHeight, s.heightPending = height, false
		if s.dragging != "height" {
			s.Height = height
		}
	} else if s.dragging != "height" && !s.heightPending {
		s.Height = height
	}
	if width != s.savedWidth {
		s.savedWidth, s.widthPending = width, false
		if s.dragging != "left" && s.dragging != "right" {
			s.Width = width
		}
	} else if s.dragging == "" && !s.widthPending {
		s.Width = width
	}
}

func clampResizeHeight(height, rootH float32) float32 {
	h := max(float32(52), height)
	if rootH > 0 {
		h = min(rootH*.7, h)
	}
	return h
}

func resizeInputHeight(c *ui.Context, m *Model, natural float32) float32 {
	if !m.ResizeEnabled || m.Resize == nil || m.Resize.Height <= 0 {
		return natural
	}
	return clampResizeHeight(m.Resize.Height, c.Root().Bounds().H)
}

func paintResizeHandles(c *ui.Context, m *Model, card ui.Element, muted ui.Color) {
	if !m.ResizeEnabled || m.Resize == nil {
		return
	}
	s := m.Resize
	hero := m.Hero
	textInput := m.TextInput
	maxWidth := m.ResizeMaxWidth
	onResizeEnd := m.OnResizeEnd
	// Input callbacks run outside the build pass, where ui.Element geometry and
	// focus are unavailable (mygo panics: "element from pass N used in pass N").
	// Address each control through its ui.Handle, which reads committed geometry
	// between builds, and capture the plain elements' boxes here, during the
	// build, for the same reason.
	cardW := card.Bounds().W
	rootH := c.Root().Bounds().H
	for _, axis := range []string{"height", "left", "right"} {
		axis := axis
		handle := ui.Box(c.Key("composer-resize-" + axis)).Absolute().Focusable().Role(ui.RoleSplitter).
			Label(composerText("调整输入框大小 ", "Resize composer ") + axis)
		ref := s.handle(axis)
		handle.Bind(ref)
		if axis == "height" {
			handle.Left(28).Right(28).Top(-4).Height(8).Cursor(ui.CursorResizeNS)
		} else {
			handle.Top(24).Bottom(24).Width(8).Cursor(ui.CursorResizeEW)
			if axis == "left" {
				handle.Left(-4)
			} else {
				handle.Right(-4)
			}
		}
		handle.Draw(func(p *ui.Painter, r ui.Rect) {
			if !handle.Hovered() && s.dragging != axis {
				return
			}
			grip := ui.Rect{X: r.X + 3, Y: r.Y + r.H/2 - 12, W: 2, H: 24}
			if axis == "height" {
				grip = ui.Rect{X: r.X + r.W/2 - 16, Y: r.Y + 3, W: 32, H: 2}
			}
			p.Fill(grip, muted, 1)
		}).HandleInput(func(ev ui.InputEvent) bool {
			bounds := ref.Bounds(c)
			pointer := bounds.X + ev.X
			if axis == "height" {
				pointer = bounds.Y + ev.Y
			}
			switch ev.Kind {
			case ui.InputPointerDown:
				if ev.Button != 0 {
					return false
				}
				ref.Focus(c)
				s.dragging, s.origin = axis, pointer
				s.originSize = cardW
				if axis == "height" {
					s.originSize = float32(36)
					if hero {
						s.originSize = 52
					}
					if textInput != nil {
						s.originSize = textInput.viewportHeight
					}
					if s.Height > 0 {
						s.originSize = s.Height
					}
				}
				return true
			case ui.InputPointerMove:
				if s.dragging != axis {
					return false
				}
				if axis == "height" {
					s.Height = clampResizeHeight(s.originSize+s.origin-pointer, rootH)
				} else {
					delta := pointer - s.origin
					if axis == "left" {
						delta = -delta
					}
					s.Width = min(maxWidth, max(min(float32(280), maxWidth), s.originSize+delta))
				}
				return true
			case ui.InputPointerUp:
				if s.dragging != axis {
					return false
				}
				s.dragging = ""
				if axis == "height" {
					s.heightPending = true
					if onResizeEnd != nil {
						onResizeEnd("height", s.Height)
					}
				} else {
					s.widthPending = true
					if onResizeEnd != nil {
						onResizeEnd("width", s.Width)
					}
				}
				return true
			case ui.InputKeyDown:
				delta := float32(0)
				if axis == "height" {
					if ev.Key == ui.KeyUp {
						delta = 10
					}
					if ev.Key == ui.KeyDown {
						delta = -10
					}
					if delta == 0 {
						return false
					}
					current := s.Height
					if current <= 0 && textInput != nil {
						current = textInput.viewportHeight
					}
					s.Height = clampResizeHeight(current+delta, rootH)
					s.heightPending = true
					if onResizeEnd != nil {
						onResizeEnd("height", s.Height)
					}
				} else {
					if ev.Key == ui.KeyRight {
						delta = 10
					}
					if ev.Key == ui.KeyLeft {
						delta = -10
					}
					if delta == 0 {
						return false
					}
					if axis == "left" {
						delta = -delta
					}
					current := s.Width
					if current <= 0 {
						current = cardW
					}
					s.Width = min(maxWidth, max(min(float32(280), maxWidth), current+delta))
					s.widthPending = true
					if onResizeEnd != nil {
						onResizeEnd("width", s.Width)
					}
				}
				return true
			}
			return false
		})
	}
}
