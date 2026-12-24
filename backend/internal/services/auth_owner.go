package services

import (
	"errors"
	"fmt"
	"log/slog"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"capacitarr/internal/db"
	"capacitarr/internal/events"
)

// MinPasswordLength is the shortest password an owner can choose.
const MinPasswordLength = 8

// ErrPasswordTooShort is returned when a new password is under MinPasswordLength.
var ErrPasswordTooShort = fmt.Errorf("password must be at least %d characters", MinPasswordLength)

// proxyAuthPlaceholder is the password that versions before 3.5 gave to accounts
// created from AUTH_HEADER. It is public, so Login must always reject it.
const proxyAuthPlaceholder = "proxy-auth-placeholder"

// Owner returns the single account.
func (s *AuthService) Owner() (*db.AuthConfig, error) {
	var auth db.AuthConfig
	if err := s.db.Order("id").First(&auth).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("failed to load the account: %w", err)
	}
	return &auth, nil
}

// EnsureOwner reduces the accounts left by earlier versions, which created one
// for every AUTH_HEADER name, to a single owner. It keeps the oldest account
// with a password that someone chose, or else the oldest account, which cannot
// sign in until ResetPassword gives it one.
func (s *AuthService) EnsureOwner() error {
	var accounts []db.AuthConfig
	if err := s.db.Order("id").Find(&accounts).Error; err != nil {
		return fmt.Errorf("failed to list accounts: %w", err)
	}
	if len(accounts) == 0 {
		return nil // first run: the first login creates the owner
	}

	owner, hasPassword := &accounts[0], false
	for i := range accounts {
		if bcrypt.CompareHashAndPassword([]byte(accounts[i].Password), []byte(proxyAuthPlaceholder)) != nil {
			owner, hasPassword = &accounts[i], true
			break
		}
	}

	if len(accounts) > 1 {
		if err := s.db.Where("id <> ?", owner.ID).Delete(&db.AuthConfig{}).Error; err != nil {
			return fmt.Errorf("failed to remove extra accounts: %w", err)
		}
		slog.Warn("Removed extra accounts and their API keys: Capacitarr has a single owner",
			"component", "auth", "removed", len(accounts)-1, "owner", owner.Username)
	}
	if !hasPassword {
		slog.Warn("Your account has no password yet. Set one with: docker exec -it CONTAINER_NAME capacitarr reset-password",
			"component", "auth", "username", owner.Username)
	}
	return nil
}

// ResetPassword sets a new password without the current one and ends all
// sessions. It is only for callers that already have access to the server.
func (s *AuthService) ResetPassword(newPwd string) error {
	owner, err := s.Owner()
	if err != nil {
		return err
	}
	return s.setPassword(owner, newPwd)
}

func (s *AuthService) setPassword(owner *db.AuthConfig, newPwd string) error {
	if len(newPwd) < MinPasswordLength {
		return ErrPasswordTooShort
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPwd), BcryptCost)
	if err != nil {
		return fmt.Errorf("failed to hash password: %w", err)
	}
	if err := s.updateCredentials(owner, map[string]any{"password": string(hash)}); err != nil {
		return fmt.Errorf("failed to update password: %w", err)
	}
	s.bus.Publish(events.PasswordChangedEvent{Username: owner.Username})
	return nil
}
