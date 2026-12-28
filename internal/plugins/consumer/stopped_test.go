package consumer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/golden"
)

// A consumer the broker refused records nothing: an empty list of messages
// would pass a check that nothing was published.
func TestStopped(t *testing.T) {
	orders := &consumerInstance{config: consumerConfig{Name: "orders"}}
	payments := &consumerInstance{config: consumerConfig{Name: "payments"}}
	p := &Plugin{consumers: map[string]*consumerInstance{
		"orders": orders, "payments": payments}}
	r := golden.Routes(p.Install)
	get := func(target string) (int, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(),
			http.MethodGet, target, nil))
		return rec.Code, rec.Body.String()
	}

	// a consumer that was closed has no error
	payments.run(t.Context(), func(context.Context) error { return nil })
	if err := p.HealthCheck(); err != nil {
		t.Fatalf("HealthCheck() = %v, want nil", err)
	}
	if code, body := get("/api/consumer/status"); code != http.StatusOK {
		t.Errorf("status = %d %s, want 200", code, body)
	}

	const reason = "PRECONDITION_FAILED - inequivalent arg 'type'"
	orders.run(t.Context(), func(context.Context) error {
		return errors.New(reason)
	})
	const want = "consumer orders stopped: " + reason
	if err := p.HealthCheck(); err == nil || err.Error() != want {
		t.Errorf("HealthCheck() = %v, want %s", err, want)
	}
	for _, target := range []string{"/api/consumer/messages?consumer=orders",
		"/api/consumer/messages", "/api/consumer/status"} {
		code, body := get(target)
		if code != http.StatusInternalServerError ||
			!strings.Contains(body, "PRECONDITION_FAILED") {
			t.Errorf("GET %s = %d %s, want 500 with the reason", target, code,
				body)
		}
	}
	target := "/api/consumer/messages?consumer=payments"
	if code, body := get(target); code != http.StatusOK {
		t.Errorf("GET %s = %d %s, want 200: it consumes", target, code, body)
	}
}
