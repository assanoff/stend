package script

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
	luar "layeh.com/gopher-luar"

	"github.com/assanoff/stend/internal/mock"
	"github.com/assanoff/stend/internal/mock/codec"
)

// luaLibs are the standard libraries a script may use; os, io, debug and
// coroutine stay unavailable.
var luaLibs = []struct {
	name string
	open lua.LGFunction
}{
	{name: lua.LoadLibName, open: lua.OpenPackage},
	{name: lua.BaseLibName, open: lua.OpenBase},
	{name: lua.MathLibName, open: lua.OpenMath},
	{name: lua.StringLibName, open: lua.OpenString},
	{name: lua.TabLibName, open: lua.OpenTable},
}

// renderLua runs a Lua script with the request in the global "request"
// (the JSON form of the captured request) and maps the returned table to a
// reply: status, headers, body (a table body is sent as JSON, or empty when
// it has none) and delay (only its min and max take effect).
func renderLua(src string, req *mock.Incoming) (*mock.Reply, error) {
	state := lua.NewState(lua.Options{SkipOpenLibs: true})
	defer state.Close()
	for _, lib := range luaLibs {
		state.Push(state.NewFunction(lib.open))
		state.Push(lua.LString(lib.name))
		if err := state.PCall(1, 0, nil); err != nil {
			return nil, failed("failed to load Lua libraries", err)
		}
	}
	for _, name := range []string{"coroutine", "debug", "io", "open", "os"} {
		state.SetGlobal(name, lua.LNil)
	}

	plain, err := plainRequest(req)
	if err != nil {
		return nil, failed("failed to convert request as map[string]any", err)
	}
	state.SetGlobal("request", luar.New(state, plain))
	if err := state.DoString(src); err != nil {
		return nil, failed("failed to execute Lua script", err)
	}
	result, ok := state.Get(-1).(*lua.LTable)
	if !ok {
		return nil, errors.New("invalid result from Lua script: a table is expected")
	}

	if body, ok := result.RawGetString("body").(*lua.LTable); ok {
		text, err := luaBodyJSON(body)
		if err != nil {
			slog.Warn("Body table of a Lua script is sent empty", "error", err)
		}
		result.RawSetString("body", lua.LString(text))
	}
	bounds := map[string]float64{}
	if err := luaDelay(result, "delay", bounds, "value"); err != nil {
		return nil, failed("invalid delay from Lua script", err)
	}
	r, err := luaReply(result)
	if err != nil {
		return nil, failed("invalid result from Lua script", err)
	}
	r.Delay = mock.Delay{
		Min: time.Duration(int64(bounds["min"])),
		Max: time.Duration(int64(bounds["max"])),
	}
	return r, nil
}

// plainRequest returns the request as decoded JSON: the shape scripts see.
func plainRequest(req *mock.Incoming) (map[string]any, error) {
	data, err := codec.Marshal(req)
	if err != nil {
		return nil, err
	}
	return codec.ParseObject(data)
}

var (
	errLuaCycle  = errors.New("cannot encode recursively nested tables to JSON")
	errLuaSparse = errors.New("cannot encode sparse array")
	errLuaKeys   = errors.New("cannot encode mixed or invalid key types")
)

// luaBodyJSON returns the JSON text of a table.
func luaBodyJSON(t *lua.LTable) (string, error) {
	v, err := luaJSONValue(t, map[*lua.LTable]bool{})
	if err != nil {
		return "", err
	}
	data, err := codec.Marshal(v)
	return string(data), err
}

// luaJSONValue converts a Lua value to plain Go values for JSON. A table is
// an array when its first key is 1 (keys must then run 1, 2, 3, ...), an
// object when its first key is a string (all keys must be strings), and an
// empty array when empty. A table may appear only once in the value.
func luaJSONValue(v lua.LValue, seen map[*lua.LTable]bool) (any, error) {
	switch v := v.(type) {
	case *lua.LNilType:
		return nil, nil
	case lua.LBool:
		return bool(v), nil
	case lua.LString:
		return string(v), nil
	case lua.LNumber:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("cannot encode %v to JSON", f)
		}
		return f, nil
	case *lua.LTable:
		if seen[v] {
			return nil, errLuaCycle
		}
		seen[v] = true
		return luaTableJSON(v, seen)
	}
	return nil, fmt.Errorf("cannot encode %s to JSON", v.Type())
}

func luaTableJSON(t *lua.LTable, seen map[*lua.LTable]bool) (any, error) {
	key, val := t.Next(lua.LNil)
	switch key.Type() {
	case lua.LTNil:
		return []any{}, nil
	case lua.LTNumber:
		list := []any{}
		for want := lua.LNumber(1); key != lua.LNil; want++ {
			if key.Type() != lua.LTNumber {
				return nil, errLuaKeys
			}
			if key != want {
				return nil, errLuaSparse
			}
			item, err := luaJSONValue(val, seen)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
			key, val = t.Next(key)
		}
		return list, nil
	case lua.LTString:
		obj := map[string]any{}
		for key != lua.LNil {
			if key.Type() != lua.LTString {
				return nil, errLuaKeys
			}
			item, err := luaJSONValue(val, seen)
			if err != nil {
				return nil, err
			}
			obj[key.String()] = item
			key, val = t.Next(key)
		}
		return obj, nil
	}
	return nil, errLuaKeys
}

// luaDelay collects the delay bounds of src[key] into out. A number or a
// duration string is stored under outKey; a table contributes its
// "value", "min" and "max" members, recursively.
func luaDelay(src *lua.LTable, key string, out map[string]float64, outKey string) error {
	switch v := src.RawGetString(key).(type) {
	case *lua.LNilType:
	case lua.LNumber:
		out[outKey] = float64(v)
	case lua.LString:
		d, err := time.ParseDuration(string(v))
		if err != nil {
			return err
		}
		out[outKey] = float64(d)
	case *lua.LTable:
		for _, k := range []string{"value", "min", "max"} {
			if err := luaDelay(v, k, out, k); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("invalid lua type for key %q: %s", key, v.Type())
	}
	return nil
}

var underscored = regexp.MustCompile(`_([a-z])`)

// fieldCase turns "a_b" into "AB": the key spelling the result table is
// matched with (uppercase first letter, "_x" becomes "X").
func fieldCase(s string) string {
	if s == "" {
		return s
	}
	rest := underscored.ReplaceAllStringFunc(s[1:], func(m string) string {
		return strings.ToUpper(m[1:])
	})
	return strings.ToUpper(string(rune(s[0]))) + rest
}

// luaGo converts a Lua value for luaReply. A table without an array part
// becomes a map keyed by fieldCase of its keys, otherwise a list of its
// array part. Other Lua values (functions, userdata) are kept as is.
func luaGo(v lua.LValue) any {
	switch v := v.(type) {
	case *lua.LNilType:
		return nil
	case lua.LBool:
		return bool(v)
	case lua.LString:
		return string(v)
	case lua.LNumber:
		return float64(v)
	case *lua.LTable:
		if n := v.MaxN(); n > 0 {
			list := make([]any, 0, n)
			for i := 1; i <= n; i++ {
				list = append(list, luaGo(v.RawGetInt(i)))
			}
			return list
		}
		obj := map[string]any{}
		v.ForEach(func(k, item lua.LValue) {
			obj[fieldCase(fmt.Sprint(luaGo(k)))] = luaGo(item)
		})
		return obj
	}
	return v
}

// luaReply maps the result table to a reply. Fields are found by name
// ignoring case; values are converted loosely (a number or a boolean
// becomes text, a numeric string a status, a single header value a list).
func luaReply(t *lua.LTable) (*mock.Reply, error) {
	if t.MaxN() > 0 {
		return nil, errors.New("arguments #1 must be a table, but got an array")
	}
	fields := luaGo(t).(map[string]any)
	r := &mock.Reply{}
	if v := pickField(fields, "Body"); v != nil {
		s, err := looseString(v)
		if err != nil {
			return nil, fmt.Errorf("'Body' %w", err)
		}
		r.Body = s
	}
	if v := pickField(fields, "Status"); v != nil {
		n, err := looseInt(v)
		if err != nil {
			return nil, fmt.Errorf("'Status' %w", err)
		}
		r.Status = n
	}
	if v := pickField(fields, "Headers"); v != nil {
		h := mock.Headers{}
		if err := looseHeaders(v, h); err != nil {
			return nil, fmt.Errorf("'Headers' %w", err)
		}
		r.Headers = h
	}
	return r, nil
}

// pickField returns fields[name], or the first value whose key equals
// name ignoring case.
func pickField(fields map[string]any, name string) any {
	if v, ok := fields[name]; ok {
		return v
	}
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		if strings.EqualFold(k, name) {
			return fields[k]
		}
	}
	return nil
}

func looseString(v any) (string, error) {
	switch v := v.(type) {
	case string:
		return v, nil
	case bool:
		if v {
			return "1", nil
		}
		return "0", nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	}
	return "", fmt.Errorf("expected type 'string', got unconvertible type '%T'", v)
}

func looseInt(v any) (int, error) {
	switch v := v.(type) {
	case float64:
		return int(int64(v)), nil
	case bool:
		if v {
			return 1, nil
		}
		return 0, nil
	case string:
		n, err := strconv.ParseInt(v, 0, 64)
		if err != nil {
			return 0, fmt.Errorf("cannot parse as int: %w", err)
		}
		return int(n), nil
	}
	return 0, fmt.Errorf("expected type 'int', got unconvertible type '%T'", v)
}

// looseHeaders adds the headers of v to h. v is a map of header values or
// a list of such maps.
func looseHeaders(v any, h mock.Headers) error {
	switch v := v.(type) {
	case map[string]any:
		for name, item := range v {
			values, err := looseList(item)
			if err != nil {
				return err
			}
			h[name] = values
		}
		return nil
	case []any:
		for _, item := range v {
			if err := looseHeaders(item, h); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("expected a map, got '%T'", v)
}

// looseList converts a header value: a list, an empty table (no values) or
// a single value.
func looseList(v any) (mock.OneOrMany[string], error) {
	switch v := v.(type) {
	case []any:
		out := make(mock.OneOrMany[string], len(v))
		for i, item := range v {
			if item == nil {
				continue
			}
			s, err := looseString(item)
			if err != nil {
				return nil, err
			}
			out[i] = s
		}
		return out, nil
	case map[string]any:
		if len(v) == 0 {
			return mock.OneOrMany[string]{}, nil
		}
	}
	s, err := looseString(v)
	if err != nil {
		return nil, err
	}
	return mock.OneOrMany[string]{s}, nil
}
