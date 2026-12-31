package services

import (
	"cmp"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/integrations"
)

// diagnosticsTimeout limits how long a report waits for the connected apps. It
// is below the 60-second default read timeout of common reverse proxies.
const diagnosticsTimeout = 40 * time.Second

// DiagnosticsIntegrationSource lists the saved integrations.
type DiagnosticsIntegrationSource interface {
	List() ([]db.IntegrationConfig, error)
}

// DiagnosticsDiskGroupSource lists the disk groups and their integrations.
type DiagnosticsDiskGroupSource interface {
	ListWithIntegrations() ([]DiskGroupWithIntegrations, error)
	SunsetLinkedIntegrationIDs() (map[uint]bool, error)
}

// DiagnosticsSettingsSource reads the preferences and scoring weights.
type DiagnosticsSettingsSource interface {
	GetPreferences() (db.PreferenceSet, error)
	GetWeightMap() (map[string]int, error)
}

// DiagnosticsNotificationSource lists the notification channels.
type DiagnosticsNotificationSource interface {
	List() ([]db.NotificationConfig, error)
}

// DiagnosticsService builds a plain-text report that users paste into public
// bug reports. It only reads: checks call the apps directly and do not change
// the saved connection status.
//
// Everything in the report must be safe to publish. Errors become fixed phrases,
// addresses go through reportAddress, and names, labels, and tags are left out
// because they are free text. Custom rules are left out too: without their values
// they say nothing. Keep to this when adding fields.
type DiagnosticsService struct {
	integrations DiagnosticsIntegrationSource
	diskGroups   DiagnosticsDiskGroupSource
	settings     DiagnosticsSettingsSource
	channels     DiagnosticsNotificationSource
	timeout      time.Duration
}

// NewDiagnosticsService creates a DiagnosticsService.
func NewDiagnosticsService(ints DiagnosticsIntegrationSource, groups DiagnosticsDiskGroupSource, settings DiagnosticsSettingsSource, channels DiagnosticsNotificationSource) *DiagnosticsService {
	return &DiagnosticsService{
		integrations: ints, diskGroups: groups, settings: settings, channels: channels, timeout: diagnosticsTimeout,
	}
}

// BuildInfo identifies the running Capacitarr build.
type BuildInfo struct {
	Version   string
	Commit    string
	BuildDate string
}

// DiagnosticsReport is the finished report.
type DiagnosticsReport struct {
	Report string `json:"report"`
}

// integrationCheck holds what one app answered.
type integrationCheck struct {
	index      int
	connErr    error
	version    string
	hasVersion bool
	versionErr error
	isDisk     bool
	disks      []integrations.DiskSpace
	diskErr    error
	folders    []string
	folderErr  error
}

// Generate runs the checks and returns the report. A failed check is written
// into the report, so one broken app or query never hides the rest.
func (s *DiagnosticsService) Generate(build BuildInfo) DiagnosticsReport {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("Capacitarr diagnostics")
	line("Generated: %s", time.Now().UTC().Format(time.RFC3339))
	line("Version: %s (commit %s, built %s)", build.Version, build.Commit, build.BuildDate)
	line("Platform: %s/%s", runtime.GOOS, runtime.GOARCH)

	line("\n== Integrations ==")
	configs, err := s.integrations.List()
	labels := integrationLabels(configs)
	switch {
	case err != nil:
		slog.Error("Diagnostics could not list integrations", "component", "diagnostics", "error", err)
		line("Could not be read from the database")
	case len(configs) == 0:
		line("None")
	default:
		sunset, sunsetErr := s.diskGroups.SunsetLinkedIntegrationIDs()
		if sunsetErr != nil {
			slog.Error("Diagnostics could not read sunset links", "component", "diagnostics", "error", sunsetErr)
		}
		checks := s.runChecks(configs)
		for i, cfg := range configs {
			if i > 0 {
				line("")
			}
			line("%s", labels[cfg.ID])
			line("  Address: %s", reportAddress(cfg.URL))
			writeStatus(line, cfg, checks[i], s.timeout)
			writeOptions(line, cfg, sunset[cfg.ID], sunsetErr)
			writeDisks(line, checks[i])
		}
	}

	line("\n== Disk groups ==")
	groups, err := s.diskGroups.ListWithIntegrations()
	switch {
	case err != nil:
		slog.Error("Diagnostics could not list disk groups", "component", "diagnostics", "error", err)
		line("Could not be read from the database")
	case len(groups) == 0:
		line("None")
	default:
		for i, g := range groups {
			if i > 0 {
				line("")
			}
			writeDiskGroup(line, g, labels)
		}
	}

	line("\n== Notifications ==")
	s.writeChannels(line)

	line("\n== Settings ==")
	s.writeSettings(line)

	return DiagnosticsReport{Report: redactKeys(b.String(), configs)}
}

// runChecks queries the enabled integrations in parallel. The result has one
// entry per config, nil if it is disabled or did not answer before the timeout.
func (s *DiagnosticsService) runChecks(configs []db.IntegrationConfig) []*integrationCheck {
	results := make([]*integrationCheck, len(configs))
	// Buffered so that checks finishing after the timeout do not block forever.
	done := make(chan integrationCheck, len(configs))
	pending := 0
	for i, cfg := range configs {
		if !cfg.Enabled {
			continue
		}
		pending++
		go func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("Panic recovered in diagnostics check",
						"component", "diagnostics", "integrationID", cfg.ID, "panic", r)
					done <- integrationCheck{index: i, connErr: fmt.Errorf("panic in check")}
				}
			}()
			done <- checkIntegration(i, cfg)
		}()
	}

	timeout := time.After(s.timeout)
	for ; pending > 0; pending-- {
		select {
		case r := <-done:
			results[r.index] = &r
		case <-timeout:
			return results
		}
	}
	return results
}

func checkIntegration(index int, cfg db.IntegrationConfig) integrationCheck {
	res := integrationCheck{index: index}
	client := integrations.CreateClient(cfg.Type, cfg.URL, cfg.APIKey)
	conn, ok := client.(integrations.Connectable)
	if !ok {
		res.connErr = fmt.Errorf("integration type cannot be tested")
		return res
	}
	if res.connErr = conn.TestConnection(); res.connErr != nil {
		logCheckError(cfg, "connection", res.connErr)
		return res // The other checks would fail the same way.
	}
	if v, ok := client.(integrations.VersionReporter); ok {
		res.hasVersion = true
		res.version, res.versionErr = v.GetVersion()
		logCheckError(cfg, "version", res.versionErr)
	}
	if d, ok := client.(integrations.DiskReporter); ok {
		res.isDisk = true
		res.disks, res.diskErr = d.GetDiskSpace()
		logCheckError(cfg, "disk space", res.diskErr)
		res.folders, res.folderErr = d.GetRootFolders()
		logCheckError(cfg, "root folders", res.folderErr)
	}
	return res
}

// logCheckError keeps the full error in the logs, since the report only has a
// general phrase for it.
func logCheckError(cfg db.IntegrationConfig, check string, err error) {
	if err != nil {
		slog.Warn("Diagnostics check failed", "component", "diagnostics",
			"integrationID", cfg.ID, "type", cfg.Type, "check", check, "error", err)
	}
}

type lineWriter func(format string, args ...any)

func writeStatus(line lineWriter, cfg db.IntegrationConfig, check *integrationCheck, timeout time.Duration) {
	if !cfg.Enabled {
		line("  Status: disabled (not checked)")
		return
	}
	lastSync := "never"
	if cfg.LastSync != nil {
		lastSync = cfg.LastSync.UTC().Format(time.RFC3339)
	}
	line("  Last sync: %s", lastSync)
	line("  Failures in a row before this report: %d", cfg.ConsecutiveFailures)

	if check == nil {
		line("  Status: checks did not finish within %s", timeout)
		return
	}
	if check.connErr != nil {
		line("  Status: failed: %s", reportError(check.connErr))
		return
	}
	line("  Status: connected")

	switch {
	case !check.hasVersion:
		line("  App version: not available")
	case check.versionErr != nil:
		line("  App version: failed: %s", reportError(check.versionErr))
	default:
		line("  App version: %s", reportVersion(check.version))
	}

}

// Integration types that have each option, as in SettingsIntegrations.vue.
var (
	collectionDeletionTypes = []integrations.IntegrationType{
		integrations.IntegrationTypeRadarr, integrations.IntegrationTypePlex,
		integrations.IntegrationTypeJellyfin, integrations.IntegrationTypeEmby,
	}
	importExclusionTypes = []integrations.IntegrationType{
		integrations.IntegrationTypeSonarr, integrations.IntegrationTypeRadarr,
		integrations.IntegrationTypeLidarr, integrations.IntegrationTypeReadarr,
	}
)

// writeOptions lists the options that apply to the integration's type, as the
// integration settings page does.
func writeOptions(line lineWriter, cfg db.IntegrationConfig, onSunset bool, sunsetErr error) {
	intType := integrations.IntegrationType(cfg.Type)
	if slices.Contains(collectionDeletionTypes, intType) {
		line("  Collection deletion: %s", yesNo(cfg.CollectionDeletion))
	}
	if intType == integrations.IntegrationTypeSonarr {
		value := yesNo(cfg.ShowLevelOnly)
		if !cfg.ShowLevelOnly && sunsetErr != nil {
			value = "no (could not check whether sunset mode overrides this)"
		} else if !cfg.ShowLevelOnly && onSunset {
			value = "yes (forced by sunset mode, saved as no)"
		}
		line("  Whole shows only: %s", value)
	}
	if slices.Contains(importExclusionTypes, intType) {
		line("  Add import exclusion: %s", yesNo(cfg.AddImportExclusion))
	}
}

func writeDisks(line lineWriter, check *integrationCheck) {
	if check == nil || !check.isDisk {
		return
	}
	switch {
	case check.diskErr != nil:
		line("  Disk space: failed: %s", reportError(check.diskErr))
	case len(check.disks) == 0:
		line("  Disk space: none reported")
	default:
		line("  Disk space:")
		for _, d := range check.disks {
			line("    %s: %s free of %s", reportPath(d.Path), reportBytes(d.FreeBytes), reportBytes(d.TotalBytes))
		}
	}
	switch {
	case check.folderErr != nil:
		line("  Root folders: failed: %s", reportError(check.folderErr))
	case len(check.folders) == 0:
		line("  Root folders: none reported")
	default:
		line("  Root folders:")
		for _, f := range check.folders {
			line("    %s", reportPath(f))
		}
	}
}

func writeDiskGroup(line lineWriter, g DiskGroupWithIntegrations, labels map[uint]string) {
	line("%s", db.DiskID{MountPath: reportPath(g.MountPath), Number: g.DiskNumber})
	if g.AwaitingDiskChoice {
		line("  Paused: waiting for a disk choice")
	}
	for _, bin := range g.RecycleBins {
		// The report must not contain the name that the user gave the integration.
		reason := "the recycle bin is on"
		if bin.Unknown {
			reason = "the recycle bin setting could not be read"
		}
		line("  Paused: %s in %s", reason, labels[bin.IntegrationID])
	}
	for _, m := range g.MissingData {
		line("  Paused: no %s from %s", missingDataNames[m.Kind], labels[m.IntegrationID])
	}
	line("  Used: %s of %s", reportBytes(g.UsedBytes), reportBytes(g.TotalBytes))
	if g.TotalBytesOverride != nil && *g.TotalBytesOverride > 0 {
		line("  Total size override: %s", reportBytes(*g.TotalBytesOverride))
	}
	line("  Mode: %s", g.Mode)
	thresholds := fmt.Sprintf("threshold %g%%, target %g%%", g.ThresholdPct, g.TargetPct)
	if g.SunsetPct != nil {
		thresholds += fmt.Sprintf(", sunset %g%%", *g.SunsetPct)
	}
	line("  Limits: %s", thresholds)
	if g.StaleSince != nil {
		line("  Stale since: %s", g.StaleSince.UTC().Format(time.RFC3339))
	}
	linked := make([]string, 0, len(g.Integrations))
	for _, integration := range g.Integrations {
		if label, ok := labels[integration.ID]; ok {
			linked = append(linked, label)
		}
	}
	if len(linked) == 0 {
		linked = append(linked, "none")
	}
	line("  Integrations: %s", strings.Join(linked, ", "))
}

// integrationLabels names integrations by type and number, such as "Sonarr #1",
// and sorts configs to match.
func integrationLabels(configs []db.IntegrationConfig) map[uint]string {
	slices.SortFunc(configs, func(a, b db.IntegrationConfig) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.ID, b.ID))
	})
	labels := make(map[uint]string, len(configs))
	counts := make(map[string]int)
	for _, cfg := range configs {
		counts[cfg.Type]++
		labels[cfg.ID] = typeLabel(cfg.Type, counts[cfg.Type])
	}
	return labels
}

func typeLabel(name string, number int) string {
	if name != "" {
		name = strings.ToUpper(name[:1]) + name[1:]
	}
	return fmt.Sprintf("%s #%d", name, number)
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}
