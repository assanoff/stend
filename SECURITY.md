# Security

stend is a tool for test stands and has no authentication, by design. Whoever reaches the port of
the sidecar can run SQL, publish to the broker and change the mocks; with `stend.docker: true` also
run commands in the containers of the stand. The sidecar refuses the requests a browser marks as
those of a page of another site (`Sec-Fetch-Site`, `Origin`) and the requests to a host name that a
public site may have ([which names pass](docs/sidecar.md#host-names)), and nothing else. Never expose
it to an untrusted network:

- `stend up` publishes the ports of a stand on 127.0.0.1. With `--fixed-ports` the services of your
  compose files get the addresses written there, which may be open to the network.
- `stend server` listens on a loopback address and refuses any other.
- `stend serve`, run by hand, listens on 127.0.0.1, ports 8080 and 8081. `--host` opens both to the
  network. The image of stend listens on every address of its container: publish its ports on
  127.0.0.1 (`-p 127.0.0.1:8081:8081`), and do not run it with `--network host`.

The reports of runs, and their copies in `~/.stend/`, hold the requests and answers of the tests with
the tokens and passwords in them: see [docs/reports.md](docs/reports.md#secrets-in-a-report).

What the sidecar does for whoever reaches its port is not a vulnerability. These are:

- a stand of `stend up`, `stend serve` or `stend server` that other machines can reach by default;
- a request to the sidecar that gets at files or containers that are not of its stand;
- a page of another site that reads or changes something through `stend server` or the sidecar;
- a known hole in the published image that using stend exposes.

To report one, do not open an issue: in the Security tab of this repository choose **Report a
vulnerability**. The report is private.
