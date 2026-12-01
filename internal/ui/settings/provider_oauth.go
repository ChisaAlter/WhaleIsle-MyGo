package settings

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/provideroauth"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
)

// ProviderOAuthAccess is the Models page's narrow projection of the desktop
// provideroauth controller. The UI sends intents and renders snapshots; it
// never reaches into dsh.Client or a browser itself.
type ProviderOAuthAccess struct {
	Snapshot      provideroauth.Snapshot
	OnStart       func(provider string)
	OnCancel      func(provider string)
	OnOpenBrowser func(provider string)
	OnRespond     func(provider, promptID string, answer *string)
	OnSignOut     func(provider string)
	OnManageUsage func(provider string)
}

func providerOAuthIsChatGPT(provider string) bool {
	return provider == "openai" || provider == "openai-codex"
}

func providerOAuthSignInLabel(row provideroauth.ProviderSnapshot) string {
	if providerOAuthIsChatGPT(row.Provider) {
		return providerCopy("使用 ChatGPT 登录", "Sign in with ChatGPT")
	}
	label := strings.TrimSpace(row.Method.Label)
	if label == "" || strings.EqualFold(label, "oauth") {
		label = row.Label
	}
	return providerCopy("使用 ", "Sign in with ") + label + providerCopy(" 登录", "")
}

func providerOAuthConnectedLabel(row provideroauth.ProviderSnapshot) string {
	if providerOAuthIsChatGPT(row.Provider) {
		return providerCopy("已通过 ChatGPT 登录", "Connected with ChatGPT")
	}
	return providerCopy("已通过 ", "Connected with ") + row.Label + providerCopy(" 登录", "")
}

func providerOAuthRow(access *ProviderOAuthAccess, provider string) (provideroauth.ProviderSnapshot, bool) {
	if access == nil {
		return provideroauth.ProviderSnapshot{}, false
	}
	row, ok := access.Snapshot.Provider(provider)
	return row, ok && row.Offered
}

// providerOAuthRowControl is the collapsed provider-row action. It stays
// compact; explanatory copy, prompts and failures live in the editor body.
func providerOAuthRowControl(c *ui.Context, access *ProviderOAuthAccess, provider string) {
	row, ok := providerOAuthRow(access, provider)
	if !ok {
		return
	}
	phase := row.Attempt.Phase()
	switch {
	case phase == provideroauth.PhaseStarting || phase == provideroauth.PhaseAwaitingBrowser || phase == provideroauth.PhaseAwaitingPrompt:
		if modelPill(c, providerCopy("取消登录", "Cancel sign-in"), false, true, access.OnCancel == nil).Clicked() && access.OnCancel != nil {
			access.OnCancel(provider)
		}
	case row.Record.Configured:
		ui.Text(c, providerOAuthConnectedLabel(row)).Shrink(0).FontSize(fonttheme.InterfaceSize(12)).TextColor(c.Theme().Success)
	default:
		disabled := access.OnStart == nil || phase == provideroauth.PhaseUnavailable || !access.Snapshot.Connected
		if modelPill(c, providerOAuthSignInLabel(row), true, true, disabled).Clicked() && !disabled {
			access.OnStart(provider)
		}
	}
}

func providerOAuthFailureDetail(f provideroauth.Failure) string {
	if f.Message == "" {
		return f.Code
	}
	if f.Code == "" {
		return f.Message
	}
	return f.Message + " (" + f.Code + ")"
}

func providerOAuthBrowserProblem(c *ui.Context, row provideroauth.ProviderSnapshot) {
	problem, ok := row.Attempt.Problem()
	if !ok {
		return
	}
	sentence := providerCopy("浏览器授权页面没有打开。请检查系统浏览器，然后再试。", "The browser authorization page did not open. Check the system browser and try again.")
	if problem.Kind != provideroauth.ErrorBrowserOpen {
		sentence = providerCopy("授权信息没有送达 Host，请重试。", "The authorization response could not reach the Host. Try again.")
	}
	settingsFailureLine(c, "provider-oauth/problem/"+row.Provider, sentence, providerOAuthFailureDetail(problem))
}

func providerOAuthFailureSentence(failure provideroauth.Failure, hasFailure bool) string {
	fallback := providerCopy("授权登录没有完成，请重试。", "Authorization sign-in did not complete. Try again.")
	if !hasFailure {
		return fallback
	}
	switch failure.Kind {
	case provideroauth.ErrorUnavailable:
		return providerCopy("当前 Host 没有提供授权登录接口，无法完成登录。", "This Host does not expose the authorization sign-in interface, so sign-in cannot be completed.")
	case provideroauth.ErrorBrowserOpen:
		return providerCopy("浏览器授权页面没有打开。请检查系统浏览器，然后再试。", "The browser authorization page did not open. Check the system browser and try again.")
	case provideroauth.ErrorInvalidWire:
		return providerCopy("授权服务返回了无法识别的数据，请重试。", "The authorization service returned an unreadable response. Try again.")
	}
	if sentence := errcopy.SentenceFor(failure.Code, failure.Message); sentence != "" {
		return sentence
	}
	return fallback
}

func providerOAuthNotice(c *ui.Context, row provideroauth.ProviderSnapshot, muted ui.Color) {
	notice, ok := row.Attempt.Notice()
	if !ok {
		return
	}
	if notice.Message != "" {
		ui.Text(c, notice.Message).FillWidth().FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
	}
	if notice.Code != nil && *notice.Code != "" {
		ui.Text(c, providerCopy("验证码：", "Verification code: ")+*notice.Code).FillWidth().FontSize(fonttheme.InterfaceSize(12)).FontWeight(500).Selectable()
	}
}

func providerOAuthPrompt(c *ui.Context, access *ProviderOAuthAccess, row provideroauth.ProviderSnapshot, muted ui.Color) {
	prompt, ok := row.Attempt.Prompt()
	if !ok {
		return
	}
	box := ui.Column(c.Key("provider-oauth-prompt/" + row.Provider + "/" + prompt.ID)).FillWidth().MinWidth(0).Gap(design.Sp(2))
	initialAnswer := ""
	if prompt.Kind == "select" && len(prompt.Options) > 0 {
		initialAnswer = prompt.Options[0].Label
		if initialAnswer == "" {
			initialAnswer = prompt.Options[0].ID
		}
	}
	answer := ui.Local(box, "answer", func() string { return initialAnswer })
	box.Children(func() {
		ui.Text(c, prompt.Message).FillWidth().FontSize(fonttheme.InterfaceSize(12)).FontWeight(500)
		selectOptions := map[string]string{}
		choices := []string{}
		switch prompt.Kind {
		case "text", "secret":
			if kInput(c, answer, coss.InputOptions{Size: coss.InputSM, Label: prompt.Message, Placeholder: prompt.Placeholder, Password: prompt.Kind == "secret"}).FillWidth().Changed() {
				// ui.Local already owns the draft; the change notification only keeps the frame alive.
			}
		case "select":
			for _, option := range prompt.Options {
				label := option.Label
				if label == "" {
					label = option.ID
				}
				choices = append(choices, label)
				selectOptions[label] = option.ID
			}
			kSelect(c, answer, choices, prompt.Message, false).FillWidth()
		default:
			ui.Text(c, providerCopy("Host 请求了这里还不支持的授权输入。", "The Host requested an authorization input this build does not support.")).FillWidth().FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
		}
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).Wrap().Justify(ui.End).Children(func() {
			if kGhost(c, providerCopy("拒绝", "Decline"), access.OnRespond == nil).Clicked() && access.OnRespond != nil {
				access.OnRespond(row.Provider, prompt.ID, nil)
			}
			invalidSelect := prompt.Kind == "select" && selectOptions[*answer] == ""
			if kPrimary(c, providerCopy("提交", "Submit"), access.OnRespond == nil || invalidSelect).Clicked() && access.OnRespond != nil && !invalidSelect {
				value := *answer
				if prompt.Kind == "select" {
					value = selectOptions[value]
				}
				access.OnRespond(row.Provider, prompt.ID, &value)
			}
		})
	})
}

// providerOAuthPane renders the same authorization state in the expanded
// provider editor: progress, browser/prompt actions, honest failures, connected
// state, usage management and sign-out.
func providerOAuthPane(c *ui.Context, access *ProviderOAuthAccess, provider string, keyConfigured bool, muted ui.Color) {
	row, ok := providerOAuthRow(access, provider)
	if !ok {
		return
	}
	ui.Column(c.Key("provider-oauth/" + provider)).FillWidth().MinWidth(0).Gap(design.Sp(2)).Children(func() {
		phase := row.Attempt.Phase()
		if keyConfigured && !row.Record.Configured && providerOAuthIsChatGPT(provider) {
			ui.Text(c, providerCopy("当前保存的 API Key 会优先使用；清除后才能使用 ChatGPT 登录。", "The saved API key takes precedence. Clear it before ChatGPT sign-in is used.")).FillWidth().FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
		}
		switch {
		case row.Record.Configured && !row.Attempt.Active():
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Text(c, providerOAuthConnectedLabel(row)).Grow(1).MinWidth(0).FontSize(fonttheme.InterfaceSize(12)).FontWeight(500).TextColor(c.Theme().Success)
				if providerOAuthIsChatGPT(provider) && access.OnManageUsage != nil && kGhost(c, providerCopy("管理用量", "Manage usage"), false).Clicked() {
					access.OnManageUsage(provider)
				}
				if row.Record.Writable && access.OnSignOut != nil {
					label := providerCopy("退出登录", "Sign out")
					if row.SignOutBusy {
						label = providerCopy("正在退出…", "Signing out…")
					}
					if kDanger(c, label, row.SignOutBusy).Clicked() {
						access.OnSignOut(provider)
					}
				}
			})
			if row.SignOutFailure != nil {
				settingsFailureLine(c, "provider-oauth/sign-out/"+provider, providerCopy("没有退出登录，请重试。", "Sign-out did not complete. Try again."), providerOAuthFailureDetail(*row.SignOutFailure))
			}
		case phase == provideroauth.PhaseUnavailable:
			sentence := providerCopy("当前 Host 没有提供授权登录接口，无法在这里完成登录。", "This Host does not expose the authorization sign-in interface, so sign-in cannot be completed here.")
			if providerOAuthIsChatGPT(provider) {
				sentence = providerCopy("当前 Host 没有提供授权登录接口，无法在这里完成 ChatGPT 登录。", "This Host does not expose the authorization sign-in interface, so ChatGPT sign-in cannot be completed here.")
			}
			settingsAlert(c, "provider-oauth/unavailable/"+provider, true, sentence, access.Snapshot.Err)
			if kPrimary(c, providerOAuthSignInLabel(row), access.OnStart == nil || phase == provideroauth.PhaseUnavailable || !access.Snapshot.Connected).AlignSelf(ui.Start).Clicked() && access.OnStart != nil {
				access.OnStart(provider)
			}
		case row.Attempt.Active():
			ui.Text(c, providerCopy("请在打开的浏览器页面中完成授权。关闭该浏览器或点取消将停止登录。", "Complete authorization in the browser page that opened. Closing that browser or cancelling stops sign-in.")).FillWidth().FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			providerOAuthNotice(c, row, muted)
			providerOAuthBrowserProblem(c, row)
			providerOAuthPrompt(c, access, row, muted)
			ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).Wrap().Children(func() {
				if notice, hasNotice := row.Attempt.Notice(); hasNotice && notice.URL != nil && access.OnOpenBrowser != nil {
					if kButton(c, providerCopy("在浏览器中打开", "Open in browser")).Clicked() {
						access.OnOpenBrowser(provider)
					}
				}
				if kGhost(c, providerCopy("取消登录", "Cancel sign-in"), access.OnCancel == nil).Clicked() && access.OnCancel != nil {
					access.OnCancel(provider)
				}
			})
		case phase == provideroauth.PhaseCancelled:
			ui.Text(c, providerCopy("登录已取消，没有写入新的授权。", "Sign-in was cancelled; no new authorization was written.")).FillWidth().FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			if kPrimary(c, providerOAuthSignInLabel(row), access.OnStart == nil || phase == provideroauth.PhaseUnavailable || !access.Snapshot.Connected).AlignSelf(ui.Start).Clicked() && access.OnStart != nil {
				access.OnStart(provider)
			}
		case phase == provideroauth.PhaseFailed:
			failure, hasFailure := row.Attempt.Failure()
			detail := ""
			if hasFailure {
				detail = providerOAuthFailureDetail(failure)
			}
			settingsFailureLine(c, "provider-oauth/failed/"+provider, providerOAuthFailureSentence(failure, hasFailure), detail)
			if kPrimary(c, providerOAuthSignInLabel(row), access.OnStart == nil || phase == provideroauth.PhaseUnavailable || !access.Snapshot.Connected).AlignSelf(ui.Start).Clicked() && access.OnStart != nil {
				access.OnStart(provider)
			}
		default:
			ui.Text(c, providerCopy("可使用订阅账号完成浏览器授权；不会在这里输入或保存 ChatGPT 密码。", "Use your subscription account in the system browser; no ChatGPT password is entered or stored here.")).FillWidth().FontSize(fonttheme.InterfaceSize(12)).TextColor(muted)
			if kPrimary(c, providerOAuthSignInLabel(row), access.OnStart == nil || phase == provideroauth.PhaseUnavailable || !access.Snapshot.Connected).AlignSelf(ui.Start).Clicked() && access.OnStart != nil {
				access.OnStart(provider)
			}
		}
	})
}
