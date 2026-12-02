package ui

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/internal/platform"
)

func buildHoverDenseScrollFixture(clicked *int, hoveredID *int) *Tester {
	tt := NewTester(func(c *Context) {
		c.Key("root")
		Column(c).Fill().Children(func() {
			Scroll(c.Key("main-scroll")).Fill().Children(func() {
				Column(c).FillWidth().Gap(4).Padding(8).Children(func() {
					for i := range 40 {
						idx := i
						card := ButtonBase(c.Key(fmt.Sprintf("card-%d", idx))).
							Label(fmt.Sprintf("Card %d", idx)).
							FillWidth().Height(48).Shrink(0).
							Radius(8).
							Transition(ElementTransition{Duration: 150 * time.Millisecond, Colors: true})
						if card.Hovered() {
							if hoveredID != nil {
								*hoveredID = idx
							}
							card.Background(RGB(220, 230, 250))
						} else {
							card.Background(RGB(245, 245, 248))
						}
						if card.Clicked() && clicked != nil {
							*clicked = idx
						}
						card.Children(func() {
							Text(c, fmt.Sprintf("Card %d", idx))
						})
					}
				})
			})
		})
	}, 320, 220)
	tt.SetTime(time.Unix(1000, 0))
	return tt
}

func TestScrollFastPathDiscreteWheelOverHoveredControlsZeroRebuilds(t *testing.T) {
	clicked := -1
	hovered := -1
	tt := buildHoverDenseScrollFixture(&clicked, &hovered)
	tt.SetSmoothWheel(true)

	// Place the pointer right on Card 1 so Card 1 is actively hovered before scrolling.
	c1, ok := tt.Find("Card 1")
	if !ok {
		t.Fatal("Card 1 not found")
	}
	px, py := c1.X+c1.W/2, c1.Y+c1.H/2
	tt.Move(px, py)
	tt.Frame()
	if hovered != 1 {
		t.Fatalf("expected Card 1 hovered initially, got %d", hovered)
	}

	beforeC2, ok := tt.Find("Card 2")
	if !ok {
		t.Fatal("Card 2 not found")
	}

	// Scroll down across multiple hovered cards via discrete wheel ticks.
	for range 4 {
		tt.DispatchScroll(px, py, 0, 90, false)
		for range 32 {
			rebuilt, more := tt.StepSurfaceFrame(16 * time.Millisecond)
			if rebuilt {
				t.Fatal("discrete wheel scroll over .Hovered() cards triggered a full view rebuild")
			}
			if !more {
				break
			}
		}
	}

	afterC2, ok := tt.Find("Card 2")
	if ok && afterC2.H > 0 && afterC2.Y >= beforeC2.Y-120 {
		t.Fatalf("Card 2 did not scroll past viewport as expected: before=%+v after=%+v", beforeC2, afterC2)
	}

	// Settle scroll and verify hover cleanly syncs to the newly resting card under (px, py).
	tt.SettleScroll()
	if hovered <= 1 {
		t.Fatalf("post-scroll hover did not settle onto newly scrolled-under card (hovered=%d)", hovered)
	}

	// Click an item scrolled into the viewport and verify exact hit-testing.
	c8, ok := tt.Find("Card 8")
	if !ok || c8.H <= 0 {
		t.Fatalf("Card 8 not visible after scrolling: ok=%v rect=%+v", ok, c8)
	}
	tt.ClickAt(c8.X+c8.W/2, c8.Y+c8.H/2)
	if clicked != 8 {
		t.Fatalf("clicked scrolled Card 8, got %d", clicked)
	}
}

func TestScrollFastPathPreciseWheelOverHoveredControlsZeroRebuilds(t *testing.T) {
	clicked := -1
	hovered := -1
	tt := buildHoverDenseScrollFixture(&clicked, &hovered)

	c1, ok := tt.Find("Card 1")
	if !ok {
		t.Fatal("Card 1 not found")
	}
	px, py := c1.X+c1.W/2, c1.Y+c1.H/2
	tt.Move(px, py)
	tt.Frame()

	for step := range 20 {
		tt.DispatchScroll(px, py, 0, 24, true)
		rebuilt, _ := tt.StepSurfaceFrame(16 * time.Millisecond)
		if rebuilt {
			t.Fatalf("Precise wheel step %d over .Hovered() cards triggered a full view rebuild", step)
		}
	}

	c10, ok := tt.Find("Card 10")
	if !ok || c10.H <= 0 {
		t.Fatalf("Card 10 not visible after precise scroll: ok=%v rect=%+v", ok, c10)
	}
	tt.SettleScroll()
	if hovered <= 1 {
		t.Fatalf("post-precise-scroll hover did not settle onto resting card (hovered=%d)", hovered)
	}
	tt.ClickAt(c10.X+c10.W/2, c10.Y+c10.H/2)
	if clicked != 10 {
		t.Fatalf("clicked scrolled Card 10, got %d", clicked)
	}
}

func TestScrollFastPathScrollbarDragOverHoveredControlsZeroRebuilds(t *testing.T) {
	tt := buildHoverDenseScrollFixture(nil, nil)
	scrollState := tt.rt.states[tt.rt.c.root.first.first.id]
	if scrollState == nil || scrollState.flags&flagScrollY == 0 {
		t.Fatal("scroll state not found")
	}
	g := scrollBars(Rect{scrollState.x, scrollState.y, scrollState.w, scrollState.h}, scrollState.barInset,
		float32(scrollState.contentW), float32(scrollState.contentH),
		float32(scrollState.scrollX), float32(scrollState.scrollY),
		scrollState.flags, tt.rt.c.theme.scrollbarWidth())
	if !g.vertical || g.v.H <= 0 {
		t.Fatalf("vertical scrollbar not visible: %+v", g)
	}
	startX := g.v.X + g.v.W/2
	startY := g.v.Y + g.v.H/2
	tt.Press(startX, startY)

	for i := 1; i <= 20; i++ {
		tt.rt.event(platform.SurfaceEvent{
			Kind: platform.PointerMove,
			X:    float64(startX),
			Y:    float64(startY) + float64(i)*3.5,
		})
		rebuilt, _ := tt.StepSurfaceFrame(16 * time.Millisecond)
		if rebuilt {
			t.Fatalf("scrollbar drag step %d triggered a full view rebuild", i)
		}
	}
	if scrollState.scrollY <= 100 {
		t.Fatalf("scrollbar drag fast-path did not scroll far enough: scrollY=%v", scrollState.scrollY)
	}
	tt.Release(startX, startY+70)
}

func TestScrollFastPathPendingDeltaNotLostOnInterleavedEvent(t *testing.T) {
	tt := buildHoverDenseScrollFixture(nil, nil)
	scrollState := tt.rt.states[tt.rt.c.root.first.first.id]
	c1, _ := tt.Find("Card 1")
	px, py := c1.X+c1.W/2, c1.Y+c1.H/2
	tt.Move(px, py)
	tt.Frame()

	// Dispatch Precise scroll delta, then interrupt with a KeyPressed BEFORE SurfaceFrame
	// (using a non-navigation key so focus reveal does not counter-scroll back to top).
	tt.DispatchScroll(px, py, 0, 180, true)
	tt.rt.event(platform.SurfaceEvent{Kind: platform.KeyPressed, Key: platform.KeyA})
	rebuilt, _ := tt.StepSurfaceFrame(16 * time.Millisecond)
	if !rebuilt {
		t.Fatal("expected interleaved KeyPressed to run a full frame")
	}
	if scrollState.scrollY < 179 || scrollState.scrollY > 181 {
		t.Fatalf("pending Precise scroll delta was lost across interleaved event: scrollY=%v want 180", scrollState.scrollY)
	}
}

func TestPaintVisRectCullingSkipsOffscreenScrollSubtrees(t *testing.T) {
	painted := make([]int, 50)
	var badgePainted [50]int

	tt := NewTester(func(c *Context) {
		Scroll(c.Key("scroll-cull")).Size(280, 160).Children(func() {
			Column(c).FillWidth().Gap(8).Children(func() {
				for i := range 50 {
					idx := i
					Box(c.Key(fmt.Sprintf("item-%d", idx))).
						FillWidth().Height(40).Shrink(0).
						Shadow(0, 2, 6, 0, RGBA(0, 0, 0, 0.15)).
						Draw(func(p *Painter, r Rect) {
							painted[idx]++
							p.Fill(r, RGB(240, 240, 245), 6)
						}).Children(func() {
						// Unclipped badge protruding past right edge of card must not be falsely culled.
						Box(c.Key(fmt.Sprintf("badge-%d", idx))).
							Absolute().Right(-4).Top(4).Size(12, 12).
							Draw(func(p *Painter, r Rect) {
								badgePainted[idx]++
								p.Fill(r, RGB(255, 80, 80), 6)
							})
					})
				}
			})
		})
	}, 320, 200)

	tt.Frame()
	if painted[0] == 0 || badgePainted[0] == 0 {
		t.Fatalf("visible top card/badge did not paint: card=%d badge=%d", painted[0], badgePainted[0])
	}
	for i := 15; i < 50; i++ {
		if painted[i] != 0 || badgePainted[i] != 0 {
			t.Fatalf("off-screen card %d painted without culling: card=%d badge=%d", i, painted[i], badgePainted[i])
		}
	}

	// Scroll to reveal deeper cards and verify off-screen ones paint once scrolled in.
	clear(painted)
	clear(badgePainted[:])
	tt.Scroll(140, 100, 0, 960) // 20 items * (40+8) = 960
	tt.Frame()
	if painted[21] == 0 || badgePainted[21] == 0 {
		t.Fatalf("scrolled-in card 21/badge did not paint: card=%d badge=%d", painted[21], badgePainted[21])
	}
	if painted[0] != 0 || painted[45] != 0 {
		t.Fatalf("out-of-viewport top/bottom cards painted after scroll: item0=%d item45=%d", painted[0], painted[45])
	}
}

func TestScrollSettleDuePreservedAcrossAnimationRepaintFrames(t *testing.T) {
	hovered := -1
	tt := NewTester(func(c *Context) {
		c.Key("root")
		Column(c).Fill().Draw(func(p *Painter, r Rect) {
			p.AnimationFrame()
			p.Fill(r, RGB(248, 249, 252), 0)
		}).Children(func() {
			Scroll(c.Key("main-scroll")).Fill().Children(func() {
				Column(c).FillWidth().Gap(4).Padding(8).Children(func() {
					for i := range 20 {
						idx := i
						card := ButtonBase(c.Key(fmt.Sprintf("card-%d", idx))).
							Label(fmt.Sprintf("Card %d", idx)).
							FillWidth().Height(48).Shrink(0)
						if card.Hovered() {
							hovered = idx
						}
						card.Children(func() {
							Text(c, fmt.Sprintf("Card %d", idx))
						})
					}
				})
			})
		})
	}, 320, 220)
	tt.SetTime(time.Unix(1000, 0))

	c1, ok := tt.Find("Card 1")
	if !ok {
		t.Fatal("Card 1 not found")
	}
	px, py := c1.X+c1.W/2, c1.Y+c1.H/2
	tt.Move(px, py)
	tt.Frame()
	if hovered != 1 {
		t.Fatalf("expected Card 1 hovered initially, got %d", hovered)
	}

	tt.DispatchScroll(px, py, 0, 52, true)
	rebuilt, _ := tt.StepSurfaceFrame(16 * time.Millisecond)
	if rebuilt {
		t.Fatal("precise wheel scroll rebuilt view")
	}
	due0 := tt.rt.scrollSettleDue
	if due0.IsZero() {
		t.Fatal("expected scrollSettleDue to be armed after scroll moved under a hovered control")
	}

	// Simulate continuous 60 Hz background Painter.AnimationFrame repaints:
	// armScrollSettle must preserve the initial settle deadline instead of deferring forever.
	for i := range 3 {
		rebuilt, _ = tt.StepSurfaceFrame(16 * time.Millisecond)
		if rebuilt {
			t.Fatalf("background repaint frame %d unexpectedly rebuilt view", i)
		}
		if !tt.rt.scrollSettleDue.Equal(due0) {
			t.Fatalf("background repaint frame %d pushed scrollSettleDue forward: got=%v want=%v", i, tt.rt.scrollSettleDue, due0)
		}
	}
}

func TestRunFrameSyncsDeferredScrollHoverBeforeBuild(t *testing.T) {
	hovered := -1
	tt := buildHoverDenseScrollFixture(nil, &hovered)
	c1, ok := tt.Find("Card 1")
	if !ok {
		t.Fatal("Card 1 not found")
	}
	px, py := c1.X+c1.W/2, c1.Y+c1.H/2
	tt.Move(px, py)
	tt.Frame()
	if hovered != 1 {
		t.Fatalf("expected Card 1 hovered initially, got %d", hovered)
	}

	// Scroll 52px via fast-path: pointer now sits over Card 2 while hover sync is deferred.
	tt.DispatchScroll(px, py, 0, 52, true)
	rebuilt, _ := tt.StepSurfaceFrame(16 * time.Millisecond)
	if rebuilt {
		t.Fatal("precise scroll rebuilt view")
	}
	if !tt.rt.scrollHoverPending {
		t.Fatal("expected scrollHoverPending to be set after crossing hovered controls")
	}
	if hovered != 1 {
		t.Fatalf("expected hover callback to stay deferred before settle/rebuild, got %d", hovered)
	}

	// Intervening full runFrame (non-navigation KeyA) must flush deferred hover immediately.
	tt.rt.event(platform.SurfaceEvent{Kind: platform.KeyPressed, Key: platform.KeyA})
	rebuilt, _ = tt.StepSurfaceFrame(16 * time.Millisecond)
	if !rebuilt {
		t.Fatal("expected KeyA to trigger runFrame")
	}
	if tt.rt.scrollHoverPending {
		t.Fatal("expected scrollHoverPending cleared after runFrame")
	}
	if hovered != 2 {
		t.Fatalf("expected runFrame to sync hover to Card 2 immediately, got %d", hovered)
	}
}

func TestScrollFastPathScrollbarDragSurvivesInterleavedPointerLeave(t *testing.T) {
	hovered := -1
	tt := buildHoverDenseScrollFixture(nil, &hovered)
	scrollNode := tt.rt.c.root.first.first
	scrollState := tt.rt.states[scrollNode.id]

	g := scrollBars(Rect{scrollState.x, scrollState.y, scrollState.w, scrollState.h}, scrollState.barInset,
		float32(scrollState.contentW), float32(scrollState.contentH), float32(scrollState.scrollX), float32(scrollState.scrollY),
		scrollState.flags, tt.rt.c.theme.scrollbarWidth())
	if !g.vertical || g.v.H <= 0 {
		t.Fatalf("vertical scrollbar not visible: %+v", g)
	}
	startX := g.v.X + g.v.W/2
	startY := g.v.Y + g.v.H/2
	tt.Press(startX, startY)

	// Simulate Windows TME_LEAVE delivering PointerLeave after each PointerMove
	// when dragging with the cursor outside the window.
	for i := 1; i <= 15; i++ {
		tt.rt.event(platform.SurfaceEvent{
			Kind: platform.PointerMove,
			X:    float64(startX),
			Y:    float64(startY) + float64(i)*4.0,
		})
		tt.rt.event(platform.SurfaceEvent{Kind: platform.PointerLeave})
		rebuilt, _ := tt.StepSurfaceFrame(16 * time.Millisecond)
		if rebuilt {
			t.Fatalf("scrollbar drag step %d with interleaved PointerLeave rebuilt view", i)
		}
	}
	if scrollState.scrollY <= 100 {
		t.Fatalf("scrollbar drag fast-path did not scroll far enough: scrollY=%v", scrollState.scrollY)
	}
	tt.DispatchPointerUp(startX, startY+60)
	tt.Frame()
	if len(tt.rt.hover) != 0 {
		t.Fatalf("expected stale hover cleared when releasing outside window, got %v", tt.rt.hover)
	}
}
