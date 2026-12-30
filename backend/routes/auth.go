package routes

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"capacitarr/internal/config"
	"capacitarr/internal/services"
)

// loginRequest holds the JSON body of login requests.
type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// setSessionCookies stores a new session in the browser.
func setSessionCookies(c echo.Context, cfg *config.Config, token string, expires time.Time) {
	// Set HttpOnly JWT cookie for secure transport.
	// Secure flag is conditional on SECURE_COOKIES=true (for HTTPS deployments).
	c.SetCookie(&http.Cookie{ //nolint:gosec // nosemgrep — Secure flag is conditionally set via cfg.SecureCookies for HTTPS deployments; not all self-hosted environments use HTTPS
		Name:     "jwt",
		Value:    token,
		Expires:  expires,
		HttpOnly: true,
		Secure:   cfg.SecureCookies,
		Path:     cfg.BaseURL,
		SameSite: http.SameSiteLaxMode,
	})

	// Set a non-HttpOnly cookie so the SPA can detect auth state.
	// This cookie contains no secrets (just "true") — the JWT cookie above is the sensitive one.
	// HttpOnly is intentionally false so JavaScript can read it for auth state detection.
	// Secure flag is conditional on SECURE_COOKIES=true (for HTTPS deployments).
	c.SetCookie(&http.Cookie{ //nolint:gosec // nosemgrep — HttpOnly intentionally false: cookie contains no secrets (just "true"), allows SPA JavaScript auth state detection. Secure flag conditional via cfg.SecureCookies
		Name:     "authenticated",
		Value:    "true",
		Expires:  expires,
		HttpOnly: false,
		Secure:   cfg.SecureCookies,
		Path:     cfg.BaseURL,
		SameSite: http.SameSiteLaxMode,
	})
}

// RegisterAuthRoutes sets up login, logout, password change, first-user
// bootstrap, and API key management endpoints.
func RegisterAuthRoutes(public *echo.Group, protected *echo.Group, reg *services.Registry) {
	cfg := reg.Cfg

	// Auth status — public endpoint for first-login UX detection.
	public.GET("/auth/status", func(c echo.Context) error {
		initialized, err := reg.Auth.IsInitialized()
		if err != nil {
			return apiError(c, http.StatusInternalServerError, "Failed to check auth status")
		}

		return c.JSON(http.StatusOK, map[string]any{"initialized": initialized, "oidc": reg.OIDC.Enabled()})
	})

	// Rate-limit login endpoint: 10 attempts per IP per 15-minute window
	loginRL := newIPRateLimiter(10, 15*time.Minute)

	public.POST("/auth/login", func(c echo.Context) error {
		var req loginRequest
		if err := c.Bind(&req); err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid request body")
		}

		if req.Username == "" || req.Password == "" {
			return apiError(c, http.StatusBadRequest, "Username and password are required")
		}

		// Try to find existing user
		_, err := reg.Auth.GetByUsername(req.Username)
		if err != nil && !errors.Is(err, services.ErrUserNotFound) {
			slog.Error("Failed to look up user at login", "component", "auth", "operation", "login", "error", err)
			return apiError(c, http.StatusInternalServerError, "Failed to sign in")
		}
		if err != nil {
			// If no user exists in DB at all, bootstrap the first user.
			user, bootstrapErr := reg.Auth.Bootstrap(req.Username, req.Password)
			if bootstrapErr != nil {
				slog.Error("First-user bootstrap failed", "component", "auth", "operation", "bootstrap_user", "error", bootstrapErr)
				return apiError(c, http.StatusInternalServerError, "Failed to create initial user")
			}
			if user == nil {
				return apiError(c, http.StatusUnauthorized, "Invalid credentials")
			}
		}

		// Delegate credential check + JWT generation + event publishing to AuthService
		tokenString, expires, loginErr := reg.Auth.Login(req.Username, req.Password)
		if errors.Is(loginErr, services.ErrInvalidCredentials) || errors.Is(loginErr, services.ErrInvalidSession) {
			return apiError(c, http.StatusUnauthorized, "Invalid credentials")
		}
		if loginErr != nil {
			slog.Error("Login failed", "component", "auth", "operation", "login", "error", loginErr)
			return apiError(c, http.StatusInternalServerError, "Failed to sign in")
		}

		setSessionCookies(c, cfg, tokenString, expires)
		return c.JSON(http.StatusOK, map[string]string{"message": "success"})
	}, IPRateLimit(loginRL))

	registerOIDCRoutes(public, reg)

	// Logout is public so an expired JWT can still clear cookies. RequireAuth
	// would 401 before the cookies could be invalidated.
	public.POST("/auth/logout", func(c echo.Context) error {
		token, isBearer := strings.CutPrefix(c.Request().Header.Get("Authorization"), "Bearer ")
		if cookie, err := c.Cookie("jwt"); !isBearer && err == nil {
			token = cookie.Value
		}
		endErr := reg.Auth.EndSession(token)

		expired := time.Unix(0, 0)
		c.SetCookie(&http.Cookie{ //nolint:gosec // nosemgrep — Secure flag is conditionally set via cfg.SecureCookies for HTTPS deployments; not all self-hosted environments use HTTPS
			Name:     "jwt",
			Value:    "",
			Expires:  expired,
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   cfg.SecureCookies,
			Path:     cfg.BaseURL,
			SameSite: http.SameSiteLaxMode,
		})
		c.SetCookie(&http.Cookie{ //nolint:gosec // nosemgrep — HttpOnly intentionally false: cookie contains no secrets (just "true"), allows SPA JavaScript auth state detection. Secure flag conditional via cfg.SecureCookies
			Name:     "authenticated",
			Value:    "",
			Expires:  expired,
			MaxAge:   -1,
			HttpOnly: false,
			Secure:   cfg.SecureCookies,
			Path:     cfg.BaseURL,
			SameSite: http.SameSiteLaxMode,
		})
		if endErr != nil {
			slog.Error("Failed to end session", "component", "auth", "operation", "logout", "error", endErr)
			return apiError(c, http.StatusInternalServerError, "Failed to end the session")
		}
		return c.JSON(http.StatusOK, map[string]string{"message": "success"})
	})

	// Password change — delegates to AuthService
	protected.PUT("/auth/password", func(c echo.Context) error {
		username, ok := c.Get("user").(string)
		if !ok || username == "" {
			return apiError(c, http.StatusUnauthorized, "Unauthorized")
		}

		var req struct {
			CurrentPassword string `json:"currentPassword"`
			NewPassword     string `json:"newPassword"`
		}
		if err := c.Bind(&req); err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid request body")
		}

		if req.CurrentPassword == "" || req.NewPassword == "" {
			return apiError(c, http.StatusBadRequest, "Current and new password are required")
		}
		if len(req.NewPassword) < services.MinPasswordLength {
			return apiError(c, http.StatusBadRequest, "New password must be at least 8 characters")
		}

		if err := reg.Auth.ChangePassword(username, req.CurrentPassword, req.NewPassword); err != nil {
			if errors.Is(err, services.ErrWrongPassword) {
				return apiError(c, http.StatusUnauthorized, "Current password is incorrect")
			}
			return apiError(c, http.StatusInternalServerError, err.Error())
		}

		return c.JSON(http.StatusOK, map[string]string{"message": "Password changed successfully"})
	})

	// Username change — delegates to AuthService
	protected.PUT("/auth/username", func(c echo.Context) error {
		currentUser, ok := c.Get("user").(string)
		if !ok || currentUser == "" {
			return apiError(c, http.StatusUnauthorized, "Unauthorized")
		}

		var req struct {
			NewUsername     string `json:"newUsername"`
			CurrentPassword string `json:"currentPassword"`
		}
		if err := c.Bind(&req); err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid request body")
		}

		if req.NewUsername == "" || req.CurrentPassword == "" {
			return apiError(c, http.StatusBadRequest, "New username and current password are required")
		}
		if len(req.NewUsername) < 3 {
			return apiError(c, http.StatusBadRequest, "Username must be at least 3 characters")
		}

		// Check if new username is already taken
		taken, err := reg.Auth.IsUsernameTaken(req.NewUsername)
		if err != nil {
			return apiError(c, http.StatusInternalServerError, "Failed to check username availability")
		}
		if taken {
			return apiError(c, http.StatusConflict, "Username already taken")
		}

		if err := reg.Auth.ChangeUsername(currentUser, req.NewUsername, req.CurrentPassword); err != nil {
			if errors.Is(err, services.ErrWrongPassword) {
				return apiError(c, http.StatusUnauthorized, "Current password is incorrect")
			}
			return apiError(c, http.StatusInternalServerError, err.Error())
		}

		return c.JSON(http.StatusOK, map[string]string{"message": "Username changed successfully"})
	})

	// Generate API key — delegates to AuthService
	protected.POST("/auth/apikey", func(c echo.Context) error {
		username, ok := c.Get("user").(string)
		if !ok || username == "" {
			return apiError(c, http.StatusUnauthorized, "Unauthorized")
		}

		plaintext, err := reg.Auth.GenerateAPIKey(username)
		if err != nil {
			return apiError(c, http.StatusInternalServerError, err.Error())
		}

		return c.JSON(http.StatusOK, map[string]string{"api_key": plaintext})
	})

	// Check API key status
	protected.GET("/auth/apikey", func(c echo.Context) error {
		username, ok := c.Get("user").(string)
		if !ok || username == "" {
			return apiError(c, http.StatusUnauthorized, "Unauthorized")
		}

		user, err := reg.Auth.GetByUsername(username)
		if errors.Is(err, services.ErrUserNotFound) {
			return apiError(c, http.StatusNotFound, "User not found")
		}
		if err != nil {
			return apiError(c, http.StatusInternalServerError, "Failed to load the user")
		}

		// Never return the actual API key (it's hashed in the DB). Instead
		// return whether a key has been generated and the last 4 chars hint
		// so the UI can show a recognisable masked version.
		hasKey := user.APIKey != ""
		return c.JSON(http.StatusOK, map[string]any{
			"has_key": hasKey,
			"hint":    user.APIKeyHint,
		})
	})
}
