//go:build unix

package projectfile

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// TestWrite_Owner: a file written again keeps its mode and its group,
// and a new one gets the group of its directory. The group stands for the
// owner too: only root can give a file to another user, but anybody can give
// one to another group of theirs.
func TestWrite_Owner(t *testing.T) {
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(groups, func(g int) bool {
		return g != os.Getegid()
	})
	if i < 0 {
		t.Skip("the user has no second group")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "mocks.yml")
	if err := os.WriteFile(path, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, path} {
		if err := os.Chown(p, -1, groups[i]); err != nil {
			t.Skipf("cannot give %s to the group %d: %v", p, groups[i], err)
		}
	}
	tests := []struct {
		name string
		path string
		mode os.FileMode
	}{
		{"a file that is there", path, 0o600},
		{"a new file", filepath.Join(dir, "new.yml"), 0o644},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := Write(tt.path, []byte("b")); err != nil {
				t.Fatal(err)
			}
			fi, err := os.Stat(tt.path)
			if err != nil {
				t.Fatal(err)
			}
			st, ok := fi.Sys().(*syscall.Stat_t)
			if !ok {
				t.Fatalf("no owner in %T", fi.Sys())
			}
			if int(st.Gid) != groups[i] {
				t.Errorf("group %d, want %d", st.Gid, groups[i])
			}
			if got := fi.Mode().Perm(); got != tt.mode {
				t.Errorf("mode %v, want %v", got, tt.mode)
			}
		})
	}
}
