package frame

import (
	"bytes"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"whaleisle/internal/shortcuts"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chat"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

const (
	frameFNVOffset64 uint64 = 14695981039346656037
	frameFNVPrime64  uint64 = 1099511628211
)

func frameHashU64(h, v uint64) uint64 {
	for i := 0; i < 8; i++ {
		h ^= uint64(byte(v))
		h *= frameFNVPrime64
		v >>= 8
	}
	return h
}

func frameHashStr(h uint64, s string) uint64 {
	h = frameHashU64(h, uint64(len(s)))
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= frameFNVPrime64
	}
	return h
}

func frameHashBool(h uint64, b bool) uint64 {
	if b {
		h ^= 1
	}
	return h * frameFNVPrime64
}

func frameHashF32(h uint64, v float32) uint64 {
	return frameHashU64(h, uint64(math.Float32bits(v)))
}

var (
	defaultMenuShortcutsOnce sync.Once
	defaultMenuShortcuts     map[string]string

	customMenuShortcutsMu  sync.RWMutex
	customMenuShortcutsSrc map[string]string
	customMenuShortcutsVal map[string]string
)

func buildMenuShortcutLabels(bindings map[string]string) map[string]string {
	resolved := shortcuts.Resolve(bindings)
	labels := make(map[string]string, len(resolved))
	for id, chord := range resolved {
		label := chord.String()
		switch runtime.GOOS {
		case "windows":
			label = strings.Replace(label, "Mod", "Ctrl", 1)
		case "darwin":
			label = strings.Replace(label, "Mod", "Cmd", 1)
		}
		labels[id] = label
	}
	return labels
}

func sameStringMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

// resolvedMenuShortcutLabels caches platform-formatted shortcut labels so
// navigationView avoids calling shortcuts.Resolve / shortcuts.Defaults on every
// frame. The returned map is read-only.
func resolvedMenuShortcutLabels(bindings map[string]string) map[string]string {
	if len(bindings) == 0 {
		defaultMenuShortcutsOnce.Do(func() {
			defaultMenuShortcuts = buildMenuShortcutLabels(nil)
		})
		return defaultMenuShortcuts
	}
	customMenuShortcutsMu.RLock()
	if customMenuShortcutsVal != nil && sameStringMap(customMenuShortcutsSrc, bindings) {
		hit := customMenuShortcutsVal
		customMenuShortcutsMu.RUnlock()
		return hit
	}
	customMenuShortcutsMu.RUnlock()

	labels := buildMenuShortcutLabels(bindings)
	owned := make(map[string]string, len(bindings))
	for k, v := range bindings {
		owned[k] = v
	}
	customMenuShortcutsMu.Lock()
	customMenuShortcutsSrc = owned
	customMenuShortcutsVal = labels
	customMenuShortcutsMu.Unlock()
	return labels
}

type heroTrackState struct {
	initialized bool
	lastColW    float32
	lastOuterW  float32
	lastBottom  bool
	animUntil   time.Time
}

func heroHeadlineMemoVersion(m Model, outerW float32) uint64 {
	h := frameFNVOffset64
	h = frameHashStr(h, m.ThemeID)
	h = frameHashBool(h, m.SystemDark)
	h = frameHashStr(h, string(i18n.Locale()))
	h = frameHashStr(h, m.HostPlaceholder)
	h = frameHashU64(h, theme.Revision())
	h = frameHashU64(h, design.Revision())
	h = frameHashBool(h, chrome.BackdropActive())
	h = frameHashF32(h, outerW)
	return h
}

func settlingSkeletonMemoVersion(m Model, outerW float32) uint64 {
	h := frameFNVOffset64
	h = frameHashStr(h, m.ThemeID)
	h = frameHashBool(h, m.SystemDark)
	h = frameHashStr(h, string(i18n.Locale()))
	h = frameHashU64(h, theme.Revision())
	h = frameHashU64(h, design.Revision())
	h = frameHashBool(h, chrome.BackdropActive())
	h = frameHashF32(h, outerW)
	return h
}

func cloneInspectorRecords(rows []session.InspectorRecord) []session.InspectorRecord {
	if len(rows) == 0 {
		return nil
	}
	out := make([]session.InspectorRecord, len(rows))
	for i := range rows {
		out[i] = rows[i]
		out[i].Raw = bytes.Clone(rows[i].Raw)
	}
	return out
}

func sameInspectorRecord(a, b *session.InspectorRecord) bool {
	return a.Key == b.Key &&
		a.Parent == b.Parent &&
		a.Type == b.Type &&
		a.Identity == b.Identity &&
		a.Location == b.Location &&
		a.Seq == b.Seq &&
		a.Time == b.Time &&
		a.Disclosure == b.Disclosure &&
		a.CollapsedSummary == b.CollapsedSummary &&
		a.ChatID == b.ChatID &&
		a.ChatPickID == b.ChatPickID &&
		a.ChatTarget == b.ChatTarget &&
		bytes.Equal(a.Raw, b.Raw)
}

func sameInspectorRecords(a, b []session.InspectorRecord) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameInspectorRecord(&a[i], &b[i]) {
			return false
		}
	}
	return true
}

func cloneInspectorNodes(nodes []session.Message) []session.Message {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]session.Message, len(nodes))
	for i := range nodes {
		out[i] = nodes[i]
		out[i].Raw = bytes.Clone(nodes[i].Raw)
	}
	return out
}

func sameInspectorNodes(a, b []session.Message) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		na, nb := &a[i], &b[i]
		if na.ID != nb.ID ||
			na.Seq != nb.Seq ||
			na.Kind != nb.Kind ||
			na.Role != nb.Role ||
			na.EventType != nb.EventType ||
			na.Body != nb.Body ||
			na.Streaming != nb.Streaming ||
			na.TurnSeq != nb.TurnSeq ||
			na.SourceMessageID != nb.SourceMessageID ||
			!bytes.Equal(na.Raw, nb.Raw) {
			return false
		}
	}
	return true
}

func cloneInspectorGroups(groups map[string][]string) map[string][]string {
	if len(groups) == 0 {
		return nil
	}
	out := make(map[string][]string, len(groups))
	for k, v := range groups {
		out[k] = slices.Clone(v)
	}
	return out
}

func sameInspectorGroups(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || !slices.Equal(va, vb) {
			return false
		}
	}
	return true
}

type inspectorRowDisplay struct {
	ready     bool
	identity  string
	location  string
	timeText  string
	preview   string
	lowerType string
	rowLabel  string
}

type inspectorRenderCache struct {
	sourceValid     bool
	sourceBinding   string
	sourceSessionID string
	sourceRecords   []session.InspectorRecord
	sourceChat      []session.InspectorRecord
	sourceNodes     []session.Message
	sourceGroups    map[string][]string
	chatRows        []session.InspectorRecord
	objects         map[string]inspectorObject

	tableValid        bool
	tableRows         []session.InspectorRecord
	tableFilter       string
	tableCollapsedRev uint64
	depths            map[string]int
	filtered          []session.InspectorRecord
	branches          map[string]bool
	shown             []session.InspectorRecord
	shownIndex        map[string]int
	shownDisplay      []inspectorRowDisplay
	filterLower       string
}

func (c *inspectorRenderCache) matchesSource(source session.InspectorSnapshot, nav *chat.InspectorNavigation) bool {
	if !c.sourceValid || c.sourceBinding != source.Binding || c.sourceSessionID != source.SessionID {
		return false
	}
	if !sameInspectorRecords(c.sourceRecords, source.Records) || !sameInspectorRecords(c.sourceChat, source.Chat) {
		return false
	}
	var nodes []session.Message
	var groups map[string][]string
	if nav != nil {
		nodes = nav.Nodes
		groups = nav.Groups
	}
	return sameInspectorNodes(c.sourceNodes, nodes) && sameInspectorGroups(c.sourceGroups, groups)
}

func (c *inspectorRenderCache) setSource(binding, sessionID string, records, origChat []session.InspectorRecord, nav *chat.InspectorNavigation, chatRows []session.InspectorRecord, objects map[string]inspectorObject) {
	c.sourceValid = true
	c.sourceBinding = binding
	c.sourceSessionID = sessionID
	c.sourceRecords = cloneInspectorRecords(records)
	c.sourceChat = cloneInspectorRecords(origChat)
	if nav != nil {
		c.sourceNodes = cloneInspectorNodes(nav.Nodes)
		c.sourceGroups = cloneInspectorGroups(nav.Groups)
	} else {
		c.sourceNodes = nil
		c.sourceGroups = nil
	}
	c.chatRows = chatRows
	c.objects = objects
	c.tableValid = false
}

func (c *inspectorRenderCache) matchesTable(rows []session.InspectorRecord, filter string, collapsedRev uint64) bool {
	return c.tableValid &&
		c.tableFilter == filter &&
		c.tableCollapsedRev == collapsedRev &&
		sameInspectorRecords(c.tableRows, rows)
}

func (c *inspectorRenderCache) setTable(rows []session.InspectorRecord, filter string, collapsedRev uint64, depths map[string]int, filtered []session.InspectorRecord, branches map[string]bool, shown []session.InspectorRecord, shownIndex map[string]int, filterLower string) {
	c.tableValid = true
	c.tableRows = cloneInspectorRecords(rows)
	c.tableFilter = filter
	c.tableCollapsedRev = collapsedRev
	c.depths = depths
	c.filtered = filtered
	c.branches = branches
	c.shown = shown
	c.shownIndex = shownIndex
	c.shownDisplay = make([]inspectorRowDisplay, len(shown))
	c.filterLower = filterLower
}
