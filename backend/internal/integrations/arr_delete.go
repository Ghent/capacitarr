package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"time"

	"capacitarr/internal/logger"
)

// ErrDeletionStuck means that an app was asked to delete files, but did not answer
// and still lists some of them. It may still delete them.
var ErrDeletionStuck = errors.New("the app does not confirm that the files are deleted")

// ErrDeletionInterrupted means that nobody waited for the end of a deletion, because
// Capacitarr is shutting down. The app may still delete the files.
var ErrDeletionInterrupted = errors.New("the deletion was interrupted")

// ErrItemNotRemoved means that the files are deleted, but the app still has the item
// in its library, so it may download it again.
var ErrItemNotRemoved = errors.New("the files are deleted, but the app could not remove the item from its library")

// DeletionChecker is implemented by integrations that can say which files of an item
// are left. It is used after ErrDeletionStuck.
type DeletionChecker interface {
	// FilesLeft returns the number of files that the app still lists for an item.
	FilesLeft(item MediaItem) (int, error)
}

// Defaults for DeleteOptions.
const (
	defaultCheckInterval = 5 * time.Second
	defaultStallTimeout  = 5 * time.Minute
)

// removeAttempts is how often an app is asked to remove an item without files.
// Repeating this is safe, unlike a deletion of files.
const removeAttempts = 3

// arrDeleteClient has no timeout, because an app answers a file deletion only when
// the files are gone. arrDeletion decides how long to wait.
var arrDeleteClient = &http.Client{CheckRedirect: PreserveMethodRedirect}

// arrDeletion deletes one item in two steps: first its files, then the item.
//
// The apps also offer both in one request, but they answer that before they delete
// the files, and only log it if that fails. The item would be gone from the library
// with its files still on the disk, and nobody could tell when a deletion ends.
type arrDeletion struct {
	*arrBaseClient
	files    string               // Lists the files, such as "/moviefile?movieId=4"
	belongs  func(f arrFile) bool // Whether a listed file belongs to the item
	bulk     string               // Deletes files, such as "/moviefile/bulk"
	bulkIDs  string               // Name of the field with the file IDs
	item     string               // The item, such as "/movie/4". Empty if only files are deleted
	itemArgs string               // Query string for the removal of the item
}

// arrFile has the fields of a file that are needed to tell whose it is. Each app
// only sets some of them.
type arrFile struct {
	ID           int `json:"id"`
	MovieID      int `json:"movieId"`
	SeriesID     int `json:"seriesId"`
	SeasonNumber int `json:"seasonNumber"`
	ArtistID     int `json:"artistId"`
}

func (d arrDeletion) list() ([]int, error) {
	body, err := d.doRequest(d.APIPrefix + d.files)
	if err != nil {
		return nil, err
	}
	var files []arrFile
	if err := json.Unmarshal(body, &files); err != nil {
		return nil, fmt.Errorf("parse files: %w", err)
	}
	ids := make([]int, 0, len(files))
	for _, f := range files {
		// An app may ignore a filter that it does not know and list everything.
		if d.belongs(f) {
			ids = append(ids, f.ID)
		}
	}
	return ids, nil
}

func (d arrDeletion) filesLeft() (int, error) {
	ids, err := d.list()
	if IsNotFoundError(err) {
		return 0, nil // The whole item is gone
	}
	return len(ids), err
}

// run deletes the files, waits until they are gone, and then removes the item.
func (d arrDeletion) run(opts DeleteOptions) error {
	ids, err := d.list()
	if err != nil {
		return fmt.Errorf("list the files to delete: %w", err)
	}
	if len(ids) == 0 && d.item != "" {
		// Radarr also lists no files for a movie that it does not have.
		if _, err := d.doRequest(d.APIPrefix + d.item); err != nil {
			return fmt.Errorf("load the item to delete: %w", err)
		}
	}
	if len(ids) > 0 {
		if err := d.deleteFiles(ids, opts); err != nil {
			return err
		}
	}
	if d.item == "" {
		return nil
	}
	return d.removeItem(opts)
}

// deleteFiles asks the app to delete files and returns when they are gone. If the app
// does not answer, the files that it still lists show whether it is making progress.
func (d arrDeletion) deleteFiles(ids []int, opts DeleteOptions) error {
	interval, stall := opts.CheckInterval, opts.StallTimeout
	if interval <= 0 {
		interval = defaultCheckInterval
	}
	if stall <= 0 {
		stall = defaultStallTimeout
	}

	// Ending the request does not stop the app.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type answer struct {
		known bool
		err   error
	}
	answered := make(chan answer, 1)
	go func() {
		known, err := d.requestFileDeletion(ctx, ids)
		answered <- answer{known, err}
	}()

	left := len(ids)
	progress := time.Now()
	check := time.NewTicker(interval)
	defer check.Stop()
	for {
		select {
		case a := <-answered:
			if a.known {
				return a.err
			}
			slog.Warn("No answer to a file deletion, watching the files instead",
				"component", "integrations", "error", a.err)
			answered = nil
		case <-opts.Cancel:
			return ErrDeletionInterrupted
		case <-check.C:
			listed, err := d.list()
			// The app may import new files in the meantime. They do not count.
			now := len(slices.DeleteFunc(listed, func(id int) bool { return !slices.Contains(ids, id) }))
			switch {
			case IsNotFoundError(err), err == nil && now == 0: // Not found means that the whole item is gone
				return nil
			case err == nil && now < left:
				left, progress = now, time.Now()
			case time.Since(progress) >= stall:
				return fmt.Errorf("%w: %d of %d files are left", ErrDeletionStuck, left, len(ids))
			}
		}
	}
}

// requestFileDeletion sends the request. known is false if the app may have received
// it but its answer is missing.
func (d arrDeletion) requestFileDeletion(ctx context.Context, ids []int) (known bool, err error) {
	payload, err := json.Marshal(map[string][]int{d.bulkIDs: ids})
	if err != nil {
		return true, err
	}
	url := d.URL + d.APIPrefix + d.bulk
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, bytes.NewReader(payload))
	if err != nil {
		return true, logger.SanitizeURLError(err)
	}
	req.Header.Set("X-Api-Key", d.APIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := arrDeleteClient.Do(req) //nolint:gosec // G704: URL is from admin-configured integration settings
	if err != nil {
		var op *net.OpError
		neverSent := errors.As(err, &op) && op.Op == "dial"
		return neverSent, fmt.Errorf("connection failed: %w", logger.SanitizeURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent:
		return true, nil
	case http.StatusUnauthorized:
		return true, errors.New("unauthorized: invalid API key")
	case http.StatusRequestTimeout, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, 524:
		// From a reverse proxy that did not want to wait for the app.
		return false, fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}
	message, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return true, fmt.Errorf("the files could not be deleted: unexpected status %d: %s", resp.StatusCode, message)
}

// removeItem removes an item without files from the library.
func (d arrDeletion) removeItem(opts DeleteOptions) error {
	interval := opts.CheckInterval
	if interval <= 0 {
		interval = defaultCheckInterval
	}
	var err error
	for attempt := range removeAttempts {
		if attempt > 0 {
			select {
			case <-opts.Cancel:
				return ErrDeletionInterrupted
			case <-time.After(interval):
			}
		}
		if err = arrSimpleDelete(d.URL, d.APIKey, d.APIPrefix+d.item+"?"+d.itemArgs); err == nil {
			return nil
		}
		// The apps answer differently if the item is already gone, so look it up.
		if _, getErr := d.doRequest(d.APIPrefix + d.item); IsNotFoundError(getErr) {
			return nil
		}
	}
	return fmt.Errorf("%w: %w", ErrItemNotRemoved, err)
}
