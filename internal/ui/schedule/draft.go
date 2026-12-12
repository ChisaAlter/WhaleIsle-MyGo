package schedule

import (
	"bytes"
	"strconv"
	"strings"
	"time"

	schedstore "whaleisle/internal/store/schedule"
)

// chooseKind restores the committed rule when returning to its kind. Clock
// choices carry the shown time/zone; weekday choices survive those detours.
func (d *taskDraft) chooseKind(kind string) {
	if kind == d.Kind {
		return
	}
	base := newTaskDraft(d.row)
	date, clock := base.wallClock()
	before := d.Kind
	if before == "at" || before == anchoredRRuleKind {
		date, clock = d.wallClock()
	}
	zone, days := d.Zone, d.Weekdays
	if before == "daily" || before == "weekly" || before == monthlyKind {
		clock = d.Clock
	}
	seed := d.At
	raw := d.RRule
	if kind == rawRRuleKind && (d.timingDirty() || raw == "") {
		if before == monthlyKind {
			if generated, err := d.monthlyRecurrence(time.Now()); err == nil {
				raw = generated
			}
		} else if before == anchoredRRuleKind {
			if generated, err := d.anchoredRecurrence(); err == nil {
				raw = generated
			}
		}
	}
	if kind == base.Kind {
		d.At, d.Seconds, d.Clock, d.Expression = base.At, base.Seconds, base.Clock, base.Expression
		d.Zone = base.Zone
	} else {
		d.At, d.Seconds, d.Clock = base.At, "3600", clock
		d.Zone = zone
		hour, _ := strconv.Atoi(clock[:2])
		minute, _ := strconv.Atoi(clock[3:5])
		d.Expression = cronShape{kind: "daily", hour: hour, minute: minute}.expression()
	}
	if kind == "daily" || kind == "weekly" {
		if kind != base.Kind && (d.Kind == "daily" || d.Kind == "weekly") {
			d.Clock, d.Zone = clock, zone
		}
	}
	if days == "" {
		if base.Weekdays != "" {
			days = base.Weekdays
		} else {
			instant, _ := time.Parse("2006-01-02", date)
			day := int(instant.Weekday())
			if day == 0 {
				day = 7
			}
			days = strconv.Itoa(day)
		}
	}
	if kind == monthlyKind {
		if base.Kind == monthlyKind {
			d.MonthInterval, d.MonthDay = base.MonthInterval, base.MonthDay
		} else {
			start, _ := time.Parse("2006-01-02", date)
			if d.MonthDay == "" {
				d.MonthDay = strconv.Itoa(max(1, start.Day()))
			}
			if d.MonthInterval == "" {
				d.MonthInterval = "1"
			}
			d.Clock = strings.SplitN(clock, ".", 2)[0]
		}
	}
	if kind == anchoredRRuleKind {
		if base.Kind == anchoredRRuleKind {
			d.AnchorUnit, d.AnchorInterval, days = base.AnchorUnit, base.AnchorInterval, base.Weekdays
		} else {
			d.AnchorUnit, d.AnchorInterval = "DAILY", "1"
			if before == "weekly" {
				d.AnchorUnit = "WEEKLY"
			}
			zone := d.Zone
			if zone == "" {
				zone = systemScheduleZone()
			}
			_ = d.pickWallClock(date, clock, zone)
		}
	} else if d.row.ID == "" && seed != "" {
		d.At = seed
	}
	if kind == rawRRuleKind {
		d.RRule = raw
	}
	d.Weekdays = strings.TrimSpace(days)
	d.Kind, d.picker = kind, timingPickerState{}
}

// rebase adopts a refreshed CAS record while preserving fields edited locally.
// A staged rule-kind switch keeps its full timing; untouched timing follows the
// Host. An ended task becomes read-only and cannot retain a misleading draft.
func (d *taskDraft) rebase(row schedstore.Entry) {
	if bytes.Equal(d.row.Raw, row.Raw) && d.row.Status == row.Status {
		return
	}
	latest := newTaskDraft(row)
	if row.Status == "inactive" {
		*d = *latest
		return
	}
	base := newTaskDraft(d.row)
	if d.timingDirty() && d.storedRRule != latest.storedRRule && (d.storedRRule != "" || latest.storedRRule != "") {
		d.ruleConflict = true
	}
	if !d.destinationDirty() {
		d.destination = latest.destination
	}
	if strings.TrimSpace(d.Title) == strings.TrimSpace(base.Title) {
		d.Title = latest.Title
	}
	if strings.TrimSpace(d.Prompt) == strings.TrimSpace(base.Prompt) {
		d.Prompt = latest.Prompt
	}
	dirtyTiming := d.timingKey() != d.initialTiming
	if !dirtyTiming {
		d.Kind, d.At, d.Seconds = latest.Kind, latest.At, latest.Seconds
		d.Clock, d.Zone, d.Weekdays, d.Expression = latest.Clock, latest.Zone, latest.Weekdays, latest.Expression
		d.MonthInterval, d.MonthDay, d.RRule = latest.MonthInterval, latest.MonthDay, latest.RRule
		d.AnchorUnit, d.AnchorInterval = latest.AnchorUnit, latest.AnchorInterval
	} else if d.Kind == base.Kind && latest.Kind == base.Kind {
		for _, fields := range []struct {
			shown      *string
			old, fresh string
		}{
			{&d.At, base.At, latest.At},
			{&d.Seconds, base.Seconds, latest.Seconds},
			{&d.Clock, base.Clock, latest.Clock},
			{&d.Zone, base.Zone, latest.Zone},
			{&d.Weekdays, base.Weekdays, latest.Weekdays},
			{&d.Expression, base.Expression, latest.Expression},
			{&d.MonthInterval, base.MonthInterval, latest.MonthInterval},
			{&d.MonthDay, base.MonthDay, latest.MonthDay},
			{&d.RRule, base.RRule, latest.RRule},
			{&d.AnchorUnit, base.AnchorUnit, latest.AnchorUnit},
			{&d.AnchorInterval, base.AnchorInterval, latest.AnchorInterval},
		} {
			if *fields.shown == fields.old {
				*fields.shown = fields.fresh
			}
		}
	}
	d.row = row
	d.storedRRule = latest.storedRRule
	d.initialTiming = latest.timingKey()
}

func (d *taskDraft) destinationDirty() bool {
	return d.destination.key() != storedDestination(d.row.Target).key()
}

func taskKey(row schedstore.Entry) string {
	return row.Origin + "/" + row.SessionID + "/" + row.ID
}
