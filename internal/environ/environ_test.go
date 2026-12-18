package environ

import (
	"testing"

	"github.com/assanoff/stend/internal/manifest"
)

func TestID(t *testing.T) {
	env := &Env{Manifest: &manifest.Manifest{Project: "orders-api"}}
	if got := env.ID(); got != "orders-api" {
		t.Errorf("ID of the default stand = %q, want orders-api", got)
	}
	env.Name = "b"
	if got := env.ID(); got != "orders-api_b" {
		t.Errorf("ID of copy b = %q, want orders-api_b", got)
	}
}

func TestCheckName(t *testing.T) {
	for _, name := range []string{"b", "copy-2", "2", "pr-1234"} {
		if err := CheckName(name); err != nil {
			t.Errorf("CheckName(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"", "Copy", "copy_2", "-copy", "a b", "a/b"} {
		if err := CheckName(name); err == nil {
			t.Errorf("CheckName(%q) = nil, want an error", name)
		}
	}
}
