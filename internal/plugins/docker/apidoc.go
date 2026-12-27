package docker

import "github.com/assanoff/stend/internal/ui/apidocs"

var _ apidocs.Documented = (*Plugin)(nil)

// APIDoc returns the docker doc metadata for the /api/docs page.
func (p *Plugin) APIDoc() apidocs.Group {
	return apidocs.Group{
		Module: "docker",
		Title:  "Docker — the containers of the compose project",
		Routes: []apidocs.Route{
			{
				Method:      "POST",
				Path:        "/api/docker/exec",
				Anchor:      "docker-exec",
				Desc:        "Run a command in the container of a service of this compose project (STEND_DOCKER_PROJECT) and wait for it. 200 with any exit code; 404 when the project has no such service, 409 when it is not running.",
				ParamsLabel: "Body",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "service", Type: "string", Desc: "compose service, such as app", Required: true},
					{Name: "cmd", Type: "string[]", Desc: "command and its arguments, without a shell", Required: true},
				},
				RespType: "ExecResult",
				RespDesc: "{exit_code, stdout, stderr}",
				ReqExample: `curl -X POST http://localhost:8081/api/docker/exec \
  -H 'Content-Type: application/json' \
  -d '{"service": "app", "cmd": ["/usr/bin/orders-api", "cleanup"]}'`,
				RespExample: `{ "exit_code": 0, "stdout": "", "stderr": "{\"level\":\"INFO\",\"msg\":\"cleanup finished\"}\n" }`,
			},
			{
				Method:      "GET",
				Path:        "/api/docker/logs",
				Anchor:      "docker-logs",
				Desc:        "The log of the service's container as plain text, stdout and stderr merged in the order they were written; the container need not be running. 404 when the project has no such service.",
				ParamsLabel: "Parameters",
				ParamsHead:  "Name",
				Params: []apidocs.Param{
					{Name: "service", Type: "string", Desc: "compose service, such as app", Required: true},
					{Name: "since", Type: "string", Desc: "RFC 3339 time, Unix time or duration back from now (5m); empty → the whole log"},
					{Name: "tail", Type: "int", Desc: "only the last N lines; empty → all"},
				},
				RespType:    "text/plain",
				ReqExample:  `curl 'http://localhost:8081/api/docker/logs?service=app&since=2026-01-02T15:04:05Z'`,
				RespExample: `{"level":"INFO","msg":"device removed","token":"unreg-…tail"}`,
			},
			{
				Method:      "POST",
				Path:        "/api/docker/stop",
				Anchor:      "docker-stop",
				Desc:        "Stop every container of the service (SIGTERM, then SIGKILL after its stop timeout, 10 s by default); a stopped one stays as it is. 404 when the project has no such service.",
				ParamsLabel: "Body",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "service", Type: "string", Desc: "compose service, such as app", Required: true},
				},
				RespType: "ControlResult",
				RespDesc: "{status, containers}",
				ReqExample: `curl -X POST http://localhost:8081/api/docker/stop \
  -H 'Content-Type: application/json' -d '{"service": "app"}'`,
				RespExample: `{ "status": "ok", "containers": 1 }`,
			},
			{
				Method:      "POST",
				Path:        "/api/docker/start",
				Anchor:      "docker-start",
				Desc:        "Start every container of the service; a running one stays as it is. The response does not wait for the service to be ready. 404 when the project has no such service.",
				ParamsLabel: "Body",
				ParamsHead:  "Field",
				Params: []apidocs.Param{
					{Name: "service", Type: "string", Desc: "compose service, such as app", Required: true},
				},
				RespType: "ControlResult",
				RespDesc: "{status, containers}",
				ReqExample: `curl -X POST http://localhost:8081/api/docker/start \
  -H 'Content-Type: application/json' -d '{"service": "app"}'`,
				RespExample: `{ "status": "ok", "containers": 1 }`,
			},
		},
	}
}
