package shell

import (
	"bytes"
	"context"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/ui/assets"
)

// headAssets returns the /assets/ paths the shared head loads, in order.
func headAssets(t *testing.T) []string {
	t.Helper()
	var b strings.Builder
	if err := HeadAssets().Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?:src|href)="/assets/([^"]+)"`)
	var paths []string
	for _, m := range re.FindAllStringSubmatch(b.String(), -1) {
		paths = append(paths, m[1])
	}
	return paths
}

// TestHeadAssetsAreEmbedded: every file the shared head loads is in the binary,
// so no page asks /assets/ for a file it does not serve.
func TestHeadAssetsAreEmbedded(t *testing.T) {
	for _, p := range headAssets(t) {
		if _, err := fs.Stat(assets.FS, p); err != nil {
			t.Errorf("head loads /assets/%s, not embedded: %v", p, err)
		}
	}
}

// TestHeadLoadsHtmxSSE: the head loads htmx 4.0.2 and then its SSE extension
// (hx-sse:connect), which registers itself with the htmx already loaded.
func TestHeadLoadsHtmxSSE(t *testing.T) {
	paths := headAssets(t)
	core, sse := slices.Index(paths, "htmx.min.js"), slices.Index(paths, "hx-sse.js")
	if core < 0 || sse < 0 || sse < core {
		t.Fatalf("head assets %v: want htmx.min.js, then hx-sse.js", paths)
	}
	tests := []struct {
		file, want string
	}{
		{file: "htmx.min.js", want: `version="4.0.2"`},
		{file: "hx-sse.js", want: `htmx.registerExtension('sse'`},
	}
	for _, tt := range tests {
		data, err := fs.ReadFile(assets.FS, tt.file)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(data, []byte(tt.want)) {
			t.Errorf("%s has no %s", tt.file, tt.want)
		}
	}
}
