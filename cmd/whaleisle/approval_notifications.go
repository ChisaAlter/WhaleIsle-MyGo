package main

import (
	"context"
	"crypto/rand"
	"net"
	"net/url"
	"strings"

	"github.com/egoist/mygo"
	"whaleisle/internal/config"
	"whaleisle/internal/dsh"
	"whaleisle/internal/harness"
	"whaleisle/internal/store/interaction"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	interui "whaleisle/internal/ui/interaction"
)

const approvalNoticePrefix = "whaleisle-approval:"

type approvalNoticeKey struct {
	agent, id               string
	request, plan, question bool
}

func approvalNoticeKeyFor(target interaction.ApprovalNoticeTarget) approvalNoticeKey {
	key := approvalNoticeKey{agent: target.AgentID, id: target.EventID, plan: target.PlanReview, question: target.PermissionQuestion}
	if target.RequestID != "" {
		key.id, key.request = target.RequestID, true
	}
	return key
}

type approvalNoticeDelivery struct {
	target interaction.ApprovalNoticeTarget
	close  func()
}

// Only the main thread owns visible deliveries. The dedupe marker belongs to
// the Host client, not to one reconnect of the same events carrier.
type approvalNoticeCenter struct {
	owner   *dsh.Client
	seen    map[approvalNoticeKey]bool
	active  map[approvalNoticeKey]*approvalNoticeDelivery
	revoked bool // fails closed for this app run if turning off cannot be saved
}

func (r *approvalNoticeCenter) drop(key approvalNoticeKey) {
	if n := r.active[key]; n != nil {
		delete(r.active, key)
		if n.close != nil {
			n.close()
		}
	}
}

func (r *approvalNoticeCenter) dismiss() {
	for key := range r.active {
		r.drop(key)
	}
}

type presentApprovalNotice func(mygo.NotificationOptions, func() bool, func()) func()

func approvalNotificationOptions() mygo.NotificationOptions {
	return mygo.NotificationOptions{
		ID: approvalNoticePrefix + rand.Text(), Group: "whaleisle-approvals", Silent: true,
		Title: i18n.Pick("有审批待处理", "Approval needed"),
		Body:  i18n.Pick("打开应用查看。", "Open the app to review."),
	}
}

func (r *approvalNoticeCenter) sync(owner *dsh.Client, allowed, background bool, targets []interaction.ApprovalNoticeTarget,
	current func(interaction.ApprovalNoticeTarget) bool, present presentApprovalNotice, open func(interaction.ApprovalNoticeTarget)) {
	if r.owner != owner {
		r.dismiss()
		r.owner, r.seen = owner, nil
	}
	for key, n := range r.active {
		if !allowed || !current(n.target) {
			r.drop(key)
		}
	}
	if owner == nil || !allowed || !background || present == nil {
		return
	}
	for _, target := range targets {
		key := approvalNoticeKeyFor(target)
		if r.seen[key] || !current(target) {
			continue
		}
		if r.seen == nil {
			r.seen = map[approvalNoticeKey]bool{}
		}
		if r.active == nil {
			r.active = map[approvalNoticeKey]*approvalNoticeDelivery{}
		}
		n := &approvalNoticeDelivery{target: target}
		r.seen[key], r.active[key] = true, n
		valid := func() bool { return r.owner == owner && r.active[key] == n && current(target) }
		n.close = present(approvalNotificationOptions(), valid, func() {
			if !valid() {
				return
			}
			r.drop(key)
			open(target)
		})
		if r.active[key] != n && n.close != nil {
			// A presenter may finish or activate while a native loop is pumped.
			n.close()
		}
	}
}

type approvalNoticeScope struct {
	ctx        context.Context
	win        *mygo.Window
	client     *dsh.Client
	sessions   *session.Store
	inter      *interaction.Store
	cfg        *config.Store
	generation int
}

func (s *mainState) approvalScopeCurrentLocked(a approvalNoticeScope) bool {
	st := s.bootStatus
	return a.ctx.Err() == nil && !s.quitting && s.win == a.win && s.sessions == a.sessions &&
		s.interactions == a.inter && s.cfgStore == a.cfg &&
		s.dshClient == a.client && s.dshMuxReady && st.State == harness.Ready &&
		st.Generation > 0 && st.Generation == a.generation &&
		st.Endpoint.Origin == a.client.Endpoint.Origin && st.Endpoint.Cookie == a.client.Endpoint.Cookie &&
		approvalLoopbackOrigin(st.Endpoint.Origin)
}

func approvalLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.Port() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func (s *mainState) approvalScopeAllowed(a approvalNoticeScope) bool {
	s.mu.Lock()
	current := s.approvalScopeCurrentLocked(a)
	s.mu.Unlock()
	return current && !a.win.IsDestroyed() && !isolatedDesktopRun() &&
		!s.approvalNotices.revoked && a.cfg.ApprovalNotificationsEnabled()
}

func (s *mainState) refreshApprovalNotices(ctx context.Context, win *mygo.Window, client *dsh.Client, sessions *session.Store, inter *interaction.Store) {
	if win == nil || client == nil || sessions == nil || inter == nil {
		return
	}
	s.mu.Lock()
	a := approvalNoticeScope{ctx: ctx, win: win, client: client, sessions: sessions, inter: inter, cfg: s.cfgStore, generation: s.bootStatus.Generation}
	owned := s.approvalScopeCurrentLocked(a)
	s.mu.Unlock()
	r := &s.approvalNotices
	if !owned || a.cfg == nil {
		if r.owner == client {
			r.dismiss()
		}
		return
	}
	allowed := !r.revoked && a.cfg.ApprovalNotificationsEnabled() && !isolatedDesktopRun()
	if !allowed {
		if r.owner == client {
			r.dismiss()
		}
		return
	}

	current := func(target interaction.ApprovalNoticeTarget) bool {
		if !s.approvalScopeAllowed(a) || !inter.ApprovalNoticeCurrent(target) || !sessions.CanReviewApprovalInSession(client, target.AgentID) {
			return false
		}
		// A newer approval, question or plan review takes the card's place.
		// Never open a different card than the reminder was issued for.
		view, shown := interui.SelectComposerInteraction(inter.SnapshotForAgent(target.AgentID))
		return shown && view.Pending[0].EventID == target.EventID
	}
	background := approvalAppBackground(win)
	var targets []interaction.ApprovalNoticeTarget
	if background {
		for _, pending := range inter.Snapshot().Value.Pending {
			if pending.Event == interaction.EventApproval || pending.Event == interaction.EventUserQuestions {
				if target, ok := inter.CaptureApprovalNotice(pending.EventID); ok {
					targets = append(targets, target)
				}
			}
		}
	}
	r.sync(client, allowed, background, targets, current, presentNativeApprovalNotice(ctx, win), func(target interaction.ApprovalNoticeTarget) {
		if !current(target) || !sessions.SelectApprovalReviewSession(client, target.AgentID) || !current(target) ||
			sessions.SelectedSessionID() != target.AgentID {
			return
		}
		s.mu.Lock()
		if !s.approvalScopeCurrentLocked(a) {
			s.mu.Unlock()
			return
		}
		// Switch the layout before modifying it, then reveal only the parent
		// conversation already selected by the verified roster.
		reclaimSessionWebSurfaces := s.selectWorkspaceSessionLocked()
		s.layout.Workspace.RevealApprovalReview()
		s.filesPaneOpen = false
		s.chatPaneTab = "chat"
		s.setMainRouteLocked(routeConversation)
		s.mu.Unlock()
		if reclaimSessionWebSurfaces != nil {
			reclaimSessionWebSurfaces()
		}
		s.syncMainRouteResources()
		if current(target) {
			s.showMainWindow()
			win.Invalidate()
		}
	})
}

func (s *mainState) bindApprovalNoticeWindow(win *mygo.Window) {
	refresh := func() {
		win.Update(func() {
			s.mu.Lock()
			client, sessions, inter := s.dshClient, s.sessions, s.interactions
			s.mu.Unlock()
			s.refreshApprovalNotices(s.dshContext(), win, client, sessions, inter)
		})
	}
	off := mygo.App.OnDidResignActive(refresh)
	win.OnHide(refresh)
	win.OnMinimize(refresh)
	win.OnClosed(func() {
		off()
		s.mu.Lock()
		current := s.win == win
		s.mu.Unlock()
		if current {
			s.approvalNotices.dismiss()
		}
	})
}

func approvalAppBackground(win *mygo.Window) bool {
	focused := mygo.FocusedWindow()
	if focused != nil && !focused.IsDestroyed() && focused.IsVisible() && !focused.IsMinimized() && focused.IsFocused() {
		return false
	}
	return !win.IsVisible() || win.IsMinimized() || !win.IsFocused()
}

func presentNativeApprovalNotice(ctx context.Context, win *mygo.Window) presentApprovalNotice {
	return func(options mygo.NotificationOptions, valid func() bool, activate func()) func() {
		n := mygo.NewNotification(options)
		n.OnClick(func() {
			if !win.IsDestroyed() {
				win.Update(activate)
			}
		})
		stop := context.AfterFunc(ctx, func() {
			if !win.IsDestroyed() {
				win.Update(n.Close)
			}
		})
		win.Update(func() {
			if !valid() || win.IsDestroyed() || !approvalAppBackground(win) || !systemNotificationsSupported() {
				return
			}
			if n.Show() == nil && !valid() {
				n.Close()
			}
		})
		return func() {
			stop()
			n.Close()
		}
	}
}
