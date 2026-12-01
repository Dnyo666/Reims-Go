package macosdriver

import (
	"slices"
	"testing"

	"github.com/Nwflower/reims-go/internal/config"
	"github.com/Nwflower/reims-go/internal/host"
	"github.com/Nwflower/reims-go/internal/macos/reims"
	"github.com/Nwflower/reims-go/internal/plugin"
	rt "github.com/Nwflower/reims-go/internal/runtime"
)

func argKeys(in plugin.StartIntent) []string {
	keys := make([]string, 0, len(in.Args))
	for _, arg := range in.Args {
		keys = append(keys, arg.Key)
	}
	return keys
}

func TestPrepareWorkaroundsHonourSettingsAndRuntime(t *testing.T) {
	whpx, cold := true, true
	d := &ReimsMacOSDriver{opts: Options{OwnerID: "test.macos",
		WHPXFallbackEnabled: func() bool { return whpx }, ColdRebootEnabled: func() bool { return cold }}}
	rep := host.Report{WHPXCaps: host.WHPXCapabilities{KernelIrqchipAvailable: true, NestedVirtProperty: false}}
	var in plugin.StartIntent
	d.prepareWHPXFallback(config.Config{}, rt.Installed{}, reims.VMDetail{}, rep, &in)
	if !slices.Equal(argKeys(in), []string{keyKernelIrqchip}) {
		t.Fatalf("WHPX args = %+v", in.Args)
	}
	for _, key := range []string{keyOfflineHelper, keyWin10ColdReboot} {
		in.ClearKeys = append(in.ClearKeys, key)
	}
	in = plugin.StartIntent{}
	d.prepareWHPXFallback(config.Config{}, rt.Installed{Manifest: rt.Manifest{Capabilities: []string{"nested-virt-nonfatal"}}}, reims.VMDetail{}, rep, &in)
	if len(in.Args) != 0 || !slices.Contains(in.ClearKeys, keyKernelIrqchip) {
		t.Fatalf("capable runtime = %+v", in)
	}
	whpx = false
	in = plugin.StartIntent{}
	d.prepareWHPXFallback(config.Config{}, rt.Installed{}, reims.VMDetail{}, rep, &in)
	if len(in.Args) != 0 {
		t.Fatalf("disabled WHPX fallback = %+v", in)
	}

	rep.NeedsColdRebootWorkaround = true
	root := t.TempDir()
	cfg := config.Config{DataRoot: root}
	in = plugin.StartIntent{}
	if err := d.prepareColdReboot(cfg, "mac", root, rep, &in); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(argKeys(in), keyWin10ColdReboot) || len(in.PostStart) != 1 {
		t.Fatalf("cold reboot = %+v", in)
	}
	cold = false
	in = plugin.StartIntent{}
	if err := d.prepareColdReboot(cfg, "mac", root, rep, &in); err != nil {
		t.Fatal(err)
	}
	if len(in.Args) != 0 || len(in.PostStart) != 0 {
		t.Fatalf("disabled cold reboot = %+v", in)
	}
}
