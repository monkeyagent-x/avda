CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS actor_directory_audits (
 id TEXT PRIMARY KEY,
 status TEXT NOT NULL,
 task_json TEXT NOT NULL,
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS actor_directory_audits_recent ON actor_directory_audits(updated_at DESC);
CREATE TABLE IF NOT EXISTS integration_credentials (
 name TEXT PRIMARY KEY,
 ciphertext BLOB NOT NULL CHECK(length(ciphertext) > 0 AND length(ciphertext) <= 131072),
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS integration_preferences (
 key TEXT PRIMARY KEY,
 value TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS javdb_actor_filmography_cache (
 actor_key TEXT PRIMARY KEY,
 actor_id TEXT NOT NULL,
 actor_name TEXT NOT NULL,
 payload_json TEXT NOT NULL,
 cached_at TEXT NOT NULL,
 expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS javdb_actor_filmography_expiry ON javdb_actor_filmography_cache(expires_at);
CREATE TABLE IF NOT EXISTS aria2_instances (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL,
 rpc_url TEXT NOT NULL,
 enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
 secret_ciphertext BLOB NOT NULL DEFAULT X'',
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS operations (
 id TEXT PRIMARY KEY,
 kind TEXT NOT NULL,
 status TEXT NOT NULL,
 media_key TEXT NOT NULL DEFAULT '',
 work_context_id TEXT REFERENCES work_contexts(id) ON DELETE SET NULL,
 workflow_candidate_id TEXT NOT NULL DEFAULT '',
 inbox_closed_at TEXT NOT NULL DEFAULT '',
 group_id TEXT NOT NULL DEFAULT '',
 retry_of TEXT NOT NULL DEFAULT '',
 idempotency_key TEXT NOT NULL DEFAULT '',
 input_json TEXT NOT NULL,
 result_json TEXT NOT NULL DEFAULT '',
	progress_json TEXT NOT NULL DEFAULT '',
 error_code TEXT NOT NULL DEFAULT '',
 error_message TEXT NOT NULL DEFAULT '',
 attempts INTEGER NOT NULL DEFAULT 0,
 max_attempts INTEGER NOT NULL DEFAULT 3,
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL,
 CHECK(work_context_id IS NULL OR workflow_candidate_id='')
);
CREATE TABLE IF NOT EXISTS operation_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 operation_id TEXT NOT NULL REFERENCES operations(id),
 type TEXT NOT NULL,
 message TEXT NOT NULL,
 created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS rescrape_batch_items (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE CASCADE,
 item_index INTEGER NOT NULL,
 target_path TEXT NOT NULL,
 number TEXT NOT NULL,
 status TEXT NOT NULL,
 plan_version TEXT NOT NULL DEFAULT '',
 error_code TEXT NOT NULL DEFAULT '',
 error_message TEXT NOT NULL DEFAULT '',
 warnings_json TEXT NOT NULL DEFAULT '[]',
 blockers_json TEXT NOT NULL DEFAULT '[]',
 preview_result_json TEXT NOT NULL DEFAULT '',
 apply_status TEXT NOT NULL DEFAULT '',
 apply_error_code TEXT NOT NULL DEFAULT '',
 apply_error_message TEXT NOT NULL DEFAULT '',
 apply_result_json TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL,
 UNIQUE(operation_id, item_index)
);
CREATE INDEX IF NOT EXISTS rescrape_batch_items_op ON rescrape_batch_items(operation_id, item_index);
CREATE TABLE IF NOT EXISTS work_contexts (
 id TEXT PRIMARY KEY,
 context_key TEXT NOT NULL UNIQUE,
 identity TEXT NOT NULL DEFAULT '',
 identity_origin TEXT NOT NULL DEFAULT 'source' CHECK(identity_origin IN ('source','manual','none')),
 title TEXT NOT NULL DEFAULT '',
 source TEXT NOT NULL DEFAULT '',
 source_id TEXT NOT NULL DEFAULT '',
 root_key TEXT NOT NULL DEFAULT '',
 source_path TEXT NOT NULL DEFAULT '',
 path_kind TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS work_identity_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 work_id TEXT NOT NULL REFERENCES work_contexts(id),
 previous_identity TEXT NOT NULL,
 next_identity TEXT NOT NULL,
 created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS work_identity_events_recent ON work_identity_events(work_id,created_at DESC,id DESC);
CREATE TABLE IF NOT EXISTS work_context_sources (
 work_id TEXT NOT NULL REFERENCES work_contexts(id) ON DELETE CASCADE,
 source TEXT NOT NULL,
 source_id TEXT NOT NULL,
 linked_at TEXT NOT NULL,
 PRIMARY KEY(work_id,source,source_id)
);
CREATE INDEX IF NOT EXISTS work_context_sources_recent ON work_context_sources(work_id,linked_at DESC);
CREATE TABLE IF NOT EXISTS work_context_files (
 work_id TEXT NOT NULL REFERENCES work_contexts(id) ON DELETE CASCADE,
 root_key TEXT NOT NULL,
 source_path TEXT NOT NULL,
 path_kind TEXT NOT NULL DEFAULT '',
 linked_at TEXT NOT NULL,
 PRIMARY KEY(work_id,root_key,source_path)
);
CREATE INDEX IF NOT EXISTS work_context_files_recent ON work_context_files(work_id,linked_at DESC);
CREATE TABLE IF NOT EXISTS work_context_sidecars (
 work_id TEXT NOT NULL REFERENCES work_contexts(id) ON DELETE CASCADE,
 root_key TEXT NOT NULL,
 sidecar_path TEXT NOT NULL,
 video_path TEXT NOT NULL,
 linked_at TEXT NOT NULL,
 PRIMARY KEY(work_id,root_key,sidecar_path,video_path)
);
CREATE INDEX IF NOT EXISTS work_context_sidecars_video ON work_context_sidecars(work_id,root_key,video_path);
CREATE TABLE IF NOT EXISTS work_context_candidates (
 work_id TEXT NOT NULL REFERENCES work_contexts(id) ON DELETE CASCADE,
 candidate_id TEXT NOT NULL,
 linked_at TEXT NOT NULL,
 PRIMARY KEY(work_id,candidate_id)
);
CREATE INDEX IF NOT EXISTS work_context_candidates_recent ON work_context_candidates(work_id,linked_at DESC);
CREATE TABLE IF NOT EXISTS workflows (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL,
 enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
 version INTEGER NOT NULL CHECK(version > 0),
 snapshot_json TEXT NOT NULL CHECK(length(snapshot_json) <= 1048576),
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS workflow_versions (
 workflow_id TEXT NOT NULL REFERENCES workflows(id),
 version INTEGER NOT NULL CHECK(version > 0),
 snapshot_json TEXT NOT NULL CHECK(length(snapshot_json) <= 1048576),
 created_at TEXT NOT NULL,
 PRIMARY KEY(workflow_id,version)
);
CREATE TABLE IF NOT EXISTS workflow_runs (
 id TEXT PRIMARY KEY,
 workflow_id TEXT NOT NULL REFERENCES workflows(id),
 workflow_version INTEGER NOT NULL CHECK(workflow_version > 0),
 status TEXT NOT NULL CHECK(status IN ('pending','running','succeeded','failed','cancelled')),
 trigger TEXT NOT NULL CHECK(trigger IN ('manual','schedule')),
 source TEXT NOT NULL DEFAULT '',
 candidate_count INTEGER NOT NULL DEFAULT 0 CHECK(candidate_count >= 0),
 created_at TEXT NOT NULL,
 started_at TEXT NOT NULL DEFAULT '',
 finished_at TEXT NOT NULL DEFAULT '',
 updated_at TEXT NOT NULL,
 error TEXT NOT NULL DEFAULT '',
 directory_config_json TEXT NOT NULL DEFAULT '',
 progress_message TEXT NOT NULL DEFAULT '',
 next_check_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS workflow_aria2_events (
 id TEXT PRIMARY KEY,
 instance_id TEXT NOT NULL,
 gid TEXT NOT NULL,
 workflow_id TEXT NOT NULL REFERENCES workflows(id),
 run_id TEXT NOT NULL REFERENCES workflow_runs(id),
 path TEXT NOT NULL,
 source_root_id TEXT NOT NULL DEFAULT '',
 source_path TEXT NOT NULL DEFAULT '',
 expected_size INTEGER NOT NULL CHECK(expected_size >= 0),
 observed_size INTEGER NOT NULL DEFAULT -1,
 observed_mtime INTEGER NOT NULL DEFAULT 0,
 first_seen_at TEXT NOT NULL DEFAULT '',
 last_seen_at TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','candidate_created','failed')),
 error TEXT NOT NULL DEFAULT '',
 UNIQUE(instance_id,gid,workflow_id,path)
);
CREATE TABLE IF NOT EXISTS workflow_scan_observations (
 workflow_id TEXT NOT NULL REFERENCES workflows(id),
 path TEXT NOT NULL,
 size INTEGER NOT NULL CHECK(size >= 0),
 mtime INTEGER NOT NULL,
 first_seen_at TEXT NOT NULL,
 last_seen_at TEXT NOT NULL,
 PRIMARY KEY(workflow_id,path)
);
CREATE INDEX IF NOT EXISTS workflow_scan_observations_seen ON workflow_scan_observations(last_seen_at,workflow_id);
CREATE TABLE IF NOT EXISTS workflow_candidates (
 id TEXT PRIMARY KEY,
 run_id TEXT NOT NULL REFERENCES workflow_runs(id),
 workflow_id TEXT NOT NULL REFERENCES workflows(id),
 source_root_id TEXT NOT NULL DEFAULT '',
 source_path TEXT NOT NULL,
 release_item_id TEXT NOT NULL DEFAULT '',
 release_item_title TEXT NOT NULL DEFAULT '',
 identity TEXT NOT NULL DEFAULT '',
 fingerprint TEXT NOT NULL,
 size INTEGER NOT NULL CHECK(size >= 0),
 mtime INTEGER NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('discovered','pending','running','needs_confirmation','succeeded','failed','cancelled','skipped','needs_review')),
 current_step TEXT NOT NULL DEFAULT '',
 operation_id TEXT NOT NULL DEFAULT '',
 overrides_json TEXT NOT NULL DEFAULT '{}',
 retry_count INTEGER NOT NULL DEFAULT 0 CHECK(retry_count >= 0),
 step_attempts_json TEXT NOT NULL DEFAULT '{}',
 review_accepted_step TEXT NOT NULL DEFAULT '',
 error TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL,
 UNIQUE(workflow_id,fingerprint)
);
-- Fingerprints survive history cleanup so old files/releases are not processed
-- a second time after their detailed run and candidate rows have been pruned.
CREATE TABLE IF NOT EXISTS workflow_candidate_fingerprints (
 workflow_id TEXT NOT NULL REFERENCES workflows(id),
 fingerprint TEXT NOT NULL,
 release_item_id TEXT NOT NULL DEFAULT '',
 archived_at TEXT NOT NULL,
 PRIMARY KEY(workflow_id,fingerprint)
);
CREATE UNIQUE INDEX IF NOT EXISTS workflow_candidate_fingerprints_release_item
 ON workflow_candidate_fingerprints(workflow_id,release_item_id) WHERE release_item_id!='';
-- Keep aria2 callback idempotency after the associated workflow run is removed.
CREATE TABLE IF NOT EXISTS workflow_aria2_dedup (
 instance_id TEXT NOT NULL,
 gid TEXT NOT NULL,
 workflow_id TEXT NOT NULL REFERENCES workflows(id),
 archived_at TEXT NOT NULL,
 PRIMARY KEY(instance_id,gid,workflow_id)
);
CREATE TABLE IF NOT EXISTS release_subscriptions (
 id TEXT PRIMARY KEY,
	external_provider TEXT NOT NULL DEFAULT '',
	external_type TEXT NOT NULL DEFAULT '',
	external_id TEXT NOT NULL DEFAULT '',
 workflow_id TEXT NOT NULL DEFAULT '',
 name TEXT NOT NULL,
 target_type TEXT NOT NULL CHECK(target_type IN ('number_prefix','actress','series')),
 target_value TEXT NOT NULL,
 enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
 interval_minutes INTEGER NOT NULL CHECK(interval_minutes BETWEEN 15 AND 10080),
 include_existing INTEGER NOT NULL DEFAULT 0 CHECK(include_existing IN (0,1)),
 baseline_complete INTEGER NOT NULL DEFAULT 0 CHECK(baseline_complete IN (0,1)),
 sources_json TEXT NOT NULL DEFAULT '[]',
 avda_list_id TEXT NOT NULL DEFAULT '',
 javdb_list_id TEXT NOT NULL DEFAULT '',
 javdb_add_mode TEXT NOT NULL DEFAULT 'manual' CHECK(javdb_add_mode IN ('off','manual','automatic')),
 start_after TEXT NOT NULL DEFAULT '',
 last_checked_at TEXT NOT NULL DEFAULT '',
 last_success_at TEXT NOT NULL DEFAULT '',
 next_scan_at TEXT NOT NULL DEFAULT '',
 last_error TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS release_subscriptions_due ON release_subscriptions(enabled,next_scan_at);
CREATE TABLE IF NOT EXISTS release_items (
 id TEXT PRIMARY KEY,
 identity_key TEXT NOT NULL UNIQUE,
 number TEXT NOT NULL DEFAULT '',
 title TEXT NOT NULL,
 release_date TEXT NOT NULL DEFAULT '',
 cover_url TEXT NOT NULL DEFAULT '',
 actors_json TEXT NOT NULL DEFAULT '[]',
 gallery_json TEXT NOT NULL DEFAULT '[]',
 gallery_checked_at TEXT NOT NULL DEFAULT '',
 media_links_json TEXT NOT NULL DEFAULT '[]',
 media_checked_at TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'new' CHECK(status IN ('new','seen','ignored')),
 sources_json TEXT NOT NULL DEFAULT '[]',
 subscription_ids_json TEXT NOT NULL DEFAULT '[]',
 first_seen_at TEXT NOT NULL,
 last_seen_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS release_items_recent ON release_items(first_seen_at DESC,id);
CREATE TABLE IF NOT EXISTS release_lists (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL UNIQUE,
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS database_maintenance_state (
 id INTEGER PRIMARY KEY CHECK(id=1),
 last_cleanup_attempt_at TEXT NOT NULL DEFAULT '',
 last_cleanup_at TEXT NOT NULL DEFAULT '',
 last_cleanup_source TEXT NOT NULL DEFAULT '',
 last_cleanup_result_json TEXT NOT NULL DEFAULT '{}',
 last_cleanup_error TEXT NOT NULL DEFAULT '',
 last_automatic_cleanup_attempt_at TEXT NOT NULL DEFAULT '',
 last_automatic_cleanup_at TEXT NOT NULL DEFAULT '',
 last_automatic_cleanup_retention_days INTEGER NOT NULL DEFAULT 0,
 last_compaction_at TEXT NOT NULL DEFAULT '',
 last_compaction_attempt_at TEXT NOT NULL DEFAULT '',
 last_compaction_before_bytes INTEGER NOT NULL DEFAULT 0,
 last_compaction_after_bytes INTEGER NOT NULL DEFAULT 0,
 last_compaction_backup_name TEXT NOT NULL DEFAULT '',
 last_compaction_error TEXT NOT NULL DEFAULT ''
);
INSERT OR IGNORE INTO database_maintenance_state(id) VALUES(1);
CREATE TABLE IF NOT EXISTS release_list_items (
 list_id TEXT NOT NULL REFERENCES release_lists(id) ON DELETE CASCADE,
 item_id TEXT NOT NULL REFERENCES release_items(id) ON DELETE CASCADE,
 added_at TEXT NOT NULL,
 PRIMARY KEY(list_id,item_id)
);
CREATE INDEX IF NOT EXISTS release_list_items_recent ON release_list_items(list_id,added_at DESC);
CREATE INDEX IF NOT EXISTS operations_recent ON operations(updated_at DESC,id);
CREATE INDEX IF NOT EXISTS operations_group ON operations(group_id,created_at);
CREATE UNIQUE INDEX IF NOT EXISTS operations_idempotency ON operations(idempotency_key) WHERE idempotency_key!='';
CREATE UNIQUE INDEX IF NOT EXISTS operations_one_file_apply ON operations(group_id) WHERE kind='files.apply' AND group_id!='';
CREATE INDEX IF NOT EXISTS operation_events_operation ON operation_events(operation_id,id);
CREATE INDEX IF NOT EXISTS operation_events_created ON operation_events(created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS workflow_runs_recent ON workflow_runs(workflow_id,created_at DESC,id);
CREATE INDEX IF NOT EXISTS workflow_candidates_run ON workflow_candidates(run_id,created_at,id);
CREATE INDEX IF NOT EXISTS workflow_aria2_events_run ON workflow_aria2_events(run_id,status,path);
CREATE TABLE IF NOT EXISTS auth_users (
 id TEXT PRIMARY KEY,
 username TEXT NOT NULL UNIQUE,
 display_name TEXT NOT NULL DEFAULT '',
 role TEXT NOT NULL DEFAULT 'admin' CHECK(role IN ('admin')),
 password_hash TEXT NOT NULL,
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL,
 last_login_at TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS auth_users_username_lower ON auth_users(LOWER(username));
CREATE TABLE IF NOT EXISTS auth_sessions (
 id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES auth_users(id) ON DELETE CASCADE,
 token_hash TEXT NOT NULL UNIQUE,
 user_agent TEXT NOT NULL DEFAULT '',
 ip_address TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL,
 last_seen_at TEXT NOT NULL,
 expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS auth_sessions_user ON auth_sessions(user_id, expires_at DESC);
CREATE INDEX IF NOT EXISTS auth_sessions_expiry ON auth_sessions(expires_at);
CREATE TABLE IF NOT EXISTS api_keys (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL,
 key_prefix TEXT NOT NULL,
 key_hash TEXT NOT NULL UNIQUE,
 user_id TEXT NOT NULL DEFAULT '',
 scopes_json TEXT NOT NULL DEFAULT '["*"]',
 created_at TEXT NOT NULL,
 last_used_at TEXT NOT NULL DEFAULT '',
 expires_at TEXT NOT NULL DEFAULT '',
 revoked_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS api_keys_active ON api_keys(revoked_at, created_at DESC);
