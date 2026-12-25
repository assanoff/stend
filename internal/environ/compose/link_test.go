package compose

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/stend/internal/environ"
)

// inspectLine is a container of docker inspect: id, of service, on networks,
// each with its aliases.
func inspectLine(id, service string, networks map[string][]string) any {
	ns := map[string]any{}
	for n, aliases := range networks {
		ns[n] = map[string]any{"Aliases": aliases}
	}
	return map[string]any{"Id": id,
		"Config":          map[string]any{"Labels": map[string]string{serviceLabel: service}},
		"NetworkSettings": map[string]any{"Networks": ns}}
}

// linked answers as healthy, for the containers of docker inspect, with the
// networks stend created and the containers that are on any of them.
func linked(t *testing.T, addr string, containers []any, networks,
	on string) func(line string) reply {
	t.Helper()
	data, err := json.Marshal(containers)
	if err != nil {
		t.Fatal(err)
	}
	answer := healthy(testConfig(t), addr)
	return func(line string) reply {
		switch {
		case strings.HasPrefix(line, "ps --all --quiet --filter label="):
			return reply{stdout: "c1\nc2\n"}
		case strings.HasPrefix(line, "ps --all --quiet --filter network="):
			return reply{stdout: on}
		case strings.HasPrefix(line, "inspect "):
			return reply{stdout: string(data)}
		case strings.HasPrefix(line, "network ls "):
			return reply{stdout: networks}
		}
		return answer(line)
	}
}

const networkList = "network ls --filter label=stend.io/managed=true " +
	"--format {{.Name}}"

// TestDriver_Provision_Links: a stand that needs others and one that another
// needs create their containers, join the network and only then start.
func TestDriver_Provision_Links(t *testing.T) {
	const own, parent = "stend-orders-api_needs", "stend-shop_needs"
	def := []string{"app"}
	tests := []struct {
		name       string
		needs      map[string]string
		neededBy   *environ.NeededBy
		containers []any
		networks   string
		want       []string // of docker network
	}{
		{
			name:  "needs others",
			needs: map[string]string{"sms": "../sms"},
			containers: []any{
				inspectLine("c1", "app", map[string][]string{"d": def}),
				inspectLine("c2", "proxy", map[string][]string{"host": nil}),
			},
			want: []string{networkList,
				"network create --label stend.io/managed=true " + own,
				"network connect " + own + " c1"},
		},
		{
			name:     "is needed",
			neededBy: &environ.NeededBy{Stand: "stend-shop", As: "orders"},
			networks: parent + "\n",
			containers: []any{
				inspectLine("c1", "app", map[string][]string{"d": def}),
				inspectLine("c2", "db", map[string][]string{"d": {"db"}}),
			},
			want: []string{networkList,
				"network connect --alias app.orders " + parent + " c1",
				"network connect --alias db.orders " + parent + " c2"},
		},
		{
			name:     "is there, one under an old name",
			neededBy: &environ.NeededBy{Stand: "stend-shop", As: "orders"},
			networks: parent + "\n",
			containers: []any{
				inspectLine("c1", "app", map[string][]string{"d": def,
					parent: {"app.orders"}}),
				inspectLine("c2", "db", map[string][]string{"d": {"db"},
					parent: {"db.old"}}),
			},
			want: []string{networkList,
				"network disconnect " + parent + " c2",
				"network connect --alias db.orders " + parent + " c2"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := driverStand(t.TempDir())
			env.Manifest.Needs, env.NeededBy = tt.needs, tt.neededBy
			s := &script{answer: linked(t, newHealthServer(t).addr(),
				tt.containers, tt.networks, "")}
			d := &Driver{Runner: s.run, Version: "v1.4.0",
				poll: time.Millisecond}
			if err := d.Provision(t.Context(), env); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, l := range s.lines() {
				if strings.HasPrefix(l, "network ") {
					got = append(got, l)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("networks:\n got %q\nwant %q", got, tt.want)
			}
			lines := s.lines()
			create := slices.Index(lines, "compose up --no-start")
			connect := slices.Index(lines, tt.want[len(tt.want)-1])
			start := slices.Index(lines, "compose up -d")
			if create < 0 || connect < create || start < connect {
				t.Errorf("want create, connect, start in %q", lines)
			}
		})
	}
}

// TestDriver_Restart_Links: the recreated container joins the network before
// it starts, and is not recreated again.
func TestDriver_Restart_Links(t *testing.T) {
	env := driverStand(t.TempDir())
	env.Manifest.Needs = map[string]string{"sms": "../sms"}
	s := &script{answer: linked(t, newHealthServer(t).addr(),
		[]any{inspectLine("c1", "app", map[string][]string{"d": {"app"}})},
		"stend-orders-api_needs\n", "")}
	d := &Driver{Runner: s.run, poll: time.Millisecond}
	err := d.Restart(t.Context(), env, "app", map[string]string{"A": "1"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range s.lines() {
		if strings.HasPrefix(l, "compose up") ||
			strings.HasPrefix(l, "network connect") {
			got = append(got, l)
		}
	}
	want := []string{"compose up --no-start --no-deps --force-recreate app",
		"network connect stend-orders-api_needs c1",
		"compose up -d --no-deps app"}
	if !slices.Equal(got, want) {
		t.Errorf("commands:\n got %q\nwant %q", got, want)
	}
}

// TestDriver_Destroy_Links: the network goes with the last stand on it.
func TestDriver_Destroy_Links(t *testing.T) {
	const network = "stend-shop_needs"
	for _, tt := range []struct {
		name, networks, on string
		removed            bool
	}{
		{name: "the last", networks: network, removed: true},
		{name: "others on it", networks: network, on: "c9\n"},
		{name: "gone already", networks: "stend-shop_needs2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env := driverStand(t.TempDir())
			env.NeededBy = &environ.NeededBy{Stand: "stend-shop", As: "o"}
			s := &script{answer: linked(t, "", nil, tt.networks, tt.on)}
			d := &Driver{Runner: s.run}
			if err := d.Destroy(t.Context(), env, false); err != nil {
				t.Fatal(err)
			}
			lines := s.lines()
			rm := slices.Index(lines, "network rm "+network)
			if (rm >= 0) != tt.removed {
				t.Errorf("removed %v, want %v: %q", rm >= 0, tt.removed, lines)
			}
			down := slices.Index(lines, "compose down --remove-orphans")
			if down < 0 || tt.removed && rm < down {
				t.Errorf("want down, then the network: %q", lines)
			}
		})
	}
}

// TestDriver_Link_Fails: a docker that cannot connect a container stops the
// stand before it starts.
func TestDriver_Link_Fails(t *testing.T) {
	env := driverStand(t.TempDir())
	env.Manifest.Needs = map[string]string{"sms": "../sms"}
	answer := linked(t, "", []any{inspectLine("c1", "app",
		map[string][]string{"d": {"app"}})}, "", "")
	s := &script{answer: func(line string) reply {
		if strings.HasPrefix(line, "network connect") {
			return reply{code: 1, stderr: "no such container"}
		}
		return answer(line)
	}}
	d := &Driver{Runner: s.run, Version: "v1.4.0"}
	err := d.Provision(t.Context(), env)
	if err == nil || !strings.Contains(err.Error(),
		"docker network connect: no such container") {
		t.Errorf("err = %v, want that of docker network connect", err)
	}
	if slices.Contains(s.lines(), "compose up -d") {
		t.Errorf("the stand started: %q", s.lines())
	}
}

// TestStarted_NeededBy: the commands after stend up know the stand that
// needs this one.
func TestStarted_NeededBy(t *testing.T) {
	env := driverStand(t.TempDir())
	env.NeededBy = &environ.NeededBy{Stand: "stend-shop", As: "orders"}
	if err := env.SaveStarted(); err != nil {
		t.Fatal(err)
	}
	got := driverStand(env.Manifest.Paths.Root)
	if ok, err := got.LoadStarted(); !ok || err != nil {
		t.Fatalf("LoadStarted = %v, %v", ok, err)
	}
	if got.NeededBy == nil || *got.NeededBy != *env.NeededBy {
		t.Errorf("NeededBy = %+v, want %+v", got.NeededBy, env.NeededBy)
	}
	if _, err := os.Stat(filepath.Join(env.StateDir(),
		"started.json")); err != nil {
		t.Error(err)
	}
}
