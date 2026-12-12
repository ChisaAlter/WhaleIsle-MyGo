package browserpreview

import (
	"context"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/localservers"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/widgets"
)

type localDiscovery struct {
	cancel    context.CancelFunc
	workspace string
	servers   []localservers.Server
	problem   string
	checked   bool // First result, including an empty one, settles the initial check.
}

func (b *Controller) stopLocalDiscovery() {
	if b.discovery != nil {
		b.discovery.cancel()
		b.discovery = nil
	}
}

// Called on the UI thread. A hidden/closed panel or changed workspace retires
// its request, so late results never update another pane or change its URL.
func (b *Controller) applyLocalServers(ctx context.Context, request *localDiscovery, result localservers.Discovery) bool {
	if ctx.Err() != nil || b.discovery != request {
		return false
	}
	scope, err := b.browserWorkspace()
	if err != nil || scope.key != request.workspace {
		return false
	}
	request.servers, request.problem, request.checked = result.Servers, result.Error, true
	return true
}

func (b *Controller) resumeLocalDiscovery(t *Tab) {
	scope, err := b.browserWorkspace()
	if err != nil || t.source != nil || t.Document != nil || t.HTML != nil || t.Media != nil {
		b.stopLocalDiscovery()
		return
	}
	if b.discovery != nil && b.discovery.workspace == scope.key {
		return
	}
	b.startLocalDiscovery(scope, nil)
}

func (b *Controller) localDiscoveryOwner(t *Tab, request *localDiscovery) (browserWorkspace, bool) {
	if request == nil || b.discovery != request || b.current() != t || !browserWebTab(t) || !t.toolsExpanded {
		return browserWorkspace{}, false
	}
	scope, err := b.browserWorkspace()
	return scope, err == nil && scope.key == request.workspace
}

func (b *Controller) retryLocalDiscovery(t *Tab, request *localDiscovery) {
	scope, live := b.localDiscoveryOwner(t, request)
	if live && request.checked && request.problem != "" {
		b.startLocalDiscovery(scope, request.servers)
	}
}

func (b *Controller) startLocalDiscovery(scope browserWorkspace, previous []localservers.Server) {
	if b.parent == nil || b.parent.IsDestroyed() {
		return
	}
	b.stopLocalDiscovery()
	ctx, cancel := context.WithCancel(context.Background())
	request := &localDiscovery{cancel: cancel, workspace: scope.key, servers: previous}
	b.discovery = request
	parent := b.parent
	localservers.Watch(ctx, 3*time.Second, func(result localservers.Discovery) {
		applied := make(chan struct{})
		parent.Update(func() {
			defer close(applied)
			if !b.applyLocalServers(ctx, request, result) {
				cancel()
				if b.discovery == request {
					b.discovery = nil
				}
			}
		})
		select {
		case <-ctx.Done():
		case <-applied:
		}
	})
}

func (b *Controller) localServerControls(c *ui.Context, t *Tab) {
	request := b.discovery
	scope, err := b.browserWorkspace()
	available := err == nil && request != nil && scope.key == request.workspace
	localServerDock(c, request, available, func() { b.retryLocalDiscovery(t, request) }, func(server localservers.Server) {
		if _, live := b.localDiscoveryOwner(t, request); live {
			// Navigate resolves current workspace ownership at the actual click.
			b.Navigate(server.URL)
		}
	})
}

func localServerDock(c *ui.Context, request *localDiscovery, available bool, retry func(), open func(localservers.Server)) {
	title := browserChromeLabel("暂不能检查本机端口", "Local check unavailable")
	detail := browserChromeLabel("需要已就绪的会话或工作区。", "A ready session or workspace is required.")
	state := widgets.StateIdle
	hasServers, hasError := false, false
	if available && request != nil {
		hasServers = len(request.servers) != 0
		hasError = request.checked && request.problem != ""
		detail = browserChromeLabel("只检查本机回环的固定开发端口。仅确认 TCP 连通，不会启动服务，也不代表网页可用。", "Fixed development ports on this computer only. A TCP connection does not confirm a web page. No services are started.")
		switch {
		case !request.checked:
			title, state = browserChromeLabel("正在检查本机端口…", "Checking local ports…"), widgets.StateRunning
			if hasServers {
				title = browserChromeLabel("正在重查 · 上次结果", "Checking · last results")
			}
		case hasError:
			title, state = browserChromeLabel("本机端口检查失败", "Local port check failed"), widgets.StateError
			if hasServers {
				title, state = browserChromeLabel("部分本机端口检查失败", "Partial local results"), widgets.StateWarning
			}
			detail = browserChromeLabel("将自动重试，也可立即重查。", "Checks retry automatically. You can also retry now.") + "\n" + errcopy.SentenceText(request.problem) + "\n" + detail
		case hasServers:
			title, state = browserChromeLabel("本机回环端口", "Local loopback ports"), widgets.StateDone
		default:
			title = browserChromeLabel("未发现本机服务", "No local services found")
		}
	}
	// A fixed-height row keeps the browsed surface stable. The short chips have
	// full addresses in their tooltips and accessible names.
	dock := ui.Row(c.Key("local-server-dock")).Role(ui.RoleGroup).Label(browserChromeLabel("本机回环服务", "Local loopback services")).FillWidth().MinWidth(0).Height(30).Gap(design.Sp(1.5)).AlignItems(ui.Center)
	focusedPort := ui.Local(dock, "focused-port", func() int { return 0 })
	dock.Children(func() {
		widgets.StateDot(c, state)
		ui.Text(c, title).Role(ui.RoleStatus).SingleLine().MinWidth(0).Shrink(1).FontSize(design.TextXS.Size).TextColor(widgets.StateColor(c.Theme(), state)).Tooltip(detail)
		if hasError && retry != nil {
			action := browserChromeLabel("重新检查本机端口", "Retry local port check")
			button := coss.Button(c, browserChromeLabel("重试", "Retry"), coss.ButtonOptions{
				Variant: coss.ButtonGhost, Size: coss.ButtonXS, Key: "retry-local-ports",
			}).Label(action).Tooltip(action)
			if button.Clicked() {
				retry()
			}
		}
		if !hasServers || open == nil {
			*focusedPort = 0
			return
		}
		// Keep at least one port chip usable in the narrow dock; let the
		// localized status ellipsize before clipping every actionable chip.
		ui.ScrollHorizontal(c).Grow(1).MinWidth(56).Children(func() {
			ui.Row(c).Gap(design.Sp(1)).Children(func() {
				nextFocused := 0
				for _, server := range request.servers {
					addressLabel := browserChromeLabel("打开本机服务 ", "Open local service ") + server.URL
					btn := coss.Button(c, ":"+strconv.Itoa(server.Port), coss.ButtonOptions{
						Variant: coss.ButtonOutline, Size: coss.ButtonXS, Key: server.Port,
					}).Label(addressLabel).Tooltip(server.URL)
					if btn.Focused() {
						nextFocused = server.Port
						if *focusedPort != server.Port {
							btn.ScrollIntoView()
						}
					}
					if btn.Clicked() {
						open(server)
					}
				}
				*focusedPort = nextFocused
			})
		})
	})
}
