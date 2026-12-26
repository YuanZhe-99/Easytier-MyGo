package coreadapter

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// Observer owns one serial, read-only standalone RPC connection per core run.
// The worker owns all calls including Close. No background reader or heartbeat runs.
type Observer struct {
	addr string
	conn net.Conn
	tx   uint64
}

// NewObserver enables the pinned protocol only for a known release and literal loopback portal.
// A nil result keeps the existing CLI collector.
func NewObserver(addr, release string, mini bool) *Observer {
	ap, err := netip.ParseAddrPort(addr)
	if release != "v2.7.2" || err != nil || ap.Port() == 0 || !ap.Addr().IsLoopback() || ap.Addr().Zone() != "" || ap.Addr().Is4In6() || ap.String() != addr || mini && addr != DefaultRPC {
		return nil
	}
	return &Observer{addr: addr}
}

// Close drops the connection on a lifecycle change.
func (o *Observer) Close() {
	if o != nil && o.conn != nil {
		_ = o.conn.Close()
		o.conn = nil
	}
}

// ErrRPCVersion identifies a runtime that disagrees with its installed release.
var ErrRPCVersion = errors.New("unsupported management RPC version")

// rpcFailure carries only a classification, never a response or socket address.
type rpcFailure ErrorKind

// Error reports only the local classification.
func (e rpcFailure) Error() string { return "management RPC: " + ErrorKind(e).String() }

const (
	badRPC    = rpcFailure(ErrParse)
	listPeer  = 1
	listRoute = 3
	showNode  = 7
	maxFrame  = 4096 // upstream builds packets against a 1300-byte budget
	maxPieces = 8192
)

// Observe distinguishes a failed node query from partial peer collection.
func (o *Observer) Observe(ctx context.Context) (*NodeInfo, []PeerRoutePair, error, error) {
	raw, err := o.call(ctx, showNode)
	if err != nil {
		return nil, nil, err, nil
	}
	node, err := decodeRPCNode(raw)
	if err != nil {
		o.Close()
		return nil, nil, err, nil
	}
	pairs, err := o.peerRoutes(ctx)
	if err != nil {
		o.Close()
		// Each method resolves the selector anew, even on the same socket.
		switch KindOf(err) {
		case ErrNoInstances, ErrMultiInstance:
			return nil, nil, err, nil
		}
		return node, nil, nil, err
	}
	return node, pairs, nil, nil
}

// peerRoutes validates peers before requesting routes on the same connection.
func (o *Observer) peerRoutes(ctx context.Context) ([]PeerRoutePair, error) {
	raw, err := o.call(ctx, listPeer)
	if err != nil {
		return nil, err
	}
	peers, err := decodeRPCPeers(raw)
	if err != nil {
		return nil, err
	}
	routes, err := o.call(ctx, listRoute)
	if err != nil {
		return nil, err
	}
	return decodeRPCPairs(peers, routes)
}

// call retries a stale reused socket once within the same query budget.
func (o *Observer) call(parent context.Context, method uint64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, DefaultTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	// A reconnect between queries could combine data from two processes.
	reused := o.conn != nil && method == showNode
	for {
		if ctx.Err() != nil {
			o.Close()
			return nil, rpcFailure(ErrCommand)
		}
		var err error
		if o.conn == nil {
			o.conn, err = (&net.Dialer{KeepAlive: -1}).DialContext(ctx, "tcp", o.addr)
		}
		if err == nil {
			c := o.conn
			err = c.SetDeadline(deadline)
			if err == nil {
				stop := context.AfterFunc(ctx, func() { _ = c.Close() })
				o.tx++
				var reply []byte
				reply, err = exchangeRPC(c, o.tx, method, time.Until(deadline))
				if !stop() || ctx.Err() != nil {
					o.Close()
					if errors.Is(ctx.Err(), context.Canceled) {
						return nil, rpcFailure(ErrCommand)
					}
					return nil, rpcFailure(ErrTimeout)
				}
				if err == nil {
					return reply, nil
				}
			}
		}
		o.Close()
		if KindOf(err) != ErrUnknown {
			return nil, err
		}
		if parent.Err() == context.Canceled {
			return nil, rpcFailure(ErrCommand)
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil, rpcFailure(ErrTimeout)
		}
		if reused {
			reused = false
			continue
		}
		// Windows sockets return WSAECONNREFUSED, distinct from syscall.ECONNREFUSED.
		if errors.Is(err, syscall.ECONNREFUSED) || (runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10061))) {
			return nil, rpcFailure(ErrRPCUnreachable)
		}
		return nil, rpcFailure(ErrCommand)
	}
}

// rpcInt appends a protobuf varint field.
func rpcInt(p []byte, n protowire.Number, v uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(p, n, protowire.VarintType), v)
}

// rpcBytes appends a length-delimited protobuf field.
func rpcBytes(p []byte, n protowire.Number, b []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(p, n, protowire.BytesType), b)
}

// rpcDescriptor uses the one-based method indices of v2.7.2 api_instance.proto.
func rpcDescriptor(method uint64) []byte {
	name := []byte("PeerManageRpc")
	return rpcInt(rpcBytes(rpcBytes(nil, 2, name), 3, name), 4, method)
}

// exchangeRPC sends an empty instance selector. The server must resolve exactly one instance.
func exchangeRPC(c net.Conn, id, method uint64, remaining time.Duration) ([]byte, error) {
	if method != showNode && method != listPeer && method != listRoute {
		return nil, badRPC
	}
	req := rpcInt(nil, 3, uint64(max(1, remaining.Milliseconds())))
	packet := rpcInt(rpcInt(rpcInt(nil, 1, 1), 2, 1), 3, id)
	packet = rpcBytes(packet, 4, rpcDescriptor(method))
	packet = rpcBytes(packet, 5, req)
	packet = rpcInt(rpcInt(packet, 6, 1), 7, 1)
	packet = rpcBytes(packet, 10, rpcInt(rpcInt(nil, 1, 1), 2, 1)) // None in both directions
	frame := make([]byte, 20, 20+len(packet))
	for i, v := range []uint32{uint32(16 + len(packet)), 1, 1, 0x10008, uint32(len(packet))} {
		binary.LittleEndian.PutUint32(frame[4*i:], v)
	}
	if n, err := c.Write(append(frame, packet...)); err != nil {
		return nil, err
	} else if n != 20+len(packet) {
		return nil, io.ErrShortWrite
	}
	return readRPC(c, id, method)
}

// readRPC accepts only ordered, uncompressed fragments for this transaction.
// TCP preserves the order of the server's single batch of response packets.
func readRPC(r io.Reader, id, method uint64) ([]byte, error) {
	var frame [maxFrame]byte
	var body []byte
	desc := rpcDescriptor(method)
	var total uint32
	for i := uint32(0); ; i++ {
		if _, err := io.ReadFull(r, frame[:4]); err != nil {
			return nil, err
		}
		le := binary.LittleEndian
		size := le.Uint32(frame[:4])
		if size <= 16 || size > maxFrame {
			return nil, badRPC
		}
		if _, err := io.ReadFull(r, frame[:size]); err != nil {
			return nil, err
		}
		if le.Uint32(frame[:]) != 1 || le.Uint32(frame[4:]) != 1 || le.Uint32(frame[8:]) != 0x10009 || le.Uint32(frame[12:]) != size-16 {
			return nil, badRPC
		}
		var from, to, count, index uint32
		var tx uint64
		var descriptor, part, compression []byte
		var request bool
		var trace uint64
		if !unpack(frame[16:size], &from, &to, &tx, &descriptor, &part, &request, &count, &index, &trace, &compression) ||
			from != 1 || to != 1 || tx != id || request || trace != 0 || !bytes.Equal(desc, descriptor) ||
			index != i || count == 0 || count > maxPieces || len(part) > maxCLIOutput-len(body) {
			return nil, badRPC
		}
		if i == 0 {
			total = count
			var algo, accepted uint32
			if !unpack(compression, &algo, &accepted) || algo != 1 {
				return nil, badRPC
			}
		} else if total != count || compression != nil {
			return nil, badRPC
		}
		if count > 1 && len(part) == 0 {
			return nil, badRPC
		}
		body = append(body, part...)
		if i+1 == total {
			break
		}
	}
	var result, failure []byte
	var runtime uint64
	if !unpack(body, &result, &failure, &runtime) {
		return nil, badRPC
	}
	if failure != nil {
		if result != nil {
			return nil, badRPC
		}
		return nil, selectorError(failure)
	}
	return result, nil
}

// selectorError validates the error oneof before attributing a timeout or selector failure.
func selectorError(raw []byte) error {
	var kinds [8][]byte
	if !unpack(raw, &kinds[0], &kinds[1], &kinds[2], &kinds[3], &kinds[4], &kinds[5], &kinds[6], &kinds[7]) {
		return badRPC
	}
	kind := 0
	for i, b := range kinds {
		if b == nil {
			continue
		}
		if kind != 0 {
			return badRPC
		}
		kind = i + 1
	}
	if kind == 0 {
		return badRPC
	}
	if kind != 6 && kind != 8 {
		return rpcFailure(ErrCommand)
	}
	var msg string
	b := kinds[kind-1]
	if len(b) > 256 || !unpack(b, &msg) || msg == "" {
		return badRPC
	}
	if kind == 8 {
		return rpcFailure(ErrTimeout)
	}
	if msg == "No instance matches the selector" {
		return rpcFailure(ErrNoInstances)
	}
	if num, ok := strings.CutSuffix(msg, " instances match the selector, please specify the instance ID"); ok {
		if n, err := strconv.ParseUint(num, 10, 32); err == nil && n > 1 {
			return rpcFailure(ErrMultiInstance)
		}
	}
	return rpcFailure(ErrCommand)
}
