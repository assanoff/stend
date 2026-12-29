package mockserver

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/golden"
	"github.com/assanoff/stend/internal/mock"
)

// The examples of the /api/docs page work, and their answers are those of the
// page.
func TestAPIDocExamples(t *testing.T) {
	page := (&Plugin{}).APIDoc()
	for _, route := range page.Routes {
		t.Run(route.Anchor, func(t *testing.T) {
			p, h := newTestPlugin(t, "")
			w := do(h, http.MethodPost, "/api/mockserver/api/mocks", "application/json",
				`{"request":{"method":"GET","path":"/x"},"response":{"status":200,"body":"ok"}}`)
			if w.Code != http.StatusOK {
				t.Fatalf("add a mock: %d %s", w.Code, w.Body)
			}
			id := onlyStub(t, p).Meta.ID
			hit := &mock.Record{
				Hit:      mock.Hit{MockID: id, MockType: "static"},
				Request:  mock.Incoming{Method: "GET", Path: "/x", Date: time.Now()},
				Response: mock.Outgoing{Status: 200, Date: time.Now()},
			}
			if err := p.store.Append(p.store.CurrentID(), hit); err != nil {
				t.Fatal(err)
			}
			curl := strings.ReplaceAll(route.ReqExample, "<id>", id)
			golden.Example(t, h, curl, route.RespExample)
		})
	}
}
