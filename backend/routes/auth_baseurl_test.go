package routes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"

	"capacitarr/internal/events"
	"capacitarr/internal/services"
	"capacitarr/internal/testutil"
	"capacitarr/routes"
)

func setupAuthServerWithBaseURL(t *testing.T, baseURL string) *echo.Echo {
	t.Helper()

	database := testutil.SetupTestDB(t)
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true

	cfg := testutil.TestConfig()
	cfg.BaseURL = baseURL

	bus := events.NewEventBus()
	t.Cleanup(func() { bus.Close() })

	reg := services.NewRegistry(database, bus, cfg)
	prefix := strings.TrimRight(baseURL, "/")
	if prefix == "/" {
		prefix = ""
	}
	api := e.Group(prefix + "/api/v1")
	protected := api.Group("")
	protected.Use(routes.RequireAuth(reg))
	routes.RegisterAuthRoutes(api, protected, reg)
	return e
}

func TestLoginAndLogout_CookiePathFollowsBaseURL(t *testing.T) {
	e := setupAuthServerWithBaseURL(t, "/capacitarr/")

	loginReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/capacitarr/api/v1/auth/login", strings.NewReader(testLoginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	e.ServeHTTP(loginRec, loginReq)

	if loginRec.Code != http.StatusOK {
		t.Fatalf("login status = %d, want 200: %s", loginRec.Code, loginRec.Body.String())
	}

	assertCookiePath(t, loginRec, "jwt")
	assertCookiePath(t, loginRec, "authenticated")

	logoutReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/capacitarr/api/v1/auth/logout", nil)
	logoutRec := httptest.NewRecorder()
	e.ServeHTTP(logoutRec, logoutReq)

	if logoutRec.Code != http.StatusOK {
		t.Fatalf("logout status = %d, want 200: %s", logoutRec.Code, logoutRec.Body.String())
	}

	assertCookiePath(t, logoutRec, "jwt")
	assertCookiePath(t, logoutRec, "authenticated")
}

func assertCookiePath(t *testing.T, rec *httptest.ResponseRecorder, name string) {
	t.Helper()
	const wantPath = "/capacitarr/"
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == name {
			if cookie.Path != wantPath {
				t.Errorf("%s cookie Path = %q, want %q", name, cookie.Path, wantPath)
			}
			return
		}
	}
	t.Errorf("%s cookie not found", name)
}
