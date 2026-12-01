package pluginrpc

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var ErrMemorySearchUnavailable = errors.New("memory search unavailable")

const (
	MemorySearchSourceLocal = "local"
	MemorySearchSourceHost  = "host"
)

type MemorySearchHit struct {
	Track string `json:"track,omitempty"`
	Text  string `json:"text"`
}

func FilterLoadedMemory(query string, entries []MemorySearchHit) []MemorySearchHit {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	var out []MemorySearchHit
	for _, entry := range entries {
		if strings.TrimSpace(entry.Text) == "" {
			continue
		}
		if strings.Contains(strings.ToLower(entry.Text), needle) {
			out = append(out, entry)
		}
	}
	return out
}

func DshbotMemorySearchEntries(memory DshbotMemoryResult) []MemorySearchHit {
	out := make([]MemorySearchHit, 0, len(memory.Bot.Entries)+len(memory.User.Entries))
	for _, text := range memory.Bot.Entries {
		out = append(out, MemorySearchHit{Track: "bot", Text: text})
	}
	for _, text := range memory.User.Entries {
		out = append(out, MemorySearchHit{Track: "user", Text: text})
	}
	return out
}

func MemoryDocumentEntries(document string) []MemorySearchHit {
	document = strings.ReplaceAll(document, "\r\n", "\n")
	document = strings.ReplaceAll(document, "\r", "\n")
	lines := strings.Split(document, "\n")
	out := make([]MemorySearchHit, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, MemorySearchHit{Text: line})
		}
	}
	return out
}

func CloneMemorySearchHits(hits []MemorySearchHit) []MemorySearchHit {
	if hits == nil {
		return nil
	}
	out := make([]MemorySearchHit, len(hits))
	copy(out, hits)
	return out
}

func memorySearchUnavailable(err error) error {
	if err == nil {
		return ErrMemorySearchUnavailable
	}
	return fmt.Errorf("%w: %v", ErrMemorySearchUnavailable, err)
}

type memorySearchWire struct {
	Hits *[]MemorySearchHit `json:"hits"`
}

func decodeMemorySearchHits(wire memorySearchWire) ([]MemorySearchHit, error) {
	if wire.Hits == nil {
		return nil, fmt.Errorf("memory search success missing hits")
	}
	hits := CloneMemorySearchHits(*wire.Hits)
	for _, hit := range hits {
		if strings.TrimSpace(hit.Text) == "" {
			return nil, fmt.Errorf("memory search success contains an empty hit")
		}
	}
	return hits, nil
}

func (c *Client) DshbotSearchMemory(ctx context.Context, botID, query string) ([]MemorySearchHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if strings.TrimSpace(botID) == "" {
		return nil, memorySearchUnavailable(fmt.Errorf("missing Bot identity"))
	}
	var wire memorySearchWire
	if err := c.Call(ctx, "dshbot", "memory/search", map[string]any{"id": botID, "query": query}, &wire); err != nil {
		return nil, memorySearchUnavailable(err)
	}
	hits, err := decodeMemorySearchHits(wire)
	if err != nil {
		return nil, memorySearchUnavailable(err)
	}
	return hits, nil
}

func (c *Client) WhaleSearchMemory(ctx context.Context, query string) ([]MemorySearchHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	var wire memorySearchWire
	if err := c.Call(ctx, "dsh-whale", "memory/search", map[string]any{"query": query}, &wire); err != nil {
		return nil, memorySearchUnavailable(err)
	}
	hits, err := decodeMemorySearchHits(wire)
	if err != nil {
		return nil, memorySearchUnavailable(err)
	}
	return hits, nil
}
