package env

import (
	"reflect"
	"strings"
	"testing"
)

func parseEnv(t *testing.T, text string, chunkSize int) ([]Entry, error) {
	t.Helper()

	p := NewDotenvParser()
	if chunkSize <= 0 {
		chunkSize = len(text) + 1
	}
	buf := make([]byte, chunkSize)
	for off := 0; off < len(text); off += chunkSize {
		n := copy(buf, text[off:])
		err := p.Callback(buf[:n])
		for i := range buf {
			buf[i] = 'X' // the parser must not keep a reference to the chunk
		}
		if err != nil {
			return nil, err
		}
	}
	if err := p.Flush(); err != nil {
		return nil, err
	}
	return p.Entries(), nil
}

func TestDotenvParser(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []Entry
	}{
		{"plain", "A=1\n", []Entry{{"A", "1", 1}}},
		{"empty value", "A=\nB=\"\"\nC=''\n", []Entry{{"A", "", 1}, {"B", "", 2}, {"C", "", 3}}},
		{"what Converter writes", "A=\"say \\\"hi\\\": caf\u00e9 \u2618\"\nB=\"tab\\there\"\nC=\"a\\\\b\"\n",
			[]Entry{{"A", "say \"hi\": caf\u00e9 \u2618", 1}, {"B", "tab\there", 2}, {"C", `a\b`, 3}}},
		{"single quotes are literal", "A='a \"b\" \\n $c'\n", []Entry{{"A", `a "b" \n $c`, 1}}},
		{"export", "export A=1\nexport   B=\"2\"\n", []Entry{{"A", "1", 1}, {"B", "2", 2}}},
		{"comments and blanks", "# top\n\nA=1 # trailing\nB=\"2\" # trailing\n  # indented\nC=x#y\nD='z'  # c\n",
			[]Entry{{"A", "1", 3}, {"B", "2", 4}, {"C", "x#y", 6}, {"D", "z", 7}}},
		{"hash inside quotes is kept", "A=\"# not a comment\"\n", []Entry{{"A", "# not a comment", 1}}},
		{"names are normalised", "my-var.x=1\nlower=2\n", []Entry{{"MY_VAR_X", "1", 1}, {"LOWER", "2", 2}}},
		{"shell escapes Go does not know", "A=\"cost: \\$5 \\`x\\`\"\n", []Entry{{"A", "cost: $5 `x`", 1}}},
		{"equals sign in value", "A=b=c\nURL=\"http://h/?a=b\"\n", []Entry{{"A", "b=c", 1}, {"URL", "http://h/?a=b", 2}}},
		{"CRLF", "A=1\r\nB=\"2\"\r\n", []Entry{{"A", "1", 1}, {"B", "2", 2}}},
		{"no trailing newline", "A=1\nB=2", []Entry{{"A", "1", 1}, {"B", "2", 2}}},
		{"no expansion", "A=${B}\n", []Entry{{"A", "${B}", 1}}},
		{"empty input", "", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// the chunking must not matter
			for size := 0; size <= len(tt.input)+1; size++ {
				got, err := parseEnv(t, tt.input, size)
				if err != nil {
					t.Fatalf("size %d: %v", size, err)
				}
				if !reflect.DeepEqual(got, tt.want) {
					t.Fatalf("size %d:\ngot  %+v\nwant %+v", size, got, tt.want)
				}
			}
		})
	}
}

func TestDotenvParser_Errors(t *testing.T) {
	tests := []struct {
		name, input, wantErr string
	}{
		{"no equals sign", "A=1\njust text\n", "line 2: expected NAME=value"},
		{"empty name", "=1\n", "line 1: expected NAME=value"},
		{"bad name", "A B=1\n", "line 1: invalid variable name"},
		{"unterminated double quote", "A=\"x\n", "line 1: unterminated double quote"},
		{"unterminated single quote", "A='x\n", "line 1: unterminated single quote"},
		{"text after the quote", "A=\"x\" y\n", "unexpected text after the closing quote"},
		{"single quote escapes are not a thing", "A='it''s'\n", "unexpected text after the closing quote"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, size := range []int{0, 1} {
				_, err := parseEnv(t, tt.input, size)
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("size %d: got %v, want it to contain %q", size, err, tt.wantErr)
				}
			}
		})
	}
}
