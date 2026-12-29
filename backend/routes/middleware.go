package routes

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"capacitarr/internal/services"
)

// authError answers a request that could not be authenticated. A database failure
// is not a 401, because the UI would sign the user out.
func authError(c echo.Context, err error) error {
	if errors.Is(err, services.ErrInvalidAPIKey) || errors.Is(err, services.ErrInvalidSession) || errors.Is(err, services.ErrUserNotFound) {
		return apiError(c, http.StatusUnauthorized, "Unauthorized")
	}
	slog.Error("Failed to check authentication", "component", "auth", "error", err)
	return apiError(c, http.StatusInternalServerError, "Failed to check authentication")
}

// RequireAuth returns Echo middleware that authenticates requests with a session token or an API key.
func RequireAuth(reg *services.Registry) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			var tokenStr string

			// 1. Check Authorization header (Bearer JWT or ApiKey)
			authHeader := c.Request().Header.Get("Authorization")
			if authHeader != "" {
				parts := strings.SplitN(authHeader, " ", 2)
				if len(parts) != 2 {
					return apiError(c, http.StatusUnauthorized, "Unauthorized")
				}

				switch parts[0] {
				case "Bearer":
					tokenStr = parts[1]
				case "ApiKey":
					auth, err := reg.Auth.ValidateAPIKey(parts[1])
					if err != nil {
						return authError(c, err)
					}
					c.Set("user", auth.Username)
					return next(c)
				default:
					return apiError(c, http.StatusUnauthorized, "Unauthorized")
				}
			}

			// 2. Check X-Api-Key header or apikey query param
			if tokenStr == "" {
				apiKey := c.Request().Header.Get("X-Api-Key")
				if apiKey == "" {
					apiKey = c.QueryParam("apikey")
				}
				if apiKey != "" {
					auth, err := reg.Auth.ValidateAPIKey(apiKey)
					if err != nil {
						return authError(c, err)
					}
					c.Set("user", auth.Username)
					return next(c)
				}
			}

			// 3. Fallback: check jwt cookie
			if tokenStr == "" {
				cookie, err := c.Cookie("jwt")
				if err != nil || cookie.Value == "" {
					return apiError(c, http.StatusUnauthorized, "Unauthorized")
				}
				tokenStr = cookie.Value
			}

			// 4. Check the token against its stored session
			username, err := reg.Auth.ValidateSession(tokenStr)
			if err != nil {
				return authError(c, err)
			}
			c.Set("user", username)
			return next(c)
		}
	}
}
