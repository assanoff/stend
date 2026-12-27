package grpcbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	codepb "google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/assanoff/stend/internal/grpctypes"
)

// connect returns a connection to target, over plaintext HTTP/2, that is ready
// for calls; the caller closes it. Its error is the reason why there is none.
//
// The target is passed through to the dialer, which looks the name up now: the
// resolver of grpc-go would keep the address for 30 seconds. Without
// WithNoProxy grpc-go honours HTTPS_PROXY, which Docker may put into
// containers.
func connect(ctx context.Context, target string) (*grpc.ClientConn, error) {
	conn, err := grpc.NewClient("passthrough:///"+target, grpc.WithNoProxy(),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	conn.Connect()
	for {
		switch s := conn.GetState(); s {
		case connectivity.Ready:
			return conn, nil
		case connectivity.TransientFailure:
			// a stream fails at once, and its error tells why
			_, err := conn.NewStream(ctx, &grpc.StreamDesc{}, "/")
			_ = conn.Close()
			return nil, errors.New(status.Convert(err).Message())
		default:
			if !conn.WaitForStateChange(ctx, s) {
				_ = conn.Close()
				return nil, ctx.Err()
			}
		}
	}
}

// outcome is how a call ended.
type outcome struct {
	err             error // the status, nil for OK
	header, trailer metadata.MD
	body            proto.Message // empty when err is set
}

// invoke makes the unary call method with the request in.
func invoke(ctx context.Context, conn *grpc.ClientConn, method protoreflect.MethodDescriptor, in proto.Message) *outcome {
	o := &outcome{body: dynamicpb.NewMessage(method.Output())}
	path := fmt.Sprintf("/%s/%s", method.Parent().FullName(), method.Name())
	o.err = conn.Invoke(ctx, path, in, o.body, grpc.Header(&o.header),
		grpc.Trailer(&o.trailer))
	return o
}

// answer is the outcome of a call as the bridge answers it.
type answer struct {
	Code     string              `json:"code"`
	Message  string              `json:"message"`
	Details  []json.RawMessage   `json:"details"`
	Headers  map[string][]string `json:"headers"`
	Trailers map[string][]string `json:"trailers"`
	Body     json.RawMessage     `json:"body"`
}

// answer returns o with its messages as JSON. types knows those of the
// google.protobuf.Any fields in them.
func (o *outcome) answer(types grpctypes.Types) (*answer, error) {
	st := status.Convert(o.err).Proto()
	a := &answer{
		Code:     codepb.Code(st.GetCode()).String(),
		Message:  st.GetMessage(),
		Details:  []json.RawMessage{},
		Headers:  values(o.header),
		Trailers: values(o.trailer),
	}
	for _, d := range st.GetDetails() {
		data, err := types.Marshal(d)
		if err != nil { // a type nobody knows
			data, err = json.Marshal(map[string]any{
				"@type": d.GetTypeUrl(),
				"value": d.GetValue(),
			})
		}
		if err != nil {
			return nil, err
		}
		a.Details = append(a.Details, data)
	}
	if o.err != nil {
		return a, nil
	}
	body, err := types.Marshal(o.body)
	a.Body = body
	return a, err
}

// values returns metadata with its binary values in base64.
func values(md metadata.MD) map[string][]string {
	out := map[string][]string{}
	for name, vs := range md {
		for _, v := range vs {
			if strings.HasSuffix(name, "-bin") {
				v = base64.StdEncoding.EncodeToString([]byte(v))
			}
			out[name] = append(out[name], v)
		}
	}
	return out
}
