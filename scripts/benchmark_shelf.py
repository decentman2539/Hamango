"""Measure authenticated shelf HTTP reads against the 50k synthetic catalog."""
import argparse
import http.cookiejar
import json
import math
from pathlib import Path
import socket
import sqlite3
import statistics
import subprocess
import tempfile
import time
import urllib.request

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("binary", type=Path)
parser.add_argument("--samples", type=int, default=50)
args = parser.parse_args()
if args.samples < 1:
    parser.error("--samples must be positive")

with tempfile.TemporaryDirectory() as directory:
    root = Path(directory)
    library = root / "library"
    library.mkdir()
    database = root / "db"
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    address = f"127.0.0.1:{port}"
    server = subprocess.Popen([args.binary.resolve(), "-database", database,
                               "-library", library, "-listen", address],
                              stderr=subprocess.PIPE, text=True)
    try:
        line = server.stderr.readline()
        if "0 books," not in line:
            raise RuntimeError(line)
        client = urllib.request.build_opener(
            urllib.request.ProxyHandler({}),
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        base = f"http://{address}/api"
        claim = urllib.request.Request(base + "/claim", headers={"Content-Type": "application/json"},
                                       data=b'{"email":"bench@example.test","password":"benchmark-user"}')
        with client.open(claim) as response:
            response.read()
        db = sqlite3.connect(database)
        with db:
            for i in range(50_000):
                book = f"{i:05}"
                series = f"Series {i % 3000:04}"
                title = "Volume " + book
                db.execute("INSERT INTO shelf VALUES(?,1,?,?,?,8,'')",
                           (book, series, title, (title + " " + series).lower()))
                tags = [f"t{i % 14000:05}"]
                if i % 2 == 0:
                    tags.append("A")
                if i % 3 == 0:
                    tags.append("B")
                db.executemany("INSERT INTO book_tags VALUES(?,?)", [(book, t) for t in tags])
        db.close()
        for pair, total in [(("A", "B"), 8334), (("A", "t00002"), 4), (("B", "missing"), 0)]:
            durations = []
            for _ in range(args.samples + 1):
                start = time.perf_counter_ns()
                with client.open(base + "/shelf?tag=" + "&tag=".join(pair)) as response:
                    raw = response.read()
                durations.append((time.perf_counter_ns() - start) / 1e6)
                page = json.loads(raw)
                assert page["total"] == total and len(page["items"]) == min(total, 24)
            warm = sorted(durations[1:])
            print(pair, f"first={durations[0]:.2f} p50={statistics.median(warm):.2f}"
                  f" p95={warm[math.ceil(len(warm)*.95)-1]:.2f} ms total={total}",
                  [card["id"] for card in page["items"]], flush=True)
    finally:
        server.terminate()
        server.wait()
