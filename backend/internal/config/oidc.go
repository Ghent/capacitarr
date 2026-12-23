package config

import (
	"log/slog"
	"net/url"
	"os"
	"strings"
)

// OIDCCallbackPath is where the provider sends the browser back to, below BASE_URL.
const OIDCCallbackPath = "api/v1/auth/oidc/callback"

// OIDCConfig holds the optional OpenID Connect sign-in settings.
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string `json:"-"`
	RedirectURL  string
	AllowedUser  string // the provider's subject (sub) for the owner
}

// Enabled reports whether everything needed to start a sign-in is set.
// AllowedUser is not needed for that: without it every sign-in is rejected, and
// the log shows the subject to configure.
func (o OIDCConfig) Enabled() bool {
	return o.Issuer != "" && o.ClientID != "" && o.ClientSecret != "" && o.RedirectURL != ""
}

// loadOIDC reads the OIDC settings. A mistake turns OIDC off with a warning, so
// that it can never stop the app from starting.
func loadOIDC(baseURL string) OIDCConfig {
	env := func(key string) string { return strings.TrimSpace(os.Getenv(key)) }
	cfg := OIDCConfig{
		Issuer:       env("OIDC_ISSUER"),
		ClientID:     env("OIDC_CLIENT_ID"),
		ClientSecret: env("OIDC_CLIENT_SECRET"),
		RedirectURL:  env("OIDC_REDIRECT_URL"),
		AllowedUser:  env("OIDC_ALLOWED_USER"),
	}
	if cfg == (OIDCConfig{}) {
		return cfg
	}
	if !cfg.Enabled() {
		slog.Warn("OIDC sign-in is off: OIDC_ISSUER, OIDC_CLIENT_ID, OIDC_CLIENT_SECRET, and OIDC_REDIRECT_URL must all be set", "component", "config")
		return OIDCConfig{}
	}
	u, err := url.Parse(cfg.RedirectURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != baseURL+OIDCCallbackPath {
		slog.Warn("OIDC sign-in is off: OIDC_REDIRECT_URL must be the address you open Capacitarr at, including BASE_URL, followed by "+OIDCCallbackPath, "component", "config")
		return OIDCConfig{}
	}
	if cfg.AllowedUser == "" {
		slog.Warn("OIDC_ALLOWED_USER is not set, so every OIDC sign-in is rejected. Sign in once with OIDC, then copy your subject from this log.", "component", "config")
	}
	return cfg
}
