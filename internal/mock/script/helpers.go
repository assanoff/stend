package script

import (
	"text/template"
	"uuid"

	"github.com/brianvoe/gofakeit/v7"
)

// helpers returns the fake-data functions available to Go templates next
// to Sprig, e.g.:
//
//	"name":   "{{ fakeFirstName }}",
//	"phone":  "7{{ fakeNumber 7000000000 7999999999 }}",
//	"id":     {{ seq }},
//	"status": "{{ fakePick "10" "20" "30" }}"
//
// Each render gets its own map so that the seq counter starts at 1 for
// every response. A template executes on one goroutine, so the counter
// needs no locking.
func helpers() template.FuncMap {
	next := 1
	return template.FuncMap{
		// seq returns 1, 2, 3, ... within one render.
		"seq": func() int {
			n := next
			next++
			return n
		},
		// seqReset makes the following seq return start.
		"seqReset": func(start int) string {
			next = start
			return ""
		},

		"fakeNumber": gofakeit.Number,       // integer in [min, max]
		"fakeFloat":  gofakeit.Float64Range, // float in [min, max]
		"fakeDigits": func(n int) string {
			return gofakeit.DigitN(uint(n))
		},

		"fakeFirstName": gofakeit.FirstName,
		"fakeLastName":  gofakeit.LastName,
		"fakeName":      gofakeit.Name,
		"fakePhone":     gofakeit.Phone,
		"fakeEmail":     gofakeit.Email,
		"fakeCity":      gofakeit.City,
		"fakeCountry":   gofakeit.Country,
		"fakeUUID":      newUUID,
		"fakeBool":      gofakeit.Bool,
		"fakeWord":      gofakeit.Word,

		// fakePick returns one of its arguments at random ("" for none).
		"fakePick": func(choices ...string) string {
			if len(choices) == 0 {
				return ""
			}
			return choices[gofakeit.Number(0, len(choices)-1)]
		},

		// uuidv4 replaces Sprig's, so every UUID comes from the standard
		// library.
		"uuidv4": newUUID,
	}
}

// newUUID returns a new random (version 4) UUID in the canonical form.
func newUUID() string {
	return uuid.New().String()
}
