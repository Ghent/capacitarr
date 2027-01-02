package integrations

import (
	"slices"
	"time"
)

// IntegrationType represents the type of service integration
type IntegrationType string

const (
	// IntegrationTypePlex identifies a Plex Media Server integration.
	IntegrationTypePlex IntegrationType = "plex"
	// IntegrationTypeSonarr identifies a Sonarr (TV series) integration.
	IntegrationTypeSonarr IntegrationType = "sonarr"
	// IntegrationTypeRadarr identifies a Radarr (movies) integration.
	IntegrationTypeRadarr IntegrationType = "radarr"
	// IntegrationTypeTautulli identifies a Tautulli (Plex analytics) integration.
	IntegrationTypeTautulli IntegrationType = "tautulli"
	// IntegrationTypeSeerr identifies a Seerr (media requests) integration.
	// Compatible with Overseerr, Jellyseerr, and Seerr instances.
	IntegrationTypeSeerr IntegrationType = "seerr"
	// IntegrationTypeLidarr identifies a Lidarr (music) integration.
	IntegrationTypeLidarr IntegrationType = "lidarr"
	// IntegrationTypeReadarr identifies a Readarr (books) integration.
	IntegrationTypeReadarr IntegrationType = "readarr"
	// IntegrationTypeJellyfin identifies a Jellyfin media server integration.
	IntegrationTypeJellyfin IntegrationType = "jellyfin"
	// IntegrationTypeEmby identifies an Emby media server integration.
	IntegrationTypeEmby IntegrationType = "emby"
	// IntegrationTypeJellystat identifies a Jellystat (Jellyfin analytics) integration.
	// Jellystat is to Jellyfin what Tautulli is to Plex — an analytics supplement
	// that provides richer watch history, per-user stats, and activity tracking.
	IntegrationTypeJellystat IntegrationType = "jellystat"
	// IntegrationTypeTracearr identifies a Tracearr (multi-server analytics) integration.
	// Tracearr is a unified alternative to Tautulli + Jellystat — it supports
	// Plex, Jellyfin, and Emby from a single instance.
	IntegrationTypeTracearr IntegrationType = "tracearr"
)

// ============================================================================
// Capability Interfaces (2.0)
//
// Each integration implements only the interfaces it supports. Client creation
// uses CreateClient() via the factory registry — no switch-statement wiring.
//
// IMPORTANT: Only *arr integrations implement MediaSource — enrichment sources
// (media servers, analytics, request managers) must NEVER provide media items
// into the evaluation pool. MediaSource implies the integration also implements
// MediaDeleter and DiskReporter (i.e., it authoritatively manages content).
//
// Sonarr, Radarr, Lidarr, Readarr: Connectable + MediaSource + DiskReporter + MediaDeleter + RuleValueFetcher
//                                  (Radarr also: CollectionProvider)
// Plex:                             Connectable + WatchDataProvider + WatchlistProvider + CollectionDataProvider + CollectionProvider + LabelDataProvider
// Tautulli:                         Connectable (enriches via TautulliEnricher, not WatchDataProvider)
// Seerr:                            Connectable + RequestProvider
// Jellyfin, Emby:                   Connectable + WatchDataProvider + WatchlistProvider + CollectionDataProvider + CollectionProvider + LabelDataProvider
// Jellystat:                        Connectable (enriches via JellystatEnricher, not WatchDataProvider)
// Tracearr:                         Connectable (enriches via TracearrEnricher, not WatchDataProvider)
// ============================================================================

// Connectable is implemented by any integration that can verify its connection.
type Connectable interface {
	TestConnection() error
}

// MediaSource is implemented by integrations that can list managed media items. With a
// *PartialMediaError, the returned items can be used, but some are left out.
type MediaSource interface {
	GetMediaItems() ([]MediaItem, error)
}

// DiskReporter is implemented by integrations that can report disk usage.
type DiskReporter interface {
	GetDiskSpace() ([]DiskSpace, error)
	GetRootFolders() ([]string, error)
}

// RecycleBinReporter is implemented by integrations that can move deleted files to a
// recycle bin, where they still take up space.
type RecycleBinReporter interface {
	// UsesRecycleBin reports whether the app has its recycle bin on.
	UsesRecycleBin() (bool, error)
}

// DeleteOptions carries per-call configuration for media deletion.
// Passed explicitly to DeleteMediaItem so the interface contract is clear
// about what behaviour is configurable.
type DeleteOptions struct {
	// AddImportExclusion tells the *arr server to add the deleted item to
	// the import exclusion list, preventing automatic re-addition by import
	// lists. The query parameter name varies by *arr app:
	//   Radarr/Readarr: addImportExclusion
	//   Sonarr/Lidarr:  addImportListExclusion
	AddImportExclusion bool

	// While an app deletes files, its list of files is checked at this interval.
	// If the list does not change for StallTimeout, the deletion counts as stuck.
	// Zero means the default.
	CheckInterval time.Duration
	StallTimeout  time.Duration
	// Cancel stops waiting for the app when it is closed. This does not stop the app.
	Cancel <-chan struct{}
}

// MediaDeleter is implemented by integrations that can delete media items.
// DeleteMediaItem returns when the files are gone, or one of the errors
// ErrDeletionStuck, ErrDeletionInterrupted and ErrItemNotRemoved. After any other
// error, the app did not delete everything and is not working on it anymore.
type MediaDeleter interface {
	DeleteMediaItem(item MediaItem, opts DeleteOptions) error
}

// WatchDataProvider is implemented by integrations that can supply bulk watch data.
// Returns a map keyed by TMDbKey for deterministic matching against *arr items.
// Implementations resolve any internal setup (e.g. admin user ID, TMDb ID
// extraction from ProviderIds/GUIDs) internally.
type WatchDataProvider interface {
	GetBulkWatchData() (map[TMDbKey]*WatchData, error)
}

// WatchData holds watch statistics for a single media item.
type WatchData struct {
	PlayCount  int
	LastPlayed *time.Time
	Users      []string   // Users who watched this item
	AddedAt    *time.Time // When the media was added to the library (from media server)
}

// RequestProvider is implemented by integrations that track media requests.
type RequestProvider interface {
	GetRequestedMedia() ([]MediaRequest, error)
}

// MediaRequest represents a user request for media content.
type MediaRequest struct {
	Key         TMDbKey
	RequestedBy string
}

// WatchlistProvider is implemented by integrations that can report watchlist/favorites.
// Returns a map keyed by TMDbKey for deterministic matching against *arr items.
type WatchlistProvider interface {
	GetWatchlistItems() (map[TMDbKey]bool, error)
}

// CollectionDataProvider is implemented by media server integrations (Plex,
// Jellyfin, Emby) that can report collection/box set memberships. The returned
// map holds the names of the collections that each item belongs to. This data feeds the CollectionEnricher to bridge media
// server collection info onto *arr items.
type CollectionDataProvider interface {
	GetCollectionMemberships() (map[TMDbKey][]string, error)
}

// CollectionNameFetcher is implemented by media server integrations that can
// return a list of collection names for use in rule value autocomplete.
// Satisfied by Plex, Jellyfin, and Emby clients.
type CollectionNameFetcher interface {
	GetCollectionNames() ([]string, error)
}

// LabelDataProvider is implemented by media server integrations (Plex,
// Jellyfin, Emby) that can report item-level labels/tags. The returned
// map holds the labels of each item.
// Plex calls these "Labels"; Jellyfin and Emby call them "Tags".
// This data feeds the LabelEnricher to bridge media server labels onto *arr items.
type LabelDataProvider interface {
	GetLabelMemberships() (map[TMDbKey][]string, error)
}

// LabelManager is implemented by media server integrations that can add and
// remove labels/tags on individual media items. Used by SunsetService to
// apply/remove the sunset label when items enter/leave the sunset queue.
//
// itemID is the media server's native identifier for the item:
//   - Plex: ratingKey (string)
//   - Jellyfin/Emby: item ID (string)
type LabelManager interface {
	AddLabel(itemID string, label string) error
	RemoveLabel(itemID string, label string) error
}

// PosterManager is implemented by media server integrations that can
// download, upload, and restore poster images on individual media items.
// Used by PosterOverlayService to apply/restore countdown overlay posters.
//
// itemID is the media server's native identifier for the item:
//   - Plex: ratingKey (string)
//   - Jellyfin/Emby: item ID (string)
type PosterManager interface {
	// GetPosterImage downloads the current primary poster for an item.
	GetPosterImage(itemID string) (imageData []byte, contentType string, err error)
	// UploadPosterImage uploads a new primary poster for an item.
	UploadPosterImage(itemID string, imageData []byte, contentType string) error
	// RestorePosterImage removes any custom poster, reverting to the default
	// (e.g., TMDb-sourced) poster. Implementation varies by media server.
	RestorePosterImage(itemID string) error
}

// LabelNameFetcher is implemented by media server integrations that can
// return a list of label/tag names for use in rule value autocomplete.
// Satisfied by Plex, Jellyfin, and Emby clients.
type LabelNameFetcher interface {
	GetLabelNames() ([]string, error)
}

// CollectionResolver is implemented by integrations that can resolve which
// other items share a collection with a given item. When collection deletion
// is enabled on an integration, the poller calls this to expand a single
// deletion candidate into all members of its collection.
type CollectionResolver interface {
	// ResolveCollectionMembers returns all items in the same collection(s) as
	// the given item, INCLUDING the item itself. Returns nil/empty if the item
	// has no collection membership or collection deletion is not applicable.
	ResolveCollectionMembers(item MediaItem) ([]MediaItem, error)
}

// NativeIDSearcher can search for a media item's native ID by TMDb ID.
// Uses title to narrow the search space, then verifies the TMDb ID in the
// response metadata. Implemented by PlexClient, JellyfinClient, EmbyClient.
type NativeIDSearcher interface {
	SearchByTMDbID(title string, key TMDbKey) (string, error)
}

// DiskSpace represents disk usage reported by a service
type DiskSpace struct {
	Path       string `json:"path"`
	TotalBytes int64  `json:"totalBytes"`
	FreeBytes  int64  `json:"freeBytes"`
}

// MediaItem represents a single media item from any service
type MediaItem struct {
	// Core identity
	ExternalID    string    `json:"externalId"`    // ID from the source service
	IntegrationID uint      `json:"integrationId"` // FK to IntegrationConfig
	Type          MediaType `json:"type"`          // movie, show, season, episode, artist, book
	Title         string    `json:"title"`
	Year          int       `json:"year,omitempty"`
	SizeBytes     int64     `json:"sizeBytes"`
	Path          string    `json:"path"`                // File path on disk
	PosterURL     string    `json:"posterUrl,omitempty"` // Poster image URL (from *arr's images array, coverType=poster)

	// TV-specific
	SeasonNumber int    `json:"seasonNumber,omitempty"`
	EpisodeCount int    `json:"episodeCount,omitempty"`
	ShowTitle    string `json:"showTitle,omitempty"`
	// ShowExternalID is the ExternalID of a season's show. Titles are not unique.
	ShowExternalID string `json:"-"`
	SeriesStatus   string `json:"seriesStatus,omitempty"` // continuing, ended

	// Quality / metadata
	QualityProfile string  `json:"qualityProfile,omitempty"`
	Rating         float64 `json:"rating,omitempty"`
	Genre          string  `json:"genre,omitempty"`
	Monitored      bool    `json:"monitored"`

	// Watch data (from Plex)
	PlayCount  int        `json:"playCount,omitempty"`
	LastPlayed *time.Time `json:"lastPlayed,omitempty"`
	AddedAt    *time.Time `json:"addedAt,omitempty"`

	// Tags
	Tags []string `json:"tags,omitempty"`

	// Enrichment data (from Tautulli, Overseerr, etc.)
	IsRequested        bool              `json:"isRequested,omitempty"`    // Seerr: was this item user-requested?
	RequestedBy        string            `json:"requestedBy,omitempty"`    // Seerr: who requested it
	RequestCount       int               `json:"requestCount,omitempty"`   // Seerr: number of requests
	TMDbID             int               `json:"tmdbId,omitempty"`         // TMDb ID for cross-referencing Seerr
	Language           string            `json:"language,omitempty"`       // Original language from *arr
	Collections        []string          `json:"collections,omitempty"`    // Collection membership (from *arr native + media server enrichment)
	CollectionSources  map[string][]uint `json:"-"`                        // Internal: collection name → all integrations that have the item in one with this name (not serialized)
	Labels             []string          `json:"labels,omitempty"`         // Media server labels/tags (from Plex Labels + Jellyfin/Emby Tags)
	WatchedByUsers     []string          `json:"watchedByUsers,omitempty"` // Users who watched (from Tautulli)
	WatchedByRequestor bool              `json:"watchedByRequestor"`       // Cross-ref: requestor watched it
	OnWatchlist        bool              `json:"onWatchlist,omitempty"`    // Item is on a user's watchlist or favorited
}

// SetIntegration records which integration an item comes from. The collections that it
// already has are from there too.
func (m *MediaItem) SetIntegration(id uint) {
	m.IntegrationID = id
	for _, name := range m.Collections {
		m.addCollection(name, id)
	}
}

// addCollection records that an integration has the item in a collection. Several can
// have one with the same name, and each has its own setting for deleting collections.
func (m *MediaItem) addCollection(name string, integrationID uint) {
	if !slices.Contains(m.Collections, name) {
		m.Collections = append(m.Collections, name)
	}
	if slices.Contains(m.CollectionSources[name], integrationID) {
		return
	}
	if m.CollectionSources == nil {
		m.CollectionSources = make(map[string][]uint)
	}
	m.CollectionSources[name] = append(m.CollectionSources[name], integrationID)
}

// MediaType represents different forms of media content
type MediaType string

const (
	// MediaTypeMovie represents a film or movie entry.
	MediaTypeMovie MediaType = "movie"
	// MediaTypeShow represents a TV series.
	MediaTypeShow MediaType = "show"
	// MediaTypeSeason represents a single season of a TV series.
	MediaTypeSeason MediaType = "season"
	// MediaTypeEpisode represents a single episode of a TV series.
	MediaTypeEpisode MediaType = "episode"
	// MediaTypeArtist represents a music artist.
	MediaTypeArtist MediaType = "artist"
	// MediaTypeBook represents a book or audiobook.
	MediaTypeBook MediaType = "book"
)

// Valid reports whether t is one of the known media types.
func (t MediaType) Valid() bool {
	switch t {
	case MediaTypeMovie, MediaTypeShow, MediaTypeSeason, MediaTypeEpisode, MediaTypeArtist, MediaTypeBook:
		return true
	}
	return false
}

// NameValue is a simple label/value pair used for rule value options.
type NameValue struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// RuleValueFetcher defines methods for fetching autocomplete values
// from *arr services (quality profiles, tags, languages).
// Not all *arr clients support all methods — callers should check errors.
type RuleValueFetcher interface {
	// GetQualityProfiles returns all quality profiles from the service.
	GetQualityProfiles() ([]NameValue, error)
	// GetTags returns all tags from the service.
	GetTags() ([]NameValue, error)
	// GetLanguages returns all languages from the service.
	// Returns nil, nil if the service does not support language lookup.
	GetLanguages() ([]NameValue, error)
}
