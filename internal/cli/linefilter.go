package cli

import (
	"bytes"
	"io"
	"regexp"
)

// maxFilterLine bounds the part of a line that lineFilter keeps in memory
// and matches. The rest of a longer line follows its start: it is written or
// dropped with it.
const maxFilterLine = 1 << 20

// lineFilter writes to w the lines written to it that match re, each as soon
// as it ends. Close writes a last line without a newline.
type lineFilter struct {
	w  io.Writer
	re *regexp.Regexp

	buf []byte // the start of the current line, at most maxFilterLine
	// decided tells that the line outgrew buf and was matched by its start;
	// matched is the answer.
	decided, matched bool
}

// Write takes p, any part of the text, and writes the matching lines that
// end in it.
func (f *lineFilter) Write(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		part, ends := p[n:], false
		if i := bytes.IndexByte(part, '\n'); i >= 0 {
			part, ends = part[:i+1], true
		}
		if err := f.add(part, ends); err != nil {
			return n, err
		}
		n += len(part)
	}
	return n, nil
}

// add takes the next part of the current line; ends tells that it is the
// last one, with the newline.
func (f *lineFilter) add(part []byte, ends bool) error {
	if !f.decided {
		k := min(len(part), maxFilterLine-len(f.buf))
		f.buf = append(f.buf, part[:k]...)
		part = part[k:]
		if !ends && len(f.buf) < maxFilterLine {
			return nil
		}
		if err := f.decide(); err != nil {
			return err
		}
	}
	if f.matched && len(part) > 0 {
		if _, err := f.w.Write(part); err != nil {
			return err
		}
	}
	if ends {
		f.decided = false
	}
	return nil
}

// decide matches the line by what buf holds of it, without the newline, and
// writes buf when it matches.
func (f *lineFilter) decide() error {
	line := f.buf
	f.buf = f.buf[:0]
	f.decided = true
	f.matched = f.re.Match(bytes.TrimSuffix(line, []byte("\n")))
	if !f.matched {
		return nil
	}
	_, err := f.w.Write(line)
	return err
}

// Close ends the text: a last line without a newline is matched too. It does
// not close w.
func (f *lineFilter) Close() error {
	if f.decided || len(f.buf) == 0 {
		return nil
	}
	return f.decide()
}
