package httpapi

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// 只有写超时（客户端没在截止时间前读走）才算慢客户端；客户端已经断开时的写失败不算。
func TestSlowWriteOnlyCountsDeadline(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 2)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()
	dial := func() (client, server net.Conn) {
		t.Helper()
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		select {
		case s := <-accepted:
			return c, s
		case <-time.After(5 * time.Second):
			t.Fatal("accept timed out")
		}
		return nil, nil
	}
	chunk := make([]byte, 1<<16)
	writeUntilErr := func(c net.Conn) error {
		t.Helper()
		for i := 0; i < 4096; i++ {
			if _, err := c.Write(chunk); err != nil {
				return err
			}
		}
		t.Fatal("writes never failed")
		return nil
	}

	// A client that stays connected but does not read: the write deadline passes.
	slowC, slowS := dial()
	defer slowC.Close()
	defer slowS.Close()
	_ = slowS.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	if err := writeUntilErr(slowS); !slowWrite(err) {
		t.Fatalf("a write deadline is a slow client: %v", err)
	}

	// A client that went away: the write fails with a broken pipe or reset.
	goneC, goneS := dial()
	defer goneS.Close()
	if tc, ok := goneC.(*net.TCPConn); ok {
		_ = tc.SetLinger(0) // reset at once instead of a graceful close
	}
	_ = goneC.Close()
	time.Sleep(50 * time.Millisecond)
	_ = goneS.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := writeUntilErr(goneS); slowWrite(err) {
		t.Fatalf("a client that disconnected is not slow: %v", err)
	}

	for _, e := range []error{nil, errStreamRevoked, context.Canceled, errors.New("json: unsupported value")} {
		if slowWrite(e) {
			t.Fatalf("%v is not a slow client", e)
		}
	}
}
