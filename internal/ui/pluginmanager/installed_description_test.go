package pluginmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	manager "whaleisle/internal/pluginmanager"
	"whaleisle/internal/ui/i18n"
)

const installedDescriptionFixture = "Inspect related project settings on this machine.\r\n\r\n" +
	"![Diagram](https://example.invalid/diagram.png) and [Documentation](https://example.invalid/manual) are written as ordinary manifest text."

type installedDescriptionHost struct {
	pageFixture
	otherCalls atomic.Int32
}

func (f *installedDescriptionHost) Call(ctx context.Context, method string, args, out any) error {
	switch method {
	case "pluginManager/listBundles":
		raw, err := json.Marshal([]manager.Bundle{
			{Name: "installed-description-fixture", Installed: true, Availability: "profile", Version: "1.2.3", Description: installedDescriptionFixture,
				Meta: &manager.Meta{Title: manager.Text(`"Installed description fixture"`), Description: manager.Text(`"A short summary."`)}, Rows: []manager.BundleRow{}},
			{Name: "offered-description-fixture", Official: true, Availability: "missing", Description: "Not installed fixture metadata.",
				Meta: &manager.Meta{Title: manager.Text(`"Offered description fixture"`)}},
		})
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, out)
	case "pluginInventory/list", "pluginManager/listPlugins", "pluginMarket/listIndexes":
		return f.pageFixture.Call(ctx, method, args, out)
	default:
		f.otherCalls.Add(1)
		return fmt.Errorf("isolated plugin detail fixture refuses %s", method)
	}
}

func TestInstalledPluginDescriptionUsesOnlyInertManifestMetadata(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	host := &installedDescriptionHost{}
	controller := manager.New()
	profile := t.TempDir()
	pkg := filepath.Join(profile, "node_modules", "installed-description-fixture")
	if err := os.MkdirAll(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"name":"installed-description-fixture","version":"1.2.3"}`), 0600); err != nil {
		t.Fatal(err)
	}
	readme := "Fixture local README\n\n[Shown as text](https://example.invalid/not-opened)."
	if err := os.WriteFile(filepath.Join(pkg, "README.md"), []byte(readme), 0600); err != nil {
		t.Fatal(err)
	}
	controller.AttachWithLocalReadme(host, nil, profile)
	if err := controller.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	opened := 0
	m := Model{Controller: controller, OnOpenURL: func(string) { opened++ }}
	tt := ui.NewTester(func(c *ui.Context) { ui.Column(c).Fill().Children(func() { View(c, m) }) }, 490, 880)
	if err := tt.Click("Installed description fixture"); err != nil {
		t.Fatal(err)
	}
	body := strings.ReplaceAll(installedDescriptionFixture, "\r\n", "\n")
	if !tt.HasText("A short summary.") || !tt.HasText("Package description") || !tt.HasText(body) {
		t.Fatalf("expected native detail with complete inert metadata: %q", tt.Texts())
	}
	if rect, ok := tt.Find(body); !ok || rect.W <= 0 || rect.X+rect.W > 490 {
		t.Fatalf("package prose overflows or disappears in the narrow native view: %v", rect)
	} else {
		tt.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
	}
	if opened != 0 || len(tt.OpenedURLs()) != 0 || host.otherCalls.Load() != 0 {
		t.Fatal("the description attempted navigation or a new remote request")
	}
	if runtime.GOOS == "windows" {
		if tt.HasText("Fixture local README") {
			t.Fatal("README was read without an explicit action")
		}
		if err := tt.Click("Read local README"); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && controller.Published().Value.Readme.Status == "reading"; {
			select {
			case <-controller.Changed():
			case <-time.After(10 * time.Millisecond):
			}
		}
		tt.Frame()
		if !tt.HasText("Fixture local README") || !tt.HasText("plain text only") || host.otherCalls.Load() != 0 {
			t.Fatalf("expected the bound local file, not a new RPC: %v (%+v)", tt.Texts(), controller.Published().Value.Readme)
		}
		if rect, ok := tt.Find(readme); ok {
			tt.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
		}
		if opened != 0 || len(tt.OpenedURLs()) != 0 {
			t.Fatal("README rendered an active link")
		}
	}
	if err := tt.Click("Offered description fixture"); err == nil {
		t.Fatal("the detail no longer has its own native page")
	}
	controller.OpenPackage("offered-description-fixture")
	tt.Frame()
	if tt.HasText("Package description") || tt.HasText("Not installed fixture metadata.") || tt.HasText("Read local README") || host.otherCalls.Load() != 0 {
		t.Fatal("an uninstalled bundle mounted a local description or tried to fetch one")
	}
}

func TestInstalledDescriptionBoundPreservesLinesAndUnicode(t *testing.T) {
	source := "Title\r\n\x00Next\u202E line\n" + strings.Repeat("鲸", 8<<10)
	text, clipped := boundedPackageDescription(source)
	if !clipped || len(text) > 16<<10 || !utf8.ValidString(text) ||
		!strings.HasPrefix(text, "Title\nNext line\n") || strings.ContainsAny(text, "\r\x00\u202E") {
		t.Fatal("description bound changed visible line breaks, leaked control codes, or split a character")
	}
}
