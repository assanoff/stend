package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/manifest"
)

// TestLoadDotenv: ./.env fills the environment and does not override it; the
// file of another user is passed over, and STEND_SAFE_DIRS counts only in the
// environment, each with a warning.
func TestLoadDotenv(t *testing.T) {
	const key = "STEND_TEST_DOTENV"
	tests := []struct {
		name, file, safe string
		foreign          bool
		key, wantSafe    string
		warning          string
	}{
		{name: "of the user", file: key + "=file\n", key: "file"},
		{name: "without a file"},
		{name: "of another user", foreign: true, warning: "belongs to mallory",
			file: key + "=file\n" + manifest.SafeDirsVar + "=*\n"},
		{name: "with safe directories", key: "file", warning: "is not used",
			file: key + "=file\n" + manifest.SafeDirsVar + "=*\n"},
		{name: "with safe directories of the environment", safe: "/srv",
			file: manifest.SafeDirsVar + "=*\n", wantSafe: "/srv"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range map[string]string{key: "", manifest.SafeDirsVar: tt.safe} {
				t.Setenv(k, v) // restored after the test
				if v == "" {
					if err := os.Unsetenv(k); err != nil {
						t.Fatal(err)
					}
				}
			}
			t.Chdir(t.TempDir())
			if tt.file != "" {
				if err := os.WriteFile(".env", []byte(tt.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var stderr strings.Builder
			err := loadDotenv(&stderr, func(path string) (string, bool) {
				if !filepath.IsAbs(path) || filepath.Base(path) != ".env" {
					t.Errorf("the owner of %s is asked, want ./.env", path)
				}
				return "mallory", tt.foreign
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := os.Getenv(key); got != tt.key {
				t.Errorf("%s = %q, want %q", key, got, tt.key)
			}
			if got := os.Getenv(manifest.SafeDirsVar); got != tt.wantSafe {
				t.Errorf("%s = %q, want %q", manifest.SafeDirsVar, got, tt.wantSafe)
			}
			got := stderr.String()
			if (got == "") != (tt.warning == "") || !strings.Contains(got, tt.warning) {
				t.Errorf("stderr = %q, want %q in it", got, tt.warning)
			}
		})
	}
}
