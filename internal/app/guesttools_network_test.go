package app

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/internal/config"
	"github.com/Nwflower/reims-go/internal/guesttools"
)

func TestGuestToolsManagementPreservesSharedConfig(t *testing.T) {
	root := t.TempDir()
	vm := folderTestVM(t, root)
	srv := guesttools.NewTransportServer(nil)
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	a := &App{cfg: &config.Config{DataRoot: root}}
	cfg, err := guesttools.LoadOrCreateVMConfig(vm.Directory, vm.Name, a.vmSharedDir(vm.Name), 19847)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SharedFolders = []guesttools.SharedFolderConfig{{ID: "work", Name: "Work"}}
	if err := guesttools.SaveVMConfig(vm.Directory, cfg); err != nil {
		t.Fatal(err)
	}
	bridge, err := a.loadAndRegisterGuestTools(srv, 19847, vm.Directory, vm.Name, 0, "bridge")
	if err != nil || bridge.ManagementOutPort <= 0 || bridge.ManagementInPort <= 0 {
		t.Fatalf("管理通道未建立: %v", err)
	}
	saved, ok := guesttools.ReadVMConfig(vm.Directory)
	if !ok || len(saved.SharedFolders) != 1 || saved.SharedFolders[0].ID != "work" || saved.Token != cfg.Token || saved.ManagementOutPort != bridge.ManagementOutPort {
		t.Fatal("写入管理端口破坏了已有共享配置")
	}
	if _, err := a.loadAndRegisterGuestTools(srv, 19847, vm.Directory, vm.Name, 0, "nat"); err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{bridge.ManagementOutPort, bridge.ManagementInPort} {
		conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond)
		if err == nil {
			conn.Close()
			t.Fatal("NAT 模式仍保留管理监听")
		}
	}
}
