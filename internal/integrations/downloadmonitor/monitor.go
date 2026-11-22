// Package downloadmonitor defines normalized, read-only progress data shared
// by download-monitor providers.
package downloadmonitor

import "context"

type File struct {
	Name           string `json:"name"`
	TotalBytes     int64  `json:"total_bytes"`
	CompletedBytes int64  `json:"completed_bytes"`
	Selected       bool   `json:"selected"`
}

type Download struct {
	GID            string `json:"gid"`
	Status         string `json:"status"`
	Name           string `json:"name"`
	TotalBytes     int64  `json:"total_bytes"`
	CompletedBytes int64  `json:"completed_bytes"`
	DownloadSpeed  int64  `json:"download_speed"`
	UploadSpeed    int64  `json:"upload_speed"`
	ErrorCode      string `json:"error_code,omitempty"`
	Files          []File `json:"files"`
}

type Statistics struct {
	DownloadSpeed int64 `json:"download_speed"`
	UploadSpeed   int64 `json:"upload_speed"`
	Active        int   `json:"active"`
	Waiting       int   `json:"waiting"`
	Stopped       int   `json:"stopped"`
}

type Snapshot struct {
	Statistics Statistics `json:"statistics"`
	Downloads  []Download `json:"downloads"`
}

// Adapter is the read-only interface used by the download progress panel.
type Adapter interface {
	Read(context.Context) (Snapshot, error)
}
