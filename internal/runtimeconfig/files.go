package runtimeconfig

import (
	"fmt"
	"os"
	"strconv"

	"avda/internal/files"
)

// FilesFromEnv reads the server-owned defaults for import and library paths and
// file permissions. Whether an operation writes is decided by the selected
// workflow step or explicit user action, never by a process-wide switch.
func FilesFromEnv() (files.Config, error) {
	var config files.Config
	config.ImportRoot = os.Getenv("AVDA_IMPORT_ROOT")
	if config.ImportRoot != "" {
		config.ImportRoots = []string{config.ImportRoot}
	}
	config.LibraryRoot = os.Getenv("AVDA_LIBRARY_ROOT")
	for _, item := range []struct {
		key, fallback string
		dest          *os.FileMode
	}{{"AVDA_FILE_MODE", "0644", &config.FileMode}, {"AVDA_DIRECTORY_MODE", "0755", &config.DirMode}} {
		value := os.Getenv(item.key)
		if value == "" {
			value = item.fallback
		}
		mode, err := strconv.ParseUint(value, 8, 12)
		if err != nil || mode > 0777 || mode == 0 {
			return config, fmt.Errorf("%s must be an octal mode between 0001 and 0777", item.key)
		}
		*item.dest = os.FileMode(mode)
	}
	if config.FileMode&0400 == 0 || config.DirMode&0700 != 0700 {
		return config, fmt.Errorf("AVDA_FILE_MODE requires owner read and AVDA_DIRECTORY_MODE requires owner rwx")
	}
	for _, item := range []struct {
		key  string
		dest **int
	}{{"AVDA_UID", &config.UID}, {"AVDA_GID", &config.GID}} {
		value := os.Getenv(item.key)
		if value == "" {
			continue
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < -1 || uint64(n) > 4294967294 && n != -1 {
			return config, fmt.Errorf("%s must be -1 or an integer from 0 to 4294967294", item.key)
		}
		if n >= 0 {
			*item.dest = &n
		}
	}
	return config, nil
}
