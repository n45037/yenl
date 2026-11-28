package env

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/n45037/yenl/internal/yaml"
)

var _ yaml.CallbackFunc = (&Converter{}).Callback

var errNotScalarItem = errors.New("array items must be scalars (arrays of objects and nested arrays are not supported)")

// Converter turns a stream of YAML chunks into KEY="value" lines.
//
// Chunks can end anywhere: mid key, mid value, mid multi-byte rune, or between
// "my_array:" and its items. Two bits of state make that safe:
//
//   - buf holds the incomplete trailing line until its newline arrives
//   - stack holds the open parents (nested keys, a half-read array) of the
//     current line
//
// Output names are the path joined with "_" and upper-cased. An array becomes
// one key, its items joined with "," and no spaces:
//
//	db:                 ->  DB_HOST="localhost"
//	  host: localhost       LIST="x,y"
//	list:
//	  - x
//	  - y
//
// An array is only complete once the next key (or Flush) shows up, so that is
// when it gets written, not when its last item arrives. Items are not escaped,
// so an item that itself contains a comma is indistinguishable from two items.
//
// Supported: scalars, nested maps, block arrays of scalars, quoted strings,
// comments. Arrays of objects or arrays and block scalars ("|", ">") return an
// error. Flow style ("[a, b]") is emitted as a plain string.
//
// A Converter is not safe for concurrent use. Call Flush after the last chunk.
type Converter struct {
	w      io.Writer
	buf    []byte
	stack  []frame
	lineNo int
}

// frame is an open parent: a "key:" with no inline value.
type frame struct {
	indent int
	key    string
	items  []string // scalar items, if this key turns out to be an array
}

func NewConverter(w io.Writer) *Converter {
	return &Converter{w: w}
}

// Callback consumes one chunk. The chunk is copied, so the caller may reuse it.
func (c *Converter) Callback(data []byte) error {
	c.buf = append(c.buf, data...)

	consumed := 0
	var err error
	for err == nil {
		i := bytes.IndexByte(c.buf[consumed:], '\n')
		if i < 0 {
			break
		}
		line := string(c.buf[consumed : consumed+i])
		consumed += i + 1

		err = c.handle(line)
	}

	// keep only the incomplete tail (and never re-handle a line after an error)
	c.buf = append(c.buf[:0], c.buf[consumed:]...)
	return err
}

// Flush handles a final line that has no trailing newline, writes any array
// that is still open and resets the converter so it can be reused.
func (c *Converter) Flush() error {
	var err error
	if len(c.buf) > 0 {
		line := string(c.buf)
		c.buf = c.buf[:0]
		err = c.handle(line)
	}
	if err == nil {
		err = c.pop(func(frame) bool { return true })
	}
	c.stack = c.stack[:0]
	c.lineNo = 0
	return err
}

func (c *Converter) handle(raw string) error {
	c.lineNo++
	if err := c.parseLine(strings.TrimSuffix(raw, "\r")); err != nil {
		return fmt.Errorf("line %d: %w", c.lineNo, err)
	}
	return nil
}

func (c *Converter) parseLine(line string) error {
	body := strings.TrimRight(stripComment(line), " \t")
	s := strings.TrimLeft(body, " ")
	if s == "" || s == "---" || s == "..." {
		return nil
	}
	if s[0] == '\t' {
		return errors.New("tab indentation is not allowed in YAML")
	}

	indent := len(body) - len(s)
	if s == "-" || strings.HasPrefix(s, "- ") {
		return c.sequenceItem(indent, s)
	}
	return c.mapping(indent, s)
}

// mapping handles "key: value" and "key:" at the given indent.
func (c *Converter) mapping(indent int, s string) error {
	key, rest, ok := cutKey(s)
	if !ok {
		return fmt.Errorf("expected \"key: value\", got %q", s)
	}

	// a key closes its siblings and anything nested below them
	if err := c.pop(func(f frame) bool { return f.indent >= indent }); err != nil {
		return err
	}

	if rest == "" {
		c.stack = append(c.stack, frame{indent: indent, key: key})
		return nil
	}
	val, err := scalar(rest)
	if err != nil {
		return err
	}
	return c.emit(key, val)
}

// sequenceItem handles "- x". The item is stored on the parent key and
// written when that key is closed.
func (c *Converter) sequenceItem(indent int, s string) error {
	// Close deeper blocks, but keep a parent key that sits at the same indent,
	// YAML allows "key:\n- a\n- b".
	if err := c.pop(func(f frame) bool { return f.indent > indent }); err != nil {
		return err
	}
	if len(c.stack) == 0 {
		return errors.New("sequence item without a parent key")
	}

	rest := strings.TrimLeft(s[1:], " ")
	if rest == "" || rest == "-" || strings.HasPrefix(rest, "- ") {
		return errNotScalarItem
	}
	if rest[0] != '"' && rest[0] != '\'' {
		if _, _, isMap := cutKey(rest); isMap {
			return errNotScalarItem
		}
	}

	val, err := scalar(rest)
	if err != nil {
		return err
	}
	parent := &c.stack[len(c.stack)-1]
	parent.items = append(parent.items, val)
	return nil
}

// pop closes frames from the top while drop says so, writing every array
// that was collected on the way.
func (c *Converter) pop(drop func(frame) bool) error {
	for len(c.stack) > 0 {
		top := c.stack[len(c.stack)-1]
		if !drop(top) {
			return nil
		}
		c.stack = c.stack[:len(c.stack)-1]

		if len(top.items) > 0 {
			if err := c.emit(top.key, strings.Join(top.items, ",")); err != nil {
				return err
			}
		}
	}
	return nil
}

// emit writes last (under the parents still on the stack) as KEY="val".
func (c *Converter) emit(last, val string) error {
	parts := make([]string, 0, len(c.stack)+1)
	for _, f := range c.stack {
		parts = append(parts, f.key)
	}
	parts = append(parts, last)

	_, err := fmt.Fprintf(c.w, "%s=%q\n", envName(parts), val)
	return err
}

// cutKey splits "key: rest" on the first ": " (or a trailing ":"), so values
// like "http://host:8080" survive.
func cutKey(s string) (key, rest string, ok bool) {
	if i := strings.Index(s, ": "); i >= 0 {
		key, rest = s[:i], s[i+2:]
	} else if k, found := strings.CutSuffix(s, ":"); found {
		key = k
	} else {
		return "", "", false
	}

	key = strings.Trim(strings.TrimSpace(key), `"'`)
	if key == "" {
		return "", "", false
	}
	return key, strings.TrimSpace(rest), true
}

// scalar decodes a YAML scalar: "double", 'single' or plain.
func scalar(v string) (string, error) {
	switch {
	case v[0] == '|' || v[0] == '>':
		return "", errors.New("block scalars (| and >) are not supported")

	case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
		if u, err := strconv.Unquote(v); err == nil {
			return u, nil
		}
		return v[1 : len(v)-1], nil

	case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'"), nil
	}
	return v, nil
}

// stripComment cuts a trailing "# comment". A "#" only starts a comment at the
// start of the line or after whitespace, and never inside a quoted scalar. A
// quote only opens at the start of a token, so "don't # x" is a comment.
func stripComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote == '"':
			if c == '\\' {
				i++
			} else if c == '"' {
				quote = 0
			}
		case quote == '\'':
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++ // escaped quote
				} else {
					quote = 0
				}
			}
		case (c == '"' || c == '\'') && (i == 0 || s[i-1] == ' '):
			quote = c
		case c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t'):
			return s[:i]
		}
	}
	return s
}

// envName joins path parts as UPPER_SNAKE, replacing anything that is not
// [A-Z0-9_] with "_".
func envName(parts []string) string {
	clean := make([]string, len(parts))
	for i, p := range parts {
		clean[i] = strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z':
				return r - 'a' + 'A'
			case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
				return r
			}
			return '_'
		}, p)
	}
	return strings.Join(clean, "_")
}
