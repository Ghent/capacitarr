package services

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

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

// Create appends a new audit log entry. Entries are never changed afterwards.
func (s *AuditLogService) Create(entry db.AuditLogEntry) error {
	entry.CreatedAt = time.Now().UTC()
	if err := s.save(&entry); err != nil {
		return fmt.Errorf("failed to create audit log entry: %w", err)
	}
	return nil
}

// save writes a new entry. The user may have removed the app while the item was queued,
// and the database refuses an entry that refers to a missing app. The entry is then
// saved without it. The entries that the app already had lost it too.
func (s *AuditLogService) save(entry *db.AuditLogEntry) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if entry.IntegrationID != nil {
			var apps int64
			if err := tx.Model(&db.IntegrationConfig{}).Where("id = ?", *entry.IntegrationID).Count(&apps).Error; err != nil {
				return err
			}
			if apps == 0 {
				entry.IntegrationID = nil
			}
		}
		return tx.Create(entry).Error
	})
}

// LogSent records that an item is sent for deletion, before the live *arr delete.
// Retries on transient write errors. Callers must not delete media if this
// returns an error (fail closed).
func (s *AuditLogService) LogSent(entry db.AuditLogEntry) (uint, error) {
	entry.Action = db.ActionPendingDelete
	var err error
	for attempt := 1; attempt <= auditIntentWriteAttempts; attempt++ {
		entry.CreatedAt = time.Now().UTC()
		err = s.save(&entry)
		if err == nil {
			return entry.ID, nil
		}
		slog.Warn("Pending delete audit write failed",
			"component", "services", "attempt", attempt, "error", err)
		entry.ID = 0
	}
	return 0, fmt.Errorf("failed to create pending delete audit after %d attempts: %w", auditIntentWriteAttempts, err)
}

// LogDeleted records that a deletion logged by LogSent succeeded.
func (s *AuditLogService) LogDeleted(sentID uint) error {
	return s.logResult(sentID, db.ActionDeleted)
}

// LogFailed records that a deletion logged by LogSent failed.
func (s *AuditLogService) LogFailed(sentID uint) error {
	return s.logResult(sentID, db.ActionFailed)
}

// logResult appends a copy of the sent entry with the result. It reads the entry
// again, because the disk group or integration may have been removed meanwhile.
// A successful deletion is also recorded for the dashboard chart.
func (s *AuditLogService) logResult(sentID uint, action string) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var entry db.AuditLogEntry
		if err := tx.First(&entry, sentID).Error; err != nil {
			return err
		}
		entry.ID, entry.Action, entry.CreatedAt = 0, action, time.Now().UTC()
		if err := tx.Create(&entry).Error; err != nil {
			return err
		}
		if action != db.ActionDeleted || entry.DiskGroupID == nil {
			return nil
		}
		return tx.Create(&db.DeletionRecord{
			DiskGroupID: *entry.DiskGroupID, SizeBytes: entry.SizeBytes, DeletedAt: entry.CreatedAt,
		}).Error
	})
	if err != nil {
		return fmt.Errorf("log the result %q of deletion %d: %w", action, sentID, err)
	}
	return nil
}

// ListRecent returns the most recent N audit log entries, ordered newest first.
func (s *AuditLogService) ListRecent(limit int) ([]db.AuditLogEntry, error) {
	logs := make([]db.AuditLogEntry, 0, limit)
	if err := s.db.Order("created_at desc").Limit(limit).Find(&logs).Error; err != nil {
		return nil, fmt.Errorf("failed to fetch recent audit logs: %w", err)
	}
	return logs, nil
}

// auditShow identifies the show of an entry. Titles are not unique, so the title is
// only used if the entry has no app or ID, because it is from before v4.2.2 or its app
// was removed.
type auditShow struct {
	integrationID uint
	showID        string
	title         string
}

func showOf(entry db.AuditLogEntry, title string) auditShow {
	if entry.IntegrationID == nil || entry.ExternalID == "" {
		return auditShow{title: title}
	}
	// The ID of a season is "<show ID>-s<number>".
	showID, _, _ := strings.Cut(entry.ExternalID, "-s")
	return auditShow{integrationID: *entry.IntegrationID, showID: showID}
}

// ListGrouped returns audit log entries grouped by show for TV content. The seasons
// and episodes of a show are grouped together; all other media types are returned as
// standalone entries.
func (s *AuditLogService) ListGrouped(limit int) ([]GroupedAuditResult, error) {
	logs := make([]db.AuditLogEntry, 0)
	if err := s.db.Order("created_at desc").Limit(limit).Find(&logs).Error; err != nil {
		return nil, fmt.Errorf("failed to fetch audit logs: %w", err)
	}

	groups := make(map[auditShow]*AuditGroup)
	standalone := make([]db.AuditLogEntry, 0)
	var orderedGroupKeys []auditShow

	for _, log := range logs {
		if log.MediaType == "season" || log.MediaType == "episode" {
			showTitle := log.MediaName
			if idx := strings.Index(log.MediaName, " - Season"); idx > 0 {
				showTitle = log.MediaName[:idx]
			} else if idx := strings.Index(log.MediaName, " - S"); idx > 0 {
				showTitle = log.MediaName[:idx]
			}

			show := showOf(log, showTitle)
			if grp, ok := groups[show]; ok {
				grp.Children = append(grp.Children, log)
				grp.TotalSize += freedBytes(log)
			} else {
				groups[show] = &AuditGroup{
					ShowTitle: showTitle,
					Children:  []db.AuditLogEntry{log},
					TotalSize: freedBytes(log),
					Action:    log.Action,
					CreatedAt: log.CreatedAt.Format(time.RFC3339),
				}
				orderedGroupKeys = append(orderedGroupKeys, show)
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

// freedBytes is what an entry freed. A deletion has several entries of the same size.
func freedBytes(entry db.AuditLogEntry) int64 {
	if entry.Action != db.ActionDeleted {
		return 0
	}
	return entry.SizeBytes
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
	orderClause := sortBy + " " + sortDir + ", id " + sortDir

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
