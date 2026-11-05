package docker

import "github.com/assanoff/stend/internal/ui/apidocs"

// APIDoc returns the docker doc metadata for the /api/docs page.
func (p *Plugin) APIDoc() apidocs.Group {
	return apidocs.Group{
		Module: "docker",
		Title:  "Docker — commands in containers",
		Routes: []apidocs.Route{
			{
				Method: "POST",
				Path:   "/api/docker/exec",
				Anchor: "docker-exec",
				Desc: "Run a command in the container of a service of this compose project (STEND_DOCKER_PROJECT) " +
					"and wait for it. 200 with any exit code; 404 when the project has no running container of the " +
					"service.",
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
		},
	}
}
