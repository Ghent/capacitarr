package services

import (
	"log/slog"
	"strings"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
)

// writeChannels lists the notification channels. Webhook URLs work like
// passwords, so the report only says whether one is set.
func (s *DiagnosticsService) writeChannels(line lineWriter) {
	channels, err := s.channels.List()
	if err != nil {
		slog.Error("Diagnostics could not list notification channels", "component", "diagnostics", "error", err)
		line("Could not be read from the database")
		return
	}
	if len(channels) == 0 {
		line("None")
		return
	}
	counts := make(map[string]int)
	for _, ch := range channels {
		counts[ch.Type]++
		line("%s", typeLabel(ch.Type, counts[ch.Type]))
		line("  Enabled: %s", yesNo(ch.Enabled))
		line("  Level: %s", printable(ch.NotificationLevel))
		line("  URL set: %s", yesNo(ch.WebhookURL != ""))
		if ch.Type == "apprise" {
			line("  Tags set: %s", yesNo(ch.AppriseTags != ""))
		}
		line("  Overrides: %s", channelOverrides(ch))
	}
}

func channelOverrides(ch db.NotificationConfig) string {
	var set []string
	for _, o := range []struct {
		name  string
		value *bool
	}{
		{"cycle digest", ch.OverrideCycleDigest},
		{"error", ch.OverrideError},
		{"mode changed", ch.OverrideModeChanged},
		{"server started", ch.OverrideServerStarted},
		{"threshold breach", ch.OverrideThresholdBreach},
		{"update available", ch.OverrideUpdateAvailable},
		{"approval activity", ch.OverrideApprovalActivity},
		{"integration status", ch.OverrideIntegrationStatus},
	} {
		if o.value == nil {
			continue
		}
		state := "off"
		if *o.value {
			state = "on"
		}
		set = append(set, o.name+" "+state)
	}
	if len(set) == 0 {
		return "none"
	}
	return strings.Join(set, ", ")
}

// writeSettings lists every app-wide preference and the scoring weights.
// TestDiagnostics_ReportsEveryPreference fails if a new preference is missing.
func (s *DiagnosticsService) writeSettings(line lineWriter) {
	if p, err := s.settings.GetPreferences(); err != nil {
		slog.Error("Diagnostics could not read settings", "component", "diagnostics", "error", err)
		line("Preferences could not be read from the database")
	} else {
		line("Deletions enabled: %s", yesNo(p.DeletionsEnabled))
		line("Deletion queue delay: %d seconds", p.DeletionQueueDelaySeconds)
		line("Default disk group mode: %s", printable(p.DefaultDiskGroupMode))
		line("Disk group grace period: %d days", p.DiskGroupGracePeriodDays)
		line("Poll interval: %d seconds", p.PollIntervalSeconds)
		line("Tiebreaker: %s", printable(p.TiebreakerMethod))
		line("Snooze duration: %d hours", p.SnoozeDurationHours)
		line("Sunset countdown: %d days", p.SunsetDays)
		line("Sunset re-scoring: %s", yesNo(p.SunsetRescoreEnabled))
		line("Sunset label: %s", defaultOrChanged(p.SunsetLabel, "capacitarr-sunset"))
		line("Saved duration: %d days", p.SavedDurationDays)
		line("Saved label: %s", defaultOrChanged(p.SavedLabel, "capacitarr-saved"))
		line("Poster overlay: %s", printable(p.PosterOverlayStyle))
		line("Dead content after: %d days", p.DeadContentMinDays)
		line("Stale content after: %d days", p.StaleContentDays)
		line("Audit log retention: %d days (0 keeps everything)", p.AuditLogRetentionDays)
		line("Backup retention: %d days", p.BackupRetentionDays)
		line("Session lifetime: %d days", p.SessionLifetimeDays)
		line("Check for updates: %s", yesNo(p.CheckForUpdates))
		line("Log level: %s", printable(p.LogLevel))
	}

	weights, err := s.settings.GetWeightMap()
	if err != nil {
		slog.Error("Diagnostics could not read scoring weights", "component", "diagnostics", "error", err)
		line("Scoring weights: could not be read from the database")
		return
	}
	line("Scoring weights (0-10):")
	for _, f := range engine.DefaultFactors() {
		if w, ok := weights[f.Key()]; ok {
			line("  %s: %d", f.Name(), w)
		} else {
			line("  %s: not saved (default %d)", f.Name(), f.DefaultWeight())
		}
	}
}

// defaultOrChanged describes a free-text setting without repeating it.
func defaultOrChanged(value, defaultValue string) string {
	switch value {
	case defaultValue:
		return "default"
	case "":
		return "empty"
	}
	return "changed"
}
