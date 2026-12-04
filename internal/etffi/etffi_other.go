//go:build !(android && cgo)

package etffi

import "errors"

// lib is empty where the library does not exist.
type lib struct{}

// Open reports errors.ErrUnsupported: the library runs on Android only.
func Open(string) (*Lib, error) { return nil, errors.ErrUnsupported }

// Parse reports ErrNotLoaded.
func (x *Lib) Parse(string) error { return ErrNotLoaded }

// Run reports ErrNotLoaded.
func (x *Lib) Run(string) error { return ErrNotLoaded }

// Retain reports ErrNotLoaded.
func (x *Lib) Retain(...string) error { return ErrNotLoaded }

// SetTunFD reports ErrNotLoaded.
func (x *Lib) SetTunFD(string, int) error { return ErrNotLoaded }

// Collect reports ErrNotLoaded.
func (x *Lib) Collect() (map[string]string, error) { return nil, ErrNotLoaded }
