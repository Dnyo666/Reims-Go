package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Nwflower/reims-go/internal/config"
	"github.com/Nwflower/reims-go/internal/driver"
	vmlifecycle "github.com/Nwflower/reims-go/internal/lifecycle"
	"github.com/Nwflower/reims-go/internal/plugin"
	"github.com/Nwflower/reims-go/internal/vmstart"
)

func boolPtr(v bool) *bool { return &v }

func TestVMKeymapCaptureStatus(t *testing.T) {
	dir := t.TempDir()
	id := driver.BuiltinReimsMacOSDriverID
	drv := &appSecondDriver{id: id, vms: []driver.VMInfo{{Name: "mac", DriverID: id, Directory: dir, State: "running"}}}
	reg := plugin.NewRegistry(nil)
	if err := reg.Register(plugin.PluginDef{
		Manifest: plugin.Manifest{ID: "test." + id, Version: "1.0.0"},
		Source:   plugin.SourceBuiltin,
		Desired:  true,
		Activate: func(_ context.Context, sc *plugin.Scope) error {
			reg.RegisterGuestDriver(sc, id, drv)
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	reg.Reconcile(context.Background())
	a := &App{cfg: &config.Config{DataRoot: dir}, lifecycleSvc: vmlifecycle.New(reg, driver.NewRouter(reg, nil), nil)}
	t.Cleanup(func() { a.getInputService().Close() })
	for _, enabled := range []bool{true, false} {
		got, err := a.SetVMKeymap("mac", VMKeymapUpdate{Preset: "off", CaptureHostShortcuts: boolPtr(enabled)})
		if err != nil || got.Preset != "off" || !got.Running || got.CaptureHostShortcuts != enabled || got.NeedsGuestTools != enabled || len(got.Bindings) != 0 {
			t.Fatalf("SetVMKeymap capture=%v: %+v, %v", enabled, got, err)
		}
		got, err = a.GetVMKeymap("mac")
		if err != nil || got.Preset != "off" || !got.Running || got.CaptureHostShortcuts != enabled || got.NeedsGuestTools != enabled || len(got.Bindings) != 0 {
			t.Fatalf("GetVMKeymap capture=%v: %+v, %v", enabled, got, err)
		}
	}

	// Legacy Wails payloads omitting capture_host_shortcuts must preserve existing setting.
	if _, err := a.SetVMKeymap("mac", VMKeymapUpdate{Preset: "off", CaptureHostShortcuts: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"preset":"win_to_cmd","bindings":{}}`, `{"preset":"off","bindings":{}}`} {
		var legacy VMKeymapUpdate
		if err := json.Unmarshal([]byte(raw), &legacy); err != nil {
			t.Fatal(err)
		}
		if legacy.CaptureHostShortcuts != nil {
			t.Fatalf("legacy payload %s unexpectedly set pointer", raw)
		}
		got, err := a.SetVMKeymap("mac", legacy)
		if err != nil || !got.CaptureHostShortcuts || !got.NeedsGuestTools {
			t.Fatalf("legacy update %s lost capture flag: %+v, %v", raw, got, err)
		}
	}
	got, err := a.SetVMKeymap("mac", VMKeymapUpdate{Preset: "off", CaptureHostShortcuts: boolPtr(false)})
	if err != nil || got.CaptureHostShortcuts || got.NeedsGuestTools {
		t.Fatalf("explicit false did not disable capture: %+v, %v", got, err)
	}

	// Concurrent explicit enable + legacy update (omitting capture_host_shortcuts)
	// must serialize read-merge-save and never clobber capture back to false.
	const iterations = 16
	for i := 0; i < iterations; i++ {
		if _, err := a.SetVMKeymap("mac", VMKeymapUpdate{Preset: "off", CaptureHostShortcuts: boolPtr(false)}); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		done := make(chan error, 2)
		go func() {
			<-start
			_, err := a.SetVMKeymap("mac", VMKeymapUpdate{Preset: "off", CaptureHostShortcuts: boolPtr(true)})
			done <- err
		}()
		go func() {
			<-start
			_, err := a.SetVMKeymap("mac", VMKeymapUpdate{Preset: "win_to_cmd"})
			done <- err
		}()
		close(start)
		for j := 0; j < 2; j++ {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		final, err := a.GetVMKeymap("mac")
		if err != nil || !final.CaptureHostShortcuts {
			t.Fatalf("iter %d: concurrent legacy update clobbered capture flag: %+v, %v", i, final, err)
		}
	}
}

func TestKeymapStatusWithoutPluginManager(t *testing.T) {
	a := &App{}
	t.Cleanup(func() { a.getInputService().Close() })
	a.syncKeymapRules()
	cfg := vmstart.VMKeymapConfig{Preset: vmstart.KeymapWinToCmd}
	got := a.keymapStatus("mac", true, cfg)
	if got.Preset != "win_to_cmd" || got.Bindings["lwin"] != "lcmd" ||
		!got.NeedsGuestTools || !got.InputServiceAvailable || !got.Running || got.RequiredAgentVersion != KeymapRequiredAgentVersion ||
		got.GuestConnected || got.GuestKeymapActive || got.HookActive {
		t.Fatalf("unexpected status: %+v", got)
	}
	got = a.keymapStatus("mac", false, vmstart.DefaultVMKeymapConfig())
	if got.Preset != "off" || got.Running || got.NeedsGuestTools || got.Bindings == nil || len(got.Bindings) != 0 {
		t.Fatalf("unexpected defaults: %+v", got)
	}
}

func TestKeymapStatusWithoutInputService(t *testing.T) {
	a := &App{inputShuttingDown: true}
	status := a.keymapStatus("mac", true, vmstart.VMKeymapConfig{Preset: vmstart.KeymapWinToCmd})
	if status.InputServiceAvailable || status.HookActive || !status.NeedsGuestTools {
		t.Fatalf("unexpected status: %+v", status)
	}
}
