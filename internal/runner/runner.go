// Package runner connects the chunked file reader to the converters. Run
// converts a file once, Watch keeps two files in step while they change.
package runner

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/n45037/yenl/internal/env"
	"github.com/n45037/yenl/internal/yaml"
)

const maxChunkSize = 1 << 30

// Options says what to convert, and in which direction.
type Options struct {
	// Input is the file to read. It is YAML, or a .env file with Reverse.
	Input string
	// Output is the file to write: a .env file, or YAML with Reverse. Empty
	// means stdout.
	Output    string
	ChunkSize uint
	// Reverse turns the direction around: the input is a .env file and the
	// output is YAML.
	Reverse bool
	// Interval is how often Watch looks at the files. Zero or less means
	// DefaultPollInterval. Run ignores it.
	Interval time.Duration
}

func checkChunkSize(chunkSize uint) error {
	// 0 would make the parser spin forever on empty reads
	if chunkSize == 0 || chunkSize > maxChunkSize {
		return fmt.Errorf("chunk size must be between 1 and %d bytes, got %d", maxChunkSize, chunkSize)
	}
	return nil
}

// check rejects what neither Run nor Watch can work with.
func (o Options) check() error {
	if err := checkChunkSize(o.ChunkSize); err != nil {
		return err
	}
	// writing the output would destroy the input
	if sameFile(o.Input, o.Output) {
		return errors.New("input and output are the same file")
	}
	return nil
}

// Run converts the input once.
//
// YAML to .env writes the output from scratch. .env to YAML updates the output
// if it exists: it is the YAML that tells how the names in the .env map back to
// keys, and only the values that differ are changed, see env.YAMLDoc. Without
// an output file, or with one that doesn't exist yet, the structure comes from
// the underscores in the names.
func Run(o Options) (err error) {
	if err := o.check(); err != nil {
		return err
	}
	if o.Reverse {
		_, err := envToYAML(o.Input, o.Output, o.ChunkSize)
		return err
	}

	cp := yaml.NewChunkParser()
	if err := cp.Open(o.Input); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, cp.Close()) }()

	var out io.Writer = os.Stdout
	if o.Output != "" {
		f, err := os.Create(o.Output)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		out = f
	}
	return stream(cp, out, o.ChunkSize)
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

// yamlToEnv writes the .env for the YAML at input, to the file at output or to
// stdout if that is empty. wrote is false if the file was already what it
// would have written. The file is replaced in one step and a failed conversion
// leaves the old one alone, see writeAtomic.
func yamlToEnv(input, output string, chunkSize uint) (wrote bool, err error) {
	cp := yaml.NewChunkParser()
	if err := cp.Open(input); err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, cp.Close()) }()

	if output == "" {
		return true, stream(cp, os.Stdout, chunkSize)
	}
	return writeAtomic(output, func(w io.Writer) error {
		return stream(cp, w, chunkSize)
	})
}

// envToYAML applies the .env at input to the YAML at output (to a new document
// if there is none, or no output file) and writes the result the same way
// yamlToEnv does. Its errors say which file they are about.
func envToYAML(input, output string, chunkSize uint) (wrote bool, err error) {
	entries, err := readEntries(input, chunkSize)
	if err != nil {
		return false, fmt.Errorf("%s: %w", input, err)
	}
	doc, err := loadYAML(output, chunkSize)
	if err != nil {
		return false, fmt.Errorf("%s: %w", output, err)
	}
	if err := doc.Update(entries); err != nil {
		return false, fmt.Errorf("%s: %w", input, err)
	}

	if output == "" {
		_, err := doc.WriteTo(os.Stdout)
		return true, err
	}
	return writeAtomic(output, func(w io.Writer) error {
		_, err := doc.WriteTo(w)
		return err
	})
}

func readEntries(path string, chunkSize uint) (entries []env.Entry, err error) {
	cp := yaml.NewChunkParser()
	if err := cp.Open(path); err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, cp.Close()) }()

	p := env.NewDotenvParser()
	if err := cp.Parse(chunkSize, p.Callback); err != nil {
		return nil, err
	}
	if err := p.Flush(); err != nil {
		return nil, err
	}
	return p.Entries(), nil
}

// loadYAML reads the YAML at path. A path that is empty or does not exist
// gives an empty document.
func loadYAML(path string, chunkSize uint) (doc *env.YAMLDoc, err error) {
	doc = env.NewYAMLDoc()
	if path == "" {
		return doc, nil
	}

	cp := yaml.NewChunkParser()
	if err := cp.Open(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return doc, nil
		}
		return nil, err
	}
	defer func() { err = errors.Join(err, cp.Close()) }()

	if err := cp.Parse(chunkSize, doc.Callback); err != nil {
		return nil, err
	}
	if err := doc.Flush(); err != nil {
		return nil, err
	}
	return doc, nil
}
