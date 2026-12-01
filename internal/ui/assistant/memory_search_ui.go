package assistant

import (
	"fmt"

	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/ui/i18n"
)

func memorySearchStatus(source string, count int) string {
	if count == 0 {
		return i18n.T(i18n.KeyMiscAssistantNoMatchingMemories)
	}
	if source == pluginrpc.MemorySearchSourceHost {
		return fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantMemorySearchHostStatus), count)
	}
	return fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantMemorySearchLoadedStatus), count)
}

func memorySearchHitText(hit pluginrpc.MemorySearchHit) string {
	label := hit.Track
	switch hit.Track {
	case "bot":
		label = i18n.T(i18n.KeyMiscAssistantBot)
	case "user":
		label = i18n.T(i18n.KeyMiscAssistantUser)
	}
	if label == "" {
		return hit.Text
	}
	return label + ": " + hit.Text
}
