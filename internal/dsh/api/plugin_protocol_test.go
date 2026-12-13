package api

import (
	"encoding/json"
	"testing"
)

func TestPluginProtocolHelpers(t *testing.T) {
	if len(DshbotAvatarShapes()) != 8 || len(DshbotAvatarColors()) != 11 {
		t.Fatalf("unexpected avatar presets: shapes=%d colors=%d", len(DshbotAvatarShapes()), len(DshbotAvatarColors()))
	}
	blob, err := ParseDshbotAvatar(DshbotAvatarValues{Kind: "blob", Shape: "circle", Color: "blue"})
	if err != nil || blob.Shape != "circle" {
		t.Fatalf("ParseDshbotAvatar valid blob failed: %+v, %v", blob, err)
	}
	if _, err := ParseDshbotAvatar(DshbotAvatarValues{Kind: "blob", Shape: "invalid", Color: "blue"}); err == nil {
		t.Fatal("ParseDshbotAvatar accepted invalid shape")
	}
	if got := DshbotRoomRuntimeJSON(nil); got != "—" {
		t.Fatalf("DshbotRoomRuntimeJSON(nil) = %q, want em dash", got)
	}
	if got := DshbotRoomRuntimeJSON(json.RawMessage(`{"ok":true}`)); got == "" {
		t.Fatal("DshbotRoomRuntimeJSON returned empty for valid JSON")
	}
	if !DshbotTaskActionAllowed("pause", "queued") || DshbotTaskActionAllowed("pause", "failed") {
		t.Fatal("DshbotTaskActionAllowed returned unexpected state")
	}
	if WhaleTextLength("a😀") != 3 {
		t.Fatalf("WhaleTextLength(a😀) = %d, want 3 UTF-16 code units", WhaleTextLength("a😀"))
	}
}
