package hurl

import (
	"net/http/httptest"
	"testing"
)

func TestPromptAnswer(t *testing.T) {
	tests := []struct {
		name, header, want string
	}{
		{name: "plain", header: "10.my-suite", want: "10.my-suite"},
		{name: "uri encoded by htmx 4", header: "01.my%20test", want: "01.my test"},
		{name: "trimmed", header: "%20a.hurl%20", want: "a.hurl"},
		{name: "bad escape kept as is", header: "100%", want: "100%"},
		{name: "missing", header: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/hurl/suite", nil)
			if tt.header != "" {
				r.Header.Set("HX-Prompt", tt.header)
			}
			if got := promptAnswer(r); got != tt.want {
				t.Errorf("promptAnswer(%q) = %q, want %q", tt.header, got, tt.want)
			}
		})
	}
}
