package bots

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// schedule.go ports schedule.js: the Hermes-compatible routine schedule
// vocabulary — `every <n>m/h/d` interval shorthand, bare `<n>m/h/d` once
// shorthand, and five-field cron expressions evaluated in the routine's
// timezone. The cron evaluator covers the standard vocabulary cron-parser
// accepts with strict:false for five fields: *, lists, ranges, steps and
// month/weekday names, with the dom/dow OR rule.

const (
	maxIntervalMinutes = 525_600
	maxScheduleLen     = 200
)

// RoutineSchedule is the normalized result of NormalizeRoutineSchedule.
type RoutineSchedule struct {
	Schedule        string `json:"schedule"`
	Timezone        string `json:"timezone"`
	Kind            string `json:"kind"` // interval | once | cron
	IntervalMinutes int    `json:"intervalMinutes"`
}

var shorthandRe = regexp.MustCompile(`^(every\s+)?(\d+)([mhd])$`)

// NormalizeRoutineSchedule mirrors normalizeRoutineSchedule (schedule.js:27):
// interval/once shorthands and 5-field cron validation with timezone.
func NormalizeRoutineSchedule(value string, intervalMinutes int, hasInterval bool, zone string) (RoutineSchedule, error) {
	text := strings.TrimSpace(value)
	if text == "" && hasInterval && (intervalMinutes < 1 || intervalMinutes > maxIntervalMinutes) {
		return RoutineSchedule{}, fmt.Errorf("Routine interval is out of range.")
	}
	raw := text
	if raw == "" && hasInterval && intervalMinutes >= 1 {
		raw = fmt.Sprintf("every %dm", intervalMinutes)
	}
	if raw == "" || len(raw) > maxScheduleLen || strings.ContainsRune(raw, 0) {
		return RoutineSchedule{}, fmt.Errorf("Invalid routine schedule.")
	}
	tz, err := normalizeTimezone(zone)
	if err != nil {
		return RoutineSchedule{}, err
	}
	if match := shorthandRe.FindStringSubmatch(strings.ToLower(raw)); match != nil {
		amount, _ := strconv.Atoi(match[2])
		unit := match[3]
		minutes := amount
		switch unit {
		case "h":
			minutes = amount * 60
		case "d":
			minutes = amount * 60 * 24
		}
		if amount < 1 || minutes > maxIntervalMinutes {
			return RoutineSchedule{}, fmt.Errorf("Routine interval is out of range.")
		}
		schedule := fmt.Sprintf("%d%s", amount, unit)
		kind := "once"
		if match[1] != "" {
			schedule = "every " + schedule
			kind = "interval"
		}
		return RoutineSchedule{Schedule: schedule, Timezone: tz, Kind: kind, IntervalMinutes: minutes}, nil
	}
	if len(strings.Fields(raw)) != 5 {
		return RoutineSchedule{}, fmt.Errorf("Advanced schedules must use a five-field cron expression.")
	}
	if _, err := parseCron(raw); err != nil {
		return RoutineSchedule{}, fmt.Errorf("Invalid cron schedule: %s", err)
	}
	return RoutineSchedule{Schedule: raw, Timezone: tz, Kind: "cron", IntervalMinutes: 0}, nil
}

func normalizeTimezone(zone string) (string, error) {
	name := strings.TrimSpace(zone)
	if name == "" {
		name = time.Local.String()
	}
	if name == "" {
		name = "UTC"
	}
	if name == "Local" {
		// time.Local.String() is the literal "Local"; keep it loadable.
		return name, nil
	}
	if _, err := time.LoadLocation(name); err != nil {
		return "", fmt.Errorf("Invalid routine timezone.")
	}
	return name, nil
}

func scheduleLocation(zone string) *time.Location {
	if zone == "" || zone == "Local" {
		return time.Local
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return time.UTC
	}
	return loc
}

// NextRoutineRun mirrors nextRoutineRun (schedule.js:60): the first fire
// strictly after the unix-ms timestamp.
func NextRoutineRun(schedule RoutineSchedule, atMs int64) int64 {
	if schedule.Kind == "once" || schedule.Kind == "interval" {
		return atMs + int64(schedule.IntervalMinutes)*60_000
	}
	cron, err := parseCron(schedule.Schedule)
	if err != nil {
		return atMs + 60_000
	}
	loc := scheduleLocation(schedule.Timezone)
	next := cron.nextAfter(time.UnixMilli(atMs).In(loc))
	return next.UnixMilli()
}

// ScheduleFromRoutine mirrors scheduleFromRoutine (schedule.js:68).
func ScheduleFromRoutine(routine Routine) (RoutineSchedule, error) {
	return NormalizeRoutineSchedule(routine.Schedule, routine.IntervalMinutes, routine.IntervalMinutes > 0, routine.Timezone)
}

// RoutineReachedLimit mirrors routineReachedLimit (schedule.js:74).
func RoutineReachedLimit(routine Routine, nextRunCount int) bool {
	maxRuns := routine.MaxRuns
	return maxRuns > 0 && nextRunCount >= maxRuns
}

// MissedRoutine mirrors missedRoutine (schedule.js:84): an enabled routine
// missed runs when it still carries failures or its nextRunAt is more than
// one full interval stale — the fire after nextRunAt is already in the past.
func MissedRoutine(routine Routine, atMs int64) bool {
	if !routine.Enabled {
		return false
	}
	if routine.FailureCount > 0 {
		return true
	}
	next := routine.NextRunAt
	if next <= 0 || next > atMs {
		return false
	}
	schedule, err := ScheduleFromRoutine(routine)
	if err != nil {
		return false
	}
	return NextRoutineRun(schedule, next) <= atMs
}

// --- five-field cron ---------------------------------------------------------

type cronField struct {
	any  bool
	bits uint64 // bit i = value i matches; width depends on the field
}

func (f cronField) has(value int) bool {
	return f.bits&(uint64(1)<<uint(value)) != 0
}

type cronExpr struct {
	minute, hour, dom, month, dow cronField
}

var (
	monthNames = map[string]int{
		"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
		"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
	}
	dowNames = map[string]int{
		"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
	}
)

func parseCronField(field string, min, max int, names map[string]int) (cronField, error) {
	out := cronField{}
	if field == "" {
		return out, fmt.Errorf("empty cron field")
	}
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return out, fmt.Errorf("empty list entry in %q", field)
		}
		step := 1
		rangePart := part
		if slash := strings.Index(part, "/"); slash >= 0 {
			parsed, err := strconv.Atoi(part[slash+1:])
			if err != nil || parsed < 1 {
				return out, fmt.Errorf("invalid step in %q", part)
			}
			step = parsed
			rangePart = part[:slash]
		}
		lo, hi := min, max
		switch {
		case rangePart == "*":
			// full range
		case strings.Contains(rangePart, "-"):
			bounds := strings.SplitN(rangePart, "-", 2)
			var err error
			if lo, err = cronValue(bounds[0], names); err != nil {
				return out, fmt.Errorf("invalid range %q", rangePart)
			}
			if hi, err = cronValue(bounds[1], names); err != nil {
				return out, fmt.Errorf("invalid range %q", rangePart)
			}
		default:
			value, err := cronValue(rangePart, names)
			if err != nil {
				return out, fmt.Errorf("invalid value %q", rangePart)
			}
			lo, hi = value, value
			if strings.Index(part, "/") >= 0 {
				// n/step means n-max with the step.
				hi = max
			}
		}
		if lo < min || hi > max || lo > hi {
			return out, fmt.Errorf("value out of range in %q", part)
		}
		for value := lo; value <= hi; value += step {
			out.bits |= uint64(1) << uint(value)
		}
	}
	if out.bits == 0 {
		return out, fmt.Errorf("field %q matches nothing", field)
	}
	full := uint64(0)
	for value := min; value <= max; value++ {
		full |= uint64(1) << uint(value)
	}
	out.any = out.bits == full
	return out, nil
}

func cronValue(text string, names map[string]int) (int, error) {
	lowered := strings.ToLower(strings.TrimSpace(text))
	if names != nil {
		if value, ok := names[lowered]; ok {
			return value, nil
		}
	}
	return strconv.Atoi(lowered)
}

func parseCron(expr string) (cronExpr, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return cronExpr{}, fmt.Errorf("expected five fields")
	}
	var out cronExpr
	var err error
	if out.minute, err = parseCronField(fields[0], 0, 59, nil); err != nil {
		return out, err
	}
	if out.hour, err = parseCronField(fields[1], 0, 23, nil); err != nil {
		return out, err
	}
	if out.dom, err = parseCronField(fields[2], 1, 31, nil); err != nil {
		return out, err
	}
	if out.month, err = parseCronField(fields[3], 1, 12, monthNames); err != nil {
		return out, err
	}
	if out.dow, err = parseCronField(fields[4], 0, 7, dowNames); err != nil {
		return out, err
	}
	// cron accepts 7 as Sunday like 0.
	if out.dow.bits&(uint64(1)<<7) != 0 {
		out.dow.bits |= uint64(1) << 0
	}
	return out, nil
}

// matches reports whether the civil time matches, applying the standard cron
// dom/dow OR rule: when both are restricted, either match suffices.
func (c cronExpr) matches(t time.Time) bool {
	if !c.minute.has(t.Minute()) || !c.hour.has(t.Hour()) || !c.month.has(int(t.Month())) {
		return false
	}
	domMatch := c.dom.has(t.Day())
	dowMatch := c.dow.has(int(t.Weekday()))
	if c.dom.any || c.dow.any {
		return domMatch && dowMatch
	}
	return domMatch || dowMatch
}

// nextAfter computes the first matching civil time strictly after t. The
// fieldwise increment loop keeps worst cases fast (no minute-by-minute scan)
// and civil-time arithmetic in the location handles DST transitions.
func (c cronExpr) nextAfter(t time.Time) time.Time {
	candidate := t.Truncate(time.Minute).Add(time.Minute)
	limit := candidate.AddDate(5, 0, 0)
	for candidate.Before(limit) {
		switch {
		case !c.month.has(int(candidate.Month())):
			candidate = advanceCivil(candidate,
				time.Date(candidate.Year(), candidate.Month()+1, 1, 0, 0, 0, 0, candidate.Location()),
				24*time.Hour)
		case !c.dayMatches(candidate):
			candidate = advanceCivil(candidate,
				time.Date(candidate.Year(), candidate.Month(), candidate.Day()+1, 0, 0, 0, 0, candidate.Location()),
				24*time.Hour)
		case !c.hour.has(candidate.Hour()):
			candidate = advanceCivil(candidate,
				time.Date(candidate.Year(), candidate.Month(), candidate.Day(), candidate.Hour()+1, 0, 0, 0, candidate.Location()),
				time.Hour)
		case !c.minute.has(candidate.Minute()):
			candidate = candidate.Add(time.Minute)
		default:
			return candidate
		}
	}
	// Practically unreachable for valid five-field expressions.
	return candidate
}

// advanceCivil guards civil-time jumps against DST-gap normalization cycles:
// time.Date maps nonexistent local times backward (spring-forward 02:00 →
// 01:00), which can reproduce the current instant and loop forever. When the
// civil jump fails to move strictly forward in absolute time, fall back to
// duration arithmetic, which always advances.
func advanceCivil(from, jump time.Time, fallback time.Duration) time.Time {
	if jump.After(from) {
		return jump
	}
	return from.Add(fallback)
}

func (c cronExpr) dayMatches(t time.Time) bool {
	domMatch := c.dom.has(t.Day())
	dowMatch := c.dow.has(int(t.Weekday()))
	if c.dom.any || c.dow.any {
		return domMatch && dowMatch
	}
	return domMatch || dowMatch
}
