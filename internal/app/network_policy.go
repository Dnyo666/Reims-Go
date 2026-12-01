package app

import (
	"context"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Nwflower/reims-go/internal/macos/reims"
	"github.com/Nwflower/reims-go/internal/networkmsg"
	"github.com/Nwflower/reims-go/internal/packetbridge"
)

type networkControlClient interface {
	List(context.Context) ([]reims.VMListItem, error)
	Show(context.Context, string) (reims.VMDetail, error)
	CommandText(context.Context, string) (string, error)
	Set(context.Context, reims.SetOpts, io.Writer, io.Writer) error
}

type VMNetworkPlan struct {
	NpcapInstalled bool     `json:"npcap_installed"`
	RunningVMs     []string `json:"running_vms"`
}

func adapterGUIDKey(guid string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(guid), "{}"))
}

func networkVMRunning(item reims.VMListItem, detail reims.VMDetail, transition string) bool {
	active := func(state string) bool {
		return slices.Contains([]string{"running", "starting", "stopping", "paused", "suspended", "suspending", "resuming"}, state)
	}
	return transition != "" || active(item.State) || active(detail.State) || (item.PID != nil && *item.PID > 0) || (detail.Directory != "" && reims.HasSuspendState(detail.Directory))
}

// 安装驱动前核对所有虚拟机；切换单台网络无需中断其他虚拟机。
func (a *App) networkRunningVMs(ctx context.Context, c networkControlClient) ([]string, error) {
	list, err := c.List(ctx)
	if err != nil {
		return nil, networkmsg.Error("vm_list_check", err)
	}
	a.mu.Lock()
	transitions := make(map[string]string, len(a.transitions))
	for name, value := range a.transitions {
		transitions[name] = value
	}
	a.mu.Unlock()
	running := make([]string, 0)
	for _, item := range list {
		detail, err := c.Show(ctx, item.Name)
		if err != nil {
			return nil, networkmsg.Error("vm_network_check", err, "name", item.Name)
		}
		if networkVMRunning(item, detail, transitions[vmKey(item.Name)]) {
			running = append(running, item.Name)
		}
	}
	sort.Strings(running)
	return running, nil
}

func (a *App) GetVMNetworkPlan(name, mode, uplink string) (result VMNetworkPlan, err error) {
	defer a.localizeNetworkError(&err)
	if mode != "bridge" && mode != "nat" && mode != "off" {
		return result, networkmsg.Error("mode_invalid", nil)
	}
	if name == "" {
		return result, networkmsg.Error("vm_name_missing", nil)
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 30*time.Second)
	defer cancel()
	if mode == "bridge" {
		adapters, err := packetbridge.ListAdapters(ctx)
		if err != nil {
			return result, err
		}
		if _, err := selectPacketUplink(adapters, uplink); err != nil {
			return result, err
		}
	}
	c, err := a.client()
	if err != nil {
		return result, err
	}
	result.NpcapInstalled = packetbridge.Available() == nil
	result.RunningVMs = []string{}
	if !result.NpcapInstalled {
		result.RunningVMs, err = a.networkRunningVMs(ctx, c)
	}
	return result, err
}
