package env

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/n45037/yenl/internal/yaml"
)

var _ yaml.CallbackFunc = (&YAMLDoc{}).Callback

// YAMLDoc is a YAML file kept as text, plus enough structure to update it from
// .env entries (the reverse of Converter).
//
// The names Converter writes can't be turned back into keys on their own:
// MY_OBJ_NAME could come from my_obj.name, my.obj.name or my_obj_name. So the
// YAML that is already there is the schema. Update matches every entry against
// the names the existing keys would produce, and only touches the lines whose
// value differs. Comments, blank lines, key order, indentation, quoting and
// line endings stay as they are, so Converter followed by Update on the same
// file changes nothing at all.
//
// What Update does with the differences:
//
//   - a changed value is rewritten in place, in the quoting style it had
//   - a list is rewritten item by item (the value is split on ",")
//   - a key that would have produced an entry but has none any more is removed
//     (a key with no value and no children never produced one, so it stays)
//   - an entry that no key matches is added. It goes below the deepest existing
//     key whose name it starts with, and the rest of the name becomes nested
//     keys, one per "_", in lower case: DB_POOL_SIZE under db becomes
//     db: pool: size. If the first part would clash with an existing value
//     (DB_HOST_NAME when db.host is a value) the parts are kept together
//     (db: host_name). A value with commas in it, with no blanks around them,
//     becomes a list, there is no way to tell the difference without a schema.
//
// With nothing to learn from (an empty YAMLDoc) every name is read that way,
// so the structure of the original is not recovered, only its values.
//
// Supports the same YAML as Converter and returns the same errors for the rest.
// Line numbers in Update's errors are those of the .env file.
//
// A YAMLDoc is for one file and one Update. Feed it with Callback, call Flush
// after the last chunk, then Update and WriteTo. It keeps the whole file in
// memory, unlike Converter.
type YAMLDoc struct {
	split lineSplitter
	lines []string // raw lines, a trailing "\r" is kept
	root  *node
	stack []*node // open "key:" lines, deepest last

	unit           int // indentation step, 0 until seen
	crlf           bool
	noFinalNewline bool
	lastContent    int // index of the last line that is not blank, -1 if none

	updated bool
	deleted map[int]bool
	after   map[int][]string // lines to put after line i (-1: before the first)
}

type kind int

const (
	kindEmpty  kind = iota // "key:" with nothing below it
	kindMap                // has child keys
	kindScalar             // "key: value"
	kindSeq                // "key:" followed by "- item" lines
)

type node struct {
	key    string // as written, without quotes
	part   string // key as it appears in env names
	name   string // full env name: the parents' parts and this one, joined by "_"
	parent *node
	kind   kind
	line   int // index into YAMLDoc.lines, -1 if Update added it
	indent int
	last   int // index of the last line of this subtree, -1 if none

	value        string // kindScalar
	vstart, vend int    // where the value sits in its line
	colon        int    // where "key:" ends, to give an empty key a value

	items    []*item  // kindSeq, from the file
	vals     []string // kindSeq, added by Update
	children []*node  // kindMap
}

type item struct {
	line         int
	vstart, vend int
	value        string
}

func NewYAMLDoc() *YAMLDoc {
	return &YAMLDoc{
		root:        &node{kind: kindMap, indent: -1, line: -1, last: -1},
		lastContent: -1,
	}
}

// Callback consumes one chunk. The chunk is copied, so the caller may reuse it.
func (d *YAMLDoc) Callback(data []byte) error {
	return d.split.feed(data, d.addLine)
}

// Flush handles a final line that has no trailing newline.
func (d *YAMLDoc) Flush() error {
	if line, ok := d.split.last(); ok {
		d.noFinalNewline = true
		return d.addLine(line)
	}
	return nil
}

func (d *YAMLDoc) addLine(raw string) error {
	idx := len(d.lines)
	d.lines = append(d.lines, raw)
	if idx == 0 && strings.HasSuffix(raw, "\r") {
		d.crlf = true
	}
	if err := d.parseLine(idx, strings.TrimSuffix(raw, "\r")); err != nil {
		return fmt.Errorf("line %d: %w", idx+1, err)
	}
	return nil
}

func (d *YAMLDoc) parseLine(idx int, line string) error {
	if strings.TrimSpace(line) != "" {
		d.lastContent = idx
	}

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
		return d.seqItem(idx, body, indent, s)
	}
	return d.mapping(idx, body, indent, s)
}

func (d *YAMLDoc) top() *node {
	if len(d.stack) == 0 {
		return d.root
	}
	return d.stack[len(d.stack)-1]
}

func (d *YAMLDoc) pop(drop func(*node) bool) {
	for len(d.stack) > 0 && drop(d.stack[len(d.stack)-1]) {
		d.stack = d.stack[:len(d.stack)-1]
	}
}

// mapping handles "key: value" and "key:" at the given indent.
func (d *YAMLDoc) mapping(idx int, body string, indent int, s string) error {
	key, rest, ok := cutKey(s)
	if !ok {
		return fmt.Errorf("expected \"key: value\", got %q", s)
	}

	d.pop(func(n *node) bool { return n.indent >= indent })
	parent := d.top()
	if parent.kind == kindSeq {
		return errors.New("a key can't follow the items of a list")
	}

	n := &node{key: key, part: envName([]string{key}), parent: parent, line: idx, indent: indent, last: idx}
	n.name = joinName(parent.name, n.part)

	if rest == "" {
		n.kind = kindEmpty
		n.colon = len(body)
		d.stack = append(d.stack, n)
	} else {
		sep := strings.Index(s, ": ")
		start := indent + sep + 2
		for body[start] == ' ' || body[start] == '\t' {
			start++
		}
		val, err := scalar(body[start:])
		if err != nil {
			return err
		}
		n.kind, n.value, n.vstart, n.vend = kindScalar, val, start, len(body)
	}

	if parent.kind == kindEmpty {
		parent.kind = kindMap
	}
	parent.children = append(parent.children, n)
	d.touch(n, idx)
	d.noteUnit(parent, indent)
	return nil
}

// seqItem handles "- x". The item belongs to the open key above it.
func (d *YAMLDoc) seqItem(idx int, body string, indent int, s string) error {
	// Close deeper blocks, but keep a parent key that sits at the same indent,
	// YAML allows "key:\n- a\n- b".
	d.pop(func(n *node) bool { return n.indent > indent })
	if len(d.stack) == 0 {
		return errors.New("sequence item without a parent key")
	}
	parent := d.top()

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
	if parent.kind == kindMap {
		return errors.New("a list item can't follow the keys of a mapping")
	}

	start := indent + 1 + (len(s) - 1 - len(rest))
	parent.items = append(parent.items, &item{line: idx, vstart: start, vend: len(body), value: val})
	parent.kind = kindSeq
	d.touch(parent, idx)
	d.noteUnit(parent, indent)
	return nil
}

// touch records that line idx belongs to n and to everything above it.
func (d *YAMLDoc) touch(n *node, idx int) {
	for p := n; p != nil; p = p.parent {
		if idx > p.last {
			p.last = idx
		}
	}
}

func (d *YAMLDoc) noteUnit(parent *node, indent int) {
	if d.unit == 0 && parent != d.root && indent > parent.indent {
		d.unit = indent - parent.indent
	}
}

func (d *YAMLDoc) step() int {
	if d.unit > 0 {
		return d.unit
	}
	return 2
}

func (d *YAMLDoc) eol() string {
	if d.crlf {
		return "\r"
	}
	return ""
}

func joinName(parent, part string) string {
	if parent == "" {
		return part
	}
	return parent + "_" + part
}

// Update changes the document so that it holds what entries say, as described
// at YAMLDoc. If it returns an error the document must be thrown away.
func (d *YAMLDoc) Update(entries []Entry) error {
	if d.updated {
		return errors.New("Update was already called")
	}
	d.updated = true

	want := make(map[string]string, len(entries))
	lineOf := make(map[string]int, len(entries))
	var order []string
	for _, e := range entries {
		if _, dup := want[e.Name]; !dup {
			order = append(order, e.Name)
		}
		want[e.Name] = e.Value // the last one wins, like in a shell
		lineOf[e.Name] = e.Line
	}

	// An empty .env is far more likely to be a file caught half written, or a
	// mistake, than a wish to blank the YAML.
	if len(entries) == 0 && hasValues(d.root) {
		return errors.New("the .env file has no entries, not removing every value from the YAML")
	}

	d.deleted = make(map[int]bool)
	d.after = make(map[int][]string)

	seen := make(map[string]bool, len(entries))
	d.sync(d.root, want, seen)

	for _, name := range order {
		if seen[name] {
			continue
		}
		if err := d.add(name, want[name]); err != nil {
			return fmt.Errorf("line %d: %w", lineOf[name], err)
		}
	}

	d.renderAdds(d.root)
	return nil
}

func hasValues(n *node) bool {
	for _, c := range n.children {
		if c.kind == kindScalar || c.kind == kindSeq || (c.kind == kindMap && hasValues(c)) {
			return true
		}
	}
	return false
}

// sync brings the keys that are in the file in line with want.
func (d *YAMLDoc) sync(n *node, want map[string]string, seen map[string]bool) {
	for _, c := range n.children {
		switch c.kind {
		case kindMap:
			d.sync(c, want, seen)

		case kindScalar:
			v, ok := want[c.name]
			if !ok {
				d.deleted[c.line] = true
				continue
			}
			seen[c.name] = true
			if v != c.value {
				d.replace(c.line, c.vstart, c.vend, v)
			}

		case kindSeq:
			v, ok := want[c.name]
			if !ok {
				d.deleted[c.line] = true
				for _, it := range c.items {
					d.deleted[it.line] = true
				}
				continue
			}
			seen[c.name] = true
			d.syncSeq(c, v)
		}
	}
}

func (d *YAMLDoc) syncSeq(c *node, v string) {
	old := c.items

	// Compare joined first: an item that holds a comma looks like two in the
	// .env, and an untouched list must stay untouched.
	cur := make([]string, len(old))
	for i, it := range old {
		cur[i] = it.value
	}
	if strings.Join(cur, ",") == v {
		return
	}

	vals := strings.Split(v, ",")
	k := min(len(old), len(vals))
	for i := 0; i < k; i++ {
		if old[i].value != vals[i] {
			d.replace(old[i].line, old[i].vstart, old[i].vend, vals[i])
		}
	}
	for _, it := range old[k:] {
		d.deleted[it.line] = true
	}
	if len(vals) > k {
		// more items: copy the look of the last one ("  - ", "- ", ...)
		tail := old[len(old)-1]
		prefix := d.lines[tail.line][:tail.vstart]
		for _, x := range vals[k:] {
			d.insertAfter(tail.line, prefix+renderScalar(x)+d.eol())
		}
	}
}

// replace swaps the value at [start:end) of a line, keeping its quote style.
func (d *YAMLDoc) replace(line, start, end int, v string) {
	l := d.lines[line]
	d.lines[line] = l[:start] + renderLike(l[start:end], v) + l[end:]
}

func (d *YAMLDoc) insertAfter(line int, text ...string) {
	d.after[line] = append(d.after[line], text...)
}

// add puts an entry that no existing key matches into the tree. The lines are
// written later, by renderAdds.
func (d *YAMLDoc) add(name, value string) error {
	m := d.root
	var rem string // what is left of name below m
	for {
		rem = name
		if m != d.root {
			rem = name[len(m.name)+1:]
		}

		var next *node
		for _, c := range m.children {
			if c.part == rem {
				return d.fill(c, name, value)
			}
			if (c.kind == kindMap || c.kind == kindEmpty) && strings.HasPrefix(rem, c.part+"_") &&
				(next == nil || len(c.part) > len(next.part)) {
				next = c
			}
		}
		if next == nil {
			break
		}
		m = next
	}

	segs := segments(m, rem) // before adding anything: it looks at m's keys
	items, isList := splitList(value)

	parent := m
	for i, seg := range segs {
		n := &node{key: strings.ToLower(seg), part: seg, parent: parent, line: -1, last: -1}
		n.name = joinName(parent.name, seg)

		if parent.kind == kindEmpty {
			parent.kind = kindMap
		}
		parent.children = append(parent.children, n)

		switch {
		case i < len(segs)-1:
			n.kind = kindMap
		case isList:
			n.kind, n.vals = kindSeq, items
		default:
			n.kind, n.value = kindScalar, value
		}
		parent = n
	}
	return nil
}

// fill gives a value to a key that is in the file but has none ("key:").
func (d *YAMLDoc) fill(c *node, name, value string) error {
	if c.kind != kindEmpty || c.line < 0 {
		return fmt.Errorf("%s can't be both a value and the parent of other keys", name)
	}

	if items, ok := splitList(value); ok {
		c.kind = kindSeq
		pad := strings.Repeat(" ", c.indent+d.step())
		for _, it := range items {
			d.insertAfter(c.line, pad+"- "+renderScalar(it)+d.eol())
		}
		return nil
	}

	l := d.lines[c.line]
	d.lines[c.line] = l[:c.colon] + " " + renderScalar(value) + l[c.colon:]
	c.kind = kindScalar
	return nil
}

// segments splits what is left of an env name into keys. Normally that is one
// key per "_". Names with empty parts ("A__B", "_X") stay one key, and so do
// parts that would repeat a key m already has as a plain value.
func segments(m *node, rem string) []string {
	if rem == "" || strings.HasPrefix(rem, "_") || strings.HasSuffix(rem, "_") || strings.Contains(rem, "__") {
		return []string{rem}
	}

	tokens := strings.Split(rem, "_")
	k := 1
	for k < len(tokens) && hasChild(m, strings.Join(tokens[:k], "_")) {
		k++
	}
	return append([]string{strings.Join(tokens[:k], "_")}, tokens[k:]...)
}

func hasChild(m *node, part string) bool {
	for _, c := range m.children {
		if c.part == part {
			return true
		}
	}
	return false
}

// splitList reads "a,b,c" as a list. Empty items and blanks around an item
// mean it is probably prose ("Hello, world"), not a list.
func splitList(v string) ([]string, bool) {
	if !strings.Contains(v, ",") {
		return nil, false
	}
	items := strings.Split(v, ",")
	for _, it := range items {
		if it == "" || it != strings.TrimSpace(it) {
			return nil, false
		}
	}
	return items, true
}

// renderAdds writes the lines for keys that Update added, below n's last line.
// Deeper keys go first, so that when two blocks end on the same line the inner
// one comes out above the outer one.
func (d *YAMLDoc) renderAdds(n *node) {
	for _, c := range n.children {
		if c.line >= 0 && c.kind == kindMap {
			d.renderAdds(c)
		}
	}

	var out []string
	indent := d.childIndent(n)
	for _, c := range n.children {
		if c.line < 0 {
			out = d.render(out, c, indent)
		}
	}
	if len(out) == 0 {
		return
	}

	at := n.last
	if n == d.root {
		at = d.lastContent
	}
	d.insertAfter(at, out...)
}

// childIndent is the indent for keys added below n: that of its keys already
// in the file, or one step in.
func (d *YAMLDoc) childIndent(n *node) int {
	for _, c := range n.children {
		if c.line >= 0 {
			return c.indent
		}
	}
	if n == d.root {
		return 0
	}
	return n.indent + d.step()
}

func (d *YAMLDoc) render(out []string, c *node, indent int) []string {
	pad := strings.Repeat(" ", indent)
	eol := d.eol()

	switch c.kind {
	case kindMap:
		out = append(out, pad+c.key+":"+eol)
		for _, g := range c.children {
			out = d.render(out, g, indent+d.step())
		}
	case kindSeq:
		out = append(out, pad+c.key+":"+eol)
		itemPad := strings.Repeat(" ", indent+d.step())
		for _, v := range c.vals {
			out = append(out, itemPad+"- "+renderScalar(v)+eol)
		}
	default:
		out = append(out, pad+c.key+": "+renderScalar(c.value)+eol)
	}
	return out
}

// WriteTo writes the document. Without a call to Update that is the input.
func (d *YAMLDoc) WriteTo(w io.Writer) (int64, error) {
	var out []string
	out = append(out, d.after[-1]...)
	for i, l := range d.lines {
		if !d.deleted[i] {
			out = append(out, l)
		}
		out = append(out, d.after[i]...)
	}

	bw := bufio.NewWriter(w)
	var n int64
	for i, l := range out {
		c, _ := bw.WriteString(l)
		n += int64(c)
		if i < len(out)-1 || !d.noFinalNewline {
			bw.WriteByte('\n')
			n++
		}
	}
	return n, bw.Flush()
}

// renderLike writes v the way the value it replaces was written.
func renderLike(orig, v string) string {
	switch {
	case strings.HasPrefix(orig, `"`):
		return strconv.Quote(v)
	case strings.HasPrefix(orig, `'`) && singleQuotable(v):
		return "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	return renderScalar(v)
}

func singleQuotable(v string) bool {
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// renderScalar writes v plain if that reads back as v, double quoted otherwise.
// Both Converter and YAML parsers read the result as v.
func renderScalar(v string) string {
	if plainSafe(v) {
		return v
	}
	return strconv.Quote(v)
}

func plainSafe(v string) bool {
	if v == "" || v != strings.TrimSpace(v) {
		return false
	}

	switch v[0] {
	case ',', '[', ']', '{', '}', '#', '&', '*', '!', '|', '>', '\'', '"', '%', '@', '`':
		return false
	case '-', '?', ':':
		if len(v) == 1 || v[1] == ' ' {
			return false
		}
	}
	if strings.Contains(v, ": ") || strings.Contains(v, " #") || strings.HasSuffix(v, ":") {
		return false
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}

	switch strings.ToLower(v) {
	case "~", "null":
		return false
	}
	return true
}
