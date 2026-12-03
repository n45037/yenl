package env

import (
	"bytes"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"
)

func feedDoc(t *testing.T, src string, chunkSize int) *YAMLDoc {
	t.Helper()

	d := NewYAMLDoc()
	if chunkSize <= 0 {
		chunkSize = len(src) + 1
	}
	buf := make([]byte, chunkSize)
	for off := 0; off < len(src); off += chunkSize {
		n := copy(buf, src[off:])
		err := d.Callback(buf[:n])
		for i := range buf {
			buf[i] = 'X'
		}
		if err != nil {
			t.Fatalf("yaml: %v", err)
		}
	}
	if err := d.Flush(); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	return d
}

func docText(t *testing.T, d *YAMLDoc) string {
	t.Helper()
	var b bytes.Buffer
	if _, err := d.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// patch applies the .env text to the YAML text.
func patch(t *testing.T, yamlSrc, envSrc string) (string, error) {
	t.Helper()
	entries, err := parseEnv(t, envSrc, 0)
	if err != nil {
		t.Fatalf("env: %v", err)
	}
	d := feedDoc(t, yamlSrc, 0)
	if err := d.Update(entries); err != nil {
		return "", err
	}
	return docText(t, d), nil
}

// forward is what Converter writes for the YAML text.
func forward(t *testing.T, yamlSrc string) string {
	t.Helper()
	out, err := convert(t, yamlSrc, 0)
	if err != nil {
		t.Fatalf("converter: %v\n%s", err, yamlSrc)
	}
	return out
}

// tweak takes the env a YAML file produces, sets some names (existing ones
// change, new ones are appended) and drops others.
func tweak(t *testing.T, yamlSrc string, set [][2]string, drop ...string) string {
	t.Helper()
	entries, err := parseEnv(t, forward(t, yamlSrc), 0)
	if err != nil {
		t.Fatal(err)
	}

	dropped := map[string]bool{}
	for _, d := range drop {
		dropped[d] = true
	}
	vals := map[string]string{}
	var order []string
	for _, e := range entries {
		if !dropped[e.Name] {
			vals[e.Name] = e.Value
			order = append(order, e.Name)
		}
	}
	for _, kv := range set {
		if _, ok := vals[kv[0]]; !ok {
			order = append(order, kv[0])
		}
		vals[kv[0]] = kv[1]
	}

	var b strings.Builder
	for _, n := range order {
		fmt.Fprintf(&b, "%s=%q\n", n, vals[n])
	}
	return b.String()
}

const appYAML = `# app config
name: demo   # the name
port: 8080

db:
  host: localhost
  tags:
    - a
    - b
  quoted: "x y"
  single: 'it''s'
empty:
`

func TestYAMLDoc_NothingToChange(t *testing.T) {
	docs := map[string]string{
		"app":                   appYAML,
		"the sample env.yaml":   "my_var: abcd\nmy_var2: efgh\nher_var99: 1209423\n\nmy_array:\n  - val1\n  - val2\n  - val3\n\nmy_obj:\n  name: an object or smth\n  content: abcdef\n\nmy_obj1:\n",
		"same indent list":      "tags:\n- a\n- b\nnext: c\n",
		"four spaces":           "db:\n    host: x\n    creds:\n        user: u\n",
		"CRLF":                  "a: 1\r\nl:\r\n  - x\r\n  - y\r\n",
		"no final newline":      "a: 1\nl:\n  - x\n  - y",
		"comments everywhere":   "# head\n---\na: 1 # t\n\n  # c\nb: x#y\nc: don't # c\nd:   # on a parent\n  e: 2\n",
		"quotes":                "a: \"x: y\"\nb: 'it''s'\nc: \"tab\\there\"\nd: \"# no\"\ne: \"\"\nl:\n  - \"p: q\"\n  - \"a,b\"\n",
		"flow style and colons": "list: [a, b]\nurl: http://localhost:8080/x\ntime: 12:30:00\n",
		"unicode":               "greeting: café ☘\nl:\n  - ☘\n  - é\n",
		"empty":                 "",
		"only comments":         "# nothing here\n\n",
	}

	for name, src := range docs {
		t.Run(name, func(t *testing.T) {
			// untouched without any Update
			if got := docText(t, feedDoc(t, src, 0)); got != src {
				t.Fatalf("WriteTo changed the input:\n%q\n%q", got, src)
			}
			// and untouched after applying what Converter wrote for it
			env := forward(t, src)
			if env == "" {
				return
			}
			got, err := patch(t, src, env)
			if err != nil {
				t.Fatal(err)
			}
			if got != src {
				t.Fatalf("round trip changed the YAML:\n--- got\n%s\n--- want\n%s", got, src)
			}
		})
	}
}

func TestYAMLDoc_Changes(t *testing.T) {
	tests := []struct {
		name string
		set  [][2]string
		drop []string
		want string // the whole document
	}{
		{
			name: "a value is replaced and its comment stays",
			set:  [][2]string{{"NAME", "demo2"}},
			want: strings.Replace(appYAML, "name: demo   # the name", "name: demo2   # the name", 1),
		},
		{
			name: "quoting is kept",
			set:  [][2]string{{"DB_QUOTED", "p: q"}, {"DB_SINGLE", "o'k"}},
			want: strings.NewReplacer(`quoted: "x y"`, `quoted: "p: q"`, `single: 'it''s'`, `single: 'o''k'`).Replace(appYAML),
		},
		{
			name: "quoting is kept even when the new value would not need it",
			set:  [][2]string{{"DB_QUOTED", "abc"}, {"DB_SINGLE", "def"}},
			want: strings.NewReplacer(`quoted: "x y"`, `quoted: "abc"`, `single: 'it''s'`, `single: 'def'`).Replace(appYAML),
		},
		{
			name: "list grows",
			set:  [][2]string{{"DB_TAGS", "a,b,c"}},
			want: strings.Replace(appYAML, "    - b\n", "    - b\n    - c\n", 1),
		},
		{
			name: "list shrinks and changes",
			set:  [][2]string{{"DB_TAGS", "z"}},
			want: strings.Replace(appYAML, "    - a\n    - b\n", "    - z\n", 1),
		},
		{
			name: "a value goes",
			drop: []string{"PORT"},
			want: strings.Replace(appYAML, "port: 8080\n", "", 1),
		},
		{
			name: "a list goes with its items",
			drop: []string{"DB_TAGS"},
			want: strings.Replace(appYAML, "  tags:\n    - a\n    - b\n", "", 1),
		},
		{
			name: "a key with nothing under it stays, it never had an entry",
			drop: []string{"PORT", "DB_HOST", "DB_TAGS", "DB_QUOTED", "DB_SINGLE"},
			want: "# app config\nname: demo   # the name\n\ndb:\nempty:\n",
		},
		{
			name: "new top level value goes to the end",
			set:  [][2]string{{"NEW", "1"}},
			want: appYAML + "new: 1\n",
		},
		{
			name: "new name is split at the underscores",
			set:  [][2]string{{"NEW_KEY", "1"}, {"NEW_OTHER_DEEP", "2"}},
			want: appYAML + "new:\n  key: 1\n  other:\n    deep: 2\n",
		},
		{
			name: "new key goes below the deepest existing parent",
			set:  [][2]string{{"DB_PORT", "5432"}},
			want: strings.Replace(appYAML, "  single: 'it''s'\n", "  single: 'it''s'\n  port: 5432\n", 1),
		},
		{
			name: "new nested key below an existing parent",
			set:  [][2]string{{"DB_POOL_SIZE", "10"}},
			want: strings.Replace(appYAML, "  single: 'it''s'\n", "  single: 'it''s'\n  pool:\n    size: 10\n", 1),
		},
		{
			name: "a name that runs into an existing value keeps its parts together",
			set:  [][2]string{{"DB_HOST_NAME", "h"}},
			want: strings.Replace(appYAML, "  single: 'it''s'\n", "  single: 'it''s'\n  host_name: h\n", 1),
		},
		{
			name: "a key with nothing under it can get children",
			set:  [][2]string{{"EMPTY_X", "1"}},
			want: appYAML + "  x: 1\n",
		},
		{
			name: "a key with nothing under it can get a value",
			set:  [][2]string{{"EMPTY", "v"}},
			want: strings.Replace(appYAML, "empty:\n", "empty: v\n", 1),
		},
		{
			name: "a key with nothing under it can get a list",
			set:  [][2]string{{"EMPTY", "p,q"}},
			want: appYAML + "  - p\n  - q\n",
		},
		{
			name: "commas with blanks are prose, not a list",
			set:  [][2]string{{"MSG", "Hello, world"}, {"LIST", "a,b"}},
			want: appYAML + "msg: Hello, world\nlist:\n  - a\n  - b\n",
		},
		{
			name: "values that need quotes get them",
			set:  [][2]string{{"A", "x: y"}, {"B", " lead"}, {"C", ""}, {"D", "# c"}, {"E", "multi\nline"}},
			want: appYAML + "a: \"x: y\"\nb: \" lead\"\nc: \"\"\nd: \"# c\"\ne: \"multi\\nline\"\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := patch(t, appYAML, tweak(t, appYAML, tt.set, tt.drop...))
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("\n--- got\n%s\n--- want\n%s", got, tt.want)
			}
		})
	}
}

func TestYAMLDoc_Layouts(t *testing.T) {
	tests := []struct {
		name, yaml string
		set        [][2]string
		want       string
	}{
		{
			name: "list with the dashes at the indent of its key",
			yaml: "tags:\n- a\n- b\nnext: c\n",
			set:  [][2]string{{"TAGS", "a,b,c"}},
			want: "tags:\n- a\n- b\n- c\nnext: c\n",
		},
		{
			name: "four space indentation is followed",
			yaml: "db:\n    host: x\n",
			set:  [][2]string{{"DB_PORT", "1"}, {"DB_POOL_SIZE", "2"}},
			want: "db:\n    host: x\n    port: 1\n    pool:\n        size: 2\n",
		},
		{
			name: "CRLF is kept, also on new lines",
			yaml: "a: 1\r\nb:\r\n  - x\r\n",
			set:  [][2]string{{"A", "2"}, {"B", "x,y"}, {"NEW", "z"}, {"N2_K", "1"}},
			want: "a: 2\r\nb:\r\n  - x\r\n  - y\r\nnew: z\r\nn2:\r\n  k: 1\r\n",
		},
		{
			name: "a missing final newline stays missing",
			yaml: "a: 1\nl:\n  - x",
			set:  [][2]string{{"L", "x,y"}, {"B", "2"}},
			want: "a: 1\nl:\n  - x\n  - y\nb: 2",
		},
		{
			name: "new keys go above blank lines and comments that follow the block",
			yaml: "db:\n  host: x\n\n# next\nother: 1\n",
			set:  [][2]string{{"DB_PORT", "1"}},
			want: "db:\n  host: x\n  port: 1\n\n# next\nother: 1\n",
		},
		{
			name: "new keys go to the end of the content, not after trailing blank lines",
			yaml: "a: 1\n\n\n",
			set:  [][2]string{{"B", "2"}},
			want: "a: 1\nb: 2\n\n\n",
		},
		{
			name: "inner blocks come out above outer ones that end on the same line",
			yaml: "g:\n  p:\n    x: 1\n",
			set:  [][2]string{{"G_Q", "3"}, {"G_P_Y", "2"}},
			want: "g:\n  p:\n    x: 1\n    y: 2\n  q: 3\n",
		},
		{
			name: "entries that share a new prefix share the parent",
			yaml: "a: 1\n",
			set:  [][2]string{{"X_A", "1"}, {"Y_B", "2"}, {"X_C", "3"}},
			want: "a: 1\nx:\n  a: 1\n  c: 3\ny:\n  b: 2\n",
		},
		{
			name: "a document with only comments",
			yaml: "# nothing yet\n",
			set:  [][2]string{{"A", "1"}},
			want: "# nothing yet\na: 1\n",
		},
		{
			name: "an empty document",
			yaml: "",
			set:  [][2]string{{"A", "1"}},
			want: "a: 1\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := tweak(t, tt.yaml, tt.set)
			got, err := patch(t, tt.yaml, env)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("\n--- got\n%q\n--- want\n%q", got, tt.want)
			}
		})
	}
}

func TestYAMLDoc_Errors(t *testing.T) {
	t.Run("a name can't be a value and a parent at once", func(t *testing.T) {
		_, err := patch(t, "db:\n  host: x\n", "DB_HOST=\"x\"\nDB=\"y\"\n")
		if err == nil || !strings.Contains(err.Error(), "line 2: DB can't be both a value and the parent") {
			t.Fatalf("got %v", err)
		}
		// same thing when both are new
		_, err = patch(t, "", "A_B=\"1\"\nA=\"2\"\n")
		if err == nil || !strings.Contains(err.Error(), "line 2: A can't be both") {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("a value first, then a longer name, is fine", func(t *testing.T) {
		got, err := patch(t, "", "A=\"1\"\nA_B=\"2\"\n")
		if err != nil {
			t.Fatal(err)
		}
		if want := "a: 1\na_b: 2\n"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("an empty .env does not wipe the YAML", func(t *testing.T) {
		_, err := patch(t, appYAML, "# nothing\n")
		if err == nil || !strings.Contains(err.Error(), "no entries") {
			t.Fatalf("got %v", err)
		}
		// but there is nothing to wipe in a file with no values
		got, err := patch(t, "# c\nempty:\n", "")
		if err != nil || got != "# c\nempty:\n" {
			t.Fatalf("got %q, %v", got, err)
		}
	})

	t.Run("Update only once", func(t *testing.T) {
		d := feedDoc(t, "a: 1\n", 0)
		if err := d.Update([]Entry{{Name: "A", Value: "2"}}); err != nil {
			t.Fatal(err)
		}
		if err := d.Update(nil); err == nil {
			t.Fatal("second Update should fail")
		}
	})

	// the YAML it can't read is the YAML Converter can't read
	for name, tc := range map[string]struct{ src, want string }{
		"block scalar":      {"a: 1\nb: |\n  text\n", "line 2: block scalars"},
		"tab indent":        {"a:\n\t- x\n", "line 2: tab indentation"},
		"orphan item":       {"- x\n", "line 1: sequence item without a parent"},
		"array of objects":  {"u:\n  - name: ann\n", "line 2: array items must be scalars"},
		"not a key":         {"a: 1\njust text\n", "line 2: expected"},
		"key after a list":  {"a:\n  - x\n  b: 1\n", "line 3: a key can't follow the items of a list"},
		"item after a key":  {"a:\n  b: 1\n  - x\n", "line 3: a list item can't follow the keys of a mapping"},
		"two lists, no key": {"a:\n  - x\n- y\n", ""},
	} {
		t.Run("template: "+name, func(t *testing.T) {
			d := NewYAMLDoc()
			err := d.Callback([]byte(tc.src))
			if err == nil {
				err = d.Flush()
			}
			if tc.want == "" {
				return // accepted, like Converter does
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// Without a YAML to learn from, the names are all there is: every "_" is a
// level. This is also why the YAML that is already there matters.
func TestYAMLDoc_NoTemplateReadsUnderscoresAsLevels(t *testing.T) {
	const sample = "my_var: abcd\nmy_var2: efgh\nher_var99: 1209423\n\nmy_array:\n  - val1\n  - val2\n  - val3\n\nmy_obj:\n  name: an object or smth\n  content: abcdef\n\nmy_obj1:\n"
	env := forward(t, sample)

	fresh, err := patch(t, "", env)
	if err != nil {
		t.Fatal(err)
	}
	want := `my:
  var: abcd
  var2: efgh
  array:
    - val1
    - val2
    - val3
  obj:
    name: an object or smth
    content: abcdef
her:
  var99: 1209423
`
	if fresh != want {
		t.Fatalf("\n--- got\n%s\n--- want\n%s", fresh, want)
	}
	// still the same data
	if forward(t, fresh) == env {
		t.Log("same order too")
	}
	if a, b := pairs(t, forward(t, fresh)), pairs(t, env); a != b {
		t.Fatalf("data differs:\n%s\n%s", a, b)
	}

	// with the original as the template it comes back as it was, byte for byte
	got, err := patch(t, sample, env)
	if err != nil {
		t.Fatal(err)
	}
	if got != sample {
		t.Fatalf("with a template:\n%s\nwant\n%s", got, sample)
	}
}

// pairs renders an env text as sorted NAME=value lines, to compare data and not order.
func pairs(t *testing.T, envText string) string {
	t.Helper()
	entries, err := parseEnv(t, envText, 0)
	if err != nil {
		t.Fatal(err)
	}
	last := map[string]string{}
	for _, e := range entries {
		last[e.Name] = e.Value
	}
	var lines []string
	for n, v := range last {
		lines = append(lines, fmt.Sprintf("%s=%q", n, v))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func TestYAMLDoc_ChunkBoundaries(t *testing.T) {
	env := tweak(t, appYAML, [][2]string{{"NAME", "x"}, {"DB_TAGS", "a,b,c"}, {"DB_NEW_KEY", "1"}, {"TOP", "2"}}, "PORT")
	entries, err := parseEnv(t, env, 0)
	if err != nil {
		t.Fatal(err)
	}

	want := func() string {
		d := feedDoc(t, appYAML, 0)
		if err := d.Update(entries); err != nil {
			t.Fatal(err)
		}
		return docText(t, d)
	}()

	for size := 1; size <= len(appYAML)+1; size++ {
		d := feedDoc(t, appYAML, size)
		if err := d.Update(entries); err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if got := docText(t, d); got != want {
			t.Fatalf("size %d: differs\n%s\nwant\n%s", size, got, want)
		}
	}
}

// Whatever renderScalar writes must read back as the same string, both for
// Converter (which is what yenl itself uses) and for the value of a list item,
// where a ": " would turn the item into a mapping.
func TestRenderScalar_ReadsBack(t *testing.T) {
	for _, v := range weirdValues {
		for ctx, tmpl := range map[string]string{"value": "k: %s\n", "list item": "k:\n  - %s\n"} {
			src := fmt.Sprintf(tmpl, renderScalar(v))
			got, err := convert(t, src, 0)
			if err != nil {
				t.Fatalf("%s %q rendered as %q: %v", ctx, v, renderScalar(v), err)
			}
			if want := fmt.Sprintf("K=%q\n", v); got != want {
				t.Fatalf("%s %q rendered as %q: read back as %q", ctx, v, renderScalar(v), got)
			}
		}
	}
}

var weirdValues = []string{
	"plain", "two words", "", " ", " lead", "trail ", "a: b", "a:b", "x:", ":", "# c", "a #c", "a#c", "- y", "-", "-5", "?", "? q",
	"'q'", `"dq"`, `it's`, `say "hi"`, "multi\nline", "tab\there", "a,b", "a, b", ",", "é", "café ☘", "null", "NULL", "~", "true", "yes",
	"[x]", "{y}", "*star", "&amp", "!bang", "%pct", "@at", "`bt", "|", ">", "|-", "0x10", "12:30:00", "http://h:80/p", `back\slash`, `"`, `'`,
	"---", "...", "a\\nb", "ctrl\x01char", "del\x7f",
}

// ---- randomized checks ----

var (
	genKeys    = []string{"a", "b", "my_var", "x1", "db", "host", "list", "Port", "k2", "api_key", "name", "url", "Z"}
	genScalars = []string{"plain", "two words", "1209423", `"quoted: x"`, `'it''s'`, `""`, "http://localhost:8080/x", "[a, b]", "x#y", `"# not a comment"`, "café ☘", `"tab\there"`, "-5", "true", "12:30:00", `"a,b"`}
	genItems   = []string{"one", "two words", `"a,b"`, `'x y'`, "3", `"p: q"`, "é"}
)

type yamlGen struct {
	r        *rand.Rand
	lines    []string
	used     map[string]bool // env names of values, they must be unique
	unit     int
	sameDash bool
}

func (g *yamlGen) noise(indent int) {
	switch n := g.r.Intn(10); {
	case n < 2:
		g.lines = append(g.lines, "")
	case n < 4:
		g.lines = append(g.lines, strings.Repeat(" ", g.r.Intn(indent+1))+"# a comment")
	}
}

func (g *yamlGen) note() string {
	if g.r.Intn(4) == 0 {
		return strings.Repeat(" ", 1+g.r.Intn(3)) + "# note"
	}
	return ""
}

func (g *yamlGen) block(prefix string, indent, depth int) {
	pad := strings.Repeat(" ", indent)
	picked := map[string]bool{}

	for i, n := 0, 1+g.r.Intn(6); i < n; i++ {
		k := genKeys[g.r.Intn(len(genKeys))]
		if picked[k] {
			continue
		}
		picked[k] = true
		name := joinName(prefix, strings.ToUpper(k))

		g.noise(indent)
		switch c := g.r.Intn(20); {
		case c < 11:
			if g.used[name] {
				continue
			}
			g.used[name] = true
			g.lines = append(g.lines, pad+k+": "+genScalars[g.r.Intn(len(genScalars))]+g.note())

		case c < 15:
			if g.used[name] {
				continue
			}
			g.used[name] = true
			g.lines = append(g.lines, pad+k+":"+g.note())
			itemPad := pad + strings.Repeat(" ", g.unit)
			if g.sameDash {
				itemPad = pad
			}
			for j, m := 0, 1+g.r.Intn(4); j < m; j++ {
				g.noise(indent + g.unit)
				g.lines = append(g.lines, itemPad+"- "+genItems[g.r.Intn(len(genItems))]+g.note())
			}

		case c < 18 && depth < 3:
			g.lines = append(g.lines, pad+k+":"+g.note())
			g.block(name, indent+g.unit, depth+1)

		default:
			g.lines = append(g.lines, pad+k+":"+g.note())
		}
	}
}

func genYAML(seed int64) string {
	g := &yamlGen{r: rand.New(rand.NewSource(seed)), used: map[string]bool{}}
	g.unit = []int{2, 4}[g.r.Intn(2)]
	g.sameDash = g.r.Intn(3) == 0

	if g.r.Intn(3) == 0 {
		g.lines = append(g.lines, "# header", "---")
	}
	g.block("", 0, 0)

	eol := "\n"
	if g.r.Intn(4) == 0 {
		eol = "\r\n"
	}
	out := strings.Join(g.lines, eol)
	if len(g.lines) > 0 && g.r.Intn(4) != 0 {
		out += eol
	}
	return out
}

// The property the whole feature rests on: whatever YAML yenl turns into a
// .env file, that .env file turns back into the very same YAML.
func TestYAMLDoc_RandomRoundTripIsExact(t *testing.T) {
	for seed := int64(0); seed < 1500; seed++ {
		src := genYAML(seed)
		env := forward(t, src)
		entries, err := parseEnv(t, env, 0)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}

		for _, size := range []int{0, 3} {
			d := feedDoc(t, src, size)
			if err := d.Update(entries); err != nil {
				t.Fatalf("seed %d: %v\n%s", seed, err, src)
			}
			if got := docText(t, d); got != src {
				t.Fatalf("seed %d, chunk size %d: the YAML changed\n--- got\n%s\n--- want\n%s\n--- env\n%s", seed, size, got, src, env)
			}
		}
	}
}

// After changing, dropping and adding entries, the YAML must say exactly what
// the .env says (compared as data, since lines move).
func TestYAMLDoc_RandomEditsMatchTheEnv(t *testing.T) {
	newNames := []string{"QQ1_A", "QQ1_B", "RR2", "QQ3_C_D", "ZZ_E"}

	for seed := int64(0); seed < 1500; seed++ {
		r := rand.New(rand.NewSource(seed))
		src := genYAML(seed)

		entries, err := parseEnv(t, forward(t, src), 0)
		if err != nil {
			t.Fatal(err)
		}

		var set [][2]string
		var drop []string
		for _, e := range entries {
			switch n := r.Intn(10); {
			case n < 3:
				set = append(set, [2]string{e.Name, weirdValues[r.Intn(len(weirdValues))]})
			case n < 4:
				drop = append(drop, e.Name)
			}
		}
		for _, n := range newNames {
			if r.Intn(3) == 0 {
				set = append(set, [2]string{n, weirdValues[r.Intn(len(weirdValues))]})
			}
		}

		env := tweak(t, src, set, drop...)
		if env == "" {
			continue // would be refused, see TestYAMLDoc_Errors
		}
		got, err := patch(t, src, env)
		if err != nil {
			t.Fatalf("seed %d: %v\n--- yaml\n%s\n--- env\n%s", seed, err, src, env)
		}
		if a, b := pairs(t, forward(t, got)), pairs(t, env); a != b {
			t.Fatalf("seed %d: the YAML does not say what the .env says\n--- yaml\n%s\n--- result\n%s\n--- got\n%s\n--- want\n%s", seed, src, got, a, b)
		}
	}
}

// The other way round, with no YAML to learn from: the data survives, the
// structure follows the underscores.
func TestYAMLDoc_RandomFreshConversionKeepsTheData(t *testing.T) {
	tokens := []string{"A", "B", "C1", "DB", "HOST", "X", "Y2"}
	odd := []string{"A__B", "_X", "Y_", "Q__"}

	for seed := int64(0); seed < 1500; seed++ {
		r := rand.New(rand.NewSource(seed))

		var names []string
		clash := func(n string) bool {
			for _, o := range names {
				if o == n || strings.HasPrefix(n, o+"_") || strings.HasPrefix(o, n+"_") {
					return true
				}
			}
			return false
		}
		for i, n := 0, 1+r.Intn(8); i < n; i++ {
			var name string
			if r.Intn(8) == 0 {
				name = odd[r.Intn(len(odd))]
			} else {
				parts := make([]string, 1+r.Intn(3))
				for j := range parts {
					parts[j] = tokens[r.Intn(len(tokens))]
				}
				name = strings.Join(parts, "_")
			}
			if !clash(name) {
				names = append(names, name)
			}
		}

		var b strings.Builder
		for _, n := range names {
			fmt.Fprintf(&b, "%s=%q\n", n, weirdValues[r.Intn(len(weirdValues))])
		}
		env := b.String()

		fresh, err := patch(t, "", env)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, env)
		}
		if a, b := pairs(t, forward(t, fresh)), pairs(t, env); a != b {
			t.Fatalf("seed %d: data differs\n--- env\n%s\n--- yaml\n%s\n--- got\n%s\n--- want\n%s", seed, env, fresh, a, b)
		}
	}
}
