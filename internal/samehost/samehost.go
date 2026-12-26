// Package samehost recognizes one MyGo computer on several networks. Each
// daemon has a computer key; it answers on its networks' virtual addresses
// with a statement signed by that key and bound to the address asked and
// to the network, and it checks the statements of other computers
// (doc/en-us/same-computer.md).
package samehost

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
	"github.com/YuanZhe-99/MyGo-Network/netkey"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

// Port is the TCP port every MyGo daemon answers on, on each of its
// networks' virtual addresses (and on loopback for userspace networks,
// whose engines pass incoming connections to this computer's loopback).
const Port = 25880

// proto names the statement format; a change of meaning bumps it.
const (
	proto        = "mygo-same/1"
	reqAuthTag   = "mygo-same-req\x00"
	extSignTag   = "mygo-same-ext/2\x00"
	maxServices  = 32
	maxMetaPairs = 16
)

// ServiceInfo describes one local sibling MyGo application service advertised
// over port 25880 to peers proving membership in the same overlay network.
type ServiceInfo struct {
	AppID   string            `json:"app_id,omitempty"`
	AppName string            `json:"app_name,omitempty"`
	Service string            `json:"service"`
	Port    uint16            `json:"port"`
	Protos  []string          `json:"protos,omitempty"`
	Meta    map[string]string `json:"meta,omitempty"`
}

// Identity is this daemon's cryptographic computer key and unified NodeID.
type Identity struct {
	priv ed25519.PrivateKey
	// ID is the short form of the Ed25519 public key (16 hex digits), used as
	// the cryptographic grouping key for Fusion multi-path verification.
	ID string
	// NodeID is this machine's deterministic unified 16-hex NodeID computed
	// via MyGo-Network/nodeid (empty when unavailable).
	NodeID string
}

// identityFile is <state>/computer.json. Machine is a hash of the
// operating system's machine ID the key was made on.
type identityFile struct {
	Seed    string `json:"seed"`
	Machine string `json:"machine"`
}

// LoadIdentity reads the computer key from dir, making a new one when there
// is none or when the operating system's machine ID changed (a cloned disk
// or VM is another computer).
// Returns: the identity; an error only when a new key cannot be stored.
// Side effects: writes dir/computer.json (0600) when it makes a key.
func LoadIdentity(dir string) (*Identity, error) {
	path := filepath.Join(dir, "computer.json")
	machine := machineHash()
	var f identityFile
	if ok, err := fsutil.ReadJSON(path, &f); ok && err == nil && (f.Machine == machine || machine == "") {
		if seed, err := base64.StdEncoding.DecodeString(f.Seed); err == nil && len(seed) == ed25519.SeedSize {
			return newIdentity(ed25519.NewKeyFromSeed(seed)), nil
		}
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	b := fmt.Appendf(nil, "{\"seed\":%q,\"machine\":%q}\n", base64.StdEncoding.EncodeToString(seed), machine)
	if err := fsutil.WriteFileAtomic(path, b, 0o600); err != nil {
		return nil, err
	}
	return newIdentity(ed25519.NewKeyFromSeed(seed)), nil
}

func newIdentity(priv ed25519.PrivateKey) *Identity {
	id := &Identity{priv: priv, ID: KeyID(priv.Public().(ed25519.PublicKey))}
	if nid, err := nodeid.LocalNodeID(); err == nil {
		id.NodeID = nid.Hex()
	}
	return id
}

// NewIdentity makes an identity that is not stored (tests).
func NewIdentity() *Identity {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	return newIdentity(priv)
}

// Public is the computer's public key.
func (i *Identity) Public() ed25519.PublicKey { return i.priv.Public().(ed25519.PublicKey) }

// KeyID is the short form of a public key.
func KeyID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:8])
}

// machineHash hashes the operating system's machine ID ("" when there is
// none: the key is then kept as it is).
func machineHash() string {
	id := machineID()
	if id == "" {
		return ""
	}
	h := sha256.Sum256([]byte("mygo-machine\x00" + id))
	return hex.EncodeToString(h[:16])
}

// NetKey identifies one network to the statements: only members of the
// network can compute it, so a statement made for one network does not
// pass on another network that happens to use the same addresses.
type NetKey = netkey.NetKey

// EasyTierKey is an EasyTier network's key, from its network name and
// secret (the secret itself never leaves this computer).
func EasyTierKey(name, secret string) NetKey {
	return netkey.EasyTierKey(name, secret)
}

// TailscaleKey is a tailnet's key, from its name; a tailnet's addresses
// are assigned by its control server, so the name is enough.
func TailscaleKey(tailnet string) NetKey {
	return netkey.TailscaleKey(tailnet)
}

// reqAuth proves the requester holds k for (nonce, addr) before the responder
// discloses its signed NodeID and local sibling application Services.
func reqAuth(k NetKey, nonce []byte, addr netip.Addr) []byte {
	m := hmac.New(sha256.New, k[:])
	m.Write([]byte(reqAuthTag))
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(nonce)))
	m.Write(n[:])
	m.Write(nonce)
	addrStr := addr.Unmap().String()
	binary.BigEndian.PutUint32(n[:], uint32(len(addrStr)))
	m.Write(n[:])
	m.Write([]byte(addrStr))
	return m.Sum(nil)
}

// tag binds a statement to a network: HMAC over the nonce, the address
// asked and the answering key.
func tag(k NetKey, nonce []byte, addr netip.Addr, pub ed25519.PublicKey) []byte {
	m := hmac.New(sha256.New, k[:])
	m.Write(message(nonce, addr, pub))
	return m.Sum(nil)
}

// message is what a statement signs, besides the network tag.
func message(nonce []byte, addr netip.Addr, pub []byte) []byte {
	b := []byte(proto + "\x00")
	for _, p := range [][]byte{nonce, []byte(addr.Unmap().String()), pub} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(p)))
		b = append(b, p...)
	}
	return b
}

// appendLenPrefixed appends u32be(len(s)) || s to b.
func appendLenPrefixed(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
	return append(b, s...)
}

// extPayload produces a canonical, order-deterministic encoding of (nodeID, services)
// for Ed25519 signing and verification.
func extPayload(nodeID string, services []ServiceInfo) []byte {
	var b []byte
	b = appendLenPrefixed(b, nodeID)
	b = binary.BigEndian.AppendUint32(b, uint32(len(services)))
	for _, svc := range services {
		b = appendLenPrefixed(b, svc.AppID)
		b = appendLenPrefixed(b, svc.AppName)
		b = appendLenPrefixed(b, svc.Service)
		b = binary.BigEndian.AppendUint16(b, svc.Port)
		b = binary.BigEndian.AppendUint32(b, uint32(len(svc.Protos)))
		for _, p := range svc.Protos {
			b = appendLenPrefixed(b, p)
		}
		keys := make([]string, 0, len(svc.Meta))
		for k := range svc.Meta {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b = binary.BigEndian.AppendUint32(b, uint32(len(keys)))
		for _, k := range keys {
			b = appendLenPrefixed(b, k)
			b = appendLenPrefixed(b, svc.Meta[k])
		}
	}
	return b
}

// extMessage constructs the domain-separated message signed by ExtSig, binding
// the extended NodeID and Services payload to the challenge nonce, dialed IP,
// public key, and network membership tag.
func extMessage(nonce []byte, addr netip.Addr, pub, t []byte, nodeID string, services []ServiceInfo) []byte {
	payload := extPayload(nodeID, services)
	b := []byte(extSignTag)
	for _, p := range [][]byte{nonce, []byte(addr.Unmap().String()), pub, t, payload} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(p)))
		b = append(b, p...)
	}
	return b
}

// sign makes one proof: the network tag, a legacy mygo-same/1 signature, and
// optionally an extended signature over NodeID and Services when authenticated.
func (i *Identity) sign(k NetKey, nonce []byte, addr netip.Addr, withExt bool, nodeID string, services []ServiceInfo) proof {
	pub := i.Public()
	t := tag(k, nonce, addr, pub)
	p := proof{Tag: t, Sig: ed25519.Sign(i.priv, append(message(nonce, addr, pub), t...))}
	if withExt {
		p.ExtSig = ed25519.Sign(i.priv, extMessage(nonce, addr, pub, t, nodeID, services))
	}
	return p
}

// verify checks an answer to (nonce, addr) on the network k.
// Returns: the verified Found computer record (including signed NodeID and
// Services when ExtSig verifies), or an error when no proof holds.
func verify(a answer, nonce []byte, addr netip.Addr, k NetKey) (Found, error) {
	if a.Proto != proto {
		return Found{}, ErrNotMyGo
	}
	if len(a.Key) != ed25519.PublicKeySize {
		return Found{}, ErrNoProof
	}
	pub := ed25519.PublicKey(a.Key)
	want := tag(k, nonce, addr, pub)
	msg := message(nonce, addr, pub)
	for _, p := range a.Proofs {
		if !hmac.Equal(p.Tag, want) || !ed25519.Verify(pub, append(msg, p.Tag...), p.Sig) {
			continue
		}
		found := Found{ID: KeyID(pub), Name: cleanName(a.Name)}
		if len(p.ExtSig) > 0 {
			if !ed25519.Verify(pub, extMessage(nonce, addr, pub, p.Tag, a.NodeID, a.Services), p.ExtSig) {
				return Found{}, ErrNoProof
			}
			if a.NodeID != "" {
				nid, err := nodeid.Parse(a.NodeID)
				if err != nil {
					return Found{}, ErrNoProof
				}
				found.NodeID = nid.Hex()
			}
			found.Extended = true
			found.Services = sanitizeServices(a.Services)
		}
		return found, nil
	}
	return Found{}, ErrNoProof
}

// sanitizeServices returns a bounded, printable clone of services safe to
// advertise over the wire and expose through localapi/bridge.
func sanitizeServices(in []ServiceInfo) []ServiceInfo {
	if len(in) == 0 {
		return nil
	}
	limit := min(len(in), maxServices)
	out := make([]ServiceInfo, 0, limit)
	for _, s := range in[:limit] {
		name := cleanText(s.Service, 64)
		if name == "" {
			continue
		}
		cp := ServiceInfo{
			AppID:   cleanText(s.AppID, 96),
			AppName: cleanText(s.AppName, 64),
			Service: name,
			Port:    s.Port,
		}
		for _, proto := range s.Protos {
			p := strings.ToLower(cleanText(proto, 16))
			if p != "" && !slices.Contains(cp.Protos, p) && len(cp.Protos) < 8 {
				cp.Protos = append(cp.Protos, p)
			}
		}
		if len(s.Meta) > 0 {
			keys := make([]string, 0, len(s.Meta))
			for k := range s.Meta {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			cp.Meta = make(map[string]string, min(len(keys), maxMetaPairs))
			for _, k := range keys {
				if len(cp.Meta) >= maxMetaPairs {
					break
				}
				ck := cleanText(k, 48)
				cv := cleanText(s.Meta[k], 128)
				if ck != "" {
					cp.Meta[ck] = cv
				}
			}
			if len(cp.Meta) == 0 {
				cp.Meta = nil
			}
		}
		out = append(out, cp)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// CloneServices returns a deep copy of services.
func CloneServices(in []ServiceInfo) []ServiceInfo {
	if len(in) == 0 {
		return nil
	}
	out := make([]ServiceInfo, len(in))
	for i, s := range in {
		out[i] = ServiceInfo{
			AppID:   s.AppID,
			AppName: s.AppName,
			Service: s.Service,
			Port:    s.Port,
			Protos:  slices.Clone(s.Protos),
			Meta:    maps.Clone(s.Meta),
		}
	}
	return out
}

// cleanText strips control characters and caps rune length to maxLen.
func cleanText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > maxLen {
		r = r[:maxLen]
	}
	out := r[:0]
	for _, c := range r {
		if c >= 0x20 && c != 0x7f {
			out = append(out, c)
		}
	}
	return string(out)
}

var (
	// ErrNotMyGo is a peer that does not answer like MyGo (nothing
	// listening, or something else on the port).
	ErrNotMyGo = errors.New("not a MyGo computer")
	// ErrNoProof is an answer without a valid statement for the address
	// and network asked (a peer claiming an address that is not its own).
	ErrNoProof = errors.New("no valid statement for this address")
)

// request is one question: a statement for Addr (with Nonce and optional
// NetKey membership Auth), or a probe that only measures the round trip.
type request struct {
	Proto string `json:"p"`
	Nonce []byte `json:"n,omitempty"`
	Addr  string `json:"a,omitempty"`
	Auth  []byte `json:"auth,omitempty"`
	Probe bool   `json:"probe,omitempty"`
}

// answer is the reply: the computer's key and display name, optional signed
// NodeID and Services (revealed only when request.Auth proves network
// membership), and one proof per own network holding the address asked.
type answer struct {
	Proto    string        `json:"p"`
	Key      []byte        `json:"k,omitempty"`
	Name     string        `json:"name,omitempty"`
	NodeID   string        `json:"node_id,omitempty"`
	Services []ServiceInfo `json:"services,omitempty"`
	Proofs   []proof       `json:"proofs,omitempty"`
}

type proof struct {
	Tag    []byte `json:"t"`
	Sig    []byte `json:"s"`
	ExtSig []byte `json:"es,omitempty"`
}
