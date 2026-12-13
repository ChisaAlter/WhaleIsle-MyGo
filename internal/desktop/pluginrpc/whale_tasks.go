package pluginrpc

import (
	"context"
	"fmt"
	"strings"
)

func (c *Client) WhaleTasks(ctx context.Context) (WhaleTasks, error) {
	var out WhaleTasks
	err := c.Call(ctx, "dsh-whale", "tasks/list", map[string]any{}, &out)
	return out, err
}
func (c *Client) WhaleStartTask(ctx context.Context, draft WhaleTaskDraft) (WhaleTask, error) {
	var out WhaleTask
	if strings.TrimSpace(draft.Goal) == "" || len(draft.Files) == 0 {
		return out, fmt.Errorf("goal and input files are required")
	}
	err := c.Call(ctx, "dsh-whale", "tasks/start", draft, &out)
	return out, err
}
func (c *Client) WhaleControlTask(ctx context.Context, id, action string) (WhaleTask, error) {
	var out WhaleTask
	if id == "" || (action != "stop" && action != "resume") {
		return out, fmt.Errorf("invalid task control")
	}
	err := c.Call(ctx, "dsh-whale", "tasks/"+action, map[string]any{"taskId": id}, &out)
	return out, err
}
func (c *Client) WhaleTaskOwner(ctx context.Context, botID, actor string, revoke bool) error {
	if strings.TrimSpace(botID) == "" {
		return fmt.Errorf("Feishu bot ID is required")
	}
	method := "tasks/owner"
	payload := map[string]any{"botId": botID}
	if revoke {
		method = "tasks/revoke-owner"
	} else {
		if strings.TrimSpace(actor) == "" || actor == "*" {
			return fmt.Errorf("one specific Feishu open_id is required")
		}
		payload["channel"], payload["actor"] = "feishu", actor
	}
	var out struct {
		OK bool `json:"ok"`
	}
	if err := c.Call(ctx, "dsh-whale", method, payload, &out); err != nil {
		return err
	}
	if !out.OK {
		return fmt.Errorf("task authorization was not confirmed")
	}
	return nil
}
