package hurl

import (
	"testing"

	hurlcore "github.com/assanoff/stend/internal/hurl"
)

// TestResetLabel: the navigation shows a reset strategy short, so the suite name
// and its buttons stay in sight; its title has the whole of it.
func TestResetLabel(t *testing.T) {
	const tables = "truncate-restart:devices,preferences,message_keys"
	tests := []struct {
		name      string
		suite     hurlcore.Suite
		label     string
		wantTitle string
	}{
		{
			name:      "no reset",
			suite:     hurlcore.Suite{Before: "none", Between: "none"},
			label:     "no reset",
			wantTitle: "before the suite: none",
		},
		{
			name:      "remigrate before the suite",
			suite:     hurlcore.Suite{Before: "remigrate", Between: "none"},
			label:     "remigrate",
			wantTitle: "before the suite: remigrate",
		},
		{
			name:  "the same truncate before every file",
			suite: hurlcore.Suite{Before: tables, Between: tables},
			label: "truncate-restart ×3 · each file",
			wantTitle: "before the suite: truncate-restart devices, preferences, message_keys\n" +
				"between files: truncate-restart devices, preferences, message_keys",
		},
		{
			name:      "a reset between files only",
			suite:     hurlcore.Suite{Before: "none", Between: "truncate:users"},
			label:     "no reset · truncate ×1 each file",
			wantTitle: "before the suite: none\nbetween files: truncate users",
		},
		{
			name:      "another reset between files",
			suite:     hurlcore.Suite{Before: "remigrate", Between: "truncate:users"},
			label:     "remigrate · truncate ×1 each file",
			wantTitle: "before the suite: remigrate\nbetween files: truncate users",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resetLabel(tt.suite); got != tt.label {
				t.Errorf("resetLabel = %q, want %q", got, tt.label)
			}
			if got := resetTitle(tt.suite); got != tt.wantTitle {
				t.Errorf("resetTitle = %q, want %q", got, tt.wantTitle)
			}
		})
	}
}

// TestMatrixLabel: the matrix is short too: its number of variants, the
// variables in its title.
func TestMatrixLabel(t *testing.T) {
	s := hurlcore.Suite{Matrix: []hurlcore.MatrixVar{
		{Name: "locale", Values: []string{"ru", "kk", "en"}},
		{Name: "channel", Values: []string{"push", "sms"}},
	}}

	if got := matrixLabel(s); got != "matrix ×6" {
		t.Errorf("matrixLabel = %q, want %q", got, "matrix ×6")
	}
	if got := matrixTitle(s); got != "matrix: 6 variants (locale, channel)" {
		t.Errorf("matrixTitle = %q", got)
	}
	if got := matrixLabel(hurlcore.Suite{}); got != "" {
		t.Errorf("matrixLabel without a matrix = %q, want none", got)
	}
}
