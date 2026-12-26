package grpcbridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/assanoff/skit/rest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/dynamicpb"
)

const (
	// prepareTimeout bounds all that is not the call: connecting and reading
	// the descriptors before it, reading more of them after it.
	prepareTimeout = 5 * time.Second
	// defaultTimeout and maxTimeout are the deadline of the call without
	// x-grpc-timeout, and its longest.
	defaultTimeout = 10 * time.Second
	maxTimeout     = time.Minute
	// maxRequest bounds the body of a request.
	maxRequest = 4 << 20
)

// The headers of a request, in the canonical form of net/http.
const (
	headerPrefix  = "X-Grpc-"
	timeoutHeader = headerPrefix + "Timeout"
	metaPrefix    = headerPrefix + "Meta-"
)

// callHandler makes the call of the path. An answer with status 200 says that
// the call was made, whatever its gRPC code; any other status is an error of
// the bridge.
func (p *Plugin) callHandler(w http.ResponseWriter, r *http.Request) {
	a, status, err := p.call(w, r)
	if err != nil {
		// By build, protobuf puts a space or a no-break space into its
		// errors: the text must not differ between builds of stend.
		text := strings.ReplaceAll(err.Error(), "\u00a0", " ")
		_ = rest.Respond(r.Context(), w,
			rest.JSONStatus(map[string]string{"error": text}, status))
		return
	}
	_ = rest.Respond(r.Context(), w, rest.JSON(a))
}

// call makes the call r asks for. When there is no answer, it returns the
// reason and the HTTP status for it.
func (p *Plugin) call(w http.ResponseWriter, r *http.Request) (*answer, int,
	error) {
	ctx := r.Context()
	timeout, md, err := readHeaders(r.Header)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
	if err != nil {
		return nil, http.StatusBadRequest,
			fmt.Errorf("read the request: %w", err)
	}

	before, cancel := context.WithTimeout(ctx, prepareTimeout)
	defer cancel()
	conn, err := connect(before, p.target)
	if err != nil {
		return nil, http.StatusBadGateway,
			fmt.Errorf("connect to %s: %w", p.target, err)
	}
	defer func() { _ = conn.Close() }()

	find := p.finder(before, conn)
	method, files, err := findMethod(find, r.PathValue("service"),
		r.PathValue("method"))
	switch {
	case errors.Is(err, errNotFound):
		return nil, http.StatusNotFound, err
	case err != nil && p.descriptors != "":
		return nil, http.StatusInternalServerError, err
	case err != nil:
		return nil, http.StatusBadGateway, err
	case method.IsStreamingClient() || method.IsStreamingServer():
		return nil, http.StatusBadRequest, fmt.Errorf("%s/%s is a streaming "+
			"method: the bridge makes unary calls", method.Parent().FullName(),
			method.Name())
	}
	known := dynamicpb.NewTypes(files)
	in := dynamicpb.NewMessage(method.Input())
	if len(bytes.TrimSpace(body)) > 0 {
		err := protojson.UnmarshalOptions{
			Resolver: types{known, find}}.Unmarshal(body, in)
		if err != nil {
			return nil, http.StatusBadRequest, fmt.Errorf(
				"the body is not a %s: %w", method.Input().FullName(), err)
		}
	}

	during, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out := invoke(metadata.NewOutgoingContext(during, md), conn, method, in)

	// the time of before may be over
	after, cancel := context.WithTimeout(ctx, prepareTimeout)
	defer cancel()
	a, err := out.answer(types{known, p.finder(after, conn)})
	if err != nil {
		return nil, http.StatusInternalServerError,
			fmt.Errorf("write the answer as JSON: %w", err)
	}
	return a, http.StatusOK, nil
}

// finder returns the source of the descriptors: the descriptor set when there
// is one, else the reflection of the server at the other end of conn, asked
// until ctx ends.
func (p *Plugin) finder(ctx context.Context, conn *grpc.ClientConn) finder {
	if p.descriptors != "" {
		return fromSet(p.descriptors)
	}
	return fromReflection(ctx, conn)
}

// readHeaders returns the deadline and the metadata of the call, which the
// x-grpc-* headers of the request set.
func readHeaders(h http.Header) (time.Duration, metadata.MD, error) {
	timeout, md := defaultTimeout, metadata.MD{}
	for _, key := range slices.Sorted(maps.Keys(h)) {
		header := strings.ToLower(key)
		name, isMeta := strings.CutPrefix(key, metaPrefix)
		name = strings.ToLower(name)
		switch {
		case isMeta && reserved(name):
			return 0, nil, fmt.Errorf("%s: gRPC sets this metadata itself",
				header)
		case isMeta && name != "":
			for _, v := range h[key] {
				if strings.HasSuffix(name, "-bin") {
					b, err := base64.StdEncoding.DecodeString(v)
					if err != nil {
						return 0, nil, fmt.Errorf("%s: want base64", header)
					}
					v = string(b)
				}
				md.Append(name, v)
			}
		case key == timeoutHeader:
			d, err := time.ParseDuration(h.Get(key))
			if err != nil || d <= 0 || d > maxTimeout {
				return 0, nil, fmt.Errorf("%s: want a duration up to 1m, "+
					"such as 500ms", header)
			}
			timeout = d
		case strings.HasPrefix(key, headerPrefix):
			return 0, nil, fmt.Errorf("unknown header %s: want "+
				"x-grpc-timeout or x-grpc-meta-<name>", header)
		}
	}
	return timeout, md, nil
}

// reserved reports whether name is metadata that gRPC sets itself: grpc-go
// drops it without a word.
func reserved(name string) bool {
	return strings.HasPrefix(name, "grpc-") || name == "te" ||
		name == "content-type" || name == "user-agent"
}
