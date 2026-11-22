#!/usr/bin/env python3
"""Exercise a complete isolated workflow through diff review and file movement."""

import http.server
import json
import os
import pathlib
import socket
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request


class FakeMetaTube(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_GET(self):
        path = urllib.parse.urlparse(self.path).path
        if path == "/v1/providers":
            body = {"data": {"movie_providers": {"JAV321": "Fixture"}}}
        elif path == "/v1/db/version":
            body = {"data": {"version": "fixture-1"}}
        elif path == "/v1/movies/search":
            body = {"data": [movie()]}
        elif path == "/v1/movies/JAV321/fixture-movie":
            body = {"data": movie()}
        else:
            self.send_error(404)
            return
        payload = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)


def movie():
    return {
        "id": "fixture-movie",
        "number": "IPX-535",
        "title": "Acceptance Sample",
        "provider": "JAV321",
        "homepage": "https://javdb.com/v/fixture",
        "score": 8.2,
        "actors": ["Fixture Actor"],
        "release_date": "2024-01-02",
        "summary": "Local acceptance fixture",
        "runtime": 120,
        "genres": [],
        "preview_images": [],
    }


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def request(base, path, method="GET", data=None):
    payload = None if data is None else json.dumps(data).encode()
    req = urllib.request.Request(
        base + path,
        data=payload,
        method=method,
        headers={"Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(req, timeout=5) as response:
            raw = response.read()
            return json.loads(raw) if raw else {}
    except urllib.error.HTTPError as exc:
        raise RuntimeError(
            f"{method} {path} returned {exc.code}: "
            f"{exc.read().decode(errors='replace')[:300]}"
        ) from exc


def wait_for(predicate, message, timeout=15):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        result = predicate()
        if result:
            return result
        time.sleep(0.1)
    raise RuntimeError(message)


def main():
    project = pathlib.Path(__file__).resolve().parents[1]
    executable = project / "bin" / "avda"
    if not executable.is_file():
        raise RuntimeError("build AVDA first with `make build`")

    with tempfile.TemporaryDirectory(prefix="avda-workflow-smoke-") as temp:
        root = pathlib.Path(temp)
        import_root, library_root = root / "import", root / "library"
        import_root.mkdir()
        library_root.mkdir()
        (import_root / "IPX-535 acceptance sample.mkv").write_bytes(
            b"isolated acceptance fixture only"
        )

        meta_port, app_port = free_port(), free_port()
        meta_server = http.server.ThreadingHTTPServer(
            ("127.0.0.1", meta_port), FakeMetaTube
        )
        meta_thread = threading.Thread(target=meta_server.serve_forever, daemon=True)
        meta_thread.start()

        env = os.environ.copy()
        for key in list(env):
            if key.startswith(
                (
                    "AVDA_METATUBE_",
                    "AVDA_NOTION_",
                    "AVDA_JELLYFIN_",
                    "AVDA_JAVDB_",
                )
            ) or key in (
                "AVDA_ADMIN_TOKEN",
                "AVDA_CHROMIUM_PATH",
            ):
                env.pop(key, None)
        env.update(
            {
                "AVDA_ADDR": f"127.0.0.1:{app_port}",
                "AVDA_DB_PATH": str(root / "avda.db"),
                "AVDA_IMPORT_ROOT": str(import_root),
                "AVDA_LIBRARY_ROOT": str(library_root),
                "AVDA_METATUBE_URL": f"http://127.0.0.1:{meta_port}",
            }
        )
        app = subprocess.Popen(
            [str(executable)],
            cwd=project,
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
        )
        base = f"http://127.0.0.1:{app_port}/api/v1"
        try:
            def ready():
                if app.poll() is not None:
                    output = app.stdout.read()[-1200:] if app.stdout else ""
                    raise RuntimeError(f"AVDA exited early: {output}")
                try:
                    return request(base, "/health").get("status") == "ok"
                except Exception:
                    return False

            wait_for(ready, "isolated AVDA server did not become ready")
            workflow = request(
                base,
                "/workflows",
                "POST",
                {
                    "name": "Isolated acceptance",
                    "enabled": True,
                    "steps": [
                        {
                            "id": "lookup",
                            "kind": "metadata.lookup",
                            "mode": "automatic",
                            "config": {"adapters": ["metatube"], "data_policy": "skip"},
                        },
                        {
                            "id": "preview",
                            "kind": "files.preview",
                            "mode": "automatic",
                            "config": {
                                "directory_layout": "identity",
                                "multi_actor_policy": "separate",
                            },
                        },
                        {
                            "id": "move",
                            "kind": "files.apply",
                            "mode": "confirm",
                            "config": {},
                        },
                    ],
                    "scan": {
                        "enabled": False,
                        "interval_minutes": 1,
                        "stable_seconds": 0,
                        "recursive": True,
                    },
                },
            )["workflow"]

            def start_scan(workflow_id):
                return request(
                    base,
                    f"/workflows/{workflow_id}/scan",
                    "POST",
                    {},
                )["run"]

            def get_run(workflow_id, run_id):
                items = request(base, f"/workflows/{workflow_id}/runs")["items"]
                return next((item for item in items if item["id"] == run_id), None)

            first_run = start_scan(workflow["id"])
            first_done = wait_for(
                lambda: (
                    run
                    if (run := get_run(workflow["id"], first_run["id"]))
                    and run["status"] in ("succeeded", "failed", "cancelled")
                    else None
                ),
                "initial observation scan did not finish",
            )
            if first_done["status"] != "succeeded":
                raise RuntimeError(f"initial observation scan failed: {first_done}")

            second_run = start_scan(workflow["id"])

            def waiting_candidate():
                items = request(
                    base,
                    f"/workflows/{workflow['id']}/runs/{second_run['id']}/candidates",
                )["items"]
                return next(
                    (item for item in items if item["status"] == "needs_confirmation"),
                    None,
                )

            candidate = wait_for(
                waiting_candidate,
                "stable video did not pause before moving files",
            )
            if candidate.get("current_step") != "move":
                raise RuntimeError(f"expected confirmation at file move, got {candidate}")
            request(
                base,
                f"/workflows/{workflow['id']}/runs/{second_run['id']}/candidates/{candidate['id']}/confirm",
                "POST",
                {"confirmed": True},
            )

            def finished_pair():
                items = request(
                    base,
                    f"/workflows/{workflow['id']}/runs/{second_run['id']}/candidates",
                )["items"]
                run = get_run(workflow["id"], second_run["id"])
                if items and run and items[0]["status"] in (
                    "succeeded",
                    "failed",
                    "needs_review",
                ) and run["status"] in ("succeeded", "failed"):
                    return items[0], run
                return None

            final_candidate, final_run = wait_for(
                finished_pair,
                "confirmed workflow candidate did not finish",
            )
            if final_candidate["status"] != "succeeded" or final_run["status"] != "succeeded":
                raise RuntimeError(
                    "workflow failed: candidate="
                    + json.dumps(final_candidate, ensure_ascii=False)
                    + " run="
                    + json.dumps(final_run, ensure_ascii=False)
                )

            operation_response = request(
                base, f"/operations/{final_candidate['operation_id']}"
            )
            operation = operation_response.get("operation", operation_response)
            result_text = json.dumps(operation.get("result", {}), ensure_ascii=False)
            if operation.get("kind") != "files.apply" or operation.get("status") != "succeeded":
                raise RuntimeError(f"expected successful file move: {operation}")
            if not operation.get("result", {}).get("target_directory"):
                raise RuntimeError(f"move receipt omitted its target directory: {operation}")
            target = library_root / operation["result"]["target_directory"]
            video_files = [
                item.get("path")
                for item in operation["result"].get("files", [])
                if item.get("kind") == "video" and item.get("path")
            ]
            if not video_files or not (target / video_files[0]).is_file():
                raise RuntimeError(f"video was not published to target: {target}; files={video_files}")
            if not (target / "IPX-535.nfo").is_file():
                raise RuntimeError(f"normalized identity NFO was not generated: {target}")
            if (import_root / "IPX-535 acceptance sample.mkv").exists():
                raise RuntimeError("confirmed source video was not removed after target publication")

            automatic_source = import_root / "ABP-123 automatic sample.mkv"
            automatic_source.write_bytes(b"isolated automatic move fixture")
            automatic_workflow = request(
                base,
                "/workflows",
                "POST",
                {
                    "name": "Isolated automatic move",
                    "enabled": True,
                    "steps": [
                        {"id": "lookup", "kind": "metadata.lookup", "mode": "automatic", "config": {"data_policy": "skip"}},
                        {"id": "preview", "kind": "files.preview", "mode": "automatic", "config": {"directory_layout": "identity"}},
                        {"id": "move", "kind": "files.apply", "mode": "automatic", "config": {}},
                    ],
                    "scan": {"enabled": False, "interval_minutes": 1, "stable_seconds": 0, "recursive": True},
                },
            )["workflow"]
            observation_run = start_scan(automatic_workflow["id"])
            observation_done = wait_for(
                lambda: (
                    run
                    if (run := get_run(automatic_workflow["id"], observation_run["id"]))
                    and run["status"] in ("succeeded", "failed", "cancelled")
                    else None
                ),
                "automatic workflow observation scan did not finish",
            )
            if observation_done["status"] != "succeeded":
                raise RuntimeError(f"automatic workflow observation failed: {observation_done}")
            automatic_run = start_scan(automatic_workflow["id"])

            def automatic_finished():
                items = request(
                    base,
                    f"/workflows/{automatic_workflow['id']}/runs/{automatic_run['id']}/candidates",
                )["items"]
                run = get_run(automatic_workflow["id"], automatic_run["id"])
                candidate = next((item for item in items if item["status"] == "succeeded"), None)
                if candidate and run and run["status"] == "succeeded":
                    return candidate
                failed = next((item for item in items if item["status"] in ("failed", "needs_review")), None)
                if failed or run and run["status"] == "failed":
                    raise RuntimeError(f"automatic move workflow failed: candidate={failed} run={run}")
                return None

            automatic_candidate = wait_for(
                automatic_finished,
                "automatic workflow did not finish moving its fixture file",
            )
            automatic_operation_response = request(
                base, f"/operations/{automatic_candidate['operation_id']}"
            )
            automatic_operation = automatic_operation_response.get("operation", automatic_operation_response)
            if automatic_operation.get("kind") != "files.apply" or automatic_operation.get("status") != "succeeded":
                raise RuntimeError(f"automatic file apply did not succeed: {automatic_operation}")
            automatic_target = library_root / automatic_operation["result"]["target_directory"]
            automatic_video = next(
                (item.get("path") for item in automatic_operation["result"].get("files", []) if item.get("kind") == "video"),
                "",
            )
            if not automatic_video or not (automatic_target / automatic_video).is_file():
                raise RuntimeError(f"automatic move target is missing: {automatic_target}")
            if automatic_source.exists():
                raise RuntimeError("automatic workflow left its source file behind")

            print(
                "PASS: isolated workflow scan, identity-only metadata policy, "
                "read-only planning, manual and automatic file moves, identity NFO, "
                "and source cleanup after publication"
            )
        finally:
            app.terminate()
            try:
                app.wait(timeout=5)
            except subprocess.TimeoutExpired:
                app.kill()
                app.wait(timeout=5)
            meta_server.shutdown()


if __name__ == "__main__":
    main()
