// Package config handles application configuration loading from environment variables.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"strings"
)

// Config holds the application-wide configuration loaded from environment variables.
type Config struct {
	Port          string
	BaseURL       string
	Database      string
	Debug         bool
	JWTSecret     string `json:"-"`
	CORSOrigins   []string
	SecureCookies bool
	OIDC          OIDCConfig
}

// Load reads environment variables and returns a populated Config.
func Load() *Config {
	debug := strings.ToLower(os.Getenv("DEBUG")) == "true"

	port := os.Getenv("PORT")
	if port == "" {
		port = "2187"
	}

	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		baseURL = "/"
	}
	if !strings.HasPrefix(baseURL, "/") {
		baseURL = "/" + baseURL
	}
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}

	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = "/config/capacitarr.db"
	}

	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" {
		// Generate a random secret for this run and warn the user. Debug mode gets
		// no fixed default: a public secret lets anyone forge a login.
		bytes := make([]byte, 32)
		if _, err := rand.Read(bytes); err != nil {
			slog.Error("Failed to generate random JWT secret", "component", "config", "operation", "generate_jwt_secret", "error", err)
			os.Exit(1)
		}
		jwtSecret = hex.EncodeToString(bytes)
		slog.Warn("No JWT_SECRET set — generated a random secret for this session. Sessions will not persist across restarts. Set JWT_SECRET environment variable for persistent sessions.", "component", "config")
	}

	// CORS origins configuration
	corsOrigins := []string{}
	corsEnv := os.Getenv("CORS_ORIGINS")
	if corsEnv != "" {
		for _, origin := range strings.Split(corsEnv, ",") {
			origin = strings.TrimSpace(origin)
			if origin != "" {
				corsOrigins = append(corsOrigins, origin)
			}
		}
	} else if debug {
		corsOrigins = []string{"*"}
	}
	// If no CORS origins and not debug, leave empty (same-origin only)

	secureCookies := strings.ToLower(os.Getenv("SECURE_COOKIES")) == "true"

	if os.Getenv("AUTH_HEADER") != "" {
		slog.Warn("AUTH_HEADER is no longer supported and is ignored. Sign in with your Capacitarr username and password. If you never chose a password, set one with: docker exec -it CONTAINER_NAME capacitarr reset-password", "component", "config")
	}

	return &Config{
		Port:          port,
		BaseURL:       baseURL,
		Database:      dbPath,
		Debug:         debug,
		JWTSecret:     jwtSecret,
		CORSOrigins:   corsOrigins,
		SecureCookies: secureCookies,
		OIDC:          loadOIDC(baseURL),
	}
}
