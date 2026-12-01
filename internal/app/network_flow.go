package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Nwflower/reims-go/internal/macos/reims"
	"github.com/Nwflower/reims-go/internal/macos/startprep"
	"github.com/Nwflower/reims-go/internal/networkmsg"
	"github.com/Nwflower/reims-go/internal/packetbridge"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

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
