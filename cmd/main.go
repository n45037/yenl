package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/n45037/yenl/internal/env"
	"github.com/n45037/yenl/internal/yaml"
)

const (
	defaultChunkSize = 64 * 1024
	maxChunkSize     = 1 << 30
)

func main() {
	var (
		input, output string
		chunkSize     uint
	)

	flag.StringVar(&input, "input", "", "input file")
	flag.StringVar(&input, "i", "", "input file (shorthand)")
	flag.StringVar(&output, "output", "", "output file (default: stdout)")
	flag.StringVar(&output, "o", "", "output file (shorthand)")
	flag.UintVar(&chunkSize, "chunk-size", defaultChunkSize, "read chunk size in bytes")
	flag.UintVar(&chunkSize, "c", defaultChunkSize, "read chunk size in bytes (shorthand)")
	flag.Parse()

	if err := run(input, output, chunkSize); err != nil {
		log.Fatal(err)
	}
}

func run(input, output string, chunkSize uint) (err error) {
	// 0 would make the parser spin forever on empty reads
	if chunkSize == 0 || chunkSize > maxChunkSize {
		return fmt.Errorf("chunk size must be between 1 and %d bytes, got %d", maxChunkSize, chunkSize)
	}

	cp := yaml.NewChunkParser()
	if err := cp.Open(input); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, cp.Close()) }()

	var out io.Writer = os.Stdout
	if output != "" {
		f, err := os.Create(output)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		out = f
	}
	bw := bufio.NewWriter(out)

	conv := env.NewConverter(bw)
	if err := cp.Parse(chunkSize, conv.Callback); err != nil {
		return err
	}
	if err := conv.Flush(); err != nil {
		return err
	}
	return bw.Flush()
}
