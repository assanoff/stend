package templates

import (
	"net/http"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/assanoff/stend/internal/mock"
)

// TestHistory_GRPCStatus: a gRPC call that a mock refused has the HTTP status
// 200, so the list and the details show its gRPC status too, as an error.
func TestHistory_GRPCStatus(t *testing.T) {
	const tag = `<span class="tag tag-error">gRPC `
	for _, tt := range []struct {
		name   string
		header http.Header
		want   string // the tag; "" is none
	}{
		{"refused", http.Header{"Grpc-Status": {"NOT_FOUND"}}, tag + "NOT_FOUND</span>"},
		{"refused by number", http.Header{"Grpc-Status": {"14"}}, tag + "14</span>"},
		{"answered", http.Header{"Grpc-Status": {"OK"}}, ""},
		{"answered by number", http.Header{"Grpc-Status": {"0"}}, ""},
		{"no gRPC status", http.Header{"Content-Type": {"text/plain"}}, ""},
	} {
		record := mock.Record{Response: mock.Outgoing{
			Status: http.StatusOK, Headers: tt.header}}
		for view, c := range map[string]templ.Component{
			"list":    HistoryRow("s", record),
			"details": HistoryDetail(record),
		} {
			var b strings.Builder
			if err := c.Render(t.Context(), &b); err != nil {
				t.Fatal(err)
			}
			html := b.String()
			if !strings.Contains(html, `<span class="tag tag-success">200</span>`) {
				t.Errorf("%s, %s: no status 200 in %s", tt.name, view, html)
			}
			if tt.want == "" && strings.Contains(html, tag) ||
				!strings.Contains(html, tt.want) {
				t.Errorf("%s, %s: want the tag %q in %s", tt.name, view, tt.want, html)
			}
		}
	}
}
