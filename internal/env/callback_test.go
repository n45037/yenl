package env

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n45037/yenl/internal/yaml"
)

// convert feeds input to a fresh Converter in chunks of the given size
// (0 = everything in one chunk) and returns the output.
//
// Like ChunkParser, it reuses a single buffer between chunks and scribbles over
// it afterwards, so a Converter that keeps a reference to the chunk fails.
func convert(t *testing.T, input string, chunkSize int) (string, error) {
	t.Helper()

	var out bytes.Buffer
	c := NewConverter(&out)

	if chunkSize <= 0 {
		chunkSize = len(input) + 1
	}
	buf := make([]byte, chunkSize)
	for off := 0; off < len(input); off += chunkSize {
		n := copy(buf, input[off:])
		err := c.Callback(buf[:n])
		for i := range buf {
			buf[i] = 'X'
		}
		if err != nil {
			return out.String(), err
		}
	}
	err := c.Flush()
	return out.String(), err
}

func TestConverter(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "scalars",
			input: "my_var: abcd\nmy_var2: efgh\nher_var99: 1209423\n",
			want:  "MY_VAR=\"abcd\"\nMY_VAR2=\"efgh\"\nHER_VAR99=\"1209423\"\n",
		},
		{
			name: "array is one comma joined key",
			input: `my_array:
  - val1
  - val2
  - val3
`,
			want: "MY_ARRAY=\"val1,val2,val3\"\n",
		},
		{
			name:  "single item array",
			input: "a:\n  - x\n",
			want:  "A=\"x\"\n",
		},
		{
			name: "array at same indent as its key",
			input: `my_array:
- a
- b
next: c
`,
			want: "MY_ARRAY=\"a,b\"\nNEXT=\"c\"\n",
		},
		{
			name: "no spaces are added, spaces inside items are kept",
			input: `a:
  - hello world
  - "x y"
  - 'z'
`,
			want: "A=\"hello world,x y,z\"\n",
		},
		{
			name: "blank lines and comments between items",
			input: `a:
  - x
  # note

  - y # inline
  - "#z"
`,
			want: "A=\"x,y,#z\"\n",
		},
		{
			name: "array followed by a nested object",
			input: `a:
  - x
b:
  c: 1
`,
			want: "A=\"x\"\nB_C=\"1\"\n",
		},
		{
			name:  "two arrays are independent",
			input: "a:\n  - 1\n  - 2\nb:\n  - 3\n",
			want:  "A=\"1,2\"\nB=\"3\"\n",
		},
		{
			name: "nested object",
			input: `db:
  host: localhost
  port: 5432
  creds:
    user: admin
    pass: s3cret
name: app
`,
			want: `DB_HOST="localhost"
DB_PORT="5432"
DB_CREDS_USER="admin"
DB_CREDS_PASS="s3cret"
NAME="app"
`,
		},
		{
			name: "array inside nested object keeps output order",
			input: `server:
  hosts:
    - a.example.com
    - b.example.com
  port: 80
`,
			want: `SERVER_HOSTS="a.example.com,b.example.com"
SERVER_PORT="80"
`,
		},
		{
			name:  "colon inside value",
			input: "url: http://localhost:8080/x\ntime: 12:30:00\nl:\n  - a:b\n",
			want:  "URL=\"http://localhost:8080/x\"\nTIME=\"12:30:00\"\nL=\"a:b\"\n",
		},
		{
			name: "quoted values",
			input: `a: "x: y"
b: 'it''s'
c: "tab\there"
d: "# not a comment"
e: ""
l:
  - "p: q"
`,
			want: "A=\"x: y\"\nB=\"it's\"\nC=\"tab\\there\"\nD=\"# not a comment\"\nE=\"\"\nL=\"p: q\"\n",
		},
		{
			name: "comments and blank lines",
			input: `# header
---
a: 1 # trailing

  # indented comment
b: x#y
c: don't # comment
d:   # comment on a parent key
  e: 2
`,
			want: "A=\"1\"\nB=\"x#y\"\nC=\"don't\"\nD_E=\"2\"\n",
		},
		{
			name:  "key with no value and no children is skipped",
			input: "empty:\nnext: 1\n",
			want:  "NEXT=\"1\"\n",
		},
		{
			name:  "flow style is passed through as a string",
			input: "list: [a, b]\n",
			want:  "LIST=\"[a, b]\"\n",
		},
		{
			name:  "names are sanitised",
			input: "my-var.x: 1\nüber: 2\n",
			want:  "MY_VAR_X=\"1\"\n_BER=\"2\"\n",
		},
		{
			name:  "unicode values",
			input: "greeting: café ☘\nl:\n  - ☘\n  - é\n",
			want:  "GREETING=\"café ☘\"\nL=\"☘,é\"\n",
		},
		{
			name:  "CRLF line endings",
			input: "a: 1\r\nl:\r\n  - x\r\n  - y\r\n",
			want:  "A=\"1\"\nL=\"x,y\"\n",
		},
		{
			name:  "no trailing newline, array is closed by Flush",
			input: "a: 1\nl:\n  - x\n  - y",
			want:  "A=\"1\"\nL=\"x,y\"\n",
		},
		{
			name:  "empty input",
			input: "",
			want:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := convert(t, tt.input, 0)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

// big exercises every construct, so every cut point lands somewhere different.
// It ends with an array and no newline, so Flush has to write it.
const big = `# config
my_var: abcd
her_var99: 1209423
url: http://localhost:8080/x
msg: "say \"hi\": café ☘" # trailing
quote: 'it''s'
db:
  host: localhost
  creds:
    user: admin
  replicas:
    - r1.example.com
    - "r2 example"
my_array:
  - val1
  - val2

  # a comment between items
  - val3 # inline
last: end
tail:
- t1
- t2`

func TestConverter_ChunkBoundaries(t *testing.T) {
	want, err := convert(t, big, 0)
	if err != nil {
		t.Fatalf("whole input failed: %v", err)
	}
	// make sure the reference output isn't trivially empty
	for _, s := range []string{
		`MY_ARRAY="val1,val2,val3"`,
		`DB_REPLICAS="r1.example.com,r2 example"`,
		`DB_CREDS_USER="admin"`,
		`LAST="end"`,
		`TAIL="t1,t2"`,
		`MSG="say \"hi\": café ☘"`,
	} {
		if !strings.Contains(want, s) {
			t.Fatalf("reference output is missing %s:\n%s", s, want)
		}
	}

	t.Run("every chunk size", func(t *testing.T) {
		for size := 1; size <= len(big)+1; size++ {
			got, err := convert(t, big, size)
			if err != nil {
				t.Fatalf("size %d: %v", size, err)
			}
			if got != want {
				t.Fatalf("size %d: output differs\ngot:\n%s\nwant:\n%s", size, got, want)
			}
		}
	})

	t.Run("every single split point", func(t *testing.T) {
		for i := 0; i <= len(big); i++ {
			var out bytes.Buffer
			c := NewConverter(&out)
			for _, part := range []string{big[:i], big[i:]} {
				if err := c.Callback([]byte(part)); err != nil {
					t.Fatalf("split at %d: %v", i, err)
				}
			}
			if err := c.Flush(); err != nil {
				t.Fatalf("split at %d: flush: %v", i, err)
			}
			if out.String() != want {
				t.Fatalf("split at %d: output differs\ngot:\n%s", i, out.String())
			}
		}
	})
}

// An array is spread over several chunks, nothing may be written until the
// array is known to be complete.
func TestConverter_ArrayWrittenOnlyWhenComplete(t *testing.T) {
	var out bytes.Buffer
	c := NewConverter(&out)

	steps := []struct {
		chunk string
		want  string // total output so far
	}{
		{"my_ar", ""},
		{"ray:\n  - val1\n  - va", ""},
		{"l2\n", ""},       // line complete, but more items may follow
		{"  - val3\n", ""}, // same
		{"next: 1\n", "MY_ARRAY=\"val1,val2,val3\"\nNEXT=\"1\"\n"}, // sibling key closes it
	}
	for _, s := range steps {
		if err := c.Callback([]byte(s.chunk)); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); got != s.want {
			t.Fatalf("after %q\ngot:  %q\nwant: %q", s.chunk, got, s.want)
		}
	}
}

func TestConverter_Reusable(t *testing.T) {
	var out bytes.Buffer
	c := NewConverter(&out)

	for _, in := range []string{"a:\n  - 1", "a:\n  - 2"} {
		if err := c.Callback([]byte(in)); err != nil {
			t.Fatal(err)
		}
		if err := c.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	// items of the first document must not leak into the second
	if got, want := out.String(), "A=\"1\"\nA=\"2\"\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A failed Flush must not leave a half-read array behind for the next document.
func TestConverter_ResetAfterFailedFlush(t *testing.T) {
	var out bytes.Buffer
	c := NewConverter(&out)

	// the last line has no newline and is invalid, so only Flush sees it
	if err := c.Callback([]byte("a:\n  - x\n\t- y")); err != nil {
		t.Fatal(err)
	}
	if err := c.Flush(); err == nil || !strings.Contains(err.Error(), "tab indentation") {
		t.Fatalf("got %v, want a tab indentation error", err)
	}

	if err := c.Callback([]byte("b: 1\n")); err != nil {
		t.Fatal(err)
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "B=\"1\"\n"; got != want {
		t.Fatalf("got %q, want %q (state leaked from the failed document)", got, want)
	}

	// and error line numbers start from 1 again
	if err := c.Callback([]byte("not a key\n")); err == nil || !strings.Contains(err.Error(), "line 1:") {
		t.Fatalf("got %v, want an error on line 1", err)
	}
}

func TestConverter_Errors(t *testing.T) {
	const notScalar = "array items must be scalars"

	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{"block scalar", "a: 1\nb: |\n  text\n", "line 2: block scalars"},
		{"folded scalar", "b: >-\n  text\n", "line 1: block scalars"},
		{"block scalar as array item", "a:\n  - |\n", "line 2: block scalars"},
		{"tab indent", "a:\n\t- x\n", "line 2: tab indentation"},
		{"orphan sequence item", "- x\n", "line 1: sequence item without a parent"},
		{"array of objects", "users:\n  - name: ann\n    age: 3\n", "line 2: " + notScalar},
		{"array of objects, dash on its own line", "users:\n  -\n    name: ann\n", "line 2: " + notScalar},
		{"nested array", "a:\n  - - x\n", "line 2: " + notScalar},
		{"not a key", "a: 1\njust text\n", "line 2: expected"},
		{"empty key", ": 1\n", "line 1: expected"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// error must show up both for one chunk and byte by byte
			for _, size := range []int{0, 1} {
				_, err := convert(t, tt.input, size)
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("size %d: got error %v, want it to contain %q", size, err, tt.wantErr)
				}
			}
		})
	}
}

type failWriter struct{}

var errWrite = errors.New("disk full")

func (failWriter) Write([]byte) (int, error) { return 0, errWrite }

func TestConverter_WriteError(t *testing.T) {
	t.Run("scalar", func(t *testing.T) {
		c := NewConverter(failWriter{})
		if err := c.Callback([]byte("a: 1\n")); !errors.Is(err, errWrite) {
			t.Fatalf("got %v, want %v", err, errWrite)
		}
	})
	t.Run("array written by Flush", func(t *testing.T) {
		c := NewConverter(failWriter{})
		if err := c.Callback([]byte("a:\n  - 1\n")); err != nil {
			t.Fatal(err)
		}
		if err := c.Flush(); !errors.Is(err, errWrite) {
			t.Fatalf("got %v, want %v", err, errWrite)
		}
	})
}

// End to end with the real ChunkParser and a tiny chunk size.
func TestConverter_WithChunkParser(t *testing.T) {
	const doc = "my_var: abcd\nmy_var2: efgh\nher_var99: 1209423\n\nmy_array:\n  - val1\n  - val2\n  - val3\n"
	const want = `MY_VAR="abcd"
MY_VAR2="efgh"
HER_VAR99="1209423"
MY_ARRAY="val1,val2,val3"
`

	run := func(t *testing.T, content string, chunkSize uint) (string, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "in.yaml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		cp := yaml.NewChunkParser()
		if err := cp.Open(path); err != nil {
			t.Fatal(err)
		}
		defer cp.Close()

		var out bytes.Buffer
		c := NewConverter(&out)
		if err := cp.Parse(chunkSize, c.Callback); err != nil {
			return out.String(), err
		}
		if err := c.Flush(); err != nil {
			return out.String(), fmt.Errorf("flush: %w", err)
		}
		return out.String(), nil
	}

	for _, size := range []uint{1, 2, 3, 7, 16, 64 * 1024} {
		got, err := run(t, doc, size)
		if err != nil {
			t.Fatalf("chunk size %d: %v", size, err)
		}
		if got != want {
			t.Fatalf("chunk size %d\ngot:\n%s\nwant:\n%s", size, got, want)
		}
	}

	t.Run("callback error is returned by Parse", func(t *testing.T) {
		_, err := run(t, "a: 1\nb: |\n  text\n", 4)
		if err == nil || !strings.Contains(err.Error(), "block scalars") {
			t.Fatalf("got %v, want a block scalar error", err)
		}
		// must come from Parse itself, not from the final Flush
		if strings.Contains(err.Error(), "flush:") {
			t.Fatalf("ChunkParser swallowed the callback error: %v", err)
		}
	})
}
