package bots

import (
	"encoding/json"
	"testing"

	"whaleisle/internal/desktop/pluginrpc"
	dshapi "whaleisle/internal/dsh/api"
)

// TestSettingsViewShapeParity pins the wire contract: the native view must
// unmarshal into the exact DTO the desktop consumes from the plugin's
// describe today, with the same JSON field names.
func TestSettingsViewShapeParity(t *testing.T) {
	s := openTest(t)
	bot := mustCreateBot(t, s, "Parity")
	if _, err := s.CreateSection("Work"); err != nil {
		t.Fatal(err)
	}
	view := s.SettingsView()
	if view.NS != "dsh-bot" {
		t.Fatalf("ns = %q", view.NS)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	// Round-trip through the same decode path pluginrpc uses.
	var decoded struct {
		NS       string `json:"ns"`
		Revision int    `json:"revision"`
		Value    struct {
			Items    []dshapi.DshbotCatalogItem `json:"items"`
			Sections []dshapi.DshbotSection     `json:"sections"`
		} `json:"value"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("wire round trip: %v", err)
	}
	if len(decoded.Value.Items) != 1 {
		t.Fatalf("items = %+v", decoded.Value.Items)
	}
	item := decoded.Value.Items[0]
	if item.ID != bot.ID || item.Kind != "bot" || item.SessionID != bot.SessionID ||
		item.Name != "Parity" || item.Notify == nil || !*item.Notify {
		t.Fatalf("item = %+v", item)
	}
	if len(decoded.Value.Sections) != 1 || decoded.Value.Sections[0].Name != "Work" {
		t.Fatalf("sections = %+v", decoded.Value.Sections)
	}
}

// TestRosterRowsParityWithPluginOrdering replays the ordering contract of
// pluginrpc.RosterRowsFromDescribe against a describe-shaped payload built
// from the same entities, and requires row-for-row equality.
func TestRosterRowsParityWithPluginOrdering(t *testing.T) {
	s := openTest(t)
	bHidden := mustCreateBot(t, s, "hidden-one")
	bPinned := mustCreateBot(t, s, "zeta-pinned")
	bPlain := mustCreateBot(t, s, "alpha-plain")
	if err := s.SetVisibility([]VisibilityPatch{
		{ID: bHidden.ID, Hidden: true},
		{ID: bPinned.ID, Pinned: true, PinOrder: 1},
	}); err != nil {
		t.Fatal(err)
	}
	room, err := s.SaveProfile(ProfileInput{
		Kind: "room", Name: "beta-room", MemberBotIDs: []string{bPinned.ID, bPlain.ID},
		MaxRounds: 2, MaxSpeaks: 4,
	}, 0)
	if err != nil {
		t.Fatal(err)
	}

	native := s.RosterRows(false)

	// Build the plugin equivalent: a describe payload with the same entities
	// run through pluginrpc.RosterRowsFromDescribe.
	wireItems := make([]dshapi.DshbotCatalogItem, 0, 4)
	for _, item := range s.Items() {
		notify := item.Notify
		wireItems = append(wireItems, dshapi.DshbotCatalogItem{
			ID: item.ID, Kind: item.Kind, SessionID: item.SessionID,
			Name: item.Name, Title: item.Title, Hidden: item.Hidden, Pinned: item.Pinned,
			MemberBotIDs: item.MemberBotIDs, Notify: &notify,
			ReadInitialized: item.ReadInitialized, LastSeenSeq: item.LastSeenSeq,
		})
	}
	plugin := pluginrpc.RosterRowsFromDescribe(dshapi.DshbotDescribeResult{
		View: dshapi.DshbotSettingsView{Value: dshapi.DshbotCatalogValue{Items: wireItems}},
	}, false)

	if len(native) != len(plugin) {
		t.Fatalf("row count native %d plugin %d", len(native), len(plugin))
	}
	if len(native) != 3 {
		t.Fatalf("hidden must be excluded: %d rows", len(native))
	}
	for i := range native {
		if native[i].ID != plugin[i].ID ||
			native[i].DisplayLabel != plugin[i].DisplayLabel ||
			native[i].Pinned != plugin[i].Pinned ||
			native[i].Kind != plugin[i].Kind ||
			native[i].MemberCount != plugin[i].MemberCount {
			t.Errorf("row %d native %+v plugin %+v", i, native[i], plugin[i])
		}
	}
	// Pinned first, then bots before rooms.
	if native[0].ID != bPinned.ID {
		t.Errorf("pinned first = %s", native[0].Name)
	}
	if native[2].ID != room.ID {
		t.Errorf("room last = %+v", native)
	}
	// Hidden included on request.
	withHidden := s.RosterRows(true)
	if len(withHidden) != 4 {
		t.Fatalf("includeHidden = %d rows", len(withHidden))
	}
}

func TestDisplayAndIdentityRules(t *testing.T) {
	bot := &Item{Kind: "bot", Name: "stable", Title: "Fancy", ID: "id-1"}
	if BotDisplayName(bot, "Bot") != "Fancy" {
		t.Fatal("title wins for bots")
	}
	room := &Item{Kind: "room", Name: "gang", Title: "ignored", ID: "id-2"}
	if BotDisplayName(room, "Bot") != "gang" {
		t.Fatal("rooms never use title")
	}
	if DirectoryBotLabel(bot) != "Fancy (name: stable; id: id-1)" {
		t.Fatalf("label = %q", DirectoryBotLabel(bot))
	}
	plain := &Item{Kind: "bot", Name: "same", ID: "id-3"}
	if DirectoryBotLabel(plain) != "same (id: id-3)" {
		t.Fatalf("label = %q", DirectoryBotLabel(plain))
	}
}

func TestCapabilityDenialAndModelResolution(t *testing.T) {
	item := Item{
		Capabilities: Capabilities{
			Tools:  CapabilityGroup{Mode: "selected", Names: []string{"exec", "skill"}},
			Skills: CapabilityGroup{Mode: "selected", Names: []string{"go"}},
			MCP:    CapabilityGroup{Mode: "all"},
		},
	}
	if got := CapabilityDenial(item, "exec", ""); got != "" {
		t.Fatalf("allowed tool denied: %q", got)
	}
	if got := CapabilityDenial(item, "browser", ""); got == "" {
		t.Fatal("unlisted tool must be denied")
	}
	if got := CapabilityDenial(item, "mcp__server__tool", ""); got != "" {
		t.Fatalf("mcp all must pass: %q", got)
	}
	if got := CapabilityDenial(item, "skill", "go"); got != "" {
		t.Fatalf("listed skill denied: %q", got)
	}
	if got := CapabilityDenial(item, "skill", "python"); got == "" {
		t.Fatal("unlisted skill must be denied")
	}

	// Model resolution: bot wins when complete, else default.
	bot := Item{Model: Model{Provider: "bp", Model: "bm"}}
	sel, err := ModelSelection(bot, func() Model { return Model{Provider: "dp", Model: "dm", ReasoningEffort: "high"} })
	if err != nil || sel.Provider != "bp" {
		t.Fatalf("bot selection = %+v %v", sel, err)
	}
	if sel.ReasoningEffort != "" {
		t.Fatal("bot without effort must not inherit the default effort")
	}
	plain := Item{}
	sel, err = ModelSelection(plain, func() Model { return Model{Provider: "dp", Model: "dm", ReasoningEffort: "high"} })
	if err != nil || sel.Provider != "dp" || sel.ReasoningEffort != "high" {
		t.Fatalf("default selection = %+v %v", sel, err)
	}
	if _, err := ModelSelection(plain, func() Model { return Model{} }); err == nil {
		t.Fatal("no model anywhere must fail")
	}
}

func TestAvatarRules(t *testing.T) {
	// Deterministic seed derivation identical to the plugin's hash chain.
	a1 := DefaultBlobAvatar("seed-x")
	a2 := DefaultBlobAvatar("seed-x")
	if a1 != a2 {
		t.Fatal("avatar derivation must be deterministic")
	}
	if !containsString(BlobShapes, a1.Shape) || !containsString(BlobColors, a1.Color) {
		t.Fatalf("vocabulary = %+v", a1)
	}
	// Valid image passes through.
	img, err := AssertImageAvatar("data:image/png;base64,aGVsbG8=", "circle")
	if err != nil || img.Kind != "image" {
		t.Fatalf("image = %+v %v", img, err)
	}
	if _, err := AssertImageAvatar("data:image/gif;base64,x", "circle"); err == nil {
		t.Fatal("gif must fail")
	}
	if _, err := AssertImageAvatar("data:image/png;base64,x", "oval"); err == nil {
		t.Fatal("bad crop must fail")
	}
	// Normalize falls back to blob for invalid input.
	fallback := NormalizeAvatar(&Avatar{Kind: "image", DataURL: "bad"}, "seed")
	if fallback.Kind != "blob" {
		t.Fatalf("fallback = %+v", fallback)
	}
	kept := NormalizeAvatar(&Avatar{Kind: "blob", Shape: "hex", Color: "pink"}, "seed")
	if kept.Shape != "hex" || kept.Color != "pink" {
		t.Fatalf("kept = %+v", kept)
	}
}
