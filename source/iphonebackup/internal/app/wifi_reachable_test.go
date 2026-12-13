package app

import (
	"net"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// reachableTCP：活监听可达；未监听的端口不可达且给出原因。
func TestReachableTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if ok, reason := reachableTCP(ln.Addr().String(), 2*time.Second); !ok {
		t.Errorf("活监听应可达，得 reason=%q", reason)
	}

	// 保留绑定但不监听，避免释放端口后被复用。
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, syscall.IPPROTO_TCP)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	bound, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(bound.(*syscall.SockaddrInet4).Port))
	ok, reason := reachableTCP(addr, time.Second)
	if ok {
		t.Error("未监听端口不应可达")
	}
	if strings.TrimSpace(reason) == "" {
		t.Error("不可达应附带原因说明")
	}
	if !strings.Contains(reason, "Connection refused") {
		t.Errorf("探测失败应返回英文诊断，得到 %q", reason)
	}
}

// wifiReachable 探测设备的 lockdown-over-Wi-Fi 端口（62078）。
// 用 127.0.0.1（本机 62078 无监听 → 连接被拒，确定性）验证不可达分支。
func TestWifiReachableUnreachableIP(t *testing.T) {
	if ok, reason := wifiReachable("127.0.0.1"); ok || reason == "" {
		t.Errorf("本机 62078 无监听应不可达且有原因，得 ok=%v reason=%q", ok, reason)
	}
}
