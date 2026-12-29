package golden

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Example sends the curl command of a route on the /api/docs page to h and
// compares the answer with the one the page shows, so that the page describes
// the API there is: the answer is a 2xx, and it has every member of the
// example, with a value of the same kind. An empty example has no body.
func Example(t *testing.T, h http.Handler, curl, answer string) {
	t.Helper()
	r, err := curlRequest(curl)
	if err != nil {
		t.Fatalf("%s\n%v", curl, err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r.WithContext(t.Context()))
	if w.Code < 200 || w.Code > 299 {
		t.Fatalf("%s\nis answered %d %s", curl, w.Code, w.Body)
	}
	if answer == "" {
		if w.Body.Len() > 0 {
			t.Errorf("%s\nis answered %s, the example has no body", curl, w.Body)
		}
		return
	}
	var want, got any
	if err := json.Unmarshal([]byte(answer), &want); err != nil {
		t.Fatalf("the example %s: %v", answer, err)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("the answer %s: %v", w.Body, err)
	}
	if diff := differs(want, got, "$"); diff != "" {
		t.Errorf("%s\n%s; the example is\n%s\nthe answer is\n%s", curl, diff, answer, w.Body)
	}
}

// differs says where got has not the shape of want, "" when it has. A list is
// compared by its first item.
func differs(want, got any, path string) string {
	switch want := want.(type) {
	case map[string]any:
		object, ok := got.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s is %T, not an object", path, got)
		}
		for name, value := range want {
			member, ok := object[name]
			if !ok {
				return fmt.Sprintf("the answer has no %s.%s", path, name)
			}
			if diff := differs(value, member, path+"."+name); diff != "" {
				return diff
			}
		}
	case []any:
		list, ok := got.([]any)
		if !ok {
			return fmt.Sprintf("%s is %T, not a list", path, got)
		}
		if len(want) == 0 {
			return ""
		}
		if len(list) == 0 {
			return path + " is empty"
		}
		return differs(want[0], list[0], path+"[0]")
	default:
		if fmt.Sprintf("%T", want) != fmt.Sprintf("%T", got) {
			return fmt.Sprintf("%s is %T, not %T", path, got, want)
		}
	}
	return ""
}

// curlRequest returns the request that a curl command sends. It knows the
// options the examples use: -X, -H and -d.
func curlRequest(command string) (*http.Request, error) {
	words := shellWords(command)
	if len(words) == 0 || words[0] != "curl" {
		return nil, fmt.Errorf("not a curl command")
	}
	var method, target, body string
	header := http.Header{}
	for i := 1; i < len(words); i++ {
		if !strings.HasPrefix(words[i], "-") {
			target = words[i]
			continue
		}
		if i+1 == len(words) {
			return nil, fmt.Errorf("%s has no value", words[i])
		}
		value := words[i+1]
		switch words[i] {
		case "-X":
			method = value
		case "-H":
			name, text, _ := strings.Cut(value, ":")
			header.Set(name, strings.TrimSpace(text))
		case "-d":
			body = value
		default:
			return nil, fmt.Errorf("unknown option %s", words[i])
		}
		i++
	}
	if body != "" {
		// What curl does with -d.
		if method == "" {
			method = http.MethodPost
		}
		if header.Get("Content-Type") == "" {
			header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	r, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header = header
	return r, nil
}

// shellWords splits a command as a shell does; it knows single quotes and a
// backslash at the end of a line.
func shellWords(command string) []string {
	var words []string
	var word strings.Builder
	quoted, started := false, false
	for _, c := range strings.ReplaceAll(command, "\\\n", " ") {
		switch {
		case c == '\'':
			quoted, started = !quoted, true
		case !quoted && (c == ' ' || c == '\n'):
			if started {
				words = append(words, word.String())
				word.Reset()
			}
			started = false
		default:
			word.WriteRune(c)
			started = true
		}
	}
	if started {
		words = append(words, word.String())
	}
	return words
}
