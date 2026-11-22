package httpapi

import (
	"fmt"
	"os"
	"strconv"

	"avda/internal/domain"
	"avda/internal/files"
)

func (s *server) runtimeSettings() domain.RuntimeSettings {
	if settings, err := s.store.Settings(); err == nil && settings.Runtime.Configured {
		return settings.Runtime
	}
	fileMode, directoryMode := s.opts.FileConfig.FileMode, s.opts.FileConfig.DirMode
	if fileMode == 0 {
		fileMode = 0644
	}
	if directoryMode == 0 {
		directoryMode = 0755
	}
	return domain.RuntimeSettings{
		Configured:    true,
		FileMode:      fmt.Sprintf("%04o", fileMode),
		DirectoryMode: fmt.Sprintf("%04o", directoryMode),
		UID:           s.opts.FileConfig.UID,
		GID:           s.opts.FileConfig.GID,
	}
}

func applyRuntimeFileSettings(config *files.Config, settings domain.RuntimeSettings) {
	if config == nil {
		return
	}
	fileMode, err := strconv.ParseUint(settings.FileMode, 8, 12)
	if err == nil && fileMode > 0 && fileMode <= 0777 {
		config.FileMode = os.FileMode(fileMode)
	}
	directoryMode, err := strconv.ParseUint(settings.DirectoryMode, 8, 12)
	if err == nil && directoryMode > 0 && directoryMode <= 0777 {
		config.DirMode = os.FileMode(directoryMode)
	}
	config.UID, config.GID = settings.UID, settings.GID
}
