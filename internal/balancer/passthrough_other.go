//go:build !darwin

package balancer

type rawForwarder struct{}

func (b *Balancer) passthrough([]byte) bool { return false }

func (r *rawForwarder) close() {}
