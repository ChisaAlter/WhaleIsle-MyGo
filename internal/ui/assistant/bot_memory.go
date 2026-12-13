package assistant

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/pluginrpc"
	dshbotstore "whaleisle/internal/store/dshbot"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

type BotMemoryModel struct {
	State                                                dshbotstore.MemorySnapshot
	HostLabel                                            string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard func()
	OnTrack, OnChange, OnSearch                          func(string)
	OnEdit, OnDelete                                     func(int)
}

func botMemoryBlock(c *ui.Context, m BotMemoryModel, blocked bool, fg, muted, accent ui.Color) {
	if m.OnRefresh == nil {
		return
	}
	s := m.State
	blocked = blocked || s.Busy
	ui.Column(c.Key("bot-memory")).Gap(design.Sp(1.75)).Children(func() {
		ui.Text(c, i18n.T(i18n.KeyMiscAssistantBotLongTermMemory)).FontSize(fonttheme.InterfaceSize(13)).Bold().TextColor(fg)
		ui.Text(c, i18n.T(i18n.KeyW4AssistantTheBotAndUserTracksOfTheSelectedBot)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		if aButton(c, i18n.T(i18n.KeyW4AssistantReadRefreshBotMemoryRefreshMemory), blocked || s.Scope.BotID == "").Clicked() {
			m.OnRefresh()
		}
		if s.Error != nil {
			ui.Text(c, s.Error.SentenceText()).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent).Selectable()
		}
		widgets.AckLine(c, "bot_memory:36", s.Notice)
		query := s.Query
		aInput(c.Key("bot-memory-search"), &query, coss.InputOptions{Label: i18n.T(i18n.KeyMiscAssistantSearchMemory), Disabled: blocked || s.Server.BotID == "" || m.OnSearch == nil}).OnChange(func() {
			if m.OnSearch != nil {
				m.OnSearch(query)
			}
		})
		if !s.Loaded {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantRefreshBeforeEditingOrRetrying)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		}
		if s.Server.BotID == "" {
			return
		}
		ui.Text(c, fmt.Sprintf(whaleSectionCopy("Host：%s\nBot：%s (%s) · 会话：%s", "Host: %s\nBot: %s (%s) · Session: %s"), m.HostLabel, s.BotName, s.Scope.BotID, s.SessionID)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted).Selectable()
		if !s.Writable {
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantReadOnlyOrWriteAuthorityUnavailable)).FontSize(fonttheme.InterfaceSize(11)).TextColor(accent)
		}
		ui.Row(c).Gap(design.Sp(2)).Children(func() {
			for _, track := range []string{"bot", "user"} {
				label := i18n.T(i18n.KeyMiscAssistantBot)
				if track == "user" {
					label = i18n.T(i18n.KeyMiscAssistantUser)
				}
				if aChoice(c, label, s.Track == track, blocked || s.Draft != nil || s.Track == track).Clicked() && m.OnTrack != nil {
					m.OnTrack(track)
				}
			}
		})
		disabled := blocked || !s.Loaded || !s.Writable || s.Draft != nil
		if strings.TrimSpace(s.Query) != "" {
			ui.Text(c, memorySearchStatus(s.SearchSource, len(s.Results))).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted).Selectable()
			for index, hit := range s.Results {
				ui.Text(c.Key(fmt.Sprintf("bot-memory-hit-%d", index)), memorySearchHitText(hit)).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
			}
		} else {
			active := s.Server.Track(s.Track)
			ui.Text(c, fmt.Sprintf(whaleSectionCopy("轨道：%s · %d / %d UTF-16 · 记忆版本：%s", "Track: %s · %d / %d UTF-16 · Memory revision: %s"), s.Track, pluginrpc.WhaleTextLength(active.Text), s.Server.Limit(s.Track), active.Revision)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted).Selectable()
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantHostRawContent)+active.Text).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
			if len(active.Entries) == 0 {
				ui.Text(c, i18n.T(i18n.KeyMiscAssistantNoParsedEntries)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			}
			for index, entry := range active.Entries {
				ui.Column(c.Key(fmt.Sprintf("bot-memory-entry-%s-%d", s.Track, index))).Gap(design.Sp(1)).Children(func() {
					ui.Text(c, entry).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
					ui.Row(c).Gap(design.Sp(1.75)).Children(func() {
						if m.OnEdit != nil && aButton(c, fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantEditEntry), index+1), disabled).Clicked() {
							m.OnEdit(index)
						}
						if m.OnDelete != nil && aDangerOutline(c, fmt.Sprintf(i18n.T(i18n.KeyMiscAssistantDeleteEntry), index+1), disabled).Clicked() {
							m.OnDelete(index)
						}
					})
				})
			}
			if m.OnEdit != nil && aButton(c, i18n.T(i18n.KeyMiscAssistantAddMemoryEntry), disabled).Clicked() {
				m.OnEdit(-1)
			}
		}
		if s.Draft != nil {
			d := s.Draft
			ui.Text(c, i18n.T(i18n.KeyMiscAssistantDraft2)+d.Track+" · "+d.BaseRevision).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
			if !d.Remove {
				input := d.Input
				aTextarea(c.Key("bot-memory-entry-editor"), &input, coss.TextareaOptions{Label: i18n.Pick("机器人记忆条目", "Bot memory entry"), MaxLines: 9, Disabled: blocked}).OnChange(func() {
					if m.OnChange != nil {
						m.OnChange(input)
					}
				})
			} else {
				ui.Text(c, i18n.T(i18n.KeyMiscAssistantEntryToRemove)+d.Input).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent).Selectable()
			}
			ui.Row(c).Gap(design.Sp(2)).Children(func() {
				if m.OnReview != nil && aPrimary(c, i18n.T(i18n.KeyMiscAssistantReviewMemorySave), blocked || !s.Loaded || !s.Writable).Clicked() {
					m.OnReview()
				}
				if m.OnDiscard != nil && aButton(c, i18n.T(i18n.KeyMiscAssistantDiscardDraft), blocked).Clicked() {
					m.OnDiscard()
				}
			})
		}
		if s.Review != nil {
			r := s.Review
			ui.Column(c.Key("bot-memory-review")).Border(1, accent).Radius(design.RadiusMD).Padding(design.Sp(2.5)).Gap(design.Sp(1.5)).Children(func() {
				ui.Text(c, i18n.T(i18n.KeyMiscAssistantReviewMemoryReplacement)).FontSize(fonttheme.InterfaceSize(13)).Bold().TextColor(fg)
				ui.Text(c, fmt.Sprintf(whaleSectionCopy("Host：%s\nBot：%s · 会话：%s\n轨道：%s · 记忆版本：%s", "Host: %s\nBot: %s · Session: %s\nTrack: %s · Memory revision: %s"), m.HostLabel, r.Command.BotID, r.Command.SessionID, r.Command.Track, r.Command.MemoryRevision)).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
				ui.Text(c, i18n.T(i18n.KeyW4AssistantThisReplacesTheWholeFileForThisTrack)).FontSize(fonttheme.InterfaceSize(12)).TextColor(accent)
				ui.Text(c, i18n.T(i18n.KeyW4AssistantUsesTheOriginalEntrySerializationTrimmi)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
				ui.Text(c, i18n.T(i18n.KeyMiscAssistantBeforeContent)+r.Before+i18n.T(i18n.KeyMiscAssistantAfterContent)+r.Command.Text).FontSize(fonttheme.InterfaceSize(12)).TextColor(fg).Selectable()
				ui.Row(c).Gap(design.Sp(2)).Children(func() {
					if m.OnDismiss != nil && aButton(c, i18n.T(i18n.KeyMiscAssistantBackToMemoryEdit), blocked).Clicked() {
						m.OnDismiss()
					}
					if m.OnConfirm != nil && aPrimary(c, i18n.T(i18n.KeyMiscAssistantConfirmTrackReplacement), blocked || !s.Loaded || !s.Writable).Clicked() {
						m.OnConfirm()
					}
				})
			})
		}
	})
}
