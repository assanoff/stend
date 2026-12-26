package grpcbridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	reflectionpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// maxReflection bounds an answer of the reflection service, which may hold a
// file with all its imports: 6 MB for 300 files, over grpc-go's default 4 MiB.
const maxReflection = 64 << 20

// errNotFound says that the source of the descriptors does not know a name.
var errNotFound = errors.New("not found")

// finder returns the files that describe the symbol name, a service or a
// message, with all their imports; errNotFound when there are none.
type finder func(name string) (*protoregistry.Files, error)

// fromSet finds symbols in the descriptor set in the file path, as buf build
// and protoc --include_imports write it. The file is read every time, so a set
// built again needs no restart.
func fromSet(path string) finder {
	return func(string) (*protoregistry.Files, error) {
		set := &descriptorpb.FileDescriptorSet{}
		data, err := os.ReadFile(path)
		if err == nil {
			err = proto.Unmarshal(data, set)
		}
		if err != nil {
			return nil, fmt.Errorf("read descriptor set %s: %w", path, err)
		}
		files, err := protodesc.NewFiles(set)
		if err != nil {
			return nil, fmt.Errorf("link descriptor set %s: %w (it must hold "+
				"every import, as protoc --include_imports writes it)", path,
				err)
		}
		return files, nil
	}
}

// fromReflection finds symbols by the reflection service of the server at the
// other end of conn. The messages of its versions v1 and v1alpha are the same,
// only the name of the service differs.
func fromReflection(ctx context.Context, conn *grpc.ClientConn) finder {
	return func(name string) (*protoregistry.Files, error) {
		for _, version := range []string{"v1", "v1alpha"} {
			set, err := reflectFiles(ctx, conn, version, name)
			if status.Code(err) == codes.Unimplemented {
				continue
			}
			if err != nil {
				return nil, err
			}
			files, err := protodesc.NewFiles(set)
			if err != nil {
				return nil, fmt.Errorf("link the files of reflection: %w", err)
			}
			return files, nil
		}
		return nil, errors.New("the server has no reflection: turn it on in " +
			"the stand, or set GRPC_DESCRIPTORS")
	}
}

// reflectFiles asks the reflection service of version for the files that
// describe the symbol name and for their imports.
func reflectFiles(ctx context.Context, conn *grpc.ClientConn, version,
	name string) (*descriptorpb.FileDescriptorSet, error) {
	ctx, cancel := context.WithCancel(ctx) // ends the stream
	defer cancel()
	stream, err := conn.NewStream(ctx,
		&grpc.StreamDesc{ServerStreams: true, ClientStreams: true},
		"/grpc.reflection."+version+".ServerReflection/ServerReflectionInfo",
		grpc.MaxCallRecvMsgSize(maxReflection))
	if err != nil {
		return nil, err
	}
	set := &descriptorpb.FileDescriptorSet{}
	have := map[string]bool{} // the files of set, and those the server lacks
	ask := func(req *reflectionpb.ServerReflectionRequest) error {
		// a failed send is told by the receive
		_ = stream.SendMsg(req)
		resp := &reflectionpb.ServerReflectionResponse{}
		if err := stream.RecvMsg(resp); err != nil {
			return err
		}
		found := resp.GetFileDescriptorResponse().GetFileDescriptorProto()
		for _, data := range found {
			fd := &descriptorpb.FileDescriptorProto{}
			if err := proto.Unmarshal(data, fd); err != nil {
				return fmt.Errorf("read the files of reflection: %w", err)
			}
			if !have[fd.GetName()] {
				have[fd.GetName()] = true
				set.File = append(set.File, fd)
			}
		}
		return nil
	}

	bySymbol := &reflectionpb.ServerReflectionRequest_FileContainingSymbol{
		FileContainingSymbol: name}
	err = ask(&reflectionpb.ServerReflectionRequest{MessageRequest: bySymbol})
	if err != nil {
		return nil, err
	}
	if len(set.File) == 0 {
		return nil, errNotFound
	}
	// A server may leave imports out: each is asked for once, and one it does
	// not have is named when the files are linked. set.File grows meanwhile.
	for i := 0; i < len(set.File); i++ {
		for _, dep := range set.File[i].GetDependency() {
			if have[dep] {
				continue
			}
			byName := &reflectionpb.ServerReflectionRequest_FileByFilename{
				FileByFilename: dep}
			err := ask(&reflectionpb.ServerReflectionRequest{
				MessageRequest: byName})
			if err != nil {
				return nil, err
			}
			have[dep] = true
		}
	}
	return set, nil
}

// findMethod returns the method name of service and the files that describe
// it. An error that is errNotFound names what is not there.
func findMethod(find finder, service, name string) (
	protoreflect.MethodDescriptor, *protoregistry.Files, error) {
	files, err := find(service)
	if err != nil && !errors.Is(err, errNotFound) {
		return nil, nil, fmt.Errorf("descriptors of %s: %w", service, err)
	}
	// a nil files has no descriptors
	d, _ := files.FindDescriptorByName(protoreflect.FullName(service))
	sd, ok := d.(protoreflect.ServiceDescriptor)
	if !ok {
		return nil, nil, fmt.Errorf("service %s: %w", service, errNotFound)
	}
	if md := sd.Methods().ByName(protoreflect.Name(name)); md != nil {
		return md, files, nil
	}
	var names []string
	for i := range sd.Methods().Len() {
		names = append(names, string(sd.Methods().Get(i).Name()))
	}
	return nil, nil, fmt.Errorf("method %s of %s: %w; it has %s", name,
		service, errNotFound, strings.Join(names, ", "))
}

// types finds the types of google.protobuf.Any for protojson: in the files of
// the service, among those linked into stend, such as google.rpc.BadRequest,
// then by one more question to the source of the descriptors.
type types struct {
	*dynamicpb.Types // of the files of the service
	find             finder
}

// FindMessageByURL returns the type of an Any with the type URL url.
func (t types) FindMessageByURL(url string) (protoreflect.MessageType,
	error) {
	if mt, err := t.Types.FindMessageByURL(url); err == nil {
		return mt, nil
	}
	if mt, err := protoregistry.GlobalTypes.FindMessageByURL(url); err == nil {
		return mt, nil
	}
	files, err := t.find(url[strings.LastIndexByte(url, '/')+1:])
	if err != nil {
		return nil, err
	}
	return dynamicpb.NewTypes(files).FindMessageByURL(url)
}
