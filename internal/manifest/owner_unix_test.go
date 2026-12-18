//go:build unix

package manifest

import (
	"io/fs"
	"os"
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
