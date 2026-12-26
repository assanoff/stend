# Examples of stend

Small projects that run as they are. Each needs `stend` and Docker with compose 2.24 or later;
what else one needs is in its README. Clone the repository, then run the commands in the
directory of an example.

| Example | What it shows | Command |
|---|---|---|
| [basic](basic/) | a stand and its suites: resets, a mock of an external API, SQL checks, the UI | `stend test` |
| [ci](ci/) | the same project in CI: exit code, `junit.xml`, copies of the stand, GitHub and GitLab files | `stend test ../basic --report --parallel 2` |
| [faults](faults/) | an external API that is cut or slow, a database that goes away | `stend test` |
| [load](load/) | a light load check: one hurl file repeated 500 times by 8 clients | `stend up`, then `stend exec` |
| [running-env](running-env/) | an environment stend did not start, a Kubernetes namespace included; a smoke test after a deploy | `stend suite --url`, `--only`, `--vars` |
| [mocks-only](mocks-only/) | the mock server alone, for a frontend or mobile client | `stend serve` |

Start with `basic`. All but `mocks-only` test the service in [app](app/): orders in
PostgreSQL, priced by an external API that the mock server of stend plays.

A complete project, with gRPC, webhooks, coverage and about 60 tests, is
[skit-x](https://github.com/assanoff/skit-x).
