package schedule

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/pagekit"
)

const (
	monthlyKind     = "monthly"
	rawRRuleKind    = "rrule"
	rruleWallFormat = "20060102T150405"
	// The Host's positive safe integer restriction (not a client scheduling limit).
	maxMonthlyInterval = 9007199254740991
)

var rruleStart = regexp.MustCompile(`^DTSTART(?:(;TZID=([^:;]+))?):([0-9]{8}T[0-9]{6})(Z?)$`)
var decimalRuleField = regexp.MustCompile(`^[0-9]+$`)

// Two authored lines, nothing executable. The Host owns validity, period
// bounds, DST, exhaustion, and occurrence computation; the editor does not
// try to reproduce the recurrence parser or rewrite stored RRULEs.
func rruleLines(value string) []string {
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func authoredRRule(value string) (string, error) {
	lines := rruleLines(value)
	var start []string
	if len(lines) > 0 {
		start = rruleStart.FindStringSubmatch(lines[0])
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "RRULE:") || len(lines[1]) == len("RRULE:") ||
		start == nil || (start[2] == "" && start[4] != "Z") || (start[2] != "" && start[4] != "") {
		return "", fmt.Errorf("%s", scheduleText(
			"请输入一行 DTSTART（注明时区或 UTC 的 Z 后缀）及一行 RRULE。具体规则由 Host 校验。",
			"Enter one DTSTART line (with a time zone or a UTC Z suffix) and one RRULE line. The Host validates the rule."))
	}
	return strings.Join(lines, "\n"), nil
}

type monthlyRuleShape struct {
	day, interval, zone, clock string
}

// Only the exact supported clamp-to-month-end preset becomes guided UI.
// Any additional filter or finite bound keeps the original text in Advanced.
func parseGuidedMonthly(value string) (monthlyRuleShape, bool) {
	lines := rruleLines(value)
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "RRULE:") {
		return monthlyRuleShape{}, false
	}
	start := rruleStart.FindStringSubmatch(lines[0])
	if start == nil || (start[2] == "" && start[4] != "Z") || (start[2] != "" && start[4] != "") {
		return monthlyRuleShape{}, false
	}
	t, err := time.Parse(rruleWallFormat, start[3])
	if err != nil {
		return monthlyRuleShape{}, false
	}
	zone := start[2]
	if zone == "" {
		zone = "UTC"
	}
	if _, err = time.LoadLocation(zone); err != nil {
		return monthlyRuleShape{}, false
	}
	rule := map[string]string{}
	for _, field := range strings.Split(strings.TrimPrefix(lines[1], "RRULE:"), ";") {
		key, val, ok := strings.Cut(field, "=")
		if !ok || val == "" || rule[key] != "" {
			return monthlyRuleShape{}, false
		}
		switch key {
		case "FREQ", "INTERVAL", "BYMONTHDAY", "BYSETPOS", "BYHOUR", "BYMINUTE", "BYSECOND":
			rule[key] = val
		default:
			return monthlyRuleShape{}, false
		}
	}
	if rule["FREQ"] != "MONTHLY" || rule["BYSETPOS"] != "1" {
		return monthlyRuleShape{}, false
	}
	selected, last, ok := strings.Cut(rule["BYMONTHDAY"], ",")
	n, validDay := monthlyNumber(selected, 31)
	if !ok || !validDay || last != "-1" {
		return monthlyRuleShape{}, false
	}
	interval := rule["INTERVAL"]
	if interval == "" {
		interval = "1"
	}
	i, ok := monthlyNumber(interval, maxMonthlyInterval)
	if !ok {
		return monthlyRuleShape{}, false
	}
	clock := t.Format("15:04:05")
	if rule["BYHOUR"] != "" || rule["BYMINUTE"] != "" || rule["BYSECOND"] != "" {
		values := [3]int{}
		for i, key := range []string{"BYHOUR", "BYMINUTE", "BYSECOND"} {
			val, err := strconv.Atoi(rule[key])
			if err != nil || !decimalRuleField.MatchString(rule[key]) || val < 0 || (i == 0 && val > 23) || val > 59 {
				return monthlyRuleShape{}, false
			}
			values[i] = val
		}
		clock = fmt.Sprintf("%02d:%02d:%02d", values[0], values[1], values[2])
	}
	return monthlyRuleShape{day: strconv.FormatInt(n, 10), interval: strconv.FormatInt(i, 10), zone: zone, clock: clock}, true
}

func monthlyNumber(value string, max int64) (int64, bool) {
	value = strings.TrimSpace(value)
	if !decimalRuleField.MatchString(value) {
		return 0, false
	}
	n, err := strconv.ParseInt(value, 10, 64)
	return n, err == nil && n >= 1 && n <= max
}

// Match Wisle's monthly preset and its current-period probe on edits.
// Explicit time fields on edits keep the local clock even when DTSTART is
// anchored at acceptance time. No next occurrence is calculated here.
func (d *taskDraft) monthlyRecurrence(now time.Time) (string, error) {
	interval, iok := monthlyNumber(d.MonthInterval, maxMonthlyInterval)
	day, dok := monthlyNumber(d.MonthDay, 31)
	if !iok || !dok {
		return "", fmt.Errorf("%s", scheduleText("请输入有效的月份间隔，以及 1 到 31 日之间的日期。", "Enter a positive month interval and a day from 1 to 31."))
	}
	loc, err := time.LoadLocation(d.Zone)
	clock, clockErr := time.Parse("15:04:05", d.Clock)
	if err != nil || clockErr != nil {
		return "", fmt.Errorf("%s", scheduleText("请选择有效的时区和时间。", "Choose a valid time zone and clock time."))
	}
	rule := fmt.Sprintf("FREQ=MONTHLY;INTERVAL=%d;BYMONTHDAY=%d,-1;BYSETPOS=1", interval, day)
	start := now.In(loc).Format(rruleWallFormat)
	if d.row.ID != "" {
		rule += fmt.Sprintf(";BYHOUR=%d;BYMINUTE=%d;BYSECOND=%d", clock.Hour(), clock.Minute(), clock.Second())
	} else {
		seed, err := time.Parse(time.RFC3339Nano, d.At)
		if err != nil {
			seed = now
		}
		start = seed.In(loc).Format("20060102") + "T" + clock.Format("150405")
	}
	return "DTSTART;TZID=" + d.Zone + ":" + start + "\nRRULE:" + rule, nil
}

func (p *Panel) monthlyEditor(c *ui.Context, d *taskDraft) {
	for _, field := range []struct {
		key, label string
		value      *string
	}{
		{"interval", scheduleText("月份间隔", "Month interval"), &d.MonthInterval},
		{"day", scheduleText("每月日期", "Day of month"), &d.MonthDay},
	} {
		scheduleRuleRow(c, field.label, false, func() {
			ui.Box(c).Width(design.Sp(20)).Children(func() {
				coss.Input(c, field.value, coss.InputOptions{Key: "schedule-monthly-" + field.key, Label: field.label, Size: coss.InputSM}).TextAlign(ui.Center)
			})
		})
	}
	pagekit.Caption(c, scheduleText("当月没有所选日期时，在当月的最后一天运行。", "In shorter months, this runs on the last day.")).FillWidth()
	clockPicker(c, &d.picker.clock, d.Clock, true, func(value string) {
		// RRULE clocks have second precision.
		d.Clock = strings.SplitN(value, ".", 2)[0]
	})
	p.zonePicker(c, d)
}

func rawRRuleEditor(c *ui.Context, d *taskDraft) {
	label := scheduleText("RRULE 周期规则", "RRULE recurrence")
	ui.Column(c.Key("schedule-rrule-editor")).FillWidth().MinWidth(0).Gap(design.Sp(2)).Children(func() {
		pagekit.Caption(c, scheduleText("编辑 DTSTART 和 RRULE 两行。只有保存会改变规则；运行计划由 Host 校验。", "Edit the DTSTART and RRULE lines. The rule changes only when saved and is validated by the Host.")).FillWidth()
		if coss.Textarea(c, &d.RRule, coss.TextareaOptions{
			Key: "schedule-rrule-input", Label: label, MaxLines: 8,
			Placeholder: "DTSTART:20300101T090000Z\nRRULE:FREQ=MONTHLY;BYMONTHDAY=15",
		}).Changed() {
			d.RRule = strings.ReplaceAll(d.RRule, "\r\n", "\n")
		}
	})
}
