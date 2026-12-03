package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func setMTime(t *testing.T, path string, unix int64) {
	t.Helper()
	ts := time.Unix(unix, 0)
	if err := os.Chtimes(path, ts, ts); err != nil {
		t.Fatal(err)
	}
}

func fileIs(path, want string) func() bool {
	return func() bool { b, err := os.ReadFile(path); return err == nil && string(b) == want }
}

func TestWatch_TwoWay_EnvChangesUpdateTheYAML(t *testing.T) {
	dir := t.TempDir()
	y, e := filepath.Join(dir, "config.yaml"), filepath.Join(dir, ".env")
	writeFile(t, y, cfgYAML)

	stop := startWatch(t, func(ctx context.Context) error {
		return Watch(ctx, Options{Input: y, Output: e, ChunkSize: 5, Interval: testInterval})
	})
	waitFor(t, "the first .env", fileIs(e, cfgEnv))

	// someone edits the .env by hand: a comment, a new value, a new key, no list
	const edited = "# hand written\nNAME=\"demo2\"\nPORT=8080\nDB_HOST=\"localhost\"\nDB_NEW=\"x\"\n"
	writeFile(t, e, edited)

	const wantYAML = `# service config
name: demo2   # keep this comment
port: 8080

db:
  host: localhost
  new: x
`
	waitFor(t, "the YAML to follow the .env", fileIs(y, wantYAML))

	// the .env is the one that was edited, it must not be rewritten
	time.Sleep(20 * testInterval)
	if got := readFile(t, e); got != edited {
		t.Fatalf("the .env was rewritten: %q", got)
	}

	// and the other way round still works afterwards
	writeFile(t, y, "# service config\nname: again\n")
	waitFor(t, "the .env to follow the YAML", fileIs(e, "NAME=\"again\"\n"))

	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// Writing one file must not make the other one write, or they would never stop.
func TestWatch_TwoWay_SettlesWithoutPingPong(t *testing.T) {
	dir := t.TempDir()
	y, e := filepath.Join(dir, "config.yaml"), filepath.Join(dir, ".env")
	writeFile(t, y, cfgYAML)

	stop := startWatch(t, func(ctx context.Context) error {
		return Watch(ctx, Options{Input: y, Output: e, ChunkSize: 1024, Interval: testInterval})
	})
	waitFor(t, "the first .env", fileIs(e, cfgEnv))

	writeFile(t, e, "NAME=\"demo2\"\nPORT=\"8080\"\nDB_HOST=\"localhost\"\nDB_TAGS=\"a,b\"\n")
	waitFor(t, "the YAML to follow", func() bool { return strings.Contains(readFile(t, y), "name: demo2") })

	time.Sleep(10 * testInterval)
	yi, _ := os.Stat(y)
	ei, _ := os.Stat(e)
	time.Sleep(40 * testInterval)

	yj, _ := os.Stat(y)
	ej, _ := os.Stat(e)
	if !yi.ModTime().Equal(yj.ModTime()) || !ei.ModTime().Equal(ej.ModTime()) {
		t.Fatal("a file was written again with nothing left to do")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestWatch_TwoWay_BadEditsAreKeptOut(t *testing.T) {
	dir := t.TempDir()
	y, e := filepath.Join(dir, "config.yaml"), filepath.Join(dir, ".env")
	writeFile(t, y, cfgYAML)

	stop := startWatch(t, func(ctx context.Context) error {
		return Watch(ctx, Options{Input: y, Output: e, ChunkSize: 1024, Interval: testInterval})
	})
	waitFor(t, "the first .env", fileIs(e, cfgEnv))

	// a .env that does not parse leaves the YAML alone ...
	writeFile(t, e, "NAME=\"demo2\"\nthis is not a variable\n")
	time.Sleep(20 * testInterval)
	if got := readFile(t, y); got != cfgYAML {
		t.Fatalf("a broken .env changed the YAML: %q", got)
	}

	// ... and so does an empty one, which is much more likely a file caught
	// half written than a wish to delete everything
	writeFile(t, e, "")
	time.Sleep(20 * testInterval)
	if got := readFile(t, y); got != cfgYAML {
		t.Fatalf("an empty .env changed the YAML: %q", got)
	}

	// then a good one gets through
	writeFile(t, e, "NAME=\"fixed\"\nPORT=\"8080\"\nDB_HOST=\"localhost\"\nDB_TAGS=\"a,b\"\n")
	waitFor(t, "the YAML after the fix", func() bool { return strings.Contains(readFile(t, y), "name: fixed") })

	// a YAML that does not parse leaves the .env alone
	before := readFile(t, e)
	writeFile(t, y, "a: 1\nb: |\n  text\n")
	time.Sleep(20 * testInterval)
	if got := readFile(t, e); got != before {
		t.Fatalf("a broken YAML changed the .env: %q", got)
	}

	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestWatch_TwoWay_DeletedFiles(t *testing.T) {
	dir := t.TempDir()
	y, e := filepath.Join(dir, "config.yaml"), filepath.Join(dir, ".env")
	writeFile(t, y, cfgYAML)

	stop := startWatch(t, func(ctx context.Context) error {
		return Watch(ctx, Options{Input: y, Output: e, ChunkSize: 1024, Interval: testInterval})
	})
	waitFor(t, "the first .env", fileIs(e, cfgEnv))

	// the output is written again
	if err := os.Remove(e); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the .env to come back", fileIs(e, cfgEnv))

	// the input is waited for, and the output is not touched meanwhile
	if err := os.Remove(y); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * testInterval)
	if got := readFile(t, e); got != cfgEnv {
		t.Fatalf("the .env changed while the YAML was gone: %q", got)
	}
	writeFile(t, y, "# back\nname: returned\n")
	waitFor(t, "the .env after the YAML returned", fileIs(e, "NAME=\"returned\"\n"))

	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// When Watch starts, and the two differ, the newer one is the truth.
func TestWatch_TwoWay_StartsFromTheNewerFile(t *testing.T) {
	const older, newer = 1_700_000_000, 1_700_001_000
	const changedEnv = "NAME=\"from env\"\nPORT=\"8080\"\nDB_HOST=\"localhost\"\nDB_TAGS=\"a,b\"\n"

	tests := []struct {
		name         string
		yamlT, envT  int64
		reverse      bool
		wantYAMLName string // what "name" ends up as in the YAML
		wantEnvName  string
	}{
		{"env is newer", older, newer, false, "from env", "from env"},
		{"YAML is newer", newer, older, false, "demo", "demo"},
		{"a tie goes to the input, the YAML", older, older, false, "demo", "demo"},
		{"a tie goes to the input, the .env", older, older, true, "from env", "from env"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			y, e := filepath.Join(dir, "config.yaml"), filepath.Join(dir, ".env")
			writeFile(t, y, cfgYAML)
			writeFile(t, e, changedEnv)
			setMTime(t, y, tt.yamlT)
			setMTime(t, e, tt.envT)

			o := Options{Input: y, Output: e, ChunkSize: 1024, Interval: testInterval}
			if tt.reverse {
				o.Input, o.Output, o.Reverse = e, y, true
			}
			stop := startWatch(t, func(ctx context.Context) error { return Watch(ctx, o) })

			waitFor(t, "the YAML", func() bool {
				return strings.Contains(readFile(t, y), "name: "+tt.wantYAMLName+"   # keep this comment")
			})
			waitFor(t, "the .env", func() bool { return strings.Contains(readFile(t, e), "NAME=\""+tt.wantEnvName+"\"") })
			if err := stop(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// With -r the .env is the input, but both files are still watched.
func TestWatch_TwoWay_Reverse(t *testing.T) {
	dir := t.TempDir()
	y, e := filepath.Join(dir, "config.yaml"), filepath.Join(dir, ".env")
	writeFile(t, y, cfgYAML)
	writeFile(t, e, cfgEnv)

	stop := startWatch(t, func(ctx context.Context) error {
		return Watch(ctx, Options{Input: e, Output: y, ChunkSize: 3, Interval: testInterval, Reverse: true})
	})

	writeFile(t, e, "NAME=\"demo2\"\nPORT=\"8080\"\nDB_HOST=\"localhost\"\nDB_TAGS=\"a,b\"\n")
	waitFor(t, "the YAML to follow the .env", func() bool { return strings.Contains(readFile(t, y), "name: demo2   # keep this comment") })

	writeFile(t, y, "name: yaml side\n")
	waitFor(t, "the .env to follow the YAML", fileIs(e, "NAME=\"yaml side\"\n"))

	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestWatch_InputMustExistAndDifferFromOutput(t *testing.T) {
	dir := t.TempDir()
	y := filepath.Join(dir, "config.yaml")
	writeFile(t, y, "a: 1\n")

	for name, o := range map[string]Options{
		"same file":     {Input: y, Output: y, ChunkSize: 1024},
		"no input":      {ChunkSize: 1024},
		"input missing": {Input: filepath.Join(dir, "nope"), Output: filepath.Join(dir, "out"), ChunkSize: 1024},
		"bad chunk":     {Input: y, Output: filepath.Join(dir, "out")},
	} {
		if err := Watch(context.Background(), o); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}

// ---- pollPair, with stand-in converters ----

type pairFixture struct {
	primary, secondary string
	toS, toP           atomic.Int32
	writes             bool // whether the stand-ins touch the file they would have written
}

func newPair(t *testing.T) *pairFixture {
	t.Helper()
	dir := t.TempDir()
	return &pairFixture{primary: filepath.Join(dir, "p"), secondary: filepath.Join(dir, "s")}
}

// start runs pollPair. The stand-ins count their calls and, if f.writes is set,
// touch the file they would have written, like a real conversion does.
func (f *pairFixture) start(t *testing.T) func() error {
	t.Helper()
	return startWatch(t, func(ctx context.Context) error {
		return pollPair(ctx, testInterval, f.primary, f.secondary,
			func() error {
				f.toS.Add(1)
				if f.writes {
					writeFile(t, f.secondary, "written by toSecondary")
				}
				return nil
			},
			func() error {
				f.toP.Add(1)
				if f.writes {
					writeFile(t, f.primary, "written by toPrimary")
				}
				return nil
			})
	})
}

func (f *pairFixture) counts() (toS, toP int32) { return f.toS.Load(), f.toP.Load() }

func TestPollPair_StartingDirection(t *testing.T) {
	const older, newer = 1_700_000_000, 1_700_001_000
	tests := []struct {
		name         string
		secondary    bool // exists
		pT, sT       int64
		wantS, wantP int32
	}{
		{"no secondary yet", false, older, 0, 1, 0},
		{"secondary is newer", true, older, newer, 0, 1},
		{"secondary is older", true, newer, older, 1, 0},
		{"a tie goes to the primary", true, older, older, 1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPair(t)
			writeFile(t, f.primary, "p")
			setMTime(t, f.primary, tt.pT)
			if tt.secondary {
				writeFile(t, f.secondary, "s")
				setMTime(t, f.secondary, tt.sT)
			}
			stop := f.start(t)
			waitFor(t, "the first conversion", func() bool { s, p := f.counts(); return s+p >= 1 })
			time.Sleep(10 * testInterval)
			stop()
			if s, p := f.counts(); s != tt.wantS || p != tt.wantP {
				t.Fatalf("toSecondary=%d toPrimary=%d, want %d and %d", s, p, tt.wantS, tt.wantP)
			}
		})
	}
}

func TestPollPair_ChangesGoTheRightWay(t *testing.T) {
	f := newPair(t)
	writeFile(t, f.primary, "p")
	writeFile(t, f.secondary, "s")
	setMTime(t, f.primary, 1_700_000_000)
	setMTime(t, f.secondary, 1_700_000_000)
	stop := f.start(t)
	waitFor(t, "start", func() bool { s, _ := f.counts(); return s == 1 })

	writeFile(t, f.primary, "p changed")
	waitFor(t, "primary change", func() bool { s, _ := f.counts(); return s == 2 })

	writeFile(t, f.secondary, "s changed")
	waitFor(t, "secondary change", func() bool { _, p := f.counts(); return p == 1 })

	time.Sleep(20 * testInterval)
	stop()
	if s, p := f.counts(); s != 2 || p != 1 {
		t.Fatalf("toSecondary=%d toPrimary=%d, want 2 and 1", s, p)
	}
}

// What a conversion wrote is not a change to react to.
func TestPollPair_DoesNotReactToItsOwnWrites(t *testing.T) {
	f := newPair(t)
	f.writes = true
	writeFile(t, f.primary, "p")
	stop := f.start(t)
	waitFor(t, "start", func() bool { s, _ := f.counts(); return s == 1 })

	writeFile(t, f.primary, "p changed")
	waitFor(t, "primary change", func() bool { s, _ := f.counts(); return s == 2 })

	writeFile(t, f.secondary, "s changed")
	waitFor(t, "secondary change", func() bool { _, p := f.counts(); return p == 1 })

	time.Sleep(40 * testInterval)
	stop()
	if s, p := f.counts(); s != 2 || p != 1 {
		t.Fatalf("toSecondary=%d toPrimary=%d, want 2 and 1: a conversion set off the other one", s, p)
	}
}

func TestPollPair_BothChangedTheNewerWins(t *testing.T) {
	tests := []struct {
		name         string
		pT, sT       int64
		wantS, wantP int32 // calls after the start
	}{
		{"primary is newer", 1_900_000_100, 1_900_000_000, 1, 0},
		{"secondary is newer", 1_900_000_000, 1_900_000_100, 0, 1},
		{"a tie goes to the primary", 1_900_000_000, 1_900_000_000, 1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPair(t)
			writeFile(t, f.primary, "p")
			writeFile(t, f.secondary, "s")
			setMTime(t, f.primary, 1_700_000_000)
			setMTime(t, f.secondary, 1_700_000_000)
			stop := f.start(t)
			waitFor(t, "start", func() bool { s, _ := f.counts(); return s == 1 })

			// both change before the next decision
			writeFile(t, f.primary, "p changed")
			writeFile(t, f.secondary, "s changed!")
			setMTime(t, f.primary, tt.pT)
			setMTime(t, f.secondary, tt.sT)

			waitFor(t, "a conversion", func() bool { s, p := f.counts(); return s+p >= 2 })
			time.Sleep(20 * testInterval)
			stop()
			if s, p := f.counts(); s != 1+tt.wantS || p != tt.wantP {
				t.Fatalf("toSecondary=%d toPrimary=%d, want %d and %d", s, p, 1+tt.wantS, tt.wantP)
			}
		})
	}
}

// A file that is still being written is not converted until it stops changing.
func TestPollPair_WaitsForAWriteToFinish(t *testing.T) {
	f := newPair(t)
	writeFile(t, f.primary, "p")
	writeFile(t, f.secondary, "s")
	setMTime(t, f.secondary, 1_800_000_000)
	stop := f.start(t)
	waitFor(t, "start", func() bool { s, p := f.counts(); return s+p == 1 })
	startS, startP := f.counts()

	// a writer that keeps the file changing, faster than the poller settles
	done := make(chan struct{})
	go func() {
		defer close(done)
		body := "p"
		for i := 0; i < 40; i++ {
			body += "."
			os.WriteFile(f.primary, []byte(body), 0o600)
			time.Sleep(time.Millisecond)
		}
	}()
	<-done
	if s, p := f.counts(); s != startS || p != startP {
		t.Fatalf("converted a file that was still being written (%d/%d calls)", s, p)
	}

	// once it stands still it is converted, once
	waitFor(t, "the conversion", func() bool { s, p := f.counts(); return s+p == startS+startP+1 })
	time.Sleep(20 * testInterval)
	stop()
	if s, p := f.counts(); s+p != startS+startP+1 {
		t.Fatalf("expected one conversion after the writes stopped, got %d", s+p-startS-startP)
	}
}

func TestPollPair_MissingFiles(t *testing.T) {
	f := newPair(t)
	writeFile(t, f.primary, "p")
	writeFile(t, f.secondary, "s")
	setMTime(t, f.primary, 1_700_000_000)
	setMTime(t, f.secondary, 1_700_000_000)
	stop := f.start(t)
	waitFor(t, "start", func() bool { s, _ := f.counts(); return s == 1 })

	// a secondary that vanishes is written once, not on every tick
	os.Remove(f.secondary)
	waitFor(t, "secondary written again", func() bool { s, _ := f.counts(); return s == 2 })
	time.Sleep(20 * testInterval)
	if s, p := f.counts(); s != 2 || p != 0 {
		t.Fatalf("toSecondary=%d toPrimary=%d, want 2 and 0", s, p)
	}

	// a primary that vanishes is waited for, nothing is done meanwhile
	os.Remove(f.primary)
	time.Sleep(20 * testInterval)
	writeFile(t, f.secondary, "s edited while the primary was gone")
	time.Sleep(20 * testInterval)
	if s, p := f.counts(); s != 2 || p != 0 {
		t.Fatalf("converted without a primary: %d and %d", s, p)
	}

	// when it returns, it is converted
	writeFile(t, f.primary, "p is back")
	waitFor(t, "conversion after it returned", func() bool { s, p := f.counts(); return s+p == 3 })
	stop()
}

func TestPollPair_PrimaryMustExist(t *testing.T) {
	f := newPair(t)
	err := pollPair(context.Background(), testInterval, f.primary, f.secondary,
		func() error { return nil }, func() error { return nil })
	if !os.IsNotExist(err) {
		t.Fatalf("got %v, want a not-exist error", err)
	}
}
