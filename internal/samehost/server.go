package samehost

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Own is one of this computer's addresses on a running network.
type Own struct {
	Addr netip.Addr
	Key  NetKey
}

// Server answers questions on this computer's virtual addresses.
type Server struct {
	id   *Identity
	name func() string

	mu        sync.Mutex
	own       []Own
	listeners map[netip.AddrPort]net.Listener
	sem       chan struct{}
	closed    bool
}

// ioTimeout bounds one question and its answer.
const ioTimeout = 3 * time.Second

// NewServer makes a server answering for id; name gives the computer's
// display name.
func NewServer(id *Identity, name func() string) *Server {
	return &Server{id: id, name: name, listeners: map[netip.AddrPort]net.Listener{}, sem: make(chan struct{}, 32)}
}

// SetOwn replaces the addresses and networks statements are made for.
// Notes: an address absent here gets an answer without proofs, so a peer
// cannot have this computer vouch for an address that is not its own.
func (s *Server) SetOwn(own []Own) {
	s.mu.Lock()
	s.own = slices.Clone(own)
	s.mu.Unlock()
}

// Listen keeps exactly the given listeners open: it opens the new ones
// and closes the rest.
// Returns: the addresses that could not be opened (an address not yet
// assigned, a port in use) with their errors; they are tried again on the
// next call.
// Side effects: opens and closes TCP listeners.
func (s *Server) Listen(addrs []netip.AddrPort) map[netip.AddrPort]error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	want := map[netip.AddrPort]bool{}
	for _, a := range addrs {
		want[a] = true
	}
	for a, l := range s.listeners {
		if !want[a] {
			l.Close()
			delete(s.listeners, a)
		}
	}
	var errs map[netip.AddrPort]error
	for a := range want {
		if _, ok := s.listeners[a]; ok {
			continue
		}
		l, err := net.Listen("tcp", a.String())
		if err != nil {
			if errs == nil {
				errs = map[netip.AddrPort]error{}
			}
			errs[a] = err
			continue
		}
		s.listeners[a] = l
		go s.accept(l)
	}
	return errs
}

// Listening is the addresses currently open.
func (s *Server) Listening() []netip.AddrPort {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []netip.AddrPort
	for a := range s.listeners {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b netip.AddrPort) int { return a.Compare(b) })
	return out
}

// Close closes every listener.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for a, l := range s.listeners {
		l.Close()
		delete(s.listeners, a)
	}
}

func (s *Server) accept(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		select {
		case s.sem <- struct{}{}:
			go func() { defer func() { <-s.sem }(); s.serve(c) }()
		default:
			c.Close()
		}
	}
}

// serve answers one connection's question.
func (s *Server) serve(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(ioTimeout))
	line, err := bufio.NewReader(io.LimitReader(c, 1024)).ReadBytes('\n')
	if err != nil {
		return
	}
	var q request
	if json.Unmarshal(line, &q) != nil || q.Proto != proto {
		return
	}
	a := s.answer(q)
	b, _ := json.Marshal(a)
	c.Write(append(b, '\n'))
}

// answer builds the reply to q.
func (s *Server) answer(q request) answer {
	a := answer{Proto: proto}
	if q.Probe {
		return a
	}
	addr, err := netip.ParseAddr(q.Addr)
	if err != nil || len(q.Nonce) < 16 || len(q.Nonce) > 64 {
		return a
	}
	s.mu.Lock()
	own := s.own
	s.mu.Unlock()
	for _, o := range own {
		if o.Addr.Unmap() == addr.Unmap() {
			a.Proofs = append(a.Proofs, s.id.sign(o.Key, q.Nonce, addr))
		}
	}
	if len(a.Proofs) > 0 {
		a.Key = s.id.Public()
		if s.name != nil {
			a.Name = s.name()
		}
	}
	return a
}

// DialFunc opens a TCP connection to a peer over one network.
type DialFunc func(ctx context.Context, addr netip.AddrPort) (net.Conn, error)

// Found is a verified answer: the computer's key ID and display name.
type Found struct {
	ID, Name string
}

// Ask asks the peer at addr, over the network k, which computer it is.
// Returns: the computer, ErrNotMyGo when nothing answers like MyGo,
// ErrNoProof when the answer does not hold for this address and network.
func Ask(ctx context.Context, dial DialFunc, addr netip.Addr, k NetKey) (Found, error) {
	nonce := make([]byte, 32)
	if _, err := randRead(nonce); err != nil {
		return Found{}, err
	}
	a, err := exchange(ctx, dial, addr, request{Proto: proto, Nonce: nonce, Addr: addr.Unmap().String()})
	if err != nil {
		return Found{}, err
	}
	id, err := verify(a, nonce, addr, k)
	if err != nil {
		return Found{}, err
	}
	return Found{ID: id, Name: cleanName(a.Name)}, nil
}

// Probe measures one round trip to the peer at addr.
func Probe(ctx context.Context, dial DialFunc, addr netip.Addr) (time.Duration, error) {
	start := time.Now()
	if _, err := exchange(ctx, dial, addr, request{Proto: proto, Probe: true}); err != nil {
		return 0, err
	}
	return time.Since(start), nil
}

func exchange(ctx context.Context, dial DialFunc, addr netip.Addr, q request) (answer, error) {
	ctx, cancel := context.WithTimeout(ctx, ioTimeout)
	defer cancel()
	c, err := dial(ctx, netip.AddrPortFrom(addr, Port))
	if err != nil {
		return answer{}, ErrNotMyGo
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	b, _ := json.Marshal(q)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return answer{}, ErrNotMyGo
	}
	line, err := bufio.NewReader(io.LimitReader(c, 8192)).ReadBytes('\n')
	if err != nil {
		return answer{}, ErrNotMyGo
	}
	var a answer
	if json.Unmarshal(line, &a) != nil || a.Proto != proto {
		return answer{}, ErrNotMyGo
	}
	return a, nil
}

// cleanName keeps a peer's display name printable and short.
func cleanName(s string) string {
	r := []rune(s)
	if len(r) > 64 {
		r = r[:64]
	}
	out := r[:0]
	for _, c := range r {
		if c >= 0x20 && c != 0x7f {
			out = append(out, c)
		}
	}
	return string(out)
}

// randRead fills b with random bytes (a variable for tests).
var randRead = rand.Read
