package samehost

import (
	"net/netip"
	"testing"
)

// TestEmptyServiceSnapshot distinguishes an authenticated withdrawal from a legacy proof.
func TestEmptyServiceSnapshot(t *testing.T) {
	id := NewIdentity()
	addr := netip.AddrFrom4([4]byte{192, 0, 2, 6})
	nonce := make([]byte, 32)
	var key NetKey
	for _, extended := range []bool{false, true} {
		a := answer{Proto: proto, Key: id.Public(), Proofs: []proof{id.sign(key, nonce, addr, extended, "", nil)}}
		got, err := verify(a, nonce, addr, key)
		if err != nil || got.Extended != extended || len(got.Services) != 0 {
			t.Fatal("incorrect signed snapshot presence")
		}
	}
}
