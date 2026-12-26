package appbridge

import (
	"context"
	"net"
	"strings"

	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

var _ bridge.ScopedSOCKS5Handler = (*Hub)(nil)

// PrepareSOCKS5 validates the transport identity and local network before the
// bridge acknowledges the upgrade. Never delegate a scoped request to the legacy handler.
func (h *Hub) PrepareSOCKS5(ctx context.Context, caller bridge.Caller, id string) (func(net.Conn) error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := h.requireEnabled(); err != nil {
		return nil, err
	}
	allowed := h.perms.Grant(caller.LocalPeer) != localipc.Denied
	if caller.TrustedAndroid {
		allowed = strings.TrimSpace(caller.AppID) != ""
	}
	if !allowed {
		return nil, &bridge.APIError{Code: bridge.CodeForbidden, Message: "unauthorized bridge caller"}
	}
	if id == "" || strings.TrimSpace(id) != id {
		return nil, &bridge.APIError{Code: bridge.CodeInvalid, Message: "invalid network scope"}
	}
	provider, ok := h.provider.(bridge.ScopedSOCKS5Handler)
	if ok {
		for _, n := range h.provider.Networks() {
			if n.ID == id && n.Connected && n.CapabilitiesKnown && n.ScopedSOCKS5 {
				return provider.PrepareSOCKS5(ctx, caller, id)
			}
		}
	}
	return nil, &bridge.APIError{Code: bridge.CodeUnsupported, Message: "scoped proxy unavailable"}
}
