package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Nwflower/reims-go/internal/driver"
	"github.com/Nwflower/reims-go/internal/host"
	"github.com/Nwflower/reims-go/internal/i18n"
	"github.com/Nwflower/reims-go/internal/macos/reims"
	"github.com/Nwflower/reims-go/internal/macos/startprep"
	"github.com/Nwflower/reims-go/internal/networkmsg"
	"github.com/Nwflower/reims-go/internal/packetbridge"
	"github.com/Nwflower/reims-go/internal/qmp"
	rt "github.com/Nwflower/reims-go/internal/runtime"
	"github.com/Nwflower/reims-go/internal/vmstart"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// ToggleBorderless switches borderless fullscreen startup through the native macOS settings flow.
func (a *App) ToggleBorderless(name string, enabled bool) error {
	v := enabled
	return a.ApplyVMSettings(reims.SetOpts{Name: name, Borderless: &v})
}

func (a *App) ValidateCreate(opts reims.CreateOpts) []reims.ValidationIssue {
	a.mu.Lock()
	root := a.cfg.DataRoot
	loc := i18n.EffectiveLocale(a.cfg.Locale)
	a.mu.Unlock()
	issues := reims.ValidateCreateLocalized(opts, host.Inspect(root), loc)
	// reims-ctl refuses a name already registered; say so before the create runs.
	if vms, err := a.listVMsInternal(context.Background()); err == nil {
		for _, vm := range vms {
			if strings.EqualFold(vm.Name, strings.TrimSpace(opts.Name)) {
				issues = append(issues, reims.ValidationIssue{Field: "name", Code: "name_taken", Message: i18n.T(loc, "validate.name_taken", vm.Name)})
				break
			}
		}
	}
	return issues
}

func (a *App) PreviewCreate(opts reims.CreateOpts) (string, error) {
	return reims.PreviewCreateCommand(opts)
}

func (a *App) CreateVM(opts reims.CreateOpts) error {
	if err := a.requireWritableDataRoot(); err != nil {
		return err
	}
	return a.createVMFlow(opts)
}

func (a *App) ValidateSet(opts reims.SetOpts) ([]reims.ValidationIssue, error) {
	cur, err := a.GetVMDetail(opts.Name)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	root := a.cfg.DataRoot
	loc := a.cfg.Locale
	a.mu.Unlock()
	return reims.ValidateSetLocalized(opts, cur, host.Inspect(root), loc), nil
}

func (a *App) ApplyVMSettings(opts reims.SetOpts) error {
	a.networkMu.Lock()
	defer a.networkMu.Unlock()
	cur, err := a.GetVMDetail(opts.Name)
	if err != nil {
		return err
	}
	if record, err := readNetworkRecord(cur.Directory); err != nil {
		return err
	} else if record.Pending {
		return networkmsg.Localize(networkmsg.Error("packet_pending", nil), a.locale())
	}
	if cur.NetworkMode == "bridge" {
		if opts.Network != nil {
			return networkmsg.Localize(networkmsg.Error("mode_managed", nil), a.locale())
		}
		if opts.ExtraArgs != nil && (reims.NetworkMode(false, *opts.ExtraArgs) != "bridge" || reims.PacketBridgePort(*opts.ExtraArgs) != reims.PacketBridgePort(cur.ExtraArgs)) {
			return networkmsg.Localize(networkmsg.Error("parameters_managed", nil), a.locale())
		}
	}
	a.mu.Lock()
	root := a.cfg.DataRoot
	loc := a.cfg.Locale
	a.mu.Unlock()
	if issues := reims.ValidateSetLocalized(opts, cur, host.Inspect(root), loc); len(issues) > 0 {
		return fmt.Errorf("%s", issues[0].Message)
	}
	w := vmstart.LineWriter(func(line string) { a.emitVMLog(opts.Name, line) })
	a.mu.Lock()
	svc := a.lifecycleSvc
	a.mu.Unlock()
	guestLangChanged := strings.TrimSpace(opts.GuestLang) != "" && strings.TrimSpace(opts.GuestLang) != cur.GuestLang
	if svc != nil {
		raw, _ := json.Marshal(opts)
		var changes map[string]any
		_ = json.Unmarshal(raw, &changes)
		if err := svc.Set(context.Background(), driver.NewVMRef("", opts.Name), changes, w, w); err != nil {
			a.emitVMLog(opts.Name, "Set error: "+err.Error())
			return err
		}
	} else {
		c, err := a.client()
		if err != nil {
			return err
		}
		_, release, err := startprep.LockMutableVM(a.baseCtx(), c, opts.Name)
		if err != nil {
			return err
		}
		defer release()
		if reims.HasCtlSetChanges(opts) {
			if err := c.Set(context.Background(), opts, w, w); err != nil {
				a.emitVMLog(opts.Name, "Set error: "+err.Error())
				return err
			}
		}
		if guestLangChanged {
			prep, err := a.prep(opts.Name)
			if err == nil {
				err = prep.ApplyGuestLang(context.Background(), cur.Directory, opts.GuestLang, cur.State == "running")
			}
			if err != nil {
				a.emitVMLog(opts.Name, "Guest language error: "+err.Error())
				return err
			}
		} else if cur.State != "running" && opts.Graphics != "" && opts.Graphics != cur.Graphics {
			if prep, err := a.prep(opts.Name); err == nil {
				prep.ReplayGuestLang(context.Background(), cur.Directory)
			}
		}
	}
	if cur.State == "running" {
		var diffs []PendingChange
		if opts.CPUs > 0 && opts.CPUs != cur.CPUs {
			diffs = append(diffs, PendingChange{Field: "cpus", From: fmt.Sprintf("%d", cur.CPUs), To: fmt.Sprintf("%d", opts.CPUs)})
		}
		if opts.Memory != "" && !strings.EqualFold(opts.Memory, cur.Memory) {
			diffs = append(diffs, PendingChange{Field: "memory", From: cur.Memory, To: opts.Memory})
		}
		if opts.Resolution != "" && opts.Resolution != cur.Resolution {
			diffs = append(diffs, PendingChange{Field: "resolution", From: cur.Resolution, To: opts.Resolution})
		}
		if opts.GPU != "" && opts.GPU != cur.GPU {
			diffs = append(diffs, PendingChange{Field: "gpu", From: cur.GPU, To: opts.GPU})
		}
		if opts.Displays > 0 && opts.Displays != cur.Displays {
			diffs = append(diffs, PendingChange{Field: "displays", From: fmt.Sprintf("%d", cur.Displays), To: fmt.Sprintf("%d", opts.Displays)})
		}
		if opts.Borderless != nil && *opts.Borderless != cur.Borderless {
			diffs = append(diffs, PendingChange{Field: "borderless", From: fmt.Sprintf("%v", cur.Borderless), To: fmt.Sprintf("%v", *opts.Borderless)})
		}
		if opts.Audio != nil && *opts.Audio != cur.Audio {
			diffs = append(diffs, PendingChange{Field: "audio", From: fmt.Sprintf("%v", cur.Audio), To: fmt.Sprintf("%v", *opts.Audio)})
		}
		if opts.AudioBackend != "" && opts.AudioBackend != cur.AudioBackend {
			from := cur.AudioBackend
			if from == "" {
				from = "auto"
			}
			diffs = append(diffs, PendingChange{Field: "audio_backend", From: from, To: opts.AudioBackend})
		}
		if guestLangChanged {
			from := cur.GuestLang
			if from == "" {
				from = "en-US:0"
			}
			diffs = append(diffs, PendingChange{Field: "guest_lang", From: from, To: strings.TrimSpace(opts.GuestLang)})
		}
		if len(diffs) > 0 {
			a.mu.Lock()
			a.pendingChanges[vmKey(opts.Name)] = append(a.pendingChanges[vmKey(opts.Name)], diffs...)
			a.mu.Unlock()
		}
	}
	a.emitVMLog(opts.Name, "Updated VM settings for "+opts.Name)
	wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	return nil
}

type VMNetworkSettings struct {
	Adapters        []NetworkAdapter `json:"adapters"`
	UplinkGUID      string           `json:"uplink_guid"`
	UplinkName      string           `json:"uplink_name"`
	Ready           bool             `json:"ready"`
	RecoveryPending bool             `json:"recovery_pending"`
	Notes           []string         `json:"notes"`
	Mode            string           `json:"mode"`
	Running         bool             `json:"running"`
}

type NetworkAdapter packetbridge.Adapter

func (a *App) ListNetworkAdapters() (result []NetworkAdapter, err error) {
	defer a.localizeNetworkError(&err)
	ctx, cancel := context.WithTimeout(a.baseCtx(), 20*time.Second)
	defer cancel()
	adapters, err := packetbridge.ListAdapters(ctx)
	if err != nil {
		return nil, err
	}
	result = make([]NetworkAdapter, 0, len(adapters))
	for _, adapter := range adapters {
		result = append(result, NetworkAdapter(adapter))
	}
	return result, nil
}

// 本地恢复文件可能包含设备身份，只存虚拟机目录且不写日志。
type networkRecord struct {
	Version            int    `json:"version"`
	PacketPort         int    `json:"packet_port,omitempty"`
	UplinkGUID         string `json:"uplink_guid"`
	Pending            bool   `json:"pending"`
	PreviousNetwork    bool   `json:"previous_network,omitempty"`
	PreviousExtra      string `json:"previous_extra,omitempty"`
	PreviousUplinkGUID string `json:"previous_uplink_guid,omitempty"`
}

const networkRecordFile = ".reims-go-network.json"

func readNetworkRecord(dir string) (networkRecord, error) {
	var record networkRecord
	raw, err := os.ReadFile(filepath.Join(dir, networkRecordFile))
	if errors.Is(err, os.ErrNotExist) {
		return record, nil
	}
	if err != nil {
		return record, err
	}
	if json.Unmarshal(raw, &record) != nil || record.Version != 1 {
		return record, networkmsg.Error("record_invalid", nil)
	}
	return record, nil
}

func saveNetworkRecord(dir string, record networkRecord) error {
	return writeNetworkJSON(dir, networkRecordFile, record)
}

func writeNetworkJSON(dir, name string, value any) error {
	if strings.TrimSpace(dir) == "" {
		return networkmsg.Error("directory_missing", nil)
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".reims-network-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func (a *App) GetVMNetworkSettings(name string) (result VMNetworkSettings, err error) {
	defer a.localizeNetworkError(&err)
	c, err := a.client()
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 30*time.Second)
	defer cancel()
	d, err := c.Show(ctx, name)
	if err != nil {
		return result, err
	}
	record, err := readNetworkRecord(d.Directory)
	if err != nil {
		return result, err
	}
	result.Adapters, err = a.ListNetworkAdapters()
	if err != nil {
		return result, err
	}
	result.Mode = d.NetworkMode
	result.UplinkGUID = record.UplinkGUID
	result.RecoveryPending = record.Pending
	result.Ready = d.NetworkMode != "custom" && !record.Pending
	list, err := c.List(ctx)
	if err != nil {
		return result, err
	}
	a.mu.Lock()
	transition := a.transitions[vmKey(name)]
	a.mu.Unlock()
	result.Running = networkVMRunning(reims.VMListItem{}, d, transition)
	for _, item := range list {
		if item.Name == name {
			result.Running = networkVMRunning(item, d, transition)
		}
	}
	var selected NetworkAdapter
	var connected []NetworkAdapter
	for _, adapter := range result.Adapters {
		if adapterGUIDKey(adapter.GUID) == adapterGUIDKey(record.UplinkGUID) {
			selected = adapter
		}
		if adapter.Status == "Up" {
			connected = append(connected, adapter)
		}
	}
	result.UplinkName = selected.Name
	if result.UplinkGUID == "" && d.NetworkMode != "bridge" && len(connected) == 1 {
		result.UplinkGUID = connected[0].GUID
	}
	if d.NetworkMode == "bridge" {
		result.Ready = result.Ready && record.PacketPort > 0 && record.PacketPort == reims.PacketBridgePort(d.ExtraArgs) && selected.GUID != "" && selected.Status == "Up"
		if err := packetbridge.Available(); err != nil {
			result.Ready = false
			result.Notes = append(result.Notes, networkmsg.Summary(err, a.locale()))
		}
	}
	return result, nil
}

func (a *App) ApplyVMNetwork(name, mode, uplink string) (result VMNetworkSettings, err error) {
	defer a.localizeNetworkError(&err)
	return a.applyVMNetwork(a.baseCtx(), name, mode, uplink)
}

func (a *App) applyVMNetwork(parent context.Context, name, mode, uplink string) (VMNetworkSettings, error) {
	if err := a.requireWritableDataRoot(); err != nil {
		return VMNetworkSettings{}, err
	}
	if mode != "off" && mode != "nat" && mode != "bridge" {
		return VMNetworkSettings{}, networkmsg.Error("mode_invalid", nil)
	}
	a.networkMu.Lock()
	defer a.networkMu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 20*time.Minute)
	defer cancel()
	c, err := a.client()
	if err != nil {
		return VMNetworkSettings{}, err
	}
	d, release, err := startprep.LockMutableVM(ctx, c, name)
	if err != nil {
		return VMNetworkSettings{}, err
	}
	defer release()
	if d.Directory == "" {
		return VMNetworkSettings{}, networkmsg.Error("directory_missing", nil)
	}
	list, err := c.List(ctx)
	if err != nil {
		return VMNetworkSettings{}, err
	}
	a.mu.Lock()
	transition := a.transitions[vmKey(name)]
	a.mu.Unlock()
	running := networkVMRunning(reims.VMListItem{}, d, transition)
	for _, item := range list {
		if item.Name == name {
			running = networkVMRunning(item, d, transition)
		}
	}
	record, err := readNetworkRecord(d.Directory)
	if err != nil {
		return VMNetworkSettings{}, err
	}
	if running && (d.State != "running" || transition != "" || mode != "bridge" || d.NetworkMode != "bridge" || record.Pending) {
		return VMNetworkSettings{}, networkmsg.Error("stop_first", nil)
	}
	if record.Pending {
		if err := a.recoverPacketNetwork(ctx, c, d, record); err != nil {
			return VMNetworkSettings{}, err
		}
		d, err = c.Show(ctx, name)
		if err != nil {
			return VMNetworkSettings{}, err
		}
		record, err = readNetworkRecord(d.Directory)
		if err != nil {
			return VMNetworkSettings{}, err
		}
	}
	if d.NetworkMode == "custom" {
		return VMNetworkSettings{}, networkmsg.Error("custom_topology", nil)
	}
	var selected packetbridge.Adapter
	if mode == "bridge" {
		adapters, err := packetbridge.ListAdapters(ctx)
		if err != nil {
			return VMNetworkSettings{}, err
		}
		selected, err = selectPacketUplink(adapters, uplink)
		if err != nil {
			return VMNetworkSettings{}, err
		}
	}
	if running {
		if err := a.switchPacketUplink(ctx, c, d, selected, record); err != nil {
			return VMNetworkSettings{}, err
		}
	} else if err := a.applyPacketNetwork(ctx, c, d, mode, selected, record); err != nil {
		return VMNetworkSettings{}, err
	}
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	settings, err := a.GetVMNetworkSettings(name)
	if err != nil {
		a.emitLog(name, networkmsg.Text(a.locale(), "log.refresh_failed"))
		return VMNetworkSettings{Mode: mode, UplinkGUID: selected.GUID, UplinkName: selected.Name, Ready: true}, nil
	}
	return settings, nil
}

// 未完成操作只恢复该虚拟机配置，不改宿主网卡。
func (a *App) recoverPacketNetwork(ctx context.Context, c networkControlClient, d reims.VMDetail, record networkRecord) error {
	if reims.NetworkMode(record.PreviousNetwork, record.PreviousExtra) == "custom" {
		return networkmsg.Error("custom_topology", nil)
	}
	restored := networkRecord{Version: 1, PacketPort: reims.PacketBridgePort(record.PreviousExtra), UplinkGUID: record.PreviousUplinkGUID}
	return networkRollback(ctx, func(recoveryCtx context.Context) error {
		if err := c.Set(recoveryCtx, reims.SetOpts{Name: d.Name, Network: &record.PreviousNetwork, ExtraArgs: &record.PreviousExtra}, io.Discard, io.Discard); err != nil {
			return err
		}
		a.stopPacketBridge(d.Name)
		if restored.PacketPort > 0 {
			d.Network = record.PreviousNetwork
			d.ExtraArgs = record.PreviousExtra
			if err := a.preparePacketNetwork(recoveryCtx, c, d, restored); err != nil {
				return err
			}
		}
		return saveNetworkRecord(d.Directory, restored)
	})()
}

// 启动和恢复只重开 Npcap 通道，不改写封存的设备参数。
func (a *App) prepareVMNetwork(c *reims.Client, d reims.VMDetail) (err error) {
	defer a.localizeNetworkError(&err)
	record, err := readNetworkRecord(d.Directory)
	if err != nil {
		return err
	}
	if record.Pending {
		return networkmsg.Error("packet_pending", nil)
	}
	if d.NetworkMode != "bridge" {
		a.stopPacketBridge(d.Name)
		return nil
	}
	return a.preparePacketNetwork(a.baseCtx(), c, d, record)
}

func selectPacketUplink(adapters []packetbridge.Adapter, guid string) (packetbridge.Adapter, error) {
	for _, adapter := range adapters {
		if guid != "" && adapterGUIDKey(adapter.GUID) == adapterGUIDKey(guid) && adapter.Status == "Up" {
			return adapter, nil
		}
	}
	return packetbridge.Adapter{}, networkmsg.Error("physical_uplink_select", nil)
}

func (a *App) ensurePacketBridge(d reims.VMDetail, adapter packetbridge.Adapter, mac string, port int) (*packetbridge.Bridge, error) {
	a.mu.Lock()
	cfgCopy := *a.cfg
	a.mu.Unlock()
	active, err := rt.ResolveActive(&cfgCopy)
	if err != nil {
		return nil, err
	}
	name := d.Name
	a.packetMu.Lock()
	defer a.packetMu.Unlock()
	if a.packetBridges == nil {
		a.packetBridges = map[string]*packetbridge.Bridge{}
	}
	if existing := a.packetBridges[name]; existing != nil {
		cfg := existing.Config()
		if adapterGUIDKey(cfg.AdapterGUID) == adapterGUIDKey(adapter.GUID) && cfg.GuestMAC == mac && cfg.Port == port && cfg.VMDir == d.Directory && cfg.QEMUPath == active.QemuPath() {
			return existing, nil
		}
		existing.Close()
		delete(a.packetBridges, name)
	}
	bridge, err := packetbridge.Open(packetbridge.Config{AdapterGUID: adapter.GUID, AdapterIndex: adapter.Index, GuestMAC: mac, Port: port, VMDir: d.Directory, QEMUPath: active.QemuPath()})
	if err != nil {
		return nil, err
	}
	a.packetBridges[name] = bridge
	return bridge, nil
}

func (a *App) stopPacketBridge(name string) {
	a.packetMu.Lock()
	bridge := a.packetBridges[name]
	delete(a.packetBridges, name)
	a.packetMu.Unlock()
	if bridge != nil {
		bridge.Close()
	}
}

func (a *App) closePacketBridges() {
	a.packetMu.Lock()
	bridges := a.packetBridges
	a.packetBridges = nil
	a.packetMu.Unlock()
	for _, bridge := range bridges {
		bridge.Close()
	}
}

func (a *App) preparePacketNetwork(ctx context.Context, c networkControlClient, d reims.VMDetail, record networkRecord) error {
	if record.Pending || record.PacketPort <= 0 || record.PacketPort != reims.PacketBridgePort(d.ExtraArgs) {
		return networkmsg.Error("packet_pending", nil)
	}
	adapters, err := packetbridge.ListAdapters(ctx)
	if err != nil {
		return err
	}
	adapter, err := selectPacketUplink(adapters, record.UplinkGUID)
	if err != nil {
		return err
	}
	command, err := c.CommandText(ctx, d.Name)
	if err != nil {
		return err
	}
	mac, err := reims.MainNetworkMAC(command)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = a.ensurePacketBridge(d, adapter, mac, record.PacketPort)
	return err
}

func (a *App) registerExistingPacketBridges(ctx context.Context) {
	c, err := a.client()
	if err != nil {
		return
	}
	vms, err := c.List(ctx)
	if err != nil {
		return
	}
	for _, vm := range vms {
		if vm.State != "running" {
			continue
		}
		d, err := c.Show(ctx, vm.Name)
		if err != nil || reims.PacketBridgePort(d.ExtraArgs) == 0 {
			continue
		}
		record, err := readNetworkRecord(d.Directory)
		if err == nil {
			err = a.preparePacketNetwork(ctx, c, d, record)
		}
		if err != nil {
			a.emitLog(vm.Name, networkmsg.Text(a.locale(), "log.packet_restore_failed")+" "+networkmsg.Localize(err, a.locale()).Error())
		}
	}
}

// 运行中只重开转发通道，QEMU 按 reconnect-ms 重连，设备参数保持不变。
func (a *App) switchPacketUplink(ctx context.Context, c networkControlClient, d reims.VMDetail, selected packetbridge.Adapter, previous networkRecord) error {
	if previous.Pending || previous.PacketPort <= 0 || previous.PacketPort != reims.PacketBridgePort(d.ExtraArgs) {
		return networkmsg.Error("packet_pending", nil)
	}
	if err := packetbridge.CheckAdapter(selected.GUID, selected.Index); err != nil {
		return err
	}
	command, err := c.CommandText(ctx, d.Name)
	if err != nil {
		return err
	}
	mac, err := reims.MainNetworkMAC(command)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	q, err := qmp.Dial(ctx, "unix", qmp.SocketPath(d.Directory))
	if err != nil {
		return networkmsg.Error("link_refresh", err)
	}
	defer q.Close()
	record := networkRecord{Version: 1, PacketPort: previous.PacketPort, UplinkGUID: selected.GUID, Pending: true, PreviousNetwork: d.Network, PreviousExtra: d.ExtraArgs, PreviousUplinkGUID: previous.UplinkGUID}
	if err := saveNetworkRecord(d.Directory, record); err != nil {
		return err
	}
	linkTouched := false
	restored, err := runNetworkTransaction(networkTransaction{
		prepareHost: func() error {
			bridge, err := a.ensurePacketBridge(d, selected, mac, record.PacketPort)
			if err != nil {
				return err
			}
			readyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := bridge.WaitConnected(readyCtx); err != nil {
				return networkmsg.Error("packet_reconnect", err)
			}
			linkTouched = true
			if err := qmp.CycleLink(ctx, q, reims.PacketBridgeID, 2*time.Second); err != nil {
				return networkmsg.Error("link_refresh", err)
			}
			return nil
		},
		commitConfig: func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return saveNetworkRecord(d.Directory, networkRecord{Version: 1, PacketPort: record.PacketPort, UplinkGUID: selected.GUID})
		},
		rollbackConfig: func() error { return nil },
		rollbackHost: networkRollback(ctx, func(recoveryCtx context.Context) error {
			restoreErr := a.preparePacketNetwork(recoveryCtx, c, d, previous)
			if linkTouched {
				_ = q.Close()
				restoreErr = errors.Join(restoreErr, qmp.RestoreLink(recoveryCtx, d.Directory, reims.PacketBridgeID))
			}
			return restoreErr
		}),
	})
	if err != nil {
		if restored {
			return errors.Join(err, saveNetworkRecord(d.Directory, previous))
		}
		return err
	}
	a.emitLog(d.Name, networkmsg.Text(a.locale(), "log.uplink_switched"))
	return nil
}

// 单台网络事务只准备用户态转发；失败时恢复配置及原来的转发通道。
func (a *App) applyPacketNetwork(ctx context.Context, c networkControlClient, d reims.VMDetail, mode string, selected packetbridge.Adapter, previous networkRecord) error {
	oldPort := reims.PacketBridgePort(d.ExtraArgs)
	oldPacket := oldPort > 0
	record := networkRecord{Version: 1, UplinkGUID: previous.UplinkGUID, Pending: true, PreviousNetwork: d.Network, PreviousExtra: d.ExtraArgs, PreviousUplinkGUID: previous.UplinkGUID}
	if mode == "bridge" {
		if err := a.ensureNpcap(ctx, c, d.Directory); err != nil {
			return err
		}
		record.UplinkGUID = selected.GUID
		if oldPacket && adapterGUIDKey(previous.UplinkGUID) == adapterGUIDKey(selected.GUID) {
			record.PacketPort = oldPort
		}
		if record.PacketPort == 0 {
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				return err
			}
			record.PacketPort = listener.Addr().(*net.TCPAddr).Port
			listener.Close()
		}
	}
	if err := saveNetworkRecord(d.Directory, record); err != nil {
		return err
	}
	restoreRecord := func() error {
		if previous.Version == 0 {
			err := os.Remove(filepath.Join(d.Directory, networkRecordFile))
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		return saveNetworkRecord(d.Directory, previous)
	}
	rollbackConfig := networkRollback(ctx, func(recoveryCtx context.Context) error {
		return c.Set(recoveryCtx, reims.SetOpts{Name: d.Name, Network: &d.Network, ExtraArgs: &d.ExtraArgs}, io.Discard, io.Discard)
	})
	command, err := c.CommandText(ctx, d.Name)
	if err == nil && mode == "bridge" && d.NetworkMode == "off" {
		on := true
		err = c.Set(ctx, reims.SetOpts{Name: d.Name, Network: &on}, io.Discard, io.Discard)
		if err == nil {
			command, err = c.CommandText(ctx, d.Name)
		}
		if restoreErr := rollbackConfig(); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
	}
	if err != nil {
		return errors.Join(err, restoreRecord())
	}
	var extra string
	if mode == "bridge" {
		extra, err = reims.BuildPacketBridgeExtra(d.ExtraArgs, command, record.PacketPort)
	} else {
		extra, err = reims.BuildNetworkExtra(d.ExtraArgs, mode)
	}
	if err != nil {
		return errors.Join(err, restoreRecord())
	}
	mac := ""
	if mode == "bridge" || oldPacket {
		mac, err = reims.MainNetworkMAC(command)
		if err != nil {
			return errors.Join(err, restoreRecord())
		}
	}
	network := mode == "nat"
	rollbackHost := networkRollback(ctx, func(recoveryCtx context.Context) error {
		a.stopPacketBridge(d.Name)
		if !oldPacket {
			return nil
		}
		adapters, err := packetbridge.ListAdapters(recoveryCtx)
		if err != nil {
			return err
		}
		adapter, err := selectPacketUplink(adapters, previous.UplinkGUID)
		if err != nil {
			return err
		}
		_, err = a.ensurePacketBridge(d, adapter, mac, oldPort)
		return err
	})
	restored, err := runNetworkTransaction(networkTransaction{
		prepareHost: func() error {
			a.stopPacketBridge(d.Name)
			if mode != "bridge" {
				return nil
			}
			_, err := a.ensurePacketBridge(d, selected, mac, record.PacketPort)
			return err
		},
		commitConfig: func() error {
			if err := c.Set(ctx, reims.SetOpts{Name: d.Name, Network: &network, ExtraArgs: &extra}, io.Discard, io.Discard); err != nil {
				return networkmsg.Error("config_save", err)
			}
			generated, err := c.CommandText(ctx, d.Name)
			if err != nil {
				return err
			}
			if err := reims.VerifyNetworkCommand(generated, mode); err != nil {
				return err
			}
			record.Pending = false
			record.PreviousExtra = ""
			record.PreviousNetwork = false
			record.PreviousUplinkGUID = ""
			return saveNetworkRecord(d.Directory, record)
		},
		rollbackConfig: rollbackConfig,
		rollbackHost:   rollbackHost,
	})
	if err != nil {
		if restored {
			return errors.Join(err, restoreRecord())
		}
		return err
	}
	if mode != "bridge" {
		a.mu.Lock()
		srv := a.guestTools
		a.mu.Unlock()
		if srv != nil {
			srv.StopManagementNetwork(d.Name)
		}
	}
	a.emitLog(d.Name, networkmsg.Text(a.locale(), "log.mode_applied", "mode", networkmsg.Text(a.locale(), "mode."+strings.ToLower(mode))))
	return nil
}
