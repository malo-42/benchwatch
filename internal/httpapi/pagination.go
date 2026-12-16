package httpapi

import (
	"encoding/base64"
	"encoding/json/v2"
	"net/http"
	"strconv"
)

// Page is one page of a list. NextCursor, when it is not null, is passed
// as the cursor parameter to get the next page.
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// paginate cuts rows, fetched with a limit of n+1, to n items, and gives
// the cursor of the next page from the last item if there is one.
func paginate[R, T any](rows []R, n int, item func(R) T, key func(R) any) Page[T] {
	p := Page[T]{Items: make([]T, 0, min(len(rows), n))}
	for i, r := range rows {
		if i == n {
			c := encodeCursor(key(rows[n-1]))
			p.NextCursor = &c
			break
		}
		p.Items = append(p.Items, item(r))
	}
	return p
}

// A cursor is the sort key of the last item of a page, in JSON, encoded in
// base64url. It is opaque for clients: only the API reads it.
func encodeCursor(key any) string {
	b, err := json.Marshal(key)
	if err != nil {
		panic(err) // keys are plain structs
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeCursor reads the cursor parameter of r into key. It reports false
// if there is none.
func decodeCursor(r *http.Request, key any) (bool, error) {
	c := r.URL.Query().Get("cursor")
	if c == "" {
		return false, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil || json.Unmarshal(b, key, json.RejectUnknownMembers(true)) != nil {
		return false, badRequest("invalid cursor: pass the next_cursor of the previous page as is")
	}
	return true, nil
}

// pageSize reads the limit parameter of r: def if it is absent, an error if
// it is not between 1 and maxLimit.
func pageSize(r *http.Request, def, maxLimit int) (int, error) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > maxLimit {
		return 0, badRequest("limit must be between 1 and %d, not %q", maxLimit, v)
	}
	return n, nil
}
