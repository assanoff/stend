// Stend runs end-to-end tests of an API service in a stand: the service, its
// database and broker, and stend itself as a sidecar, started by docker compose
// on this machine. In the stand the tests control and observe everything
// around the service: its upstream HTTP APIs, its database, its broker and its
// containers. Tests are [Hurl] files; stend runs the hurl binary, it does not
// replace it.
//
// stend has no authentication, runs any SQL and can exec into containers. It is
// a tool for local runs and CI: never expose it to an untrusted network.
//
// Usage:
//
//	stend [-C DIR] <command> [flags]
//
// The commands of every day:
//
//	stend init       write .stend/stend.yaml and a smoke test
//	stend test       bring the stand up and run every suite
//	stend suite      run every suite on the stand that is up
//	stend run FILE   run one file or suite, without resets
//	stend down -v    remove the stand
//
// stend <command> --help prints the flags of a command. The documentation is
// in the docs directory of the repository, a page for a subject: the manifest,
// stands, tests, the sidecar, reports, the history and every command. Small
// projects that run as they are live in examples.
//
// [Hurl]: https://hurl.dev
package main
