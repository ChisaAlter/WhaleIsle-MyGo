package pluginrpc

import (
	"context"
	"encoding/json"
	"fmt"
)

// WhalePreferences is the dedicated dsh-whale catalog, not a personal Bot profile.

func (c *Client) WhalePreferences(ctx context.Context) (WhalePreferences, error) {
	raw, err := c.WhaleCatalog(ctx)
	var out WhalePreferences
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}
func (c *Client) WhaleSaveModel(ctx context.Context, v WhaleModelRoute) error {
	var result json.RawMessage
	return c.Call(ctx, "dsh-whale", "settings/update", map[string]any{"model": v}, &result)
}
func (c *Client) WhaleSaveIMDefault(ctx context.Context, enabled bool) error {
	var result json.RawMessage
	return c.Call(ctx, "dsh-whale", "settings/update", map[string]any{"imDefault": enabled}, &result)
}
func (c *Client) WhaleToggleSkill(ctx context.Context, name string, enabled bool) error {
	var result struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := c.Call(ctx, "dsh-whale", "skills/toggle", map[string]any{"name": name, "enabled": enabled}, &result); err != nil {
		return err
	}
	if !result.OK {
		return fmt.Errorf("Whale skill update failed: %s", result.Error)
	}
	return nil
}
