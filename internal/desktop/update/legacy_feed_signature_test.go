package update

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestLegacyInstallerRequiresSignedMetadataAndPinnedBytes(t *testing.T) {
	feed := Feed{Version: "2.0", URL: "https://downloads.example/desktop.exe"}
	encode := func() []byte {
		b, err := json.Marshal(feed)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if _, err := parseLegacyFeed(encode(), "1.0", true); err == nil {
		t.Fatal("accepted installer without a digest or length")
	}
	feed.SHA256 = strings.Repeat("a", 64)
	feed.Size = 123
	if res, err := parseLegacyFeed(encode(), "1.0", true); err != nil || res.Status != StatusUpdateAvailable {
		t.Fatalf("pinned legacy installer: %v %v", res.Status, err)
	}
	t.Setenv(EnvFeedURL, "https://invalid.invalid/feed")
	if nativeCatalogPublicKeys == "" {
		if _, err := CheckLegacyInstallableFeed(context.Background(), "1.0", "github"); err == nil {
			t.Fatal("installer route accepted metadata without a built-in trust root")
		}
	}
}
