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

const workContextSelect = `SELECT id,identity,identity_origin,title,source,source_id,root_key,source_path,path_kind,created_at,updated_at FROM work_contexts`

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

	var targetID string
	err := s.withTx(func(tx *sql.Tx) error {
		work, err := scanWorkContext(tx.QueryRow(workContextSelect+` WHERE context_key=?`, key))
		if err == nil {
			identity, identityOrigin := work.Identity, work.IdentityOrigin
			if work.IdentityOrigin != "manual" && in.Identity != "" {
				identity, identityOrigin = in.Identity, "source"
			}
			title := work.Title
			if title == "" {
				title = in.Title
			}
			if _, err = tx.Exec(`UPDATE work_contexts SET identity=?,identity_origin=?,title=?,source=CASE WHEN source='' THEN ? ELSE source END,source_id=CASE WHEN source_id='' THEN ? ELSE source_id END,root_key=CASE WHEN root_key='' THEN ? ELSE root_key END,source_path=CASE WHEN source_path='' THEN ? ELSE source_path END,path_kind=CASE WHEN path_kind='' THEN ? ELSE path_kind END,updated_at=? WHERE id=?`,
				identity, identityOrigin, title, in.Source, in.SourceID, in.RootKey, in.SourcePath, in.PathKind, stamp(), work.ID); err != nil {
				return err
			}
			targetID = work.ID
			return linkWorkReferences(tx, work.ID, in)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		id, err := newWorkflowID("work_")
		if err != nil {
			return err
		}
		now := stamp()
		origin := "source"
		if in.Identity == "" {
			origin = "none"
		}
		if _, err = tx.Exec(`INSERT INTO work_contexts(id,context_key,identity,identity_origin,title,source,source_id,root_key,source_path,path_kind,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, key, in.Identity, origin, in.Title, in.Source, in.SourceID, in.RootKey, in.SourcePath, in.PathKind, now, now); err != nil {
			return err
		}
		targetID = id
		return linkWorkReferences(tx, id, in)
	})
	if err != nil {
		return domain.WorkContext{}, err
	}
	return s.GetWorkContext(targetID)
}

func (s *Store) GetWorkContext(id string) (domain.WorkContext, error) {
	return scanWorkContext(s.db.QueryRow(workContextSelect+` WHERE id=?`, strings.TrimSpace(id)))
}

// EnrichWorkContextFromSource fills missing source-derived identity and media
// location fields without replacing manual corrections already saved by a user.
func (s *Store) EnrichWorkContextFromSource(id, identity, rootKey, sourcePath, pathKind string) (domain.WorkContext, error) {
	id, identity = strings.TrimSpace(id), strings.TrimSpace(identity)
	rootKey, sourcePath, pathKind = strings.TrimSpace(rootKey), strings.TrimSpace(sourcePath), strings.TrimSpace(pathKind)
	err := s.withTx(func(tx *sql.Tx) error {
		var work domain.WorkContext
		if err := tx.QueryRow(`SELECT id,identity,identity_origin,source,source_id,root_key,source_path,path_kind FROM work_contexts WHERE id=?`, id).
			Scan(&work.ID, &work.Identity, &work.IdentityOrigin, &work.Source, &work.SourceID, &work.RootKey, &work.SourcePath, &work.PathKind); err != nil {
			return err
		}
		if work.IdentityOrigin != "manual" && work.Identity == "" && identity != "" {
			work.Identity, work.IdentityOrigin = identity, "source"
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
			return err
		}
		return linkWorkReferences(tx, id, WorkContextInput{Identity: work.Identity, Source: work.Source, SourceID: work.SourceID, RootKey: work.RootKey, SourcePath: work.SourcePath, PathKind: work.PathKind})
	})
	if err != nil {
		return domain.WorkContext{}, err
	}
	return s.GetWorkContext(id)
}

func (s *Store) SetWorkContextIdentity(id, identity string) (domain.WorkContext, error) {
	id, identity = strings.TrimSpace(id), strings.TrimSpace(identity)
	if id == "" || identity == "" {
		return domain.WorkContext{}, errors.New("work id and identity are required")
	}
	err := s.withTx(func(tx *sql.Tx) error {
		var previous string
		if err := tx.QueryRow(`SELECT identity FROM work_contexts WHERE id=?`, id).Scan(&previous); err != nil {
			return err
		}
		if previous == identity {
			return nil
		}
		now := stamp()
		if _, err := tx.Exec(`UPDATE work_contexts SET identity=?,identity_origin='manual',updated_at=? WHERE id=?`, identity, now, id); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO work_identity_events(work_id,previous_identity,next_identity,created_at) VALUES(?,?,?,?)`, id, previous, identity, now)
		return err
	})
	if err != nil {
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
	return s.withTx(func(tx *sql.Tx) error {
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
		return nil
	})
}

func (s *Store) ListWorkContextOperations(workID string, limit int) ([]domain.Operation, error) {
	if limit < 1 || limit > 200 {
		return nil, errors.New("invalid operation pagination")
	}
	return queryAll(s.db, operationSummarySelect+` WHERE work_context_id=? AND workflow_candidate_id='' ORDER BY updated_at DESC,id DESC LIMIT ?`, func(r *sql.Rows) (domain.Operation, error) {
		return scanOperationSummary(r)
	}, workID, limit)
}

func (s *Store) ListWorkContextCandidates(workID string) ([]string, error) {
	return queryAll(s.db, `SELECT candidate_id FROM work_context_candidates WHERE work_id=? ORDER BY linked_at DESC,candidate_id`, func(r *sql.Rows) (string, error) {
		var id string
		return id, r.Scan(&id)
	}, workID)
}

func (s *Store) ListWorkContextFiles(workID string) ([]WorkContextFileReference, error) {
	return queryAll(s.db, `SELECT root_key,source_path,path_kind,linked_at FROM work_context_files WHERE work_id=? ORDER BY linked_at,root_key,source_path`, func(r *sql.Rows) (WorkContextFileReference, error) {
		var item WorkContextFileReference
		return item, r.Scan(&item.Root, &item.Path, &item.PathKind, &item.LinkedAt)
	}, workID)
}

func (s *Store) UnlinkWorkContextFile(workID, rootKey, sourcePath string) error {
	_, err := s.db.Exec(`DELETE FROM work_context_files WHERE work_id=? AND root_key=? AND source_path=?`, workID, rootKey, sourcePath)
	return err
}

func (s *Store) LinkWorkContextSidecar(workID, rootKey, sidecarPath, videoPath, pathKind string) error {
	return s.withTx(func(tx *sql.Tx) error {
		now := stamp()
		if _, err := tx.Exec(`INSERT OR IGNORE INTO work_context_files(work_id,root_key,source_path,path_kind,linked_at) VALUES(?,?,?,?,?)`, workID, rootKey, sidecarPath, pathKind, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM work_context_sidecars WHERE work_id=? AND root_key=? AND sidecar_path=?`, workID, rootKey, sidecarPath); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT OR IGNORE INTO work_context_sidecars(work_id,root_key,sidecar_path,video_path,linked_at) VALUES(?,?,?,?,?)`, workID, rootKey, sidecarPath, videoPath, now)
		return err
	})
}

func (s *Store) ListWorkContextSidecars(workID string) ([]WorkContextSidecarReference, error) {
	return queryAll(s.db, `SELECT root_key,sidecar_path,video_path,linked_at FROM work_context_sidecars WHERE work_id=? ORDER BY linked_at,root_key,video_path,sidecar_path`, func(r *sql.Rows) (WorkContextSidecarReference, error) {
		var item WorkContextSidecarReference
		return item, r.Scan(&item.Root, &item.Path, &item.VideoPath, &item.LinkedAt)
	}, workID)
}

func (s *Store) UnlinkWorkContextSidecar(workID, rootKey, sidecarPath, videoPath string) error {
	return s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM work_context_sidecars WHERE work_id=? AND root_key=? AND sidecar_path=? AND video_path=?`, workID, rootKey, sidecarPath, videoPath); err != nil {
			return err
		}
		var remaining int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM work_context_sidecars WHERE work_id=? AND root_key=? AND sidecar_path=?`, workID, rootKey, sidecarPath).Scan(&remaining); err != nil {
			return err
		}
		if remaining == 0 {
			_, err := tx.Exec(`DELETE FROM work_context_files WHERE work_id=? AND root_key=? AND source_path=?`, workID, rootKey, sidecarPath)
			return err
		}
		return nil
	})
}

func (s *Store) ListWorkContextSources(workID string) ([]WorkContextSourceReference, error) {
	return queryAll(s.db, `SELECT source,source_id,linked_at FROM work_context_sources WHERE work_id=? ORDER BY linked_at,source,source_id`, func(r *sql.Rows) (WorkContextSourceReference, error) {
		var item WorkContextSourceReference
		return item, r.Scan(&item.Source, &item.SourceID, &item.LinkedAt)
	}, workID)
}

type workContextScanner interface{ Scan(...any) error }

func scanWorkContext(row workContextScanner) (domain.WorkContext, error) {
	var work domain.WorkContext
	err := row.Scan(&work.ID, &work.Identity, &work.IdentityOrigin, &work.Title, &work.Source, &work.SourceID, &work.RootKey, &work.SourcePath, &work.PathKind, &work.CreatedAt, &work.UpdatedAt)
	return work, err
}
