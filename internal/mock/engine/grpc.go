package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	codepb "google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/assanoff/stend/internal/grpctypes"
	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"

	// The mock port has to read calls that a client compressed with gzip: grpc
	// refuses them unless the program registers the compressor by this import.
	_ "google.golang.org/grpc/encoding/gzip"
)

// StatusCallFailed is the engine status of a gRPC call without an answer: its
// message, or that of its stub, cannot be read.
const (
	StatusCallFailed = 603
	msgCallFailed    = "Error during gRPC answering"
)

// The headers of a reply that hold the status of a call, as gRPC names them.
const (
	statusHeader  = "Grpc-Status"
	messageHeader = "Grpc-Message"
)

// New returns the handler of the mock port, which answers HTTP requests and
// gRPC calls. A panic while answering a request (for example a stub status
// net/http refuses) yields an empty 500 and no history record. A call is
// matched as the request it is on the wire, POST /package.Service/Method, with
// its message as JSON; find knows the types of the messages.
func New(store *mock.Store, find grpctypes.Finder) http.Handler {
	c := &caller{engine: &handler{store: store}, find: find}
	calls := grpc.NewServer(grpc.UnknownServiceHandler(c.serve))
	return guard(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			contentType := r.Header.Get("Content-Type")
			if r.ProtoMajor == 2 && strings.HasPrefix(contentType, "application/grpc") {
				calls.ServeHTTP(w, r)
				return
			}
			c.engine.ServeHTTP(w, r)
		}))
}

// caller answers gRPC calls from the stubs of engine.
type caller struct {
	engine *handler
	find   grpctypes.Finder
}

// call is a unary gRPC call: its method and the types of its messages.
type call struct {
	method protoreflect.MethodDescriptor
	types  grpctypes.Types
}

// outcome is the answer to a call, and how the history shows it.
type outcome struct {
	message  proto.Message // nil when status is an error
	status   *status.Status
	metadata metadata.MD
	delay    time.Duration
	shown    mock.Outgoing
}

// serve answers a call and records it, as ServeHTTP does for a request. A stub
// that has no answer keeps its quota.
func (c *caller) serve(_ any, stream grpc.ServerStream) (err error) {
	defer func() { // grpc-go does not recover: a panic would stop stend
		if v := recover(); v != nil {
			logPanic(v)
			err = status.Error(codes.Internal, "stend: the mock panicked")
		}
	}()
	start := time.Now()
	path, _ := grpc.MethodFromServerStream(stream)
	in, body, err := c.receive(path, stream)
	req := incoming(stream.Context(), path, body)
	record := &mock.Record{Request: *req}
	session := c.engine.store.CurrentID()
	var out outcome
	if err == nil {
		session, record.Hit, out, err = c.answer(stream.Context(), in, req)
		if err == nil {
			err = stream.SetHeader(out.metadata)
		}
		if err != nil {
			c.engine.store.Release(session, record.Hit.MockID)
		}
	}
	if err != nil {
		// By build, protobuf puts a space or a no-break space into its
		// errors: the text must not differ between builds of stend.
		text := strings.ReplaceAll(err.Error(), "\u00a0", " ")
		out = refuseCall(&failure{status: StatusCallFailed, Request: req,
			Message: msgCallFailed + ": " + text})
	}

	end := out.status
	if out.delay > 0 {
		record.Hit.Delay = out.delay.String()
		pause(stream.Context(), out.delay)
		// grpc-go ends the context at the deadline of the client. The client
		// may read an answer sent then before it notices the deadline itself.
		if err := stream.Context().Err(); err != nil {
			end, out.message = status.FromContextError(err), nil
		}
	}
	if out.message != nil {
		if err := stream.SendMsg(out.message); err != nil {
			slog.Warn("Client did not get the whole answer", "error", err)
		}
	}
	record.Response = out.shown
	record.Response.Date = time.Now()
	if err := c.engine.store.Append(session, record); err != nil {
		slog.Error("History record lost", "session", session, "error", err)
	}
	slog.Info("Handled call",
		"method", path,
		"code", end.Code().String(),
		"latency", time.Since(start).String(),
	)
	return end.Err()
}

// receive reads the request message of the method in path, as JSON. With an
// error the message is empty: the history shows the call without it.
func (c *caller) receive(path string, stream grpc.ServerStream) (call, []byte, error) {
	service, name, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	method, files, err := grpctypes.FindMethod(c.find, service, name)
	if err != nil {
		return call{}, nil, err
	}
	if method.IsStreamingClient() || method.IsStreamingServer() {
		return call{}, nil, errors.New("a streaming method: mocks answer unary calls")
	}
	in := dynamicpb.NewMessage(method.Input())
	if err := stream.RecvMsg(in); err != nil {
		return call{}, nil, fmt.Errorf("read the message: %s",
			status.Convert(err).Message())
	}
	types := grpctypes.Types{Types: dynamicpb.NewTypes(files), Find: c.find}
	body, err := types.Marshal(in)
	return call{method, types}, body, err
}

// incoming returns a call as the request it is on the wire: POST path, with the
// metadata as headers and the message, as JSON, for the body.
func incoming(ctx context.Context, path string, body []byte) *mock.Incoming {
	const host = ":authority"
	md, _ := metadata.FromIncomingContext(ctx) // a copy
	r := &http.Request{
		Method: http.MethodPost,
		URL:    &url.URL{Path: path},
		Host:   strings.Join(md[host], ""),
		Header: http.Header{},
		Body:   io.NopCloser(bytes.NewReader(body)),
	}
	if p, ok := peer.FromContext(ctx); ok {
		r.RemoteAddr = p.Addr.String()
	}
	delete(md, host)
	for name, values := range md {
		for _, v := range values {
			if strings.HasSuffix(name, "-bin") {
				v = base64.StdEncoding.EncodeToString([]byte(v))
			}
			r.Header.Add(name, v)
		}
	}
	return mock.Capture(r)
}

// answer returns the answer to the call in by the stub that matches req. The
// session and the hit are valid with an error too, for the caller to release.
func (c *caller) answer(ctx context.Context, in call, req *mock.Incoming) (
	session string, hit mock.Hit, out outcome, err error,
) {
	claim := c.engine.store.Claim(req)
	if st := claim.Stub; st != nil && st.Kind() == "proxy" {
		hit = mock.Hit{MockID: st.Meta.ID, MockType: st.Kind()}
		return claim.SessionID, hit, outcome{}, errors.New("a proxy mock: calls are not passed on")
	}
	reply, hit, failed := c.engine.reply(ctx, req, claim)
	if failed != nil {
		return claim.SessionID, hit, refuseCall(failed), nil
	}
	out, err = in.outcome(reply)
	return claim.SessionID, hit, out, err
}

// refuseCall returns f as the answer to a call. gRPC has no codes left for the
// engine, so the client gets one of a real server, and the history f.
func refuseCall(f *failure) outcome {
	body, err := codec.Marshal(f)
	if err != nil {
		slog.Error("Failed to encode engine answer", "error", err)
	}
	reason := codes.Internal
	if f.status == StatusNoMatch {
		reason = codes.Unimplemented
	}
	return outcome{
		status: status.New(reason, "stend: "+f.Request.Path+": "+f.Message),
		shown:  mock.Outgoing{Status: f.status, Body: mock.ParseBody(body)},
	}
}

// outcome returns the answer that reply describes. Its body is the message, or
// the list of the details when its headers hold the status of an error.
func (c call) outcome(reply mock.Reply) (outcome, error) {
	if s := reply.Status; s != 0 && s != http.StatusOK {
		return outcome{}, fmt.Errorf("the mock has the HTTP status %d: a call ends with the header grpc-status", s)
	}
	header := http.Header{}
	for name, list := range reply.Headers {
		for _, item := range list {
			header.Add(name, item)
		}
	}
	md, err := responseMetadata(header)
	if err != nil {
		return outcome{}, err
	}
	reason, err := statusCode(cmp.Or(header.Get(statusHeader), "OK"))
	if err != nil {
		return outcome{}, err
	}
	out := outcome{
		metadata: md,
		delay:    reply.Delay.Pick(),
		shown:    mock.Outgoing{Status: http.StatusOK, Headers: header, Body: mock.ParseBody([]byte(reply.Body))},
	}
	if reason == int32(codes.OK) {
		out.message = dynamicpb.NewMessage(c.method.Output())
		err := c.types.Unmarshal([]byte(reply.Body), out.message)
		if err != nil {
			return outcome{}, fmt.Errorf("the body of the mock is not a %s: %w",
				c.method.Output().FullName(), err)
		}
		return out, nil
	}
	st := &statuspb.Status{}
	if strings.TrimSpace(reply.Body) != "" {
		err := c.types.Unmarshal([]byte(`{"details":`+reply.Body+`}`), st)
		if err != nil {
			return outcome{}, fmt.Errorf("the body of the mock is not a list of the details of an error: %w", err)
		}
	}
	st.Code = reason
	// the editor of the UI splits a value at its commas
	st.Message = strings.Join(header.Values(messageHeader), ", ")
	out.status = status.FromProto(st)
	return out, nil
}

// responseMetadata returns the headers of a reply that are not of gRPC itself.
func responseMetadata(header http.Header) (metadata.MD, error) {
	md := metadata.MD{}
	for name, values := range header {
		switch {
		case name == "Content-Type", name == statusHeader, name == messageHeader:
			continue
		case strings.HasPrefix(name, "Grpc-"):
			return nil, fmt.Errorf("header %s: want grpc-status or grpc-message", name)
		}
		for _, v := range values {
			if strings.HasSuffix(name, "-Bin") {
				b, err := base64.StdEncoding.DecodeString(v)
				if err != nil {
					return nil, fmt.Errorf("header %s: want base64", name)
				}
				v = string(b)
			}
			md.Append(name, v)
		}
	}
	return md, nil
}

// statusCode returns the code of name, which may also be its number.
func statusCode(name string) (int32, error) {
	for n, s := range codepb.Code_name {
		if name == s || name == strconv.Itoa(int(n)) {
			return n, nil
		}
	}
	return 0, fmt.Errorf("grpc-status %s: want a name such as NOT_FOUND, or its number", name)
}
