package appbridge

import (
	"context"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

type scopedFake struct {
	*fakeProvider
	prepared int
}

func (f *scopedFake) PrepareSOCKS5(_ context.Context, _ bridge.Caller, id string) (func(net.Conn) error, error) {
	f.prepared++
	return func(net.Conn) error { return nil }, nil
}

// TestScopedPreparation checks authorization and network readiness before upgrade.
func TestScopedPreparation(t *testing.T) {
	f := &scopedFake{fakeProvider: newFakeProvider()}
	f.nets = []NetworkSnapshot{{ID: "a", Connected: true, CapabilitiesKnown: true, ScopedSOCKS5: true}, {ID: "b", Connected: true, CapabilitiesKnown: true, InboundTCP: true}, {ID: "c", ScopedSOCKS5: true, CapabilitiesKnown: true}}
	h := New(f, localipc.Permissions{Private: true}, nil)
	caller := bridge.Caller{LocalPeer: localipc.Peer{Known: true}}
	st, err := h.Status(t.Context(), caller)
	if err != nil || !slices.Contains(st.Capabilities, bridge.CapabilityScopedSOCKS5) || !st.Networks[0].ScopedSOCKS5 || st.Networks[0].InboundTCP || !st.Networks[1].InboundTCP || st.Networks[2].ScopedSOCKS5 {
		t.Fatal("incorrect network capabilities")
	}
	before := watchDigest(st, nil)
	st.Networks[0].ScopedSOCKS5 = false
	if before == watchDigest(st, nil) {
		t.Fatal("proxy withdrawal hidden from subscribers")
	}
	before = watchDigest(st, nil)
	st.Networks[1].InboundTCP = false
	if before == watchDigest(st, nil) {
		t.Fatal("inbound withdrawal hidden from subscribers")
	}
	for _, c := range []bridge.Caller{{}, {LocalPeer: localipc.Peer{Known: true, UID: 1}}, {TrustedAndroid: true}} {
		if _, err := h.PrepareSOCKS5(t.Context(), c, "a"); err == nil {
			t.Fatal("unauthorized upgrade")
		}
	}
	for _, id := range []string{"", " a", "b", "c", "missing"} {
		if _, err := h.PrepareSOCKS5(t.Context(), caller, id); err == nil {
			t.Fatal("invalid scope accepted")
		}
	}
	if f.prepared != 0 {
		t.Fatal("prepared before permission and readiness checks")
	}
	if serve, err := h.PrepareSOCKS5(t.Context(), caller, "a"); err != nil || serve == nil || f.prepared != 1 {
		t.Fatal("valid scope rejected")
	}
	h.SetEnabled(false)
	if _, err := h.PrepareSOCKS5(t.Context(), caller, "a"); err == nil {
		t.Fatal("disabled upgrade")
	}
}

// TestScopedUpgradeReceipt exercises the v1 wire path including a legacy provider.
func TestScopedUpgradeReceipt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	f := newFakeProvider()
	f.nets = []NetworkSnapshot{{ID: "a", Connected: true, CapabilitiesKnown: true, ScopedSOCKS5: true}}
	caller := bridge.Caller{LocalPeer: localipc.Peer{Known: true}}
	for _, provider := range []Provider{f, &scopedFake{fakeProvider: f}} {
		h := New(provider, localipc.Permissions{}, nil)
		cli := pipeClient(ctx, h, caller)
		if _, err := cli.OpenSOCKS5ForNetwork(ctx, "missing"); err == nil {
			t.Fatal("unavailable network acknowledged")
		}
		c, err := cli.OpenSOCKS5ForNetwork(ctx, "a")
		if c != nil {
			_ = c.Close()
		}
		if (err == nil) != (provider != f) {
			t.Fatal("unexpected scoped receipt", err)
		}
		legacy, err := cli.OpenSOCKS5(ctx)
		if err != nil {
			t.Fatal("legacy upgrade rejected", err)
		}
		_ = legacy.Close()
	}
}
