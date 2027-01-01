package notifications

import (
	"fmt"
	"slices"
	"strings"

	"capacitarr/internal/db"
)

// SenderConfig holds the configuration passed to a Sender for each delivery.
// All senders receive a WebhookURL; channel-specific fields (e.g. AppriseTags)
// are only used by their respective sender implementations.
type SenderConfig struct {
	WebhookURL  string
	AppriseTags string // Only used by AppriseSender
}

// Sender is the interface for delivering notifications to external channels.
// Each channel type (Discord, Apprise) implements this interface.
type Sender interface {
	// SendDigest delivers a cycle digest notification summarizing an engine run.
	// The level parameter lets senders filter which group sections to show
	// based on the channel's notification tier.
	SendDigest(config SenderConfig, digest CycleDigest, level NotificationTier) error
	// SendAlert delivers an immediate alert notification.
	SendAlert(config SenderConfig, alert Alert) error
}

// CycleDigest contains the data for a single engine cycle notification.
// Built by the poller from its own counters and passed to the dispatch service.
// Per-group metrics are in the Groups slice; top-level fields are cycle-wide.
type CycleDigest struct {
	Groups     []GroupDigest `json:"groups"`
	DurationMs int64         `json:"durationMs"`
	Version    string        `json:"version"`

	// Update information — populated when a newer version is available.
	UpdateAvailable bool   `json:"updateAvailable"`
	LatestVersion   string `json:"latestVersion"`
	ReleaseURL      string `json:"releaseUrl"`
}

// GroupDigest contains per-disk-group metrics for a single engine cycle.
type GroupDigest struct {
	MountPath          string  `json:"mountPath"`
	Mode               string  `json:"mode"`
	Evaluated          int     `json:"evaluated"`
	Candidates         int     `json:"candidates"`
	Sent               int     `json:"sent"`       // Items sent for deletion, which is not finished yet
	Simulated          int     `json:"simulated"`  // The same if deletions are turned off. Always 0 in dry-run mode
	FreedBytes         int64   `json:"freedBytes"` // Size of the selected items. In sunset mode, only of the sent ones
	DiskUsagePct       float64 `json:"diskUsagePct"`
	DiskThreshold      float64 `json:"diskThreshold"`
	DiskTargetPct      float64 `json:"diskTargetPct"`
	CollectionsDeleted int     `json:"collectionsDeleted"`
	SunsetQueued       int     `json:"sunsetQueued"`
	SunsetSaved        int     `json:"sunsetSaved"`
	QueueFullSkipped   int     `json:"queueFullSkipped,omitempty"`
	MissingBytes       int64   `json:"missingBytes,omitempty"` // Space still needed after the run
	CleanupNeeded      bool    `json:"cleanupNeeded"`          // False if the disk is below the level at which a cleanup starts
	PauseReason        string  `json:"pauseReason,omitempty"`  // Why the cleanup is paused
	FailReason         string  `json:"failReason,omitempty"`   // Why the cleanup failed, starting with "because"
}

// TotalEvaluated returns the sum of Evaluated across all groups.
func (d CycleDigest) TotalEvaluated() int {
	total := 0
	for _, g := range d.Groups {
		total += g.Evaluated
	}
	return total
}

// TotalCandidates returns the sum of Candidates across all groups.
func (d CycleDigest) TotalCandidates() int {
	total := 0
	for _, g := range d.Groups {
		total += g.Candidates
	}
	return total
}

// TotalFreedBytes returns the sum of FreedBytes across all groups.
func (d CycleDigest) TotalFreedBytes() int64 {
	var total int64
	for _, g := range d.Groups {
		total += g.FreedBytes
	}
	return total
}

// TotalCollectionsDeleted returns the sum of CollectionsDeleted across all groups.
func (d CycleDigest) TotalCollectionsDeleted() int {
	total := 0
	for _, g := range d.Groups {
		total += g.CollectionsDeleted
	}
	return total
}

// IsDryRun reports whether every group is in dry-run mode. It decides which channels get
// the digest.
func (d CycleDigest) IsDryRun() bool {
	return len(d.Groups) > 0 && !slices.ContainsFunc(d.Groups, func(g GroupDigest) bool {
		return g.Mode != ModeDryRun
	})
}

// AlertType identifies the category of an immediate alert notification.
type AlertType string

// Alert type constants.
const (
	AlertError             AlertType = "error"
	AlertModeChanged       AlertType = "mode_changed"
	AlertServerStarted     AlertType = "server_started"
	AlertThresholdBreached AlertType = "threshold_breached"
	AlertUpdateAvailable   AlertType = "update_available"
	AlertApprovalActivity  AlertType = "approval_activity"
	AlertIntegrationStatus AlertType = "integration_status"
	AlertTest              AlertType = "test"
)

// Alert represents an immediate notification dispatched via the event bus.
type Alert struct {
	Type    AlertType         `json:"type"`
	Title   string            `json:"title"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
	Version string            `json:"version"`
}

// TriggerLabel returns a human-readable label for the alert type,
// suitable for display in notification headers (e.g., "Update Available").
func TriggerLabel(t AlertType) string {
	switch t {
	case AlertError:
		return "Engine Error"
	case AlertModeChanged:
		return "Mode Change"
	case AlertServerStarted:
		return "Server Started"
	case AlertThresholdBreached:
		return "Threshold Breached"
	case AlertUpdateAvailable:
		return "Update Available"
	case AlertApprovalActivity:
		return "Approval Activity"
	case AlertIntegrationStatus:
		return "Integration Status"
	case AlertTest:
		return "Test"
	default:
		return string(t)
	}
}

// Execution mode aliases for readability in this package.
const (
	ModeAuto     = db.ModeAuto
	ModeDryRun   = db.ModeDryRun
	ModeApproval = db.ModeApproval
)

// Digest title constants.
const (
	titlePaused         = "⚠️ Cleanup Paused"
	titleFailed         = "⚠️ Cleanup Failed"
	titleNotEnough      = "⚠️ Could Not Free Enough"
	titleCleanupStarted = "🧹 Cleanup Started"
	titleApproval       = "📋 Items Queued for Approval"
	titleSunset         = "☀️ Items Entered Sunset"
	titleDryRun         = "🔍 Dry-Run Complete"
	titleAllClear       = "✅ All Clear"
)

// Discord embed colors.
const (
	ColorGreen  = 0x2ECC71 // success
	ColorBlue   = 0x3498DB // info
	ColorAmber  = 0xF1C40F // attention
	ColorOrange = 0xE67E22 // warning
	ColorRed    = 0xE74C3C // error
)

// HumanSize converts a byte count to a human-readable string with one decimal
// place, choosing the appropriate unit (B, KB, MB, GB, TB).
func HumanSize(bytes int64) string {
	const (
		kb = 1024
		mb = kb * 1024
		gb = mb * 1024
		tb = gb * 1024
	)
	switch {
	case bytes >= tb:
		return fmt.Sprintf("%.1f TB", float64(bytes)/float64(tb))
	case bytes >= gb:
		return fmt.Sprintf("%.1f GB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// ProgressBar returns a text-based progress bar using block characters.
// Width is the total number of characters. The bar uses ▓ for filled and ░
// for empty segments.
func ProgressBar(pct float64, width int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int(pct / 100 * float64(width))
	if filled > width {
		filled = width
	}
	bar := make([]rune, width)
	for i := range bar {
		if i < filled {
			bar[i] = '▓'
		} else {
			bar[i] = '░'
		}
	}
	return string(bar)
}

// digestTitle returns the title for the most important thing that the run did on the
// groups shown.
func digestTitle(groups []GroupDigest) string {
	for _, t := range []struct {
		title   string
		applies func(g GroupDigest) bool
	}{
		{titlePaused, func(g GroupDigest) bool { return g.PauseReason != "" }},
		{titleFailed, func(g GroupDigest) bool { return g.FailReason != "" }},
		{titleNotEnough, func(g GroupDigest) bool { return g.MissingBytes > 0 }},
		{titleCleanupStarted, func(g GroupDigest) bool { return g.Sent > 0 }},
		{titleApproval, func(g GroupDigest) bool { return g.Mode == ModeApproval && g.Candidates > 0 }},
		{titleSunset, func(g GroupDigest) bool { return g.SunsetQueued > 0 }},
		{titleDryRun, func(g GroupDigest) bool {
			return g.Simulated > 0 || g.Mode == ModeDryRun && g.Candidates > 0
		}},
		{titleNotEnough, func(g GroupDigest) bool { return g.QueueFullSkipped > 0 }},
	} {
		if slices.ContainsFunc(groups, t.applies) {
			return t.title
		}
	}
	return titleAllClear
}

// filterGroups returns the subset of groups that should be shown at the given tier.
func filterGroups(groups []GroupDigest, level NotificationTier) []GroupDigest {
	var result []GroupDigest
	for _, g := range groups {
		switch {
		case level >= TierVerbose:
			// Verbose: show everything including dry-run
			result = append(result, g)
		case level >= TierNormal:
			// Normal: show all groups except dry-run
			if g.Mode != ModeDryRun {
				result = append(result, g)
			}
		case level >= TierImportant:
			// Important: only groups where action was taken
			if hasActivity(g) && g.Mode != ModeDryRun {
				result = append(result, g)
			}
		}
		// Critical and Off: no digest groups shown
	}
	return result
}

// hasActivity returns true if the group had any meaningful action this cycle.
func hasActivity(g GroupDigest) bool {
	return g.Sent > 0 || g.Candidates > 0 || g.FreedBytes > 0 ||
		g.SunsetQueued > 0 || g.SunsetSaved > 0 ||
		g.QueueFullSkipped > 0 || g.MissingBytes > 0
}

// countItems returns a number of items in words, like "1 item" or "3 items".
func countItems(n int) string {
	if n == 1 {
		return "1 item"
	}
	return fmt.Sprintf("%d items", n)
}

// groupDescription returns a summary line for a group.
func groupDescription(g GroupDigest) string {
	if g.PauseReason != "" {
		return "Cleanup is paused, because " + g.PauseReason
	}
	if g.FailReason != "" && g.Sent+g.Simulated+g.SunsetQueued+g.SunsetSaved == 0 {
		return "Cleanup failed " + g.FailReason
	}
	text := modeDescription(g)
	if g.Simulated > 0 {
		text += fmt.Sprintf(" · simulated the deletion of %s (%s), because deletions are turned off",
			countItems(g.Simulated), HumanSize(g.FreedBytes))
	}
	if g.MissingBytes > 0 {
		text += fmt.Sprintf(" · could not free enough, %s more needed", HumanSize(g.MissingBytes))
	}
	if g.QueueFullSkipped > 0 {
		text += fmt.Sprintf(" · the deletion queue is full, %s left for a later run", countItems(g.QueueFullSkipped))
	}
	if g.FailReason != "" {
		text += " · the rest failed " + g.FailReason
	}
	return text
}

// nothingSelected describes a group in which the run selected nothing.
func nothingSelected(g GroupDigest) string {
	text := fmt.Sprintf("Evaluated %d items", g.Evaluated)
	switch {
	case g.Simulated > 0 || g.MissingBytes > 0 || g.QueueFullSkipped > 0 || g.FailReason != "":
		return text // groupDescription says more
	case !g.CleanupNeeded:
		return text + " — all within threshold"
	case g.Mode == "sunset":
		return text + " — enough is already on the countdown"
	}
	return text
}

// modeDescription returns a mode-specific summary for a group.
func modeDescription(g GroupDigest) string {
	switch g.Mode {
	case "auto":
		if g.Sent > 0 {
			return fmt.Sprintf("Sent %s for deletion (%s)", countItems(g.Sent), HumanSize(g.FreedBytes))
		}
		return nothingSelected(g)
	case "approval":
		if g.Candidates > 0 {
			verb := "need"
			if g.Candidates == 1 {
				verb = "needs"
			}
			return fmt.Sprintf("%s %s your approval (%s)", countItems(g.Candidates), verb, HumanSize(g.FreedBytes))
		}
		return nothingSelected(g)
	case "sunset":
		parts := []string{}
		if g.SunsetQueued > 0 {
			parts = append(parts, countItems(g.SunsetQueued)+" entered sunset")
		}
		if g.Sent > 0 {
			parts = append(parts, fmt.Sprintf("%s sent for deletion (%s)", countItems(g.Sent), HumanSize(g.FreedBytes)))
		}
		if g.SunsetSaved > 0 {
			parts = append(parts, countItems(g.SunsetSaved)+" saved")
		}
		if len(parts) == 0 {
			return nothingSelected(g)
		}
		return strings.Join(parts, " · ")
	case ModeDryRun:
		if g.Candidates > 0 {
			return fmt.Sprintf("%d candidates, would free %s", g.Candidates, HumanSize(g.FreedBytes))
		}
		return nothingSelected(g)
	default:
		return fmt.Sprintf("Evaluated %d items", g.Evaluated)
	}
}

// groupIcon returns a mode-specific emoji prefix for a group.
func groupIcon(mode string) string {
	switch mode {
	case "auto":
		return "🧹"
	case "approval":
		return "📋"
	case "sunset":
		return "☀️"
	case ModeDryRun:
		return "🔍"
	default:
		return "📊"
	}
}

// digestColor returns a Discord embed color based on the most severe group action.
func digestColor(groups []GroupDigest) int {
	for _, g := range groups {
		if g.Sent > 0 || g.MissingBytes > 0 || g.QueueFullSkipped > 0 || g.PauseReason != "" || g.FailReason != "" {
			return ColorAmber // items will be removed, or not enough of them
		}
	}
	return ColorGreen // healthy
}

// alertColor returns the embed color for an alert type.
func alertColor(t AlertType) int {
	switch t {
	case AlertError:
		return ColorRed
	case AlertModeChanged:
		return ColorOrange
	case AlertServerStarted:
		return ColorGreen
	case AlertThresholdBreached:
		return ColorRed
	case AlertUpdateAvailable:
		return ColorBlue
	case AlertApprovalActivity:
		return ColorAmber
	case AlertIntegrationStatus:
		return ColorOrange
	case AlertTest:
		return ColorBlue
	default:
		return ColorBlue
	}
}
