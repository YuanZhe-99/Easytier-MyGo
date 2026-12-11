package certmanager

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// Administrator approvals (doc/en-us/certificates.md, "Privileged helper").
//
// The privileged helper runs as root/SYSTEM and takes requests from the
// operator (and members of its group on Unix). A certificate that writes to a
// folder of the caller's choice, or runs a command after renewal, would let an
// unprivileged process act as root/SYSTEM, so the helper accepts such a
// certificate only while an administrator has approved exactly those settings
// AND the referenced hook binaries/scripts remain unmodified and
// administrator-controlled. Approvals live in <dir>/approved.json; only
// `easytier-mygo-svc helper approve-cert`, run with administrator rights,
// adds them (Approve). No local API request can.

// approvalsFile holds the approvals, next to jobs.json.
const approvalsFile = "approved.json"

// PendingApprovalTTL bounds how long an approval written by `helper approve-cert`
// remains valid before being bound to a stored job via SetJob. Unclaimed
// approvals older than this expire and are pruned so dormant approvals cannot
// be harvested later.
const PendingApprovalTTL = 15 * time.Minute

// maxApprovedFileSize bounds hashing of a pinned hook executable or script.
const maxApprovedFileSize = 64 << 20

// ErrNeedsApproval refuses a privileged helper's certificate whose folder
// or command an administrator has not approved (or approved differently),
// whose pinned hook binary/script changed, or whose approval expired.
var ErrNeedsApproval = errors.New("a folder of your choice or a command after renewal needs administrator approval in the privileged helper")

// ApprovedFile pins one executable or script file referenced by an approved
// hook to its resolved canonical path and SHA-256 content digest.
type ApprovedFile struct {
	Path     string `json:"path"`
	Resolved string `json:"resolved"`
	SHA256   string `json:"sha256"`
}

// Approval is an administrator's consent to one certificate's privileged
// settings.
type Approval struct {
	JobID string `json:"job_id"`
	// Digest covers every setting the approval is for (privilegedDigest);
	// changing any of them needs a new approval.
	Digest string `json:"digest"`
	// OutDir and Resolved are the folder as given and as it resolved when
	// approved (symbolic links followed): the helper writes only while it
	// still resolves to the same place.
	OutDir   string `json:"out_dir,omitempty"`
	Resolved string `json:"resolved,omitempty"`
	// Command describes the hook for people reading the file.
	Command string `json:"command,omitempty"`
	// Files pins every executable and script referenced by Hook to its
	// resolved path and SHA-256 digest at approval time.
	Files      []ApprovedFile `json:"files,omitempty"`
	ApprovedAt time.Time      `json:"approved_at"`
	// ApprovedBy names who asked for the elevation (uid or SID), when known.
	ApprovedBy string `json:"approved_by,omitempty"`
	// ClaimedAt is when SetJob bound this approval to a stored job (zero
	// while still pending).
	ClaimedAt time.Time `json:"claimed_at,omitzero"`
}

// checkHookFileSecurity verifies that a hook executable or script file cannot
// be tampered with by unprivileged users. When running elevated (real helper
// or `helper approve-cert`), full OS admin-only ownership/ACL verification is
// enforced; in unprivileged unit tests, group/world-write and symlinks are
// still rejected. Tests may swap this variable to exercise strict mode.
var checkHookFileSecurity = defaultHookFileSecurity

func defaultHookFileSecurity(path string) error {
	if Elevated() {
		return fsutil.VerifyAdminOnlyPath(path, false)
	}
	return fsutil.VerifyNonWorldOrGroupWritable(path)
}

// NeedsApproval reports whether a job uses what the privileged helper
// allows only with an administrator's approval: its own folder or a
// command after renewal.
func NeedsApproval(j Job) bool { return j.OutDir != "" || j.Hook.Enabled }

// privilegedDigest is a hash of the settings an approval covers: where the
// files go, their names and permissions, and the command.
func privilegedDigest(j Job) string {
	data, _ := json.Marshal(struct {
		ID, OutDir, CertFile, FullchainFile, KeyFile, CertMode, KeyMode string
		Hook                                                            Hook
	}{j.ID, j.OutDir, j.CertFile, j.FullchainFile, j.KeyFile, j.CertMode, j.KeyMode, j.Hook})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// resolveDir is a folder with its symbolic links and Windows NTFS junctions
// followed. A folder that does not exist yet resolves through its nearest
// existing parent.
func resolveDir(dir string) (string, error) {
	dir = filepath.Clean(dir)
	var rest []string
	for {
		r, err := fsutil.ResolveRealPath(dir)
		if err == nil {
			return filepath.Join(append([]string{r}, rest...)...), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", err
		}
		rest = append([]string{filepath.Base(dir)}, rest...)
		dir = parent
	}
}

// Approve records an administrator's approval of a job's folder, file
// names, permissions, command, and the SHA-256 digests of every executable or
// script referenced by the command, replacing any earlier approval for its ID.
// Inputs: dir is the privileged helper's certificate directory
// (<state>/certs); by names who asked (uid or SID, may be empty).
// Returns: the approval written; an error for an invalid job, one that needs
// no approval, or a hook referencing a relative, missing, or user-writable script.
// Side effects: writes <dir>/approved.json (0600). Callers must run with
// administrator rights: this is the only way approvals are added.
func Approve(dir string, j Job, by string, now time.Time) (Approval, error) {
	if err := j.validate(); err != nil {
		return Approval{}, err
	}
	if !NeedsApproval(j) {
		return Approval{}, errors.New("this certificate uses neither its own folder nor a command; it needs no approval")
	}
	a := Approval{JobID: j.ID, Digest: privilegedDigest(j), OutDir: j.OutDir, ApprovedAt: now.UTC(), ApprovedBy: by}
	if j.OutDir != "" {
		r, err := resolveDir(j.OutDir)
		if err != nil {
			return Approval{}, fmt.Errorf("the folder %s: %w", j.OutDir, err)
		}
		a.Resolved = r
	}
	if j.Hook.Enabled {
		a.Command = j.Hook.Command
		if len(j.Hook.Args) > 0 {
			a.Command = fmt.Sprintf("%q", j.Hook.Args)
		}
		files, outDir := j.files(filepath.Join(dir, "out"))
		vars := HookVars{CertPath: files.Cert, KeyPath: files.Key, FullchainPath: files.Fullchain, OutDir: outDir}
		pinned, err := pinHookFiles(j.Hook, vars)
		if err != nil {
			return Approval{}, fmt.Errorf("hook security check: %w", err)
		}
		a.Files = pinned
	}
	list, err := readApprovals(dir)
	if err != nil {
		return Approval{}, err
	}
	list = pruneExpiredApprovals(list, now)
	list = slices.DeleteFunc(list, func(o Approval) bool { return o.JobID == j.ID })
	list = append(list, a)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Approval{}, err
	}
	return a, fsutil.WriteJSON(filepath.Join(dir, approvalsFile), list)
}

// RevokeApproval removes the stored administrator approval for jobID (if any).
// Inputs: dir is <helper state>/certs; jobID is the job ID to revoke.
// Returns: true if an approval existed and was removed.
// Side effects: rewrites <dir>/approved.json.
func RevokeApproval(dir, jobID string) (bool, error) {
	if jobID == "" {
		return false, errors.New("job ID is empty")
	}
	list, err := readApprovals(dir)
	if err != nil {
		return false, err
	}
	n := len(list)
	list = slices.DeleteFunc(list, func(a Approval) bool { return a.JobID == jobID })
	if len(list) == n {
		return false, nil
	}
	return true, fsutil.WriteJSON(filepath.Join(dir, approvalsFile), list)
}

// readApprovals loads the approvals; a missing file is an empty list.
func readApprovals(dir string) ([]Approval, error) {
	var list []Approval
	if _, err := fsutil.ReadJSON(filepath.Join(dir, approvalsFile), &list); err != nil {
		return nil, fmt.Errorf("certificate approvals: %w", err)
	}
	return list, nil
}

// pruneExpiredApprovals removes unclaimed approvals older than PendingApprovalTTL.
func pruneExpiredApprovals(list []Approval, now time.Time) []Approval {
	return slices.DeleteFunc(list, func(a Approval) bool {
		return a.ClaimedAt.IsZero() && !a.ApprovedAt.IsZero() && now.Sub(a.ApprovedAt) > PendingApprovalTTL
	})
}

// claimApproval verifies j's approval and marks it claimed if it was pending.
// Returns: ErrNeedsApproval if no valid, unexpired approval matches j.
func (m *Manager) claimApproval(j Job) error {
	now := m.opts.Now()
	list, err := readApprovals(m.opts.Dir)
	if err != nil {
		return err
	}
	before := len(list)
	list = pruneExpiredApprovals(list, now)
	pruned := len(list) != before
	i := slices.IndexFunc(list, func(a Approval) bool { return a.JobID == j.ID })
	if i < 0 {
		if pruned {
			_ = fsutil.WriteJSON(filepath.Join(m.opts.Dir, approvalsFile), list)
		}
		return ErrNeedsApproval
	}
	if err := m.verifyApprovalRecord(j, list[i], now, true); err != nil {
		if pruned {
			_ = fsutil.WriteJSON(filepath.Join(m.opts.Dir, approvalsFile), list)
		}
		return err
	}
	if list[i].ClaimedAt.IsZero() || pruned {
		if list[i].ClaimedAt.IsZero() {
			list[i].ClaimedAt = now.UTC()
		}
		if err := fsutil.WriteJSON(filepath.Join(m.opts.Dir, approvalsFile), list); err != nil {
			return err
		}
	}
	return nil
}

// approved checks a job against the approvals: one exists for its ID, it
// covers exactly the job's privileged settings, the folder still resolves
// where it did when approved, and every pinned hook executable/script is
// unmodified and administrator-controlled.
// Returns: the matching Approval (with Resolved) when the job may proceed.
func (m *Manager) approved(j Job) (Approval, error) {
	now := m.opts.Now()
	list, err := readApprovals(m.opts.Dir)
	if err != nil {
		return Approval{}, err
	}
	i := slices.IndexFunc(list, func(a Approval) bool { return a.JobID == j.ID })
	if i < 0 {
		return Approval{}, ErrNeedsApproval
	}
	if err := m.verifyApprovalRecord(j, list[i], now, false); err != nil {
		return Approval{}, err
	}
	return list[i], nil
}

func (m *Manager) verifyApprovalRecord(j Job, a Approval, now time.Time, claiming bool) error {
	if a.Digest != privilegedDigest(j) {
		return ErrNeedsApproval
	}
	if claiming && a.ClaimedAt.IsZero() && !a.ApprovedAt.IsZero() && now.Sub(a.ApprovedAt) > PendingApprovalTTL {
		return fmt.Errorf("%w: the approval expired before the certificate was saved", ErrNeedsApproval)
	}
	if j.OutDir != "" {
		r, err := resolveDir(j.OutDir)
		if err != nil || r != a.Resolved {
			return fmt.Errorf("%w: the folder %s no longer leads where it did when it was approved", ErrNeedsApproval, j.OutDir)
		}
	}
	if j.Hook.Enabled {
		files, outDir := j.files(m.path("out"))
		vars := HookVars{CertPath: files.Cert, KeyPath: files.Key, FullchainPath: files.Fullchain, OutDir: outDir}
		if err := verifyPinnedHookFiles(j.Hook, vars, a.Files); err != nil {
			return fmt.Errorf("%w: %v", ErrNeedsApproval, err)
		}
	}
	return nil
}

// dropApproval forgets a removed or downgraded job's approval.
func (m *Manager) dropApproval(id string) {
	list, err := readApprovals(m.opts.Dir)
	if err != nil {
		return
	}
	n := len(list)
	list = slices.DeleteFunc(list, func(a Approval) bool { return a.JobID == id })
	if len(list) != n {
		if err := fsutil.WriteJSON(filepath.Join(m.opts.Dir, approvalsFile), list); err != nil {
			m.opts.Logf("certificates: approvals: %v", err)
		}
	}
}

// pinHookFiles extracts all executable and script file paths referenced by h,
// validates their ownership/permissions, and computes their SHA-256 digests.
func pinHookFiles(h Hook, vars HookVars) ([]ApprovedFile, error) {
	targets, err := extractHookFileTargets(h, vars)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, nil
	}
	pinned := make([]ApprovedFile, 0, len(targets))
	seen := map[string]bool{}
	for _, p := range targets {
		resolved, err := fsutil.ResolveRealPath(p)
		if err != nil {
			return nil, fmt.Errorf("referenced hook file %s must exist when approved: %w", p, err)
		}
		if seen[resolved] {
			continue
		}
		seen[resolved] = true
		if err := checkHookFileSecurity(resolved); err != nil {
			return nil, fmt.Errorf("referenced hook file %s is not restricted to administrators: %w", p, err)
		}
		data, err := fsutil.ReadRegularFileLimited(resolved, maxApprovedFileSize)
		if err != nil {
			return nil, fmt.Errorf("read hook file %s: %w", p, err)
		}
		sum := sha256.Sum256(data)
		pinned = append(pinned, ApprovedFile{
			Path:     p,
			Resolved: resolved,
			SHA256:   hex.EncodeToString(sum[:]),
		})
	}
	return pinned, nil
}

// verifyPinnedHookFiles checks that every file currently referenced by h was
// pinned at approval time, still resolves to the exact approved canonical path,
// still passes administrator-only path verification, and has an identical SHA-256.
func verifyPinnedHookFiles(h Hook, vars HookVars, pinned []ApprovedFile) error {
	currentTargets, err := extractHookFileTargets(h, vars)
	if err != nil {
		return err
	}
	byPath := make(map[string]ApprovedFile, len(pinned))
	byResolved := make(map[string]ApprovedFile, len(pinned))
	for _, af := range pinned {
		byPath[af.Path] = af
		byResolved[af.Resolved] = af
	}
	// Ensure every target currently referenced by the hook was pinned (blocks
	// legacy unpinned approvals or newly created files matching the command).
	for _, t := range currentTargets {
		resolved, err := fsutil.ResolveRealPath(t)
		if err != nil {
			return fmt.Errorf("hook file %s is no longer readable: %w", t, err)
		}
		if _, ok := byPath[t]; !ok {
			if _, ok2 := byResolved[resolved]; !ok2 {
				return fmt.Errorf("hook file %s is not covered by the current approval", t)
			}
		}
	}
	// Verify every pinned file is still intact, un-redirected, and admin-controlled.
	for _, af := range pinned {
		resolved, err := fsutil.ResolveRealPath(af.Path)
		if err != nil {
			return fmt.Errorf("hook file %s is missing or unreadable: %w", af.Path, err)
		}
		if resolved != af.Resolved {
			return fmt.Errorf("hook file %s now resolves to %s instead of approved %s", af.Path, resolved, af.Resolved)
		}
		if err := checkHookFileSecurity(resolved); err != nil {
			return fmt.Errorf("hook file %s is no longer restricted to administrators: %w", af.Path, err)
		}
		data, err := fsutil.ReadRegularFileLimited(resolved, maxApprovedFileSize)
		if err != nil {
			return fmt.Errorf("read hook file %s: %w", af.Path, err)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != af.SHA256 {
			return fmt.Errorf("hook file %s was modified since approval", af.Path)
		}
	}
	return nil
}

// extractHookFileTargets parses h (after placeholder expansion) and returns
// the absolute paths of all executables and scripts the hook will execute.
// Relative executable/script paths are rejected so CWD tricks cannot work.
func extractHookFileTargets(h Hook, vars HookVars) ([]string, error) {
	r := vars.replacer()
	certOutputs := map[string]bool{}
	for _, p := range []string{vars.CertPath, vars.KeyPath, vars.FullchainPath, vars.OutDir} {
		if p != "" {
			certOutputs[filepath.Clean(p)] = true
		}
	}
	var targets []string
	addTarget := func(p string) {
		p = filepath.Clean(p)
		if certOutputs[p] {
			return
		}
		if !slices.Contains(targets, p) {
			targets = append(targets, p)
		}
	}

	if len(h.Args) > 0 {
		expanded := make([]string, len(h.Args))
		for i, a := range h.Args {
			expanded[i] = r.Replace(a)
		}
		prog, err := resolveHookProgram(expanded[0])
		if err != nil {
			return nil, err
		}
		if prog != "" {
			addTarget(prog)
		}
		if err := collectScriptArgs(expanded[0], expanded[1:], certOutputs, addTarget); err != nil {
			return nil, err
		}
		return targets, nil
	}

	line := r.Replace(h.Command)
	segments := splitShellSegments(line)
	for _, seg := range segments {
		if len(seg) == 0 {
			continue
		}
		// Skip leading VAR=val environment assignments on POSIX shells.
		idx := 0
		for idx < len(seg) && isShellEnvAssign(seg[idx]) {
			idx++
		}
		if idx >= len(seg) {
			continue
		}
		cmdWord := seg[idx]
		if !isShellBuiltin(cmdWord) {
			prog, err := resolveHookProgram(cmdWord)
			if err != nil {
				return nil, err
			}
			if prog != "" {
				addTarget(prog)
			}
		}
		if err := collectScriptArgs(cmdWord, seg[idx+1:], certOutputs, addTarget); err != nil {
			return nil, err
		}
	}
	return targets, nil
}

// resolveHookProgram resolves a command name or explicit path to an absolute
// file path. Relative paths (like ./script.sh or ../bin/foo) are refused.
func resolveHookProgram(word string) (string, error) {
	if word == "" {
		return "", nil
	}
	if strings.ContainsAny(word, `/\`) {
		if !filepath.IsAbs(word) {
			return "", fmt.Errorf("relative executable path %q is not allowed in the privileged helper; use an absolute path", word)
		}
		return filepath.Clean(word), nil
	}
	// Bare command name: look in trusted OS directories first.
	if p, err := fsutil.SystemBin(word); err == nil {
		return p, nil
	}
	// Fall back to TrustedPATH directories (e.g. /usr/local/bin on Unix).
	for _, dir := range filepath.SplitList(fsutil.TrustedPATH()) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, word)
		if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(cand), ".exe") {
			if fi, err := os.Stat(cand + ".exe"); err == nil && fi.Mode().IsRegular() {
				return cand + ".exe", nil
			}
		}
		if fi, err := os.Stat(cand); err == nil && fi.Mode().IsRegular() {
			return cand, nil
		}
	}
	// Allow admin-installed tools outside TrustedPATH (e.g. C:\Program Files\Caddy\caddy.exe)
	// when resolvable; checkHookFileSecurity will reject any user-writable location.
	if found, err := exec.LookPath(word); err == nil && filepath.IsAbs(found) {
		return filepath.Clean(found), nil
	}
	return "", nil
}

// collectScriptArgs inspects command arguments for script or executable file
// paths (handling interpreter invocations, -File/-f flags, and explicit script paths).
func collectScriptArgs(cmdWord string, args []string, certOutputs map[string]bool, add func(string)) error {
	interp := isInterpreter(cmdWord)
	expectFileNext := false
	skipRedirectNext := false
	for _, tok := range args {
		if skipRedirectNext {
			skipRedirectNext = false
			continue
		}
		if isRedirectToken(tok) {
			if tok == ">" || tok == ">>" || tok == "1>" || tok == "2>" || tok == "&>" || tok == "<" {
				skipRedirectNext = true
			}
			continue
		}
		lower := strings.ToLower(tok)
		if lower == "-file" || lower == "-f" || lower == "--file" || lower == "-script" {
			expectFileNext = true
			continue
		}
		val := tok
		hasFlagValue := false
		if strings.HasPrefix(tok, "-") {
			if eq := strings.IndexByte(tok, '='); eq > 0 {
				val = tok[eq+1:]
				hasFlagValue = true
			} else {
				continue
			}
		}
		if val == "" {
			expectFileNext = false
			continue
		}
		clean := filepath.Clean(val)
		if certOutputs[clean] {
			expectFileNext = false
			continue
		}
		if strings.HasPrefix(val, "./") || strings.HasPrefix(val, "../") || strings.HasPrefix(val, `.\`) || strings.HasPrefix(val, `..\`) {
			if expectFileNext || interp || hasScriptExt(val) {
				return fmt.Errorf("relative script path %q is not allowed in the privileged helper; use an absolute path", val)
			}
		}
		if expectFileNext {
			expectFileNext = false
			if !filepath.IsAbs(val) {
				return fmt.Errorf("relative script path %q is not allowed in the privileged helper; use an absolute path", val)
			}
			add(clean)
			continue
		}
		if filepath.IsAbs(val) {
			if hasScriptExt(val) {
				add(clean)
				continue
			}
			if fi, err := os.Stat(clean); err == nil && fi.Mode().IsRegular() {
				if interp || (!hasFlagValue && runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 != 0) {
					add(clean)
				}
			}
		}
	}
	return nil
}

// splitShellSegments splits a shell command line into tokens grouped by
// command separators (; && || | & newline), respecting single and double quotes.
func splitShellSegments(line string) [][]string {
	var segs [][]string
	var cur []string
	var tok strings.Builder
	inTok := false
	flushTok := func() {
		if inTok {
			cur = append(cur, tok.String())
			tok.Reset()
			inTok = false
		}
	}
	flushSeg := func() {
		flushTok()
		if len(cur) > 0 {
			segs = append(segs, cur)
			cur = nil
		}
	}
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			if quote == '"' && c == '\\' && runtime.GOOS != "windows" && i+1 < len(line) {
				i++
				tok.WriteByte(line[i])
				continue
			}
			tok.WriteByte(c)
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			inTok = true
		case ' ', '\t', '\r':
			flushTok()
		case '\n', ';':
			flushSeg()
		case '|', '&':
			if i+1 < len(line) && line[i+1] == c {
				i++
			}
			flushSeg()
		case '>', '<':
			flushTok()
			if i+1 < len(line) && line[i+1] == c {
				cur = append(cur, string([]byte{c, c}))
				i++
			} else {
				cur = append(cur, string(c))
			}
		case '\\':
			if runtime.GOOS != "windows" && i+1 < len(line) {
				i++
				tok.WriteByte(line[i])
				inTok = true
			} else {
				tok.WriteByte(c)
				inTok = true
			}
		default:
			tok.WriteByte(c)
			inTok = true
		}
	}
	flushSeg()
	return segs
}

func isShellEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9' && i > 0) || c == '_') {
			return false
		}
	}
	return true
}

func isRedirectToken(tok string) bool {
	return strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "<") ||
		strings.HasPrefix(tok, "1>") || strings.HasPrefix(tok, "2>") || strings.HasPrefix(tok, "&>")
}

func isShellBuiltin(word string) bool {
	switch strings.ToLower(filepath.Base(word)) {
	case "echo", "printf", "true", "false", "test", "[", ":", "cd", "export", "set", "unset",
		"exit", "return", "shift", "umask", "wait", "exec", "eval", "read", "rem", "if", "for",
		"call", "type", "mkdir", "md", "copy", "del", "move", "dir", "cls", "ver", "setlocal", "endlocal":
		return true
	}
	return false
}

func isInterpreter(word string) bool {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(word), ".exe"))
	switch base {
	case "sh", "bash", "zsh", "dash", "ksh", "fish", "csh", "tcsh",
		"python", "python3", "perl", "ruby", "node", "deno", "bun", "php", "lua", "awk",
		"powershell", "pwsh", "cmd", "cscript", "wscript", "env", "source", ".":
		return true
	}
	return false
}

func hasScriptExt(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".sh", ".bash", ".zsh", ".ksh", ".csh", ".fish",
		".py", ".pl", ".rb", ".js", ".mjs", ".cjs", ".ts", ".lua", ".php",
		".ps1", ".psm1", ".psd1", ".bat", ".cmd", ".vbs", ".vbe", ".wsf", ".wsh",
		".exe", ".com", ".msi", ".dll", ".scr", ".pif":
		return true
	}
	return false
}
