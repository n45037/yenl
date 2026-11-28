package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/n45037/yenl/internal/runner"
)

const defaultChunkSize = 64 * 1024

func main() {
	var (
		input, output string
		chunkSize     uint
		watchMode     bool
	)

	flag.StringVar(&input, "input", "", "input file")
	flag.StringVar(&input, "i", "", "input file (shorthand)")
	flag.StringVar(&output, "output", "", "output file (default: stdout)")
	flag.StringVar(&output, "o", "", "output file (shorthand)")
	flag.UintVar(&chunkSize, "chunk-size", defaultChunkSize, "read chunk size in bytes")
	flag.UintVar(&chunkSize, "c", defaultChunkSize, "read chunk size in bytes (shorthand)")
	flag.BoolVar(&watchMode, "watch", false, "convert again whenever the input file changes (Ctrl+C to stop)")
	flag.BoolVar(&watchMode, "w", false, "watch the input file (shorthand)")
	flag.Parse()

	var err error
	if watchMode {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err = runner.Watch(ctx, input, output, chunkSize, runner.DefaultPollInterval)
		stop()
	} else {
		err = runner.Run(input, output, chunkSize)
	}
	if err != nil {
		log.Fatal(err)
	}
}
