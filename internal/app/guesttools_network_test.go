package app

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/internal/config"
	"github.com/Nwflower/reims-go/internal/guesttools"
)

func installDummyRuntime(t *testing.T, root string) {
	t.Helper()
	rtDir := folderTestDir(t, root, "runtimes", "test-rt")
	binDir := folderTestDir(t, rtDir, "bin")
	if err := os.WriteFile(filepath.Join(rtDir, "manifest.json"), []byte(`{"id":"test-rt","version":"test-rt","channel":"stable"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bin := range []string{"reims-ctl.exe", "qemu-system-x86_64.exe", "qemu-img.exe", "reims-util.exe"} {
		if err := os.WriteFile(filepath.Join(binDir, bin), []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGuestToolsManagementPreservesSharedConfig(t *testing.T) {
	root := t.TempDir()
	installDummyRuntime(t, root)
	vm := folderTestVM(t, root)
	srv := guesttools.NewTransportServer(nil)
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	a := &App{cfg: &config.Config{DataRoot: root, ActiveRuntime: "test-rt"}}
	cfg, err := guesttools.LoadOrCreateVMConfig(vm.Directory, vm.Name, a.vmSharedDir(vm.Name), 19847)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SharedFolders = []guesttools.SharedFolderConfig{{ID: "work", Name: "Work"}}
	if err := guesttools.SaveVMConfig(vm.Directory, cfg); err != nil {
		t.Fatal(err)
	}
	bridge, err := a.loadAndRegisterGuestTools(srv, 19847, vm.Directory, vm.Name, 0, "bridge")
	if err != nil || bridge.ManagementOutSock == "" || bridge.ManagementInSock == "" {
		t.Fatalf("AF_UNIX 管理通道未建立: %v (cfg=%+v)", err, bridge)
	}
	saved, ok := guesttools.ReadVMConfig(vm.Directory)
	if !ok || len(saved.SharedFolders) != 1 || saved.SharedFolders[0].ID != "work" || saved.Token != cfg.Token || saved.ManagementOutSock != bridge.ManagementOutSock {
		t.Fatal("写入管理通道破坏了已有共享配置")
	}
	if _, err := a.loadAndRegisterGuestTools(srv, 19847, vm.Directory, vm.Name, 0, "nat"); err != nil {
		t.Fatal(err)
	}
	for _, sock := range []string{bridge.ManagementOutSock, bridge.ManagementInSock} {
		conn, err := net.DialTimeout("unix", sock, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			t.Fatal("NAT 模式仍保留管理监听")
		}
	}
}
