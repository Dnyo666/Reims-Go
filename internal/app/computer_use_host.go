package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/internal/plugin"
	"github.com/Nwflower/reims-go/internal/plugin/builtin"
	"github.com/Nwflower/reims-go/internal/thumb"
)

const computerUsePreviewWidth = 1280
const computerUseMaxTextRunes = 4000

func (a *App) computerUseHostHandlers(mgr *plugin.Manager, pluginID string) map[string]plugin.RPCRequestHandler {
	if mgr == nil || mgr.Broker() == nil {
		return nil
	}
	return map[string]plugin.RPCRequestHandler{
		"host/vm.list":            a.authorizedComputerUseHandler(mgr, pluginID, "vm:read", "host/vm.list", a.handleComputerUseVMList),
		"host/vm.get":             a.authorizedComputerUseHandler(mgr, pluginID, "vm:read", "host/vm.get", a.handleComputerUseVMGet),
		"host/vm.start":           a.authorizedComputerUseHandler(mgr, pluginID, "vm:control", "host/vm.start", a.handleComputerUseVMStart),
		"host/vm.shutdown":        a.authorizedComputerUseHandler(mgr, pluginID, "vm:control", "host/vm.shutdown", a.handleComputerUseVMShutdown),
		"host/console.screenshot": a.authorizedComputerUseHandler(mgr, pluginID, "vm:screen", "host/console.screenshot", a.handleComputerUseScreenshot),
		"host/console.pointer":    a.authorizedComputerUseHandler(mgr, pluginID, "qmp:write", "host/console.pointer", a.handleComputerUsePointer),
		"host/console.key":        a.authorizedComputerUseHandler(mgr, pluginID, "qmp:write", "host/console.key", a.handleComputerUseKey),
		"host/console.type":       a.authorizedComputerUseHandler(mgr, pluginID, "qmp:write", "host/console.type", a.handleComputerUseType),
		"host/console.typeSecret": a.authorizedComputerUseHandler(mgr, pluginID, "qmp:write", "host/console.typeSecret", func(ctx context.Context, raw json.RawMessage) (any, error) {
			if pluginID != "reims.agent" {
				return nil, errors.New("secret typing is reserved for reims.agent")
			}
			return a.handleComputerUseTypeSecret(ctx, raw)
		}),
	}
}

func (a *App) handleComputerUseTypeSecret(ctx context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		VM      string `json:"vm"`
		Setting string `json:"setting"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Setting) == "" {
		return nil, errors.New("secret setting name is required")
	}
	vm, err := a.resolveComputerUseVM(req.VM)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	mgr := a.pluginMgr
	a.mu.Unlock()
	if mgr == nil {
		return nil, errors.New("plugin manager is unavailable")
	}
	secret, err := mgr.SecretSetting("reims.agent", vm.Ref().Key(), req.Setting)
	if err != nil {
		return nil, err
	}
	defer func() { secret = "" }()
	if len(secret) == 0 || utf8.RuneCountInString(secret) > computerUseMaxTextRunes {
		return nil, errors.New("secret must contain between 1 and 4000 characters")
	}
	count, err := a.injectTextIntoVMWithLogging(vm.Name, vm.Directory, secret, false, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"characters": count}, nil
}

func (a *App) handleComputerUseVMList(ctx context.Context, _ json.RawMessage) (any, error) {
	items, err := a.listVMsInternal(ctx)
	if err != nil {
		return nil, err
	}
	vms := make([]map[string]any, 0, len(items))
	for _, item := range items {
		info, err := a.resolveVMInfo(item.DriverID, item.Name)
		if err != nil {
			continue
		}
		vms = append(vms, a.computerUseVMView(info))
	}
	return map[string]any{"vms": vms}, nil
}

func (a *App) handleComputerUseVMGet(_ context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	info, err := a.resolveComputerUseVMInfo(req.VM)
	if err != nil {
		return nil, err
	}
	return a.computerUseVMView(info), nil
}

func (a *App) computerUseVMView(vm driver.VMInfo) map[string]any {
	view := map[string]any{
		"vm":        vm.Ref().Key(),
		"name":      vm.Name,
		"driver_id": vm.DriverID,
		"state":     vm.State,
	}
	if vm.CPUs > 0 {
		view["cpus"] = vm.CPUs
	}
	if vm.Memory != "" {
		view["memory"] = vm.Memory
	}
	if vm.DiskSummary != "" {
		view["disk_summary"] = vm.DiskSummary
	}
	if vm.SSHPort > 0 {
		view["ssh_port"] = vm.SSHPort
	}
	if len(vm.Capabilities) > 0 {
		view["capabilities"] = append([]string(nil), vm.Capabilities...)
	}
	username := a.GetVMSSHUserWithDriver(vm.DriverID, vm.Name)
	a.mu.Lock()
	mgr := a.pluginMgr
	a.mu.Unlock()
	if mgr != nil {
		settings := mgr.GetSettings("reims.agent", vm.Ref().Key(), false)
		if configured, ok := settings["username"].(string); ok && strings.TrimSpace(configured) != "" {
			username = strings.TrimSpace(configured)
		}
	}
	if username != "" {
		view["ssh_username"] = username
	}
	return view
}

func (a *App) handleComputerUseVMStart(_ context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	vm, err := a.resolveComputerUseVMInfo(req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.StartVMWithDriver(vm.DriverID, vm.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseVMShutdown(_ context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	vm, err := a.resolveComputerUseVMInfo(req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.StopVMWithDriver(vm.DriverID, vm.Name, false); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

type computerUseHandler func(context.Context, json.RawMessage) (any, error)

func (a *App) authorizedComputerUseHandler(mgr *plugin.Manager, pluginID, permission, method string, run computerUseHandler) plugin.RPCRequestHandler {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		broker := mgr.Broker()
		if err := broker.Authorize(pluginID, permission); err != nil {
			return nil, err
		}
		result, err := run(ctx, raw)
		if err != nil {
			broker.Audit(pluginID, "HOST_API_ERROR", method)
			return nil, err
		}
		broker.Audit(pluginID, "HOST_API", method)
		return result, nil
	}
}

func (a *App) resolveComputerUseVM(ref string) (driver.VMInfo, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return driver.VMInfo{}, errors.New("VM reference is required")
	}
	vm, err := a.resolveComputerUseVMInfo(ref)
	if err != nil {
		return driver.VMInfo{}, err
	}
	if driver.CanonicalDriverID(vm.DriverID) != builtin.IDDriverReimsMacOS {
		return driver.VMInfo{}, fmt.Errorf("computer use is unavailable for driver %q", vm.DriverID)
	}
	current, ok := a.polledVMForDriver(vm.DriverID, vm.Name)
	if !ok || current.State != "running" || current.PID == nil || *current.PID <= 0 {
		return driver.VMInfo{}, fmt.Errorf("VM %q is not running", vm.Name)
	}
	if vm.Directory == "" {
		vm.Directory = current.Dir
	}
	if vm.Directory == "" {
		return driver.VMInfo{}, fmt.Errorf("VM %q has no console directory", vm.Name)
	}
	return vm, nil
}

// resolveComputerUseVMInfo accepts the bare VM name used by the UI and the
// canonical driverID:name reference returned by the VM list and resource APIs.
func (a *App) resolveComputerUseVMInfo(ref string) (driver.VMInfo, error) {
	ref = strings.TrimSpace(ref)
	if parsed, ok := driver.ParseVMRef(ref); ok {
		return a.resolveVMInfo(parsed.DriverID, parsed.Name)
	}
	return a.resolveVMInfo("", ref)
}

func (a *App) handleComputerUseScreenshot(ctx context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	vm, err := a.resolveComputerUseVM(req.VM)
	if err != nil {
		return nil, err
	}
	service, err := a.computerUseService()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.cfg == nil {
		a.mu.Unlock()
		return nil, errors.New("application configuration is unavailable")
	}
	tempDir := a.cfg.TempDir()
	a.mu.Unlock()
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(tempDir, "computer-use-*.ppm")
	if err != nil {
		return nil, err
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	defer os.Remove(path)
	format, err := service.Screendump(ctx, vm.Directory, path)
	if err != nil {
		return nil, err
	}
	sourceSize, err := thumb.Size(path, format)
	if err != nil {
		return nil, err
	}
	preview, err := thumb.LoadPreview(path, format, computerUsePreviewWidth)
	if err != nil {
		return nil, err
	}
	if preview == nil {
		return nil, errors.New("VM screen is blank")
	}
	encoded, err := thumb.JPEG(preview, 84)
	if err != nil {
		return nil, err
	}
	bounds := preview.Bounds()
	return map[string]any{
		"mime_type":     "image/jpeg",
		"width":         bounds.Dx(),
		"height":        bounds.Dy(),
		"source_width":  sourceSize.X,
		"source_height": sourceSize.Y,
		"data":          base64.StdEncoding.EncodeToString(encoded),
	}, nil
}

func (a *App) handleComputerUsePointer(ctx context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		VM         string `json:"vm"`
		Action     string `json:"action"`
		X          int    `json:"x"`
		Y          int    `json:"y"`
		Width      int    `json:"width"`
		Height     int    `json:"height"`
		Button     string `json:"button"`
		Down       *bool  `json:"down"`
		Delta      int    `json:"delta"`
		Horizontal bool   `json:"horizontal"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	vm, err := a.resolveComputerUseVM(req.VM)
	if err != nil {
		return nil, err
	}
	service, err := a.computerUseService()
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "move":
		available, err := service.PointerAvailable(ctx, vm.Directory)
		if err != nil {
			return nil, err
		}
		if !available {
			return nil, errors.New("VM has no active absolute pointer")
		}
		err = service.MouseMove(ctx, vm.Directory, req.X, req.Y, req.Width, req.Height)
	case "button":
		if req.Down == nil {
			return nil, errors.New("button action requires down")
		}
		err = service.MouseButton(ctx, vm.Directory, req.Button, *req.Down)
	case "click":
		err = service.MouseClick(ctx, vm.Directory, req.Button)
	case "scroll":
		err = service.MouseScroll(ctx, vm.Directory, req.Delta, req.Horizontal)
	default:
		return nil, fmt.Errorf("unsupported pointer action %q", req.Action)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseKey(ctx context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		VM        string   `json:"vm"`
		Key       string   `json:"key"`
		Modifiers []string `json:"modifiers"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Key) == "" {
		return nil, errors.New("key is required")
	}
	vm, err := a.resolveComputerUseVM(req.VM)
	if err != nil {
		return nil, err
	}
	service, err := a.computerUseService()
	if err != nil {
		return nil, err
	}
	if err := service.PressKey(ctx, vm.Directory, req.Key, req.Modifiers...); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseType(ctx context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		VM   string `json:"vm"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if len(req.Text) == 0 || !utf8.ValidString(req.Text) {
		return nil, errors.New("text must be non-empty valid UTF-8")
	}
	if utf8.RuneCountInString(req.Text) > computerUseMaxTextRunes {
		return nil, fmt.Errorf("text exceeds %d characters", computerUseMaxTextRunes)
	}
	vm, err := a.resolveComputerUseVM(req.VM)
	if err != nil {
		return nil, err
	}
	n, err := a.injectTextIntoVMWithLogging(vm.Name, vm.Directory, req.Text, false, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"characters": n}, nil
}
