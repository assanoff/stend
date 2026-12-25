//go:build docker

package compose_test

// The integration test of needs: two copies of testdata/orders-api, one of
// which needs the other. Both have the services app, postgres and stend, so
// the test also sees that no name leads to the stand of the other.

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/standtest"
)

// address returns the addresses, in the sidecar of the stand name, of the
// host names hosts.
func (p *project) address(t *testing.T, name string, hosts ...string) string {
	t.Helper()
	args := []string{"exec"}
	if name != "" {
		args = append(args, "--name", name)
	}
	args = append(args, "stend", "--", "sh", "-c", "for h in "+
		strings.Join(hosts, " ")+"; do getent hosts $h | cut -d' ' -f1; done")
	return p.Must(t, args...).Stdout
}

// noNetwork checks that the network the stand id shared with those it needs
// is gone, and removes it when it is not.
func noNetwork(t *testing.T, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), standtest.Timeout)
	defer cancel()
	if _, err := standtest.Docker(ctx, "network", "inspect",
		id+"_needs"); err != nil {
		return
	}
	t.Errorf("the network %s_needs stays", id)
	if out, err := standtest.Docker(ctx, "network", "rm",
		id+"_needs"); err != nil {
		t.Errorf("docker network rm: %v\n%s", err, out)
	}
}

func TestIntegration_Needs(t *testing.T) {
	shop, orders := newProject(t), newProject(t)
	local := filepath.Join(shop.Dir, ".stend", "local.yaml")
	standtest.WriteFile(t, local, "project: "+shop.Name+"\nstend:\n  image: "+
		standtest.Setup(t).Image+"\nneeds: { orders: "+orders.Dir+" }\n")

	copyName := shop.Name // of the stand of orders that shop needs
	t.Cleanup(func() { noNetwork(t, shop.ID("")) })
	t.Cleanup(func() { standtest.Remove(t, orders.ID(copyName)) })
	r := shop.Up(t, "")
	if want := orders.ID(copyName) + " (orders, needed by " + shop.ID("") +
		")"; !strings.Contains(r.Stdout, want) {
		t.Errorf("stend up: no %q in the output:\n%s", want, r.Stdout)
	}

	// The suite recreates the application of shop with another environment
	// and back: it stays on the network.
	shop.Must(t, "suite")
	health := shop.Must(t, "exec", "stend", "--", "wget", "-qO-",
		"http://app.orders:8080/health")
	t.Logf("app.orders: %s", health.Stdout)

	// A bare name leads to the own stand, on both sides.
	own := shop.address(t, "", "app", "postgres", "stend")
	theirs := orders.address(t, copyName, "app", "postgres", "stend")
	if len(strings.Fields(own)) != 3 || len(strings.Fields(theirs)) != 3 {
		t.Errorf("addresses %q and %q, want three of each", own, theirs)
	}
	for _, a := range strings.Fields(own) {
		for _, b := range strings.Fields(theirs) {
			if a == b {
				t.Errorf("both stands reach %s: %q and %q", a, own, theirs)
			}
		}
	}
	shop.Must(t, "up") // again, on the stands that run
	shop.Must(t, "exec", "stend", "--", "wget", "-qO-",
		"http://app.orders:8080/health")

	shop.Must(t, "down", "-v")
	standtest.CheckGone(t, shop.ID(""))
	standtest.CheckGone(t, orders.ID(copyName))
	orders.checkNoState(t, copyName)
}

// TestIntegration_Needs_Parallel: every copy of a parallel run has its own
// copy of the stand it needs, and stend down removes them all.
func TestIntegration_Needs_Parallel(t *testing.T) {
	shop, orders := newProject(t), newProject(t)
	local := filepath.Join(shop.Dir, ".stend", "local.yaml")
	standtest.WriteFile(t, local, "project: "+shop.Name+"\nstend:\n  image: "+
		standtest.Setup(t).Image+"\nneeds: { orders: "+orders.Dir+" }\n")
	ids := []string{shop.ID(""), shop.ID("default--2"), orders.ID(shop.Name),
		orders.ID(shop.Name + "-default--2")}
	for _, id := range ids[:2] {
		t.Cleanup(func() { noNetwork(t, id) })
	}
	for _, id := range ids {
		t.Cleanup(func() { standtest.Remove(t, id) })
	}
	r := shop.Must(t, "test", "--parallel", "2")
	for _, id := range ids {
		if !strings.Contains(r.Stdout, id) {
			t.Errorf("stend test: no %s in the output:\n%s", id, r.Stdout)
		}
	}
	shop.Must(t, "down", "-v")
	for _, id := range ids {
		standtest.CheckGone(t, id)
	}
}
