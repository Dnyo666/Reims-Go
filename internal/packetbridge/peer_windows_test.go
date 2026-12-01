//go:build windows

package packetbridge

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestPeerHelperProcess(t *testing.T) {
	addr := os.Getenv("REIMS_TEST_PEER_ADDR")
	if addr == "" {
		return
	}
	conn, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		os.Exit(2)
	}
	fmt.Println("connected")
	_, _ = io.Copy(io.Discard, conn)
	conn.Close()
	os.Exit(0)
}

func TestGuestConnectionRejectsOtherVMWithoutBlockingAccept(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "qemu.pid"), []byte(fmt.Sprint(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &Bridge{cfg: Config{VMDir: dir, QEMUPath: exe}, listener: l, ctx: ctx, cancel: cancel}
	b.wg.Add(1)
	go b.accept()
	t.Cleanup(func() {
		cancel()
		l.Close()
		b.wg.Wait()
	})

	// 另一进程即便使用同一可执行文件，也不属于当前 VM，且不发送任何帧。
	helper := exec.Command(exe, "-test.run=^TestPeerHelperProcess$")
	helper.Env = append(os.Environ(), "REIMS_TEST_PEER_ADDR="+l.Addr().String())
	ready, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = helper.Process.Kill(); _ = helper.Wait() })
	line := make([]byte, len("connected\n"))
	if _, err := io.ReadFull(ready, line); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if err := b.WaitConnected(short); err == nil {
		t.Fatal("无关进程被发布为通道已就绪")
	}
	conn, err := net.DialTimeout("tcp4", l.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	connected, done := context.WithTimeout(ctx, 2*time.Second)
	defer done()
	if err := b.WaitConnected(connected); err != nil {
		t.Fatalf("合法连接被先到的无关进程阻塞: %v", err)
	}
}

func TestPeerRejectsWrongExecutable(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := net.DialTimeout("tcp4", l.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	pid, err := tcpPeerPID(conn)
	if err != nil || pid != uint32(os.Getpid()) {
		t.Fatalf("连接所属 PID = %d, %v", pid, err)
	}
	dir := t.TempDir()
	other := filepath.Join(dir, "other.exe")
	if err := os.WriteFile(other, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := authorizePeer(context.Background(), conn, Config{VMDir: dir, QEMUPath: other}); err == nil {
		t.Fatal("接受了不同可执行文件的连接")
	}
}
