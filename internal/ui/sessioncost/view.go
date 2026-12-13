// Package sessioncost renders Host-reported billing counters below the composer.
package sessioncost

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	cost "whaleisle/internal/store/sessioncost"
	"whaleisle/internal/store/settings"
	"whaleisle/internal/store/usage"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	fonttheme "whaleisle/internal/ui/theme"
)

var (
	costPrefsMemo struct {
		sync.Mutex
		raw                   string
		valid                 bool
		stats, show, official bool
	}
	costCalcMemo struct {
		sync.Mutex
		key             session.ProjectionKey
		selectedID      string
		settingsVersion uint64
		billing         usage.BillingSettings
		result          cost.Result
	}
	nowFunc = time.Now
)

type State struct {
	Open, ChildrenOpen bool
	SessionID          string
	NextTick           time.Time
}
type Model struct {
	Snapshot    session.ViewState
	Billing     usage.BillingView
	Preferences settings.ViewState
	State       *State
	OnPrices    func()
}

func preferences(v settings.ViewState) (stats, show, official bool) {
	stats = true
	var rawValue json.RawMessage
	found := false
	for _, ns := range v.Namespaces {
		if ns.NS == "ui-conversation" {
			rawValue = ns.Value
			found = true
			break
		}
	}
	if !found {
		return
	}
	rawStr := string(rawValue)
	costPrefsMemo.Lock()
	if costPrefsMemo.valid && costPrefsMemo.raw == rawStr {
		stats, show, official = costPrefsMemo.stats, costPrefsMemo.show, costPrefsMemo.official
		costPrefsMemo.Unlock()
		return
	}
	costPrefsMemo.Unlock()
	var fields map[string]json.RawMessage
	if json.Unmarshal(rawValue, &fields) != nil {
		return
	}
	_ = json.Unmarshal(fields["statsLine"], &stats)
	_ = json.Unmarshal(fields["sessionCost"], &show)
	_ = json.Unmarshal(fields["officialPeakValley"], &official)
	costPrefsMemo.Lock()
	costPrefsMemo.valid = true
	costPrefsMemo.raw = rawStr
	costPrefsMemo.stats, costPrefsMemo.show, costPrefsMemo.official = stats, show, official
	costPrefsMemo.Unlock()
	// Only accepted Host values affect display; failed or cancelled drafts stay local.

	return
}

func pricesEqual(a, b map[string]usage.ModelPrice) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va.PriceRates != vb.PriceRates || va.Flat != vb.Flat {
			return false
		}
		if (va.Idle == nil) != (vb.Idle == nil) {
			return false
		}
		if va.Idle != nil && *va.Idle != *vb.Idle {
			return false
		}
	}
	return true
}

func cachedCalculate(snap session.ViewState, billingView usage.BillingView) cost.Result {
	billing := billingView.Settings
	projKey := snap.RosterProjectionKey()
	if !projKey.Valid() {
		return cost.Calculate(snap.SelectedID, snap.CostSources, billing)
	}
	costCalcMemo.Lock()
	if costCalcMemo.key == projKey && costCalcMemo.selectedID == snap.SelectedID {
		if billingView.SettingsVersion != 0 {
			if costCalcMemo.settingsVersion == billingView.SettingsVersion {
				res := costCalcMemo.result
				costCalcMemo.Unlock()
				return res
			}
		} else if costCalcMemo.settingsVersion == 0 &&
			costCalcMemo.billing.PeakValleyEnabled == billing.PeakValleyEnabled &&
			pricesEqual(costCalcMemo.billing.Prices, billing.Prices) {
			res := costCalcMemo.result
			costCalcMemo.Unlock()
			return res
		}
	}
	costCalcMemo.Unlock()
	res := cost.Calculate(snap.SelectedID, snap.CostSources, billing)
	var pricesCopy map[string]usage.ModelPrice
	if billingView.SettingsVersion == 0 && billing.Prices != nil {
		pricesCopy = make(map[string]usage.ModelPrice, len(billing.Prices))
		for k, v := range billing.Prices {
			if v.Idle != nil {
				idle := *v.Idle
				v.Idle = &idle
			}
			pricesCopy[k] = v
		}
	}
	costCalcMemo.Lock()
	costCalcMemo.key = projKey
	costCalcMemo.selectedID = snap.SelectedID
	costCalcMemo.settingsVersion = billingView.SettingsVersion
	costCalcMemo.billing = usage.BillingSettings{Prices: pricesCopy, PeakValleyEnabled: billing.PeakValleyEnabled}
	costCalcMemo.result = res
	costCalcMemo.Unlock()
	return res
}

func phaseRefreshDelay(now, next time.Time) time.Duration {
	rem := next.Sub(now)
	if rem <= 0 {
		return time.Second
	}
	if rem <= time.Minute {
		d := rem % time.Second
		if d <= 0 {
			return time.Second
		}
		return d
	}
	d := rem % time.Minute
	if d <= 0 {
		d = time.Minute
	}
	if toFinalMinute := rem - time.Minute; toFinalMinute < d {
		d = toFinalMinute
	}
	return d
}

func formatPhaseCountdown(seconds int) string {
	if seconds < 0 {
		seconds = 0
	}
	if seconds > 60 {
		mins := (seconds + 59) / 60
		return fmt.Sprintf("%02d:%02d", mins/60, mins%60)
	}
	return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}

// compactCount renders a token count the way the reference status line does:
// 812, 12.3K, 77.7M.
func compactCount(value float64) string {
	if value < 0 {
		value = 0
	}
	if value < 1000 {
		return fmt.Sprintf("%.0f", value)
	}
	scaled := func(f float64) string {
		if f >= 100 {
			return fmt.Sprintf("%.0f", f)
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", f), ".0")
	}
	switch {
	case value < 1e6:
		return scaled(value/1e3) + "K"
	case value < 1e9:
		return scaled(value/1e6) + "M"
	default:
		return scaled(value/1e9) + "B"
	}
}

func costText(zh, en string) string {
	return i18n.Pick(zh, en)
}

func money(r cost.Result) string {
	if !r.Available {
		return i18n.T(i18n.KeyComposerCostMoneyUnavailable)
	}
	if r.Priced == 0 {
		return i18n.T(i18n.KeyComposerCostNoPrices)
	}
	v := fmt.Sprintf("¥%.2f", r.Cents/100)
	if r.Unpriced > 0 {
		v += i18n.T(i18n.KeyComposerCostPartlyUnpriced)
	}
	return v
}

func routeName(provider, model string) string {
	if provider == "" && model == "" {
		return costText("未知模型", "Unknown model")
	}
	if provider == "" {
		return model
	}
	if model == "" {
		return provider
	}
	return provider + "/" + model
}

func routeCostLabel(r cost.Result) string {
	if !r.Available {
		return i18n.T(i18n.KeyComposerCostMoneyUnavailable)
	}
	if r.Priced == 0 {
		return i18n.T(i18n.KeyComposerCostNoPrices)
	}
	v := fmt.Sprintf(costText("费用 ¥%.2f", "Cost ¥%.2f"), r.Cents/100)
	if r.Unpriced > 0 {
		v += i18n.T(i18n.KeyComposerCostPartlyUnpriced)
	}
	return v
}

func priceLines(p usage.ModelPrice) []string {
	fmtVal := func(v float64) string { return fmt.Sprintf("%.6g", v) }
	if p.Flat || p.Idle == nil {
		return []string{fmt.Sprintf(
			costText("价格：命中 %s / 未命中 %s / 输出 %s（元/百万 tokens）", "Price: hit %s / miss %s / output %s (CNY per million tokens)"),
			fmtVal(p.InputCacheHit), fmtVal(p.InputCacheMiss), fmtVal(p.Output),
		)}
	}
	return []string{
		fmt.Sprintf(
			costText("高峰：命中 %s / 未命中 %s / 输出 %s（元/百万 tokens）", "Peak: hit %s / miss %s / output %s (CNY per million tokens)"),
			fmtVal(p.InputCacheHit), fmtVal(p.InputCacheMiss), fmtVal(p.Output),
		),
		fmt.Sprintf(
			costText("空闲：命中 %s / 未命中 %s / 输出 %s（元/百万 tokens）", "Off-peak: hit %s / miss %s / output %s (CNY per million tokens)"),
			fmtVal(p.Idle.InputCacheHit), fmtVal(p.Idle.InputCacheMiss), fmtVal(p.Idle.Output),
		),
	}
}

// bucketTotal is the sum the status line reports for a session.
func bucketTotal(b cost.Bucket) float64 { return b.Hit + b.Miss + b.Output }

// cacheHitPercent is empty until the bucket has prompt tokens to divide.
func cacheHitPercent(b cost.Bucket) string {
	if b.Hit+b.Miss <= 0 {
		return ""
	}
	return fmt.Sprintf("%.1f%%", 100*b.Hit/(b.Hit+b.Miss))
}

func usageBucketLine(peak bool, b cost.Bucket) string {
	rate := ""
	if pct := cacheHitPercent(b); pct != "" {
		rate = " (" + pct + ")"
	}
	hit, miss, out := compactCount(b.Hit)+rate, compactCount(b.Miss), compactCount(b.Output)
	if peak {
		return fmt.Sprintf(costText("高峰 命中 %s · 未命中 %s · 输出 %s", "Peak hit %s · miss %s · output %s"), hit, miss, out)
	}
	return fmt.Sprintf(costText("空闲 命中 %s · 未命中 %s · 输出 %s", "Off-peak hit %s · miss %s · output %s"), hit, miss, out)
}

// tokensDetail is the panel's per-bucket breakdown.
func tokensDetail(b cost.Bucket) string {
	rate := ""
	if pct := cacheHitPercent(b); pct != "" {
		rate = " (" + pct + ")"
	}
	return fmt.Sprintf(costText("命中 %s · 未命中 %s · 输出 %s", "Hit %s · miss %s · output %s"),
		compactCount(b.Hit)+rate, compactCount(b.Miss), compactCount(b.Output))
}

// OwnsPerformanceStats reports that this package paints the composer's whole
// statistics line, including the decode-speed ("tok/s") and cache-hit clusters
// the conversation feature can also derive. The conversation's own performance
// row must stay off beside View while this is true.
const OwnsPerformanceStats = true

// dockLine is the composer's statistics strip: one centered row of compact
// clusters ("12 轮 280 步 · 237 tok/s", "77.7M tok · 缓存命中 99.7%"). It is the
// only place the composer reports those numbers; see OwnsPerformanceStats.
func dockLine(c *ui.Context, m Model, r cost.Result, stats bool, muted ui.Color) {
	var clusters []string
	if stats {
		memo := ui.Local(c.Root(), "dock-performance-history-derived", func() session.HistoryDerivedMemo { return session.HistoryDerivedMemo{} })
		perfTokens, perfMS, perfSteps := memo.RecordedPerformance(m.Snapshot)
		var parts []string
		if turns := len(m.Snapshot.TurnUsage); turns > 0 && perfSteps > 0 {
			parts = append(parts, fmt.Sprintf("%d %s %d %s", turns, i18n.T(i18n.KeyComposerDockTurns),
				perfSteps, i18n.T(i18n.KeyComposerDockSteps)))
		}
		if perfMS > 0 && perfTokens > 0 {
			parts = append(parts, fmt.Sprintf("%.0f %s", float64(perfTokens)*1000/float64(perfMS),
				i18n.T(i18n.KeyComposerDockSpeedUnit)))
		}
		if len(parts) > 0 {
			clusters = append(clusters, strings.Join(parts, " · "))
		}
	}
	if stats && r.Available {
		if total := bucketTotal(r.Total); total > 0 {
			parts := []string{fmt.Sprintf("%s %s", compactCount(total), i18n.T(i18n.KeyComposerDockTokenUnit))}
			if hit := cacheHitPercent(r.Total); hit != "" {
				parts = append(parts, fmt.Sprintf(i18n.T(i18n.KeyComposerDockCacheHit), hit))
			}
			clusters = append(clusters, strings.Join(parts, " · "))
		}
	}
	if len(clusters) == 0 {
		// Reference hides the strip until a turn has usage. Only an actual
		// unavailable cost read gets the fallback line.
		if stats && !r.Available {
			ui.Text(c, i18n.T(i18n.KeyComposerCostUnavailable)).FontSize(12).TextColor(muted).Padding(design.Sp(0.25), design.Sp(2))
		}
		return
	}
	ui.Row(c).Key("composer-dock-stats").FillWidth().Justify(ui.Center).Gap(design.Sp(3)).Children(func() {
		for _, text := range clusters {
			ui.Text(c, text).FontSize(12).TextColor(muted).Padding(design.Sp(0.25), design.Sp(2))
		}
	})
}

func View(c *ui.Context, m Model, muted ui.Color) {
	if m.Snapshot.SelectedID == "" || m.State == nil {
		return
	}
	if m.State.SessionID != m.Snapshot.SelectedID {
		*m.State = State{SessionID: m.Snapshot.SelectedID}
	}
	stats, show, official := preferences(m.Preferences)
	r := cachedCalculate(m.Snapshot, m.Billing)
	// .dock[data-composer-footer] keeps a 24 DIP floor even when every pill is
	// hidden (the stats pills render invisible placeholders, never unmount),
	// so the card always floats off the window edge; dropping the seat here
	// would let it sit flush the moment both switches are off or no usage has
	// landed yet. The 4 DIP card gap lives on the composer region's pad; the
	// 4 DIP bottom pad below mirrors .root's inset.
	ui.Column(c).Key("composer-dock").Label(costText("输入栏停靠区", "Composer dock")).FillWidth().MinHeight(24).Padding(0, design.Sp(2), design.Sp(1), design.Sp(2)).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
		dockLine(c, m, r, stats, muted)
		if !show {
			return
		}
		if official || strings.Contains(strings.ToLower(m.Snapshot.SelectedProvider), "deepseek") {
			now := nowFunc()
			peak, next := cost.Phase(now)
			delay := phaseRefreshDelay(now, next)
			m.State.NextTick = now.Add(delay)
			c.After(delay)
			seconds := int(next.Sub(now).Seconds())
			phase := i18n.T(i18n.KeyComposerDockOffPeak)
			hint := costText("空闲时段（北京时间工作日 12:00–14:00、18:00–次日 9:00 及周末全天）", "Off-peak hours (everything outside the peak windows, weekends included)")
			if peak {
				phase = i18n.T(i18n.KeyComposerDockPeak)
				hint = costText("高峰时段（北京时间工作日 9:00–12:00、14:00–18:00）", "Peak hours (Beijing 9:00–12:00 and 14:00–18:00 on weekdays)")
			}
			ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyComposerDockPeakSwitch), phase,
				formatPhaseCountdown(seconds))).
				FontSize(fonttheme.InterfaceSize(11)).TextColor(muted).Tooltip(hint)
		}
		label := i18n.T(i18n.KeyComposerCostEstimate) + "：" + money(r)
		if !m.Billing.Loaded && r.Available {
			label = i18n.T(i18n.KeyComposerCostEstimate) + "：" + i18n.T(i18n.KeyComposerCostPricesLoading)
		}
		trigger := coss.Button(c, label, coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Pressed: m.State.Open})
		if trigger.Clicked() {
			m.State.Open = !m.State.Open
		}
		if !m.Snapshot.ClientReady {
			ui.Text(c, i18n.T(i18n.KeyComposerCostOffline)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		}
		if r.Partial {
			ui.Text(c, i18n.T(i18n.KeyComposerCostPartial)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		}
		if !m.State.Open {
			return
		}
		wasOpen := m.State.Open
		ui.PopoverBase(c, trigger, &m.State.Open, func(panel ui.Element) {
			w, _ := c.Size()
			panel = chrome.PopoverReveal(c, chrome.FrostSurface(panel.AttachTo(trigger, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, design.Sp(2), 0).Width(max(0, min(480, w-24))).MaxHeight(360).Border(.5, c.Theme().Border).Padding(design.Sp(4)), fonttheme.ResolveWithSystem(fonttheme.IDSystem, c.Theme().Dark).ActiveFor(c, c.Theme().Dark), c.Theme().Dark, c.Theme().Background, 12).Shadow(0, 6, 24, 0, design.TW.Black.Alpha(.12)))
			panel.Children(func() {
				ui.Scroll(c).FillWidth().MaxHeight(328).Children(func() {
					ui.Column(c).FillWidth().Gap(design.Sp(1)).Children(func() {
						ui.Text(c, costText("会话累计费用", "Session cost")+" · "+money(r)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
						ui.Text(c, i18n.T(i18n.KeyComposerCostNotABill)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
						if m.Billing.Err != nil {
							ui.Text(c, m.Billing.Err.SentenceText()).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
						}
						if len(r.Rows) == 0 && (m.Snapshot.SelectedProvider != "" || m.Snapshot.SelectedModel != "") {
							name := routeName(m.Snapshot.SelectedProvider, m.Snapshot.SelectedModel)
							if p, ok := usage.ResolveModelPrice(m.Snapshot.SelectedProvider, m.Snapshot.SelectedModel, m.Billing.Settings.Prices); ok {
								ui.Text(c, name).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
								for _, line := range priceLines(p) {
									ui.Text(c, line).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
								}
							} else {
								ui.Text(c, name+" · "+costText("没有设置价格", "No price set")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
							}
						}
						for _, row := range r.Rows {
							renderModelRow(c, row, muted)
						}
						if r.Children > 0 {
							if coss.Button(c, childSummary(m, r.Children), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Pressed: m.State.ChildrenOpen}).Clicked() {
								m.State.ChildrenOpen = !m.State.ChildrenOpen
							}
							if m.State.ChildrenOpen {
								renderChildren(c, m, muted)
							}
						}
						noPriceHint := costText("在 设置 → 消耗统计 → 计费设置 中设置模型价格", "Set model prices in Settings → Usage stats → Billing settings")
						if m.OnPrices != nil {
							if coss.Button(c, noPriceHint, coss.ButtonOptions{Variant: coss.ButtonLink, Size: coss.ButtonXS}).Clicked() {
								m.OnPrices()
							}
						} else if r.Priced == 0 || r.Unpriced > 0 {
							ui.Text(c, noPriceHint).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
						}
					})
				})
			})
		})
		if wasOpen && !m.State.Open {
			trigger.Focus()
		}
	})
}

func renderModelRow(c *ui.Context, row cost.Row, muted ui.Color) {
	name := routeName(row.Provider, row.Model)
	price := costText("没有设置价格", "No price set")
	if row.Priced {
		price = fmt.Sprintf(costText("费用 ¥%.2f", "Cost ¥%.2f"), row.Cents/100)
	}
	ui.Text(c, name+" · "+price).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	if row.Peak != nil {
		ui.Text(c, usageBucketLine(true, *row.Peak)).
			FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	}
	if row.OffPeak != nil {
		ui.Text(c, usageBucketLine(false, *row.OffPeak)).
			FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	}
	if row.Priced {
		if row.PriceSource == "official" {
			ui.Text(c, costText("官方价格", "Official prices")).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		}
		for _, line := range priceLines(row.Price) {
			ui.Text(c, line).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
		}
	}
}

func renderChildren(c *ui.Context, m Model, muted ui.Color) {
	selected := map[string]bool{m.Snapshot.SelectedID: true}
	for changed := true; changed; {
		changed = false
		for _, s := range m.Snapshot.CostSources {
			if s.Origin == "subagent" && selected[s.Parent] && !selected[s.ID] {
				selected[s.ID] = true
				changed = true
			}
		}
	}
	seen := map[string]bool{}
	shown, remaining := 0, 0
	for _, s := range m.Snapshot.CostSources {
		if s.ID == m.Snapshot.SelectedID || !selected[s.ID] || seen[s.ID] || s.Usage == nil || len(s.Usage.Models) == 0 {
			continue
		}
		seen[s.ID] = true
		if shown >= 10 {
			remaining++
			continue
		}
		shown++
		own := cost.Calculate(s.ID, []cost.Source{s}, m.Billing.Settings)
		name := s.Name
		if name == "" {
			name = s.ID
		}
		ui.Text(c, name+" · "+routeCostLabel(own)+" · "+tokensDetail(own.Total)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	}
	if remaining > 0 {
		ui.Text(c, fmt.Sprintf(costText("还有 %d 个", "%d more"), remaining)).FontSize(fonttheme.InterfaceSize(11)).TextColor(muted)
	}
}

func childSummary(m Model, n int) string {
	sources := append([]cost.Source(nil), m.Snapshot.CostSources...)
	for i := range sources {
		if sources[i].ID == m.Snapshot.SelectedID {
			sources[i].Usage = &cost.Projection{Models: []cost.Route{}}
		}
	}
	r := cost.Calculate(m.Snapshot.SelectedID, sources, m.Billing.Settings)
	summary := fmt.Sprintf(costText("子代理 %d 个", "Subagents (%d)"), n)
	return fmt.Sprintf("%s · %s · %s ▾", summary, routeCostLabel(r), tokensDetail(r.Total))
}
