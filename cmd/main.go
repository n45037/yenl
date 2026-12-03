package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/n45037/yenl/internal/runner"
)

const (
	defaultChunkSize = 64 * 1024
	versionStr       = "1.2.1"
)

func main() {
	var (
		input, output string
		chunkSize     uint
		watchMode     bool
		reverse       bool
		showHelp      bool
		showVersion   bool
	)

	flag.StringVar(&input, "input", "", "input file")
	flag.StringVar(&input, "i", "", "input file (shorthand)")

	flag.StringVar(&output, "output", "", "output file (default: stdout)")
	flag.StringVar(&output, "o", "", "output file (shorthand)")

	flag.UintVar(&chunkSize, "chunk-size", defaultChunkSize, "read chunk size in bytes")
	flag.UintVar(&chunkSize, "c", defaultChunkSize, "read chunk size in bytes (shorthand)")

	flag.BoolVar(&reverse, "reverse", false, "the input is a .env file, write YAML")
	flag.BoolVar(&reverse, "r", false, "the input is a .env file, write YAML (shorthand)")

	flag.BoolVar(&watchMode, "watch", false, "keep input and output in step while either one changes (Ctrl+C to stop)")
	flag.BoolVar(&watchMode, "w", false, "watch the files (shorthand)")

	flag.BoolVar(&showHelp, "help", false, "show help")
	flag.BoolVar(&showHelp, "h", false, "show help (shorthand)")

	flag.BoolVar(&showVersion, "version", false, "show version")
	flag.BoolVar(&showVersion, "v", false, "show version (shorthand)")

	// Used when the flags are wrong: goes to stderr, and the flag package exits
	// with status 2. Asking for help on purpose (-h) prints below, to stdout.
	flag.Usage = func() { usage(flag.CommandLine.Output()) }
	flag.Parse()

	if showVersion {
		version(os.Stdout)
		return
	}

	if showHelp || input == "" {
		usage(os.Stdout)
		return
	}

	opts := runner.Options{Input: input, Output: output, ChunkSize: chunkSize, Reverse: reverse}

	var err error
	if watchMode {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err = runner.Watch(ctx, opts)
		stop()
	} else {
		err = runner.Run(opts)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func version(w io.Writer) {
	fmt.Fprintf(w, "yenl version %s\n", versionStr)
}

// usage prints the help text. It is written by hand because flag.PrintDefaults
// lists every alias on a line of its own, which is noisy with two names per flag.
func usage(w io.Writer) {
	fmt.Fprintf(w, `yenl - turn a YAML file into KEY="value" lines for a .env file, and back

Usage:
  yenl -i FILE [-o FILE] [-c BYTES] [-r] [-w]

Options:
  -i, --input FILE     input file (required)
  -o, --output FILE    output file (default: stdout)
  -c, --chunk-size N   read chunk size in bytes (default %d)
  -r, --reverse        the input is a .env file, write YAML
  -w, --watch          keep input and output in step: convert again whenever
                       either one changes (Ctrl+C to stop)
  -h, --help           show this help
  -v, --version        show current yenl version

Examples:
  yenl -i config.yaml                    YAML to .env, printed
  yenl -i config.yaml -o .env            YAML to .env, written to a file
  yenl -r -i .env -o config.yaml         .env to YAML, keeps what config.yaml has
  yenl -w -i config.yaml -o .env         keep both up to date while you edit
`, defaultChunkSize)
}
