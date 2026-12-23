package routes

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"

	"capacitarr/internal/services"
)

const oidcFlowCookie = "oidc_flow"

// registerOIDCRoutes sets up the two ends of an OIDC sign-in. The browser visits
// both directly, so failures return to the login page instead of showing JSON.
func registerOIDCRoutes(public *echo.Group, reg *services.Registry) {
	cfg := reg.Cfg

	flowCookie := func(value string, maxAge time.Duration) *http.Cookie {
		return &http.Cookie{ //nolint:gosec // nosemgrep — Secure flag is conditionally set via cfg.SecureCookies for HTTPS deployments; not all self-hosted environments use HTTPS
			Name:     oidcFlowCookie,
			Value:    value,
			MaxAge:   int(maxAge.Seconds()),
			HttpOnly: true,
			Secure:   cfg.SecureCookies,
			Path:     cfg.BaseURL,
			SameSite: http.SameSiteLaxMode, // must survive the redirect back from the provider
		}
	}
	backToLogin := func(c echo.Context, reason string) error {
		return c.Redirect(http.StatusFound, cfg.BaseURL+"login?oidc="+reason)
	}
	ifEnabled := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if !reg.OIDC.Enabled() {
				return apiError(c, http.StatusNotFound, "OIDC sign-in is not configured")
			}
			return next(c)
		}
	}
	// Both routes can make requests to the provider.
	limit := IPRateLimit(newIPRateLimiter(30, 5*time.Minute))

	public.GET("/auth/oidc/login", func(c echo.Context) error {
		authURL, flow, err := reg.OIDC.Begin(c.Request().Context())
		if err != nil {
			slog.Error("Failed to start an OIDC sign-in", "component", "auth", "operation", "oidc_login", "error", err)
			return backToLogin(c, "failed")
		}
		c.SetCookie(flowCookie(flow, services.OIDCFlowLifetime))
		return c.Redirect(http.StatusFound, authURL)
	}, ifEnabled, limit)

	public.GET("/auth/oidc/callback", func(c echo.Context) error {
		var flow string
		if cookie, err := c.Cookie(oidcFlowCookie); err == nil {
			flow = cookie.Value
		}
		c.SetCookie(flowCookie("", -time.Second)) // each flow is used once

		token, expires, err := reg.OIDC.Finish(c.Request().Context(), flow, c.QueryParam("state"), c.QueryParam("code"))
		if errors.Is(err, services.ErrOIDCUserNotAllowed) {
			return backToLogin(c, "denied")
		}
		if err != nil {
			slog.Error("OIDC sign-in failed", "component", "auth", "operation", "oidc_callback", "error", err, "providerError", c.QueryParam("error"))
			return backToLogin(c, "failed")
		}
		setSessionCookies(c, cfg, token, expires)
		return c.Redirect(http.StatusFound, cfg.BaseURL)
	}, ifEnabled, limit)
}
