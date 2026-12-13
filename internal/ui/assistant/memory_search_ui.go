package assistant

import (
	"fmt"

	dshapi "whaleisle/internal/dsh/api"
	"whaleisle/internal/ui/i18n"
)

func memorySearchStatus(source string, count int) string {
	if count == 0 {
		return i18n.T(i18n.KeyMiscAssistantNoMatchingMemories)
	}
	if source == dshapi.MemorySearchSourceHost {
		return fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantMemorySearchHostStatus), count)
	}
	return fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantMemorySearchLoadedStatus), count)
}

func memorySearchHitText(hit dshapi.MemorySearchHit) string {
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
