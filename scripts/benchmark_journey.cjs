// Chrome journey on a disposable copy. Run from the repository root after building web/dist.
const {chromium} = require('playwright')
const {execFileSync, spawn} = require('node:child_process')
const {mkdtempSync, rmSync} = require('node:fs')
const {tmpdir} = require('node:os')
const {join, resolve} = require('node:path')
const {once} = require('node:events')
const {setTimeout: delay} = require('node:timers/promises')
const assert = require('node:assert/strict')

const [database, library, rounds = '5', latency = '0', mbps = '0', workers = '0'] = process.argv.slice(2)
if (!database || !library || ![rounds,latency,mbps,workers].every(x => /^\d+$/.test(x)) || !Number(rounds))
  throw Error('usage: node scripts/benchmark_journey.cjs catalog.sqlite libraryID rounds latencyMs Mbps backgroundReaders')

// Give each round a new account, with no saved position or reader preferences.
function snapshot(dir) {
  return JSON.parse(execFileSync('python3', ['-c', String.raw`
import hashlib, json, pathlib, socket, sqlite3, sys, time, secrets
src, dest = map(pathlib.Path, sys.argv[1:3])
assert src.name == 'catalog.sqlite'
for rel in ['catalog.sqlite', 'cache/images.sqlite']:
    path = src.parent / rel
    if rel.startswith('cache/') and not path.is_file():
        continue
    (dest / rel).parent.mkdir(exist_ok=True)
    source = sqlite3.connect(path.resolve().as_uri() + '?mode=ro', uri=True)
    db = sqlite3.connect(dest / rel)
    source.backup(db)
    source.close()
    db.close()
db = sqlite3.connect(dest / 'catalog.sqlite')
root, = db.execute('SELECT path FROM library_roots WHERE is_primary=1').fetchone()
assert db.execute('SELECT 1 FROM library_roots WHERE id=?', (sys.argv[3],)).fetchone()
tokens = []
db.execute('DELETE FROM sessions')
for _ in range(int(sys.argv[4])):
    token = secrets.token_hex(32)
    uid = db.execute("INSERT INTO users(email,password,admin) VALUES(?,randomblob(32),1)", (secrets.token_hex(16)+'@example.test',)).lastrowid
    db.execute('INSERT INTO sessions VALUES(?,?,?)', (hashlib.sha256(token.encode()).digest(),uid,int(time.time())+3600))
    tokens.append(token)
db.commit()
db.close()
with socket.socket() as sock:
    sock.bind(('127.0.0.1',0))
    print(json.dumps(dict(root=root,port=sock.getsockname()[1],tokens=tokens)))
`, resolve(database), dir, library, rounds], {encoding:'utf8'}))
}

async function journey(browser, base, token, round) {
  const page = await browser.newPage({viewport:{width:1327,height:920}})
  const errors = []
  page.on('pageerror', e => errors.push(e.name))
  page.on('response', r => { if (r.status() >= 400) errors.push(r.status()) })
  await page.context().addCookies([{name:'hamango_session',value:token,url:base}])
  const session = await page.context().newCDPSession(page)
  await session.send('Network.enable')
  await session.send('Network.emulateNetworkConditions', {
    offline:false, latency:Number(latency), downloadThroughput:Number(mbps)*125000 || -1, uploadThroughput:-1
  })
  await page.addInitScript(() => {
    performance.setResourceTimingBufferSize(2000)
    window.tasks = []
    new PerformanceObserver(list => window.tasks.push(...list.getEntries())).observe({type:'longtask'})
    window.started = 0
    for (const event of ['click','keydown']) addEventListener(event, e => {
      if (e.isTrusted) window.started = performance.now()
    }, true)
  })
  async function measure(label, selector) {
    const result = await page.evaluate(async selector => {
      const start = window.started
      const frame = () => new Promise(resolve => requestAnimationFrame(resolve))
      const visible = img => {
        const b = img.getBoundingClientRect()
        return b.width && b.height && b.top < innerHeight && b.bottom > 0 && b.left < innerWidth && b.right > 0
      }
      let first, images
      while (true) {
        await frame()
        images = [...document.querySelectorAll(selector)].filter(visible)
        if (performance.now() - start > 45000) throw Error('timeout measuring ' + selector)
        if (!images.length) continue
        const loaded = images.filter(img => img.complete && img.naturalWidth && !img.classList.contains('image-pending'))
        if (loaded.length) first ??= performance.now()
        if (loaded.length !== images.length) continue
        await Promise.all(images.map(img => img.decode()))
        await frame()
        if (images.every(img => img.isConnected && visible(img))) break
      }
      const end = performance.now()
      // Include prefetches started on the preceding screen. Negative start
      // offsets identify overlapping transfers, bytes are charged on completion.
      const resources = performance.getEntriesByType('resource').filter(r => r.responseEnd >= start && r.responseEnd <= end)
      const api = resources.filter(r => r.name.includes('/api/'))
      const chunks = resources.filter(r=>r.name.includes('/assets/') || r.name.includes('/pages/') && !r.name.includes('thumbnail') && !r.name.includes('warm=')).map(r=>[
        r.initiatorType,Math.round(r.startTime-start),Math.round(r.duration),r.encodedBodySize,
        r.responseStart ? Math.round(r.responseStart-r.startTime) : null,
        r.responseStart ? Math.round(r.responseEnd-r.responseStart) : null
      ])
      const calls = api.filter(r => r.initiatorType === 'fetch' && !r.name.includes('/pages/')).map(r => [
        new URL(r.name).pathname.replace(/\/[0-9a-f]{64}/g,'/:id').replace(/^\/api\//,''),
        Math.round(r.startTime-start),Math.round(r.duration),r.serverTiming[0]?.duration,r.responseStatus
      ])
      return {first:Math.round(first-start),ms:Math.round(end-start),visible:images.length,
        api:api.length,bytes:resources.reduce((n,r)=>n+r.transferSize,0),
        overlapping:resources.filter(r=>r.startTime < start).length,
        longTasks:window.tasks.filter(t=>t.startTime>=start && t.startTime<end).length,calls,chunks}
    }, selector)
    console.log(JSON.stringify({round,label,...result}))
  }
  const cards = '.shelf-ready .card-cover img'
  await page.goto(base+'/#/library/'+library,{waitUntil:'commit'})
  await measure('library',cards)
  if (await page.locator('.shelf-ready a.card[href*="/series/"]').count()) {
    await page.locator('.shelf-ready a.card[href*="/series/"]').first().click()
    await measure('series','.shelf-ready .volume-card img')
  }
  await page.locator('.shelf-ready a.card[href*="/book/"]').first().click()
  await measure('detail','img.book-cover')
  await page.locator('.book-cover-frame').click()
  await measure('reader','.reader-stage img[alt="第 1 页"]')
  await page.keyboard.press('PageDown')
  await measure('turn','.reader-stage img[alt="第 2 页"]')
  await page.evaluate(() => {window.started = performance.now(); history.back()})
  await measure('backDetail','img.book-cover')
  await page.locator('.hero-toolbar a[aria-label="返回"]').click()
  await measure('backShelf',cards)
  // Revisit without modifying progress, and let previews compete for bandwidth.
  await page.locator('.shelf-ready a.card[href*="/book/"]').first().click()
  await measure('detailPreviews','.preview-strip img')
  const validation = page.waitForResponse(r => ['/api/books','/api/series'].includes(new URL(r.url()).pathname))
  await page.locator('.hero-toolbar a[aria-label="返回"]').click()
  await measure('unchangedShelf',cards)
  assert.equal((await validation).status(),304)
  assert.deepEqual(errors,[])
  await page.context().close()
}

async function main() {
  const dir = mkdtempSync(join(tmpdir(),'hamango-journey-'))
  let server, browser, loadError, running = true
  const load = []
  try {
    const {tokens,root,port} = snapshot(dir)
    const addr = '127.0.0.1:'+port
    const base = 'http://'+addr
    server = spawn(resolve(process.env.HAMANGO_SERVER || '.local/hamango'),
      ['-database',join(dir,'catalog.sqlite'),'-listen',addr,'-library',root],{stdio:['ignore','ignore','inherit']})
    for (let i=0; ;i++) {
      if (server.exitCode !== null || i>=400) throw Error('server not ready')
      if (await fetch(base+'/healthz').then(r=>r.ok,()=>false)) break
      await delay(50)
    }
    browser = await chromium.launch({executablePath:process.env.CHROME_BIN})
    for (let i=0; i<Number(workers); i++) load.push((async()=>{
      while (running) {
        const res = await fetch(base+'/api/books?page=1',{headers:{Cookie:'hamango_session='+tokens[0]}})
        assert.equal(res.status,200)
        await res.arrayBuffer()
        await delay(15)
      }
    })().catch(error => { loadError = error; running = false }))
    for (const [index,token] of tokens.entries()) {
      await journey(browser,base,token,index+1)
      if (loadError) throw loadError
    }
  } finally {
    running = false
    await Promise.all(load)
    await browser?.close()
    if (server?.pid && server.exitCode === null && server.signalCode === null) {
      const stopped = once(server,'exit')
      server.kill()
      await stopped
    }
    rmSync(dir,{recursive:true,force:true})
    if (loadError) throw loadError
  }
}
main().catch(e=>{console.error(e);process.exitCode=1})
