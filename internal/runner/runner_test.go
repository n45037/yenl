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

// opts is the common case: YAML in, .env out.
func opts(in, out string, chunk uint) Options {
	return Options{Input: in, Output: out, ChunkSize: chunk}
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
		if err := Run(opts(in, out, size)); err != nil {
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
	got := captureStdout(t, func() { err = Run(opts(in, "", 4)) })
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
		err := Run(opts(in, "", size))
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

	err := Run(opts(filepath.Join(dir, "nope.yaml"), out, 1024))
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
	captureStdout(t, func() { err = Run(opts(in, "", 4)) })
	if err == nil || !strings.Contains(err.Error(), "line 2:") {
		t.Fatalf("got %v, want an error on line 2", err)
	}
}

const cfgYAML = `# service config
name: demo   # keep this comment
port: 8080

db:
  host: localhost
  tags:
    - a
    - b
`

const cfgEnv = "NAME=\"demo\"\nPORT=\"8080\"\nDB_HOST=\"localhost\"\nDB_TAGS=\"a,b\"\n"

func reverse(in, out string) Options {
	return Options{Input: in, Output: out, ChunkSize: 4, Reverse: true}
}

func TestRun_Reverse_Stdout(t *testing.T) {
	in := filepath.Join(t.TempDir(), ".env")
	writeFile(t, in, "A_B=\"1\"\nC=\"x,y\"\nD=\"say \\\"hi\\\"\"\nE=\"a: b\"\n")

	var err error
	got := captureStdout(t, func() { err = Run(reverse(in, "")) })
	if err != nil {
		t.Fatal(err)
	}
	// nothing to learn from, so every "_" is a level and "x,y" is a list
	if want := "a:\n  b: 1\nc:\n  - x\n  - y\nd: say \"hi\"\ne: \"a: b\"\n"; got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// The YAML that is already there is kept and only updated.
func TestRun_Reverse_UpdatesTheOutputInPlace(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, ".env"), filepath.Join(dir, "config.yaml")
	writeFile(t, out, cfgYAML)
	writeFile(t, in, "NAME=\"demo2\"\nPORT=\"8080\"\nDB_HOST=\"localhost\"\nDB_TAGS=\"a,b,c\"\nDB_PORT=\"5432\"\n")

	if err := Run(reverse(in, out)); err != nil {
		t.Fatal(err)
	}
	want := `# service config
name: demo2   # keep this comment
port: 8080

db:
  host: localhost
  tags:
    - a
    - b
    - c
  port: 5432
`
	if got := readFile(t, out); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRun_Reverse_CreatesTheOutput(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, ".env"), filepath.Join(dir, "new.yaml")
	writeFile(t, in, cfgEnv)

	if err := Run(reverse(in, out)); err != nil {
		t.Fatal(err)
	}
	want := "name: demo\nport: 8080\ndb:\n  host: localhost\n  tags:\n    - a\n    - b\n"
	if got := readFile(t, out); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// The point of it all: YAML to .env and back is the same YAML.
func TestRun_RoundTripIsExact(t *testing.T) {
	const sample = "my_var: abcd\nmy_var2: efgh\nher_var99: 1209423\n\nmy_array:\n  - val1\n  - val2\n  - val3\n\nmy_obj:\n  name: an object or smth\n  content: abcdef\n\nmy_obj1:\n"

	for _, chunk := range []uint{1, 5, 64 * 1024} {
		dir := t.TempDir()
		src, dotenv, back := filepath.Join(dir, "src.yaml"), filepath.Join(dir, ".env"), filepath.Join(dir, "back.yaml")
		for _, y := range []string{sample, cfgYAML} {
			writeFile(t, src, y)
			writeFile(t, back, y) // what the .env is turned back into: a copy of the original

			if err := Run(opts(src, dotenv, chunk)); err != nil {
				t.Fatal(err)
			}
			if err := Run(Options{Input: dotenv, Output: back, ChunkSize: chunk, Reverse: true}); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, back); got != y {
				t.Fatalf("chunk size %d: the YAML changed on the way:\n%s\nwant:\n%s", chunk, got, y)
			}
		}
	}
}

func TestRun_Reverse_ErrorsNameTheFile(t *testing.T) {
	dir := t.TempDir()
	env, y := filepath.Join(dir, ".env"), filepath.Join(dir, "config.yaml")

	writeFile(t, env, "A=1\njust text\n")
	writeFile(t, y, "a: 1\n")
	err := Run(reverse(env, y))
	if err == nil || !strings.Contains(err.Error(), env) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("got %v, want an error about line 2 of the .env", err)
	}

	writeFile(t, env, "A=1\n")
	writeFile(t, y, "a: 1\nb: |\n  text\n")
	err = Run(reverse(env, y))
	if err == nil || !strings.Contains(err.Error(), y) || !strings.Contains(err.Error(), "block scalars") {
		t.Fatalf("got %v, want an error about the YAML", err)
	}

	// neither failure touched the YAML
	if got := readFile(t, y); got != "a: 1\nb: |\n  text\n" {
		t.Fatalf("YAML was touched: %q", got)
	}
}

func TestRun_Reverse_EmptyEnvDoesNotWipeTheYAML(t *testing.T) {
	dir := t.TempDir()
	env, y := filepath.Join(dir, ".env"), filepath.Join(dir, "config.yaml")
	writeFile(t, env, "# nothing yet\n")
	writeFile(t, y, cfgYAML)

	err := Run(reverse(env, y))
	if err == nil || !strings.Contains(err.Error(), "no entries") {
		t.Fatalf("got %v", err)
	}
	if got := readFile(t, y); got != cfgYAML {
		t.Fatalf("YAML was touched: %q", got)
	}
}

// Writing the output would destroy the input, in either direction.
func TestRun_SameFileIsRefused(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		f := filepath.Join(t.TempDir(), "x")
		writeFile(t, f, "a: 1\n")

		err := Run(Options{Input: f, Output: f, ChunkSize: 1024, Reverse: reverse})
		if err == nil || !strings.Contains(err.Error(), "same file") {
			t.Fatalf("reverse=%v: got %v", reverse, err)
		}
		if got := readFile(t, f); got != "a: 1\n" {
			t.Fatalf("reverse=%v: the file was touched: %q", reverse, got)
		}
	}
}
