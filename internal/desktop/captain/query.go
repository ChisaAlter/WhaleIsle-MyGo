package captain

import (
	"sort"
	"strconv"
	"strings"
)

// ListFilter selects items for List. BotID matches the owning bot; Assignee
// owner matches owner-assigned items; Status filters one status, OpenOnly the
// open set. Cursor is an opaque page token from a previous ListPage.
type ListFilter struct {
	BotID    string `json:"botId,omitempty"`
	Assignee string `json:"assigneeKind,omitempty"`
	Status   string `json:"status,omitempty"`
	OpenOnly bool   `json:"openOnly,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
}

// ListPage is one page of items, newest first, mirroring the list paging of
// items-queries.js (page 50, max 100).
type ListPage struct {
	Items      []Item `json:"items"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// List returns items newest-first with cursor paging. The cursor is the item
// number boundary of the previous page.
func (s *Service) List(filter ListFilter) ListPage {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := filter.Limit
	if limit <= 0 {
		limit = LimitListPage
	}
	if limit > LimitListPageMax {
		limit = LimitListPageMax
	}
	before := 0
	if filter.Cursor != "" {
		if n, err := strconv.Atoi(filter.Cursor); err == nil {
			before = n
		}
	}
	items := make([]*Item, 0, len(s.order))
	for _, uid := range s.order {
		if item, ok := s.items[uid]; ok {
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Number > items[j].Number })
	page := ListPage{}
	for _, item := range items {
		if before != 0 && item.Number >= before {
			continue
		}
		if !matchesFilter(item, filter) {
			continue
		}
		if len(page.Items) == limit {
			page.NextCursor = strconv.Itoa(item.Number + 1)
			break
		}
		page.Items = append(page.Items, *item)
	}
	return page
}

func matchesFilter(item *Item, filter ListFilter) bool {
	if filter.BotID != "" && item.OwnerBotID != filter.BotID {
		return false
	}
	if filter.Assignee != "" && item.AssigneeKind != filter.Assignee {
		return false
	}
	if filter.Status != "" && item.Status != filter.Status {
		return false
	}
	if filter.OpenOnly && !IsOpenStatus(item.Status) {
		return false
	}
	return true
}

// Show is one item with a page of its event history, oldest first.
type Show struct {
	Item       Item    `json:"item"`
	Events     []Event `json:"events"`
	NextCursor string  `json:"nextCursor,omitempty"`
}

// ShowItem returns one item and its events page (LimitEventsPage per page,
// mirroring items-queries.js), or not_found.
func (s *Service) ShowItem(uid string, cursor string) (Show, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[strings.TrimSpace(uid)]
	if !ok {
		return Show{}, fail(ErrCodeNotFound, "item "+uid+" was not found")
	}
	offset := 0
	if cursor != "" {
		if n, err := strconv.Atoi(cursor); err == nil && n > 0 {
			offset = n
		}
	}
	events := s.events[item.UID]
	out := Show{Item: *item}
	end := offset + LimitEventsPage
	if end > len(events) {
		end = len(events)
	}
	if offset < len(events) {
		out.Events = append([]Event(nil), events[offset:end]...)
	}
	if end < len(events) {
		out.NextCursor = strconv.Itoa(end)
	}
	return out, nil
}

// Get returns one item by uid without events.
func (s *Service) Get(uid string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[strings.TrimSpace(uid)]
	if !ok {
		return Item{}, fail(ErrCodeNotFound, "item "+uid+" was not found")
	}
	return *item, nil
}

// UIDByNumber resolves a display number to its uid, or "".
func (s *Service) UIDByNumber(number int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for uid, item := range s.items {
		if item.Number == number {
			return uid
		}
	}
	return ""
}

// FindByLink returns every item carrying a link of the given kind whose ref
// equals ref or, when ref ends with '*', starts with the prefix before it.
// Import-time idempotency scans need the whole population, which the paged
// List contract does not offer; this is a read-only scan under the service
// lock.
func (s *Service) FindByLink(kind, ref string) []Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := strings.HasSuffix(ref, "*")
	needle := strings.TrimSuffix(ref, "*")
	var out []Item
	for _, uid := range s.order {
		item, ok := s.items[uid]
		if !ok {
			continue
		}
		for _, link := range item.Links {
			if link.Kind != kind {
				continue
			}
			if link.Ref == needle || (prefix && strings.HasPrefix(link.Ref, needle)) {
				out = append(out, *item)
				break
			}
		}
	}
	return out
}
