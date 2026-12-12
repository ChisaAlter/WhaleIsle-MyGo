package settings

import (
	"crypto/sha256"
	"fmt"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/providerdiscovery"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
)

type modelConnectionState struct {
	target  [32]byte
	seq     uint64
	stop    func()
	pending bool
	outcome providerdiscovery.ConnectionResult
}

func (s *modelConnectionState) reset() {
	if s.stop != nil {
		s.stop()
	}
	*s = modelConnectionState{seq: s.seq + 1}
}

func providerConnectionControl(c *ui.Context, a *ProviderDiscoveryAccess, state *modelConnectionState, target providerdiscovery.EditorProbe, ready bool) {
	if a.OnTestConnection == nil {
		return
	}
	// Only an opaque, in-memory identity is retained from the typed credential.
	// Changing the key, route, protocol or destination cancels the old result.
	identity := sha256.Sum256([]byte(target.Namespace + "\x00" + target.Provider + "\x00" + target.Protocol + "\x00" + target.Endpoint + "\x00" + target.Key))
	if state.target != identity || !ready {
		state.reset()
		state.target = identity
	}
	domain := providerdiscovery.ConnectionDomain(target)
	if domain == "" {
		return
	}
	keyReady := providerdiscovery.ConnectionKeyReady(target.Key)
	ui.Column(c.Key("model-connection-test")).FillWidth().MinWidth(0).Gap(design.Sp(1)).Children(func() {
		kHint(c, fmt.Sprintf(providerCopy(
			"连接检查会使用此页临时输入的 API 密钥，向 %s 发出一次只读 HTTPS 请求；不会保存凭据或发送对话。",
			"This check uses the API key you type in this editor for one read-only HTTPS request to %s. It does not save the key or send a conversation."), domain))
		ui.Row(c).Wrap().Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
			if coss.Button(c, providerCopy("测试 HTTPS 连接", "Test HTTPS connection"), coss.ButtonOptions{
				Key: "model-connection-check-start", Variant: coss.ButtonOutline, Size: coss.ButtonSM,
				Disabled: !ready || !keyReady || state.pending, Loading: state.pending,
			}).Clicked() {
				state.seq++
				seq := state.seq
				state.pending = true
				state.outcome = providerdiscovery.ConnectionResult{}
				state.stop = a.OnTestConnection(target, func(out providerdiscovery.ConnectionResult) {
					if state.seq != seq {
						return
					}
					state.stop, state.pending, state.outcome = nil, false, out
				})
			}
			if state.pending && kGhost(c, providerCopy("取消连接测试", "Cancel connection test"), false).Clicked() {
				state.reset()
				state.target = identity
			}
		})
		message := ""
		switch state.outcome.Outcome {
		case providerdiscovery.ConnectionOK:
			message = fmt.Sprintf(providerCopy("%s 验证通过 · %d 毫秒 · 返回 %d 个模型", "%s verified · %d ms · %d models returned"), domain, state.outcome.Elapsed.Milliseconds(), state.outcome.Count)
		case providerdiscovery.ConnectionDenied:
			message = providerCopy("供应商拒绝了此临时密钥；没有保存任何更改。", "The provider denied this temporary key. No changes were saved.")
		case providerdiscovery.ConnectionUnavailable:
			message = providerCopy("无法验证此 HTTPS 连接；没有跟随跳转。", "Could not verify the HTTPS connection. No redirect was followed.")
		case providerdiscovery.ConnectionInvalidReply:
			message = providerCopy("供应商未返回有效的模型清单。", "The provider did not return a valid model list.")
		case providerdiscovery.ConnectionCanceled:
			message = providerCopy("连接测试已取消。", "Connection test canceled.")
		}
		if state.pending {
			message = providerCopy("正在等待供应商应答…", "Waiting for the provider…")
		} else if !keyReady && message == "" {
			message = providerCopy("输入临时密钥后即可测试。", "Enter a temporary key to run the check.")
		}
		if message != "" {
			kHint(c, message).Role(ui.RoleStatus)
		}
	})
}
