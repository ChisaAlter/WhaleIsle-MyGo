package browserpreview

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/localservers"
	"whaleisle/internal/ui/i18n"
)

func TestLocalServerDockStatusAndActions(t *testing.T) {
	prior := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prior) })
	port := localservers.Server{URL: "http://127.0.0.1:3000", Port: 3000}
	phase := []struct {
		name, zh, en                         string
		available, checked, servers, failure bool
	}{
		{"unavailable", "暂不能检查本机端口", "Local check unavailable", false, false, false, false},
		{"checking", "正在检查本机端口…", "Checking local ports…", true, false, false, false},
		{"checking-again", "正在重查 · 上次结果", "Checking · last results", true, false, true, false},
		{"empty", "未发现本机服务", "No local services found", true, true, false, false},
		{"found", "本机回环端口", "Local loopback ports", true, true, true, false},
		{"failed", "本机端口检查失败", "Local port check failed", true, true, false, true},
		{"partial", "部分本机端口检查失败", "Partial local results", true, true, true, true},
	}
	for _, locale := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		for _, alt := range []struct {
			width int
			dark  bool
		}{{220, false}, {220, true}, {380, false}, {380, true}} {
			for _, tc := range phase {
				t.Run(fmt.Sprintf("%s/%s/%d/dark=%v", locale, tc.name, alt.width, alt.dark), func(t *testing.T) {
					i18n.SetLocale(locale)
					request := &localDiscovery{checked: tc.checked}
					if tc.servers {
						request.servers = []localservers.Server{port}
					}
					if tc.failure {
						request.problem = "synthetic failure"
					}
					retries := 0
					var opened []string
					tt := ui.NewTester(func(c *ui.Context) {
						if alt.dark {
							c.SetTheme(ui.DarkTheme())
						}
						ui.Column(c).Fill().Children(func() {
							localServerDock(c, request, tc.available, func() { retries++ }, func(server localservers.Server) { opened = append(opened, server.URL) })
						})
					}, alt.width, 78)
					status := browserChromeLabel(tc.zh, tc.en)
					hasStatus := false
					for _, n := range tt.FlowSnapshot() {
						if n.Text == status && n.Role == ui.RoleStatus && n.Rect.W > 0 && n.Rect.X+n.Rect.W <= float32(alt.width) {
							hasStatus = true
						}
					}
					if !hasStatus {
						t.Fatalf("missing status %q in %v", status, tt.Texts())
					}
					if retries != 0 || len(opened) > 0 {
						t.Fatal("rendering took an action")
					}
					retry := browserChromeLabel("重新检查本机端口", "Retry local port check")
					open := browserChromeLabel("打开本机服务 ", "Open local service ") + port.URL
					if _, ok := tt.Find(retry); ok != tc.failure {
						t.Fatalf("wrong retry affordance: %v", tt.Texts())
					}
					if _, ok := tt.Find(open); ok != tc.servers {
						t.Fatalf("wrong port affordance: %v", tt.Texts())
					}
					if tc.failure {
						if err := tt.Click(retry); err != nil {
							t.Fatal(err)
						}
						if retries != 1 || len(opened) > 0 {
							t.Fatalf("retry had wrong effect: retries=%d opened=%v", retries, opened)
						}
					}
					if tc.servers {
						if err := tt.Click(open); err != nil {
							t.Fatal(err)
						}
						if len(opened) != 1 || opened[0] != port.URL {
							t.Fatalf("open used wrong address: %v", opened)
						}
					}
				})
			}
		}
	}
}
