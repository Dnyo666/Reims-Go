package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/internal/i18n"
	"github.com/Nwflower/reims-go/internal/macos/reims"
	"github.com/Nwflower/reims-go/internal/plugin"
	"github.com/Nwflower/reims-go/internal/plugin/builtin"
)

type reviewNetworkControl struct {
	extra  string
	writes int
	setErr error
}

func (*reviewNetworkControl) List(context.Context) ([]reims.VMListItem, error) { return nil, nil }
func (*reviewNetworkControl) Show(context.Context, string) (reims.VMDetail, error) {
	return reims.VMDetail{}, nil
}
func (*reviewNetworkControl) CommandText(context.Context, string) (string, error) {
	return "qemu -netdev user,id=net0 -device virtio-net-pci,netdev=net0,id=net0,mac=02:00:00:00:00:01", nil
}
func (c *reviewNetworkControl) Set(_ context.Context, opts reims.SetOpts, _, _ io.Writer) error {
	if c.setErr != nil {
		return c.setErr
	}
	if opts.ExtraArgs != nil {
		c.extra = *opts.ExtraArgs
		c.writes++
	}
	return nil
}

func TestLegacyBridgeArgsHaveRemovableOwner(t *testing.T) {
	dir := t.TempDir()
	detail := reims.VMDetail{Name: "fake-vm", Directory: dir, NetworkMode: "bridge", ExtraArgs: "-cpu host"}
	if err := reims.SaveNetworkRecord(dir, reims.NetworkRecord{Mode: "bridge", SocketPath: filepath.Join(dir, "bridge.sock")}); err != nil {
		t.Fatal(err)
	}
	control := &reviewNetworkControl{}
	a := &App{}
	if err := a.reconcileLegacyBridgeArgs(context.Background(), control, &detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(control.extra, "id=reimsbridge0") {
		t.Fatal("隔离客户端未收到桥接参数")
	}
	ledger, err := plugin.LoadArgLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Owners[builtin.IDNpcapBridge]) != 1 {
		t.Fatalf("桥接参数已写入，但 Npcap 账本条目数为 %d", len(ledger.Owners[builtin.IDNpcapBridge]))
	}
	if err := a.reconcileLegacyBridgeArgs(context.Background(), control, &detail); err != nil {
		t.Fatal(err)
	}
	if control.writes != 1 {
		t.Fatalf("重复准备写入了 %d 次参数", control.writes)
	}
	if strings.Count(detail.ExtraArgs, "id=reimsbridge0,") != 1 {
		t.Fatal("重复准备产生重复桥接设备")
	}
	clean := plugin.ReconcileStartIntents(detail.ExtraArgs, ledger, map[string]bool{}, nil)
	if clean.ExtraArgs != "-cpu host" {
		t.Fatalf("停用后残留桥接参数：%s", clean.ExtraArgs)
	}
}

func TestLegacyBridgeArgsStopOnInvalidRecordOrWriteFailure(t *testing.T) {
	for _, mode := range []string{"corrupt", "pending", "set failure"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			detail := reims.VMDetail{Name: "fake-vm", Directory: dir, NetworkMode: "bridge", ExtraArgs: "-cpu host"}
			record := reims.NetworkRecord{Mode: "bridge", SocketPath: filepath.Join(dir, "bridge.sock")}
			code := "E_NETWORK_CONFIG_SAVE"
			control := &reviewNetworkControl{setErr: errors.New("模拟配置写入失败")}
			if mode == "corrupt" {
				record.Version = 99
				code = "E_NETWORK_RECORD_INVALID"
			}
			if mode == "pending" {
				record.Pending = true
				code = "E_NETWORK_PACKET_PENDING"
			}
			if err := reims.SaveNetworkRecord(dir, record); err != nil {
				t.Fatal(err)
			}
			err := (&App{}).reconcileLegacyBridgeArgs(context.Background(), control, &detail)
			var coded *i18n.CodedError
			if !errors.As(err, &coded) || coded.Code != code {
				t.Fatalf("错误 = %v，预期 %s", err, code)
			}
			ledger, err := plugin.LoadArgLedger(dir)
			if err != nil {
				t.Fatal(err)
			}
			if detail.ExtraArgs != "-cpu host" || len(ledger.Owners) != 0 {
				t.Fatal("准备失败却更新了参数或归属")
			}
		})
	}
}

func TestLegacyBridgeArgsClearOwnerWhenLeavingBridge(t *testing.T) {
	dir := t.TempDir()
	detail := reims.VMDetail{Name: "fake-vm", Directory: dir, NetworkMode: "bridge", ExtraArgs: "-cpu host"}
	if err := reims.SaveNetworkRecord(dir, reims.NetworkRecord{Mode: "bridge", SocketPath: filepath.Join(dir, "bridge.sock")}); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	control := &reviewNetworkControl{}
	if err := a.reconcileLegacyBridgeArgs(context.Background(), control, &detail); err != nil {
		t.Fatal(err)
	}
	detail.NetworkMode = "nat"
	if err := a.reconcileLegacyBridgeArgs(context.Background(), control, &detail); err != nil {
		t.Fatal(err)
	}
	ledger, err := plugin.LoadArgLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	if detail.ExtraArgs != "-cpu host" || len(ledger.Owners[builtin.IDNpcapBridge]) != 0 {
		t.Fatal("离开桥接后仍残留参数或归属")
	}
}

func networkLockCount(a *App) int {
	count := 0
	a.vmNetworkLocks.Range(func(_, _ any) bool { count++; return true })
	return count
}

func TestVMNetworkLocksReclaimInactiveNames(t *testing.T) {
	a := &App{}
	for i := 0; i < 512; i++ {
		unlock := a.lockVMNetwork(fmt.Sprintf("fake-vm-%d", i))
		unlock()
	}
	if count := networkLockCount(a); count != 0 {
		t.Fatalf("512 个模拟名称操作结束后仍保留 %d 把锁", count)
	}
}

func TestVMNetworkLockKeepsWaitingCallersTogether(t *testing.T) {
	a := &App{}
	var active, overlaps atomic.Int32
	var workers sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 32; i++ {
		workers.Go(func() {
			<-start
			for round := 0; round < 100; round++ {
				unlock := a.lockVMNetwork([]string{" VM ", "vm", "Vm"}[round%3])
				if active.Add(1) != 1 {
					overlaps.Add(1)
				}
				runtime.Gosched()
				active.Add(-1)
				unlock()
			}
		})
	}
	close(start)
	workers.Wait()
	if overlaps.Load() != 0 {
		t.Fatalf("同一 VM 出现 %d 次重叠操作", overlaps.Load())
	}
	if count := networkLockCount(a); count != 0 {
		t.Fatalf("所有调用结束后仍保留 %d 把锁", count)
	}
}

func TestVMNetworkLockReferenceIncludesWaiters(t *testing.T) {
	a := &App{}
	first := a.lockVMNetwork("fake-vm")
	secondEntered, releaseSecond, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		unlock := a.lockVMNetwork("FAKE-VM")
		defer unlock()
		close(secondEntered)
		<-releaseSecond
	}()
	deadline := time.Now().Add(time.Second)
	for {
		a.vmNetworkLocksMu.Lock()
		entry, _ := a.vmNetworkLocks.Load("fake-vm")
		refs := entry.(*vmNetworkLock).refs
		a.vmNetworkLocksMu.Unlock()
		if refs == 2 {
			break
		}
		if time.Now().After(deadline) {
			first()
			close(releaseSecond)
			<-done
			t.Fatal("等待者没有被计入引用")
		}
		runtime.Gosched()
	}
	first()
	<-secondEntered
	if count := networkLockCount(a); count != 1 {
		t.Errorf("仍有持有者时锁条目数为 %d", count)
	}
	close(releaseSecond)
	<-done
	if count := networkLockCount(a); count != 0 {
		t.Fatalf("最后一个调用结束后条目数为 %d", count)
	}
}
