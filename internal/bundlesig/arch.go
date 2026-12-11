package bundlesig

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"fmt"
)

// VerifyExecutablePlatform verifies that data is a native executable matching
// goos and goarch (ELF on Linux, PE on Windows, Mach-O/Fat Mach-O on macOS),
// preventing cross-platform or cross-architecture bundle replay attacks that
// would brick the privileged helper.
// Inputs: data is the raw executable bytes; goos and goarch are target platform.
// Returns: nil only when the binary header matches goos/goarch.
func VerifyExecutablePlatform(data []byte, goos, goarch string) error {
	r := bytes.NewReader(data)
	switch goos {
	case "linux":
		f, err := elf.NewFile(r)
		if err != nil {
			return fmt.Errorf("not a valid Linux ELF executable: %w", err)
		}
		defer f.Close()
		if !matchELFArch(f.Machine, goarch) {
			return fmt.Errorf("ELF architecture %s does not match %s", f.Machine, goarch)
		}
		return nil
	case "windows":
		f, err := pe.NewFile(r)
		if err != nil {
			return fmt.Errorf("not a valid Windows PE executable: %w", err)
		}
		defer f.Close()
		if !matchPEArch(f.Machine, goarch) {
			return fmt.Errorf("PE machine 0x%x does not match %s", f.Machine, goarch)
		}
		return nil
	case "darwin":
		if fat, err := macho.NewFatFile(r); err == nil {
			defer fat.Close()
			for _, arch := range fat.Arches {
				if matchMachOArch(arch.Cpu, goarch) {
					return nil
				}
			}
			return fmt.Errorf("universal Mach-O does not contain architecture %s", goarch)
		}
		r.Reset(data)
		f, err := macho.NewFile(r)
		if err != nil {
			return fmt.Errorf("not a valid macOS Mach-O executable: %w", err)
		}
		defer f.Close()
		if !matchMachOArch(f.Cpu, goarch) {
			return fmt.Errorf("Mach-O CPU %s does not match %s", f.Cpu, goarch)
		}
		return nil
	default:
		return fmt.Errorf("unsupported target OS %q", goos)
	}
}

func matchELFArch(m elf.Machine, goarch string) bool {
	switch goarch {
	case "amd64":
		return m == elf.EM_X86_64
	case "arm64":
		return m == elf.EM_AARCH64
	case "386":
		return m == elf.EM_386
	case "arm":
		return m == elf.EM_ARM
	}
	return false
}

func matchPEArch(m uint16, goarch string) bool {
	switch goarch {
	case "amd64":
		return m == pe.IMAGE_FILE_MACHINE_AMD64
	case "arm64":
		return m == pe.IMAGE_FILE_MACHINE_ARM64
	case "386":
		return m == pe.IMAGE_FILE_MACHINE_I386
	}
	return false
}

func matchMachOArch(c macho.Cpu, goarch string) bool {
	switch goarch {
	case "amd64":
		return c == macho.CpuAmd64
	case "arm64":
		return c == macho.CpuArm64
	}
	return false
}
