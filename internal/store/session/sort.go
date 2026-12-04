package session

import (
	"cmp"
	"slices"
)

// PinRank returns the pin order index for id, or -1 when not pinned.
func PinRank(id string, pinnedOrder []string) int {
	for i, pid := range pinnedOrder {
		if pid == id {
			return i
		}
	}
	return -1
}

// SortItemsSidebar orders roots/children: pinned first (pin order), then updatedAt desc.
func SortItemsSidebar(items []Item, pinnedOrder []string) {
	if len(items) <= 1 {
		return
	}
	if len(pinnedOrder) == 0 {
		slices.SortFunc(items, func(a, b Item) int {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			if a.UpdatedAt < b.UpdatedAt {
				return 1
			}
			return 0
		})
		return
	}
	slices.SortFunc(items, func(a, b Item) int {
		ra, rb := PinRank(a.SessionID, pinnedOrder), PinRank(b.SessionID, pinnedOrder)
		if ra >= 0 && rb < 0 {
			return -1
		}
		if ra < 0 && rb >= 0 {
			return 1
		}
		if ra >= 0 && rb >= 0 && ra != rb {
			return cmp.Compare(ra, rb)
		}
		if a.UpdatedAt > b.UpdatedAt {
			return -1
		}
		if a.UpdatedAt < b.UpdatedAt {
			return 1
		}
		return 0
	})
}
