package logger

import (
	"errors"
	"strings"
	"testing"
)

func TestSanitizeURL(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "URL with query params strips them",
			input:    "https://sonarr.example.com/api/v3/series?apikey=secret123",
			expected: "https://sonarr.example.com/api/v3/series",
		},
		{
			name:     "URL with multiple query params",
			input:    "https://example.com/api?key=abc&token=xyz&foo=bar",
			expected: "https://example.com/api",
		},
		{
			name:     "URL without query params returns unchanged",
			input:    "https://example.com/api/v3/series",
			expected: "https://example.com/api/v3/series",
		},
		{
			name:     "URL with fragment strips it",
			input:    "https://example.com/page#section",
			expected: "https://example.com/page",
		},
		{
			name:     "URL with query and fragment strips both",
			input:    "https://example.com/api?key=secret#frag",
			expected: "https://example.com/api",
		},
		{
			name:     "Empty string returns empty",
			input:    "",
			expected: "",
		},
		{
			name:     "Plain path without scheme",
			input:    "/api/v3/series",
			expected: "/api/v3/series",
		},
		{
			name:     "Malformed URL returns invalid-url sentinel",
			input:    "://not-a-url",
			expected: "[invalid-url]",
		},
		{
			name:     "URL with port number preserved",
			input:    "http://localhost:8989/api/v3/system?apikey=abc",
			expected: "http://localhost:8989/api/v3/system",
		},
		{
			name:     "URL with trailing slash",
			input:    "https://example.com/api/?token=secret",
			expected: "https://example.com/api/",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := SanitizeURL(tc.input)
			if result != tc.expected {
				t.Errorf("SanitizeURL(%q) = %q, want %q", tc.input, result, tc.expected)
			}
		})
	}
}

func TestSanitizeURL_MasksPassword(t *testing.T) {
	got := SanitizeURL("http://admin:secret123@plex.example.com/identity?X-Plex-Token=abc")
	if strings.Contains(got, "secret123") || !strings.Contains(got, "plex.example.com/identity") {
		t.Errorf("SanitizeURL() = %q, want the password masked and the path kept", got)
	}
}

func TestSanitizeURLError_LeavesOtherErrors(t *testing.T) {
	err := errors.New("unauthorized")
	if got := SanitizeURLError(err); !errors.Is(got, err) {
		t.Errorf("SanitizeURLError() = %v, want it unchanged", got)
	}
}
