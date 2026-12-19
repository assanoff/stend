package history

import "testing"

// TestTestID: the id of a test is its path under tests/ without the order
// prefixes and the extension, with its variant in brackets.
func TestTestID(t *testing.T) {
	for _, tt := range []struct {
		file, variant, want string
	}{
		{"tests/01.orders/02.create.hurl", "locale=de,region=eu",
			"orders/create[locale=de,region=eu]"},
		{"tests/01.orders/02.create.hurl", "locale=de, region=eu",
			"orders/create[locale=de,region=eu]"},
		{"tests/01.orders/02.create.hurl", "", "orders/create"},
		{"tests/orders/create.hurl", "", "orders/create"},
		{"tests/orders/create.hurl", " , ", "orders/create"},
		{"tests/001.a/10.b/3.c.hurl", "x=1", "a/b/c[x=1]"},
		{"tests/2026.orders/v2.create.hurl", "", "orders/v2.create"},
		{"tests/01./02.hurl", "", "01./02"},
		{"tests/orders/01.02.create.hurl", "", "orders/02.create"},
		{"tests/orders-01/1x.hurl", "", "orders-01/1x"},
	} {
		if got := TestID(tt.file, tt.variant); got != tt.want {
			t.Errorf("TestID(%q, %q) = %q, want %q", tt.file, tt.variant,
				got, tt.want)
		}
	}
}
