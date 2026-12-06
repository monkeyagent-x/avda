// Package emby implements the media server adapter for Emby.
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

const maxLibraries = 1000

var (
	ErrInvalidConfiguration = errors.New("invalid Emby configuration")
	ErrInvalidPath          = errors.New("invalid Emby media path")
	ErrInvalidChangeType    = errors.New("invalid Emby media update type")
	ErrPathOutsideLibrary   = errors.New("Emby media path is outside its libraries")
)

type Config = mediaserver.MediaBrowserConfig

type Client struct {
	*mediaserver.MediaBrowserClient
}

var (
	_ mediaserver.Adapter         = (*Client)(nil)
	_ mediaserver.ItemLinkBuilder = (*Client)(nil)
)

// New permits missing settings so AVDA can report a disconnected provider.
func New(config Config) (*Client, error) {
	base, err := mediaserver.NewMediaBrowserClient(config, mediaserver.MediaBrowserDialect{
		AllowEmbyPrefix:      true,
		SendEmbyTokenHeader:  true,
		UserScopedLatest:     true,
		DirectPathFilter:     true,
		StrictUserID:         true,
		ErrNotConfigured:     mediaserver.ErrNotConfigured,
		ErrInvalidConfig:     ErrInvalidConfiguration,
		ErrInvalidPath:       ErrInvalidPath,
		ErrInvalidChangeType: ErrInvalidChangeType,
		WebItemURL: func(u url.URL, id, serverID string) string {
			u.Path += "/web/index.html"
			return u.String() + "#!/item?id=" + url.QueryEscape(id) + "&serverId=" + url.QueryEscape(serverID)
		},
	})
	if err != nil {
		return nil, err
	}
	return &Client{MediaBrowserClient: base}, nil
}

func (c *Client) Configured() bool {
	return c != nil && c.MediaBrowserClient.Configured()
}

func (c *Client) ConfigStatus() string {
	if c == nil {
		return "not_configured"
	}
	return c.MediaBrowserClient.ConfigStatus()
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
	err := c.JSONRequest(ctx, http.MethodGet, "/Library/VirtualFolders", nil, nil, &folders)
	if mediaserver.MissingRoute(err) {
		var result struct {
			Items            []remoteVirtualFolder
			TotalRecordCount *int
		}
		err = c.JSONRequest(ctx, http.MethodGet, "/Library/VirtualFolders/Query", url.Values{"Limit": {strconv.Itoa(maxLibraries)}}, nil, &result)
		if err == nil && result.TotalRecordCount != nil && *result.TotalRecordCount != len(result.Items) {
			return nil, &mediaserver.Error{Kind: mediaserver.ErrorInvalidResponse}
		}
		folders = result.Items
	}
	if err != nil {
		return nil, err
	}
	if folders == nil || len(folders) > maxLibraries {
		return nil, &mediaserver.Error{Kind: mediaserver.ErrorInvalidResponse}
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
	if !mediaserver.SafeItemID.MatchString(id) {
		return &mediaserver.Error{Kind: mediaserver.ErrorInvalidResponse}
	}
	return c.JSONRequest(ctx, http.MethodPost, "/Items/"+id+"/Refresh", url.Values{"Recursive": {"true"}}, nil, nil)
}

// RefreshPath refreshes the nearest indexed item within the closest library
// root. A path with no indexed ancestor within that root refreshes the library.
func (c *Client) RefreshPath(ctx context.Context, mediaPath string) error {
	if !c.Configured() {
		return mediaserver.ErrNotConfigured
	}
	cleanPath, err := mediaserver.CleanMediaPath(mediaPath, ErrInvalidPath)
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
			root, err := mediaserver.CleanMediaPath(location, ErrInvalidPath)
			if err == nil && len(root) > len(libraryRoot) &&
				(cleanPath == root || strings.HasPrefix(cleanPath, strings.TrimRight(root, "/")+"/")) {
				libraryRoot, libraryID = root, folder.LibraryID
			}
		}
	}
	if libraryRoot == "" {
		return ErrPathOutsideLibrary
	}
	if !mediaserver.SafeItemID.MatchString(libraryID) {
		return &mediaserver.Error{Kind: mediaserver.ErrorInvalidResponse}
	}
	for candidate := cleanPath; candidate != libraryRoot; candidate = path.Dir(candidate) {
		item, err := c.FindByPathInLibrary(ctx, candidate, libraryID)
		if err != nil {
			return err
		}
		if item != nil {
			return c.RefreshItem(ctx, item.ID)
		}
	}
	return c.RefreshItem(ctx, libraryID)
}
