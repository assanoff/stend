package grpcbridge

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	reflectionpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	alphapb "google.golang.org/grpc/reflection/grpc_reflection_v1alpha"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/assanoff/stend/internal/golden"
	"github.com/assanoff/stend/internal/grpctypes"
)

const (
	echoSet     = "testdata/echo.binpb" // describes echoService
	echoService = "stend.echo.v1.Echo"
)

// echoServer is a gRPC server with the service of testdata/echo.proto.
type echoServer struct {
	*grpc.Server
	addr string
	// waiting gets a value when a call of Wait has reached the server.
	waiting chan struct{}
}

// startEcho starts an echo server on addr. register adds its reflection
// service, nil none.
func startEcho(t testing.TB, addr string,
	register func(*grpc.Server, *protoregistry.Files)) *echoServer {
	t.Helper()
	files, err := grpctypes.FromSet(echoSet)("")
	if err != nil {
		t.Fatal(err)
	}
	s := &echoServer{Server: grpc.NewServer(),
		waiting: make(chan struct{}, 1)}
	s.RegisterService(s.service(t, files), nil)
	if register != nil {
		register(s.Server, files)
	}
	s.addr = serveGRPC(t, s.Server, addr)
	return s
}

// serveGRPC serves s on addr until the test ends and returns its address.
func serveGRPC(t testing.TB, s *grpc.Server, addr string) string {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.Serve(l); err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	t.Cleanup(func() {
		s.Stop()
		<-done
	})
	return l.Addr().String()
}

// service returns the methods of the echo service, over dynamic messages of
// files.
func (s *echoServer) service(t testing.TB,
	files *protoregistry.Files) *grpc.ServiceDesc {
	t.Helper()
	d, err := files.FindDescriptorByName(echoService)
	if err != nil {
		t.Fatal(err)
	}
	methods := d.(protoreflect.ServiceDescriptor).Methods()
	desc := &grpc.ServiceDesc{ServiceName: echoService}
	for name, handle := range map[string]func(context.Context,
		proto.Message) error{
		"Say":     func(context.Context, proto.Message) error { return nil },
		"Fail":    fail,
		"Meta":    echoMetadata,
		"Unknown": unknown,
		"Wait":    s.wait,
	} {
		input := methods.ByName(protoreflect.Name(name)).Input()
		desc.Methods = append(desc.Methods, grpc.MethodDesc{MethodName: name,
			Handler: func(_ any, ctx context.Context, decode func(any) error,
				_ grpc.UnaryServerInterceptor) (any, error) {
				in := dynamicpb.NewMessage(input)
				if err := decode(in); err != nil {
					return nil, err
				}
				return in, handle(ctx, in)
			}})
	}
	return desc
}

// fail returns the status that in, a Failure, holds.
func fail(_ context.Context, in proto.Message) error {
	data, err := proto.Marshal(in)
	if err != nil {
		return err
	}
	st := &statuspb.Status{}
	if err := proto.Unmarshal(data, st); err != nil {
		return err
	}
	return status.ErrorProto(st)
}

// unknown puts an Any of a type that no file describes into in, a Message, or
// returns a status with it when in has an order_id.
func unknown(_ context.Context, in proto.Message) error {
	odd := &anypb.Any{TypeUrl: "type.googleapis.com/no.Such",
		Value: []byte("hi")}
	m := in.ProtoReflect()
	fields := m.Descriptor().Fields()
	if m.Has(fields.ByName("order_id")) {
		return status.ErrorProto(&statuspb.Status{Code: int32(codes.Aborted),
			Details: []*anypb.Any{odd}})
	}
	data, err := proto.Marshal(odd)
	if err != nil {
		return err
	}
	return proto.Unmarshal(data, m.Mutable(fields.ByName("any")).
		Message().Interface())
}

// echoMetadata sends the metadata of the call that begins with x- back in the
// header, and x-cost in the trailer.
func echoMetadata(ctx context.Context, _ proto.Message) error {
	in, _ := metadata.FromIncomingContext(ctx)
	for name, values := range in {
		if strings.HasPrefix(name, "x-") {
			err := grpc.SetHeader(ctx, metadata.MD{name: values})
			if err != nil {
				return err
			}
		}
	}
	return grpc.SetTrailer(ctx, metadata.Pairs("x-cost", "3",
		"x-sum-bin", "\x00\xff"))
}

func (s *echoServer) wait(ctx context.Context, _ proto.Message) error {
	s.waiting <- struct{}{}
	<-ctx.Done()
	return status.FromContextError(ctx.Err()).Err()
}

func reflectionV1(s *grpc.Server, files *protoregistry.Files) {
	reflectionpb.RegisterServerReflectionServer(s, reflection.NewServerV1(
		reflection.ServerOptions{Services: s, DescriptorResolver: files}))
}

func reflectionV1Alpha(s *grpc.Server, files *protoregistry.Files) {
	alphapb.RegisterServerReflectionServer(s, reflection.NewServer(
		reflection.ServerOptions{Services: s, DescriptorResolver: files}))
}

// sparse is a reflection service that answers with one file at a time, without
// its imports, and does not have the files without.
type sparse struct {
	reflectionpb.UnimplementedServerReflectionServer
	files   *protoregistry.Files
	without []string
	asked   []string // the names of the files asked for
}

func (s *sparse) register(srv *grpc.Server, files *protoregistry.Files) {
	s.files = files
	reflectionpb.RegisterServerReflectionServer(srv, s)
}

// find returns the file that req asks for.
func (s *sparse) find(req *reflectionpb.ServerReflectionRequest) (
	protoreflect.FileDescriptor, error) {
	if name := req.GetFileByFilename(); name != "" {
		s.asked = append(s.asked, name)
		return s.files.FindFileByPath(name)
	}
	d, err := s.files.FindDescriptorByName(
		protoreflect.FullName(req.GetFileContainingSymbol()))
	if err != nil {
		return nil, err
	}
	return d.ParentFile(), nil
}

func (s *sparse) ServerReflectionInfo(
	stream reflectionpb.ServerReflection_ServerReflectionInfoServer) error {
	for {
		req, err := stream.Recv()
		if err == io.EOF || status.Code(err) == codes.Canceled {
			return nil
		}
		if err != nil {
			return err
		}
		fd, err := s.find(req)
		resp := &reflectionpb.ServerReflectionResponse{}
		if err != nil || slices.Contains(s.without, fd.Path()) {
			resp.MessageResponse = &reflectionpb.
				ServerReflectionResponse_ErrorResponse{
				ErrorResponse: &reflectionpb.ErrorResponse{
					ErrorCode: int32(codes.NotFound)}}
		} else {
			data, err := proto.Marshal(protodesc.ToFileDescriptorProto(fd))
			if err != nil {
				return err
			}
			resp.MessageResponse = &reflectionpb.
				ServerReflectionResponse_FileDescriptorResponse{
				FileDescriptorResponse: &reflectionpb.FileDescriptorResponse{
					FileDescriptorProto: [][]byte{data}}}
		}
		if err := stream.Send(resp); err != nil {
			return err
		}
	}
}

// request is a call of the bridge; headers are names and values in turn.
func request(t testing.TB, p *Plugin, method, body string,
	headers ...string) *http.Response {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/api/grpc/"+method, strings.NewReader(body))
	for h := range slices.Chunk(headers, 2) {
		r.Header.Add(h[0], h[1])
	}
	w := httptest.NewRecorder()
	golden.Routes(p.Install).ServeHTTP(w, r)
	return w.Result()
}

// call makes a call of the bridge and returns the status and the body of its
// answer.
func call(t testing.TB, p *Plugin, method, body string,
	headers ...string) (int, string) {
	t.Helper()
	resp := request(t, p, method, body, headers...)
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, strings.TrimSpace(string(data))
}
