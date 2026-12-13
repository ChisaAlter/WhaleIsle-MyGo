package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	MemorySearchSourceLocal = "local"
	MemorySearchSourceHost  = "host"
)

var (
	DshbotBotDuplicateConfigKeys = []string{"title", "description", "avatar", "workspaceId", "model", "capabilities", "allowedSenderIds", "objective", "objectiveMaxRounds", "memoryReview", "notify", "sectionId"}
	DshbotCapabilityGroups       = []string{"tools", "skills", "mcp"}
)

func (a *DshbotActivityEntry) UnmarshalJSON(raw []byte) error {
	type plain DshbotActivityEntry
	var value plain
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	_, attention := fields["attention"]
	_, activitySeq := fields["activitySeq"]
	value.NotificationShapeKnown = attention && activitySeq && string(fields["attention"]) != "null" && string(fields["activitySeq"]) != "null" && len(value.Goal) > 0 && len(value.LastRun) > 0
	*a = DshbotActivityEntry(value)
	return nil
}

func (c DshbotCapabilityCatalog) Entries(group string) []DshbotCapabilityEntry {
	switch group {
	case "tools":
		return c.Tools
	case "skills":
		return c.Skills
	case "mcp":
		return c.MCP
	}
	return nil
}

func (v DshbotMemoryResult) Track(track string) DshbotMemoryTrack {
	if track == "user" {
		return v.User
	}
	return v.Bot
}

func (v DshbotMemoryResult) Limit(track string) int {
	n := v.Limits.Bot
	if track == "user" {
		n = v.Limits.User
	}
	return min(n, 64000)
}

func (v DshbotObjectiveConfig) Draft() DshbotObjectiveConfigDraft {
	return DshbotObjectiveConfigDraft{Objective: v.Objective, MaxRounds: strconv.Itoa(v.MaxRounds)}
}

func (v *DshbotRoutineView) Bot(id string) (DshbotCatalogItem, bool) {
	if v != nil && v.NS == "dsh-bot" && v.Revision >= 0 {
		for _, b := range v.Value.Items {
			if b.ID == id && b.Kind != "room" && !b.Hidden && strings.TrimSpace(b.SessionID) != "" {
				return b, true
			}
		}
	}
	return DshbotCatalogItem{}, false
}

func (v *DshbotRoutineView) Routine(id, botID string) (DshbotRoutine, bool) {
	if v != nil {
		for _, r := range v.Value.Routines {
			if r.ID == id && r.BotID == botID {
				return r, true
			}
		}
	}
	return DshbotRoutine{}, false
}

func (v *DshbotTaskView) Bot(id string) (DshbotCatalogItem, bool) {
	if v != nil && v.NS == "dsh-bot" && v.Revision >= 0 {
		for _, item := range v.Value.Items {
			if item.ID == id && strings.TrimSpace(item.SessionID) != "" && !item.Hidden {
				return item, true
			}
		}
	}
	return DshbotCatalogItem{}, false
}

func (v WhalePreferences) Route() WhaleModelRoute {
	return WhaleModelRoute{v.ModelProvider, v.ModelModel, v.ModelReasoningEffort}
}

func (s WhaleSettings) SameIdentity(other WhaleSettings) bool {
	return s.HomeDir == other.HomeDir && s.SessionID == other.SessionID
}

func (t WhaleTask) Active() bool {
	return t.State == "queued" || t.State == "running" || t.State == "stopping"
}

func (t WhaleTask) Delivering() bool {
	for _, effect := range t.Effects {
		if effect.State == "pending" || effect.State == "sending" {
			return true
		}
	}
	return false
}

func (t WhaleTask) CanResume() bool {
	return t.State == "cancelled" || t.State == "interrupted" || t.State == "failed" || t.State == "needs_user" || t.State == "unknown"
}

func WhaleTextLength(text string) int {
	return len(utf16.Encode([]rune(text)))
}

func trimBotMemoryText(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return r >= 0x2000 && r <= 0x200a || strings.ContainsRune("\t\n\v\f\r \u00a0\u1680\u2028\u2029\u202f\u205f\u3000\ufeff", r)
	})
}

func validCapabilityJSONUnicode(raw json.RawMessage) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		if i+1 >= len(raw) {
			return false
		}
		if raw[i+1] != 'u' {
			i++
			continue
		}
		if i+6 > len(raw) {
			return false
		}
		n, err := strconv.ParseUint(string(raw[i+2:i+6]), 16, 16)
		if err != nil {
			return false
		}
		if n >= 0xdc00 && n <= 0xdfff {
			return false
		}
		if n >= 0xd800 && n <= 0xdbff {
			if i+12 > len(raw) || raw[i+6] != '\\' || raw[i+7] != 'u' {
				return false
			}
			next, err := strconv.ParseUint(string(raw[i+8:i+12]), 16, 16)
			if err != nil || next < 0xdc00 || next > 0xdfff {
				return false
			}
			i += 6
		}
		i += 5
	}
	return true
}

func capabilityJSONObject(raw json.RawMessage, allowed ...string) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, fmt.Errorf("missing object")
	}
	for key := range m {
		if !slices.Contains(allowed, key) {
			return nil, fmt.Errorf("unknown nested field: %s", key)
		}
	}
	return m, nil
}

func capabilityJSONText(p map[string]json.RawMessage, key string, maxLen int, required bool) (string, error) {
	var s string
	raw, ok := p[key]
	if !ok || !validCapabilityJSONUnicode(raw) || string(raw) == "null" || json.Unmarshal(raw, &s) != nil || trimBotMemoryText(s) != s || WhaleTextLength(s) > maxLen || required && s == "" {
		return "", fmt.Errorf("profile %s is missing or would be normalized", key)
	}
	return s, nil
}

func DshbotAvatarShapes() []string {
	return []string{"circle", "soft", "square", "pill", "triangle", "hex", "cloud", "drop"}
}

func DshbotAvatarColors() []string {
	return []string{"ink", "brown", "red", "orange", "yellow", "green", "teal", "blue", "purple", "pink", "grey"}
}

func DshbotAvatarValue(s DshbotCapabilityStatus) (DshbotAvatarValues, error) {
	var v DshbotAvatarValues
	p, err := capabilityJSONObject(s.Profile["avatar"], "kind", "shape", "color", "dataUrl", "crop")
	if err != nil {
		return v, err
	}
	for _, raw := range p {
		var text string
		if string(raw) == "null" || json.Unmarshal(raw, &text) != nil {
			return v, errors.New("avatar fields must be strings")
		}
	}
	if err := json.Unmarshal(s.Profile["avatar"], &v); err != nil {
		return v, err
	}
	return ParseDshbotAvatar(v)
}

func ParseDshbotAvatar(v DshbotAvatarValues) (DshbotAvatarValues, error) {
	switch v.Kind {
	case "blob":
		if slices.Contains(DshbotAvatarShapes(), v.Shape) && slices.Contains(DshbotAvatarColors(), v.Color) && v.DataURL == "" && v.Crop == "" {
			return v, nil
		}
	case "image":
		url := strings.ToLower(v.DataURL)
		if v.Shape == "" && v.Color == "" && (v.Crop == "circle" || v.Crop == "square") && WhaleTextLength(v.DataURL) <= 120000 && (strings.HasPrefix(url, "data:image/jpeg;base64,") || strings.HasPrefix(url, "data:image/jpg;base64,") || strings.HasPrefix(url, "data:image/png;base64,")) {
			return v, nil
		}
	}
	return v, errors.New("avatar is not an exact supported record; use Bot Web")
}

func CloneDshbotBotItem(v DshbotBotItem) DshbotBotItem {
	v.MemberBotIDs = append([]string(nil), v.MemberBotIDs...)
	p := make(map[string]json.RawMessage, len(v.Profile))
	for k, raw := range v.Profile {
		p[k] = append(json.RawMessage(nil), raw...)
	}
	v.Profile = p
	return v
}

func CloneDshbotRoomCatalog(v DshbotRoomCatalog) DshbotRoomCatalog {
	out := DshbotRoomCatalog{Revision: v.Revision, Items: make([]DshbotRoomItem, len(v.Items))}
	for i, item := range v.Items {
		item.MemberBotIDs = append([]string(nil), item.MemberBotIDs...)
		out.Items[i] = item
	}
	return out
}

func CloneDshbotRoomEdit(v DshbotRoomEditStatus) DshbotRoomEditStatus {
	v.Catalog = CloneDshbotRoomCatalog(v.Catalog)
	v.Item.MemberBotIDs = append([]string(nil), v.Item.MemberBotIDs...)
	v.Sections = append([]string(nil), v.Sections...)
	p := map[string]json.RawMessage{}
	for k, raw := range v.Profile {
		p[k] = append(json.RawMessage(nil), raw...)
	}
	v.Profile = p
	return v
}

func DshbotBotDuplicateHasObjective(cmd DshbotBotDuplicateCommand) bool {
	for _, item := range cmd.Expected.Items {
		if item.ID == cmd.SourceID {
			var goal string
			_ = json.Unmarshal(item.Profile["objective"], &goal)
			return trimBotMemoryText(goal) != ""
		}
	}
	return false
}

func DshbotContactText(v DshbotBotItem, field string) string {
	var out string
	_ = json.Unmarshal(v.Profile[field], &out)
	return strings.TrimSpace(out)
}

func DshbotContactSource(v DshbotBotItem) (string, string) {
	id, label := DshbotContactText(v, "sourceId"), DshbotContactText(v, "sourceLabel")
	var source struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	_ = json.Unmarshal(v.Profile["source"], &source)
	if _, ok := v.Profile["sourceId"]; !ok || string(v.Profile["sourceId"]) == "null" {
		id = strings.TrimSpace(source.ID)
	}
	if _, ok := v.Profile["sourceLabel"]; !ok || string(v.Profile["sourceLabel"]) == "null" {
		label = strings.TrimSpace(source.Label)
	}
	if label == "" {
		label = id
	}
	return id, label
}

func DshbotMemoryReviewEnabled(s DshbotCapabilityStatus) (bool, error) {
	raw, ok := s.Profile["memoryReview"]
	value := strings.TrimSpace(string(raw))
	if !ok || value != "true" && value != "false" {
		return false, fmt.Errorf("memoryReview is unavailable; do not guess a default")
	}
	return value == "true", nil
}

func DshbotNotifyEnabled(s DshbotCapabilityStatus) (bool, error) {
	raw, ok := s.Profile["notify"]
	value := strings.TrimSpace(string(raw))
	if !ok || value != "true" && value != "false" {
		return false, fmt.Errorf("notify is unavailable; do not guess a default")
	}
	return value == "true", nil
}

func DshbotObjectiveConfigValue(s DshbotCapabilityStatus) (DshbotObjectiveConfig, error) {
	var out DshbotObjectiveConfig
	text, err := capabilityJSONText(s.Profile, "objective", 2000, false)
	if err != nil {
		return out, err
	}
	var n float64
	raw := s.Profile["objectiveMaxRounds"]
	if len(raw) == 0 || string(raw) == "null" || json.Unmarshal(raw, &n) != nil || n < 1 || n > 200 || n != float64(int(n)) {
		return out, fmt.Errorf("objective round cap is unavailable; do not guess a default")
	}
	return DshbotObjectiveConfig{Objective: text, MaxRounds: int(n)}, nil
}

func DshbotRoomEditProfile(cmd DshbotRoomEditCommand) map[string]json.RawMessage {
	p := CloneDshbotRoomEdit(cmd.Expected).Profile
	if cmd.Values.Text != nil {
		p["name"], _ = json.Marshal(cmd.Values.Text.Name)
		p["description"], _ = json.Marshal(cmd.Values.Text.Description)
	}
	p["memberBotIds"], _ = json.Marshal(cmd.Values.MemberBotIDs)
	p["maxRounds"], _ = json.Marshal(cmd.Values.MaxRounds)
	p["maxSpeaks"], _ = json.Marshal(cmd.Values.MaxSpeaks)
	return p
}

func DshbotRoomRuntimeJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "—"
	}
	var b bytes.Buffer
	if json.Indent(&b, raw, "", "  ") != nil {
		return string(raw)
	}
	return b.String()
}

func roomRuntimeValuePresent(raw json.RawMessage) bool {
	v := strings.TrimSpace(string(raw))
	return v != "" && v != "null" && v != "false" && v != `""` && v != "[]" && v != "{}"
}

func DshbotRoomRuntimeAttention(m DshbotRoomRuntimeMember) bool {
	s := strings.ToLower(m.Status)
	return m.OpenError != "" || roomRuntimeValuePresent(m.LastError) || roomRuntimeValuePresent(m.Error) || roomRuntimeValuePresent(m.Pending) || strings.Contains(s, "pending") || strings.Contains(s, "waiting") || strings.Contains(s, "approval") || strings.Contains(s, "question") || strings.Contains(s, "failed") || strings.Contains(s, "error") || strings.Contains(s, "timeout") || strings.Contains(s, "timed-out") || strings.Contains(s, "capped") || strings.Contains(s, "limit") || s == "held"
}

func DshbotRouteValue(s DshbotRouteStatus) (DshbotRouteValues, error) {
	var v DshbotRouteValues
	model, err := capabilityJSONObject(s.Profile["model"], "provider", "model", "reasoningEffort")
	if err != nil {
		return v, err
	}
	if v.Model.Provider, err = capabilityJSONText(model, "provider", 200, false); err != nil {
		return v, err
	}
	if v.Model.Model, err = capabilityJSONText(model, "model", 500, false); err != nil {
		return v, err
	}
	if v.Model.ReasoningEffort, err = capabilityJSONText(model, "reasoningEffort", 100, false); err != nil {
		return v, err
	}
	v.WorkspaceID, err = capabilityJSONText(s.Profile, "workspaceId", 2000, false)
	return v, err
}

func CloneDshbotSenderPolicyValues(v DshbotSenderPolicyValues) DshbotSenderPolicyValues {
	v.IDs = append([]string{}, v.IDs...)
	return v
}

func senderPolicyIDList(raw json.RawMessage) ([]string, error) {
	var ids []string
	if !validCapabilityJSONUnicode(raw) || json.Unmarshal(raw, &ids) != nil || ids == nil {
		return nil, fmt.Errorf("sender IDs unavailable")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			return nil, fmt.Errorf("sender identity empty or duplicated")
		}
		seen[id] = true
	}
	return ids, nil
}

func DshbotSenderPolicyValue(s DshbotSenderPolicyStatus) (DshbotSenderPolicyValues, error) {
	ids, err := senderPolicyIDList(s.Profile["allowedSenderIds"])
	return DshbotSenderPolicyValues{Selected: len(ids) > 0, IDs: ids}, err
}

func DshbotSenderPolicyAccess(s DshbotSenderPolicyStatus, v DshbotSenderPolicyValues) (messages, tasks []string) {
	if v.Selected {
		return append([]string{}, v.IDs...), append([]string{}, v.IDs...)
	}
	return append([]string{}, s.PeerIDs...), append([]string{}, s.SharedRoomPeerIDs...)
}

func DshbotSenderPolicyExpands(c DshbotSenderPolicyCommand) bool {
	old, err := DshbotSenderPolicyValue(c.Expected)
	if err != nil {
		return true
	}
	if old.Selected && !c.Values.Selected {
		return true
	}
	om, ot := DshbotSenderPolicyAccess(c.Expected, old)
	nm, nt := DshbotSenderPolicyAccess(c.Expected, c.Values)
	for _, id := range nm {
		if !slices.Contains(om, id) {
			return true
		}
	}
	for _, id := range nt {
		if !slices.Contains(ot, id) {
			return true
		}
	}
	return false
}

func DshbotTaskActionAllowed(action, status string) bool {
	switch action {
	case "pause":
		return status == "queued"
	case "resume":
		return status == "paused"
	case "cancel":
		return status == "queued" || status == "paused" || status == "delivered"
	case "retry":
		return status == "failed" || status == "cancelled"
	}
	return false
}

func DshbotTextProfileValue(s DshbotCapabilityStatus) (DshbotTextProfileValues, error) {
	var v DshbotTextProfileValues
	var err error
	if v.Name, err = capabilityJSONText(s.Profile, "name", 120, true); err != nil {
		return v, err
	}
	if v.Title, err = capabilityJSONText(s.Profile, "title", 120, false); err != nil {
		return v, err
	}
	v.Description, err = capabilityJSONText(s.Profile, "description", 12000, false)
	return v, err
}

func DshbotVisibilityTarget(c DshbotVisibilityCommand) (DshbotBotItem, error) {
	for _, v := range c.Expected.Items {
		if v.ID == c.ID && v.SessionID == c.SessionID {
			return CloneDshbotBotItem(v), nil
		}
	}
	return DshbotBotItem{}, errors.New("exact catalog target is missing; refresh without choosing another item")
}
