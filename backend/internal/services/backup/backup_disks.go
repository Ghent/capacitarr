package backup

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"gorm.io/gorm"

	"capacitarr/internal/db"
)

// appKey identifies an integration in a backup, which has no IDs.
func appKey(intType, name string) string { return intType + ":" + name }

// exportDiskGroups returns the disk groups and the user's disk choices. A group gets
// a disk number only if there are choices at its path. Without one, an import
// applies its thresholds to every disk there.
func (s *BackupService) exportDiskGroups() ([]DiskGroupExport, []DiskChoiceExport, error) {
	groups, err := s.diskGroups.List()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch disk groups for export: %w", err)
	}
	var choices []DiskChoiceExport
	if err := s.db.Table("disk_choices AS c").
		Select("c.mount_path, i.name AS integration_name, i.type AS integration_type, c.disk_number").
		Joins("JOIN integration_configs AS i ON i.id = c.integration_id").
		Where("c.disk_number > 0").Order("c.mount_path, c.disk_number, i.id").
		Scan(&choices).Error; err != nil {
		return nil, nil, fmt.Errorf("failed to fetch disk choices for export: %w", err)
	}
	chosen := make(map[string]bool)
	for _, c := range choices {
		chosen[c.MountPath] = true
	}

	exported := make([]DiskGroupExport, 0, len(groups))
	for _, dg := range groups {
		dge := DiskGroupExport{
			MountPath:          dg.MountPath,
			ThresholdPct:       dg.ThresholdPct,
			TargetPct:          dg.TargetPct,
			TotalBytesOverride: dg.TotalBytesOverride,
		}
		if chosen[dg.MountPath] {
			dge.DiskNumber = dg.DiskNumber
		}
		exported = append(exported, dge)
	}
	return exported, choices, nil
}

// diskAction is what an import does at one mount path.
type diskAction int

const (
	// diskEveryGroup applies the thresholds to every disk at the path. The backup is
	// older, or does not say that there are several disks.
	diskEveryGroup diskAction = iota
	// diskRestore restores the choices, then the thresholds of each disk.
	diskRestore
	// diskByNumber applies the thresholds of each disk. The choices are the same.
	diskByNumber
	// diskSkip changes nothing. The disks in the backup cannot be matched to those
	// here, so its thresholds could end up on the wrong one.
	diskSkip
)

// diskPlan is what an import does at one mount path, for the import and its preview.
type diskPlan struct {
	mountPath string
	action    diskAction
	ask       bool              // Pause until the user has chosen the disks
	entries   []DiskGroupExport // From the backup, never empty
	choices   map[string]int    // From the backup, by appKey
	here      map[string]int    // Disk of each integration at this path, 0 if not chosen
	groups    []db.DiskGroup    // Existing groups, by disk number
}

// numbers returns the disk numbers that the backup's choices use, in order.
func (p diskPlan) numbers() []int {
	var numbers []int
	for _, n := range p.choices {
		if !slices.Contains(numbers, n) {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	return numbers
}

// entry returns the backup's thresholds of a disk.
func (p diskPlan) entry(number int) (DiskGroupExport, bool) {
	for _, e := range p.entries {
		if e.DiskNumber == number {
			return e, true
		}
	}
	return DiskGroupExport{}, false
}

// decide picks the action. An integration is never placed by a guess: all of the
// backup's integrations must exist by type and name, and all of those that use the
// path here must be in the backup.
func (p *diskPlan) decide(known map[string]uint) {
	exist, same, covered, chosen := true, true, true, len(p.here) > 0
	for key, number := range p.choices {
		if _, ok := known[key]; !ok {
			exist = false
		}
		if p.here[key] != number {
			same = false
		}
	}
	for key, number := range p.here {
		if _, ok := p.choices[key]; !ok {
			covered = false
		}
		if number == 0 {
			chosen = false
		}
	}
	switch {
	case len(p.choices) == 0:
		p.action = diskEveryGroup
	case exist && covered:
		p.action = diskRestore
	case exist && same:
		p.action = diskByNumber
	case len(p.numbers()) == 1:
		p.action = diskEveryGroup
	default:
		p.action, p.ask = diskSkip, !chosen
	}
}

// knownApps returns the integrations by appKey. Two with the same type and name
// cannot be told apart, so they are left out.
func knownApps(configs []db.IntegrationConfig) map[string]uint {
	known := make(map[string]uint, len(configs))
	double := make(map[string]bool)
	for _, c := range configs {
		key := appKey(c.Type, c.Name)
		if _, ok := known[key]; ok {
			double[key] = true
		}
		known[key] = c.ID
	}
	for key := range double {
		delete(known, key)
	}
	return known
}

// planDisks plans the import of the disk groups per mount path, in the order of the
// file. removed holds integrations that the same import will delete.
func planDisks(tx *gorm.DB, groups []DiskGroupExport, choices []DiskChoiceExport, known map[string]uint, removed map[uint]bool) ([]diskPlan, error) {
	chosen := make(map[string]map[string]int)
	for _, c := range choices {
		if c.DiskNumber < 1 {
			return nil, fmt.Errorf("%w: invalid disk number %d for %q", ErrInvalidImport, c.DiskNumber, c.MountPath)
		}
		if chosen[c.MountPath] == nil {
			chosen[c.MountPath] = make(map[string]int)
		}
		chosen[c.MountPath][appKey(c.IntegrationType, c.IntegrationName)] = c.DiskNumber
	}

	var plans []diskPlan
	index := make(map[string]int)
	for _, dge := range groups {
		if i, ok := index[dge.MountPath]; ok {
			plans[i].entries = append(plans[i].entries, dge)
			continue
		}
		index[dge.MountPath] = len(plans)
		plans = append(plans, diskPlan{
			mountPath: dge.MountPath, entries: []DiskGroupExport{dge}, choices: chosen[dge.MountPath],
		})
	}

	for i := range plans {
		p := &plans[i]
		if err := tx.Where("mount_path = ?", p.mountPath).Order("disk_number").Find(&p.groups).Error; err != nil {
			return nil, fmt.Errorf("failed to load the disk groups at %q: %w", p.mountPath, err)
		}
		here, err := appsAt(tx, p.mountPath, known, removed)
		if err != nil {
			return nil, err
		}
		p.here = here
		p.decide(known)
	}
	return plans, nil
}

// appsAt returns the integrations that use a path, with the disk the user chose for
// each. It is 0 for those without a choice.
func appsAt(tx *gorm.DB, mountPath string, known map[string]uint, removed map[uint]bool) (map[string]int, error) {
	var rows []struct {
		ID         uint
		Type       string
		Name       string
		DiskNumber int
	}
	if err := tx.Raw(`SELECT i.id, i.type, i.name, COALESCE(c.disk_number, 0) AS disk_number
		FROM integration_configs AS i
		LEFT JOIN disk_choices AS c ON c.integration_id = i.id AND c.mount_path = ?
		WHERE c.integration_id IS NOT NULL OR i.id IN (SELECT l.integration_id FROM disk_group_integrations AS l
			JOIN disk_groups AS g ON g.id = l.disk_group_id WHERE g.mount_path = ?)`, mountPath, mountPath).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to list the integrations at %q: %w", mountPath, err)
	}
	here := make(map[string]int, len(rows))
	for _, r := range rows {
		if removed[r.ID] {
			continue
		}
		key := appKey(r.Type, r.Name)
		if known[key] != r.ID {
			key = fmt.Sprintf("%s#%d", key, r.ID) // Same type and name as another one
		}
		here[key] = r.DiskNumber
	}
	return here, nil
}

// diskImport is the outcome of importing the disk groups.
type diskImport struct {
	imported int
	skipped  int
	deleted  int
	// after holds what must wait until the transaction is committed, such as
	// cancelling queued items and publishing events.
	after []func()
}

func (d diskImport) finish() {
	for _, f := range d.after {
		f()
	}
}

// importDiskGroups restores thresholds, custom sizes, and disk choices on the given
// transaction. In sync mode, groups at paths that are not in the file are deleted.
// Extra disks at a path that is in the file stay, because the user split them.
func (s *BackupService) importDiskGroups(tx *gorm.DB, envelope SettingsExportEnvelope, syncMode bool) (diskImport, error) {
	var result diskImport
	if s.diskGroups == nil {
		return result, fmt.Errorf("disk group service not available")
	}
	var configs []db.IntegrationConfig
	if err := tx.Find(&configs).Error; err != nil {
		return result, fmt.Errorf("failed to load integrations: %w", err)
	}
	known := knownApps(configs)
	plans, err := planDisks(tx, envelope.DiskGroups, envelope.DiskChoices, known, nil)
	if err != nil {
		return result, err
	}

	paths := make([]string, 0, len(plans))
	for _, p := range plans {
		paths = append(paths, p.mountPath)
		if err := s.importDisksAt(tx, p, known, &result); err != nil {
			return result, err
		}
	}

	if syncMode {
		deleted := tx.Where("mount_path NOT IN ?", paths).Delete(&db.DiskGroup{})
		if deleted.Error != nil {
			return result, fmt.Errorf("failed to delete orphaned disk groups: %w", deleted.Error)
		}
		result.deleted = int(deleted.RowsAffected)
		if result.deleted > 0 {
			slog.Info("Sync mode: deleted orphaned disk groups", "component", "services", "count", result.deleted)
		}
	}
	return result, nil
}

func (s *BackupService) importDisksAt(tx *gorm.DB, p diskPlan, known map[string]uint, result *diskImport) error {
	if len(p.groups) == 0 {
		first := db.DiskGroup{
			MountPath: p.mountPath, DiskNumber: 1, Mode: db.ModeDryRun,
			ThresholdPct: p.entries[0].ThresholdPct, TargetPct: p.entries[0].TargetPct,
		}
		if p.action == diskRestore {
			first.DiskNumber = p.numbers()[0]
		}
		if err := tx.Create(&first).Error; err != nil {
			return fmt.Errorf("failed to create disk group %q: %w", p.mountPath, err)
		}
	}

	switch p.action {
	case diskEveryGroup:
		result.imported++
		return applyDiskConfig(tx, p.entries[0], len(p.groups) <= 1)
	case diskRestore:
		disks := make(map[uint]int, len(p.choices))
		for key, number := range p.choices {
			disks[known[key]] = number
		}
		after, err := s.diskGroups.RestoreDisks(tx, p.mountPath, disks)
		if err != nil {
			return err
		}
		result.after = append(result.after, after)
	case diskSkip:
		result.skipped += len(p.entries)
		slog.Warn("Disk groups not imported, because their integrations do not match",
			"component", "services", "mountPath", p.mountPath, "paused", p.ask)
		if !p.ask {
			return nil
		}
		after, err := s.diskGroups.AskForDisks(tx, p.mountPath)
		if err != nil {
			return err
		}
		result.after = append(result.after, after)
		return nil
	case diskByNumber:
	}

	for _, number := range p.numbers() {
		if entry, ok := p.entry(number); ok {
			// The group is gone if its integrations were offline for long.
			exists := slices.ContainsFunc(p.groups, func(g db.DiskGroup) bool { return g.DiskNumber == number })
			if p.action == diskByNumber && !exists {
				missing := db.DiskGroup{MountPath: p.mountPath, DiskNumber: number, Mode: db.ModeDryRun}
				if err := tx.Create(&missing).Error; err != nil {
					return fmt.Errorf("failed to create disk group %q: %w", missing.DiskID(), err)
				}
			}
			if err := applyDiskConfig(tx, entry, true); err != nil {
				return err
			}
			result.imported++
		}
	}
	return nil
}

// applyDiskConfig writes the thresholds of a backup entry to its disk, or to every
// disk at the path if the entry has no disk number. Stale groups become active.
// A custom size belongs to one disk, so it must not be applied to several.
func applyDiskConfig(tx *gorm.DB, dge DiskGroupExport, withSize bool) error {
	values := map[string]any{
		"threshold_pct": dge.ThresholdPct,
		"target_pct":    dge.TargetPct,
		"stale_since":   gorm.Expr("NULL"),
	}
	if withSize {
		values["total_bytes_override"] = dge.TotalBytesOverride
	}
	query := tx.Model(&db.DiskGroup{}).Where("mount_path = ?", dge.MountPath)
	if dge.DiskNumber != 0 {
		query = query.Where("disk_number = ?", dge.DiskNumber)
	}
	if err := query.Updates(values).Error; err != nil {
		return fmt.Errorf("failed to update disk group %q: %w", dge.MountPath, err)
	}
	return nil
}

// previewDiskGroups reports what importDiskGroups would do. The integrations may be
// imported or deleted in the same run, so it looks at how they will be by then.
func (s *BackupService) previewDiskGroups(envelope SettingsExportEnvelope, sections ImportSections, configs []db.IntegrationConfig) ([]ItemResolution, error) {
	known, removed := knownApps(configs), make(map[uint]bool)
	if sections.Integrations && len(envelope.Integrations) > 0 {
		imported := make(map[string]bool, len(envelope.Integrations))
		for _, ie := range envelope.Integrations {
			imported[appKey(ie.Type, ie.Name)] = true
		}
		existing := make(map[string]bool, len(configs))
		for _, c := range configs {
			key := appKey(c.Type, c.Name)
			existing[key] = true
			if isSyncMode(sections.Mode) && !imported[key] {
				removed[c.ID] = true
				delete(known, key)
			}
		}
		for key := range imported {
			if !existing[key] {
				known[key] = 0 // It has no ID yet
			}
		}
	}
	plans, err := planDisks(s.db, envelope.DiskGroups, envelope.DiskChoices, known, removed)
	if err != nil {
		return nil, err
	}
	results := make([]ItemResolution, 0, len(envelope.DiskGroups))
	for _, p := range plans {
		results = append(results, p.preview()...)
	}
	return results, nil
}

func (p diskPlan) preview() []ItemResolution {
	var results []ItemResolution
	switch p.action {
	case diskSkip:
		for _, e := range p.entries {
			results = append(results, ItemResolution{Name: db.DiskID{MountPath: p.mountPath, Number: e.DiskNumber}.String(), Action: previewActionSkipped})
		}
		return results
	case diskEveryGroup:
		if len(p.groups) == 0 {
			return []ItemResolution{{Name: p.mountPath, Action: previewActionCreate}}
		}
		for _, g := range p.groups {
			results = append(results, updated(g, thresholdChanges(g, p.entries[0])))
		}
		return results
	case diskRestore, diskByNumber:
	}

	numbers := p.numbers()
	groups := make(map[int]db.DiskGroup, len(p.groups))
	for _, g := range p.groups {
		groups[g.DiskNumber] = g
		if !slices.Contains(numbers, g.DiskNumber) && p.action == diskRestore {
			numbers = append(numbers, g.DiskNumber) // It loses its integrations, if it has any
		}
	}
	slices.Sort(numbers)
	for _, number := range numbers {
		g, exists := groups[number]
		if !exists {
			results = append(results, ItemResolution{Name: db.DiskID{MountPath: p.mountPath, Number: number}.String(), Action: previewActionCreate})
			continue
		}
		var changes []FieldChange
		if entry, ok := p.entry(number); ok && slices.Contains(p.numbers(), number) {
			changes = thresholdChanges(g, entry)
		}
		if p.action == diskRestore {
			before, after := p.appsOn(p.here, number), p.appsOn(p.choices, number)
			if before != after {
				changes = append(changes, FieldChange{Field: "integrations", OldValue: before, NewValue: after})
			}
		}
		results = append(results, updated(g, changes))
	}
	return results
}

// appsOn lists the names of the integrations on a disk. Without a choice, they are
// on the only disk at the path.
func (p diskPlan) appsOn(disks map[string]int, number int) string {
	var names []string
	for key, n := range disks {
		if n == number || (n == 0 && len(p.groups) == 1) {
			_, name, _ := strings.Cut(key, ":")
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

func updated(g db.DiskGroup, changes []FieldChange) ItemResolution {
	action := previewActionUnchanged
	if len(changes) > 0 {
		action = previewActionUpdate
	}
	return ItemResolution{Name: g.DiskID().String(), Action: action, Changes: changes}
}

func thresholdChanges(g db.DiskGroup, dge DiskGroupExport) []FieldChange {
	var changes []FieldChange
	add := func(field string, before, after float64) {
		if before != after {
			changes = append(changes, FieldChange{Field: field, OldValue: fmt.Sprintf("%.1f", before), NewValue: fmt.Sprintf("%.1f", after)})
		}
	}
	add("thresholdPct", g.ThresholdPct, dge.ThresholdPct)
	add("targetPct", g.TargetPct, dge.TargetPct)
	return changes
}
