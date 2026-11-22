package dbmaintenance

import (
	"context"
	"fmt"
	"log"
	"time"

	"avda/internal/store"
)

const (
	cleanupInterval               = 24 * time.Hour
	compactionInterval            = 7 * 24 * time.Hour
	minimumReclaimableBytes int64 = 128 * 1024 * 1024
)

// Run checks persisted settings regularly, so enabling or disabling automatic
// cleanup takes effect without restarting AVDA.
func Run(ctx context.Context, database *store.Store) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := runIfDue(ctx, database); err != nil && ctx.Err() == nil {
			log.Printf("automatic database maintenance failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func runIfDue(ctx context.Context, database *store.Store) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	settings, err := database.Settings()
	if err != nil {
		return err
	}
	status, err := database.DatabaseMaintenanceStatus()
	if err != nil {
		return err
	}
	var cleanupErr error
	if settings.DatabaseMaintenance.AutomaticCleanupEnabled {
		cleanupDue := true
		if status.LastAutomaticCleanupAttemptAt != "" && status.LastAutomaticRetentionDays == settings.DatabaseMaintenance.RetentionDays {
			if lastAttempt, parseErr := time.Parse(time.RFC3339Nano, status.LastAutomaticCleanupAttemptAt); parseErr == nil && time.Since(lastAttempt) < cleanupInterval {
				cleanupDue = false
			}
		}
		if cleanupDue {
			if err = ctx.Err(); err != nil {
				return err
			}
			result, runErr := database.CleanupHistory(settings.DatabaseMaintenance.RetentionDays, "automatic")
			if runErr != nil {
				cleanupErr = runErr
			} else {
				log.Printf("automatic database cleanup finished: operations=%d workflow_runs=%d candidates=%d", result.Operations, result.WorkflowRuns, result.WorkflowCandidates)
			}
		}
	}

	var compactionErr error
	if settings.DatabaseMaintenance.AutomaticCompactionEnabled {
		// Cleanup can create free pages, so refresh the measurements before deciding
		// whether a full VACUUM is worthwhile.
		status, err = database.DatabaseMaintenanceStatus()
		if err != nil {
			compactionErr = err
		} else if compactionDue(status) {
			if err = ctx.Err(); err != nil {
				return err
			}
			result, runErr := database.CompactDatabase()
			if runErr != nil {
				compactionErr = runErr
			} else {
				log.Printf("automatic database compaction finished: before=%d after=%d freed=%d backup=%s", result.BeforeBytes, result.AfterBytes, result.FreedBytes, result.BackupFile)
			}
		}
	}
	if cleanupErr != nil && compactionErr != nil {
		return fmt.Errorf("automatic cleanup failed: %v; automatic compaction failed: %w", cleanupErr, compactionErr)
	}
	if cleanupErr != nil {
		return fmt.Errorf("automatic cleanup failed: %w", cleanupErr)
	}
	if compactionErr != nil {
		return fmt.Errorf("automatic compaction failed: %w", compactionErr)
	}
	return nil
}

func compactionDue(status store.DatabaseMaintenanceStats) bool {
	if status.PageCount == 0 || status.FreePages == 0 || status.EstimatedReclaimableBytes < minimumReclaimableBytes {
		return false
	}
	// Require at least 25% free pages to avoid frequent full rewrites for small gains.
	if status.FreePages < (status.PageCount+3)/4 {
		return false
	}
	if status.LastCompactionAttemptAt != "" {
		lastAttempt, err := time.Parse(time.RFC3339Nano, status.LastCompactionAttemptAt)
		if err == nil && time.Since(lastAttempt) < compactionInterval {
			return false
		}
	}
	return true
}
