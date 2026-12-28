//go:build unix

package manifest

import (
	"bytes"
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
		if got := trusted("", ownedInfo{tt.uid}); got != tt.want {
			t.Errorf("trusted of a file %s = %v, want %v", tt.name, got,
				tt.want)
		}
	}
	fi, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !trusted("", fi) {
		t.Error("a directory of the test is not trusted")
	}
}

// TestCheckOwner: a file of another user outside /tmp and the like is an
// error that names it, its owner and STEND_SAFE_DIRS, unless
// STEND_SAFE_DIRS names the directory of its .stend/ or holds *.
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
			t.Setenv(SafeDirsVar, tt.safe)
			ok, err := checkOwner(dir, path, ownedInfo{tt.uid})
			if tt.ok {
				if !ok || err != nil {
					t.Fatalf("read %v, err %v; want it read", ok, err)
				}
				return
			}
			if ok || !errors.Is(err, ErrUntrusted) {
				t.Fatalf("read %v, err %v; want ErrUntrusted", ok, err)
			}
			for _, want := range []string{path + " belongs to ",
				"uid " + strconv.FormatUint(uint64(other), 10),
				"a directory that " + SafeDirsVar + " lists: add " + dir +
					" to it if you trust the checkout"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want it to hold %q", err, want)
				}
			}
			if strings.Contains(err.Error(), "chown") {
				t.Errorf("err = %v: the user cannot chown a file of "+
					"another user", err)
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
	if got := owner("", ownedInfo{uint32(os.Getuid())}); got != want {
		t.Errorf("owner = %q, want %q", got, want)
	}
}

// foreign gives the files at paths another owner for the test, as if
// another user had put them there, and returns the uid of that user. A
// link at one of paths is foreign itself, not the file it leads to: the
// info must be that of Lstat.
func foreign(t *testing.T, paths ...string) uint32 {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads the files of every user")
	}
	other := uint32(os.Geteuid()) + 1
	of := map[string]bool{}
	for _, p := range paths {
		of[p] = true
	}
	orig := ownerUID
	t.Cleanup(func() { ownerUID = orig })
	ownerUID = func(path string, fi fs.FileInfo) (uint32, bool) {
		li, err := os.Lstat(path)
		if of[path] && err == nil && os.SameFile(fi, li) {
			return other, true
		}
		return orig(path, fi)
	}
	return other
}

// warnings returns the warnings Find writes during the test.
func warnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	orig := warnOut
	warnOut = &b
	warned.Clear()
	t.Cleanup(func() {
		warnOut = orig
		warned.Clear()
	})
	return &b
}

// stickyTemp returns a directory anyone can write to, with the sticky bit,
// as /tmp.
func stickyTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	if !stickyDir(dir) {
		t.Skip("no sticky bit on the directories here")
	}
	return dir
}

// realPath returns path with its symbolic links resolved.
func realPath(t *testing.T, path string) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestFind_ForeignInStickyDir: a .stend/ another user put in /tmp, or a
// file of another user in it, is passed over with one warning: a project
// below without a manifest stays one without, a project with its own is
// found, and only STEND_SAFE_DIRS that names the directory reads it.
func TestFind_ForeignInStickyDir(t *testing.T) {
	tmp := stickyTemp(t)
	writeFile(t, filepath.Join(tmp, ".stend", "stend.yaml"), "")
	writeFile(t, filepath.Join(tmp, ".stend", "workspace.yaml"), "")
	plain := filepath.Join(tmp, "me", "plain")
	mkdir(t, plain)
	project := filepath.Join(tmp, "me", "orders-api")
	writeFile(t, filepath.Join(project, ".stend", "stend.yaml"), "")

	t.Run("a .stend/ of another user", func(t *testing.T) {
		sd := filepath.Join(tmp, ".stend")
		other := foreign(t, sd)
		warn := warnings(t)
		t.Setenv(SafeDirsVar, "")

		for range 2 {
			if _, err := Find(plain); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Find(%s): err = %v, want ErrNotFound", plain, err)
			}
		}
		p, err := Find(project)
		if err != nil {
			t.Fatal(err)
		}
		if p.Root != project || p.Workspace != "" {
			t.Errorf("Find(%s) = %+v, want the project without the "+
				"workspace of another user", project, p)
		}
		want := "[WARN] " + sd + " belongs to uid " +
			strconv.FormatUint(uint64(other), 10)
		if !strings.HasPrefix(warn.String(), want) ||
			strings.Count(warn.String(), "\n") != 1 ||
			!strings.Contains(warn.String(), "stend passes it over") {
			t.Errorf("warnings %q, want one line %q...", warn, want)
		}
	})

	t.Run("a file of another user", func(t *testing.T) {
		sd := filepath.Join(tmp, ".stend")
		if err := os.Chmod(sd, 0o777|os.ModeSticky); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(sd, 0o755) })
		file := filepath.Join(sd, "stend.yaml")
		foreign(t, file)
		warn := warnings(t)
		t.Setenv(SafeDirsVar, "")

		if _, err := Find(plain); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Find(%s): err = %v, want ErrNotFound", plain, err)
		}
		if !strings.HasPrefix(warn.String(), "[WARN] "+file+" belongs to ") {
			t.Errorf("warnings %q, want one of %s", warn, file)
		}
	})

	t.Run("STEND_SAFE_DIRS", func(t *testing.T) {
		foreign(t, filepath.Join(tmp, ".stend"))
		warn := warnings(t)

		// * is no choice of this directory
		t.Setenv(SafeDirsVar, "*")
		if _, err := Find(plain); !errors.Is(err, ErrNotFound) {
			t.Fatalf("with *: err = %v, want ErrNotFound", err)
		}
		t.Setenv(SafeDirsVar, tmp)
		p, err := Find(plain)
		if err != nil {
			t.Fatal(err)
		}
		if p.Root != tmp {
			t.Errorf("with %s: Root = %s, want %s", tmp, p.Root, tmp)
		}
		if strings.Count(warn.String(), "\n") != 1 {
			t.Errorf("warnings %q, want the one of *", warn)
		}
	})
}

// TestFind_ForeignElsewhere: a .stend/ of another user outside /tmp and the
// like, as in a checkout another user shares, is an error that names the
// file, its owner and both ways on; STEND_SAFE_DIRS reads it.
func TestFind_ForeignElsewhere(t *testing.T) {
	shared := t.TempDir()
	if stickyDir(shared) {
		t.Skip("the temporary directory is open to all")
	}
	file := filepath.Join(shared, ".stend", "stend.yaml")
	writeFile(t, file, "")
	sub := filepath.Join(shared, "e2e")
	mkdir(t, sub)
	other := foreign(t, file)
	warn := warnings(t)

	t.Setenv(SafeDirsVar, "")
	_, err := Find(sub)
	if !errors.Is(err, ErrUntrusted) {
		t.Fatalf("err = %v, want ErrUntrusted", err)
	}
	for _, want := range []string{"dubious ownership: " + file +
		" belongs to uid " + strconv.FormatUint(uint64(other), 10),
		SafeDirsVar + " lists: add " + shared + " to it"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to hold %q", err, want)
		}
	}
	if warn.Len() != 0 {
		t.Errorf("warnings %q, want none with the error", warn)
	}

	for _, safe := range []string{shared, "*"} {
		t.Setenv(SafeDirsVar, safe)
		p, err := Find(sub)
		if err != nil {
			t.Fatalf("with %s: %v", safe, err)
		}
		if p.Root != shared {
			t.Errorf("with %s: Root = %s, want %s", safe, p.Root, shared)
		}
	}
}

// TestFind_Symlink: a symbolic link as .stend/ or as its file passes only
// when the link and the file it leads to both pass.
func TestFind_Symlink(t *testing.T) {
	symlink := func(t *testing.T, target, link string) {
		t.Helper()
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(SafeDirsVar, "")

	t.Run("a link of another user in /tmp", func(t *testing.T) {
		// os.Stat would see the directory of the user it leads to
		tmp := stickyTemp(t)
		elsewhere := t.TempDir()
		writeFile(t, filepath.Join(elsewhere, "stend.yaml"), "")
		link := filepath.Join(tmp, ".stend")
		symlink(t, elsewhere, link)
		plain := filepath.Join(tmp, "me")
		mkdir(t, plain)
		foreign(t, link)
		warn := warnings(t)

		if _, err := Find(plain); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if !strings.HasPrefix(warn.String(), "[WARN] "+link+" belongs to ") {
			t.Errorf("warnings %q, want one of the link %s", warn, link)
		}
	})

	t.Run("a link to a .stend/ of another user", func(t *testing.T) {
		project := t.TempDir()
		elsewhere := t.TempDir()
		writeFile(t, filepath.Join(elsewhere, "stend.yaml"), "")
		symlink(t, elsewhere, filepath.Join(project, ".stend"))
		target := realPath(t, elsewhere)
		foreign(t, target)

		_, err := Find(project)
		if !errors.Is(err, ErrUntrusted) ||
			!strings.Contains(err.Error(), target+" belongs to ") {
			t.Fatalf("err = %v, want ErrUntrusted of %s", err, target)
		}
	})

	t.Run("a link to a file of another user", func(t *testing.T) {
		project := t.TempDir()
		mkdir(t, filepath.Join(project, ".stend"))
		file := filepath.Join(t.TempDir(), "orders.yaml")
		writeFile(t, file, "")
		symlink(t, file, filepath.Join(project, ".stend", "stend.yaml"))
		target := realPath(t, file)
		foreign(t, target)

		_, err := Find(project)
		if !errors.Is(err, ErrUntrusted) ||
			!strings.Contains(err.Error(), target+" belongs to ") {
			t.Fatalf("err = %v, want ErrUntrusted of %s", err, target)
		}
	})

	t.Run("links of the user", func(t *testing.T) {
		project := t.TempDir()
		elsewhere := t.TempDir()
		file := filepath.Join(t.TempDir(), "orders.yaml")
		writeFile(t, file, "")
		symlink(t, file, filepath.Join(elsewhere, "stend.yaml"))
		symlink(t, elsewhere, filepath.Join(project, ".stend"))

		p, err := Find(project)
		if err != nil {
			t.Fatal(err)
		}
		if p.Root != project {
			t.Errorf("Root = %s, want %s", p.Root, project)
		}
	})

	t.Run("a link that leads nowhere", func(t *testing.T) {
		project := t.TempDir()
		symlink(t, filepath.Join(project, "gone"),
			filepath.Join(project, ".stend"))

		if _, err := Find(project); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})
}

// TestForeignOwner: a file of another user, or a link to one, is foreign and
// its owner is named, unless STEND_SAFE_DIRS names the directory.
func TestForeignOwner(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads the files of every user")
	}
	dir := t.TempDir()
	file, link := filepath.Join(dir, ".env"), filepath.Join(dir, "link")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SafeDirsVar, "")
	if who, foreign := ForeignOwner(file); foreign {
		t.Errorf("a file of the user belongs to %s", who)
	}
	if _, foreign := ForeignOwner(filepath.Join(dir, "none")); foreign {
		t.Error("a missing file is foreign")
	}

	other := uint32(os.Geteuid()) + 1
	real := ownerUID
	t.Cleanup(func() { ownerUID = real })
	ownerUID = func(path string, fi fs.FileInfo) (uint32, bool) {
		if filepath.Base(path) == ".env" {
			return other, true
		}
		return real(path, fi)
	}
	for _, path := range []string{file, link} {
		who, foreign := ForeignOwner(path)
		if !foreign || !strings.Contains(who, strconv.Itoa(int(other))) {
			t.Errorf("ForeignOwner(%s) = %q, %v, want the uid %d", path, who,
				foreign, other)
		}
	}
	t.Setenv(SafeDirsVar, dir)
	if who, foreign := ForeignOwner(file); foreign {
		t.Errorf("in a safe directory the file is foreign, of %s", who)
	}
}
