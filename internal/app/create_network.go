package app

import (
	"context"
	"time"

	"github.com/Nwflower/reims-go/internal/driver/reims"
	"github.com/Nwflower/reims-go/internal/packetbridge"
)

// 在分配磁盘前准备依赖，真正应用时仍重新检查出口。
func (a *App) prepareCreateNetwork(ctx context.Context, c networkControlClient, opts reims.CreateOpts) error {
	if opts.NetworkMode != "bridge" {
		return nil
	}
	a.networkMu.Lock()
	defer a.networkMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	adapters, err := packetbridge.ListAdapters(ctx)
	if err != nil {
		return err
	}
	selected, err := selectPacketUplink(adapters, opts.UplinkGUID)
	if err != nil {
		return err
	}
	if err := a.ensureNpcap(ctx, c); err != nil {
		return err
	}
	if err := packetbridge.CheckAdapter(selected.GUID, selected.Index); err != nil {
		return err
	}
	return ctx.Err()
}
