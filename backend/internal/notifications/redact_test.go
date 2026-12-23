package notifications

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestWithoutURL(t *testing.T) {
	cause := errors.New("connection refused")
	got := withoutURL(&url.Error{Op: "Post", URL: "https://discord.com/api/webhooks/1/s3cret", Err: cause})

	if strings.Contains(got.Error(), "s3cret") {
		t.Errorf("error exposes the webhook secret: %v", got)
	}
	if !errors.Is(got, cause) {
		t.Errorf("withoutURL() = %v, want the underlying cause", got)
	}
}
