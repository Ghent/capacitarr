package integrations

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A failed connection must not put the key from the request URL into the log or
// into the returned error, which is stored and shown in the UI.
func TestConnectionErrors_DoNotExposeKeys(t *testing.T) {
	const secret = "s3cret-key"

	closed := httptest.NewServer(http.NotFoundHandler())
	unreachable := closed.URL
	closed.Close()

	for _, base := range []struct{ name, url string }{
		{"unreachable", unreachable},
		{"invalid URL", "http://bad host"},
	} {
		plex := NewPlexClient(base.url, secret)
		tautulli := NewTautulliClient(base.url, secret)

		for name, call := range map[string]func() error{
			"plex read":      plex.TestConnection,
			"plex write":     func() error { return plex.AddLabel("1", "label") },
			"plex upload":    func() error { return plex.UploadPosterImage("1", []byte("x"), "image/jpeg") },
			"tautulli":       tautulli.TestConnection,
			"custom headers": func() error { return DoAPIRequestWithHeaders("POST", base.url+"/?key="+secret, nil, nil) },
		} {
			t.Run(base.name+"/"+name, func(t *testing.T) {
				var logs bytes.Buffer
				previous := slog.Default()
				slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
				defer slog.SetDefault(previous)

				err := call()
				if err == nil {
					t.Fatal("expected a connection error")
				}
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error exposes the key: %v", err)
				}
				if strings.Contains(logs.String(), secret) {
					t.Errorf("log exposes the key: %s", logs.String())
				}
			})
		}
	}
}
