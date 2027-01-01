package notifications

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSendWebhookRequest_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	err := sendWebhookRequest(server.URL, []byte(`{"test": true}`))
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
}

func TestSendWebhookRequest_ClientError_NoRetry(t *testing.T) {
	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		callCount.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()

	err := sendWebhookRequest(server.URL, []byte(`{"test": true}`))
	if err == nil {
		t.Fatal("expected error for 400 response")
	}

	if callCount.Load() != 1 {
		t.Errorf("expected exactly 1 call (no retries for 4xx), got %d", callCount.Load())
	}
}

func TestSendWebhookRequest_ServerError_Retries(t *testing.T) {
	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		count := callCount.Add(1)
		if count <= 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	err := sendWebhookRequest(server.URL, []byte(`{"test": true}`))
	if err != nil {
		t.Fatalf("expected success after retries, got error: %v", err)
	}

	if callCount.Load() != 3 {
		t.Errorf("expected 3 calls (2 failures + 1 success), got %d", callCount.Load())
	}
}

func TestSendWebhookRequest_RateLimit429_Retries(t *testing.T) {
	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		count := callCount.Add(1)
		if count == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	err := sendWebhookRequest(server.URL, []byte(`{"test": true}`))
	if err != nil {
		t.Fatalf("expected success after 429 retry, got error: %v", err)
	}

	if callCount.Load() != 2 {
		t.Errorf("expected 2 calls (1 rate-limit + 1 success), got %d", callCount.Load())
	}
}

func TestSendWebhookRequest_MaxRetriesExhausted(t *testing.T) {
	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		callCount.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	err := sendWebhookRequest(server.URL, []byte(`{"test": true}`))
	if err == nil {
		t.Fatal("expected error after max retries exhausted")
	}

	// maxRetries = 3, so total calls = 1 initial + 3 retries = 4
	if callCount.Load() != int32(maxRetries+1) {
		t.Errorf("expected %d calls, got %d", maxRetries+1, callCount.Load())
	}
}

// A reverse proxy often redirects http:// to https:// with a 301 or 302. Go then sends a
// GET request without the message (#225).
func TestSenders_MessageSurvivesARedirect(t *testing.T) {
	for name, sender := range map[string]Sender{"discord": NewDiscordSender(), "apprise": NewAppriseSender()} {
		for _, code := range []int{301, 302, 307, 308} {
			t.Run(fmt.Sprintf("%s %d", name, code), func(t *testing.T) {
				var received []string
				target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					received = append(received, fmt.Sprintf("%s %s %s %s", r.Method, r.URL.Path, r.Header.Get("Content-Type"), body))
				}))
				defer target.Close()
				proxy := httptest.NewServer(http.RedirectHandler(target.URL+"/notify/key", code))
				defer proxy.Close()

				config := SenderConfig{WebhookURL: proxy.URL}
				if err := sender.SendAlert(config, Alert{Type: AlertError, Title: "Cleanup Paused"}); err != nil {
					t.Errorf("SendAlert: %v", err)
				}
				digest := CycleDigest{Groups: []GroupDigest{{MountPath: "/media", Mode: ModeAuto}}}
				if err := sender.SendDigest(config, digest, TierNormal); err != nil {
					t.Errorf("SendDigest: %v", err)
				}

				if len(received) != 2 {
					t.Fatalf("the target got %d requests, want 2", len(received))
				}
				for i, text := range []string{"Cleanup Paused", "/media"} {
					if !strings.HasPrefix(received[i], "POST /notify/key application/json {") || !strings.Contains(received[i], text) {
						t.Errorf("the target got %q, want a POST request with %q", received[i], text)
					}
				}
			})
		}
	}
}
