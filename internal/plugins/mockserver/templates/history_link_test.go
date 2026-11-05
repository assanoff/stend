package templates

import (
	"net/url"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/mock"
)

// The detail link carries the request time with its zone offset; a raw '+'
// in a query string arrives as a space, and the record was never found.
func TestDetailURLEscapesTime(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 600, time.FixedZone("UTC+5", 5*3600))
	link, err := url.Parse(detailURL("s 1", mock.Record{Request: mock.Incoming{Date: at}}))
	if err != nil {
		t.Fatal(err)
	}
	q := link.Query()
	if q.Get("id") != at.Format(time.RFC3339Nano) || q.Get("session") != "s 1" {
		t.Fatalf("detailURL = %s", link)
	}
}
