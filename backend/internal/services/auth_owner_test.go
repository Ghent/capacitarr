package services

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"capacitarr/internal/db"
)

func addAccount(t *testing.T, database *gorm.DB, username, password, apiKey string) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	account := db.AuthConfig{Username: username, Password: string(hash)}
	if apiKey != "" {
		account.APIKey = HashAPIKey(apiKey)
	}
	if err := database.Create(&account).Error; err != nil {
		t.Fatalf("create %s: %v", username, err)
	}
}

func TestEnsureOwner(t *testing.T) {
	type account struct{ name, password, key string }
	tests := []struct {
		name     string
		accounts []account
		owner    string
		wantHint bool
	}{
		{"first run", nil, "", false},
		{"only an owner", []account{{"admin", "chosen-password", "admin-key"}}, "admin", false},
		{"chosen password beats older proxy account", []account{
			{"proxy", proxyAuthPlaceholder, "proxy-key"}, {"admin", "chosen-password", "admin-key"}, {"late", proxyAuthPlaceholder, ""},
		}, "admin", false},
		{"only proxy accounts", []account{{"proxy", proxyAuthPlaceholder, "proxy-key"}, {"other", proxyAuthPlaceholder, "other-key"}}, "proxy", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database := setupTestDB(t)
			svc := NewAuthService(database, newTestBus(t), testConfig())
			for _, a := range tt.accounts {
				addAccount(t, database, a.name, a.password, a.key)
			}

			for range 2 { // a second start must change nothing
				var logs bytes.Buffer
				prev := slog.Default()
				slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
				err := svc.EnsureOwner()
				slog.SetDefault(prev)
				if err != nil {
					t.Fatalf("EnsureOwner: %v", err)
				}
				if got := strings.Contains(logs.String(), "reset-password"); got != tt.wantHint {
					t.Errorf("reset hint logged = %v, want %v", got, tt.wantHint)
				}
			}

			var left []db.AuthConfig
			if err := database.Find(&left).Error; err != nil {
				t.Fatalf("Find: %v", err)
			}
			if tt.owner == "" {
				if len(left) != 0 {
					t.Errorf("a new install must not get an account, got %d", len(left))
				}
				return
			}
			if len(left) != 1 || left[0].Username != tt.owner {
				t.Fatalf("accounts left = %+v, want only %q", left, tt.owner)
			}
			for _, a := range tt.accounts {
				if a.key == "" {
					continue
				}
				if _, err := svc.ValidateAPIKey(a.key); (err == nil) != (a.name == tt.owner) {
					t.Errorf("key of %q: err = %v", a.name, err)
				}
			}
			if _, _, err := svc.Login(tt.owner, proxyAuthPlaceholder); err == nil {
				t.Error("the placeholder password must not work")
			}
		})
	}
}

func TestResetPassword(t *testing.T) {
	database := setupTestDB(t)
	svc := NewAuthService(database, newTestBus(t), testConfig())
	if err := svc.ResetPassword("new-password"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("without an account: %v, want ErrUserNotFound", err)
	}

	addAccount(t, database, "admin", "forgotten-password", "admin-key")
	token, _, err := svc.Login("admin", "forgotten-password")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if err := svc.ResetPassword("short"); !errors.Is(err, ErrPasswordTooShort) {
		t.Errorf("short password: %v, want ErrPasswordTooShort", err)
	}
	if _, err := svc.ValidateSession(token); err != nil {
		t.Errorf("a refused reset ended the session: %v", err)
	}

	if err := svc.ResetPassword("new-password"); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if _, err := svc.ValidateSession(token); err == nil {
		t.Error("session survived the reset")
	}
	if _, _, err := svc.Login("admin", "forgotten-password"); err == nil {
		t.Error("old password still works")
	}
	if _, _, err := svc.Login("admin", "new-password"); err != nil {
		t.Errorf("new password rejected: %v", err)
	}
	if _, err := svc.ValidateAPIKey("admin-key"); err != nil {
		t.Errorf("API key must survive a reset: %v", err)
	}
}
