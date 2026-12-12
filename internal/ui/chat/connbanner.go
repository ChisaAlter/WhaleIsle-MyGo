package chat

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// ConnBannerView paints a connection / mux status strip above the transcript.
// When onReconnect is set, a retry control is shown (Electron reconnect affordance).
func ConnBannerView(c *ui.Context, palette theme.Colors, text string, muted, field, border ui.Color, onReconnect func()) {
	statusBannerView(c, palette, text, i18n.T(i18n.KeyChatReconnect), onReconnect)
}

// CheckpointBannerView paints a persistent inline status strip when background
// resume checkpointing cannot recover on its own, with a Retry action wired to
// the checkpoint queue.
func CheckpointBannerView(c *ui.Context, palette theme.Colors, text string, muted, field, border ui.Color, onRetry func()) {
	statusBannerView(c, palette, text, i18n.T(i18n.KeyChatCheckpointRetry), onRetry)
}

func statusBannerView(c *ui.Context, palette theme.Colors, text, actionLabel string, onAction func()) {
	text = normalizeConversationNotice(text)
	if text == "" {
		return
	}
	t := design.For(c)
	ui.Column(c).Background(t.Muted).Children(func() {
		ui.Row(c).FillWidth().Padding(design.Sp(1.5), design.Sp(3), design.Sp(1.5), design.Sp(3)).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
			ui.Text(c, text).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(t.MutedForeground).Grow(1)
			if onAction != nil {
				if stdButton(c, palette, actionLabel, buttonGhost, false).Clicked() {
					onAction()
				}
			}
		})
		coss.Separator(c, coss.Horizontal)
	})
}
