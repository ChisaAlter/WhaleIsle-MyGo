package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/pagekit"
)

// Daily/weekly legacy timing remains available. This choice instead lets
// the user see and choose an explicit calendar anchor for an RFC recurrence.
const anchoredRRuleKind = "anchored-rrule"

var anchorWeekdays = [7]string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}

type anchoredRuleShape struct{ unit, interval, at, zone, weekdays string }

func anchoredUnit(unit string) bool {
	switch unit {
	case "MINUTELY", "HOURLY", "DAILY", "WEEKLY":
		return true
	}
	return false
}

// Reopen only the exact subset represented by the controls. Additional
// filters, recurrence bounds or a different BYHOUR clock remain in Custom.
func parseAnchoredRRule(value string) (anchoredRuleShape, bool) {
	lines := rruleLines(value)
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "RRULE:") {
		return anchoredRuleShape{}, false
	}
	start := rruleStart.FindStringSubmatch(lines[0])
	if start == nil || (start[2] == "") == (start[4] == "") {
		return anchoredRuleShape{}, false
	}
	shape := anchoredRuleShape{zone: start[2], interval: "1"}
	if shape.zone == "" {
		shape.zone = "UTC"
	}
	loc, err := time.LoadLocation(shape.zone)
	if err != nil {
		return anchoredRuleShape{}, false
	}
	wall, err := time.ParseInLocation(rruleWallFormat, start[3], loc)
	if err != nil || wall.Format(rruleWallFormat) != start[3] {
		return anchoredRuleShape{}, false
	}
	shape.at = wall.Format(time.RFC3339)
	fields := map[string]string{}
	for _, field := range strings.Split(strings.TrimPrefix(lines[1], "RRULE:"), ";") {
		key, val, ok := strings.Cut(field, "=")
		if !ok || val == "" || fields[key] != "" {
			return anchoredRuleShape{}, false
		}
		switch key {
		case "FREQ", "INTERVAL", "BYDAY", "BYHOUR", "BYMINUTE":
			fields[key] = val
		default:
			return anchoredRuleShape{}, false
		}
	}
	shape.unit = fields["FREQ"]
	if !anchoredUnit(shape.unit) {
		return anchoredRuleShape{}, false
	}
	if value := fields["INTERVAL"]; value != "" {
		n, ok := monthlyNumber(value, maxMonthlyInterval)
		if !ok {
			return anchoredRuleShape{}, false
		}
		shape.interval = strconv.FormatInt(n, 10)
	}
	if fields["BYHOUR"] != "" || fields["BYMINUTE"] != "" {
		// The reference daily preset explicitly repeats the DTSTART clock.
		// If a selector differs, the source cannot safely round-trip here.
		hour, he := strconv.Atoi(fields["BYHOUR"])
		minute, me := strconv.Atoi(fields["BYMINUTE"])
		if shape.unit != "DAILY" || he != nil || me != nil || hour != wall.Hour() || minute != wall.Minute() {
			return anchoredRuleShape{}, false
		}
	}
	if shape.unit != "WEEKLY" {
		return shape, fields["BYDAY"] == ""
	}
	if fields["BYDAY"] == "" {
		shape.weekdays = strconv.Itoa(isoScheduleWeekday(wall))
		return shape, true
	}
	var days []string
	seen := [7]bool{}
	for _, code := range strings.Split(fields["BYDAY"], ",") {
		for i := range anchorWeekdays {
			if code != anchorWeekdays[i] || seen[i] {
				continue
			}
			days = append(days, strconv.Itoa(i+1))
			seen[i] = true
			break
		}
	}
	if len(days) != len(strings.Split(fields["BYDAY"], ",")) {
		return anchoredRuleShape{}, false
	}
	shape.weekdays = strings.Join(days, ",")
	return shape, true
}

func isoScheduleWeekday(t time.Time) int {
	if t.Weekday() == time.Sunday {
		return 7
	}
	return int(t.Weekday())
}

func (d *taskDraft) anchoredRecurrence() (string, error) {
	unit := d.AnchorUnit
	interval, ok := monthlyNumber(d.AnchorInterval, maxMonthlyInterval)
	if !anchoredUnit(unit) || !ok {
		return "", fmt.Errorf("%s", scheduleText("请选择有效的周期单位和正数间隔。", "Choose a recurrence unit and a positive interval."))
	}
	loc, zoneErr := time.LoadLocation(d.Zone)
	instant, dateErr := time.Parse(time.RFC3339Nano, d.At)
	if zoneErr != nil || dateErr != nil {
		return "", fmt.Errorf("%s", scheduleText("请选择有效的起始日期、时间和时区。", "Choose a valid start date, time, and time zone."))
	}
	local := instant.In(loc)
	if local.Year() < 1 || local.Year() > 9999 {
		return "", fmt.Errorf("%s", scheduleText("请选择有效的起始日期、时间和时区。", "Choose a valid start date, time, and time zone."))
	}
	rule := fmt.Sprintf("FREQ=%s;INTERVAL=%d", unit, interval)
	if unit == "WEEKLY" {
		days := []string{}
		seen := [7]bool{}
		for _, part := range strings.Split(d.Weekdays, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil || n < 1 || n > 7 || seen[n-1] {
				return "", fmt.Errorf("%s", scheduleText("请至少选择一个星期，且不要重复。", "Choose at least one weekday without duplicates."))
			}
			seen[n-1] = true
			days = append(days, anchorWeekdays[n-1])
		}
		rule += ";BYDAY=" + strings.Join(days, ",")
	}
	return "DTSTART;TZID=" + d.Zone + ":" + local.Format(rruleWallFormat) + "\nRRULE:" + rule, nil
}

func (p *Panel) anchoredEditor(c *ui.Context, d *taskDraft) {
	unit := d.AnchorUnit
	if scheduleChoice(c, "schedule-anchor-unit", scheduleText("周期单位", "Recurrence unit"), &unit, []scheduleChoiceOption{
		{"MINUTELY", scheduleText("分钟", "Minutes")},
		{"HOURLY", scheduleText("小时", "Hours")},
		{"DAILY", scheduleText("天", "Days")},
		{"WEEKLY", scheduleText("周", "Weeks")},
	}) {
		d.AnchorUnit = unit
	}
	label := scheduleText("重复间隔", "Recurrence interval")
	scheduleRuleRow(c, label, false, func() {
		ui.Box(c).Width(design.Sp(20)).Children(func() {
			coss.Input(c, &d.AnchorInterval, coss.InputOptions{Key: "schedule-anchor-interval", Label: label, Size: coss.InputSM}).TextAlign(ui.Center)
		})
	})
	if d.AnchorUnit == "WEEKLY" {
		var days []int
		for _, value := range strings.Split(d.Weekdays, ",") {
			if n, err := strconv.Atoi(value); err == nil {
				days = append(days, n)
			}
		}
		scheduleRuleRow(c, scheduleText("星期", "Weekdays"), false, func() {
			ui.Column(c).MinWidth(0).MaxWidthPercent(80).Children(func() {
				dayPills(c, days, 7, func(values []int) {
					var parts []string
					for _, n := range values {
						parts = append(parts, strconv.Itoa(n))
					}
					d.Weekdays = strings.Join(parts, ",")
				})
			})
		})
	}
	pagekit.Caption(c, scheduleText("从所选日期和时间起，按该时区计算重复。实际运行由 Host 决定。", "Repeat from the selected date and time in this time zone. The Host determines actual runs.")).FillWidth()
	p.datePicker(c, d)
	date, clock := d.wallClock()
	clockPicker(c, &d.picker.clock, clock, true, func(value string) {
		_ = d.pickWallClock(date, value, d.Zone)
	})
	p.zonePicker(c, d)
}
