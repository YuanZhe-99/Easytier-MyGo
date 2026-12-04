package samehost

import (
	"os"
	"path/filepath"
	"strings"
)

// writeMachine rewrites the stored machine hash (a clone moved elsewhere).
func writeMachine(dir, machine string) error {
	path := filepath.Join(dir, "computer.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	i := strings.Index(string(b), `"machine":`)
	return os.WriteFile(path, []byte(string(b[:i])+`"machine":"`+machine+"\"}\n"), 0o600)
}
