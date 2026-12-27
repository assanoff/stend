package websocket

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// ?user_id= is a whole number: one with something after it names no user, not
// the user of its digits.
func TestUserIDParam(t *testing.T) {
	tests := []struct {
		query string
		code  int
	}{
		{"user_id=12", http.StatusOK},
		{"user_id=12abc", http.StatusBadRequest},
		{"user_id=1.5", http.StatusBadRequest},
		{"user_id=", http.StatusBadRequest},
	}
	p := New()
	p.connections[12] = &connectionInstance{channel: "user#12"}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
				"/api/websocket/messages?"+tt.query, http.NoBody)

			p.messagesHandler(w, r)

			if w.Code != tt.code {
				t.Errorf("status = %d, want %d; body %s", w.Code, tt.code, w.Body)
			}
		})
	}
}
