package appbridge

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

// acceptPort has one provider worker. Each nonempty queue owns a fresh generation.
type acceptPort struct {
	waiters    []*acceptWaiter
	generation chan struct{}
}

// acceptWaiter represents one pending OpListenAccept connection waiting for an
// inbound virtual TCP stream on a registered port.
type acceptWaiter struct {
	connID  string
	ctx     context.Context
	deliver chan inboundDelivery
}

// inboundDelivery transfers exclusive stream ownership or a terminal error.
type inboundDelivery struct {
	remoteConn net.Conn
	remoteAddr netip.AddrPort
	err        error
}

// HandleListenAccept implements bridge.Handler, blocking until one inbound
// virtual stream arrives for req.Port, announcing it via bridge.WriteForwardAck,
// and splicing raw stream data until EOF or ctx cancellation.
func (h *Hub) HandleListenAccept(ctx context.Context, caller bridge.Caller, connID string, req bridge.ListenRequest, conn net.Conn) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	if req.Port == samehost.Port {
		return &bridge.APIError{Code: bridge.CodeForbidden, Message: fmt.Sprintf("port %d is reserved by EasyTier-MyGo", samehost.Port)}
	}
	if caller.TrustedAndroid && caller.AppID != "" && req.AppID != caller.AppID {
		return &bridge.APIError{Code: bridge.CodeForbidden, Message: "app_id must match authenticated Android package"}
	}
	if req.Proto != "" && req.Proto != "tcp" {
		return &bridge.APIError{Code: bridge.CodeUnsupported, Message: "listen.accept currently supports tcp streams"}
	}

	waiter := &acceptWaiter{
		connID:  connID,
		ctx:     ctx,
		deliver: make(chan inboundDelivery, 1),
	}

	h.mu.Lock()
	if err := ctx.Err(); err != nil {
		h.mu.Unlock()
		return err
	}
	p := h.ports[req.Port]
	if p == nil {
		p = &acceptPort{}
		h.ports[req.Port] = p
		go h.servePort(req.Port, p)
	}
	if len(p.waiters) >= maxWaitersPerPort {
		h.mu.Unlock()
		return &bridge.APIError{Code: bridge.CodeInvalid, Message: "too many pending accept waiters on port"}
	}
	if len(p.waiters) == 0 {
		p.generation = make(chan struct{})
	}
	p.waiters = append(p.waiters, waiter)
	h.mu.Unlock()

	var del inboundDelivery
	select {
	case <-ctx.Done():
		h.mu.Lock()
		if i := slices.Index(p.waiters, waiter); i >= 0 {
			p.finishLocked(i, inboundDelivery{err: ctx.Err()})
		}
		h.mu.Unlock()
		// Every removal completes the delivery under the same lock, including cancellation.
		del = <-waiter.deliver
	case del = <-waiter.deliver:
	}
	if del.err != nil {
		return del.err
	}
	defer del.remoteConn.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		_ = del.remoteConn.Close()
	})
	defer stop()
	hdr := bridge.ForwardHeader{
		Service:      req.Service,
		Proto:        "tcp",
		LocalPort:    req.Port,
		RemoteAddr:   del.remoteAddr.String(),
		RemoteNodeID: h.lookupPeerNodeID(del.remoteAddr.Addr()),
	}
	if err := bridge.WriteForwardAck(conn, hdr); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	spliceBidirectional(conn, del.remoteConn)
	return nil
}

// finishLocked completes a waiter exactly once and retires idle bindings so
// subsequent traffic can use the independent service proxy during a splice.
func (p *acceptPort) finishLocked(i int, d inboundDelivery) {
	w := p.waiters[i]
	p.waiters = slices.Delete(p.waiters, i, i+1)
	if len(p.waiters) == 0 {
		close(p.generation)
	}
	w.deliver <- d
}

// disconnectWaitersLocked terminates pending requests owned by the closed session.
func (h *Hub) disconnectWaitersLocked(id string) {
	for _, p := range h.ports {
		for i := len(p.waiters) - 1; i >= 0; i-- {
			if p.waiters[i].connID == id {
				p.finishLocked(i, inboundDelivery{err: net.ErrClosed})
			}
		}
	}
}

// servePort serializes bind and unbind outside the hub lock. A callback may
// run synchronously inside BindInboundTCP and never waits for its own splice.
func (h *Hub) servePort(port uint16, p *acceptPort) {
	for {
		h.mu.Lock()
		if len(p.waiters) == 0 {
			delete(h.ports, port)
			h.mu.Unlock()
			return
		}
		gen := p.generation
		h.mu.Unlock()
		err := h.provider.BindInboundTCP(port, func(c net.Conn, remote netip.AddrPort) {
			h.mu.Lock()
			for p.generation == gen && len(p.waiters) > 0 {
				if err := p.waiters[0].ctx.Err(); err != nil {
					p.finishLocked(0, inboundDelivery{err: err})
					continue
				}
				p.finishLocked(0, inboundDelivery{remoteConn: c, remoteAddr: remote})
				h.mu.Unlock()
				return
			}
			h.mu.Unlock()
			_ = c.Close()
		})
		if err != nil {
			h.mu.Lock()
			for p.generation == gen && len(p.waiters) > 0 {
				p.finishLocked(0, inboundDelivery{err: err})
			}
			h.mu.Unlock()
			continue
		}
		<-gen
		_ = h.provider.BindInboundTCP(port, nil)
	}
}

// lookupPeerNodeID resolves the verified NodeID associated with virtual IP ip, if known.
func (h *Hub) lookupPeerNodeID(ip netip.Addr) nodeid.NodeID {
	if !ip.IsValid() {
		return nodeid.NodeID{}
	}
	want := ip.Unmap().String()
	for _, p := range h.provider.Peers() {
		if slices.Contains(p.IPv4s, want) || slices.Contains(p.IPv6s, want) {
			if nid, err := nodeid.Parse(p.NodeID); err == nil {
				return nid
			}
		}
	}
	return nodeid.NodeID{}
}

// spliceBidirectional drains both directions. The caller closes both ends on cancellation.
func spliceBidirectional(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	_ = a.SetDeadline(time.Now().Add(2 * time.Second))
	_ = b.SetDeadline(time.Now().Add(2 * time.Second))
	<-done
}
