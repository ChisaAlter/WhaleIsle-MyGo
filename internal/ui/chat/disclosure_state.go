package chat

// Shared explicit disclosure choices for transcript groups, retry details and
// usage panels. Workflow runs use their own status-driven disclosure state.
func workflowExpanded(state *map[string]bool, key string, initial bool) bool {
	if state == nil || *state == nil {
		return initial
	}
	v, ok := (*state)[key]
	if !ok {
		return initial
	}
	return v
}

func workflowToggle(state *map[string]bool, key string, initial bool) {
	if state == nil {
		return
	}
	next := !workflowExpanded(state, key, initial)
	if !next && !initial {
		if *state != nil {
			delete(*state, key)
		}
		return
	}
	if *state == nil {
		*state = map[string]bool{}
	}
	(*state)[key] = next
}
