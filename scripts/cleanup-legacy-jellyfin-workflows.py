#!/usr/bin/env python3
"""Remove only workflow records that contain the retired jellyfin.refresh step."""

import json
import sqlite3
import sys


def contains_legacy_step(snapshot: str) -> bool:
    value = json.loads(snapshot)
    if not isinstance(value, dict):
        raise ValueError("workflow snapshot is not an object")
    steps = value.get("steps", [])
    if not isinstance(steps, list):
        raise ValueError("workflow snapshot steps is not a list")
    return any(isinstance(step, dict) and step.get("kind") == "jellyfin.refresh" for step in steps)


def placeholders(values):
    return ",".join("?" for _ in values)


def main(database_path: str) -> None:
    connection = sqlite3.connect(database_path, timeout=30)
    connection.execute("PRAGMA foreign_keys = ON")
    try:
        connection.execute("BEGIN IMMEDIATE")
        workflow_ids = set()
        for (workflow_id, snapshot) in connection.execute("SELECT id, snapshot_json FROM workflows"):
            if contains_legacy_step(snapshot):
                workflow_ids.add(workflow_id)
        for (workflow_id, snapshot) in connection.execute("SELECT workflow_id, snapshot_json FROM workflow_versions"):
            if contains_legacy_step(snapshot):
                workflow_ids.add(workflow_id)

        if not workflow_ids:
            connection.commit()
            print("没有包含旧 Jellyfin 工作流步骤的数据，无需清理。")
            return

        for workflow_id in workflow_ids:
            if workflow_id == "actor-directory-audit":
                raise RuntimeError("内置工作流意外包含旧步骤；为避免删除内置任务，清理已中止。")

        ids = sorted(workflow_ids)
        marks = placeholders(ids)
        run_ids = [row[0] for row in connection.execute(
            f"SELECT id FROM workflow_runs WHERE workflow_id IN ({marks})", ids
        )]
        candidate_ids = [row[0] for row in connection.execute(
            f"SELECT id FROM workflow_candidates WHERE workflow_id IN ({marks})", ids
        )]
        operation_ids = []
        if candidate_ids:
            operation_ids = [row[0] for row in connection.execute(
                f"SELECT id FROM operations WHERE workflow_candidate_id IN ({placeholders(candidate_ids)})",
                candidate_ids,
            )]

        deleted = {}

        def delete(sql, values):
            cursor = connection.execute(sql, values)
            deleted[sql.split()[2]] = cursor.rowcount

        if operation_ids:
            op_marks = placeholders(operation_ids)
            delete(f"DELETE FROM operation_events WHERE operation_id IN ({op_marks})", operation_ids)
            delete(f"DELETE FROM operations WHERE id IN ({op_marks})", operation_ids)

        delete(f"DELETE FROM workflow_aria2_events WHERE workflow_id IN ({marks})", ids)
        delete(f"DELETE FROM workflow_scan_observations WHERE workflow_id IN ({marks})", ids)
        delete(f"DELETE FROM workflow_candidates WHERE workflow_id IN ({marks})", ids)
        delete(f"DELETE FROM workflow_candidate_fingerprints WHERE workflow_id IN ({marks})", ids)
        delete(f"DELETE FROM workflow_aria2_dedup WHERE workflow_id IN ({marks})", ids)
        delete(f"DELETE FROM workflow_versions WHERE workflow_id IN ({marks})", ids)
        delete(f"DELETE FROM workflow_runs WHERE workflow_id IN ({marks})", ids)
        delete(f"DELETE FROM release_subscriptions WHERE workflow_id IN ({marks})", ids)
        delete(f"DELETE FROM workflows WHERE id IN ({marks})", ids)

        violations = list(connection.execute("PRAGMA foreign_key_check"))
        if violations:
            raise RuntimeError(f"database foreign-key check failed: {violations[:5]}")
        connection.commit()
        print(f"已清理 {len(ids)} 个旧工作流及其关联运行、候选、操作和订阅记录。")
    except Exception:
        connection.rollback()
        raise
    finally:
        connection.close()


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit("usage: cleanup-legacy-jellyfin-workflows.py DATABASE")
    main(sys.argv[1])
