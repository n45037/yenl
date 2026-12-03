package env

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/n45037/yenl/internal/yaml"
)

var _ yaml.CallbackFunc = (&DotenvParser{}).Callback

// Entry is one NAME=value line of a .env file.
type Entry struct {
	Name  string // upper case, [A-Z0-9_] only: the form Converter writes
	Value string
	Line  int // 1-based line number in the .env file
}

// DotenvParser reads a .env file in chunks that can end anywhere.
//
// Supported: NAME="value" (Go escapes, which is what Converter writes, plus
// \$ and \` that shells use), NAME='value', NAME=value, "export NAME=value",
// "# comments", blank lines, and a trailing " # comment" after a value.
// Variables are not expanded ("${OTHER}" stays as it is) and a quoted value
// can't span lines. Names are upper-cased and anything outside [A-Z0-9_] in
// them becomes "_", the same way Converter builds them from YAML keys.
//
// A DotenvParser is for one file. Call Flush after the last chunk, then Entries.
type DotenvParser struct {
	split   lineSplitter
	lineNo  int
	entries []Entry
}

func NewDotenvParser() *DotenvParser {
	return &DotenvParser{}
}

// Callback consumes one chunk. The chunk is copied, so the caller may reuse it.
func (p *DotenvParser) Callback(data []byte) error {
	return p.split.feed(data, p.handle)
}

// Flush handles a final line that has no trailing newline.
func (p *DotenvParser) Flush() error {
	if line, ok := p.split.last(); ok {
		return p.handle(line)
	}
	return nil
}

// Entries returns what has been read so far, in file order.
func (p *DotenvParser) Entries() []Entry {
	return p.entries
}

func (p *DotenvParser) handle(raw string) error {
	p.lineNo++
	e, ok, err := parseDotenvLine(strings.TrimSuffix(raw, "\r"))
	if err != nil {
		return fmt.Errorf("line %d: %w", p.lineNo, err)
	}
	if ok {
		e.Line = p.lineNo
		p.entries = append(p.entries, e)
	}
	return nil
}

func parseDotenvLine(line string) (Entry, bool, error) {
	s := strings.TrimSpace(line)
	if s == "" || s[0] == '#' {
		return Entry{}, false, nil
	}
	if rest, found := strings.CutPrefix(s, "export "); found {
		s = strings.TrimLeft(rest, " \t")
	}

	i := strings.IndexByte(s, '=')
	if i <= 0 {
		return Entry{}, false, fmt.Errorf("expected NAME=value, got %q", s)
	}
	name := strings.TrimSpace(s[:i])
	if !validDotenvName(name) {
		return Entry{}, false, fmt.Errorf("invalid variable name %q", name)
	}

	val, err := dotenvValue(strings.TrimSpace(s[i+1:]))
	if err != nil {
		return Entry{}, false, err
	}
	return Entry{Name: envName([]string{name}), Value: val}, true, nil
}

func validDotenvName(n string) bool {
	if n == "" {
		return false
	}
	for _, r := range n {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.', r == '-':
		default:
			return false
		}
	}
	return true
}

// dotenvValue decodes what follows the "=".
func dotenvValue(v string) (string, error) {
	if v == "" {
		return "", nil
	}

	switch v[0] {
	case '"':
		end := closingQuote(v)
		if end < 0 {
			return "", errors.New("unterminated double quote")
		}
		if err := onlyComment(v[end+1:]); err != nil {
			return "", err
		}
		if u, err := strconv.Unquote(v[:end+1]); err == nil {
			return u, nil
		}
		return unescapeLoose(v[1:end]), nil

	case '\'':
		end := strings.IndexByte(v[1:], '\'')
		if end < 0 {
			return "", errors.New("unterminated single quote")
		}
		end++ // index in v
		if err := onlyComment(v[end+1:]); err != nil {
			return "", err
		}
		return v[1:end], nil
	}

	// plain: a "#" after whitespace starts a comment
	for i := 1; i < len(v); i++ {
		if v[i] == '#' && (v[i-1] == ' ' || v[i-1] == '\t') {
			v = v[:i]
			break
		}
	}
	return strings.TrimSpace(v), nil
}

// closingQuote returns the index of the unescaped " that ends the quoted
// string v starts with, or -1.
func closingQuote(v string) int {
	for i := 1; i < len(v); i++ {
		switch v[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

// onlyComment accepts what is left after a closing quote if it is blank or a comment.
func onlyComment(rest string) error {
	rest = strings.TrimSpace(rest)
	if rest != "" && rest[0] != '#' {
		return fmt.Errorf("unexpected text after the closing quote: %q", rest)
	}
	return nil
}

// unescapeLoose handles double quoted values that are not valid Go strings,
// such as "cost: \$5", the way shells read them.
func unescapeLoose(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 == len(s) {
			b.WriteByte(c)
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '"', '\\', '$', '`':
			b.WriteByte(s[i])
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
