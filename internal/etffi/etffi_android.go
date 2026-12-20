//go:build android && cgo

package etffi

/*
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <stdlib.h>
#include <stddef.h>

typedef struct { const char *key; const char *value; } etffi_kv;

static void *etffi_open(const char *path, const char **err) {
	void *h = dlopen(path, RTLD_NOW);
	if (!h) *err = dlerror();
	return h;
}
static void *etffi_sym(void *h, const char *name) { return dlsym(h, name); }
static int etffi_str(void *f, const char *s) { return ((int (*)(const char *))f)(s); }
static int etffi_set_fd(void *f, const char *name, int fd) { return ((int (*)(const char *, int))f)(name, fd); }
static int etffi_retain(void *f, const char **names, size_t n) { return ((int (*)(const char **, size_t))f)(names, n); }
static int etffi_collect(void *f, etffi_kv *out, size_t n) { return ((int (*)(etffi_kv *, size_t))f)(out, n); }
static void etffi_err(void *f, const char **out) { ((void (*)(const char **))f)(out); }
static void etffi_free(void *f, const char *s) { ((void (*)(const char *))f)(s); }
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

// lib holds the library's entry points.
type lib struct {
	parse, run, setFD, retain, collect, errMsg, free unsafe.Pointer
}

var (
	openMu sync.Mutex
	opened *Lib
)

// Open loads the library from path (a bare LibName is found in the app's
// native library folder). Later calls return the same library.
func Open(path string) (*Lib, error) {
	openMu.Lock()
	defer openMu.Unlock()
	if opened != nil {
		return opened, nil
	}
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	var e *C.char
	h := C.etffi_open(p, &e)
	if h == nil {
		return nil, fmt.Errorf("load %s: %s", path, C.GoString(e))
	}
	sym := func(name string) unsafe.Pointer {
		c := C.CString(name)
		defer C.free(unsafe.Pointer(c))
		return C.etffi_sym(h, c)
	}
	l := &lib{parse: sym("parse_config"), run: sym("run_network_instance"), setFD: sym("set_tun_fd"),
		retain: sym("retain_network_instance"), collect: sym("collect_network_infos"),
		errMsg: sym("get_error_msg"), free: sym("free_string")}
	for name, f := range map[string]unsafe.Pointer{"parse_config": l.parse, "run_network_instance": l.run, "set_tun_fd": l.setFD,
		"retain_network_instance": l.retain, "collect_network_infos": l.collect, "get_error_msg": l.errMsg, "free_string": l.free} {
		if f == nil {
			return nil, fmt.Errorf("load %s: no %s", path, name)
		}
	}
	opened = &Lib{l: l}
	return opened, nil
}

// lastError is the library's message for the failed call.
func (l *lib) lastError(op string) error {
	var p *C.char
	C.etffi_err(l.errMsg, &p)
	if p == nil {
		return errors.New(op + " failed")
	}
	defer C.etffi_free(l.free, p)
	return errors.New(C.GoString(p))
}

func (x *Lib) str(f unsafe.Pointer, op, s string) error {
	if x == nil || x.l == nil {
		return ErrNotLoaded
	}
	c := C.CString(s)
	defer C.free(unsafe.Pointer(c))
	if C.etffi_str(f, c) != 0 {
		return x.l.lastError(op)
	}
	return nil
}

// Parse checks a TOML document as the library loads it.
func (x *Lib) Parse(toml string) error {
	if x == nil || x.l == nil {
		return ErrNotLoaded
	}
	return x.str(x.l.parse, "parse", toml)
}

// Run starts the instance the document names.
// Notes: the document holds the network secret; it is never logged.
func (x *Lib) Run(toml string) error {
	if x == nil || x.l == nil {
		return ErrNotLoaded
	}
	return x.str(x.l.run, "run", toml)
}

// Retain stops every instance but the named ones (none: all of them).
func (x *Lib) Retain(names ...string) error {
	if x == nil || x.l == nil {
		return ErrNotLoaded
	}
	cs := make([]*C.char, len(names)+1)
	for i, n := range names {
		cs[i] = C.CString(n)
		defer C.free(unsafe.Pointer(cs[i]))
	}
	if C.etffi_retain(x.l.retain, &cs[0], C.size_t(len(names))) != 0 {
		return x.l.lastError("retain")
	}
	return nil
}

// SetTunFD gives an instance its packet descriptor; the library sets it
// non-blocking and never closes it.
func (x *Lib) SetTunFD(name string, fd int) error {
	if x == nil || x.l == nil {
		return ErrNotLoaded
	}
	c := C.CString(name)
	defer C.free(unsafe.Pointer(c))
	if C.etffi_set_fd(x.l.setFD, c, C.int(fd)) != 0 {
		return x.l.lastError("set_tun_fd")
	}
	return nil
}

// Collect returns each running instance's info as JSON, by name.
// Notes: a full buffer may be truncated. Never return a partial snapshot.
func (x *Lib) Collect() (map[string]string, error) {
	if x == nil || x.l == nil {
		return nil, ErrNotLoaded
	}
	for size := 16; size <= 1<<16; size *= 2 {
		out := make([]C.etffi_kv, size)
		n := int(C.etffi_collect(x.l.collect, &out[0], C.size_t(size)))
		var snapshot map[string]string
		if n >= 0 && n < size {
			snapshot = make(map[string]string, n)
		}
		// Even a failed serialization can leave an allocated prefix.
		for _, kv := range out {
			if kv.key == nil && kv.value == nil {
				break
			}
			if snapshot != nil {
				snapshot[C.GoString(kv.key)] = C.GoString(kv.value)
			}
			if kv.key != nil {
				C.etffi_free(x.l.free, kv.key)
			}
			if kv.value != nil {
				C.etffi_free(x.l.free, kv.value)
			}
		}
		if n < 0 {
			return nil, x.l.lastError("collect")
		}
		if snapshot != nil {
			if len(snapshot) != n {
				return nil, errors.New("inconsistent native network snapshot")
			}
			return snapshot, nil
		}
	}
	return nil, errors.New("native network snapshot too large")
}
