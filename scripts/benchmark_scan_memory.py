"""Measure Linux server RSS while scanning separate synthetic CBZ files."""
import argparse
import json
import socket
import subprocess
import tempfile
import time
import zipfile
from http.cookiejar import CookieJar
from pathlib import Path
from urllib.request import HTTPCookieProcessor, ProxyHandler, Request, build_opener

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("binary", type=Path)
parser.add_argument("--books", type=int, default=50000)
parser.add_argument("--idle", type=int, default=30, help="idle seconds after rescanning")
parser.add_argument("--add-one", action="store_true", help="also measure adding one volume to an indexed directory")
parser.add_argument("--read-sample", type=Path, help="read two pages of this CBZ during the unchanged scan")
args = parser.parse_args()
if args.books < 1 or args.idle < 0:
    parser.error("expected positive book count and nonnegative idle time")

with tempfile.TemporaryDirectory() as temp:
    root = Path(temp) / "library"
    root.mkdir()
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    address = f"127.0.0.1:{port}"
    client = build_opener(ProxyHandler({}), HTTPCookieProcessor(CookieJar()))

    def request(path, data=None):
        body = json.dumps(data).encode() if data is not None else None
        req = Request(f"http://{address}{path}", data=body, headers={"Content-Type": "application/json"})
        with client.open(req, timeout=60) as response:
            return response.read()

    server = subprocess.Popen([args.binary.resolve(), "-library", root, "-database",
                               Path(temp) / "db", "-listen", address], stderr=subprocess.PIPE, text=True)
    try:
        if "0 books," not in server.stderr.readline():
            raise RuntimeError("empty library failed to start")
        for attempt in range(100):
            try:
                request("/healthz")
                break
            except OSError:
                if server.poll() is not None or attempt == 99:
                    raise
                time.sleep(.05)
        request("/api/claim", {"email": "scan@example.test", "password": "scan-benchmark"})
        with zipfile.ZipFile("internal/archive/testdata/panels.epub") as fixture:
            image = fixture.read("OPS/z.png")
        for index in range(args.books):
            folder = root / str(index // 17)
            if index % 17 == 0:
                folder.mkdir()
            with zipfile.ZipFile(folder / f"{index}.cbz", "w") as archive:
                archive.writestr("1.png", image)
                archive.comment = str(index).encode()

        if args.read_sample:
            from shutil import copyfile
            copyfile(args.read_sample, root / "0" / "0.cbz")
            with zipfile.ZipFile(args.read_sample) as sample:
                pages = [sample.read(name) for name in ("1.png", "2.png")]

        def memory():
            fields = Path(f"/proc/{server.pid}/status").read_text().splitlines()
            return {line.split(":")[0]: int(line.split()[1]) / 1024
                    for line in fields if line.startswith(("VmRSS:", "VmHWM:"))}

        print("before (MiB)", memory(), flush=True)
        scans = [(args.books, args.books), (args.books, 0)]
        if args.add_one:
            scans.append((args.books + 1, 1))
        for total, expected in scans:
            if total > args.books:
                with zipfile.ZipFile(root / "0" / "incremental.cbz", "w") as archive:
                    archive.writestr("1.png", image)
                started = time.monotonic()
            if args.read_sample and expected == 0:
                shelf = json.loads(request("/api/shelf?series=0"))
                book_id = next(item["id"] for item in shelf["items"] if item["source"] == "0/0.cbz")

                def read_pages():
                    samples = []
                    for turn in range(30):
                        page = turn % 2
                        begin = time.time_ns() / 1e6
                        body = request(f"/api/books/{book_id}/pages/{page + 1}")
                        end = time.time_ns() / 1e6
                        assert body == pages[page]
                        samples.append((begin, end))
                    return samples

                baseline = read_pages()
            task_id = json.loads(request("/api/library/scan", {}))["id"]
            if args.read_sample and expected == 0:
                concurrent = read_pages()
            while True:
                job = next(j for j in json.loads(request("/api/tasks")) if j["id"] == task_id)
                if job["state"] != "running":
                    break
                time.sleep(.2)
            if (job["state"], job["report"]["books"], job["report"]["opened"]) != ("done", total, expected):
                raise RuntimeError(job)
            print(job["report"], job["finished"] - job["started"], "ms", memory(), flush=True)
            if args.read_sample and expected == 0:
                during = [(a, b) for a, b in concurrent if a >= job["started"] and b <= job["finished"]]
                for name, intervals in [("idle", baseline), ("scanning", during)]:
                    if not intervals:
                        raise RuntimeError("no page requests completed during scan")
                    elapsed = sorted(b - a for a, b in intervals)
                    print(f"{name} n={len(elapsed)} p95={elapsed[(95 * len(elapsed) - 1) // 100]:.2f} ms")
            if total > args.books:
                shelf = json.loads(request("/api/shelf?q=incremental"))
                assert shelf["total"] == 1
                book_id = shelf["items"][0]["id"]
                assert request(f"/api/books/{book_id}/pages/1") == image
                print(f"added volume readable after {time.monotonic() - started:.3f} s", flush=True)
        time.sleep(args.idle)
        print("idle (MiB)", memory())
    finally:
        server.terminate()
        server.wait()
