package consumer

import (
	"testing"

	"github.com/assanoff/skit/broker"

	"github.com/assanoff/stend/internal/golden"
)

// The examples of the /api/docs page work, and their answers are those of the
// page.
func TestAPIDocExamples(t *testing.T) {
	orders := &consumerInstance{config: consumerConfig{Name: "orders",
		Exchange: "orders", Queue: "stend.orders", RoutingKey: "order.#"}}
	if err := orders.record(t.Context(), broker.Message{Data: []byte(`{"id": 1}`)}); err != nil {
		t.Fatal(err)
	}
	p := &Plugin{consumers: map[string]*consumerInstance{"orders": orders}}
	h := golden.Routes(p.Install)
	for _, route := range p.APIDoc().Routes {
		t.Run(route.Anchor, func(t *testing.T) {
			golden.Example(t, h, route.ReqExample, route.RespExample)
		})
	}
}
