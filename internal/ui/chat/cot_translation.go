package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/cottranslation"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets/markdown"
)

type cotThinkingToggleState struct {
	showOriginal bool
}

// cotTranslationThinkingBody returns a native ThinkingStyle.Body renderer when
// the CoT translation store is attached and supported by the Host. When the
// Host does not support cotTranslation/limits (or store is nil), it returns nil
// so ThinkingBlockView renders standard Markdown and Copy with zero controls or
// error banners.
func cotTranslationThinkingBody(store *cottranslation.Store, sessionID, msgID, body string, streaming bool, size float32) func(*ui.Context) {
	if store == nil || strings.TrimSpace(body) == "" {
		return nil
	}
	snap := store.Published().Value
	if !snap.Available {
		return nil
	}
	if size <= 0 {
		size = secondaryChatSize()
	}
	blockKey := msgID
	if sessionID != "" {
		blockKey = sessionID + "|" + msgID
	}

	return func(c *ui.Context) {
		tokens := design.For(c)
		root := ui.Column(c.Key("cot-thinking:" + blockKey)).FillWidth().MinWidth(0).Gap(design.Sp(1.5))
		toggle := ui.Local(root, "view-mode", func() cotThinkingToggleState { return cotThinkingToggleState{} })
		locale := string(i18n.Locale())
		req := cottranslation.BlockRequest{
			BlockKey:     blockKey,
			SessionID:    sessionID,
			Body:         body,
			Streaming:    streaming,
			TargetLocale: locale,
		}

		if !toggle.showOriginal {
			store.RequestBlock(req)
		}
		block := store.Published().Value.Blocks[blockKey]

		displayBody := body
		if !toggle.showOriginal && !block.Failed && block.TranslatedText != "" {
			displayBody = block.TranslatedText
		}

		root.Children(func() {
			if !toggle.showOriginal && block.Translating {
				ui.Text(c, CotTranslationLocale("translating")).
					FontSize(theme.InterfaceSize(11)).
					TextColor(tokens.MutedForeground)
			}

			bodyStyle := transcriptMarkdownStyleFor(c, size)
			bodyStyle.FG = tokens.MutedForeground
			bodyStyle.Compact = true
			markdown.View(c, displayBody, bodyStyle)

			if !toggle.showOriginal && block.Failed {
				ui.Text(c, CotTranslationLocale("failed")).
					FontSize(theme.InterfaceSize(11)).
					TextColor(tokens.Destructive)
			}

			ui.Text(c, CotTranslationLocale("privacy")).
				FillWidth().
				FontSize(theme.InterfaceSize(11)).
				TextColor(tokens.MutedForeground)

			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				if stdButton(c, theme.Colors{}, i18n.T(i18n.KeyChatCopy), buttonGhost, false).Label(i18n.Pick("复制思考过程 ", "Copy reasoning ") + msgID).Clicked() {
					c.WriteClipboard(displayBody)
				}
				if toggle.showOriginal {
					if stdButton(c, theme.Colors{}, CotTranslationLocale("translation"), buttonGhost, false).Label(i18n.Pick("查看译文 ", "View translation ") + msgID).Clicked() {
						toggle.showOriginal = false
						store.RequestBlock(req)
					}
				} else {
					if stdButton(c, theme.Colors{}, CotTranslationLocale("original"), buttonGhost, false).Label(i18n.Pick("查看原文 ", "View original ") + msgID).Clicked() {
						toggle.showOriginal = true
					}
				}
				if !toggle.showOriginal && block.Failed {
					if stdButton(c, theme.Colors{}, i18n.Pick("重试", "Retry"), buttonGhost, false).Label(i18n.Pick("重试翻译 ", "Retry translation ") + msgID).Clicked() {
						store.RetryBlock(req)
					}
				}
			})
		})
	}
}
