package coreadapter

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// tv encodes an integer field for synthetic server replies.
func tv(n protowire.Number, v uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, n, 0), v)
}

// tb encodes a length-delimited field for synthetic server replies.
func tb(n protowire.Number, parts ...[]byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, n, 2), bytes.Join(parts, nil))
}

// testReply builds an uncompressed server fragment independently of the client.
func testReply(id, method, total, index uint64, body []byte) []byte {
	name := []byte("PeerManageRpc")
	packet := bytes.Join([][]byte{tv(1, 1), tv(2, 1), tv(3, id), tb(4, tb(2, name), tb(3, name), tv(4, method)), tb(5, body), tv(7, total), tv(8, index)}, nil)
	if index == 0 {
		packet = append(packet, tb(10, tv(1, 1), tv(2, 2))...)
	}
	h := make([]byte, 20)
	for i, v := range []uint32{uint32(len(packet) + 16), 1, 1, 0x10009, uint32(len(packet))} {
		binary.LittleEndian.PutUint32(h[i*4:], v)
	}
	return append(h, packet...)
}

// TestRPCObservation exercises three fixed queries per round over one pipe.
func TestRPCObservation(t *testing.T) {
	c, s := net.Pipe()
	defer s.Close()
	o := &Observer{conn: c}
	defer o.Close()
	node := tb(1, tv(1, 42), tb(8, []byte("discard")), tb(9, []byte("2.7.2-2d5d1c9e-20261223")))
	peers := tb(1, tv(1, 7), tb(2, tb(6, tv(1, 1<<60), tv(5, 123)), tv(13, 2)))
	routes := append(tb(1, tv(1, 7), tb(10, tv(14, 0))), tb(1, tv(1, 8), tb(10, tv(1, 1)))...)
	go func() {
		defer s.Close()
		for i := 0; i < 6; i++ {
			var h [20]byte
			if _, err := io.ReadFull(s, h[:]); err != nil {
				return
			}
			size := binary.LittleEndian.Uint32(h[16:])
			if size > 4096 || h[12] != 8 || binary.LittleEndian.Uint32(h[:]) != size+16 {
				return
			}
			p := make([]byte, size)
			if _, err := io.ReadFull(s, p); err != nil {
				return
			}
			method := []uint64{7, 1, 3}[i%3]
			name := []byte("PeerManageRpc")
			if !bytes.Contains(p, tb(4, tb(2, name), tb(3, name), tv(4, method))) {
				return
			}
			body := tb(1, [][]byte{node, peers, routes}[i%3])
			id := uint64(i + 1)
			if _, err := s.Write(append(testReply(id, method, 2, 0, body[:1]), testReply(id, method, 2, 1, body[1:])...)); err != nil {
				return
			}
		}
	}()
	for range 2 {
		n, p, err, perr := o.Observe(context.Background())
		if err != nil || perr != nil || n == nil || n.PeerID != 42 || n.Config != "" || len(p) != 2 ||
			p[0].Route.PeerID != 8 || p[0].Peer.PeerID != 0 || !p[1].Route.FeatureFlag.IsOverlay() ||
			len(p[1].Peer.Conns) != 1 || p[1].Peer.Conns[0].Stats.RxBytes != 1<<60 ||
			p[1].Peer.Conns[0].Stats.LatencyUS != 123 || p[1].Peer.Conns[0].SecureAuthLvl != 2 {
			t.Fatal("observation mismatch")
		}
	}
}

// TestRPCBoundaries rejects ambiguous responses, mismatched fragments and oversize frames.
func TestRPCBoundaries(t *testing.T) {
	compressed := testReply(1, 7, 1, 0, tv(3, 1))
	compressed[len(compressed)-3] = 2
	part := testReply(1, 7, 2, 0, []byte{24})
	for _, p := range [][]byte{
		testReply(2, 7, 1, 0, nil), testReply(1, 3, 1, 0, nil), testReply(1, 7, 0, 0, nil),
		testReply(1, 7, maxPieces+1, 0, nil), testReply(1, 7, 1, 1, nil), bytes.Repeat([]byte{255}, 4),
		bytes.Join([][]byte{part, part}, nil), append(part, testReply(1, 7, 3, 1, []byte{1})...), compressed,
		testReply(1, 7, 1, 0, append(tb(1), tb(2, tb(6, tb(1, []byte("No instance matches the selector"))))...)),
	} {
		if _, err := readRPC(bytes.NewReader(p), 1, 7); KindOf(err) != ErrParse {
			t.Fatal("unsafe reply accepted")
		}
	}
	for text, want := range map[string]ErrorKind{"No instance matches the selector": ErrNoInstances, "2 instances match the selector, please specify the instance ID": ErrMultiInstance, "unknown": ErrCommand} {
		p := testReply(1, 7, 1, 0, tb(2, tb(6, tb(1, []byte(text)))))
		if _, err := readRPC(bytes.NewReader(p), 1, 7); KindOf(err) != want {
			t.Fatal("selector error classification")
		}
	}
}

// TestRPCMalformedProjection keeps malformed data distinct from an unsupported runtime.
func TestRPCMalformedProjection(t *testing.T) {
	version := tb(9, []byte("2.7.2"))
	for _, node := range [][]byte{nil, tb(1, tv(1, 42)), tb(1, version, version), tb(1, version, tv(1, 1<<32)), tb(1, version, tb(4, []byte{255})), tb(1, version, tb(10, tv(1, 2)))} {
		if n, err := decodeRPCNode(node); n != nil || err != badRPC {
			t.Fatal("malformed node accepted or retried")
		}
	}
	for _, v := range []string{"2.7.20", "2.7.2-rc1", "2.6.4"} {
		if n, err := decodeRPCNode(tb(1, tb(9, []byte(v)))); n != nil || err != ErrRPCVersion {
			t.Fatal("unsupported runtime accepted")
		}
	}
	if p, err := decodeRPCPairs(nil, nil); err != nil || p == nil || len(p) != 0 {
		t.Fatal("empty route list is a successful sample")
	}
	if _, err := decodeRPCPairs(nil, tb(1, tb(2, tv(2, 33)))); err != badRPC {
		t.Fatal("invalid prefix accepted")
	}
	if _, err := decodeRPCPeers(bytes.Repeat(tb(1), 16385)); err != badRPC {
		t.Fatal("unbounded peer count")
	}
	if _, err := exchangeRPC(nil, 1, 2, time.Second); err != badRPC {
		t.Fatal("method outside observation set")
	}
}

// TestRPCCancellation interrupts an in-flight request without reporting a core timeout.
func TestRPCCancellation(t *testing.T) {
	c, s := net.Pipe()
	defer s.Close()
	o := &Observer{conn: c}
	defer o.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { var buf [4096]byte; _, _ = s.Read(buf[:]); cancel() }()
	n, p, err, _ := o.Observe(ctx)
	if n != nil || p != nil || KindOf(err) != ErrCommand || o.conn != nil {
		t.Fatal("cancelled request retained evidence or transport")
	}
}

// TestRPCSelection requires explicit local endpoints and a pinned release.
func TestRPCSelection(t *testing.T) {
	local := netip.AddrPortFrom(netip.IPv6Loopback(), 25888).String()
	for _, addr := range []string{"", "localhost:25888", netip.AddrPortFrom(netip.IPv4Unspecified(), 25888).String(), netip.AddrPortFrom(netip.IPv6Loopback(), 0).String()} {
		if NewObserver(addr, "v2.7.2", false) != nil {
			t.Fatal("invalid portal")
		}
	}
	if NewObserver(local, "v2.7.2", false) == nil || NewObserver(local, "v2.7.20", false) != nil || NewObserver(local, "v2.7.2", true) != nil {
		t.Fatal("incorrect release gate")
	}
}

// TestRPCPeerFailure keeps the node answer and discards incomplete data.
func TestRPCPeerFailure(t *testing.T) {
	c, s := net.Pipe()
	defer s.Close()
	o := &Observer{conn: c}
	defer o.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	go func() {
		var buf [4096]byte
		_, _ = s.Read(buf[:])
		_, _ = s.Write(testReply(1, 7, 1, 0, tb(1, tb(1, tv(1, 1), tb(9, []byte("2.7.2"))))))
		_, _ = s.Read(buf[:])
		_, _ = s.Write(testReply(2, 1, 1, 0, tb(1, []byte{255})))
	}()
	n, p, err, perr := o.Observe(ctx)
	if n == nil || err != nil || p != nil || KindOf(perr) != ErrParse {
		t.Fatal("peer failure affected node health")
	}
}
