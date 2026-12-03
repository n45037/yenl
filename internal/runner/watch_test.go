package runner

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testInterval = 5 * time.Millisecond
	testTimeout  = 5 * time.Second
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard) // watch mode logs a lot, keep test output clean
	os.Exit(m.Run())
}

// stamp gives every write a different mtime, whatever the filesystem's clock
// granularity is.
var stamp atomic.Int64

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := time.Unix(1_700_000_000+stamp.Add(1), 0)
	if err := os.Chtimes(path, ts, ts); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// startWatch runs fn in the background and returns a stop func that cancels it
// and returns what fn returned.
func startWatch(t *testing.T, fn func(ctx context.Context) error) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- fn(ctx) }()

	var once bool
	var res error
	stop = func() error {
		if once {
			return res
		}
		once = true
		cancel()
		select {
		case res = <-done:
		case <-time.After(testTimeout):
			t.Fatal("watcher did not stop after cancel")
		}
		return res
	}
	t.Cleanup(func() { stop() })
	return stop
}

func TestWatch_RunsOnStartAndOnChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in.yaml")
	writeFile(t, path, "a: 1\n")

	var calls atomic.Int32
	stop := startWatch(t, func(ctx context.Context) error {
		return poll(ctx, path, testInterval, func() error { calls.Add(1); return nil })
	})

	waitFor(t, "initial run", func() bool { return calls.Load() == 1 })

	writeFile(t, path, "a: 22\n")
	waitFor(t, "second run", func() bool { return calls.Load() == 2 })

	// same size, only the mtime moves
	writeFile(t, path, "a: 33\n")
	waitFor(t, "third run", func() bool { return calls.Load() == 3 })

	if err := stop(); err != nil {
		t.Fatalf("got %v, want nil on cancel", err)
	}
}

func TestWatch_UnchangedFileDoesNotRerun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in.yaml")
	writeFile(t, path, "a: 1\n")

	var calls atomic.Int32
	stop := startWatch(t, func(ctx context.Context) error {
		return poll(ctx, path, testInterval, func() error { calls.Add(1); return nil })
	})
	waitFor(t, "initial run", func() bool { return calls.Load() == 1 })

	time.Sleep(20 * testInterval) // plenty of ticks, nothing changed
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("update ran %d times, want 1", got)
	}
}

func TestWatch_MissingInputFailsFast(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.yaml")
	called := false
	err := poll(context.Background(), path, testInterval, func() error { called = true; return nil })
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got %v, want a not-exist error", err)
	}
	if called {
		t.Fatal("update must not run for a missing input")
	}
}

func TestWatch_UpdateErrorDoesNotStopIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in.yaml")
	writeFile(t, path, "a: 1\n")

	var calls atomic.Int32
	stop := startWatch(t, func(ctx context.Context) error {
		return poll(ctx, path, testInterval, func() error {
			calls.Add(1)
			return errors.New("boom")
		})
	})
	waitFor(t, "initial run", func() bool { return calls.Load() == 1 })

	writeFile(t, path, "a: 22\n")
	waitFor(t, "run after a failed one", func() bool { return calls.Load() == 2 })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestWatch_DeletedThenRecreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in.yaml")
	writeFile(t, path, "a: 1\n")

	var calls atomic.Int32
	stop := startWatch(t, func(ctx context.Context) error {
		return poll(ctx, path, testInterval, func() error { calls.Add(1); return nil })
	})
	waitFor(t, "initial run", func() bool { return calls.Load() == 1 })

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * testInterval)
	if got := calls.Load(); got != 1 {
		t.Fatalf("update ran while the file was missing (%d calls)", got)
	}

	// recreated with the very same content: still worth one more run
	writeFile(t, path, "a: 1\n")
	waitFor(t, "run after the file came back", func() bool { return calls.Load() == 2 })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestWriteAtomic(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, ".env")

	if changed, err := writeAtomic(out, func(w io.Writer) error {
		_, err := io.WriteString(w, "A=\"1\"\n")
		return err
	}); err != nil || !changed {
		t.Fatalf("changed=%v, err=%v", changed, err)
	}
	if got := readFile(t, out); got != "A=\"1\"\n" {
		t.Fatalf("got %q", got)
	}

	// a failing fill leaves the old file alone and no temp files behind
	errFill := errors.New("fill failed")
	_, err := writeAtomic(out, func(w io.Writer) error {
		io.WriteString(w, "PARTIAL")
		return errFill
	})
	if !errors.Is(err, errFill) {
		t.Fatalf("got %v, want %v", err, errFill)
	}
	if got := readFile(t, out); got != "A=\"1\"\n" {
		t.Fatalf("old content was clobbered: %q", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("leftover files in %s: %v", dir, entries)
	}
}

func TestWriteAtomic_Permissions(t *testing.T) {
	out := filepath.Join(t.TempDir(), ".env")
	fill := func(w io.Writer) error { _, err := io.WriteString(w, "x"); return err }

	// new file: 0644
	if _, err := writeAtomic(out, fill); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o644 && !isWindows() {
		t.Fatalf("new file mode %v, want 0644", fi.Mode().Perm())
	}

	// existing file: its mode is kept
	if err := os.Chmod(out, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeAtomic(out, fill); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 && !isWindows() {
		t.Fatalf("existing file mode %v, want 0600", fi.Mode().Perm())
	}
}

func isWindows() bool { return os.PathSeparator == '\\' }

func TestWatch_Validation(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.yaml")
	writeFile(t, in, "a: 1\n")

	tests := []struct {
		name          string
		input, output string
		chunk         uint
		wantErr       string
	}{
		{"no input", "", "", 1024, "needs an input file"},
		{"bad chunk size", in, "", 0, "chunk size"},
		{"input is output", in, in, 1024, "same file"},
		{"missing input", filepath.Join(dir, "nope.yaml"), "", 1024, "no such file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Watch(context.Background(), Options{Input: tt.input, Output: tt.output, ChunkSize: tt.chunk, Interval: testInterval})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("got %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// End to end: real files, real converter, tiny chunks.
func TestWatch_EndToEnd(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.yaml")
	out := filepath.Join(dir, ".env")
	writeFile(t, in, "a: 1\nl:\n  - x\n  - y\n")

	stop := startWatch(t, func(ctx context.Context) error {
		return Watch(ctx, Options{Input: in, Output: out, ChunkSize: 3, Interval: testInterval})
	})

	want := func(s string) func() bool {
		return func() bool { b, _ := os.ReadFile(out); return string(b) == s }
	}
	waitFor(t, "first output", want("A=\"1\"\nL=\"x,y\"\n"))

	writeFile(t, in, "a: 2\nl:\n  - x\n  - y\n  - z\n")
	waitFor(t, "updated output", want("A=\"2\"\nL=\"x,y,z\"\n"))

	// invalid YAML: the old output must stay
	writeFile(t, in, "a: 3\nb: |\n  block\n")
	time.Sleep(20 * testInterval)
	if got := readFile(t, out); got != "A=\"2\"\nL=\"x,y,z\"\n" {
		t.Fatalf("a failed conversion changed the output: %q", got)
	}

	// and it recovers once the file is valid again
	writeFile(t, in, "a: 4\n")
	waitFor(t, "output after recovery", want("A=\"4\"\n"))

	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestYAMLToEnv_Stdout(t *testing.T) {
	in := filepath.Join(t.TempDir(), "in.yaml")
	writeFile(t, in, "a: 1\n")

	var rerr error
	got := captureStdout(t, func() { _, rerr = yamlToEnv(in, "", 1024) })
	if rerr != nil {
		t.Fatal(rerr)
	}
	if got != "A=\"1\"\n" {
		t.Fatalf("got %q", got)
	}
}

func TestWatch_NonPositiveIntervalUsesDefault(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.yaml")
	out := filepath.Join(dir, ".env")
	writeFile(t, in, "a: 1\n")

	// a zero interval would panic in time.NewTicker if it were passed on
	for _, interval := range []time.Duration{0, -time.Second} {
		stop := startWatch(t, func(ctx context.Context) error {
			return Watch(ctx, Options{Input: in, Output: out, ChunkSize: 1024, Interval: interval})
		})
		waitFor(t, "first output", func() bool { b, _ := os.ReadFile(out); return string(b) == "A=\"1\"\n" })
		if err := stop(); err != nil {
			t.Fatalf("interval %v: %v", interval, err)
		}
		os.Remove(out)
	}
}

func TestWriteAtomic_SkipsAWriteThatChangesNothing(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, ".env")
	put := func(s string) func(io.Writer) error {
		return func(w io.Writer) error { _, err := io.WriteString(w, s); return err }
	}

	if changed, err := writeAtomic(out, put("A=1\n")); err != nil || !changed {
		t.Fatalf("first write: changed=%v err=%v", changed, err)
	}
	setMTime(t, out, 1_700_000_000)

	// same content: not written, so the file (and what watches it) is left alone
	if changed, err := writeAtomic(out, put("A=1\n")); err != nil || changed {
		t.Fatalf("same content: changed=%v err=%v", changed, err)
	}
	if fi, _ := os.Stat(out); fi.ModTime().Unix() != 1_700_000_000 {
		t.Fatal("the file was replaced although nothing changed")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("temp file left behind: %v", entries)
	}

	// different content, also of the same length
	if changed, err := writeAtomic(out, put("A=2\n")); err != nil || !changed {
		t.Fatalf("same length, other content: changed=%v err=%v", changed, err)
	}
	if got := readFile(t, out); got != "A=2\n" {
		t.Fatalf("got %q", got)
	}

	// files bigger than one comparison block, with the only difference at the end
	big := strings.Repeat("0123456789abcdef", 8*1024) // 128 KiB
	for _, tc := range []struct {
		content string
		changed bool
	}{
		{big, true}, {big, false}, {big[:len(big)-1] + "X", true}, {big[:len(big)-1] + "X", false}, {big, true}, {big + "\n", true},
	} {
		if changed, err := writeAtomic(out, put(tc.content)); err != nil || changed != tc.changed {
			t.Fatalf("big file: changed=%v err=%v, want changed=%v", changed, err, tc.changed)
		}
	}
	if got := readFile(t, out); got != big+"\n" {
		t.Fatal("big file content is wrong")
	}
}
