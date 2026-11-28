package yaml

import (
	"fmt"
	"io"
	"os"
)

type ChunkParser struct {
	f *os.File
}

var _ Parser = (*ChunkParser)(nil)

func NewChunkParser() *ChunkParser {
	return &ChunkParser{}
}

func (cp *ChunkParser) Open(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open file at path (%s): %w", path, err)
	}
	cp.f = f
	return nil
}

func (cp *ChunkParser) Close() error {
	return cp.f.Close()
}

func (cp *ChunkParser) Parse(chunkSize uint, f CallbackFunc) error {
	buf := make([]byte, chunkSize)
	for {
		n, err := cp.f.Read(buf)
		if n > 0 {
			if cbErr := f(buf[:n]); cbErr != nil {
				return fmt.Errorf("callback: %w", cbErr)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("reading line: %w", err)
		}
	}
	return nil
}
