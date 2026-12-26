package coreadapter

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"
)

// TestRPCServerTimeout requires an unambiguous, well-formed timeout before blaming the core.
func TestRPCServerTimeout(t *testing.T) {
	timeout := tb(8, tb(1, []byte("elapsed")))
	for _, tc := range []struct {
		failure []byte
		want    ErrorKind
	}{
		{timeout, ErrTimeout},
		{tb(8, tv(1, 1)), ErrParse},
		{tb(8, tb(1, []byte{255})), ErrParse},
		{tb(8), ErrParse},
		{bytes.Join([][]byte{tb(2), timeout}, nil), ErrParse},
		{tb(1, tb(1, []byte("No instance matches the selector"))), ErrCommand},
		{tb(6, tb(1, []byte("elapsed"))), ErrCommand},
	} {
		p := testReply(1, showNode, 1, 0, tb(2, tc.failure))
		if _, err := readRPC(bytes.NewReader(p), 1, showNode); KindOf(err) != tc.want {
			t.Fatalf("server error kind = %v, want %v", KindOf(err), tc.want)
		}
	}
}

// TestRPCFollowupFailures distinguishes invalidated node evidence from incomplete peer data.
func TestRPCFollowupFailures(t *testing.T) {
	for _, method := range []uint64{listPeer, listRoute} {
		for _, tc := range []struct {
			failure []byte
			want    ErrorKind
		}{
			{tb(6, tb(1, []byte("No instance matches the selector"))), ErrNoInstances},
			{tb(6, tb(1, []byte("2 instances match the selector, please specify the instance ID"))), ErrMultiInstance},
			{tb(8, tb(1, []byte("elapsed"))), ErrTimeout},
		} {
			c, s := net.Pipe()
			o := &Observer{conn: c}
			go func() {
				defer s.Close()
				var buf [maxFrame]byte
				for i, m := range []uint64{showNode, listPeer, listRoute} {
					if _, err := s.Read(buf[:]); err != nil {
						return
					}
					var body []byte
					if m == showNode {
						body = tb(1, tb(1, tb(9, []byte("2.7.2"))))
					} else if m == method {
						body = tb(2, tc.failure)
					}
					if _, err := s.Write(testReply(uint64(i+1), m, 1, 0, body)); err != nil || m == method {
						return
					}
				}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			n, pairs, err, perr := o.Observe(ctx)
			cancel()
			o.Close()
			if pairs != nil {
				t.Fatal("incomplete peer sample")
			}
			if tc.want == ErrTimeout {
				if n == nil || err != nil || KindOf(perr) != ErrTimeout {
					t.Fatal("follow-up timeout lost node evidence")
				}
			} else if n != nil || KindOf(err) != tc.want || perr != nil {
				t.Fatal("selector failure retained node evidence")
			}
		}
	}
}
