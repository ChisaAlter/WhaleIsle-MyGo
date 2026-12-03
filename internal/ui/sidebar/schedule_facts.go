package sidebar

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/egoist/mygo/ui"
	schedstore "whaleisle/internal/store/schedule"
)

func sessionScheduleMark(c *ui.Context, count int, ink ui.Color) {
	mark := ui.Box(c).Label(fmt.Sprintf(workspaceText("%d 个自动化任务", "%d scheduled tasks"), count)).Size(16, 20).Shrink(0).Center()
	// Clickable but not focusable: pressing the passive mark consumes the
	// pointer event and never activates the Session through its parent row.
	_ = mark.Clicked()
	mark.Children(func() {
		ui.Icon(c, sessionHoverTaskClockArtwork).Size(14, 14).TextColor(ink).Role(ui.RoleNone)
	})
}

func orderSchedulePreview(rows []schedstore.Entry, now time.Time) []schedstore.Entry {
	ordered := append([]schedstore.Entry(nil), rows...)
	sort.SliceStable(ordered, func(i, j int) bool {
		left, le := time.Parse(time.RFC3339Nano, ordered[i].ScheduledAt)
		right, re := time.Parse(time.RFC3339Nano, ordered[j].ScheduledAt)
		leftOverdue, rightOverdue := le == nil && !left.After(now), re == nil && !right.After(now)
		if leftOverdue != rightOverdue {
			return leftOverdue
		}
		return le == nil && re == nil && left.Before(right)
	})
	return ordered
}

func schedulePreviewTiming(row schedstore.Entry, now time.Time) string {
	absolute, relative := schedulePreviewParts(row, now)
	return absolute + " " + relative
}

func schedulePreviewParts(row schedstore.Entry, now time.Time) (absolute, relative string) {
	at, err := time.Parse(time.RFC3339Nano, row.ScheduledAt)
	if err != nil {
		return row.ScheduledAt, "(" + workspaceText("下次运行时间不可用", "Next run unavailable") + ")"
	}
	local := at.In(time.Local)
	absolute = workspaceText(fmt.Sprintf("%d月%d日 %s", int(local.Month()), local.Day(), local.Format("15:04")), local.Format("Jan 2, 2006, 15:04"))
	difference := at.Sub(now).Seconds()
	relative = workspaceText("现在到期", "Due now")
	if difference != 0 {
		for _, unit := range []struct {
			seconds float64
			zh, en  string
		}{{86400, "天", "day"}, {3600, "小时", "hour"}, {60, "分钟", "minute"}, {1, "秒", "second"}} {
			if math.Abs(difference) < unit.seconds && unit.seconds != 1 {
				continue
			}
			value := math.Floor(math.Abs(difference) / unit.seconds)
			if difference > 0 {
				value = math.Ceil(math.Abs(difference) / unit.seconds)
			}
			value = math.Max(1, value)
			name := unit.en
			if value != 1 {
				name += "s"
			}
			if difference > 0 {
				relative = fmt.Sprintf(workspaceText("%.0f%s后", "in %.0f %s"), value, workspaceText(unit.zh, name))
			} else {
				relative = fmt.Sprintf(workspaceText("已逾期 %.0f%s", "%.0f %s overdue"), value, workspaceText(unit.zh, name))
			}
			break
		}
	}
	return absolute, "(" + relative + ")"
}
