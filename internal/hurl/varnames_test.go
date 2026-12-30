package hurl

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// TestVarNames: the names are those hurl takes from the files: it trims a line,
// but not the name before the "=".
func TestVarNames(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.env"), filepath.Join(dir, "b.env")
	for path, text := range map[string]string{
		a: "# c=1\n\n  host=app:8080\r\nurl=x?y=z\n",
		b: "host=b\nspace =1\nempty=\nno value",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := VarNames([]string{a, b})
	want := map[string]bool{"host": true, "url": true, "space ": true, "empty": true}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("got %v, %v; want %v", got, err, want)
	}
	if got, err := VarNames(nil); err != nil || len(got) != 0 {
		t.Errorf("no files: got %v, %v", got, err)
	}
	if _, err := VarNames([]string{dir}); err == nil {
		t.Error("a file that cannot be read is no error")
	}
}
