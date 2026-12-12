package harness

import (
	"bufio"
	"errors"
	"io"
)

const (
	maxHostOutputLine = 1 << 20
	omittedHostOutput = "[host output: oversized line omitted]"
)

// readHostOutputLines bounds retained memory without imposing a read limit
// on the pipe. Omit a whole oversized record rather than logging an arbitrary
// prefix of an authentication URL or other sensitive value.
func readHostOutputLines(r io.Reader, emit func(string)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var line []byte
	var oversized bool
	for {
		part, err := br.ReadSlice('\n')
		newline := len(part) > 0 && part[len(part)-1] == '\n'
		if newline {
			part = part[:len(part)-1]
		}
		if !oversized {
			if len(part) > maxHostOutputLine-len(line) {
				oversized = true
				line = nil
			} else {
				line = append(line, part...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if oversized {
			emit(omittedHostOutput)
		} else if newline || len(line) != 0 {
			emit(string(line))
		}
		line, oversized = line[:0], false
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
