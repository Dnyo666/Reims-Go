//go:build windows

package packetbridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/internal/i18n"
)

func TestStartGuardExcludesOtherThreadsAndReleases(t *testing.T) {
	mutexName := fmt.Sprintf(`Local\ReimsGo-Npcap-Test-%d`, os.Getpid())
	release, err := acquireVMStart(mutexName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	result := make(chan error, 1)
	go func() {
		unlock, err := acquireVMStart(mutexName)
		if err == nil {
			unlock()
		}
		result <- err
	}()
	var coded *i18n.CodedError
	if err := <-result; !errors.As(err, &coded) || coded.Code != "E_NETWORK_NETWORK_BUSY" {
		t.Fatalf("持有启动保护时未拒绝竞争操作: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	helper := exec.CommandContext(ctx, exe, "-test.run=^TestStartGuardHelperProcess$")
	helper.Env = append(os.Environ(), "REIMS_TEST_START_GUARD="+mutexName)
	if output, err := helper.CombinedOutput(); err != nil {
		t.Fatalf("跨进程启动保护失败: %v %s", err, output)
	}
	release()
	release = nil
	unlock, err := acquireVMStart(mutexName)
	if err != nil {
		t.Fatalf("操作结束后未解除保护: %v", err)
	}
	unlock()
}

func TestStartGuardHelperProcess(t *testing.T) {
	name := os.Getenv("REIMS_TEST_START_GUARD")
	if name == "" {
		return
	}
	release, err := acquireVMStart(name)
	if err == nil {
		release()
		t.Fatal("其他进程绕过了启动互斥量")
	}
	var coded *i18n.CodedError
	if !errors.As(err, &coded) || coded.Code != "E_NETWORK_NETWORK_BUSY" {
		t.Fatalf("未收到预期的竞争操作错误: %v", err)
	}
}
