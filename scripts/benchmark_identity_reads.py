"""Measure CBZ reads during startup scans on Linux with strace and synthetic books."""
import argparse
import hashlib
import io
import random
import os
from pathlib import Path
import re
import signal
import sqlite3
import subprocess
import tempfile
from zipfile import ZipFile

from PIL import Image

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("binary", type=Path)
args = parser.parse_args()


def scan(work, library, stage):
    trace = work / stage
    process = subprocess.Popen(
        ["strace", "-ff", "-yy", "-s", "0", "-e", "trace=read,pread64",
         "-o", str(trace), str(args.binary.resolve()), "-library", str(library),
         "-database", str(work / "catalog.sqlite"), "-listen", "127.0.0.1:0"],
        stderr=subprocess.PIPE, text=True, start_new_session=True,
    )
    try:
        for line in process.stderr:
            if " books, opened " in line:
                print(stage, line.strip())
                break
        else:
            raise RuntimeError("startup scan failed")
    finally:
        if process.poll() is None:
            os.killpg(process.pid, signal.SIGTERM)
        process.wait()
    size = 0
    calls = 0
    for log in work.glob(stage + ".*"):
        for line in log.read_text().splitlines():
            match = re.match(r"(?:read|pread64)\(\d+<(.+?\.cbz)>.* = (\d+)$", line)
            if match and Path(match[1]).is_relative_to(library):
                size += int(match[2])
                calls += 1
    print(f"CBZ read calls {calls}")
    return size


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
        sizes.append(scan(work, library, stage))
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
    linked_bytes = scan(linked_work, linked_library, "linked")
    assert 2 * len(data) <= linked_bytes < 3 * len(data), linked_bytes
    with sqlite3.connect(linked_work / "catalog.sqlite") as database:
        volumes = database.execute(
            "SELECT identity.id, identity.source, identity.digest "
            "FROM volume_identity AS identity JOIN shelf ON shelf.id = identity.id"
        ).fetchall()
    assert len({volume_id for volume_id, _, _ in volumes}) == 17, volumes
    assert {source for _, source, _ in volumes} == {file.name for file in linked_library.iterdir()}, volumes
    assert {digest for _, _, digest in volumes} == {hashlib.sha256(data).hexdigest()}, volumes
    print(f"Linked sample: {len(volumes)} distinct volumes, {linked_bytes} CBZ read bytes")
