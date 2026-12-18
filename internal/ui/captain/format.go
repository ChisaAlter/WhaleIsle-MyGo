package captain

import (
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/design"
)

// statusOrder is the overview grouping order; done/canceled collapse by
// default, mirroring the prototype's 推进中/自动搞定/已计划 groups.
var overviewGroups = []struct {
	id       string
	statuses []string
}{
	{"needs", []string{StatusNeedsYou}},
	{"active", []string{StatusWorking}},
	{"planned", []string{StatusPlanned, StatusWaiting}},
	{"done", []string{StatusDone}},
	{"canceled", []string{StatusCanceled}},
}

func statusLabel(status string) string {
	switch status {
	case StatusPlanned:
		return tr("status.planned")
	case StatusWorking:
		return tr("status.working")
	case StatusNeedsYou:
		return tr("status.needs_you")
	case StatusWaiting:
		return tr("status.waiting")
	case StatusDone:
		return tr("status.done")
	case StatusCanceled:
		return tr("status.canceled")
	}
	return status
}

// statusColor is the semantic ink of one status badge, all design tokens.
func statusColor(t *design.Tokens, status string) ui.Color {
	switch status {
	case StatusNeedsYou:
		return t.WarningForeground
	case StatusWorking:
		return t.InfoForeground
	case StatusWaiting:
		return t.WarningForeground
	case StatusDone:
		return t.SuccessForeground
	case StatusCanceled:
		return t.MutedForeground
	}
	return t.MutedForeground
}

// relTime renders a compact relative time like the prototype's
// "26 分钟前"; future times render as the absolute clock time.
func relTime(now, at int64) string {
	if at <= 0 {
		return ""
	}
	diff := now - at
	switch {
	case diff < 60*1000:
		return tr("time.justNow")
	case diff < time.Hour.Milliseconds():
		return tr("time.minutesAgo", "{n}", strconv.FormatInt(diff/(60*1000), 10))
	case diff < 24*time.Hour.Milliseconds():
		return tr("time.hoursAgo", "{n}", strconv.FormatInt(diff/(60*60*1000), 10))
	case diff < 30*24*time.Hour.Milliseconds():
		return tr("time.daysAgo", "{n}", strconv.FormatInt(diff/(24*60*60*1000), 10))
	}
	return clockTime(at)
}

// clockTime renders "01-02 15:04" in local time for wait-until stamps.
func clockTime(at int64) string {
	if at <= 0 {
		return ""
	}
	return time.UnixMilli(at).Local().Format("01-02 15:04")
}

// waitActive reports whether the item's waiting period still blocks
// acceptance at now, the Go module's open_work_blocking rule.
func waitActive(it Item, now int64) bool {
	return it.Status == StatusWaiting && it.WaitUntil > now
}

// acceptBlockReason returns the catalog key + params of the reason acceptance
// is disabled, or "" when the owner may accept. Prerequisite blocking wins,
// mirroring the service's evaluation order in owner_accept.
func acceptBlockReason(it Item, now int64) (key, ref, when string) {
	if len(it.OpenPrerequisites) > 0 {
		return "blocked.prereq", it.OpenPrerequisites[0], ""
	}
	if waitActive(it, now) {
		return "blocked.wait", "", clockTime(it.WaitUntil)
	}
	return "", "", ""
}

func acceptBlockText(it Item, now int64) string {
	key, ref, when := acceptBlockReason(it, now)
	switch key {
	case "blocked.prereq":
		return tr(key, "{ref}", ref)
	case "blocked.wait":
		return tr(key, "{time}", when)
	}
	return ""
}

// openItem reports whether the item is in the open set.
func openItem(it Item) bool {
	switch it.Status {
	case StatusPlanned, StatusWorking, StatusNeedsYou, StatusWaiting:
		return true
	}
	return false
}

// monogram is the avatar initial: the first non-space rune of the name,
// matching the sidebar account monogram.
func monogram(name string) string {
	for _, r := range name {
		if r != ' ' {
			return string(r)
		}
	}
	return ""
}
