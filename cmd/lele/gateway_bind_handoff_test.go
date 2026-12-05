package main

import (
	"net"
	"strings"
	"testing"
	"time"
)

func occupyPort(t *testing.T) (net.Listener, int) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupying a port: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln, ln.Addr().(*net.TCPAddr).Port
}

func TestListenGatewayRefusesASecondInstanceImmediately(t *testing.T) {
	_, port := occupyPort(t)

	started := time.Now()
	ln, err := listenGateway("127.0.0.1", port, false)
	elapsed := time.Since(started)

	if err == nil {
		if ln != nil {
			_ = ln.Close()
		}
		t.Fatal("a plain start must not bind a port that a running instance already holds")
	}
	if elapsed > time.Second {
		t.Errorf("a plain start waited %v before failing, want an immediate refusal", elapsed)
	}
	if !strings.Contains(err.Error(), "in use") {
		t.Errorf("error = %v, want an address-in-use error", err)
	}
}

func TestListenGatewayWaitsForTheRestartHandoff(t *testing.T) {
	shrinkHandoff(t, 10*time.Second, 10*time.Millisecond)
	holder, port := occupyPort(t)

	released := make(chan struct{})
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = holder.Close()
		close(released)
	}()

	started := time.Now()
	ln, err := listenGateway("127.0.0.1", port, true)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("the replacement process could not take over the port: %v; the gateway would be left with nothing listening", err)
	}
	defer ln.Close()

	<-released
	if elapsed < 200*time.Millisecond {
		t.Errorf("bound after %v, before the previous instance released the port", elapsed)
	}
	if bound := ln.Addr().(*net.TCPAddr).Port; bound != port {
		t.Errorf("bound port %d, want the requested %d", bound, port)
	}
}

func TestListenGatewayGivesUpWhenThePortIsNeverReleased(t *testing.T) {
	shrinkHandoff(t, 200*time.Millisecond, 10*time.Millisecond)
	_, port := occupyPort(t)

	started := time.Now()
	ln, err := listenGateway("127.0.0.1", port, true)
	elapsed := time.Since(started)

	if err == nil {
		_ = ln.Close()
		t.Fatal("expected the restart child to give up when the port stays busy")
	}
	if !strings.Contains(err.Error(), "still in use") {
		t.Errorf("error = %v, want it to report the port as still in use", err)
	}
	if elapsed > 5*time.Second {
		t.Errorf("gave up after %v, want roughly the handoff window (200ms)", elapsed)
	}
}

func TestListenGatewayBindsAFreePortImmediately(t *testing.T) {
	for _, restartChild := range []bool{false, true} {
		ln, err := listenGateway("127.0.0.1", 0, restartChild)
		if err != nil {
			t.Fatalf("restartChild=%v: listenGateway on a free port: %v", restartChild, err)
		}
		_ = ln.Close()
	}
}
func TestListenGatewayDoesNotRetryOtherBindErrors(t *testing.T) {
	tests := []struct {
		name string
		host string
		port int
		want string
	}{
		{name: "port out of range", host: "127.0.0.1", port: 65536 + 1, want: "invalid port"},
		{name: "host this machine does not own", host: "203.0.113.1", port: 0, want: "cannot assign requested address"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			shrinkHandoff(t, 5*time.Second, 10*time.Millisecond)

			started := time.Now()
			ln, err := listenGateway(tc.host, tc.port, true)
			elapsed := time.Since(started)

			if err == nil {
				_ = ln.Close()
				t.Skipf("this host can bind %s:%d, so it cannot stand in for a bind failure", tc.host, tc.port)
			}
			if strings.Contains(err.Error(), "still in use") {
				t.Fatalf("listenGateway waited out the restart handoff for a bind error that is not EADDRINUSE: %v; only a port that is genuinely in use justifies the wait", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to carry the bind failure (%q)", err, tc.want)
			}
			if elapsed > time.Second {
				t.Errorf("returned after %v, want an immediate failure: a restart child must not wait for a bind error it cannot recover from", elapsed)
			}
		})
	}
}
