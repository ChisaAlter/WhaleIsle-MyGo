package main

import (
	"runtime"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/i18n"

	"github.com/egoist/mygo"
	"whaleisle/internal/desktop/appuninstall"
	"whaleisle/internal/ui/launcher"
)

func (s *mainState) withApplicationUninstall(win *mygo.Window, m launcher.Model) launcher.Model {
	m.ApplicationUninstall = launcher.ApplicationUninstallModel{Supported: runtime.GOOS == "windows"}
	if !m.ApplicationUninstall.Supported {
		return m
	}
	m.ApplicationUninstall.OnUninstallCurrent = func() { s.uninstallCurrentApplication(win) }
	m.ApplicationUninstall.OnOpenSettings = func() {
		// Fixed OS URI through MyGo's native ShellExecuteW path, never a command
		// interpreter or an installation/registry-derived executable.
		if err := appuninstall.OpenInstalledApps(runtime.GOOS, mygo.Shell.OpenExternal); err != nil {
			s.askConfirm(confirmAskRequest{Owner: win, Title: i18n.T(i18n.KeyCmdCouldNotOpenInstalledApps), Body: i18n.T(i18n.KeyCmdOpenWindowsSettingsAppsInstalledAppsMa) + "\n\n" + errcopy.Sentence(err), ConfirmLabel: i18n.T(i18n.KeyCmdOk), CancelLabel: i18n.T(i18n.KeyCmdClose)})
		}
	}
	return m
}

// Mirror the staged-update lifecycle: explicit confirmation, resume save,
// admission/drain checks, launch, then final cleanup. Never claim removal.
func (s *mainState) uninstallCurrentApplication(win *mygo.Window) {
	s.mu.Lock()
	importBusy := s.importBusyLocked()
	if s.taskRestartPending || s.quitting || importBusy {
		s.mu.Unlock()
		if importBusy {
			s.taskProtectionError(win, localized(i18n.T(i18n.KeyCmdImportIsStillRunningWaitForCompletion)))
		}
		return
	}
	s.taskRestartPending = true
	sup := s.sup
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			s.taskRestartPending = false
			s.mu.Unlock()
			if win != nil {
				win.Update(func() {})
			}
		}()
		plan, err := appuninstall.DetectCurrent()
		if err != nil {
			s.askConfirm(confirmAskRequest{Owner: win, Title: i18n.T(i18n.KeyCmdNoVerifiedUninstallerFound), Body: i18n.T(i18n.KeyCmdThisMayBeAPortableSourceBuildOrAnIn) + "\n\n" + errcopy.Sentence(err), ConfirmLabel: i18n.T(i18n.KeyCmdOk), CancelLabel: i18n.T(i18n.KeyCmdClose)})
			return
		}
		approved := s.askConfirmBlocking(confirmAskRequest{
			Owner:        win,
			Title:        i18n.T(i18n.KeyCmdUninstallCurrentNativeApp),
			Body:         i18n.T(i18n.KeyCmdContinuingChecksAndStopsTasksOpensThis) + plan.InstallLocation(),
			ConfirmLabel: i18n.T(i18n.KeyCmdStartUninstallerAndQuit),
			CancelLabel:  i18n.T(i18n.KeyCmdCancel),
			Danger:       true,
		})
		if !approved || !s.saveResumeBeforeClose(win) {
			return
		}
		_ = s.quitAndStartExternal(
			win,
			sup,
			"quit",
			i18n.T(i18n.KeyCmdUninstallCurrentNativeApp),
			i18n.T(i18n.KeyCmdRuntimeChangedRetryUninstall),
			func() error { return appuninstall.PrepareStart(plan) },
			func() error { return appuninstall.Start(plan) },
		)
	}()
	if win != nil {
		win.Update(func() {})
	}
}
