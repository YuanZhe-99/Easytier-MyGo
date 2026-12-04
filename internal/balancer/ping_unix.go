//go:build linux || darwin

package balancer

import (
	"context"
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"net"
	"syscall"
	"time"
)

// ping sends one echo request over path p and waits for its reply.
func ping(ctx context.Context, p Path, data []byte) error {
	// An identifier of its own, so the application never sees this reply.
	id, seq := uint16(rand.Uint32()), uint16(1)
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = bindInterface(fd, p.IfIndex, p.IfName) }); err != nil {
			return err
		}
		return serr
	}}
	pc, err := lc.ListenPacket(ctx, "ip4:icmp", p.Src.String())
	if err != nil {
		return err
	}
	defer pc.Close()
	dl, _ := ctx.Deadline()
	if dl.IsZero() {
		dl = time.Now().Add(3 * time.Second)
	}
	pc.SetDeadline(dl)
	if _, err := pc.WriteTo(echoRequest(id, seq, data), &net.IPAddr{IP: p.Dst.AsSlice()}); err != nil {
		return err
	}
	buf := make([]byte, 65535)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return err
		}
		m := buf[:n]
		// Raw IPv4 sockets on macOS deliver the IP header too.
		if n >= 20 && m[0]>>4 == 4 {
			m = m[int(m[0]&0x0f)*4:]
		}
		if len(m) < 8 || m[0] != 0 || from.String() != p.Dst.String() {
			continue
		}
		if binary.BigEndian.Uint16(m[4:6]) == id && binary.BigEndian.Uint16(m[6:8]) == seq {
			return nil
		}
		if ctx.Err() != nil {
			return errors.New("timeout")
		}
	}
}
