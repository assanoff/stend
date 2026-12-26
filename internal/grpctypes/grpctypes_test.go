package grpctypes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/structpb"
)

// writeSet writes the descriptor set of an owner into dir, <owner>.binpb. Its
// service <owner>.Service has the method Get, which takes a common.Money from
// money.proto, a file every owner has, with a field named field.
func writeSet(t *testing.T, dir, owner, field string) {
	t.Helper()
	set := &descriptorpb.FileDescriptorSet{File: []*descriptorpb.
		FileDescriptorProto{{
		Name: new("money.proto"), Package: new("common"),
		Syntax: new("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: new("Money"),
			Field: []*descriptorpb.FieldDescriptorProto{{
				Name: new(field), Number: proto.Int32(1),
				Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:  descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum(),
			}},
		}},
	}, {
		Name: new(owner + ".proto"), Package: new(owner),
		Syntax: new("proto3"), Dependency: []string{"money.proto"},
		Service: []*descriptorpb.ServiceDescriptorProto{{
			Name: new("Service"),
			Method: []*descriptorpb.MethodDescriptorProto{{
				Name:       new("Get"),
				InputType:  new(".common.Money"),
				OutputType: new(".common.Money"),
			}},
		}},
	}}}
	data, err := proto.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(dir, owner+".binpb"), data, 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

// Every set of a directory is read by itself: two owners describe the same file
// differently, and one set of both would not link.
func TestFromDir(t *testing.T) {
	dir := t.TempDir()
	writeSet(t, dir, "prices", "cents")
	writeSet(t, dir, "stock", "units")
	find := FromDir(dir)
	for service, field := range map[string]string{
		"prices.Service": "cents", "stock.Service": "units"} {
		method, _, err := FindMethod(find, service, "Get")
		if err != nil {
			t.Errorf("FindMethod(%s) error = %v", service, err)
			continue
		}
		fields := method.Input().Fields()
		if fields.ByName(protoreflect.Name(field)) == nil {
			t.Errorf("the input of %s = %v, want the field %s", service,
				fields, field)
		}
	}

	// a set written later is found without a restart
	writeSet(t, dir, "tax", "rate")
	if _, _, err := FindMethod(find, "tax.Service", "Get"); err != nil {
		t.Errorf("a new set: error = %v", err)
	}
}

// Without a set there are the types linked into stend; a name that nobody
// describes is an error with the place of the sets.
func TestFromDir_NoSet(t *testing.T) {
	for name, dir := range map[string]string{"an empty directory": t.TempDir(),
		"no directory": filepath.Join(t.TempDir(), "none")} {
		t.Run(name, func(t *testing.T) {
			find := FromDir(dir)
			_, _, err := FindMethod(find, "grpc.health.v1.Health", "Check")
			if err != nil {
				t.Errorf("health: error = %v", err)
			}
			if _, err := find("google.rpc.BadRequest"); err != nil {
				t.Errorf("BadRequest: error = %v", err)
			}
			_, _, err = FindMethod(find, "prices.Service", "Get")
			if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(),
				"service prices.Service: not found in the descriptor sets "+
					filepath.Join(dir, "*.binpb")) {
				t.Errorf("error = %v, want ErrNotFound with the directory", err)
			}
		})
	}
}

func TestFromDir_BrokenSet(t *testing.T) {
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken.binpb")
	if err := os.WriteFile(broken, []byte("no set"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSet(t, dir, "prices", "cents")
	_, _, err := FindMethod(FromDir(dir), "prices.Service", "Get")
	if err == nil || errors.Is(err, ErrNotFound) ||
		!strings.Contains(err.Error(), broken) {
		t.Errorf("error = %v, want one that names %s", err, broken)
	}
}

func TestTypes_JSON(t *testing.T) {
	types := Types{Types: dynamicpb.NewTypes(protoregistry.GlobalFiles),
		Find: FromDir(t.TempDir())}
	m := &structpb.Struct{}
	in := `{ "b": [1, {"c": "a b"}],  "a": null }`
	if err := types.Unmarshal([]byte(in), m); err != nil {
		t.Fatal(err)
	}
	got, err := types.Marshal(m)
	if want := `{"a":null,"b":[1,{"c":"a b"}]}`; err != nil ||
		string(got) != want {
		t.Errorf("Marshal() = %s, %v, want %s", got, err, want)
	}
	// a default value is written
	got, err = types.Marshal(&healthpb.HealthCheckRequest{})
	if want := `{"service":""}`; err != nil || string(got) != want {
		t.Errorf("Marshal() = %s, %v, want %s", got, err, want)
	}
	for _, empty := range []string{"", " \n"} {
		m := &structpb.Struct{}
		if err := types.Unmarshal([]byte(empty), m); err != nil ||
			len(m.Fields) != 0 {
			t.Errorf("Unmarshal(%q) = %v, %v, want the empty message", empty, m,
				err)
		}
	}
}
