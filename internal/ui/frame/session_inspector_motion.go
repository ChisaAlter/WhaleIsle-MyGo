package frame

import (
	"bytes"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/theme"
)

const inspectorPulseDuration = 700 * time.Millisecond

type inspectorPulseState struct {
	arrivals         map[string]time.Time
	arrivalsKeys     []string
	initialized      bool
	revealKey        string
	revealGeneration uint64
	paintGeneration  uint64
	mounted          map[string]*inspectorRowPulse
}

func arrivalsKeysMatch(prev []string, rows []session.InspectorRecord) bool {
	if len(prev) != len(rows) {
		return false
	}
	for i := range rows {
		if prev[i] != rows[i].Key {
			return false
		}
	}
	return true
}

func (s *inspectorPulseState) updateRows(rows []session.InspectorRecord, now time.Time) {
	s.paintGeneration++
	for key, pulse := range s.mounted {
		if pulse.lastPaint+1 < s.paintGeneration {
			delete(s.mounted, key)
		}
	}
	if s.arrivals != nil && arrivalsKeysMatch(s.arrivalsKeys, rows) {
		if len(rows) > 0 {
			s.initialized = true
		}
		return
	}
	n := len(rows)
	next := make(map[string]time.Time, n)
	keys := s.arrivalsKeys[:0]
	if cap(keys) < n {
		keys = make([]string, 0, n)
	}
	for _, row := range rows {
		arrival, exists := s.arrivals[row.Key]
		if !exists && s.initialized {
			arrival = now
		}
		next[row.Key] = arrival
		keys = append(keys, row.Key)
	}
	if n > 0 {
		s.initialized = true
	}
	s.arrivals = next
	s.arrivalsKeys = keys
}

type inspectorRowPulse struct {
	identity, location, kind, summary string
	time                              float64
	raw                               []byte
	added                             bool
	flash                             bool
	generation                        uint64
	started                           time.Time
	lastPaint                         uint64
}

func newInspectorRowPulse(row session.InspectorRecord) inspectorRowPulse {
	var p inspectorRowPulse
	p.setRow(row)
	return p
}

func (s *inspectorRowPulse) matchesRow(row session.InspectorRecord) bool {
	return s.identity == row.Identity &&
		s.location == row.Location &&
		s.kind == row.Type &&
		s.summary == row.CollapsedSummary &&
		s.time == row.Time &&
		bytes.Equal(s.raw, row.Raw)
}

func (s *inspectorRowPulse) setRow(row session.InspectorRecord) {
	s.identity = row.Identity
	s.location = row.Location
	s.kind = row.Type
	s.summary = row.CollapsedSummary
	s.time = row.Time
	if len(row.Raw) == 0 {
		s.raw = s.raw[:0]
	} else {
		s.raw = append(s.raw[:0], row.Raw...)
	}
}

func (s *inspectorRowPulse) update(row session.InspectorRecord, added, flash, reduced bool, generation uint64, now time.Time) {
	changed, navigated := !s.matchesRow(row), generation > 0 && s.generation != generation
	effect := changed || s.added != added || s.flash != flash || s.generation != generation
	if changed {
		s.setRow(row)
	}
	s.added, s.flash, s.generation = added, flash, generation
	if !effect {
		return
	}
	s.started = time.Time{}
	if !reduced && (flash || navigated) && (changed || added || navigated) {
		s.started = now
	}
}

func (s *inspectorPulseState) paint(c *ui.Context, rowElement ui.Element, row session.InspectorRecord, flash bool, colors theme.Colors) {
	now := c.Now()
	arrival := s.arrivals[row.Key]
	added := !arrival.IsZero() && now.Sub(arrival) < inspectorPulseDuration
	generation := uint64(0)
	if s.revealKey == row.Key {
		generation = s.revealGeneration
	}
	if s.mounted == nil {
		s.mounted = map[string]*inspectorRowPulse{}
	}
	local := s.mounted[row.Key]
	if local == nil {
		local = &inspectorRowPulse{}
		local.setRow(row)
		s.mounted[row.Key] = local
	}
	local.lastPaint = s.paintGeneration
	local.update(row, added, flash, c.Preferences().ReduceMotion, generation, now)
	if local.started.IsZero() || now.Sub(local.started) >= inspectorPulseDuration || c.Preferences().ReduceMotion {
		return
	}
	// Draw, rather than rebuilding the hierarchy each animation frame. At expiry
	// the next build restores the row's ordinary hover/selection background.
	start := local.started
	color := theme.Color(colors.BubbleHighlight)
	rowElement.Background(ui.Transparent).Draw(func(p *ui.Painter, r ui.Rect) {
		elapsed := p.Now().Sub(start)
		if elapsed >= inspectorPulseDuration {
			return
		}
		t := max(float32(0), float32(elapsed)/float32(inspectorPulseDuration))
		p.Fill(r, color.Alpha(1-t), 0)
		p.AnimationFrame()
	})
	c.After(inspectorPulseDuration - now.Sub(start))
}
