//go:build !linux && !darwin && !windows

package balancer

import (
	"context"
	"errors"
)

const adapterName = ""

func newSystem() system { return nil }

func bindInterface(uintptr, int, string) error { return nil }

func ping(context.Context, Path, []byte) error {
	return errors.ErrUnsupported
}
