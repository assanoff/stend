package history

import (
	"testing"
	"time"
)

// TestFormatDuration: durations as stend runs and the pages show them.
func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                                     "0s",
		-time.Second:                          "0s",
		400 * time.Millisecond:                "0s",
		59*time.Second + 600*time.Millisecond: "1m00s",
		65 * time.Second:                      "1m05s",
		59*time.Minute + 59*time.Second:       "59m59s",
		time.Hour + 2*time.Minute + 3*time.Second: "1h02m",
		50 * time.Hour: "50h00m",
	} {
		if got := FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%v) = %s, want %s", d, got, want)
		}
	}
}

// TestSuiteFile: the suite of a file of the tests and the file in it.
func TestSuiteFile(t *testing.T) {
	for file, want := range map[string][2]string{
		"tests/01.orders/02.create.hurl": {"01.orders", "02.create.hurl"},
		"tests/a.hurl":                   {"tests", "a.hurl"},
		"other/x/y.hurl":                 {"other", "x/y.hurl"},
	} {
		if suite, name := SuiteFile(file); suite != want[0] ||
			name != want[1] {
			t.Errorf("SuiteFile(%s) = %s, %s; want %s, %s", file, suite,
				name, want[0], want[1])
		}
	}
}
