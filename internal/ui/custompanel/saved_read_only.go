package custompanel

import (
	"github.com/egoist/mygo/ui"
	panel "whaleisle/internal/store/custompanel"
)

// SavedReadOnly renders already-authorized panels in the caller's order. The dock
// never receives mutation or prompt hooks, so opening it cannot change data,
// execute an action, prepare a draft, or send a message.
func SavedReadOnly(c *ui.Context, panels []panel.Instance) {
	for _, item := range panels {
		render(c.Key(item.Definition.ID), item, nil, nil, c.Theme().Text, c.Theme().Border)
	}
}
