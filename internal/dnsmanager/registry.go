package dnsmanager

import (
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// Host is one node of a network as the registry sees it.
type Host struct {
	// Name is the hostname as the network reports it.
	Name string
	IPv4 netip.Addr
	IPv6 netip.Addr
	// Self marks this computer's own node.
	Self bool
}

// Source is everything one running network contributes.
type Source struct {
	// Network is the network's ID; Title its name as the user sees it.
	Network, Title string
	// Label is the network's label in the MyGo zone (<label>.mygo.internal);
	// LabelAuto marks one that follows the network's name.
	Label     string
	LabelAuto bool
	// LegacyZone is the zone EasyTier's own MagicDNS used for this network
	// ("et.net"), empty unless its document turned MagicDNS on.
	LegacyZone string
	// Prefixes are the network's virtual address ranges (reverse zones and
	// the rebinding filter).
	Prefixes []netip.Prefix
	// NoTUN marks a network without a virtual device: its names resolve,
	// but programs on this computer cannot reach the addresses.
	NoTUN bool
	Hosts []Host
}

// Record is one answered name, for status and diagnostics.
type Record struct {
	Name    string   `json:"name"`
	Addrs   []string `json:"addrs"`
	Network string   `json:"network"`
	Host    string   `json:"host"`
	Self    bool     `json:"self,omitempty"`
	// Legacy marks a <host>.<zone> name of EasyTier's own MagicDNS.
	Legacy bool `json:"legacy,omitempty"`
}

// Conflict is a name more than one node claims. It is not answered (a
// legacy name stays with the network it was bound to, Bound) until the
// hosts are renamed or the user binds it.
type Conflict struct {
	Name     string   `json:"name"`
	Networks []string `json:"networks"`
	Hosts    []string `json:"hosts"`
	// Bound is the network a legacy name stays with ("" when none).
	Bound  string `json:"bound,omitempty"`
	Legacy bool   `json:"legacy,omitempty"`
}

// answer is one name's addresses.
type answer struct {
	v4, v6  []netip.Addr
	network string
	self    bool
}

// Table is an immutable snapshot of every name the resolver answers.
type Table struct {
	names map[string]answer
	// private are legacy names bound to a network that does not answer
	// them now: answered with "no such name", never forwarded upstream.
	private map[string]bool
	ptr     map[netip.Addr]string
	// Zones are the suffixes the system routes to this resolver: the MyGo
	// zone, the legacy zones and the reverse zones, sorted.
	Zones        []string
	legacyZones  []string
	reverseZones []string
	// Prefixes are every running network's virtual address ranges.
	Prefixes  []netip.Prefix
	Records   []Record
	Conflicts []Conflict
}

// Registry collects the networks' names and builds the resolver's table.
// Safe for concurrent use.
type Registry struct {
	path string // bindings file ("" keeps them in memory)
	logf func(string, ...any)

	mu       sync.Mutex
	sources  map[string]Source
	bindings map[string]string // legacy name → network ID
	table    *Table
	changed  []func()
}

// NewRegistry opens a registry whose legacy-name bindings persist in path.
// Side effects: reads path.
func NewRegistry(path string, logf func(string, ...any)) *Registry {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	r := &Registry{path: path, logf: logf, sources: map[string]Source{}, bindings: map[string]string{}}
	if path != "" {
		if _, err := fsutil.ReadJSON(path, &r.bindings); err != nil {
			logf("dns bindings: %v", err)
		}
		if r.bindings == nil {
			r.bindings = map[string]string{}
		}
	}
	r.table = r.buildLocked()
	return r
}

// OnChange adds fn to the functions run (outside the lock) after the
// table changed.
func (r *Registry) OnChange(fn func()) {
	r.mu.Lock()
	r.changed = append(r.changed, fn)
	r.mu.Unlock()
}

// Set replaces one network's contribution.
// Side effects: rebuilds the table when anything changed; may persist a
// new legacy-name binding.
func (r *Registry) Set(s Source) {
	s.Hosts = slices.Clone(s.Hosts)
	sort.SliceStable(s.Hosts, func(i, j int) bool { return s.Hosts[i].Name < s.Hosts[j].Name })
	r.mu.Lock()
	if old, ok := r.sources[s.Network]; ok && sameSource(old, s) {
		r.mu.Unlock()
		return
	}
	r.sources[s.Network] = s
	r.rebuildLocked()
}

// Remove drops a network that stopped; its legacy bindings stay.
func (r *Registry) Remove(network string) {
	r.mu.Lock()
	if _, ok := r.sources[network]; !ok {
		r.mu.Unlock()
		return
	}
	delete(r.sources, network)
	r.rebuildLocked()
}

// Forget drops a deleted network and its legacy-name bindings.
// Side effects: persists the bindings.
func (r *Registry) Forget(network string) {
	r.mu.Lock()
	delete(r.sources, network)
	for name, id := range r.bindings {
		if id == network {
			delete(r.bindings, name)
		}
	}
	r.saveLocked()
	r.rebuildLocked()
}

// Bind keeps a legacy name with one network (the user's choice for a
// name several networks claim).
// Side effects: persists the binding and rebuilds the table.
func (r *Registry) Bind(name, network string) error {
	name = Canonical(name)
	if name == "" {
		return fmt.Errorf("no name")
	}
	r.mu.Lock()
	r.bindings[name] = network
	r.saveLocked()
	r.rebuildLocked()
	return nil
}

// Table returns the current snapshot.
func (r *Registry) Table() *Table {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.table
}

// Sources returns the running networks' contributions.
func (r *Registry) Sources() []Source {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Source, 0, len(r.sources))
	for _, s := range r.sources {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// rebuildLocked rebuilds the table and unlocks r.
func (r *Registry) rebuildLocked() {
	r.table = r.buildLocked()
	fns := slices.Clone(r.changed)
	r.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (r *Registry) saveLocked() {
	if r.path == "" {
		return
	}
	if err := fsutil.WriteJSON(r.path, r.bindings); err != nil {
		r.logf("dns bindings: %v", err)
	}
}

// claim is one node's claim on a name.
type claim struct {
	network, host string
	self, legacy  bool
	v4, v6        netip.Addr
}

// buildLocked computes the table from the sources and bindings.
// Notes: a name claimed by more than one node is a conflict and not
// answered; a legacy name goes to the network it is bound to, and the
// first network to claim an unbound legacy name alone gets bound to it.
func (r *Registry) buildLocked() *Table {
	t := &Table{names: map[string]answer{}, private: map[string]bool{}, ptr: map[netip.Addr]string{}}
	claims := map[string][]claim{}
	legacyZones, reverse := map[string]bool{}, map[string]bool{}
	ids := make([]string, 0, len(r.sources))
	for id := range r.sources {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		s := r.sources[id]
		for _, p := range s.Prefixes {
			t.Prefixes = append(t.Prefixes, p.Masked())
			for _, z := range ReverseZones(p) {
				reverse[z] = true
			}
		}
		if s.LegacyZone != "" {
			legacyZones[s.LegacyZone] = true
		}
		for _, h := range s.Hosts {
			c := claim{network: id, host: h.Name, self: h.Self, v4: h.IPv4, v6: h.IPv6}
			if s.Label != "" {
				if l := Label(h.Name); l != "" {
					name := l + "." + NetworkZone(s.Label)
					claims[name] = append(claims[name], c)
				}
			}
			if s.LegacyZone != "" {
				if l := LegacyLabel(h.Name); l != "" {
					lc := c
					lc.legacy = true
					name := l + "." + s.LegacyZone
					claims[name] = append(claims[name], lc)
				}
			}
		}
	}
	dirty := false
	names := make([]string, 0, len(claims))
	for n := range claims {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		// One node reported twice with the same addresses (seen right
		// after a core starts) is not a conflict.
		cs := slices.CompactFunc(claims[name], func(a, b claim) bool {
			return a.network == b.network && a.v4 == b.v4 && a.v6 == b.v6
		})
		legacy := cs[0].legacy
		winner := -1
		if legacy {
			bound, ok := r.bindings[name]
			switch {
			case ok:
				for i, c := range cs {
					if c.network == bound {
						if winner >= 0 {
							winner = -2 // two nodes of the bound network
						} else {
							winner = i
						}
					}
				}
				if winner == -1 {
					t.private[name] = true
				}
			case len(cs) == 1:
				r.bindings[name] = cs[0].network
				dirty = true
				winner = 0
			}
		} else if len(cs) == 1 {
			winner = 0
		}
		if len(cs) > 1 {
			cf := Conflict{Name: name, Legacy: legacy, Bound: r.bindings[name]}
			for _, c := range cs {
				cf.Networks = append(cf.Networks, c.network)
				cf.Hosts = append(cf.Hosts, c.host)
			}
			t.Conflicts = append(t.Conflicts, cf)
		}
		if winner < 0 {
			continue
		}
		c := cs[winner]
		a := answer{network: c.network, self: c.self}
		rec := Record{Name: name, Network: c.network, Host: c.host, Self: c.self, Legacy: legacy}
		if c.v4.IsValid() {
			a.v4 = append(a.v4, c.v4)
			rec.Addrs = append(rec.Addrs, c.v4.String())
		}
		if c.v6.IsValid() {
			a.v6 = append(a.v6, c.v6)
			rec.Addrs = append(rec.Addrs, c.v6.String())
		}
		if len(rec.Addrs) == 0 {
			continue
		}
		t.names[name] = a
		t.Records = append(t.Records, rec)
		for _, ad := range append(slices.Clone(a.v4), a.v6...) {
			// A MyGo name wins the reverse record over a legacy one.
			if old, ok := t.ptr[ad]; !ok || (!legacy && !InZone(old, Zone)) {
				t.ptr[ad] = name
			}
		}
	}
	// Legacy names bound to a network that is not running stay private.
	for name, id := range r.bindings {
		if _, ok := t.names[name]; ok {
			continue
		}
		if _, running := r.sources[id]; !running || !slices.ContainsFunc(claims[name], func(c claim) bool { return c.network == id }) {
			t.private[name] = true
		}
	}
	if dirty {
		r.saveLocked()
	}
	t.legacyZones = sortedKeys(legacyZones)
	t.reverseZones = sortedKeys(reverse)
	t.Zones = append(append([]string{Zone}, t.legacyZones...), t.reverseZones...)
	return t
}

// ReverseZones are the in-addr.arpa zones that cover exactly an IPv4
// prefix: one zone at an octet boundary, or the zones of the next octet
// boundary when the prefix falls between two (at most 256 of them).
// Returns: nil for IPv6 or a prefix shorter than /8.
func ReverseZones(p netip.Prefix) []string {
	p = p.Masked()
	if !p.Addr().Is4() || p.Bits() < 8 {
		return nil
	}
	b := p.Addr().As4()
	octets := (p.Bits() + 7) / 8
	if octets > 4 {
		octets = 4
	}
	count := 1 << (octets*8 - p.Bits())
	if count > 256 {
		return nil
	}
	var out []string
	for i := 0; i < count; i++ {
		v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
		v += uint32(i) << (32 - octets*8)
		parts := []string{}
		for o := octets - 1; o >= 0; o-- {
			parts = append(parts, fmt.Sprint(byte(v>>(24-8*o))))
		}
		out = append(out, strings.Join(parts, ".")+".in-addr.arpa")
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sameSource(a, b Source) bool {
	return a.Title == b.Title && a.Label == b.Label && a.LabelAuto == b.LabelAuto && a.LegacyZone == b.LegacyZone && a.NoTUN == b.NoTUN &&
		slices.Equal(a.Prefixes, b.Prefixes) && slices.Equal(a.Hosts, b.Hosts)
}

// Lookup is the table's answer for one name: its addresses and network,
// whether the name is one of ours, and whether it must stay private.
func (t *Table) lookup(name string) (answer, bool) {
	a, ok := t.names[name]
	return a, ok
}

// LegacyZoneOf returns the legacy zone name falls in ("" when none).
func (t *Table) LegacyZoneOf(name string) string {
	for _, z := range t.legacyZones {
		if InZone(name, z) {
			return z
		}
	}
	return ""
}

// ReverseZoneOf returns the reverse zone name falls in ("" when none).
func (t *Table) ReverseZoneOf(name string) string {
	for _, z := range t.reverseZones {
		if InZone(name, z) {
			return z
		}
	}
	return ""
}

// InPrefixes reports whether a is inside a running network's range.
func (t *Table) InPrefixes(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range t.Prefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// timeNow is the clock (tests).
var timeNow = time.Now
