//go:build unix

package manifest

import (
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ownedInfo is the info of a file of the user uid.
type ownedInfo struct{ uid uint32 }

func (ownedInfo) Name() string       { return "stend.yaml" }
func (ownedInfo) Size() int64        { return 0 }
func (ownedInfo) Mode() fs.FileMode  { return 0o644 }
func (ownedInfo) ModTime() time.Time { return time.Time{} }
func (ownedInfo) IsDir() bool        { return false }
func (i ownedInfo) Sys() any         { return &syscall.Stat_t{Uid: i.uid} }

func TestTrusted(t *testing.T) {
	uid := os.Geteuid()
	if uid == 0 {
		t.Skip("root reads the files of every user")
	}
	tests := []struct {
		name string
		uid  uint32
		want bool
	}{
		{"of the user", uint32(uid), true},
		{"of root", 0, true},
		{"of another user", uint32(uid) + 1, false},
	}
	for _, tt := range tests {
		if got := trusted(ownedInfo{tt.uid}); got != tt.want {
			t.Errorf("trusted of a file %s = %v, want %v", tt.name, got,
				tt.want)
		}
	}
	fi, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !trusted(fi) {
		t.Error("a directory of the test is not trusted")
	}
}

// TestCheckOwner: a file of another user is an error that names it and its
// owner, unless STEND_SAFE_DIRS names the directory of its .stend/ or *.
func TestCheckOwner(t *testing.T) {
	uid := os.Geteuid()
	if uid == 0 {
		t.Skip("root reads the files of every user")
	}
	dir := "/srv/shared/orders-api"
	path := filepath.Join(dir, ".stend", "stend.yaml")
	other := uint32(uid) + 1
	tests := []struct {
		name, safe string
		uid        uint32
		ok         bool
	}{
		{"of the user", "", uint32(uid), true},
		{"of root", "", 0, true},
		{"of another user", "", other, false},
		{"in a safe directory", "/tmp:" + dir, other, true},
		{"in a safe directory written with a slash", dir + "/", other, true},
		{"with every directory safe", "*", other, true},
		{"with another directory safe", "/srv/shared", other, false},
		{"with a relative directory", "orders-api", other, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(safeDirsVar, tt.safe)
			err := checkOwner(dir, path, ownedInfo{tt.uid})
			if tt.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, ErrUntrusted) {
				t.Fatalf("err = %v, want ErrUntrusted", err)
			}
			for _, want := range []string{path + " belongs to ",
				"uid " + strconv.FormatUint(uint64(other), 10),
				"add " + dir + " to " + safeDirsVar} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want it to hold %q", err, want)
				}
			}
		})
	}
}

// TestOwner names the owner of a file by name and uid.
func TestOwner(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Skip("no user name here:", err)
	}
	want := u.Username + " (uid " + u.Uid + ")"
	if got := owner(ownedInfo{uint32(os.Getuid())}); got != want {
		t.Errorf("owner = %q, want %q", got, want)
	}
}
