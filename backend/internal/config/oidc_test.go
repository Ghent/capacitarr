package config

import "testing"

func TestLoad_OIDC(t *testing.T) {
	valid := map[string]string{
		"BASE_URL":           "/capacitarr",
		"OIDC_ISSUER":        "https://issuer.example",
		"OIDC_CLIENT_ID":     "capacitarr",
		"OIDC_CLIENT_SECRET": "secret",
		"OIDC_REDIRECT_URL":  "https://app.example/capacitarr/api/v1/auth/oidc/callback",
		"OIDC_ALLOWED_USER":  "subject",
	}
	tests := []struct {
		name, key, value string
		want             bool
	}{
		{"complete", "", "", true},
		{"no allowed user still starts, to show the subject", "OIDC_ALLOWED_USER", "", true},
		{"no issuer", "OIDC_ISSUER", "", false},
		{"no client ID", "OIDC_CLIENT_ID", "", false},
		{"no secret", "OIDC_CLIENT_SECRET", " ", false},
		{"no redirect", "OIDC_REDIRECT_URL", "", false},
		{"redirect without base URL", "OIDC_REDIRECT_URL", "https://app.example/api/v1/auth/oidc/callback", false},
		{"redirect is only a path", "OIDC_REDIRECT_URL", "/capacitarr/api/v1/auth/oidc/callback", false},
		{"redirect with another scheme", "OIDC_REDIRECT_URL", "ftp://app.example/capacitarr/api/v1/auth/oidc/callback", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			silenceLogs(t)
			for k, v := range valid {
				t.Setenv(k, v)
			}
			if tt.key != "" {
				t.Setenv(tt.key, tt.value)
			}
			if got := Load().OIDC.Enabled(); got != tt.want {
				t.Errorf("Enabled = %v, want %v", got, tt.want)
			}
		})
	}
}
