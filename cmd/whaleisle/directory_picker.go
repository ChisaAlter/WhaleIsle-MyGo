package main

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/app/dirpicker"
	"whaleisle/internal/config"
	"whaleisle/internal/dsh"
	remotestore "whaleisle/internal/store/remote"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/dirpick"
	"whaleisle/internal/ui/i18n"
	remoteui "whaleisle/internal/ui/remote"
	"whaleisle/internal/ui/theme"
)

func dirPickerWindowRef(w *mygo.Window) any {
	if w == nil {
		return nil
	}
	return w
}

func (s *mainState) dirPickerController() *dirpicker.Controller {
	if s == nil {
		return dirpicker.NewController(dirpicker.HostDeps{})
	}
	s.initCtrlMu.Lock()
	if s.dirPickerCtl == nil {
		s.dirPickerCtl = dirpicker.NewController(mainDirPickerDeps{s: s}.hostDeps())
	}
	ctl := s.dirPickerCtl
	s.initCtrlMu.Unlock()
	return ctl
}

func (s *mainState) dirPickerOpen() bool {
	if s == nil {
		return false
	}
	s.initCtrlMu.Lock()
	ctl := s.dirPickerCtl
	s.initCtrlMu.Unlock()
	return ctl != nil && ctl.IsOpen()
}

type mainDirPickerDeps struct{ s *mainState }

func (d mainDirPickerDeps) hostDeps() dirpicker.HostDeps {
	return dirpicker.HostDeps{
		LifecycleContext: func() context.Context {
			return d.s.lifecycleContext()
		},
		Config: func() *config.Store {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			return d.s.cfgStore
		},
		Client: func() *dsh.Client {
			d.s.dshMu.Lock()
			defer d.s.dshMu.Unlock()
			return d.s.dshClient
		},
		BootGeneration: func() int {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			return d.s.bootStatus.Generation
		},
		RemoteMachines: func() *remotestore.Store {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			return d.s.remoteMachines
		},
		UpdateWindow: func(win any, fn func()) {
			w, ok := win.(*mygo.Window)
			if !ok || w == nil || w.IsDestroyed() {
				return
			}
			if fn == nil {
				fn = func() {}
			}
			w.Update(fn)
		},
		WindowAlive: func(win any) bool {
			w, ok := win.(*mygo.Window)
			return ok && w != nil && !w.IsDestroyed()
		},
		OpenNativeDialog: func(win any, title, defaultPath string) ([]string, error) {
			w, _ := win.(*mygo.Window)
			return mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:      w,
				Title:       title,
				Directory:   true,
				DefaultPath: defaultPath,
			})
		},
	}
}

func (s *mainState) openDirectoryPicker(sessions *session.Store, win *mygo.Window, mode string) {
	s.dirPickerController().Open(sessions, dirPickerWindowRef(win), mode)
}

func (s *mainState) closeDirectoryPicker(win *mygo.Window) {
	s.dirPickerController().Close(dirPickerWindowRef(win))
}

// The root wiring stays stable; browser state remains owned by Controller.
func (s *mainState) directoryPickerView(c *ui.Context, win *mygo.Window, sessions *session.Store, themeID string, systemDark bool, onPick func(mode, path string)) {
	ctl := s.dirPickerController()
	winRef := dirPickerWindowRef(win)
	frame, ok := ctl.PrepareFrame(sessions, winRef, themeID, systemDark, onPick)
	if !ok {
		c.CloseToast("directory-browse-error")
		c.CloseToast("directory-create-error")
		return
	}
	open := true
	w, h := c.Size()
	colors := theme.Resolve(themeID).Active(systemDark)
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		chrome.RevealOverlay(c, backdrop, panel, ui.RGBA(0, 0, 0, .4))
		chrome.FrostSurface(panel.Key("directory-picker-dialog").Column().Width(min(float32(680), max(float32(0), w-48))).Height(min(float32(500), max(float32(0), h-48))).MinWidth(0).MinHeight(0).Padding(0), colors, systemDark, chrome.Color(colors.Field), theme.ContextRadii(c).Panel).Children(func() {
			if frame.Mode == "workspace" && frame.Remote != nil && frame.RemoteEnabled {
				selected := 0
				if frame.Browser.Remote {
					selected = 1
				}
				if ui.Tabs(c.Key("directory-picker-tabs"), &selected, i18n.Pick("本地", "Local"), i18n.Pick("远程", "Remote")).FillWidth().Shrink(0).Padding(12, 24, 0, 24).Disabled(frame.Browser.NativeBusy || frame.HadFolder).Changed() {
					ctl.SwitchRemote(winRef, selected == 1)
				}
			}
			if frame.Browser.Remote && frame.Remote != nil && frame.RemoteEnabled {
				ui.Column(c).FillWidth().Grow(1).MinWidth(0).MinHeight(0).Clip().Padding(24).Children(func() {
					remoteui.DirectoryPicker(c, remoteui.DirectoryPickerModel{
						Store:   frame.Remote,
						Ready:   sessions.Published().Value.ClientReady,
						Enabled: frame.RemoteEnabled,
						OnCancel: func() {
							ctl.Close(winRef)
						},
						OnChoice: func(choice remotestore.DirectoryChoice) {
							ctl.ConfirmRemoteChoice(sessions, winRef, frame.Request, frame.Host, frame.Mode, choice, onPick)
						},
					})
				})
				return
			}
			ui.Column(c).FillWidth().Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				dirpick.View(c, frame.Model)
			})
		})
	})
	if !open {
		if frame.HadFolder || frame.Browser.NativeBusy {
			open = true
		} else {
			ctl.Close(winRef)
			return
		}
	}
	ctl.MergeUI(frame.Request, frame.Before, frame.Browser)
}
