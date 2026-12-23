package main

import (
	"bytes"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"capacitarr/internal/config"
	"capacitarr/internal/db"
	"capacitarr/internal/events"
	"capacitarr/internal/services"
)

func TestResetPasswordCommand(t *testing.T) {
	prev := slog.Default()
	defer slog.SetDefault(prev)
	path := filepath.Join(t.TempDir(), "capacitarr.db")
	t.Setenv("DB_PATH", path)
	answers := func(a ...string) func(string) (string, error) {
		return func(string) (string, error) {
			if len(a) == 0 {
				return "", errors.New("unexpected prompt")
			}
			next := a[0]
			a = a[1:]
			return next, nil
		}
	}
	var out bytes.Buffer

	if err := resetPassword(&out, answers()); err == nil || !strings.Contains(err.Error(), "cannot find the database") {
		t.Fatalf("missing database: %v", err)
	}

	database, err := db.Init(&config.Config{Database: path})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	bus := events.NewEventBus()
	defer bus.Close()
	auth := services.NewAuthService(database, bus, config.Load()) // stays open, like a running server
	if err := resetPassword(&out, answers()); err == nil || !strings.Contains(err.Error(), "no account yet") {
		t.Fatalf("no account: %v", err)
	}
	if _, err := auth.Bootstrap("admin", "forgotten-password"); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	if err := resetPassword(&out, answers("new-password", "different")); err == nil {
		t.Error("mismatched passwords accepted")
	}
	if _, _, err := auth.Login("admin", "forgotten-password"); err != nil {
		t.Errorf("a refused reset changed the password: %v", err)
	}
	if err := resetPassword(&out, answers("new-password", "new-password")); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if _, _, err := auth.Login("admin", "new-password"); err != nil {
		t.Errorf("new password rejected: %v", err)
	}
	if strings.Contains(out.String(), "new-password") {
		t.Error("the password was printed")
	}
	var recorded int64
	database.Model(&db.ActivityEvent{}).Where("event_type = ?", "password_changed").Count(&recorded)
	if recorded != 1 {
		t.Errorf("recorded activity events = %d, want 1", recorded)
	}
}
