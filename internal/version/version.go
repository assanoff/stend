// Package version reports the version the binary was built from.
package version

import "runtime/debug"

// version is stamped at link time by `make build VERSION=…` and the release
// image (-X github.com/assanoff/stend/internal/version.version=v0.1.0). Empty
// for `go install …@vX.Y.Z` and plain `go build`: the Go toolchain records the
// module version itself.
var version string

// String returns the stamped version, else the module version recorded by the
// Go toolchain, else "(devel)".
func String() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
