package theme

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A switched palette reaches an idle window over the same 200 ms the rest of
// the interface moves in, requesting an animation frame immediately on frame 1
// and stopping once settled.
func TestPaletteRevealAdvancesIdleWindowOnStepSurfaceFrame(t *testing.T) {
	light, dark := Resolve(DefaultID).Light, Resolve(DefaultID).Dark
	if light.BG == dark.BG {
		t.Fatal("both schemes resolved to one background")
	}
	darkScheme := false
	var shown, childShown Colors
	tt := ui.NewTester(func(c *ui.Context) {
		resolved := Resolve(DefaultID)
		shown = BeginRevealFrame(c, resolved.Active(darkScheme))
		childShown = resolved.ActiveFor(c, darkScheme)
		ui.Box(c).Fill().Background(Color(shown.BG))
	}, 200, 200)
	if got := Color(shown.BG); got != Color(light.BG) {
		t.Fatalf("first palette arrived as %v, want the light one", got)
	}
	if childShown != shown {
		t.Fatalf("child view saw %v, want %v", Color(childShown.BG), Color(shown.BG))
	}

	// Switch appearance while the window is idle and drive frames strictly via
	// StepSurfaceFrame. Frame 1 must request another animation frame immediately.
	darkScheme = true
	rebuilt, more := tt.StepSurfaceFrame(0)
	if !rebuilt {
		t.Fatal("frame 1 did not rebuild the view")
	}
	if !more {
		t.Fatal("frame 1 did not schedule an animation frame on palette switch")
	}
	if got := Color(shown.BG); got != Color(light.BG) {
		t.Fatalf("switch started at %v, want the light background", got)
	}
	if childShown != shown {
		t.Fatalf("frame 1 child view saw %v, want %v", Color(childShown.BG), Color(shown.BG))
	}

	steps := []ui.Color{Color(shown.BG)}
	settled := false
	for frame := 1; frame <= 20; frame++ {
		_, more = tt.StepSurfaceFrame(16 * time.Millisecond)
		steps = append(steps, Color(shown.BG))
		if childShown != shown {
			t.Fatalf("frame %d child view saw %v, want %v", frame, Color(childShown.BG), Color(shown.BG))
		}
		if !more {
			settled = true
			break
		}
	}
	if !settled {
		t.Fatalf("switch never stopped requesting animation frames: %v", steps)
	}
	between := 0
	for k := 1; k < len(steps); k++ {
		if steps[k] != steps[k-1] && steps[k] != Color(dark.BG) {
			between++
		}
	}
	if between < 4 {
		t.Fatalf("switch took %d frames between the two palettes: %v", between, steps)
	}
	if steps[len(steps)-1] != Color(dark.BG) {
		t.Fatalf("switch ended at %v, want the dark background", steps[len(steps)-1])
	}
}

// Theme.Active is pure and stateless: it always returns exact light or dark
// palettes without mutating or reading any window reveal state.
func TestThemeActiveIsPureAndStateless(t *testing.T) {
	resolved := Resolve(DefaultID)
	if got := resolved.Active(false); got != resolved.Light {
		t.Fatal("light scheme did not resolve to the light palette")
	}
	if got := resolved.Active(true); got != resolved.Dark {
		t.Fatal("dark scheme did not resolve to the dark palette")
	}
	// ActiveFor without BeginRevealFrame also returns the exact palette.
	var unprimed Colors
	ui.NewTester(func(c *ui.Context) {
		unprimed = resolved.ActiveFor(c, true)
	}, 100, 100)
	if unprimed != resolved.Dark {
		t.Fatalf("unprimed ActiveFor returned %v, want exact dark palette", Color(unprimed.BG))
	}
}

// Two native windows running concurrently maintain isolated reveal state on
// their own c.Root() elements so neither overwrites or restarts the other.
func TestPaletteRevealMultiWindowIsolation(t *testing.T) {
	light, dark := Resolve(DefaultID).Light, Resolve(DefaultID).Dark

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		darkScheme := false
		var shown Colors
		tt := ui.NewTester(func(c *ui.Context) {
			shown = BeginRevealFrame(c, Resolve(DefaultID).Active(darkScheme))
			ui.Box(c).Fill().Background(Color(shown.BG))
		}, 120, 120)
		darkScheme = true
		_, more := tt.StepSurfaceFrame(0)
		if !more {
			t.Errorf("window A frame 1 did not request animation frame")
			return
		}
		_, more = tt.StepSurfaceFrame(100 * time.Millisecond)
		if !more {
			t.Errorf("window A mid-transition stopped early")
			return
		}
		mid := Color(shown.BG)
		if mid == Color(light.BG) || mid == Color(dark.BG) {
			t.Errorf("window A mid-transition color %v was not blended", mid)
			return
		}
		_, more = tt.StepSurfaceFrame(120 * time.Millisecond)
		if more {
			t.Errorf("window A kept animating after PaletteRevealDuration")
			return
		}
		if got := Color(shown.BG); got != Color(dark.BG) {
			t.Errorf("window A settled at %v, want dark %v", got, Color(dark.BG))
		}
	}()

	go func() {
		defer wg.Done()
		darkScheme := true
		var shown Colors
		tt := ui.NewTester(func(c *ui.Context) {
			shown = BeginRevealFrame(c, Resolve(DefaultID).Active(darkScheme))
			ui.Box(c).Fill().Background(Color(shown.BG))
		}, 120, 120)
		// Window B stays on dark and must never start animating or drift to light.
		for k := 0; k < 6; k++ {
			_, more := tt.StepSurfaceFrame(32 * time.Millisecond)
			if more {
				t.Errorf("window B frame %d unexpectedly requested animation frame", k)
				return
			}
			if got := Color(shown.BG); got != Color(dark.BG) {
				t.Errorf("window B frame %d drifted to %v, want dark %v", k, got, Color(dark.BG))
				return
			}
		}
	}()
	wg.Wait()
}

// Calling pure Theme.Active with the opposite scheme (e.g. from static theme
// previews or background startup goroutines) mid-transition must not disturb
// or race with an active window reveal.
func TestPaletteRevealPreviewIsolation(t *testing.T) {
	light, dark := Resolve(DefaultID).Light, Resolve(DefaultID).Dark
	darkScheme := false
	var shown Colors
	tt := ui.NewTester(func(c *ui.Context) {
		shown = BeginRevealFrame(c, Resolve(DefaultID).Active(darkScheme))
		ui.Box(c).Fill().Background(Color(shown.BG))
	}, 160, 160)

	darkScheme = true
	_, more := tt.StepSurfaceFrame(0)
	if !more {
		t.Fatal("frame 1 did not request animation frame")
	}

	// Simulate static previews and background startup goroutine reading opposite schemes.
	done := make(chan struct{})
	go func() {
		defer close(done)
		th := Resolve(DefaultID)
		for range 50 {
			if got := th.Active(false); got != light {
				t.Errorf("pure Active(false) returned %v, want light", Color(got.BG))
				return
			}
			if got := th.Active(true); got != dark {
				t.Errorf("pure Active(true) returned %v, want dark", Color(got.BG))
				return
			}
		}
	}()

	_, more = tt.StepSurfaceFrame(100 * time.Millisecond)
	if !more {
		t.Fatal("mid-transition stopped after opposite-scheme Active calls")
	}
	if got := Color(shown.BG); got == Color(light.BG) || got == Color(dark.BG) {
		t.Fatalf("mid-transition color %v was disturbed by pure Active calls", got)
	}
	<-done

	_, more = tt.StepSurfaceFrame(120 * time.Millisecond)
	if more {
		t.Fatal("reveal did not stop after settling")
	}
	if got := Color(shown.BG); got != Color(dark.BG) {
		t.Fatalf("settled at %v, want dark %v", got, Color(dark.BG))
	}
}

// When ReduceMotion is enabled, a palette switch snaps to target on frame 1
// and schedules no extra animation frames.
func TestPaletteRevealRespectsReduceMotion(t *testing.T) {
	dark := Resolve(DefaultID).Dark
	darkScheme := false
	var shown Colors
	tt := ui.NewTester(func(c *ui.Context) {
		shown = BeginRevealFrame(c, Resolve(DefaultID).Active(darkScheme))
		ui.Box(c).Fill().Background(Color(shown.BG))
	}, 160, 160)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})

	darkScheme = true
	_, more := tt.StepSurfaceFrame(0)
	if more {
		t.Fatal("reduced-motion switch scheduled an animation frame")
	}
	if got := Color(shown.BG); got != Color(dark.BG) {
		t.Fatalf("reduced-motion switch painted %v on frame 1, want dark %v", got, Color(dark.BG))
	}
}

// A palette mixed part way is the color part way between the two, alpha
// included, so a switch through a transparent token keeps its hue.
func TestMixTokenMovesEachChannelAndAlpha(t *testing.T) {
	if got := Color(mixToken("#000000", "#ffffff", .5)); got != Color("#808080") {
		t.Fatalf("half way to white is %v", got)
	}
	if got := Color(mixToken("rgba(0, 0, 0, 0)", "rgba(255, 0, 0, 1)", .5)); got != Color("rgba(255, 0, 0, 0.5)") {
		t.Fatalf("half way from transparent is %v", got)
	}
	if got := mixToken("#123456", "#123456", .4); got != "#123456" {
		t.Fatalf("an unchanged token became %q", got)
	}
}

// A landed switch stays landed: frames that keep asking for the palette they
// show start no switch, so they ask for no animation frames.
func TestPaletteRevealDoesNotRestartOnTheSamePalette(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		shown := BeginRevealFrame(c, Resolve(DefaultID).Active(false))
		ui.Box(c).Fill().Background(Color(shown.BG))
	}, 100, 100)
	for k := 0; k < 20; k++ {
		// A frame every 40 ms, as the boot page's tick asks for.
		_, more := tt.StepSurfaceFrame(40 * time.Millisecond)
		if more {
			t.Fatalf("frame %d: an unchanged palette requested an animation frame", k)
		}
	}
}
