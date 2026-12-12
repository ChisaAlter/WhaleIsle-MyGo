package chat

import (
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/egoist/mygo/ui"
	manager "whaleisle/internal/pluginmanager"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/pagekit"
)

type recommendationReviewState struct {
	mu   sync.Mutex
	view session.PluginRecommendation
}

func recommendationCopy(zh, en string) string { return i18n.Pick(zh, en) }

func plainRecommendationText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n")))
}

// Only the live primary transcript can request catalog metadata; generic
// tool views, assistant prose, inspection and child history do not get a callback.
func pluginRecommendationView(c *ui.Context, m Model, msg session.Message) {
	card, ok := session.OfficialPluginProposal(msg.Tool)
	if !ok || m.HistoryStore == nil || m.GroupRoom || !m.Snapshot.HistoryReady || !m.Snapshot.ClientReady {
		return
	}
	view := m.Snapshot
	epoch := strconv.FormatUint(view.ComposerHostGeneration, 10) + "/" + strconv.FormatUint(view.ComposerSessionGeneration, 10)
	root := ui.Column(c.Key("plugin-recommendation/" + epoch + "/" + msg.ID)).FillWidth().MinWidth(0).Gap(design.Sp(2))
	state := ui.Local(root, "review", func() recommendationReviewState { return recommendationReviewState{} })
	root.Children(func() {
		coss.Card(c, coss.CardOptions{}, func() {
			state.mu.Lock()
			v := state.view
			state.mu.Unlock()
			pagekit.Strong(c, recommendationCopy("插件推荐", "Plugin recommendation")).FillWidth()
			if v.Status == "available" {
				title := plainRecommendationText(manager.Text(v.Title).Resolve(i18n.Locale()))
				if title == "" {
					title = plainRecommendationText(v.Package)
				}
				coss.Badge(c, recommendationCopy("Host 已核验 · 官方", "Host verified · Official"), coss.BadgeOptions{Variant: coss.BadgeOutline, Size: coss.BadgeSM})
				pagekit.Strong(c, title).FillWidth().Selectable()
				if desc := plainRecommendationText(manager.Text(v.Description).Resolve(i18n.Locale())); desc != "" {
					pagekit.Body(c, desc).FillWidth().MinWidth(0).Selectable()
				}
				if v.Enabled {
					pagekit.Caption(c, recommendationCopy("此插件已经启用。", "This plugin is already enabled.")).FillWidth()
				} else {
					pagekit.Caption(c, recommendationCopy("这里仅供审阅，可到「插件」页管理。", "This is a review only. Manage it from Plugins.")).FillWidth()
				}
				return
			}
			label := recommendationCopy("审阅插件推荐", "Review plugin recommendation")
			if v.Status == "reading" {
				pagekit.Caption(c, recommendationCopy("正在等待当前 Host 核验…", "Waiting for the current Host to verify…")).Role(ui.RoleStatus).FillWidth()
			} else if v.Status == "unavailable" || v.Status == "stale" {
				pagekit.Caption(c, recommendationCopy("当前 Host 未能核实这条推荐。没有安装或启用插件。", "The current Host could not verify this recommendation. No plugin was installed or enabled.")).Role(ui.RoleStatus).FillWidth()
			}
			if coss.Button(c, label, coss.ButtonOptions{Key: "plugin-recommendation-review", Variant: coss.ButtonOutline,
				Size: coss.ButtonSM, Icon: coss.IconPuzzle, Disabled: v.Status == "reading", Loading: v.Status == "reading",
			}).Clicked() {
				services := c.Services()
				state.mu.Lock()
				state.view = session.PluginRecommendation{Status: "reading"}
				state.mu.Unlock()
				if !m.HistoryStore.StartPluginRecommendationReview(view, card, func(result session.PluginRecommendation) {
					state.mu.Lock()
					state.view = result
					state.mu.Unlock()
					services.Invalidate()
				}) {
					state.mu.Lock()
					state.view = session.PluginRecommendation{Status: "stale"}
					state.mu.Unlock()
					services.Invalidate()
				}
			}
		}).FillWidth()
	})
}
