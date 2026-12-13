package workbench

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"whaleisle/internal/accountlogin"
	"whaleisle/internal/accountlogout"
	"whaleisle/internal/config"
	"whaleisle/internal/credentials"
	"whaleisle/internal/desktop/platformview"
	"whaleisle/internal/desktop/sshremote"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/harness"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/store/session"
	settingsstore "whaleisle/internal/store/settings"
	usagestore "whaleisle/internal/store/usage"
	"whaleisle/internal/ui/i18n"
)

// WriteExportFileAsync writes exported bytes to path off the UI thread and
// reports the write error (if any) via onDone.
func WriteExportFileAsync(path string, data []byte, onDone func(error)) {
	go func() {
		err := os.WriteFile(path, data, 0o600)
		if onDone != nil {
			onDone(err)
		}
	}()
}

// DescribeCredentialsAsync queries configured Host credentials off the UI
// thread and returns a localized summary string.
func DescribeCredentialsAsync(client *dsh.Client, onDone func(note string)) {
	if client == nil {
		return
	}
	go func() {
		refs := []string{settingsstore.CredRefAPIKey, settingsstore.CredRefGithubToken}
		desc, err := settingsstore.DescribeCredentials(context.Background(), client, refs)
		var note string
		if err != nil {
			note = errcopy.Sentence(err)
		} else {
			labels := map[string]string{
				settingsstore.CredRefAPIKey:      i18n.T(i18n.KeySettingsCredAPIKey),
				settingsstore.CredRefGithubToken: i18n.T(i18n.KeySettingsCredGithub),
			}
			parts := make([]string, 0, len(refs))
			for _, ref := range refs {
				flag := i18n.T(i18n.KeySettingsCredNotConfigured)
				if desc[ref].Configured {
					flag = i18n.T(i18n.KeySettingsCredConfigured)
				}
				label := labels[ref]
				if label == "" {
					label = ref
				}
				parts = append(parts, fmt.Sprintf(i18n.T(i18n.KeySettingsCredDescribeItem), label, flag))
			}
			note = strings.Join(parts, " · ")
		}
		if onDone != nil {
			onDone(note)
		}
	}()
}

// RefreshProductAnalyticsAsync queries whether product analytics is enabled on
// the Host off the UI thread.
func RefreshProductAnalyticsAsync(client *dsh.Client, onDone func(enabled bool, ok bool)) {
	if client == nil {
		return
	}
	go func() {
		on, err := settingsstore.ProductAnalyticsEnabled(context.Background(), client)
		if onDone != nil {
			onDone(on, err == nil)
		}
	}()
}

// RefreshAgentPresetsAsync refreshes the agent preset manager off the UI thread.
func RefreshAgentPresetsAsync(manager *session.AgentPresetManager) {
	if manager == nil {
		return
	}
	go manager.Refresh(context.Background())
}

// SaveDefaultAgentPresetAsync saves the default agent preset off the UI thread
// and applies it to the captured blank-session target when confirmed.
func SaveDefaultAgentPresetAsync(manager *session.AgentPresetManager, id string, apply func(context.Context, string)) {
	if manager == nil {
		return
	}
	go func() {
		ctx := context.Background()
		manager.SaveDefault(ctx, id)
		confirmed := manager.View()
		if !confirmed.Busy && confirmed.Err == "" && confirmed.DefaultID == id && apply != nil {
			apply(ctx, id)
		}
	}()
}

// RefreshScheduleAsync refreshes scheduled tasks for sid off the UI thread.
func RefreshScheduleAsync(scheduler *schedstore.Store, sid string) {
	if scheduler == nil {
		return
	}
	go scheduler.Refresh(context.Background(), sid)
}

// DeleteScheduleAsync deletes a scheduled task off the UI thread.
func DeleteScheduleAsync(scheduler *schedstore.Store, sid, id string) {
	if scheduler == nil {
		return
	}
	go scheduler.Delete(context.Background(), sid, id)
}

// LoadScheduleHistoryAsync fetches a scheduled task's run history off the UI thread.
func LoadScheduleHistoryAsync(scheduler *schedstore.Store, sid, id string, onDone func(text string, err error)) {
	if scheduler == nil {
		return
	}
	go func() {
		text, err := scheduler.History(context.Background(), sid, id)
		if onDone != nil {
			onDone(text, err)
		}
	}()
}

// SaveScheduleTitleAsync updates a scheduled task's title off the UI thread.
func SaveScheduleTitleAsync(scheduler *schedstore.Store, sid, id, title string, onDone func(error)) {
	if scheduler == nil {
		return
	}
	go func() {
		err := scheduler.UpdateTitle(context.Background(), sid, id, title)
		if onDone != nil {
			onDone(err)
		}
	}()
}

// SaveSchedulePromptAsync updates a scheduled task's prompt off the UI thread.
func SaveSchedulePromptAsync(scheduler *schedstore.Store, sid, id, prompt string, onDone func(error)) {
	if scheduler == nil {
		return
	}
	go func() {
		err := scheduler.UpdatePrompt(context.Background(), sid, id, prompt)
		if onDone != nil {
			onDone(err)
		}
	}()
}

// EnablePluginBundleAsync enables bundleName via pluginManager/setBundleEnabled
// with a 60s timeout and removes it from cfgStore's DisabledPlugins list.
func EnablePluginBundleAsync(
	callPlugin func(context.Context, string, map[string]any) (any, error),
	cfgStore *config.Store,
	bundleName string,
	dropDisabled func(*config.Store, string) error,
	onDone func(error),
) {
	if callPlugin == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if _, err := callPlugin(ctx, "pluginManager/setBundleEnabled", map[string]any{"name": bundleName, "enabled": true}); err != nil {
			if onDone != nil {
				onDone(err)
			}
			return
		}
		if cfgStore != nil && dropDisabled != nil {
			if err := dropDisabled(cfgStore, bundleName); err != nil {
				if onDone != nil {
					onDone(err)
				}
				return
			}
		}
		if onDone != nil {
			onDone(nil)
		}
	}()
}

// OpenHistoryReferenceAsync opens a delivered history reference on the Host
// with a 15s deadline off the UI thread.
func OpenHistoryReferenceAsync(sessions *session.Store, turnFileScope session.TurnFileScope, path string, onDone func(error)) {
	if sessions == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := sessions.OpenHistoryReferenceOnHost(ctx, turnFileScope, path)
		if onDone != nil {
			onDone(err)
		}
	}()
}

// TranscribeAudioFileAsync transcribes an audio file on the Host off the UI thread.
func TranscribeAudioFileAsync(sessions *session.Store, path string, onDone func(text string, err error)) {
	if sessions == nil {
		return
	}
	go func() {
		text, err := sessions.TranscribeAudioFile(context.Background(), path)
		if onDone != nil {
			onDone(text, err)
		}
	}()
}

// IsTunnelConnected reports whether an SSH tunnel session is currently connected.
func IsTunnelConnected(tunnel *sshremote.TunnelSession) bool {
	if tunnel == nil {
		return false
	}
	_, st, _ := tunnel.Snapshot()
	return st == sshremote.TunnelConnected
}

// FetchFileOpenWithAppsAsync queries available host applications for a workspace
// path off the UI thread.
func FetchFileOpenWithAppsAsync(
	client *dsh.Client,
	root, relPath string,
	isCurrent func() bool,
	onDone func(apps api.WorkspacePathApplicationsResult, err error),
) {
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var apps api.WorkspacePathApplicationsResult
		path := strings.ReplaceAll(relPath, `\`, "/")
		if !strings.HasPrefix(path, "/") && !(len(path) > 1 && path[1] == ':') {
			path = strings.TrimRight(strings.ReplaceAll(root, `\`, "/"), "/") + "/" + path
		}
		err := client.Call(ctx, "session/workspacePathApplications", map[string]any{"request": api.WorkspacePathApplicationsRequest{Path: path}}, &apps)
		if isCurrent != nil && !isCurrent() {
			return
		}
		if onDone != nil {
			onDone(apps, err)
		}
	}()
}

// OpenWorkspacePathWithAppAsync asks the Host to open path with the chosen
// application off the UI thread.
func OpenWorkspacePathWithAppAsync(
	client *dsh.Client,
	path, app string,
	isCurrent func() bool,
	onDone func(opened bool, err error),
) {
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out api.SessionOpenWorkspacePathValue
		request := api.SessionOpenWorkspacePathRequest{Path: path}
		if app != "" {
			request.Application = &app
		}
		if isCurrent != nil && !isCurrent() {
			return
		}
		err := client.Call(ctx, "session/openWorkspacePath", map[string]any{"request": request}, &out)
		if isCurrent != nil && !isCurrent() {
			return
		}
		if onDone != nil {
			onDone(out.Opened, err)
		}
	}()
}

// LoadCredentialsDraft opens the shared credentials editor synchronously.
func LoadCredentialsDraft(
	ctx context.Context,
	fallbackDir string,
	resolveTarget func(string) (string, *os.Root, error),
) (*credentials.Store, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	targetDir, root, err := resolveTarget(fallbackDir)
	if err != nil {
		return nil, err
	}
	return credentials.OpenSharedProfileInRoot(targetDir, root)
}

// LoadCredentialsDraftAsync opens the shared credentials editor off the UI thread.
func LoadCredentialsDraftAsync(
	ctx context.Context,
	fallbackDir string,
	resolveTarget func(string) (string, *os.Root, error),
	onDone func(editor *credentials.Store, err error),
) {
	go func() {
		editor, err := LoadCredentialsDraft(ctx, fallbackDir, resolveTarget)
		if onDone != nil {
			onDone(editor, err)
		}
	}()
}

// LoadWallpaperChoicesAsync discovers wallpaper files off the UI thread using
// the executable's directory without exposing os.Executable to UI files.
func LoadWallpaperChoicesAsync(
	ctx context.Context,
	list func(exeDir string) []string,
	onDone func(choices []string),
) {
	go func() {
		if ctx != nil && ctx.Err() != nil {
			if onDone != nil {
				onDone(nil)
			}
			return
		}
		exePath, _ := os.Executable()
		var choices []string
		if list != nil {
			choices = list(filepath.Dir(exePath))
		}
		if onDone != nil {
			onDone(choices)
		}
	}()
}

// StartAccountSignInAsync invokes account/startSignIn off the UI thread and
// reports the resulting view to flow when the client is still current.
func StartAccountSignInAsync(
	client *dsh.Client,
	flow *accountlogin.Flow,
	buildVersion string,
	isCurrent func() bool,
	openBrowser func(string) error,
	onFinished func(),
) {
	if client == nil || flow == nil || !flow.Begin() {
		return
	}
	accountlogin.SetClientVersion(buildVersion)
	go func() {
		origin, err := accountlogin.CallbackOrigin(client.Endpoint.Origin)
		var view api.AccountView
		if err == nil {
			err = client.Call(context.Background(), "account/startSignIn", map[string]any{
				"client": accountlogin.ClientMetadata(), "callbackOrigin": origin, "loginSource": "desktop",
			}, &view)
		}
		if isCurrent != nil && !isCurrent() {
			return
		}
		flow.Started(view, err, openBrowser)
		if onFinished != nil {
			onFinished()
		}
	}()
}

// CancelAccountSignInForRetryAsync cancels an active attempt off the UI thread
// before starting a fresh sign-in attempt.
func CancelAccountSignInForRetryAsync(
	client *dsh.Client,
	flow *accountlogin.Flow,
	attemptID string,
	isCurrent func() bool,
	onError func(error),
	onRestart func(),
) {
	if client == nil || flow == nil || !flow.BeginCancel() {
		return
	}
	go func() {
		var out api.AccountView
		err := client.Call(context.Background(), "account/cancelSignIn", map[string]any{"attemptId": attemptID}, &out)
		if isCurrent != nil && !isCurrent() {
			return
		}
		if err != nil {
			flow.CancelFailed(errcopy.Sentence(err))
			if onError != nil {
				onError(err)
			}
			return
		}
		flow.Finish()
		if onRestart != nil {
			onRestart()
		}
	}()
}

// RunAccountSignOutAsync executes an account sign-out review step off the UI
// thread and refreshes usage when sign-out completes.
func RunAccountSignOutAsync(
	buildVersion string,
	flow *accountlogout.Flow,
	action func(context.Context, any),
	getStores func() (*usagestore.Store, *session.Store),
	onDone func(),
) {
	if action == nil {
		return
	}
	accountlogin.SetClientVersion(buildVersion)
	metadata := accountlogin.ClientMetadata()
	go func() {
		action(context.Background(), metadata)
		if flow != nil && flow.Published().Completed && getStores != nil {
			store, sessions := getStores()
			if store != nil {
				sid := ""
				if sessions != nil {
					sid = sessions.SelectedSessionID()
				}
				store.Refresh(context.Background(), sid)
			}
		}
		if onDone != nil {
			onDone()
		}
	}()
}

// CancelAccountSignInAsync cancels an active sign-in attempt off the UI thread
// and passes the RPC error to onDone.
func CancelAccountSignInAsync(client *dsh.Client, attemptID string, onDone func(error)) {
	if client == nil {
		return
	}
	go func() {
		var out api.AccountView
		err := client.Call(context.Background(), "account/cancelSignIn", map[string]any{"attemptId": attemptID}, &out)
		if onDone != nil {
			onDone(err)
		}
	}()
}

// FetchPlatformSessionAsync resolves the Host platform session off the UI thread.
func FetchPlatformSessionAsync(ctx context.Context, sup *harness.Supervisor, onDone func(platformview.Session, error)) {
	if sup == nil {
		return
	}
	go func() {
		sess, err := sup.PlatformSession(ctx)
		if onDone != nil {
			onDone(sess, err)
		}
	}()
}

// WatchPlatformSessionAsync polls the Host platform session once per second off
// the UI thread, syncing locale and invoking onChanged if the session changes
// or becomes unavailable.
func WatchPlatformSessionAsync(
	ctx context.Context,
	sup *harness.Supervisor,
	initial platformview.Session,
	onTick func(),
	onChanged func(),
) {
	if sup == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if onTick != nil {
					onTick()
				}
				next, err := sup.PlatformSession(ctx)
				if err != nil || !reflect.DeepEqual(next, initial) {
					if onChanged != nil {
						onChanged()
					}
					return
				}
			}
		}
	}()
}

// SaveWelcomeAPIKeyAsync loads existing credentials, replaces APIKey, and saves
// them back to the shared profile off the UI thread.
func SaveWelcomeAPIKeyAsync(
	userDataDir, key string,
	resolveTarget func(string) (string, *os.Root, error),
	wrapLoadErr func(error) error,
	onDone func(error),
) {
	go func() {
		targetDir, profileRoot, err := resolveTarget(userDataDir)
		var existing credentials.Credentials
		if err == nil {
			existing, err = credentials.LoadInRoot(targetDir, profileRoot)
			if err != nil {
				if wrapLoadErr != nil {
					err = wrapLoadErr(err)
				}
			} else {
				existing.APIKey = key
				err = credentials.SaveSharedProfileInRoot(targetDir, profileRoot, existing)
			}
		}
		if onDone != nil {
			onDone(err)
		}
	}()
}

// SyncAPIKeyToHarnessAsync mirrors an API key into the running Host off the UI thread.
func SyncAPIKeyToHarnessAsync(client *dsh.Client, key string) {
	if client == nil {
		return
	}
	go func() {
		if syncErr := settingsstore.SyncAPIKeyToHarness(context.Background(), client, key); syncErr != nil {
			log.Printf("welcome: credentials/set: %v", syncErr)
		}
	}()
}

// RunWelcomeSignInAsync executes the welcome window's sign-in RPC off the UI thread.
func RunWelcomeSignInAsync(run func(context.Context)) {
	if run == nil {
		return
	}
	go run(context.Background())
}

// StartPeriodicPoll runs onTick every interval until stop is closed or onTick
// returns false.
func StartPeriodicPoll(stop <-chan struct{}, interval time.Duration, onTick func() bool) {
	if stop == nil || onTick == nil || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if !onTick() {
					return
				}
			}
		}
	}()
}
