package chat

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

// runningTurnStatus is the tail-row fact derived from the already loaded
// session snapshot. StartMS stays zero when no event in the open turn carries a
// trustworthy harness time.
type runningTurnStatus struct {
	Show    bool
	StartMS float64
	Paused  bool
}

func deriveRunningTurnStatus(snap session.ViewState, connectionBanner string) runningTurnStatus {
	status := runningTurnStatus{Paused: normalizeConversationNotice(connectionBanner) != ""}
	for _, item := range snap.Items {
		if item.SessionID == snap.SelectedID && item.Running {
			status.Show = true
			break
		}
	}
	if !status.Show {
		return status
	}

	n := snap.MessageCount()
	lastEnd := -1
	for i := n - 1; i >= 0; i-- {
		if snap.MessageAt(i).EventType == "turn/end" {
			lastEnd = i
			break
		}
	}
	first := 0.0
	user := 0.0
	for i := lastEnd + 1; i < n; i++ {
		msg := snap.MessageAt(i)
		if !validRunningEventTime(msg.EventTime) {
			continue
		}
		if first == 0 {
			first = msg.EventTime
		}
		if user == 0 && msg.Role == "user" {
			user = msg.EventTime
		}
	}
	if user > 0 {
		status.StartMS = user
	} else {
		status.StartMS = first
	}
	return status
}

func validRunningEventTime(ms float64) bool {
	return ms > 0 && !math.IsNaN(ms) && !math.IsInf(ms, 0)
}

func transcriptRunningStatusRows(status runningTurnStatus) int {
	if status.Show {
		return 1
	}
	return 0
}

// runningTurnClock keeps the pause exclusion for the visible clock. It is view
// state, not Host state: a pause that began before the first paused frame can
// only be excluded from that first observation onward.
type runningTurnClock struct {
	scope         string
	startMS       float64
	excluded      time.Duration
	pauseStarted  time.Time
	paused        bool
	frozenElapsed time.Duration
}

func (c *runningTurnClock) observe(status runningTurnStatus, scope string, now time.Time) {
	if !status.Show || !validRunningEventTime(status.StartMS) {
		*c = runningTurnClock{scope: scope}
		return
	}
	if c.scope != scope || c.startMS != status.StartMS {
		*c = runningTurnClock{scope: scope, startMS: status.StartMS}
	}
	if status.Paused {
		if !c.paused {
			c.frozenElapsed = c.activeElapsed(now)
			c.pauseStarted = now
			c.paused = true
		}
		return
	}
	if c.paused {
		if !c.pauseStarted.IsZero() && now.After(c.pauseStarted) {
			c.excluded += now.Sub(c.pauseStarted)
		}
		c.pauseStarted = time.Time{}
		c.frozenElapsed = 0
		c.paused = false
	}
}

func (c *runningTurnClock) activeElapsed(now time.Time) time.Duration {
	if !validRunningEventTime(c.startMS) {
		return 0
	}
	elapsed := now.Sub(time.UnixMilli(int64(c.startMS))) - c.excluded
	if elapsed < 0 {
		return 0
	}
	return elapsed
}

func (c *runningTurnClock) elapsed(now time.Time) time.Duration {
	if c.paused {
		return c.frozenElapsed
	}
	return c.activeElapsed(now)
}

func runningTurnDisplayDuration(elapsed time.Duration) time.Duration {
	if elapsed < time.Second {
		return time.Second
	}
	return elapsed
}

func runningTurnStatusLabel(status runningTurnStatus, elapsed time.Duration) string {
	if !validRunningEventTime(status.StartMS) {
		return i18n.T(i18n.KeyChatDeepDiving)
	}
	return fmt.Sprintf(i18n.T(i18n.KeyChatDeepDivingFor), formatDuration(runningTurnDisplayDuration(elapsed)))
}

func runningTurnNextPaint(elapsed time.Duration) time.Duration {
	if elapsed < 0 {
		elapsed = 0
	}
	next := time.Duration(math.Floor(elapsed.Seconds())+1) * time.Second
	wait := next - elapsed
	if wait < 32*time.Millisecond {
		wait = 32 * time.Millisecond
	}
	if wait > time.Second {
		return time.Second
	}
	return wait
}

// runningTurnStatusView paints the live tail row inside the transcript list.
// The hairline is paint-only so it does not perturb the row's stable height.
func runningTurnStatusView(c *ui.Context, m Model, status runningTurnStatus, clock *runningTurnClock, muted, border ui.Color, delta float32) {
	clock.observe(status, m.Snapshot.PlanHistoryBinding+":"+m.Snapshot.SelectedID, c.Now())
	rowHeight := float32(40) + delta
	lineHeight := float32(24) + delta
	padL, padR := float32(16), float32(16)
	if m.FullColumnViewport {
		padL, padR = 0, 0
	}
	root := ui.Column(c).FillWidth().MinWidth(0).MinHeight(rowHeight)
	root.DrawOver(func(p *ui.Painter, r ui.Rect) {
		design.DrawHairline(p, ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, false, border.Alpha(0.7))
	})
	root.Children(func() {
		ui.Row(c).FillWidth().MinHeight(rowHeight).Padding(0, padR, 0, padL).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
			activity := statusRunning
			if status.Paused {
				activity = statusIdle
			}
			chatStateDot(c, activity)
			runningTurnStatusText(c, status, clock, muted, 14+delta, lineHeight)
		})
	})
}

// runningTurnStatusText keeps the clock in the paint pass. Rebuilding the whole
// transcript once a second would be wasteful in long histories; the painter owns
// the one-second tick, while shimmer motion uses the existing animation frame.
func runningTurnStatusText(c *ui.Context, status runningTurnStatus, clock *runningTurnClock, color ui.Color, size, minHeight float32) ui.Element {
	t := design.For(c)
	if size <= 0 {
		size = 13
	}
	if color.A == 0 {
		color = t.MutedForeground
	}
	initial := runningTurnStatusLabel(status, clock.elapsed(c.Now()))
	span := ui.Span{Text: initial, Size: size, Color: color}
	_, h := c.MeasureText(0, span)
	if h <= 0 {
		h = size * 1.35
	}
	if h < minHeight {
		h = minHeight
	}
	text := ui.Box(c).Grow(1).Height(h).MinWidth(0)
	if initial != "" {
		text.Label(initial)
	}
	active := !status.Paused && !c.Preferences().ReduceMotion
	highlight := color.Mix(t.Foreground, 0.6)
	if color == t.Foreground {
		highlight = color.Mix(t.Background, 0.45)
	}
	text.Draw(func(p *ui.Painter, r ui.Rect) {
		now := p.Now()
		elapsed := clock.elapsed(now)
		if validRunningEventTime(status.StartMS) && !status.Paused {
			p.After(runningTurnNextPaint(elapsed))
		}
		phase := float32(0)
		if active {
			p.AnimationFrame()
			ms := now.UnixMilli() % chatShimmerPeriod
			phase = float32(ms-chatShimmerDelay) / float32(chatShimmerPeriod-chatShimmerDelay)
		}
		shown := runningTurnStatusLabel(status, elapsed)
		s := span
		s.Text, s.Color = shown, color
		w, textH := p.MeasureText(0, s)
		if w > r.W {
			shown = fitShimmerSpan(p, s, r.W)
			s.Text = shown
			w, textH = p.MeasureText(0, s)
		}
		if shown == "" || w <= 0 {
			return
		}
		y := r.Y
		if textH < r.H {
			y += (r.H - textH) / 2
		}
		p.RichText(r.X, y, 0, s)
		if !active || phase <= 0 || phase >= 1 {
			return
		}
		drawW := min(w, r.W)
		band := max(drawW*0.45, float32(28))
		x := r.X - band + (drawW+band)*phase
		p.Clip(ui.Rect{X: x, Y: r.Y, W: band, H: r.H}, 0, func() {
			hs := s
			hs.Color = highlight
			p.RichText(r.X, y, 0, hs)
		})
	})
	return text
}
