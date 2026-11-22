package emby

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"avda/internal/integrations/mediaserver"
)

var ErrPathOutsideLibrary = errors.New("Emby media path is outside its libraries")

// NotifyPathUpdated reports a single filesystem change to Emby.
func (c *Client) NotifyPathUpdated(ctx context.Context, mediaPath string, change mediaserver.ChangeType) error {
	if !c.Configured() {
		return mediaserver.ErrNotConfigured
	}
	mediaPath, err := cleanMediaPath(mediaPath)
	if err != nil {
		return err
	}
	switch change {
	case mediaserver.ChangeCreated, mediaserver.ChangeModified, mediaserver.ChangeDeleted:
	default:
		return ErrInvalidChangeType
	}
	type update struct {
		Path       string
		UpdateType mediaserver.ChangeType
	}
	return c.jsonRequest(ctx, http.MethodPost, "/Library/Media/Updated", nil, struct {
		Updates []update
	}{Updates: []update{{Path: mediaPath, UpdateType: change}}}, nil)
}

// FindByPath verifies that Emby indexed the exact requested path.
func (c *Client) FindByPath(ctx context.Context, mediaPath string) (*mediaserver.Item, error) {
	if !c.Configured() {
		return nil, mediaserver.ErrNotConfigured
	}
	mediaPath, err := cleanMediaPath(mediaPath)
	if err != nil {
		return nil, err
	}
	return c.findByPath(ctx, mediaPath, "")
}

func (c *Client) findByPath(ctx context.Context, mediaPath, libraryID string) (*mediaserver.Item, error) {
	const limit = 2
	query := url.Values{
		"Path":           {mediaPath},
		"Fields":         {"Path"},
		"Recursive":      {"true"},
		"EnableImages":   {"false"},
		"EnableUserData": {"false"},
		"Limit":          {strconv.Itoa(limit)},
	}
	if libraryID != "" {
		query.Set("ParentId", libraryID)
	}
	result, err := c.items(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	for _, item := range result.Items {
		foundPath, err := cleanMediaPath(item.Path)
		if err != nil || foundPath != mediaPath {
			continue
		}
		if !safeID.MatchString(item.ID) {
			return nil, invalidResponse()
		}
		return &mediaserver.Item{ID: item.ID, Name: item.Name, Type: item.Type}, nil
	}
	if (result.TotalRecordCount != nil && *result.TotalRecordCount > len(result.Items)) ||
		(result.TotalRecordCount == nil && len(result.Items) == limit) {
		return nil, &mediaserver.Error{Kind: mediaserver.ErrorPathLookupLimit}
	}
	return nil, nil
}

// VirtualFolder identifies a library and its media server filesystem roots.
type VirtualFolder struct {
	LibraryID string
	Locations []string
}

type remoteVirtualFolder struct {
	ID        string `json:"Id"`
	ItemID    string `json:"ItemId"`
	LibraryID string `json:"LibraryId"`
	Locations []string
}

// VirtualFolders queries the configured Emby library roots for refresh routing.
func (c *Client) VirtualFolders(ctx context.Context) ([]VirtualFolder, error) {
	if !c.Configured() {
		return nil, mediaserver.ErrNotConfigured
	}
	var folders []remoteVirtualFolder
	err := c.jsonRequest(ctx, http.MethodGet, "/Library/VirtualFolders", nil, nil, &folders)
	if missingRoute(err) {
		var result struct {
			Items            []remoteVirtualFolder
			TotalRecordCount *int
		}
		query := url.Values{"Limit": {strconv.Itoa(maxLibraries)}}
		err = c.jsonRequest(ctx, http.MethodGet, "/Library/VirtualFolders/Query", query, nil, &result)
		if err == nil && result.TotalRecordCount != nil && *result.TotalRecordCount != len(result.Items) {
			return nil, invalidResponse()
		}
		folders = result.Items
	}
	if err != nil {
		return nil, err
	}
	if folders == nil || len(folders) > maxLibraries {
		return nil, invalidResponse()
	}
	result := make([]VirtualFolder, 0, len(folders))
	for _, folder := range folders {
		id := folder.ItemID
		if id == "" {
			id = folder.ID
		}
		if id == "" {
			id = folder.LibraryID
		}
		result = append(result, VirtualFolder{LibraryID: id, Locations: folder.Locations})
	}
	return result, nil
}

// RefreshItem queues a recursive refresh of an indexed item or library.
func (c *Client) RefreshItem(ctx context.Context, id string) error {
	if !c.Configured() {
		return mediaserver.ErrNotConfigured
	}
	if !safeID.MatchString(id) {
		return invalidResponse()
	}
	return c.jsonRequest(ctx, http.MethodPost, "/Items/"+id+"/Refresh", url.Values{"Recursive": {"true"}}, nil, nil)
}

// RefreshPath refreshes the nearest indexed item within the closest library
// root. A path with no indexed ancestor within that root refreshes the library.
func (c *Client) RefreshPath(ctx context.Context, mediaPath string) error {
	if !c.Configured() {
		return mediaserver.ErrNotConfigured
	}
	mediaPath, err := cleanMediaPath(mediaPath)
	if err != nil {
		return err
	}
	if ctx == nil {
		return &mediaserver.Error{Kind: mediaserver.ErrorRequest}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	folders, err := c.VirtualFolders(ctx)
	if err != nil {
		return err
	}
	var libraryRoot, libraryID string
	for _, folder := range folders {
		for _, location := range folder.Locations {
			root, err := cleanMediaPath(location)
			if err == nil && len(root) > len(libraryRoot) &&
				(mediaPath == root || strings.HasPrefix(mediaPath, strings.TrimRight(root, "/")+"/")) {
				libraryRoot, libraryID = root, folder.LibraryID
			}
		}
	}
	if libraryRoot == "" {
		return ErrPathOutsideLibrary
	}
	if !safeID.MatchString(libraryID) {
		return invalidResponse()
	}
	for candidate := mediaPath; candidate != libraryRoot; candidate = path.Dir(candidate) {
		item, err := c.findByPath(ctx, candidate, libraryID)
		if err != nil {
			return err
		}
		if item != nil {
			return c.RefreshItem(ctx, item.ID)
		}
	}
	return c.RefreshItem(ctx, libraryID)
}

func cleanMediaPath(mediaPath string) (string, error) {
	if len(mediaPath) > 4096 || !path.IsAbs(mediaPath) || hasControl(mediaPath) || strings.TrimSpace(mediaPath) != mediaPath {
		return "", ErrInvalidPath
	}
	return path.Clean(mediaPath), nil
}
