package localapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/YuanZhe-99/MyGo-Helper/localipc"
)

// maxRequestSize bounds one request line; snapshots are responses, so
// requests stay small.
const maxRequestSize = 1 << 20

// Handler answers requests. Handle runs on the connection's goroutine and
// may block; implementations must be safe for concurrent calls.
//
// Access is the tier the connection was granted (see Authorizer). A
// handler must enforce it: the server refuses requests above AccessRead
// before they reach the handler, but a handler that exposes data (such as
// config text) still checks the tier itself.
type Handler interface {
	Handle(ctx context.Context, req Request, access Access) Response
	// Stream serves a session (RequestSessionAttach): it sends frames until
	// ctx ends (the client closed the connection or the server stops) and
	// then returns. send fails once the client is gone.
	Stream(ctx context.Context, req Request, access Access, send func(Response) error)
}

// maxSocketPath is the longest socket path the kernel accepts: sun_path
// less its terminating NUL, 104 bytes on macOS and 108 elsewhere.
var maxSocketPath = func() int {
	if runtime.GOOS == "darwin" {
		return 103
	}
	return 107
}()

// ListenOptions configures Listen.
type ListenOptions struct {
	// Path is the socket path.
	Path string
	// Mode is the socket's file mode. A per-user socket is 0600; a system
	// socket is 0660 so its group can connect, or 0666 when other local
	// users may read.
	Mode os.FileMode
	// DirMode is the socket directory's mode when Group is set: 0750 for a
	// group-only socket, 0755 when other users may reach it.
	DirMode os.FileMode
	// Group, when non-zero, chowns the socket directory and socket to
	// that gid (a system socket's authorized group). Requires privilege.
	Group int
	// Authorizer decides each connection's tier.
	Authorizer Authorizer
}

// Listen creates the daemon socket, replacing a stale one but refusing to
// take over from a live daemon.
func Listen(path string) (net.Listener, error) {
	return ListenWith(ListenOptions{Path: path, Mode: 0o600})
}

// ListenWith creates the daemon socket with explicit ownership and mode.
// A zero Mode means 0600 (the per-user default).
// Notes: a path longer than the kernel's limit is refused with a readable
// error instead of bind's EINVAL.
func ListenWith(o ListenOptions) (net.Listener, error) {
	path := o.Path
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("socket path is %d bytes, longer than the %d this system allows: %s", len(path), maxSocketPath, path)
	}
	return (localipc.Socket{Path: path, Mode: o.Mode, DirMode: o.DirMode, Group: o.Group, RuntimeDir: userRuntimeDir(),
		Secure: func(p string, mode os.FileMode, group int) error { return secureSocket(p, mode, group, o.Authorizer) },
	}).Listen()
}

// Serve accepts connections until ctx is cancelled, answering each
// request on its own line. Access is decided once per connection from the
// kernel-reported peer identity (see Authorizer); connections whose
// identity cannot be read, or that are denied, are closed without a
// reply.
//
// Serve assumes a private (per-user) socket whose owner is this process:
// only that user can reach it, so connections get write access. Use
// ServeWith for a system socket with a group.
func Serve(ctx context.Context, ln net.Listener, h Handler) error {
	return ServeWith(ctx, ln, h, Authorizer{
		OwnerUID: uint32(os.Getuid()), OwnerSID: CurrentSID(),
		Private: true,
	})
}

// ServeWith is Serve with an explicit authorizer.
func ServeWith(ctx context.Context, ln net.Listener, h Handler, authz Authorizer) error {
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	var connections sync.WaitGroup
	defer connections.Wait()
	for {
		conn, err := ln.Accept()
		accepted := time.Now()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		connections.Add(1)
		go func() { defer connections.Done(); serveConn(ctx, conn, h, authz, accepted) }()
	}
}

// serveConn authenticates a connection before parsing its first request.
func serveConn(ctx context.Context, conn net.Conn, h Handler, authz Authorizer, accepted time.Time) {
	defer conn.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			// Interrupt idle reads without racing the final response from an
			// active shutdown handler. The handler receives ctx cancellation;
			// its response is written before serveConn closes the connection.
			_ = conn.SetReadDeadline(time.Now())
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		case <-done:
		}
	}()
	peer, err := localipc.PeerCredentials(conn, accepted)
	var access Access
	if err != nil {
		access = AccessDenied
	} else {
		access = authz.Access(peer)
	}
	if access == AccessDenied {
		// No identity, or not authorized: answer nothing at all.
		return
	}
	reqCtx := WithPeer(ctx, peer)
	reader := bufio.NewReaderSize(conn, maxRequestSize)
	for {
		if ctx.Err() != nil {
			return
		}
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			// ReadSlice never allocates beyond the request limit. Do not echo
			// attacker-controlled input (it can also contain config secrets).
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, _ = conn.Write([]byte(fmt.Sprintf("{\"version\":%d,\"ok\":false,\"error\":\"request exceeds one MiB limit\"}\n", ProtocolVersion)))
			return
		}
		if err != nil {
			if err != io.EOF {
				// The peer went away mid-line; nothing to answer.
				_ = err
			}
			return
		}
		var req Request
		var resp Response
		if err := json.Unmarshal(line, &req); err != nil {
			resp = Response{Version: ProtocolVersion, OK: false, Error: "bad request: " + err.Error()}
		} else if req.Version != ProtocolVersion {
			resp = Response{Version: ProtocolVersion, OK: false,
				Error: fmt.Sprintf("protocol version mismatch: request %d, daemon %d", req.Version, ProtocolVersion)}
		} else if !IsKnownRequest(req.Type) {
			// Default deny: unknown request types never reach the handler.
			if access == AccessWrite {
				resp = Response{Version: ProtocolVersion, OK: false, Error: fmt.Sprintf("unknown request %q", req.Type)}
			} else {
				resp = Response{Version: ProtocolVersion, OK: false, Code: CodeForbidden, Error: ErrForbidden{Tier: access, Type: req.Type}.Error()}
			}
		} else if !access.allows(req.Type) {
			resp = Response{Version: ProtocolVersion, OK: false, Code: CodeForbidden, Error: ErrForbidden{Tier: access, Type: req.Type}.Error()}
		} else if req.Type == RequestSessionAttach {
			stream(reqCtx, conn, reader, h, req, access)
			return
		} else {
			resp = h.Handle(reqCtx, req, access)
		}
		if resp.Version == 0 {
			resp.Version = ProtocolVersion
		}
		payload, err := json.Marshal(resp)
		if err != nil {
			return
		}
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := conn.Write(append(payload, '\n')); err != nil {
			return
		}
	}
}

// stream runs a session on conn: the handler's frames are written as
// lines, and the session ends when the client closes its side (detected by
// a read returning) or the server stops.
func stream(ctx context.Context, conn net.Conn, reader *bufio.Reader, h Handler, req Request, access Access) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		// A session client sends nothing more; any read result (EOF, an
		// error, stray data) ends the session.
		_ = conn.SetReadDeadline(time.Time{})
		_, _ = reader.ReadByte()
		cancel()
	}()
	var mu sync.Mutex
	send := func(resp Response) error {
		mu.Lock()
		defer mu.Unlock()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		resp.Version = ProtocolVersion
		payload, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := conn.Write(append(payload, '\n')); err != nil {
			cancel()
			return err
		}
		return nil
	}
	h.Stream(ctx, req, access, send)
}
