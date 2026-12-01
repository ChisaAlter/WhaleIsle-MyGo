package projectctl

import (
	"log"
	"strings"

	"whaleisle/internal/errcopy"
	"whaleisle/internal/state"
)

// projectFault records the raw failure in the boundary log and returns its
// classified, render-ready Fault so raw error text never enters controller or
// UI state.
func projectFault(scope string, err error) *state.Fault {
	if err == nil {
		return nil
	}
	log.Printf("[project] %s: %v", scope, err)
	return state.FaultOf(err)
}

// projectFaultUnder records err in the boundary log and returns an authored
// Fault placing lead in front of the classified cause.
func projectFaultUnder(scope, lead string, err error) *state.Fault {
	if err == nil {
		return nil
	}
	log.Printf("[project] %s: %v", scope, err)
	return state.FaultText(errcopy.Under(lead, err))
}

// projectFaultText wraps authored, already-localized copy as a Fault.
func projectFaultText(text string) *state.Fault {
	return state.FaultText(text)
}

// projectListingFault classifies a Host-supplied Listing.Error string without
// letting raw text pass straight to the view.
func projectListingFault(raw string) *state.Fault {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	log.Printf("[project] listing: %s", trimmed)
	return &state.Fault{
		Cause: errcopy.ClassifyCode("", trimmed),
		Code:  errcopy.FailureCode(trimmed),
	}
}
