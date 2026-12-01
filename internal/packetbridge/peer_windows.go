//go:build windows

package packetbridge

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/Nwflower/reims-go/internal/networkmsg"
	"golang.org/x/sys/windows"
)

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

const (
	tcpTableOwnerPIDAll = 5
	tcpStateEstablished = 5
	tcpOwnerRowSize     = 24
)

// tcpPeerPID 按客户端方向的完整四元组查询所属进程，不能使用监听端的 PID。
func tcpPeerPID(conn net.Conn) (uint32, error) {
	local, lok := conn.LocalAddr().(*net.TCPAddr)
	remote, rok := conn.RemoteAddr().(*net.TCPAddr)
	if !lok || !rok || !local.IP.IsLoopback() || !remote.IP.IsLoopback() {
		return 0, networkmsg.Error("packet_peer", nil)
	}
	var size uint32 = 16 << 10
	for attempt := 0; attempt < 4; attempt++ {
		if size < 4 || size > 16<<20 {
			break
		}
		buf := make([]byte, size)
		code, _, _ := getExtendedTCPTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, tcpTableOwnerPIDAll, 0)
		if code == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if code != 0 {
			return 0, syscall.Errno(code)
		}
		count := int(binary.LittleEndian.Uint32(buf[:4]))
		if count > (len(buf)-4)/tcpOwnerRowSize {
			break
		}
		for i := 0; i < count; i++ {
			row := buf[4+i*tcpOwnerRowSize : 4+(i+1)*tcpOwnerRowSize]
			if binary.LittleEndian.Uint32(row[:4]) == tcpStateEstablished &&
				net.IP(row[4:8]).Equal(remote.IP) && int(binary.BigEndian.Uint16(row[8:10])) == remote.Port &&
				net.IP(row[12:16]).Equal(local.IP) && int(binary.BigEndian.Uint16(row[16:18])) == local.Port {
				return binary.LittleEndian.Uint32(row[20:24]), nil
			}
		}
		break
	}
	return 0, networkmsg.Error("packet_peer", nil)
}

func authorizePeer(ctx context.Context, conn net.Conn, cfg Config) error {
	pid, err := tcpPeerPID(conn)
	if err != nil || pid == 0 {
		return networkmsg.Error("packet_peer", err)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var path [32768]uint16
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(h, 0, &path[0], &size); err != nil {
		return err
	}
	actual, err := os.Stat(windows.UTF16ToString(path[:size]))
	if err != nil {
		return err
	}
	expected, err := os.Stat(cfg.QEMUPath)
	if err != nil || !os.SameFile(actual, expected) {
		return networkmsg.Error("packet_peer", err)
	}
	// QEMU 可在 reims-ctl 写回运行状态前连接；只允许该 VM 的 pidfile 短暂迟到。
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		state, err := windows.WaitForSingleObject(h, 0)
		if err != nil || state != uint32(windows.WAIT_TIMEOUT) {
			return networkmsg.Error("packet_peer", err)
		}
		data, err := os.ReadFile(filepath.Join(cfg.VMDir, "qemu.pid"))
		if err == nil {
			registered, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 32)
			if err == nil && registered == uint64(pid) {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
