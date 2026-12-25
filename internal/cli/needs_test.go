package cli

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
	"github.com/assanoff/stend/internal/stand"
)

// shopFiles are the projects of a workspace: shop needs sms and mail, and
// mail needs sms too.
func shopFiles() map[string]string {
	app := "\napp: { service: app, port: 8080 }\n"
	return map[string]string{
		"shop/.stend/stend.yaml": "project: shop" + app +
			"needs: { sms: ../sms, post: ../mail }\n",
		"mail/.stend/stend.yaml": "project: mail" + app +
			"needs: { sms: ../sms }\n",
		"sms/.stend/stend.yaml": "project: sms" + app +
			"source: src\nbuild: { run: [go build] }\n" +
			"coverage: { packages: ./... }\n",
		"sms/src/go.mod": "module sms\n",
	}
}

// shopStands returns the stands of the project shop.
func shopStands(t *testing.T, d *fakeDriver) (s *stands, root string,
	text func() (out, errOut string)) {
	t.Helper()
	root = t.TempDir()
	writeProject(t, root, shopFiles())
	s, out, errOut := testStands(t, filepath.Join(root, "shop"), d)
	return s, root, func() (string, string) {
		return out.String(), errOut.String()
	}
}

// changes returns the calls of d but Services.
func changes(d *fakeDriver) []string {
	return slices.DeleteFunc(slices.Clone(d.calls), func(c string) bool {
		return strings.HasPrefix(c, "Services ")
	})
}

func TestUp_Needs(t *testing.T) {
	d := &fakeDriver{services: map[string][]environ.Service{
		"stend-shop": upServices, "stend-sms_shop": upServices}}
	s, _, text := shopStands(t, d)
	if err := (&upCommand{FixedPorts: true}).run(t.Context(),
		s); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"build stend-shop",
		"build stend-sms_mail-shop", "Provision stend-sms_mail-shop",
		"build stend-mail_shop", "Provision stend-mail_shop",
		"build stend-sms_shop", "Provision stend-sms_shop",
		"Provision stend-shop",
	}
	if got := changes(d); !slices.Equal(got, want) {
		t.Errorf("calls:\n got %q\nwant %q", got, want)
	}
	for _, env := range d.envs {
		if env.ID() != "stend-sms_shop" {
			continue
		}
		if env.NeededBy == nil || *env.NeededBy != (environ.NeededBy{
			Stand: "stend-shop", As: "sms"}) {
			t.Errorf("NeededBy = %+v", env.NeededBy)
		}
		if env.Cover || env.FixedPorts || filepath.Base(env.Source) != "src" {
			t.Errorf("cover %v, fixed ports %v, source %q: want no cover, "+
				"ephemeral ports and the sources of its own project",
				env.Cover, env.FixedPorts, env.Source)
		}
		break
	}
	out, _ := text()
	if !strings.Contains(out, "stend-sms_shop (sms, needed by stend-shop)\n") {
		t.Errorf("output lacks the stand it needs:\n%s", out)
	}
}

// TestUp_NeededByHand: stend up --name of a stand another one needs keeps it
// on the network of that one.
func TestUp_NeededByHand(t *testing.T) {
	d := &fakeDriver{}
	s, root, _ := shopStands(t, d)
	if err := (&upCommand{}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	s.dir = filepath.Join(root, "sms")
	if err := (&upCommand{Name: "shop"}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	env := d.envs[len(d.envs)-1]
	if env.NeededBy == nil || env.NeededBy.Stand != "stend-shop" {
		t.Errorf("%s: NeededBy = %+v, want stend-shop", env.ID(), env.NeededBy)
	}
}

func TestNeeds_Errors(t *testing.T) {
	app := "\napp: { service: app, port: 8080 }\n"
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"no project", map[string]string{"shop/.stend/stend.yaml": "project: " +
			"shop" + app + "needs: { sms: ../smss }\n"},
			"needs.sms: "},
		{"below a project", map[string]string{"shop/.stend/stend.yaml": "project: " +
			"shop" + app + "needs: { sms: ../sms/src }\n"},
			"has no .stend/stend.yaml"},
		{"cycle", map[string]string{"sms/.stend/stend.yaml": "project: sms" +
			app + "needs: { shop: ../shop }\n"}, "needs this project itself"},
		{"twice", map[string]string{"shop/.stend/stend.yaml": "project: shop" +
			app + "needs: { a: ../sms, b: ../sms }\n"}, "is needs.a already"},
		{"broken", map[string]string{"sms/.stend/stend.yaml": "nope: 1\n"},
			`unknown key "nope"`},
		{"no sources", map[string]string{"sms/.stend/local.yaml": "source: " +
			"nowhere\n"}, "nowhere: no such directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &fakeDriver{}
			s, root, _ := shopStands(t, d)
			writeProject(t, root, tt.files)
			err := (&upCommand{}).run(t.Context(), s)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
			if len(d.calls) != 0 {
				t.Errorf("calls %q before the needs were checked", d.calls)
			}
		})
	}
}

func TestDown_Needs(t *testing.T) {
	d := &fakeDriver{}
	s, root, _ := shopStands(t, d)
	if err := (&upCommand{}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	d.calls = nil
	d.errs = map[string]error{"Destroy stend-mail_shop": errors.New("boom")}
	err := (&downCommand{Volumes: true}).run(t.Context(), s)
	if err == nil || err.Error() != "stend-mail_shop: boom" {
		t.Errorf("err = %v, want that of stend-mail_shop", err)
	}
	want := []string{"Destroy stend-shop volumes",
		"Destroy stend-sms_shop volumes", "Destroy stend-mail_shop volumes",
		"Destroy stend-sms_mail-shop volumes"}
	if got := changes(d); !slices.Equal(got, want) {
		t.Errorf("calls:\n got %q\nwant %q", got, want)
	}
	left, err := environ.Names(d.envs[0].Manifest)
	if err != nil || len(left) != 0 {
		t.Errorf("state of %q stays in %s, %v", left, root, err)
	}

	// the stand is gone: a second down finds nothing of the others either
	d.calls, d.errs = nil, nil
	if err := (&downCommand{}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if got := changes(d); len(got) != 0 {
		t.Errorf("calls %q, want none", got)
	}
}

func TestPS_Needs(t *testing.T) {
	d := &fakeDriver{}
	s, _, text := shopStands(t, d)
	if err := (&upCommand{}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	d.services = map[string][]environ.Service{"stend-shop": upServices,
		"stend-mail_shop": upServices}
	before, _ := text()
	if err := (&psCommand{}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	out, _ := text()
	out = strings.TrimPrefix(out, before)
	if !strings.HasPrefix(out, "stend-shop\n") ||
		!strings.Contains(out, "stend-mail_shop (post, needed by stend-shop)\n") ||
		strings.Contains(out, "stend-sms_shop") {
		t.Errorf("ps:\n%s", out)
	}
}

func TestNeedsRun(t *testing.T) {
	all := map[string][]environ.Service{"stend-shop": upServices,
		"stend-mail_shop": upServices, "stend-sms_shop": upServices,
		"stend-sms_mail-shop": upServices}
	d := &fakeDriver{services: all}
	s, _, _ := shopStands(t, d)
	if err := (&upCommand{}).run(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	env, err := s.find("")
	if err != nil {
		t.Fatal(err)
	}
	c := &testCommand{NoBuild: true}
	if err := s.needsRun(t.Context(), env); err != nil {
		t.Error(err)
	}
	if !c.asItRuns(t.Context(), s, env, upServices) {
		t.Error("--no-build does not leave a stand whose needs run")
	}
	all["stend-mail_shop"] = exited(upServices, "app")
	err = s.needsRun(t.Context(), env)
	if !errors.Is(err, stand.ErrNotUp) ||
		!strings.Contains(errText(err), "stend-mail_shop") {
		t.Errorf("err = %v, want ErrNotUp of stend-mail_shop", err)
	}
	if c.asItRuns(t.Context(), s, env, upServices) {
		t.Error("--no-build leaves a stand whose needs do not run")
	}
}

func TestCheckStands(t *testing.T) {
	s, _, _ := shopStands(t, &fakeDriver{})
	env, err := s.find("")
	if err != nil {
		t.Fatal(err)
	}
	for n, want := range map[int]string{1: "", 2: "", 3: "--parallel 3: each " +
		"copy needs 3 stands beside its own, 12 stands in all, and stend " +
		"runs 8 at most: use --parallel 2"} {
		err := s.checkStands(env, n)
		if got := errText(err); got != want {
			t.Errorf("%d copies: %q, want %q", n, got, want)
		}
	}
}

// errText returns the text of err, "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestCheck_Needs(t *testing.T) {
	s, root, _ := shopStands(t, &fakeDriver{})
	paths, err := manifest.Find(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	k := &checker{s: s, paths: paths}
	k.manifest()
	r := k.needs()
	if len(r.problems) != 0 || !strings.Contains(r.found, "post in "+
		filepath.Join(root, "mail")) {
		t.Errorf("needs = %+v", r)
	}
}
