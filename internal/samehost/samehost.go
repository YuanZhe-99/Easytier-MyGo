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
	"net/netip"
	"os"
	"path/filepath"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// Port is the TCP port every MyGo daemon answers on, on each of its
// networks' virtual addresses (and on loopback for userspace networks,
// whose engines pass incoming connections to this computer's loopback).
const Port = 25880

// proto names the statement format; a change of meaning bumps it.
const proto = "mygo-same/1"

// Identity is this daemon's computer key.
type Identity struct {
	priv ed25519.PrivateKey
	// ID is the short form of the public key shown and compared
	// everywhere (16 hex digits).
	ID string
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
	return &Identity{priv: priv, ID: KeyID(priv.Public().(ed25519.PublicKey))}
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
type NetKey [32]byte

// EasyTierKey is an EasyTier network's key, from its network name and
// secret (the secret itself never leaves this computer).
func EasyTierKey(name, secret string) NetKey {
	return netKey("easytier", name, secret)
}

// TailscaleKey is a tailnet's key, from its name; a tailnet's addresses
// are assigned by its control server, so the name is enough.
func TailscaleKey(tailnet string) NetKey {
	return netKey("tailscale", tailnet)
}

func netKey(parts ...string) NetKey {
	h := sha256.New()
	h.Write([]byte("mygo-same-net"))
	for _, p := range parts {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(p)))
		h.Write(n[:])
		h.Write([]byte(p))
	}
	var k NetKey
	copy(k[:], h.Sum(nil))
	return k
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

// sign makes one proof: the network tag and a signature over the message
// and the tag.
func (i *Identity) sign(k NetKey, nonce []byte, addr netip.Addr) proof {
	t := tag(k, nonce, addr, i.Public())
	return proof{Tag: t, Sig: ed25519.Sign(i.priv, append(message(nonce, addr, i.Public()), t...))}
}

// verify checks an answer to (nonce, addr) on the network k.
// Returns: the answering key's ID, or an error when no proof holds.
func verify(a answer, nonce []byte, addr netip.Addr, k NetKey) (string, error) {
	if a.Proto != proto {
		return "", ErrNotMyGo
	}
	if len(a.Key) != ed25519.PublicKeySize {
		return "", ErrNoProof
	}
	pub := ed25519.PublicKey(a.Key)
	want := tag(k, nonce, addr, pub)
	msg := message(nonce, addr, pub)
	for _, p := range a.Proofs {
		if hmac.Equal(p.Tag, want) && ed25519.Verify(pub, append(msg, p.Tag...), p.Sig) {
			return KeyID(pub), nil
		}
	}
	return "", ErrNoProof
}

var (
	// ErrNotMyGo is a peer that does not answer like MyGo (nothing
	// listening, or something else on the port).
	ErrNotMyGo = errors.New("not a MyGo computer")
	// ErrNoProof is an answer without a valid statement for the address
	// and network asked (a peer claiming an address that is not its own).
	ErrNoProof = errors.New("no valid statement for this address")
)

// request is one question: a statement for Addr (with Nonce), or a probe
// that only measures the round trip.
type request struct {
	Proto string `json:"p"`
	Nonce []byte `json:"n,omitempty"`
	Addr  string `json:"a,omitempty"`
	Probe bool   `json:"probe,omitempty"`
}

// answer is the reply: the computer's key and display name, and one
// proof per own network holding the address asked (none: not ours).
type answer struct {
	Proto  string  `json:"p"`
	Key    []byte  `json:"k,omitempty"`
	Name   string  `json:"name,omitempty"`
	Proofs []proof `json:"proofs,omitempty"`
}

type proof struct {
	Tag []byte `json:"t"`
	Sig []byte `json:"s"`
}
