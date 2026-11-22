package httpapi

import (
	"net/http"
	"strconv"
)

func (s *server) databaseMaintenanceStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.store.DatabaseMaintenanceStatus()
	if err != nil {
		problem(w, err)
		return
	}
	write(w, http.StatusOK, status)
}

func (s *server) databaseCleanupPreview(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.Settings()
	if err != nil {
		problem(w, err)
		return
	}
	days := settings.DatabaseMaintenance.RetentionDays
	if raw := r.URL.Query().Get("retention_days"); raw != "" {
		days, err = strconv.Atoi(raw)
		if err != nil {
			fail(w, http.StatusBadRequest, "invalid_retention", "历史保留天数无效")
			return
		}
	}
	preview, err := s.store.PreviewHistoryCleanup(days)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_retention", err.Error())
		return
	}
	write(w, http.StatusOK, preview)
}

func (s *server) databaseCleanup(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.Settings()
	if err != nil {
		problem(w, err)
		return
	}
	var request struct {
		RetentionDays *int `json:"retention_days"`
	}
	if !decode(w, r, &request) {
		return
	}
	days := settings.DatabaseMaintenance.RetentionDays
	if request.RetentionDays != nil {
		days = *request.RetentionDays
	}
	result, err := s.store.CleanupHistory(days, "manual")
	if err != nil {
		fail(w, http.StatusBadRequest, "database_cleanup_failed", err.Error())
		return
	}
	status, err := s.store.DatabaseMaintenanceStatus()
	if err != nil {
		problem(w, err)
		return
	}
	write(w, http.StatusOK, map[string]any{"result": result, "status": status})
}

func (s *server) databaseCompact(w http.ResponseWriter, r *http.Request) {
	result, err := s.store.CompactDatabase()
	if err != nil {
		fail(w, http.StatusConflict, "database_compaction_failed", err.Error())
		return
	}
	status, err := s.store.DatabaseMaintenanceStatus()
	if err != nil {
		problem(w, err)
		return
	}
	write(w, http.StatusOK, map[string]any{"result": result, "status": status})
}
