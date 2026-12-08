"""Measure authenticated shelf HTTP reads against the 50k synthetic catalog."""
import argparse
import http.cookiejar
import json
import math
import os
import shutil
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
parser.add_argument("--scan-sample", type=Path,
                    help="scan 50000 links to this synthetic CBZ while querying the popular tag pair")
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
        if not args.scan_sample:
            names = ["A", "B"] + [f"t{i:05}" for i in range(14_000)]
            for term, after in (("", ""), ("", "t00021"), ("139", "")):
                expected = [tag for tag in names if tag > after and term in tag]
                elapsed = []
                for _ in range(args.samples + 1):
                    start = time.perf_counter_ns()
                    with client.open(base + f"/shelf/tags?q={term}&after={after}") as response:
                        result = json.load(response)
                    elapsed.append((time.perf_counter_ns() - start) / 1e6)
                    assert result == {"items": expected[:24], "hasMore": len(expected) > 24}
                warm = sorted(elapsed[1:])
                print(f"tags q={term!r} after={after!r} p50={statistics.median(warm):.2f}"
                      f" p95={warm[math.ceil(len(warm)*.95)-1]:.2f} ms", flush=True)
            for number in (1, 125, 126):
                elapsed = []
                expected = range((number - 1) * 24, min(3000, number * 24))
                for _ in range(args.samples + 1):
                    start = time.perf_counter_ns()
                    with client.open(base + f"/series?page={number}") as response:
                        result = json.load(response)
                    elapsed.append((time.perf_counter_ns() - start) / 1e6)
                    assert result["total"] == 3000
                    assert [(s["series"], s["volumes"]) for s in result["items"]] == [
                        (f"Series {i:04}", len(range(i, 50_000, 3000))) for i in expected]
                print(f"series page={number} warm p50={statistics.median(elapsed[1:]):.2f} ms")
        cases = [
            ((), range(50_000)),
            (("A", "B"), range(0, 50_000, 6)),
            (("A", "t00002"), range(2, 50_000, 14_000)),
            (("B", "missing"), ()),
        ]
        if args.scan_sample:
            sample = root / "sample.cbz"
            shutil.copyfile(args.scan_sample, sample)
            for i in range(50_000):
                folder = library / f"series-{i // 20:04}"
                folder.mkdir(exist_ok=True)
                os.link(sample, folder / f"{i:05}.cbz")
            cases = [cases[1]]
            with client.open(urllib.request.Request(base + "/library/scan", data=b"")) as response:
                job_id = json.load(response)["id"]
        windows = []
        for pair, matches in cases:
            total = len(matches)
            first_page = sorted(matches, key=lambda i: (i % 3000, i))[:24]
            expected = [f"{i:05}" for i in first_page]
            url = base + "/shelf"
            if pair:
                url += "?tag=" + "&tag=".join(pair)
            durations = []
            for _ in range(args.samples + 1):
                start_ms = time.time_ns() / 1e6
                start = time.perf_counter_ns()
                with client.open(url) as response:
                    raw = response.read()
                durations.append((time.perf_counter_ns() - start) / 1e6)
                windows.append((start_ms, time.time_ns() / 1e6))
                page = json.loads(raw)
                assert page["total"] == total
                assert [card["id"] for card in page["items"]] == expected
            warm = sorted(durations[1:])
            print(pair, f"first={durations[0]:.2f} p50={statistics.median(warm):.2f}"
                  f" p95={warm[math.ceil(len(warm)*.95)-1]:.2f} ms total={total}",
                  [card["id"] for card in page["items"]], flush=True)
        if not args.scan_sample:
            # Check page boundaries against the generated catalog, including an excluded tag.
            matched = sorted((i for i in range(0, 50_000, 6) if i % 14_000 != 0),
                             key=lambda i: (i % 3000, i))
            last_page = math.ceil(len(matched) / 24)
            for number in (1, 2, last_page, last_page + 1):
                url = base + f"/shelf?tag=A&tag=B&excludeTag=t00000&page={number}"
                with client.open(url) as response:
                    page = json.load(response)
                offset = (number - 1) * 24
                expected = [f"{i:05}" for i in matched[offset:offset + 24]]
                assert page["total"] == len(matched), (number, page["total"])
                assert [item["id"] for item in page["items"]] == expected, number
                print(f"filtered page={number} rows={len(expected)} total={len(matched)}")
        if args.scan_sample:
            deadline = time.monotonic() + 120
            while True:
                with client.open(base + "/tasks", timeout=15) as response:
                    job = next(j for j in json.load(response) if j["id"] == job_id)
                if job["state"] != "running":
                    break
                if time.monotonic() > deadline:
                    raise RuntimeError("scan did not finish within 120 seconds")
                time.sleep(0.1)
            assert job["state"] == "done" and job["report"]["opened"] == 50_000, job
            overlap = [d for (a, b), d in zip(windows[1:], durations[1:])
                       if a >= job["started"] and b <= job["finished"]]
            print("scan", job, "warm requests entirely during scan:", len(overlap), flush=True)
            if len(overlap) != args.samples:
                raise RuntimeError("scan did not cover the full warm sample")
    finally:
        server.terminate()
        server.wait()
