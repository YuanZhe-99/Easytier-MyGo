package netmux

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// halfCloseDrainTimeout bounds how long the reverse direction of a relayed TCP
// stream may stay idle after one peer sends FIN. Full-duplex idle connections
// (such as SSH) have no read deadline; once a peer half-closes, active reverse
// transfers keep refreshing this deadline, while stalled CLOSE-WAIT / FIN-WAIT-2
// streams (EasyTier upstream issue #2930) close promptly so FDs never leak.
var halfCloseDrainTimeout = 5 * time.Second

var relayBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

// relayTCP copies bidirectionally between a (reading from aReader, writing to
// aConn) and bConn until both directions finish or either side errors.
// Inputs: aReader may be a *bufio.Reader wrapping aConn, or aConn itself.
// Side effects: forwards clean FIN via CloseWrite with a bounded post-FIN idle
// drain timeout; tears down both connections immediately on read/write errors.
func relayTCP(aReader io.Reader, aConn, bConn net.Conn) {
	var aDone, bDone atomic.Bool
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		err := copyHalfCloseAware(bConn, aReader, aConn, &bDone)
		if err != nil {
			_ = bConn.Close()
			_ = aConn.Close()
			return
		}
		aDone.Store(true)
		if tc, ok := bConn.(interface{ CloseWrite() error }); ok {
			_ = tc.CloseWrite()
		}
		_ = bConn.SetReadDeadline(time.Now().Add(halfCloseDrainTimeout))
	}()

	go func() {
		defer wg.Done()
		err := copyHalfCloseAware(aConn, bConn, bConn, &aDone)
		if err != nil {
			_ = aConn.Close()
			_ = bConn.Close()
			return
		}
		bDone.Store(true)
		if tc, ok := aConn.(interface{ CloseWrite() error }); ok {
			_ = tc.CloseWrite()
		}
		_ = aConn.SetReadDeadline(time.Now().Add(halfCloseDrainTimeout))
	}()

	wg.Wait()
}

func copyHalfCloseAware(dst io.Writer, src io.Reader, srcConn net.Conn, peerClosed *atomic.Bool) error {
	bp := relayBufPool.Get().(*[]byte)
	defer relayBufPool.Put(bp)
	buf := *bp
	for {
		if peerClosed.Load() {
			_ = srcConn.SetReadDeadline(time.Now().Add(halfCloseDrainTimeout))
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return nil
			}
			return rerr
		}
	}
}
