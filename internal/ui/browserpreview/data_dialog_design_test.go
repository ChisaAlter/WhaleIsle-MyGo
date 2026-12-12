package browserpreview

import (
	"testing"

	"github.com/egoist/mygo/ui"
	desktop "whaleisle/internal/desktop/webview"
)

func TestBrowserDataDialogRequiresDeliberateAction(t *testing.T) {
	controller := &Controller{}
	tab := &Tab{}
	tab.tools.confirmation = &browserDataConfirmation[*desktop.Host]{kind: "site-data"}
	tt := ui.NewTester(func(c *ui.Context) { controller.browserDataDialog(c, tab, desktop.State{}) }, 340, 450)
	cancelLabel := browserChromeLabel("取消", "Cancel")
	clearLabel := browserChromeLabel("确认清除", "Confirm clear")
	tt.Frame()
	if !tt.Focused(cancelLabel) {
		t.Fatal("destructive browser dialog did not focus safe cancel")
	}
	tt.ClickAt(2, 2)
	if tab.tools.confirmation == nil {
		t.Fatal("a backdrop click dismissed the destructive confirmation")
	}
	if err := tt.Click(clearLabel); err != nil {
		t.Fatal(err)
	}
	if tab.tools.confirmation == nil || tab.tools.operation != nil || controller.operation != nil {
		t.Fatal("unavailable browser dispatched or consumed the confirmation")
	}
	tt.Key(0, ui.KeyEscape)
	if tab.tools.confirmation != nil || tab.tools.operation != nil {
		t.Fatal("Escape did not dismiss without cleanup")
	}
}
