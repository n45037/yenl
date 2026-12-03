package env

import "bytes"

// lineSplitter turns chunks that end anywhere into complete lines. Like
// Converter it copies what it is given, so callers may reuse their buffers.
type lineSplitter struct {
	buf []byte
}

// feed appends data and calls fn for every complete line (without its "\n").
// After an error from fn it stops, and the line that failed is not handed out
// again.
func (s *lineSplitter) feed(data []byte, fn func(line string) error) error {
	s.buf = append(s.buf, data...)

	consumed := 0
	var err error
	for err == nil {
		i := bytes.IndexByte(s.buf[consumed:], '\n')
		if i < 0 {
			break
		}
		line := string(s.buf[consumed : consumed+i])
		consumed += i + 1

		err = fn(line)
	}

	s.buf = append(s.buf[:0], s.buf[consumed:]...)
	return err
}

// last returns the final line of an input that did not end with a newline.
func (s *lineSplitter) last() (string, bool) {
	if len(s.buf) == 0 {
		return "", false
	}
	line := string(s.buf)
	s.buf = s.buf[:0]
	return line, true
}
