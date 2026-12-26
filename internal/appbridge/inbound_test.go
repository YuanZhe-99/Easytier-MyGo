package appbridge

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"testing/synctest"

	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

// bindProvider gates provider transitions to force overlapping accepts.
type bindProvider struct {
	*fakeProvider
	fail, unbind chan struct{}
}

// TestParallelAcceptSplices checks that the first active stream cannot block the next one.
func TestParallelAcceptSplices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newFakeProvider()
		h := New(p, localipc.Permissions{}, t.Logf)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		req := bridge.ListenRequest{AppID: "test", Service: "echo", Port: 8100, Proto: "tcp"}
		var clients []net.Conn
		done := make(chan error, 2)
		for _, id := range []string{"one", "two"} {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			clients = append(clients, b)
			go func() { done <- h.HandleListenAccept(ctx, bridge.Caller{}, id, req, a) }()
			synctest.Wait()
		}
		handler := p.inbound[req.Port]
		for _, client := range clients {
			a, b := net.Pipe()
			defer b.Close()
			handler(a, netip.MustParseAddrPort("192.0.2.1:9000"))
			if _, err := bufio.NewReader(client).ReadString('\n'); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if len(done) != 0 || p.inbound[req.Port] != nil {
			t.Fatal("stream ended early or fallback still shadowed")
		}
		cancel()
		for range 2 {
			<-done
		}
	})
}

// BindInboundTCP blocks the selected transition before changing the installed handler.
func (p *bindProvider) BindInboundTCP(port uint16, fn func(net.Conn, netip.AddrPort)) error {
	if fn != nil && p.fail != nil {
		<-p.fail
		return errors.ErrUnsupported
	}
	if fn == nil && p.unbind != nil {
		<-p.unbind
	}
	return p.fakeProvider.BindInboundTCP(port, fn)
}

// TestAcceptConcurrentRetirement races real delivery with cancellation and disconnect.
// Every round must release its stream and permit another bind on the same port.
func TestAcceptConcurrentRetirement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newFakeProvider()
		h := New(p, localipc.Permissions{}, t.Logf)
		req := bridge.ListenRequest{AppID: "test", Port: 8100, Service: "echo", Proto: "tcp"}
		for range 100 {
			ctx, cancel := context.WithCancel(t.Context())
			a, b := net.Pipe()
			c, d := net.Pipe()
			done := make(chan error, 1)
			go func() { done <- h.HandleListenAccept(ctx, bridge.Caller{}, "listener", req, a) }()
			synctest.Wait()
			accept := p.inbound[req.Port]
			if accept == nil {
				t.Fatal("missing binding")
			}
			start := make(chan struct{})
			go func() { <-start; accept(c, netip.MustParseAddrPort("192.0.2.1:9000")) }()
			go func() { <-start; cancel() }()
			go func() { <-start; h.OnDisconnect("listener") }()
			close(start)
			synctest.Wait()
			if len(done) != 1 || p.inbound[req.Port] != nil {
				t.Fatal("stalled waiter or binding")
			}
			if err := <-done; !errors.Is(err, context.Canceled) && !errors.Is(err, net.ErrClosed) {
				t.Fatal(err)
			}
			if _, err := d.Read(make([]byte, 1)); err == nil {
				t.Fatal("orphaned stream")
			}
			_ = d.Close()
			_ = a.Close()
			_ = b.Close()
		}
	})
}

// TestAcceptGenerations covers shared bind failure, stale callbacks and blocked ack cancellation.
func TestAcceptGenerations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &bindProvider{fakeProvider: newFakeProvider(), fail: make(chan struct{})}
		h := New(p, localipc.Permissions{}, t.Logf)
		req := bridge.ListenRequest{AppID: "test", Port: 8100, Service: "echo", Proto: "tcp"}
		done := make(chan error, 4)
		start := func(id string) context.CancelFunc {
			ctx, cancel := context.WithCancel(t.Context())
			a, b := net.Pipe()
			t.Cleanup(func() { a.Close(); b.Close() })
			go func() { done <- h.HandleListenAccept(ctx, bridge.Caller{}, id, req, a) }()
			synctest.Wait()
			return cancel
		}
		defer start("first")()
		defer start("second")()
		close(p.fail)
		for range 2 {
			if !errors.Is(<-done, errors.ErrUnsupported) {
				t.Fatal("missing bind error")
			}
		}
		synctest.Wait()
		p.fail = nil
		p.unbind = make(chan struct{})
		cancel := start("old")
		old := p.inbound[req.Port]
		cancel()
		synctest.Wait()
		cancelNext := start("next")
		close(p.unbind)
		synctest.Wait()
		<-done
		remote := netip.MustParseAddrPort("192.0.2.1:9000")
		a, b := net.Pipe()
		defer b.Close()
		old(a, remote)
		if _, err := b.Read(make([]byte, 1)); err == nil {
			t.Fatal("stale delivery")
		}
		current := p.inbound[req.Port]
		if current == nil {
			t.Fatal("new binding lost")
		}
		c, d := net.Pipe()
		defer d.Close()
		current(c, remote)
		synctest.Wait()
		if p.inbound[req.Port] != nil {
			t.Fatal("idle binding shadows fallback")
		}
		cancelNext()
		if !errors.Is(<-done, context.Canceled) {
			t.Fatal("blocked ack ignored cancellation")
		}
		if _, err := d.Read(make([]byte, 1)); err == nil {
			t.Fatal("unclosed stream")
		}
	})
}
