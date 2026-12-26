package hurl

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestCasePath: the case of a test is the .json beside its .hurl, by its name.
func TestCasePath(t *testing.T) {
	got := CasePath("/w/svc/tests/01.s/02.order.v2.hurl")
	if want := "/w/svc/tests/01.s/02.order.v2.json"; got != want {
		t.Errorf("CasePath = %q, want %q", got, want)
	}
}

// TestSuiteCasePath: the case of a suite is suite.json in its directory.
func TestSuiteCasePath(t *testing.T) {
	if got, want := SuiteCasePath("/w/svc/tests/01.s"), "/w/svc/tests/01.s/suite.json"; got != want {
		t.Errorf("SuiteCasePath = %q, want %q", got, want)
	}
}

// TestReadCaseFile: a test without a case has none and no error, a case reads as
// written (fields it does not know left out), and a file that is not a case is
// an error naming it.
func TestReadCaseFile(t *testing.T) {
	dir := t.TempDir()
	hurl := filepath.Join(dir, "01.a.hurl")

	if _, ok, err := ReadCaseFile(CasePath(hurl)); ok || err != nil {
		t.Fatalf("no case: ok=%v err=%v, want false, nil", ok, err)
	}

	src := `{
  "name": "survey-by-city",
  "kind": "spec",
  "context": "A survey for Almaty.",
  "steps": ["A shopper in Almaty opens the surveys. The survey is there."],
  "proof": "* On success\n** The survey is there"
}`
	if err := os.WriteFile(CasePath(hurl), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	c, ok, err := ReadCaseFile(CasePath(hurl))
	want := Case{
		Name:    "survey-by-city",
		Context: "A survey for Almaty.",
		Steps:   []string{"A shopper in Almaty opens the surveys. The survey is there."},
		Proof:   "* On success\n** The survey is there",
	}
	if err != nil || !ok || !reflect.DeepEqual(c, want) {
		t.Fatalf("ReadCaseFile = %+v, %v, %v, want %+v", c, ok, err, want)
	}

	if err := os.WriteFile(CasePath(hurl), []byte(`["not", "a case"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ReadCaseFile(CasePath(hurl)); ok || err == nil || !strings.HasPrefix(err.Error(), "01.a.json: ") {
		t.Errorf("not a case: ok=%v err=%v, want an error naming 01.a.json", ok, err)
	}
}

// TestEncodeCase: a case is written in the field order of the format, with two
// spaces, its quotes and angle brackets as they are, steps never null, and it
// reads back the same.
func TestEncodeCase(t *testing.T) {
	c := Case{
		Name:    "launcher-no-match",
		Context: "Super+Alt+Space is <M-A-SPACE>.\n\n- Keyboard only.",
		Steps:   []string{`Type zzqqxx. The menu shows "No matches for “zzqqxx”".`},
		Proof:   "* On success\n** No row & no window",
	}
	b, err := EncodeCase(c)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "name": "launcher-no-match",
  "context": "Super+Alt+Space is <M-A-SPACE>.\n\n- Keyboard only.",
  "steps": [
    "Type zzqqxx. The menu shows \"No matches for “zzqqxx”\"."
  ],
  "proof": "* On success\n** No row & no window"
}
`
	if string(b) != want {
		t.Errorf("EncodeCase =\n%s\nwant\n%s", b, want)
	}

	dir := t.TempDir()
	hurl := filepath.Join(dir, "01.a.hurl")
	if err := os.WriteFile(CasePath(hurl), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if back, _, err := ReadCaseFile(CasePath(hurl)); err != nil || !reflect.DeepEqual(back, c) {
		t.Errorf("read back = %+v, %v, want %+v", back, err, c)
	}

	b, err = EncodeCase(Case{Name: "empty"})
	if err != nil || !strings.Contains(string(b), `"steps": []`) {
		t.Errorf("a case without steps = %s, %v, want \"steps\": []", b, err)
	}
}

// TestParseProof: the "*" lines nest by their stars, a line without them goes
// on with the one above, text before the first star line is an item, and
// "**bold**" is no level.
func TestParseProof(t *testing.T) {
	for _, tc := range []struct {
		name  string
		proof string
		want  []ProofItem
	}{
		{
			name:  "success and failure",
			proof: "* On success\n** The menu shows no row\n** Supporting: no btop row\n* If unsuccessful\n** A row for zzqqxx",
			want: []ProofItem{
				{Text: "On success", Items: []ProofItem{{Text: "The menu shows no row"}, {Text: "Supporting: no btop row"}}},
				{Text: "If unsuccessful", Items: []ProofItem{{Text: "A row for zzqqxx"}}},
			},
		},
		{
			name:  "a line goes on, blank lines and spaces dropped",
			proof: "  * On success\r\n\n**  the survey\n   is in the list\n",
			want: []ProofItem{
				{Text: "On success", Items: []ProofItem{{Text: "the survey is in the list"}}},
			},
		},
		{
			name:  "text first, bold, a skipped level",
			proof: "Seen in the list.\n**bold** stays text\n* On success\n*** deep",
			want: []ProofItem{
				{Text: "Seen in the list. **bold** stays text"},
				{Text: "On success", Items: []ProofItem{{Text: "deep"}}},
			},
		},
		{name: "empty", proof: " \n ", want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseProof(tc.proof); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ParseProof(%q) =\n%+v\nwant\n%+v", tc.proof, got, tc.want)
			}
		})
	}
}
