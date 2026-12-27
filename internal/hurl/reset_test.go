package hurl

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeQuerier serves handler for the test. Returns the base URL for
// ResetViaQuerier.
func fakeQuerier(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL
}

// captureQuerier fakes /api/querier and records the last POST body.
func captureQuerier(t *testing.T) (base string, last *map[string]any) {
	t.Helper()
	var body map[string]any
	base = fakeQuerier(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/querier" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"rows_affected":0}`))
	})
	return base, &body
}

// TestQuerierResets: the querier does no reset and the truncates, the rest is
// for the caller, also a spec that nothing knows.
func TestQuerierResets(t *testing.T) {
	for spec, want := range map[string]bool{
		"": true, "none": true, "truncate:a,b": true, "truncate-restart:a": true,
		"remigrate": false, "truncate": false, "drop:a": false,
	} {
		if got := QuerierResets(spec); got != want {
			t.Errorf("QuerierResets(%q) = %t, want %t", spec, got, want)
		}
	}
}

func TestResetViaQuerier_NoopStrategies(t *testing.T) {
	for _, spec := range []string{"", "none"} {
		handled, err := ResetViaQuerier(context.Background(), "http://127.0.0.1:1", spec)
		if err != nil {
			t.Fatalf("spec %q: unexpected error: %v", spec, err)
		}
		if !handled {
			t.Fatalf("spec %q: want handled=true", spec)
		}
	}
}

func TestResetViaQuerier_RemigrateNotHandled(t *testing.T) {
	// the querier can't remigrate → (false, nil), without calling the server.
	handled, err := ResetViaQuerier(context.Background(), "http://127.0.0.1:1", "remigrate")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if handled {
		t.Fatal("remigrate: want handled=false (needs external orchestration)")
	}
}

func TestResetViaQuerier_UnknownNotHandled(t *testing.T) {
	handled, err := ResetViaQuerier(context.Background(), "http://127.0.0.1:1", "wat")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if handled {
		t.Fatal("unknown strategy: want handled=false")
	}
}

func TestResetViaQuerier_Truncate(t *testing.T) {
	base, last := captureQuerier(t)
	handled, err := ResetViaQuerier(context.Background(), base, "truncate:orders,items")
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}
	if !handled {
		t.Fatal("truncate: want handled=true")
	}
	if got := (*last)["operation"]; got != "truncate" {
		t.Fatalf("operation=%v, want truncate", got)
	}
	if got := (*last)["restart_identity"]; got != false {
		t.Fatalf("restart_identity=%v, want false", got)
	}
	tables, _ := (*last)["tables"].([]any)
	if len(tables) != 2 || tables[0] != "orders" || tables[1] != "items" {
		t.Fatalf("tables=%v, want [orders items]", tables)
	}
}

func TestResetViaQuerier_TruncateRestart(t *testing.T) {
	base, last := captureQuerier(t)
	handled, err := ResetViaQuerier(context.Background(), base, "truncate-restart:orders")
	if err != nil {
		t.Fatalf("truncate-restart: %v", err)
	}
	if !handled {
		t.Fatal("truncate-restart: want handled=true")
	}
	if got := (*last)["restart_identity"]; got != true {
		t.Fatalf("restart_identity=%v, want true", got)
	}
}

func TestResetViaQuerier_EmptyTables(t *testing.T) {
	base, _ := captureQuerier(t)
	if _, err := ResetViaQuerier(context.Background(), base, "truncate:"); err == nil {
		t.Fatal("want an error for an empty table list")
	}
}

func TestResetViaQuerier_ServerError(t *testing.T) {
	base := fakeQuerier(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	})
	if _, err := ResetViaQuerier(context.Background(), base, "truncate:orders"); err == nil {
		t.Fatal("want an error on a 500 from the querier")
	}
}

// TestResetViaQuerier_NotUp: a stend that does not answer is named once, by
// its URL, with what to do; an interrupted reset has no such hint.
func TestResetViaQuerier_NotUp(t *testing.T) {
	hangUp := fakeQuerier(t, func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler) // the connection ends without an answer
	})
	_, err := ResetViaQuerier(t.Context(), hangUp, "truncate:orders,items")
	want := "truncate [orders items]: request to stend, which may not be up " +
		`(start it or check its address): Post "` + hangUp +
		`/api/querier": EOF`
	if err == nil || err.Error() != want || !errors.Is(err, io.EOF) {
		t.Errorf("got  %v\nwant %s", err, want)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = ResetViaQuerier(ctx, hangUp, "truncate:orders")
	want = `truncate [orders]: request to stend: Post "` + hangUp +
		`/api/querier": context canceled`
	if err == nil || err.Error() != want {
		t.Errorf("interrupted:\ngot  %v\nwant %s", err, want)
	}
}
