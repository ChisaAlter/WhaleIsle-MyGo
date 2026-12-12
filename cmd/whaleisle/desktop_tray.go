package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/deeplink"
	"whaleisle/internal/desktop/notifications"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/ui/i18n"
)

func (s *mainState) setupDesktopTray() {
	// Windows and macOS use explicit right-click popup so an attached native
	// menu cannot consume the left-click restore action. AppIndicator on Linux
	// requires a persistent menu; primary activation depends on indicator and panel support.
	// Register the Start-menu AUMID before any notification can be shown, so a
	// toast carries the product name rather than the executable name.
	if exe, err := os.Executable(); err == nil {
		if err := (notifications.Shortcut{ProgramsDir: notifications.StartMenuProgramsDir(), Target: exe}).Ensure(); err != nil {
			log.Println("aumid:", err)
		}
	}
	options := mygo.TrayOptions{Icon: trayIcon(), ToolTip: i18n.T(i18n.KeyAppName)}
	if runtime.GOOS == "linux" {
		options.Menu = s.desktopTrayMenu()
	}
	tray, err := mygo.NewTray(options)
	if err != nil {
		log.Println("tray:", err)
		// Undo a hidden login startup, but without activation: this runs during
		// a launch the operator may not have started, and taking the foreground
		// there is the same defect as any other self-raising surface.
		s.revealMainWindow()
		return
	}
	s.mu.Lock()
	s.desktopTray = tray
	s.trayHideNotice.markerPath = filepath.Join(paths.UserDataDir(), "tray-hide-acknowledged")
	s.mu.Unlock()
	tray.OnClick(s.showMainWindow)
	tray.OnRightClick(func() {
		if runtime.GOOS == "linux" {
			s.refreshDesktopTray()
			return
		}
		tray.SetMenu(s.desktopTrayMenu())
		tray.PopUpMenu()
		tray.SetMenu(nil)
	})
	if s.desktopPet != nil {
		s.desktopPet.OnEnabledChanged = s.refreshDesktopTray
	}
}

func (s *mainState) refreshDesktopTray() {
	s.mu.Lock()
	tray := s.desktopTray
	quitting := s.quitting
	s.mu.Unlock()
	if tray != nil && !quitting && runtime.GOOS == "linux" {
		tray.SetMenu(s.desktopTrayMenu())
	}
}

func (s *mainState) closeDesktopTray() {
	s.mu.Lock()
	tray := s.desktopTray
	s.desktopTray = nil
	notice := s.trayHideNotification
	s.trayHideNotification = nil
	s.mu.Unlock()
	if notice != nil {
		notice.Close()
	}
	if tray != nil {
		tray.Destroy()
	}
}

func (s *mainState) desktopTrayMenu() *mygo.Menu {
	s.mu.Lock()
	canRestart := s.sup != nil && !s.quitting && !s.launcherImportBusy && !s.taskRestartPending
	p := s.desktopPet
	var pStore *config.Store
	if p != nil {
		pStore = p.Store
	}
	canToggle := p != nil && !s.quitting
	updateLabel := lifecycleText("检查更新…", "Check for updates…")
	updateWindow := s.win
	s.mu.Unlock()
	traySnap := s.updaterCenter().TraySnapshot()
	updateReady := traySnap.UpdateReady
	if updateReady {
		updateLabel = fmt.Sprintf(lifecycleText("更新已就绪：%s…", "Update ready: %s…"), traySnap.Title)
	}
	enabled := false
	if pStore != nil {
		enabled = pStore.DesktopPet().Enabled
	}
	var companion, toolDock func()
	canOpenCompanion, canOpenToolDock := false, false
	if runtime.GOOS == "windows" && !isolatedDesktopRun() {
		companion, toolDock = s.openDesktopCompanion, s.openDesktopToolDock
		canOpenCompanion = s.desktopCompanionSnapshot().scope.workspace != nil
		canOpenToolDock = s.desktopToolDockSnapshot().dock != nil
	}
	return buildDesktopTrayMenu(desktopTrayActions{
		open:             s.showMainWindow,
		companion:        companion,
		canOpenCompanion: canOpenCompanion,
		toolDock:         toolDock,
		canOpenToolDock:  canOpenToolDock,
		settings:         func() { s.openDesktopTrayPage(deeplink.ActionSettings) },
		market:           func() { s.openDesktopTrayPage(deeplink.ActionMarket) },
		restart: func() {
			s.mu.Lock()
			sup := s.sup
			quitting := s.quitting
			s.mu.Unlock()
			if sup == nil || quitting {
				return
			}
			s.showMainWindow()
			go s.restartUnlessImport(sup)
		},
		quit:        s.quitDesktopTray,
		updateLabel: updateLabel,
		update: func() {
			s.openNativeUpdateCenter(updateWindow)
			if !updateReady {
				s.refreshNativeReleases(updateWindow)
			}
		},
		pet:        s.setDesktopTrayPet,
		canRestart: canRestart, canTogglePet: canToggle, petEnabled: enabled,
	})
}

func (s *mainState) openDesktopTrayPage(action deeplink.Action) {
	s.mu.Lock()
	if s.quitting {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.applyDeeplink(deeplink.Target{Action: action})
}

func (s *mainState) quitDesktopTray() {
	s.mu.Lock()
	win, sup, quitting := s.win, s.sup, s.quitting
	s.mu.Unlock()
	if quitting {
		return
	}
	// Parent confirmation must be visible, including when invoked from the tray.
	s.showMainWindow()
	s.requestQuitProtected(win, sup)
}

func (s *mainState) setDesktopTrayPet(enabled bool) {
	s.mu.Lock()
	p, quitting := s.desktopPet, s.quitting
	s.mu.Unlock()
	if p == nil || quitting {
		return
	}
	if err := p.SetEnabled(enabled); err != nil {
		s.openPetSettings()
	}
	s.refreshDesktopTray()
}

func (s *mainState) hideToDesktopTray(win *mygo.Window, sup *harness.Supervisor) {
	s.mu.Lock()
	ready := s.desktopTray != nil
	quitting, closeToTray := s.quitting, s.closeToTray
	s.mu.Unlock()
	if desktopCloseDecision(quitting, closeToTray, ready) != desktopCloseHide {
		// Closing was requested as Hide, so never silently reinterpret failure as
		// permission to stop background work. Explicit Quit still uses task checks.
		s.showMainWindow()
		s.askConfirm(confirmAskRequest{Owner: win, Title: i18n.T(i18n.KeyCmdTrayUnavailable),
			Body:        i18n.T(i18n.KeyCmdTheSystemTrayCouldNotBeCreatedTheWin),
			CancelLabel: i18n.T(i18n.KeyCmdKeepWindow), ConfirmLabel: i18n.T(i18n.KeyCmdQuitApplication),
			Run: func() { s.requestQuitProtected(win, sup) },
		})
		return
	}
	err := s.trayHideNotice.close(win.Hide, func() error {
		if !systemNotificationsSupported() {
			return nil
		}
		n := mygo.NewNotification(mygo.NotificationOptions{ID: "whaleisle-tray-hide", Title: i18n.T(i18n.KeyCmdMinimizedToTray),
			Body: i18n.T(i18n.KeyCmdClickTheTrayIconToReopenTheWindowOr), Silent: true})
		n.OnClick(s.showMainWindow)
		s.mu.Lock()
		s.trayHideNotification = n
		s.mu.Unlock()
		return n.Show()
	})
	if err != nil {
		log.Println("tray hide notice:", err)
	}
}
