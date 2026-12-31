package integrations

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// statusError is an unexpected HTTP status as the answer to a GET request.
type statusError int

func (e statusError) Error() string {
	if e == http.StatusUnauthorized {
		return "unauthorized: invalid API key or token"
	}
	return fmt.Sprintf("unexpected status: %d", int(e))
}

// isRefused reports whether a service answered that it does not have what was asked for,
// or not for this user. Asking again will not help, unlike with other errors.
func isRefused(err error) bool {
	var status statusError
	return errors.As(err, &status) &&
		(status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound)
}

// PartialMediaError means that an app left items out of its media, because it could not
// load the data that decides whether they may be deleted. A run must skip them instead of
// judging them by wrong data. All other items are returned together with this error.
type PartialMediaError struct {
	LeftOut []string // Titles
	Err     error    // Why the first one was left out
}

func (e *PartialMediaError) Error() string {
	return fmt.Sprintf("left out %d items (%s): %v", len(e.LeftOut), strings.Join(e.LeftOut, ", "), e.Err)
}

func (e *PartialMediaError) Unwrap() error { return e.Err }

// NotFoundError represents a 404 HTTP response from a media server.
type NotFoundError struct {
	URL string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("not found (404): %s", e.URL)
}

// IsNotFoundError checks if an error represents an HTTP 404 from a media server.
// Handles both the typed NotFoundError and the string patterns from the HTTP
// client functions:
//   - DoAPIRequest (GET):          "unexpected status: 404"
//   - DoAPIRequestWithBody (PUT):  "unexpected status 404: <body>"
//   - DoMultipartUpload (POST):    "unexpected status 404: <body>"
func IsNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	var nfe *NotFoundError
	if errors.As(err, &nfe) {
		return true
	}
	// Match both format variants: "unexpected status: 404" and "unexpected status 404:"
	msg := err.Error()
	return strings.Contains(msg, "unexpected status: 404") ||
		strings.Contains(msg, "unexpected status 404:")
}
