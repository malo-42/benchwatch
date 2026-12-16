package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/malo-42/benchwatch/internal/store"
)

// Error codes: the code field of an error response. Clients may rely on
// them; messages are for humans and may change.
const (
	CodeBadRequest       = "bad_request"            // 400: malformed request, query parameter or cursor
	CodeUnauthorized     = "unauthorized"           // 401: no valid session, a bad webhook signature or a refused sign-in
	CodeForbidden        = "forbidden"              // 403: not allowed, or a cross-origin request
	CodeNotFound         = "not_found"              // 404: no such resource, or not visible to the user
	CodeMethodNotAllowed = "method_not_allowed"     // 405
	CodeTooLarge         = "payload_too_large"      // 413
	CodeUnsupportedMedia = "unsupported_media_type" // 415
	CodeInvalid          = "invalid_request"        // 422: well formed but invalid values, see details
	CodeRateLimited      = "rate_limited"           // 429: see the Retry-After header
	CodeInternal         = "internal"               // 500
	CodeBadGateway       = "bad_gateway"            // 502: GitHub did not answer as expected
	CodeUnavailable      = "unavailable"            // 503: database unreachable, request timeout, no GitHub App
)

// Error is an error reported to the client: an HTTP status, a stable code
// and a message. Handlers return it; writeError turns any error into the
// JSON error body.
type Error struct {
	Status  int
	Code    string
	Message string
	Details []Detail // problems of an invalid request, one per field
}

// Detail is one problem of an invalid request.
type Detail struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("%d %s: %s", e.Status, e.Code, e.Message)
}

func errorf(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

func notFound(format string, args ...any) *Error {
	return errorf(http.StatusNotFound, CodeNotFound, format, args...)
}

func badRequest(format string, args ...any) *Error {
	return errorf(http.StatusBadRequest, CodeBadRequest, format, args...)
}

func invalid(details ...Detail) *Error {
	return &Error{Status: http.StatusUnprocessableEntity, Code: CodeInvalid, Message: "the request has invalid values", Details: details}
}

// errorBody is the JSON of every error response:
//
//	{"error": {"code": "not_found", "message": "run 12 not found", "request_id": "…"}}
type errorBody struct {
	Error errorJSON `json:"error"`
}

type errorJSON struct {
	Code      string   `json:"code"`
	Message   string   `json:"message"`
	RequestID string   `json:"request_id"`
	Details   []Detail `json:"details,omitzero"`
}

// apiError turns any error into an *Error. Errors that are not meant for
// the client become a generic 500: their text may hold internal details.
func apiError(err error) (e *Error, internal bool) {
	if e, ok := errors.AsType[*Error](err); ok {
		return e, false
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound("not found"), false
	case store.Unreachable(err):
		return errorf(http.StatusServiceUnavailable, CodeUnavailable, "the database is unreachable, try again later"), true
	case errors.Is(err, context.DeadlineExceeded):
		return errorf(http.StatusServiceUnavailable, CodeUnavailable, "the request took too long, try again later"), true
	}
	return errorf(http.StatusInternalServerError, CodeInternal, "internal error"), true
}

// writeError writes err as an error response. A server-side error is
// logged with the request ID, so that a user can report it.
func writeError(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
		return // the client is gone: nobody reads the answer
	}
	e, internal := apiError(err)
	if internal {
		log.ErrorContext(r.Context(), "request failed", "err", err, "request_id", requestID(r.Context()))
	}
	if e.Status == http.StatusTooManyRequests || e.Status == http.StatusServiceUnavailable {
		w.Header().Set("Cache-Control", "no-store")
	}
	_ = writeJSON(w, e.Status, errorBody{Error: errorJSON{ // a struct of strings always encodes
		Code: e.Code, Message: e.Message, RequestID: requestID(r.Context()), Details: e.Details,
	}})
}
