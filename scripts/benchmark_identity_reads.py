"""Measure CBZ reads during startup scans on Linux with strace and synthetic books."""
import argparse
import hashlib
import io
import json
import random
import os
from pathlib import Path
import re
import signal
import sqlite3
import time
import subprocess
import tempfile
from zipfile import ZipFile

from PIL import Image

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("binary", type=Path)
parser.add_argument("--library", type=Path, help="measure a fixed ZIP/CBZ sample without modifying it")
args = parser.parse_args()


def scan(work, library, stage):
    trace = work / stage
    database_path = work / "catalog.sqlite"
    previous_id = 0
    if database_path.exists():
        with sqlite3.connect(database_path) as database:
            previous_id = database.execute("SELECT coalesce(max(id), 0) FROM scan_jobs").fetchone()[0]
    started = time.monotonic()
    first_visible = None
    events = work / ("service-" + stage)
    log_file = events.open("wb")
    process = subprocess.Popen(
        ["strace", "-ff", "-yy", "-s", "0", "-e", "trace=read,pread64",
         "-o", str(trace), str(args.binary.resolve()), "-library", str(library),
         "-database", str(work / "catalog.sqlite"), "-listen", "127.0.0.1:0"],
        stderr=log_file, start_new_session=True,
    )
    try:
        deadline = started + 30
        while process.poll() is None and time.monotonic() < deadline:
            if database_path.exists():
                with sqlite3.connect(database_path, timeout=.1) as database:
                    try:
                        job = database.execute(
                            "SELECT state, EXISTS(SELECT 1 FROM shelf) "
                            "FROM scan_jobs WHERE id > ? ORDER BY id DESC LIMIT 1",
                            (previous_id,),
                        ).fetchone()
                    except sqlite3.OperationalError as error:
                        if "no such table" not in str(error) and "locked" not in str(error):
                            raise
                        job = None
                elapsed = time.monotonic() - started
                if stage == "new" and job and job[1] and first_visible is None:
                    first_visible = elapsed
                    print(f"First committed volume: {first_visible * 1000:.0f} ms ({job[0]})")
                if job and job[0] != "running":
                    assert job[0] == "done", job
                    print(f"{stage} {job[0]} in {elapsed * 1000:.0f} ms", flush=True)
                    break
            time.sleep(.005)
        else:
            raise RuntimeError(f"startup scan did not complete: {stage}")
    finally:
        if process.poll() is None:
            os.killpg(process.pid, signal.SIGTERM)
        process.wait()
        log_file.close()
    # strace includes any cover warmup dispatched before shutdown; use the
    # completed scan event to separate catalog reads from concurrent workers.
    summaries = [json.loads(line) for line in events.read_text().splitlines() if '"msg":"scan.catalog"' in line]
    assert len(summaries) == 1 and summaries[0]["result"] == "ok", summaries
    catalog_bytes = summaries[0]["archive_read_bytes"]
    size = 0
    calls = 0
    for log in work.glob(stage + ".*"):
        for line in log.read_text().splitlines():
            match = re.match(r"(?:read|pread64)\(\d+<(.+?\.(?:cbz|zip))>.* = (\d+)$", line, re.IGNORECASE)
            if match and Path(match[1]).is_relative_to(library):
                size += int(match[2])
                calls += 1
    print(f"Process CBZ read calls {calls}, bytes {size} (including covers); catalog bytes {catalog_bytes}")
    return catalog_bytes, size


if args.library:
    with tempfile.TemporaryDirectory() as directory:
        work = Path(directory)
        library = args.library.resolve(strict=True)
        if not library.is_dir():
            parser.error("--library must be a directory")
        initial_bytes, _ = scan(work, library, "new")
        unchanged_bytes, _ = scan(work, library, "unchanged")
        print(f"Archive bytes read: initial {initial_bytes}, unchanged {unchanged_bytes}")
        assert initial_bytes > 0 and unchanged_bytes == 0
    raise SystemExit(0)

with tempfile.TemporaryDirectory() as directory:
    work = Path(directory)
    library = work / "books"
    library.mkdir()
    pixels = random.Random(17).randbytes(1200 * 1600)
    image = io.BytesIO()
    Image.frombytes("L", (1200, 1600), pixels).save(image, format="JPEG", quality=80)
    for index in range(32):
        with ZipFile(library / f"{index}.cbz", "w") as book:
            for page in range(4):
                book.writestr(f"{page + 1}.jpg", image.getvalue())
            book.comment = f"book-{index:02}".encode()
    sizes = []
    for stage in ["new", "unchanged", "renamed"]:
        changed = sorted(library.glob("*.cbz"))
        if stage == "unchanged":
            changed = []
        if stage == "renamed":
            changed = changed[:8]
            for i, file in enumerate(changed):
                renamed = file.with_stem("moved-" + file.stem)
                file.rename(renamed)
                changed[i] = renamed
        read_bytes, process_bytes = scan(work, library, stage)
        sizes.append(read_bytes)
        if stage == "new":
            assert 0 < read_bytes <= process_bytes < len(changed) * len(image.getvalue())
        digests = set()
        checksum_bytes = 0
        for file in changed:
            data = file.read_bytes()
            checksum_bytes += len(data)
            digests.add(hashlib.sha256(data).digest())
        assert len(digests) == len(changed)
        print(f"CBZ read bytes {sizes[-1]}, separate SHA-256 pass {checksum_bytes}")
    assert sizes[0] > 0 and sizes[1] == 0 and 0 < sizes[2] < sizes[0]

    # Give one archive many paths while keeping a byte-identical independent file.
    linked_work = work / "links"
    linked_library = linked_work / "books"
    linked_library.mkdir(parents=True)
    original = linked_library / "original.cbz"
    data = next(library.glob("*.cbz")).read_bytes()
    original.write_bytes(data)
    for index in range(1, 16):
        os.link(original, linked_library / f"link-{index}.cbz")
    (linked_library / "independent.cbz").write_bytes(data)
    linked_bytes, _ = scan(linked_work, linked_library, "linked")
    assert 0 < linked_bytes < len(data), linked_bytes
    with sqlite3.connect(linked_work / "catalog.sqlite") as database:
        volumes = database.execute(
            "SELECT identity.id, identity.source, identity.digest "
            "FROM volume_identity AS identity JOIN shelf ON shelf.id = identity.id"
        ).fetchall()
    assert len({volume_id for volume_id, _, _ in volumes}) == 17, volumes
    assert {source for _, source, _ in volumes} == {file.name for file in linked_library.iterdir()}, volumes
    assert len({digest for _, _, digest in volumes}) == 1 and volumes[0][2].startswith("zip1:"), volumes
    print(f"Linked sample: {len(volumes)} distinct volumes, {linked_bytes} CBZ read bytes")
