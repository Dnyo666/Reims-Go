package app

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Nwflower/reims-go/internal/plugin"
)

func TestComputerUseHostHandlersArePermissionCheckedAndAudited(t *testing.T) {
	dataRoot := t.TempDir()
	mgr, err := plugin.NewManager(plugin.ManagerOptions{DataRoot: dataRoot, HostVersion: "0.2.11"})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	const pluginID = "test.mcp.computer-use"
	if err := mgr.Registry().Register(plugin.PluginDef{
		Manifest: plugin.Manifest{
			ID:          pluginID,
			Version:     "1.0.0",
			Permissions: []string{"qmp:write"},
		},
		Source:              plugin.SourceMarket,
		Trust:               plugin.TrustOfficial,
		Desired:             true,
		ApprovedPermissions: []string{"qmp:write"},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	mgr.Registry().Reconcile(context.Background())

	app := &App{}
	called := false
	const secret = "caller-provided-secret"
	handler := app.authorizedComputerUseHandler(mgr, pluginID, "qmp:write", "host/console.type", func(_ context.Context, _ json.RawMessage) (any, error) {
		called = true
		return map[string]any{"ok": true}, nil
	})
	result, err := handler(context.Background(), json.RawMessage(`{"text":"`+secret+`"}`))
	if err != nil || !called || result == nil {
		t.Fatalf("authorized handler result=%v called=%t err=%v", result, called, err)
	}

	log, err := os.ReadFile(plugin.NewPluginsLayout(dataRoot).LogPath(pluginID))
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	if !strings.Contains(string(log), "host/console.type") || strings.Contains(string(log), secret) {
		t.Fatalf("audit log did not record only the method name: %s", log)
	}

	deniedCalled := false
	denied := app.authorizedComputerUseHandler(mgr, pluginID, "vm:screen", "host/console.screenshot", func(context.Context, json.RawMessage) (any, error) {
		deniedCalled = true
		return nil, nil
	})
	if _, err := denied(context.Background(), nil); err == nil || deniedCalled {
		t.Fatalf("undeclared permission call err=%v called=%t", err, deniedCalled)
	}

	methods := app.computerUseHostHandlers(mgr, pluginID)
	want := []string{
		"host/vm.list", "host/vm.get", "host/vm.start", "host/vm.shutdown",
		"host/console.screenshot", "host/console.pointer", "host/console.key", "host/console.type", "host/console.typeSecret",
	}
	for _, method := range want {
		if methods[method] == nil {
			t.Errorf("missing Host API handler %q", method)
		}
	}
	if _, err := methods["host/console.typeSecret"](context.Background(), json.RawMessage(`{"vm":"fixture","setting":"login_password"}`)); err == nil {
		t.Fatal("non-agent plugin accessed the secret typing handler")
	}
}
