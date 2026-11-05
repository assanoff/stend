package templates

import (
	"strings"
	"testing"
)

const encodedFormBody = "title=Gr%C3%BC%C3%9Fe+World&deeplink=https%3A%2F%2Fexample.com%2Fapp%2F1%2Fpush%3Fname%3Dsale"

func TestDecodeBody(t *testing.T) {
	got := decodeBody(encodedFormBody)
	want := "title=Grüße World&deeplink=https://example.com/app/1/push?name=sale"
	if got != want {
		t.Errorf("decodeBody:\n got: %s\nwant: %s", got, want)
	}

	// Not decodable (broken %-escape): show the original string.
	if got := decodeBody("100%-valid"); got != "100%-valid" {
		t.Errorf("decodeBody broken escape: got %q", got)
	}
}

func TestFormatBodyDecodesNestedFormBody(t *testing.T) {
	body := map[string]any{
		"status":        "success",
		"received_body": encodedFormBody,
	}

	got := formatBody(body)
	// The value is decoded, and the '&' between form pairs stays a character
	// rather than a unicode escape (SetEscapeHTML(false)).
	if !strings.Contains(got, "title=Grüße World&deeplink=https://example.com") {
		t.Errorf("form body not decoded:\n%s", got)
	}
	// The JSON stays indented.
	if !strings.Contains(got, "\n  \"status\": \"success\"") {
		t.Errorf("not indented:\n%s", got)
	}
}
