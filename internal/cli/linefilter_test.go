package cli

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
	"testing/iotest"
)

func TestLineFilter(t *testing.T) {
	long := strings.Repeat("x", maxFilterLine+100)
	tests := []struct {
		name, re, in, want string
	}{
		{"matching lines", "b", "a\nb1\nc\nb2\n", "b1\nb2\n"},
		{"no line", "z", "a\nb\n", ""},
		{"empty lines", "^$", "a\n\nb\n\n", "\n\n"},
		{"end of a line", "a$", "a\nab\nba\n", "a\nba\n"},
		{"a last line without a newline", "b", "a\nb", "b"},
		{"a last line that does not match", "a", "a\nb", "a\n"},
		{"a long line that matches", "^x", "a\n" + long + "\nx\n",
			long + "\nx\n"},
		{"a long line that does not", "^a", long + "\na\n", "a\n"},
		{"a long line is matched by its start", "end", long + "end\nend\n",
			"end\n"},
		{"a long last line", "x", long, long},
		{"a line as long as the limit", "x$", long[:maxFilterLine] + "\na\n",
			long[:maxFilterLine] + "\n"},
	}
	readers := map[string]func(io.Reader) io.Reader{
		"in parts":     iotest.HalfReader,
		"byte by byte": iotest.OneByteReader,
	}
	for _, tt := range tests {
		for how, reader := range readers {
			if how == "byte by byte" && len(tt.in) > maxFilterLine {
				continue // slow with -race
			}
			t.Run(tt.name+" "+how, func(t *testing.T) {
				var out bytes.Buffer
				f := &lineFilter{w: &out, re: regexp.MustCompile(tt.re)}
				in := reader(strings.NewReader(tt.in))
				// only Write: the copy must not use another method
				_, err := io.Copy(struct{ io.Writer }{f}, in)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				if out.String() != tt.want {
					t.Errorf("got %d bytes %.40q, want %d bytes %.40q",
						out.Len(), out.String(), len(tt.want), tt.want)
				}
				if cap(f.buf) > 2*maxFilterLine {
					t.Errorf("the filter holds %d bytes", cap(f.buf))
				}
			})
		}
	}
}

// TestLineFilter_Follow: a line is written when it ends, not when the log
// does.
func TestLineFilter_Follow(t *testing.T) {
	var out bytes.Buffer
	f := &lineFilter{w: &out, re: regexp.MustCompile("err")}
	for _, step := range []struct{ in, want string }{
		{"app-1  | er", ""},
		{"ror\napp-1  | ok", "app-1  | error\n"},
		{"\n", "app-1  | error\n"},
	} {
		if _, err := io.WriteString(f, step.in); err != nil {
			t.Fatal(err)
		}
		if out.String() != step.want {
			t.Errorf("after %q: output %q, want %q", step.in, out.String(),
				step.want)
		}
	}
}

func TestLineFilter_WriteError(t *testing.T) {
	r, w := io.Pipe()
	boom := errors.New("boom")
	_ = r.CloseWithError(boom)
	f := &lineFilter{w: w, re: regexp.MustCompile("a")}
	if _, err := io.WriteString(f, "a\n"); !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
}
