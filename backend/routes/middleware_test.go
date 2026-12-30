package routes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"

	"capacitarr/internal/config"
	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
	"capacitarr/internal/events"
	"capacitarr/internal/services"
	"capacitarr/internal/testutil"
	"capacitarr/routes"
)

// setupAuthTest creates a test Echo app with a single protected endpoint
// and returns the Echo instance and database.
func setupAuthTest(t *testing.T, cfg *config.Config) *echo.Echo {
	t.Helper()
	database := testutil.SetupTestDB(t)

	user := db.AuthConfig{
		Username: "testadmin",
		Password: testutil.TestUserHash,
		APIKey:   services.HashAPIKey("valid-api-key-12345"),
	}
	if err := database.Create(&user).Error; err != nil {
		t.Fatalf("Failed to create test user: %v", err)
	}
	testutil.SeedTestSession(t, database)

	bus := events.NewEventBus()
	reg := services.NewRegistry(database, bus, cfg)

	e := echo.New()
	e.HideBanner = true
	e.HidePort = true

	g := e.Group("/api")
	g.Use(routes.RequireAuth(reg))
	g.GET("/protected", func(c echo.Context) error {
		username := c.Get("user").(string)
		return c.JSON(http.StatusOK, map[string]string{"user": username})
	})

	return e
}

func TestMiddleware_ValidJWT(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "testadmin",
		"exp": time.Now().Add(24 * time.Hour).Unix(),
		"jti": testutil.TestSessionID,
	})
	tokenString, err := token.SignedString([]byte(cfg.JWTSecret))
	if err != nil {
		t.Fatalf("Failed to sign token: %v", err)
	}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "Bearer "+tokenString)
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("Expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMiddleware_ExpiredJWT(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "testadmin",
		"exp": time.Now().Add(-1 * time.Hour).Unix(), // expired
		"jti": testutil.TestSessionID,
	})
	tokenString, err := token.SignedString([]byte(cfg.JWTSecret))
	if err != nil {
		t.Fatalf("Failed to sign token: %v", err)
	}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "Bearer "+tokenString)
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for expired JWT, got %d", rec.Code)
	}
}

func TestMiddleware_MalformedJWT(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "Bearer not.a.valid.jwt.token")
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for malformed JWT, got %d", rec.Code)
	}
}

func TestMiddleware_WrongSigningKey(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "testadmin",
		"exp": time.Now().Add(24 * time.Hour).Unix(),
		"jti": testutil.TestSessionID,
	})
	tokenString, err := token.SignedString([]byte("wrong-secret")) // nosemgrep: go.jwt-go.security.jwt.hardcoded-jwt-key — test-only: intentionally wrong key to verify rejection
	if err != nil {
		t.Fatalf("Failed to sign token: %v", err)
	}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "Bearer "+tokenString)
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for wrong signing key, got %d", rec.Code)
	}
}

func TestMiddleware_MissingAuth(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for missing auth, got %d", rec.Code)
	}
}

func TestMiddleware_ValidAPIKey_AuthorizationHeader(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "ApiKey valid-api-key-12345")
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("Expected 200 for valid API key, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMiddleware_InvalidAPIKey(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "ApiKey invalid-key")
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for invalid API key, got %d", rec.Code)
	}
}

func TestMiddleware_ValidAPIKey_XApiKeyHeader(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("X-Api-Key", "valid-api-key-12345")
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("Expected 200 for X-Api-Key header, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMiddleware_ValidAPIKey_QueryParam(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected?apikey=valid-api-key-12345", nil)
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("Expected 200 for apikey query param, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMiddleware_JWTCookie(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "testadmin",
		"exp": time.Now().Add(24 * time.Hour).Unix(),
		"jti": testutil.TestSessionID,
	})
	tokenString, err := token.SignedString([]byte(cfg.JWTSecret))
	if err != nil {
		t.Fatalf("Failed to sign token: %v", err)
	}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.AddCookie(&http.Cookie{Name: "jwt", Value: tokenString}) // nosemgrep — test request: HttpOnly/Secure are set by the server when issuing cookies, not when sending them in test requests
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("Expected 200 for JWT cookie, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMiddleware_IgnoresProxyUserHeader(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("Remote-User", "spoofed-user")
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for a proxy user header, got %d", rec.Code)
	}
}

func TestMiddleware_InvalidAuthScheme(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for Basic auth scheme, got %d", rec.Code)
	}
}

func TestMiddleware_MalformedAuthorizationHeader(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "nospaceatall")
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for malformed Authorization header, got %d", rec.Code)
	}
}

func TestMiddleware_SessionEndsWhenCredentialsChange(t *testing.T) {
	const original = "original-password"
	tests := []struct {
		name   string
		change func(*services.AuthService) error
	}{
		{"password", func(a *services.AuthService) error {
			return a.ChangePassword("testadmin", original, "replacement-password")
		}},
		{"username", func(a *services.AuthService) error {
			return a.ChangeUsername("testadmin", "renamed", original)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bus := events.NewEventBus()
			defer bus.Close()
			reg := services.NewRegistry(testutil.SetupTestDB(t), bus, testutil.TestConfig())
			if _, err := reg.Auth.Bootstrap("testadmin", original); err != nil {
				t.Fatalf("Bootstrap: %v", err)
			}
			token, _, err := reg.Auth.Login("testadmin", original)
			if err != nil {
				t.Fatalf("Login: %v", err)
			}

			e := echo.New()
			e.GET("/protected", func(c echo.Context) error { return c.NoContent(http.StatusOK) }, routes.RequireAuth(reg))
			get := func() int {
				req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/protected", nil)
				req.Header.Set("Authorization", "Bearer "+token)
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)
				return rec.Code
			}

			if got := get(); got != http.StatusOK {
				t.Fatalf("before change: %d, want 200", got)
			}
			if err := tt.change(reg.Auth); err != nil {
				t.Fatalf("change: %v", err)
			}
			if got := get(); got != http.StatusUnauthorized {
				t.Errorf("after change: %d, want 401", got)
			}
		})
	}
}

func TestMiddleware_JWTWithoutStoredSession(t *testing.T) {
	cfg := testutil.TestConfig()
	e := setupAuthTest(t, cfg)

	tokenString, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "testadmin",
		"exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte(cfg.JWTSecret))
	if err != nil {
		t.Fatalf("Failed to sign token: %v", err)
	}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "Bearer "+tokenString)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for a token without a stored session, got %d", rec.Code)
	}
}

// A database failure is not a 401: the UI would sign the user out.
func TestMiddleware_DatabaseFailureIsNotUnauthorized(t *testing.T) {
	cfg := testutil.TestConfig()
	database := testutil.SetupTestDB(t)
	bus := events.NewEventBus()
	t.Cleanup(func() { bus.Close() })
	e := echo.New()
	g := e.Group("/api", routes.RequireAuth(services.NewRegistry(database, bus, cfg)))
	g.GET("/protected", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	dbtest.Fail(t, database, dbtest.Read, "auth_configs", 0)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/protected", nil)
	req.Header.Set("X-Api-Key", "some-key")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}
