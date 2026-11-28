package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/n45037/yenl/internal/yaml"
)

// DefaultPollInterval is how often Watch stats the input file. Polling keeps
// the build dependency free and static (no inotify/kqueue/
// ReadDirectoryChangesW), and one stat per tick costs next to nothing.
const DefaultPollInterval = 500 * time.Millisecond

// Watch converts input once, then again every time it changes, until ctx is
// cancelled (that is not an error, Watch returns nil). Output goes to the file
// at output, or to stdout if output is empty. An interval of 0 or less means
// DefaultPollInterval.
//
// A conversion that fails (say, the file is half edited and not valid YAML) is
// logged and the watcher keeps going. With an output file the old content stays
// in place until a conversion succeeds. With stdout the output is streamed, so
// a failure can leave a partial block there, same as without -w.
func Watch(ctx context.Context, input, output string, chunkSize uint, interval time.Duration) error {
	if err := checkChunkSize(chunkSize); err != nil {
		return err
	}
	if input == "" {
		return errors.New("watch mode needs an input file (-i)")
	}
	if sameFile(input, output) {
		return errors.New("input and output are the same file")
	}

	if _, err := os.Stat(input); err != nil {
		return err
	}

	if interval <= 0 {
		interval = DefaultPollInterval
	}

	log.Printf("watching %s (Ctrl+C to stop)", input)
	return poll(ctx, input, interval, func() error {
		if err := regenerate(input, output, chunkSize); err != nil {
			return fmt.Errorf("%s: %w", input, err)
		}
		if output != "" {
			log.Printf("wrote %s", output)
		}
		return nil
	})
}

// regenerate runs one full conversion with a fresh file handle, so an input
// that was replaced (editors that save via rename) is picked up.
func regenerate(input, output string, chunkSize uint) (err error) {
	cp := yaml.NewChunkParser()
	if err := cp.Open(input); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, cp.Close()) }()

	if output == "" {
		return stream(cp, os.Stdout, chunkSize)
	}
	return writeAtomic(output, func(w io.Writer) error {
		return stream(cp, w, chunkSize)
	})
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

// writeAtomic fills a temp file next to path and renames it into place, so
// readers never see a half-written file and a failed fill leaves the old file
// alone.
func writeAtomic(path string, fill func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}

	err = fill(tmp)
	if err == nil {
		err = tmp.Chmod(outputMode(path))
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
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
