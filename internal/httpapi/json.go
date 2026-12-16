package httpapi

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"reflect"
	"slices"
	"strings"
)

// maxBody is the largest request body the API reads.
const maxBody = 64 << 10

// writeJSON writes v as the JSON body of a response with this status. v is
// encoded before anything is sent, so that an encoding error can still
// become an error response.
func writeJSON(w http.ResponseWriter, status int, v any) error {
	body, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("encode the response: %w", err)
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "no-store")
	}
	w.WriteHeader(status)
	// The status is sent: an error now means that the client went away.
	_, _ = w.Write(body)
	return nil
}

// decodeJSON reads the JSON body of r into v. The body must be declared as
// JSON (one of mediaTypes, application/json by default), be at most
// maxBody bytes, hold a single value and no unknown member.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any, mediaTypes ...string) error {
	if len(mediaTypes) == 0 {
		mediaTypes = []string{"application/json"}
	}
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !slices.Contains(mediaTypes, mt) {
		return errorf(http.StatusUnsupportedMediaType, CodeUnsupportedMedia,
			"the body must be sent as %s", strings.Join(mediaTypes, " or "))
	}
	body := http.MaxBytesReader(w, r.Body, maxBody)
	err = json.UnmarshalRead(body, v, json.RejectUnknownMembers(true))
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return errorf(http.StatusRequestEntityTooLarge, CodeTooLarge, "the body is larger than %d bytes", maxBody)
	}
	if se, ok := errors.AsType[*json.SemanticError](err); ok && se.JSONPointer == "" {
		return badRequest("the body must be a JSON %s", jsonKind(se))
	}
	if se, ok := errors.AsType[*json.SemanticError](err); ok {
		field := strings.TrimPrefix(string(se.JSONPointer), "/")
		if errors.Is(se.Err, json.ErrUnknownName) {
			return invalid(Detail{Field: field, Message: "unknown field"})
		}
		return invalid(Detail{Field: field, Message: fmt.Sprintf("must be a JSON %s", jsonKind(se))})
	}
	return badRequest("the body is not valid JSON: %v", err)
}

// jsonKind names the JSON type that the Go type of a semantic error expects.
func jsonKind(se *json.SemanticError) string {
	t := se.GoType
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil {
		return "value of another type"
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "number"
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Slice, reflect.Array:
		return "array"
	case reflect.Struct, reflect.Map:
		return "object"
	}
	return "value of another type"
}
