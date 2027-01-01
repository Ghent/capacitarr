// Package deletion owns live and dry-run deletion: intake, queue, worker, and execution.
package deletion

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"capacitarr/internal/db"
	"capacitarr/internal/engine"
	"capacitarr/internal/events"
	"capacitarr/internal/integrations"
)

// deleteJob describes a media item to be deleted.
type deleteJob struct {
	Client             integrations.MediaDeleter
	Item               integrations.MediaItem
	Score              float64
	Factors            []engine.ScoreFactor
	Trigger            string // "engine", "user", "approval"
	RunStatsID         uint   // Engine run stats row to increment Deleted counter
	DiskGroupID        *uint  // Disk group that triggered this deletion (nil for user-initiated deletes)
	ForceDryRun        bool   // When true, skip actual deletion even if DeletionsEnabled=true
	ApprovalEntryID    uint   // Non-zero if this job originated from an approval queue item
	SunsetQueueItemID  uint   // Non-zero if this job originated from a sunset queue item; cleaned up after successful deletion
	CollectionGroup    string // Non-empty if this job is part of a collection deletion (e.g., "Sonic the Hedgehog Collection")
	EnqueuedMode       string // Execution mode when this job was enqueued (defense-in-depth: processJob cancels if mode changed)
	AddImportExclusion bool   // When true, tell the *arr server to add the item to its import exclusion list on delete
}

// key is the job's hold identity. Title and type are display fields only.
func (j deleteJob) key() string {
	return db.HoldKey(j.DiskGroupID, j.Item.IntegrationID, j.Item.ExternalID)
}

// DeleteJobSummary is a serialisable snapshot of a queued deletion job,
// suitable for API responses. It deliberately excludes the Integration
// client to avoid exposing internal state.
type DeleteJobSummary struct {
	MediaName       string  `json:"mediaName"`
	MediaType       string  `json:"mediaType"`
	SizeBytes       int64   `json:"sizeBytes"`
	IntegrationID   uint    `json:"integrationId"`
	ExternalID      string  `json:"externalId"`
	Score           float64 `json:"score"`
	PosterURL       string  `json:"posterUrl,omitempty"`
	CollectionGroup string  `json:"collectionGroup,omitempty"`
	DiskGroupID     *uint   `json:"diskGroupId,omitempty"`
}

// DeletionService manages the background deletion worker and queue.
//
// Grace period: When items enter the queue, a configurable grace period timer
// starts (default 30 seconds). The timer resets on any queue mutation
// (additions or cancellations). When the timer expires, all queued items are
// processed with rate limiting. Items added during processing are queued
// normally but do not restart the grace period until the current batch
// completes and a new item arrives.
//
//nolint:revive // existing type name; package split is not a rename
type DeletionService struct {
	bus              *events.EventBus
	auditLog         deletionAuditor
	settings         SettingsReader
	engine           EngineStatsWriter
	metrics          DeletionStatsWriter
	approvalReturner ApprovalReturner
	approvalSnoozer  ApprovalSnoozer
	diskGroups       DiskGroupModeReader
	diskGroupsFull   DiskGroupResolver
	clients          ClientResolver
	sunsetCleaner    SunsetQueueCleaner
	sunsetHolds      SunsetHoldCreator
	protection       ProtectionChecker
	rateLimiter      *rate.Limiter
	testGraceDelay   *time.Duration // tests only; overrides preference-based grace
	checkInterval    time.Duration  // tests only; see integrations.DeleteOptions
	stallTimeout     time.Duration  // tests only; see integrations.DeleteOptions
	done             chan struct{}

	// Observable state
	currentlyDeleting atomic.Pointer[integrations.MediaItem] // nil if idle
	processed         atomic.Int64
	failed            atomic.Int64

	// Batch tracking — per engine cycle. Set by the poller via SignalBatchSize(),
	// incremented by processJob(). When batchProcessed reaches batchExpected,
	// DeletionBatchCompleteEvent is published.
	batchExpected  atomic.Int64
	batchProcessed atomic.Int64
	batchSucceeded atomic.Int64
	batchFailed    atomic.Int64

	// Cancellation skip-list. Items are added via CancelDeletion() and
	// checked in processJob(). The map key is deleteJob.key() and the value is
	// a cancelCause.
	cancelled sync.Map

	// Parallel tracking slice — holds queued items so callers can list and
	// inspect the queue (Go channels don't support peeking). Also serves as
	// the pending-jobs store for the grace-period-aware worker.
	queuedMu    sync.Mutex
	queuedItems []deleteJob          // full jobs (worker reads from here after grace period)
	inFlight    map[string]deleteJob // dequeued jobs not yet finished by processJob; guarded by queuedMu
	started     string               // key of the job whose media is being deleted right now, or empty; guarded by queuedMu
	startedHold uint                 // its sunset hold, or 0; guarded by queuedMu
	stuck       map[uint]stuckJob    // jobs that no app has confirmed, by db.StuckDeletion ID; guarded by queuedMu

	// Grace period state
	graceTimerMu  sync.Mutex
	graceTimer    *time.Timer
	graceDeadline time.Time          // absolute time when grace period expires
	graceActive   atomic.Bool        // true while grace period is running
	processing    atomic.Bool        // true while the worker is draining the queue
	notify        chan struct{}      // signals the worker that something happened
	stopCh        chan struct{}      // closed when Stop() is called
	stopCtx       context.Context    // cancelled when Stop() is called; passed to rate limiter
	stopCancel    context.CancelFunc // cancels stopCtx

	// Count of successful live deletes whose result could not be written
	// to the audit log. The entry from before the delete remains.
	auditPostDeleteFailures atomic.Uint64

	// Count of failed live deletes whose result could not be written to
	// the audit log. The entry from before the delete remains.
	auditFailIntentFailures atomic.Uint64

	// Count of enqueue attempts rejected because the in-memory queue is full.
	queueFullRejections atomic.Uint64
	queueFullSignaled   atomic.Bool
}

// ---------------------------------------------------------------------------
// Interfaces — defined here to avoid import cycles between services.
// ---------------------------------------------------------------------------

// SettingsReader provides read access to application preferences and scoring factor weights.
type SettingsReader interface {
	GetPreferences() (db.PreferenceSet, error)
	GetWeightMap() (map[string]int, error)
}

// EngineStatsWriter provides write access to engine run stats.
type EngineStatsWriter interface {
	IncrementDeletedStats(runStatsID uint, sizeBytes int64) error
}

// DeletionStatsWriter provides write access to lifetime deletion stats.
//
//nolint:revive // existing type name; package split is not a rename
type DeletionStatsWriter interface {
	IncrementDeletionStats(sizeBytes int64) error
}

// ApprovalReturner allows the DeletionService to manage approval queue items
// after deletion without importing ApprovalService directly.
type ApprovalReturner interface {
	ReturnToPending(entryID uint) error
	RemoveEntry(entryID uint) error
}

// ApprovalSnoozer allows the DeletionService to create snoozed entries in the
// approval queue without importing ApprovalService directly.
type ApprovalSnoozer interface {
	CreateSnoozedEntry(mediaName, mediaType string, integrationID uint, externalID string, diskGroupID *uint, snoozeDurationHours int) (*time.Time, error)
}

// DiskGroupModeReader allows the DeletionService to look up the per-disk-group
// execution mode. Used by the mode-change safety check so it compares against
// the actual group mode rather than the global default.
type DiskGroupModeReader interface {
	GetByID(id uint) (*db.DiskGroup, error)
}

// DiskGroupResolver extends DiskGroupModeReader with item-based lookups.
// Used by the intake layer to resolve the disk group a manual delete belongs to.
type DiskGroupResolver interface {
	DiskGroupModeReader
	StuckDeletionStore
	ResolveForItem(integrationID uint, externalID string) (*db.DiskGroup, error)
}

// StuckDeletionStore keeps the deletions that no app has confirmed. A disk group with
// one is paused.
type StuckDeletionStore interface {
	PauseForStuckDeletion(stuck db.StuckDeletion) (id uint)
	ListStuckDeletions() []db.StuckDeletion
	EndStuckDeletion(stuck db.StuckDeletion)
}

// ErrIntegrationNotFound means that the integration of an item was removed.
var ErrIntegrationNotFound = errors.New("integration not found")

// ClientResolver creates a MediaDeleter and retrieves config from an integration ID.
// Decouples DeletionService from integration factory internals.
type ClientResolver interface {
	GetDeleter(integrationID uint) (integrations.MediaDeleter, error)
	GetIntegrationConfig(integrationID uint) (*db.IntegrationConfig, error)
}

// SunsetQueueCleaner allows the DeletionService to close the sunset lifecycle.
// RemoveCompleted is the live-delete path. UnclaimExpired is the path for a
// simulated, failed, or released deletion, which must not consume the hold.
// CancelHolds is the path for a cancelled deletion: it removes the holds and
// restores labels and posters. IsClaimed reports whether a hold still exists and
// is handed to the DeletionService.
type SunsetQueueCleaner interface {
	RemoveCompleted(id uint) error
	UnclaimExpired(id uint) error
	CancelHolds(ids []uint) error
	IsClaimed(id uint) (bool, error)
}

// SunsetHoldCreator creates a user-initiated sunset hold. No-op if the
// identity is already held. Optional on DeletionDeps — QueueManual skips
// sunset routing when nil.
type SunsetHoldCreator interface {
	QueueUserHold(item db.SunsetQueueItem) (created bool, err error)
}

// Protection says why a rule protects an item.
type Protection struct {
	Reason  string
	Factors []engine.ScoreFactor
}

// ProtectionChecker checks an item against the current rules. It returns nil if no rule
// protects the item, and an error if that cannot be determined.
type ProtectionChecker interface {
	FindProtection(integrationID uint, externalID, collectionGroup string) (*Protection, error)
}

// deletionAuditor is the audit-log surface used by live and dry-run deletes.
// *AuditLogService implements it; tests inject a stub to simulate write failures.
type deletionAuditor interface {
	Create(entry db.AuditLogEntry) error
	LogSent(entry db.AuditLogEntry) (uint, error)
	LogDeleted(id uint) error
	LogFailed(id uint) error
}

// ---------------------------------------------------------------------------
// DeletionDeps groups cross-service dependencies for DeletionService.
// Replaces the 7-param SetDependencies signature for readability.
// ---------------------------------------------------------------------------

// DeletionDeps holds all lazily-injected dependencies for DeletionService.
//
//nolint:revive // existing type name; package split is not a rename
type DeletionDeps struct {
	Settings      SettingsReader
	Engine        EngineStatsWriter
	Metrics       DeletionStatsWriter
	Approval      ApprovalReturner
	Snoozer       ApprovalSnoozer
	DiskGroups    DiskGroupResolver
	Clients       ClientResolver
	SunsetCleaner SunsetQueueCleaner
	SunsetHolds   SunsetHoldCreator
	Protection    ProtectionChecker
}

// ---------------------------------------------------------------------------
// Constructor and lifecycle
// ---------------------------------------------------------------------------

// NewDeletionService creates a new DeletionService.
// The settings, engine, and metrics dependencies are injected via SetDependencies()
// after registry construction to avoid circular initialization.
func NewDeletionService(bus *events.EventBus, auditLog deletionAuditor) *DeletionService {
	ctx, cancel := context.WithCancel(context.Background())
	return &DeletionService{
		bus:         bus,
		auditLog:    auditLog,
		rateLimiter: rate.NewLimiter(rate.Every(3*time.Second), 1),
		done:        make(chan struct{}),
		notify:      make(chan struct{}, 1),
		stopCh:      make(chan struct{}),
		stopCtx:     ctx,
		stopCancel:  cancel,
		inFlight:    make(map[string]deleteJob),
		stuck:       make(map[uint]stuckJob),
	}
}

// SetTestPace replaces the production 3s rate limiter and preference-based
// grace delay. Production callers must not use this — NewDeletionService
// keeps the 3s limiter and getGraceDelay() still defaults to 30s.
func (s *DeletionService) SetTestPace(limiter *rate.Limiter, grace time.Duration) {
	if limiter != nil {
		s.rateLimiter = limiter
	}
	s.testGraceDelay = &grace
}

// SetTestDeleteWait replaces how often, and how long without progress, the service
// waits for an app that does not answer.
func (s *DeletionService) SetTestDeleteWait(checkInterval, stallTimeout time.Duration) {
	s.checkInterval, s.stallTimeout = checkInterval, stallTimeout
}

// Wired returns true when all lazily-injected dependencies are non-nil.
// Used by Registry.Validate() to catch missing wiring at startup.
func (s *DeletionService) Wired() bool {
	return s.settings != nil && s.engine != nil && s.metrics != nil &&
		s.approvalReturner != nil && s.approvalSnoozer != nil &&
		s.diskGroups != nil && s.diskGroupsFull != nil &&
		s.clients != nil && s.sunsetCleaner != nil && s.protection != nil
}

// SetDependencies wires cross-service dependencies that cannot be injected
// at construction time due to circular initialization in the registry.
func (s *DeletionService) SetDependencies(deps DeletionDeps) {
	s.settings = deps.Settings
	s.engine = deps.Engine
	s.metrics = deps.Metrics
	s.approvalReturner = deps.Approval
	s.approvalSnoozer = deps.Snoozer
	s.diskGroups = deps.DiskGroups
	s.diskGroupsFull = deps.DiskGroups
	s.clients = deps.Clients
	s.sunsetCleaner = deps.SunsetCleaner
	s.sunsetHolds = deps.SunsetHolds
	s.protection = deps.Protection
}

// Start begins the background deletion worker. Panics if SetDependencies()
// has not been called — catches misuse in tests that construct a
// DeletionService directly without the registry.
func (s *DeletionService) Start() {
	if !s.Wired() {
		panic("DeletionService.Start() called before SetDependencies()")
	}
	go s.worker()
}

// Stop signals the worker to finish and waits for completion. Queued jobs are
// released, not deleted, and a running deletion is not waited for.
// The context cancellation ensures the rate limiter returns immediately
// instead of blocking for up to 3s per remaining queued item.
func (s *DeletionService) Stop() {
	close(s.stopCh)
	s.stopCancel()
	<-s.done
}

// ---------------------------------------------------------------------------
// Observable state
// ---------------------------------------------------------------------------

// CurrentlyDeleting returns the name of the item currently being deleted, or empty string.
func (s *DeletionService) CurrentlyDeleting() string {
	item := s.currentlyDeleting.Load()
	if item == nil {
		return ""
	}
	return item.Title
}

// IsDeleting reports whether this item is currently being deleted. Titles are not
// unique, so CurrentlyDeleting is only for display.
func (s *DeletionService) IsDeleting(integrationID uint, externalID string) bool {
	item := s.currentlyDeleting.Load()
	return item != nil && item.IntegrationID == integrationID && item.ExternalID == externalID
}

// Processed returns the total number of items processed (deleted or dry-deleted).
func (s *DeletionService) Processed() int64 {
	return s.processed.Load()
}

// Failed returns the total number of failed deletion attempts.
func (s *DeletionService) Failed() int64 {
	return s.failed.Load()
}

// AuditPostDeleteFailures returns how many successful live deletes could
// not flip their pending_delete row to deleted.
func (s *DeletionService) AuditPostDeleteFailures() uint64 {
	return s.auditPostDeleteFailures.Load()
}

// AuditFailIntentFailures returns how many failed live deletes could not
// flip their pending_delete row to cancelled.
func (s *DeletionService) AuditFailIntentFailures() uint64 {
	return s.auditFailIntentFailures.Load()
}

// QueueFullRejections returns how many enqueue attempts were rejected
// because the in-memory deletion queue was at its cap.
func (s *DeletionService) QueueFullRejections() uint64 {
	return s.queueFullRejections.Load()
}
