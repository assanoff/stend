package compose

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/assanoff/stend/internal/environ"
	"github.com/assanoff/stend/internal/manifest"
)

// Check reports what in the stand env, whose compose files give cfg, would
// stop Provision or leave the stand of no use to the tests, without
// starting anything. version is the version of this binary, for the image
// of a generated sidecar. All problems are reported at once, each with the
// file and key of the manifest:
//
//   - app.service and the services of reset.remigrate and reset.seed are
//     services of the compose files;
//   - the application publishes app.port when the stand checks its
//     app.health there;
//   - a sidecar the compose files describe publishes stend.port: up waits
//     for its health there, and stend suite reaches its API there;
//   - a generated sidecar has an image and module keys WriteSidecar can
//     write, its API is not on the port of its mock engine, and the
//     application has a network of the stand for it to join.
func Check(env *environ.Env, cfg *Config, version string) error {
	m := env.Manifest
	var errs []error
	if err := hasService(m, cfg, "app.service", m.App.Service); err != nil {
		errs = append(errs, err)
	} else if m.App.Health != "" &&
		!publishes(cfg.Services[m.App.Service], m.App.Port) {
		errs = append(errs, m.Problem("app.port", "%d is not published by "+
			"%s in the compose files, and stend up checks app.health there: "+
			"publish it, as ports: [\"%d\"]", m.App.Port, m.App.Service,
			m.App.Port))
	}
	sidecar, described := cfg.Services[m.Stend.Service]
	switch {
	case described && !publishes(sidecar, m.Stend.Port):
		errs = append(errs, m.Problem("stend.port", "%d is not published "+
			"by %s in the compose files, and stend up and stend suite reach "+
			"the sidecar there: publish it, as ports: [\"%d\"]", m.Stend.Port,
			m.Stend.Service, m.Stend.Port))
	case !described:
		_, imageErr := SidecarImage(m, version)
		_, modErr := moduleFiles(m)
		errs = append(errs, imageErr, modErr, sidecarProblems(m, cfg))
	}
	for i, s := range m.Reset.Remigrate {
		if s.Service == m.Stend.Service {
			continue // a generated sidecar is not in cfg
		}
		key := fmt.Sprintf("reset.remigrate[%d].service", i)
		if err := hasService(m, cfg, key, s.Service); err != nil {
			errs = append(errs, err)
		}
	}
	if name := m.Reset.Seed.Service; name != "" && name != m.Stend.Service {
		err := hasService(m, cfg, "reset.seed.service", name)
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// hasService reports a service name, the value of key, that the compose
// files, whose config is cfg, do not have.
func hasService(m *manifest.Manifest, cfg *Config, key, name string) error {
	if _, ok := cfg.Services[name]; ok {
		return nil
	}
	names := slices.Sorted(maps.Keys(cfg.Services))
	if len(names) == 0 {
		return m.Problem(key, "the compose files have no service %q, nor "+
			"any other", name)
	}
	return m.Problem(key, "the compose files have no service %q, only %s",
		name, strings.Join(names, ", "))
}

// publishes tells whether the service sv publishes its TCP port port on
// this machine.
func publishes(sv Service, port int) bool {
	return slices.ContainsFunc(sv.Ports, func(p Port) bool {
		return p.Target == port && (p.Protocol == "" || p.Protocol == "tcp")
	})
}
