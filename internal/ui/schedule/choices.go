package schedule

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
)

type scheduleChoiceOption struct{ ID, Label string }

// Keep protocol values in Select options and human-readable copy in their labels.
func scheduleChoice(c *ui.Context, key, label string, value *string, options []scheduleChoiceOption) bool {
	opts := make([]coss.SelectOption, len(options))
	for i, option := range options {
		opts[i] = coss.SelectOption{Value: option.ID, Label: option.Label}
	}
	var sel ui.Element
	scheduleRuleRow(c, label, false, func() {
		sel = coss.Select(c, value, opts, coss.SelectOptions{
			Key:   key,
			Label: label,
		})
	})
	return sel.Changed()
}
