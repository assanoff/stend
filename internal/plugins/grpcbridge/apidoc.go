package grpcbridge

import "github.com/assanoff/stend/internal/ui/apidocs"

var _ apidocs.Documented = (*Plugin)(nil)

// APIDoc returns the docs metadata of the bridge for the /api/docs page.
func (p *Plugin) APIDoc() apidocs.Group {
	return apidocs.Group{Module: "grpc", Title: "gRPC Bridge — calls with JSON", Routes: []apidocs.Route{{
		Method:      "POST",
		Path:        "/api/grpc/{service}/{method}",
		Anchor:      "grpc-call",
		Desc:        "Make a unary call to " + p.target + ". service is the full name with its package; the body is the request message as JSON (protojson), at most 4 MiB, empty for an empty message. 200 says that the call was made: code holds its gRPC code. Any other status is an error of the bridge: 400 a bad header or body, or a streaming method; 404 no such service or method; 502 the server is not there or has no reflection; 500 a bad descriptor set, or an Any of an unknown type in the answer.",
		ParamsLabel: "Headers",
		ParamsHead:  "Name",
		Params: []apidocs.Param{
			{Name: "x-grpc-meta-<name>", Type: "string", Desc: "metadata <name>; a repeated header is several values, and the value of a name that ends in -bin is base64"},
			{Name: "x-grpc-timeout", Type: "duration", Desc: "deadline of the call, such as 500ms; default 10s, at most 1m"},
		},
		RespType: "Answer",
		RespDesc: "{code, message, details, headers, trailers, body}: body is the answer message, null when code is not OK; default values are written, int64 is a string",
		ReqExample: `curl -X POST http://localhost:8081/api/grpc/shop.v1.Orders/Create \
  -H 'x-grpc-meta-authorization: Bearer secret' \
  -d '{ "sku": "tea", "quantity": 3 }'`,
		RespExample: `{ "code": "OK", "message": "", "details": [],
  "headers": { "content-type": ["application/grpc"] },
  "trailers": {},
  "body": { "id": "7", "sku": "tea", "quantity": 3 } }`,
	}}}
}
