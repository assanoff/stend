package mock

import "testing"

// TestStore_NullEntries: null sessions, records and stubs of an imported or
// restored list are dropped, so no call of the store meets a nil pointer.
func TestStore_NullEntries(t *testing.T) {
	sessions := func() []*Session {
		return []*Session{nil, {
			ID:      "a",
			History: []*Record{nil, {}},
			Mocks:   []*Stub{nil, {}},
		}}
	}
	tests := []struct {
		name  string
		store func() *Store
	}{
		{name: "restored", store: func() *Store {
			return NewStore(sessions(), 0, nil)
		}},
		{name: "imported", store: func() *Store {
			s := NewStore(nil, 0, nil)
			s.Import(sessions())
			return s
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := tt.store()
			all := s.Sessions()
			if len(all) != 1 || len(all[0].History) != 1 ||
				len(all[0].Mocks) != 1 {
				t.Fatalf("got %+v, want 1 session, record and stub", all)
			}
			if _, err := s.Verify("a"); err != nil {
				t.Errorf("verify: %v", err)
			}
		})
	}
}
