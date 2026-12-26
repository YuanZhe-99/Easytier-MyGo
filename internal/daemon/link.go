package daemon

// refreshLink schedules fresh observations without authorizing retries or waking standby.
// Only the health engine can decide whether an observation merits recovery.
func (d *Daemon) refreshLink() {
	if d.dns != nil {
		d.dns.NotifyNetworkChange()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.allowsRunningLocked() {
		return
	}
	for _, p := range d.store.List() {
		if e := d.workers[p.ID]; p.Run && e != nil && e.running && !e.sleeping {
			e.w.Refresh()
		}
	}
}
