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
import urllib.error
import urllib.request
from urllib.parse import urlencode
from zipfile import ZipFile

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("binary", type=Path)
parser.add_argument("--samples", type=int, default=50)
parser.add_argument("--mixed-tags", action="store_true",
                    help="use Chinese and Japanese tags with mixed-case Latin text")
parser.add_argument("--scan-sample", type=Path,
                    help="scan 50000 links to this synthetic CBZ while querying the popular tag pair")
parser.add_argument("--independent-archives", action="store_true",
                    help="copy the scan sample into separate CBZ files with unique ZIP comments")
args = parser.parse_args()
if args.independent_archives and not args.scan_sample:
    parser.error("--independent-archives requires --scan-sample")
if args.samples < 1:
    parser.error("--samples must be positive")

prefixes = ("奇幻", "推理", "冒険マンガ", "校园CAFÉ") if args.mixed_tags else ("t",)
popular, frequent = ("奇幻", "冒险") if args.mixed_tags else ("A", "B")
tag_names = [f"{prefixes[i % len(prefixes)]}{i:05}" for i in range(14_000)]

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
                              text=True)
    try:
        client = urllib.request.build_opener(
            urllib.request.ProxyHandler({}),
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        base = f"http://{address}/api"
        deadline = time.monotonic() + 10
        while True:
            if server.poll() is not None:
                raise RuntimeError(f"Server exited during startup: {server.returncode}")
            try:
                with client.open(f"http://{address}/healthz", timeout=1) as response:
                    if response.status == 200:
                        break
            except (urllib.error.URLError, TimeoutError):
                pass
            if time.monotonic() >= deadline:
                raise RuntimeError("Server health check timed out")
            time.sleep(0.05)
        claim = urllib.request.Request(base + "/claim", headers={"Content-Type": "application/json"},
                                       data=b'{"email":"bench@example.test","password":"benchmark-user"}')
        with client.open(claim) as response:
            response.read()
        db = sqlite3.connect(database)
        with db:
            library_id, = db.execute("SELECT id FROM library_roots WHERE is_primary=1").fetchone()
            for i in range(50_000):
                book = f"{i:05}"
                series = f"Series {i % 3000:04}"
                title = "Volume " + book
                db.execute("INSERT INTO shelf(id,library_id,series,title,search,pages,modified) VALUES(?,?,?,?,?,8,'')",
                           (book, library_id, series, title, (title + " " + series).lower()))
                tags = [tag_names[i % len(tag_names)]]
                if i % 2 == 0:
                    tags.append(popular)
                if i % 3 == 0:
                    tags.append(frequent)
                db.executemany("INSERT INTO book_tags VALUES(?,?)", [(book, t) for t in tags])
        db.close()
        if not args.scan_sample:
            names = sorted([popular, frequent] + tag_names)
            counts = {tag: len(range(i, 50_000, len(tag_names))) for i, tag in enumerate(tag_names)}
            counts.update({popular: 25_000, frequent: 16_667})
            queries = [("", ""), ("", names[23]), ("139", "")]
            if args.mixed_tags:
                queries.extend([("推理", ""), ("マンガ", ""), ("校园café", ""), ("悬疑", "")])
            for term, after in queries:
                expected = [tag for tag in names if tag > after and term.lower() in tag.lower()]
                elapsed = []
                for _ in range(args.samples + 1):
                    start = time.perf_counter_ns()
                    with client.open(base + "/shelf/tags?" + urlencode({"q": term, "after": after})) as response:
                        result = json.load(response)
                    elapsed.append((time.perf_counter_ns() - start) / 1e6)
                    assert result == {"items": expected[:24], "counts": {tag: counts[tag] for tag in expected[:24]},
                                      "hasMore": len(expected) > 24}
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
            ((), (), range(50_000)),
            ((popular, frequent), (), range(0, 50_000, 6)),
            ((tag_names[2],), (), range(2, 50_000, 14_000)),
            ((popular, tag_names[2]), (), range(2, 50_000, 14_000)),
            ((frequent, "missing"), (), ()),
            ((), (popular, frequent), [i for i in range(50_000) if i % 2 and i % 3]),
            ((), (tag_names[2],), [i for i in range(50_000) if i % 14_000 != 2]),
            ((popular,), (frequent, tag_names[2]),
             [i for i in range(0, 50_000, 2) if i % 3 and i % 14_000 != 2]),
        ]
        if args.scan_sample:
            sample = root / "sample.cbz"
            shutil.copyfile(args.scan_sample, sample)
            for i in range(50_000):
                folder = library / f"series-{i // 20:04}"
                folder.mkdir(exist_ok=True)
                destination = folder / f"{i:05}.cbz"
                if args.independent_archives:
                    shutil.copyfile(sample, destination)
                    with ZipFile(destination, "a") as archive:
                        archive.comment = f"Benchmark volume {i:05}".encode("ascii")
                else:
                    os.link(sample, destination)
            cases = [cases[1]]
            with client.open(urllib.request.Request(base + "/library/scan", data=b"")) as response:
                job_id = json.load(response)["id"]
        windows = []
        for included, excluded, matches in cases:
            total = len(matches)
            first_page = sorted(matches, key=lambda i: (i % 3000, i))[:24]
            expected = [f"{i:05}" for i in first_page]
            url = base + "/shelf"
            if included or excluded:
                url += "?" + urlencode({"tag": included, "excludeTag": excluded}, doseq=True)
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
            print(f"include={included} exclude={excluded}", f"first={durations[0]:.2f} p50={statistics.median(warm):.2f}"
                  f" p95={warm[math.ceil(len(warm)*.95)-1]:.2f} ms total={total}",
                  [card["id"] for card in page["items"]], flush=True)
        if not args.scan_sample:
            # Check page boundaries against the generated catalog, including an excluded tag.
            matched = sorted((i for i in range(0, 50_000, 6) if i % 14_000 != 0),
                             key=lambda i: (i % 3000, i))
            last_page = math.ceil(len(matched) / 24)
            for number in (1, 2, last_page, last_page + 1):
                url = base + "/shelf?" + urlencode({"tag": [popular, frequent], "excludeTag": tag_names[0], "page": number}, doseq=True)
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
            assert job["state"] == "done", job
            assert job["report"]["opened"] == job["report"]["books"] == 50_000, job
            assert not job["report"]["errors"], job
            # After publication, the SQL shelf and the in-memory detail lookup must
            # agree on the same newly scanned books (the synthetic seed has no such series).
            with client.open(base + "/shelf?" + urlencode({"series": "series-2499"})) as response:
                scanned = json.load(response)
            assert scanned["total"] == 20 and len(scanned["items"]) == 20
            sources = set()
            for card in scanned["items"]:
                with client.open(base + "/books/" + card["id"]) as response:
                    book = json.load(response)["book"]
                assert book["id"] == card["id"] and book["pages"] == card["pages"]
                sources.add(book["source"])
            assert sources == {f"series-2499/{i:05}.cbz" for i in range(49_980, 50_000)}
            overlap = [d for (a, b), d in zip(windows[1:], durations[1:])
                       if a >= job["started"] and b <= job["finished"]]
            print("scan", job, "warm requests entirely during scan:", len(overlap), flush=True)
            if len(overlap) != args.samples:
                raise RuntimeError("scan did not cover the full warm sample")
    finally:
        server.terminate()
        server.wait()
