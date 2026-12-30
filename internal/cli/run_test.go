package cli

import (
	"slices"
	"testing"

	"github.com/assanoff/stend/internal/hurl"
)

// TestHurlOptions: --verbose is not lost beside --report.
func TestHurlOptions(t *testing.T) {
	for _, report := range []bool{false, true} {
		for _, verbose := range []bool{false, true} {
			o := hurlOptions([]string{"v.env"}, verbose, report)
			if o.Verbose != verbose || (o.Mode == hurl.ModeReport) != report ||
				!slices.Equal(o.VarFiles, []string{"v.env"}) {
				t.Errorf("verbose %t, report %t: got %+v", verbose, report, o)
			}
		}
	}
}
