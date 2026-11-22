package files

import (
	"avda/internal/domain"
)

func ApplyProcessingSettings(request *Request, settings domain.ProcessingSettings) {
	if request.ConflictPolicy == "" {
		request.ConflictPolicy = settings.ConflictPolicy
	}
	request.MultiActorPolicy = settings.MultiActorPolicy
	request.ActorDirectoryAliases = append([]domain.ActorDirectoryAliasRule(nil), settings.ActorDirectoryAliases...)
	for index := range request.ActorDirectoryAliases {
		request.ActorDirectoryAliases[index].Aliases = append([]string(nil), settings.ActorDirectoryAliases[index].Aliases...)
	}
	request.IncludeSidecars = settings.IncludeSidecars
	request.SidecarExtensions = append([]string(nil), settings.SidecarExtensions...)
	request.Output = OutputOptions{
		FolderTemplate:         settings.FolderTemplate,
		FileTemplate:           settings.FileTemplate,
		NFOFilename:            settings.NFOFilename,
		CoverFilename:          settings.CoverFilename,
		PosterFilename:         settings.PosterFilename,
		ScreenshotFormat:       settings.ScreenshotFormat,
		MaxTitleLength:         settings.MaxTitleLength,
		MaxPathLength:          settings.MaxPathLength,
		ActorSeparator:         settings.ActorSeparator,
		WriteNFO:               settings.WriteNFO,
		DownloadCover:          settings.DownloadCover,
		DownloadPoster:         settings.DownloadPoster,
		DownloadScreenshots:    settings.DownloadScreenshots,
		DownloadTimeoutSeconds: settings.DownloadTimeoutSeconds,
	}
}
