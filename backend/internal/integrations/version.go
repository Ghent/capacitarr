package integrations

import (
	"encoding/json"
	"fmt"
)

// VersionReporter is implemented by integrations whose API reports the version
// of the connected app. Jellystat and Tracearr do not implement it.
type VersionReporter interface {
	GetVersion() (string, error)
}

func parseVersion(body []byte, target any, version *string) (string, error) {
	if err := json.Unmarshal(body, target); err != nil {
		return "", fmt.Errorf("failed to parse version: %w", err)
	}
	if *version == "" {
		return "", fmt.Errorf("response has no version")
	}
	return *version, nil
}

// GetVersion returns the *arr app's version.
func (b *arrBaseClient) GetVersion() (string, error) {
	body, err := b.doRequest(b.APIPrefix + "/system/status")
	if err != nil {
		return "", err
	}
	var resp struct {
		Version string `json:"version"`
	}
	return parseVersion(body, &resp, &resp.Version)
}

// GetVersion returns the Plex Media Server version.
func (p *PlexClient) GetVersion() (string, error) {
	body, err := p.doRequest("/identity")
	if err != nil {
		return "", err
	}
	var resp struct {
		MediaContainer struct {
			Version string `json:"version"`
		} `json:"MediaContainer"`
	}
	return parseVersion(body, &resp, &resp.MediaContainer.Version)
}

// GetVersion returns the Jellyfin server version.
func (j *JellyfinClient) GetVersion() (string, error) {
	return mediaBrowserVersion(j.doRequest)
}

// GetVersion returns the Emby server version.
func (e *EmbyClient) GetVersion() (string, error) {
	return mediaBrowserVersion(e.doRequest)
}

func mediaBrowserVersion(doReq doRequestFunc) (string, error) {
	body, err := doReq("/System/Info")
	if err != nil {
		return "", err
	}
	var resp struct {
		Version string `json:"Version"`
	}
	return parseVersion(body, &resp, &resp.Version)
}

// GetVersion returns the Tautulli version.
func (t *TautulliClient) GetVersion() (string, error) {
	body, err := t.doRequest("get_tautulli_info", "")
	if err != nil {
		return "", err
	}
	var resp struct {
		Response struct {
			Data struct {
				Version string `json:"tautulli_version"`
			} `json:"data"`
		} `json:"response"`
	}
	return parseVersion(body, &resp, &resp.Response.Data.Version)
}

// GetVersion returns the Seerr version.
func (o *SeerrClient) GetVersion() (string, error) {
	body, err := o.doRequest("/status")
	if err != nil {
		return "", err
	}
	var resp struct {
		Version string `json:"version"`
	}
	return parseVersion(body, &resp, &resp.Version)
}
