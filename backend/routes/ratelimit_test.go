package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	"capacitarr/internal/config"
)

func TestIPRateLimit_BehindProxy(t *testing.T) {
	const proxy, direct = "10.0.0.1:1234", "10.0.0.2:1234"
	tests := []struct {
		name        string
		trusted     string
		remote      string
		first       string // X-Forwarded-For of the request that uses up the limit
		second      string
		wantSecond  int
		description string
	}{
		{"separate clients", "10.0.0.1", proxy, "192.0.2.1", "192.0.2.2", http.StatusOK, "clients behind a trusted proxy must not share a limit"},
		{"same client", "10.0.0.1", proxy, "192.0.2.1", "192.0.2.1", http.StatusTooManyRequests, "one client must still be limited"},
		{"spoofed prefix", "10.0.0.1", proxy, "1.1.1.1, 192.0.2.1", "2.2.2.2, 192.0.2.1", http.StatusTooManyRequests, "client-supplied entries must be ignored"},
		{"untrusted source", "10.0.0.1", direct, "192.0.2.1", "192.0.2.2", http.StatusTooManyRequests, "direct clients must not spoof the header"},
		{"no proxies configured", "", proxy, "192.0.2.1", "192.0.2.2", http.StatusTooManyRequests, "header must be ignored by default"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, nets := config.ParseTrustedProxies(tt.trusted)
			e := echo.New()
			e.IPExtractor = ClientIPExtractor(&config.Config{TrustedProxyNets: nets})
			rl := newIPRateLimiter(1, time.Minute)
			defer rl.Stop()
			e.POST("/login", func(c echo.Context) error { return c.NoContent(http.StatusOK) }, IPRateLimit(rl))

			send := func(xff string) int {
				req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/login", nil)
				req.RemoteAddr = tt.remote
				req.Header.Set(echo.HeaderXForwardedFor, xff)
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)
				return rec.Code
			}
			if got := send(tt.first); got != http.StatusOK {
				t.Fatalf("first request = %d, want 200", got)
			}
			if got := send(tt.second); got != tt.wantSecond {
				t.Errorf("second request = %d, want %d: %s", got, tt.wantSecond, tt.description)
			}
		})
	}
}

func TestRateLimiterAllowsUnderLimit(t *testing.T) {
	rl := &ipRateLimiter{
		attempts: make(map[string][]time.Time),
		window:   1 * time.Minute,
		limit:    5,
	}

	for i := range 5 {
		if !rl.allow("192.168.1.1") {
			t.Errorf("Request %d should have been allowed (under limit)", i+1)
		}
	}
}

func TestRateLimiterBlocksOverLimit(t *testing.T) {
	rl := &ipRateLimiter{
		attempts: make(map[string][]time.Time),
		window:   1 * time.Minute,
		limit:    3,
	}

	// First 3 should succeed
	for i := range 3 {
		if !rl.allow("10.0.0.1") {
			t.Fatalf("Request %d should have been allowed", i+1)
		}
	}

	// 4th should be blocked
	if rl.allow("10.0.0.1") {
		t.Error("Request 4 should have been blocked (over limit)")
	}
}

func TestRateLimiterPerIPIsolation(t *testing.T) {
	rl := &ipRateLimiter{
		attempts: make(map[string][]time.Time),
		window:   1 * time.Minute,
		limit:    2,
	}

	// Exhaust limit for IP-A
	for range 2 {
		rl.allow("ip-a")
	}
	if rl.allow("ip-a") {
		t.Error("ip-a should be rate limited")
	}

	// IP-B should still be allowed
	if !rl.allow("ip-b") {
		t.Error("ip-b should NOT be rate limited (separate IP)")
	}
}

func TestRateLimiterWindowExpiry(t *testing.T) {
	rl := &ipRateLimiter{
		attempts: make(map[string][]time.Time),
		window:   50 * time.Millisecond,
		limit:    2,
	}

	// Exhaust limit
	rl.allow("10.0.0.1")
	rl.allow("10.0.0.1")

	if rl.allow("10.0.0.1") {
		t.Error("Should be blocked immediately after exhausting limit")
	}

	// Wait for window to expire
	time.Sleep(100 * time.Millisecond)

	// Should be allowed again after window expires
	if !rl.allow("10.0.0.1") {
		t.Error("Should be allowed after window expiry")
	}
}

func TestRateLimiterPrunesExpiredTimestamps(t *testing.T) {
	rl := &ipRateLimiter{
		attempts: make(map[string][]time.Time),
		window:   50 * time.Millisecond,
		limit:    3,
	}

	// Add some attempts
	rl.allow("10.0.0.1")
	rl.allow("10.0.0.1")

	// Wait for them to expire
	time.Sleep(100 * time.Millisecond)

	// New calls should succeed and prune old ones
	for i := range 3 {
		if !rl.allow("10.0.0.1") {
			t.Errorf("Request %d should be allowed after old timestamps expired", i+1)
		}
	}
}

func TestRateLimiterExactlyAtLimit(t *testing.T) {
	rl := &ipRateLimiter{
		attempts: make(map[string][]time.Time),
		window:   1 * time.Minute,
		limit:    1,
	}

	// First request should succeed
	if !rl.allow("10.0.0.1") {
		t.Error("First request should be allowed")
	}

	// Second request should fail (limit is 1)
	if rl.allow("10.0.0.1") {
		t.Error("Second request should be blocked with limit=1")
	}
}
