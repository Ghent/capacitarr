// Package labtest starts a testlab.Lab for a Go test.
package labtest

import (
	"net/http/httptest"
	"testing"

	"capacitarr/internal/testlab"
)

// Start serves the lab until the test ends and returns its URL. A service is at
// the URL plus its Entry.Path. The test fails if anything sent a request that the
// lab does not implement.
func Start(t *testing.T, lab *testlab.Lab) string {
	t.Helper()
	server := httptest.NewServer(lab)
	t.Cleanup(func() {
		server.Close()
		for _, r := range lab.Requests(testlab.Unsupported) {
			t.Errorf("testlab does not implement %s %s (service %q)", r.Method, r.URI, r.Service)
		}
	})
	return server.URL
}
