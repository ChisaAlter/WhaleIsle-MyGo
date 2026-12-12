package interaction

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/interaction"
	"whaleisle/internal/ui/i18n"
)

// Resolve at render time so an already-open request follows a locale change.
// The Host supplies all translations. No dictionary interpolation or external
// translation is applied, and explicitly empty localized strings stay empty.
func approvalReasonText(p interaction.Pending) string {
	raw := strings.TrimSpace(p.ApprovalDisplayReason)
	var plain string
	if strings.HasPrefix(raw, `"`) && json.Unmarshal([]byte(raw), &plain) == nil {
		return plain
	}
	var localized map[string]string
	if json.Unmarshal([]byte(raw), &localized) == nil {
		locale := i18n.Locale()
		keys := []string{strings.ToLower(locale), locale}
		if at := strings.IndexByte(locale, '-'); at >= 0 {
			keys = append(keys, strings.ToLower(locale[:at]))
		}
		keys = append(keys, "en")
		for _, key := range keys {
			if text, ok := localized[key]; ok {
				return text
			}
		}
	}
	if p.ApprovalOriginalReason != "" {
		return p.ApprovalOriginalReason
	}
	return p.Detail // Older/projected callers may only have the existing detail.
}

func approvalDetailAriaLabel() string {
	if i18n.Locale() == i18n.LocaleZH {
		return "审批详情"
	}
	return "Approval details"
}

// Use the tool's visible name for keyboard and assistive navigation, not the
// internal request identifier. The scroll region has its own details label.
func approvalCardFocusLabel(p interaction.Pending) string {
	label := i18n.Pick("审批请求", "Approval request")
	if name := strings.TrimSpace(p.Title); name != "" && name != interaction.EventApproval {
		label += ": " + name
	}
	return label
}

func approvalEscalationText(p interaction.Pending) string {
	toolName := strings.TrimSpace(p.Title)
	if toolName == "" || toolName == interaction.EventApproval {
		toolName = "tool"
	}
	return i18n.ChatParityf(i18n.KeyParityApprovalEscalation, "toolName", toolName)
}

func approvalReason(c *ui.Context, p interaction.Pending, fg ui.Color) {
	esc := approvalEscalationText(p)
	text := approvalReasonText(p)
	if text == "" && strings.TrimSpace(p.ApprovalDisplayReason) == "" && strings.TrimSpace(p.ApprovalOriginalReason) == "" {
		text = esc
	}
	ui.Row(c).FillWidth().Shrink(0).Children(func() {
		if text != "" {
			ui.Text(c, text).FillWidth().MinWidth(0).FontSize(15).FixedLineHeight(24).FontWeight(500).TextColor(fg)
		}
		// Kept inside the headline row so the accessibility label does not
		// take a flex-gap slot of its own.
		if esc != "" && esc != text {
			ui.Box(c).Size(0, 0).PassThrough().Label(esc)
		}
	})
	// The Original's ApprovalCard renders only the resolved display reason;
	// the raw original reason stays in the pending payload, never in copy.
}
