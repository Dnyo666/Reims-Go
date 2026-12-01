package app

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Nwflower/reims-go/internal/driver/reims"
	"github.com/Nwflower/reims-go/internal/networkmsg"
	"github.com/Nwflower/reims-go/internal/packetbridge"
	"github.com/Nwflower/reims-go/internal/qmp"
)

func selectPacketUplink(adapters []packetbridge.Adapter, guid string) (packetbridge.Adapter, error) {
	for _, adapter := range adapters {
		if guid != "" && adapterGUIDKey(adapter.GUID) == adapterGUIDKey(guid) && adapter.Status == "Up" {
			return adapter, nil
		}
	}
	return packetbridge.Adapter{}, networkmsg.Error("physical_uplink_select", nil)
}

func (a *App) ensurePacketBridge(name string, adapter packetbridge.Adapter, mac string, port int) (*packetbridge.Bridge, error) {
	a.packetMu.Lock()
	defer a.packetMu.Unlock()
	if a.packetBridges == nil {
		a.packetBridges = map[string]*packetbridge.Bridge{}
	}
	if existing := a.packetBridges[name]; existing != nil {
		cfg := existing.Config()
		if adapterGUIDKey(cfg.AdapterGUID) == adapterGUIDKey(adapter.GUID) && cfg.GuestMAC == mac && cfg.Port == port {
			return existing, nil
		}
		existing.Close()
		delete(a.packetBridges, name)
	}
	bridge, err := packetbridge.Open(packetbridge.Config{AdapterGUID: adapter.GUID, AdapterIndex: adapter.Index, GuestMAC: mac, Port: port})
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
	_, err = a.ensurePacketBridge(d.Name, adapter, mac, record.PacketPort)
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
			bridge, err := a.ensurePacketBridge(d.Name, selected, mac, record.PacketPort)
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
		_, err = a.ensurePacketBridge(d.Name, adapter, mac, oldPort)
		return err
	})
	restored, err := runNetworkTransaction(networkTransaction{
		prepareHost: func() error {
			a.stopPacketBridge(d.Name)
			if mode != "bridge" {
				return nil
			}
			_, err := a.ensurePacketBridge(d.Name, selected, mac, record.PacketPort)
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
