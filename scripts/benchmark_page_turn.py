"""Measure CBZ page turns in local Chrome. Requires Pillow and Node Playwright."""
import argparse
import io
import os
from pathlib import Path
import random
import shutil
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
parser.add_argument("--book", type=Path, help="use a local ZIP/CBZ with at least three pages")
parser.add_argument("--downlink-mbps", type=float, default=0, help="Chrome download limit in Mbps (0 disables)")
parser.add_argument("--latency-ms", type=int, default=0, help="Chrome network latency in ms")
parser.add_argument("--cached-assets", action="store_true", help="prime the app bundle without loading any book pages")
parser.add_argument("--quality", choices=["auto", "original", "save"], default="auto")
parser.add_argument("--scan-sample", type=Path, help="scan 50,000 instances of this CBZ during page turns")
parser.add_argument("--scan-copy", action="store_true",
                    help="use independent copies of the scan sample instead of hard links")
args = parser.parse_args()
if args.downlink_mbps < 0 or args.latency_ms < 0:
    parser.error("network limits must be nonnegative")
if args.scan_copy and not args.scan_sample:
    parser.error("--scan-copy requires --scan-sample")

browser_check = """
const {renameSync} = require('node:fs')
const {join} = require('node:path')
const {chromium} = require('playwright')
async function run() {
  const browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
  try {
    const page = await browser.newPage()
    await page.addInitScript(mode => localStorage.setItem('reader.quality', mode), process.env.HAMANGO_BENCH_QUALITY)
    const base = process.env.HAMANGO_BENCH_URL
    const claim = await page.request.post(base + '/api/claim', {data:{email:'bench@example.test',password:'benchmark-reader'}})
    if (!claim.ok()) throw Error('claim failed: ' + claim.status())
    const {items:[book]} = await (await page.request.get(base + '/api/books')).json()
    if (!book || book.pages < 3) throw Error('expected a book with at least three pages')
    const mbps = Number(process.env.HAMANGO_BENCH_DOWNLINK)
    const latency = Number(process.env.HAMANGO_BENCH_LATENCY)
    if (mbps || latency) {
      const session = await page.context().newCDPSession(page)
      await session.send('Network.enable')
      await session.send('Network.emulateNetworkConditions', {
        offline:false, latency, downloadThroughput:mbps ? mbps * 125000 : -1, uploadThroughput:-1
      })
    }
    if (process.env.HAMANGO_BENCH_CACHED) {
      await page.goto(base + '/')
      await page.locator('.topbar').waitFor()
      await page.goto('about:blank')
    }
    const pageRequests = []
    page.on('request', request => {
      if (new URL(request.url()).pathname.startsWith('/api/books/' + book.id + '/pages/')) {
        pageRequests.push(request.url())
      }
    })
    await page.goto(base + '/#/book/' + book.id + '/read', {waitUntil:'commit'})
    // Measure the first frame that can present the decoded node. Locator
    // retries can add hundreds of milliseconds to the measured turn.
    function decode(n) {
      return page.evaluate(async number => {
        const img = await new Promise((resolve, reject) => {
          const find = () => {
            const img = document.querySelector('.comic-frame:not([inert]) img[alt="第 '+number+' 页"]')
            if (!img) return
            clearTimeout(timer)
            observer.disconnect()
            resolve(img)
          }
          const observer = new MutationObserver(find)
          const timer = setTimeout(() => {observer.disconnect(); reject(Error('page timeout: '+number))}, 45000)
          observer.observe(document, {childList:true,subtree:true})
          find()
        })
        await img.decode()
        await new Promise(requestAnimationFrame)
        return {decodedAt:performance.now(), url:img.currentSrc,
          size:[img.naturalWidth,img.naturalHeight]}
      }, n)
    }
    const first = await decode(1)
    console.log(JSON.stringify(await page.evaluate(({url, decodedAt, size}) => {
      const assets = performance.getEntriesByType('resource').filter(e => e.name.includes('/assets/'))
      return {page:1, ms:decodedAt, size, quality:new URL(url).searchParams.get('quality') || 'original',
        transferBytes:performance.getEntriesByName(url).at(-1)?.transferSize,
        assetBytes:assets.reduce((sum, e) => sum + e.encodedBodySize, 0),
        networkAssetBytes:assets.reduce((sum, e) => sum + e.transferSize, 0)}
    }, first)))
    const staging = process.env.HAMANGO_BENCH_SCAN
    let jobID
    if (staging) {
      renameSync(staging, join(staging, '../books/Scan sample'))
      const response = await page.request.post(base + '/api/library/scan')
      if (!response.ok()) throw Error('scan submission failed: ' + response.status())
      jobID = (await response.json()).id
    }
    const windows = []
    for (const [key,n] of [['ArrowRight',2],['ArrowRight',3],['ArrowLeft',2]]) {
      const requestsBefore = pageRequests.length
      const start = await page.evaluate(() => performance.now())
      const wallStart = Date.now()
      await page.keyboard.press(key)
      const decoded = await decode(n)
      windows.push([wallStart, Date.now()])
      const sample = await page.evaluate(({start,n,decoded}) => {
        const entries = performance.getEntriesByName(decoded.url)
        const entry = entries.at(-1)
        return {page:n, ms:decoded.decodedAt-start, size:decoded.size,
          quality:new URL(decoded.url).searchParams.get('quality') || 'original',
          pageBytes:entries.at(-1)?.encodedBodySize,
          transferBytes:entry && entry.startTime >= start ? entry.transferSize : null,
          requestStartMs:entry ? entry.requestStart-start : null,
          firstByteMs:entry ? entry.responseStart-entry.requestStart : null,
          downloadMs:entry ? entry.responseEnd-entry.responseStart : null,
          afterDownloadMs:entry ? decoded.decodedAt-Math.max(start, entry.responseEnd) : null}
      }, {start,n,decoded})
      const matchingRequests = pageRequests.slice(requestsBefore).filter(url => url === decoded.url)
      const totalRequests = pageRequests.filter(url => new URL(url).pathname === new URL(decoded.url).pathname).length
      console.log(JSON.stringify({...sample, browserRequests:matchingRequests.length,totalRequests}))
    }
    if (jobID !== undefined) {
      let job
      const deadline = Date.now() + 120_000
      do {
        const response = await page.request.get(base + '/api/tasks')
        if (!response.ok()) throw Error('scan status failed: ' + response.status())
        job = (await response.json()).find(task => task.id === jobID)
        if (job?.state === 'done' || job?.state === 'failed') break
        await new Promise(resolve => setTimeout(resolve, 200))
      } while (Date.now() < deadline)
      if (job?.state !== 'done' || job.report.opened !== 50_000 || job.report.errors?.length) {
        throw Error('scan did not finish successfully: ' + JSON.stringify(job))
      }
      if (!windows.every(([start, end]) => start >= job.started && end <= job.finished)) {
        throw Error('scan did not cover all measured page turns')
      }
      console.log(JSON.stringify({scanMs:job.finished-job.started, opened:job.report.opened, overlappingTurns:windows.length}))
    }
  } finally { await browser.close() }
}
run().catch(e => { console.error(e); process.exitCode=1 })
"""

with tempfile.TemporaryDirectory() as folder:
    dest = Path(folder)
    library = dest / "books"
    library.mkdir()
    if args.book:
        shutil.copyfile(args.book, library / "Benchmark.cbz")
    else:
        rng = random.Random(7)
        with zipfile.ZipFile(library / "Benchmark.cbz", "w") as cbz:
            for n in range(1, 4):
                image = Image.frombytes("RGB", (2048, 3072), rng.randbytes(2048 * 3072 * 3))
                jpeg = io.BytesIO()
                image.save(jpeg, "JPEG", quality=85)
                cbz.writestr(f"{n}.jpg", jpeg.getvalue())
    staging = dest / "pending-scan"
    if args.scan_sample:
        sample = dest / "scan-sample.cbz"
        shutil.copyfile(args.scan_sample, sample)
        staging.mkdir()
        stage_archive = shutil.copyfile if args.scan_copy else os.link
        for index in range(2500):
            series = staging / f"series-{index:04}"
            series.mkdir()
            for volume in range(20):
                stage_archive(sample, series / f"{volume:02}.cbz")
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
                       env={**os.environ, "HAMANGO_BENCH_URL": base, "HAMANGO_BENCH_CACHED": "1" if args.cached_assets else "",
                            "HAMANGO_BENCH_QUALITY": args.quality,
                            "HAMANGO_BENCH_DOWNLINK": str(args.downlink_mbps), "HAMANGO_BENCH_LATENCY": str(args.latency_ms),
                            "HAMANGO_BENCH_SCAN": str(staging) if args.scan_sample else ""}, timeout=150)
    finally:
        server.terminate()
        server.wait(timeout=10)
