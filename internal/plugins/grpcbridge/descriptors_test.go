package grpcbridge

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// The same call by every source of descriptors.
func TestDescriptors_Sources(t *testing.T) {
	bySet := startEcho(t, "127.0.0.1:0", nil)
	oneByOne := &sparse{}
	for name, p := range map[string]*Plugin{
		"v1":      New(startEcho(t, "127.0.0.1:0", reflectionV1).addr, ""),
		"v1alpha": New(startEcho(t, "127.0.0.1:0", reflectionV1Alpha).addr, ""),
		"without imports": New(
			startEcho(t, "127.0.0.1:0", oneByOne.register).addr, ""),
		"descriptor set": New(bySet.addr, echoSet),
	} {
		t.Run(name, func(t *testing.T) {
			// the type of the Any is in a file of its own
			const in = `{"orderId":"a","any":{"@type":` +
				`"type.googleapis.com/stend.note.v1.Note","text":"t"}}`
			code, body := call(t, p, echoService+"/Say", in)
			a := decode(t, code, body)
			if a.Code != "OK" || !strings.Contains(body, `"text":"t"`) {
				t.Errorf("answer = %s, want OK with the note", body)
			}
		})
	}
	// each import is asked for once
	const file = "google/protobuf/timestamp.proto"
	n := 0
	for _, name := range oneByOne.asked {
		if name == file {
			n++
		}
	}
	if n != 1 {
		t.Errorf("asked for %s %d times, want once: %v", file, n,
			oneByOne.asked)
	}
}

// A descriptor set wins over reflection, and the two are not merged: the set
// lacks the service, which the reflection of the server has.
func TestDescriptors_SetWins(t *testing.T) {
	addr := startEcho(t, "127.0.0.1:0", reflectionV1).addr
	set := writeSet(t, func(f *descriptorpb.FileDescriptorProto) bool {
		return f.GetName() == "note.proto"
	})
	code, body := call(t, New(addr, set), echoService+"/Say", "")
	if code != http.StatusNotFound {
		t.Errorf("answer = %d %s, want 404", code, body)
	}
}

// writeSet writes a descriptor set with the files of echoSet that keep keeps
// and returns its path.
func writeSet(t *testing.T,
	keep func(*descriptorpb.FileDescriptorProto) bool) string {
	t.Helper()
	data, err := os.ReadFile(echoSet)
	if err != nil {
		t.Fatal(err)
	}
	set := &descriptorpb.FileDescriptorSet{}
	if err := proto.Unmarshal(data, set); err != nil {
		t.Fatal(err)
	}
	set.File = slices.DeleteFunc(set.File,
		func(f *descriptorpb.FileDescriptorProto) bool { return !keep(f) })
	if data, err = proto.Marshal(set); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "set.binpb")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDescriptors_Errors(t *testing.T) {
	const timestamp = "google/protobuf/timestamp.proto"
	addr := startEcho(t, "127.0.0.1:0", nil).addr
	broken := &sparse{without: []string{timestamp}}
	noImports := writeSet(t, func(f *descriptorpb.FileDescriptorProto) bool {
		return f.GetName() != timestamp
	})
	tests := []struct {
		name string
		p    *Plugin
		code int
		want []string
	}{
		{"a set without its imports", New(addr, noImports),
			http.StatusInternalServerError,
			[]string{"link descriptor set " + noImports, timestamp,
				"--include_imports"}},
		{"no set", New(addr, "mocks/none.binpb"),
			http.StatusInternalServerError,
			[]string{"read descriptor set mocks/none.binpb", "no such file"}},
		{"not a set", New(addr, "testdata/echo.proto"),
			http.StatusInternalServerError,
			[]string{"read descriptor set testdata/echo.proto"}},
		{"a server that lacks an import", New(
			startEcho(t, "127.0.0.1:0", broken.register).addr, ""),
			http.StatusBadGateway,
			[]string{"link the files of reflection", timestamp}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, body := call(t, tt.p, echoService+"/Say", "")
			if code != tt.code {
				t.Errorf("status = %d, want %d: %s", code, tt.code, body)
			}
			want := append(tt.want, "descriptors of "+echoService+": ")
			for _, part := range want {
				if !strings.Contains(body, part) {
					t.Errorf("error = %s, want %q in it", body, part)
				}
			}
		})
	}
}
