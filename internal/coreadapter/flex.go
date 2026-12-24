package coreadapter

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// Uint64 is a counter that EasyTier prints either as a JSON number
// (v2.6.x) or, following protobuf's canonical JSON, as a quoted string
// (v2.7+).
type Uint64 uint64

// UnmarshalJSON accepts 42 and "42".
func (u *Uint64) UnmarshalJSON(b []byte) error {
	v, err := strconv.ParseUint(string(bytes.Trim(b, `"`)), 10, 64)
	if err != nil {
		if string(b) == "null" {
			return nil
		}
		return err
	}
	*u = Uint64(v)
	return nil
}

// natNames are the NAT type names v2.7+ prints instead of numbers.
var natNames = map[string]NatType{
	"Unknown": NatUnknown, "OpenInternet": NatOpenInternet, "NoPAT": NatNoPAT, "FullCone": NatFullCone,
	"Restricted": NatRestricted, "PortRestricted": NatPortRestricted, "Symmetric": NatSymmetric,
	"SymUdpFirewall": NatSymUDPFirewall, "SymmetricEasyInc": NatSymmetricEasyInc, "SymmetricEasyDec": NatSymmetricEasyDec,
}

// UnmarshalJSON accepts the numeric enum (v2.6.x) and the name (v2.7+);
// an unknown name reads as NatUnknown rather than failing the whole query.
func (n *NatType) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*n = natNames[s]
		return nil
	}
	var v int32
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*n = NatType(v)
	return nil
}

// SecureAuthLevel is PeerConn.secure_auth_level, printed as a number in v2.6.x
// and as a protobuf enum name ("NetworkSecretConfirmed", ...) in v2.7+.
type SecureAuthLevel uint32

var secureAuthNames = map[string]SecureAuthLevel{
	"None":                     0,
	"EncryptedUnauthenticated": 1,
	"PeerVerified":             2,
	"NetworkSecretConfirmed":   3,
}

// UnmarshalJSON accepts both numeric values and v2.7+ enum names; unknown
// names read as 0 rather than failing the peer query.
func (l *SecureAuthLevel) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*l = secureAuthNames[s]
		return nil
	}
	var v uint32
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*l = SecureAuthLevel(v)
	return nil
}

// FeatureFlags decodes EasyTier's PeerFeatureFlag JSON object, which mixes
// boolean capability flags with non-boolean fields such as
// overlay_owner_peer_id (uint32, added in v2.7.2 for DERP overlay peers).
type FeatureFlags struct {
	Flags              map[string]bool
	OverlayOwnerPeerID *uint32
}

// Bool reports whether a named boolean feature flag is true.
func (f FeatureFlags) Bool(name string) bool { return f.Flags[name] }

// IsOverlay reports whether the peer is an addressless overlay routing peer
// (such as a v2.7.2 DERP overlay peer) rather than an addressable device.
func (f FeatureFlags) IsOverlay() bool { return f.OverlayOwnerPeerID != nil }

// OverlayOwner returns the owning device's peer ID when IsOverlay is true.
func (f FeatureFlags) OverlayOwner() (uint32, bool) {
	if f.OverlayOwnerPeerID == nil {
		return 0, false
	}
	return *f.OverlayOwnerPeerID, true
}

// UnmarshalJSON decodes boolean flags and overlay_owner_peer_id from a
// PeerFeatureFlag JSON object, ignoring unknown non-boolean fields so newer
// EasyTier releases cannot break node or peer queries.
func (f *FeatureFlags) UnmarshalJSON(b []byte) error {
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		*f = FeatureFlags{}
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	var out FeatureFlags
	for k, v := range raw {
		v = bytes.TrimSpace(v)
		if bytes.Equal(v, []byte("null")) {
			continue
		}
		if k == "overlay_owner_peer_id" {
			n, err := strconv.ParseUint(string(bytes.Trim(v, `"`)), 10, 32)
			if err != nil {
				return err
			}
			id := uint32(n)
			out.OverlayOwnerPeerID = &id
			continue
		}
		var flag bool
		if err := json.Unmarshal(v, &flag); err == nil {
			if out.Flags == nil {
				out.Flags = map[string]bool{}
			}
			out.Flags[k] = flag
		}
	}
	*f = out
	return nil
}

// MarshalJSON encodes boolean flags and any overlay_owner_peer_id back into
// EasyTier's flat PeerFeatureFlag JSON object.
func (f FeatureFlags) MarshalJSON() ([]byte, error) {
	if len(f.Flags) == 0 && f.OverlayOwnerPeerID == nil {
		return []byte("null"), nil
	}
	obj := make(map[string]any, len(f.Flags)+1)
	for k, v := range f.Flags {
		obj[k] = v
	}
	if f.OverlayOwnerPeerID != nil {
		obj["overlay_owner_peer_id"] = *f.OverlayOwnerPeerID
	}
	return json.Marshal(obj)
}
