package logger

import (
	"errors"
	"net/url"
)

// SanitizeURL strips query parameters and fragments from a URL string to
// prevent accidental logging of API keys, tokens, or other sensitive data
// embedded in query strings. Returns only scheme://host/path, with any
// password in the user info masked.
func SanitizeURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "[invalid-url]"
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.Redacted()
}

// SanitizeURLError applies SanitizeURL to the URL inside an error from net/http
// or net/url. Those errors repeat the full request URL, so logging or returning
// one would expose keys passed as query parameters. Other errors are returned
// unchanged.
func SanitizeURLError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	return &url.Error{Op: urlErr.Op, URL: SanitizeURL(urlErr.URL), Err: urlErr.Err}
}
