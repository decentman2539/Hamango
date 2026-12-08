"""Time each supplied server binary against the same synthetic library and database."""
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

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

    for binary in sys.argv[1:]:
        start = time.monotonic()
        server = subprocess.Popen(
            [binary, "-library", str(root), "-database", directory + "/db",
             "-listen", "127.0.0.1:0"], stderr=subprocess.PIPE, text=True,
        )
        try:
            line = server.stderr.readline().strip()
            if "50000 books," not in line:
                raise RuntimeError(line)
            elapsed = time.monotonic() - start
            status = Path(f"/proc/{server.pid}/status").read_text().splitlines()
            peak_kib = next(int(row.split()[1]) for row in status if row.startswith("VmHWM:"))
            print(f"{binary} {elapsed:.3f}s peak {peak_kib / 1024:.1f} MiB {line}", flush=True)
        finally:
            server.terminate()
            server.wait()
