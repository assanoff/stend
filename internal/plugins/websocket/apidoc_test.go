package websocket

import (
	"testing"

	"github.com/centrifugal/centrifuge-go"

	"github.com/assanoff/stend/internal/golden"
)

// The examples of the /api/docs page work, one after another, and their
// answers are those of the page.
func TestAPIDocExamples(t *testing.T) {
	p := newPlugin(t, centrifugo(t, "", func(string) string { return `"subscribe":{}` }))
	h := golden.Routes(p.Install)
	for i, route := range p.APIDoc().Routes {
		if i == 1 { // the first one connects user 100
			c := p.connections[100]
			if c == nil {
				t.Fatal("user 100 of the examples is not connected")
			}
			e := centrifuge.PublicationEvent{}
			e.Data = []byte(`{"id": 1}`)
			c.record(e)
		}
		t.Run(route.Anchor, func(t *testing.T) {
			golden.Example(t, h, route.ReqExample, route.RespExample)
		})
	}
}
