const assert = require('node:assert/strict')
const {readFileSync} = require('node:fs')
const {performance} = require('node:perf_hooks')
const {chromium} = require('playwright')

async function check(base, credentialFile) {
  assert(base && credentialFile, 'Usage: node scripts/check-live-shelf.cjs BASE_URL CREDENTIAL_FILE')
  const credentials = JSON.parse(readFileSync(credentialFile, 'utf8'))
  const browser = await chromium.launch({executablePath: process.env.CHROME_BIN})
  try {
    async function login() {
      const page = await browser.newPage()
      assert((await page.request.post(`${base}/api/login`, {data: credentials})).ok(), 'Login failed')
      return page
    }
    const page = await login()
    const tasks = await page.request.get(`${base}/api/tasks`)
    assert(tasks.ok())
    const [scan] = await tasks.json()
    if (scan?.state === 'running') {
      const progress = scan.progress
      const count = progress?.total > 0 ? ` (${progress.processed}/${progress.total} candidates)` : ''
      throw new Error(`Scan is still running${count}`)
    }
    assert(['done', 'warning'].includes(scan?.state), `Cannot start shelf checks with scan state ${scan?.state ?? 'missing'}`)
    const start = performance.now()
    const response = await page.request.get(`${base}/api/shelf`)
    assert(response.ok())
    const first = await response.json()
    const {total} = first
    const shelfMs = Math.round(performance.now() - start)
    assert.equal(total, scan.report.books)
    const card = id => page.locator(`.shelf-ready .volume-card a.card[href^="#/book/${id}?"]`)

    if (total > first.items.length) {
      const next = await page.request.get(`${base}/api/shelf?page=2`)
      assert(next.ok(), 'Unable to read shelf page 2')
      const second = await next.json()
      assert.equal(second.total, total, 'Shelf count changed between pages')
      assert.equal(second.items.length, Math.min(first.items.length, total - first.items.length))
      const firstIDs = new Set(first.items.map(item => item.id))
      assert(second.items.every(item => !firstIDs.has(item.id)), 'Shelf pages overlap')
      await page.goto(`${base}/#/library`)
      await card(first.items[0].id).waitFor()
      const pagination = page.getByRole('navigation', {name:'书架分页'})
      await pagination.getByRole('link', {name:'下一页', exact:true}).click()
      await card(second.items[0].id).waitFor()
      assert.equal(await card(first.items[0].id).count(), 0)
      await pagination.getByRole('link', {name:'上一页', exact:true}).click()
      await card(first.items[0].id).waitFor()
    }
    const readable = item => item.pages >= 2 && /\.(cbz|zip|cbr|rar|pdf)$/i.test(item.source)
    let shelfPage = 1
    let book = first.items.find(readable)
    for (let remaining = total - first.items.length; !book && remaining > 0;) {
      const next = await page.request.get(`${base}/api/shelf?page=${++shelfPage}`)
      assert(next.ok(), `Unable to read shelf page ${shelfPage}`)
      const {items} = await next.json()
      assert(items.length > 0, `Shelf page ${shelfPage} returned no books`)
      remaining -= items.length
      book = items.find(readable)
    }
    assert(book, 'The shelf needs a comic with at least two pages')
    const progress = `${base}/api/books/${book.id}/progress?location=true`
    const decode = (target, number) => target.getByAltText(`第 ${number} 页`, {exact:true}).evaluate(img => img.decode())
    const location = await page.request.get(`${base}/api/books/${book.id}/progress?recorded=true`)
    assert(location.ok())
    assert.equal(await location.json(), 0, 'Use an account with no saved progress for this volume')
    try {
      await page.goto(`${base}/#/library?page=${shelfPage}`)
      await card(book.id).click()
      await page.getByRole('link', {name:'阅读', exact:true}).click()
      await decode(page, 1)
      const link = page.url()
      const [saved] = await Promise.all([
        page.waitForResponse(r => r.url() === progress && r.request().method() === 'PUT' && r.request().postDataJSON()?.page === 2),
        page.keyboard.press('ArrowRight'),
      ])
      assert(saved.ok())
      await decode(page, 2)
      const returning = await login()
      try {
        await returning.goto(link)
        await decode(returning, 2)
      } finally {
        await returning.close()
      }
    } finally {
      await page.goto('about:blank')
      assert.equal((await page.request.delete(progress)).status(), 204)
      const cleared = await page.request.get(`${base}/api/books/${book.id}/progress?recorded=true`)
      assert(cleared.ok())
      assert.equal(await cleared.json(), 0)
    }
    console.log(JSON.stringify({books:total, shelfMs, scanState:scan.state, resumedPage:2}))
  } finally {
    await browser.close()
  }
}

check(...process.argv.slice(2)).catch(error => {
  console.error(error.message)
  process.exitCode = 1
})
