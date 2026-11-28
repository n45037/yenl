package runner

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// captureStdout runs fn with os.Stdout pointed at a pipe and returns what was
// written to it.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()

	done := make(chan string)
	go func() {
		var buf bytes.Buffer
		io.Copy(&buf, r) // drains while fn runs, so big output can't block it
		done <- buf.String()
	}()

	fn()
	w.Close()
	return <-done
}

const sampleDoc = "my_var: abcd\nher_var99: 1209423\n\nmy_array:\n  - val1\n  - val2\n"
const sampleWant = "MY_VAR=\"abcd\"\nHER_VAR99=\"1209423\"\nMY_ARRAY=\"val1,val2\"\n"

func TestRun_File(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.yaml")
	writeFile(t, in, sampleDoc)

	// the output does not depend on how the input is chunked
	for _, size := range []uint{1, 2, 7, 64 * 1024} {
		out := filepath.Join(dir, ".env")
		if err := Run(in, out, size); err != nil {
			t.Fatalf("chunk size %d: %v", size, err)
		}
		if got := readFile(t, out); got != sampleWant {
			t.Fatalf("chunk size %d\ngot:\n%s\nwant:\n%s", size, got, sampleWant)
		}
	}
}

func TestRun_Stdout(t *testing.T) {
	in := filepath.Join(t.TempDir(), "in.yaml")
	writeFile(t, in, sampleDoc)

	var err error
	got := captureStdout(t, func() { err = Run(in, "", 4) })
	if err != nil {
		t.Fatal(err)
	}
	if got != sampleWant {
		t.Fatalf("got:\n%s\nwant:\n%s", got, sampleWant)
	}
}

func TestRun_ChunkSizeLimits(t *testing.T) {
	in := filepath.Join(t.TempDir(), "in.yaml")
	writeFile(t, in, "a: 1\n")

	for _, size := range []uint{0, maxChunkSize + 1} {
		err := Run(in, "", size)
		if err == nil || !strings.Contains(err.Error(), "chunk size must be between 1 and") {
			t.Fatalf("size %d: got %v, want a chunk size error", size, err)
		}
	}
}

// The input is opened before the output is created, so a typo in -i must not
// wipe an existing output file.
func TestRun_MissingInputLeavesOutputAlone(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, ".env")
	writeFile(t, out, "keep me")

	err := Run(filepath.Join(dir, "nope.yaml"), out, 1024)
	if err == nil || !strings.Contains(err.Error(), "nope.yaml") {
		t.Fatalf("got %v, want an error naming the input", err)
	}
	if got := readFile(t, out); got != "keep me" {
		t.Fatalf("output was touched: %q", got)
	}
}

func TestRun_ConverterErrorHasLineNumber(t *testing.T) {
	in := filepath.Join(t.TempDir(), "in.yaml")
	writeFile(t, in, "a: 1\nb: |\n  text\n")

	var err error
	captureStdout(t, func() { err = Run(in, "", 4) })
	if err == nil || !strings.Contains(err.Error(), "line 2:") {
		t.Fatalf("got %v, want an error on line 2", err)
	}
}
