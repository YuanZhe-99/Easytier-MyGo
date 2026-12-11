package daemon

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/pelletier/go-toml/v2"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
)

// helperUnsafeKeys are configuration keys a core running as root/SYSTEM must
// never take from a user's document: they name host files, directories, or
// kernel namespaces the core would access with elevated privileges.
var helperUnsafeKeys = map[string]bool{
	"credential_file": true,
	"file_logger":     true,
	"netns":           true,
}

// checkHelperSafety refuses documents with path-valued or privileged-host
// options when the daemon is the privileged helper.
// Returns: nil only for a parseable TOML document containing no forbidden keys,
// unsafe rpc_portal targets, invalid tld_dns_zone values, or unsafe dev_name values.
// Notes: fails closed on TOML parse errors so parser-differential documents can
// never bypass the check and reach easytier-core.
func checkHelperSafety(text string) error {
	var doc map[string]any
	if err := toml.Unmarshal([]byte(text), &doc); err != nil {
		return fmt.Errorf("configuration cannot be validated for the privileged helper: %w", err)
	}
	if err := walkHelperSafety(doc, ""); err != nil {
		return err
	}
	return nil
}

// walkHelperSafety recursively inspects every table and array-of-tables in doc.
func walkHelperSafety(v any, prefix string) error {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			lower := strings.ToLower(k)
			full := k
			if prefix != "" {
				full = prefix + "." + k
			}
			if helperUnsafeKeys[lower] {
				return fmt.Errorf("%q is not supported for networks run by the privileged helper: it would let the core access host files or namespaces as administrator", full)
			}
			if lower == "rpc_portal" {
				if s, ok := val.(string); ok {
					trimmed := strings.TrimSpace(strings.ToLower(s))
					if strings.HasPrefix(trimmed, "unix:") || strings.ContainsAny(trimmed, `/\`) {
						return fmt.Errorf("%q cannot use a filesystem path in the privileged helper", full)
					}
				}
			}
			if lower == "tld_dns_zone" {
				if s, ok := val.(string); ok {
					z := strings.TrimSuffix(strings.TrimSpace(s), ".")
					if z != "" && !dnsmanager.ValidZone(z) {
						return fmt.Errorf("%q must be a valid DNS zone name", full)
					}
				}
			}
			if lower == "dev_name" {
				if s, ok := val.(string); ok && s != "" {
					if err := checkDevName(s); err != nil {
						return fmt.Errorf("%q: %w", full, err)
					}
				}
			}
			if err := walkHelperSafety(val, full); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range x {
			if err := walkHelperSafety(item, prefix); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkDevName rejects path traversal, separators, and control characters in dev_name.
func checkDevName(name string) error {
	if len(name) > 64 || strings.Contains(name, "..") || strings.ContainsAny(name, `/\:`) {
		return fmt.Errorf("invalid device name %q", name)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return fmt.Errorf("device name must not contain control characters")
		}
	}
	return nil
}
