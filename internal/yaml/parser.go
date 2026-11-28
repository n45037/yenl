package yaml

type CallbackFunc func(data []byte) error

type Parser interface {
	Open(path string) error
	Parse(chunkSize uint, f CallbackFunc) error
	Close() error
}
