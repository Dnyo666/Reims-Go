//go:build windows

package packetbridge

import (
	"errors"
	"runtime"
	"strings"
	"unsafe"

	"github.com/Nwflower/reims-go/internal/networkmsg"
	"golang.org/x/sys/windows"
)

const startMutexName = `Local\ReimsGo-Npcap-VMStart-v1`

// AcquireVMStart 将驱动安装与虚拟机启动互斥；返回的释放函数须在同一 goroutine 调用。
// 使用系统对象而非进程内标志，CLI 与其他数据目录也不能绕过。
func AcquireVMStart() (func(), error) {
	return acquireVMStart(startMutexName)
}

func acquireVMStart(mutexName string) (func(), error) {
	if err := checkInstallerProcesses(); err != nil {
		return nil, err
	}
	runtime.LockOSThread()
	name, _ := windows.UTF16PtrFromString(mutexName)
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		runtime.UnlockOSThread()
		return nil, networkmsg.Error("npcap_install_check", err)
	}
	state, err := windows.WaitForSingleObject(h, 0)
	if err != nil || (state != windows.WAIT_OBJECT_0 && state != windows.WAIT_ABANDONED) {
		windows.CloseHandle(h)
		runtime.UnlockOSThread()
		return nil, networkmsg.Error("network_busy", err)
	}
	release := func() {
		windows.ReleaseMutex(h)
		windows.CloseHandle(h)
		runtime.UnlockOSThread()
	}
	// 前一管理器退出会使互斥量被遗弃，但提权安装器可能仍在运行。
	if err := checkInstallerProcesses(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func checkInstallerProcesses() error {
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return networkmsg.Error("npcap_install_check", err)
	}
	defer windows.CloseHandle(h)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	err = windows.Process32First(h, &entry)
	for err == nil {
		name := strings.ToLower(windows.UTF16ToString(entry.ExeFile[:]))
		if (strings.HasPrefix(name, "npcap-") && strings.HasSuffix(name, ".exe")) || name == "npfinstall.exe" {
			return networkmsg.Error("npcap_install_pending", nil)
		}
		err = windows.Process32Next(h, &entry)
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return networkmsg.Error("npcap_install_check", err)
	}
	return nil
}
