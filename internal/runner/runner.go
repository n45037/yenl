// Package runner connects the chunked YAML reader to the env converter. Run
// converts a file once, Watch converts it again every time it changes.
package runner

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/n45037/yenl/internal/env"
	"github.com/n45037/yenl/internal/yaml"
)

const maxChunkSize = 1 << 30

func checkChunkSize(chunkSize uint) error {
	// 0 would make the parser spin forever on empty reads
	if chunkSize == 0 || chunkSize > maxChunkSize {
		return fmt.Errorf("chunk size must be between 1 and %d bytes, got %d", maxChunkSize, chunkSize)
	}
	return nil
}

// Run converts the YAML file at input once. The result goes to the file at
// output, or to stdout if output is empty.
func Run(input, output string, chunkSize uint) (err error) {
	if err := checkChunkSize(chunkSize); err != nil {
		return err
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
	return stream(cp, out, chunkSize)
}

// stream pushes everything an opened parser reads through a Converter into w.
func stream(p yaml.Parser, w io.Writer, chunkSize uint) error {
	bw := bufio.NewWriter(w)

	conv := env.NewConverter(bw)
	if err := p.Parse(chunkSize, conv.Callback); err != nil {
		return err
	}
	if err := conv.Flush(); err != nil {
		return err
	}
	return bw.Flush()
}
