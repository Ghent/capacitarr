package services

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"capacitarr/internal/db"
)

const auditIntentWriteAttempts = 3

// AuditListParams holds the query parameters for paginated audit log listing.
type AuditListParams struct {
	Limit   int
	Offset  int
	Search  string
	Action  string
	SortBy  string
	SortDir string
}

// AuditListResult holds the paginated result of an audit log query.
type AuditListResult struct {
	Data   []db.AuditLogEntry `json:"data"`
	Total  int64              `json:"total"`
	Limit  int                `json:"limit"`
	Offset int                `json:"offset"`
}

// GroupedAuditResult represents either a grouped set of TV entries or a standalone entry.
type GroupedAuditResult struct {
	Type  string            `json:"type"`
	Group *AuditGroup       `json:"group,omitempty"`
	Entry *db.AuditLogEntry `json:"entry,omitempty"`
}

// AuditGroup holds a group of related audit entries for a single show.
type AuditGroup struct {
	ShowTitle string             `json:"showTitle"`
	Children  []db.AuditLogEntry `json:"children"`
	TotalSize int64              `json:"totalSize"`
	Action    string             `json:"action"`
	CreatedAt string             `json:"createdAt"`
}

// AuditLogService manages the append-only audit log (deletion/dry-run history).
type AuditLogService struct {
	db *gorm.DB
}

// NewAuditLogService creates a new AuditLogService.
func NewAuditLogService(database *gorm.DB) *AuditLogService {
	return &AuditLogService{db: database}
}

// Create appends a new audit log entry. Entries are immutable after creation
// except for CreateIntent/MarkDeleted (pending_delete → deleted),
// FailIntent (pending_delete → cancelled), and dry-run upserts.
func (s *AuditLogService) Create(entry db.AuditLogEntry) error {
	entry.CreatedAt = time.Now().UTC()
	if err := s.db.Create(&entry).Error; err != nil {
		return fmt.Errorf("failed to create audit log entry: %w", err)
	}
	return nil
}

// CreateIntent writes a pending_delete audit row before a live *arr delete.
// Retries on transient write errors. Callers must not delete media if this
// returns an error (fail closed).
func (s *AuditLogService) CreateIntent(entry db.AuditLogEntry) (uint, error) {
	entry.Action = db.ActionPendingDelete
	var err error
	for attempt := 1; attempt <= auditIntentWriteAttempts; attempt++ {
		entry.CreatedAt = time.Now().UTC()
		err = s.db.Create(&entry).Error
		if err == nil {
			return entry.ID, nil
		}
		slog.Warn("Pending delete audit write failed",
			"component", "services", "attempt", attempt, "error", err)
		entry.ID = 0
	}
	return 0, fmt.Errorf("failed to create pending delete audit after %d attempts: %w", auditIntentWriteAttempts, err)
}

// MarkDeleted completes a pending_delete intent row after a successful live delete.
func (s *AuditLogService) MarkDeleted(id uint) error {
	result := s.db.Model(&db.AuditLogEntry{}).
		Where("id = ? AND action = ?", id, db.ActionPendingDelete).
		Update("action", db.ActionDeleted)
	if result.Error != nil {
		return fmt.Errorf("failed to mark audit entry deleted: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("pending delete audit entry %d not found", id)
	}
	return nil
}

// FailIntent moves a pending_delete intent to cancelled after a live *arr
// delete fails. The file is still on disk; leaving pending_delete would
// claim otherwise.
func (s *AuditLogService) FailIntent(id uint) error {
	result := s.db.Model(&db.AuditLogEntry{}).
		Where("id = ? AND action = ?", id, db.ActionPendingDelete).
		Update("action", db.ActionCancelled)
	if result.Error != nil {
		return fmt.Errorf("failed to fail pending delete audit: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("pending delete audit entry %d not found", id)
	}
	return nil
}

// auditKey is the hold identity of a dry-run audit entry.
func auditKey(e db.AuditLogEntry) string {
	var integrationID uint
	if e.IntegrationID != nil {
		integrationID = *e.IntegrationID
	}
	return db.HoldKey(e.DiskGroupID, integrationID, e.ExternalID)
}

// UpsertDryRun creates or updates a dry-run audit log entry.
// If an entry with the same hold identity and action=dry_delete already
// exists, it is updated. Otherwise, a new entry is created. The entry's Action
// field is forced to ActionDryDelete regardless of what the caller passes.
func (s *AuditLogService) UpsertDryRun(entry db.AuditLogEntry) error {
	entry.CreatedAt = time.Now().UTC()
	entry.Action = db.ActionDryDelete

	// Try to find an existing dry-run entry for the same media
	var existing db.AuditLogEntry
	err := s.db.Where(
		"disk_group_id IS ? AND integration_id IS ? AND external_id = ? AND action = ?",
		entry.DiskGroupID, entry.IntegrationID, entry.ExternalID, db.ActionDryDelete,
	).First(&existing).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("failed to look up dry-run audit entry: %w", err)
	}

	if err == nil {
		// Update existing entry
		return s.db.Model(&existing).Updates(map[string]any{
			"media_name":     entry.MediaName,
			"media_type":     entry.MediaType,
			"score_details":  entry.ScoreDetails,
			"size_bytes":     entry.SizeBytes,
			"score":          entry.Score,
			"trigger":        entry.Trigger,
			"dry_run_reason": entry.DryRunReason,
			"created_at":     entry.CreatedAt,
		}).Error
	}

	// Create new entry
	return s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error
}

// BulkUpsertDryRun creates or updates multiple dry-run audit log entries in a
// single transaction. Each entry is matched on (hold identity, action='dry_delete').
// Existing entries are updated; new entries are batch-created.
func (s *AuditLogService) BulkUpsertDryRun(entries []db.AuditLogEntry) error {
	if len(entries) == 0 {
		return nil
	}

	now := time.Now().UTC()

	return s.db.Transaction(func(tx *gorm.DB) error {
		// Step 1: Load all existing dry-run entries for the given media in one query.
		orConditions := tx.Where("1 = 0")
		for _, e := range entries {
			orConditions = orConditions.Or("disk_group_id IS ? AND integration_id IS ? AND external_id = ?", e.DiskGroupID, e.IntegrationID, e.ExternalID)
		}

		var existing []db.AuditLogEntry
		if err := tx.Where("action = ?", db.ActionDryDelete).Where(orConditions).Find(&existing).Error; err != nil {
			return fmt.Errorf("failed to load existing dry-run entries: %w", err)
		}

		// Build lookup map: hold identity → existing entry ID
		existingMap := make(map[string]uint, len(existing))
		for _, e := range existing {
			existingMap[auditKey(e)] = e.ID
		}

		// Step 2: Partition into creates and updates
		var toCreate []db.AuditLogEntry
		for _, entry := range entries {
			entry.Action = db.ActionDryDelete
			entry.CreatedAt = now
			key := auditKey(entry)

			if id, exists := existingMap[key]; exists {
				// Update existing entry
				if err := tx.Model(&db.AuditLogEntry{}).Where("id = ?", id).Updates(map[string]any{
					"media_name":     entry.MediaName,
					"media_type":     entry.MediaType,
					"score_details":  entry.ScoreDetails,
					"size_bytes":     entry.SizeBytes,
					"score":          entry.Score,
					"trigger":        entry.Trigger,
					"dry_run_reason": entry.DryRunReason,
					"created_at":     now,
				}).Error; err != nil {
					return fmt.Errorf("failed to update dry-run entry %q: %w", entry.MediaName, err)
				}
			} else {
				toCreate = append(toCreate, entry)
			}
		}

		// Step 3: Batch insert new entries
		if len(toCreate) > 0 {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(toCreate, 100).Error; err != nil {
				return fmt.Errorf("failed to batch create dry-run entries: %w", err)
			}
		}

		return nil
	})
}

// ListRecent returns the most recent N audit log entries, ordered newest first.
func (s *AuditLogService) ListRecent(limit int) ([]db.AuditLogEntry, error) {
	logs := make([]db.AuditLogEntry, 0, limit)
	if err := s.db.Order("created_at desc").Limit(limit).Find(&logs).Error; err != nil {
		return nil, fmt.Errorf("failed to fetch recent audit logs: %w", err)
	}
	return logs, nil
}

// ListGrouped returns audit log entries grouped by show title for TV content.
// Seasons and episodes with the same show title are grouped together; all other
// media types are returned as standalone entries.
func (s *AuditLogService) ListGrouped(limit int) ([]GroupedAuditResult, error) {
	logs := make([]db.AuditLogEntry, 0)
	if err := s.db.Order("created_at desc").Limit(limit).Find(&logs).Error; err != nil {
		return nil, fmt.Errorf("failed to fetch audit logs: %w", err)
	}

	groups := make(map[string]*AuditGroup)
	standalone := make([]db.AuditLogEntry, 0)
	var orderedGroupKeys []string

	for _, log := range logs {
		if log.MediaType == "season" || log.MediaType == "episode" {
			showTitle := log.MediaName
			if idx := strings.Index(log.MediaName, " - Season"); idx > 0 {
				showTitle = log.MediaName[:idx]
			} else if idx := strings.Index(log.MediaName, " - S"); idx > 0 {
				showTitle = log.MediaName[:idx]
			}

			if grp, ok := groups[showTitle]; ok {
				grp.Children = append(grp.Children, log)
				grp.TotalSize += log.SizeBytes
			} else {
				groups[showTitle] = &AuditGroup{
					ShowTitle: showTitle,
					Children:  []db.AuditLogEntry{log},
					TotalSize: log.SizeBytes,
					Action:    log.Action,
					CreatedAt: log.CreatedAt.Format(time.RFC3339),
				}
				orderedGroupKeys = append(orderedGroupKeys, showTitle)
			}
		} else {
			standalone = append(standalone, log)
		}
	}

	result := make([]GroupedAuditResult, 0, len(orderedGroupKeys)+len(standalone))
	for _, key := range orderedGroupKeys {
		grp := groups[key]
		result = append(result, GroupedAuditResult{Type: "group", Group: grp})
	}
	for _, log := range standalone {
		entry := log
		result = append(result, GroupedAuditResult{Type: "single", Entry: &entry})
	}

	return result, nil
}

// ListPaginated returns a paginated, searchable, sortable list of audit log entries.
func (s *AuditLogService) ListPaginated(params AuditListParams) (*AuditListResult, error) {
	query := s.db.Model(&db.AuditLogEntry{})

	if params.Search != "" {
		query = query.Where("media_name LIKE ?", "%"+params.Search+"%")
	}

	if params.Action != "" {
		query = query.Where("action = ?", params.Action)
	}

	allowedSortColumns := map[string]string{
		"created_at": "created_at",
		"media_name": "media_name",
		"size_bytes": "size_bytes",
		"action":     "action",
	}
	sortBy := "created_at"
	if col, ok := allowedSortColumns[params.SortBy]; ok {
		sortBy = col
	}
	sortDir := "desc"
	if params.SortDir == "asc" || params.SortDir == "desc" {
		sortDir = params.SortDir
	}
	orderClause := sortBy + " " + sortDir

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, fmt.Errorf("failed to count audit logs: %w", err)
	}

	logs := make([]db.AuditLogEntry, 0)
	if err := query.Order(orderClause).Limit(params.Limit).Offset(params.Offset).Find(&logs).Error; err != nil {
		return nil, fmt.Errorf("failed to fetch audit logs: %w", err)
	}

	return &AuditListResult{
		Data:   logs,
		Total:  total,
		Limit:  params.Limit,
		Offset: params.Offset,
	}, nil
}

// PruneOlderThan deletes audit log entries older than the given duration.
// Returns the number of entries deleted.
func (s *AuditLogService) PruneOlderThan(retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil // 0 = keep forever
	}

	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	result := s.db.Where("created_at < ?", cutoff).Delete(&db.AuditLogEntry{})
	if result.Error != nil {
		return 0, fmt.Errorf("failed to prune audit log: %w", result.Error)
	}
	return result.RowsAffected, nil
}
