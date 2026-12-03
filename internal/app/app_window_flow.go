package app

import (
	"context"
	"errors"
	"runtime"
	"time"

	"github.com/Nwflower/reims-go/internal/appwindow"
	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/internal/guesttools"
	"github.com/Nwflower/reims-go/internal/i18n"
)

type appWindowRun struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// OpenAppWindow shows the frontmost application window of a running macOS VM.
func (a *App) OpenAppWindow(driverID, name string) error {
	a.mu.Lock()
	locale := i18n.EffectiveLocale(a.cfg.Locale)
	a.mu.Unlock()
	coded := func(code, key string, cause error) error {
		return i18n.NewCodedError(locale, code, key, i18n.Vars{"name": name}, cause)
	}
	if runtime.GOOS != "windows" {
		return coded("E_APP_WINDOW_UNAVAILABLE", "err.app_window_unavailable", nil)
	}
	info, err := a.resolveVMInfo(driverID, name)
	if err != nil {
		return err
	}
	if info.DriverID != driver.BuiltinReimsMacOSDriverID {
		return coded("E_APP_WINDOW_UNAVAILABLE", "err.app_window_unavailable", nil)
	}
	vm, ok := a.polledVMForDriver(info.DriverID, name)
	if !ok || vm.State != "running" || vm.Dir == "" {
		return coded("E_VM_NOT_RUNNING", "err.vm_not_running", nil)
	}
	if !a.guestToolsEnabled() {
		return coded("E_APP_WINDOW_GUEST_TOOLS", "err.app_window_guest_tools", nil)
	}

	a.mu.Lock()
	bridge := a.guestTools
	if bridge == nil || a.appWindowClosing {
		a.mu.Unlock()
		return coded("E_APP_WINDOW_GUEST_TOOLS", "err.app_window_guest_tools", nil)
	}
	if a.appWindow != nil {
		a.mu.Unlock()
		return coded("E_APP_WINDOW_OPEN", "err.app_window_open", nil)
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &appWindowRun{cancel: cancel, done: make(chan struct{})}
	a.appWindow = run
	tmp := a.cfg.TempDir()
	a.mu.Unlock()

	reporting := false
	finish := func() {
		cancel()
		if reporting {
			bridge.SetWindowReporting(name, false)
		}
		a.mu.Lock()
		a.appWindow = nil
		close(run.done)
		a.mu.Unlock()
	}
	started := false
	defer func() {
		if !started {
			finish()
		}
	}()

	status := bridge.Status(name, 15*time.Second)
	if !status.Connected {
		return coded("E_APP_WINDOW_GUEST_TOOLS", "err.app_window_guest_tools", nil)
	}
	if status.AgentVersion < guesttools.PasteReadyAgentVersion {
		return coded("E_APP_WINDOW_GUEST_TOOLS_UPDATE", "err.app_window_guest_tools_update", nil)
	}
	service := a.computerUseInternalService()
	probe, stopProbe := context.WithTimeout(ctx, 2*time.Second)
	pointer, err := service.PointerAvailable(probe, vm.Dir)
	stopProbe()
	if err != nil || !pointer {
		return coded("E_APP_WINDOW_POINTER", "err.app_window_pointer", err)
	}
	reporting = bridge.SetWindowReporting(name, true)
	if !reporting {
		return coded("E_APP_WINDOW_GUEST_TOOLS", "err.app_window_guest_tools", nil)
	}
	show, err := appwindow.Prepare(ctx, appwindow.SessionOptions{
		VMDir:   vm.Dir,
		TmpDir:  tmp,
		Console: service,
		Window: func(maxAge time.Duration) (guesttools.ActiveWindow, bool) {
			return bridge.ActiveWindow(name, maxAge)
		},
		PrepareClipboard: func(wait context.Context) (func(), error) {
			return bridge.PrepareGuestClipboardPaste(wait, name)
		},
		OnClipboardError: func(err error) {
			a.emitVMLogForDriver(info.DriverID, name, "App window paste: "+err.Error())
			a.mu.Lock()
			manager := a.trayMgr
			a.mu.Unlock()
			if manager != nil {
				manager.Notify(i18n.T(locale, "tray.notify.app_window_paste_retry"), name, true)
			}
		},
	})
	if errors.Is(err, appwindow.ErrNoWindow) {
		return coded("E_APP_WINDOW_NO_WINDOW", "err.app_window_no_window", nil)
	}
	if err != nil {
		return coded("E_APP_WINDOW_CAPTURE", "err.app_window_capture", err)
	}
	started = true
	go func() {
		defer finish()
		if err := show(); err != nil && ctx.Err() == nil {
			a.emitVMLogForDriver(info.DriverID, name, "App window closed: "+err.Error())
		}
	}()
	return nil
}

func (a *App) stopAppWindow() {
	a.mu.Lock()
	a.appWindowClosing = true
	run := a.appWindow
	a.mu.Unlock()
	if run == nil {
		return
	}
	run.cancel()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-run.done:
	case <-timer.C:
	}
}
