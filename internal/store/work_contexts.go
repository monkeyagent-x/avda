package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"

	"avda/internal/domain"
)

type WorkContextInput struct {
	Identity   string
	Title      string
	Source     string
	SourceID   string
	RootKey    string
	SourcePath string
	PathKind   string
	Candidate  string
}

type WorkContextFileReference struct {
	Root     string `json:"root"`
	Path     string `json:"path"`
	PathKind string `json:"path_kind,omitempty"`
	LinkedAt string `json:"linked_at"`
}

type WorkContextSidecarReference struct {
	Root      string `json:"root"`
	Path      string `json:"path"`
	VideoPath string `json:"video_path"`
	LinkedAt  string `json:"linked_at"`
}

type WorkContextSourceReference struct {
	Source   string `json:"source"`
	SourceID string `json:"source_id"`
	LinkedAt string `json:"linked_at"`
}

func workContextKey(in WorkContextInput) string {
	var basis string
	switch {
	case in.Identity != "":
		identity := strings.ToUpper(strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '-' {
				return -1
			}
			return r
		}, in.Identity))
		basis = "identity\x00" + identity
	case in.SourceID != "":
		basis = "source\x00" + in.Source + "\x00" + in.SourceID
	case in.RootKey != "" && in.SourcePath != "":
		basis = "path\x00" + in.RootKey + "\x00" + in.SourcePath
	case in.Candidate != "":
		basis = "candidate\x00" + in.Candidate
	}
	if basis == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(basis))
	return hex.EncodeToString(sum[:])
}

func (s *Store) ResolveWorkContext(in WorkContextInput) (domain.WorkContext, error) {
	in.Identity = strings.TrimSpace(in.Identity)
	in.Title = strings.TrimSpace(in.Title)
	in.Source = strings.TrimSpace(in.Source)
	in.SourceID = strings.TrimSpace(in.SourceID)
	in.RootKey = strings.TrimSpace(in.RootKey)
	in.SourcePath = strings.TrimSpace(in.SourcePath)
	in.PathKind = strings.TrimSpace(in.PathKind)
	in.Candidate = strings.TrimSpace(in.Candidate)
	key := workContextKey(in)
	if key == "" {
		return domain.WorkContext{}, errors.New("work context needs an identity or source reference")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return domain.WorkContext{}, err
	}
	defer tx.Rollback()
	work, err := scanWorkContext(tx.QueryRow(`SELECT id,identity,identity_origin,title,source,source_id,root_key,source_path,path_kind,created_at,updated_at FROM work_contexts WHERE context_key=?`, key))
	if err == nil {
		identity := work.Identity
		identityOrigin := work.IdentityOrigin
		if work.IdentityOrigin != "manual" && in.Identity != "" {
			identity = in.Identity
			identityOrigin = "source"
		}
		title := work.Title
		if title == "" {
			title = in.Title
		}
		_, err = tx.Exec(`UPDATE work_contexts SET identity=?,identity_origin=?,title=?,source=CASE WHEN source='' THEN ? ELSE source END,source_id=CASE WHEN source_id='' THEN ? ELSE source_id END,root_key=CASE WHEN root_key='' THEN ? ELSE root_key END,source_path=CASE WHEN source_path='' THEN ? ELSE source_path END,path_kind=CASE WHEN path_kind='' THEN ? ELSE path_kind END,updated_at=? WHERE id=?`, identity, identityOrigin, title, in.Source, in.SourceID, in.RootKey, in.SourcePath, in.PathKind, stamp(), work.ID)
		if err != nil {
			return domain.WorkContext{}, err
		}
		if err := linkWorkReferences(tx, work.ID, in); err != nil {
			return domain.WorkContext{}, err
		}
		if err := tx.Commit(); err != nil {
			return domain.WorkContext{}, err
		}
		return s.GetWorkContext(work.ID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return domain.WorkContext{}, err
	}
	id, err := newWorkflowID("work_")
	if err != nil {
		return domain.WorkContext{}, err
	}
	now := stamp()
	origin := "source"
	if in.Identity == "" {
		origin = "none"
	}
	_, err = tx.Exec(`INSERT INTO work_contexts(id,context_key,identity,identity_origin,title,source,source_id,root_key,source_path,path_kind,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, id, key, in.Identity, origin, in.Title, in.Source, in.SourceID, in.RootKey, in.SourcePath, in.PathKind, now, now)
	if err != nil {
		return domain.WorkContext{}, err
	}
	if err := linkWorkReferences(tx, id, in); err != nil {
		return domain.WorkContext{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.WorkContext{}, err
	}
	return s.GetWorkContext(id)
}

func (s *Store) GetWorkContext(id string) (domain.WorkContext, error) {
	return scanWorkContext(s.db.QueryRow(`SELECT id,identity,identity_origin,title,source,source_id,root_key,source_path,path_kind,created_at,updated_at FROM work_contexts WHERE id=?`, strings.TrimSpace(id)))
}

// EnrichWorkContextFromSource fills missing source-derived identity and media
// location fields without replacing manual corrections already saved by a user.
func (s *Store) EnrichWorkContextFromSource(id, identity, rootKey, sourcePath, pathKind string) (domain.WorkContext, error) {
	id = strings.TrimSpace(id)
	identity = strings.TrimSpace(identity)
	rootKey = strings.TrimSpace(rootKey)
	sourcePath = strings.TrimSpace(sourcePath)
	pathKind = strings.TrimSpace(pathKind)
	tx, err := s.db.Begin()
	if err != nil {
		return domain.WorkContext{}, err
	}
	defer tx.Rollback()
	var work domain.WorkContext
	if err := tx.QueryRow(`SELECT id,identity,identity_origin,source,source_id,root_key,source_path,path_kind FROM work_contexts WHERE id=?`, id).
		Scan(&work.ID, &work.Identity, &work.IdentityOrigin, &work.Source, &work.SourceID, &work.RootKey, &work.SourcePath, &work.PathKind); err != nil {
		return domain.WorkContext{}, err
	}
	if work.IdentityOrigin != "manual" && work.Identity == "" && identity != "" {
		work.Identity = identity
		work.IdentityOrigin = "source"
	}
	if rootKey != "" && sourcePath != "" {
		if work.RootKey == "" {
			work.RootKey = rootKey
		}
		if work.SourcePath == "" {
			work.SourcePath = sourcePath
		}
		if work.PathKind == "" {
			work.PathKind = pathKind
		}
	}
	if _, err := tx.Exec(`UPDATE work_contexts SET identity=?,identity_origin=?,root_key=?,source_path=?,path_kind=?,updated_at=? WHERE id=?`,
		work.Identity, work.IdentityOrigin, work.RootKey, work.SourcePath, work.PathKind, stamp(), id); err != nil {
		return domain.WorkContext{}, err
	}
	if err := linkWorkReferences(tx, id, WorkContextInput{Identity: work.Identity, Source: work.Source, SourceID: work.SourceID, RootKey: work.RootKey, SourcePath: work.SourcePath, PathKind: work.PathKind}); err != nil {
		return domain.WorkContext{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.WorkContext{}, err
	}
	return s.GetWorkContext(id)
}

func (s *Store) SetWorkContextIdentity(id, identity string) (domain.WorkContext, error) {
	id = strings.TrimSpace(id)
	identity = strings.TrimSpace(identity)
	if id == "" || identity == "" {
		return domain.WorkContext{}, errors.New("work id and identity are required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return domain.WorkContext{}, err
	}
	defer tx.Rollback()
	var previous string
	if err := tx.QueryRow(`SELECT identity FROM work_contexts WHERE id=?`, id).Scan(&previous); err != nil {
		return domain.WorkContext{}, err
	}
	if previous != identity {
		now := stamp()
		if _, err := tx.Exec(`UPDATE work_contexts SET identity=?,identity_origin='manual',updated_at=? WHERE id=?`, identity, now, id); err != nil {
			return domain.WorkContext{}, err
		}
		if _, err := tx.Exec(`INSERT INTO work_identity_events(work_id,previous_identity,next_identity,created_at) VALUES(?,?,?,?)`, id, previous, identity, now); err != nil {
			return domain.WorkContext{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.WorkContext{}, err
	}
	return s.GetWorkContext(id)
}

func linkWorkReferences(tx *sql.Tx, workID string, in WorkContextInput) error {
	now := stamp()
	if in.Source != "" && in.SourceID != "" {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO work_context_sources(work_id,source,source_id,linked_at) VALUES(?,?,?,?)`, workID, in.Source, in.SourceID, now); err != nil {
			return err
		}
	}
	if in.RootKey != "" && in.SourcePath != "" {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO work_context_files(work_id,root_key,source_path,path_kind,linked_at) VALUES(?,?,?,?,?)`, workID, in.RootKey, in.SourcePath, in.PathKind, now); err != nil {
			return err
		}
	}
	if in.Candidate != "" {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO work_context_candidates(work_id,candidate_id,linked_at) VALUES(?,?,?)`, workID, in.Candidate, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) LinkWorkContextOperations(workID string, operationIDs []string) error {
	workID = strings.TrimSpace(workID)
	if workID == "" || len(operationIDs) > 200 {
		return errors.New("too many operation references")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var workExists int
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM work_contexts WHERE id=?)`, workID).Scan(&workExists); err != nil {
		return err
	}
	if workExists != 1 {
		return sql.ErrNoRows
	}
	for _, operationID := range operationIDs {
		operationID = strings.TrimSpace(operationID)
		if operationID == "" {
			continue
		}
		var candidateID, currentWorkID string
		if err := tx.QueryRow(`SELECT workflow_candidate_id,COALESCE(work_context_id,'') FROM operations WHERE id=?`, operationID).Scan(&candidateID, &currentWorkID); err != nil {
			return err
		}
		if candidateID != "" || currentWorkID != "" && currentWorkID != workID {
			return errors.New("operation already has a different owner")
		}
		if _, err := tx.Exec(`UPDATE operations SET work_context_id=? WHERE id=? AND workflow_candidate_id=''`, workID, operationID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListWorkContextOperations(workID string, limit int) ([]domain.Operation, error) {
	if limit < 1 || limit > 200 {
		return nil, errors.New("invalid operation pagination")
	}
	rows, err := s.db.Query(`SELECT o.id,o.kind,o.status,o.media_key,o.group_id,o.retry_of,o.idempotency_key,o.error_code,o.error_message,o.progress_json,o.attempts,o.max_attempts,o.created_at,o.updated_at,o.workflow_candidate_id,COALESCE(o.work_context_id,''),o.inbox_closed_at,
		COALESCE((SELECT c.workflow_id FROM workflow_candidates c WHERE c.id=o.workflow_candidate_id),''),
		COALESCE((SELECT c.run_id FROM workflow_candidates c WHERE c.id=o.workflow_candidate_id),''),
		COALESCE((SELECT c.source_root_id FROM workflow_candidates c WHERE c.id=o.workflow_candidate_id),''),
		COALESCE((SELECT c.source_path FROM workflow_candidates c WHERE c.id=o.workflow_candidate_id),'')
		FROM operations o WHERE o.work_context_id=? AND o.workflow_candidate_id='' ORDER BY o.updated_at DESC,o.id DESC LIMIT ?`, workID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.Operation, 0)
	for rows.Next() {
		item, err := scanOperationSummary(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) ListWorkContextCandidates(workID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT candidate_id FROM work_context_candidates WHERE work_id=? ORDER BY linked_at DESC,candidate_id`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]string, 0)
	for rows.Next() {
		var candidateID string
		if err := rows.Scan(&candidateID); err != nil {
			return nil, err
		}
		items = append(items, candidateID)
	}
	return items, rows.Err()
}

func (s *Store) ListWorkContextFiles(workID string) ([]WorkContextFileReference, error) {
	rows, err := s.db.Query(`SELECT root_key,source_path,path_kind,linked_at FROM work_context_files WHERE work_id=? ORDER BY linked_at,root_key,source_path`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]WorkContextFileReference, 0)
	for rows.Next() {
		var item WorkContextFileReference
		if err := rows.Scan(&item.Root, &item.Path, &item.PathKind, &item.LinkedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) UnlinkWorkContextFile(workID, rootKey, sourcePath string) error {
	_, err := s.db.Exec(`DELETE FROM work_context_files WHERE work_id=? AND root_key=? AND source_path=?`, workID, rootKey, sourcePath)
	return err
}

func (s *Store) LinkWorkContextSidecar(workID, rootKey, sidecarPath, videoPath, pathKind string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := stamp()
	if _, err := tx.Exec(`INSERT OR IGNORE INTO work_context_files(work_id,root_key,source_path,path_kind,linked_at) VALUES(?,?,?,?,?)`, workID, rootKey, sidecarPath, pathKind, now); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM work_context_sidecars WHERE work_id=? AND root_key=? AND sidecar_path=?`, workID, rootKey, sidecarPath); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO work_context_sidecars(work_id,root_key,sidecar_path,video_path,linked_at) VALUES(?,?,?,?,?)`, workID, rootKey, sidecarPath, videoPath, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListWorkContextSidecars(workID string) ([]WorkContextSidecarReference, error) {
	rows, err := s.db.Query(`SELECT root_key,sidecar_path,video_path,linked_at FROM work_context_sidecars WHERE work_id=? ORDER BY linked_at,root_key,video_path,sidecar_path`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]WorkContextSidecarReference, 0)
	for rows.Next() {
		var item WorkContextSidecarReference
		if err := rows.Scan(&item.Root, &item.Path, &item.VideoPath, &item.LinkedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) UnlinkWorkContextSidecar(workID, rootKey, sidecarPath, videoPath string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM work_context_sidecars WHERE work_id=? AND root_key=? AND sidecar_path=? AND video_path=?`, workID, rootKey, sidecarPath, videoPath); err != nil {
		return err
	}
	var remaining int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM work_context_sidecars WHERE work_id=? AND root_key=? AND sidecar_path=?`, workID, rootKey, sidecarPath).Scan(&remaining); err != nil {
		return err
	}
	if remaining == 0 {
		if _, err := tx.Exec(`DELETE FROM work_context_files WHERE work_id=? AND root_key=? AND source_path=?`, workID, rootKey, sidecarPath); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListWorkContextSources(workID string) ([]WorkContextSourceReference, error) {
	rows, err := s.db.Query(`SELECT source,source_id,linked_at FROM work_context_sources WHERE work_id=? ORDER BY linked_at,source,source_id`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]WorkContextSourceReference, 0)
	for rows.Next() {
		var item WorkContextSourceReference
		if err := rows.Scan(&item.Source, &item.SourceID, &item.LinkedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type workContextScanner interface{ Scan(...any) error }

func scanWorkContext(row workContextScanner) (domain.WorkContext, error) {
	var work domain.WorkContext
	err := row.Scan(&work.ID, &work.Identity, &work.IdentityOrigin, &work.Title, &work.Source, &work.SourceID, &work.RootKey, &work.SourcePath, &work.PathKind, &work.CreatedAt, &work.UpdatedAt)
	return work, err
}
