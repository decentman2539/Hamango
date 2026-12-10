"""Time each supplied server binary against the same synthetic library and database."""
import os
from http.cookiejar import CookieJar
import json
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile
import time
from urllib.request import HTTPCookieProcessor, ProxyHandler, Request, build_opener

if len(sys.argv) < 2:
    sys.exit("usage: python3 scripts/benchmark_startup.py BINARY [BINARY ...]")

with tempfile.TemporaryDirectory() as directory:
    root = Path(directory) / "library"
    sample = Path(directory) / "sample"
    shutil.copyfile(".local/library/Moon Atlas.cbz", sample)
    for series in range(3000):
        folder = root / str(series)
        folder.mkdir(parents=True)
        for volume in range(17 if series < 2000 else 16):
            os.link(sample, folder / f"{volume:02}.cbz")

    last_task_id = 0
    for binary in sys.argv[1:]:
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            address = f"127.0.0.1:{listener.getsockname()[1]}"
        client = build_opener(ProxyHandler({}), HTTPCookieProcessor(CookieJar()))

        def request(path, data=None, timeout=30):
            body = json.dumps(data).encode() if data is not None else None
            req = Request(f"http://{address}{path}", data=body,
                          headers={"Content-Type": "application/json"})
            with client.open(req, timeout=timeout) as response:
                return response.read()

        database = Path(directory) / "db"
        initialized = database.exists()
        start = time.monotonic()
        server = subprocess.Popen(
            [binary, "-library", str(root), "-database", str(database), "-listen", address],
        )
        try:
            deadline = start + 120
            while True:
                try:
                    request("/healthz", timeout=1)
                    break
                except OSError:
                    if server.poll() is not None or time.monotonic() >= deadline:
                        raise
                    time.sleep(.05)
            healthy = time.monotonic() - start
            request("/api/login" if initialized else "/api/claim",
                    {"email": "startup@example.test", "password": "startup-benchmark"})
            initial_count = json.loads(request("/api/shelf"))["total"]
            while True:
                tasks = json.loads(request("/api/tasks"))
                task = next((job for job in tasks if job["id"] > last_task_id), None)
                if task and task["state"] != "running":
                    break
                if time.monotonic() >= deadline:
                    raise TimeoutError("Startup scan did not finish")
                time.sleep(.1)
            report = task["report"]
            if task["state"] != "done" or report["books"] != 50000:
                raise RuntimeError(task)
            if json.loads(request("/api/shelf"))["total"] != report["books"]:
                raise RuntimeError("Published shelf count differs from the scan report")
            last_task_id = task["id"]
            elapsed = time.monotonic() - start
            status = Path(f"/proc/{server.pid}/status").read_text().splitlines()
            peak_kib = next(int(row.split()[1]) for row in status if row.startswith("VmHWM:"))
            print(f"{binary} healthy {healthy:.3f}s scan {last_task_id} verified {elapsed:.3f}s "
                  f"initial shelf {initial_count} opened {report['opened']} "
                  f"peak {peak_kib / 1024:.1f} MiB", flush=True)
        finally:
            server.terminate()
            server.wait()
