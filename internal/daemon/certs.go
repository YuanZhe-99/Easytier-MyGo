package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/certmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tsdoc"
)

// openCerts creates the certificate manager in <state>/certs. A manager
// that cannot open leaves the rest of the daemon running; cert requests
// then report why.
// Notes: in the privileged helper the manager is restricted: a folder of a
// job's own or a command needs an administrator's approval
// (`easytier-mygo-svc helper approve-cert`), so a member of the helper's
// group cannot make root write arbitrary files or run commands.
func (d *Daemon) openCerts() {
	m, err := certmanager.New(certmanager.Options{
		Dir:        filepath.Join(d.opts.StateDir, "certs"),
		Restricted: d.opts.Host == localapi.HostHelper,
		Names:      d.certNames,
		NetworkExists: func(id string) bool {
			_, err := d.store.Get(id)
			return err == nil
		},
		Fetch: d.tailscaleCert,
		// Renewal runs while the daemon is in use, like networks: a helper
		// left behind by No privileges mode renews nothing.
		Active: func() bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.allowsRunningLocked()
		},
		Logf: d.opts.Logf,
	})
	if err != nil {
		d.opts.Logf("certificates: %v", err)
		d.certErr = err
		return
	}
	d.certs = m
}

// certNames reports the names a network's running core uses for this
// computer: its hostname, <hostname>.<MagicDNS zone> when the document
// turns MagicDNS on, <host>.<label>.mygo.internal while MyGo DNS is on,
// and its virtual IPv4 address.
// Returns: ok=false unless the core is running and reports a hostname,
// so a stopped network never changes a certificate.
func (d *Daemon) certNames(id string) (certmanager.NetworkNames, bool) {
	d.mu.Lock()
	e := d.workers[id]
	d.mu.Unlock()
	if e == nil {
		return certmanager.NetworkNames{}, false
	}
	s := e.w.Status()
	switch s.State {
	case localapi.StateConnected, localapi.StateConnecting, localapi.StateDegraded:
	default:
		return certmanager.NetworkNames{}, false
	}
	if s.Hostname == "" || s.Engine == "tailscale" && (s.Tailscale == nil || s.Tailscale.State != "Running") {
		// A Tailscale network's names are known once its tailscaled runs
		// signed in: while it starts, its status lists no certificate names.
		return certmanager.NetworkNames{}, false
	}
	var nn certmanager.NetworkNames
	if host := dnsLabel(s.Hostname); host != "" {
		nn.DNS = append(nn.DNS, host)
		if text, _, err := d.store.Config(id); err == nil {
			if sum, err := configdoc.Parse(text); err == nil && sum.MagicDNSZone != "" {
				nn.DNS = append(nn.DNS, host+"."+sum.MagicDNSZone)
			}
		}
	}
	// The MyGo name joins the legacy one; neither replaces the other, so
	// an existing https:// address keeps its certificate name.
	if d.dns != nil && d.dns.Enabled() {
		if label := d.dnsLabel(id); label != "" {
			if l := dnsmanager.Label(s.Hostname); l != "" {
				nn.DNS = append(nn.DNS, l+"."+dnsmanager.NetworkZone(label))
			}
		}
	}
	if s.VirtualIPv4 != "" {
		nn.IPs = append(nn.IPs, s.VirtualIPv4)
	}
	if a := s.Tailscale; a != nil && a.ControlHost == "" {
		nn.TLSDomain = a.CertDomain // never on a custom control server (PLAN.md D9)
	}
	return nn, true
}

// tailscaleCert gets a Tailscale network's Let's Encrypt certificate from
// its own tailscaled (certmanager.FetchFunc).
// Returns: an error unless the network is a running Tailscale network on
// Tailscale's control server; a rate limit as *certmanager.RetryError.
// Notes: only the network's own tailscaled is asked, for the name its
// latest status offers, so one account never receives another's
// certificate. The key travels only into the job's key file.
func (d *Daemon) tailscaleCert(ctx context.Context, network, domain string, minValidity time.Duration) ([]byte, []byte, error) {
	c, _, fail := d.runningTailscale(network)
	if fail != nil && fail.Code == localapi.CodeBusy {
		return nil, nil, certmanager.ErrNotRunning // stopped or still starting
	}
	if fail != nil {
		return nil, nil, errors.New(fail.Error)
	}
	e, _, fail := d.lookup(network)
	if fail != nil {
		return nil, nil, errors.New(fail.Error)
	}
	if a := e.w.Status().Tailscale; a == nil || a.ControlHost != "" || a.CertDomain != domain {
		return nil, nil, errors.New("this network no longer offers that name for a Let's Encrypt certificate")
	}
	certPEM, keyPEM, err := c.CertPair(ctx, domain, minValidity)
	var te *ts.Error
	if errors.As(err, &te) && te.Kind == ts.ErrRateLimited {
		return nil, nil, &certmanager.RetryError{After: te.RetryAfter, Err: err}
	}
	return certPEM, keyPEM, err
}

// checkCertJob refuses a Let's Encrypt job for anything but a Tailscale
// network on Tailscale's own control server.
func (d *Daemon) checkCertJob(j certmanager.Job) error {
	if j.Issuer != certmanager.IssuerTailscale {
		return nil
	}
	p, err := d.store.Get(j.Network)
	if err != nil {
		return err
	}
	if p.EngineKind() != profiles.EngineTailscale {
		return errors.New("Let's Encrypt certificates come through Tailscale; choose a Tailscale network or this computer's authority")
	}
	text, _, err := d.store.Config(j.Network)
	if err != nil {
		return err
	}
	if s, err := tsdoc.Parse(text); err == nil && tsdoc.ControlHost(s.ControlURL) != "" {
		return errors.New("Let's Encrypt certificates are not available on a custom control server; use this computer's authority")
	}
	return nil
}

// dnsLabel is a hostname as a DNS label (lower case), or "" when it is
// not one (EasyTier allows any hostname; MagicDNS publishes only these).
func dnsLabel(host string) string { return dnsmanager.LegacyLabel(host) }

// handleCert answers the cert.* requests.
func (d *Daemon) handleCert(ctx context.Context, req localapi.Request) localapi.Response {
	m := d.certs
	if m == nil {
		msg := "certificates are not available"
		if d.certErr != nil {
			msg += ": " + d.certErr.Error()
		}
		return localapi.Fail("", "%s", msg)
	}
	args := req.Cert
	if args == nil {
		args = &localapi.CertRequest{}
	}
	status := func() localapi.Response {
		s := m.Status()
		return localapi.Response{OK: true, Cert: &s}
	}
	isAdmin := false
	if peer, ok := localapi.PeerFromContext(ctx); ok {
		isAdmin = peer.IsAdmin()
	}
	switch req.Type {
	case localapi.RequestCertStatus:
		return status()
	case localapi.RequestCertCAGenerate:
		opts := certmanager.CAOptions{}
		if args.CA != nil {
			opts = *args.CA
		}
		if err := m.GenerateCA(opts, args.Replace); err != nil {
			return certFail(err)
		}
		m.CheckAllAs(ctx, false, isAdmin)
		return status()
	case localapi.RequestCertCAImport:
		if err := m.ImportCA([]byte(args.CertPEM), []byte(args.KeyPEM), args.Replace); err != nil {
			return certFail(err)
		}
		m.CheckAllAs(ctx, false, isAdmin)
		return status()
	case localapi.RequestCertCAExport:
		e, err := m.ExportCA(args.WithKey)
		if err != nil {
			return certFail(err)
		}
		return localapi.Response{OK: true, CertExport: &e}
	case localapi.RequestCertJobSet:
		if args.Job == nil {
			return localapi.Fail("", "no certificate job")
		}
		if j := args.Job; j.Network != "" {
			if _, err := d.store.Get(j.Network); err != nil {
				return failOf(err)
			}
		}
		if err := d.checkCertJob(*args.Job); err != nil {
			return localapi.Fail("", "%s", err)
		}
		j, err := m.SetJob(*args.Job)
		if err != nil {
			return certFail(err)
		}
		_ = m.CheckAs(ctx, j.ID, false, isAdmin)
		return status()
	case localapi.RequestCertJobRemove:
		if err := m.RemoveJob(args.JobID); err != nil {
			return certFail(err)
		}
		return status()
	case localapi.RequestCertRenew:
		if args.JobID == "" {
			if d.opts.Host == localapi.HostHelper && args.Force && !isAdmin && m.HasHookedJob() {
				return certFail(certmanager.ErrNeedsApproval)
			}
			m.CheckAllAs(ctx, args.Force, isAdmin)
		} else if err := m.CheckAs(ctx, args.JobID, args.Force, isAdmin); err != nil {
			return certFail(err)
		}
		return status()
	}
	return localapi.Fail("", "unknown request %q", req.Type)
}

// certFail maps certificate errors to coded responses.
func certFail(err error) localapi.Response {
	switch {
	case errors.Is(err, certmanager.ErrCAExists):
		return localapi.Fail(localapi.CodeConflict, "%s", err)
	case errors.Is(err, certmanager.ErrJobNotFound), errors.Is(err, certmanager.ErrNoCA):
		return localapi.Fail(localapi.CodeNotFound, "%s", err)
	case errors.Is(err, certmanager.ErrNeedsApproval):
		return localapi.Fail(localapi.CodeNeedsAdmin, "%s", err)
	}
	return localapi.Fail("", "%s", err)
}
