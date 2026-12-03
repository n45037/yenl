package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The tests below run the real main(), so they can check exit codes and what
// goes to stdout and stderr. To do that the test binary starts itself again:
// with YENL_RUN_MAIN set, TestMain runs main() instead of the tests.
func TestMain(m *testing.M) {
	if os.Getenv("YENL_RUN_MAIN") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func yenl(t *testing.T, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()

	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "YENL_RUN_MAIN=1")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut

	err := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		exitCode = exitErr.ExitCode()
	default:
		t.Fatal(err)
	}
	return out.String(), errOut.String(), exitCode
}

// every flag, long and short, must be in the help
var helpMentions = []string{
	"-i, --input", "-o, --output", "-c, --chunk-size", "-r, --reverse", "-w, --watch", "-h, --help",
	"Usage:", "Examples:", "65536",
}

func TestHelp(t *testing.T) {
	for _, flag := range []string{"-h", "-help", "--help"} {
		t.Run(flag, func(t *testing.T) {
			stdout, stderr, code := yenl(t, flag)
			if code != 0 {
				t.Fatalf("exit code %d, want 0", code)
			}
			if stderr != "" {
				t.Fatalf("stderr should be empty, got:\n%s", stderr)
			}
			for _, s := range helpMentions {
				if !strings.Contains(stdout, s) {
					t.Errorf("help is missing %q:\n%s", s, stdout)
				}
			}
		})
	}
}

// Asking for help must not try to do any work, whatever else is on the line.
func TestHelp_WinsOverOtherFlags(t *testing.T) {
	stdout, stderr, code := yenl(t, "-i", "does-not-exist.yaml", "-w", "--help")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Usage:") {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
}

// Without an input there is nothing to do, so the help is shown.
func TestNoInputShowsTheHelp(t *testing.T) {
	for _, args := range [][]string{nil, {"-w"}, {"-r"}, {"-o", "out.txt"}} {
		stdout, stderr, code := yenl(t, args...)
		if code != 0 || stderr != "" || !strings.Contains(stdout, "Usage:") {
			t.Fatalf("%v: exit %d\nstdout:\n%s\nstderr:\n%s", args, code, stdout, stderr)
		}
	}
}

// A mistake on the command line is an error: the usage goes to stderr, stdout
// stays empty and the exit code is non-zero.
func TestUsageOnBadFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unknown flag", []string{"--nope"}, "flag provided but not defined"},
		{"bad value", []string{"-c", "abc"}, "invalid value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := yenl(t, tt.args...)
			if code != 2 {
				t.Fatalf("exit code %d, want 2", code)
			}
			if stdout != "" {
				t.Fatalf("stdout should be empty, got:\n%s", stdout)
			}
			if !strings.Contains(stderr, tt.want) || !strings.Contains(stderr, "Usage:") {
				t.Fatalf("stderr should have the error and the usage, got:\n%s", stderr)
			}
		})
	}
}

// Adding the help flags must not get in the way of normal use.
func TestNormalRunStillWorks(t *testing.T) {
	in := filepath.Join(t.TempDir(), "in.yaml")
	if err := os.WriteFile(in, []byte("a: 1\nl:\n  - x\n  - y\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := yenl(t, "-i", in)
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr:\n%s", code, stderr)
	}
	if want := "A=\"1\"\nL=\"x,y\"\n"; stdout != want {
		t.Fatalf("got %q, want %q", stdout, want)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestReverse(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, ".env")
	write(t, env, "DB_HOST=\"localhost\"\nTAGS=\"web,api\"\n")

	for _, flag := range []string{"-r", "--reverse", "-reverse"} {
		stdout, stderr, code := yenl(t, flag, "-i", env)
		if code != 0 || stderr != "" {
			t.Fatalf("%s: exit %d, stderr:\n%s", flag, code, stderr)
		}
		if want := "db:\n  host: localhost\ntags:\n  - web\n  - api\n"; stdout != want {
			t.Fatalf("%s: got %q, want %q", flag, stdout, want)
		}
	}
}

// An existing output is the schema: it is updated, not replaced.
func TestReverseUpdatesTheOutput(t *testing.T) {
	dir := t.TempDir()
	env, y := filepath.Join(dir, ".env"), filepath.Join(dir, "config.yaml")
	write(t, y, "# keep me\nmy_var: old   # and me\n\ntags:\n  - web\n")
	write(t, env, "MY_VAR=\"new\"\nTAGS=\"web,api\"\n")

	if _, stderr, code := yenl(t, "-r", "-i", env, "-o", y); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if want := "# keep me\nmy_var: new   # and me\n\ntags:\n  - web\n  - api\n"; read(t, y) != want {
		t.Fatalf("got %q", read(t, y))
	}
}

// The whole point: YAML to .env and back is the very same YAML.
func TestRoundTripThroughTheBinary(t *testing.T) {
	const original = "# config\nmy_var: abcd\nher_var99: 1209423   # a comment\n\nmy_array:\n  - val1\n  - val2\n\nmy_obj:\n  name: an object or smth\n  content: \"quoted: yes\"\n\nmy_obj1:\n"

	dir := t.TempDir()
	src, env, back := filepath.Join(dir, "src.yaml"), filepath.Join(dir, ".env"), filepath.Join(dir, "back.yaml")
	write(t, src, original)
	write(t, back, original)

	if _, stderr, code := yenl(t, "-i", src, "-o", env); code != 0 {
		t.Fatalf("to .env: exit %d: %s", code, stderr)
	}
	if _, stderr, code := yenl(t, "-r", "-i", env, "-o", back); code != 0 {
		t.Fatalf("back: exit %d: %s", code, stderr)
	}
	if got := read(t, back); got != original {
		t.Fatalf("the YAML changed on the way:\n%s\nwant:\n%s", got, original)
	}
}

// Writing the output would destroy the input.
func TestSameInputAndOutputIsRefused(t *testing.T) {
	f := filepath.Join(t.TempDir(), "x")
	write(t, f, "a: 1\n")

	for _, args := range [][]string{{"-i", f, "-o", f}, {"-r", "-i", f, "-o", f}} {
		stdout, stderr, code := yenl(t, args...)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "same file") {
			t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, code, stdout, stderr)
		}
		if read(t, f) != "a: 1\n" {
			t.Fatalf("%v: the file was touched", args)
		}
	}
}
