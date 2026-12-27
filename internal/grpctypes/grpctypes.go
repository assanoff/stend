// Package grpctypes finds the types of gRPC services in descriptors and turns
// their messages into JSON and back. A descriptor comes from a descriptor set,
// a directory of them, or the reflection service of a server.
package grpctypes

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	reflectionpb "google.golang.org/grpc/reflection/grpc_reflection_v1"

	// FromDir and Types promise the types linked into stend: the standard
	// details of a status and the standard health service. Importing them is
	// what links them, in the tests of this package too.
	_ "google.golang.org/genproto/googleapis/rpc/errdetails"
	_ "google.golang.org/grpc/health/grpc_health_v1"
)

// maxReflection bounds an answer of the reflection service, which may hold a
// file with all its imports: 6 MB for 300 files, over grpc-go's default 4 MiB.
const maxReflection = 64 << 20

// ErrNotFound says that the source of the descriptors does not know a name.
var ErrNotFound = errors.New("not found")

// Finder returns the files that describe the symbol name, a service or a
// message, with all their imports. A Finder that looks for the name returns
// ErrNotFound when no file describes it; the one of FromSet does not look, so
// the files it returns may lack the name.
type Finder func(name string) (*protoregistry.Files, error)

// FromSet finds symbols in the descriptor set in the file path, as buf build
// and protoc --include_imports write it: it returns the whole set for any name.
// The file is read every time, so a set built again needs no restart.
func FromSet(path string) Finder {
	return func(string) (*protoregistry.Files, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read descriptor set %s: %w", path, err)
		}
		set := &descriptorpb.FileDescriptorSet{}
		if err := proto.Unmarshal(data, set); err != nil {
			return nil, fmt.Errorf("read descriptor set %s: %w", path, err)
		}
		files, err := protodesc.NewFiles(set)
		if err != nil {
			return nil, fmt.Errorf("link descriptor set %s (it must hold every import, as protoc --include_imports writes it): %w",
				path, err)
		}
		return files, nil
	}
}

// FromDir finds symbols in the descriptor sets of the directory dir, its
// *.binpb files, then among the types linked into stend, such as
// grpc.health.v1.Health. Every set is read by itself, one after another: the
// sets of two owners may describe a common file differently. A set that cannot
// be read is an error, whatever the others hold.
func FromDir(dir string) Finder {
	return func(name string) (*protoregistry.Files, error) {
		sets, _ := fs.Glob(os.DirFS(dir), "*.binpb") // the pattern is valid
		for _, set := range sets {
			files, err := FromSet(filepath.Join(dir, set))(name)
			if err != nil {
				return nil, err
			}
			if describes(files, name) {
				return files, nil
			}
		}
		if describes(protoregistry.GlobalFiles, name) {
			return protoregistry.GlobalFiles, nil
		}
		return nil, fmt.Errorf("%w in the descriptor sets %s: put one with it "+
			"there", ErrNotFound, filepath.Join(dir, "*.binpb"))
	}
}

// describes reports whether files describe the symbol name.
func describes(files *protoregistry.Files, name string) bool {
	_, err := files.FindDescriptorByName(protoreflect.FullName(name))
	return err == nil
}

// FromReflection finds symbols by the reflection service of the server at the
// other end of conn. The messages of its versions v1 and v1alpha are the same,
// only the name of the service differs.
func FromReflection(ctx context.Context, conn *grpc.ClientConn) Finder {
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
func reflectFiles(ctx context.Context, conn *grpc.ClientConn, version, name string) (*descriptorpb.FileDescriptorSet, error) {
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
		// A send that fails ends the stream, and the receive tells why.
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
		FileContainingSymbol: name,
	}
	err = ask(&reflectionpb.ServerReflectionRequest{MessageRequest: bySymbol})
	if err != nil {
		return nil, err
	}
	if len(set.File) == 0 {
		return nil, ErrNotFound
	}
	// A server may leave imports out: each is asked for once, and one it does
	// not have is named when the files are linked. set.File grows meanwhile.
	for i := 0; i < len(set.File); i++ {
		for _, dep := range set.File[i].GetDependency() {
			if have[dep] {
				continue
			}
			byName := &reflectionpb.ServerReflectionRequest_FileByFilename{
				FileByFilename: dep,
			}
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

// FindMethod returns the method name of service and the files that describe
// it. An error that is ErrNotFound names what is not there.
func FindMethod(find Finder, service, name string) (protoreflect.MethodDescriptor, *protoregistry.Files, error) {
	files, err := find(service)
	if errors.Is(err, ErrNotFound) {
		return nil, nil, fmt.Errorf("service %s: %w", service, err)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("descriptors of %s: %w", service, err)
	}
	// The one error of the lookup is that the files lack the name.
	d, err := files.FindDescriptorByName(protoreflect.FullName(service))
	sd, ok := d.(protoreflect.ServiceDescriptor)
	if err != nil || !ok {
		return nil, nil, fmt.Errorf("service %s: %w", service, ErrNotFound)
	}
	if md := sd.Methods().ByName(protoreflect.Name(name)); md != nil {
		return md, files, nil
	}
	var names []string
	for i := range sd.Methods().Len() {
		names = append(names, string(sd.Methods().Get(i).Name()))
	}
	return nil, nil, fmt.Errorf("method %s of %s: %w; it has %s", name,
		service, ErrNotFound, strings.Join(names, ", "))
}

// Types finds the types of google.protobuf.Any for protojson: in the files of
// the service, among those linked into stend, such as google.rpc.BadRequest,
// then by one more question to the source of the descriptors.
type Types struct {
	*dynamicpb.Types // of the files of the service

	Find Finder
}

// FindMessageByURL returns the type of an Any with the type URL url.
func (t Types) FindMessageByURL(url string) (protoreflect.MessageType, error) {
	if mt, err := t.Types.FindMessageByURL(url); err == nil {
		return mt, nil
	}
	if mt, err := protoregistry.GlobalTypes.FindMessageByURL(url); err == nil {
		return mt, nil
	}
	files, err := t.Find(url[strings.LastIndexByte(url, '/')+1:])
	if err != nil {
		return nil, err
	}
	return dynamicpb.NewTypes(files).FindMessageByURL(url)
}

// Marshal returns m as JSON, the way tests read it: default values are written,
// so that a test can assert on 0 and on [], and there are no spaces between the
// values, where protojson puts some by build.
func (t Types) Marshal(m proto.Message) ([]byte, error) {
	data, err := protojson.MarshalOptions{EmitDefaultValues: true,
		Resolver: t}.Marshal(m)
	if err != nil {
		return nil, err
	}
	text := jsontext.Value(data)
	err = text.Compact()
	return text, err
}

// Unmarshal reads m from JSON; no text is the empty message.
func (t Types) Unmarshal(data []byte, m proto.Message) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return protojson.UnmarshalOptions{Resolver: t}.Unmarshal(data, m)
}
