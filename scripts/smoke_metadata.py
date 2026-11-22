#!/usr/bin/env python3
"""Verify persisted metadata tasks against local fixture services and sample files.

No real services, credentials, media libraries or account writes are used.
"""
import argparse
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request


class Fixture(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_GET(self):
        movie = dict(id='ipx00535', number='IPX-535', title='Local fixture title',
                     provider='JAV321', actors=['Fixture Actor'], runtime=120)
        if self.path.startswith('/v1/movies/search?'):
            body = {'data': [movie]}
        elif self.path == '/v1/movies/JAV321/ipx00535':
            body = {'data': movie}
        else:
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.end_headers()
        self.wfile.write(json.dumps(body).encode())

    def do_POST(self):
        # The second selected service fails, exercising durable partial results.
        self.send_response(503)
        self.send_header('Content-Type', 'application/json')
        self.end_headers()
        self.wfile.write(b'{"error":"fixture unavailable"}')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary', default='bin/avda')
    args = parser.parse_args()
    binary = str(Path(args.binary).resolve())
    fixture = ThreadingHTTPServer(('127.0.0.1', 0), Fixture)
    threading.Thread(target=fixture.serve_forever, daemon=True).start()
    process = None
    try:
        with tempfile.TemporaryDirectory(prefix='avda-metadata-') as folder:
            root = Path(folder)
            source = root/'incoming'
            source.mkdir()
            sample = source/'IPX-535'
            sample.mkdir()
            (sample/'IPX-535.mp4').write_bytes(b'isolated sample video')
            (sample/'IPX-535.zh.srt').write_text('isolated subtitle', encoding='utf-8')
            library = root/'library'
            library.mkdir()
            before = {str(p.relative_to(source)): hashlib.sha256(p.read_bytes()).hexdigest()
                      for p in source.rglob('*') if p.is_file()}
            with socket.socket() as sock:
                sock.bind(('127.0.0.1', 0))
                port = sock.getsockname()[1]
            base = f'http://127.0.0.1:{port}'
            endpoint = f'http://127.0.0.1:{fixture.server_port}'
            env = {k: v for k, v in os.environ.items() if not k.startswith('AVDA_')}
            env.update(AVDA_ADDR=f'127.0.0.1:{port}', AVDA_DB_PATH=str(root/'app.db'),
                       AVDA_METATUBE_URL=endpoint,
                       AVDA_IMPORT_ROOT=str(source), AVDA_LIBRARY_ROOT=str(library))
            log = open(root/'server.log', 'w+')

            def call(path, body=None, method=None):
                data = None if body is None else json.dumps(body).encode()
                req = urllib.request.Request(base+'/api/v1'+path, data=data, method=method,
                                             headers={'Content-Type': 'application/json'})
                try:
                    response = urllib.request.urlopen(req, timeout=10)
                except urllib.error.HTTPError as error:
                    response = error
                with response:
                    return response.status, json.load(response)

            def wait_for(fn, timeout=15):
                deadline = time.monotonic()+timeout
                while time.monotonic() < deadline:
                    try:
                        result = fn()
                        if result:
                            return result
                    except (OSError, urllib.error.URLError):
                        pass
                    time.sleep(.05)
                raise AssertionError('timed out waiting for metadata task')

            def start():
                nonlocal process
                process = subprocess.Popen([binary], env=env, stdout=log, stderr=log)
                wait_for(lambda: call('/health')[0] == 200)

            def stop():
                if process and process.poll() is None:
                    process.terminate()
                    process.wait(timeout=10)

            def detail(task_id):
                status, body = call('/tasks/'+task_id)
                assert status == 200, body
                return body['task']

            def reviewed(task_id):
                task = detail(task_id)
                if task['status'] == 'failed':
                    raise AssertionError(task)
                return task if task['status'] == 'needs_review' else None

            try:
                start()
                status, body = call('/tasks', dict(identity='IPX-535', mode='metadata',
                    adapters=['metatube', 'r18dev'], source_relative_path='IPX-535'))
                assert status in (200, 201), body
                task_id = body['task']['id']
                task = wait_for(lambda: reviewed(task_id))
                result = task['metadata_result']
                assert result['metadata']['title'] == 'Local fixture title', result
                assert result['needs_review'], 'partial failure must require review'
                assert len(result['outcomes']) == 2, result
                plan = task['file_plan']
                assert plan.get('version') and len([entry for entry in plan['entries'] if entry['kind'] != 'generated_nfo']) == 2, plan
                assert not plan.get('blockers'), plan
                stop()
                start()
                reloaded = detail(task_id)
                assert reloaded['metadata_result'] == result
                assert reloaded['file_plan'] == plan
                status, body = call('/tasks/'+task_id+'/overrides',
                    {'overrides': {'title': {'value': 'My manual title', 'locked': True}}}, method='PATCH')
                assert status == 200, body
                changed = wait_for(lambda: reviewed(task_id))
                assert changed['metadata_result']['metadata']['title'] == 'My manual title', changed
                stop()
                start()
                assert detail(task_id)['metadata_result']['metadata']['title'] == 'My manual title'
                after = {str(p.relative_to(source)): hashlib.sha256(p.read_bytes()).hexdigest()
                         for p in source.rglob('*') if p.is_file()}
                assert before == after, 'preview altered source files'
                assert list(library.iterdir()) == [], 'preview wrote into output library'
                print('PASS: durable metadata task, partial-source failure, read-only file plan, restart persistence, locked manual override')
            finally:
                stop()
                log.close()
    finally:
        if process and process.poll() is None:
            process.terminate()
            process.wait(timeout=10)
        fixture.shutdown()
        fixture.server_close()


if __name__ == '__main__':
    main()
