package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"syscall"

	"golang.org/x/term"

	"capacitarr/internal/config"
	"capacitarr/internal/db"
	"capacitarr/internal/events"
	"capacitarr/internal/services"
	"capacitarr/internal/services/settings"
)

// resetPasswordCommand is the argument that runs a password reset instead of the
// server: docker exec -it CONTAINER_NAME capacitarr reset-password
const resetPasswordCommand = "reset-password"

// runResetPassword sets a new owner password from an interactive terminal. The
// password is never an argument, echoed, or logged. Returns the exit code.
func runResetPassword(out io.Writer) int {
	stdin := int(os.Stdin.Fd()) //nolint:gosec // G115: a file descriptor fits in an int
	if !term.IsTerminal(stdin) {
		_, _ = fmt.Fprintln(out, "This command needs a terminal. With Docker, use: docker exec -it CONTAINER_NAME capacitarr reset-password")
		return 1
	}
	err := resetPassword(out, func(prompt string) (string, error) {
		_, _ = fmt.Fprint(out, prompt)
		pwd, err := term.ReadPassword(stdin)
		_, _ = fmt.Fprintln(out)
		return string(pwd), err
	})
	if err != nil {
		_, _ = fmt.Fprintln(out, "Password not changed:", err)
		return 1
	}
	_, _ = fmt.Fprintln(out, "Password changed. All sessions have been signed out.")
	return 0
}

func resetPassword(out io.Writer, readPassword func(prompt string) (string, error)) error {
	// Startup messages would bury the prompts. Errors are returned instead.
	slog.SetDefault(slog.New(slog.DiscardHandler))

	cfg := config.Load()
	if err := becomeOwnerOf(cfg.Database); err != nil {
		return err
	}
	database, err := db.Init(cfg)
	if err != nil {
		return fmt.Errorf("cannot open the database: %w", err)
	}
	defer func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}()

	bus := events.NewEventBus()
	defer bus.Close()
	persister := events.NewActivityPersister(settings.NewSettingsService(database, bus), bus)
	persister.Start()
	defer persister.Stop()

	auth := services.NewAuthService(database, bus, cfg)
	owner, err := auth.Owner()
	if errors.Is(err, services.ErrUserNotFound) {
		return errors.New("there is no account yet. Open Capacitarr in a browser to create it")
	}
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(out, "Resetting the password for %q.\n", owner.Username)
	first, err := readPassword(fmt.Sprintf("New password (at least %d characters, hidden while you type): ", services.MinPasswordLength))
	if err != nil {
		return err
	}
	second, err := readPassword("Repeat the new password: ")
	if err != nil {
		return err
	}
	if first != second {
		return errors.New("the passwords do not match")
	}
	return auth.ResetPassword(first)
}

// becomeOwnerOf switches to the database file's user when running as root, which
// is the default for docker exec. Files that root creates next to the database
// would otherwise be unwritable for the server.
func becomeOwnerOf(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("cannot find the database: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || os.Geteuid() != 0 {
		return nil
	}
	if err := syscall.Setgid(int(stat.Gid)); err != nil {
		return fmt.Errorf("cannot switch to the database's group: %w", err)
	}
	if err := syscall.Setuid(int(stat.Uid)); err != nil {
		return fmt.Errorf("cannot switch to the database's user: %w", err)
	}
	return nil
}
