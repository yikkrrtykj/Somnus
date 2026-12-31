package syslog

import (
	"context"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func bufferOf(t *testing.T, c net.PacketConn) int {
	t.Helper()
	raw, err := c.(*net.UDPConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := raw.Control(func(fd uintptr) { n, err = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF) }); err != nil {
		t.Fatal(err)
	}
	return n
}

// The kernel holds as much as it lets a program ask for (it books twice what
// was asked, for its own use of it).
func TestReceiverAsksForALargerBuffer(t *testing.T) {
	raw, err := os.ReadFile("/proc/sys/net/core/rmem_max")
	if err != nil {
		t.Skip(err)
	}
	most, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	r := &Receiver{Resolve: func(netip.Addr) (string, bool) { return "", false }}
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	defer r.Run(ctx) // closes it
	if got := bufferOf(t, r.conn); got < 2*min(most, receiveBuffer) {
		t.Errorf("%d bytes, the most is %d", got, most)
	}
}
