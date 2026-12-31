// Shared constants for the Capacitarr frontend.
// These mirror the backend constants in internal/db/models.go and must be kept in sync.

// Execution modes — used in DiskGroup.mode and PreferenceSet.defaultDiskGroupMode.
export const MODE_AUTO = 'auto' as const;
export const MODE_DRY_RUN = 'dry-run' as const;
export const MODE_APPROVAL = 'approval' as const;
export const MODE_SUNSET = 'sunset' as const;

// Tiebreaker methods — used in PreferenceSet.tiebreakerMethod field.
export const TIEBREAKER_SIZE_DESC = 'size_desc' as const;

// ---------------------------------------------------------------------------
// SSE event types — centralized to prevent typo-induced silent failures.
// constants.test.ts compares them with backend/internal/events.
// ---------------------------------------------------------------------------

// Deletion events
export const EVENT_DELETION_SUCCESS = 'deletion_success' as const;
export const EVENT_DELETION_DRY_RUN = 'deletion_dry_run' as const;
export const EVENT_DELETION_PROGRESS = 'deletion_progress' as const;
export const EVENT_DELETION_QUEUED = 'deletion_queued' as const;
export const EVENT_DELETION_FAILED = 'deletion_failed' as const;
export const EVENT_DELETION_CANCELLED = 'deletion_cancelled' as const;
export const EVENT_DELETION_BATCH_COMPLETE = 'deletion_batch_complete' as const;
export const EVENT_DELETIONS_IDLE = 'deletions_idle' as const;
export const EVENT_DELETION_STUCK = 'deletion_stuck' as const;
export const EVENT_ITEM_NOT_REMOVED = 'item_not_removed' as const;
export const EVENT_DELETION_GRACE_PERIOD = 'deletion_grace_period' as const;
export const EVENT_DELETION_QUEUE_FULL = 'deletion_queue_full' as const;

// Approval events
export const EVENT_APPROVAL_APPROVED = 'approval_approved' as const;
export const EVENT_APPROVAL_REJECTED = 'approval_rejected' as const;
export const EVENT_APPROVAL_DISMISSED = 'approval_dismissed' as const;
export const EVENT_APPROVAL_UNSNOOZED = 'approval_unsnoozed' as const;
export const EVENT_APPROVAL_BULK_UNSNOOZED = 'approval_bulk_unsnoozed' as const;
export const EVENT_APPROVAL_QUEUE_CLEARED = 'approval_queue_cleared' as const;
export const EVENT_APPROVAL_ORPHANS_RECOVERED = 'approval_orphans_recovered' as const;
export const EVENT_APPROVAL_RETURNED_TO_PENDING = 'approval_returned_to_pending' as const;
export const EVENT_APPROVAL_QUEUE_RECONCILED = 'approval_queue_reconciled' as const;

// Engine events
export const EVENT_ENGINE_START = 'engine_start' as const;
export const EVENT_ENGINE_COMPLETE = 'engine_complete' as const;
export const EVENT_ENGINE_ERROR = 'engine_error' as const;
export const EVENT_ENRICHMENT_COMPLETE = 'enrichment_complete' as const;

// Integration events
export const EVENT_INTEGRATION_ADDED = 'integration_added' as const;
export const EVENT_INTEGRATION_UPDATED = 'integration_updated' as const;
export const EVENT_INTEGRATION_REMOVED = 'integration_removed' as const;
export const EVENT_INTEGRATION_RECOVERED = 'integration_recovered' as const;
export const EVENT_INTEGRATION_RECOVERY_ATTEMPT = 'integration_recovery_attempt' as const;

// Disk group events
export const EVENT_MODE_CHANGED = 'mode_changed' as const;
export const EVENT_RECYCLE_BIN_ON = 'recycle_bin_on' as const;
export const EVENT_DATA_MISSING = 'data_missing' as const;
export const EVENT_DISK_GROUP_RESUMED = 'disk_group_resumed' as const;
export const EVENT_DISK_GROUP_STALE = 'disk_group_stale' as const;
export const EVENT_DISK_GROUP_RESURRECTED = 'disk_group_resurrected' as const;
export const EVENT_DISK_GROUP_REAPED = 'disk_group_reaped' as const;

// Settings / system events
export const EVENT_SETTINGS_CHANGED = 'settings_changed' as const;
export const EVENT_SETTINGS_EXPORTED = 'settings_exported' as const;
export const EVENT_SETTINGS_IMPORTED = 'settings_imported' as const;
export const EVENT_DATA_RESET = 'data_reset' as const;
export const EVENT_DATABASE_BACKUP_COMPLETED = 'database_backup_completed' as const;
export const EVENT_DATABASE_BACKUP_FAILED = 'database_backup_failed' as const;
export const EVENT_ANALYTICS_UPDATED = 'analytics_updated' as const;
export const EVENT_PREVIEW_UPDATED = 'preview_updated' as const;
export const EVENT_PREVIEW_INVALIDATED = 'preview_invalidated' as const;

// Sunset events
export const EVENT_SUNSET_CREATED = 'sunset_created' as const;
export const EVENT_SUNSET_ESCALATED = 'sunset_escalated' as const;
export const EVENT_SUNSET_EXPIRED = 'sunset_expired' as const;
export const EVENT_SUNSET_SAVED = 'sunset_saved' as const;
export const EVENT_SUNSET_CANCELLED = 'sunset_cancelled' as const;
export const EVENT_SUNSET_RESCHEDULED = 'sunset_rescheduled' as const;
export const EVENT_SUNSET_SAVED_CLEANED = 'sunset_saved_cleaned' as const;
export const EVENT_SUNSET_MISCONFIGURED = 'sunset_misconfigured' as const;
export const EVENT_SUNSET_LABEL_APPLIED = 'sunset_label_applied' as const;
export const EVENT_SUNSET_LABEL_REMOVED = 'sunset_label_removed' as const;
export const EVENT_SUNSET_LABEL_FAILED = 'sunset_label_failed' as const;
export const EVENT_POSTER_OVERLAY_APPLIED = 'poster_overlay_applied' as const;
export const EVENT_POSTER_OVERLAY_RESTORED = 'poster_overlay_restored' as const;
export const EVENT_POSTER_OVERLAY_FAILED = 'poster_overlay_failed' as const;

// Auth / settings / rules / notifications (activity feed)
export const EVENT_MANUAL_RUN_TRIGGERED = 'manual_run_triggered' as const;
export const EVENT_THRESHOLD_CHANGED = 'threshold_changed' as const;
export const EVENT_DISK_CHOICE_NEEDED = 'disk_choice_needed' as const;
export const EVENT_DISK_CHOICES_SAVED = 'disk_choices_saved' as const;
export const EVENT_LOGIN = 'login' as const;
export const EVENT_PASSWORD_CHANGED = 'password_changed' as const;
export const EVENT_USERNAME_CHANGED = 'username_changed' as const;
export const EVENT_API_KEY_GENERATED = 'api_key_generated' as const;
export const EVENT_INTEGRATION_TEST_FAILED = 'integration_test_failed' as const;
export const EVENT_THRESHOLD_BREACHED = 'threshold_breached' as const;
export const EVENT_TARGET_NOT_REACHED = 'target_not_reached' as const;
export const EVENT_UPDATE_AVAILABLE = 'update_available' as const;
export const EVENT_VERSION_CHECK = 'version_check' as const;
export const EVENT_RULE_CREATED = 'rule_created' as const;
export const EVENT_RULE_UPDATED = 'rule_updated' as const;
export const EVENT_RULE_DELETED = 'rule_deleted' as const;
export const EVENT_NOTIFICATION_CHANNEL_ADDED = 'notification_channel_added' as const;
export const EVENT_NOTIFICATION_CHANNEL_UPDATED = 'notification_channel_updated' as const;
export const EVENT_NOTIFICATION_CHANNEL_REMOVED = 'notification_channel_removed' as const;
export const EVENT_NOTIFICATION_SENT = 'notification_sent' as const;
export const EVENT_NOTIFICATION_DELIVERY_FAILED = 'notification_delivery_failed' as const;
export const EVENT_SERVER_STARTED = 'server_started' as const;
export const EVENT_REPLAY_GAP = 'replay_gap' as const;

/** Event types that the dashboard adds to the activity feed as they arrive. */
export const ACTIVITY_FEED_EVENT_TYPES = [
  EVENT_ENGINE_START,
  EVENT_ENGINE_COMPLETE,
  EVENT_ENGINE_ERROR,
  EVENT_MANUAL_RUN_TRIGGERED,
  EVENT_SETTINGS_CHANGED,
  EVENT_SETTINGS_EXPORTED,
  EVENT_SETTINGS_IMPORTED,
  EVENT_DATA_RESET,
  EVENT_DATABASE_BACKUP_COMPLETED,
  EVENT_DATABASE_BACKUP_FAILED,
  EVENT_THRESHOLD_CHANGED,
  EVENT_THRESHOLD_BREACHED,
  EVENT_TARGET_NOT_REACHED,
  EVENT_MODE_CHANGED,
  EVENT_DISK_CHOICE_NEEDED,
  EVENT_DISK_CHOICES_SAVED,
  EVENT_RECYCLE_BIN_ON,
  EVENT_DATA_MISSING,
  EVENT_DISK_GROUP_RESUMED,
  EVENT_DISK_GROUP_STALE,
  EVENT_DISK_GROUP_RESURRECTED,
  EVENT_DISK_GROUP_REAPED,
  EVENT_LOGIN,
  EVENT_PASSWORD_CHANGED,
  EVENT_USERNAME_CHANGED,
  EVENT_API_KEY_GENERATED,
  EVENT_INTEGRATION_ADDED,
  EVENT_INTEGRATION_UPDATED,
  EVENT_INTEGRATION_REMOVED,
  EVENT_INTEGRATION_TEST_FAILED,
  EVENT_INTEGRATION_RECOVERED,
  EVENT_INTEGRATION_RECOVERY_ATTEMPT,
  EVENT_APPROVAL_APPROVED,
  EVENT_APPROVAL_REJECTED,
  EVENT_APPROVAL_DISMISSED,
  EVENT_APPROVAL_UNSNOOZED,
  EVENT_APPROVAL_BULK_UNSNOOZED,
  EVENT_APPROVAL_QUEUE_CLEARED,
  EVENT_APPROVAL_QUEUE_RECONCILED,
  EVENT_APPROVAL_ORPHANS_RECOVERED,
  EVENT_APPROVAL_RETURNED_TO_PENDING,
  EVENT_DELETION_QUEUED,
  EVENT_DELETION_QUEUE_FULL,
  EVENT_DELETION_PROGRESS,
  EVENT_DELETION_SUCCESS,
  EVENT_DELETION_FAILED,
  EVENT_DELETION_CANCELLED,
  EVENT_DELETION_DRY_RUN,
  EVENT_DELETION_BATCH_COMPLETE,
  EVENT_DELETION_STUCK,
  EVENT_ITEM_NOT_REMOVED,
  EVENT_SUNSET_CREATED,
  EVENT_SUNSET_ESCALATED,
  EVENT_SUNSET_EXPIRED,
  EVENT_SUNSET_SAVED,
  EVENT_SUNSET_SAVED_CLEANED,
  EVENT_SUNSET_CANCELLED,
  EVENT_SUNSET_RESCHEDULED,
  EVENT_SUNSET_MISCONFIGURED,
  EVENT_SUNSET_LABEL_APPLIED,
  EVENT_SUNSET_LABEL_REMOVED,
  EVENT_SUNSET_LABEL_FAILED,
  EVENT_POSTER_OVERLAY_APPLIED,
  EVENT_POSTER_OVERLAY_RESTORED,
  EVENT_POSTER_OVERLAY_FAILED,
  EVENT_RULE_CREATED,
  EVENT_RULE_UPDATED,
  EVENT_RULE_DELETED,
  EVENT_NOTIFICATION_CHANNEL_ADDED,
  EVENT_NOTIFICATION_CHANNEL_UPDATED,
  EVENT_NOTIFICATION_CHANNEL_REMOVED,
  EVENT_NOTIFICATION_SENT,
  EVENT_NOTIFICATION_DELIVERY_FAILED,
  EVENT_SERVER_STARTED,
  EVENT_UPDATE_AVAILABLE,
] as const;

/** Event types that only tell pages to refresh, so the live activity feed leaves them out. */
export const BACKGROUND_EVENT_TYPES = [
  EVENT_ANALYTICS_UPDATED,
  EVENT_PREVIEW_UPDATED,
  EVENT_PREVIEW_INVALIDATED,
  EVENT_ENRICHMENT_COMPLETE,
  EVENT_DELETION_GRACE_PERIOD,
  EVENT_DELETIONS_IDLE,
  EVENT_VERSION_CHECK,
] as const;
