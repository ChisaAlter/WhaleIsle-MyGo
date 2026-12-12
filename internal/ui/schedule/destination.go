package schedule

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/ui/pagekit"
)

// DeliveryLocation is a registered directory on the same authenticated Host,
// not a path typed into the schedule form.
type DeliveryLocation struct {
	ID, Path, Title string
}

type destinationDraft struct {
	kind, session, cwd string
}

func storedDestination(target schedstore.DeliveryTarget) destinationDraft {
	if target.Kind == "session" {
		return destinationDraft{kind: target.Kind, session: target.SessionID}
	}
	return destinationDraft{kind: target.Kind, cwd: target.Create.CWD}
}

func (d destinationDraft) key() string {
	if d.kind == "session" {
		return d.kind + "\x00" + d.session
	}
	return d.kind + "\x00" + d.cwd
}

func (d destinationDraft) request(m Model, original schedstore.DeliveryTarget) (schedstore.ScheduleDestination, error) {
	target := schedstore.ScheduleDestination{Kind: d.kind}
	if d.kind == "session" {
		if !validDeliverySession(m, d.session) {
			return target, fmt.Errorf("%s", scheduleText("请选择当前可用且未归档的会话。", "Choose a current, available session that is not archived."))
		}
		target.SessionID = d.session
		return target, nil
	}
	if d.kind != "new" && d.kind != "new_once" {
		return target, fmt.Errorf("%s", scheduleText("请选择投递目标。", "Choose a delivery destination."))
	}
	if d.cwd != "" {
		current := false
		for _, loc := range m.DeliveryLocations {
			if loc.Path == d.cwd && m.ValidateDeliveryLocation != nil && m.ValidateDeliveryLocation(loc.ID, loc.Path) {
				current = true
				break
			}
		}
		if !current {
			return target, fmt.Errorf("%s", scheduleText("投递工作区已不在当前 Host 的可用目录中；请重新选择。", "This delivery workspace is no longer available on the current Host. Choose it again."))
		}
		target.Create = &schedstore.NewSessionLocation{CWD: d.cwd}
	}
	if original.Kind != "session" && d.cwd == original.Create.CWD && original.Create.AgentPreset != "" {
		if target.Create == nil {
			target.Create = &schedstore.NewSessionLocation{}
		}
		target.Create.AgentPreset = original.Create.AgentPreset
	}
	return target, nil
}

func scheduleLocationOptions(m Model) []scheduleChoiceOption {
	out := []scheduleChoiceOption{{"", scheduleText("Host 默认工作目录", "Host default working directory")}}
	seen := map[string]bool{}
	for _, loc := range m.DeliveryLocations {
		if loc.ID == "" || loc.Path == "" || seen[loc.Path] {
			continue
		}
		seen[loc.Path] = true
		label := strings.TrimSpace(loc.Title)
		if label == "" {
			label = loc.Path
		} else if label != loc.Path {
			label += " · " + loc.Path
		}
		out = append(out, scheduleChoiceOption{loc.Path, label})
	}
	sort.Slice(out[1:], func(i, j int) bool { return out[i+1].Label < out[j+1].Label })
	return out
}

func (p *Panel) destinationFields(c *ui.Context, m Model, snap schedstore.ViewState, d *destinationDraft, key string, editable bool) {
	ui.Column(c.Key("schedule-destination-fields-" + key)).FillWidth().Disabled(!editable).Children(func() {
		if scheduleChoice(c, "schedule-"+key+"-destination", scheduleText("投递目标", "Delivery destination"), &d.kind, []scheduleChoiceOption{
			{"session", scheduleDestinationLabel(m, "session", "")},
			{"new_once", scheduleDestinationLabel(m, "new_once", "")},
			{"new", scheduleDestinationLabel(m, "new", "")},
		}) && d.kind == "new" {
			m.Store.RequestDeliveryLimit()
		}
		if d.kind == "session" {
			scheduleChoice(c, "schedule-"+key+"-existing", scheduleText("已有会话", "Existing session"), &d.session, scheduleSessionOptions(m))
		} else {
			scheduleChoice(c, "schedule-"+key+"-workspace", scheduleText("新会话工作目录", "New session workspace"), &d.cwd, scheduleLocationOptions(m))
		}
	})
	if d.kind == "new" && key != "create" {
		if snap.DeliveryLimitSeconds != 0 || snap.DeliveryLimitLoading || snap.DeliveryLimitFailed {
			deliveryLimit(c, snap)
		} else {
			pagekit.Caption(c, scheduleText("实际投递间隔由 Host 控制。", "Delivery spacing follows the Host's policy.")).FillWidth()
		}
	}
}
