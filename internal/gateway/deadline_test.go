package gateway

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

func TestBlockedTCPWriteEndsAndClosesConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	l := &deadlineListener{Listener: ln, timeout: 50 * time.Millisecond}
	t.Cleanup(func() { _ = l.Close() })
	// The client never reads, so the buffers of both sockets fill.
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	conn, err := l.Accept()
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}

	ended := make(chan error, 1)
	go func() {
		chunk := make([]byte, 64<<10)
		for {
			if _, err := conn.Write(chunk); err != nil {
				ended <- err
				return
			}
		}
	}()

	select {
	case err := <-ended:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("Write error = %v, want a deadline error", err)
		}
	case <-time.After(dnsWait):
		t.Fatalf("Write did not end within %s", dnsWait)
	}
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Read after the failed write = %v, want a closed connection", err)
	}
}

func TestListenersLimitTCPWrites(t *testing.T) {
	l := startListeners(t, testConfig(t), &fakeSource{})
	d, ok := l.tcp.(*deadlineListener)
	if !ok || d.timeout != 2*time.Second {
		t.Errorf("TCP listener = %T, want a deadlineListener with 2 seconds", l.tcp)
	}
}
