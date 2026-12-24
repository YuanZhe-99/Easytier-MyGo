package dnsmanager

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"strconv"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Server serves a resolver over UDP and TCP on one address.
type Server struct {
	// Resolve answers one query.
	Resolve func(ctx context.Context, q dnsmessage.Message) Result
	// OnQuery observes every answered query (diagnostics); may be nil.
	OnQuery func(q dnsmessage.Question, r Result, took time.Duration)

	mu   sync.Mutex
	udp  net.PacketConn
	tcp  net.Listener
	done chan struct{}
	wg   sync.WaitGroup
}

// maxConcurrent bounds queries in flight (forwarding may wait on slow
// upstreams); maxTCPConns caps concurrent accepted TCP DNS connections.
const (
	maxConcurrent = 256
	maxTCPConns   = 128
)

// Listen starts serving on addr ("ip:port"); port 0 picks one for both
// protocols.
// Returns: the address served.
func (s *Server) Listen(addr string) (string, error) {
	tcp, udp, err := listenPair(addr)
	if err != nil {
		return "", err
	}
	done := make(chan struct{})
	s.mu.Lock()
	s.udp, s.tcp, s.done = udp, tcp, done
	s.mu.Unlock()
	sem := make(chan struct{}, maxConcurrent)
	tcpSem := make(chan struct{}, maxTCPConns)
	s.wg.Add(2)
	go func() { defer s.wg.Done(); s.serveUDP(udp, sem) }()
	go func() { defer s.wg.Done(); s.serveTCP(tcp, sem, tcpSem, done) }()
	return tcp.Addr().String(), nil
}

// listenPair opens TCP and UDP on the same address. With port 0 it tries
// again when the port picked for UDP is not free for TCP (Windows
// reserves port ranges per protocol, often hundreds of ports in a row).
func listenPair(addr string) (net.Listener, net.PacketConn, error) {
	host, port, _ := net.SplitHostPort(addr)
	tries := 1
	if port == "0" {
		tries = 40
	}
	var err error
	for i := range tries {
		// The system's pick first, then random ports in the dynamic range,
		// since the system's picks come in sequence and may all fall in
		// one reserved range.
		try := addr
		if i > 0 {
			try = net.JoinHostPort(host, strconv.Itoa(49152+rand.IntN(16384)))
		}
		var udp net.PacketConn
		if udp, err = net.ListenPacket("udp", try); err != nil {
			if i > 0 {
				continue
			}
			return nil, nil, err
		}
		var tcp net.Listener
		if tcp, err = net.Listen("tcp", udp.LocalAddr().String()); err == nil {
			return tcp, udp, nil
		}
		udp.Close()
	}
	return nil, nil, err
}

// Close stops serving and waits for the listeners to finish.
func (s *Server) Close() {
	s.mu.Lock()
	udp, tcp, done := s.udp, s.tcp, s.done
	s.udp, s.tcp, s.done = nil, nil, nil
	s.mu.Unlock()
	if done == nil {
		return
	}
	close(done)
	udp.Close()
	tcp.Close()
	s.wg.Wait()
}

func (s *Server) serveUDP(conn net.PacketConn, sem chan struct{}) {
	buf := make([]byte, 65535)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		select {
		case sem <- struct{}{}:
		default:
			continue // overloaded: the client retries
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { <-sem }()
			if out := s.handle(pkt, true); out != nil {
				_, _ = conn.WriteTo(out, from)
			}
		}()
	}
}

func (s *Server) serveTCP(ln net.Listener, sem, tcpSem chan struct{}, done <-chan struct{}) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		select {
		case tcpSem <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { <-tcpSem }()
			defer c.Close()
			for {
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				var lenBuf [2]byte
				if _, err := io.ReadFull(c, lenBuf[:]); err != nil {
					return
				}
				pkt := make([]byte, binary.BigEndian.Uint16(lenBuf[:]))
				if _, err := io.ReadFull(c, pkt); err != nil {
					return
				}
				select {
				case sem <- struct{}{}:
				case <-done:
					return
				}
				out := s.handle(pkt, false)
				<-sem
				if out == nil {
					return
				}
				frame := make([]byte, 2+len(out))
				binary.BigEndian.PutUint16(frame, uint16(len(out)))
				copy(frame[2:], out)
				if _, err := c.Write(frame); err != nil {
					return
				}
			}
		}()
	}
}

// handle answers one packet. Returns nil for a packet that is not a query.
func (s *Server) handle(pkt []byte, udp bool) []byte {
	var q dnsmessage.Message
	if err := q.Unpack(pkt); err != nil || q.Header.Response {
		return nil
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	res := s.Resolve(ctx, q)
	cancel()
	if s.OnQuery != nil && len(q.Questions) == 1 {
		s.OnQuery(q.Questions[0], res, time.Since(start))
	}
	limit := 65535
	if udp {
		limit = udpLimit(q)
	}
	addEDNS(&res.Msg, q)
	out, err := res.Msg.Pack()
	if err != nil {
		m := reply(q, dnsmessage.RCodeServerFailure)
		out, _ = m.Pack()
		return out
	}
	if len(out) > limit {
		m := res.Msg
		m.Header.Truncated = true
		m.Answers, m.Authorities = nil, nil
		out, _ = m.Pack()
	}
	return out
}

// udpLimit is the largest UDP answer the client accepts: 512 bytes, or its
// EDNS size up to 1232.
func udpLimit(q dnsmessage.Message) int {
	for _, a := range q.Additionals {
		if a.Header.Type == dnsmessage.TypeOPT {
			n := int(a.Header.Class)
			return max(512, min(n, 1232))
		}
	}
	return 512
}

// addEDNS answers an EDNS query with our own OPT record (and only one).
func addEDNS(m *dnsmessage.Message, q dnsmessage.Message) {
	kept := m.Additionals[:0:0]
	for _, a := range m.Additionals {
		if a.Header.Type != dnsmessage.TypeOPT {
			kept = append(kept, a)
		}
	}
	m.Additionals = kept
	for _, a := range q.Additionals {
		if a.Header.Type == dnsmessage.TypeOPT {
			var h dnsmessage.ResourceHeader
			if err := h.SetEDNS0(1232, dnsmessage.RCodeSuccess, false); err == nil {
				m.Additionals = append(m.Additionals, dnsmessage.Resource{Header: h, Body: &dnsmessage.OPTResource{}})
			}
			return
		}
	}
}
