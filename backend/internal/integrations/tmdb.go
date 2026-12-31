package integrations

import "fmt"

// TMDbKey identifies a movie or show on TMDb. TMDb numbers movies and shows
// separately, so an ID alone can mean either of them. Always match by the key.
type TMDbKey struct {
	Kind MediaType // MediaTypeMovie or MediaTypeShow
	ID   int
}

// NewTMDbKey returns the key of a movie or show. It is zero for other media and
// without an ID, so check IsZero before matching.
func NewTMDbKey(kind MediaType, id int) TMDbKey {
	if id <= 0 || (kind != MediaTypeMovie && kind != MediaTypeShow) {
		return TMDbKey{}
	}
	return TMDbKey{Kind: kind, ID: id}
}

// IsZero reports whether the key identifies nothing.
func (k TMDbKey) IsZero() bool { return k == TMDbKey{} }

// String returns the key for messages and file names, for example "movie_16320".
func (k TMDbKey) String() string { return fmt.Sprintf("%s_%d", k.Kind, k.ID) }

// TMDbKeyOf returns the key of an item from an *arr app. Its seasons have the ID of
// their show. Media servers give seasons and episodes IDs of their own instead.
func TMDbKeyOf(mediaType MediaType, id int) TMDbKey {
	if mediaType == MediaTypeSeason {
		mediaType = MediaTypeShow
	}
	return NewTMDbKey(mediaType, id)
}

// TMDbKey returns the key of an item from an *arr app, see TMDbKeyOf.
func (i MediaItem) TMDbKey() TMDbKey { return TMDbKeyOf(i.Type, i.TMDbID) }
