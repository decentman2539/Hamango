"""Linux: compare fresh imports with fixed foreground work, then wait for every book card."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from http.client import HTTPConnection
from http.cookies import SimpleCookie
import json
import math
from pathlib import Path
import socket
import sqlite3
import subprocess
import tempfile
import time


class Client:
    def __init__(self, port, cookie=""):
        self.conn = HTTPConnection("127.0.0.1", port, timeout=30)
        self.origin = f"http://127.0.0.1:{port}"
        self.cookie = cookie

    def request(self, path, body=None):
        headers = {"Cookie": self.cookie, "Origin": self.origin, "Content-Type": "application/json"}
        self.conn.request("GET" if body is None else "POST", path,
                          None if body is None else json.dumps(body), headers)
        response = self.conn.getresponse()
        data = response.read()
        if not 200 <= response.status < 300:
            raise RuntimeError(f"{path}: HTTP {response.status}")
        if response.getheader("Set-Cookie"):
            cookies = SimpleCookie(response.getheader("Set-Cookie"))
            self.cookie = "; ".join(f"{key}={c.value}" for key, c in cookies.items())
        self.job = response.getheader("X-Scan-Job-Id")
        if response.getheader("Content-Type", "").startswith("image/"):
            if not data:
                raise RuntimeError("Empty image")
            return data
        return json.loads(data) if data and response.getheader("Content-Type", "").startswith("application/json") else None


def peak_mib(pid):
    row = next(line for line in Path(f"/proc/{pid}/status").read_text().splitlines() if line.startswith("VmHWM:"))
    return round(int(row.split()[1]) / 1024, 1)


def run(server, port, work, log, args):
    client = Client(port)
    for _ in range(200):
        try:
            version = client.request("/version")
            break
        except OSError:
            client.conn.close()
            if server.poll() is not None:
                raise RuntimeError("Server exited before startup")
            time.sleep(.05)
    else:
        raise TimeoutError("Server startup")
    client.request("/api/claim", {"email": "bench@example.test", "password": "benchmark-local"})
    start = time.monotonic()
    source = client.request("/api/libraries", {"name": "Benchmark", "path": str(args.library.resolve()),
                                                "autoCollections": False, "imageSearch": False})
    job = client.job
    query = f"library={source['id']}&pageSize=30"
    shelf = "/api/books?" + query
    deadline = start + args.timeout
    while not client.request(shelf)["items"]:
        if time.monotonic() > deadline:
            raise TimeoutError("First visible book")
        time.sleep(.01)
    visible = time.monotonic()
    cookie = client.cookie

    def browse(worker):
        browser = Client(port, cookie)
        samples = []

        def fetch(key, path):
            t = time.monotonic()
            data = browser.request(path)
            samples.append((key, t, (time.monotonic() - t) * 1000))
            if key in ("page", "cover") and not isinstance(data, bytes):
                raise RuntimeError("Expected image")
            return data

        try:
            for n in range(args.rounds):
                time.sleep(max(0, visible + n * .1 - time.monotonic()))
                items = fetch("shelf", shelf)["items"]
                if not items or len(items) > 30 or any(b["libraryId"] != source["id"] for b in items):
                    raise RuntimeError("Invalid shelf scope")
                fetch("series", "/api/series?" + query + "&mixed=true")
                fetch("search", shelf + ("&q=a" if n % 2 else "&q=1"))
                book = items[(n + worker * 7) % len(items)]
                path = "/api/books/" + book["id"]
                fetch("detail", path)
                fetch("cover", path + "/cover?size=card")
                fetch("page", path + "/pages/" + str(1 + n % min(2, book["pages"])))
        finally:
            browser.conn.close()
        return samples

    def wait_scan():
        while True:
            status = client.request(f"/api/tasks/status?jobId={job}")
            if status["state"] == "done":
                return status, time.monotonic()
            if status["state"] != "running" or time.monotonic() > deadline:
                raise RuntimeError(f"Unexpected task state or timeout: {status['state']}")
            time.sleep(.02)

    # On a slow disk the scan can outlast the foreground traffic.
    with ThreadPoolExecutor(args.clients + 1) as pool:
        job_done = pool.submit(wait_scan)
        futures = [pool.submit(browse, i) for i in range(args.clients)]
        samples = [item for task in futures for item in task.result()]
        foreground = time.monotonic()
        peak = peak_mib(server.pid)
        status, scanned = job_done.result()
    expected = client.request(shelf)["total"]
    if expected != status["books"] or expected < 1:
        raise RuntimeError("Incomplete shelf")
    while True:
        warm = client.request("/api/admin/image-cache")["warm"]
        if not warm["running"]:
            with sqlite3.connect(f"file:{work}/cache/images.sqlite?mode=ro", uri=True) as db:
                cards = db.execute("SELECT count(*) FROM cover_state WHERE card IS NOT NULL").fetchone()[0]
            if cards == expected:
                break
        if time.monotonic() > deadline:
            raise TimeoutError(f"Card warmup: {warm}")
        time.sleep(.2)
    finished = time.monotonic()
    client.conn.close()

    def report(points):
        result = {}
        for key in sorted({p[0] for p in points}):
            values = sorted(ms for label, _, ms in points if label == key)
            result[key] = [len(values), round(values[math.ceil(.95 * len(values)) - 1], 2)]
        return result

    events = [json.loads(line) for line in log.read_text().splitlines() if '"msg":"scan.catalog"' in line]
    if not events or any(e["result"] != "ok" for e in events):
        raise RuntimeError("Missing or failed catalog scan")
    print(json.dumps(dict(version=version, books=expected, cards=cards,
                          first_ms=round(1000 * (visible - start)), scan_ms=round(1000 * (scanned - start)),
                          foreground_s=round(foreground - start, 2), finished_s=round(finished - start, 2),
                          foreground_peak_mib=peak, total_peak_mib=peak_mib(server.pid),
                          archive_read_bytes=sum(e["archive_read_bytes"] for e in events),
                          during_scan_n_p95_ms=report([p for p in samples if p[1] < scanned]),
                          all_n_p95_ms=report(samples)), indent=2))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("library", type=Path)
    parser.add_argument("--clients", type=int, default=4)
    parser.add_argument("--rounds", type=int, default=100, help="requests per route and client, paced at 10 rounds/s")
    parser.add_argument("--timeout", type=int, default=300)
    args = parser.parse_args()
    if min(args.rounds, args.clients, args.timeout) < 1 or not args.library.is_dir():
        parser.error("Expected a library directory and positive arguments")
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        (work / "empty").mkdir()
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        log = work / "service.log"
        with log.open("w") as output:
            proc = subprocess.Popen([args.binary.resolve(), "-library", work / "empty",
                                     "-database", work / "catalog.sqlite", "-listen", f"127.0.0.1:{port}"],
                                    stderr=output)
            try:
                run(proc, port, work, log, args)
            finally:
                proc.terminate()
                proc.wait(timeout=30)
