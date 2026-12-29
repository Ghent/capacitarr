package services

import (
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"

	"capacitarr/internal/db"
)

// ErrInvalidSession means that a token is forged or expired, or its session ended.
var ErrInvalidSession = errors.New("session is not valid")

// sessionLifetime returns the length the owner chose for new sessions.
func (s *AuthService) sessionLifetime() (time.Duration, error) {
	var pref db.PreferenceSet
	if err := s.db.Select("session_lifetime_days").Limit(1).Find(&pref, 1).Error; err != nil {
		return 0, fmt.Errorf("failed to load the session length: %w", err)
	}
	days := pref.SessionLifetimeDays
	if !db.ValidSessionLifetimeDays[days] {
		days = db.DefaultSessionLifetimeDays
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

// createSession stores a session for the owner and returns its signed token and
// when it expires.
func (s *AuthService) createSession(owner *db.AuthConfig) (string, time.Time, error) {
	lifetime, err := s.sessionLifetime()
	if err != nil {
		return "", time.Time{}, err
	}
	now := time.Now().UTC()
	session := db.AuthSession{ID: rand.Text(), CreatedAt: now, ExpiresAt: now.Add(lifetime)}

	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		ID:        session.ID,
		Subject:   owner.Username,
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(session.ExpiresAt),
	}).SignedString([]byte(s.cfg.JWTSecret))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("failed to sign token: %w", err)
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("expires_at <= ?", now).Delete(&db.AuthSession{}).Error; err != nil {
			return err
		}
		// Credentials that changed since they were checked must not start a
		// session, because the change has already ended all sessions.
		var unchanged int64
		if err := tx.Model(&db.AuthConfig{}).
			Where("id = ? AND username = ? AND password = ?", owner.ID, owner.Username, owner.Password).
			Count(&unchanged).Error; err != nil {
			return err
		}
		if unchanged == 0 {
			return ErrInvalidSession
		}
		return tx.Create(&session).Error
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("failed to store session: %w", err)
	}
	return token, session.ExpiresAt, nil
}

// ValidateSession checks a token's signature and that its session has not ended.
// It returns the owner's username.
func (s *AuthService) ValidateSession(token string) (string, error) {
	claims, err := s.parseToken(token, jwt.WithExpirationRequired())
	if err != nil {
		return "", err
	}
	var session db.AuthSession
	if err := s.db.Where("id = ?", claims.ID).First(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrInvalidSession
		}
		return "", fmt.Errorf("failed to load the session: %w", err)
	}
	if !time.Now().Before(session.ExpiresAt) {
		return "", ErrInvalidSession
	}
	owner, err := s.Owner()
	if err != nil {
		return "", err
	}
	return owner.Username, nil
}

// EndSession signs out the session behind a token. A token that is not valid has
// no session to end, so it is not an error.
func (s *AuthService) EndSession(token string) error {
	claims, err := s.parseToken(token, jwt.WithoutClaimsValidation())
	if err != nil {
		return nil //nolint:nilerr // nothing to end: the token was never ours
	}
	if err := s.db.Where("id = ?", claims.ID).Delete(&db.AuthSession{}).Error; err != nil {
		return fmt.Errorf("failed to end session: %w", err)
	}
	return nil
}

func (s *AuthService) parseToken(token string, opts ...jwt.ParserOption) (*jwt.RegisteredClaims, error) {
	claims := &jwt.RegisteredClaims{}
	opts = append(opts, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if _, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) {
		return []byte(s.cfg.JWTSecret), nil
	}, opts...); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSession, err)
	}
	if claims.ID == "" {
		return nil, ErrInvalidSession // issued before sessions were stored
	}
	return claims, nil
}

// updateCredentials changes the account and ends every session with it.
func (s *AuthService) updateCredentials(auth *db.AuthConfig, changes map[string]any) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(auth).Updates(changes).Error; err != nil {
			return err
		}
		return tx.Where("1 = 1").Delete(&db.AuthSession{}).Error
	})
}
