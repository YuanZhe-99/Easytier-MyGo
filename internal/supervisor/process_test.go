package supervisor

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCoreLogBatchBoundaries compares each batch with the same input delivered one line at a time.
func TestCoreLogBatchBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		max    int64
		filter logFilter
		chunks []string
	}{
		{"continuations", 256, errorsOnly, []string{"first\n2026-01-01T00:00:00Z  INFO skip\n  con", "tinued\nsecond\r\nthird\npartial"}},
		{"redaction", 64, (&tailscale{}).logFilter(), []string{"first\nhttps://example.invalid/a/", "private\nsecond\nthird\nlast"}},
		{"trim", 12, errorsOnly, []string{"old\n", "one\ntwo\nthree\na\nb\nc\nd\ne\n"}},
		{"oversized", 8, errorsOnly, []string{"a\nb\n1234567\nc\nd\n123456789\ne\nf\n", "123456789", "tail"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			open := func() *coreLog {
				w, err := newCoreLogWith(filepath.Join(t.TempDir(), "core.log"), tc.max, tc.filter)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = w.Close() })
				return w
			}
			batch, single := open(), open()
			check := func() {
				t.Helper()
				got, err := os.ReadFile(batch.path)
				if err != nil {
					t.Fatal(err)
				}
				want, err := os.ReadFile(single.path)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != string(want) || int64(len(got)) > tc.max || strings.Contains(string(got), "private") {
					t.Fatalf("batch = %q, single = %q, cap = %d", got, want, tc.max)
				}
			}
			for _, chunk := range tc.chunks {
				if n, err := batch.Write([]byte(chunk)); n != len(chunk) || err != nil {
					t.Fatalf("Write = %d, %v", n, err)
				}
				for line := range strings.SplitAfterSeq(chunk, "\n") {
					if _, err := single.Write([]byte(line)); err != nil {
						t.Fatal(err)
					}
				}
				check()
			}
			for _, w := range []*coreLog{batch, single} {
				if err := w.Close(); err != nil {
					t.Fatal(err)
				}
			}
			check()
			if n, err := batch.Write([]byte("late\n")); n != 0 || !errors.Is(err, os.ErrClosed) {
				t.Fatalf("Write after Close = %d, %v", n, err)
			}
		})
	}
}

// countingLogFile counts physical Write calls and can simulate a failed append.
type countingLogFile struct {
	*os.File
	writes    int
	failAfter int
}

// Write records each attempt before forwarding the data to the temporary file.
func (f *countingLogFile) Write(p []byte) (int, error) {
	f.writes++
	if f.failAfter >= 0 && f.failAfter < len(p) {
		n, err := f.File.Write(p[:f.failAfter])
		if err != nil {
			return n, err
		}
		return n, io.ErrShortWrite
	}
	return f.File.Write(p)
}

// TestCoreLogBatchWrites checks synchronous output and propagation of file errors.
func TestCoreLogBatchWrites(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "core")
	if err != nil {
		t.Fatal(err)
	}
	file := &countingLogFile{File: f, failAfter: -1}
	w := &coreLog{f: file, max: 4096, filter: errorsOnly}
	defer w.Close()
	input := strings.Repeat("line\n", 100)
	if n, err := w.Write([]byte(input)); n != len(input) || err != nil || file.writes != 1 {
		t.Fatalf("Write = %d, %v, file writes = %d", n, err, file.writes)
	}
	if got, err := os.ReadFile(f.Name()); err != nil || string(got) != input {
		t.Fatalf("before Close = %q, %v", got, err)
	}
	file.failAfter = 2
	if n, err := w.Write([]byte("a\nb\nc\n")); n != 0 || !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("failed Write = %d, %v", n, err)
	}
	file.failAfter = -1
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(f.Name()); err != nil || string(got) != input+"a\nb\nc\n" {
		t.Fatalf("after short write and Close = %q, %v", got, err)
	}
}

// TestCoreLogShortWriteRecovery tests every byte boundary in filtered output.
func TestCoreLogShortWriteRecovery(t *testing.T) {
	const input = "a\n2026-01-01T00:00:00Z  INFO omitted\n  continuation\nsecond\nthird\npartial"
	const complete = "a\nsecond\nthird\n"
	for offset := range len(complete) {
		f, err := os.CreateTemp(t.TempDir(), "log")
		if err != nil {
			t.Fatal(err)
		}
		file := &countingLogFile{File: f, failAfter: offset}
		w := &coreLog{f: file, max: 4096, filter: errorsOnly}
		t.Cleanup(func() { _ = w.Close() })
		if _, err := w.Write([]byte(input)); !errors.Is(err, io.ErrShortWrite) {
			t.Fatal("expected a short write")
		}
		file.failAfter = -1
		want := complete + "partial"
		if offset%2 == 0 {
			if _, err := w.Write([]byte(" suffix\n")); err != nil {
				t.Fatal(err)
			}
			want += " suffix\n"
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(f.Name()); err != nil || string(data) != want {
			t.Fatalf("incorrect log after recovering at byte %d", offset)
		}
	}
}

// TestCoreLogInterruptedRotation checks both a partially rewritten tail and a redacted record.
func TestCoreLogInterruptedRotation(t *testing.T) {
	for _, tc := range []struct {
		max            int64
		base, incoming string
		filter         logFilter
	}{
		{16, "abc\ndef\nghi\njkl\n", "next\n", errorsOnly},
		{8, "a\n", "123456789\n", errorsOnly},
		{128, "base\n", "https://example.invalid/a/private\nnext\n", (&tailscale{}).logFilter()},
	} {
		run := func(interrupt bool) string {
			t.Helper()
			f, err := os.CreateTemp(t.TempDir(), "log")
			if err != nil {
				t.Fatal(err)
			}
			file := &countingLogFile{File: f, failAfter: -1}
			w := &coreLog{f: file, max: tc.max, filter: tc.filter}
			defer w.Close()
			if _, err := w.Write([]byte(tc.base)); err != nil {
				t.Fatal(err)
			}
			if interrupt {
				file.failAfter = 1
			}
			if _, err := w.Write([]byte(tc.incoming)); errors.Is(err, io.ErrShortWrite) != interrupt {
				t.Fatal("unexpected write result", err)
			}
			file.failAfter = -1
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(f.Name())
			if err != nil || int64(len(data)) > tc.max || strings.Contains(string(data), "private") {
				t.Fatal("invalid bounded log", err)
			}
			return string(data)
		}
		if run(true) != run(false) {
			t.Fatal("rotation changed after short write")
		}
	}
}

// TestCoreLogCloseError reports a failed final flush while still closing the file.
func TestCoreLogCloseError(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}
	w := &coreLog{f: &countingLogFile{File: f, failAfter: 1}, max: 32, filter: errorsOnly}
	defer w.Close()
	if _, err := w.Write([]byte("unfinished")); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(w.Close(), io.ErrShortWrite) || w.Close() != nil {
		t.Fatal("missing final flush error or non-idempotent close")
	}
}

func TestCoreLogFiltersInfoAndCapsSize(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "core.log")
	// Legacy backup file is removed on open.
	if err := os.WriteFile(p+".1", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	w, err := newCoreLog(p, 200)
	if err != nil {
		t.Fatal(err)
	}
	sample := strings.Join([]string{
		"2026-11-27T18:17:10.905Z  INFO CORE::CONN: connect error=TunnelError(",
		"    IOError(",
		"        detail",
		"    ),",
		")",
		"2026-11-27T18:17:11.000Z  WARN CORE: warning ignored",
		"2026-11-27T18:17:11.100Z  ERROR CORE::INSTANCE: first real failure",
		"2026-11-27T18:17:11.200Z  ERROR CORE::INSTANCE: second real failure",
		"2026-11-27T18:17:11.300Z  ERROR CORE::INSTANCE: third real failure",
		"",
	}, "\n")
	if _, err := w.Write([]byte(sample)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(p + ".1"); !os.IsNotExist(err) {
		t.Fatalf("unexpected backup file %s.1: err=%v", p, err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 200 {
		t.Fatalf("core.log size = %d, exceeds cap 200", len(data))
	}
	text := string(data)
	if strings.Contains(text, "INFO") || strings.Contains(text, "TunnelError") || strings.Contains(text, "WARN") {
		t.Fatalf("non-error lines leaked into core.log:\n%s", text)
	}
	if !strings.Contains(text, "third real failure") {
		t.Fatalf("newest error missing after trim:\n%s", text)
	}
}

func TestCoreLogShrinksOversizedExisting(t *testing.T) {
	p := filepath.Join(t.TempDir(), "core.log")
	old := strings.Repeat("2026-11-27T18:00:00Z  INFO noise line\n", 40) +
		"2026-11-27T18:01:00Z  ERROR kept error\n"
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}

	w, err := newCoreLog(p, 200)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 200 {
		t.Fatalf("shrunk size = %d, exceeds cap 200", len(data))
	}
	text := string(data)
	if strings.Contains(text, "INFO") {
		t.Fatalf("old INFO survived shrink:\n%s", text)
	}
	if !strings.Contains(text, "kept error") {
		t.Fatalf("tail ERROR lost during shrink:\n%s", text)
	}
}
