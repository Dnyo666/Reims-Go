package app

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/Nwflower/reims-go/internal/guesttools"
	"github.com/Nwflower/reims-go/internal/macos/reims"
	"github.com/Nwflower/reims-go/internal/networkmsg"
	"github.com/Nwflower/reims-go/internal/packetbridge"
)

// prepareManagedVMNetwork 由所属驱动在持有虚拟机操作锁时调用。
func (a *App) prepareManagedVMNetwork(ctx context.Context, name string, resume bool) error {
	c, err := a.client()
	if err != nil {
		return err
	}
	d, err := c.Show(ctx, name)
	if err != nil {
		return err
	}
	if resume {
		return a.restoreVMNetworkChannels(c, d)
	}
	return a.prepareVMNetwork(c, d)
}

func (a *App) ensureNpcap(ctx context.Context, c networkControlClient, heldDirs ...string) error {
	if packetbridge.Available() == nil {
		return nil
	}
	release, _, err := lockNetworkVMs(ctx, c, heldDirs...)
	if err != nil {
		return err
	}
	defer release()
	running, err := a.networkRunningVMs(ctx, c)
	if err != nil {
		return err
	}
	if len(running) > 0 {
		return networkmsg.Error("all_stop_first", nil, "names", strings.Join(running, ", "))
	}
	a.mu.Lock()
	root := a.cfg.DataRoot
	a.mu.Unlock()
	return packetbridge.EnsureInstalled(ctx, filepath.Join(root, "cache"), func(key string) { a.emitLog("network", networkmsg.Text(a.locale(), key)) })
}

// 恢复挂起虚拟机仅重开已保存的宿主通道，不修改封存的设备参数。
func (a *App) restoreVMNetworkChannels(c *reims.Client, d reims.VMDetail) (err error) {
	defer a.localizeNetworkError(&err)
	if d.NetworkMode != "bridge" {
		return nil
	}
	record, err := readNetworkRecord(d.Directory)
	if err != nil {
		return err
	}
	if err := a.preparePacketNetwork(a.baseCtx(), c, d, record); err != nil {
		return err
	}
	if cfg, ok := guesttools.ReadVMConfig(d.Directory); ok && cfg.ManagementOutPort > 0 && cfg.ManagementInPort > 0 && a.guestToolsEnabled() {
		srv, _, err := a.ensureGuestToolsBridge()
		if err != nil {
			return err
		}
		if _, err := srv.EnsureManagementNetwork(cfg); err != nil {
			return err
		}
		srv.RegisterVM(validatedDriveConfig(cfg))
	}
	return nil
}

// InstallNpcap 供网络设置及新建向导使用，与自动准备共享相同的关机检查。
func (a *App) InstallNpcap() (err error) {
	defer a.localizeNetworkError(&err)
	a.networkMu.Lock()
	defer a.networkMu.Unlock()
	c, err := a.client()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 20*time.Minute)
	defer cancel()
	return a.ensureNpcap(ctx, c)
}
