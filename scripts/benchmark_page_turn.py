"""Measure CBZ page turns in local Chrome. Requires Pillow and Node Playwright."""
import argparse
import io
import os
from pathlib import Path
import random
import socket
import subprocess
import tempfile
import time
from urllib.request import urlopen
import zipfile

from PIL import Image

root = Path(__file__).resolve().parents[1]
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--server", type=Path, required=True)
args = parser.parse_args()

browser_check = """
const {chromium} = require('playwright')
async function run() {
  const browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  try {
    const page = await browser.newPage()
    const base = process.env.MG_BENCH_URL
    const claim = await page.request.post(base + '/api/claim', {data:{email:'bench@example.test',password:'benchmark-reader'}})
    if (!claim.ok()) throw Error('claim failed: ' + claim.status())
    const [book] = await (await page.request.get(base + '/api/books')).json()
    await page.goto(base + '/#/book/' + book.id + '/read')
    async function decode(n) {
      return page.getByAltText('第 ' + n + ' 页', {exact:true}).evaluate(async img => {
        await img.decode()
        return {decodedAt:performance.now(), url:img.currentSrc,
          size:[img.naturalWidth,img.naturalHeight]}
      })
    }
    await decode(1)
    const pageRequests = []
    page.on('request', request => {
      if (new URL(request.url()).pathname.startsWith('/api/books/' + book.id + '/pages/')) {
        pageRequests.push(request.url())
      }
    })
    for (const [key,n] of [['ArrowRight',2],['ArrowRight',3],['ArrowLeft',2]]) {
      const requestsBefore = pageRequests.length
      const start = await page.evaluate(() => performance.now())
      await page.keyboard.press(key)
      const decoded = await decode(n)
      const sample = await page.evaluate(({start,n,decoded}) => {
        const entry = performance.getEntriesByName(decoded.url).filter(e => e.startTime >= start).pop()
        return {page:n, ms:decoded.decodedAt-start, size:decoded.size,
          transferBytes:entry?.transferSize ?? null,
          requestStartMs:entry ? entry.requestStart-start : null,
          firstByteMs:entry ? entry.responseStart-entry.requestStart : null,
          downloadMs:entry ? entry.responseEnd-entry.responseStart : null,
          afterDownloadMs:entry ? decoded.decodedAt-entry.responseEnd : null}
      }, {start,n,decoded})
      const matchingRequests = pageRequests.slice(requestsBefore).filter(url => url === decoded.url)
      console.log(JSON.stringify({...sample, browserRequests:matchingRequests.length}))
    }
  } finally { await browser.close() }
}
run().catch(e => { console.error(e); process.exitCode=1 })
"""

with tempfile.TemporaryDirectory() as folder:
    dest = Path(folder)
    library = dest / "books"
    library.mkdir()
    rng = random.Random(7)
    with zipfile.ZipFile(library / "Benchmark.cbz", "w") as cbz:
        for n in range(1, 4):
            image = Image.frombytes("RGB", (2048, 3072), rng.randbytes(2048 * 3072 * 3))
            jpeg = io.BytesIO()
            image.save(jpeg, "JPEG", quality=85)
            cbz.writestr(f"{n}.jpg", jpeg.getvalue())
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{sock.getsockname()[1]}"
    base = "http://" + address
    server = subprocess.Popen([args.server.resolve(), "-listen", address, "-library", library,
                               "-database", dest / "bench.db"], cwd=root)
    try:
        for _ in range(100):
            if server.poll() is not None:
                raise RuntimeError("service exited")
            try:
                with urlopen(base + "/healthz", timeout=1):
                    break
            except OSError:
                time.sleep(0.05)
        else:
            raise RuntimeError("service unavailable")
        subprocess.run(["node", "-e", browser_check], check=True, cwd=root,
                       env={**os.environ, "MG_BENCH_URL": base}, timeout=60)
    finally:
        server.terminate()
        server.wait(timeout=10)
