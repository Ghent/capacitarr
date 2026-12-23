package services

import (
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"capacitarr/internal/db"
)

func newSessionTest(t *testing.T) (*AuthService, string) {
	t.Helper()
	database := setupTestDB(t)
	svc := NewAuthService(database, newTestBus(t), testConfig())
	addAccount(t, database, "admin", "password123", "")
	token, _, err := svc.Login("admin", "password123")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if user, err := svc.ValidateSession(token); err != nil || user != "admin" {
		t.Fatalf("new session: %q, %v", user, err)
	}
	return svc, token
}

func TestSession_LogoutEndsOnlyThatSession(t *testing.T) {
	svc, token := newSessionTest(t)
	other, _, err := svc.Login("admin", "password123")
	if err != nil {
		t.Fatalf("second Login: %v", err)
	}
	if err := svc.EndSession(token); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
	if _, err := svc.ValidateSession(token); !errors.Is(err, ErrInvalidSession) {
		t.Errorf("ended session: %v, want ErrInvalidSession", err)
	}
	if _, err := svc.ValidateSession(other); err != nil {
		t.Errorf("other session was ended too: %v", err)
	}
}

func TestSession_EndSessionIgnoresForeignTokens(t *testing.T) {
	svc, token := newSessionTest(t)
	claims, err := svc.parseToken(token)
	if err != nil {
		t.Fatalf("parseToken: %v", err)
	}
	forged, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(rand.Text()))
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	for _, bad := range []string{"", "garbage", forged} {
		if err := svc.EndSession(bad); err != nil {
			t.Errorf("EndSession(%q): %v", bad, err)
		}
	}
	if _, err := svc.ValidateSession(token); err != nil {
		t.Errorf("a forged token ended the real session: %v", err)
	}
}

func TestSession_ExpiredRowIsRejectedAndPurged(t *testing.T) {
	svc, token := newSessionTest(t)
	past := time.Now().UTC().Add(-time.Minute)
	if err := svc.db.Model(&db.AuthSession{}).Where("1 = 1").Update("expires_at", past).Error; err != nil {
		t.Fatalf("expire: %v", err)
	}
	if _, err := svc.ValidateSession(token); err == nil {
		t.Error("expired session accepted")
	}
	if _, _, err := svc.Login("admin", "password123"); err != nil {
		t.Fatalf("Login: %v", err)
	}
	var count int64
	svc.db.Model(&db.AuthSession{}).Count(&count)
	if count != 1 {
		t.Errorf("sessions = %d, want only the new one", count)
	}
}

// A login that checked the old password must not outlive a password change that
// finished in the meantime.
func TestSession_NotCreatedAfterCredentialsChanged(t *testing.T) {
	svc, _ := newSessionTest(t)
	checked, err := svc.Owner()
	if err != nil {
		t.Fatalf("Owner: %v", err)
	}
	if err := svc.ChangePassword("admin", "password123", "replacement"); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if _, _, err := svc.createSession(checked); !errors.Is(err, ErrInvalidSession) {
		t.Errorf("createSession = %v, want ErrInvalidSession", err)
	}
}

func TestSession_LengthFollowsPreference(t *testing.T) {
	svc, first := newSessionTest(t)
	for _, tt := range []struct{ stored, want int }{{7, 7}, {30, 30}, {90, 90}, {1, 1}, {0, 1}, {9999, 1}} {
		if err := svc.db.Where(db.PreferenceSet{ID: 1}).FirstOrCreate(&db.PreferenceSet{}).Error; err != nil {
			t.Fatalf("preferences: %v", err)
		}
		if err := svc.db.Model(&db.PreferenceSet{}).Where("id = 1").Update("session_lifetime_days", tt.stored).Error; err != nil {
			t.Fatalf("update: %v", err)
		}
		token, expires, err := svc.Login("admin", "password123")
		if err != nil {
			t.Fatalf("Login: %v", err)
		}
		claims, err := svc.parseToken(token)
		if err != nil {
			t.Fatalf("parseToken: %v", err)
		}
		var stored db.AuthSession
		if err := svc.db.First(&stored, "id = ?", claims.ID).Error; err != nil {
			t.Fatalf("session: %v", err)
		}
		want := time.Now().Add(time.Duration(tt.want) * 24 * time.Hour)
		for name, got := range map[string]time.Time{"returned": expires, "token": claims.ExpiresAt.Time, "stored": stored.ExpiresAt} {
			if got.Sub(want).Abs() > time.Minute {
				t.Errorf("setting %d: %s expiry = %v, want about %v", tt.stored, name, got, want)
			}
		}
	}
	if _, err := svc.ValidateSession(first); err != nil {
		t.Errorf("changing the length ended an existing session: %v", err)
	}
}
