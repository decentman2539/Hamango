const assert = require('node:assert/strict')
const {readFileSync} = require('node:fs')
const {performance} = require('node:perf_hooks')
const {chromium} = require('playwright')

async function check(base, credentialFile, mode) {
  assert(base && credentialFile && (mode === undefined || mode === '--all-read'),
    'Usage: node scripts/check-live-shelf.cjs BASE_URL CREDENTIAL_FILE [--all-read]')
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
    // The default Playwright viewport fits fewer than 25 cards.
    const shelf = `${base}/api/books?pageSize=25`
    const response = await page.request.get(shelf)
    assert(response.ok())
    const first = await response.json()
    const {total} = first
    const shelfMs = Math.round(performance.now() - start)
    assert.equal(total, scan.report.books)
    const card = id => page.locator(`.shelf-ready .volume-card a.card[href^="#/book/${id}?"]`)
    const readable = item => item.pages >= 2 && /\.(cbz|zip|cbr|rar|pdf)$/i.test(item.source)
    async function unreadComic(items) {
      for (const item of items.filter(readable)) {
        const position = await page.request.get(`${base}/api/books/${item.id}/progress?recorded=true`)
        assert(position.ok(), `Unable to check saved progress for ${item.id}`)
        if (await position.json() === 0) return item
      }
    }
    let shelfPage = 1
    let book
    let secondItems = []
    let checkedItems = first.items.length
    let unreadTotal

    if (total > first.items.length) {
      const next = await page.request.get(`${shelf}&page=2`)
      assert(next.ok(), 'Unable to read shelf page 2')
      const second = await next.json()
      checkedItems += second.items.length
      secondItems = second.items
      assert.equal(second.total, total, 'Shelf count changed between pages')
      assert.equal(second.items.length, Math.min(first.items.length, total - first.items.length))
      const firstIDs = new Set(first.items.map(item => item.id))
      assert(second.items.every(item => !firstIDs.has(item.id)), 'Shelf pages overlap')
      await page.goto(`${base}/#/library`)
      await card(first.items[0].id).waitFor()
      const pagination = page.getByRole('navigation', {name:'书架分页', exact:true})
      assert.equal(await page.locator('.catalog-pagination').count(), 1)
      assert((await pagination.boundingBox()).y < (await card(first.items[0].id).boundingBox()).y)
      await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight))
      assert(await pagination.evaluate(nav => {
        const rect = nav.getBoundingClientRect()
        return scrollY > 0 && rect.top >= 0 && rect.bottom <= innerHeight
      }), 'Expected the pager to stay visible at the end of the shelf')
      await pagination.getByRole('link', {name:'下一页', exact:true}).click()
      await card(second.items[0].id).waitFor()
      await page.waitForFunction(() => window.scrollY === 0)
      assert.equal(await card(first.items[0].id).count(), 0)
      await pagination.getByRole('link', {name:'上一页', exact:true}).click()
      await card(first.items[0].id).waitFor()

      const unreadResponse = await page.request.get(`${shelf}&state=unread`)
      assert(unreadResponse.ok(), 'Unable to read the unread shelf')
      const unread = await unreadResponse.json()
      unreadTotal = unread.total
      const visibleIDs = () => page.locator('.shelf-ready .volume-card a.card').evaluateAll(
        links => links.map(link => link.hash.split('?')[0].split('/').at(-1))
      )
      await page.getByRole('button', {name:'筛选', exact:true}).click()
      await page.getByRole('checkbox', {name:'未读', exact:true}).check()
      await page.waitForURL(url => new URLSearchParams(url.hash.split('?')[1]).get('state') === 'unread')
      if (unread.items.length) {
        await card(unread.items[0].id).waitFor()
        assert.deepEqual(await visibleIDs(), unread.items.map(item => item.id))
      } else {
        assert.equal(unread.total, 0)
        await page.getByText('没有找到书籍', {exact:true}).waitFor()
        assert.equal(await pagination.count(), 0)
      }
      if (unread.total > unread.items.length) {
        const nextUnreadResponse = await page.request.get(`${shelf}&state=unread&page=2`)
        assert(nextUnreadResponse.ok(), 'Unable to read unread shelf page 2')
        const nextUnread = await nextUnreadResponse.json()
        assert.equal(nextUnread.total, unread.total)
        assert.equal(nextUnread.items.length, Math.min(unread.items.length, unread.total - unread.items.length))
        const unreadIDs = new Set(unread.items.map(item => item.id))
        assert(nextUnread.items.every(item => !unreadIDs.has(item.id)), 'Unread shelf pages overlap')
        await pagination.getByRole('link', {name:'下一页', exact:true}).click()
        await page.waitForURL(url => {
          const query = new URLSearchParams(url.hash.split('?')[1])
          return query.get('state') === 'unread' && query.get('page') === '2'
        })
        await card(nextUnread.items[0].id).waitFor()
        assert.deepEqual(await visibleIDs(), nextUnread.items.map(item => item.id))
        await pagination.getByRole('button', {name:/跳转到指定页/}).click()
        const jump = pagination.getByRole('spinbutton', {name:'跳转页码'})
        assert.equal(await jump.inputValue(), '2')
        await jump.fill('1')
        await jump.press('Enter')
        await card(unread.items[0].id).waitFor()
        assert.deepEqual(await visibleIDs(), unread.items.map(item => item.id))
        assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('state'), 'unread')
        await pagination.getByRole('link', {name:'下一页', exact:true}).click()
        await card(nextUnread.items[0].id).waitFor()
      }
      await page.getByRole('button', {name:'清除筛选', exact:true}).click()
      await page.waitForURL(url => {
        const query = new URLSearchParams(url.hash.split('?')[1])
        return !query.has('state') && (query.get('page') ?? '1') === '1'
      })
      await card(first.items[0].id).waitFor()
      assert.deepEqual(await visibleIDs(), first.items.map(item => item.id))
    }
    if (mode === '--all-read') {
      assert.equal(await page.locator('.shelf-ready .read-badge').count(),first.items.length)
      assert.equal(unreadTotal, 0, 'Use a shelf with multiple pages and every volume marked read')
      console.log(JSON.stringify({books:total, unreadTotal, shelfMs, scanState:scan.state}))
      return
    }
    book = await unreadComic(secondItems)
    if (book) shelfPage = 2
    else book = await unreadComic(first.items)
    for (let candidatePage = checkedItems > first.items.length ? 3 : 2; !book && checkedItems < total; candidatePage++) {
      const next = await page.request.get(`${shelf}&page=${candidatePage}`)
      assert(next.ok(), `Unable to read shelf page ${candidatePage}`)
      const {items} = await next.json()
      assert(items.length > 0, `Shelf page ${candidatePage} returned no books`)
      checkedItems += items.length
      book = await unreadComic(items)
      shelfPage = candidatePage
    }
    assert(book, 'The shelf needs an unread comic with at least two pages')
    const progress = `${base}/api/books/${book.id}/progress?location=true`
    const decode = (target, number) => target.getByAltText(`第 ${number} 页`, {exact:true}).evaluate(img => img.decode())
    const location = await page.request.get(`${base}/api/books/${book.id}/progress?recorded=true`)
    assert(location.ok())
    assert.equal(await location.json(), 0, 'Use an account with no saved progress for this volume')
    let pageTurnMs, resumeMs
    try {
      await page.goto(`${base}/#/library?page=${shelfPage}`)
      await card(book.id).press('Enter')
      await page.getByRole('link', {name:'阅读', exact:true}).click()
      await decode(page, 1)
      const link = page.url()
      const progressSaved = page.waitForResponse(r => r.url() === progress && r.request().method() === 'PUT' && r.request().postDataJSON()?.page === 2)
      const turnStarted = performance.now()
      const [saved] = await Promise.all([
        progressSaved,
        page.keyboard.press('ArrowRight').then(async () => {
          await decode(page, 2)
          pageTurnMs = Math.round(performance.now() - turnStarted)
        }),
      ])
      assert(saved.ok())
      const returning = await login()
      try {
        const resumeStarted = performance.now()
        await returning.goto(link)
        await decode(returning, 2)
        resumeMs = Math.round(performance.now() - resumeStarted)
      } finally {
        await returning.close()
      }
      await page.getByRole('button', {name:'显示工具栏', exact:true}).press('m')
      await page.getByRole('link', {name:'返回书架', exact:true}).click()
      await card(book.id).waitFor()
      assert.equal(Number(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('page') ?? 1), shelfPage)
      await page.waitForFunction(href => document.activeElement?.getAttribute('href') === href,
        await card(book.id).getAttribute('href'))
    } finally {
      await page.goto('about:blank')
      assert.equal((await page.request.delete(progress)).status(), 204)
      const cleared = await page.request.get(`${base}/api/books/${book.id}/progress?recorded=true`)
      assert(cleared.ok())
      assert.equal(await cleared.json(), 0)
    }
    console.log(JSON.stringify({books:total, unreadTotal, shelfMs, pageTurnMs, resumeMs, scanState:scan.state, resumedPage:2, shelfPage}))
  } finally {
    await browser.close()
  }
}

check(...process.argv.slice(2)).catch(error => {
  console.error(error.message)
  process.exitCode = 1
})
