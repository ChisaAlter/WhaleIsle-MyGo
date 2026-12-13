package surface

import (
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

type stubContent struct {
	attached     *Conn
	events       []platform.SurfaceEvent
	themeChanges int
	barChanges   int
	devTools     int
	detached     bool
}

func (s *stubContent) AttachContent(conn *Conn) {
	s.attached = conn
	conn.Event = func(ev platform.SurfaceEvent) bool {
		s.events = append(s.events, ev)
		return true
	}
	conn.ThemeChanged = func() { s.themeChanges++ }
	conn.TitleBarChanged = func() { s.barChanges++ }
	conn.Capture = func() (int, int, []byte) { return 2, 2, make([]byte, 16) }
	conn.ToggleDevTools = func() { s.devTools++ }
	conn.Detach = func() { s.detached = true }
	if conn.Ready != nil {
		conn.Ready()
	}
}

func TestConnAndContentAttachmentContract(t *testing.T) {
	var (
		readyCalled      bool
		invalidateCalled bool
		posted           bool
		openedURL        string
		openErr          error
		menuChosen       int
	)
	conn := &Conn{
		Window:   "mock-window",
		DevTools: true,
		IsDark:   func() bool { return true },
		Preferences: func() platform.Preferences {
			return platform.Preferences{ReduceMotion: true}
		},
		UIFont:   func() string { return "Inter" },
		TitleBar: func() platform.TitleBar { return platform.TitleBar{Height: 32, Right: 96} },
		OpenURL: func(url string, done func(error)) {
			openedURL = url
			if done != nil {
				done(nil)
			}
		},
		Invalidate: func() { invalidateCalled = true },
		Post: func(fn func()) {
			posted = true
			fn()
		},
		Ready: func() { readyCalled = true },
		PopupMenu: func(_ *platform.Menu, _, _ float64, chosen func(id int)) {
			if chosen != nil {
				chosen(7)
			}
		},
	}

	var content Content = &stubContent{}
	content.AttachContent(conn)
	sc := content.(*stubContent)

	if sc.attached != conn || !readyCalled {
		t.Fatalf("AttachContent did not bind conn or invoke Ready: attached=%v ready=%v", sc.attached == conn, readyCalled)
	}
	if !conn.IsDark() || !conn.Preferences().ReduceMotion || conn.UIFont() != "Inter" || conn.TitleBar().Height != 32 {
		t.Fatal("host query callbacks returned unexpected values")
	}

	conn.Post(func() { conn.Invalidate() })
	if !posted || !invalidateCalled {
		t.Fatalf("Post/Invalidate wiring failed: posted=%v invalidate=%v", posted, invalidateCalled)
	}
	conn.OpenURL("https://example.test", func(err error) { openErr = err })
	if openedURL != "https://example.test" || openErr != nil {
		t.Fatalf("OpenURL wiring failed: url=%q err=%v", openedURL, openErr)
	}
	conn.PopupMenu(nil, 10, 20, func(id int) { menuChosen = id })
	if menuChosen != 7 {
		t.Fatalf("PopupMenu chosen = %d, want 7", menuChosen)
	}

	if !conn.Event(platform.SurfaceEvent{}) || len(sc.events) != 1 {
		t.Fatalf("Event hook did not propagate event: count=%d", len(sc.events))
	}
	conn.ThemeChanged()
	conn.TitleBarChanged()
	conn.ToggleDevTools()
	w, h, rgba := conn.Capture()
	if w != 2 || h != 2 || len(rgba) != 16 {
		t.Fatalf("Capture = (%d, %d, len=%d), want (2, 2, 16)", w, h, len(rgba))
	}
	conn.Detach()

	if sc.themeChanges != 1 || sc.barChanges != 1 || sc.devTools != 1 || !sc.detached {
		t.Fatalf("content lifecycle hooks not invoked: theme=%d bar=%d devtools=%d detached=%v",
			sc.themeChanges, sc.barChanges, sc.devTools, sc.detached)
	}
}
