package httpapi

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// syncBuffer is a log destination safe for concurrent writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func testLogger() (*slog.Logger, *syncBuffer) {
	var buf syncBuffer
	return slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), &buf
}

func testConfig() Config {
	return Config{SessionTTL: 24 * 3600e9, RateLimit: 1000, RateBurst: 1000}
}

// do sends a request to h and returns the response.
func do(t *testing.T, h http.Handler, method, target string, body io.Reader, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, target, body)
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// errorOf decodes an error response and checks its shape.
func errorOf(t *testing.T, w *httptest.ResponseRecorder, status int, code string) errorJSON {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type %q", ct)
	}
	checkSchema(t, w.Body.Bytes(), "Error")
	var body errorBody
	if err := json.Unmarshal(w.Body.Bytes(), &body, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("not an error body: %v: %s", err, w.Body)
	}
	if body.Error.Code != code || body.Error.Message == "" {
		t.Errorf("error %+v, want code %s", body.Error, code)
	}
	if body.Error.RequestID == "" || body.Error.RequestID != w.Header().Get("X-Request-ID") {
		t.Errorf("request_id %q, X-Request-ID %q", body.Error.RequestID, w.Header().Get("X-Request-ID"))
	}
	return body.Error
}

// checkSchema checks that data matches the schema of openapi.json named
// name: types, required properties, enums, unknown properties when they
// are forbidden. It is enough to catch a drift between the code and the
// description.
func checkSchema(t *testing.T, data []byte, name string) {
	t.Helper()
	var doc, v any
	if err := json.Unmarshal(openapi, &doc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("invalid JSON: %v: %s", err, data)
	}
	var problems []string
	validate(doc, map[string]any{"$ref": "#/components/schemas/" + name}, v, "", &problems)
	if len(problems) > 0 {
		t.Errorf("%s does not match the schema %s:\n%s", data, name, strings.Join(problems, "\n"))
	}
}

func validate(doc any, schema map[string]any, v any, path string, problems *[]string) {
	validatePart(doc, schema, v, path, problems, true)
}

// resolve follows a $ref.
func resolve(doc any, schema map[string]any) map[string]any {
	ref, ok := schema["$ref"].(string)
	if !ok {
		return schema
	}
	node := doc
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		node = node.(map[string]any)[part]
	}
	return resolve(doc, node.(map[string]any))
}

// properties returns the properties of a schema, those of its allOf parts
// included.
func properties(doc any, schema map[string]any) map[string]any {
	schema = resolve(doc, schema)
	props := make(map[string]any)
	if p, ok := schema["properties"].(map[string]any); ok {
		maps.Copy(props, p)
	}
	if all, ok := schema["allOf"].([]any); ok {
		for _, part := range all {
			maps.Copy(props, properties(doc, part.(map[string]any)))
		}
	}
	return props
}

// validatePart checks v against schema. whole is false for an allOf part,
// which only knows some of the properties.
func validatePart(doc any, schema map[string]any, v any, path string, problems *[]string, whole bool) {
	schema = resolve(doc, schema)
	bad := func(format string, args ...any) {
		*problems = append(*problems, path+": "+fmt.Sprintf(format, args...))
	}
	if all, ok := schema["allOf"].([]any); ok {
		for _, part := range all {
			validatePart(doc, part.(map[string]any), v, path, problems, false)
		}
	}
	if t, ok := schema["type"]; ok {
		var types []string
		switch t := t.(type) {
		case string:
			types = []string{t}
		case []any:
			for _, x := range t {
				types = append(types, x.(string))
			}
		}
		got := jsonType(v)
		if !slices.Contains(types, got) && (got != "integer" || !slices.Contains(types, "number")) {
			bad("type %s, want %v", got, types)
			return
		}
	}
	if enum, ok := schema["enum"].([]any); ok && !slices.Contains(enum, v) {
		bad("%v is not one of %v", v, enum)
	}
	switch v := v.(type) {
	case map[string]any:
		props, _ := schema["properties"].(map[string]any)
		if req, ok := schema["required"].([]any); ok {
			for _, k := range req {
				if _, ok := v[k.(string)]; !ok {
					bad("missing %s", k)
				}
			}
		}
		all := properties(doc, schema)
		for k, x := range v {
			if p, ok := props[k]; ok {
				validatePart(doc, p.(map[string]any), x, path+"/"+k, problems, true)
				continue
			}
			if ap, ok := schema["additionalProperties"]; ok {
				if apm, ok := ap.(map[string]any); ok {
					validatePart(doc, apm, x, path+"/"+k, problems, true)
				} else if ap == false {
					bad("unknown property %s", k)
				}
				continue
			}
			if _, ok := all[k]; whole && !ok {
				bad("undocumented property %s", k)
			}
		}
	case []any:
		if items, ok := schema["items"].(map[string]any); ok {
			for i, x := range v {
				validatePart(doc, items, x, fmt.Sprintf("%s/%d", path, i), problems, true)
			}
		}
	}
}

func jsonType(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		if v == float64(int64(v)) {
			return "integer"
		}
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "unknown"
}
