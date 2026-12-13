package dirpick

import (
	"whaleisle/internal/directorypicker"
	"whaleisle/internal/dsh/api"
)

// BrowserState aliases the shared directory picker browser state contract.
type BrowserState = directorypicker.BrowserState

// Model aliases the shared directory picker presentation model contract.
type Model = directorypicker.Model

func Separator(listing *api.DirectoryListing) string {
	return directorypicker.Separator(listing)
}

func DirectoryPart(listing *api.DirectoryListing, draft string) string {
	return directorypicker.DirectoryPart(listing, draft)
}

func VisibleEntries(entries []api.DirectoryListingCrumbsItem, selected string, showHidden bool, prefix string) []api.DirectoryListingCrumbsItem {
	return directorypicker.VisibleEntries(entries, selected, showHidden, prefix)
}

func MatchEntry(parent api.DirectoryListing, path string) *api.DirectoryListingCrumbsItem {
	return directorypicker.MatchEntry(parent, path)
}
