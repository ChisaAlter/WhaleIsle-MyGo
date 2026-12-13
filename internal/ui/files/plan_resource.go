package files

import (
	"context"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/planpreview"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
	"whaleisle/internal/ui/widgets/markdown"
)

// OpenPlanResource uses the existing right-pane tab owner, independently from
// editable workspace paths. It cannot save, approve, execute, or open a URL.
func (t *Tabs) OpenPlanResource(sessionID, expectedBinding string, doc planpreview.Document) string {
	if expectedBinding == "" || t.binding != expectedBinding {
		return "The plan resource belongs to an obsolete Host/session binding"
	}
	target, ok := planpreview.ParseAddress(doc.Address)
	if !ok || target.SessionID != sessionID {
		return "Invalid plan resource for the current session"
	}
	t.CancelPlanRead()
	t.planSession = sessionID
	// A durable address resolves from history, never from a live question's text.
	if target.Temporary {
		t.Plans.Observe(doc)
	}
	t.Pause()
	err := t.Plans.Navigate(sessionID, doc.Address)
	if err == "" {
		t.AllowPlanRead(t.Plans.ActiveAddress(sessionID))
	}
	return err
}

func (t *Tabs) SyncPlanSession(sessionID string) {
	if t.planSession != sessionID {
		t.CancelPlanRead()
	}
	t.planSession = sessionID
}

// CancelPlanRead retires a resource-only stream, never the chat follow stream.
func (t *Tabs) CancelPlanRead() {
	t.planReadAddress = ""
	if t.planRead != nil {
		t.planRead.Cancel()
		t.planRead = nil
	}
}

// AllowPlanRead is called only by explicit user navigation. It is not saved in
// layout, so recovery never opens a potentially activating follow stream.
func (t *Tabs) AllowPlanRead(address string) {
	t.CancelPlanRead()
	t.planReadAddress = address
}

func syncSubagentPlanRead(m Model, address string, target planpreview.Address) session.PlanResourceReadState {
	t := m.Tabs
	if !target.IsSubagent() {
		t.CancelPlanRead()
		return session.PlanResourceReadState{}
	}
	if _, ok := t.Plans.Current(m.PlanSnapshot.SelectedID); ok {
		t.CancelPlanRead()
		return session.PlanResourceReadState{}
	}
	if t.planReadAddress != address {
		return session.PlanResourceReadState{}
	}
	if m.ReadSubagentPlan == nil {
		return session.PlanResourceReadState{Error: "Addressed subagent plan history is unavailable"}
	}
	request := session.PlanResourceTarget{ParentSessionID: target.SessionID, ChildSessionID: target.ChildSessionID, Mode: target.Mode, CallID: target.ID}
	if !t.planRead.Matches(m.BindingID, request) {
		if t.planRead != nil {
			t.planRead.Cancel()
		}
		t.planRead = m.ReadSubagentPlan(context.Background(), m.BindingID, request, m.notify)
	}
	state := t.planRead.View()
	if state.Plan.CallID == target.ID && state.Error == "" && !state.Loading {
		t.Plans.Observe(planpreview.Document{Address: address, Title: state.Plan.Title, Markdown: state.Plan.Markdown})
	}
	return state
}

func observePlanHistory(m Model) {
	if m.Tabs == nil || !m.PlanSnapshot.ClientReady || !planpreview.HistoryMatchesBinding(m.PlanSnapshot.PlanHistoryBinding, m.BindingID) {
		return
	}
	for i := 0; i < m.PlanSnapshot.MessageCount(); i++ {
		message := m.PlanSnapshot.MessageAt(i)
		if plan, ok := session.SubmittedPlanFromEvent(message.Raw); ok {
			m.Tabs.Plans.Observe(planpreview.Document{Address: planpreview.PlanAddress(m.PlanSnapshot.SelectedID, plan.CallID), Title: plan.Title, Markdown: plan.Markdown})
		}
	}
}

func paintPlanTabs(c *ui.Context, m Model) {
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	if m.Tabs == nil {
		return
	}
	r := &m.Tabs.Plans
	sid := m.PlanSnapshot.SelectedID
	if len(r.SessionTabs(sid)) == 0 {
		return
	}
	ui.Row(c).FillWidth().Wrap().Gap(design.Sp(1)).Padding(design.Sp(1.5), design.Sp(2)).Children(func() {
		if !m.PlanOnly && widgets.Button(c, colors, label("文件", "Files"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Clicked() {
			m.Tabs.CancelPlanRead()
			r.ShowFiles(sid)
		}
		for _, address := range r.SessionTabs(sid) {
			name := label("计划", "Plan")
			if doc, ok := r.Documents[address]; ok && doc.Title != "" {
				name = doc.Title
			}
			if address == r.ActiveAddress(sid) {
				name = "▸ " + name
			}
			if coss.Button(c, name, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Pressed: address == r.ActiveAddress(sid)}).Tooltip(address).Clicked() {
				r.Navigate(sid, address)
				m.Tabs.AllowPlanRead(r.ActiveAddress(sid))
			}
			if coss.Button(c, "×", coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS}).Tooltip(label("关闭计划", "Close plan")).Clicked() {
				if r.ActiveAddress(sid) == address {
					m.Tabs.CancelPlanRead()
				}
				r.Close(sid, address)
			}
		}
	})
}

func paintPlanResource(c *ui.Context, m Model) bool {
	if m.Tabs == nil {
		return false
	}
	r := &m.Tabs.Plans
	sid := m.PlanSnapshot.SelectedID
	address := r.ActiveAddress(sid)
	if address == "" {
		m.Tabs.CancelPlanRead()
		return false
	}
	target, _ := planpreview.ParseAddress(address)
	readState := syncSubagentPlanRead(m, address, target)
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	fg, muted, accent := chrome.Color(colors.FG), chrome.Color(colors.Muted), chrome.Color(colors.Accent)
	root := ui.Column(c.Key("plan-resource:" + sid)).Fill().MinHeight(0).Gap(design.Sp(1.5))
	type navigation struct{ Current, Draft, Error string }
	nav := ui.Local(root, "address", func() navigation { return navigation{Current: address, Draft: address} })
	if nav.Current != address {
		nav.Current, nav.Draft, nav.Error = address, address, ""
	}
	root.Children(func() {
		paintPlanTabs(c, m)
		ui.Row(c).FillWidth().Padding(0, design.Sp(2)).Gap(design.Sp(1)).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				coss.Input(c, &nav.Draft, coss.InputOptions{Size: coss.InputSM, Label: label("计划资源地址", "Plan resource address")})
			})
			if widgets.Button(c, colors, label("前往", "Go"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}).Clicked() {
				nav.Error = r.Navigate(sid, nav.Draft)
				if nav.Error == "" {
					m.Tabs.AllowPlanRead(r.ActiveAddress(sid))
				}
			}
			if widgets.Button(c, colors, label("复制地址", "Copy address"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
				mygo.Clipboard.WriteText(address)
			}
		})
		if nav.Error != "" {
			ui.Text(c, nav.Error).TextColor(muted).FontSize(theme.InterfaceSize(12))
		}
		doc, ok := r.Current(sid)
		if !ok {
			target, _ := planpreview.ParseAddress(address)
			message := label("未找到这份计划", "This plan was not found")
			switch {
			case target.IsSubagent() && m.Tabs.planReadAddress != address:
				message = label("打开后只读加载子代理历史。", "Opening reads subagent history (read-only).")
				if widgets.Button(c, colors, label("打开子代理计划", "Open subagent plan"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}).Clicked() {
					m.Tabs.AllowPlanRead(address)
					if m.notify != nil {
						m.notify()
					}
				}
			case target.IsSubagent():
				message = readState.Error
				if message == "" {
					message = label("正在读取子代理计划…", "Reading subagent plan…")
				}
				if readState.Error != "" && widgets.Button(c, colors, label("重试", "Retry"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}).Clicked() {
					m.Tabs.AllowPlanRead(address)
					if m.notify != nil {
						m.notify()
					}
				}
			case target.Temporary:
				message = label("临时计划预览已失效，请从仍在等待审批的卡片重新打开。", "This temporary plan preview has expired. Reopen it from the pending review card.")
			case !m.PlanSnapshot.ClientReady || !planpreview.HistoryMatchesBinding(m.PlanSnapshot.PlanHistoryBinding, m.BindingID):
				message = label("等待当前会话历史…", "Waiting for current session history…")
			case m.PlanSnapshot.HistoryPageErr != nil:
				message = m.PlanSnapshot.HistoryPageErr.SentenceText()
				if m.OnLoadPlanHistory != nil && widgets.Button(c, colors, label("重试", "Retry"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}).Clicked() {
					m.OnLoadPlanHistory()
				}
			case m.PlanSnapshot.HistoryPageBusy:
				message = label("正在读取计划历史…", "Reading plan history…")
			case m.PlanSnapshot.HistoryHasMore:
				message = label("正在定位历史计划…", "Locating the historical plan…")
				if m.OnLoadPlanHistory != nil {
					m.OnLoadPlanHistory()
				}
			}
			ui.Text(c, message).TextColor(muted).Padding(design.Sp(2))
			return
		}
		ui.Row(c).FillWidth().Gap(design.Sp(2)).Padding(design.Sp(2)).Children(func() {
			ui.Text(c, doc.Title).Bold().TextColor(fg).Grow(1)
			if widgets.Button(c, colors, label("复制文档", "Copy document"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
				mygo.Clipboard.WriteText(doc.Markdown)
			}
		})
		ui.Text(c, label("只读计划文档", "Read-only plan document")).FontSize(theme.InterfaceSize(11)).TextColor(muted).Padding(0, design.Sp(2))
		ui.Scroll(c.Key("plan-body:" + address)).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(design.Sp(3)).Children(func() {
				markdown.View(c, doc.Markdown, markdown.Style{FontSize: 14, FG: fg, Muted: muted, Accent: accent, CodeBG: chrome.Color(colors.Field), InlineCodeBG: chrome.FrostInset(colors, m.SystemDark, markdown.InlineCodeBase(m.SystemDark)), CodeSurface: func(e ui.Element, radius float32) ui.Element {
					return chrome.FrostSurface(e, colors, m.SystemDark, chrome.Color(colors.Field), radius)
				}})
			})
		})
	})
	return true
}
