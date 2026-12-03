package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"
)

// DefaultPollInterval is how often Watch stats the files. Polling keeps the
// build dependency free and static (no inotify/kqueue/ReadDirectoryChangesW),
// and one stat per tick costs next to nothing.
const DefaultPollInterval = 500 * time.Millisecond

// maxSettle is how long Watch waits after seeing a change before it reads the
// file, to let a write that is still going on finish.
const maxSettle = 100 * time.Millisecond

// Watch converts the input once, then keeps converting while files change,
// until ctx is cancelled (that is not an error, Watch returns nil).
//
// With an output file, input and output are kept in step in both directions:
// when the YAML changes the .env is written, and when the .env changes the YAML
// is updated (see Run for how). Only the file that did not change is ever
// written, and not at all if it would come out the same, so the two don't set
// each other off. If both change at once, or differ when Watch starts, the one
// modified last wins, and the input wins a tie. An output that is deleted is
// written again, an input that is deleted is waited for.
//
// Without an output file only the input is watched and every conversion is
// printed to stdout. That is streamed, so a failure can leave a partial block
// there.
//
// A conversion that fails (say, the file is half edited and not valid) is
// logged and the watcher keeps going. The file it would have written stays as
// it was until a conversion succeeds.
func Watch(ctx context.Context, o Options) error {
	if err := o.check(); err != nil {
		return err
	}
	if o.Input == "" {
		return errors.New("watch mode needs an input file (-i)")
	}
	if _, err := os.Stat(o.Input); err != nil {
		return err
	}

	interval := o.Interval
	if interval <= 0 {
		interval = DefaultPollInterval
	}

	if o.Output == "" {
		log.Printf("watching %s (Ctrl+C to stop)", o.Input)
		return poll(ctx, o.Input, interval, func() error {
			convert := yamlToEnv
			if o.Reverse {
				convert = envToYAML
			}
			if _, err := convert(o.Input, "", o.ChunkSize); err != nil {
				return fmt.Errorf("%s: %w", o.Input, err)
			}
			return nil
		})
	}

	yamlPath, envPath := o.Input, o.Output
	if o.Reverse {
		yamlPath, envPath = o.Output, o.Input
	}
	toEnv := func() error {
		wrote, err := yamlToEnv(yamlPath, envPath, o.ChunkSize)
		if err != nil {
			return fmt.Errorf("%s: %w", yamlPath, err)
		}
		report(envPath, wrote)
		return nil
	}
	toYAML := func() error {
		wrote, err := envToYAML(envPath, yamlPath, o.ChunkSize)
		if err != nil {
			return err
		}
		report(yamlPath, wrote)
		return nil
	}

	toOutput, toInput := toEnv, toYAML
	if o.Reverse {
		toOutput, toInput = toYAML, toEnv
	}

	log.Printf("watching %s and %s (Ctrl+C to stop)", o.Input, o.Output)
	return pollPair(ctx, interval, o.Input, o.Output, toOutput, toInput)
}

func report(path string, wrote bool) {
	if wrote {
		log.Printf("wrote %s", path)
	} else {
		log.Printf("%s is already up to date", path)
	}
}

// poll calls update once right away and again every time the file at path
// changes (modification time or size), until ctx is cancelled. An error from
// update is logged, it does not stop the watcher. It fails only if path does
// not exist at the start.
//
// If the file goes missing later it is waited for, and update runs again when
// it returns.
func poll(ctx context.Context, path string, interval time.Duration, update func() error) error {
	last, err := os.Stat(path)
	if err != nil {
		return err
	}
	runUpdate := func() {
		if err := update(); err != nil {
			log.Print(err)
		}
	}
	runUpdate()

	tick := time.NewTicker(interval)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}

		cur, err := os.Stat(path)
		if err != nil {
			if last != nil { // log once per outage, not every tick
				log.Printf("%v (waiting for it to come back)", err)
			}
			last = nil
			continue
		}
		if last != nil && cur.ModTime().Equal(last.ModTime()) && cur.Size() == last.Size() {
			continue
		}

		// Remember the state from before update reads the file: a write that
		// lands during the update changes the stat again, so the next tick
		// converts once more instead of missing it.
		last = cur
		runUpdate()
	}
}

// pollPair keeps two files in step. toSecondary writes the secondary from the
// primary and toPrimary the other way round.
//
// Each tick compares both files with what was seen last. A change is acted on
// only once the files are unchanged for a moment (a half written file is not
// converted), and only the file that did not change is written, after which
// what was written is remembered as seen, so it does not count as a change.
func pollPair(ctx context.Context, interval time.Duration, primary, secondary string,
	toSecondary, toPrimary func() error) error {

	paths := [2]string{primary, secondary}
	var last [2]os.FileInfo // nil: missing

	p, err := os.Stat(primary)
	if err != nil {
		return err
	}
	last[0], last[1] = p, statOrNil(secondary)

	// convertFrom converts in one direction and remembers what it saw.
	convertFrom := func(fromPrimary bool) {
		src, dst, run := 0, 1, toSecondary
		if !fromPrimary {
			src, dst, run = 1, 0, toPrimary
		}

		// Take the source's state before it is read: a write that lands during
		// the conversion is then noticed on the next tick.
		before := statOrNil(paths[src])
		err := run()
		if err != nil {
			log.Print(err)
		}
		last[src] = before
		if err == nil {
			// The destination now agrees with the source, whether it had to be
			// written or already did. What it looks like now is not a change to
			// react to, and in a conflict this is what stops the loser from
			// being converted back over the winner on the next tick.
			last[dst] = statOrNil(paths[dst])
		}
	}

	// Where they differ at the start, the newer one is the truth.
	convertFrom(last[1] == nil || !last[1].ModTime().After(last[0].ModTime()))

	tick := time.NewTicker(interval)
	defer tick.Stop()
	settle := min(interval, maxSettle)

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}

		cur := [2]os.FileInfo{statOrNil(primary), statOrNil(secondary)}

		var changed [2]bool
		for i := range cur {
			switch {
			case cur[i] == nil && last[i] == nil: // still missing
			case cur[i] == nil: // just went
				last[i] = nil
				if i == 0 {
					log.Printf("%s is gone (waiting for it to come back)", primary)
				} else {
					changed[1] = true // written again below
				}
			default:
				changed[i] = differs(last[i], cur[i])
			}
		}
		if cur[0] == nil || !(changed[0] || changed[1]) {
			continue
		}

		// let a write that is still going on finish
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(settle):
		}
		again := [2]os.FileInfo{statOrNil(primary), statOrNil(secondary)}
		if again[0] == nil || differs(cur[0], again[0]) || differs(cur[1], again[1]) {
			// Still changing. Decide on the next tick, from a snapshot in which
			// both files stood still, so that a change to the other file in the
			// meantime is part of the decision.
			continue
		}

		fromPrimary := changed[0]
		switch {
		case again[1] == nil:
			fromPrimary = true
		case changed[0] && changed[1]:
			fromPrimary = !again[1].ModTime().After(again[0].ModTime())
			winner := primary
			if !fromPrimary {
				winner = secondary
			}
			log.Printf("%s and %s both changed, going with %s, the newer one", primary, secondary, winner)
		}
		convertFrom(fromPrimary)
	}
}

func statOrNil(path string) os.FileInfo {
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	return fi
}

// differs reports whether a and b are not the same state of a file, as far as
// modification time and size can tell. nil is a file that is not there.
func differs(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a != nil || b != nil
	}
	return !a.ModTime().Equal(b.ModTime()) || a.Size() != b.Size()
}

// writeAtomic fills a temp file next to path and renames it into place, so
// readers never see a half-written file and a failed fill leaves the old file
// alone. If the new content is the same as what is there the old file is left
// alone too, and changed is false: nothing that watches the file is woken up
// for no reason.
func writeAtomic(path string, fill func(io.Writer) error) (changed bool, err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return false, err
	}

	err = fill(tmp)
	if err == nil {
		err = tmp.Chmod(outputMode(path))
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		if same, _ := sameContent(tmp.Name(), path); same {
			os.Remove(tmp.Name())
			return false, nil
		}
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return false, err
	}
	return true, nil
}

// sameContent reports whether the files a and b exist and hold the same bytes.
// It reads them in blocks, so size is not an issue.
func sameContent(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()

	if ia, err := fa.Stat(); err == nil {
		if ib, err := fb.Stat(); err == nil && ia.Size() != ib.Size() {
			return false, nil
		}
	}

	bufA, bufB := make([]byte, 32*1024), make([]byte, 32*1024)
	for {
		na, errA := io.ReadFull(fa, bufA)
		nb, errB := io.ReadFull(fb, bufB)
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		endA := errA == io.EOF || errA == io.ErrUnexpectedEOF
		endB := errB == io.EOF || errB == io.ErrUnexpectedEOF
		switch {
		case errA != nil && !endA:
			return false, errA
		case errB != nil && !endB:
			return false, errB
		case endA && endB:
			return true, nil
		case endA != endB:
			return false, nil
		}
	}
}

// outputMode keeps the permissions of an existing output file. For a new one it
// uses 0644, which is what os.Create gives with the usual umask (CreateTemp
// would give 0600).
func outputMode(path string) os.FileMode {
	if fi, err := os.Stat(path); err == nil {
		return fi.Mode().Perm()
	}
	return 0o644
}

// sameFile reports whether a and b both exist and are the same file.
func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(fa, fb)
}
