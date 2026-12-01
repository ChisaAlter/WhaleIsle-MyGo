package chat

import (
	"errors"
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/openui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func whaleUIToolView(c *ui.Context, m Model, msg session.Message) bool {
	doc, ok := session.WhaleUIToolDocument(msg)
	if !ok || m.FeedbackStore == nil {
		return false
	}
	msg.SourceMessageID = "tool:" + doc.CallID
	msg.Seq = doc.Seq
	msg.Streaming = false
	return openUIBlockView(c, m, msg, doc.Language, doc.Program, 0, msg.SourceMessageID, false, nil)
}
func whaleThemeVariables(m Model) map[string]string {
	p := theme.Resolve(m.ThemeID).Active(m.SystemDark)
	prefs := theme.CurrentPreferences()
	return map[string]string{"--whale-font": theme.TextFamily(prefs.Chat.Family), "--whale-mono": theme.CodeFamily(prefs.Code.Family), "--whale-font-size": fmt.Sprintf("%gpx", prefs.Chat.Size), "--bg": p.BG, "--background": p.BG, "--surface": p.Field, "--text": p.FG, "--text-secondary": p.Secondary, "--border": p.Border, "--accent": p.Accent, "--dsw-alias-label-primary": p.FG, "--dsw-alias-label-secondary": p.Secondary, "--dsw-alias-label-tertiary": p.Muted, "--dsw-alias-label-primary-foreground": p.ButtonFG, "--dsw-alias-bg-base": p.BG, "--dsw-alias-bg-layer-1": p.Field, "--dsw-alias-border-l2": p.Border, "--dsw-alias-interactive-bg-hover": p.Hover, "--dsw-alias-interactive-bg-active": p.Pressed, "--dsw-alias-button-primary-fill": p.BrandPrimary, "--dsw-alias-button-primary-hover": p.BrandPrimaryHover, "--whale-locale": string(i18n.Locale())}
}
func whaleResolvedCurrent(e openui.Event, program string, revision uint64) bool {
	return openui.ResolvedCurrent(e, program, revision)
}

func newWhaleDownloads() openui.DownloadAssembler {
	return openui.NewDownloadAssembler()
}

// Only the native dialog selects the destination. Cancel and existing files do
// not write; the child filename is a suggestion, never an address or overwrite.
func saveWhaleDownload(parent *mygo.Window, e openui.Event, current func() bool) error {
	bytes, err := openui.DownloadBytes(e)
	if err != nil {
		return err
	}
	if !current() {
		return errors.New("Whale UI export owner changed")
	}
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, Title: whaleLabel("保存交互页面导出", "Save interface export"), DefaultPath: e.Filename, CreateDirectories: true})
	if err != nil {
		return err
	}
	if path == "" {
		return errors.New("The export was cancelled")
	}
	if !current() {
		return errors.New("Whale UI export owner changed")
	}
	return writeWhaleExport(path, bytes)
}
func writeWhaleExport(path string, content []byte) error {
	return openui.WriteDownloadExport(path, content)
}
func whaleLabel(zh, en string) string {
	return i18n.Pick(zh, en)
}

// Kept here to make the queue-mode nature of viewer submission explicit to
// panel captures too; no renderer-supplied Session identifier is accepted.
func captureWhalePanel(m Model, p *whalePanelState) func() (*session.ComposerTarget, func() bool, error) {
	return func() (*session.ComposerTarget, func() bool, error) {
		return m.FeedbackStore.CaptureWhaleUIPanel(m.Snapshot.PlanHistoryBinding, m.Snapshot.SelectedID, func() bool { return p.Current() })
	}
}
