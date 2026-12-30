const assert = require('node:assert/strict')
const fs = require('node:fs')
const net = require('node:net')
const os = require('node:os')
const path = require('node:path')
const { once } = require('node:events')
const { spawn, execFileSync } = require('node:child_process')
const { setTimeout: delay } = require('node:timers/promises')
const { chromium } = require('playwright')

const root = path.resolve(__dirname, '..')

// Only fixture assertions need complete metadata across multiple pages.
async function fixtureBooks(page, base) {
  const all = []
  for (let n=1; ; n++) {
    const res = await page.request.get(base + '/api/books?expand=metadata&page=' + n)
    assert(res.ok(), 'fixture catalog HTTP ' + res.status())
    const {items, total} = await res.json()
    all.push(...items)
    if (!items.length || all.length >= total) return all
  }
}

async function primaryLibraryID(page, base) {
  const sources = await (await page.request.get(base + '/api/libraries')).json()
  const source = sources.find(item => item.primary)
  assert(source, '缺少主书库')
  assert.match(source.id, /^[0-9A-HJKMNP-TV-Z]{8}$/)
  return source.id
}

async function chooseSort(trigger, value) {
  await trigger.click()
  await trigger.page().locator(`.sort-panel:popover-open button[value="${value}"]`).click()
}

async function addValues(page, label, values) {
  const field = page.getByRole('textbox', {name:label, exact:true})
  for (const value of values) {
    await field.fill(value)
    await field.press('Enter')
  }
}

// Delay one real render long enough to observe whether leaving the view stops it.
function preparePdf(temp) {
  const real = execFileSync('which', ['pdftoppm'], {encoding: 'utf8'}).trim()
  const bin = path.join(temp, 'bin')
  fs.mkdirSync(bin)
  fs.copyFileSync(path.join(root, 'internal/archive/testdata/colors.pdf'),
    path.join(temp, '.local/library/Colors.pdf'))
  fs.writeFileSync(path.join(bin, 'pdftoppm'), `#!/bin/sh
if [ "$2" = 2 ] && [ -f "$HAMANGO_DELAY_RENDER" ]; then
  echo $$ > "$HAMANGO_RENDER_PID"
  exec sleep 30
fi
exec "$HAMANGO_PDFTOPPM" "$@"
`, {mode: 0o755})
  return {...process.env, PATH: bin + path.delimiter + process.env.PATH,
    HAMANGO_PDFTOPPM: real, HAMANGO_DELAY_RENDER: path.join(temp, 'delay'), HAMANGO_RENDER_PID: path.join(temp, 'pid')}
}

async function checkCancellation(env, start, leave) {
  fs.rmSync(env.HAMANGO_RENDER_PID, {force: true})
  fs.writeFileSync(env.HAMANGO_DELAY_RENDER, '')
  await start()
  let pid
  for (let attempt = 0; attempt < 200 && !pid; attempt++) {
    await delay(25)
    if (fs.existsSync(env.HAMANGO_RENDER_PID)) pid = Number(fs.readFileSync(env.HAMANGO_RENDER_PID, 'utf8'))
  }
  assert(pid > 0, 'PDF 第 2 页未开始渲染')
  fs.unlinkSync(env.HAMANGO_DELAY_RENDER)
  await leave()
  for (let attempt = 0; attempt < 80; attempt++) {
    try { process.kill(pid, 0) } catch (error) {
      if (error.code === 'ESRCH') return
      throw error
    }
    await delay(25)
  }
  assert.fail('离开页面两秒后，旧 PDF 渲染进程仍在运行')
}

async function enterPage(page,number) {
  await page.locator('.reader-bottom .page-number').click()
  const jump = page.locator('.reader-bottom .jump-page')
  await jump.fill(String(number))
  await jump.press('Enter')
}

async function verifySkippedPage(page, base) {
  await page.goto(base + '/#/library')
  await page.locator('.volume-card .card').filter({hasText:'Moon Atlas'}).click()
  const detail = page.url()
  const progress = base + '/api/books/' + new URL(detail).hash.split('?')[0].split('/').pop() + '/progress'
  assert((await page.request.delete(progress)).ok())
  let release
  const gate = new Promise(resolve => { release = resolve })
  const pattern = url => url.pathname.endsWith('/pages/2') && !url.searchParams.has('thumbnail') && !url.searchParams.has('warm')
  await page.route(pattern, async route => {
    await gate
    await route.continue()
  })
  try {
    const requested = page.waitForRequest(r => pattern(new URL(r.url())))
    await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
    await page.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
    await page.keyboard.press('ArrowRight')
    await requested
    await page.getByRole('status', {name:'正在加载第 2 页'}).waitFor({timeout:2000})
    const saved = page.waitForResponse(r => r.url() === progress + '?location=true' &&
      r.request().method() === 'PUT' && r.request().postDataJSON().page === 3)
    await page.keyboard.press('ArrowRight')
    await page.getByAltText('第 3 页', {exact:true}).evaluate(img => img.decode())
    assert((await saved).ok())
  } finally {
    release()
    await page.unrouteAll({behavior:'wait'})
  }
  await page.reload()
  await page.getByAltText('第 3 页', {exact:true}).evaluate(img => img.decode())
  await page.goto(detail)
  let finishResume
  const waiting = new Promise(resolve => { finishResume = resolve })
  const resumeURL = progress + '?location=true'
  const failResume = async route => {
    if (route.request().method() !== 'GET') return route.continue()
    await waiting
    await route.fulfill({status:503})
  }
  await page.route(resumeURL, failResume)
  const prematureRequests = []
  const observeResume = request => {
    if ((request.url().startsWith(progress.replace(/progress$/, 'pages/')) && !new URL(request.url()).searchParams.has('thumbnail')) ||
        (request.url() === resumeURL && request.method() === 'PUT')) {
      prematureRequests.push(request.url())
    }
  }
  page.on('request', observeResume)
  await page.getByRole('link', {name:'继续阅读', exact:true}).click()
  try {
    await page.getByRole('status', {name:'正在读取阅读进度'}).waitFor({timeout:2000})
  } finally {
    finishResume()
  }
  const retryResume = page.getByRole('button', {name:'重新读取进度'})
  await retryResume.waitFor()
  page.off('request', observeResume)
  assert.deepEqual(prematureRequests, [], '续读位置未知时不应请求页图或写入进度')
  assert.equal((await (await page.request.get(resumeURL)).json()).page, 3)
  await page.unroute(resumeURL, failResume)
  await retryResume.click()
  await page.getByAltText('第 3 页', {exact:true}).evaluate(img => img.decode())
  console.log('通过：跳过加载中的第 2 页，刷新后从第 3 页续读。')

  await page.route(pattern, route => route.fulfill({status:503}), {times:1})
  await page.keyboard.press('ArrowLeft')
  await page.getByRole('alert').filter({hasText:'无法读取第 2 页'}).waitFor()
  const position = await page.request.get(resumeURL)
  assert(position.ok())
  assert.equal((await position.json()).page, 3)
  const restored = page.waitForResponse(r => r.url() === resumeURL &&
    r.request().method() === 'PUT' && r.request().postDataJSON().page === 2)
  await page.getByRole('button', {name:'重新加载本页'}).press('Enter')
  assert(await page.locator('.reader-view').evaluate(el => document.activeElement === el))
  await page.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
  assert((await restored).ok())
  const savedAfterTurn = number => page.waitForResponse(response => response.url() === resumeURL &&
    response.request().method() === 'PUT' && response.request().postDataJSON().page === number)
  for (const [key, number] of [['ArrowRight', 3], ['ArrowLeft', 2]]) {
    const saved = savedAfterTurn(number)
    await page.keyboard.press(key)
    await page.getByAltText(`第 ${number} 页`, {exact:true}).evaluate(img => img.decode())
    assert((await saved).ok())
  }
  await page.reload()
  await page.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
  console.log('通过：漫画页请求失败时保留第 3 页进度，重试后从第 2 页续读。')

  let releaseWrite
  const waitingWrite = new Promise(resolve => { releaseWrite = resolve })
  const holdThirdPage = async route => {
    if (route.request().method() === 'PUT' && route.request().postDataJSON().page === 3) await waitingWrite
    await route.continue()
  }
  await page.route(resumeURL, holdThirdPage)
  const writesPage = number => request => request.url() === resumeURL &&
    request.method() === 'PUT' && request.postDataJSON().page === number
  const thirdStarted = page.waitForRequest(writesPage(3))
  let fourthStarted = false
  const trackFourth = request => { if (writesPage(4)(request)) fourthStarted = true }
  page.on('request', trackFourth)
  try {
    await page.keyboard.press('ArrowRight')
    await thirdStarted
    await page.keyboard.press('ArrowRight')
    await page.getByAltText('第 4 页', {exact:true}).evaluate(img => img.decode())
    assert.equal(fourthStarted, false, '第 3 页仍未保存时不应发送第 4 页写入')
    const fourthSaved = page.waitForResponse(response => writesPage(4)(response.request()))
    releaseWrite()
    assert((await fourthSaved).ok())
  } finally {
    releaseWrite()
    page.off('request', trackFourth)
    await page.unroute(resumeURL, holdThirdPage)
  }
  await page.reload()
  await page.getByAltText('第 4 页', {exact:true}).evaluate(img => img.decode())
  console.log('通过：延迟第 3 页的保存后仍可翻到第 4 页，刷新后恢复第 4 页。')
}

async function reopenFilters(page) {
  await page.getByRole('button',{name:/^筛选(?: · \d+)?$/,expanded:false}).press('Enter',{timeout:3000})
}

async function verifyBatchFilters(page, base) {
  await page.goto(base + '/#/library?filters=open&state=unread')
  const cards = page.locator('.volume-card')
  await cards.first().waitFor()
  const chosen = []
  for (const card of (await cards.all()).slice(0, 2)) {
    chosen.push((await card.locator('.card').getAttribute('href')).split('?')[0])
    await card.getByRole('checkbox').check()
  }
  assert.equal(chosen.length, 2)
  await page.locator('.filter-grid').waitFor({state:'hidden',timeout:3000})
  const failedId = chosen[1].split('/').pop()
  await page.route('**/api/books/' + failedId + '/progress', route => route.fulfill({status:503}), {times:1})
  const mark = page.getByRole('button', {name:'标记已读', exact:true})
  await mark.click()
  await page.getByText('已保存 1 卷，剩余 1 卷可重试', {exact:true}).waitFor()
  const remaining = cards.filter({has:page.locator('a[href^="' + chosen[1] + '?"]')})
  await remaining.waitFor()
  assert(await remaining.getByRole('checkbox').isChecked())
  await cards.locator('a[href^="' + chosen[0] + '?"]').waitFor({state:'detached'})
  await mark.click()
  await page.getByText('已将 1 卷标记为已读', {exact:true}).waitFor()
  await remaining.waitFor({state:'detached'})
  await reopenFilters(page)
  await page.getByRole('checkbox', {name:'已读', exact:true}).check()
  await page.getByRole('checkbox', {name:'未读', exact:true}).uncheck()
  await page.waitForURL(url => url.hash.includes('state=read') && !url.hash.includes('state=unread'))
  await page.locator('.grid.shelf-ready').waitFor()
  for (const href of chosen) await cards.locator('a[href^="' + href + '?"]').waitFor()
  console.log('通过：未读书架批量保存部分失败后保留失败卷，重试后两卷均出现在已读筛选。')
}

async function verifySeriesMark(page, base) {
  await page.goto(base + '/#/library')
  await page.locator('.volume-card .card').filter({hasText:'Moon Atlas'}).click()
  await page.locator('.hero-toolbar .series-name').click()
  await page.getByRole('button', {name:'编辑系列资料'}).click()
  const summary = page.getByLabel('简介')
  const save = page.getByRole('button', {name:'保存系列资料'})
  await summary.fill('系列简介初稿')
  const metadata = '**/api/series/metadata?**'
  let releaseSave
  const delayedSave = new Promise(resolve => { releaseSave = resolve })
  await page.route(metadata, async route => {
    const response = await route.fetch()
    await delayedSave
    await route.fulfill({response})
  }, {times:1})
  const sent = page.waitForRequest(r => r.method() === 'PUT' && r.url().includes('/api/series/metadata?'))
  await save.click()
  await sent
  await summary.fill('补充后的系列简介')
  releaseSave()
  await save.click()
  await page.getByText('补充后的系列简介', {exact:true}).waitFor()
  await page.reload()
  await page.getByText('补充后的系列简介', {exact:true}).waitFor()
  let release
  const gate = new Promise(resolve => { release = resolve })
  const pattern = '**/api/series/reading?**'
  await page.route(pattern, async route => {
    if (route.request().method() === 'PUT') await gate
    await route.continue()
  })
  try {
    const menu = page.getByRole('button', {name:'系列阅读操作'})
    await page.locator('.series-controls').waitFor()
    if (await menu.isVisible()) await menu.click()
    const started = page.waitForRequest(r => r.method() === 'PUT' && r.url().includes('/api/series/reading?'))
    await page.getByRole('button', {name:'全系列标记已读'}).click()
    await started
    await page.locator('.volume-card .card').first().click()
    await page.waitForURL(url => url.hash.startsWith('#/book/'))
    // The overview includes progress. It must wait until the series write completes.
    assert.equal(await page.locator('#volume-title').waitFor({timeout:300}).then(() => true, () => false), false)
    release()
    await page.locator('.book-cover-frame').getByRole('img', {name:'已读', exact:true}).waitFor()
  } finally {
    release()
    await page.unroute(pattern)
  }
  await page.locator('.hero-toolbar .series-name').click()
  await page.getByText('全系列已读完', {exact:true}).waitFor()
  await page.route(pattern, route => route.request().method() === 'GET'
    ? route.fulfill({status:503}) : route.continue())
  const menu = page.getByRole('button', {name:'系列阅读操作'})
  if (await menu.isVisible()) await menu.click()
  await page.getByRole('button', {name:'全系列标记未读'}).click()
  const error = page.getByRole('alert').filter({hasText:'无法加载系列进度'})
  await error.waitFor()
  assert.equal(await page.getByText('全系列已读完', {exact:true}).count(), 0)
  await page.unroute(pattern)
  await error.getByRole('button', {name:'重试'}).click()
  await page.getByRole('link', {name:'开始阅读', exact:true}).waitFor()
}

async function openSidebar(page) {
  const toggle = page.getByRole('button', {name:'切换侧边栏'})
  if (await toggle.getAttribute('aria-expanded') === 'false') await toggle.click()
}

async function skipGuide(page,base) {
  assert.equal((await page.request.put(base+'/api/me/guide',{data:{step:'skip'}})).status(),204)
}

async function scanAll(page) {
  await openSidebar(page)
  await page.getByRole('button', {name:'全部书库操作'}).click()
  await page.getByRole('menuitem', {name:'扫描全部书库'}).click()
  await page.getByRole('menuitem',{name:'确认扫描',exact:true}).click()
}

async function createdLibrary(response) {
  assert.equal(response.status(), 201)
  const source = await response.json()
  assert.match(source.id, /^[0-9A-HJKMNP-TV-Z]{8}$/)
  const jobId = Number(response.headers()['x-scan-job-id'])
  assert(Number.isSafeInteger(jobId) && jobId > 0, '添加书库应返回首次扫描编号')
  return {source, jobId}
}

async function addLibraryFromForm(page, base) {
  const [added] = await Promise.all([
    page.waitForResponse(r => r.url() === base + '/api/libraries' && r.request().method() === 'POST'),
    page.getByRole('button', {name:'添加并扫描'}).click(),
  ])
  const created = await createdLibrary(added)
  await page.waitForURL(base + '/#/library/' + created.source.id)
  return created
}

async function waitForScan(page, jobId) {
  const deadline = Date.now() + 10000
  const url = new URL('/api/tasks/status?jobId=' + jobId, page.url()).href
  for (;;) {
    const response = await page.request.get(url)
    assert.equal(response.status(),200,'无法读取扫描进度')
    const {state} = await response.json()
    if (state !== 'running' || Date.now() >= deadline) {
      assert.equal(state,'done','扫描任务 ' + jobId + ' 未正常完成')
      return
    }
    await delay(100)
  }
}

async function verifyFirstImport(page, base, temp) {
  // Pause real archive analysis on either side of the CBZ batch. The HTTP
  // response and the first readable card must not depend on scan completion.
  const directory = path.join(temp, 'first-import')
  fs.mkdirSync(directory)
  const gates = ['0.pdf', '2.pdf'].map(name => {
    const pdf = path.join(directory, name)
    fs.copyFileSync(path.join(temp, '.local/library/Colors.pdf'), pdf)
    fs.writeFileSync(pdf + '.hold', '')
    return pdf + '.hold'
  })
  const batch = 512
  for (let i = 0; i < batch; i++) {
    fs.copyFileSync(path.join(temp, '.local/library/Fern Valley.cbz'), path.join(directory, (1000+i)+'.cbz'))
  }
  page.setDefaultTimeout(6000)
  await page.goto(base + '/#/manage/libraries')
  await page.locator('main').getByRole('button', {name:'添加书库'}).click()
  await page.getByRole('region', {name:'添加书库', exact:true}).waitFor()
  assert.equal(await page.getByRole('dialog').count(), 0)
  await page.getByLabel('书库名称', {exact:true}).fill('首次导入')
  await page.getByLabel('服务器上的绝对目录').fill(directory)
  try {
    const {source, jobId} = await addLibraryFromForm(page, base)
    assert.equal(source.name, '首次导入')
    const progress = page.getByRole('link', {name:'查看扫描进度', exact:true})
    await progress.waitFor()
    async function checkTask(state) {
      const response = await page.request.get(base + '/api/tasks')
      assert(response.ok())
      const tasks = (await response.json()).filter(task => task.libraryId === source.id)
      assert.equal(tasks.length, 1, '添加书库只能安排一次扫描')
      assert.equal(tasks[0].id, jobId)
      assert.equal(tasks[0].kind, 'full')
      assert.equal(tasks[0].state, state)
      return tasks[0]
    }
    await checkTask('running')
    const cards = page.locator('.shelf-ready .card')
    await page.locator('.shelf-ready').waitFor({state:'attached'})
    assert.equal(await cards.count(), 0)
    fs.unlinkSync(gates[0])
    await cards.first().waitFor()
    // Keep the original shelf mounted while opening its first book in another tab.
    const href = await cards.first().evaluate(link => link.href)
    const reader = await page.context().browser().newPage({storageState:await page.context().storageState()})
    try {
      reader.setDefaultTimeout(6000)
      await reader.goto(href)
      await reader.getByRole('link', {name:'阅读', exact:true}).click()
      await reader.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
      await checkTask('running')
    } finally { await reader.close() }
    fs.unlinkSync(gates[1])
    await page.getByText('散本 ' + (batch + gates.length) + ' 本', {exact:true}).waitFor()
    await progress.waitFor({state:'hidden'})
    const finished = await checkTask('done')
    assert.equal(finished.report.opened, batch + gates.length)

    // Cancel a real, blocked pdfinfo after the first checkpoint. Retry must
    // reuse the published CBZ, and the canceled job must remain in history.
    const staged = path.join(temp, 'cancel-import')
    fs.mkdirSync(staged)
    fs.copyFileSync(path.join(directory,'1000.cbz'),path.join(staged,'0.cbz'))
    const blocked = path.join(staged,'1.pdf')
    fs.copyFileSync(path.join(directory,'2.pdf'),blocked)
    gates.push(blocked + '.hold')
    fs.writeFileSync(blocked + '.hold','')
    const added = await createdLibrary(await page.request.post(base+'/api/libraries',{data:{name:'停止测试',path:staged}}))
    await page.goto(base+'/#/library/'+added.source.id)
    await cards.first().waitFor()
    const saved = await cards.first().evaluate(a=>a.href)
    await page.goto(base+'/#/tasks')
    const row = page.locator('.task-row').filter({hasText:'停止测试'}).first()
    const [stopped] = await Promise.all([
      page.waitForResponse(r=>r.url()===base+'/api/tasks/cancel?jobId='+added.jobId),
      row.getByRole('button',{name:'停止任务 #'+added.jobId,exact:true}).click(),
    ])
    assert.equal(stopped.status(),202)
    await row.getByText('已停止',{exact:true}).waitFor()
    await page.goto(saved)
    await page.getByRole('link',{name:'阅读',exact:true}).click()
    await page.getByAltText('第 1 页',{exact:true}).evaluate(image=>image.decode())
    fs.unlinkSync(blocked+'.hold')
    await page.goto(base+'/#/tasks')
    const [retried] = await Promise.all([
      page.waitForResponse(r=>r.url().startsWith(base+'/api/library/scan?')),
      row.getByRole('button',{name:'重试',exact:true}).click(),
    ])
    const retry = await retried.json()
    await waitForScan(page,retry.id)
    const history = await (await page.request.get(base+'/api/tasks')).json()
    assert.equal(history.find(t=>t.id===added.jobId).state,'canceled')
    assert.equal(history.find(t=>t.id===retry.id).report.opened,1)
  } finally {
    for (const gate of gates) fs.rmSync(gate, {force:true})
  }
}

async function verifyPreviewCapacity(page, base) {
  page.setDefaultTimeout(5000)
  const url = base + '/api/admin/image-cache'
  const stats = async (limitMiB, state) => {
    const response = await page.request.get(url)
    assert.equal(response.status(), 200)
    const {previewStorage, previews} = await response.json()
    assert(previewStorage, '缓存统计应包含内页缩略图的容量与状态')
    assert.equal(previewStorage.limitMiB, limitMiB)
    assert.equal(previewStorage.state, state)
    return previews
  }
  await stats(0, 'ready')
  const book = (await fixtureBooks(page, base)).find(book => book.source === 'Capacity.cbz')
  assert(book)
  const preview = async n => {
    const response = await page.request.get(base + '/api/books/' + book.id + '/pages/' + n + '?thumbnail=1')
    assert.equal(response.status(), 200)
    assert.match(response.headers()['content-type'], /^image\//)
  }
  // Leave the final page uncached so the same request exercises both sides
  // of the capacity change without filling the file system or editing SQLite.
  for (let i = 2; i < book.pages; i++) await preview(i)
  const filled = await stats(0, 'ready')
  assert(filled.bytes > 1024 * 1024, '测试需至少 1 MiB 的已缓存缩略图')

  await page.goto(base + '/#/manage/libraries')
  const toolbar = page.locator('.libs-toolbar')
  const open = toolbar.getByRole('button', {name:'缓存管理', exact:true})
  const panel = page.getByRole('region', {name:'缓存管理', exact:true})
  const unlimited = panel.getByRole('radio', {name:'不限', exact:true})
  const custom = panel.getByRole('radio', {name:'自定义', exact:true})
  const limit = panel.getByRole('spinbutton', {name:'缓存上限'})
  const unit = panel.getByRole('combobox', {name:'容量单位'})
  const save = panel.getByRole('button', {name:'保存', exact:true})
  let writes = 0
  page.on('request', r => { if (r.url() === url && r.method() === 'PUT') writes++ })
  const expand = async () => {
    await open.press('Enter')
    await unlimited.waitFor()
    assert.equal(await open.getAttribute('aria-expanded'), 'true')
    assert.equal(await open.getAttribute('aria-controls'), await panel.getAttribute('id'))
    assert.equal(await page.getByRole('dialog').count(), 0)
    assert(await open.evaluate(el => el === document.activeElement))
  }
  const closed = async () => {
    await panel.waitFor({state:'hidden'})
    assert.equal(await open.getAttribute('aria-expanded'), 'false')
    assert(await open.evaluate(el => el === document.activeElement), '收起应恢复键盘焦点')
  }
  const fits = async width => {
    await page.setViewportSize({width, height:820})
    const bar = await toolbar.boundingBox()
    const box = await panel.boundingBox()
    const card = await page.locator('.lib-card').first().boundingBox()
    assert(box.y >= bar.y + bar.height && box.y + box.height <= card.y, '缓存管理应在工具栏和书库卡片之间')
    assert(await panel.evaluate(el => el.scrollWidth <= el.clientWidth && document.documentElement.scrollWidth <= innerWidth),
      '缓存管理横向溢出：' + width)
    const dir = process.env.HAMANGO_CHECK_SCREENSHOTS
    if (dir) {
      fs.mkdirSync(dir, {recursive:true})
      await page.screenshot({path:path.join(dir, 'preview-capacity-' + width + '.png'), animations:'disabled', fullPage:true})
    }
  }
  const submit = async (limitMiB, state) => {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.url() === url && r.request().method() === 'PUT'),
      save.click(),
    ])
    assert.deepEqual(response.request().postDataJSON(), {limitMiB})
    assert.equal(response.status(), 204)
    await panel.getByRole('button', {name:'已保存', exact:true}).waitFor()
    return stats(limitMiB, state)
  }
  await expand()
  assert(await unlimited.isChecked())
  await custom.check()
  assert.equal(await unit.inputValue(), 'GiB')
  await limit.fill('2')
  await fits(1327)
  await toolbar.getByRole('button', {name:'并发管理', exact:true}).click()
  await panel.waitFor({state:'hidden'})
  await expand()
  assert.equal(await limit.inputValue(), '2', '切换面板应保留缓存草稿')
  await limit.press('Escape')
  await closed()
  await expand()
  assert(await unlimited.isChecked(), '明确收起应放弃未保存的草稿')
  await custom.check()
  for (const invalid of ['0', '0.5', '1048577']) {
    await limit.fill(invalid)
    await panel.getByRole('alert').waitFor()
    assert(await save.isDisabled())
  }
  assert.equal(writes, 0)
  await limit.fill('2')
  const rejectSave = route => route.request().method() === 'PUT'
    ? route.fulfill({status:503,body:'保存失败，请重试'}) : route.continue()
  await page.route(url, rejectSave)
  await save.click()
  await panel.getByRole('alert').waitFor()
  await page.unroute(url, rejectSave)
  assert.equal(await limit.inputValue(), '2')
  await stats(0, 'ready')
  await submit(2048, 'ready')
  await unit.selectOption('MiB')
  await limit.fill('1')
  const paused = await submit(1, 'limit')
  assert.equal(paused.bytes, filled.bytes, '降低上限不应删除已有内页')
  await panel.getByText(/达到缓存上限/).waitFor()
  await fits(320)
  await preview(2)
  await preview(book.pages)
  const after = await stats(1, 'limit')
  assert(after.hits > paused.hits, '达到上限后已有缩略图应继续命中')
  assert.equal(after.count, filled.count, '达到上限后新图只应现场生成')
  await page.goto(base + '/#/manage/dashboard')
  const distribution = page.locator('.distribution')
  await distribution.getByRole('status').filter({hasText:'达到缓存上限'}).waitFor()
  await page.goto(base + '/#/manage/libraries')
  await expand()
  assert(await custom.isChecked())
  assert.equal(await unit.inputValue(), 'MiB')
  assert.equal(await limit.inputValue(), '1')
  await unlimited.check()
  await submit(0, 'ready')
  await panel.getByRole('button', {name:'收起缓存管理'}).click()
  await closed()
  assert.equal(writes, 4, '一次失败、两次限额和一次恢复不限')
  await preview(book.pages)
  assert.equal((await stats(0, 'ready')).count, filled.count + 1, '恢复不限后可继续缓存')

  // Simulate storage pressure in read-only snapshots, never on the host disk.
  const lowSpace = async route => {
    const response = await route.fetch()
    const json = await response.json()
    Object.assign((json.cache || json).previewStorage, {state:'lowSpace', availableBytes:512 * 1024 * 1024})
    await route.fulfill({response, json})
  }
  await page.route(base + '/api/admin/dashboard', lowSpace, {times:1})
  await page.route(url, lowSpace, {times:1})
  await page.goto(base + '/#/manage/dashboard')
  await distribution.getByRole('status').filter({hasText:'磁盘空间不足'}).waitFor()
  await distribution.getByRole('button', {name:'图片缓存', exact:true}).click()
  const cache = distribution.getByRole('region', {name:'图片缓存', exact:true})
  await cache.getByRole('status').filter({hasText:'磁盘空间不足'}).waitFor()
  assert(await cache.evaluate(el => el.scrollWidth <= el.clientWidth && document.documentElement.scrollWidth <= innerWidth))
  await cache.getByRole('button', {name:'刷新缓存统计'}).click()
  await cache.getByText(/磁盘空间不足/).waitFor({state:'hidden'})
}

async function startDelayedScan(page) {
  await page.evaluate(() => {
    const fetch = window.fetch.bind(window)
    const gate = new Promise(resolve => { window.releaseBookScan = resolve })
    window.fetch = async (...args) => {
      if (args[0] === '/api/library/scan?kind=full') await gate
      return fetch(...args)
    }
  })
  await scanAll(page)
  return () => page.evaluate(() => window.releaseBookScan())
}

async function verifyPdf(page, base, env, temp) {
  await page.goto(base + '/#/library')
  await page.locator('.volume-card .card').filter({hasText: 'Color Study'}).click()
  const detail = page.url()
  const bookID = new URL(detail).hash.split('?')[0].split('/').pop()
  const progressURL = base + '/api/books/' + bookID + '/progress?location=true'
  async function savedPage() {
    const response = await page.request.get(progressURL)
    assert(response.ok())
    return (await response.json()).page
  }
  await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
  const first = page.getByAltText('第 1 页', {exact: true})
  await first.evaluate(img => img.decode())
  await checkCancellation(env, () => page.keyboard.press('ArrowRight'), async () => {
    const loading = page.getByRole('status', {name:'正在加载第 2 页'})
    await loading.waitFor({timeout: 2000})
    assert.equal(await savedPage(), 1)
    await page.keyboard.press('ArrowLeft')
    await first.evaluate(img => img.decode())
    assert.equal(await loading.count(), 0)
  })
  await page.route(url => url.pathname === '/api/books/' + bookID + '/pages/2' &&
    !url.searchParams.has('thumbnail') && !url.searchParams.has('warm'),
    route => route.fulfill({status: 503}), {times: 1})
  await page.keyboard.press('ArrowRight')
  const retryPage = page.getByRole('button', {name: '重新加载本页'})
  await retryPage.waitFor()
  assert.equal(await savedPage(), 1)
  const saved = page.waitForResponse(response => response.url() === progressURL &&
    response.request().method() === 'PUT' && response.request().postDataJSON().page === 2)
  await retryPage.click()
  await page.getByAltText('第 2 页', {exact: true}).evaluate(img => img.decode())
  assert((await saved).ok())
  assert.equal(await savedPage(), 2)
  await page.goto(detail)
  await page.getByRole('button', {name:'编辑元数据与封面'}).click()
  const choose = page.getByRole('button', {name: '选择封面'})
  const preview = page.getByAltText('所选页面预览')
  const number = page.getByLabel('封面页码')
  const save = page.getByRole('button', {name: '保存封面'})
  await choose.press('Enter')
  assert(await number.evaluate(input => input === document.activeElement), '打开封面编辑器后焦点应在页码输入框')
  await preview.evaluate(img => img.decode())
  // Detail previews and the cover picker share the same thumbnail.
  await page.locator('.preview-strip img').last().evaluate(img => img.decode())
  assert((await page.request.post(base+'/api/admin/image-cache/clear',{data:{kind:'previews'}})).ok())
  await checkCancellation(env, () => number.fill('2'),
    () => page.getByRole('button', {name: '取消', exact: true}).click())
  assert(await choose.evaluate(button => button === document.activeElement), '取消编辑后应回到选择封面按钮')
  await page.route(url => url.pathname.endsWith('/cover') && url.searchParams.get('page') === '2',
    route => route.fulfill({status: 503}), {times: 1})
  await choose.click()
  const retry = page.getByRole('button', {name: '重试'})
  await retry.waitFor()
  assert(await save.isDisabled())
  await retry.press('Enter')
  assert(await number.evaluate(input => input === document.activeElement), '重试封面预览后焦点应回到页码输入框')
  await preview.evaluate(img => img.decode())
  const bytes = await preview.evaluate(async img =>
    Array.from(new Uint8Array(await (await fetch(img.src)).arrayBuffer())))
  await save.click()
  await choose.waitFor()
  assert(await choose.evaluate(button => button === document.activeElement), '保存封面后应回到选择封面按钮')
  const cover = await page.request.get(new URL(await page.locator('.book-cover').getAttribute('src'), base).href)
  assert(cover.ok())
  assert.deepEqual(await cover.body(), Buffer.from(bytes))
  console.log('通过：PDF 离页和关闭预览均终止渲染，重试后保存的封面与预览一致。')
  await page.getByRole('dialog',{name:'编辑卷册'}).getByRole('button',{name:'关闭',exact:true}).click()
  const releaseScan = await startDelayedScan(page)
  await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
  await page.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
  execFileSync('python3', ['-c', `
from PIL import Image
Image.new("RGB", (80, 120), (0, 255, 0)).save(".local/library/Colors.pdf")
`], {cwd:temp})
  await releaseScan()
  const pixel = await first.evaluate(async img => {
    await img.decode()
    const ctx = document.createElement('canvas').getContext('2d')
    ctx.drawImage(img, 0, 0, 1, 1)
    return Array.from(ctx.getImageData(0, 0, 1, 1).data)
  })
  assert(pixel[1] > 240 && pixel[0] < 15 && pixel[2] < 15, '应显示替换后的绿色 PDF 页面')
  assert.equal(await savedPage(), 1)

}

async function verifyEpubImage(page, base, temp) {
  await page.goto(base + '/#/library')
  await page.locator('.volume-card .card').filter({hasText: 'Chapter Study'}).click()
  await page.locator('time[datetime="2024-02-29"]').waitFor()
  const epubDetail = page.url()
  await page.getByRole('link', {name:'按发行年份浏览 2024', exact:true}).click()
  await page.waitForURL(url => url.hash.endsWith('?releaseYear=2024'))
  const datedCards = page.locator('.shelf-ready .volume-card .card')
  await datedCards.filter({hasText:'Chapter Study'}).waitFor()
  assert.deepEqual(await datedCards.locator('.card-title').allTextContents(), ['Chapter Study'])
  await page.goto(epubDetail)
  await page.route('**/api/me/reader-preferences', async route => {
    const response = await route.fetch()
    await route.fulfill({response, json:{...await response.json(), background:'white'}})
  }, {times:1})
  let releaseChapter
  const chapterWaiting = new Promise(resolve => { releaseChapter = resolve })
  await page.route('**/pages/2?*', async route => {
    await chapterWaiting
    const response = await route.fetch()
    const blocks = await response.json()
    blocks.find(block => block.image).image = 'data:image/png;base64,AA=='
    await route.fulfill({response, contentType: 'application/json; charset=utf-8', json: blocks})
  }, {times: 1})
  const releaseScan = await startDelayedScan(page)
  await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
  await page.getByAltText('第 1 页', {exact: true}).evaluate(img => img.decode())
  await page.keyboard.press('ArrowRight')
  try {
    const status = page.getByRole('status', {name:'正在加载第 2 页'})
    await status.waitFor({timeout:2000})
    const colors = await status.evaluate(el => [getComputedStyle(el).color,
      getComputedStyle(el.closest('.reader-stage')).backgroundColor])
    assert.deepEqual(colors, ['rgb(33, 33, 33)', 'rgb(255, 255, 255)'])
  } finally {
    releaseChapter()
  }
  await page.getByText('The end.', {exact: true}).waitFor()
  const retry = page.getByRole('button', {name: /重新加载插图/})
  await page.route('**/pages/2?*', route => route.fulfill({status:503}), {times:1})
  await retry.click({timeout: 2500})
  const retryNotice = page.locator('.image-retry').filter({has:retry}).getByRole('alert')
  assert.equal(await retryNotice.textContent(), '插图重试失败')
  await page.getByText('The end.', {exact:true}).waitFor()
  await retry.click({timeout: 2500})
  await page.getByAltText('Blue panel', {exact: true}).evaluate(img => img.decode())
  assert(await page.getByText('The end.', {exact: true}).isVisible())
  await page.keyboard.press('Escape')
  await page.getByRole('button', {name:'目录', exact:true}).click()
  await page.getByRole('button', {name:'Crossing at night'}).waitFor()
  const contents = page.getByRole('region', {name:'章节目录'})
  await contents.getByRole('button').last().focus()
  await page.keyboard.press('Tab')
  assert(!await contents.isVisible(),'Tab 离开章节目录时收起')
  assert(await page.evaluate(()=>document.activeElement !== document.body))
  await page.getByRole('button', {name:'目录', exact:true}).click()
  await contents.getByRole('button').last().focus()
  await page.keyboard.press('ArrowLeft')
  assert(await page.getByText('The end.', {exact:true}).isVisible(), '目录展开期间误翻到上一章')
  execFileSync('python3', ['-c', `
from pathlib import Path
from zipfile import ZipFile
import os
p = Path(".local/library/Chapter Study.epub")
original = p.stat()
updated = p.with_suffix(".tmp")
with ZipFile(p) as old, ZipFile(updated, "w") as new:
    for entry in old.infolist():
        data = old.read(entry)
        if entry.filename == "OPS/nav.xhtml":
            data = data.replace(b"at night", b"at dawn").replace(b'href="p/a.xhtml"', b'href="p/a.xhtml#dawn"')
        if entry.filename == "OPS/p/b.xhtml":
            data = data.replace(b"</body>", b'<p><a href="a.xhtml#dawn">' + b"Footnote" * 10 + b"<strong>" + b"Footnote" * 10 + b"</strong>" + b"Footnote" * 10 + b"</a></p></body>")
        if entry.filename == "OPS/p/a.xhtml":
            data = data.replace(b"<p>The end.</p>", b'<p><a href="#dawn">Jump within chapter</a></p>' + b"<p>Night</p>" * 39 + b'<p id="dawn">A new ending.</p>' + b"<p>Morning</p>" * 40)
        new.writestr(entry, data)
with ZipFile(updated, "a") as new:
    new.comment = bytes(original.st_size - updated.stat().st_size)
os.utime(updated, ns=(original.st_atime_ns, original.st_mtime_ns))
assert updated.stat().st_size == original.st_size
updated.replace(p)
`], {cwd:temp})
  await releaseScan()
  await page.getByRole('button', {name:'Crossing at dawn'}).waitFor({timeout:3000})
  const ending = page.getByText('A new ending.', {exact:true})
  await ending.waitFor({timeout:3000})
  await page.keyboard.press('Escape')
  const withinChapter = page.getByRole('link', {name:'Jump within chapter', exact:true})
  const localAnchorSaved = page.waitForResponse(response => response.url().includes('/progress?location=true') &&
    response.request().method() === 'PUT' && response.request().postDataJSON().block === 43)
  await withinChapter.press('Enter')
  assert((await localAnchorSaved).ok())
  assert(await ending.evaluate(el => el === document.activeElement))
  await page.getByRole('button', {name:'目录', exact:true}).click()
  assert.equal(await contents.getByRole('button', {name:'Crossing at dawn'}).getAttribute('aria-current'), 'page')
  const anchorSaved = page.waitForResponse(response => response.url().includes('/progress?location=true') &&
    response.request().method() === 'PUT' && response.request().postDataJSON().block === 43)
  await page.getByRole('button', {name:'Crossing at dawn'}).click()
  assert((await anchorSaved).ok())
  await page.reload()
  await ending.waitFor()
  await page.waitForFunction(() => {
    const stage = document.querySelector('.reader-stage')
    const target = stage?.querySelector('.chapter')?.children[43]
    if (!target || !stage) return false
    const top = target.getBoundingClientRect().top
    return stage.scrollTop > 0 && Math.abs(top - stage.getBoundingClientRect().top) <= 2
  }, null, {timeout:3000})
  await page.keyboard.press('Home')
  const previousViewport = page.viewportSize()
  await page.setViewportSize({width:320, height:568})
  const jump = page.getByRole('link').filter({hasText:'Footnote'})
  await jump.first().waitFor({state:'visible'})
  assert.equal(await jump.count(), 1, '同一脚注应只有一个键盘焦点')
  assert(await jump.evaluate(el => {
    const stage = el.closest('.reader-stage')
    return stage.scrollWidth <= stage.clientWidth && el.getBoundingClientRect().right <= innerWidth
  }), '长脚注链接应在手机阅读区域内换行')
  const jumpSaved = page.waitForResponse(response => response.url().includes('/progress?location=true') &&
    response.request().method() === 'PUT' && response.request().postDataJSON().block === 43)
  await jump.press('Enter')
  assert((await jumpSaved).ok())
  assert(await ending.evaluate(el => el === document.activeElement), '跨章跳转后焦点未到目标段落')
  await page.setViewportSize(previousViewport)
  const firstWord = await ending.evaluate(element => {
    const range = document.createRange()
    element.scrollIntoView({block:'center'})
    const node = document.createTreeWalker(element, NodeFilter.SHOW_TEXT, {
      acceptNode: node => node.textContent.includes('new') ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_SKIP
    }).nextNode()
    range.selectNodeContents(node)
    const rect = range.getBoundingClientRect()
    return {x:rect.left + 1, end:rect.right - 1, y:rect.top + rect.height / 2}
  })
  await page.bringToFront()
  await page.mouse.move(firstWord.x, firstWord.y)
  await page.mouse.down()
  await page.mouse.move(firstWord.end, firstWord.y, {steps:8})
  await page.mouse.up()
  assert(await page.evaluate(() => window.getSelection()?.toString().includes('new')), '拖选正文后选区消失')
  assert.equal(await page.locator('.reader-top').count(), 0, '拖选正文时打开了工具栏')


}

async function verifyListNavigation(page, base) {
  await page.goto(base + '/#/shared-lists')
  await page.getByRole('button', {name:'新建书单'}).click()
  await page.getByLabel('书单名称').fill('稍后查看')
  let resume, markStored
  const hold = new Promise(resolve => { resume = resolve })
  const stored = new Promise(resolve => { markStored = resolve })
  await page.route('**/api/readlists', async route => {
    const response = await route.fetch()
    markStored(response.ok())
    await hold
    await route.fulfill({response})
  }, {times:1})
  await page.getByRole('dialog').getByRole('button', {name:'创建书单'}).click()
  assert(await stored)
  const finished = page.waitForResponse(r => r.request().method()==='POST' && r.url().endsWith('/api/readlists'))
  try {
    await page.evaluate(() => { location.hash = '/library' })
    await page.locator('.volume-card').first().waitFor()
  } finally { resume() }
  await finished
  await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
  assert.equal(new URL(page.url()).hash, '#/library', '书单保存完成后应保留当前页面')
  await page.goto(base + '/#/shared-lists')
  await page.getByRole('link', {name:'稍后查看 · 0 本书'}).waitFor()
  const listName = '周末阅读'.repeat(12)
  const response = await page.request.post(base + '/api/readlists', {
    data: {name: '待改名书单', books: []}
  })
  assert(response.ok())
  const list = await response.json()
  await page.goto(base + '/#/readlists/' + list.id)
  await page.getByRole('button', {name:'书单设置'}).click()
  const renameField = page.getByLabel('书单名称')
  await renameField.fill(listName)
  const saveName = page.getByRole('button', {name:'保存',exact:true})
  await page.route('**/api/readlists/' + list.id + '?revision=*',
    route => route.fulfill({status:503, body:'书单保存暂时不可用'}), {times:1})
  await saveName.click()
  await page.getByRole('alert').filter({hasText:'书单保存暂时不可用'}).waitFor()
  await page.waitForLoadState('networkidle')
  assert(await renameField.isVisible(), '改名失败后应保留输入框')
  assert.equal(await renameField.inputValue(), listName)
  await saveName.click()
  await page.getByRole('heading', {name:listName, exact:true}).waitFor()
  await page.getByRole('button',{name:'添加漫画'}).click()
  const picker = page.getByRole('dialog')
  const ids = []
  for (const title of ['Moon Atlas','Fern Valley']) {
    await picker.locator('.choice').filter({hasText:title}).getByRole('checkbox').check()
  }
  await picker.getByRole('button',{name:'加入书单'}).click()
  for (const title of ['Moon Atlas','Fern Valley']) {
    const link=page.locator('ol.lists').getByRole('link',{name:title,exact:true})
    ids.push((await link.getAttribute('href')).split('/')[2])
  }
  await page.route('**/navigation/*', route => route.fulfill({status: 503}), {times: 1})
  await page.getByRole('link', {name: '继续阅读', exact: true}).click()
  await page.getByAltText('第 3 页', {exact: true}).evaluate(img => img.decode())
  await page.setViewportSize({width:320, height:568})
  await page.keyboard.press('Escape')
  const footer = await page.locator('.reader-bottom').boundingBox()
  const notice = await page.getByRole('alert').filter({hasText:'无法加载书单导航'}).boundingBox()
  assert(notice.y + notice.height <= footer.y, '手机阅读提示遮住了翻页栏')
  await page.getByRole('button', {name: '重新加载书单导航'}).click({timeout: 2500})
  await page.keyboard.press('Escape')
  const positions = ids.map(id => base + '/api/books/' + id + '/progress?location=true')
  let releaseFirst
  const firstPending = new Promise(resolve => { releaseFirst = resolve })
  const savingFourth = request => request.url() === positions[0] &&
    request.method() === 'PUT' && request.postDataJSON().page === 4
  const holdFirst = async route => {
    if (savingFourth(route.request())) await firstPending
    await route.continue()
  }
  await page.route(positions[0], holdFirst)
  try {
    const firstStarted = page.waitForRequest(savingFourth)
    await page.keyboard.press('ArrowRight')
    await firstStarted
    const secondSaved = page.waitForResponse(r => r.url() === positions[1] &&
      r.request().method() === 'PUT' && r.request().postDataJSON().page === 1)
    await page.getByRole('link', {name: '阅读下一本'}).click()
    await page.getByAltText('第 1 页', {exact: true}).evaluate(img => img.decode())
    assert((await secondSaved).ok())
    const firstSaved = page.waitForResponse(r => savingFourth(r.request()))
    releaseFirst()
    assert((await firstSaved).ok())
    for (const [index, expected] of [4, 1].entries()) {
      const position = await page.request.get(positions[index])
      assert(position.ok())
      assert.equal((await position.json()).page, expected)
    }
  } finally {
    releaseFirst()
    await page.unroute(positions[0], holdFirst)
  }
  assert(page.url().includes('/book/' + ids[1] + '/read'))
  await page.keyboard.press('Escape')
  await page.getByRole('link', {name:'阅读上一本'}).click()
  await page.getByAltText('第 4 页', {exact:true}).evaluate(image => image.decode())
  const lastSaved = page.waitForResponse(r => r.url() === positions[0] &&
    r.request().method() === 'PUT' && r.request().postDataJSON().page === 10)
  await page.keyboard.press('End')
  await page.getByAltText('第 10 页', {exact:true}).evaluate(image => image.decode())
  assert((await lastSaved).ok())
  await page.keyboard.press('Escape')
  assert(await page.getByRole('button', {name:'下一页', exact:true}).isDisabled())
  await page.getByRole('link', {name:'阅读下一本'}).click()
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  await page.goBack()
  await page.getByAltText('第 10 页', {exact:true}).evaluate(image => image.decode())
  await page.goForward()
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  // Restore the unfinished first volume used by the subsequent series-status scenario.
  assert((await page.request.put(positions[0], {data:{page:4,block:0}})).ok())
  await page.keyboard.press('Escape')
  const back = page.getByRole('link', {name: '← ' + listName})
  const settings = page.getByRole('button', {name:'阅读设置',exact:true})
  for (const control of [back, settings]) {
    const box = await control.boundingBox()
    assert(box.width > 0 && box.x >= 0 && box.x + box.width <= 320)
  }
  await page.keyboard.press('m')
  await page.getByRole('button', {name:'显示工具栏'}).waitFor({timeout:2000})
  await page.keyboard.press('m')
  await settings.waitFor({timeout:2000})
  await page.keyboard.press('f')
  await page.waitForFunction(() => document.fullscreenElement !== null, null, {timeout:2000})
  await page.getByRole('button', {name:'退出全屏', exact:true}).click()
  await page.waitForFunction(() => document.fullscreenElement === null, null, {timeout:2000})
  await page.keyboard.press('m')
  await page.keyboard.press('s')
  const directionControl = page.getByLabel('阅读方向')
  await directionControl.waitFor({timeout:2000})
  await page.keyboard.press('s')
  await directionControl.waitFor({state:'hidden', timeout:2000})
  assert(await settings.evaluate(button => button === document.activeElement))
  await page.keyboard.press('s')
  await directionControl.focus()
  await page.keyboard.press('s')
  assert(await directionControl.isVisible())
  await page.keyboard.press('Escape')
  async function setDirection(direction) {
    await settings.click()
    const saved = page.waitForResponse(r => r.url().endsWith('/api/me/reader-preferences') &&
      r.request().method() === 'PUT')
    const settingsPanel = page.locator('.reader-options')
    const box = await settingsPanel.boundingBox()
    assert(box.x >= 0 && box.x + box.width <= page.viewportSize().width)
    await directionControl.focus()
    let release
    const hold = new Promise(resolve => { release = resolve })
    await page.route('**/api/me/reader-preferences', async route => {
      await hold
      await route.continue()
    }, {times:1})
    try {
      await directionControl.selectOption(direction)
      await page.waitForFunction(() => document.querySelector('.reader-options select').disabled)
      await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
    } finally { release() }
    assert((await saved).ok())
    await page.waitForFunction(() => !document.querySelector('.reader-options select').disabled)
    assert(await directionControl.evaluate(select => document.activeElement === select), '保存阅读方向后应保留键盘焦点')
    await page.keyboard.press('Escape')
  }
  await page.route('**/api/me/reader-preferences', route => route.fulfill({status:503}), {times:1})
  await page.keyboard.press('c')
  const preferenceError = page.locator('.reader-message').filter({hasText:'无法保存阅读设置'})
  await preferenceError.waitFor({timeout:2000})
  assert(await page.locator('.reader-stage.scale-screen').isVisible())
  for (const [key, field, value] of [
    ['r','direction','rtl'], ['l','direction','ltr'], ['r','direction','rtl'],
    ['c','scale','width'], ['c','scale','height'], ['c','scale','original']
  ]) {
    const saved = page.waitForResponse(r => r.url().endsWith('/api/me/reader-preferences') &&
      r.request().method() === 'PUT', {timeout:2000})
    await page.keyboard.press(key)
    assert((await saved).ok())
    const persisted = await (await page.request.get(base + '/api/me/reader-preferences')).json()
    assert.equal(persisted[field], value)
    if (value === 'original') {
      const edges = await page.locator('.reader-stage.scale-original').evaluate(stage => {
        const image = stage.querySelector('img')
        stage.scrollLeft = 0
        const left = image.getBoundingClientRect().left - stage.getBoundingClientRect().left
        stage.scrollLeft = stage.scrollWidth
        stage.scrollTop = stage.scrollHeight
        const right = image.getBoundingClientRect().right - stage.getBoundingClientRect().left
        return {left, right, viewport:stage.clientWidth, width:image.getBoundingClientRect().width}
      })
      assert.equal(edges.width, 480)
      assert.equal(edges.left, 0)
      assert.equal(edges.right, edges.viewport)
    }
    await preferenceError.waitFor({state:'hidden', timeout:2000})
  }
  const advance = page.waitForResponse(r => r.url().includes('/progress') &&
    r.request().method() === 'PUT' && r.request().postDataJSON()?.page === 2)
  await page.keyboard.press('ArrowLeft')
  await page.getByAltText('第 2 页', {exact:true}).evaluate(image => image.decode())
  assert((await advance).ok())
  const stage = page.locator('.reader-stage.scale-original')
  assert.deepEqual(await stage.evaluate(el => [el.scrollLeft, el.scrollTop]), [0, 0])
  const fitSaved = page.waitForResponse(r => r.url().endsWith('/api/me/reader-preferences') &&
    r.request().method() === 'PUT' && r.request().postDataJSON().scale === 'screen')
  await page.keyboard.press('c')
  assert((await fitSaved).ok())
  let releasePreferences
  const gate = new Promise(resolve => { releasePreferences = resolve })
  await page.route('**/api/me/reader-preferences', async route => {
    await gate
    await route.fulfill({status:503})
  }, {times:1})
  const restoreProgress = page.waitForResponse(r => r.url().includes('/progress?location=true') && r.request().method()==='GET')
  await page.reload()
  const resumed = page.getByAltText('第 2 页', {exact:true})
  try {
    assert.equal((await (await restoreProgress).json()).page,2)
    await page.locator('.reader-stage').waitFor()
    await page.keyboard.press('ArrowRight')
    assert.equal(await page.locator('.reader-stage img').count(),0,'设置未就绪时不能按默认方向加载正文')
  } finally {
    const preferences = page.waitForResponse(r => r.url().endsWith('/api/me/reader-preferences'))
    releasePreferences()
    await preferences
  }
  await resumed.evaluate(image => image.decode())
  await page.keyboard.press('ArrowRight')
  assert(await resumed.isVisible(), '方向设置读取失败后页码发生变化')
  await page.getByRole('button', {name:'重新读取设置'}).click()
  await page.waitForFunction(() => !document.querySelector('.reader-options select')?.disabled)
  await settings.click()
  await page.getByAltText('第 2 页', {exact:true}).evaluate(image => image.decode())
  await page.keyboard.press('ArrowRight')
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  await page.keyboard.press('Escape')
  await setDirection('ltr')
  await settings.click()
  const swipeSaved = page.waitForResponse(r => r.url().endsWith('/api/me/reader-preferences') &&
    r.request().method() === 'PUT')
  let finishSwipeSave
  const pendingSwipeSave = new Promise(resolve => { finishSwipeSave = resolve })
  await page.route('**/api/me/reader-preferences', async route => {
    await pendingSwipeSave
    await route.continue()
  }, {times:1})
  try {
    await page.getByLabel('滑动翻页').check()
    await page.waitForFunction(() => document.querySelector('.reader-options input').disabled &&
      document.activeElement === document.body)
    await page.keyboard.press('Escape')
    await directionControl.waitFor({state:'hidden'})
    assert(await settings.evaluate(button => button === document.activeElement), '保存期间关闭设置应返回设置按钮')
  } finally { finishSwipeSave() }
  assert((await swipeSaved).ok())
  const touch = await page.context().newCDPSession(page)
  await touch.send('Emulation.setTouchEmulationEnabled', {enabled:true, maxTouchPoints:2})
  const dispatch = (type, points) => touch.send('Input.dispatchTouchEvent', {type, touchPoints:points})
  try {
    await dispatch('touchStart', [{x:180,y:240,id:1}, {x:130,y:240,id:2}])
    await dispatch('touchMove', [{x:200,y:240,id:1}, {x:110,y:240,id:2}])
    await dispatch('touchEnd', [])
    await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
    const swipeLeft = async () => {
      await dispatch('touchStart', [{x:240,y:240}])
      await dispatch('touchMove', [{x:180,y:240}])
      await dispatch('touchMove', [{x:80,y:240}])
      await dispatch('touchEnd', [])
    }
    const stage = page.locator('.reader-stage')
    const left = await stage.evaluate(el=>el.scrollLeft)
    await swipeLeft()
    await page.waitForFunction(x=>document.querySelector('.reader-stage').scrollLeft>x,left,{timeout:2000})
    assert(await page.getByAltText('第 1 页',{exact:true}).isVisible())
    await settings.click()
    await page.getByRole('button',{name:'重置缩放'}).click()
    await page.keyboard.press('Escape')
    await swipeLeft()
    await page.getByAltText('第 2 页', {exact:true}).evaluate(image => image.decode(), null, {timeout:2000})
  } finally {
    await touch.send('Emulation.setTouchEmulationEnabled', {enabled:false})
    await touch.detach()
  }
  await back.click()
  await page.setViewportSize({width:1280, height:720})
  await page.waitForURL(url => url.hash.split('?')[0] === '#/readlists/' + list.id)
  console.log('通过：书单导航失败后可原位重试，按书单顺序跨卷并返回。')
}

async function verifyDashboardRename(page, base) {
  await page.goto(base + '/#/')
  const recent = page.locator('[data-home-row="recent-books"]')
  await recent.getByRole('link', {name:'Fern Valley', exact:true}).click()
  await saveTitleWhileLeaving(page, '林谷手记', async () => {
    await page.goBack()
    await page.locator('main .sr-only').filter({hasText:/^主页$/}).waitFor({state:'attached'})
  })
  await recent.getByRole('link', {name:/林谷手记/}).waitFor({timeout:2500})

  const books = await fixtureBooks(page, base)
  const ids = ['Moon Atlas', '林谷手记'].map(title => books.find(book => book.title === title).id)
  const list = await page.request.post(base + '/api/readlists', {data:{name:'改名验收', books:ids}})
  assert(list.ok())
  const path = '/readlists/' + (await list.json()).id
  await recent.getByRole('link', {name:/林谷手记/}).click()
  await saveTitleWhileLeaving(page, '林谷新版', async () => {
    await page.evaluate(path => { location.hash = path }, path)
    await page.getByRole('heading', {name:'改名验收'}).waitFor()
  })
  const members = page.locator('ol.lists a strong')
  await members.filter({hasText:'林谷新版'}).waitFor({timeout:2500})
  assert.deepEqual(await members.allTextContents(), ['Moon Atlas', '林谷新版'])
}

async function saveTitleWhileLeaving(page, newTitle, leave) {
  await page.getByRole('button', {name:'编辑元数据与封面'}).click()
  const editor = page.getByRole('button', {name:'编辑元数据',exact:true})
  const titleInput = page.getByRole('textbox', {name:'漫画名', exact:true})
  await editor.press('Enter')
  assert(await titleInput.evaluate(input => input === document.activeElement), '打开元数据编辑器后应聚焦首个字段')
  await page.locator('.metadata-form').getByRole('button', {name:'取消', exact:true}).click()
  assert(await editor.evaluate(button => button === document.activeElement), '取消元数据编辑后应恢复焦点')
  await editor.press('Enter')
  await titleInput.fill(newTitle)
  let releaseSave
  const gate = new Promise(resolve => { releaseSave = resolve })
  await page.route('**/api/books/*/metadata', async route => {
    await gate
    await route.continue()
  }, {times:1})
  const pending = page.waitForRequest(r => r.method() === 'PATCH' && r.url().endsWith('/metadata'))
  await page.getByRole('button', {name:'保存元数据'}).click()
  await pending
  try {
    await leave()
  } finally {
    releaseSave()
  }
}

async function verifyFinishFromDashboard(page, base) {
  const books = await fixtureBooks(page, base)
  const book = books.find(item => item.title === 'Moon Atlas')
  assert((await page.request.put(base + '/api/books/' + book.id + '/progress?location=true',
    {data:{page:2, block:0}})).ok())
  await page.goto(base + '/#/')
  const ongoing = page.locator('[data-home-row="continue-reading"] .card-cover[aria-label*="Moon Atlas"]')
  await ongoing.press('Enter')
  await page.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
  await page.keyboard.press('Escape')
  await page.getByRole('link', {name:'返回主页', exact:true}).press('Enter')
  await ongoing.waitFor()
  await page.waitForFunction(() => document.activeElement?.closest('[data-home-row="continue-reading"]') !== null &&
    document.activeElement?.getAttribute('aria-label')?.includes('Moon Atlas'), null, {timeout:3000})
  await ongoing.click()
  await page.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
  const saved = page.waitForResponse(r => r.request().method() === 'PUT' &&
    r.url().includes('/progress') && r.request().postDataJSON().page === 10)
  await page.keyboard.press('End')
  await page.getByAltText('第 10 页', {exact:true}).evaluate(img => img.decode())
  assert((await saved).ok())
  await page.keyboard.press('Escape')
  await page.getByRole('link', {name:'返回主页', exact:true}).click({timeout:3000})
  await page.waitForURL(url => url.hash === '#/')
  const recent = page.locator('[data-home-row="recently-read"]').getByRole('link', {name:/Moon Atlas/})
  await recent.getByRole('img', {name:'已读', exact:true}).waitFor()
  assert.equal(await ongoing.count(), 0)
}

async function checkTextContrast(locator, surface) {
  const ratios = await locator.evaluateAll((nodes, selector) => {
    function luminance(rgb) {
      const [r,g,b] = rgb.match(/\d+/g).map(n => n/255).map(c => c<=.04045 ? c/12.92 : ((c+.055)/1.055)**2.4)
      return .2126*r+.7152*g+.0722*b
    }
    return nodes.map(el => {
      const bg = luminance(getComputedStyle(el.closest(selector)).backgroundColor)
      const fg = luminance(getComputedStyle(el).color)
      return (Math.max(bg,fg)+.05)/(Math.min(bg,fg)+.05)
    })
  }, surface)
  assert(ratios.length && ratios.every(n => n>=4.5), surface+' 对比度 '+ratios)
}

async function verifySessionFullscreen(page, base, book) {
  const read = page.getByRole('link', {name:'无痕阅读', exact:true})
  const always = page.getByRole('checkbox', {name:'始终全屏'})
  const waitFullscreen = active => page.waitForFunction(on => !!document.fullscreenElement === on, active)
  async function open() {
    await read.click()
    await page.getByAltText('第 1 页', {exact:true}).waitFor()
    await page.keyboard.press('s')
    await always.waitFor()
  }
  await page.goto(base+'/#/book/'+book.id+'?shelf=/library')
  await open()
  await always.check()
  await waitFullscreen(true)
  await page.goBack()
  await read.waitFor()
  assert(await page.evaluate(() => !!document.fullscreenElement), '返回详情时丢失全屏')
  await open()
  assert(await always.isChecked())
  await page.getByRole('button', {name:'关闭阅读设置'}).click()
  await page.getByRole('link', {name:'返回书架'}).click()
  await page.locator('.shelf-ready .card').first().waitFor()
  assert(await page.evaluate(() => !!document.fullscreenElement), '返回书架时丢失全屏')
  await page.getByRole('button', {name:'退出全屏'}).click()
  await waitFullscreen(false)
  await page.goBack()
  await page.getByAltText('第 1 页', {exact:true}).waitFor()
  await page.keyboard.press('f')
  await waitFullscreen(true)
  await page.keyboard.press('s')
  assert(!await always.isChecked())
  await always.check()
  await waitFullscreen(true)
  await page.evaluate(() => document.exitFullscreen())
  await waitFullscreen(false)
  await page.getByRole('checkbox', {name:'始终全屏', checked:false}).waitFor()
  await always.check()
  await waitFullscreen(true)
  await page.goBack()
  await read.waitFor()
  await page.evaluate(() => window.dispatchEvent(new Event('blur')))
  await waitFullscreen(false)
  await open()
  assert(!await always.isChecked())
  await always.check()
  await waitFullscreen(true)
  await page.reload()
  await page.getByAltText('第 1 页', {exact:true}).waitFor()
  await page.keyboard.press('s')
  assert(!await always.isChecked())
  assert(!await page.evaluate(() => !!document.fullscreenElement))
  await page.getByRole('button', {name:'关闭阅读设置'}).click()
  await page.keyboard.press('f')
  await waitFullscreen(true)
  await page.goBack()
  await read.waitFor()
  await waitFullscreen(false)
  const prefs = await (await page.request.get(base + '/api/me/reader-preferences')).json()
  assert(!('alwaysFullscreen' in prefs))
}

async function verifyReaderConnection(page, base, email, temp) {
  await page.setViewportSize({width:320, height:568})
  await page.goto(base + '/#/library')
  const menuButton = page.getByRole('button', {name:'切换侧边栏'})
  const menu = page.getByRole('navigation', {name:'主导航'})
  await menuButton.press('Enter')
  await menu.waitFor()
  assert(await menu.getByRole('link', {name:'主页', exact:true}).evaluate(link => link === document.activeElement))
  await page.keyboard.press('Escape')
  await menu.waitFor({state:'hidden'})
  assert(await menuButton.evaluate(button => button === document.activeElement))
  await menuButton.click()
  await page.route('**/api/me/api-keys', route => route.fulfill({status:503}), {times:1})
  await page.getByRole('button',{name:'账户菜单'}).click()
  await page.getByRole('link', {name:'API 密钥'}).click()
  await page.getByRole('heading', {name:'API 密钥'}).waitFor()
  const loadError = page.getByRole('alert').filter({hasText:'无法加载密钥'})
  const retryLoad = loadError.getByRole('button', {name:'重试'})
  await page.route('**/api/me/api-keys', route => route.fulfill({status:503}), {times:1})
  const failedRetry = page.waitForResponse(response =>
    response.url().endsWith('/api/me/api-keys') && response.status() === 503)
  await retryLoad.press('Enter')
  await failedRetry
  await page.waitForFunction(() => document.activeElement?.textContent === '重试' &&
    document.activeElement.getAttribute('aria-disabled') === 'false')
  await retryLoad.press('Enter')
  const recoveredName = page.getByLabel('密钥名称')
  await recoveredName.waitFor()
  assert(await recoveredName.evaluate(input => input === document.activeElement),
    '键盘重试成功后应聚焦密钥名称')
  await loadError.waitFor({state:'hidden'})
  await menu.waitFor({state:'hidden'})
  await menuButton.click()
  await page.goBack()
  await page.getByRole('heading', {name:'全部书库'}).waitFor()
  await menu.waitFor({state:'hidden', timeout:2000})
  await page.goForward()
  await page.getByRole('heading', {name:'API 密钥'}).waitFor()
  await page.getByRole('heading', {name:'连接阅读器'}).waitFor()
  const catalog = name => page.locator('.connection dt').filter({hasText:name}).locator('+ dd a')
  const atom = await catalog('OPDS 1.2').getAttribute('href')
  assert.equal(atom, base + '/opds/v1.2/catalog')
  const feed = await catalog('OPDS 2.0').getAttribute('href')
  assert.equal(feed, base + '/opds/v2/catalog')
  assert.equal(await page.locator('.connection dt').filter({hasText:'Mihon'}).locator('+ dd code').textContent(), base)
  const name = page.getByLabel('密钥名称')
  const deviceName = '读'.repeat(42) + 'AB'
  await name.fill(deviceName)
  await page.route('**/api/me/api-keys', route => route.fulfill({status:503, body:''}), {times:1})
  await name.press('Enter')
  await page.getByRole('alert').filter({hasText:'无法创建密钥，请稍后重试'}).waitFor({timeout:2500})
  assert.equal(await name.inputValue(), deviceName)
  await name.fill(deviceName + 'C')
  await page.getByRole('button', {name:'创建密钥'}).click()
  await page.getByRole('alert').filter({hasText:'128 字节'}).waitFor()
  assert.equal(await name.inputValue(), deviceName + 'C')
  assert(await page.getByText('暂无密钥', {exact:true}).isVisible())
  await name.fill(deviceName)
  await name.press('Enter')
  const field = page.getByLabel('新密钥（仅显示一次）')
  await field.waitFor()
  assert(await field.evaluate(input => document.activeElement === input &&
    input.selectionStart === 0 && input.selectionEnd === input.value.length), '创建后应能直接复制完整密钥')
  await name.fill('备用阅读器')
  assert(await page.getByRole('button', {name:'创建密钥'}).isDisabled(), '待保存的密钥不能被下一次创建覆盖')
  // A NAS accessed over plain HTTP may have no Clipboard API.
  await page.evaluate(() => Object.defineProperty(navigator, 'clipboard', {value:undefined, configurable:true}))
  await page.getByRole('button', {name:'复制密钥'}).click()
  const selected = await field.evaluate(input => input.value.slice(input.selectionStart, input.selectionEnd))
  assert(selected.length > 0 && selected === await field.inputValue())
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  const headers = {Authorization:'Basic ' + Buffer.from(email + ':' + selected).toString('base64')}
  const xml = await fetch(atom, {headers})
  assert.equal(xml.status, 200)
  assert.match(xml.headers.get('content-type'), /^application\/atom\+xml/)
  const json = await fetch(feed, {headers})
  assert.equal(json.status, 200)
  const library = (await json.json()).navigation.find(link => /^\/opds\/v2\/libraries\/[0-9A-HJKMNP-TV-Z]{8}$/.test(link.href))
  assert((await xml.text()).includes(library.href.replace('/v2/', '/v1.2/')))
  const publications = await (await fetch(new URL(library.href, feed), {headers})).json()
  const sample = publications.publications.find(book => book.metadata.title === 'Amber Coast')
  const acquisition = sample.links.find(link => link.rel === 'http://opds-spec.org/acquisition')
  const downloadURL = new URL(acquisition.href, feed)
  const download = await fetch(downloadURL, {headers})
  assert.equal(download.status, 200)
  assert(Buffer.from(await download.arrayBuffer()).equals(fs.readFileSync(path.join(temp, '.local/library/Amber Coast.cbz'))))
  const syncAuth = new URL('/koreader/users/auth', base)
  const deviceHeaders = {'X-Auth-User':selected}
  assert.deepEqual(await (await fetch(syncAuth, {headers:deviceHeaders})).json(), {authorized:'OK'})
  const archiveBytes = fs.readFileSync(path.join(temp, '.local/library/Amber Coast.cbz'))
  const digest = require('node:crypto').createHash('md5')
  for (let offset = 0; offset < archiveBytes.length; offset = offset === 0 ? 1024 : offset * 4) {
    digest.update(archiveBytes.subarray(offset, offset + 1024))
  }
  const document = digest.digest('hex')
  const sync = base + '/koreader/syncs/progress'
  const push = await fetch(sync, {
    method:'PUT', headers:{...deviceHeaders,'Content-Type':'application/json'},
    body:JSON.stringify({document, progress:'2', device:'Tablet', device_id:'test-tablet'})
  })
  assert.equal(push.status, 200)
  const webReader = await page.context().browser().newPage({storageState:await page.context().storageState()})
  try {
    await webReader.goto(base + '/#/')
    const resume = webReader.locator('[data-home-row="continue-reading"] .card-cover[aria-label*="Amber Coast"]')
    assert.match(await resume.locator('..').innerText(), /第 2 页/)
    await resume.click()
    await webReader.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
    const saved = webReader.waitForResponse(response => response.url().includes('/progress?location=true') &&
      response.request().method() === 'PUT' && response.request().postDataJSON().page === 1)
    await webReader.keyboard.press('Home')
    await webReader.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
    assert((await saved).ok())
    const pulled = await (await fetch(sync + '/' + document, {headers:deviceHeaders})).json()
    assert.equal(pulled.progress, '1')
    assert.equal(pulled.device, 'Hamango')
  } finally {
    await webReader.close()
  }
  await page.getByRole('button', {name:'已保存'}).click()
  await page.reload()
  await page.getByText(deviceName, {exact:true}).waitFor()
  assert.equal(await field.count(), 0)
  await name.fill('备用阅读器')
  await page.getByRole('button', {name:'创建密钥'}).click()
  await page.getByRole('button', {name:'已保存'}).click()
  const labels = page.locator('.key-list li > span')
  assert.deepEqual(await labels.allTextContents(), [deviceName, '备用阅读器'])
  await page.reload()
  await page.getByText('备用阅读器', {exact:true}).waitFor()
  assert.deepEqual(await labels.allTextContents(), [deviceName, '备用阅读器'])
  const target = page.getByRole('listitem').filter({hasText:deviceName})
  const revoke = target.getByRole('button', {name:'撤销', exact:true})
  await revoke.focus()
  await page.keyboard.press('Enter')
  const cancel = target.getByRole('button', {name:'取消'})
  assert(await cancel.evaluate(button => button === document.activeElement))
  await page.keyboard.press('Tab')
  assert(await target.getByRole('button', {name:'确认撤销'}).evaluate(button => button === document.activeElement),
    '撤销确认打开后，按 Tab 应从取消移到确认撤销')
  await page.keyboard.press('Shift+Tab')
  await page.keyboard.press('Enter')
  assert(await revoke.evaluate(button => button === document.activeElement))
  await revoke.click()
  const confirmRevoke = target.getByRole('button', {name:'确认撤销'})
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
    '手机上显示撤销确认时，页面应保持在视口内')
  await page.route('**/api/me/api-keys/*', route => route.fulfill({status:503}), {times:1})
  await confirmRevoke.click()
  await target.getByRole('alert').filter({hasText:'撤销失败，请重试'}).waitFor()
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
    '手机上显示撤销错误时，页面应保持在视口内')
  await cancel.click()
  assert.equal(await page.getByRole('alert').count(), 0)
  await revoke.click()
  await page.route('**/api/me/api-keys/*', route => route.fulfill({status:503}), {times:1})
  await confirmRevoke.click()
  await target.getByRole('alert').waitFor()
  assert(await confirmRevoke.evaluate(button => button === document.activeElement),
    '撤销失败后应能按回车重试')
  await page.keyboard.press('Enter')
  await target.waitFor({state:'detached'})
  const remaining = page.getByRole('listitem').filter({hasText:'备用阅读器'})
  assert(await remaining.getByRole('button').evaluate(button => button === document.activeElement))
  await remaining.getByRole('button').click()
  await remaining.getByRole('button', {name:'确认撤销'}).click()
  await page.getByText('暂无密钥', {exact:true}).waitFor()
  assert(await name.evaluate(input => input === document.activeElement))
  assert.equal((await fetch(feed, {headers})).status, 401)
  assert.equal((await fetch(downloadURL, {headers})).status, 401)
  assert.equal((await fetch(syncAuth, {headers:deviceHeaders})).status, 401)
  await page.setViewportSize({width:1280, height:720})
}

async function verifyScanWarning(page, base, temp) {
  const name = 'LongVolumeName'.repeat(8) + '.cbz'
  const file = path.join(temp, '.local/library', name)
  fs.writeFileSync(file, 'invalid fixture')
  await page.setViewportSize({width:320, height:568})
  await page.goto(base + '/#/tasks')
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await page.getByRole('button',{name:'确认扫描',exact:true}).click()
  const warning = page.locator('.task-row').filter({hasText:name}).first()
  await warning.getByText('部分文件失败', {exact:true}).waitFor()
  await warning.getByText(/2 目录/).waitFor({timeout:2000})
  await warning.getByText('未索引文件 1', {exact:true}).waitFor()
  await page.getByRole('status').filter({hasText:'部分文件失败'}).getByRole('button', {name:'关闭'}).click()
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await page.getByRole('button',{name:'确认扫描',exact:true}).click()
  const latest = page.locator('.task-row').first()
  await latest.getByText(/解析 0 归档/).waitFor()
  await latest.getByText('部分文件失败', {exact:true}).waitFor()
  assert((await latest.innerText()).includes(name))
  await warning.getByRole('button', {name:'重试'}).click()
  await page.locator('.task-row').first().getByText('重试解析 1', {exact:true}).waitFor()
  fs.copyFileSync(path.join(temp, '.local/library/Fern Valley.cbz'), file)
  await warning.getByRole('button', {name:'重试'}).click()
  await page.locator('.task-row').first().getByText('已完成', {exact:true}).waitFor()
  const books = await fixtureBooks(page, base)
  const repaired = books.find(book => book.source === name)
  assert.equal(repaired?.pages, 4)
  await page.goto(base + '/#/book/' + repaired.id + '/read')
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  await page.goto(base + '/#/tasks')
  fs.copyFileSync(path.join(temp, '.local/library/Amber Coast.cbz'), file)
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await page.getByRole('button',{name:'确认扫描',exact:true}).click()
  await page.locator('.task-row').first().getByText('文件变化 1', {exact:true}).waitFor()
  const updated = await fixtureBooks(page, base)
  const replacement = updated.find(book => book.source === name)
  assert.equal(replacement?.id, repaired.id)
  assert.equal(replacement.pages, 6)
  await page.goto(base + '/#/library')
  const cardTitle = page.locator('.volume-card strong').filter({hasText:replacement.title})
  await cardTitle.waitFor()
  const lines = await cardTitle.evaluate(el => {
    const range = document.createRange()
    range.selectNodeContents(el)
    const bounds = el.getBoundingClientRect()
    // Glyph bounds can overlap the next line by a pixel even when clamped.
    const visible = [...range.getClientRects()].filter(r => r.top + r.height/2 >= bounds.top && r.top + r.height/2 < bounds.bottom)
    return new Set(visible.map(rect => rect.top)).size
  })
  assert.equal(lines, 2, '手机书卡长标题占用 ' + lines + ' 行')
  await page.goto(base + '/#/')
  const search = page.getByLabel('搜索书库')
  await search.fill(replacement.title)
  await search.press('Enter')
  const resultTitle = page.locator('[data-results="/api/books"] strong').filter({hasText:replacement.title})
  const height = await resultTitle.evaluate(el => {
    const range = document.createRange()
    range.selectNodeContents(el)
    return el.getBoundingClientRect().height / range.getClientRects()[0].height
  })
  assert(height <= 2.5, '搜索书卡上的长书名超过两行：' + height)
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await resultTitle.click()
  await page.getByRole('heading', {name:replacement.title, exact:true}).waitFor()
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), '详情页超出手机屏宽')
  await page.goto(base + "/#/book/" + replacement.id)
  await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  await page.keyboard.press('Escape')
  const returnToBook = page.getByRole('navigation', {name:'阅读工具栏'}).getByRole('link', {name:'← ' + replacement.title, exact:true})
  const fits = await returnToBook.evaluate(link => {
    const bounds = link.getBoundingClientRect()
    return bounds.left >= 0 && bounds.right <= innerWidth && link.clientWidth > 0 && link.scrollWidth > link.clientWidth
  })
  assert(fits, '手机阅读工具栏应在屏内截断长书名并保留返回链接')
  const nextPage = page.getByRole('button', {name:'下一页', exact:true})
  const previousPage = page.getByRole('button', {name:'上一页', exact:true})
  const pageSlider = page.getByRole('slider', {name:'页码'})
  await nextPage.press('Enter')
  await page.getByAltText('第 2 页', {exact:true}).evaluate(image => image.decode())
  await previousPage.press('Enter')
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  assert(await pageSlider.evaluate(input => input === document.activeElement), '回到首页后焦点离开了翻页控件')
  const lastPageSaved = page.waitForResponse(response => response.request().method() === 'PUT' &&
    response.url().includes('/progress') && response.request().postDataJSON()?.page === 6)
  await page.getByRole('slider', {name:'页码'}).press('End')
  await page.getByAltText('第 6 页', {exact:true}).evaluate(image => image.decode())
  assert((await lastPageSaved).ok())
  await page.locator('.reader-bottom output').filter({hasText:'6 / 6'}).waitFor()
  await previousPage.press('Enter')
  await page.getByAltText('第 5 页', {exact:true}).evaluate(image => image.decode())
  await nextPage.press('Enter')
  await page.getByAltText('第 6 页', {exact:true}).evaluate(image => image.decode())
  assert(await pageSlider.evaluate(input => input === document.activeElement), '到达末页后焦点离开了翻页控件')
  await pageSlider.press('m')
  const showControls = page.getByRole('button', {name:'显示工具栏'})
  await showControls.waitFor({timeout:2000})
  await showControls.press('m')
  await returnToBook.click()
  await page.getByRole('heading', {name:replacement.title, exact:true}).waitFor()
  fs.copyFileSync(path.join(temp, '.local/library/Fern Valley.cbz'), file)
  await page.goto(base + '/#/tasks')
  const nextJob = page.waitForResponse(response => response.request().method() === 'POST' &&
    response.url().endsWith('/api/library/scan?kind=full'))
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await page.getByRole('button',{name:'确认扫描',exact:true}).click()
  const job = await (await nextJob).json()
  const finished = page.locator('.task-row').filter({has:page.getByText('#' + job.id, {exact:true})})
  await finished.getByText('已完成', {exact:true}).waitFor()
  await page.goto(base + '/#/history')
  const historyEntry = page.locator('.history-grid .card').filter({hasText:replacement.title})
  await historyEntry.getByRole('img', {name:'已读'}).waitFor()
  await historyEntry.getByText('4/4 页', {exact:true}).waitFor()
  const historyTitle = historyEntry.locator('strong')
  const titleBounds = await historyTitle.boundingBox()
  const coverBounds = await historyEntry.locator('img').boundingBox()
  assert(titleBounds.height < coverBounds.height, '历史中的长标题高于封面')
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), '阅读历史超出手机宽度')
  const nextBook = books.find(book => book.source === 'Amber Coast.cbz')
  assert((await page.request.delete(base + '/api/books/' + nextBook.id + '/progress')).ok())
  const listResponse = await page.request.post(base + '/api/readlists', {
    data:{name:'修订后续读', books:[replacement.id, nextBook.id]}
  })
  assert(listResponse.ok())
  const list = await listResponse.json()
  await page.goto(base + '/#/readlists/' + list.id)
  const startReading = page.getByRole('link', {name:'开始阅读', exact:true})
  await startReading.click()
  assert(page.url().includes('/book/' + nextBook.id + '/read'))
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  await page.goto(base + '/#/book/' + replacement.id)
  await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
  await page.getByAltText('第 4 页', {exact:true}).evaluate(image => image.decode())
  await page.keyboard.press('Escape')
  assert.equal(await page.locator('.reader-bottom output').innerText(), '4 / 4')

}

async function verifyOPDSCollectionPages(admin, reader, base, temp, primary, primaryKey, secondLibrary) {
  const libraryRoot = path.join(temp, '.local/library')
  const before = await fixtureBooks(admin, base)
  const visible = []
  for (let i = 0; i < 26; i++) {
    const series = '星 & 海 #' + String(i).padStart(2, '0')
    const directory = path.join(libraryRoot, series)
    fs.mkdirSync(directory)
    const titles = i === 1 ? ['番外', '第10卷', '第2卷'] : ['卷一']
    for (const title of titles) {
      fs.copyFileSync(path.join(libraryRoot, primary.source), path.join(directory, title + '.cbz'))
    }
    visible.unshift({libraryId:primary.libraryId, series})
  }
  await admin.goto(base + '/#/library')
  let starts = 0
  const countStarts = request => {
    if (request.method() === 'POST' && request.url() === base + '/api/library/scan?kind=full') starts++
  }
  admin.on('request', countStarts)
  await admin.route('**/api/tasks/status?jobId=*', route => route.fulfill({status:503}), {times:1})
  await admin.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await admin.getByRole('button',{name:'确认扫描',exact:true}).click()
  await admin.getByRole('status').filter({hasText:'扫描完成，书库中有 ' + (before.length + visible.length + 2) + ' 本书'}).waitFor({timeout:6000})
  admin.off('request', countStarts)
  assert.equal(starts, 1)
  const members = visible.slice()
  members.splice(23, 0, {libraryId:secondLibrary.id, series:primary.series})
  const created = await admin.request.post(base + '/api/collections', {data:{name:'设备分页', series:members}})
  assert.equal(created.status(), 200)
  const collection = await created.json()
  const load = async href => {
    const response = await reader.request.get(new URL(href, base).href)
    assert.equal(response.status(), 200)
    assert.equal(response.headers()['content-type'], 'application/opds+json')
    return response.json()
  }
  for (const path of ['/opds/v2/libraries/' + primaryKey, '/opds/v2/search/groups', '/opds/v2/collections/' + collection.id]) {
    for (const invalidPage of ['', '0', '100000001']) {
      assert.equal((await reader.request.get(base + path + '?page=' + invalidPage)).status(), 400)
    }
  }
  const first = await load('/opds/v2/collections/' + collection.id)
  const next = first.links.find(link => link.rel === 'next')
  assert(next)
  const second = await load(next.href)
  assert.deepEqual([first.metadata.currentPage, second.metadata.currentPage], [1, 2])
  assert.deepEqual([first.metadata.numberOfItems, second.metadata.numberOfItems], [26, 26])
  assert.deepEqual([first.navigation.length, second.navigation.length], [24, 2])
  assert.deepEqual([...first.navigation, ...second.navigation].map(link => link.title), visible.map(member => member.series))
  assert(!second.links.some(link => link.rel === 'next'))
  const back = await load(second.links.find(link => link.rel === 'previous').href)
  assert.deepEqual(back.navigation, first.navigation)
  const volumes = await load(second.navigation[0].href)
  const ordered = ['第2卷', '第10卷', '番外']
  assert.deepEqual(volumes.publications.map(book => book.metadata.title), ordered, JSON.stringify({link:second.navigation[0], metadata:volumes.metadata}))
  const seriesPath = '/library/' + primaryKey + '/series/' + encodeURIComponent(second.navigation[0].title)
  await reader.goto(base + '/#' + seriesPath)
  const cards = reader.locator('.volume-card .card')
  await cards.nth(2).waitFor()
  assert.deepEqual(await cards.locator('strong').allTextContents(), ordered)
  await cards.first().click()
  for (const title of ordered.slice(1)) {
    await reader.getByRole('link', {name:/下一卷/}).click()
    await reader.getByRole('heading', {name:title, exact:true}).waitFor()
  }
  await admin.goto(base + '/#/collections?tab=folders')
  await admin.getByRole('button', {name:'创建合集'}).click()
  await admin.getByLabel('合集名称').fill('键盘选系列')
  await admin.getByLabel('搜索系列').fill('星 & 海')
  await admin.getByText('第 1 / 2 页', {exact:true}).waitFor()
  const nextPage = admin.getByRole('button', {name:'下一页', exact:true})
  await nextPage.focus()
  await admin.keyboard.press('Enter')
  await admin.getByText('第 2 / 2 页', {exact:true}).waitFor()
  const choice = admin.getByRole('checkbox').first()
  assert(await choice.evaluate(input => input === document.activeElement), '翻页后应能直接用空格选择首个系列')
  const chosen = await choice.evaluate(input => input.labels[0].textContent.trim())
  await admin.keyboard.press('Space')
  await admin.getByRole('button', {name:'保存合集'}).click()
  await admin.getByRole('link', {name:chosen, exact:true}).waitFor()

}

async function verifyAddedLibrary(page, reader, base, temp, restart) {
  const primary = (await fixtureBooks(page, base))
    .find(book => book.title === '分页样书01')
  assert(primary)
  const filename = path.basename(primary.source)
  const progress = base + '/api/books/' + primary.id + '/progress?location=true'
  assert((await page.request.put(progress, {data:{page:2,block:0}})).ok())
  const directory = path.join(temp, 'second-library')
  fs.mkdirSync(directory)
  const seriesFolder = path.join(directory, primary.series)
  fs.mkdirSync(seriesFolder)
  fs.copyFileSync(path.join(temp, '.local/library', primary.source), path.join(seriesFolder, filename))
  // A valid ZIP can contain a page whose bytes no image decoder can read.
  execFileSync('python3', ['-c', `
from pathlib import Path
from zipfile import ZipFile
import sys
volume = Path(sys.argv[1])
updated = volume.with_suffix(".tmp")
with ZipFile(volume) as source, ZipFile(updated, "w") as target:
    assert "3.png" in source.namelist()
    for entry in source.infolist():
        target.writestr(entry, b"invalid PNG" if entry.filename == "3.png" else source.read(entry))
updated.replace(volume)
`, path.join(seriesFolder, filename)])
  const metadataDir = path.join(directory, '__MACOSX')
  fs.mkdirSync(metadataDir)
  fs.copyFileSync(path.join(seriesFolder, filename), path.join(metadataDir, filename))
  fs.writeFileSync(path.join(directory, '._' + filename), 'macOS sidecar fixture')
  const keyword = encodeURIComponent(primary.title)
  const catalogViews = [
    ['/#/library?q=' + keyword, '.volume-card .card'],
    ['/#/search?q=' + keyword, '[data-results="/api/books"] .card']
  ]
  async function checkCachedViews(expected) {
    for (const [route, selector] of catalogViews) {
      await page.goto(base + route)
      await page.locator('.shelf-ready').waitFor({state:'attached'})
      const books = page.locator(selector).filter({hasText:primary.title})
      assert.equal(await books.count(), expected, route)
      const links = await books.evaluateAll(cards => cards.map(card =>
        (card.matches('a') ? card : card.querySelector('a')).hash))
      assert.equal(new Set(links).size, expected)
      if (expected === 2) {
        assert.equal(await books.filter({hasText:'第二书库'}).count(), 1, '同名卷须显示所属书库')
      }
    }
  }
  await checkCachedViews(1)
  await page.goto(base + '/#/manage/libraries')
  await page.locator('main').getByRole('button', {name:'添加书库'}).click()
  await page.getByLabel('书库名称', {exact:true}).fill('第二书库')
  await page.getByLabel('服务器上的绝对目录').fill(directory)
  await page.route('**/api/libraries', route => route.fulfill({status:503, body:''}), {times:1})
  await page.getByRole('button', {name:'添加并扫描'}).click()
  await page.getByRole('alert').filter({hasText:'无法添加书库'}).waitFor({timeout:2000})
  assert.equal(await page.getByLabel('书库名称', {exact:true}).inputValue(), '第二书库')
  assert.equal(await page.getByLabel('服务器上的绝对目录').inputValue(), directory)
  const {source:secondLibrary} = await addLibraryFromForm(page, base)
  await page.getByRole('heading', {name:'第二书库', exact:true}).waitFor()
  await page.getByRole('link', {name:'按卷册浏览'}).click()
  const card = page.locator('.volume-card .card')
  await card.first().waitFor()
  const count = await card.count()
  if (count !== 1) {
    const view = await page.locator('main').innerText()
    const libraryID = new URL(page.url()).hash.match(/^#\/library\/([0-9A-HJKMNP-TV-Z]{8})/)?.[1]
    const query = new URLSearchParams({page: '1'})
    if (libraryID) query.set('library', libraryID)
    const shelf = await page.request.get(`${base}/api/books?${query}`)
    assert.equal(count, 1, `新增书库书卡数量异常：${JSON.stringify({
      route: new URL(page.url()).hash,
      view,
      shelfStatus: shelf.status(),
      shelf: (await shelf.text()).slice(0, 1600),
    })}`)
  }
  const newShelf = page.url()
  await checkCachedViews(2)
  await page.goto(newShelf)
  const report = await scanFromShelf(page)
  assert.equal(report.report.opened, 0)
  await card.click()
  await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  await page.goto(base + '/#/book/' + primary.id + '/read')
  await page.getByAltText('第 2 页', {exact:true}).evaluate(image => image.decode())
  await page.goto(base + '/#/collections?tab=folders')
  await page.getByRole('button', {name:'创建合集'}).click()
  await page.getByLabel('合集名称').fill('跨库验收')
  await page.getByLabel('搜索系列').fill(primary.series)
  const choices = page.getByRole('checkbox', {name:new RegExp(primary.series)})
  await choices.nth(1).waitFor()
  assert.equal(await choices.count(), 2)
  await choices.first().check()
  await choices.last().check()
  await page.getByRole('button', {name:'保存合集'}).click()
  await page.getByRole('heading', {name:'跨库验收'}).waitFor()
  const collectionPath = new URL(page.url()).hash
  const links = page.locator('main .directory').getByRole('link', {name:new RegExp(primary.series)})
  assert.equal(new Set(await links.evaluateAll(nodes => nodes.map(a => a.hash))).size, 2)
  await page.getByRole('button', {name:'编辑合集'}).click()
  await page.getByLabel('合集名称').fill('跨库新版')
  let release, markStored
  const hold = new Promise(resolve => { release = resolve })
  const stored = new Promise(resolve => { markStored = resolve })
  await page.route('**/api/collections', async route => {
    const response = await route.fetch()
    markStored(response.status())
    await hold
    await route.fulfill({response})
  }, {times:1})
  await page.getByRole('button', {name:'保存合集'}).click()
  assert.equal(await stored, 200)
  const saved = page.waitForResponse(r => r.request().method()==='POST' && r.url().endsWith('/api/collections'))
  try {
    await page.evaluate(() => { location.hash = '/library' })
    await page.locator('.volume-card').first().waitFor()
  } finally { release() }
  await saved
  await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
  assert.equal(new URL(page.url()).hash, '#/library', '已离开合集，延迟返回的保存结果不应跳转')
  await page.goto(base + '/' + collectionPath)
  await page.getByRole('heading', {name:'跨库新版'}).waitFor()
  await reader.goto(base + '/' + collectionPath)
  const readerLinks = reader.locator('main .directory').getByRole('link', {name:new RegExp(primary.series)})
  await readerLinks.first().waitFor()
  assert.equal(await readerLinks.count(), 1)
  const {user} = await (await reader.request.get(base + '/api/session')).json()
  const primaryKey = primary.libraryId
  await verifyOPDSCollectionPages(page, reader, base, temp, primary, primaryKey, secondLibrary)
  const grant = await page.request.patch(base + '/api/readers/' + user.id + '/libraries', {data:{[secondLibrary.id]:true}})
  assert(grant.ok())
  await reader.goto(base + '/' + collectionPath)
  await readerLinks.nth(1).waitFor()
  const countBefore = (await fixtureBooks(page, base)).length
  const secondBooks = await fixtureBooks(reader, base)
  const offlineBook = secondBooks.find(book => book.libraryId === secondLibrary.id)
  const orderedBooks = [offlineBook.id, primary.id]
  const listResponse = await page.request.post(base + '/api/readlists', {data:{public:true,name:'跨库续读', books:orderedBooks}})
  assert(listResponse.ok())
  const listURL = base + '/#/readlists/' + (await listResponse.json()).id
  async function checkListOrder() {
    await page.goto(listURL)
    const links = page.locator('ol.lists a')
    await links.nth(1).waitFor()
    assert.deepEqual(await links.evaluateAll(items => items.map(link => link.hash.split('/')[2])), orderedBooks)
  }
  const savedPosition = base + '/api/books/' + offlineBook.id + '/progress?location=true'
  assert((await reader.request.put(savedPosition, {data:{page:2,block:0}})).ok())
  const offlineDirectory = path.join(temp, 'offline-library')
  fs.renameSync(directory, offlineDirectory)
  try {
    await page.goto(base + '/#/tasks')
    await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
    await page.getByRole('button',{name:'确认扫描',exact:true}).click()
    const warning = page.locator('.task-row').filter({hasText:'第二书库：扫描失败，保留 1 卷已有书目'})
    await warning.getByText('部分文件失败', {exact:true}).waitFor()
    await restart()
    assert((await fixtureBooks(reader, base)).some(book => book.id === offlineBook.id), '离线重启应保留读者可见的原卷')
    await checkListOrder()
    await page.goto(base + '/#/tasks')
    await reader.goto(base + '/#/book/' + offlineBook.id + '/read')
    await reader.getByRole('alert').filter({hasText:'无法读取第 2 页'}).waitFor()
    assert.equal((await (await reader.request.get(savedPosition)).json()).page, 2)
  } finally {
    fs.renameSync(offlineDirectory, directory)
  }
  const retry = page.locator('.task-row').filter({hasText:'第二书库：扫描失败'}).first().getByRole('button', {name:'重试'})
  await retry.click()
  await page.getByRole('status').filter({hasText:'扫描完成，书库中有 ' + countBefore + ' 本书'}).waitFor()
  await checkListOrder()
  await reader.getByRole('button', {name:'重新加载本页'}).click()
  await reader.getByAltText('第 2 页', {exact:true}).evaluate(image => image.decode())
  await reader.keyboard.press('ArrowRight')
  await reader.getByRole('alert').filter({hasText:'无法读取第 3 页'}).waitFor()
  assert.equal((await (await reader.request.get(savedPosition)).json()).page, 2)
  const savedFourth = reader.waitForResponse(r => r.url() === savedPosition &&
    r.request().method() === 'PUT' && r.request().postDataJSON().page === 4)
  await reader.keyboard.press('ArrowRight')
  await reader.getByAltText('第 4 页', {exact:true}).evaluate(image => image.decode())
  assert((await savedFourth).ok())
  await reader.goto(base + '/' + collectionPath)
  fs.renameSync(directory, offlineDirectory)
  fs.mkdirSync(directory)
  await page.goto(base + '/#/library')
  await scanAll(page)
  await page.getByRole('status').filter({hasText:'扫描完成，书库中有 ' + (countBefore - 1) + ' 本书'}).waitFor()
  await reader.reload()
  await readerLinks.first().waitFor()
  assert.equal(await readerLinks.count(), 1)
  assert((await readerLinks.first().getAttribute('href')).includes('/library/' + primaryKey + '/series/'))
  await page.goto(base + '/' + collectionPath)
  await page.getByRole('button', {name:'编辑合集'}).click()
  await page.getByRole('button',{name:'已选 2'}).click()
  const offlineChoice = page.getByRole('checkbox',{name:/第二书库/})
  assert(await offlineChoice.isChecked())
  await offlineChoice.click()
  await offlineChoice.waitFor({state:'detached'})
  await page.getByRole('button',{name:'已选 1'}).waitFor()
  await page.getByRole('button', {name:'保存合集'}).click()
  await page.getByRole('button', {name:'保存合集'}).waitFor({state:'hidden'})
  await links.nth(1).waitFor({state:'detached'})
  await links.first().waitFor()
  await page.getByRole('heading', {name:'跨库新版'}).waitFor()
  assert.equal(await links.count(), 1)
  await links.first().click()
  await page.getByRole('heading', {name:primary.series, exact:true}).waitFor()

  fs.rmdirSync(directory)
  fs.renameSync(offlineDirectory, directory)
  await page.goto(base + '/#/library')
  await scanAll(page)
  await page.getByRole('status').filter({hasText:'扫描完成，书库中有 ' + countBefore + ' 本书'}).waitFor()
  await checkListOrder()
  await reader.goto(listURL)
  await reader.locator('ol.lists a').first().click()
  await reader.getByAltText('第 4 页', {exact:true}).evaluate(image => image.decode())

}

async function verifyCollectionPager(page, base) {
  const path = '**/api/work-series?*'
  const next = page.getByRole('navigation', {name:'合集分页'}).getByRole('link', {name:'下一页'})
  const requests = []
  await page.route(path, route => {
    const params = new URL(route.request().url()).searchParams
    const size = Number(params.get('pageSize') || 24)
    const start = (Number(params.get('page')) - 1) * size
    requests.push([start,size])
    return route.fulfill({json:{total:2336, items:Array.from({length:Math.min(size,2336-start)}, (_,i) =>
      ({id:'a'+(start+i), name:'样本合集 '+(start+i)+' 长标题'.repeat(9), count:3}))}})
  })
  try {
    await page.setViewportSize({width:2560,height:1324})
    await page.goto(base+'/#/collections')
    const cards = page.locator('.shelf-ready .grid .card')
    await cards.first().waitFor()
    const capacity = await cards.evaluateAll(nodes => {
      const grid = nodes[0].closest('.grid')
      const columns = getComputedStyle(grid).gridTemplateColumns.split(' ').length
      const stride = nodes[columns].offsetTop - nodes[0].offsetTop
      return columns * (1 + Math.floor((innerHeight - nodes[0].getBoundingClientRect().bottom)/stride))
    })
    assert(capacity > 25)
    assert.deepEqual(requests, [[0,capacity]], '宽屏首次请求应一次取满完整行')
    await next.click()
    await cards.first().filter({hasText:'样本合集 '+capacity+' '}).waitFor()
    await page.setViewportSize({width:390,height:810})
    await page.waitForFunction(() => document.querySelectorAll('.shelf-ready .grid .card').length === 25)
    assert.equal(await cards.filter({hasText:'样本合集 '+capacity+' '}).count(),1)
    assert.deepEqual(requests, [[0,capacity],[capacity,capacity],[Math.floor(capacity/25)*25,25]])
    // The old first item (#26) is on page 1 after expanding to 4K.
    await page.setViewportSize({width:3840,height:2160})
    await cards.first().filter({hasText:'样本合集 0 '}).waitFor()
    const wide = await cards.count()
    assert(wide > 100)
    assert.equal(requests.length,4)
    assert.deepEqual(requests.at(-1), [0,wide])
    assert.equal(new URL(page.url()).hash,'#/collections')
    assert(await cards.last().evaluate(el => el.getBoundingClientRect().bottom <= innerHeight))
  } finally {
    await page.unroute(path)
    await page.goto('about:blank')
  }
  for (const width of [1487, 390, 320]) {
    let release
    const pending = new Promise(resolve => { release = resolve })
    const serve = async route => {
      const number = new URL(route.request().url()).searchParams.get('page')
      if (number === '10') await pending
      const items = Array.from({length:25}, (_, i) =>
        ({id:'a'+number+'-'+i, name:'样本合集 '+number+(i?'-'+i:''), count:3}))
      await route.fulfill({json:{total:2308, items}})
    }
    await page.route(path, serve)
    try {
      await page.setViewportSize({width, height:810})
      await page.goto(base+'/#/collections?page=9')
      await page.getByText('样本合集 9', {exact:true}).waitFor()
      // Crossing the desktop breakpoint animates the width of the sidebar.
      await page.locator('.sidebar').evaluate(async el => {
        await Promise.allSettled(el.getAnimations().map(animation => animation.finished))
      })
      const original = await next.elementHandle()
      const box = await original.boundingBox()
      await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight))
      assert(await page.evaluate(() => scrollY > 0))
      assert.deepEqual(await original.boundingBox(), box, width+'px 吸顶后下一页按钮移动')
      await Promise.all([page.waitForRequest('**/api/work-series?page=10&pageSize=25'), next.click()])
      await page.getByRole('status', {name:'正在加载合集'}).waitFor({state:'attached'})
      assert.deepEqual(await original.boundingBox(), box, width+'px 翻页等待时下一页按钮被移除或位移')
      assert.equal(await page.getByText('2308 个合集', {exact:true}).count(), 1)
      assert.equal(await page.locator('main .card').count(), 0, '不能用新页地址打开旧页书卡')
      if (width === 390) await next.click()
      release()
      const target = width === 390 ? 11 : 10
      await page.getByText('样本合集 '+target, {exact:true}).waitFor()
      assert.equal(await page.evaluate(() => scrollY), 0)
      assert.deepEqual(await original.boundingBox(), box, width+'px 新页加载后下一页按钮移动')
      assert(await original.evaluate(link => link === document.activeElement))
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    } finally {
      release()
      await page.unroute(path, serve)
    }
  }
}

async function verifyStickyPager(page, base) {
  const library = await primaryLibraryID(page, base)
  for (const [path, width, label] of [['', 1487, '系列'], ['/volumes', 390, '书架'], ['/volumes', 320, '书架']]) {
    await page.setViewportSize({width, height:600})
    await page.goto(base + '/#/library/' + library + path + '?state=unread')
    const top = page.getByRole('navigation', {name:label+'分页', exact:true})
    await top.waitFor()
    assert.equal(await page.locator('.catalog-pagination').count(), 1, '书架只应保留标题旁的分页')
    const next = top.getByRole('link', {name:'下一页'})
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight))
    assert(await next.evaluate(link => {
      const r = link.getBoundingClientRect()
      const header = document.querySelector('.topbar').getBoundingClientRect()
      return scrollY > 100 && r.top >= header.bottom && r.top < header.bottom + 65 &&
        link.contains(document.elementFromPoint(r.x+r.width/2, r.y+r.height/2))
    }), width+'px 滚动后应能在搜索栏下直接点击下一页')
    assert(await top.evaluate(nav => {
      const title = document.querySelector('main h1').getBoundingClientRect()
      const box = nav.getBoundingClientRect()
      return title.top < box.bottom && box.top < title.bottom && document.documentElement.scrollWidth <= innerWidth
    }), width+'px 页码应在标题旁且不溢出')
    if (width <= 700) {
      assert(await page.locator('.shelf-tools .actions').evaluate(el => el.getBoundingClientRect().bottom <= 0),
        width+'px 滚到底部时排序和筛选应随内容滚走')
    }
    const trigger = top.getByRole('button', {name:/跳转到指定页/})
    const input = top.getByRole('spinbutton')
    await trigger.click()
    await input.fill('2')
    await input.press('Escape')
    assert(await trigger.evaluate(el => el === document.activeElement))
    assert(!page.url().includes('page='))
    if (width === 1487) {
      const filter = page.getByRole('button', {name:'筛选 · 1', exact:true})
      await filter.click()
      const search = page.getByRole('searchbox', {name:'搜索标签'})
      await search.waitFor()
      assert(await search.evaluate(el => {
        const r = el.getBoundingClientRect()
        return document.elementFromPoint(r.x+r.width/2, r.y+r.height/2) === el
      }), '点击吸顶的筛选按钮后，筛选面板应在视口中')
      await filter.click()
      await search.waitFor({state:'hidden'})
      await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight))
    }
    await next.click()
    await top.getByTitle('第 2 / 2 页').waitFor()
    await page.waitForFunction(() => scrollY === 0)
    await trigger.click()
    await input.fill('3')
    await input.press('Enter')
    assert(await input.evaluate(el => !el.validity.valid))
    await input.fill('1')
    if (width === 390) await top.getByRole('button', {name:'跳转', exact:true}).click()
    else await input.press('Enter')
    await top.getByTitle('第 1 / 2 页').waitFor()
    assert(await trigger.evaluate(el => el === document.activeElement))
    assert(page.url().endsWith('?state=unread'))
  }
}

async function verifyPagedShelfReturn(page, base, temp) {
  const folder = path.join(temp, '.local/library/分页验收')
  fs.mkdirSync(folder)
  for (let i = 1; i <= 80; i++) {
    fs.copyFileSync(path.join(temp, '.local/library/Fern Valley.cbz'),
      path.join(folder, '分页样书' + String(i).padStart(2, '0') + '.cbz'))
  }
  const previousBooks = await fixtureBooks(page, base)
  await page.goto(base + '/#/library')
  await scanAll(page)
  await page.getByRole('status').filter({hasText:'扫描完成，书库中有 ' + (previousBooks.length + 80) + ' 本书'}).waitFor()
  await page.setViewportSize({width:375, height:640})
  const books = await fixtureBooks(page, base)
  const sample = books.find(book => book.title === '分页样书01')
  const orderedVolumes = books.filter(book => book.series === sample.series && book.libraryId === sample.libraryId)
    .sort((a, b) => a.title.localeCompare(b.title))
  assert.equal(orderedVolumes.length, 80)
  const key = sample.libraryId
  let feedURL = '/opds/v2/libraries/' + key + '/series/' + encodeURIComponent(sample.series)
  for (let offset = 0; offset < orderedVolumes.length; offset += 24) {
    const response = await page.request.get(new URL(feedURL, base).href)
    assert(response.ok())
    const feed = await response.json()
    const expected = orderedVolumes.slice(offset, offset + 24)
    assert.deepEqual(feed.publications.map(volume => volume.metadata.title), expected.map(book => book.title))
    assert.equal(feed.metadata.numberOfItems, 80)
    for (const [index, volume] of feed.publications.entries()) {
      const download = volume.links.find(link => link.rel === 'http://opds-spec.org/acquisition')
      assert.equal(download.href, '/api/books/' + expected[index].id + '/file')
    }
    if (offset === 24) {
      const link = feed.publications[0].links.find(link => link.rel === 'http://opds-spec.org/acquisition')
      const downloaded = await page.request.get(new URL(link.href, base).href)
      assert(downloaded.ok())
      assert.deepEqual(await downloaded.body(), fs.readFileSync(path.join(folder, expected[0].title + '.cbz')))
    }
    feedURL = feed.links.find(link => link.rel === 'next')?.href
    assert.equal(Boolean(feedURL), offset + 24 < orderedVolumes.length)
  }
  const requestedCovers = new Set()
  const recordCover = route => {
    requestedCovers.add(route.request().url())
    return route.continue()
  }
  await page.route('**/cover?*', recordCover)
  try {
    await page.goto(base + '/#/library/' + key + '/volumes?q=分页样书')
    const images = page.locator('.volume-card img')
    await page.locator('.volume-card:first-child img[src]').evaluate(image => image.decode())
    await page.waitForLoadState('networkidle')
    assert.equal(await images.count(), 25)
    console.log('手机书架首屏封面请求数：' + requestedCovers.size)
    assert(requestedCovers.size > 0 && requestedCovers.size <= 8)
    await images.last().scrollIntoViewIfNeeded()
    await page.waitForFunction(() => {
      const image = document.querySelector('.volume-card:last-child img')
      return image?.complete && image.naturalWidth > 0
    })
  } finally {
    await page.unroute('**/cover?*', recordCover)
  }
  await page.goto(base + '/#/library/' + key + '/volumes?q=分页样书&sort=title-desc&page=99')
  await page.locator('.catalog-pagination').getByTitle('第 4 / 4 页', {exact:true}).waitFor()
  const lastPageTitles = page.locator('.volume-card strong')
  await lastPageTitles.first().waitFor()
  assert.deepEqual(await lastPageTitles.allTextContents(),
    Array.from({length:5}, (_, i) => '分页样书0' + (5-i)))
  assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('page'), '4')
  await page.getByRole('button', {name:/跳转到指定页/}).click()
  const jumpPage = page.getByRole('spinbutton', {name:'跳转页码', exact:true})
  await jumpPage.fill('2')
  await jumpPage.press('Enter')
  await page.locator('.catalog-pagination').getByTitle('第 2 / 4 页', {exact:true}).waitFor()
  const jumped = new URLSearchParams(new URL(page.url()).hash.split('?')[1])
  assert.equal(jumped.get('page'), '2')
  assert.equal(jumped.get('q'), '分页样书')
  assert.equal(jumped.get('sort'), 'title-desc')
  await page.goBack()
  await page.locator('.catalog-pagination').getByTitle('第 4 / 4 页', {exact:true}).waitFor()
  await page.goto(base + '/#/library/' + key + '?q=分页验收&page=99')
  await page.locator('.shelf-ready .card').getByText('80 卷', {exact:true}).waitFor()
  assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('page'), '1')
  const tags = Array.from({length:32}, (_, i) => '分页标签' + String(i + 1).padStart(2, '0'))
  assert((await page.request.patch(base + '/api/books/' + sample.id + '/tags', {data:{add:tags}})).ok())
  await page.goto(base + '/#/library?q=分页样书&filters=open&state=unread&sort=title-desc&excludeTag=已整理')
  await page.getByRole('button', {name:'更多标签'}).click()
  const expandedTag = page.getByLabel('分页标签32', {exact:true})
  await expandedTag.waitFor()
  for (let number = 2; number <= 4; number++) {
    await page.locator('.catalog-pagination').getByRole('link', {name:'下一页', exact:true}).click()
    await page.locator('.catalog-pagination').getByTitle('第 ' + number + ' / 4 页', {exact:true}).waitFor()
  }
  assert(!await expandedTag.isVisible(),'翻页应收起筛选')
  const last = page.locator('.card').filter({hasText:'分页样书01'})
  await last.scrollIntoViewIfNeeded()
  // Measure the grid cell. Hover translates the link by two pixels.
  const lastCell = page.locator('.volume-card').filter({has:last})
  const position = await lastCell.boundingBox()
  const scroll = await page.evaluate(() => window.scrollY)
  assert(scroll > 0,'折叠筛选后仍需要滚动到页尾')
  await last.focus()
  await last.press('Enter')
  await page.getByRole('heading', {name:'分页样书01', exact:true}).waitFor()
  const detailURL = page.url()
  const pageRequests = []
  const observe = response => {
    if (new URL(response.url()).pathname === '/api/books') pageRequests.push(response.status())
  }
  page.on('response', observe)
  await page.goBack()
  await page.locator('.shelf-ready').waitFor({state:'attached'})
  assert(!await expandedTag.isVisible(), '分页离开筛选后返回书架不应重新展开')
  assert(await page.getByRole('button',{name:'移除阅读状态 未读'}).isVisible())
  await page.waitForFunction(y => Math.abs(window.scrollY - y) <= 1, scroll, {timeout:3000})
  assert(Math.abs((await lastCell.boundingBox()).y - position.y) <= 1)
  assert(await last.evaluate(link => link === document.activeElement), '返回后应从刚打开的书卡继续键盘浏览')
  assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('state'),'unread')
  assert.equal(await page.getByLabel('排序', {exact:true}).getAttribute('value'), 'title-desc')
  page.off('response', observe)
  assert.deepEqual(pageRequests, [304])
  await page.goForward()
  await page.getByRole('heading', {name:'分页样书01', exact:true}).waitFor()
  assert.equal(page.url(), detailURL)
  // Progress is edited from the shelf. Keep the filtered result in history
  // while changing this book from another tab, including a failed first save.
  const editor = await page.context().browser().newPage({storageState:await page.context().storageState()})
  try {
    await editor.goto(base + '/#/library?q=分页样书01')
    const selected = editor.getByLabel('选择 分页样书01', {exact:true})
    await selected.check()
    await editor.route('**/api/books/' + sample.id + '/progress', route => route.fulfill({status:503}), {times:1})
    const mark = editor.getByRole('button', {name:'标记已读', exact:true})
    await mark.click()
    await editor.getByRole('status').filter({hasText:'剩余 1 卷可重试'}).waitFor()
    assert(await selected.isChecked())
    await mark.click()
    const badge = editor.locator('.volume-card .read-badge')
    await badge.waitFor()
    await page.goBack()
    await page.getByText('79 本书', {exact:true}).waitFor()
    assert.equal(await last.count(), 0)
    await page.goForward()
    await page.locator('.book-cover-frame .read-badge').waitFor()
    await selected.check()
    await editor.getByRole('button', {name:'标记未读',exact:true}).click()
    await badge.waitFor({state:'detached'})
  } finally {
    await editor.close()
  }
  await page.goBack()
  await page.getByText('80 本书', {exact:true}).waitFor()
  await last.click()
  assert((await page.request.patch(base + '/api/books/' + sample.id + '/tags', {data:{add:['已整理']}})).ok())
  await page.goBack()
  await page.getByText('79 本书', {exact:true}).waitFor()
  assert.equal(await last.count(), 0)
  const longTag = 'UnbrokenTag'.repeat(9)
  assert((await page.request.patch(base + '/api/books/' + sample.id + '/tags', {data:{add:[longTag]}})).ok())
  await reopenFilters(page)
  await page.getByLabel('搜索标签').fill(longTag)
  const exclude = page.getByRole('button', {name:'排除 ' + longTag, exact:true})
  await exclude.waitFor()
  assert(await exclude.evaluate(button => button.getBoundingClientRect().right <= innerWidth),
    '长标签把排除按钮推到手机视口之外')
  await page.getByRole('button', {name:'清除筛选'}).click()
  await reopenFilters(page)
  await page.getByLabel('搜索标签').fill(longTag)
  await page.getByLabel(longTag, {exact:true}).check()
  await page.getByText('1 本书', {exact:true}).waitFor({timeout:3000})
  assert(await last.isVisible())
  await exclude.click()
  await page.getByText('79 本书', {exact:true}).waitFor({timeout:3000})
  assert.equal(await last.count(), 0)
  const historyBooks = books.filter(book => book.title.startsWith('分页样书')).slice(0, 25)
  for (const book of historyBooks) {
    assert((await page.request.put(base + '/api/books/' + book.id + '/progress', {data:2})).ok())
  }
  let coverRequests = 0
  await page.route('**/cover?*', route => {
    coverRequests++
    return route.continue()
  })
  await page.goto(base + '/#/history')
  const covers = page.locator('.history-grid img')
  await page.locator('.history-grid .card:first-child img[src]').evaluate(image => image.decode())
  await page.waitForLoadState('networkidle')
  assert.equal(await covers.count(), 25)
  console.log('阅读历史首屏封面请求数：' + coverRequests)
  assert(coverRequests > 0 && coverRequests <= 12, '阅读历史首屏请求了整页的 ' + coverRequests + ' 张封面')
  await covers.last().scrollIntoViewIfNeeded()
  await page.locator('.history-grid .card:last-child img[src]').evaluate(image => image.decode())
  const lastMember = books.find(book => book.title.startsWith('分页样书') && !historyBooks.includes(book))
  assert((await page.request.put(base + '/api/books/' + books.filter(book => book.title.startsWith('分页样书'))[26].id + '/progress', {data:2})).ok())
  await page.reload()
  const historyPagination = page.getByRole('navigation', {name:'历史分页', exact:true})
  const forward = await historyPagination.getByRole('link', {name:'下一页'}).elementHandle()
  const second = '**/api/me/history?page=2&pageSize=25'
  const samplePage = await (await page.request.get(base + '/api/me/history?page=2&pageSize=25')).json()
  let resume
  const paused = new Promise(resolve => { resume = resolve })
  await page.route(second, async route => {
    await paused
    await route.fulfill({json:{...samplePage, hasNext:true}})
  }, {times:1})
  try {
    await Promise.all([page.waitForRequest(second), forward.press('Enter')])
    assert(await forward.evaluate(link => link === document.activeElement))
    assert.equal(await forward.getAttribute('aria-disabled'), 'true')
    await page.keyboard.press('Enter')
    assert.equal(new URL(page.url()).hash, '#/history?page=2')
  } finally {
    resume()
  }
  await page.locator('.history-grid').waitFor()
  assert(await forward.evaluate(link => link === document.activeElement))
  await historyPagination.getByRole('link', {name:'上一页'}).click()
  await historyPagination.getByText('1', {exact:true}).waitFor()
  await page.locator('.history-grid').waitFor()
  await page.route('**/api/me/history?page=2&pageSize=25', route => route.fulfill({status:503}), {times:1})
  await historyPagination.getByRole('link', {name:'下一页', exact:true}).click()
  await page.waitForURL(url => url.hash === '#/history?page=2')
  const oldestReading = page.locator('.history-grid .card').filter({hasText:historyBooks[0].title})
  const historyError = page.getByRole('alert').filter({hasText:'无法读取阅读记录'})
  await historyError.getByRole('button', {name:'重试', exact:true}).press('Enter')
  await page.waitForFunction(() => document.activeElement?.textContent === '历史记录' &&
    document.activeElement?.matches('main .sr-only'), null, {timeout:3000})
  await oldestReading.locator('.card-title').click()
  await page.locator('.book-cover-frame').waitFor()
  await page.getByRole('link',{name:'返回',exact:true}).click()
  await page.waitForURL(url => url.hash === '#/history?page=2')
  await oldestReading.locator('.card-cover').press('Enter')
  await page.getByAltText('第 2 页', {exact:true}).evaluate(image => image.decode())
  await page.keyboard.press('Escape')
  await page.getByRole('link', {name:'返回历史记录', exact:true}).click()
  await page.waitForURL(url => url.hash === '#/history?page=2')
  await historyPagination.getByText('2', {exact:true}).waitFor()
  await page.locator('.history-grid a').first().waitFor()
  const response = await page.request.post(base + '/api/readlists', {
    data:{name:'手机封面验收', books:[...historyBooks.slice(0,24), lastMember].map(book => book.id)}
  })
  assert(response.ok())
  const list = await response.json()
  const network = await page.context().newCDPSession(page)
  await network.send('Network.clearBrowserCache')
  await network.detach()
  await page.goto('about:blank')
  coverRequests = 0
  await page.goto(base + '/#/readlists/' + list.id)
  await page.locator('ol.lists li:first-child img[src]').evaluate(image => image.decode())
  await page.waitForLoadState('networkidle')
  assert.equal(await page.locator('ol.lists img').count(), 24)
  console.log('书单首屏封面请求数：' + coverRequests)
  assert(coverRequests > 0 && coverRequests <= 12)
  const finalEntry = page.locator('ol.lists li').last()
  assert.equal(await finalEntry.locator('img').getAttribute('src'), null)
  const candidateSearch = page.getByRole('searchbox', {name:'搜索卷册'})
  await page.getByRole('button',{name:'添加漫画'}).click()
  const picker = page.getByRole('dialog')
  await picker.getByRole('button',{name:'下一页'}).click()
  await candidateSearch.fill('不存在的候选卷')
  await picker.getByText('没有匹配的卷册').waitFor()
  assert(await picker.getByRole('button',{name:'加入书单'}).isDisabled())
  await candidateSearch.fill('分页样书')
  await picker.getByRole('checkbox').first().check()
  await picker.getByRole('button',{name:'已选 1'}).click()
  await picker.getByRole('checkbox',{checked:true}).waitFor()
  await picker.getByRole('button',{name:'取消'}).click()
  await finalEntry.scrollIntoViewIfNeeded()
  await finalEntry.locator('img[src]').evaluate(image => image.decode())
  await finalEntry.getByRole('link').click()
  await page.getByAltText('第 2 页', {exact:true}).evaluate(image => image.decode())
  assert(page.url().includes('/book/' + historyBooks[23].id + '/read'))
  await page.keyboard.press('Escape')
  const returnToList = page.getByRole('link', {name:'← 手机封面验收'})
  await returnToList.click()
  await page.route('**/members?page=2', route => route.fulfill({status:503}), {times:1})
  await page.getByRole('navigation',{name:'书单分页',exact:true}).getByRole('link',{name:'下一页'}).click()
  const memberError = page.locator('p').filter({hasText:'无法读取书单成员'})
  await memberError.waitFor()
  assert.equal(await page.locator('ol.lists li').count(), 0)
  await memberError.getByRole('button', {name:'重试'}).click()
  await page.locator('ol.lists li').first().waitFor()
  const lastMemberLink = page.locator('ol.lists').getByRole('link', {name:lastMember.title, exact:true})
  await lastMemberLink.press('Enter')
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  await page.keyboard.press('Escape')
  await returnToList.click()
  await lastMemberLink.waitFor()
  assert(await lastMemberLink.evaluate(link => link === document.activeElement))
  assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('page'), '2')
  assert.equal(await page.locator('ol.lists li').count(), 1)

  await page.goto(detailURL)
  // Series selection moved from the detail picker to the paginated series shelf.
  await page.locator('.hero-toolbar .series-name').click()
  const topPages = page.locator('.catalog-pagination')
  const jumpTrigger = topPages.getByRole('button', {name:/跳转到指定页/})
  await jumpTrigger.click()
  const range = topPages.getByRole('spinbutton')
  await range.fill('2')
  await range.press('Enter')
  const volume26 = page.locator('.volume-card .card').filter({hasText:'分页样书26'})
  await volume26.waitFor()
  assert(await jumpTrigger.evaluate(button => document.activeElement === button), '切换卷册范围后应保留键盘焦点')
  await topPages.getByRole('link', {name:'上一页', exact:true}).press('Enter')
  await page.locator('.volume-card .card').filter({hasText:'分页样书01'}).waitFor()
  await topPages.getByRole('link', {name:'下一页', exact:true}).press('Enter')
  await volume26.waitFor()
  await volume26.click()
  await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
  await page.keyboard.press('Escape')
  await page.getByRole('link', {name:'阅读上一本'}).click()
  const previousBook = books.find(book => book.title === '分页样书25')
  await page.waitForURL(url => url.hash.split('?')[0] === '#/book/' + previousBook.id + '/read')
  await page.goto(base + '/#/search?q=分页样书')
  const matches = page.getByRole('region', {name:'卷册', exact:true})
  const cards = matches.locator('.search-card')
  const next = matches.getByRole('button', {name:'加载更多卷册'})
  await next.waitFor()
  assert.equal(await cards.count(), 24)
  const selected = cards.first().getByRole('checkbox')
  await selected.check()
  await page.route(url => url.pathname === '/api/books' && url.searchParams.get('page') === '2',
    route => route.abort('connectionreset'), {times:1})
  await next.click()
  const retry = matches.getByRole('button', {name:'重试'})
  await retry.waitFor()
  assert.equal(await cards.count(), 24)
  assert(await selected.isChecked())
  await retry.click()
  await cards.nth(47).waitFor()
  const targets = await cards.locator('a').evaluateAll(links => links.map(link => link.href))
  assert.equal(new Set(targets).size, 48)
  assert(await selected.isChecked())
  fs.copyFileSync(path.join(folder,'分页样书01.cbz'), path.join(folder,'分页样书00.cbz'))
  await scanAll(page)
  await matches.getByRole('link', {name:/分页样书00/}).waitFor({timeout:5000})
  await cards.nth(47).waitFor({timeout:3000})
  assert(await matches.getByLabel('选择 分页样书01', {exact:true}).isChecked())
  const lastResult = cards.nth(47).getByRole('link')
  await lastResult.focus()
  const volumeCarousel = page.locator('[data-results="/api/books"]')
  const searchLeft = await volumeCarousel.evaluate(el => el.scrollLeft)
  assert(searchLeft > 0)
  const resultHref = await lastResult.getAttribute('href')
  await lastResult.press('Enter')
  await page.waitForURL(url => url.hash === resultHref)
  await page.goBack()
  await matches.locator('.search-card').nth(47).waitFor()
  await page.locator('.shelf-ready').waitFor()
  assert(Math.abs(await volumeCarousel.evaluate(el => el.scrollLeft) - searchLeft) <= 1)
  assert(await lastResult.evaluate(link => link === document.activeElement), '后退应恢复第二批搜索结果的键盘焦点')
  await lastResult.press('Enter')
  await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
  await page.getByRole('button', {name:'显示工具栏'}).press('m')
  await page.getByRole('link', {name:'返回搜索', exact:true}).click({timeout:3000})
  await page.waitForURL(url => url.hash === '#/search?q=' + encodeURIComponent('分页样书'))
  await page.locator('.shelf-ready').waitFor()
  assert(Math.abs(await volumeCarousel.evaluate(el => el.scrollLeft) - searchLeft) <= 1)
  await lastResult.waitFor()
  assert(await lastResult.evaluate(link => link === document.activeElement))
  await page.goto(base + '/#/library?q=分页样书')
  const retained = page.getByLabel('选择 分页样书01', {exact:true})
  await retained.check()
  await page.getByLabel('选择 分页样书00', {exact:true}).check()
  fs.unlinkSync(path.join(folder,'分页样书00.cbz'))
  await scanAll(page)
  await page.getByText('80 本书', {exact:true}).waitFor({timeout:5000})
  assert(await retained.isChecked(), '扫描后应保留当前页仍存在卷册的勾选')
  assert(await page.getByText('已选择 1 卷', {exact:true}).isVisible())
  await page.unroute('**/cover?*')
}

async function scanFromShelf(page, label = /^扫描(?:全部|当前)书库$/) {
  const started = page.waitForResponse(response => response.request().method() === 'POST' &&
    new URL(response.url()).pathname === '/api/library/scan')
  const trigger = page.getByRole('button', {name:label, exact:typeof label === 'string'})
  const all = await trigger.getAttribute('title') === '扫描全部书库'
  await trigger.click()
  if (all) await page.getByRole('button',{name:'确认扫描',exact:true}).click()
  const response = await started
  assert(response.ok(), '书架应成功启动扫描')
  const job = await response.json()
  assert(Number.isSafeInteger(job.id) && job.id > 0)
  await page.waitForFunction(async id => {
    const tasks = await (await fetch('/api/tasks')).json()
    return tasks.some(task => task.id === id && task.state !== 'running')
  }, job.id, {timeout:10000, polling:100})
  const tasks = await page.request.get(new URL('/api/tasks', response.url()).href)
  assert(tasks.ok(), `扫描任务请求失败：${tasks.status()}`)
  const report = (await tasks.json()).find(task => task.id === job.id)
  assert(report, `扫描任务 ${job.id} 不在任务列表中`)
  assert.equal(report.state, 'done')
  await page.getByRole('status').filter({hasText:'扫描完成'}).waitFor()
  return report
}

async function checkCatalogRetry(admin, base) {
  await admin.goto(base + '/#/library')
  await admin.route('**/api/session?catalog=1', route => route.fulfill({status:503}), {times:1})
  await admin.reload()
  const retrySession = admin.getByRole('button', {name:'重试', exact:true})
  await retrySession.waitFor({timeout:2000})
  await admin.route('**/api/libraries', route => route.fulfill({status:503}), {times:1})
  await retrySession.click()
  await admin.getByRole('button', {name:'全部书库操作'}).click()
  await admin.getByRole('menuitem', {name:'刷新书库列表'}).click()
  const libraryError = admin.getByRole('alert').filter({hasText:'无法加载书库'})
  await libraryError.waitFor({timeout:2000})
  const chosen = admin.locator('.volume-card input[type=checkbox]').first()
  await chosen.check()
  await libraryError.getByRole('button', {name:'重试'}).click()
  await libraryError.waitFor({state:'detached'})
  assert.match(await admin.locator('.sidebar .nav-sub-item').first().getAttribute('href'), /^#\/library\/[0-9A-HJKMNP-TV-Z]{8}$/)
  assert.equal(await libraryError.count(), 0)
  assert(await chosen.isChecked(), '重试加载书库后应保留书架勾选')
  await chosen.uncheck()
  assert.equal(new URL(admin.url()).hash, '#/library')
}

async function checkCollectionNavigation(admin) {
  const page = await admin.context().browser().newPage({
    storageState:await admin.context().storageState(), viewport:{width:390,height:700}, isMobile:true, hasTouch:true
  })
  try {
    page.setDefaultTimeout(5000)
    await page.goto(admin.url())
    const lastRow = page.locator('.shelf-ready .card').filter({hasText:'Aurora 8'})
    await lastRow.waitFor()
    const touch = await page.context().newCDPSession(page)
    await touch.send('Emulation.setPageScaleFactor', {pageScaleFactor:1.5})
    const position = () => page.evaluate(() => [scrollY, visualViewport.pageTop, visualViewport.pageLeft, visualViewport.scale])
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight))
    // Pan the visual viewport too: scrollTo alone only moves the layout viewport.
    const finger = (type,x,y) => touch.send('Input.dispatchTouchEvent', {type, touchPoints:x === undefined ? [] : [{x,y}]})
    await finger('touchStart',350,630)
    for (let i = 1; i <= 8; i++) await finger('touchMove',350 - 40*i,630 - 70*i)
    await finger('touchEnd')
    await page.waitForFunction(() => visualViewport.pageLeft + visualViewport.width >= innerWidth - 1 &&
      visualViewport.pageTop + visualViewport.height >= document.documentElement.scrollHeight - 1)
    const bottom = await position()
    assert(bottom[0] > 0 && bottom[1] > bottom[0] && bottom[2] > 0)
    const tap = async link => page.touchscreen.tap(...await link.evaluate(el => {
      const {top,left,width,height} = el.getBoundingClientRect()
      return [left + width/2 - visualViewport.offsetLeft, top + height/2 - visualViewport.offsetTop]
    }))
    await tap(lastRow)
    const opened = page.getByRole('heading', {name:'Aurora 8', exact:true})
    await opened.waitFor()
    await page.locator('.series-link').waitFor()
    assert.deepEqual(await position(), [0, 0, 0, 1.5], '从合集末行打开卷册应显示详情顶部，保留缩放')
    await page.goBack()
    await lastRow.waitFor()
    assert.deepEqual(await position(), bottom, '后退应恢复合集末行的可视位置')
    await page.goForward()
    await opened.waitFor()
    await page.locator('.series-link').waitFor()
    assert.deepEqual(await position(), [0, 0, 0, 1.5], '前进应恢复详情顶部')
    await tap(page.getByRole('link', {name:'返回', exact:true}))
    await lastRow.waitFor()
    assert.deepEqual(await position(), bottom, '详情返回应恢复合集末行的可视位置')
    await tap(lastRow)
    await opened.waitFor()
    await touch.send('Emulation.setPageScaleFactor', {pageScaleFactor:1.25})
    await tap(page.getByRole('link', {name:'返回', exact:true}))
    await lastRow.waitFor()
    assert.deepEqual(await position(), [bottom[0], bottom[0], 0, 1.25], '缩放变化后只恢复常规滚动位置')
    await touch.send('Emulation.setPageScaleFactor', {pageScaleFactor:1})
    await lastRow.press('Enter')
    await page.locator('.series-link').waitFor()
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight))
    await page.goBack()
    await lastRow.press('Enter')
    await page.locator('.series-link').waitFor()
    assert.equal(await page.evaluate(() => scrollY), 0, '重新打开同一卷应从顶部开始')
    await page.evaluate(() => scrollTo(0, 80))
    await page.getByRole('link', {name:'无痕阅读', exact:true}).click()
    await page.locator('.reader-stage img').first().waitFor()
    await page.goBack()
    await page.locator('.series-link').waitFor()
    assert.equal(await page.evaluate(() => scrollY), 80, '从阅读器后退应恢复本次详情位置')
    await page.goBack()
    await lastRow.waitFor()
    assert.equal(await page.evaluate(() => scrollY), bottom[0])
    assert(await lastRow.evaluate(el => document.activeElement === el), '后退应恢复原卷焦点')
  } finally {
    await page.close()
  }
}

async function verify() {
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'hamango-reader-'))
  const executable = process.env.HAMANGO_CHECK_SERVER ? path.resolve(process.env.HAMANGO_CHECK_SERVER) : path.join(temp, 'hamango')
  let server, browser
  async function stop() {
    if (!server) return
    const process = server
    server = undefined
    if (process.exitCode === null && process.signalCode === null) {
      const exited = once(process, 'exit')
      process.kill('SIGTERM')
      await exited
    }
    assert.equal(process.exitCode, 0, 'Go 服务异常退出 ' + (process.signalCode ?? process.exitCode))
  }
  try {
    execFileSync('python3', [path.join(__dirname, 'samples.py')], {cwd: temp})
    const previewCapacity = process.argv.includes('--preview-capacity')
    if (previewCapacity) {
      execFileSync('python3', ['-c', `
from io import BytesIO
from random import Random
from zipfile import ZipFile
from PIL import Image
image = BytesIO()
Image.frombytes("L", (256, 352), Random(157).randbytes(256 * 352)).save(image, "PNG")
with ZipFile(".local/library/Capacity.cbz", "w") as book:
    for n in range(1, 66):
        book.writestr(f"{n:03}.png", image.getvalue())
`], {cwd:temp})
    }
    if (process.argv.includes('--reader-spreads')) {
      execFileSync('python3', ['-c', `
from io import BytesIO
from zipfile import ZipFile
from PIL import Image
with ZipFile('.local/library/Mixed Spreads.cbz', 'w') as book:
    for page in range(8, 0, -1):
        image = Image.new('RGB', (96, 64) if page == 4 else (64, 96))
        data = BytesIO()
        image.save(data, 'PNG')
        book.writestr(f'{page}.png', data.getvalue())
`], {cwd:temp})
    }
    const detailPreviews = process.argv.includes('--detail-previews')
    const stripZoom = process.argv.includes('--reader-zoom')
    if (process.argv.includes('--reader-webtoon') || stripZoom || detailPreviews) {
      execFileSync('python3', ['-c', `
from io import BytesIO
from zipfile import ZipFile
from PIL import Image
image = BytesIO()
Image.new('RGB', (160, 640)).save(image, 'PNG')
with ZipFile('.local/library/Long Strip.cbz', 'w') as book:
    for page in range(1, ${detailPreviews ? 3001 : 301}):
        if page == 270:
            short_page = BytesIO()
            Image.new('RGB', (640, 32)).save(short_page, 'PNG')
            book.writestr(f'{page}.png', short_page.getvalue())
        else:
            book.writestr(f'{page}.png', image.getvalue())
`], {cwd:temp})
    }
    if (stripZoom) {
      execFileSync('python3', ['-c', `
from io import BytesIO
from zipfile import ZipFile
from PIL import Image
with ZipFile('.local/library/Strip Intro.cbz', 'w') as book:
    for i, h in enumerate([160,240,224,224,224,640,800,640,800], 1):
        image = BytesIO()
        Image.new('RGB', (160,h), (20*i,60,110)).save(image,'PNG')
        book.writestr(f'{i}.png', image.getvalue())
`], {cwd:temp})
    }
    if (process.argv.includes('--personal-shelves') || process.argv.includes('--image-search')) {
      // Byte-identical copies are a single edition, even under different titles.
      fs.mkdirSync(path.join(temp,'.local/library', '[Demo Studio]'))
      fs.copyFileSync(path.join(temp,'.local/library', 'Fern Valley.cbz'),path.join(temp,'.local/library','[Demo Studio]','Folder Book.cbz'))
      execFileSync('python3', ['-c', `
from io import BytesIO
from zipfile import ZipFile
from PIL import Image
from random import Random
titles = [f"Aurora {i}" for i in range(1, 9)] + ["[Studio (Sky)] 1年星組の天体観測日記",
          "[Studio (Sky)] 2年星組の天体観測日記 冬の星空と流れ星", "[Sky] 3年星組の天体観測日記complete",
          "星空観測記", "星空観測記 4.5 冬の星", "星空観測記 4 秋の星", "星空観測記 10 遠い空"]
for volume, name in enumerate(titles, 1):
    rng = Random(volume)
    with ZipFile(f'.local/library/{name}.cbz', 'w') as book:
        if not name.startswith("Aurora "):
            book.writestr("ComicInfo.xml", f"<ComicInfo><Title>{name}</Title><Writer>Sky</Writer></ComicInfo>".encode())
        for page in range(1, 6):
            data = BytesIO()
            Image.frombytes('L', (16, 16), rng.randbytes(256)).resize((128, 128)).save(data, 'PNG')
            book.writestr(f'{page}.png', data.getvalue())
`], {cwd:temp})
    }
    if (detailPreviews) {
      const library = path.join(temp, '.local/library')
      fs.copyFileSync(path.join(library, 'Fern Valley.cbz'), path.join(library, '[Studio] Long Strip 2 [123456].cbz'))
    }
    // A named pipe can have a book extension on a NAS. Opening it as a ZIP would stall startup.
    if (process.platform === 'linux') {
      execFileSync('mkfifo', [path.join(temp, '.local/library/Feed.cbz')])
    }
    // Give one volume distinct file, series and display names to test metadata import.
    execFileSync('python3', ['-c', `
from pathlib import Path
from zipfile import ZipFile
library = Path(".local/library")
volume = library / "星图选集" / "007.cbz"
volume.parent.mkdir()
(library / "Moon Atlas.cbz").rename(volume)
with ZipFile(volume) as original, ZipFile(volume.with_suffix(".tmp"), "w") as updated:
    names = [
        "cover.png", "Part2/1.png", "./Part2/2.png", "Part2/10.png",
        "Part2/Appendix.png", "Part10/1.png", "Part10/2.png",
        "Part10/page2.png", "PART10/PAGE9.png", "Part10/page10.png",
    ]
    for entry in reversed(original.infolist()):
        number = int(Path(entry.filename).stem)
        pixels = original.read(entry)
        updated.writestr(names[number - 1], pixels)
        Path("expected-" + entry.filename).write_bytes(pixels)
    from zipfile import ZipInfo
    link = ZipInfo("0.png")
    link.create_system = 3
    link.external_attr = 0o120777 << 16
    updated.writestr(link, "cover.png")
    updated.writestr("Part2/@eaDir/2.png/SYNOPHOTO_THUMB_M.jpg", original.read("5.png"))
    updated.writestr("__MACOSX/cover.png", original.read("5.png"))
    updated.writestr("._page1.png", b"resource fork")
volume.with_suffix(".tmp").replace(volume)
with ZipFile(volume, "a") as book:
    book.writestr("ComicInfo.xml", "<ComicInfo><Title>Moon Atlas</Title><Number>7.5</Number><Writer>林星</Writer></ComicInfo>".encode())
`], {cwd:temp})
    fs.copyFileSync(path.join(root, 'internal/archive/testdata/dated-chapters.epub'),
      path.join(temp, '.local/library/Chapter Study.epub'))
    execFileSync('python3', ['-c', `
from zipfile import ZipFile
with ZipFile(".local/library/Chapter Study.epub", "a") as book:
    book.comment = bytes(8192)
`], {cwd:temp})
    const env = preparePdf(temp)
    const firstImport = process.argv.includes('--library-first-import')
    if (firstImport) {
      env.HAMANGO_PDFINFO = execFileSync('which', ['pdfinfo'], {encoding:'utf8'}).trim()
      fs.writeFileSync(path.join(temp, 'bin/pdfinfo'), `#!/bin/sh
while [ -f "$3.hold" ]; do sleep 0.02; done
exec "$HAMANGO_PDFINFO" "$@"
`, {mode:0o755})
    }
    if (!process.env.HAMANGO_CHECK_SERVER) execFileSync('go', ['build', '-o', executable, './cmd/hamango'], {cwd: root})
    const probe = net.createServer()
    probe.listen(0, '127.0.0.1')
    await once(probe, 'listening')
    const address = '127.0.0.1:' + probe.address().port
    await new Promise(resolve => probe.close(resolve))
    const base = 'http://' + address
    async function start() {
      const child = spawn(executable, ['-library', path.join(temp, '.local/library'),
        '-database', path.join(temp, 'reader.sqlite'), '-listen', address], {cwd: root, env, stdio: 'inherit'})
      await once(child, 'spawn')
      server = child
      for (let attempt = 0; attempt < 100; attempt++) {
        if (server.exitCode !== null || server.signalCode !== null) throw Error('Go 服务启动失败')
        if (await fetch(base + '/healthz').then(r => r.ok, () => false)) return
        await delay(50)
      }
      throw Error('Go 服务健康检查超时')
    }
    if (process.argv.includes('--cbl-import')) {
      const folder = path.join(temp, '.local/library/CBL Series')
      fs.mkdirSync(folder)
      for (const name of ['Original', 'Copy', 'Next']) {
        fs.copyFileSync(path.join(temp, '.local/library/Fern Valley.cbz'), path.join(folder, name + '.cbz'))
        execFileSync('python3', ['-c', `
import sys
from zipfile import ZipFile
with ZipFile(sys.argv[1], 'a') as book:
    book.writestr('ComicInfo.xml', '<ComicInfo><Series>Published Series</Series></ComicInfo>')
`, path.join(folder, name + '.cbz')])
      }
    }
    const startupRetry = process.argv.includes('--startup-scan-retry')
    const liveShelf = process.argv.includes('--live-shelf')
    const libraryPath = path.join(temp, '.local/library')
    const mixed = process.argv.includes('--mixed-library')
    const removal = process.argv.includes('--catalog-removal')
    if (mixed || removal) {
      const folder = path.join(libraryPath, 'Atlas')
      fs.mkdirSync(folder)
      for (const name of ['01', '02']) fs.copyFileSync(path.join(libraryPath, 'Fern Valley.cbz'), path.join(folder, name+'.cbz'))
    }
    const unavailablePath = path.join(temp, '.local/unavailable-library')
    if (liveShelf) {
      for (let index = 1; index <= 26; index++) {
        fs.copyFileSync(path.join(libraryPath, 'Fern Valley.cbz'), path.join(libraryPath, `Sample ${index}.cbz`))
      }
    }
    if (startupRetry) fs.renameSync(libraryPath, unavailablePath)
    await start()
    browser = await chromium.launch({executablePath: process.env.CHROME_BIN})
    const admin = await browser.newPage()
    await admin.goto(base + '/#/library')
    await admin.getByLabel('邮箱').fill('admin@example.test')
    await admin.getByLabel('密码', {exact: true}).fill('test-reader')
    await admin.getByText('创建并登录').click()
    if (process.argv.includes('--library-controls')) {
      admin.setDefaultTimeout(5000)
      const guide = admin.getByRole('dialog', {name:'新手引导'})
      const advance = name => guide.getByRole('button', {name,exact:true}).click()
      const finish = async name => {
        await Promise.all([
          admin.waitForResponse(r => r.url().endsWith('/api/me/guide') && r.status() === 204),
          advance(name),
        ])
      }
      async function walk(last='完成') {
        const titles = []
        for (let i=0;i<32;i++) {
          titles.push(await guide.locator('strong').innerText())
          const box = await guide.locator('.bubble').boundingBox()
          const highlight = await guide.locator('.spotlight').boundingBox()
          assert(box && highlight && box.width>0 && highlight.width>0)
          assert(box.x+box.width<=highlight.x || highlight.x+highlight.width<=box.x ||
            box.y+box.height<=highlight.y || highlight.y+highlight.height<=box.y, titles.at(-1))
          if (await guide.getByRole('button',{name:last}).isVisible()) {
            await finish(last)
            return titles
          }
          await advance('下一步')
        }
        assert.fail('引导未结束')
      }
      await guide.getByText('阅读区').waitFor()
      await advance('下一步')
      await advance('上一步')
      assert.deepEqual(await walk(), ['阅读区','个人书架','服务器管理','我的账户'])
      const noGuide = async () => {
        await admin.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>resolve()))))
        assert(!await guide.isVisible(),'只有一步的功能引导不应出现')
      }
      await noGuide()
      assert.equal((await admin.request.put(base+'/api/me/guide',{data:{step:'volumes'}})).status(),400)
      await admin.goto(base+'/#/search')
      await admin.getByRole('heading',{name:'搜索结果'}).waitFor()
      await noGuide()
      const hiddenSearch=await admin.addStyleTag({content:'.collection-search {display:none!important}'})
      await admin.goto(base+'/#/collections')
      await admin.locator('.collection-header .switcher').waitFor()
      await noGuide()
      await hiddenSearch.evaluate(el=>el.remove())
      await admin.evaluate(()=>window.dispatchEvent(new Event('resize')))
      await guide.getByText('系列合集',{exact:true}).waitFor()
      await finish('结束本页引导')
      await admin.reload()
      await admin.getByRole('navigation', {name:'主导航'}).waitFor()
      assert(!await guide.isVisible())
      await admin.goto(base+'/#/manage/libraries')
      const libraryTour = await walk()
      assert.deepEqual(libraryTour,['管理书库','书库设置','批量维护'])
      assert.equal(await admin.locator('.account-trigger .hamster').count(),1)
      assert.equal((await admin.request.get(base+'/api/duplicates?page=1')).status(),404)
      await admin.locator('.library-cover img.current').first().evaluate(img => img.decode())
      const initial = await admin.locator('.library-cover img.current').first().getAttribute('src')
      const shot=async name=>{
        assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),name+' overflow')
        const dir=process.env.HAMANGO_CHECK_SCREENSHOTS
        if (dir) await admin.screenshot({path:path.join(dir,name+'.png'), animations:'disabled'})
      }
      const managed=admin.locator('.lib-card').first()
      assert.match(await managed.innerText(), /1 个系列 · 散本 4 本/, '管理卡片应区分目录系列和散本')
      const rename=managed.getByRole('button',{name:'重命名书库'})
      const input=managed.getByRole('textbox',{name:'书库名称'})
      const original=await managed.locator('.lib-name').innerText()
      const title=await managed.locator('.lib-name').boundingBox()
      const before=await managed.boundingBox()
      await rename.click()
      const text=await input.boundingBox()
      assert(Math.abs(before.height-(await managed.boundingBox()).height)<1,'改名不能撑高书库卡片')
      assert(Math.abs((text.y+text.height/2)-(title.y+title.height/2))<2,'输入框应替换原库名')
      assert.equal(await managed.locator('.lib-name').count(),0)
      assert(await input.evaluate(el=>document.activeElement===el && el.selectionEnd-el.selectionStart===el.value.length))
      await input.fill('取消这个名称')
      await input.press('Escape')
      await rename.waitFor()
      assert(await rename.evaluate(el=>el===document.activeElement))
      assert.equal(await managed.locator('.lib-name').innerText(),original)
      const toggle=admin.getByRole('button',{name:'并发管理',exact:true})
      await toggle.click()
      const panel=admin.getByRole('region',{name:'并发管理'})
      const sliders = panel.getByRole('slider')
      await sliders.first().waitFor()
      assert.equal(await sliders.count(),4)
      const automatic=panel.getByRole('checkbox',{name:'自动并发',exact:true})
      assert.equal(await automatic.count(),1,'用一个自动并发勾选项切换模式')
      assert.equal(await panel.getByRole('radio').count(),0)
      assert(await automatic.isChecked())
      const checkSummary = async () => {
        const shared=await panel.getByText('全部书库共用',{exact:true}).boundingBox()
        const box=await automatic.boundingBox()
        assert(box.x>=shared.x+shared.width && Math.abs(box.y+box.height/2-shared.y-shared.height/2)<3,'自动并发紧跟在共用范围右边')
        assert(await panel.evaluate(el => el.scrollWidth<=el.clientWidth && document.documentElement.scrollWidth<=innerWidth))
      }
      await checkSummary()
      await shot('concurrency')
      assert.doesNotMatch(await panel.innerText(),/当前生效|滑杆设置|按设定的并发数/)
      assert((await panel.boundingBox()).height<=165,'常态不为重复读数或说明额外占行')
      await toggle.press('Tab')
      assert(await automatic.evaluate(el=>el===document.activeElement),'从展开按钮直接进入面板')
      assert.equal(await toggle.getAttribute('aria-expanded'),'true')
      assert.equal(await admin.getByRole('dialog').count(),0)
      const area=await panel.boundingBox()
      const toolbar=await admin.locator('.libs-toolbar').boundingBox()
      assert(area.y>=toolbar.y+toolbar.height && area.y+area.height<=(await managed.boundingBox()).y)
      await automatic.uncheck()
      await rename.click()
      await panel.waitFor({state:'hidden'})
      assert(await input.evaluate(el=>el===document.activeElement),'失焦收起不能吞掉首次点击或抢走新焦点')
      await input.fill('临时名称')
      await shot('library-inline')
      await admin.route('**/api/libraries/*', r=>r.fulfill({status:409,body:'书库名称已存在'}),{times:1})
      await input.press('Enter')
      await managed.getByRole('alert').filter({hasText:'书库名称已存在'}).waitFor()
      assert.equal(await input.inputValue(),'临时名称')
      await input.press('Enter')
      await managed.getByRole('link',{name:'临时名称'}).waitFor()
      assert(await rename.evaluate(el=>el===document.activeElement))
      assert(!await managed.getByRole('checkbox').isChecked())
      await admin.setViewportSize({width:390, height:844})
      await admin.emulateMedia({colorScheme:'dark'})
      await rename.click()
      await input.fill(original)
      await shot('library-inline-dark')
      await admin.setViewportSize({width:320, height:680})
      await shot('library-inline-narrow')
      const cancel=await managed.getByRole('button',{name:'取消',exact:true}).boundingBox()
      assert(cancel.x+cancel.width <= (await managed.locator('.lib-select').boundingBox()).x)
      await admin.setViewportSize({width:390, height:844})
      await managed.getByRole('button',{name:'保存',exact:true}).click()
      await managed.getByRole('link',{name:original}).waitFor()
      await toggle.click()
      assert(!await automatic.isChecked(),'失焦收起应保留手动模式草稿')
      await admin.setViewportSize({width:320, height:680})
      await checkSummary()
      await shot('concurrency-narrow')
      await panel.getByRole('button',{name:'保存',exact:true}).press('Tab')
      await panel.waitFor({state:'hidden'})
      assert(!await toggle.evaluate(el=>el===document.activeElement))
      await admin.setViewportSize({width:390, height:844})
      await toggle.click()
      await sliders.first().waitFor()
      for (const slider of await sliders.all()) if (await slider.isEnabled()) await slider.press('Home')
      await panel.getByRole('button',{name:'恢复默认'}).click()
      const settings = await (await admin.request.get(base+'/api/admin/concurrency')).json()
      assert(settings.automatic && await automatic.isChecked())
      await automatic.uncheck()
      // Show a reduced runtime cap while a fixed-mode draft is open.
      await admin.route('**/api/admin/concurrency',r=>r.fulfill({json:{
        ...settings, limits:{...settings.limits,scan:2},effective:{...settings.effective,scan:1}
      }}),{times:1})
      await admin.evaluate(()=>document.dispatchEvent(new Event('visibilitychange')))
      await panel.getByText('当前 1',{exact:true}).waitFor()
      assert(!await automatic.isChecked(), '实时值刷新不能覆盖模式草稿')
      for (const [key,name] of Object.entries({scan:'目录扫描',background:'后台图片处理',transcodes:'阅读转码',previews:'预览图加载'})) {
        const slider = panel.getByRole('slider',{name,exact:true})
        assert.equal(Number(await slider.inputValue()),settings.defaults[key])
        assert.equal(Number(await slider.getAttribute('max')),settings.maximum[key])
        assert.equal(await slider.isEnabled(),settings.maximum[key]>1)
        if (await slider.isEnabled()) {
          await slider.press('End')
          assert.equal(Number(await slider.inputValue()),settings.maximum[key])
          await slider.press('Home')
        }
      }
      await admin.route('**/api/admin/concurrency',r=>r.fulfill({status:503,body:'保存失败，请重试'}),{times:1})
      await panel.getByRole('button',{name:'保存',exact:true}).click()
      await panel.getByRole('alert').waitFor()
      assert.equal(await sliders.first().inputValue(),'1')
      const save = admin.waitForResponse(r => r.url().endsWith('/api/admin/concurrency') && r.request().method()==='PUT')
      await panel.getByRole('button',{name:'保存'}).click()
      assert.equal((await save).status(),200)
      await panel.getByRole('button',{name:'已保存'}).waitFor()
      await panel.getByRole('button',{name:'收起并发管理'}).press('Escape')
      await panel.waitFor({state:'hidden'})
      assert(await toggle.evaluate(el=>el===document.activeElement))
      const persisted = await admin.request.get(base+'/api/admin/concurrency')
      const stored = await persisted.json()
      assert.deepEqual(stored.limits,{scan:1,background:1,transcodes:1,previews:1})
      assert.equal(stored.automatic,false)
      await toggle.click()
      await automatic.waitFor({state:'attached'})
      assert(!await automatic.isChecked())
      await panel.getByRole('button',{name:'恢复默认'}).click()
      assert(await automatic.isChecked())
      await panel.getByRole('button',{name:'保存',exact:true}).click()
      await panel.getByRole('button',{name:'已保存'}).waitFor()
      await toggle.click()
      assert((await (await admin.request.get(base+'/api/admin/concurrency')).json()).automatic)
      assert(await admin.evaluate(()=>document.documentElement.scrollWidth <= innerWidth))
      await admin.waitForFunction(first => document.querySelector('.library-cover img.current')?.getAttribute('src') !== first, initial, {timeout:12000})
      const button = name => admin.getByRole('button',{name,exact:true})
      assert.equal(await button('图片缓存').count(),0)
      await admin.goto(base+'/#/manage/dashboard')
      assert((await walk()).includes('书库与缓存'))
      const distribution=admin.locator('.distribution')
      const cacheToggle=distribution.getByRole('button',{name:'图片缓存',exact:true})
      assert.equal(await cacheToggle.getAttribute('aria-expanded'),'false')
      await cacheToggle.click()
      assert.equal(await admin.getByRole('dialog',{name:'图片缓存'}).count(),0,'图片缓存应在书库分布内展开')
      const cache = distribution.getByRole('region',{name:'图片缓存'})
      await cache.getByRole('img',{name:/图片合计/}).waitFor()
      assert.equal(await cacheToggle.getAttribute('aria-expanded'),'true')
      assert.equal(await cacheToggle.getAttribute('aria-controls'),await cache.getAttribute('id'))
      assert(await cacheToggle.evaluate(el=>el===document.activeElement))
      const toggleBox=await cacheToggle.boundingBox()
      assert((await cache.boundingBox()).y>=toggleBox.y+toggleBox.height,'手机上缓存面板应位于按钮下方')
      assert.equal(await cache.locator('.legend button').count(),3)
      assert.equal(await cache.getByRole('button',{name:'补齐内页'}).count(),0,'未启用搜图时不提供补齐内页')
      await cache.getByRole('combobox',{name:'操作范围'}).selectOption({index:1})
      const clearCache=cache.getByRole('button',{name:'清理',exact:true})
      await clearCache.click()
      await cache.getByText(/清理「我的书库」/).waitFor()
      await cache.getByRole('button',{name:'确认清理'}).waitFor()
      await admin.keyboard.press('Escape')
      assert(await clearCache.evaluate(el=>el===document.activeElement),'退出确认应回到清理按钮')
      await admin.keyboard.press('Escape')
      await cache.waitFor({state:'hidden'})
      assert.equal(await cacheToggle.getAttribute('aria-expanded'),'false')
      assert(await cacheToggle.evaluate(el=>el===document.activeElement))
      await admin.setViewportSize({width:1376,height:820})
      await admin.route('**/api/admin/image-cache',route=>route.fulfill({status:503}),{times:1})
      await cacheToggle.click()
      await cache.getByRole('alert').waitFor()
      await cache.getByRole('button',{name:'刷新缓存统计'}).click()
      await cache.getByRole('img',{name:/图片合计/}).waitFor()
      await shot('cache-desktop')
      await cache.getByRole('button',{name:'收起图片缓存'}).click()
      await distribution.getByRole('link',{name:/我的书库/}).waitFor()
      assert(await cacheToggle.evaluate(el=>el===document.activeElement))
      await admin.setViewportSize({width:390,height:844})
      await admin.goto(base+'/#/manage/libraries')
      let scans=0, logouts=0
      admin.on('request',r=>{
        if (r.url().endsWith('/api/library/scan?kind=full')) scans++
        if (r.url().endsWith('/api/logout')) logouts++
      })
      await button('切换侧边栏').click()
      await button('全部书库操作').click()
      await admin.getByRole('menuitem',{name:'刷新书库列表'}).focus()
      await button('账户菜单').focus()
      assert(!await admin.getByRole('menu').isVisible())
      await admin.keyboard.press('Escape')
      await button('扫描全部').click()
      await button('确认扫描').press('Escape')
      assert.equal(scans,0)
      await button('扫描全部').click()
      const started=admin.waitForResponse(r=>r.url().endsWith('/api/library/scan?kind=full'))
      await button('确认扫描').click()
      assert.equal((await started).status(),202)
      assert.equal(scans,1)
      await button('切换侧边栏').click()
      await button('账户菜单').click()
      await button('重新开始新手引导').click()
      await guide.getByText('阅读区').waitFor()
      await finish('跳过')
      await guide.getByText('管理书库',{exact:true}).waitFor()
      await finish('跳过')
      await guide.waitFor({state:'hidden'})
      await button('切换侧边栏').click()
      await button('账户菜单').click()
      const upload=admin.waitForResponse(r=>r.url().endsWith('/api/me/avatar'))
      await admin.locator('.profile input[type=file]').setInputFiles(path.join(root,'deploy/logo.png'))
      assert.equal((await upload).status(),200)
      await admin.locator('.account-trigger img').evaluate(img=>img.decode())
      await admin.goto(base+'/#/manage/readers/new')
      await admin.locator('.users-toolbar').waitFor()
      await noGuide()
      await admin.reload()
      await admin.locator('.user-email img').evaluate(img=>img.decode())
      await button('切换侧边栏').click()
      await button('账户菜单').click()
      await button('移除头像').click()
      await admin.locator('.user-email img').waitFor({state:'detached'})
      await button('退出登录').click()
      await button('确认退出').waitFor()
      assert.equal(logouts,0)
      await button('确认退出').click()
      await button('登录').waitFor()
      assert.equal(logouts,1)
      return
    }
    await admin.getByRole('dialog',{name:'新手引导'}).waitFor()
    await skipGuide(admin,base)
    if (process.argv.includes('--program-update')) {
      admin.setDefaultTimeout(6500)
      const {version} = await (await admin.request.get(base+'/version')).json()
      const side = admin.locator('.sidebar')
      const trigger = admin.locator('button.program-version')
      const dialog = admin.getByRole('dialog',{name:/发现新版本|正在更新|更新完成|已回滚/})
      const shot = async (name, target=admin) => {
        const dir = process.env.HAMANGO_CHECK_SCREENSHOTS
        if (!dir) return
        fs.mkdirSync(dir,{recursive:true})
        await target.screenshot({path:path.join(dir,name+'.png'),animations:'disabled'})
      }
      const releases = [
        {version:'1.7.0',notes:'### 新增\n\n- 左上角 Logo 下方显示当前版本。有新版时，管理员会看到高亮提示。\n- 点击版本号检查更新。一次跨过多个版本时，可以在同一窗口逐版查看变化。\n\n### 升级说明\n\n- 默认手动升级。管理员可为源码部署或 Docker 配置在线更新。'},
        {version:'1.6.1',notes:'### 性能优化\n\n- 大幅 JPEG 漫画的封面和内页预览生成更快，占用的内存更少。\n- 后台同时生成多张封面时，阅读正文的等待时间更短。\n\n### 问题修复\n\n- 修复部分超大 JPEG 图片无法生成预览、以图搜漫漏页的问题。'},
        {version:'1.6.0',notes:'- 在顶栏粘贴截图，查找漫画。\n\n### 升级说明\n\n- 备份主库。\n- <img src=x> '+ 'long'.repeat(80)}
      ]
      const status = {current:'1.5.1', latest:releases[0].version, releases, available:true, mode:'manual', state:'idle'}
      let fail = false
      const checks = [], requests = []
      await admin.route('**/api/admin/update*', route => {
        if (route.request().method() === 'POST') {
          requests.push(route.request().postDataJSON())
          return route.fulfill({status:202})
        }
        if (route.request().url().endsWith('?progress=1')) {
          const rollback = requests.length===1
          return route.fulfill({json:{target:status.latest,current:rollback ? status.current : status.latest,
            state:rollback?'rolled_back':'succeeded',mode:'source'}})
        }
        checks.push(new URL(route.request().url()).search)
        return fail ? route.fulfill({status:502}) : route.fulfill({json:status})
      })
      await admin.reload()
      await trigger.waitFor()
      assert((await trigger.innerText()).includes(version))
      assert(await side.locator('.version-history').evaluate(el=>el.scrollHeight<=el.clientHeight))
      await shot('update-idle',side.locator('.sidebar-brand'))
      await trigger.getByText('有更新').waitFor()
      assert.deepEqual(checks,[''])
      assert.equal(await dialog.count(),0)
      await shot('update-closed',side.locator('.sidebar-brand'))
      const history = admin.getByRole('dialog',{name:'历史版本'})
      const historyButton = admin.getByRole('button',{name:'查看历史版本'})
      await historyButton.click()
      await history.getByText('当前版本',{exact:true}).waitFor()
      await history.getByRole('heading',{name:/0\.1\.2/}).waitFor()
      assert.equal(await history.getByText(/0\.1\.1 开发记录/).count(),0)
      assert.equal(await history.getByRole('button',{name:/更新至/}).count(),0)
      await shot('version-history')
      await admin.keyboard.press('Escape')
      assert(await historyButton.evaluate(btn=>document.activeElement===btn))
      await side.getByRole('separator',{name:'调整侧边栏宽度'}).press('Home')
      await admin.waitForFunction(() => document.querySelector('.sidebar').offsetWidth === 224)
      fail = true
      await trigger.click()
      await trigger.getByText('检查失败').waitFor()
      await shot('update-narrow',side.locator('.sidebar-brand'))
      assert(await side.evaluate(el=>el.querySelector('.version-history').getBoundingClientRect().right<=el.querySelector('.appearance').getBoundingClientRect().left))
      assert.equal(checks.at(-1),'?refresh=1')
      assert.equal(await dialog.count(),0)
      fail = false
      Object.assign(status,{latest:status.current,available:false,releases:[]})
      await trigger.click()
      await trigger.getByText('已是最新').waitFor()
      assert.equal(await dialog.count(),0)
      Object.assign(status,{latest:releases[0].version,available:true,releases})
      await trigger.click()
      await dialog.getByRole('link',{name:'查看配置'}).waitFor()
      assert.deepEqual(checks,['','?refresh=1','?refresh=1','?refresh=1'])
      assert.deepEqual(await dialog.locator('article h3').allTextContents(),releases.map(r=>r.version))
      assert.equal(await dialog.locator('li').count(),9)
      assert.equal(await dialog.locator('img').count(),0)
      await dialog.getByText(/<img src=x>/).waitFor()
      await shot('update-manual')
      await admin.keyboard.press('Escape')
      await dialog.waitFor({state:'detached'})
      assert(await trigger.evaluate(btn=>document.activeElement===btn))
      status.mode = 'source'
      const toggle = admin.getByRole('button',{name:'切换侧边栏'})
      await toggle.click()
      await admin.locator('.topbar-brand').getByText('有更新').click()
      const install = dialog.getByRole('button',{name:'更新至 '+status.latest})
      await install.waitFor()
      assert.equal(await toggle.getAttribute('aria-expanded'),'false')
      await shot('update-desktop')
      await dialog.getByRole('button',{name:'关闭'}).click()
      assert(await trigger.evaluate(btn=>document.activeElement===btn))
      await admin.setViewportSize({width:320,height:612})
      await admin.emulateMedia({colorScheme:'dark'})
      await openSidebar(admin)
      await trigger.click()
      await install.click()
      assert.equal(requests.length,0)
      await shot('update-confirm')
      assert(await dialog.evaluate(el=>el.scrollWidth<=el.clientWidth && el.scrollHeight<=el.clientHeight))
      const notes = dialog.getByRole('region',{name:'更新内容'})
      assert(await notes.evaluate(el=>el.scrollHeight>el.clientHeight && el.scrollWidth<=el.clientWidth))
      await notes.evaluate(el=>el.scrollTop=el.scrollHeight)
      assert(await dialog.getByRole('button',{name:'确认更新并重启'}).evaluate(el=>el.getBoundingClientRect().bottom<=innerHeight))
      await dialog.getByRole('button',{name:'确认更新并重启'}).click()
      await trigger.getByText('更新中').waitFor()
      assert.deepEqual(requests,[{version:status.latest}])
      await admin.keyboard.press('Escape')
      await dialog.waitFor({state:'detached'})
      assert.equal(await toggle.getAttribute('aria-expanded'),'true')
      await trigger.click()
      await dialog.getByText(/正在更新至/).waitFor()
      assert.equal(await dialog.getAttribute('aria-label'),'正在更新')
      await dialog.getByText('更新失败，已恢复至 1.5.1。').waitFor()
      assert.equal(await dialog.getAttribute('aria-label'),'已回滚')
      await shot('update-rollback')
      await install.click()
      await dialog.getByRole('button',{name:'确认更新并重启'}).click()
      await trigger.getByText('更新中').waitFor()
      await admin.route('**/version',route=>route.fulfill({json:{version:status.latest}}))
      await dialog.getByRole('button',{name:'刷新页面'}).waitFor()
      assert.equal(requests.length,2)
      assert.equal(await dialog.getAttribute('aria-label'),'更新完成')
      assert((await trigger.innerText()).includes(status.latest))
      assert(admin.url().endsWith('#/library'))
      const credentials = {email:'reader@example.test',password:'test-reader'}
      assert((await admin.request.post(base+'/api/users',{data:credentials})).ok())
      const reader = await browser.newPage()
      assert((await reader.request.post(base+'/api/login',{data:credentials})).ok())
      await skipGuide(reader,base)
      await reader.goto(base)
      await reader.locator('.sidebar-brand').getByText(version,{exact:true}).waitFor()
      assert.equal(await reader.locator('button.program-version').count(),0)
      await reader.getByRole('button',{name:'查看历史版本'}).click()
      await reader.getByRole('dialog',{name:'历史版本'}).getByText('当前版本',{exact:true}).waitFor()
      return
    }
    await admin.reload()
    if (removal) {
      admin.setDefaultTimeout(5000)
      const library = await primaryLibraryID(admin,base)
      const before = await fixtureBooks(admin,base)
      const removed = async () => (await admin.request.get(base+'/api/libraries/'+library+'/removed')).json()
      const button = name => admin.getByRole('button',{name,exact:true})
      const dialog = admin.getByRole('dialog')
      async function arm(name='删除') {
        const original = await button(name).elementHandle()
        await original.hover()
        const layout = () => original.evaluate(el=>{
          const area = el.closest('.selection-bar,.hero-toolbar,.shelf-tools')
          return [area,...area.querySelectorAll('button,a')].map(item=>{
            const {x,y,width,height} = item.getBoundingClientRect()
            return [x,y,width,height]
          })
        })
        const before = await layout()
        await original.click()
        assert.equal(await dialog.count(),0,'第一次点击删除不应打开弹窗')
        const target = button('确认删除')
        await target.waitFor()
        assert(await target.evaluate((el,original)=>el===original,original),'必须在原按钮上确认')
        assert.equal(await target.innerText(),'确认删除')
        assert(await target.evaluate(el=>el.scrollWidth<=el.clientWidth && el.scrollHeight<=el.clientHeight),'确认文字不应超出按钮')
        assert.deepEqual(await layout(),before,'确认删除不能挤动工具栏')
        await original.dispose()
      }
      const shot = async name => {
        assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),name+' overflow')
        if (process.env.HAMANGO_CHECK_SCREENSHOTS) {
          await admin.evaluate(()=>window.scrollTo(0,0))
          await admin.evaluate(()=>Promise.allSettled([...document.images].filter(i=>i.src).map(i=>i.decode())))
          await admin.evaluate(()=>Promise.allSettled(document.getAnimations().filter(a=>a.effect?.getComputedTiming().iterations!==Infinity).map(a=>a.finished)))
          await admin.screenshot({path:path.join(process.env.HAMANGO_CHECK_SCREENSHOTS,name+'.png')})
        }
      }
      await admin.emulateMedia({colorScheme:'dark'})
      const cards = admin.locator('.volume-card')
      const first = cards.first().getByRole('checkbox')
      await first.check()
      await cards.nth(1).getByRole('checkbox').check()
      await button('删除').waitFor()
      await shot('volumes')
      await arm()
      await admin.keyboard.press('Escape')
      await button('删除').waitFor()
      assert(await first.isChecked())
      assert.equal((await removed()).length,0)
      await arm()
      await cards.nth(1).getByRole('checkbox').uncheck()
      await button('删除').waitFor()
      await cards.nth(1).getByRole('checkbox').check()
      await admin.setViewportSize({width:390,height:844})
      await shot('mobile')
      await admin.setViewportSize({width:320,height:680})
      await shot('mobile-narrow')
      await arm()
      await admin.route('**/api/books/remove',r=>r.fulfill({status:503}),{times:1})
      await button('确认删除').click()
      await admin.getByRole('status').filter({hasText:'无法处理所选漫画'}).waitFor()
      assert.equal((await removed()).length,0)
      await arm()
      await button('确认删除').click()
      await admin.getByText((before.length-2)+' 本书',{exact:true}).waitFor()
      assert.equal((await removed()).length,2)
      await admin.goto(base+'/#/manage/libraries')
      await admin.locator('.lib-checkbox').first().check()
      await button('已移出').click()
      for (let i=0;i<2;i++) await dialog.getByRole('button',{name:'恢复',exact:true}).first().click()
      await dialog.getByText('暂无已移出的漫画').waitFor()
      await admin.keyboard.press('Escape')
      assert.equal((await removed()).length,0)
      await admin.setViewportSize({width:1280,height:800})
      await admin.goto(base+'/#/library/'+library)
      const atlas = admin.getByRole('checkbox',{name:'选择 Atlas',exact:true})
      await atlas.check()
      await admin.getByRole('checkbox',{name:'选择 星图选集',exact:true}).check()
      await shot('series')
      await arm()
      await shot('confirm')
      await admin.locator('h1').first().click()
      await button('删除').waitFor()
      await button('取消选择').click()
      await admin.goto(base+'/#/search?q=Atlas')
      await atlas.check()
      await arm()
      await admin.route('**/api/books/remove',r=>r.fulfill({status:409}),{times:1})
      await button('确认删除').click()
      await admin.getByRole('status').filter({hasText:'所选漫画已变化'}).waitFor()
      assert.equal((await removed()).length,0)
      await arm()
      await button('确认删除').click()
      await atlas.waitFor({state:'detached'})
      assert.equal((await removed()).length,2)
      assert(fs.existsSync(path.join(libraryPath,'Atlas','01.cbz')))
      await admin.emulateMedia({colorScheme:'light'})
      await admin.getByRole('region',{name:'卷册'}).getByRole('link',{name:/Moon Atlas/}).click()
      await button('删除漫画').waitFor()
      await shot('detail')
      await arm('删除漫画')
      await button('确认删除').click()
      await admin.waitForURL(url=>url.hash.startsWith('#/search'))
      await admin.getByText('没有找到匹配结果').waitFor()
      assert.equal((await removed()).length,3)
      const moonID = before.find(b=>b.title==='Moon Atlas').id
      const restoreMoon = async () => assert((await admin.request.post(base+'/api/books/'+moonID+'/restore')).ok())
      const browse = base+'/#/library/'+library
      const moonSeries = browse+'/series/'+encodeURIComponent('星图选集')
      await restoreMoon()
      const credentials = {email:'selection@example.test',password:'reader-check'}
      assert((await admin.request.post(base+'/api/users',{data:credentials})).ok())
      const reader = await browser.newPage()
      try {
        reader.setDefaultTimeout(5000)
        assert((await reader.request.post(base+'/api/login',{data:credentials})).ok())
        await skipGuide(reader,base)
        await reader.goto(moonSeries)
        await reader.locator('.volume-card input').check()
        await reader.getByRole('group',{name:'批量操作'}).waitFor()
        assert.equal(await reader.getByRole('button',{name:/删除/}).count(),0)
        await reader.locator('.volume-card a').click()
        await reader.getByRole('button',{name:'加入书单'}).waitFor()
        assert.equal(await reader.getByRole('button',{name:'删除漫画'}).count(),0)
      } finally { await reader.close() }
      await admin.goto(moonSeries)
      await admin.setViewportSize({width:320,height:680})
      await arm('删除系列')
      await button('删除系列').waitFor({timeout:7000})
      assert.equal((await removed()).length,2)
      await first.check()
      await arm()
      await button('确认删除').click()
      await admin.waitForURL(browse)
      await restoreMoon()
      await admin.goto(moonSeries)
      await cards.first().getByRole('link').click()
      await arm('删除漫画')
      await button('确认删除').click()
      await admin.waitForURL(browse)
      assert.equal((await removed()).length,3)
      console.log('通过：管理员批量移出、取消、重试、恢复、系列与末卷回跳，普通读者无删除入口。')
      return
    }
    if (process.argv.includes('--personal-lists')) {
      const credentials = {email:'lists@example.test',password:'reader-check'}
      assert((await admin.request.post(base+'/api/users',{data:credentials})).ok())
      const reader=await browser.newPage({viewport:{width:375,height:750}})
      const dir=process.env.HAMANGO_CHECK_SCREENSHOTS
      const shot=async (page,name)=>{
        assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth), name+' overflow')
        if(dir) {
          await page.evaluate(()=>Promise.allSettled(document.getAnimations().filter(a=>a.effect?.getComputedTiming().iterations!==Infinity).map(a=>a.finished)))
          await page.screenshot({path:path.join(dir,name+'.png')})
        }
      }
      const btn=(page,name)=>page.getByRole('button',{name,exact:true})
      const dialog=reader.getByRole('dialog')
      try {
        reader.setDefaultTimeout(5000)
        admin.setDefaultTimeout(5000)
        assert((await reader.request.post(base+'/api/login',{data:credentials})).ok())
        await skipGuide(reader,base)
        const sidebar=admin.getByRole('navigation',{name:'主导航'})
        const personal=sidebar.locator('.nav-group').filter({has:admin.getByRole('link',{name:'系列合集'})})
        await personal.getByRole('link',{name:'我的书单'}).click()
        await admin.getByRole('heading',{name:'创建你的第一份书单'}).waitFor()
        await shot(admin,'empty')
        const books=await fixtureBooks(reader,base)
        const moon=books.find(b=>b.title==='Moon Atlas')
        await reader.goto(base+'/#/book/'+moon.id)
        await btn(reader,'加入书单').click()
        await dialog.getByLabel('书单名称').fill('周末的小冒险')
        const share=dialog.getByRole('switch')
        assert.equal(await share.getAttribute('aria-checked'),'false')
        await shot(reader,'create')
        await btn(dialog,'创建并加入').click()
        await dialog.waitFor({state:'hidden'})
        await reader.getByRole('status').filter({hasText:'已加入「周末的小冒险」'}).waitFor()
        await btn(reader,'切换侧边栏').click()
        await reader.getByRole('navigation',{name:'主导航'}).getByRole('link',{name:'我的书单'}).click()
        const listing=reader.getByRole('link',{name:'周末的小冒险 · 1 本书'})
        await listing.waitFor()
        await listing.locator('img').evaluate(img=>img.decode())
        await shot(reader,'mine')
        await listing.click()
        await btn(reader,'添加漫画').click()
        await dialog.locator('.choice').filter({hasText:'Fern Valley'}).getByRole('checkbox').check()
        assert.equal(await dialog.locator('.choice').filter({hasText:'Moon Atlas'}).count(),0)
        await shot(reader,'picker')
        await btn(dialog,'加入书单').click()
        const entries=reader.locator('ol.lists li')
        await entries.nth(1).waitFor()
        await btn(entries.nth(1),'上移').click()
        await entries.first().getByText('Fern Valley',{exact:true}).waitFor()
        await shot(reader,'members')
        const url=reader.url()
        await btn(entries.nth(1),'移出书单').click()
        await entries.nth(1).waitFor({state:'detached'})
        assert.equal(await entries.count(),1)
        await admin.goto(url)
        await admin.getByText(/书单不存在/).waitFor()
        await btn(reader,'书单设置').click()
        await share.click()
        await btn(dialog,'保存').click()
        await dialog.waitFor({state:'hidden'})
        await btn(reader,'添加漫画').click()
        await dialog.locator('.choice').filter({hasText:'Moon Atlas'}).getByRole('checkbox').check()
        await btn(dialog,'加入书单').click()
        await entries.nth(1).waitFor()
        await admin.goto(base+'/#/shared-lists')
        await admin.getByRole('link',{name:/他人公开/}).click()
        await admin.locator('.entry img').evaluate(img=>img.decode())
        await shot(admin,'public')
        await admin.locator('.entry').click()
        await admin.locator('ol.lists li').nth(1).waitFor()
        assert.equal(await btn(admin,'书单设置').count(),0)
        assert.equal(await btn(admin,'添加漫画').count(),0)
        await reader.emulateMedia({colorScheme:'dark'})
        await btn(reader,'书单设置').click()
        await share.click()
        await btn(dialog,'保存').click()
        await dialog.waitFor({state:'hidden'})
        await admin.reload()
        await admin.getByText(/书单不存在/).waitFor()
        await reader.goto(base+'/#/library')
        const checks=reader.locator('.volume-card .cover-select input')
        await checks.first().check()
        await checks.nth(1).check()
        await btn(reader,'加入书单').click()
        await dialog.getByRole('button',{name:/周末的小冒险/}).click()
        await dialog.waitFor({state:'hidden'})
        await reader.goto(url)
        await entries.first().waitFor()
        await btn(reader,'书单设置').click()
        await btn(dialog,'删除书单').waitFor()
        await shot(reader,'settings')
        await btn(dialog,'删除书单').click()
        await btn(dialog,'确认删除').click()
        await reader.getByRole('heading',{name:'创建你的第一份书单'}).waitFor()
      } finally { await reader.context().close() }
      return
    }
    if (process.argv.includes('--comic-name')) {
      admin.setDefaultTimeout(5000)
      await admin.locator('main .card').first().waitFor()
      await verifyDashboardRename(admin, base)
      const book = (await fixtureBooks(admin,base)).find(b=>b.title==='Moon Atlas')
      await admin.goto(base+'/#/book/'+book.id)
      const edit = async () => {
        await admin.getByRole('button',{name:'编辑元数据与封面'}).click()
        await admin.getByRole('button',{name:'编辑元数据',exact:true}).click()
      }
      const save = async name => {
        await admin.getByRole('button',{name:'保存元数据'}).click()
        await admin.locator('#volume-title').filter({hasText:name}).waitFor()
      }
      await edit()
      const title=admin.getByRole('textbox',{name:'漫画名',exact:true})
      assert.equal(await title.inputValue(),'Moon Atlas')
      await title.fill('')
      await save('007')
      await edit()
      await admin.getByRole('button',{name:'恢复原名'}).click()
      await save('Moon Atlas')
      return
    }
    if (process.argv.includes('--appearance')) {
      admin.setDefaultTimeout(5000)
      await admin.emulateMedia({colorScheme:'light'})
      const side = admin.locator('.sidebar')
      const split = side.getByRole('separator',{name:'调整侧边栏宽度'})
      const width = () => side.evaluate(el => el.offsetWidth)
      const scheme = () => admin.evaluate(() => getComputedStyle(document.body).backgroundColor)
      await split.waitFor()
      const shot = async name => {
        const dir = process.env.HAMANGO_CHECK_SCREENSHOTS
        if (!dir) return
        fs.mkdirSync(dir,{recursive:true})
        await admin.screenshot({path:path.join(dir,name+'.png')})
      }
      await admin.locator('.shelf-sort').click()
      await admin.getByRole('button',{name:'入库时间降序'}).click()
      await admin.locator('.sort-note').first().waitFor()
      assert((await admin.locator('.sort-note').allTextContents()).every(text => /^入库 \d{4}-/.test(text)))
      await shot('light')
      const logo = side.locator('.brand-logo')
      assert(await logo.evaluate(async img => {
        await img.decode()
        const ctx = document.createElement('canvas').getContext('2d')
        ctx.drawImage(img,0,0,100,100)
        const alpha = (x,y) => ctx.getImageData(x,y,1,1).data[3]
        return !alpha(50,4) && !alpha(6,38) && alpha(50,45) === 255
      }), '标识应为透明底')
      const light = await scheme()
      const rect = await split.boundingBox()
      await admin.mouse.move(rect.x + rect.width/2,250)
      await admin.mouse.down()
      await admin.mouse.move(rect.x + rect.width/2 + 80,250,{steps:8})
      await admin.mouse.up()
      assert.equal(await width(),328)
      await split.press('ArrowLeft')
      await admin.waitForFunction(() => document.querySelector('.sidebar').offsetWidth === 320)
      await admin.emulateMedia({colorScheme:'dark'})
      await admin.waitForFunction(() => document.querySelector('.switch .night'))
      const dark = await scheme()
      assert.notEqual(light,dark)
      await admin.evaluate(() => Promise.all(document.getAnimations().filter(a=>a instanceof CSSTransition).map(a=>a.finished.catch(()=>{}))))
      await shot('dark')
      await side.getByRole('button',{name:/切换到亮色/}).click()
      await admin.waitForFunction(() => document.documentElement.dataset.theme === 'light')
      if (await admin.evaluate(() => !!document.startViewTransition)) {
        await admin.waitForFunction(() => document.getAnimations().some(a =>
          a.effect?.pseudoElement === '::view-transition-new(root)' && a.currentTime >= 70 && a.effect.getKeyframes().some(k=>k.clipPath)))
        await shot('reveal')
      }
      assert.equal(await scheme(),light)
      await admin.reload()
      await split.waitFor()
      await admin.waitForFunction(() => document.querySelector('.sidebar').offsetWidth === 320)
      assert.equal(await scheme(),light)
      await split.dblclick()
      await admin.waitForFunction(() => document.querySelector('.sidebar').offsetWidth === 248)
      await split.press('Home')
      await admin.waitForFunction(() => document.querySelector('.sidebar').offsetWidth === 224)
      assert(await side.evaluate(el => el.querySelector('.brand-text').getBoundingClientRect().right <= el.querySelector('.appearance').getBoundingClientRect().left))
      await admin.emulateMedia({reducedMotion:'reduce'})
      await side.getByRole('button',{name:'主题设置'}).click()
      await admin.getByRole('button',{name:'跟随系统',exact:true}).click()
      assert.equal(await scheme(),dark)
      await admin.setViewportSize({width:390,height:820})
      await admin.locator('.topbar .switch').click()
      await shot('mobile')
      assert.equal(await scheme(),light)
      assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      return
    }
    if (process.argv.includes('--admin-navigation')) {
      admin.setDefaultTimeout(5000)
      await admin.locator('main .card').first().waitFor()
      await admin.goto(base + '/#/manage/libraries')
      const selectAll = admin.locator('.select-all-toggle input')
      for (const width of [1487, 390, 320]) {
        await admin.setViewportSize({width,height:810})
        await selectAll.waitFor()
        const before = await selectAll.boundingBox()
        await selectAll.focus()
        await selectAll.press('Space')
        await admin.getByText(/已选 1 个书库/).waitFor()
        const after = await selectAll.boundingBox()
        assert.deepEqual(after, before, '全选书库时复选框移动')
        assert(await selectAll.evaluate(input=>document.activeElement===input))
        await selectAll.press('Space')
        await admin.getByText('1 个书库',{exact:true}).waitFor()
      }
      await admin.goto(base + '/#/favorites')
      await admin.locator('.personal-heading .shelf-count').waitFor()
      for (const width of [1487,768,390,320]) {
        await admin.setViewportSize({width,height:810})
        const edges=await admin.locator('.personal-heading').evaluate(row=>
          ['h1','.shelf-count','.types'].map(s=>row.querySelector(s).getBoundingClientRect().bottom))
        assert(Math.max(...edges)-Math.min(...edges)<2, '收藏类型和计数应与标题底部对齐 '+width+' '+edges)
        assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
      }
      await verifyCollectionPager(admin, base)
      await admin.route('**/api/work-series/aLong?*', r => r.fulfill({json:{
        id:'aLong', name:'很长的合集标题'.repeat(6), items:[], total:4, editions:6
      }}))
      await admin.goto(base+'/#/collections/aLong')
      const collection = admin.locator('.collection-header .catalog-heading')
      await collection.getByText('4 种 · 6 本').waitFor()
      for (const width of [1487,910,768,390,320]) {
        await admin.setViewportSize({width,height:810})
        const edges = await collection.evaluate(row =>
          ['h1','.shelf-count'].map(s => row.querySelector(s).getBoundingClientRect().bottom))
        assert(Math.abs(edges[0]-edges[1])<2, '长合集名与数量应底部对齐 '+width+' '+edges)
        assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
      }
      execFileSync('python3',['-c',`
import sqlite3,sys
with sqlite3.connect(sys.argv[1]) as db:
    db.executemany("INSERT INTO scan_jobs(state,started,finished) VALUES ('done',1,2)", [()] * 501)
`,path.join(temp,'reader.sqlite')])
      await admin.setViewportSize({width:1487,height:810})
      await admin.goto(base+'/#/tasks')
      const total=await admin.locator('.tasks-count').filter({hasText:'条任务记录'}).innerText()
      assert.match(total,/共 502 条/)
      let taskPolls = 0
      admin.on('request',r=>{ if (r.url().startsWith(base+'/api/tasks')) taskPolls++ })
      await admin.evaluate(()=>{
        Object.defineProperty(document,'hidden',{value:true,configurable:true})
        document.dispatchEvent(new Event('visibilitychange'))
      })
      await delay(2200)
      assert.equal(taskPolls,0,'任务页在后台仍在刷新')
      const visibleRefresh=admin.waitForResponse(r=>r.url()===base+'/api/tasks/status')
      await admin.evaluate(()=>{
        delete document.hidden
        document.dispatchEvent(new Event('visibilitychange'))
      })
      await visibleRefresh
      assert.equal(taskPolls,1,'恢复可见时未变的任务只读最新状态')
      const rows=admin.locator('.task-row')
      assert.equal(await admin.locator('.catalog-pagination').count(),0,'任务列表不应分页')
      assert.equal(await rows.count(),50)
      const older=[]
      admin.on('request', r=>{ if(r.url().startsWith(base+'/api/tasks?')) older.push(r.url()) })
      await admin.route('**/api/tasks?before=453', r=>r.fulfill({status:503}), {times:1})
      await rows.last().scrollIntoViewIfNeeded()
      await admin.getByText('无法加载更早的任务').waitFor()
      assert.equal(await rows.count(),50)
      await admin.getByRole('button',{name:'重新加载'}).click()
      await rows.nth(99).waitFor()
      assert.equal(older.length,2)
      await admin.getByRole('button',{name:'扫描全部书库',exact:true}).click()
      await admin.getByRole('button',{name:'确认扫描',exact:true}).click()
      await admin.locator('.task-id').filter({hasText:/^#503$/}).waitFor({timeout:4500})
      assert.equal(await rows.count(),101,'刷新最新任务时保留已读历史')
      await admin.setViewportSize({width:320,height:720})
      for(let i=101;i<503;i+=50) {
        await rows.last().scrollIntoViewIfNeeded()
        await rows.nth(i).waitFor()
      }
      const ids=await admin.locator('.task-id').allTextContents()
      assert.deepEqual(ids,Array.from({length:503},(_,i)=>'#'+(503-i)))
      await rows.last().scrollIntoViewIfNeeded()
      assert.equal(older.length,11,'到底后应停止加载')
      assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
      await admin.route('**/api/tasks/status', r=>r.fulfill({status:403}), {times:1})
      await admin.evaluate(()=>document.dispatchEvent(new Event('visibilitychange')))
      await admin.locator('.tasks-page [role="alert"]').waitFor()
      assert.equal(await rows.count(),0,'失去管理员权限后清空已加载的任务')
      return
    }
    if (process.argv.includes('--server-dashboard')) {
      admin.setDefaultTimeout(5000)
      await admin.setViewportSize({width:1327,height:810})
      await admin.locator('main .card').first().waitFor()
      await admin.getByRole('link', {name:'服务器看板'}).click()
      const board = admin.locator('main')
      const refresh = board.getByRole('button',{name:'刷新看板',exact:true})
      const library = board.getByRole('link',{name:/我的书库/})
      await library.waitFor()
      await board.getByRole('button',{name:'暂停自动刷新'}).click()
      await library.getByText(libraryPath,{exact:true}).waitFor()
      await board.getByRole('heading',{name:/书库分布/}).getByRole('link').click()
      await admin.waitForURL('**/#/manage/libraries')
      await admin.goBack()
      await library.waitFor()
      await board.getByRole('button',{name:'暂停自动刷新'}).click()
      await board.getByRole('img',{name:/占用合计/}).waitFor()
      assert.equal(await board.getByRole('group',{name:'书库统计指标'}).count(),0,'环图固定按占用统计')
      assert.match(await library.innerText(),/5 本 · 1 个系列/)
      await admin.route('**/api/admin/dashboard', async route => {
        const response = await route.fetch()
        const snapshot = await response.json()
        snapshot.process.samples = []
        snapshot.process.memory = {source:'unavailable'}
        snapshot.process.heapBytes = 8192
        snapshot.indexes = {catalogBytes:1024,tagBytes:512,recommendationBytes:512}
        snapshot.memoryCache = {cardBytes:512,pageBytes:256,archiveBytes:256}
        snapshot.libraries[0].path = '/books/'+ '目录'.repeat(50)
        snapshot.libraries.push({...snapshot.libraries[0],id:'shortlib',name:'短路径',path:'/books'})
        const midnight = new Date(2026,11,18).getTime()
        snapshot.traffic.ended = midnight + 3000
        snapshot.traffic.minutes = [{started:midnight-5000,count:210,failed:2}]
        snapshot.traffic.routes = Array.from({length:20},(_,i)=>({
          route:'GET /api/widgets/'+String(i).padStart(2,'0'),count:i+1,avgMs:20-i,maxMs:i===9?900:500,
          p95Ms:i===12?150:25,p99Ms:i===14?450:200,latencySamples:i===0?0:i===8?5:i+1,
          canceledSamples:i===8?4:0,slowCanceled:i===8?1:0,
          bytes:1000+i,slow:i===4?2:i===8?1:0,failed:i===6?2:0,rejected:i===7?3:0,canceled:i===8?4:0
        }))
        Object.assign(snapshot.traffic.routes[4], {latencySamples:4,canceled:1,canceledSamples:1,slowCanceled:1})
        Object.assign(snapshot.traffic.routes[2], {latencySamples:1,slow:2,canceled:2,canceledSamples:1,slowCanceled:1})
        Object.assign(snapshot.traffic.routes[3], {latencySamples:0,slow:1,canceled:1})
        snapshot.tasks = [
          {id:42, state:'running', started:snapshot.updated-1000, finished:0, issues:0,
            progress:{libraryName:'分库乙',phase:'archives',processed:2,total:11}},
          {id:43, libraryName:'汇编本', state:'done', started:snapshot.updated-2000,
            finished:snapshot.updated-1796, issues:0}
        ]
        await route.fulfill({response,json:snapshot})
      }, {times:1})
      await board.getByRole('button',{name:'开启自动刷新'}).click()
      await board.getByText('分库乙 · 归档 2/11').waitFor()
      await board.getByText('正在采样…').first().waitFor()
      await board.getByRole('button',{name:'暂停自动刷新'}).click()
      const heap = board.locator('.heap')
      assert.equal(await heap.locator('summary').count(),0)
      assert.match(await heap.innerText(),/Go 堆\s*8.0 KiB\s*索引.*\s*2.0 KiB\s*25%\s*缓存.*\s*1.0 KiB\s*12.5%/)
      const longPath = library.locator('.path')
      const shortPath = board.getByRole('link',{name:/短路径/}).locator('.path')
      const sameLine = async (first, second) => {
        const [a,b] = await Promise.all([first.boundingBox(), second.boundingBox()])
        return a && b && Math.abs(a.y+a.height/2-b.y-b.height/2) < 4
      }
      const finishedTask = board.locator('li').filter({hasText:'汇编本 · 增量扫描'})
      assert(await sameLine(finishedTask.locator('strong'),finishedTask.locator('time')),'任务标题与时间应同排')
      assert(await sameLine(finishedTask.locator('strong'),finishedTask.getByText('204 ms',{exact:true})),'任务标题与耗时应同排')
      assert(await sameLine(finishedTask.locator('strong'),finishedTask.getByText('已完成',{exact:true})),'任务标题与状态应同排')
      assert(await sameLine(library.locator('strong'),longPath),'书库路径应紧跟库名同排')
      assert.match(await longPath.getAttribute('title'),/^\/books\/目录/,'完整长路径应可查')
      const offset = el => el.firstElementChild.getBoundingClientRect().left - el.getBoundingClientRect().left
      assert(await longPath.evaluate(el=>el.scrollWidth>el.clientWidth && el.clientHeight<25),'长路径应限制在一行内')
      await admin.waitForFunction(el=>el.firstElementChild.getBoundingClientRect().left < el.getBoundingClientRect().left-3,
        await longPath.elementHandle())
      assert.equal(await shortPath.evaluate(offset),0,'短路径保持静止')
      await admin.emulateMedia({reducedMotion:'reduce'})
      assert.equal(await longPath.evaluate(offset),0,'减少动态效果时保留路径开头')
      await admin.emulateMedia({reducedMotion:'no-preference'})
      const table = board.getByRole('table',{name:'接口明细'})
      const firstRoute = table.locator('tbody tr').first().locator('code')
      assert.equal(await table.locator('tbody tr').count(),20)
      assert.equal(await table.locator('tbody button').count(),0,'接口详情直接显示，不应有展开按钮')
      for (const width of [1487,1327]) {
        await admin.setViewportSize({width,height:810})
        const tasks=await board.locator('.panel.tasks').boundingBox()
        const traffic=await board.locator('.panel.traffic').boundingBox()
        assert(Math.abs(tasks.y-traffic.y)<2 && tasks.x+tasks.width<=traffic.x,'宽屏任务与接口应并排')
        assert(await table.evaluate(t=>t.scrollWidth<=t.parentElement.clientWidth+1),'桌面接口全部列应直接可见')
      }
      assert.equal(await table.locator('thead th').count(),4)
      assert.equal(await table.locator('tbody tr').first().locator('td').count(),4)
      assert.match(await table.locator('tbody tr').first().innerText(),/500 ms/)
      assert(await table.evaluate(t=>t.scrollWidth<=t.parentElement.clientWidth+1),'桌面接口全部列应直接可见')
      assert.match(await firstRoute.innerText(),/19$/)
      await board.getByText(/12\/17 23:59:55.*12\/18 00:00:03/).waitFor()
      assert(await table.evaluate(t=>t.parentElement.scrollHeight>t.parentElement.clientHeight),'接口应在卡片内滚动')
      const canceledSlow = await table.locator('tbody tr').filter({hasText:'widgets/08'}).innerText()
      assert.match(canceledSlow,/慢请求 1（已取消）/)
      assert.match(canceledSlow,/取消 4/)
      assert.match(await table.locator('tbody tr').filter({hasText:'widgets/04'}).innerText(),/慢请求 2（其中 1 次已取消）/)
      assert.match(await table.locator('tbody tr').filter({hasText:'widgets/02'}).innerText(),/慢请求 2（其中至少 1 次已取消）/)
      assert.doesNotMatch(await table.locator('tbody tr').filter({hasText:'widgets/03'}).innerText(),/已取消/)
      assert.match(await table.locator('tbody tr').filter({hasText:'widgets/00'}).innerText(),/—/)
      for (const [label,first] of [['请求','00'],['平均耗时','00'],['最长耗时','09'],['P95','12'],['P99','14'],['失败','06'],['慢请求','04'],['拒绝','07'],['取消','08'],['响应流量','19'],['接口','00']]) {
        await board.locator('.traffic').getByRole('button',{name:label,exact:true}).click()
        assert((await firstRoute.innerText()).endsWith(first),label+' 排序')
      }
      await table.getByRole('button',{name:'平均耗时',exact:true}).press('Enter')
      await table.getByRole('button',{name:'平均耗时',exact:true}).press('Enter')
      assert.match(await firstRoute.innerText(),/19$/)
      const screenshots = process.env.HAMANGO_CHECK_SCREENSHOTS
      if (screenshots) {
        fs.mkdirSync(screenshots,{recursive:true})
        await admin.evaluate(()=>scrollTo(0,0))
        await admin.screenshot({path:path.join(screenshots,'dashboard-desktop.png'),fullPage:true})
      }
      await admin.setViewportSize({width:320,height:810})
      assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'窄屏长路径与接口表横向溢出')
      assert(await sameLine(finishedTask.locator('strong'),finishedTask.locator('time')),'窄屏任务标题与时间应同排')
      assert(await finishedTask.getByText('204 ms',{exact:true}).evaluate(el=>el.scrollWidth<=el.clientWidth),'窄屏任务耗时应完整可见')
      assert(await sameLine(library.locator('strong'),longPath),'窄屏书库路径应紧跟库名同排')
      assert(await library.locator('strong').evaluate(el=>el.scrollWidth<=el.clientWidth),'窄屏普通库名应完整可见')
      if (screenshots) {
        await admin.evaluate(()=>scrollTo(0,0))
        await admin.screenshot({path:path.join(screenshots,'dashboard-mobile.png'),fullPage:true})
      }
      assert(await table.evaluate(t=>t.parentElement.scrollWidth<=t.parentElement.clientWidth+1),'窄屏接口指标应直接可读')
      await admin.setViewportSize({width:1327,height:810})
      await admin.route('**/api/admin/dashboard',r=>r.fulfill({status:503}),{times:1})
      await refresh.click()
      await board.getByRole('alert').waitFor()
      assert(await library.isVisible(), '刷新失败时保留上次数据')
      await refresh.click()
      await board.getByRole('alert').waitFor({state:'detached'})
      const extraPath = path.join(temp, 'dashboard-extra')
      fs.mkdirSync(extraPath)
      assert((await admin.request.post(base+'/api/libraries',{data:{name:'新增空库',path:extraPath}})).ok())
      await refresh.click()
      await board.getByRole('link',{name:/新增空库/}).waitFor()
      await admin.locator('aside').getByRole('link',{name:'新增空库'}).waitFor()
      for (const width of [1327, 940, 768, 390, 320]) {
        await admin.setViewportSize({width,height:810})
        assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth), '看板横向溢出 '+width)
      }
      const period=board.getByLabel('接口统计时段')
      await period.selectOption('24h')
      await board.getByText(/本小时.*小时峰值/).waitFor()
      assert.equal(await board.locator('.traffic .bars > div').count(),24)
      await period.selectOption('day')
      const date=board.getByLabel('接口统计日期')
      await date.waitFor()
      assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'窄屏历史日期选择溢出')
      await date.fill(await date.getAttribute('min'))
      await board.getByText('暂无接口请求').waitFor()
      await period.selectOption('30m')
      await board.getByText(/本分钟.*分钟峰值/).waitFor()
      assert.equal(await board.locator('.traffic .bars > div').count(),30)
      await board.getByRole('heading',{name:/后台任务/}).getByRole('link').click()
      await admin.waitForURL('**/#/tasks')
      await admin.goBack()
      await library.waitFor()
      await admin.route('**/api/admin/dashboard',r=>r.fulfill({status:403}),{times:1})
      await refresh.click()
      await board.getByRole('alert').waitFor()
      assert.equal(await library.count(),0,'失去权限后清空看板')
      return
    }
    if (process.argv.includes('--api-center')) {
      admin.setDefaultTimeout(4500)
      await admin.locator('main .card').first().waitFor()
      const guest = await browser.newPage()
      guest.setDefaultTimeout(4500)
      const apiLoads = []
      guest.on('request', request => {
        const {pathname} = new URL(request.url())
        if (pathname.startsWith('/api/')) apiLoads.push(pathname)
      })
      const publicPage = await guest.goto(base+'/api/docs')
      assert.equal(publicPage.status(),200)
      assert.match(publicPage.headers()['content-type'],/^text\/html/)
      await guest.getByRole('heading',{level:1,name:/API 文档/}).waitFor()
      const publicSearch = guest.getByRole('searchbox',{name:'搜索接口'})
      await publicSearch.fill('GET 推荐')
      await guest.getByRole('button',{name:/推荐相关漫画/}).click()
      assert.match(await guest.locator('.example pre').innerText(),/X-API-Key/)
      await publicSearch.fill('PUT weekdays')
      await guest.getByRole('button',{name:/设置全局定时扫描计划/}).click()
      await guest.getByText(/1 周一至 7 周日/).waitFor()
      await publicSearch.fill('/api/openapi.json')
      assert.doesNotMatch(await guest.locator('.example pre').innerText(),/HAMANGO_API_KEY|HAMANGO_SESSION/)
      assert.deepEqual(apiLoads,['/api/docs','/api/openapi.json'])
      assert.equal((await guest.request.get(base+'/api/me/api-keys')).status(),401)
      assert.equal((await guest.request.get(base+'/api/books')).status(),401)
      await guest.setViewportSize({width:320,height:660})
      assert(await guest.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
      await guest.close()
      await admin.route('**/api/openapi.json', r=>r.fulfill({status:503}), {times:1})
      await admin.goto(base+'/#/account/api-keys')
      await admin.getByRole('heading',{name:'API 文档'}).waitFor()
      await admin.getByRole('button',{name:'重试加载文档'}).click()
      const search = admin.getByRole('searchbox',{name:'搜索接口'})
      await search.waitFor()
      const docs = admin.locator('.api-docs')
      const sample = docs.locator('.example pre')
      const responseExample = docs.locator('.response-sample')
      assert.equal(JSON.parse(await responseExample.innerText())[0].id.length,8)
      const downloadPromise = admin.waitForEvent('download')
      await docs.getByRole('link',{name:'下载 OpenAPI'}).click()
      const download = await downloadPromise
      assert.equal(download.suggestedFilename(),'hamango-openapi.json')
      const downloaded = JSON.parse(fs.readFileSync(await download.path(),'utf8'))
      assert(downloaded.paths['/api/books/{id}/pages'].get)
      const sources = downloaded.paths['/api/books'].get.parameters.find(p=>p.name==='source')
      assert.equal(sources.schema.maxItems,24)
      assert(downloaded.paths['/api/library/scan'].post.parameters.some(p=>p.name==='directory'))
      for (const method of ['put','patch']) {
        const schema = downloaded.paths['/api/books/{id}/metadata'][method].requestBody.content['application/json'].schema
        assert.equal(schema.properties.releaseDate.nullable,true)
      }
      await search.fill('releaseDate')
      await docs.getByRole('button',{name:/修改指定元数据/}).click()
      assert.match(await sample.innerText(),/"releaseDate":"\d{4}-\d{2}-\d{2}"/)
      await search.fill('')
      await docs.getByRole('button',{name:/列出可读书库/}).click()
      await admin.evaluate(()=>Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async text=>window.copiedExample=text}}))
      assert.equal(await docs.getByRole('link',{name:'独立文档'}).getAttribute('href'),'/api/docs')
      await docs.getByRole('button',{name:'复制 OpenAPI 地址'}).click()
      assert.equal(await admin.evaluate(()=>window.copiedExample),base+'/api/openapi.json')
      const checkLayout = async () => assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
      await search.fill('GET 推荐')
      await docs.getByRole('button',{name:/推荐相关漫画/}).click()
      assert.match(await sample.innerText(),/recommendations/)
      await search.fill('GET '+base+'/api/books/sample-book/pages/17?thumbnail=1')
      assert.equal(await docs.locator('.operation-list button').count(),1)
      assert.match(await sample.innerText(),/pages\/1/)
      await search.fill('POST /api/books/{id}/ad-pages')
      await docs.getByText('没有匹配的接口').waitFor()
      await docs.getByRole('button',{name:'清除筛选'}).click()
      await docs.getByLabel('接口分组').selectOption({label:'我的阅读'})
      await search.fill('收藏')
      assert((await docs.locator('.operation-list button').count())>1)
      await docs.getByLabel('接口分组').selectOption('')
      await search.fill('get /api/libraries')
      await docs.getByRole('button',{name:/列出可读书库/}).click()
      const command = await sample.innerText()
      assert(command.includes('$HAMANGO_API_KEY') && command.includes(base+'/api/libraries'))
      await docs.getByRole('button',{name:'复制 cURL'}).click()
      assert.equal(await admin.evaluate(()=>window.copiedExample),command)
      const name=admin.getByLabel('密钥名称')
      await name.fill('Desktop client')
      await admin.getByRole('button',{name:'创建密钥'}).click()
      const field=admin.getByLabel('新密钥（仅显示一次）')
      const token=await field.inputValue()
      assert(!JSON.stringify(await admin.context().storageState()).includes(token))
      assert(!(await docs.innerText()).includes(token))
      const headers={'X-API-Key':token}
      const run=async path=>fetch(base+path,{headers})
      assert.equal((await run('/api/me/api-keys')).status,401)
      assert.equal((await run('/api/tasks')).status,200)
      const spec=await (await run('/api/openapi.json')).json()
      assert(!JSON.stringify(spec).includes(token))
      assert(Object.keys(spec.paths).length>50)
      const libraries=await (await run('/api/libraries')).json()
      assert.equal(libraries.length,1)
      assert.deepEqual(Object.keys(libraries[0]).sort(),Object.keys(JSON.parse(await responseExample.innerText())[0]).sort())
      const {items}=await (await run('/api/books?q=Amber')).json()
      assert.equal(items.length,1)
      const pages=await (await run('/api/books/'+items[0].id+'/pages')).json()
      assert.equal((await run(pages.items[0].thumbnail)).status,200)
      const compare=spec.paths['/api/books/{id}/similarity'].get
      assert(compare.parameters.some(p=>p.name==='other' && p.required))
      const other=(await fixtureBooks(admin,base)).find(b=>b.id!==items[0].id && b.source.endsWith('.cbz'))
      const comparison=await run('/api/books/'+items[0].id+'/similarity?other='+other.id)
      assert.equal(comparison.status,200)
      const pairs=await comparison.json()
      assert.equal(pairs.left.id,items[0].id)
      assert.equal(pairs.right.id,other.id)
      assert.equal(pairs.matches.length,pairs.matched)
      assert.deepEqual([...pairs.left.failed,...pairs.right.failed],[])
      await admin.getByRole('button',{name:'已保存'}).click()
      await admin.reload()
      await admin.getByText('Desktop client',{exact:true}).waitFor()
      assert.equal(await field.count(),0)
      const activity = admin.locator('.key-list details')
      await activity.locator('summary').click()
      assert.match(await activity.innerText(), /GET \/api\/books\/\{id\}\/pages\/\{page\}/)
      assert(!(await activity.innerText()).includes(items[0].id))
      await Promise.all(Array.from({length:51},async()=>assert.equal((await run('/api/libraries')).status,200)))
      await stop()
      await start()
      await admin.reload()
      await activity.locator('summary').click()
      await activity.getByRole('button',{name:'查看 90 天调用记录'}).click()
      const history=admin.getByRole('dialog',{name:'密钥调用记录'})
      await history.locator('.entry').first().waitFor()
      assert.equal(await history.locator('.entry').count(),50)
      assert(!(await history.innerText()).includes(token))
      await history.getByRole('button',{name:'下一页'}).click()
      await history.getByText('GET /api/tasks',{exact:true}).waitFor()
      const callsDate=history.getByLabel('调用日期')
      await callsDate.fill(await callsDate.getAttribute('min'))
      await history.getByText('所选时段暂无调用').waitFor()
      await history.getByRole('button',{name:'清除日期'}).click()
      await history.locator('.entry').first().waitFor()
      if (process.env.HAMANGO_CHECK_SCREENSHOTS) await history.screenshot({path:path.join(process.env.HAMANGO_CHECK_SCREENSHOTS,'history.png')})
      await history.getByRole('button',{name:'关闭'}).click()
      await search.fill('PUT 广告页')
      await docs.getByRole('button',{name:/更新广告页标记/}).click()
      assert.match(await sample.innerText(),/fileVersion/)
      await checkLayout()
      await admin.setViewportSize({width:320,height:660})
      await checkLayout()
      await admin.getByRole('button',{name:'撤销',exact:true}).click()
      await admin.getByRole('button',{name:'确认撤销'}).click()
      await admin.getByText('暂无密钥',{exact:true}).waitFor()
      assert.equal((await run('/api/books')).status,401)
      await admin.getByRole('button',{name:'调用记录',exact:true}).click()
      await history.getByText(/#.*已撤销/).first().waitFor()
      assert(await history.evaluate(el=>el.scrollWidth<=el.clientWidth),'密钥历史在窄屏横向溢出')
      if (process.env.HAMANGO_CHECK_SCREENSHOTS) await history.screenshot({path:path.join(process.env.HAMANGO_CHECK_SCREENSHOTS,'history-mobile.png')})
      await history.getByRole('button',{name:'关闭'}).click()
      const credentials={email:'reader@example.test',password:'test-reader'}
      assert((await admin.request.post(base+'/api/users',{data:credentials})).ok())
      const reader=await browser.newPage()
      reader.setDefaultTimeout(5500)
      assert((await reader.request.post(base+'/api/login',{data:credentials})).ok())
      await skipGuide(reader,base)
      await verifyReaderConnection(reader,base,credentials.email,temp)
      console.log('API center OK',Object.values(spec.paths).reduce((n,methods)=>n+Object.keys(methods).length,0),'operations')
      return
    }
    if (process.argv.includes('--ad-pages')) {
      admin.setDefaultTimeout(4500)
      await admin.locator('main .card').first().waitFor()
      const book = (await fixtureBooks(admin, base)).find(b => b.title==='Amber Coast')
      const api = base+'/api/books/'+book.id
      const path = base+'/#/book/'+book.id
      const explorer = admin.getByRole('dialog',{name:'页面缩略图'})
      const button = name => explorer.getByRole('button',{name,exact:true})
      const thumb = n => explorer.locator('.preview-grid button').nth(n-1)
      const src = n => admin.locator('.reader-stage img[src*="/pages/'+n+'?"]').first()
      const info = async () => (await admin.request.get(api)).json()
      const open = async () => {
        await admin.keyboard.press('t')
        await explorer.waitFor()
      }
      await admin.setViewportSize({width:390,height:780})
      await admin.goto(path+'/read')
      await src(1).waitFor()
      await open()
      const first = thumb(2)
      await first.scrollIntoViewIfNeeded()
      const rect = await first.boundingBox()
      await admin.mouse.move(rect.x+20,rect.y+20)
      await admin.mouse.down()
      await delay(600)
      await admin.mouse.up()
      await button('标记广告').waitFor()
      assert.equal(await first.getAttribute('aria-pressed'),'true')
      await button('取消选择').click()
      assert.equal(await explorer.getByLabel('每组数量').count(),0)
      const touch = await admin.context().newCDPSession(admin)
      await touch.send('Emulation.setTouchEmulationEnabled',{enabled:true})
      const point = await first.boundingBox()
      await touch.send('Input.dispatchTouchEvent',{type:'touchStart',touchPoints:[{x:point.x+40,y:point.y+40}]})
      await button('标记广告').waitFor()
      await touch.send('Input.dispatchTouchEvent',{type:'touchEnd',touchPoints:[]})
      await touch.send('Emulation.setTouchEmulationEnabled',{enabled:false})
      await touch.detach()
      assert.equal(await first.getAttribute('aria-pressed'),'true')
      await thumb(5).click()
      await button('选至末页').click()
      assert.equal(await explorer.locator('[aria-pressed=true].selected').count(),3)
      assert(await explorer.evaluate(el => el.scrollWidth===el.clientWidth))
      await button('标记广告').click()
      await explorer.waitFor({state:'hidden'})
      assert.deepEqual((await info()).adPages,[2,5,6])
      await admin.keyboard.press('ArrowRight')
      await src(3).waitFor()
      if (await admin.getByRole('button',{name:'显示工具栏'}).count()) await admin.keyboard.press('m')
      const selectCover = admin.getByRole('button',{name:'设为封面',exact:true})
      const chosen = admin.waitForResponse(r=>r.request().method()==='PUT' && r.url().startsWith(api+'/cover?'))
      await selectCover.click()
      const result = await chosen
      assert.equal(result.status(),204)
      assert.equal(result.request().postDataJSON(),3)
      await admin.getByText('已将第 2 页设为封面').waitFor()
      const expected = await admin.request.get(api+'/cover?page=3')
      assert(expected.ok())
      assert.deepEqual(await (await admin.request.get(api+'/cover')).body(),await expected.body())
      assert.equal((await admin.request.put(api+'/cover?exact=true&fileVersion=stale',{data:1})).status(),409)
      assert.equal((await admin.request.put(api+'/cover',{data:1})).status(),204)
      const slider = admin.getByRole('slider',{name:'页码'})
      const track = await slider.boundingBox()
      await admin.mouse.move(track.x+track.width-5,track.y+15)
      await admin.mouse.down()
      await admin.locator('.scrub-preview img[src*="/pages/4?"]').evaluate(img=>img.decode())
      await src(3).waitFor()
      await admin.keyboard.press('Escape')
      await admin.mouse.up()
      assert.equal(await slider.inputValue(),'2')
      await admin.keyboard.press('m')
      const saved = admin.waitForResponse(r=>r.request().method()==='PUT' && r.url().includes('/progress') && JSON.parse(r.request().postData()).page===4)
      await admin.keyboard.press('End')
      await saved
      await admin.goto(path)
      await admin.locator('.book-cover-frame .read-badge').waitFor()
      await admin.locator('.preview-rows img').first().waitFor()
      assert.deepEqual(await admin.locator('.preview-rows img').evaluateAll(els=>els.map(e=>Number(e.src.match(/pages\/(\d+)/)[1]))),[1,3,4])
      await admin.locator('.preview-rows button').nth(1).click()
      await src(3).waitFor()
      await admin.keyboard.press('s')
      await admin.getByRole('combobox',{name:'页面布局'}).selectOption('paired')
      await admin.keyboard.press('Escape')
      await src(1).waitFor()
      await src(3).waitFor()
      await admin.keyboard.press('s')
      await admin.getByRole('combobox',{name:'阅读方向'}).selectOption('webtoon')
      await admin.keyboard.press('Escape')
      await admin.locator('.webtoon .strip-page').first().waitFor()
      assert.equal(await admin.locator('.webtoon .strip-page').count(),3)
      await open()
      await button('显示广告页').click()
      assert.equal(await explorer.locator('.preview-grid button').count(),6)
      await button('选择页面').click()
      await thumb(5).click()
      await button('恢复正文').click()
      await explorer.waitFor({state:'hidden'})
      assert.deepEqual((await info()).adPages,[2,6])
      const credentials = {email:'ad-reader@example.test',password:'reader-check'}
      assert((await admin.request.post(base+'/api/users',{data:credentials})).ok())
      const guest=await browser.newPage()
      guest.setDefaultTimeout(4500)
      assert((await guest.request.post(base+'/api/login',{data:credentials})).ok())
      await skipGuide(guest,base)
      const data={fileVersion:(await info()).fileVersion,previous:[2,6],pages:[]}
      assert.equal((await guest.request.put(api+'/ad-pages',{data})).status(),403)
      assert.equal((await guest.request.get(api+'/ad-suggestions')).status(),403)
      assert.equal((await admin.request.put(api+'/ad-pages',{data:{...data,previous:[]}})).status(),409)
      assert.equal((await admin.request.put(api+'/ad-pages',{data:{...data,pages:[1,2,3,4,5,6]}})).status(),400)
      await guest.goto(path+'/read?incognito=true')
      await guest.getByAltText('第 1 页',{exact:true}).waitFor()
      await guest.keyboard.press('m')
      await guest.getByRole('button',{name:'缩略图',exact:true}).waitFor()
      assert.equal(await guest.getByRole('button',{name:'设为封面'}).count(),0)
      assert.equal((await guest.request.put(api+'/cover?exact=true',{data:3})).status(),403)
      await guest.keyboard.press('t')
      await guest.getByRole('button',{name:'显示广告页'}).click()
      assert.equal(await guest.getByRole('button',{name:'选择页面'}).count(),0)
      await guest.locator('.preview-grid button').nth(1).click()
      await guest.locator('.reader-stage img[src*="/pages/2?"]').waitFor()
      assert.equal(await (await guest.request.get(api+'/progress?recorded=true')).json(),0)
      // A warm generated cover must follow the first visible page, including undo.
      const cover = async () => {
        const response=await admin.request.get(api+'/cover')
        assert(response.ok())
        return response.headers().etag
      }
      const original=await cover()
      assert(original)
      assert((await admin.request.put(api+'/ad-pages',{data:{...data,pages:[1,2,6]}})).ok())
      assert.notEqual(await cover(),original)
      assert.equal((await admin.request.put(api+'/cover',{data:2})).status(),400)
      assert((await admin.request.put(api+'/ad-pages',{data:{...data,previous:[1,2,6]}})).ok())
      assert.equal(await cover(),original)
      return
    }
    if (process.argv.includes('--personal-shelves')) {
      admin.setDefaultTimeout(4500)
      const button = name => admin.getByRole('button', {name,exact:true})
      const link = name => admin.getByRole('link', {name,exact:true})
      const title = name => admin.getByRole('heading', {name,exact:true}).waitFor()
      const card = name => admin.locator('main .card').filter({hasText:name})
      await card('Moon Atlas').click()
      const moon = admin.url()
      const moonId = new URL(moon).hash.split('/')[2].split('?')[0]
      assert((await admin.request.patch(base+'/api/books/'+moonId+'/tags',{data:{add:['原作:航海','角色:小星星']}})).ok())
      await button('收藏').click()
      await button('取消收藏').waitFor()
      await button('稍后阅读').click()
      await link('稍后阅读').click()
      await title('稍后阅读')
      await card('Moon Atlas').click()
      await button('移出稍后阅读').waitFor()
      await link('无痕阅读').click()
      const toolbar = button('显示工具栏')
      const backToLater = link('返回稍后阅读')
      await backToLater.or(toolbar).first().waitFor()
      if (await toolbar.isVisible()) await toolbar.press('m')
      await backToLater.click()
      await card('Moon Atlas').click()
      await link('返回').click()
      await button('移出稍后阅读 Moon Atlas').click()
      await button('稍后阅读 Moon Atlas').click()
      await button('移出稍后阅读 Moon Atlas').click()
      await button('稍后阅读 Moon Atlas').waitFor()
      await link('我的收藏').click()
      await card('Moon Atlas').click()
      await button('稍后阅读').waitFor()
      await admin.route('**/api/me/marks/favorite/*', r=>r.fulfill({status:503}),{times:1})
      await button('取消收藏').click()
      await admin.getByRole('alert').filter({hasText:'收藏'}).waitFor()
      await button('取消收藏').click()
      await button('收藏').waitFor()
      await button('收藏').click()
      await button('取消收藏').waitFor()
      await link('系列合集').click()
      await card(/Aurora/i).first().click()
      await button('收藏系列').click()
      await button('取消收藏系列').waitFor()
      await admin.goto(base+'/#/browse-series')
      await card('[Demo Studio]').click()
      await button('收藏系列').click()
      await link('我的收藏').click()
      const volumes = admin.getByRole('checkbox',{name:'卷册',exact:true})
      const seriesOnly = admin.getByRole('checkbox',{name:'系列',exact:true})
      await card('Moon Atlas').waitFor()
      await card('[Demo Studio]').waitFor()
      await button('取消收藏 Moon Atlas').click()
      assert.equal(await button('收藏 Moon Atlas').getAttribute('aria-pressed'),'false')
      await button('收藏 Moon Atlas').click()
      await button('取消收藏 Moon Atlas').waitFor()
      assert(await volumes.isChecked() && await seriesOnly.isChecked())
      await seriesOnly.uncheck()
      await card('Moon Atlas').waitFor()
      assert.equal(await card('[Demo Studio]').count(),0)
      await seriesOnly.check()
      await volumes.uncheck()
      await card('[Demo Studio]').waitFor()
      assert.equal(await card('Moon Atlas').count(),0)
      await card('Aurora').click()
      await button('取消收藏系列').waitFor()
      await link('返回我的收藏').click()
      assert(!await volumes.isChecked() && await seriesOnly.isChecked())
      await button('取消收藏系列 [Demo Studio]').click()
      await button('收藏系列 [Demo Studio]').click()
      await button('取消收藏系列 [Demo Studio]').click()
      await button('收藏系列 [Demo Studio]').waitFor()
      await card('Aurora').click()
      await button('取消收藏系列').click()
      await button('收藏系列').waitFor()
      await card('Aurora 1').click()
      await link('查看合集').click()
      await card('Aurora 2').waitFor()
      await checkCollectionNavigation(admin)
      await admin.goto(base+'/#/collections?q='+encodeURIComponent('冬の星空'))
      await card('天体観測日記').click()
      await card('冬の星空').waitFor()
      assert.equal(await admin.getByLabel('其他名称').count(),0)
      assert.deepEqual((await admin.locator('main .card-title').allTextContents()).map(t=>t.match(/(\d)年星組/)?.[1]), ['1','2','3'])
      await card('冬の星空').click()
      await link('查看合集').click()
      await card('3年星組').waitFor()
      await admin.goto(base+'/#/collections?q='+encodeURIComponent('秋の星'))
      await card('星空観測記').click()
      await title('星空観測記')
      await card('遠い空').waitFor()
      assert.deepEqual(await admin.locator('main .card-title').allTextContents(),
        ['星空観測記','星空観測記 4 秋の星','星空観測記 4.5 冬の星','星空観測記 10 遠い空'])
      await card('秋の星').click()
      await link('查看合集').click()
      await title('星空観測記')
      await card('遠い空').waitFor()
      await admin.goto(base+'/#/collections')
      await button('创建合集').click()
      const modal=admin.getByRole('dialog')
      await modal.getByLabel('合集名称').fill('周末星空')
      for (const name of ['Moon Atlas','Fern Valley']) {
        await modal.getByLabel('搜索卷册').fill(name)
        await modal.getByRole('checkbox',{name:new RegExp(name)}).check()
      }
      await button('保存合集').click()
      await title('周末星空')
      await button('收藏系列').click()
      await button('取消收藏系列').waitFor()
      await admin.goto(base+'/#/favorites?type=series&tag='+encodeURIComponent('角色:小星星'))
      await card('周末星空').click()
      await button('取消收藏系列').waitFor()
      await link('原作:航海').click()
      const collectionSearch=admin.getByLabel('搜索合集',{exact:true})
      await collectionSearch.fill('周末 小星')
      const suggestion=admin.getByRole('option',{name:/小星星/})
      await suggestion.waitFor()
      await admin.waitForURL(u=>decodeURIComponent(u.hash).includes('小星') && !decodeURIComponent(u.hash).includes('小星星'))
      await collectionSearch.press('ArrowDown')
      await collectionSearch.press('Enter')
      await card('周末星空').click()
      await link('返回系列合集').click()
      await card('周末星空').waitFor()
      assert.equal(await collectionSearch.inputValue(),'周末')
      assert.equal(await admin.locator('.collection-search .tokens button').count(),2)
      await admin.goto(moon)
      await link('查看合集').click()
      await title('周末星空')
      await admin.setViewportSize({width:360,height:760})
      await button('编辑合集').click()
      await modal.getByRole('button',{name:'已选 2'}).click()
      await modal.getByText('Moon Atlas',{exact:true}).first().waitFor()
      assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth && document.querySelector('dialog').scrollWidth<=innerWidth))
      await button('删除合集').click()
      await button('确认删除').click()
      await title('系列合集')
      await admin.goto(moon)
      await button('取消收藏').click()
      await button('收藏').waitFor()
      assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
      console.log('通过个人清单、自动系列、手动选书、同系列推荐和窄屏操作')
      return
    }
    if (process.argv.includes('--image-search')) {
      admin.setDefaultTimeout(12000)
      await admin.locator('.shelf-ready .card').first().waitFor()
      // The Aurora fixtures have distinct artwork on every page.
      const book = (await fixtureBooks(admin,base)).find(book=>book.title==='Aurora 1')
      const original = '/api/books/'+book.id+'/pages/4'
      const image = await (await admin.request.get(base+original)).body()
      const search = admin.getByLabel('搜索书库',{exact:true})
      const panel = admin.getByRole('region',{name:'以图搜漫'})
      let uploads = 0, writes = 0
      admin.on('request',r=>{
        if (r.url().endsWith('/progress') && r.method()==='PUT') writes++
        if (r.url().endsWith('/api/image-search')) uploads++
      })
      await search.fill('Atlas')
      const paste = target => target.evaluate(async (el,url)=>{
        const clipboardData = new DataTransfer()
        clipboardData.setData('text/plain','Atlas')
        const paste = () => el.dispatchEvent(new ClipboardEvent('paste',{clipboardData,bubbles:true,cancelable:true}))
        const text = paste()
        const data = await (await fetch(url)).blob()
        clipboardData.items.add(new File([data],'截屏.png',{type:'image/png'}))
        return [text,paste()]
      },original)
      assert.deepEqual(await paste(search),[true,false],'仅拦截图片粘贴')
      assert.equal(await admin.getByRole('dialog').count(),0,'粘贴截图不弹窗')
      assert(await search.evaluate(el=>el===document.activeElement),'粘贴截图保持搜索框焦点')
      await panel.getByText('暂无可搜索的书库。',{exact:true}).waitFor()
      assert.equal(uploads,0,'无可搜书库时不上传截图')
      assert(!/联系管理员|开启|启用|管理书库/.test(await panel.innerText()))
      assert(await panel.evaluate(el=>{
        const rect=el.getBoundingClientRect()
        return rect.top>=document.querySelector('.topbar').getBoundingClientRect().bottom &&
          rect.bottom<=document.querySelector('main').getBoundingClientRect().top
      }),'搜图在顶栏与书架之间展开')
      const shelfURL = admin.url()
      await panel.getByRole('button',{name:'换图'}).focus()
      await search.focus()
      assert(await panel.isVisible(),'焦点在搜索框和搜图结果间切换应保持展开')
      const firstCard=admin.locator('.shelf-ready .card').first()
      await firstCard.focus()
      assert(!await panel.isVisible(),'焦点进入书架时应收起搜图')
      assert(await firstCard.evaluate(el=>el===document.activeElement))
      await admin.getByRole('button',{name:'以图搜漫',exact:true}).click()
      await panel.waitFor()
      await admin.keyboard.press('Tab')
      assert(await panel.getByRole('button',{name:'选择图片'}).evaluate(el=>el===document.activeElement))
      assert((await panel.boundingBox()).height<=70,'选图与搜索范围应共用一行')
      await admin.locator('.topbar').click({position:{x:8,y:5}})
      await panel.waitFor({state:'hidden'})
      await admin.goto(base+'/#/manage/libraries')
      const feature = admin.getByRole('switch',{name:'我的书库 以图搜漫',exact:true})
      await feature.waitFor()
      assert(!(await feature.isChecked()))
      await feature.press('Space')
      await admin.locator('.lib-card [aria-label="我的书库 以图搜漫"][aria-checked=true]').waitFor()
      assert(await feature.evaluate(el=>el===document.activeElement))
      assert.equal(await admin.locator('.batch-toolbar').count(),0)
      await admin.goto(base+'/#/tasks')
      const index = admin.locator('.task-row').filter({hasText:'我的书库 · 全量扫描'}).first()
      await index.getByText('已完成',{exact:true}).waitFor()
      assert.match(await index.innerText(),/已索引/)
      assert.equal(uploads,0,'设置开关不应上传截图')
      await admin.goto(shelfURL)
      await admin.locator('.shelf-ready .card').first().waitFor()
      await search.fill('Atlas')
      assert.deepEqual(await paste(search),[true,false])
      await panel.getByRole('link',{name:book.title,exact:true}).waitFor()
      await panel.getByText('搜索范围：我的书库',{exact:true}).waitFor()
      assert.equal(uploads,1,'粘贴后自动搜索一次')
      await admin.route('**/api/image-search',route=>route.fulfill({status:503}),{times:1})
      assert.deepEqual(await paste(search),[true,false])
      await panel.getByRole('alert').waitFor()
      await panel.getByRole('button',{name:'重试'}).click()
      const hit = panel.getByRole('link',{name:book.title,exact:true})
      await hit.waitFor()
      await panel.locator('button img[src*="thumbnail=strip"]').evaluate(img=>img.decode())
      assert.equal(writes,0,'搜图和结果预览不能写进度')
      const staleURL = await panel.getByAltText('搜索图片').getAttribute('src')
      let delayed
      const waiting = new Promise(resolve=>{ delayed=resolve })
      await admin.route('**/api/image-search',route=>delayed(route),{times:1})
      assert.deepEqual(await paste(panel),[true,false])
      const old = await waiting
      await panel.getByRole('status',{name:'正在搜索'}).waitFor()
      assert(await panel.getByText('搜索范围：我的书库',{exact:true}).isVisible())
      await panel.locator('input[type=file]').setInputFiles({name:'错误格式.gif',mimeType:'image/gif',buffer:image})
      await old.fulfill({json:{indexed:1,matches:[]}})
      await panel.getByRole('alert').filter({hasText:'WebP'}).waitFor()
      assert.equal(await panel.getByRole('link').count(),0)
      assert(await admin.evaluate(url=>fetch(url).then(()=>false,()=>true),staleURL),'换图后释放旧图片')
      await panel.getByRole('button',{name:'关闭以图搜漫'}).press('Escape')
      await panel.waitFor({state:'hidden'})
      assert.equal(await search.inputValue(),'Atlas')
      assert(await search.evaluate(el=>el===document.activeElement),'关闭后回到搜索框')
      await admin.setViewportSize({width:320,height:640})
      await admin.evaluate(()=>scrollTo(0,300))
      const top = await admin.evaluate(()=>scrollY)
      assert(top>0)
      const toggle = admin.getByRole('button',{name:'以图搜漫',exact:true})
      // Locator.click can scroll a sticky control back to its original position.
      const openAtCurrentPosition = async () => {
        const {x,y,width,height} = await toggle.boundingBox()
        await admin.mouse.click(x+width/2,y+height/2)
      }
      await openAtCurrentPosition()
      await panel.waitFor()
      assert.equal(await admin.evaluate(()=>scrollY),0)
      await panel.getByRole('button',{name:'关闭以图搜漫'}).click()
      await panel.waitFor({state:'hidden'})
      assert.equal(await admin.evaluate(()=>scrollY),top,'收起时恢复书架位置')
      assert(await toggle.evaluate(el=>el===document.activeElement))
      await openAtCurrentPosition()
      await panel.locator('input[type=file]').setInputFiles({name:'截图.png',mimeType:'image/png',buffer:image})
      await hit.waitFor()
      assert(await panel.evaluate(el=>el.scrollWidth<=el.clientWidth && document.documentElement.scrollWidth<=innerWidth))
      if (process.env.HAMANGO_CHECK_SCREENSHOTS) await admin.screenshot({
        path:path.join(process.env.HAMANGO_CHECK_SCREENSHOTS,'search-mobile.png'),animations:'disabled',
      })
      await panel.getByRole('button',{name:'第 4 页'}).click()
      await panel.waitFor({state:'hidden'})
      await admin.locator('.reader-stage img[src^="'+original+'?"]').first().waitFor()
      await admin.getByRole('button',{name:'显示工具栏'}).press('m')
      await admin.getByRole('link',{name:'返回书架'}).click()
      await admin.locator('.shelf-ready .card').first().waitFor()
      await admin.waitForFunction(y=>Math.abs(scrollY-y)<2,top)
      await admin.goto(base+'/#/manage/dashboard')
      const cacheToggle=admin.getByRole('button',{name:'图片缓存',exact:true})
      await cacheToggle.click()
      assert.equal(await admin.getByRole('dialog',{name:'图片缓存'}).count(),0,'图片缓存应在书库分布内展开')
      const cache = admin.locator('.distribution').getByRole('region',{name:'图片缓存'})
      const warm = cache.getByRole('button',{name:'补齐内页',exact:true})
      let jobs = 0
      admin.on('request',r=>{ if (r.url().endsWith('/api/admin/image-cache/warm')) jobs++ })
      await cache.getByRole('combobox',{name:'操作范围'}).selectOption(book.libraryId)
      await warm.click()
      await cache.getByText(/补齐「我的书库」.*磁盘/).waitFor()
      assert(await cache.evaluate(el=>el.scrollWidth<=el.clientWidth && document.documentElement.scrollWidth<=innerWidth))
      if (process.env.HAMANGO_CHECK_SCREENSHOTS) await admin.locator('.distribution').screenshot({
        path:path.join(process.env.HAMANGO_CHECK_SCREENSHOTS,'cache-mobile.png'),animations:'disabled',
      })
      await cache.getByRole('button',{name:'取消'}).click()
      assert.equal(jobs,0,'取消补齐不应提交任务')
      assert(await warm.evaluate(el=>el===document.activeElement))
      // Simulate a library indexed before full previews were retained.
      await cache.getByRole('button',{name:'清理',exact:true}).click()
      await cache.getByText(/搜索索引不会删除/).waitFor()
      let releaseClear
      const clearGate=new Promise(resolve=>{releaseClear=resolve})
      await admin.route('**/api/admin/image-cache/clear',async route=>{
        await clearGate
        await route.continue()
      },{times:1})
      try {
        const posted=admin.waitForRequest(r=>r.url().endsWith('/api/admin/image-cache/clear'))
        await cache.getByRole('button',{name:'确认清理'}).click()
        assert.deepEqual((await posted).postDataJSON(),{library:book.libraryId,kind:'previews'})
        assert(await cacheToggle.isDisabled())
        assert(await cache.getByRole('button',{name:'收起图片缓存'}).isDisabled())
        await cache.locator('.legend button').first().press('Escape')
        assert(await cache.isVisible())
      } finally {
        releaseClear()
      }
      const previews = cache.locator('.legend button').filter({hasText:'内页预览'})
      await previews.getByText(/^0 张/).waitFor()
      await warm.click()
      // Small fixtures can finish before the first progress check.
      await admin.route('**/api/admin/image-cache',async route=>{
        const response = await route.fetch()
        const json = await response.json()
        json.previewWarm = {enabled:true,running:true,total:10,checked:3,failed:1}
        await route.fulfill({response,json})
      },{times:1})
      const queued = admin.waitForResponse(r=>r.url().endsWith('/api/admin/image-cache/warm'))
      await cache.getByRole('button',{name:'确认补齐'}).click()
      const response = await queued
      assert.equal(response.status(),204)
      assert.deepEqual(response.request().postDataJSON(),{library:book.libraryId,kind:'previews'})
      await cache.getByRole('progressbar',{name:'补齐内页进度'}).waitFor()
      await cache.getByText('失败 1 卷',{exact:true}).waitFor()
      assert(await cache.getByRole('button',{name:'清理',exact:true}).isDisabled())
      assert(await warm.isDisabled())
      await cache.getByText(/上次补齐内页 \d+ \/ \d+ 卷/).waitFor()
      await previews.getByText(/^[1-9][\d,]* 张/).waitFor()
      assert.equal(jobs,1,'刷新进度不应重复提交任务')
      await cacheToggle.click()
      await cache.waitFor({state:'hidden'})
      await admin.goto(base+'/#/manage/libraries')
      await admin.locator('.lib-checkbox').check()
      fs.copyFileSync(path.join(libraryPath,'Aurora 1.cbz'),path.join(libraryPath,'New arrival.cbz'))
      for (const [name,kind,count] of [['增量扫描',undefined,1],['全量扫描','full',0]]) {
        const request = admin.waitForResponse(r=>new URL(r.url()).pathname==='/api/library/scan')
        await admin.getByRole('button',{name,exact:true}).click()
        const {id} = await (await request).json()
        await admin.waitForFunction(async id=>(await (await fetch('/api/tasks/status?jobId='+id)).json()).state==='done',id)
        const tasks = await (await admin.request.get(base+'/api/tasks')).json()
        assert.equal(tasks[0].id,id)
        assert.equal(tasks[0].kind,kind)
        assert.equal(tasks[0].report.indexed ?? 0,count)
        assert.equal(tasks[0].report.pages ?? 0,count*5)
        assert(!tasks.some(t=>t.kind==='imageIndex'))
        assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
      }
      return
    }
    if (process.argv.includes('--mixed-search')) {
      admin.setDefaultTimeout(5000)
      await admin.locator('.shelf-ready .card').first().waitFor()
      const books = await fixtureBooks(admin, base)
      const moon = books.find(book=>book.title === 'Moon Atlas')
      const tags = ['角色:小巨人','原作:星空']
      assert((await admin.request.patch(base+'/api/books/'+moon.id+'/tags', {data:{add:tags}})).ok())
      await admin.setViewportSize({width:811,height:900})
      await admin.goto(base+'/#/library/'+moon.libraryId+'?tag='+encodeURIComponent(tags[1]))
      const search = admin.getByLabel('搜索书库', {exact:true})
      const chip = tag => admin.locator('.topbar-search').getByRole('button',{name:'移除标签 '+tag})
      await chip(tags[1]).waitFor()
      await search.fill('巨')
      const option = admin.getByRole('option', {name:/小巨人/})
      await option.waitFor()
      assert.equal(await option.locator('mark').innerText(),'巨')
      await search.press('ArrowDown')
      assert.equal(await option.getAttribute('aria-selected'), 'true')
      const imeKey = await search.evaluate(el => {
        const confirm = new KeyboardEvent('keydown',{key:'Enter',isComposing:true,cancelable:true})
        return el.dispatchEvent(confirm)
      })
      assert(imeKey, '输入法确认应交给浏览器')
      await search.press('Enter')
      await chip(tags[0]).waitFor()
      assert.equal(await search.inputValue(),'')
      await search.fill('Atlas')
      await search.press('Enter')
      await admin.waitForURL(url=>url.hash.includes('q=Atlas'))
      await admin.getByRole('link',{name:'按卷册浏览'}).click()
      await admin.locator('.shelf-ready .volume-card').first().waitFor()
      assert.deepEqual(await admin.locator('.volume-card strong').allTextContents(), ['Moon Atlas'])
      await search.fill('Fern')
      await search.press('Enter')
      await admin.getByText('没有找到书籍',{exact:true}).waitFor()
      await admin.goBack()
      await admin.locator('.shelf-ready .volume-card').first().waitFor()
      assert.equal(await search.inputValue(),'Atlas')
      await admin.setViewportSize({width:320,height:640})
      assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
      await chip(tags[1]).click()
      await admin.waitForURL(url=>!decodeURIComponent(url.hash).includes(tags[1]))
      await admin.goto(base+'/#/')
      await search.fill('巨')
      await option.click()
      await search.fill('Moon')
      await search.press('Enter')
      await admin.locator('[data-results="/api/books"]').getByText('Moon Atlas',{exact:true}).waitFor()
      assert.equal(await admin.locator('[data-results^="/api/search/"]').count(),0)
      await admin.getByRole('button',{name:'清除搜索词 Moon'}).click()
      await search.press('Backspace')
      await admin.getByText('请输入搜索词').waitFor()
      await search.fill('Atlas 巨')
      await option.waitFor()
      await search.press('Escape')
      await option.waitFor({state:'hidden'})
      await search.fill('Moon 巨')
      await option.click()
      await chip(tags[0]).waitFor()
      assert.equal(await search.inputValue(),'Moon')
      await admin.locator('[data-results="/api/series"] a').first().click()
      await admin.locator('.shelf-ready .volume-card').getByText('Moon Atlas',{exact:true}).waitFor()
      await chip(tags[0]).waitFor()
      await search.fill('星')
      await admin.getByRole('option',{name:/原作:星空/}).click()
      await chip(tags[1]).waitFor()
      assert.equal(await search.inputValue(),'Moon')
      assert.equal(await admin.locator('.active-filters').count(),0)
      await admin.goto(base+'/#/library/'+moon.libraryId+'/volumes?page=2&state=unread&sort=title&excludeTag=unused')
      await admin.getByRole('button',{name:'移除排除标签 unused'}).waitFor()
      await search.fill('巨')
      await option.click()
      await chip(tags[0]).waitFor()
      const current = new URLSearchParams(new URL(admin.url()).hash.split('?')[1])
      assert(!current.has('page'))
      assert.equal(current.get('state'),'unread')
      assert.equal(current.get('sort'),'title')
      assert.equal(current.get('excludeTag'),'unused')
      assert.equal(await admin.locator('.active-filters button').count(),1)
      return
    }
    if (process.argv.includes('--reader-layout')) {
      admin.setDefaultTimeout(5000)
      await admin.setViewportSize({width:811,height:440})
      await admin.locator('.shelf-ready .card').first().waitFor()
      const books = await fixtureBooks(admin, base)
      const book = books.find(b => b.source.endsWith('007.cbz'))
      const shelf = '/library/'+book.libraryId+'/series/'+encodeURIComponent(book.series)
      const url = base+'/#/book/'+book.id
      const position = () => admin.evaluate(() => {
        const box = selector => {
          const {x,y,width} = document.querySelector(selector).getBoundingClientRect()
          return [x,y,width]
        }
        return [scrollY, box('.topbar-brand'), box('.shelf-heading h1'), box('.series-cover'), box('.topbar')]
      })
      async function delayed(pattern, action, during) {
        let release
        const gate = new Promise(resolve => {release = resolve})
        await admin.route(pattern, async route => { await gate; await route.continue() }, {times:1})
        try {
          await Promise.all([admin.waitForRequest(pattern), action()])
          await admin.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
          await during()
        } finally { release() }
      }
      await admin.setViewportSize({width:390,height:650})
      const firstCard = admin.locator('.shelf-ready .card').first()
      let pendingY
      await delayed('**/api/series/reading?*', () => admin.goto(base+'/#'+shelf), async () => {
        await firstCard.waitFor()
        pendingY = (await firstCard.boundingBox()).y
      })
      await admin.locator('.series-controls').waitFor()
      assert.equal((await firstCard.boundingBox()).y, pendingY, '系列进度不应推下已显示的卡片')
      await admin.setViewportSize({width:811,height:440})
      await admin.evaluate(() => scrollTo(0,36))
      const original = await position()
      assert(original[0] > 0)
      const card = await admin.locator('.shelf-ready .card').first().boundingBox()
      const cover = admin.locator('.book-cover')
      const coverFrame = admin.locator('.book-cover-frame')
      let pendingSize
      await delayed('**/api/books/'+book.id+'/cover?*', () => admin.mouse.click(card.x + 55, card.y + 50), async () => {
        await admin.locator('.book-cover.image-pending').waitFor()
        pendingSize = await coverFrame.boundingBox()
        assert(pendingSize.height > 0)
      })
      await cover.evaluate(img => img.decode())
      await admin.locator('.book-cover.image-pending').waitFor({state:'detached'})
      assert.deepEqual(await coverFrame.boundingBox(),pendingSize,'封面返回后不应引起布局变化')
      const saved = await admin.evaluate(() => history.state.back)
      assert.equal(saved,shelf)
      await delayed('**/api/books/'+book.id+'?reader=1', () => admin.locator('.book-cover-frame').click(), async () => {
        assert(!await admin.locator('.topbar').isVisible(), '等待正文时不应闪现网站导航')
        const loader = admin.getByRole('status', {name:'正在加载卷册'})
        await loader.waitFor()
        await admin.waitForFunction(() => document.querySelector('.loading-indicator')?.getAnimations({subtree:true}).some(a => a.effect.getTiming().iterations === Infinity))
        assert.equal(await loader.innerText(), '')
      })
      await admin.locator('.reader-stage img').first().waitFor()
      await admin.keyboard.press('m')
      await admin.emulateMedia({reducedMotion:'reduce'})
      await delayed(/\/api\/books\?/, () => admin.getByText('返回书架').click(), async () => {
        const loader = admin.getByRole('status',{name:'正在加载书架'})
        await loader.waitFor()
        assert.equal(await loader.innerText(),'')
        assert.equal(await loader.evaluate(el => el.getAnimations({subtree:true}).some(a => a.effect.getTiming().iterations === Infinity)), false)
        assert.deepEqual(await position(), original, '等待书架时应保留原滚动位置')
      })
      await admin.locator('.shelf-ready .card').first().waitFor()
      assert.deepEqual(await position(), original)
      const anchor = () => admin.locator('.app-shell').evaluate(el => getComputedStyle(el).overflowAnchor)
      assert.equal(await anchor(), 'auto')
      await admin.goto(url)
      await admin.locator('.book-hero').waitFor()
      await admin.evaluate(() => scrollTo(0,130))
      const detailY = await admin.evaluate(() => scrollY)
      assert(detailY > 0)
      const frame = await admin.locator('.book-cover-frame').boundingBox()
      await admin.mouse.click(frame.x + 25, frame.y + 120)
      await admin.locator('.reader-stage img').first().waitFor()
      await admin.keyboard.press('m')
      await admin.locator('.reader-top > a').first().click()
      await admin.locator('.preview-rows').waitFor()
      assert.equal(await admin.evaluate(() => scrollY), detailY, '工具栏返回详情时应保留浏览位置')
      await admin.goForward()
      await admin.locator('.reader-stage img').first().waitFor()
      await delayed('**/api/books/'+book.id+'?overview=1&reader=1', () => admin.goBack(), async () => {
        assert.equal(await admin.evaluate(() => scrollY), detailY)
        await admin.evaluate(() => scrollTo(0, 54))
      })
      await admin.locator('.preview-rows').waitFor()
      await admin.waitForFunction(() => getComputedStyle(document.querySelector('.app-shell')).overflowAnchor === 'auto')
      assert.equal(await admin.evaluate(() => scrollY), 54)
      await admin.goForward()
      await admin.locator('.reader-stage img').first().waitFor()
      await admin.route('**/api/books/'+book.id+'?overview=1&reader=1', route => route.fulfill({status:503}), {times:1})
      await admin.goBack()
      await admin.getByRole('alert').waitFor()
      assert.equal(await anchor(), 'auto')
      assert.equal(await admin.evaluate(() => scrollY), 0)
      return
    }
    if (detailPreviews) {
      admin.setDefaultTimeout(5000)
      await admin.locator('.shelf-ready .card').first().waitFor()
      const books = await fixtureBooks(admin, base)
      const book = books.find(b => b.pages === 3000)
      const shelf = '/library/'+book.libraryId+'/volumes'
      const detail = base+'/#/book/'+book.id+'?shelf='+shelf
      const progress = base+'/api/books/'+book.id+'/progress?location=true'
      const images = [], writes = []
      admin.on('request', r => {
        if (r.url().includes('/books/'+book.id+'/pages/')) images.push(new URL(r.url()))
        if (r.url() === progress && r.method() === 'PUT') writes.push(r.postDataJSON().page)
      })
      await admin.setViewportSize({width:1327,height:1292})
      await admin.goto(detail)
      const preview = admin.getByRole('region', {name:'内页预览'})
      const strip = preview.locator('.preview-strip')
      const thumbs = preview.locator('img')
      await thumbs.first().waitFor()
      assert.equal(await preview.locator('.preview-header button').count(), 0)
      const visiblePages = () => strip.evaluate(el => {
        const {top, bottom} = el.getBoundingClientRect()
        return [...el.querySelectorAll('button')].filter(button => {
          const box = button.getBoundingClientRect()
          return box.top >= top - 1 && box.bottom <= bottom + 1
        }).map(button => Number(button.innerText.match(/\d+/)[0]))
      })
      assert.deepEqual(await visiblePages(), Array.from({length:10}, (_,i) => i+1))
      assert(await strip.evaluate(el => el.scrollHeight > el.clientHeight))
      await strip.scrollIntoViewIfNeeded()
      await admin.waitForFunction(() => document.querySelectorAll('.preview-strip img[src]').length >= 10)
      await strip.locator('img[src]').evaluateAll(images => Promise.all(images.map(i => i.decode())))
      assert((await thumbs.count()) > 10, '应保留一行滚动占位')
      const count = 10
      assert.equal(images.length, count, '滚动区外的占位行不应请求缩略图')
      assert(images.every(url => url.searchParams.get('v') && url.searchParams.get('thumbnail')==='strip'))
      assert.deepEqual(images.map(url => Number(url.pathname.split('/').pop())).sort((a,b) => a-b),
        Array.from({length: count}, (_,i) => i+1))
      const recommended = admin.locator('.recommendations-section .card')
      await recommended.first().waitFor()
      assert.equal(await recommended.count(), 1)
      const sequel = books.find(b => b.title.includes('Long Strip 2'))
      assert.equal(await recommended.locator('strong').innerText(), sequel.title)
      assert((await recommended.getAttribute('href')).includes('/book/'+sequel.id+'?shelf='))
      assert((await preview.boundingBox()).y < (await admin.locator('.recommendations-section').boundingBox()).y)
      const rail = preview.getByRole('slider',{name:'滚动内页预览'})
      const rect = await rail.boundingBox()
      const beforeDrag = await admin.evaluate(()=>scrollY)
      await admin.mouse.move(rect.x+rect.width/2, rect.y+12)
      await admin.mouse.down()
      await admin.mouse.move(rect.x+rect.width/2, rect.y+rect.height-1)
      await admin.mouse.up()
      await preview.getByRole('button',{name:'第 3000 页',exact:true}).waitFor()
      assert.equal(await admin.evaluate(()=>scrollY),beforeDrag)
      await rail.press('Home')
      await preview.getByRole('button',{name:'第 1 页',exact:true}).waitFor()
      await strip.evaluate(el => {
        const buttons = el.querySelectorAll('button')
        const columns = 5
        const row = Math.floor((1500 - 1) / columns)
        el.scrollTop = row * (buttons[columns].offsetTop - buttons[0].offsetTop)
      })
      await preview.getByRole('button', {name:'第 1500 页', exact:true}).waitFor()
      const middle = await visiblePages()
      assert(middle.includes(1500))
      assert(await thumbs.count() <= 42)
      await admin.setViewportSize({width:390,height:844})
      await admin.waitForFunction(() => document.querySelectorAll('.preview-strip img').length <= 12)
      const mobile = await visiblePages()
      assert.equal(mobile.length, 4)
      assert(mobile.includes(middle[0]))
      assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      await strip.evaluate(el => el.scrollTop = el.scrollHeight)
      await preview.getByRole('button', {name:'第 3000 页', exact:true}).waitFor()
      assert.deepEqual(await visiblePages(), [2997,2998,2999,3000])
      assert(images.length < 100)
      assert(images.every(url => url.searchParams.get('thumbnail')==='strip'))
      assert.deepEqual(writes, [])
      const page = 2998
      const target = preview.getByRole('button', {name:'第 '+page+' 页', exact:true})
      const saved = n => admin.waitForResponse(r => r.url() === progress && r.request().method()==='PUT' && r.request().postDataJSON().page===n)
      const first = saved(page)
      await target.scrollIntoViewIfNeeded()
      await target.locator('img[src]').evaluate(i => i.decode())
      await target.click()
      assert((await first).ok())
      assert.deepEqual(writes, [page])
      assert.equal(new URLSearchParams(new URL(admin.url()).hash.split('?')[1]).get('shelf'), shelf)
      const next = saved(page+1)
      // In continuous mode an arrow scrolls only a small step within the image.
      await admin.locator(`.webtoon [data-page="${page+1}"]`).evaluate(el => el.scrollIntoView({block:'start'}))
      assert((await next).ok())
      await admin.goBack()
      await strip.waitFor()
      assert.deepEqual(await visiblePages(), [2997,2998,2999,3000])
      await admin.goForward()
      await admin.getByAltText('第 '+(page+1)+' 页', {exact:true}).waitFor()
      await admin.reload()
      await admin.locator('.webtoon .strip-page.current').getByAltText('第 '+(page+1)+' 页', {exact:true}).waitFor()
      await admin.goto(base+'/#/book/'+books.find(b => b.source.endsWith('.epub')).id)
      await admin.locator('.book-hero').waitFor()
      assert.equal(await preview.count(), 0)
      await admin.locator('.book-actions .primary').click()
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      await admin.keyboard.press('ArrowRight')
      await admin.getByRole('article', {name:'第 2 章'}).waitFor()
      await admin.setViewportSize({width:1327,height:1292})
      await admin.goto(base+'/#/book/'+books.find(b => b.source === 'Amber Coast.cbz').id)
      await preview.getByRole('button', {name:'第 6 页'}).waitFor()
      assert.equal(await rail.count(),0)
      assert.deepEqual(await visiblePages(), [1,2,3,4,5,6])
      assert(await strip.evaluate(el => el.scrollHeight === el.clientHeight &&
        el.clientHeight === el.querySelector('button').offsetHeight))
      await preview.getByRole('button', {name:'第 1 页',exact:true}).click()
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      await admin.goto(base+'/#/book/'+books.find(b => b.source.endsWith('.pdf')).id)
      await preview.getByRole('button', {name:'第 2 页'}).click()
      await admin.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
      return
    }
    if (process.argv.includes('--reader-bandwidth')) {
      admin.setDefaultTimeout(5000)
      await admin.locator('.shelf-ready .card').first().waitFor()
      const books = await fixtureBooks(admin, base)
      const book = books.find(b => b.pages >= 4 && b.source.endsWith('.cbz'))
      const url = base+'/#/book/'+book.id+'/read?incognito=true'
      const requests = []
      admin.on('request', request => {
        if (request.url().includes('/pages/')) requests.push(new URL(request.url()))
      })
      // Feed deterministic Resource Timing samples to the real reader. Keep
      // the browser's actual image requests, caching and page turns intact.
      const test = await browser.newPage({storageState:await admin.context().storageState()})
      test.setDefaultTimeout(5000)
      await test.addInitScript(() => {
        localStorage.removeItem('reader.quality')
        const scenario = JSON.parse(sessionStorage.getItem('networkCase') || 'null')
        Object.defineProperty(navigator, 'connection', {
          value: Object.assign(new EventTarget(), {effectiveType:'4g', downlink:scenario?.downlink ?? 2})
        })
        let now = 50000
        performance.now = () => now
        performance.getEntriesByType = () => scenario?.entries ?? []
        window.PerformanceObserver = class {
          constructor(callback) {
            window.sample = (speed, suffix='', interval=1500, fields={}) => {
              now += speed ? interval : 31000
              if (!speed) return
              const entry = {
                name:location.origin+'/api/books/test/pages/1?v=1'+suffix, initiatorType:'img',
                startTime:now-1031, requestStart:now-1030, responseStart:now-1000, responseEnd:now-1000+800/speed,
                encodedBodySize:100000, transferSize:100300, ...fields
              }
              callback({getEntries:() => [entry]})
            }
          }
          observe() {}
          disconnect() {}
        }
      })
      await test.goto(url)
      const checkAuto = async (n, save, key) => {
        if (key) await test.keyboard.press(key)
        const src = await test.locator('.comic-frame img[alt="第 '+n+' 页"]').first().getAttribute('src')
        assert.equal(new URL(src, base).searchParams.get('quality'), save ? 'save' : null, '自动画质 '+n)
      }
      await checkAuto(1, true)
      await test.evaluate(() => sample(80))
      await checkAuto(2, true, 'ArrowRight')
      await test.evaluate(() => sample(80))
      await checkAuto(2, true) // Never reload the page already on screen.
      await checkAuto(3, false, 'ArrowRight')
      await test.evaluate(() => { sample(2, '&thumbnail=1'); sample(2, '&warm=1') })
      await checkAuto(4, false, 'ArrowRight')
      await test.evaluate(() => sample(5))
      await checkAuto(3, true, 'ArrowLeft')
      await test.evaluate(() => { sample(80); sample(80) })
      await checkAuto(2, false, 'ArrowLeft')
      await test.evaluate(() => sample(0))
      await checkAuto(1, true, 'ArrowLeft')
      // Drive the production reader through network transitions and check
      // the actual displayed URL. Timing inputs never touch a user's library.
      const mismatches = []
      async function networkCase(name, expected, run, downlink=10, entries=[]) {
        await test.evaluate(config => sessionStorage.setItem('networkCase', JSON.stringify(config)), {downlink,entries})
        await test.reload()
        const shown = n => test.locator('.comic-frame:not([inert]) img[alt="第 '+n+' 页"]').getAttribute('src')
        let src = await shown(1)
        if (run) {
          await test.evaluate(run)
          await test.keyboard.press('ArrowRight')
          src = await shown(2)
        }
        const actual = new URL(src, base).searchParams.get('quality') || 'original'
        if (actual !== expected) mismatches.push({name, expected, actual})
      }
      const bundle = {name:base+'/assets/main.js',initiatorType:'script',startTime:49000,
        responseStart:49010,responseEnd:49020,encodedBodySize:150000,transferSize:150300}
      await networkCase('高速脚本和网络提示不能代替正文', 'save', null, 100, [bundle,bundle])
      await networkCase('预取完成后升档，直接复用已下载的下一页', 'save', () => {
        const url = new URL(document.querySelector('.comic-frame img').src)
        sample(80,'',1500,{name:url.href})
        url.pathname = url.pathname.replace(/\/1$/, '/2')
        sample(80,'',1500,{name:url.href})
      })
      await test.keyboard.press('ArrowRight')
      await test.locator('.comic-frame img[alt="第 3 页"]:not([src*="quality="])').waitFor()
      await networkCase('一次高速不足，慢下载打断连续测速', 'save', () => {sample(80);sample(6);sample(80)})
      await networkCase('大原图耗时过长，不等第二次慢下载', 'save', () => {
        sample(80); sample(80)
        sample(5,'',11000,{startTime:53010,responseStart:53100,responseEnd:64000,encodedBodySize:7400000,transferSize:7400300})
      })
      await networkCase('非完整响应和本地缓存不升级', 'save', () => {
        for (const fields of [{responseStatus:206}, {responseStatus:503}, {responseStatus:0}, {transferSize:0},
          {workerStart:1}, {transferSize:300}, {responseStart:0}]) {
          sample(80,'',1500,fields)
          sample(80,'',1500,fields)
        }
      })
      await networkCase('同一组双页不能升级', 'save', () => { sample(50); sample(50,'',3) })
      await networkCase('双页合并后两次带宽充足', 'original', () => {
        for (let i=0;i<2;i++) { sample(24); sample(24,'',3) }
      })
      await networkCase('32 Mbps 附近小幅波动', 'original', () => { sample(60); sample(60); sample(31); sample(31) })
      await networkCase('浏览器小幅调整估算', 'original', () => {
        sample(80); sample(80)
        navigator.connection.downlink = 2.9
        navigator.connection.dispatchEvent(new Event('change'))
      }, 3.1)
      await networkCase('同为 4g 的大幅变化', 'save', () => {
        sample(80); sample(80)
        navigator.connection.downlink = 4
        navigator.connection.dispatchEvent(new Event('change'))
      }, 10)
      await networkCase('切换接入方式但估算下行不变', 'save', () => {
        sample(80); sample(80)
        navigator.connection.type = 'cellular'
        navigator.connection.dispatchEvent(new Event('change'))
      })
      await networkCase('重连后旧请求才完成', 'save', () => {
        sample(80)
        window.dispatchEvent(new Event('online'))
        sample(80,'',100); sample(80)
      })
      await networkCase('系统省流优先', 'save', () => {
        sample(80); sample(80)
        navigator.connection.saveData = true
        navigator.connection.dispatchEvent(new Event('change'))
      })
      await networkCase('首字节延迟不计入带宽', 'original', () => {
        sample(80,'',1500,{requestStart:48500, startTime:48499})
        sample(80)
      }, 2)
      assert.deepEqual(mismatches, [])
      await test.close()
      await admin.addInitScript(() => Object.defineProperty(navigator, 'connection', {
        value: Object.assign(new EventTarget(), {effectiveType:'4g', downlink:16, saveData:false})
      }))
      await admin.goto('about:blank')
      await admin.goto(url)
      const image = admin.locator('.comic-frame img')
      await image.waitFor()
      const connection = (effectiveType, downlink, saveData=false) => admin.evaluate(params => {
        Object.assign(navigator.connection, params).dispatchEvent(new Event('change'))
      }, {effectiveType, downlink, saveData})
      const turn = async (page, expected) => {
        await admin.keyboard.press('ArrowRight')
        const src = await admin.locator('.comic-frame img[alt="第 '+page+' 页"]').getAttribute('src')
        assert.equal(new URL(src, base).searchParams.get('quality'), expected)
      }
      await connection('3g', 1.5)
      await turn(2, 'save')
      assert(!requests.some(u => u.pathname.endsWith('/pages/1') && !u.searchParams.has('thumbnail') && u.searchParams.get('quality')!=='save'))
      await connection('4g', 16)
      await turn(3, 'save')
      await connection('4g', 16, true)
      await turn(4, 'save')
      await admin.keyboard.press('s')
      const quality = admin.getByRole('combobox', {name:'阅读画质'})
      await quality.selectOption('original')
      await admin.locator('.comic-frame img:not([src*="quality="])').waitFor()
      await admin.reload()
      await admin.locator('.comic-frame img:not([src*="quality="])').waitFor()
      await admin.keyboard.press('s')
      await quality.selectOption('save')
      await admin.locator('.comic-frame img[src*="quality=save"]').waitFor()
      await admin.getByRole('combobox', {name:'缩放'}).selectOption('original')
      await admin.locator('.comic-frame img:not([src*="quality="])').waitFor()
      await admin.getByRole('combobox', {name:'缩放'}).selectOption('screen')
      await admin.locator('.comic-frame img[src*="quality=save"]').waitFor()
      const layout = admin.getByRole('combobox', {name:'页面布局'})
      await layout.selectOption('paired')
      const oldSpread = await admin.locator('.spread img[src*="quality=save"]').first().elementHandle()
      await quality.selectOption('original')
      await admin.locator('.spread img:not([src*="quality="])').first().evaluate(img => img.decode())
      await oldSpread.evaluate(img => img.dispatchEvent(new Event('error')))
      assert.equal(await admin.locator('.page-error').count(), 0, '旧双页的错误覆盖新画质')
      await quality.selectOption('save')
      await admin.getByRole('combobox',{name:'阅读方向'}).selectOption('webtoon')
      const oldStrip = await admin.locator('.webtoon img[src*="quality=save"]').first().elementHandle()
      await quality.selectOption('original')
      await admin.locator('.webtoon img:not([src*="quality="])').first().evaluate(img => img.decode())
      await oldStrip.evaluate(img => img.dispatchEvent(new Event('error')))
      assert.equal(await admin.locator('.strip-error').count(), 0, '旧连续页的错误覆盖新画质')
      await quality.selectOption('save')
      await admin.keyboard.press('Escape')
      await admin.keyboard.press('t')
      await admin.locator('.preview-grid img').first().evaluate(img => img.decode())
      assert(!requests.some(u => u.searchParams.has('warm')))
      assert(!requests.some(u => u.searchParams.has('thumbnail') && u.searchParams.has('quality')))
      console.log('阅读画质、原始尺寸、布局和省流预取检查通过')
      return
    }
    if (process.argv.includes('--reader-turns')) {
      admin.setDefaultTimeout(5000)
      await admin.locator('.shelf-ready .card').first().waitFor()
      const books = await fixtureBooks(admin, base)
      const book = books.find(b => b.pages >= 5 && b.source.endsWith('.cbz'))
      const prefs = base+'/api/me/reader-preferences'
      const defaults = await (await admin.request.get(prefs)).json()
      const open = async (direction,layout='single',animate=true) => {
        assert((await admin.request.put(prefs,{data:{...defaults,direction,layout,swipe:true,animate}})).ok())
        await admin.goto('about:blank')
        await admin.goto(base+'/#/book/'+book.id+'/read?incognito=true')
        await admin.getByAltText('第 1 页',{exact:true}).waitFor()
      }
      const shown = n => admin.getByAltText('第 '+n+' 页',{exact:true}).waitFor()
      await admin.setViewportSize({width:811,height:1291})
      await open('ltr')
      assert.deepEqual(await admin.locator('.comic-frame img').evaluate(img => [img.width,img.height,getComputedStyle(img).objectFit]),[811,1291,'contain'])
      await admin.keyboard.press('m')
      await admin.locator('.page-number').click()
      await admin.locator('.jump-page').fill('4')
      await admin.mouse.click(750,540)
      await shown(2)
      assert.equal(await admin.locator('.jump-page').count(),0,'点击正文应退出跳页输入')
      await admin.keyboard.press('s')
      const box = await admin.locator('.reader-options').boundingBox()
      assert(box.width <= 350 && box.height <= 400, JSON.stringify(box))
      await admin.keyboard.press('Escape')
      for (const [direction,layout,x,y] of [['ltr','single',1,0], ['rtl','paired',-1,0], ['vertical','single',0,1]]) {
        await open(direction, layout)
        const turn = async (key, target, sign) => {
          await admin.keyboard.press(key)
          await shown(target)
          const frames = await admin.evaluate(() => {
            const stage = document.querySelector('.reader-stage')
            return stage.getAnimations({subtree:true}).map(a => {
              const frames = a.effect.getKeyframes()
              const start = new DOMMatrix(frames[0].transform)
              const end = new DOMMatrix(frames.at(-1).transform)
              return [Math.sign(start.m41-end.m41), Math.sign(start.m42-end.m42)]
            })
          })
          assert.deepEqual(frames,Array(2).fill([sign*x || 0, sign*y || 0]))
          await admin.waitForFunction(() => !document.querySelector('.reader-stage').getAnimations({subtree:true}).length)
          assert.equal(await admin.locator('.reader-stage img').count(),layout === 'paired' ? 2 : 1)
        }
        await turn('PageDown',layout==='paired'?3:2,1)
        await turn('PageUp',1,-1)
      }
      await admin.emulateMedia({reducedMotion:'reduce'})
      await admin.keyboard.press('PageDown')
      await shown(2)
      assert.equal(await admin.locator('.reader-stage img').count(),1)
      return
    }
    if (process.argv.includes('--reader-interactions')) {
      admin.setDefaultTimeout(5000)
      // This case requires warmup, which is disabled on metered links.
      await admin.addInitScript(() => Object.defineProperty(navigator, 'connection', {
        value:Object.assign(new EventTarget(), {effectiveType:'4g', downlink:20})
      }))
      await admin.locator('.shelf-ready .card').first().waitFor()
      const book = (await fixtureBooks(admin, base)).find(b => b.pages >= 4 && b.source.endsWith('.cbz'))
      const prefs = base + '/api/me/reader-preferences'
      const defaults = await (await admin.request.get(prefs)).json()
      const shown = n => admin.getByAltText('第 '+n+' 页', {exact:true}).waitFor()
      await verifySessionFullscreen(admin, base, book)
      async function open(direction, swipe = true, scale = 'screen') {
        assert((await admin.request.put(prefs, {data:{...defaults, direction, swipe, scale}})).ok())
        await admin.goto('about:blank')
        await admin.goto(base+'/#/book/'+book.id+'/read?incognito=true')
        await shown(1)
      }
      async function drag(x, y) {
        await admin.mouse.move(640, 360)
        await admin.mouse.down()
        await admin.mouse.move(x, y, {steps:10})
        await admin.mouse.up()
      }
      await admin.setViewportSize({width:360,height:780})
      await open('ltr',true,'height')
      const surface = admin.locator('.reader-stage')
      await admin.locator('.comic-frame > img').evaluate(img=>img.decode())
      assert(await surface.evaluate(el=>!document.fullscreenElement && el.scrollWidth>el.clientWidth))
      await admin.mouse.move(260,350)
      await admin.mouse.down()
      await admin.mouse.move(120,350,{steps:8})
      await admin.mouse.up()
      await shown(2)
      await admin.keyboard.press('f')
      await admin.waitForFunction(()=>!!document.fullscreenElement)
      await admin.mouse.move(80,350)
      await admin.mouse.down()
      await admin.mouse.move(210,350,{steps:6})
      await admin.mouse.up()
      await shown(1)
      await admin.keyboard.press('f')
      await admin.waitForFunction(()=>!document.fullscreenElement)
      const touch = await admin.context().newCDPSession(admin)
      const finger = (type,x,y)=>touch.send('Input.dispatchTouchEvent',{type,touchPoints:x===undefined?[]:[{x,y}]})
      await touch.send('Emulation.setTouchEmulationEnabled',{enabled:true})
      try {
        await open('ltr',true,'height')
        await admin.emulateMedia({colorScheme:'light',reducedMotion:'reduce'})
        const canvas = () => surface.evaluate(el=>getComputedStyle(el).backgroundColor)
        assert.equal(await canvas(),await admin.evaluate(()=>getComputedStyle(document.body).backgroundColor))
        await finger('touchStart',180,340)
        await finger('touchEnd')
        await admin.locator('.reader-top').waitFor()
        assert(await admin.evaluate(()=>!document.fullscreenElement),'点击画面不应触发全屏')
        await admin.getByRole('button',{name:'阅读设置'}).click()
        const settings = admin.locator('.reader-options')
        await settings.waitFor()
        await checkTextContrast(settings.locator('label,strong'),'.reader-options')
        await checkTextContrast(admin.locator('.reader-top > a'),'.reader-top')
        assert.equal(await settings.evaluate(el=>el.getAnimations().length),0)
        const background = settings.getByRole('combobox',{name:'背景颜色'})
        assert.equal(await background.inputValue(),'auto')
        const lightCanvas = await canvas()
        await admin.emulateMedia({colorScheme:'dark'})
        await admin.waitForFunction(light=>getComputedStyle(document.body).backgroundColor !== light,lightCanvas)
        await checkTextContrast(settings.locator('label,strong'),'.reader-options')
        assert.equal(await canvas(),await admin.evaluate(()=>getComputedStyle(document.body).backgroundColor))
        await background.selectOption('white')
        await admin.locator('.reader-stage[data-background=white]').waitFor()
        assert.equal(await canvas(),'rgb(255, 255, 255)')
        await admin.emulateMedia({colorScheme:'light',reducedMotion:'no-preference'})
        await open('ltr',true,'height')
        await finger('touchStart',270,340)
        await finger('touchMove',120,340)
        await finger('touchEnd')
        await admin.waitForFunction(()=>document.querySelector('.reader-stage').scrollLeft>0)
        assert(await admin.getByAltText('第 1 页',{exact:true}).isVisible())
        await surface.evaluate(el=>el.scrollLeft=el.scrollWidth)
        await finger('touchStart',270,340)
        await finger('touchMove',120,340)
        await finger('touchEnd')
        await shown(2)
        await open('rtl')
        await admin.keyboard.press('m')
        const rtl = admin.getByRole('slider',{name:'页码'})
        const box = await rtl.boundingBox()
        await finger('touchStart',box.x+box.width-4,box.y+12)
        await finger('touchMove',box.x+4,box.y+12)
        await admin.locator('.scrub-preview img').evaluate(img=>img.decode())
        assert.equal(await rtl.inputValue(),String(book.pages))
        assert(await admin.getByAltText('第 1 页',{exact:true}).isVisible())
        assert(await admin.locator('.scrub-preview').evaluate(el=>el.getBoundingClientRect().left>=0))
        await finger('touchEnd')
        await shown(book.pages)
      } finally {
        await touch.send('Emulation.setTouchEmulationEnabled',{enabled:false})
        await touch.detach()
      }
      await admin.setViewportSize({width:1280,height:720})
      await open('ltr')
      await admin.keyboard.press('m')
      const slider = admin.getByRole('slider',{name:'页码'})
      const track = await slider.boundingBox()
      await admin.mouse.move(track.x+6,track.y+track.height/2)
      await admin.mouse.down()
      await admin.mouse.move(track.x+track.width-6,track.y+track.height/2,{steps:12})
      await admin.locator('.scrub-preview img').evaluate(img=>img.decode())
      assert.equal(await slider.inputValue(),String(book.pages))
      assert(await admin.getByAltText('第 1 页',{exact:true}).isVisible())
      await admin.mouse.up()
      await shown(book.pages)
      await slider.fill('1')
      await shown(1)
      await admin.mouse.move(track.x+track.width/2,track.y+track.height/2)
      await admin.mouse.down()
      await admin.keyboard.press('Escape')
      await admin.mouse.up()
      assert.equal(await slider.inputValue(),'1')
      assert.equal(await admin.locator('.scrub-preview').count(),0)
      await admin.locator('.page-number').click()
      await admin.locator('.jump-page').fill('3')
      await admin.mouse.click(640,360)
      assert.equal(await admin.locator('.jump-page').count(), 0)
      await admin.keyboard.press('m')
      assert.equal(await admin.locator('.jump-page').count(), 0, '收起再显示工具栏后仍在编辑页码')
      assert.match(await admin.locator('.reader-bottom output').innerText(), /^1 \//)
      await admin.keyboard.press('m')
      await drag(200, 360)
      await shown(2)
      await drag(1080, 360)
      await shown(1)
      await drag(590, 460)
      await shown(1)
      await admin.mouse.click(1080, 360)
      await shown(2)
      await open('rtl')
      await drag(1080, 360)
      await shown(2)
      await open('vertical',true,'width')
      assert(await surface.evaluate(el=>el.scrollHeight>el.clientHeight))
      await drag(640, 140)
      await shown(2)
      await open('ltr',true,'original')
      await drag(200,360)
      await shown(2)
      await open('ltr', false)
      const warm = admin.waitForResponse(response => response.url().includes('/pages/2?') && response.url().includes('warm=1'))
      await drag(450, 360)
      await admin.keyboard.press('ArrowRight')
      await shown(2)
      assert.equal((await warm).status(), 204)

      const attempts = new Map()
      await admin.route('**/pages/*?*thumbnail=1*', route => {
        const n = Number(new URL(route.request().url()).pathname.split('/').pop())
        attempts.set(n, (attempts.get(n) || 0) + 1)
        if (n === 1 && attempts.get(n) === 1) return route.abort()
        if (n === 3 && attempts.get(n) <= 3) return route.fulfill({status:503})
        return route.continue()
      })
      const diagnostic = admin.waitForResponse(r => r.url()===base+'/api/me/diagnostics' && r.request().postDataJSON().kind==='thumbnail')
      await admin.keyboard.press('t')
      const grid = admin.locator('.preview-grid button')
      await grid.nth(2).locator('.retry').waitFor()
      const sample = await diagnostic
      assert.equal(sample.status(),204)
      assert.equal(sample.request().postDataJSON().failed,true)
      assert(!sample.request().postData().includes(book.id))
      assert.equal(attempts.get(1), 2)
      assert.equal(attempts.get(3), 3)
      await grid.first().locator('img').evaluate(img => img.decode())
      await grid.nth(2).click()
      await grid.nth(2).locator('img').evaluate(img => img.decode())
      await grid.nth(2).click()
      await shown(3)
      // Closing the grid should stop an outstanding transfer, even if the
      // server hasn't sent the first byte of the thumbnail yet.
      const preview = '**/pages/1?*thumbnail=1*'
      let release
      const gate = new Promise(resolve => { release = resolve })
      await admin.route(preview, async route => {
        await gate
        await route.continue()
      }, {times:1})
      try {
        const requested = admin.waitForRequest(preview)
        await admin.keyboard.press('t')
        const request = await requested
        const canceled = admin.waitForEvent('requestfailed', {predicate:r => r === request})
        await admin.keyboard.press('Escape')
        await canceled
        await shown(3)
      } finally {
        release()
        await admin.unrouteAll({behavior:'ignoreErrors'})
      }
      // Delay decode without slowing the network. The browser must report the
      // response ID of this page, not a prefetched image or the diagnostic POST.
      await admin.addInitScript(() => {
        const decode = HTMLImageElement.prototype.decode
        HTMLImageElement.prototype.decode = async function () {
          await decode.call(this)
          if (this.src.includes('/pages/1?')) await new Promise(resolve => setTimeout(resolve, 1550))
        }
      })
      await admin.route('**/pages/1?*', route => route.continue())
      const original = admin.waitForResponse(r => r.url().includes('/pages/1?') && !r.url().includes('warm=1'))
      const slowPage = admin.waitForResponse(r => r.url()===base+'/api/me/diagnostics' && r.request().postDataJSON().kind==='page')
      await open('ltr')
      const response = await slowPage
      const data = response.request().postDataJSON()
      assert.equal(response.status(), 204)
      assert(!data.failed && data.ready >= 1500)
      assert(data.requestId && data.requestId === (await original).headers()['x-request-id'])
      return
    }
    if (process.argv.includes('--comic-buffer')) {
      admin.setDefaultTimeout(5000)
      await admin.locator('.shelf-ready .card').first().waitFor()
      const book = (await fixtureBooks(admin, base)).find(b => b.pages >= 4)
      let release
      const gate = new Promise(resolve => { release = resolve })
      const pending = admin.waitForRequest(/\/pages\/2\?/)
      await admin.route('**/pages/2?*', async route => {
        await gate
        await route.continue()
      })
      await admin.goto(base+'/#/book/'+book.id+'/read?incognito=true')
      const shown = n => admin.getByAltText('第 '+n+' 页', {exact:true})
      await shown(1).waitFor()
      await pending
      await admin.keyboard.press('PageDown')
      await admin.getByRole('status', {name:'正在加载第 2 页'}).waitFor()
      assert(await shown(1).isVisible())
      await admin.keyboard.press('PageDown')
      await shown(3).waitFor()
      release()
      await admin.keyboard.press('m')
      await admin.locator('.page-number').click()
      await admin.getByRole('spinbutton').fill('1')
      await admin.keyboard.press('Enter')
      await shown(1).waitFor()
      assert.equal(await admin.locator('.comic-frame img').count(), 1)
      return
    }
    if (mixed) {
      admin.setDefaultTimeout(5000)
      await admin.locator('.shelf-ready .card').first().waitFor()
      const [source] = await (await admin.request.get(base + '/api/libraries')).json()
      assert.match(source.id, /^(?=.*[0-9])(?=.*[A-Z])[0-9A-HJKMNP-TV-Z]{8}$/)
      for (const path of ['/library/1', '/library/1/volumes', '/library/1/series/Moon', '/library/UNKNOWN', '/library/' + source.id + '00000']) {
        await admin.goto(base + '/#' + path)
        await admin.getByRole('alert').filter({hasText:'书库不可用'}).waitFor()
        assert.equal(new URL(admin.url()).hash, '#' + path)
        assert.equal(await admin.locator('main .card').count(), 0)
      }
      await admin.goto(base + '/#/library/' + source.id)
      await admin.getByRole('link',{name:'按卷册浏览'}).waitFor()
      assert.equal(new URL(admin.url()).hash, '#/library/'+source.id)
      const cards = admin.locator('.shelf-ready .card')
      await cards.filter({hasText:'Amber Coast'}).waitFor()
      assert.equal(await cards.count(), 6, '2 个目录和 4 本散本')
      const sort = admin.getByRole('button',{name:'系列排序', exact:true})
      await sort.click()
      await admin.getByRole('button',{name:'入库时间降序'}).click()
      await cards.locator('.sort-note').nth(5).waitFor()
      assert((await cards.locator('.sort-note').allTextContents()).every(text=>/^入库 \d{4}-/.test(text)))
      await sort.click()
      await admin.getByRole('button',{name:'默认排序',exact:true}).click()
      await cards.locator('.sort-note').first().waitFor({state:'detached'})
      await admin.setViewportSize({width:2216,height:1292})
      const grid = await admin.locator('.shelf-ready').boundingBox()
      assert(grid.width > 1850, '宽屏书架应铺满工作区')
      await admin.getByRole('button',{name:'筛选',exact:true}).click()
      await admin.getByLabel('首字母').selectOption('A')
      await admin.waitForURL(/initial=A/)
      await admin.getByText('散本 1 本',{exact:false}).waitFor()
      const loose = cards.filter({hasText:'Amber Coast'})
      await loose.press('Enter')
      await admin.waitForURL(/#\/book\//)
      await admin.locator('main .action-btn.primary').waitFor()
      assert.equal(await admin.locator('.hero-toolbar .series-name,main details').count(), 0)
      await admin.locator('.book-dates time').first().waitFor()
      assert.doesNotMatch(await admin.locator('.book-hero').innerText(), /来源|\.cbz|CBZ/i)
      assert(new URL(admin.url()).hash.includes('shelf=/library/'+source.id))
      const editBook = admin.getByRole('button',{name:'编辑元数据与封面'})
      await editBook.click()
      const tagInput = admin.locator('.tag-editor input')
      const tags = ['艺术家:橙', 'group:海岸', '角色：星', 'parody:星', '女性:青', 'male:蓝', '其他:旅行', '语言:中文',
        ...Array.from({length:13}, (_,i) => '样本'+i)]
      await tagInput.fill(tags.join('，'))
      const saveTags = admin.getByRole('button',{name:'保存标签'})
      await saveTags.click()
      await admin.locator('.inline-tags a').nth(20).waitFor()
      assert.equal(await admin.locator('.inline-tags button').count(), 0)
      const groups = admin.locator('.inline-tags > div')
      assert.deepEqual(await groups.locator('dt').allTextContents(), ['作者 / 团队','角色 / 原作','女性','男性','其他'])
      assert(await groups.evaluateAll(rows => rows.every((row,i) =>
        !i || row.getBoundingClientRect().top >= rows[i-1].getBoundingClientRect().bottom)), '每组标签应单独占行')
      assert.deepEqual(await groups.nth(1).locator('a').allTextContents(), ['星','星'])
      assert.deepEqual(await groups.nth(2).locator('a').allTextContents(), ['青'])
      await groups.last().getByText('语言:中文', {exact:true}).waitFor()
      const filterTags = await admin.locator('.inline-tags a').evaluateAll(links => links.map(link => {
        const [path, query] = link.hash.slice(1).split('?')
        return [path, new URLSearchParams(query).get('tag')]
      }))
      assert.deepEqual(filterTags.sort(), tags.map(tag => ['/library/'+source.id, tag]).sort())
      await editBook.click()
      await admin.getByRole('button',{name:'移除 样本0',exact:true}).click()
      await admin.getByRole('button',{name:'编辑元数据',exact:true}).click()
      await admin.getByLabel('手工设置简介').check()
      const summaryDraft = admin.getByRole('textbox',{name:'简介',exact:true})
      await summaryDraft.fill('保留独立的编辑草稿')
      await saveTags.click()
      await admin.locator('.inline-tags a').nth(20).waitFor({state:'detached'})
      assert.equal(await admin.locator('.inline-tags a').count(),20)
      assert.equal(await summaryDraft.inputValue(), '保留独立的编辑草稿')
      await tagInput.fill('新增')
      await admin.getByRole('button',{name:'保存元数据'}).click()
      await admin.locator('.book-summary').filter({hasText:'保留独立的编辑草稿'}).waitFor()
      assert.equal(await tagInput.inputValue(), '新增')
      await saveTags.click()
      await admin.locator('.tag-editor').waitFor({state:'detached'})
      await admin.locator('.inline-tags a').filter({hasText:'新增'}).waitFor()
      assert.doesNotMatch(await admin.locator('.book-submeta').innerText(), /第.*卷/)
      await admin.goBack()
      await admin.locator('.shelf-ready .card:focus').filter({hasText:'Amber Coast'}).waitFor()
      assert.equal(await cards.count(),2)
      await admin.getByRole('button',{name:'首字母 A ×'}).click()
      await admin.getByRole('button',{name:'筛选',exact:true}).click()
      await cards.filter({hasText:'Fern Valley'}).waitFor()
      await cards.filter({hasText:'2 卷'}).click()
      await admin.waitForURL(/series\/Atlas/)
      await admin.locator('.shelf-ready .volume-card').first().waitFor()
      assert.equal(await cards.count(), 2)
      assert.equal(await admin.getByText('下载系列').count(), 0)
      assert.equal(await cards.locator('.series-name').count(), 0)
      await admin.getByRole('button',{name:'排序',exact:true}).click()
      await admin.getByRole('button',{name:'页数降序'}).click()
      await admin.waitForURL(/sort=pages-desc/)
      await admin.locator('.shelf-ready .volume-card').first().waitFor()
      await admin.locator('.volume-card input').first().check({force:true})
      await admin.getByRole('button',{name:'标记已读',exact:true}).click()
      await cards.first().getByRole('img',{name:'已读'}).waitFor()
      assert.equal(await cards.locator('.read-badge').count(),1)
      await admin.goBack()
      await admin.locator('.shelf-ready .volume-card .read-badge').waitFor()
      for (const width of [2216,1280,768,390]) {
        await admin.setViewportSize({width, height:844})
        await admin.evaluate(() => document.fonts.ready)
        const y = (await cards.first().boundingBox()).y
        console.log({width,y})
        assert(y <= (width >= 1280 ? 340 : 380))
        assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      }
      await admin.getByRole('button',{name:'编辑系列资料'}).click()
      await admin.getByRole('button',{name:'恢复首卷封面'}).waitFor()
      const alias = admin.getByRole('textbox',{name:'别名'})
      await alias.fill('Atlas, 2')
      await alias.press('Enter')
      await admin.getByRole('button',{name:'移除 Atlas, 2'}).waitFor()
      await admin.keyboard.press('Escape')
      await admin.goBack()
      await admin.getByRole('link',{name:'按卷册浏览'}).click()
      await admin.waitForURL(url => url.hash.startsWith('#/library/'+source.id+'/volumes'))
      await admin.locator('.shelf-ready .volume-card').first().waitFor()
      assert.equal(await cards.count(), 7)
      const bookPath = (await cards.first().getAttribute('href')).split('?')[0]
      await admin.goto(base + '/' + bookPath + '?shelf=/library/1?page=7')
      await admin.locator('main .action-btn.primary').waitFor()
      assert.equal(new URL(admin.url()).hash, bookPath + '?shelf=/library/1?page=7')
      assert(!(await admin.locator('.hero-toolbar a[aria-label="返回"]').getAttribute('href')).includes('page=7'))
      for (const href of await admin.locator('.book-actions a[href*="/read"]').evaluateAll(links => links.map(link => link.href))) {
        assert(!href.includes('shelf='))
      }
      await admin.setViewportSize({width:1327,height:1292})
      await checkCatalogRetry(admin, base)
      return
    }
    if (liveShelf) {
      await admin.locator('.shelf-ready .volume-card .card').first().waitFor()
      await verifyStickyPager(admin, base)
      const credentialFile = path.join(temp, 'shelf-credentials.json')
      fs.writeFileSync(credentialFile, JSON.stringify({email:'admin@example.test', password:'test-reader'}), {mode:0o600})
      const args = [path.join(root, 'scripts/check-live-shelf.cjs'), base, credentialFile]
      const options = {cwd:root, stdio:'inherit'}
      execFileSync(process.execPath, args, options)
      for (const {id, pages} of await fixtureBooks(admin, base)) {
        assert((await admin.request.put(`${base}/api/books/${id}/progress`, {data:pages})).ok())
      }
      execFileSync(process.execPath, [...args, '--all-read'], options)
      return
    }
    if (firstImport) return await verifyFirstImport(admin, base, temp)
    if (process.argv.includes('--scan-checkpoint-refresh')) {
      await admin.locator('.shelf-ready .volume-card .card').first().waitFor()
      const title = '分批入库样书'
      fs.copyFileSync(path.join(libraryPath, 'Fern Valley.cbz'), path.join(libraryPath, title + '.cbz'))
      let holdCompletion = true
      await admin.route('**/api/tasks/status?jobId=*', async route => {
        const response = await route.fetch()
        const task = await response.json()
        if (holdCompletion) task.state = 'running'
        await route.fulfill({response, json:task})
      })
      const scanButton = admin.getByRole('button', {name:'扫描全部书库', exact:true})
      await scanButton.click()
      await admin.getByRole('button',{name:'确认扫描',exact:true}).click()
      await admin.locator('.shelf-ready .volume-card .card').filter({hasText:title}).waitFor({timeout:6000})
      assert(await scanButton.isDisabled(), 'The scan should still be running when the new card appears')
      holdCompletion = false
      await admin.getByText(/扫描完成，/).waitFor({timeout:6000})
      return
    }
    if (process.argv.includes('--empty-shelf-scan')) {
      await admin.locator('.volume-card .card').first().waitFor()
      await admin.route(/\/api\/books\?/, route => route.fulfill({json:{items:[], total:0}}))
      await admin.route('**/api/tasks/status', route => route.fulfill({json:{state:'running', id:1, scanRunning:true}}))
      await admin.route('**/api/tasks/status', route => route.fulfill({status:503}), {times:1})
      await admin.reload()
      await admin.getByRole('link', {name:'查看扫描进度', exact:true}).waitFor({timeout:4000})
      await admin.route(/\/api\/series\?/, route => route.fulfill({json:{items:[], total:0}}))
      await admin.getByRole('link', {name:'按系列浏览'}).click()
      await admin.getByRole('link', {name:'查看扫描进度', exact:true}).waitFor({timeout:4000})
      await admin.unroute('**/api/tasks/status')
      await admin.route('**/api/tasks/status', route => route.fulfill({json:{state:'done', id:1}}))
      await admin.getByText('没有找到系列', {exact:true}).waitFor({timeout:6000})
      return
    }
    if (process.argv.includes('--mihon-browser-links')) {
      await admin.locator('.volume-card .card').filter({hasText:'Moon Atlas'}).waitFor()
      const books = await fixtureBooks(admin, base)
      const book = books.find(item => item.title === 'Moon Atlas')
      const list = await admin.request.post(base + '/api/readlists', {data:{name:'Mihon 书单', books:[book.id]}})
      assert(list.ok())
      const {id} = await list.json()
      const seriesID = book.libraryId + '-' + Buffer.from(book.series).toString('base64url')
      await admin.goto(base + '/series/' + seriesID)
      await admin.locator('.volume-card .card').filter({hasText:book.title}).waitFor()
      await admin.goto(base + '/readlists/' + id)
      await admin.getByRole('heading', {name:'Mihon 书单', exact:true}).waitFor()
      await admin.getByRole('link', {name:book.title, exact:true}).waitFor()
      await admin.goto(base + '/books/' + book.id)
      await admin.getByRole('heading', {name:book.title, exact:true}).waitFor()
      await admin.getByRole('link', {name:'阅读', exact:true}).click()
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
      console.log('Mihon 网页入口通过，系列、书单及卷册可打开，第一页已解码。')
      return
    }
    if (process.argv.includes('--library-collections')) {
      await admin.locator('main .card').first().waitFor()
      const librariesURL = base + '/api/libraries'
      const primaryURL = librariesURL + '/' + await primaryLibraryID(admin, base)
      await admin.setViewportSize({width:390,height:844})
      await admin.goto(base + '/#/manage/libraries')
      const primary = admin.getByRole('switch', {name:'我的书库 整理合集',exact:true})
      await primary.waitFor()
      assert(!(await primary.isChecked()))
      await admin.route(primaryURL, route => route.fulfill({status:503, body:'稍后再试'}), {times:1})
      await primary.click()
      await admin.getByRole('alert').filter({hasText:'稍后再试'}).waitFor({timeout:3000})
      assert(!(await primary.isChecked()))
      const toggle = async (control, url, expected) => {
        const saved = admin.waitForResponse(r => r.url() === url && r.request().method() === 'PATCH')
        await control.click()
        const response = await saved
        assert.equal(response.status(), 200)
        assert.equal((await response.json()).autoCollections, expected)
        await admin.locator('.lib-card [role=switch][aria-checked="'+expected+'"]').first().waitFor()
        assert.equal(await admin.locator('.batch-toolbar').count(), 0)
      }
      await toggle(primary, primaryURL, true)
      await toggle(primary, primaryURL, false)
      await admin.reload()
      await primary.waitFor()
      assert(!(await primary.isChecked()))
      assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      const directory = path.join(temp, 'gallery')
      fs.mkdirSync(directory)
      fs.copyFileSync(path.join(libraryPath, 'Fern Valley.cbz'), path.join(directory, 'Gallery.cbz'))
      await admin.locator('main').getByRole('button', {name:'添加书库'}).click()
      await admin.getByLabel('书库名称', {exact:true}).fill('Gallery')
      await admin.getByLabel('服务器上的绝对目录').fill(directory)
      const createSwitch = admin.getByRole('switch', {name:'整理合集',exact:true})
      assert(!(await createSwitch.isChecked()))
      const createImage = admin.getByRole('switch',{name:'以图搜漫',exact:true})
      assert(!(await createImage.isChecked()))
      await createImage.click()
      const {source:gallery} = await addLibraryFromForm(admin, base)
      assert.equal(gallery.autoCollections, false)
      assert.equal(gallery.imageSearch, true)
      await admin.locator('main .card').first().waitFor()
      assert.equal((await (await admin.request.get(base+'/api/work-series')).json()).total, 0)
      await admin.goto(base + '/#/manage/libraries')
      await admin.locator('.lib-card').filter({hasText:'Gallery'}).getByText('散本 1 本',{exact:true}).waitFor({timeout:3000})
      await toggle(primary, primaryURL, true)
      const credentials = {email:'gallery-reader@example.test',password:'reader-check'}
      assert((await admin.request.post(base + '/api/users', {data:credentials})).ok())
      const reader = await browser.newPage()
      assert((await reader.request.post(base + '/api/login', {data:credentials})).ok())
      await skipGuide(reader,base)
      assert.equal((await reader.request.patch(primaryURL, {data:{autoCollections:false}})).status(),403)
      const sources = await (await admin.request.get(librariesURL)).json()
      assert.deepEqual(sources.map(s => s.autoCollections), [true,false])
      assert.deepEqual(sources.map(s => s.imageSearch), [false,true])
      assert.deepEqual((await (await admin.request.get(base+'/api/image-search/status')).json()).libraries,['Gallery'])
      const galleryImage = admin.getByRole('switch',{name:'Gallery 以图搜漫',exact:true})
      assert(await galleryImage.isChecked())
      await galleryImage.click()
      await admin.locator('.lib-card [aria-label="Gallery 以图搜漫"][aria-checked=false]').waitFor()
      await admin.reload()
      await galleryImage.waitFor()
      assert(!(await galleryImage.isChecked()))
      const status = await (await admin.request.get(base+'/api/image-search/status')).json()
      assert.deepEqual(status,{enabled:false,libraries:[],building:false,total:0,failed:0,indexed:0})
      assert(await admin.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
      return
    }
    if (previewCapacity) return await verifyPreviewCapacity(admin, base)
    if (process.argv.includes('--scan-schedule')) {
      admin.setDefaultTimeout(5000)
      await admin.setViewportSize({width:320,height:640})
      const schedule = base + '/api/admin/scan-schedule'
      let writes = 0
      admin.on('request',r=>{ if (r.url()===schedule && r.method()==='PUT') writes++ })
      await admin.goto(base + '/#/manage/libraries')
      const card=admin.locator('.lib-card').first()
      await card.waitFor()
      assert.equal(await admin.locator('.lib-card').getByRole('button',{name:/定时扫描/}).count(),0,'计划不应在单个书库内设置')
      const toolbar=admin.locator('.libs-toolbar-actions')
      const open=toolbar.getByRole('button',{name:/定时扫描/})
      const panel=admin.getByRole('region',{name:'定时扫描',exact:true})
      const concurrency=toolbar.getByRole('button',{name:'并发管理',exact:true})
      const other=admin.getByRole('region',{name:'并发管理'})
      const select=name=>panel.getByRole('combobox',{name,exact:true})
      const frequency=select('扫描频率')
      const hour=select('小时'), minute=select('分钟')
      const time=async value=>{
        const [h,m]=value.split(':')
        await hour.selectOption(h)
        await minute.selectOption(m)
      }
      const checkTime=async value=>assert.equal(await hour.inputValue()+':'+await minute.inputValue(),value)
      const save=panel.getByRole('button',{name:'保存',exact:true})
      const collapse=panel.getByRole('button',{name:'收起定时扫描',exact:true})
      const fits=async()=>{
        assert(await panel.evaluate(el=>el.scrollWidth<=el.clientWidth && document.documentElement.scrollWidth<=innerWidth),'定时扫描面板超宽')
      }
      const shot=async name=>{
        const dir=process.env.HAMANGO_CHECK_SCREENSHOTS
        if (dir) await admin.screenshot({path:path.join(dir,'schedule-'+name+'.png'),fullPage:true,animations:'disabled'})
      }
      const checkFocus=async()=>assert(await open.evaluate(el=>el===document.activeElement),'焦点应在定时扫描按钮')
      const expand=async()=>{
        assert.equal(await open.getAttribute('aria-expanded'),'false')
        await open.click()
        assert.equal(await admin.getByRole('dialog',{name:'定时扫描'}).count(),0,'定时扫描应在工具栏下方展开，不能弹出对话框')
        await panel.waitFor()
        assert.equal(await open.getAttribute('aria-expanded'),'true')
        assert.equal(await open.getAttribute('aria-controls'),'schedule-panel')
        assert.equal(await panel.getAttribute('id'),'schedule-panel')
        await checkFocus()
        const bar=await admin.locator('.libs-toolbar').boundingBox()
        const box=await panel.boundingBox()
        assert(box.y>=bar.y+bar.height && box.y+box.height<=(await card.boundingBox()).y,'面板应位于工具栏与书库卡之间')
        await fits()
      }
      const closed=async()=>{
        await panel.waitFor({state:'hidden'})
        assert.equal(await open.getAttribute('aria-expanded'),'false')
        await checkFocus()
      }
      const summary=async expected=>assert.match(await open.getAttribute('aria-label') || await open.innerText(),expected)
      const submit = async (data,expected) => {
        const result=admin.waitForResponse(r=>r.url()===schedule && r.request().method()==='PUT')
        await save.click()
        const response=await result
        assert.equal(response.status(),204)
        assert.deepEqual(response.request().postDataJSON(),data)
        await panel.getByRole('button',{name:'已保存',exact:true}).waitFor()
        assert.equal(await open.getAttribute('aria-expanded'),'true')
        await summary(expected)
        await fits()
        assert(!await card.locator('.lib-checkbox').isChecked())
      }
      await open.getByText('每周日 03:00',{exact:true}).waitFor()
      const initial=await admin.request.get(schedule)
      assert.equal(initial.status(),200)
      assert.deepEqual(await initial.json(),{mode:'weekly',time:'03:00',weekdays:[7]})
      const controls=await toolbar.getByRole('button').evaluateAll(nodes=>nodes.map(node=>node.getBoundingClientRect().top))
      assert.equal(controls.length,5)
      assert(controls[0]===controls[1] && controls[1]===controls[2] && controls[2]<controls[3] && controls[3]===controls[4],
        '窄屏工具栏应分为三项设置、两项操作两行')
      const height=await card.evaluate(el=>el.offsetHeight)
      await expand()
      assert.match(await panel.innerText(),/全部书库/)
      assert.match(await panel.innerText(),/增量/)
      assert.match(await panel.innerText(),/服务器本地时间/)
      const options=control=>control.locator('option').evaluateAll(nodes=>nodes.map(option=>option.value))
      const numbers=(start,count)=>Array.from({length:count},(_,i)=>String(i+start))
      const clockValues=count=>numbers(0,count).map(v=>v.padStart(2,'0'))
      assert.deepEqual(await options(hour),clockValues(24))
      assert.deepEqual(await options(minute),clockValues(60))
      await frequency.selectOption('daily')
      await time('08:06')
      await concurrency.click()
      await other.waitFor()
      assert(!await panel.isVisible())
      await expand()
      assert(!await other.isVisible())
      assert.equal(await concurrency.getAttribute('aria-expanded'),'false')
      assert.equal(await frequency.inputValue(),'daily')
      await checkTime('08:06')
      await minute.press('Escape')
      await closed()
      await expand()
      assert.equal(await frequency.inputValue(),'weekly')
      await checkTime('03:00')
      const monday = panel.getByRole('checkbox',{name:'周一'})
      const sunday = panel.getByRole('checkbox',{name:'周日'})
      assert(await sunday.isChecked())
      await monday.check()
      await panel.getByRole('button',{name:'取消',exact:true}).click()
      await closed()
      await expand()
      assert(!await monday.isChecked())
      await collapse.click()
      await closed()
      await expand()
      await open.click()
      await closed()
      assert.equal(writes,0)
      await expand()
      await frequency.selectOption('interval')
      const interval = panel.getByRole('spinbutton',{name:'间隔'})
      const unit = select('间隔单位')
      await unit.selectOption('minutes')
      await interval.fill('0')
      assert(await save.isDisabled())
      await interval.fill('525601')
      assert(await save.isDisabled())
      await interval.fill('25')
      await submit({mode:'interval',minutes:25},/25 分钟/)
      await unit.selectOption('hours')
      await interval.fill('2')
      await submit({mode:'interval',minutes:120},/2 小时/)
      await collapse.click()
      await expand()
      assert.equal(await unit.inputValue(),'hours')
      assert.equal(await interval.inputValue(),'2')
      await frequency.selectOption('daily')
      await time('08:06')
      await submit({mode:'daily',time:'08:06'},/每天 08:06/)
      assert.equal(await card.evaluate(el=>el.offsetHeight), height)
      await admin.route(schedule, route=>route.fulfill({status:503}),{times:1})
      await admin.reload()
      await toolbar.getByRole('button',{name:/重试/}).click()
      await open.getByText('每天 08:06',{exact:true}).waitFor()
      await expand()
      assert.equal(await frequency.inputValue(),'daily')
      await checkTime('08:06')
      await frequency.selectOption('weekly')
      await sunday.uncheck()
      assert(await save.isDisabled())
      await sunday.check()
      await monday.check()
      await time('22:19')
      await fits()
      await shot('weekly-mobile')
      await admin.route(schedule, route=>route.fulfill({status:503,body:'保存失败'}),{times:1})
      await save.click()
      await panel.getByRole('alert').waitFor()
      await summary(/每天 08:06/)
      assert(await sunday.isChecked() && await monday.isChecked())
      await checkTime('22:19')
      await submit({mode:'weekly',time:'22:19',weekdays:[1,7]},/一、日 22:19/)
      const reloadPlan=async expected=>{
        await admin.reload()
        await toolbar.getByRole('button',{name:expected}).waitFor()
        await expand()
      }
      await frequency.selectOption('monthly')
      const byDate=panel.getByRole('radio',{name:'按日期'})
      const byWeek=panel.getByRole('radio',{name:'按星期'})
      const day=select('每月日期'), week=select('每月次序'), weekday=select('每月星期')
      assert(await byDate.isChecked())
      assert.deepEqual(await options(day),numbers(1,31))
      await day.selectOption('31')
      await panel.getByText(/最后一天|月末/).waitFor()
      await time('02:35')
      await shot('date-mobile')
      await submit({mode:'monthly',time:'02:35',day:31},/每月 31 日 02:35/)
      assert(await open.evaluate(el=>el.scrollWidth<=el.clientWidth && Array.from(el.querySelectorAll('span')).every(span=>span.scrollWidth<=span.clientWidth)))
      await reloadPlan(/每月 31 日 02:35/)
      assert(await byDate.isChecked())
      assert.equal(await day.inputValue(),'31')
      await checkTime('02:35')
      await byWeek.check()
      assert.deepEqual(await options(week),[...numbers(1,5),'-1'])
      assert.deepEqual(await options(weekday),numbers(1,7))
      await week.selectOption('5')
      await weekday.selectOption('2')
      await time('08:05')
      await panel.getByText(/跳过/).waitFor()
      await fits()
      await shot('monthly-mobile')
      await week.selectOption('2')
      await submit({mode:'monthly',time:'08:05',week:2,weekday:2},/每月第 2 个周二 08:05/)
      await admin.setViewportSize({width:1280,height:800})
      await reloadPlan(/每月第 2 个周二 08:05/)
      assert(await byWeek.isChecked())
      assert.equal(await week.inputValue(),'2')
      assert.equal(await weekday.inputValue(),'2')
      await checkTime('08:05')
      await shot('monthly-desktop')
      await week.selectOption('-1')
      await weekday.selectOption('7')
      await time('03:00')
      const last={mode:'monthly',time:'03:00',week:-1,weekday:7}
      await submit(last,/每月最后一个周日 03:00/)
      await reloadPlan(/每月最后一个周日 03:00/)
      assert(await byWeek.isChecked())
      assert.equal(await week.inputValue(),'-1')
      assert.equal(await weekday.inputValue(),'7')
      await checkTime('03:00')
      for (const data of [{scanHours:24},{mode:'interval',minutes:0},{mode:'weekly',weekdays:[],time:'01:00'},
        {...last,day:1},{...last,week:6},{...last,weekday:0},{mode:'monthly',time:'03:00',week:1}])
        assert.equal((await admin.request.put(schedule, {data})).status(),400)
      const credentials = {email:'schedule-reader@example.test',password:'reader-check'}
      assert((await admin.request.post(base + '/api/users', {data:credentials})).ok())
      const reader = await browser.newPage()
      assert((await reader.request.post(base + '/api/login', {data:credentials})).ok())
      await skipGuide(reader,base)
      assert.equal((await reader.request.get(schedule)).status(),403)
      const denied = await reader.request.put(schedule, {data:{...last,week:1}})
      assert.equal(denied.status(), 403)
      const libraries = await (await admin.request.get(base + '/api/libraries')).json()
      assert(libraries.every(library=>!('scanSchedule' in library) && !('scanHours' in library)))
      assert.deepEqual(await (await admin.request.get(schedule)).json(),last)
      await frequency.selectOption('off')
      await submit({mode:'off'},/关闭/)
      return
    }
    if (startupRetry) {
      await admin.goto(base + '/#/tasks')
      const retry = admin.locator('.task-row.state-failed').filter({hasText:'全部书库'}).getByRole('button', {name:'重试', exact:true})
      await retry.waitFor()
      fs.renameSync(unavailablePath, libraryPath)
      const submitted = admin.waitForResponse(response =>
        new URL(response.url()).pathname === '/api/library/scan' && response.request().method() === 'POST')
      await retry.click()
      assert.equal((await submitted).status(), 202)
      await admin.waitForFunction(async () => (await (await fetch('/api/tasks')).json())[0]?.state === 'done')
      await admin.goto(base + '/#/library')
      await admin.locator('.volume-card .card').first().waitFor()
      return
    }
    await admin.locator('.volume-card .card').first().waitFor()
    if (process.argv.includes('--deep-scan') || process.argv.includes('--refresh-metadata') || process.argv.includes('--analyze-library')) {
      const metadata = process.argv.includes('--refresh-metadata')
      const analysis = process.argv.includes('--analyze-library')
      await admin.goto(base+'/#/manage/libraries')
      await admin.locator('.lib-checkbox').check()
      const request = admin.waitForResponse(r => r.url().includes('/api/library/scan?') && r.request().method() === 'POST')
      await admin.getByRole('button', {name:analysis ? '分析书库' : metadata ? '刷新元数据' : '深度扫描', exact:true}).click()
      const response = await request
      assert.equal(response.status(),202)
      const {id} = await response.json()
      await admin.waitForFunction(async id => {
        const tasks = await (await fetch('/api/tasks')).json()
        return tasks.some(task => task.id === id && task.state !== 'running')
      },id)
      const tasks = await (await admin.request.get(base+'/api/tasks')).json()
      const task = tasks.find(item => item.id === id)
      assert.equal(task.state,'done')
      assert.equal(task.libraryId, await primaryLibraryID(admin, base))
      assert.equal(task.kind, analysis ? 'analysis' : metadata ? 'metadata' : 'deep')
      assert.equal(task.report.openReasons[analysis ? 'analysis' : metadata ? 'metadata' : 'forced'],task.report.books)
      if (metadata) {
        const archive = path.join(temp, '.local/library/Amber Coast.cbz')
        const original = fs.readFileSync(archive)
        fs.writeFileSync(archive, 'invalid archive')
        const failed = await admin.request.post(base+'/api/library/scan', {params:{library:task.libraryId, kind:'metadata'}})
        assert.equal(failed.status(), 202)
        const failedJob = await failed.json()
        await admin.goto(base+'/#/tasks')
        const card = admin.locator('.task-row').filter({has:admin.getByText('#'+failedJob.id, {exact:true})})
        const retry = card.getByRole('button', {name:'重试', exact:true})
        await retry.waitFor()
        fs.writeFileSync(archive, original)
        const restarted = admin.waitForResponse(response => {
          const url = new URL(response.url())
          return url.pathname === '/api/library/scan' && response.request().method() === 'POST'
        })
        await retry.click()
        const result = await restarted
        assert.equal(result.status(), 202)
        const retriedJob = await result.json()
        assert.notEqual(retriedJob.id, failedJob.id)
        await admin.waitForFunction(async ({id, library}) => {
          const tasks = await (await fetch('/api/tasks')).json()
          return tasks.some(task => task.id === id && task.state === 'done' && task.libraryId === library && task.kind === 'metadata')
        }, {id: retriedJob.id, library: task.libraryId})
      }
      return
    }
    if (process.argv.includes('--remove-library')) {
      const directory = path.join(temp, 'removable')
      fs.mkdirSync(directory)
      const file = path.join(directory, 'Copy.cbz')
      const bytes = fs.readFileSync(path.join(temp, '.local/library/Amber Coast.cbz'))
      fs.writeFileSync(file, bytes)
      const endpoint = base+'/api/libraries'
      async function add() {
        const response = await admin.request.post(endpoint, {data:{name:'可移除书库',path:directory}})
        const {source, jobId} = await createdLibrary(response)
        await waitForScan(admin, jobId)
        return source
      }
      const source = await add()
      const credentials = {email:'remove-check@example.test',password:'reader-check'}
      assert((await admin.request.post(base+'/api/users', {data:credentials})).ok())
      const ordinary = await browser.newPage()
      assert((await ordinary.request.post(base+'/api/login', {data:credentials})).ok())
      await skipGuide(ordinary,base)
      assert.equal((await ordinary.request.delete(endpoint+'/'+source.id)).status(),403)
      const mainKey = await primaryLibraryID(admin, base)
      assert.equal((await admin.request.delete(endpoint+'/'+mainKey)).status(),409)
      const books = await fixtureBooks(admin, base)
      const old = books.find(book => book.source === 'Copy.cbz')
      const retained = books.find(book => book.title === 'Amber Coast')
      assert((await admin.request.put(base+'/api/books/'+old.id+'/progress', {data:2})).ok())
      const list = await admin.request.post(base+'/api/readlists', {data:{name:'跨库书单',books:[old.id,retained.id]}})
      assert(list.ok(), await list.text())
      const created = await list.json()
      fs.renameSync(directory, directory+'-offline')
      const job = await (await admin.request.post(base+'/api/library/scan?library='+source.id)).json()
      await admin.waitForFunction(async id => (await (await fetch('/api/tasks')).json()).some(task => task.id === id && task.state === 'warning'), job.id)
      fs.renameSync(directory+'-offline', directory)
      const taskTab = await browser.newPage({storageState:await admin.context().storageState()})
      await taskTab.goto(base+'/#/tasks')
      const openTask = taskTab.locator('.task-row').filter({has:taskTab.getByText('#'+job.id, {exact:true})})
      await openTask.getByRole('button', {name:'重试'}).waitFor()
      await admin.setViewportSize({width:320,height:568})
      await admin.goto(base+'/#/manage/libraries')
      await admin.reload()
      await admin.getByRole('checkbox', {name:'选择 可移除书库',exact:true}).check()
      await admin.getByRole('button', {name:'移除',exact:true}).click()
      await admin.getByRole('dialog').getByRole('button', {name:'取消',exact:true}).click()
      assert((await admin.request.get(base+'/api/books/'+old.id+'/progress')).ok())
      await admin.getByRole('button', {name:'移除',exact:true}).click()
      await admin.getByRole('button', {name:'确认移除',exact:true}).click()
      await admin.getByRole('link', {name:'可移除书库',exact:true}).first().waitFor({state:'hidden'})
      await taskTab.evaluate(()=>document.dispatchEvent(new Event('visibilitychange')))
      await openTask.getByText('书库已移除', {exact:true}).waitFor({timeout:3000})
      assert.equal(await openTask.getByRole('button').count(),0)
      await taskTab.close()
      assert(bytes.equals(fs.readFileSync(file)))
      assert.equal((await admin.request.get(base+'/api/books/'+old.id+'/progress')).status(),404)
      const updated = (await (await admin.request.get(base+'/api/readlists')).json()).find(item => item.id === created.id)
      assert.deepEqual(updated.books,[retained.id])
      assert(updated.revision > created.revision)
      const replacement = await add()
      assert.notEqual(replacement.id, source.id)
      const after = await fixtureBooks(admin, base)
      assert.notEqual(after.find(book => book.source === 'Copy.cbz').id,old.id)
      await admin.goto(base+'/#/tasks')
      const previousTask = admin.locator('.task-row').filter({has:admin.getByText('#'+job.id, {exact:true})})
      await previousTask.getByText('书库已移除', {exact:true}).waitFor({timeout:3000})
      assert.equal(await previousTask.getByRole('button').count(),0)
      await stop(server)
      await start()
      const restarted = await (await admin.request.get(endpoint)).json()
      assert(restarted.some(item => item.id === replacement.id))
      assert(!restarted.some(item => item.id === source.id))
      return
    }
    if (process.argv.includes('--reader-permissions')) {
      admin.setDefaultTimeout(5000)
      for (let index=1; index<=24; index++) {
        const directory = path.join(temp, 'reader-library-' + index)
        fs.mkdirSync(directory)
        const response = await admin.request.post(base + '/api/libraries', {
          data:{name:index === 24 ? '超长书库名称'.repeat(14) : `授权书库 ${String(index).padStart(2,'0')}`, path:directory},
        })
        assert(response.ok(), '创建授权样本书库 HTTP ' + response.status())
      }
      const sources = await (await admin.request.get(base + '/api/libraries')).json()
      const {createServer} = await import(require.resolve('vite', {paths:[path.join(root,'web')]}))
      const previousBackend = process.env.HAMANGO_BACKEND
      process.env.HAMANGO_BACKEND = base
      let frontend
      try {
        frontend = await createServer({root:path.join(root,'web'), server:{port:0}, logLevel:'error'})
        await frontend.listen()
        const origin = frontend.resolvedUrls.local[0].replace(/\/$/,'')
        await admin.goto(origin + '/#/manage/readers/new')
        const table = admin.getByRole('table',{name:'用户管理'})
        const administrator = table.getByRole('row').filter({hasText:'admin@example.test'})
        const adminAccess = administrator.getByRole('button',{name:/可访问书库/})
        await adminAccess.waitFor()
        assert(await adminAccess.isDisabled(), '管理员的书库多选应禁用')
        assert.match(await adminAccess.innerText(), /全部书库/)
        const adminDownload = administrator.getByRole('checkbox',{name:/下载权限/})
        assert(await adminDownload.isChecked() && await adminDownload.isDisabled())
        assert.equal(await table.getByRole('checkbox').count(),1, '未展开时只显示下载权限')
        await admin.getByRole('button',{name:'添加读者',exact:true}).click()
        const dialog = admin.getByRole('dialog',{name:'添加读者'})
        await dialog.getByLabel('邮箱').fill('permissions@example.test')
        await dialog.getByLabel('初始密码（至少 8 位）').fill('test-reader')
        await dialog.getByRole('button',{name:'创建读者',exact:true}).click()
        const row = table.getByRole('row').filter({hasText:'permissions@example.test'})
        const access = row.getByRole('button',{name:/可访问书库/})
        await access.waitFor()
        const readReader = async () => (await (await admin.request.get(base+'/api/readers')).json())
          .find(reader => reader.email === 'permissions@example.test')
        const reader = await readReader()
        assert.equal(sources.filter(source => reader.permissions?.[source.id]).length,1)
        const permissionPath = `/api/readers/${reader.id}/libraries`
        const permissionRequests = []
        admin.on('request', request => {
          if (new URL(request.url()).pathname === permissionPath && request.method() === 'PATCH') {
            permissionRequests.push(request.postDataJSON())
          }
        })
        await access.press('Enter')
        const choices = admin.getByRole('group',{name:'选择可访问书库'})
        const all = choices.getByRole('checkbox',{name:'全部书库',exact:true})
        const [saved] = await Promise.all([
          admin.waitForResponse(response => new URL(response.url()).pathname === permissionPath &&
            response.request().method() === 'PATCH'),
          all.click(),
        ])
        assert(saved.ok())
        await admin.waitForFunction(() => document.querySelector('button[aria-busy=true]') === null)
        const granted = await readReader()
        assert.equal(sources.filter(source => granted.permissions?.[source.id]).length,25)
        assert.equal(permissionRequests.length,1, '全选只能提交一次请求')
        assert.equal(Object.keys(permissionRequests[0]).length,24, '只提交发生改变的库')
        assert(!Object.hasOwn(permissionRequests[0],sources.find(source => source.primary).id),
          '全选不应改写新建读者已有的默认主库权限')
        await admin.keyboard.press('Escape')
        assert(await access.evaluate(element => element === document.activeElement), '关闭多选后焦点应返回触发按钮')
        await admin.reload()
        await access.waitFor()
        assert.match(await access.innerText(), /全部书库/)
        const newDirectory = path.join(temp,'reader-future-library')
        fs.mkdirSync(newDirectory)
        assert((await admin.request.post(base+'/api/libraries',{data:{name:'后建书库',path:newDirectory}})).ok())
        await admin.reload()
        await access.waitFor()
        assert.doesNotMatch(await access.innerText(),/全部书库/, '读者全选不得自动授权未来书库')
        await access.press('Space')
        await choices.getByRole('searchbox',{name:'搜索书库'}).fill('授权书库 13')
        await choices.getByRole('checkbox',{name:'授权书库 12',exact:true}).waitFor({state:'detached'})
        assert.equal(await choices.getByRole('checkbox').count(),2, '搜索应保留全选并仅展示匹配书库')
        const target = choices.getByRole('checkbox',{name:'授权书库 13',exact:true})
        await target.focus()
        await target.press('Space')
        await admin.waitForFunction(() => document.querySelector('button[aria-busy=true]') === null)
        assert(!(await target.isChecked()))
        assert.deepEqual(permissionRequests[1],{[sources.find(source => source.name === '授权书库 13').id]:false},
          '逐项取消只更新该库')
        await choices.getByRole('searchbox',{name:'搜索书库'}).fill('')
        await Promise.all([
          admin.waitForResponse(response => new URL(response.url()).pathname === permissionPath &&
            response.request().method() === 'PATCH'),
          all.click(),
        ])
        await admin.waitForFunction(() => document.querySelector('button[aria-busy=true]') === null)
        await all.click()
        await admin.waitForFunction(() => document.querySelector('button[aria-busy=true]') === null)
        assert.equal(Object.values((await readReader()).permissions ?? {}).filter(Boolean).length,0)
        assert.equal(permissionRequests.length,4, '全选和清空均只提交一次请求')
        assert.equal(Object.keys(permissionRequests[3]).length,26)
        assert(Object.values(permissionRequests[3]).every(value => value === false))
        await admin.keyboard.press('Escape')
        assert.match(await access.innerText(), /未选择书库/)
        await access.click()
        const permissionPattern = `**${permissionPath}`
        await admin.route(permissionPattern, route => route.fulfill({status:503,body:'temporary permission failure'}), {times:1})
        await all.click()
        await admin.getByRole('status').filter({hasText:'书库权限保存失败，请重试'}).waitFor()
        await admin.waitForFunction(() => document.querySelector('button[aria-busy=true]') === null)
        assert.equal(Object.values((await readReader()).permissions ?? {}).filter(Boolean).length,0,
          '批量保存失败时不得留下部分授权')
        assert.equal(permissionRequests.length,5, '失败的批量保存仍只能发出一次请求')
        await admin.unroute(permissionPattern)
        await all.click()
        await admin.waitForFunction(() => document.querySelector('button[aria-busy=true]') === null)
        assert.equal(Object.values((await readReader()).permissions ?? {}).filter(Boolean).length,26,
          '批量保存失败后可以重新原子保存全部库')
        assert.equal(permissionRequests.length,6)
        assert.equal(await admin.getByRole('status').filter({hasText:'书库权限保存失败，请重试'}).count(),0,
          '权限重试成功后不应保留旧失败提示')
        await admin.screenshot({path:path.join(os.tmpdir(),'hamango-reader-permissions-desktop.png')})
        await admin.keyboard.press('Escape')
        await admin.setViewportSize({width:320,height:568})
        await access.click()
        await choices.getByRole('searchbox',{name:'搜索书库'}).fill('不存在的样本书库')
        await choices.getByRole('status').filter({hasText:'没有匹配的书库'}).waitFor()
        await choices.getByRole('searchbox',{name:'搜索书库'}).fill('超长书库')
        const longChoice = choices.getByRole('checkbox',{name:'超长书库名称'.repeat(14),exact:true})
        await longChoice.waitFor()
        assert(await choices.evaluate(element => {
          const bounds = element.getBoundingClientRect()
          return bounds.left >= 0 && bounds.right <= innerWidth && bounds.bottom <= innerHeight &&
            element.scrollWidth <= element.clientWidth
        }), '长书库名和多选弹层应留在窄屏视口内')
        assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
        await admin.screenshot({path:path.join(os.tmpdir(),'hamango-reader-permissions-mobile.png')})
        await admin.keyboard.press('Escape')
        for (const action of ['停用','启用','删除']) {
          await row.getByRole('button',{name:action,exact:true}).click()
          const confirm = admin.getByRole('dialog',{name:action+'读者'})
          if (action === '删除') {
            await confirm.getByRole('button',{name:'取消'}).click()
            assert(await readReader())
            await row.getByRole('button',{name:action,exact:true}).click()
          }
          await confirm.getByRole('button',{name:'确认'+action}).click()
          await confirm.waitFor({state:'hidden'})
          if (action === '删除') assert.equal(await readReader(),undefined)
          else assert.equal(!!(await readReader()).disabled,action==='停用')
        }
        console.log('读者书库多选通过：25 库、管理员禁用、创建默认授权、单次原子全选/清空、增量编辑、未来库隔离、失败重试、键盘及 320px 长名。')
      } finally {
        await frontend?.close()
        if (previousBackend === undefined) delete process.env.HAMANGO_BACKEND
        else process.env.HAMANGO_BACKEND = previousBackend
      }
      return
    }
    if (process.argv.includes('--reader-password-reset')) {
      const email = 'reader' + 'a'.repeat(56) + '@example.test'
      const credentials = {email,password:'original-pass'}
      assert((await admin.request.post(base + '/api/users', {data:credentials})).ok())
      await admin.setViewportSize({width:320,height:568})
      await admin.goto(base + '/#/manage/readers/new')
      await admin.getByRole('row').filter({hasText:email}).getByRole('button',{name:'重置密码'}).click()
      const group = admin.getByRole('dialog',{name:'重置密码 · '+email})
      await group.waitFor()
      assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth), '密码表单超出屏幕')
      await group.getByLabel('新密码', {exact:true}).fill('updated-password')
      await group.getByLabel('确认新密码').fill('updated-password')
      await group.getByRole('button', {name:'保存新密码'}).click()
      await admin.getByRole('status').filter({hasText:'读者密码已重置'}).waitFor()
      const device = await browser.newPage()
      assert((await device.request.post(base + '/api/login', {data:{email,password:'updated-password'}})).ok())
      await skipGuide(device,base)
      return
    }
    if (process.argv.includes('--reader-switch-pending-resume')) {
      const books = await fixtureBooks(admin, base)
      const first = books.find(book => book.title === 'Moon Atlas')
      const next = books.find(book => book.title === 'Amber Coast')
      const resumeURL = base + '/api/books/' + first.id + '/progress?location=true'
      let release
      const gate = new Promise(resolve => { release = resolve })
      await admin.route(resumeURL, async route => {
        await gate
        if (!route.request().failure()) await route.fulfill({json:{page:3, block:0}})
      }, {times:1})
      try {
        // Hold metadata: an independent resume must already be in flight.
        let allowDetail
        const held = new Promise(resolve => { allowDetail = resolve })
        await admin.route(base+'/api/books/'+first.id+'?reader=1', async route => {
          await held
          await route.continue()
        }, {times:1})
        const requested = admin.waitForRequest(request => request.url() === resumeURL,{timeout:3000})
        await admin.evaluate(id => { location.hash = '/book/' + id + '/read' }, first.id)
        try { await requested } finally { allowDetail() }
        const aborted = admin.waitForEvent('requestfailed', {predicate:request => request.url() === resumeURL})
        await admin.evaluate(id => { location.hash = '/book/' + id + '/read' }, next.id)
        await aborted
        const image = admin.getByAltText('第 1 页', {exact:true})
        await image.evaluate(element => element.decode())
        assert((await image.getAttribute('src')).includes('/api/books/' + next.id + '/pages/1'))
      } finally {
        release()
        await admin.unrouteAll({behavior:'ignoreErrors'})
      }
      return
    }
    if (stripZoom) {
      admin.setDefaultTimeout(4000)
      // This case waits for idle calibration, which is deferred on slow links.
      await admin.addInitScript(() => Object.defineProperty(navigator, 'connection', {
        value: Object.assign(new EventTarget(), {effectiveType:'4g', downlink:20})
      }))
      await admin.reload()
      await admin.locator('.shelf-ready .card').first().waitFor()
      const books = await fixtureBooks(admin,base)
      const id = title => books.find(b => b.title === title).id
      const open = title => admin.goto(base+'/#/book/'+id(title)+'/read?incognito=true')
      const preferences = async () => (await admin.request.get(base+'/api/me/reader-preferences')).json()
      const initial = await preferences()
      const strip = admin.locator('.webtoon')
      const page = admin.locator('.comic-frame img')
      const first = strip.locator('[data-page="1"]')
      const stage = admin.locator('.reader-stage')
      const zoomBy = async delta => {
        await admin.keyboard.down('Control')
        try { await admin.mouse.wheel(0,delta) }
        finally { await admin.keyboard.up('Control') }
      }
      const width = el => el.evaluate(e=>e.getBoundingClientRect().width)
      await admin.setViewportSize({width:1280,height:800})
      const api = base+'/api/books/'+id('Strip Intro')
      const inspect = async () => (await admin.request.get(api+'?reader=1')).json()
      const info = await inspect()
      assert.equal(info.webtoon,true)
      assert.equal((await (await admin.request.get(api)).json()).webtoon,undefined)
      const size = async path => admin.evaluate(async url=>{
        const response = await fetch(url)
        const image = await createImageBitmap(await response.blob())
        const dimensions = [image.width,image.height]
        image.close()
        return dimensions
      },api+path)
      const ads = async (previous,pages) => {
        assert((await admin.request.put(api+'/ad-pages',{data:{fileVersion:info.fileVersion,previous,pages}})).ok())
      }
      assert.deepEqual(await size('/cover?size=card'),[160,240])
      assert.deepEqual(await size('/pages/1?thumbnail=1'),[160,160])
      await ads([],[2])
      assert.deepEqual(await size('/cover'),[160,224])
      await ads([2],[3,4,5,6,7,8])
      assert.equal((await inspect()).webtoon,false)
      assert.deepEqual(await size('/cover'),[160,160])
      await ads([3,4,5,6,7,8],[])
      assert.deepEqual(await size('/cover'),[160,240])
      await open('Strip Intro')
      const notice = admin.getByText(/已临时切换为竖向滚动/)
      await notice.waitFor()
      await first.locator('img').evaluate(e=>e.decode())
      assert.equal(await width(first),880)
      await notice.waitFor({state:'hidden'})
      await admin.mouse.move(640,400)
      await admin.mouse.wheel(0,80)
      await admin.waitForFunction(()=>document.querySelector('.reader-stage').scrollTop===80,null,{timeout:2500})
      assert.equal(await width(first),880,'普通滚轮只能滚动')
      for (const [key, top] of [['ArrowRight',160], ['ArrowDown',240], ['ArrowLeft',160], ['ArrowUp',80]]) {
        await admin.keyboard.press(key)
        assert.equal(await stage.evaluate(e=>e.scrollTop),top,key+' 应小步滚动，不能跳到下一张图片')
      }
      await admin.keyboard.press('m')
      const progress = admin.getByRole('slider',{name:'阅读进度'})
      const track = await progress.boundingBox()
      const pointer = ratio=>admin.mouse.move(track.x+8+(track.width-16)*ratio,track.y+track.height/2)
      const ratio = () => stage.evaluate(e=>e.scrollTop/(e.scrollHeight-e.clientHeight))
      await pointer(.5)
      await admin.mouse.down()
      await admin.locator('.scrub-preview img[src*="thumbnail=strip"]').evaluate(img=>img.decode())
      assert.equal(await stage.evaluate(e=>e.scrollTop),80)
      await admin.keyboard.press('Escape')
      await admin.mouse.up()
      assert.equal(await stage.evaluate(e=>e.scrollTop),80,'取消拖动不应跳页')
      for (const destination of [.48,.52]) {
        await pointer(destination)
        await admin.mouse.down()
        await admin.mouse.up()
        assert(Math.abs(await ratio()-destination)<.002,'按卷轴高度跳转')
        assert.equal(await strip.locator('.current').getAttribute('data-page'),'7','应能两次停在同一长页内')
      }
      const beforeFine = await ratio()
      await pointer(beforeFine)
      await admin.mouse.down()
      const x = track.x+8+(track.width-16)*beforeFine
      await admin.mouse.move(x,track.y-60)
      await admin.mouse.move(x+36,track.y-60)
      await admin.getByText('细调中',{exact:true}).waitFor()
      await admin.mouse.up()
      assert((await ratio())>beforeFine && (await ratio())<beforeFine+.008,'细调应减速且不在抬手时跳回手指位置')
      await progress.press('End')
      assert(Math.abs(await ratio()-1)<.0001)
      await progress.press('Home')
      assert.equal(await ratio(),0)
      await stage.evaluate(e=>e.scrollTop=80)
      await admin.keyboard.press('m')
      await admin.mouse.move(640,400)
      await zoomBy(-100)
      await admin.waitForFunction(()=>document.querySelector('.strip-page').clientWidth>880)
      const zoomed = await width(first)
      assert(Math.abs(await first.evaluate(e=> (400-e.getBoundingClientRect().top)/e.getBoundingClientRect().height)-480/880)<0.004)
      const longAPI = base+'/api/books/'+id('Long Strip')
      const {fileVersion} = await (await admin.request.get(longAPI)).json()
      assert((await admin.request.put(longAPI+'/ad-pages',{data:{fileVersion,previous:[],pages:[2]}})).ok())
      const openingSizes = admin.waitForRequest(req=>req.url().startsWith(longAPI+'/page-sizes?'))
      await open('Long Strip')
      const selection = new URL((await openingSizes).url()).searchParams.get('pages').split(',').map(Number)
      assert.deepEqual(selection.slice(0,3),[1,3,4],'尺寸窗口按正文取样，使用原文件页码')
      await strip.getByAltText('第 1 页',{exact:true}).evaluate(e=>e.decode())
      assert(Math.abs(await width(first)-zoomed)<1)
      await admin.mouse.move(640,520)
      await admin.mouse.down()
      await admin.mouse.move(640,220,{steps:8})
      await admin.mouse.up()
      assert.equal(await stage.evaluate(e=>e.scrollTop),300)
      assert.equal(await admin.locator('.reader-top').count(),0)
      await admin.mouse.click(1190,400)
      assert.equal(await stage.evaluate(e=>e.scrollTop),300,'点击卷轴边缘不能跳走')
      await enterPage(admin,250)
      const far = strip.locator('[data-page="250"]')
      await far.locator('img').evaluate(e=>e.decode())
      const fraction = () => far.evaluate(e=>(400-e.getBoundingClientRect().top)/e.getBoundingClientRect().height)
      const anchor = await fraction()
      await admin.mouse.move(640,400)
      await zoomBy(-100)
      await admin.waitForFunction(w=>document.querySelector('.strip-page').clientWidth>w+20,zoomed)
      assert(Math.abs(await fraction()-anchor)<0.001)
      await zoomBy(100)
      await admin.waitForFunction(w=>Math.abs(document.querySelector('.strip-page').clientWidth-w)<1,zoomed)
      assert(Math.abs(await fraction()-anchor)<0.001)
      assert(await strip.locator('img').count()<=3)
      if (!await progress.count()) await admin.keyboard.press('m')
      await admin.waitForFunction(()=>document.querySelector('[aria-label="阅读进度"]')?.getAttribute('aria-valuetext')?.startsWith('约')===false)
      const reopenSizes = []
      admin.on('request', req=>{
        if (req.url().startsWith(longAPI+'/page-sizes?')) reopenSizes.push(new URL(req.url()).searchParams.get('pages'))
      })
      const reopen = async () => {
        await open('Strip Intro')
        await strip.locator('[data-page="9"]').waitFor({state:'attached'})
        await open('Long Strip')
        await strip.locator('[data-page="299"]').waitFor({state:'attached'})
        await first.locator('img').evaluate(e=>e.decode())
      }
      await reopen()
      assert.deepEqual(reopenSizes, [], '同一会话重开已校准的长卷无需重复请求尺寸')
      assert((await admin.request.put(longAPI+'/ad-pages',{data:{fileVersion,previous:[2],pages:[3]}})).ok())
      await reopen()
      assert.deepEqual(reopenSizes[0].split(',').slice(0,3), ['1','2','4'], '同页数但广告位置改变后应重新取尺寸')
      // More than Chrome's 33,554,432 CSS pixels. The final page must
      // still be reachable at 400%, even with unmeasured pages in between.
      await admin.route(longAPI+'/page-sizes?*',async route=>{
        const pages=new URL(route.request().url()).searchParams.get('pages').split(',')
        await route.fulfill({json:pages.map(()=>({width:160,height:6400}))})
      })
      await admin.reload()
      await first.locator('img').evaluate(e=>e.decode())
      for (let i=0;i<6;i++) await zoomBy(-200)
      await admin.waitForFunction(()=>document.querySelector('.strip-page').clientWidth>3500)
      await admin.keyboard.press('m')
      await progress.press('End')
      await strip.locator('[data-page="299"].current img').evaluate(e=>e.decode())
      assert(Number(await progress.getAttribute('max'))>40_000_000)
      await progress.fill(String(Math.round(Number(await progress.getAttribute('max'))/2)))
      await strip.locator('[data-page="150"].current img').evaluate(e=>e.decode())
      await progress.press('Home')
      await first.locator('img').evaluate(e=>e.decode())
      await admin.unroute(longAPI+'/page-sizes?*')
      await admin.keyboard.press('s')
      await admin.getByRole('button',{name:'重置缩放'}).click()
      await admin.keyboard.press('Escape')
      await admin.mouse.move(640,400)
      await zoomBy(-100)
      await admin.keyboard.press('Home')
      await first.locator('img').evaluate(e=>e.decode())
      await admin.keyboard.press('s')
      const dir = admin.getByRole('combobox',{name:'阅读方向'})
      assert.equal(await dir.inputValue(),'webtoon')
      await dir.selectOption('rtl')
      await page.evaluate(e=>e.decode())
      await admin.keyboard.press('Escape')
      await admin.keyboard.press('ArrowLeft')
      await page.and(admin.getByAltText('第 2 页',{exact:true})).waitFor()
      await admin.reload()
      await page.evaluate(e=>e.decode())
      assert.deepEqual(await preferences(),initial)
      await open('Amber Coast')
      await page.evaluate(e=>e.decode())
      const before = await width(page)
      await admin.mouse.wheel(0,100)
      await zoomBy(-100)
      await admin.waitForFunction(w=>document.querySelector('.comic-frame img').getBoundingClientRect().width>w,before)
      assert(Math.abs(await width(page)/before-zoomed/880)<0.002)
      for (let i=0;i<5;i++) await zoomBy(-200)
      await admin.waitForFunction(()=>document.querySelector('.reader-stage').scrollWidth>4000)
      await admin.keyboard.press('ArrowRight')
      await page.and(admin.getByAltText('第 2 页',{exact:true})).waitFor()
      assert(await stage.evaluate(e=>Math.abs(e.scrollLeft*2-e.scrollWidth+e.clientWidth)<=1))
      await open('Strip Intro')
      await first.locator('img').evaluate(e=>e.decode())
      assert(Math.abs(await width(first)-zoomed)<1)
      await admin.setViewportSize({width:390,height:700})
      const touch = await admin.context().newCDPSession(admin)
      await touch.send('Emulation.setTouchEmulationEnabled',{enabled:true,maxTouchPoints:2})
      const fingers = (type,d) => touch.send('Input.dispatchTouchEvent',{type,touchPoints:d ? [{x:195-d,y:330,id:1},{x:195+d,y:330,id:2}] : []})
      const mobile = await width(first)
      await fingers('touchStart',50)
      await fingers('touchMove',75)
      await fingers('touchEnd')
      await admin.waitForFunction(w=>document.querySelector('.strip-page').clientWidth>w*1.4,mobile)
      assert.equal(await admin.evaluate(()=>visualViewport.scale),1)
      assert.equal(await stage.evaluate(e=>e.querySelector('.strip-page').getBoundingClientRect().top<=0),true)
      await touch.detach()
      await admin.reload()
      await first.locator('img').evaluate(e=>e.decode())
      assert(Math.abs(await width(first)-mobile*1.5)<2)
      await admin.keyboard.press('s')
      await admin.getByRole('button',{name:'重置缩放'}).click()
      await admin.waitForFunction(()=>document.querySelector('.strip-page').clientWidth===document.querySelector('.reader-stage').clientWidth)
      await admin.keyboard.press('Escape')
      await open('Amber Coast')
      await page.evaluate(e=>e.decode())
      assert.equal(await width(page),await width(stage))
      assert.deepEqual(await preferences(),initial)
      console.log('条漫自动滚动、卷内覆盖、缩放锚点、跨卷记忆、双指与普通漫画隔离通过')
      return
    }
    if (process.argv.includes('--reader-webtoon')) {
      const books = await fixtureBooks(admin, base)
      const book = books.find(item => item.title === 'Amber Coast')
      await admin.setViewportSize({width:320,height:568})
      await admin.goto(base+'/#/book/'+book.id+'/read')
      await admin.getByAltText('第 1 页',{exact:true}).waitFor()
      await admin.keyboard.press('s')
      const direction = admin.getByRole('combobox',{name:'阅读方向'})
      await direction.selectOption({label:'竖向滚动'})
      await admin.keyboard.press('Escape')
      const strip = admin.locator('.webtoon')
      await strip.getByAltText('第 1 页',{exact:true}).evaluate(img => img.decode())
      assert.equal(await strip.getByAltText('第 6 页',{exact:true}).count(),0)
      await admin.getByRole('button',{name:'设为封面'}).click()
      await admin.getByText('已将第 1 页设为封面').waitFor()
      await admin.keyboard.press('s')
      assert.equal(await direction.inputValue(),'webtoon')
      assert.equal(await admin.getByRole('combobox', {name:'页面布局'}).count(), 0)
      await admin.keyboard.press('Escape')
      const preferences = await admin.request.get(base + '/api/me/reader-preferences')
      assert.equal((await preferences.json()).direction, 'ltr')
      const sliderHelp = admin.getByRole('slider', {name:'页码'})
      await sliderHelp.focus()
      await admin.keyboard.press('h')
      const help = admin.getByRole('dialog', {name:'快捷键'})
      await help.waitFor({timeout:3000})
      await help.getByText('页面缩略图', {exact:true}).waitFor()
      assert.equal(await help.getByText('翻页', {exact:true}).count(), 0)
      assert.equal(await help.getByText('切换翻页布局', {exact:true}).count(), 0)
      await admin.keyboard.press('Escape')
      await help.waitFor({state:'hidden'})
      assert(await sliderHelp.evaluate(el => document.activeElement === el))
      await admin.keyboard.press('m')
      const toolbar = admin.getByRole('navigation', {name:'阅读工具栏'})
      await toolbar.waitFor({state:'hidden'})
      await admin.keyboard.press('h')
      await help.waitFor()
      const bounds = await help.boundingBox()
      assert(bounds.x >= 0 && bounds.x + bounds.width <= 320)
      assert(bounds.y >= 0 && bounds.y + bounds.height <= 568)
      await admin.keyboard.press('h')
      await help.waitFor({state:'hidden'})
      await toolbar.waitFor({state:'hidden'})
      await admin.keyboard.press('m')
      await toolbar.waitFor()
      assert(await toolbar.evaluate(el => el.scrollWidth <= el.clientWidth))
      await admin.keyboard.press('t')
      const explorer = admin.getByRole('dialog', {name:'页面缩略图'})
      await explorer.waitFor({timeout:3000})
      assert.equal(await explorer.locator('.preview-grid button').count(), book.pages)
      assert.equal(await explorer.getByRole('button', {name:'下一页',exact:true}).count(),0)
      const progress = base+'/api/books/'+book.id+'/progress?location=true'
      const saved = admin.waitForResponse(r => r.url() === progress && r.request().method() === 'PUT' && r.request().postDataJSON().page === 4)
      await explorer.getByRole('button', {name:'第 4 页', exact:true}).click()
      await explorer.waitFor({state:'hidden'})
      assert((await saved).ok())
      await admin.keyboard.press('s')
      await direction.selectOption('ltr')
      await strip.waitFor({state:'hidden'})
      await admin.getByAltText('第 4 页',{exact:true}).evaluate(img => img.decode())
      await admin.getByRole('button',{name:'关闭阅读设置',exact:true}).click()
      await direction.waitFor({state:'hidden',timeout:3000})
      await admin.getByRole('slider',{name:'页码'}).focus()
      await admin.keyboard.press('w')
      await strip.locator('[data-page="4"]').getByAltText('第 4 页',{exact:true}).evaluate(img => img.decode())
      assert.equal(await admin.getByRole('slider',{name:'页码'}).inputValue(), '4')
      await admin.route('**/api/books/'+book.id+'/pages/6?*', route => route.fulfill({status:503}), {times:1})
      await admin.reload()
      await strip.getByAltText('第 4 页',{exact:true}).evaluate(img => img.decode())
      await admin.waitForFunction(() => document.querySelector('.webtoon [data-page="4"]').getBoundingClientRect().top < 50)
      await admin.locator('.reader-stage').evaluate(stage => {
        const page = stage.querySelector('[data-page="6"]')
        stage.scrollTop += page.getBoundingClientRect().top - stage.getBoundingClientRect().top
      })
      const retry = admin.getByRole('button',{name:'重新加载本页'})
      await retry.waitFor()
      assert.equal((await (await admin.request.get(progress)).json()).page,4)
      const recovered = admin.waitForResponse(r => r.url() === progress && r.request().method() === 'PUT' && r.request().postDataJSON().page === 6)
      await retry.click()
      assert((await recovered).ok())
      const touch = await admin.context().newCDPSession(admin)
      try {
        await touch.send('Emulation.setTouchEmulationEnabled', {enabled:true})
        const touchSaved = admin.waitForResponse(r => r.url() === progress && r.request().method() === 'PUT' && r.request().postDataJSON().page === 5, {timeout:5000})
        const dispatch = (type, touchPoints) => touch.send('Input.dispatchTouchEvent', {type, touchPoints})
        await dispatch('touchStart', [{x:160,y:135}])
        for (const y of [165, 225, 285, 345, 405]) {
          await dispatch('touchMove', [{x:160,y}])
        }
        await delay(180)
        await dispatch('touchEnd', [])
        assert((await touchSaved).ok())
      } finally {
        await touch.send('Emulation.setTouchEmulationEnabled', {enabled:false})
        await touch.detach()
      }
      const resumed = admin.waitForResponse(r => r.url() === progress && r.request().method() === 'GET')
      await admin.reload()
      assert.equal((await (await resumed).json()).page, 5)
      await strip.getByAltText('第 5 页',{exact:true}).evaluate(img => img.decode())
      await admin.waitForFunction(() => {
        const page = document.querySelector('.webtoon [data-page="5"]')
        const stage = page?.closest('.reader-stage')
        if (!page || !stage) return false
        const line = stage.getBoundingClientRect().top + Math.min(72, stage.clientHeight / 4)
        const bounds = page.getBoundingClientRect()
        return bounds.top <= line && line < bounds.bottom
      }, null, {timeout:3000})
      await strip.getByAltText('第 4 页',{exact:true}).evaluate(img => img.decode())
      const savedOnLeave = admin.waitForResponse(response => response.url() === progress &&
        response.request().method() === 'PUT' && response.request().postDataJSON().page === 4)
      await admin.locator('.reader-stage').evaluate(stage => {
        const target = stage.querySelector('[data-page="4"]')
        stage.scrollTop += target.getBoundingClientRect().top - stage.getBoundingClientRect().top
        location.hash = '/library'
      })
      assert((await savedOnLeave).ok())
      assert.equal((await (await admin.request.get(progress)).json()).page, 4)
      const longBook = books.find(item => item.title === 'Long Strip')
      const longProgress = base+'/api/books/'+longBook.id+'/progress?location=true'
      const requested = new Set()
      const sizesRequested = []
      admin.on('request', request => {
        const {pathname,searchParams} = new URL(request.url())
        if (pathname === '/api/books/'+longBook.id+'/page-sizes') {
          const pages = searchParams.get('pages')
          sizesRequested.push(pages ? pages.split(',').map(Number) : [])
        }
        const prefix = '/api/books/'+longBook.id+'/pages/'
        if (pathname.startsWith(prefix)) requested.add(Number(pathname.slice(prefix.length)))
      })
      const memory = process.argv.includes('--webtoon-memory') && process.platform === 'linux'
        ? await browser.newBrowserCDPSession() : null
      async function chromePssKiB() {
        const {processInfo} = await memory.send('SystemInfo.getProcessInfo')
        let total = 0
        for (const {id} of processInfo) {
          try {
            const rollup = fs.readFileSync(`/proc/${id}/smaps_rollup`, 'utf8')
            total += Number(rollup.match(/^Pss:\s+(\d+)/m)[1])
          } catch (error) {
            if (error.code !== 'ENOENT' && error.code !== 'ESRCH') throw error
          }
        }
        return total
      }
      const before = memory ? await chromePssKiB() : 0
      await admin.goto(base+'/#/book/'+longBook.id+'/read?incognito=true')
      await strip.getByAltText('第 1 页',{exact:true}).evaluate(img => img.decode())
      assert.equal(sizesRequested.length,1)
      assert(sizesRequested[0].includes(1) && sizesRequested[0].length<=16,'首屏不应读取整卷尺寸')
      const first = memory ? await chromePssKiB() : 0
      const showToolbar = admin.getByRole('button',{name:'显示工具栏',exact:true})
      if (await showToolbar.count()) await admin.mouse.click(160, 280)
      await enterPage(admin,250)
      await strip.getByAltText('第 250 页',{exact:true}).evaluate(img => img.decode())
      assert(sizesRequested.some(p=>p.includes(250)) && sizesRequested.every(p=>p.length>0 && p.length<=16 && !p.includes(150)),'远跳无需经过中间页')
      assert(Math.abs(await strip.locator('[data-page="250"]').evaluate(e=>e.getBoundingClientRect().top-e.closest('.reader-stage').getBoundingClientRect().top))<2,'尺寸就绪后仍在目标页顶部')
      await strip.getByAltText('第 1 页',{exact:true}).waitFor({state:'detached'})
      assert(await strip.locator('img').count() <= 3)
      assert([...requested].every(page => page <= 2 || (page >= 249 && page <= 251)), [...requested].join(','))
      await admin.keyboard.press("t")
      await explorer.locator('.preview-grid [aria-current=page]').waitFor()
      assert(await explorer.locator('.preview-grid button').count() < 50)
      assert.equal(await explorer.getByLabel('每组数量').count(),0)
      assert.equal(await explorer.getByRole('button',{name:'下一页',exact:true}).count(),0)
      assert(await explorer.locator('[aria-current=page]').evaluate(el=>{
        const grid=el.closest('.preview-grid').getBoundingClientRect(), rect=el.getBoundingClientRect()
        return rect.top>=grid.top && rect.bottom<=grid.bottom
      }))
      const preview = explorer.getByRole('button', {name:'第 250 页', exact:true}).locator('img')
      assert.deepEqual(await preview.evaluate(async img => {
        await img.decode()
        return [img.naturalWidth,img.naturalHeight]
      }), [160,363])
      const thumbnailURL = await preview.evaluate(img => img.src)
      assert.equal(new URL(thumbnailURL).searchParams.get('thumbnail'),'strip')
      const thumbnail = await admin.request.get(thumbnailURL)
      assert.equal(thumbnail.headers()['content-type'], 'image/jpeg')
      const validator = thumbnail.headers().etag
      assert(validator)
      assert.equal((await admin.request.get(thumbnailURL, {headers:{'If-None-Match':validator}})).status(), 304)
      const originalURL = new URL(thumbnailURL)
      originalURL.searchParams.delete('thumbnail')
      assert.equal((await admin.request.get(originalURL.href, {headers:{'If-None-Match':validator}})).status(), 200)
      await explorer.getByRole('button',{name:'选择页面'}).click()
      await explorer.getByRole('button',{name:'第 250 页',exact:true}).click()
      await explorer.locator('.preview-grid').evaluate(el=>el.scrollTop=0)
      await explorer.getByRole("button",{name:"第 1 页",exact:true}).waitFor()
      assert.equal(await preview.count(),0)
      await explorer.getByRole('button',{name:'第 1 页',exact:true}).click()
      await explorer.getByText('已选 2 页').waitFor()
      const rail = explorer.getByRole('slider',{name:'滚动页面缩略图'})
      const bar = await rail.boundingBox()
      const railTouch = await admin.context().newCDPSession(admin)
      await railTouch.send('Emulation.setTouchEmulationEnabled',{enabled:true})
      const point = y => [{x:bar.x+bar.width/2,y:bar.y+y}]
      await railTouch.send('Input.dispatchTouchEvent',{type:'touchStart',touchPoints:point(12)})
      await railTouch.send('Input.dispatchTouchEvent',{type:'touchMove',touchPoints:point(bar.height-1)})
      await railTouch.send('Input.dispatchTouchEvent',{type:'touchEnd',touchPoints:[]})
      await railTouch.send('Emulation.setTouchEmulationEnabled',{enabled:false})
      await railTouch.detach()
      await checkTextContrast(explorer.locator('header .range'),'dialog')
      await explorer.getByRole("button", {name:'第 '+longBook.pages+' 页', exact:true}).waitFor()
      assert(await explorer.locator('.preview-grid button').count()<50)
      await admin.keyboard.press("Escape")
      await explorer.getByRole('button',{name:'选择页面'}).waitFor()
      await admin.keyboard.press("Escape")
      await explorer.waitFor({state:"hidden"})
      assert.equal((await (await admin.request.get(longProgress)).json()).page,1)
      const middleOfPage = (scroll = false) => {
        const page = document.querySelector('.webtoon [data-page="250"]')
        const stage = page.closest('.reader-stage')
        const line = stage.getBoundingClientRect().top + Math.min(72, stage.clientHeight / 4)
        const bounds = page.getBoundingClientRect()
        if (scroll) stage.scrollTop += bounds.top + bounds.height / 2 - line
        return Math.abs((line - bounds.top) / bounds.height - 0.5) < 0.01
      }
      await admin.evaluate(middleOfPage, true)
      await admin.waitForFunction(middleOfPage)
      await admin.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
      for (const viewport of [{width:568,height:320}, {width:320,height:568}, {width:320,height:200}, {width:320,height:568}]) {
        await admin.setViewportSize(viewport)
        await admin.waitForFunction(middleOfPage, false, {timeout:2000})
      }
      await admin.keyboard.press('c')
      await admin.waitForFunction(() => document.querySelector('.webtoon [data-page="250"]').clientWidth === 160)
      await admin.waitForFunction(middleOfPage)
      await admin.keyboard.press('n')
      await admin.waitForFunction(() => {
        const page = document.querySelector('.webtoon [data-page="250"]')
        return page.nextElementSibling.getBoundingClientRect().top - page.getBoundingClientRect().bottom === 5
      }, null, {timeout:3000})
      await admin.waitForFunction(middleOfPage)
      const zoom = await (await admin.request.get(base+'/api/me/reader-preferences')).json()
      assert.equal(zoom.continuousScale, 'original')
      assert.equal(zoom.pageGap, 5)
      assert.equal(zoom.scale, 'screen')
      await admin.keyboard.press('c')
      await admin.waitForFunction(() => document.querySelector('.webtoon [data-page="250"]').clientWidth > 160)
      await admin.waitForFunction(middleOfPage)
      const pageWidth = () => strip.locator('[data-page="250"]').evaluate(el => el.clientWidth)
      const fullWidth = await pageWidth()
      await admin.keyboard.press('p')
      await admin.waitForFunction(width => {
        const page = document.querySelector('.webtoon [data-page="250"]')
        return Math.abs(page.clientWidth - width * .9) <= 1
      }, fullWidth, {timeout:3000})
      await admin.waitForFunction(middleOfPage)
      const spacing = await (await admin.request.get(base+'/api/me/reader-preferences')).json()
      assert.equal(spacing.sidePadding, 5)
      await admin.setViewportSize({width:1280,height:800})
      await admin.waitForFunction(middleOfPage)
      assert.equal(await pageWidth(), 792)
      await admin.keyboard.press('p')
      await admin.waitForFunction(() => document.querySelector('.webtoon [data-page="250"]').clientWidth === 704,
        null, {timeout:3000})
      await admin.waitForFunction(middleOfPage)
      await admin.setViewportSize({width:320,height:568})
      await admin.waitForFunction(middleOfPage)
      await admin.evaluate(() => document.activeElement.blur())
      const scrollTop = () => admin.locator('.reader-stage').evaluate(stage => stage.scrollTop)
      const beforeSpace = await scrollTop()
      await admin.keyboard.press('Space')
      await admin.waitForFunction(top => document.querySelector('.reader-stage').scrollTop > top + 300,
        beforeSpace, {timeout:3000})
      await admin.keyboard.press('PageUp')
      await admin.waitForFunction(top => Math.abs(document.querySelector('.reader-stage').scrollTop - top) < 2,
        beforeSpace, {timeout:3000})
      await admin.keyboard.press('PageDown')
      await admin.waitForFunction(top => document.querySelector('.reader-stage').scrollTop > top + 300,
        beforeSpace, {timeout:3000})
      await admin.keyboard.press('Shift+Space')
      await admin.waitForFunction(top => Math.abs(document.querySelector('.reader-stage').scrollTop - top) < 2,
        beforeSpace, {timeout:3000})
      await admin.waitForFunction(middleOfPage)
      if (memory) {
        const page250 = await chromePssKiB()
        const samples = [first, page250]
        for (const page of [30, 170, 290, 1, 250]) {
          await enterPage(admin,page)
          await strip.getByAltText(`第 ${page} 页`, {exact:true}).evaluate(img => img.decode())
          samples.push(await chromePssKiB())
        }
        await admin.mouse.move(160, 280)
        for (let page = 251; page <= 260; page++) {
          const distance = await strip.locator(`[data-page="${page}"]`).evaluate(el =>
            Math.round(el.getBoundingClientRect().top - el.closest('.reader-stage').getBoundingClientRect().top))
          await admin.mouse.wheel(0, distance)
          await strip.getByAltText(`第 ${page} 页`, {exact:true}).evaluate(img => img.decode())
          await admin.waitForFunction(number => {
            const target = document.querySelector(`.webtoon [data-page="${number}"]`)
            const stage = target?.parentElement?.parentElement
            return target && stage && Math.abs(target.getBoundingClientRect().top - stage.getBoundingClientRect().top) < 4
          }, page)
          samples.push(await chromePssKiB())
        }
        assert(await strip.locator('img').count() <= 3)
        assert.equal((await (await admin.request.get(longProgress)).json()).page, 1)
        console.log(`Chrome PSS (KiB): before=${before}, page1=${first}, page250=${page250}, sampledMax=${Math.max(...samples)}, page260=${samples.at(-1)}`)
        await memory.detach()
      }
      await admin.route(`**/api/books/${longBook.id}/page-sizes?*`, route => route.fulfill({json: []}), {times:1})
      await enterPage(admin,270)
      await admin.getByRole('alert').filter({hasText:'无法读取页面尺寸'}).waitFor()
      await admin.getByRole('button', {name:'重试', exact:true}).click()
      await strip.getByAltText('第 270 页', {exact:true}).evaluate(img => img.decode())
      assert.equal(await admin.locator('.reader-bottom output').textContent(), '270 / 300', '跳到矮页后仍应显示该页的页码')
      await admin.locator('.reader-stage').evaluate(stage => {
        stage.scrollTop = stage.scrollHeight
      })
      assert(await strip.evaluate(element => {
        const last = element.lastElementChild.getBoundingClientRect()
        const stage = element.parentElement.getBoundingClientRect()
        return last.top < stage.bottom && last.bottom > stage.top
      }), '滚动到底时最后一页应仍在视口内')
      const created = await admin.request.post(base + '/api/readlists', {
        data: {name:'条漫跨卷验收', books:[longBook.id, book.id]}
      })
      assert(created.ok())
      const {id: listID} = await created.json()
      await admin.goto(base + '/#/book/' + longBook.id + '/read?list=' + listID + '&incognito=true')
      await admin.keyboard.press('Escape')
      await admin.getByRole('link', {name:'阅读下一本', exact:true}).waitFor()
      await admin.getByRole('slider', {name:'阅读进度'}).press('End')
      await strip.getByAltText(`第 ${longBook.pages} 页`, {exact:true}).evaluate(img => img.decode())
      assert(await admin.getByRole('button', {name:'下一页', exact:true}).isDisabled())
      await admin.evaluate(() => {
        document.activeElement.blur()
        const stage = document.querySelector('.reader-stage')
        stage.scrollTop = stage.scrollHeight
      })
      await admin.keyboard.press('PageDown')
      await admin.getByText('再按一次阅读下一本', {exact:true}).waitFor({timeout:3000})
      assert(admin.url().includes(`/book/${longBook.id}/read`))
      await admin.keyboard.press('PageDown')
      await admin.waitForURL(url => url.hash === `#/book/${book.id}/read?list=${listID}&incognito=true`)
      await strip.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      assert.equal((await (await admin.request.get(longProgress)).json()).page, 1)
      await admin.getByRole('link', {name:'阅读上一本', exact:true}).waitFor()
      await admin.keyboard.press('ArrowUp')
      await admin.getByText('再按一次阅读上一本', {exact:true}).waitFor({timeout:3000})
      await admin.getByRole('slider', {name:'页码'}).press('Escape')
      await admin.getByText('再按一次阅读上一本', {exact:true}).waitFor({state:'hidden', timeout:3000})
      await admin.getByRole('slider', {name:'页码'}).blur()
      await admin.keyboard.press('ArrowUp')
      await admin.getByText('再按一次阅读上一本', {exact:true}).waitFor({timeout:3000})
      await admin.keyboard.press('ArrowUp')
      await admin.waitForURL(url => url.hash === `#/book/${longBook.id}/read?list=${listID}&incognito=true`)
      await admin.keyboard.press('Escape')
      await admin.getByRole('link', {name:'阅读下一本', exact:true}).click()
      await admin.waitForURL(url => url.hash === `#/book/${book.id}/read?list=${listID}&incognito=true`)
      const modeSlider = admin.getByRole('slider',{name:'页码'})
      await modeSlider.fill('4')
      await strip.getByAltText('第 4 页',{exact:true}).evaluate(img => img.decode())
      await modeSlider.focus()
      await admin.keyboard.press('v')
      await strip.waitFor({state:'hidden',timeout:3000})
      await admin.getByAltText('第 4 页',{exact:true}).evaluate(img => img.decode())
      const paged = await (await admin.request.get(base + '/api/me/reader-preferences')).json()
      assert.equal(paged.direction, 'vertical')
      assert.equal(paged.layout, 'single')
      await modeSlider.press('d')
      await admin.locator('.spread').waitFor()
      await modeSlider.press('w')
      await strip.waitFor()
      await admin.reload()
      await strip.getByAltText('第 1 页',{exact:true}).evaluate(img => img.decode())
      await admin.keyboard.press('v')
      await admin.locator('.spread').waitFor()
      const restored = await (await admin.request.get(base + '/api/me/reader-preferences')).json()
      assert.equal(restored.layout, 'cover')
      assert.equal(restored.pagedLayout, 'cover')
      return
    }
    if (process.argv.includes('--reader-spreads')) {
      const books = await fixtureBooks(admin, base)
      const book = books.find(item => item.title === 'Amber Coast')
      const readerURL = base + '/#/book/' + book.id + '/read'
      await admin.goto(readerURL)
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      await admin.keyboard.press('s')
      const layout = admin.getByRole('combobox', {name:'页面布局'})
      await layout.waitFor({timeout:2500})
      await layout.selectOption({label:'双页（封面单独显示）'})
      await admin.keyboard.press('Escape')
      await admin.locator('.spread').waitFor()
      const saved = admin.waitForResponse(response =>
        response.url().includes('/progress?location=true') &&
        response.request().method() === 'PUT' && response.request().postDataJSON().page === 3)
      await admin.getByRole('button', {name:'缩略图', exact:true}).click()
      const explorer = admin.getByRole('dialog', {name:'页面缩略图'})
      await explorer.getByRole('button', {name:'第 3 页', exact:true}).click()
      await explorer.waitFor({state:'hidden'})
      for (const page of [2,3]) {
        await admin.getByAltText('第 ' + page + ' 页', {exact:true}).evaluate(img => img.decode())
      }
      assert((await saved).ok())
      await admin.route(`**/api/books/${book.id}/page-sizes?*`, route => route.fulfill({json: []}), {times:1})
      await admin.reload()
      const sizeError = admin.getByRole('alert').filter({hasText:'无法读取页面尺寸'})
      await sizeError.waitFor()
      const savedProgress = base + '/api/books/' + book.id + '/progress?location=true'
      assert.equal((await (await admin.request.get(savedProgress)).json()).page, 3)
      await admin.getByRole('button', {name:'重试', exact:true}).click()
      await sizeError.waitFor({state:'hidden'})
      for (const page of [2,3]) {
        await admin.getByAltText('第 ' + page + ' 页', {exact:true}).evaluate(img => img.decode())
      }
      await admin.setViewportSize({width:320,height:568})
      await admin.keyboard.press('s')
      await admin.getByRole('combobox', {name:'阅读方向'}).selectOption('rtl')
      await admin.keyboard.press('Escape')
      await admin.locator('.spread[dir=rtl]').waitFor()
      const page2 = admin.getByAltText('第 2 页', {exact:true})
      const page3 = admin.getByAltText('第 3 页', {exact:true})
      assert((await page2.boundingBox()).x > (await page3.boundingBox()).x)
      await admin.getByRole('button',{name:'设为封面'}).click()
      await admin.getByRole('button',{name:'左页 · 第 3 页'}).click()
      await admin.getByText('已将第 3 页设为封面').waitFor()
      assert.equal((await (await admin.request.get(savedProgress)).json()).page,3)
      const fail = '**/api/books/'+book.id+'/pages/5?*'
      await admin.route(fail, route => route.fulfill({status:503}), {times:1})
      await admin.keyboard.press('ArrowLeft')
      await admin.getByRole('button', {name:'重新加载本页'}).waitFor()
      const progress = base+'/api/books/'+book.id+'/progress?location=true'
      assert.equal((await (await admin.request.get(progress)).json()).page, 3)
      const retried = admin.waitForResponse(response => response.url() === progress &&
        response.request().method() === 'PUT' && response.request().postDataJSON().page === 5)
      await admin.getByRole('button', {name:'重新加载本页'}).click()
      assert((await retried).ok())
      await admin.keyboard.press('ArrowRight')
      await page2.evaluate(img => img.decode())
      await page3.evaluate(img => img.decode())
      const pdf = books.find(item => item.source === 'Colors.pdf')
      assert(pdf)
      await admin.goto(`${base}/#/book/${pdf.id}/read`)
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      await admin.keyboard.press('t')
      const pdfPage = explorer.getByRole('button', {name:'第 2 页', exact:true})
      const size = await pdfPage.locator('img').evaluate(async img => {
        await img.decode()
        return Math.max(img.naturalWidth, img.naturalHeight)
      })
      assert.equal(size, 320)
      const pdfProgress = base + `/api/books/${pdf.id}/progress?location=true`
      const pdfSaved = admin.waitForResponse(response => response.url() === pdfProgress &&
        response.request().method() === 'PUT' && response.request().postDataJSON().page === 2)
      await pdfPage.click()
      await admin.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
      assert((await pdfSaved).ok())
      const mixed = books.find(item => item.title === 'Mixed Spreads')
      await admin.goto(base + '/#/book/' + mixed.id + '/read?incognito=true')
      const rendered = admin.locator('.spread img')
      async function expectSpread(pages) {
        await admin.waitForFunction(expected => {
          const actual = Array.from(document.querySelectorAll('.spread img'), img => img.alt)
          return JSON.stringify(actual) === JSON.stringify(expected.map(page => `第 ${page} 页`))
        }, pages)
        await rendered.evaluateAll(images => Promise.all(images.map(img => img.decode())))
      }
      async function walk(groups, key) {
        for (const [index, group] of groups.entries()) {
          if (index) await admin.keyboard.press(key)
          await expectSpread(group)
        }
      }
      const coverGroups = [[1], [2,3], [4], [5,6], [7], [8]]
      await expectSpread([1])
      await admin.keyboard.press('ArrowDown')
      await expectSpread([2,3])
      await admin.keyboard.press('ArrowUp')
      await expectSpread([1])
      await walk(coverGroups, 'ArrowLeft')
      await walk([...coverGroups].reverse(), 'ArrowRight')
      await admin.keyboard.press('s')
      await layout.selectOption('paired')
      await admin.keyboard.press('Escape')
      const pairedGroups = [[1,2], [3], [4], [5,6], [7,8]]
      await walk(pairedGroups, 'ArrowLeft')
      await walk([...pairedGroups].reverse(), 'ArrowRight')
      const slider = admin.getByRole('slider', {name:'页码'})
      await slider.fill('6')
      await expectSpread([5,6])
      const mixedProgress = base+'/api/books/'+mixed.id+'/progress?location=true'
      assert.equal((await (await admin.request.get(mixedProgress)).json()).page, 1)
      const scanner = await browser.newPage({storageState: await admin.context().storageState()})
      const detailPage = await browser.newPage({storageState: await admin.context().storageState()})
      try {
        await detailPage.goto(base + '/#/book/' + mixed.id)
        const meta = detailPage.locator('.book-submeta')
        await meta.getByText('8 页', {exact:true}).waitFor()
        await detailPage.getByRole('button', {name:'编辑元数据与封面'}).click()
        await detailPage.getByRole('button', {name:'编辑元数据', exact:true}).click()
        const titleDraft = detailPage.getByRole('textbox', {name:'漫画名', exact:true})
        await titleDraft.fill('待保存的卷册标题')
        await scanner.goto(base + '/#/library')
        const archive = path.join(temp, '.local/library', mixed.source)
        execFileSync('python3', ['-c', `
from pathlib import Path
import sys
from zipfile import ZipFile
source = Path(sys.argv[1])
replacement = source.with_suffix('.tmp')
with ZipFile(source) as original, ZipFile(replacement, 'w') as updated:
    for name in ['1.png', '2.png', '3.png']:
        updated.writestr(name, original.read(name))
replacement.replace(source)
`, archive])
        await scanFromShelf(scanner)
        await detailPage.bringToFront()
        await meta.getByText('3 页', {exact:true}).waitFor({timeout:4000})
        assert.equal(await titleDraft.inputValue(), '待保存的卷册标题')
        await detailPage.getByRole('button', {name:'保存元数据'}).click()
        await detailPage.getByRole('heading', {name:'待保存的卷册标题', exact:true}).waitFor()
        await admin.bringToFront()
        await expectSpread([3])
        assert.equal(await slider.inputValue(), '3')
        assert.equal(await slider.getAttribute('max'), '3')
        assert.equal((await (await admin.request.get(mixedProgress)).json()).page, 1)
      } finally {
        await detailPage.close()
        await scanner.close()
      }
      const list = await admin.request.post(base + '/api/readlists', {
        data:{name:'双页跨卷验收', books:[mixed.id, pdf.id]}
      })
      assert(list.ok())
      const {id:listID} = await list.json()
      await admin.goto(`${base}/#/book/${mixed.id}/read?list=${listID}&incognito=true`)
      await admin.locator(".spread[dir=rtl]").waitFor()
      await admin.keyboard.press("Escape")
      await admin.getByRole("link", {name:"阅读下一本", exact:true}).waitFor()
      await admin.keyboard.press('End')
      await expectSpread([3])
      await admin.evaluate(() => document.activeElement.blur())
      await admin.keyboard.press('ArrowLeft')
      await admin.getByText('再按一次阅读下一本', {exact:true}).waitFor({timeout:3000})
      await admin.keyboard.press('ArrowLeft')
      await admin.waitForURL(url => url.hash === `#/book/${pdf.id}/read?list=${listID}&incognito=true`)
      const preferencesURL = base + '/api/me/reader-preferences'
      const preferences = await (await admin.request.get(preferencesURL)).json()
      const mixedReaderURL = `${base}/#/book/${mixed.id}/read?list=${listID}&incognito=true`
      for (const [direction, forward, backward] of [
        ['ltr', 'ArrowRight', 'ArrowLeft'],
        ['vertical', 'ArrowDown', 'ArrowUp']
      ]) {
        assert((await admin.request.put(preferencesURL, {
          data:{...preferences, layout:'single', direction}
        })).ok())
        await admin.goto(mixedReaderURL)
        await admin.reload()
        await admin.locator(".comic-frame > img").evaluate(img => img.decode())
        const lastPage = admin.getByAltText('第 3 页', {exact:true})
        await admin.keyboard.press('Escape')
        await admin.getByRole('link', {name:'阅读下一本', exact:true}).waitFor()
        await admin.keyboard.press('End')
        await lastPage.evaluate(img => img.decode())
        await admin.evaluate(() => document.activeElement.blur())
        await admin.keyboard.press(direction==='vertical' ? 'ArrowLeft' : 'ArrowUp')
        await admin.getByAltText('第 2 页',{exact:true}).waitFor({timeout:2500})
        await admin.keyboard.press(direction==='vertical' ? 'ArrowRight' : 'ArrowDown')
        await lastPage.evaluate(img=>img.decode())
        await admin.keyboard.down(forward)
        const nextPrompt = admin.getByText('再按一次阅读下一本', {exact:true})
        await nextPrompt.waitFor({timeout:3000})
        await admin.keyboard.down(forward)
        await admin.keyboard.up(forward)
        assert.equal(admin.url(), mixedReaderURL)
        await admin.keyboard.press(forward)
        await admin.waitForURL(url => url.hash === `#/book/${pdf.id}/read?list=${listID}&incognito=true`)
        await admin.keyboard.press('Escape')
        await admin.getByRole('link', {name:'阅读上一本', exact:true}).waitFor()
        await admin.keyboard.press('Home')
        await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
        await admin.evaluate(() => document.activeElement.blur())
        await admin.keyboard.press(backward)
        await admin.getByText('再按一次阅读上一本', {exact:true}).waitFor({timeout:3000})
        await admin.keyboard.press(backward)
        await admin.waitForURL(mixedReaderURL)
      }
      assert.equal((await (await admin.request.get(mixedProgress)).json()).page, 1)
      await admin.locator('.comic-frame > img').evaluate(img => img.decode())
      await admin.keyboard.press('End')
      await admin.getByAltText('第 3 页', {exact:true}).evaluate(img => img.decode())
      const surface = admin.locator('.reader-stage')
      const bounds = await surface.boundingBox()
      assert(bounds)
      const tapNext = () => admin.mouse.click(bounds.x + bounds.width / 2, bounds.y + bounds.height * .76)
      await tapNext()
      await admin.getByText('再按一次阅读下一本', {exact:true}).waitFor({timeout:3000})
      await tapNext()
      await admin.waitForURL(url => url.hash === `#/book/${pdf.id}/read?list=${listID}&incognito=true`)
      assert((await admin.request.put(preferencesURL, {
        data:{...preferences, layout:'single', direction:'vertical', swipe:true, scale:'screen'}
      })).ok())
      await admin.goto(mixedReaderURL)
      await admin.reload()
      await admin.locator('.comic-frame > img').evaluate(img => img.decode())
      await admin.getByRole('button', {name:'显示工具栏'}).waitFor({state:'attached'})
      await admin.keyboard.press('End')
      await admin.getByAltText('第 3 页', {exact:true}).evaluate(img => img.decode())
      const touch = await admin.context().newCDPSession(admin)
      try {
        await touch.send('Emulation.setTouchEmulationEnabled', {enabled:true})
        async function swipeUp() {
          await touch.send('Input.dispatchTouchEvent', {type:'touchStart', touchPoints:[{x:160,y:320}]})
          await touch.send('Input.dispatchTouchEvent', {type:'touchMove', touchPoints:[{x:160,y:160}]})
          await touch.send('Input.dispatchTouchEvent', {type:'touchEnd', touchPoints:[]})
        }
        await swipeUp()
        await admin.getByText('再按一次阅读下一本', {exact:true}).waitFor({timeout:3000})
        assert.equal(admin.url(), mixedReaderURL)
        await swipeUp()
        await admin.waitForURL(url => url.hash === `#/book/${pdf.id}/read?list=${listID}&incognito=true`)
        assert.equal((await (await admin.request.get(mixedProgress)).json()).page, 1)
      } finally {
        await touch.detach()
      }
      return
    }
    if (process.argv.includes('--reader-landscape')) {
      const books = await fixtureBooks(admin, base)
      const book = books.find(item => item.title === 'Moon Atlas')
      const title = '横屏阅读时显示的长书名'.repeat(8)
      assert((await admin.request.patch(base + '/api/books/' + book.id + '/metadata', {data:{title}})).ok())
      await admin.setViewportSize({width:568,height:320})
      await admin.goto(base + '/#/book/' + book.id + '/read')
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      await admin.getByRole('button', {name:'显示工具栏', exact:true}).press('Escape')
      assert(await admin.getByRole('button', {name:'隐藏工具栏', exact:true}).evaluate(el => el === document.activeElement), 'Escape 打开工具栏后应保留键盘焦点')
      await admin.getByRole('button', {name:'阅读设置'}).click()
      const swipe = admin.getByLabel('滑动翻页')
      await swipe.scrollIntoViewIfNeeded()
      const box = await swipe.boundingBox()
      const toolbar = await admin.getByRole('navigation', {name:'阅读工具栏'}).boundingBox()
      assert(toolbar && toolbar.height <= 60, '横屏工具栏应占一行')
      assert(box && box.y >= 0 && box.y + box.height <= 320)
      await swipe.click({timeout:2000})
      await admin.keyboard.press('Escape')
      await admin.setViewportSize({width:480,height:240})
      for (const [entry, name] of [['快捷键', '快捷键'], ['缩略图', '页面缩略图']]) {
        const trigger = admin.getByRole('button', {name:entry, exact:true})
        await trigger.click()
        const dialog = admin.getByRole('dialog', {name, exact:true})
        const close = dialog.getByRole('button', {name:'关闭', exact:true})
        const scrollArea = entry === '缩略图' ? dialog.locator('.preview-grid') : dialog
        assert(await scrollArea.evaluate(el => {
          el.scrollTop = el.scrollHeight
          return el.scrollTop > 0
        }))
        assert(await close.evaluate(el => {
          const bounds = el.getBoundingClientRect()
          const hit = document.elementFromPoint(bounds.x + bounds.width / 2, bounds.y + bounds.height / 2)
          return el.contains(hit)
        }), `${name}滚动到底后仍应能点击关闭`)
        await admin.keyboard.press('ArrowRight')
        await close.click()
        await dialog.waitFor({state:'hidden'})
        assert.equal(await admin.getByRole('slider', {name:'页码'}).inputValue(), '1')
        assert(await trigger.evaluate(el => document.activeElement === el))
      }
      const shortcuts = admin.getByRole('dialog', {name:'快捷键', exact:true})
      await admin.keyboard.press('Shift+H')
      await shortcuts.waitFor({timeout:3000})
      await admin.keyboard.press('Shift+H')
      await shortcuts.waitFor({state:'hidden', timeout:3000})
      return
    }
    if (process.argv.includes('--login-retry')) {
      const login = await browser.newPage({viewport:{width:320,height:568}})
      await login.goto(base + '/#/library')
      const password = login.getByLabel('密码', {exact:true})
      await login.getByLabel('邮箱').fill('admin@example.test')
      await password.fill('wrong-password')
      await password.press('Enter')
      await login.getByRole('alert').filter({hasText:'邮箱或密码错误'}).waitFor()
      await password.fill('test-reader')
      await login.route('**/api/login', route => route.fulfill({status:503, body:''}), {times:1})
      await password.press('Enter')
      await login.getByRole('alert').filter({hasText:'服务暂时不可用，请稍后重试'}).waitFor({timeout:2500})
      assert.equal(await password.inputValue(), 'test-reader')
      await password.press('Enter')
      await login.locator('.volume-card .card').first().waitFor()
      await login.goto(base + '/#/account/password')
      const replacement = 'replacement-pass'
      await login.getByLabel('当前密码').fill('test-reader')
      await login.getByLabel('新密码', {exact:true}).fill(replacement)
      const confirm = login.getByLabel('确认新密码')
      await confirm.fill(replacement)
      await login.route('**/api/me/password', route => route.abort(), {times:1})
      await confirm.press('Enter')
      await login.getByRole('alert').filter({hasText:'无法连接服务，请检查网络后重试'}).waitFor({timeout:2500})
      await confirm.press('Enter')
      await login.getByRole('heading', {name:'登录'}).waitFor()
      const notice = login.getByRole('status').filter({hasText:'密码已修改，请重新登录'})
      assert(await notice.isVisible())
      assert.equal((await admin.request.get(base + '/api/books')).status(), 401)
      await login.getByLabel('邮箱').fill('admin@example.test')
      await password.fill(replacement)
      await password.press('Enter')
      await login.getByLabel('搜索书库').waitFor()
      assert.equal((await login.request.get(base + '/api/books')).status(), 200)
      assert.equal(await notice.count(), 0)
      return
    }
    if (process.argv.includes('--restore-volume-pages')) {
      const books = await fixtureBooks(admin, base)
      const original = books.find(book => book.title === 'Moon Atlas')
      const detailURL = base + '/api/books/' + original.id
      assert((await admin.request.put(detailURL + '/progress', {data:7})).ok())
      const library = path.join(temp, '.local/library')
      const source = path.join(library, original.source)
      const backup = path.join(temp, 'original.cbz')
      fs.renameSync(source, backup)
      execFileSync('python3', ['-c', `
from zipfile import ZipFile
import sys
with ZipFile(sys.argv[1]) as original, ZipFile(sys.argv[2], 'w') as shorter:
    for name in ['cover.png', 'Part2/1.png', './Part2/2.png', 'Part2/10.png', 'ComicInfo.xml']:
        shorter.writestr(name, original.read(name))
`, backup, source])
      await scanFromShelf(admin)
      await admin.goto(base + '/#/book/' + original.id)
      await admin.getByText('已读', {exact:true}).waitFor()
      const releaseScan = await startDelayedScan(admin)
      fs.renameSync(backup, source)
      await releaseScan()
      await admin.locator('.book-submeta').filter({hasText:/第 7.5 卷.*10 页/}).waitFor()
      await admin.getByText('已读至第 7 页', {exact:true}).waitFor({timeout:2500})
      await admin.getByRole('link', {name:'继续阅读', exact:true}).click()
      await admin.getByAltText('第 7 页', {exact:true}).evaluate(image => image.decode())
      return
    }
    if (process.argv.includes('--scan-list-navigation')) {
      const books = await fixtureBooks(admin, base)
      const [current, removed, remaining] = ['Moon Atlas','Fern Valley','Chapter Study']
        .map(title => books.find(book => book.title === title))
      const created = await admin.request.post(base + '/api/readlists', {data:{
        name:'扫描时阅读', books:[current.id,removed.id,remaining.id]
      }})
      assert(created.ok())
      const list = await created.json()
      for (const kind of ['later','favorite']) {
        for (const book of [current, remaining]) {
          await admin.getByRole('checkbox', {name:'选择 ' + book.title, exact:true}).check()
        }
        await admin.getByRole('button', {name:kind==='later'?'稍后阅读':'收藏',exact:true}).click()
        await admin.getByRole('status').filter({hasText:kind==='later'?'已加入稍后阅读':'已加入我的收藏'}).waitFor({timeout:2500})
        const marked = await (await admin.request.get(base+'/api/me/marks/'+kind)).json()
        assert.deepEqual(marked.items.map(book=>book.id).sort(),[current.id,remaining.id].sort())
      }
      const members = await admin.request.get(base + '/api/readlists/' + list.id + '/members?page=1')
      assert.deepEqual((await members.json()).ids, [current.id,removed.id,remaining.id])
      const summary = await admin.request.get(base + '/api/readlists/summaries?id=' + list.id)
      const [savedList] = await summary.json()
      assert.equal(savedList.count, 3)
      assert.equal(savedList.revision, list.revision)
      const releaseScan = await startDelayedScan(admin)
      await admin.evaluate(hash => { location.hash = hash }, '/book/' + current.id + '/read?list=' + list.id)
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      await admin.keyboard.press('Escape')
      const next = admin.getByRole('link', {name:'阅读下一本'})
      await next.waitFor()
      assert((await next.getAttribute('href')).includes(removed.id))
      fs.renameSync(path.join(temp, '.local/library', removed.source), path.join(temp, 'held.cbz'))
      await releaseScan()
      await admin.getByRole('status').filter({hasText:'扫描完成'}).waitFor()
      await admin.locator('.reader-bottom a[href*="' + remaining.id + '"]').click({timeout:2500})
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      assert(new URL(admin.url()).hash.includes(remaining.id))
      return
    }
    if (process.argv.includes('--cbl-import')) {
      const books = await fixtureBooks(admin, base)
      const volumes = ['Original', 'Copy', 'Next'].map(name => books.find(book => book.source === `CBL Series/${name}.cbz`))
      for (const [index, volume] of volumes.entries()) {
        assert(volume)
        assert((await admin.request.patch(`${base}/api/books/${volume.id}/metadata`, {data:{number:'7.5',releaseDate:`${1990 + index * 15}-01-01`}})).ok())
      }
      const [, chosen, next] = volumes
      await admin.goto(base + '/#/shared-lists')
      await admin.getByRole('button',{name:'导入 CBL'}).click()
      const longListName = 'ComicRackMigration'.repeat(5)
      const cbl = `<ReadingList><Name>${longListName}</Name><Books><Book Series="Published Series" Number="7.50"/><Book><FileName>Missing.cbz</FileName></Book><Book/><Book Series="CBL Series" Number="7.5"><FileName>D:\\Comics\\NEXT.ZIP</FileName></Book></Books></ReadingList>`
      const upload = admin.getByLabel('导入 ComicRack 书单')
      const validFile = {name:'list.cbl',mimeType:'application/xml',buffer:Buffer.from(cbl)}
      const credentials = {email:'cbl-reader@example.test', password:'reader-check'}
      assert((await admin.request.post(base + '/api/users', {data:credentials})).ok())
      const ordinaryReader = await browser.newPage()
      try {
        assert((await ordinaryReader.request.post(base + '/api/login', {data:credentials})).ok())
        await skipGuide(ordinaryReader,base)
        const preview = await ordinaryReader.request.post(base + '/api/readlists/cbl-preview', {data:cbl})
        assert.equal(preview.status(), 200)
        await ordinaryReader.goto(base + '/#/shared-lists')
        await ordinaryReader.getByRole('heading', {name:'我的书单', exact:true}).waitFor()
        await ordinaryReader.getByRole('button',{name:'导入 CBL'}).click()
        await ordinaryReader.getByLabel('导入 ComicRack 书单').waitFor()
      } finally {
        await ordinaryReader.context().close()
      }
      await admin.route('**/api/readlists/cbl-preview', route => route.fulfill({status:503}), {times:1})
      await upload.setInputFiles(validFile)
      await admin.getByRole('alert').filter({hasText:'无法读取书单'}).waitFor({timeout:3000})
      await upload.setInputFiles({...validFile, buffer:Buffer.from('<ReadingList>')})
      await admin.getByRole('alert').filter({hasText:'无效的 ComicRack 书单'}).waitFor()
      await upload.setInputFiles(validFile)
      await admin.getByLabel('导入名称').fill('放弃的书单')
      await admin.getByRole('button', {name:'取消', exact:true}).press('Enter', {timeout:3000})
      assert.equal(await admin.locator('.import-preview').count(), 0)
      assert(await upload.evaluate(input => document.activeElement === input))
      const listsAfterCancel = await (await admin.request.get(base + '/api/readlists/summaries')).json()
      assert(!listsAfterCancel.some(list => list.name === '放弃的书单'))
      await upload.setInputFiles(validFile)
      assert.equal(await admin.getByLabel('导入名称').inputValue(), longListName)
      const filenameOnly = String.raw`<?xml version="1.0" encoding="UTF-16"?><ReadingList><Name>文件名书单</Name><Books><Book><FileName>D:\Comics\COPY.ZIP</FileName></Book></Books></ReadingList>`
      await upload.setInputFiles({...validFile, buffer:Buffer.from('\uFEFF' + filenameOnly, 'utf16le')})
      assert.equal(await admin.getByRole('combobox', {name:'COPY.ZIP', exact:true}).inputValue(), chosen.id)
      await admin.getByRole('dialog').getByRole('button', {name:'创建书单', exact:true}).click()
      await admin.getByRole('heading', {name:'文件名书单', exact:true}).waitFor()
      const filenameListId = new URL(admin.url()).hash.split('/').at(-1)
      const filenameMembers = await admin.request.get(`${base}/api/readlists/${filenameListId}/members?page=1`)
      assert(filenameMembers.ok())
      assert.deepEqual((await filenameMembers.json()).ids, [chosen.id])
      await admin.goto(base + '/#/shared-lists')
      await admin.getByRole('button',{name:'导入 CBL'}).click()
      const missingRows = '<Book><FileName>Absent.cbz</FileName></Book>'.repeat(49)
      const pagedCBL = `<ReadingList><Name>分页导入</Name><Books><Book><FileName>Copy.cbz</FileName></Book>${missingRows}<Book><FileName>Next.cbz</FileName></Book><Book><FileName>Copy.cbz</FileName></Book><Book Series="Published Series" Number="7.5"/></Books></ReadingList>`
      await upload.setInputFiles({...validFile, buffer:Buffer.from(pagedCBL)})
      await admin.getByRole('button', {name:'下一页', exact:true}).click({timeout:3000})
      assert.equal(await admin.locator('.import-preview select').count(), 3)
      assert.equal(await admin.getByRole('combobox', {name:'Next.cbz', exact:true}).inputValue(), next.id)
      await admin.getByRole('button', {name:'跳过 49 个未匹配条目', exact:true}).click()
      await admin.getByRole('button', {name:'上一页', exact:true}).click()
      assert.equal(await admin.locator('.import-preview select').count(), 50)
      assert.equal(await admin.getByRole('combobox', {name:'Copy.cbz', exact:true}).inputValue(), chosen.id)
      await admin.getByRole('button', {name:'定位待处理条目', exact:true}).press('Enter', {timeout:3000})
      const unresolved = admin.getByRole('combobox', {name:'Published Series 7.5', exact:true})
      assert(await unresolved.evaluate(select => select === document.activeElement))
      await unresolved.selectOption('skip')
      await admin.getByRole('button', {name:'上一页', exact:true}).click()
      const jumpToDuplicate = admin.getByRole('button', {name:'定位重复条目', exact:true})
      await jumpToDuplicate.press('Enter', {timeout:3000})
      const duplicateChoice = admin.getByRole('combobox', {name:'Copy.cbz', exact:true})
      assert.equal(await duplicateChoice.getAttribute('aria-invalid'), 'true')
      assert(await duplicateChoice.evaluate(select => select === document.activeElement))
      await duplicateChoice.selectOption('skip')
      await admin.getByRole('dialog').getByRole('button', {name:'创建书单', exact:true}).click()
      await admin.getByRole('heading', {name:'分页导入', exact:true}).waitFor()
      const pagedID = new URL(admin.url()).hash.split('/').at(-1)
      assert.deepEqual((await (await admin.request.get(`${base}/api/readlists/${pagedID}/members?page=1`)).json()).ids, [chosen.id, next.id])
      await admin.goto(base + '/#/shared-lists')
      await admin.getByRole('button',{name:'导入 CBL'}).click()
      const yearOnly = '<ReadingList><Name>按年份导入</Name><Books><Book Series="CBL Series" Number="7.5" Year="2020"/></Books></ReadingList>'
      await upload.setInputFiles({...validFile, buffer:Buffer.from(yearOnly)})
      assert.equal(await admin.getByRole('combobox', {name:'CBL Series 7.5', exact:true}).inputValue(), next.id)
      await admin.getByRole('dialog').getByRole('button', {name:'创建书单', exact:true}).click()
      await admin.getByRole('heading', {name:'按年份导入', exact:true}).waitFor()
      const yearListId = new URL(admin.url()).hash.split('/').at(-1)
      const yearMembers = await admin.request.get(`${base}/api/readlists/${yearListId}/members?page=1`)
      assert(yearMembers.ok())
      assert.deepEqual((await yearMembers.json()).ids, [next.id])
      await admin.goto(base + '/#/shared-lists')
      await admin.getByRole('button',{name:'导入 CBL'}).click()
      await upload.setInputFiles(validFile)
      await admin.setViewportSize({width:320,height:720})
      const ambiguous = admin.getByRole('combobox', {name:'Published Series 7.50', exact:true})
      await ambiguous.waitFor()
      assert(await admin.locator('.import-preview').evaluate(form =>
        [...form.querySelectorAll('input, select, button')].every(control => {
          const bounds = control.getBoundingClientRect()
          return bounds.left >= 0 && bounds.right <= innerWidth
        })))
      assert.equal(await ambiguous.inputValue(), '')
      const sources = await (await admin.request.get(base + '/api/libraries')).json()
      const libraryName = sources.find(source => source.id === chosen.libraryId).name
      const chosenOption = ambiguous.getByRole('option').filter({hasText: `${libraryName} / ${chosen.source}`})
      assert.equal(await chosenOption.getAttribute('value'), chosen.id)
      await ambiguous.selectOption(chosen.id)
      assert.equal(await admin.getByRole('combobox', {name:'CBL Series 7.5', exact:true}).inputValue(), next.id)
      await admin.getByRole('button', {name:'跳过 2 个未匹配条目', exact:true}).press('Enter', {timeout:3000})
      assert(await admin.getByLabel('导入名称').evaluate(input => document.activeElement === input))
      assert.equal(await admin.getByRole('combobox', {name:'Missing.cbz', exact:true}).inputValue(), 'skip')
      assert.equal(await admin.getByRole('combobox', {name:'条目 3', exact:true}).inputValue(), 'skip')
      assert.equal(await ambiguous.inputValue(), chosen.id)
      const createList = admin.getByRole('dialog').getByRole('button', {name:'创建书单', exact:true})
      await ambiguous.selectOption(next.id)
      const repeatedVolume = admin.getByRole('combobox', {name:'CBL Series 7.5', exact:true})
      assert.equal(await repeatedVolume.getAttribute('aria-invalid'), 'true')
      assert(await createList.isDisabled())
      await ambiguous.selectOption(chosen.id)
      assert.equal(await repeatedVolume.getAttribute('aria-invalid'), null)
      await admin.route('**/api/readlists', route => route.fulfill({status:503}), {times:1})
      await createList.click()
      await admin.getByRole('alert').filter({hasText:'无法保存书单'}).waitFor({timeout:3000})
      assert.equal(await ambiguous.inputValue(), chosen.id)
      assert.equal(await admin.getByLabel('导入名称').inputValue(), longListName)
      const [removed] = volumes
      await ambiguous.selectOption(removed.id)
      fs.renameSync(path.join(temp, '.local/library', removed.source), path.join(temp, 'held-cbl.cbz'))
      const scan = await admin.request.post(base + '/api/library/scan')
      assert(scan.ok())
      const job = await scan.json()
      await admin.waitForFunction(async id => (await (await fetch('/api/tasks')).json()).some(task => task.id === id && task.state === 'done'), job.id)
      const rejected = admin.waitForResponse(response => response.url() === base + '/api/readlists' && response.request().method() === 'POST')
      await createList.click()
      assert.equal((await rejected).status(), 400)
      await admin.getByRole('alert').filter({hasText:'书籍已移出书库'}).waitFor()
      const listsAfterFailure = await (await admin.request.get(base + '/api/readlists/summaries')).json()
      assert(!listsAfterFailure.some(list => list.name === longListName))
      const similarSource = 'cbl series/Copy.cbz'
      fs.mkdirSync(path.join(temp, '.local/library/cbl series'))
      fs.copyFileSync(path.join(temp, '.local/library', chosen.source), path.join(temp, '.local/library', similarSource))
      const copyScan = await admin.request.post(base + '/api/library/scan')
      assert(copyScan.ok())
      const copyJob = await copyScan.json()
      await admin.waitForFunction(async id => (await (await fetch('/api/tasks')).json()).some(task => task.id === id && task.state === 'done'), copyJob.id)
      const booksAfterScan = await fixtureBooks(admin, base)
      const similar = booksAfterScan.find(book => book.source === similarSource)
      assert(similar && similar.id !== chosen.id)
      assert((await admin.request.patch(`${base}/api/books/${similar.id}/metadata`, {data:{number:'7.5',releaseDate:'2005-01-01'}})).ok())
      await ambiguous.selectOption(chosen.id)
      await createList.click()
      await admin.getByRole('heading', {name:longListName}).waitFor()
      const listURL = admin.url()
      assert(await admin.getByRole('heading', {name:longListName}).evaluate(heading => {
        const toolbar = heading.parentElement
        return [...toolbar.querySelectorAll('h1, a, button')].every(control => {
          const bounds = control.getBoundingClientRect()
          return bounds.left >= 0 && bounds.right <= innerWidth
        })
      }), '书单标题和操作应位于窄屏视口内')
      const [exported] = await Promise.all([
        admin.waitForEvent('download'),
        admin.getByRole('link', {name:'导出 CBL', exact:true}).click(),
      ])
      assert.match(exported.suggestedFilename(), /\.cbl$/)
      const exportPath = await exported.path()
      await admin.goto(base + '/#/shared-lists')
      await admin.getByRole('button',{name:'导入 CBL'}).click()
      await upload.setInputFiles(exportPath)
      const exportedChoices = admin.locator('.import-preview select')
      assert.equal(await exportedChoices.nth(0).inputValue(), chosen.id)
      assert.equal(await exportedChoices.nth(1).inputValue(), next.id)
      await admin.getByLabel('导入名称').fill('重导入书单')
      await admin.getByRole('dialog').getByRole('button', {name:'创建书单', exact:true}).click()
      await admin.getByRole('heading', {name:'重导入书单', exact:true}).waitFor()
      const reimportedID = new URL(admin.url()).hash.split('/').at(-1)
      const reimportedMembers = `${base}/api/readlists/${reimportedID}/members?page=1`
      assert.deepEqual((await (await admin.request.get(reimportedMembers)).json()).ids, [chosen.id, next.id])
      await admin.goto(listURL)
      const listId = new URL(listURL).hash.split('/').at(-1)
      const memberURL = `${base}/api/readlists/${listId}/members?page=1`
      assert.deepEqual((await (await admin.request.get(memberURL)).json()).ids, [chosen.id,next.id])
      await stop()
      await start()
      await admin.reload()
      await admin.getByRole('heading', {name:longListName}).waitFor()
      assert.deepEqual((await (await admin.request.get(memberURL)).json()).ids, [chosen.id,next.id])
      assert.deepEqual((await (await admin.request.get(reimportedMembers)).json()).ids, [chosen.id, next.id])
      await admin.goto(`${base}/#/book/${chosen.id}/read?list=${listId}`)
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      await admin.keyboard.press('Escape')
      await admin.getByRole('link', {name:'阅读下一本', exact:true}).click()
      await admin.waitForURL(url => url.hash.includes(`/book/${next.id}/read`))
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      return
    }
    if (process.argv.includes('--cover-upload')) {
      admin.setDefaultTimeout(5000)
      const books = await fixtureBooks(admin, base)
      const book = books.find(book => book.source.endsWith('007.cbz'))
      const url = base + `/api/books/${book.id}/cover`
      const original = await (await admin.request.get(url)).body()
      await admin.goto(base + `/#/book/${book.id}`)
      await admin.getByRole('button', {name:'编辑元数据与封面'}).click()
      const choose = admin.getByRole('button', {name:'选择封面'})
      await choose.click()
      const upload = admin.getByLabel('上传封面')
      await upload.setInputFiles({name:'bad.png', mimeType:'image/png', buffer:Buffer.from('bad')})
      await admin.getByText('无效的封面图片').waitFor()
      const png = await admin.locator('.book-cover').evaluate(() => {
        const canvas = document.createElement('canvas')
        canvas.width = 50
        canvas.height = 70
        const ctx = canvas.getContext('2d')
        ctx.fillStyle = 'red'
        ctx.fillRect(0, 0, 50, 70)
        return canvas.toDataURL().split(',')[1]
      })
      await upload.setInputFiles({name:'cover.png', mimeType:'image/png', buffer:Buffer.from(png,'base64')})
      await choose.waitFor()
      await admin.locator('.book-cover').evaluate(async img => { await img.decode(); if (img.naturalWidth !== 50) throw Error('上传封面未显示') })
      const reset = admin.getByRole('button', {name:'删除封面',exact:true})
      await admin.setViewportSize({width:390,height:844})
      await reset.waitFor()
      assert.equal((await choose.boundingBox()).y, (await reset.boundingBox()).y)
      await admin.route(url+'*', route => route.request().method()==='PUT'
        ? route.fulfill({status:409,body:'文件已更新，请刷新后重新选页'}) : route.continue(), {times:1})
      await reset.click()
      await admin.getByRole('alert').filter({hasText:'文件已更新'}).waitFor()
      await reset.click()
      await admin.getByText('已恢复默认封面',{exact:true}).waitFor()
      assert.deepEqual(await (await admin.request.get(url)).body(), original)
      await admin.setViewportSize({width:1280,height:720})
      await choose.click()
      await admin.getByLabel('封面页码').fill('2')
      await admin.getByRole('button',{name:'保存封面'}).click()
      await reset.waitFor()
      assert.notDeepEqual(await (await admin.request.get(url)).body(), original)
      await reset.click()
      await admin.getByText('已恢复默认封面',{exact:true}).waitFor()
      assert.deepEqual(await (await admin.request.get(url)).body(), original)
      const second = await admin.evaluate(() => {
        const canvas = document.createElement('canvas')
        canvas.width = 40
        canvas.height = 60
        return canvas.toDataURL().split(',')[1]
      })
      await choose.click()
      await upload.setInputFiles({name:'second.png', mimeType:'image/png', buffer:Buffer.from(second,'base64')})
      await choose.waitFor()
      await choose.click()
      const candidates = admin.locator('.cover-candidates li')
      await candidates.nth(1).getByRole('button', {name:'使用此图'}).click()
      await candidates.nth(1).getByRole('button', {name:'当前封面'}).waitFor()
      await admin.locator('.book-cover').evaluate(async img => { await img.decode(); if (img.naturalWidth !== 50) throw Error('未切换到第一张封面') })
      await candidates.nth(1).getByRole('button', {name:'删除',exact:true}).click()
      await candidates.nth(1).waitFor({state:'detached'})
      assert.deepEqual(await (await admin.request.get(url)).body(), original)
      const key = book.libraryId
      await admin.goto(base + `/#/library/${key}/series/${encodeURIComponent(book.series)}`)
      const seriesCover = admin.getByAltText('系列封面', {exact:true})
      const editSeries = admin.getByRole('button',{name:'编辑系列资料'})
      await editSeries.click()
      await admin.locator('input[aria-label="上传系列封面"]').setInputFiles({name:'cover.png', mimeType:'image/png', buffer:Buffer.from(png,'base64')})
      await admin.getByText('系列封面已更新').waitFor()
      await seriesCover.evaluate(async img => { await img.decode(); if (img.naturalWidth !== 50) throw Error('系列封面未显示') })
      assert.deepEqual(await (await admin.request.get(url)).body(), original)
      const seriesPage = admin.url()
      const artworkUrl = new URL(await seriesCover.getAttribute('src'), base).href
      const artwork = await admin.request.get(artworkUrl)
      assert(artwork.ok())
      const etag = artwork.headers().etag
      assert(etag)
      assert.equal((await admin.request.get(artworkUrl, {headers:{'If-None-Match': etag}})).status(),304)
      assert.equal((await fetch(artworkUrl, {headers:{'If-None-Match': etag}})).status,401)
      await admin.goto(base + `/#/library/${key}`)
      const card = admin.getByRole('link', {name:new RegExp(book.series)}).filter({has:admin.locator('img')})
      await card.scrollIntoViewIfNeeded()
      // srcset reports a density-corrected naturalWidth, not the JPEG pixel width.
      const cardURL = await card.locator('img').evaluate(async img => { await img.decode(); return img.currentSrc })
      assert.deepEqual(await (await admin.request.get(cardURL)).body(), await artwork.body())
      await admin.goto(seriesPage)
      await editSeries.click()
      await admin.getByRole('button', {name:'恢复首卷封面'}).click()
      await admin.getByText('系列封面已更新').waitFor()
      assert.deepEqual(await (await admin.request.get(new URL(await seriesCover.getAttribute('src'),base).href)).body(),original)
      const restored = await admin.request.get(artworkUrl, {headers:{'If-None-Match': etag}, maxRedirects:0})
      assert.equal(restored.status(),200)
      assert.deepEqual(await restored.body(), original)
      await admin.locator('input[aria-label="上传系列封面"]').setInputFiles({name:'second.png',mimeType:'image/png',buffer:Buffer.from(second,'base64')})
      await admin.getByText('系列封面已更新').waitFor()
      await admin.getByRole('button',{name:'管理系列封面'}).click()
      const seriesCandidates = admin.locator('li').filter({has:admin.getByAltText(/^上传系列封面 /)})
      await seriesCandidates.nth(1).getByRole('button',{name:'使用此图'}).click()
      await seriesCandidates.nth(1).getByRole('button',{name:'当前封面'}).waitFor()
      await seriesCandidates.nth(1).getByRole('button',{name:'删除',exact:true}).click()
      await seriesCandidates.nth(1).waitFor({state:'detached'})
      assert.deepEqual(await (await admin.request.get(artworkUrl)).body(),original)
      return
    }
    if (process.argv.includes('--original-download')) {
      const reader = await browser.newPage()
      const credentials = {email:'download@example.test', password:'test-reader'}
      assert((await admin.request.post(base + '/api/users', {data:credentials})).ok())
      assert((await reader.request.post(base + '/api/login', {data:credentials})).ok())
      await skipGuide(reader,base)
      const {user} = await (await reader.request.get(base + '/api/session')).json()
      const books = await fixtureBooks(reader, base)
      const book = books.find(book => book.source === 'Fern Valley.cbz')
      const file = base + `/api/books/${book.id}/file`
      const partial = await reader.request.get(file, {headers:{Range:'bytes=0-15'}})
      assert.equal(partial.status(), 206)
      assert.equal(partial.headers()['cache-control'], 'private, no-store')
      const original = fs.readFileSync(path.join(temp, '.local/library', book.source))
      assert.deepEqual(await partial.body(), original.subarray(0, 16))
      await reader.goto(base + `/#/book/${book.id}`)
      const download = reader.waitForEvent('download')
      await reader.getByRole('link', {name:'下载', exact:true}).click()
      const saved = await download
      assert.equal(saved.suggestedFilename(), book.source)
      assert.deepEqual(fs.readFileSync(await saved.path()), original)
      assert((await admin.request.put(base + `/api/readers/${user.id}/download`, {data:false})).ok())
      const revoked = await reader.request.get(file, {headers:{'If-Modified-Since':partial.headers()['last-modified']}})
      assert.equal(revoked.status(), 403)
      await reader.evaluate(() => window.dispatchEvent(new Event("focus")))
      await reader.getByRole("link", {name:"下载", exact:true}).waitFor({state:"hidden", timeout:3000})
      assert((await admin.request.put(base + `/api/readers/${user.id}/download`, {data:true})).ok())
      await reader.evaluate(() => window.dispatchEvent(new Event('focus')))
      await reader.getByRole('link', {name:'下载', exact:true}).waitFor({timeout:3000})
      const key = book.libraryId
      const seriesQuery = new URLSearchParams({library:key, series:book.series})
      const seriesFile = base + '/api/series/file?' + seriesQuery
      await reader.goto(base + `/#/library/${key}/series/${encodeURIComponent(book.series)}`)
      const seriesLink = reader.getByRole('link', {name:'下载系列', exact:true})
      await reader.locator('.series-cover').waitFor()
      assert.equal(await seriesLink.count(), 0)
      const zipped = await reader.request.get(seriesFile)
      assert(zipped.ok())
      const zipPath = path.join(temp, 'series.zip')
      fs.writeFileSync(zipPath, await zipped.body())
      execFileSync('python3', ['-c', `
import sys
from pathlib import Path
from zipfile import ZipFile
with ZipFile(sys.argv[1]) as series:
    assert sys.argv[2] in series.namelist()
    assert series.read(sys.argv[2]) == Path(sys.argv[3]).read_bytes()
    assert series.testzip() is None
`, zipPath, book.source, path.join(temp, '.local/library', book.source)])
      assert((await admin.request.put(base + `/api/readers/${user.id}/download`, {data:false})).ok())
      assert.equal((await reader.request.get(seriesFile)).status(), 403)
      await reader.evaluate(() => window.dispatchEvent(new Event('focus')))
      await seriesLink.waitFor({state:'hidden', timeout:3000})
      await reader.close()
      return
    }
    if (process.argv.includes('--series-metadata') || process.argv.includes('--series-age-rating')) {
      const books = await fixtureBooks(admin, base)
      const book = books.find(book => book.title === 'Moon Atlas')
      assert(book && book.series)
      const key = book.libraryId
      const finishedSeriesURL = base + `/#/library/${key}?seriesStatus=ENDED&filters=open`
      await admin.goto(finishedSeriesURL)
      await admin.getByText('没有找到系列', {exact:true}).waitFor()
      await admin.goto(base + `/#/library/${key}/series/${encodeURIComponent(book.series)}`)
      const edit = admin.getByRole('button', {name:'编辑系列资料'})
      const save = admin.getByRole('button', {name:'保存系列资料'})
      const rating = admin.getByLabel('年龄分级')
      await edit.click()
      const longGenre = 'VeryLongGenre'.repeat(8)
      await addValues(admin, '题材', ['科幻','Fantasy','fantasy',longGenre])
      await addValues(admin, '别名', [' Lunar Atlas ', '月球图鉴', 'Lunar Atlas'])
      await admin.getByRole('button', {name:'添加链接'}).click()
      await admin.getByLabel('链接名称').fill('系列官网')
      await admin.getByLabel('链接地址').fill('https://example.org/series')
      await admin.getByRole('button', {name:'添加链接'}).click()
      await admin.getByLabel('链接名称').nth(1).fill('出版社页面')
      await admin.getByLabel('链接地址').nth(1).fill('https://example.org/publisher')
      await admin.getByLabel('出版状态').selectOption('ENDED')
      await admin.getByLabel('出版社', {exact:true}).fill('Small Press')
      await admin.getByLabel('语言', {exact:true}).fill('zh')
      await rating.fill('12')
      await admin.getByLabel('默认阅读方向').selectOption('rtl')
      await admin.getByLabel('预计总卷数').fill('24')
      const linkAddress = admin.getByLabel('链接地址').first()
      await linkAddress.fill('ftp://example.org/series')
      await save.click()
      await admin.getByRole('alert').filter({hasText:'链接需要名称及有效的 HTTP 或 HTTPS 地址'}).waitFor({timeout:3000})
      assert.equal(await linkAddress.inputValue(), 'ftp://example.org/series')
      await linkAddress.fill('https://example.org/series')
      await save.click()
      await admin.getByText('12+', {exact:true}).waitFor()
      await admin.goto(finishedSeriesURL)
      await admin.getByText('1 个系列', {exact:true}).waitFor({timeout:3000})
      await admin.goBack()
      await admin.getByText('12+', {exact:true}).waitFor()
      await admin.reload()
      await admin.getByText('12+', {exact:true}).waitFor()
      await admin.getByText('24 卷', {exact:true}).waitFor()
      const detailURL = admin.url()
      await admin.goto(base + `/#/library/${key}?genre=fantasy&filters=open`)
      const fantasy = admin.getByRole('checkbox', {name:'Fantasy', exact:true})
      await fantasy.waitFor()
      assert(await fantasy.isChecked(), '旧链接中的小写题材应勾选标准名称')
      assert.equal(await admin.getByRole('checkbox', {name:'fantasy', exact:true}).count(), 0)
      await fantasy.uncheck()
      await admin.waitForURL(url => !new URLSearchParams(url.hash.split('?')[1]).has('genre'))
      await admin.goto(detailURL)
      const desktopViewport = admin.viewportSize()
      await admin.setViewportSize({width:320, height:640})
      await admin.getByRole('link', {name:'科幻', exact:true}).click()
      await admin.waitForURL(url => new URLSearchParams(url.hash.split('?')[1]).get('genre') === '科幻')
      await admin.getByText('1 个系列', {exact:true}).waitFor()
      assert(await admin.getByRole('checkbox', {name:'科幻', exact:true}).isChecked())
      const longGenreOption = admin.getByRole('checkbox', {name:longGenre, exact:true})
      assert(await longGenreOption.evaluate(input => {
        const label = input.closest('label')
        const grid = label.parentElement
        return grid.scrollWidth <= grid.clientWidth && grid.getBoundingClientRect().right <= innerWidth
      }), '长题材名称不能超出筛选列表或屏幕')
      await admin.setViewportSize(desktopViewport)
      await admin.getByRole('link', {name:'按卷册浏览', exact:true}).click()
      await admin.waitForURL(url => url.hash.startsWith('#/library/') && new URLSearchParams(url.hash.split('?')[1]).get('genre') === '科幻')
      await admin.locator('.shelf-ready .volume-card').getByText('Moon Atlas', {exact:true}).waitFor()
      await reopenFilters(admin)
      assert(await admin.getByRole('checkbox', {name:'科幻', exact:true}).isChecked())
      await admin.goBack()
      await admin.waitForURL(url => url.hash.split('?')[0] === '#/library/' + key)
      const genreIsSelected = url => new URLSearchParams(url.hash.split('?')[1]).has('genre')
      await admin.getByRole('button', {name:'清除筛选', exact:true}).click()
      await admin.waitForURL(url => !genreIsSelected(url))
      await admin.goBack()
      await admin.waitForURL(genreIsSelected)
      await reopenFilters(admin)
      await admin.waitForFunction(() => [...document.querySelectorAll('fieldset input[type="checkbox"]')]
        .some(input => input.checked && input.closest('label')?.textContent.trim() === '科幻'))
      await admin.goBack()
      await admin.getByRole('link', {name:'Fantasy', exact:true}).waitFor()
      await admin.getByText('Lunar Atlas', {exact:true}).waitFor()
      await admin.getByText('月球图鉴', {exact:true}).waitFor()
      const seriesLink = admin.getByRole('link', {name:'系列官网', exact:true})
      await seriesLink.waitFor()
      assert.equal(await seriesLink.getAttribute('href'), 'https://example.org/series')
      const links = admin.locator('.series-link-list').getByRole('link')
      assert.deepEqual(await links.allTextContents(), ['系列官网', '出版社页面'])
      const seriesURL = admin.url()
      await admin.goto(base + '/#/')
      const search = admin.getByLabel('搜索书库')
      await search.fill('lUNAR aTLAS')
      await search.press('Enter')
      await admin.getByRole('region', {name:'卷册', exact:true}).getByRole('link', {name:/Moon Atlas/}).waitFor()
      await admin.locator('[data-results="/api/series"]').getByRole('link', {name: book.series}).click()
      await admin.getByText('月球图鉴', {exact:true}).waitFor()
      await admin.getByRole('link', {name:'Small Press', exact:true}).click({timeout:3000})
      await admin.getByText('1 个系列', {exact:true}).waitFor()
      assert.equal(await admin.getByLabel('出版社全名').inputValue(), 'Small Press')
      await admin.getByRole('link', {name:'按卷册浏览'}).click()
      await admin.waitForFunction(() => [...document.querySelectorAll('.volume-card strong')].map(x => x.textContent).join(',') === 'Moon Atlas')
      const publisherInput = admin.getByLabel('出版社全名')
      await reopenFilters(admin)
      const retryPublisher = admin.getByRole('button', {name:'重试出版社建议', exact:true})
      const failPublisherQuery = term => admin.route(url =>
        url.pathname === '/api/shelf/publishers' && url.searchParams.get('q') === term,
        route => route.fulfill({status:503}), {times:1})
      await failPublisherQuery('Press')
      await admin.getByLabel('出版社全名').fill('Press')
      await retryPublisher.waitFor({timeout:5000})
      await retryPublisher.click()
      assert.equal(await publisherInput.inputValue(), 'Press')
      await admin.getByRole('group', {name:'出版社建议'}).getByRole('button', {name:'Small Press', exact:true}).click({timeout:3000})
      assert.equal(await admin.getByLabel('出版社全名').inputValue(), 'Small Press')
      await failPublisherQuery('sMALL pRESS')
      await admin.getByLabel('出版社全名').fill('sMALL pRESS')
      await retryPublisher.waitFor({timeout:5000})
      await admin.getByRole('button', {name:'按出版社筛选'}).click()
      await admin.waitForURL(url => new URLSearchParams(url.hash.split('?')[1]).get('publisher') === 'sMALL pRESS')
      await admin.locator('.shelf-ready').waitFor()
      assert.deepEqual(await admin.locator('.volume-card strong').allTextContents(), ['Moon Atlas'])
      await admin.goto(seriesURL)
      await admin.getByRole('link', {name:'中文', exact:true}).click({timeout:3000})
      await admin.getByText('1 个系列', {exact:true}).waitFor()
      const languageFilter = admin.getByLabel('语言筛选')
      assert.equal(await languageFilter.inputValue(), 'zh')
      assert.equal(await languageFilter.locator('option:checked').textContent(), '中文')
      await admin.goBack()
      await admin.getByRole('link', {name:'已完结', exact:true}).click()
      await admin.getByText('1 个系列', {exact:true}).waitFor()
      assert.equal(new URL(admin.url()).hash.split('?')[0], `#/library/${key}`)
      assert(await admin.getByRole('checkbox', {name:'已完结', exact:true}).isChecked())
      await admin.goBack()
      await admin.getByText('月球图鉴', {exact:true}).waitFor()
      await admin.goto(base + '/#/library?filters=open')
      const ageFilter = admin.getByLabel('年龄分级筛选')
      await ageFilter.selectOption('12', {timeout:3000})
      await admin.waitForFunction(() => [...document.querySelectorAll('.volume-card strong')].map(x => x.textContent).join(',') === 'Moon Atlas')
      await admin.getByRole('link', {name:'按系列浏览'}).click()
      await admin.getByText('1 个系列', {exact:true}).waitFor()
      await reopenFilters(admin)
      assert.equal(await ageFilter.inputValue(), '12')
      await admin.goBack()
      await admin.getByRole('button', {name:'清除筛选', exact:true}).click()
      await reopenFilters(admin)
      await admin.getByLabel('语言筛选').selectOption('zh', {timeout:3000})
      await admin.waitForFunction(() => [...document.querySelectorAll('.volume-card strong')].map(x => x.textContent).join(',') === 'Moon Atlas')
      await admin.getByRole('link', {name:'按系列浏览'}).click()
      await admin.getByText('1 个系列', {exact:true}).waitFor()
      await reopenFilters(admin)
      assert.equal(await admin.getByLabel('语言筛选').inputValue(), 'zh')
      await admin.goBack()
      await admin.getByRole('button', {name:'清除筛选', exact:true}).click()
      const defaultPublisher = admin.getByRole('group', {name:'出版社建议'}).getByRole('button', {name:'Small Press', exact:true})
      await reopenFilters(admin)
      await defaultPublisher.click({timeout:3000})
      assert.equal(await admin.getByLabel('出版社全名').inputValue(), 'Small Press')
      await admin.getByRole('button', {name:'清除筛选', exact:true}).click()
      await reopenFilters(admin)
      await admin.getByRole('checkbox', {name:'连载中', exact:true}).check()
      await admin.getByRole('checkbox', {name:'已完结', exact:true}).check()
      await admin.waitForFunction(() => [...document.querySelectorAll('.volume-card strong')].map(x => x.textContent).join(',') === 'Moon Atlas')
      await admin.getByRole('link', {name:'按系列浏览'}).click()
      await reopenFilters(admin)
      assert(await admin.getByRole('checkbox', {name:'连载中', exact:true}).isChecked())
      assert(await admin.getByRole('checkbox', {name:'已完结', exact:true}).isChecked())
      await admin.getByText('1 个系列', {exact:true}).waitFor()
      await admin.getByRole('button', {name:'清除筛选', exact:true}).click()
      assert.equal(await admin.getByRole('group', {name:'出版状态'}).locator('input:checked').count(), 0)
      const readerURL = base + `/#/book/${book.id}/read?incognito=true`
      const preferencesURL = base + '/api/me/reader-preferences'
      const preferenceWrites = []
      admin.on('request', request => {
        if (request.url() === preferencesURL && request.method() === 'PUT') {
          preferenceWrites.push(request)
        }
      })
      const openReader = async () => {
        await admin.goto(readerURL)
        await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      }
      await openReader()
      assert.equal((await (await admin.request.get(preferencesURL)).json()).direction, 'ltr')
      await admin.keyboard.press('ArrowLeft')
      await admin.getByAltText('第 2 页', {exact:true}).waitFor()
      await admin.keyboard.press('l')
      await admin.keyboard.press('ArrowRight')
      await admin.getByAltText('第 3 页', {exact:true}).waitFor()
      await admin.goto(seriesURL)
      await openReader()
      await admin.keyboard.press('ArrowLeft')
      await admin.getByAltText('第 2 页', {exact:true}).waitFor()
      assert.equal(preferenceWrites.length, 0)
      assert.equal((await (await admin.request.get(preferencesURL)).json()).direction, 'ltr')
      await admin.goto(seriesURL)
      await edit.click()
      await admin.getByLabel('默认阅读方向').selectOption('webtoon', {timeout:3000})
      await save.click()
      await edit.waitFor()
      const otherBook = books.find(candidate => candidate.title === 'Fern Valley')
      assert(otherBook && otherBook.series !== book.series)
      const listResponse = await admin.request.post(base + '/api/readlists', {
        data: {name:'跨系列布局验收', books:[book.id, otherBook.id]}
      })
      assert(listResponse.ok())
      const {id: listID} = await listResponse.json()
      const layout = admin.getByRole('combobox', {name:'页面布局'})
      await admin.goto(readerURL + '&list=' + listID)
      await admin.locator('.webtoon').waitFor()
      await admin.keyboard.press('s')
      await admin.getByRole('combobox', {name:'阅读方向'}).selectOption('ltr')
      await admin.locator('.webtoon').waitFor({state:'hidden'})
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      await admin.keyboard.press('Escape')
      for (const expected of ['cover', 'paired', 'single']) {
        await admin.keyboard.press('d')
        await admin.keyboard.press('s')
        assert.equal(await layout.inputValue(), expected)
        await admin.keyboard.press('Escape')
      }
      assert.equal(preferenceWrites.length, 0)
      await admin.getByRole('link', {name:'阅读下一本', exact:true}).click()
      await admin.waitForURL(url => url.hash.includes(`/book/${otherBook.id}/read`))
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      assert.equal(await admin.locator('.webtoon').count(), 0)
      await admin.keyboard.press('s')
      assert.equal(await layout.inputValue(), 'single')
      await admin.keyboard.press('Escape')
      await admin.getByRole('link', {name:'阅读上一本', exact:true}).click()
      await admin.locator('.webtoon').getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      assert.equal(preferenceWrites.length, 0)
      await admin.goto(seriesURL)
      await admin.goto(readerURL)
      await admin.locator('.webtoon').waitFor()
      await admin.goto(seriesURL)
      await edit.click()
      await admin.getByRole('button',{name:'移除 Lunar Atlas'}).click()
      await admin.getByRole('button',{name:'移除 月球图鉴'}).click()
      await admin.getByRole('button', {name:'移除链接'}).first().click()
      await rating.fill('')
      await admin.getByLabel('预计总卷数').fill('')
      await admin.getByLabel('默认阅读方向').selectOption('')
      await save.click()
      await save.waitFor({state:'hidden'})
      assert.equal(await admin.getByText('12+', {exact:true}).count(), 0)
      assert.equal(await admin.getByText('24 卷', {exact:true}).count(), 0)
      assert.equal(await admin.getByText('Lunar Atlas', {exact:true}).count(), 0)
      await admin.reload()
      await admin.getByRole('link', {name:'出版社页面', exact:true}).waitFor()
      assert.deepEqual(await links.allTextContents(), ['出版社页面'])
      assert.equal(await seriesLink.count(), 0)
      await openReader()
      await admin.keyboard.press('ArrowRight')
      await admin.getByAltText('第 2 页', {exact:true}).waitFor()
      const saved = admin.waitForResponse(response => response.url() === preferencesURL &&
        response.request().method() === 'PUT')
      await admin.keyboard.press('r')
      assert((await saved).ok())
      assert.equal((await (await admin.request.get(preferencesURL)).json()).direction, 'rtl')
      await admin.goto(seriesURL)
      await edit.click()
      await admin.getByLabel('默认阅读方向').selectOption('vertical', {timeout:3000})
      await save.click()
      await edit.waitFor()
      await openReader()
      await admin.keyboard.press('ArrowDown')
      await admin.getByAltText('第 2 页', {exact:true}).waitFor({timeout:3000})
      await admin.keyboard.press('ArrowUp')
      await admin.getByAltText('第 1 页', {exact:true}).waitFor({timeout:3000})
      assert.equal(preferenceWrites.length, 1)
      async function setReaderOption(label, change) {
        await admin.keyboard.press('s')
        const option = admin.getByLabel(label)
        const saved = admin.waitForResponse(response => response.url() === preferencesURL &&
          response.request().method() === 'PUT')
        const [response] = await Promise.all([saved, change(option)])
        assert(response.ok())
        await admin.waitForFunction(() => !document.querySelector('.reader-options input[type=checkbox]').disabled)
        await admin.keyboard.press('Escape')
      }
      await setReaderOption('滑动翻页', option => option.check())
      const touch = await admin.context().newCDPSession(admin)
      try {
        await touch.send('Emulation.setTouchEmulationEnabled', {enabled:true})
        const swipe = async (start, end) => {
          await touch.send('Input.dispatchTouchEvent', {type:'touchStart', touchPoints:[{x:180,y:start}]})
          await touch.send('Input.dispatchTouchEvent', {type:'touchMove', touchPoints:[{x:180,y:end}]})
          await touch.send('Input.dispatchTouchEvent', {type:'touchEnd', touchPoints:[]})
        }
        await swipe(260, 140)
        await admin.getByAltText('第 2 页', {exact:true}).waitFor({timeout:3000})
        await swipe(140, 260)
        await admin.getByAltText('第 1 页', {exact:true}).waitFor({timeout:3000})
        await setReaderOption('滑动翻页', option => option.uncheck())
        await swipe(260, 140)
        assert(await admin.getByAltText('第 1 页', {exact:true}).isVisible())

        await setReaderOption('滑动翻页', option => option.check())
        await setReaderOption('缩放', option => option.selectOption('width'))
        await admin.waitForFunction(() => {
          const stage = document.querySelector('.reader-stage')
          return stage.scrollHeight > stage.clientHeight + 120
        }, null, {timeout:3000})
        await swipe(260, 140)
        await admin.waitForFunction(() => document.querySelector('.reader-stage').scrollTop > 0,
          null, {timeout:3000})
        assert(await admin.getByAltText('第 1 页', {exact:true}).isVisible())
      } finally {
        await touch.detach()
      }
      return
    }
    if (process.argv.includes('--volume-import')) {
      admin.setDefaultTimeout(5000)
      await admin.setViewportSize({width:320,height:640})
      const key = await primaryLibraryID(admin, base)
      await admin.goto(base + '/#/manage/libraries')
      const card = admin.locator('.lib-card').first()
      const selected = card.getByRole('checkbox')
      await selected.check()
      const cancel = card.getByRole('button', {name:'取消上传', exact:true})
      const openBook = card.getByRole('link',{name:'打开卷册',exact:true})
      const sample = fs.readFileSync(path.join(temp, '.local/library/Fern Valley.cbz'))
      let releaseCanceledUpload
      const canceledUploadGate = new Promise(resolve => { releaseCanceledUpload = resolve })
      await admin.route('**/api/libraries/'+key+'/import?name=Canceled.cbz', async route => {
        await canceledUploadGate
        await route.abort()
      }, {times:1})
      try {
        await admin.getByLabel('导入卷册').setInputFiles({name:'Canceled.cbz', mimeType:'application/zip', buffer:sample})
        await cancel.click()
        await card.getByText('已取消上传', {exact:true}).waitFor()
      } finally {
        releaseCanceledUpload()
      }
      assert(!fs.existsSync(path.join(temp, '.local/library/Canceled.cbz')))
      assert(await selected.isChecked())
      const importNetwork = await admin.context().newCDPSession(admin)
      await importNetwork.send('Fetch.enable', {
        patterns:[{urlPattern:'*/api/libraries/'+key+'/import?*', requestStage:'Response'}],
      })
      try {
        await admin.getByLabel('导入卷册').setInputFiles({name:'Imported.cbz',mimeType:'application/zip',buffer:sample})
        await card.getByText('正在检查并入库…', {exact:true}).waitFor()
        assert.equal(await cancel.count(), 0)
        assert.equal(await openBook.count(), 0)
      } finally {
        await importNetwork.send('Fetch.disable')
        await importNetwork.detach()
      }
      await openBook.waitFor()
      assert.equal(await card.getByText('正在检查并入库…', {exact:true}).count(), 0)
      const {id} = (await fixtureBooks(admin,base)).find(book => book.source === 'Imported.cbz')
      await openBook.click()
      await admin.waitForURL(base + '/#/book/' + id)
      await admin.goto(base + `/#/book/${id}/read`)
      await admin.getByAltText('第 1 页',{exact:true}).evaluate(img => img.decode())
      const folder = path.join(temp,'.local/library/Import Series')
      fs.mkdirSync(folder)
      fs.copyFileSync(path.join(temp,'.local/library/Fern Valley.cbz'), path.join(folder,'01.cbz'))
      const scan = await admin.request.post(base + '/api/library/scan')
      assert(scan.ok())
      const job = await scan.json()
      await admin.waitForFunction(async id => (await (await fetch('/api/tasks')).json()).some(task => task.id === id && task.state === 'done'), job.id)
      await admin.goto(base + '/#/library/'+key+'/series/Import%20Series')
      await admin.locator('.shelf-ready .volume-card').first().waitFor()
      assert.equal(await admin.getByLabel('导入到此系列').count(), 0)
      assert.equal(await admin.getByText('从服务器导入').count(), 0)
      return
    }
    if (process.argv.includes('--offline-cleanup')) {
      admin.setDefaultTimeout(5000)
      await admin.setViewportSize({width:320,height:640})
      const file = path.join(temp,'.local/library/Fern Valley.cbz')
      const books = await fixtureBooks(admin, base)
      const original = books.find(book => book.source === 'Fern Valley.cbz')
      const contents = fs.readFileSync(file)
      const scanLibrary = async () => {
        const response = await admin.request.post(base + '/api/library/scan')
        assert(response.ok())
        const {id} = await response.json()
        await admin.waitForFunction(async id => (await (await fetch('/api/tasks')).json()).some(task => task.id === id && task.state === 'done'), id)
      }
      fs.unlinkSync(file)
      await scanLibrary()
      await admin.goto(base + '/#/manage/libraries')
      const card = admin.locator('.lib-card').first()
      await card.getByRole('checkbox').check()
      let writes = 0
      admin.on('request',r => { if (r.method()==='POST' && r.url().endsWith('/offline')) writes++ })
      await admin.getByRole('button', {name:'检查离线',exact:true}).click()
      await card.getByText('发现 1 卷离线', {exact:true}).waitFor()
      const clear = card.getByRole('button', {name:'清理离线卷册'})
      const confirm = card.getByRole('button', {name:'确认清理'})
      await clear.click()
      await confirm.press('Escape')
      await clear.waitFor()
      assert.equal(writes,0,'取消确认不能删除离线记录')
      await clear.click()
      await confirm.click()
      await card.getByText('已清理 1 卷', {exact:true}).waitFor()
      assert.equal(writes,1)
      assert(await card.getByRole('checkbox').isChecked())
      fs.writeFileSync(file, contents)
      await scanLibrary()
      const updated = await fixtureBooks(admin, base)
      const replacement = updated.find(book => book.source === original.source)
      assert(replacement && replacement.id !== original.id)
      return
    }
    if (process.argv.includes('--work-publication')) {
      await admin.locator('main .card').first().waitFor()
      const initial = await (await admin.request.get(base + '/api/library/version')).json()
      let workVersion = initial.workVersion ?? 0
      let libraryReads = 0, shelfReads = 0
      await admin.route('**/api/library/version', r => r.fulfill({json:{...initial,workVersion}}))
      admin.on('request', req => {
        const route = new URL(req.url()).pathname
        if (route === '/api/libraries') libraryReads++
        if (route === '/api/books') shelfReads++
      })
      const summary = {name:'Moon',id:'aMoon',items:[],total:27,editions:32}
      await admin.route('**/api/work-series/aMoon?*', r => r.fulfill({json:summary}))
      await admin.goto(base+'/#/collections/aMoon')
      await admin.getByText('27 种 · 32 本').waitFor({timeout:5000})
      summary.total = 17
      summary.editions = 68
      workVersion++
      await admin.getByText('17 种 · 68 本').waitFor({timeout:5500})
      await admin.route('**/api/work-series?*', r => r.fulfill({json:{
        items:[{...summary,count:summary.total}], total:1
      }}))
      await admin.goto(base+'/#/search?q=Moon')
      const row = admin.locator('[data-results="/api/work-series"]')
      await row.getByText('17 种 · 68 本').waitFor({timeout:5000})
      const selected = admin.getByRole('checkbox',{name:/选择 Moon Atlas/})
      await selected.check()
      const before = shelfReads
      summary.editions++
      workVersion++
      await row.getByText('17 种 · 69 本').waitFor({timeout:5500})
      assert(await selected.isChecked())
      assert.equal(shelfReads, before)
      assert.equal(libraryReads, 0)
      return
    }
    if (process.argv.includes('--external-scan-collection-refresh')) {
      await admin.goto(base + '/#/collections?tab=folders')
      await admin.getByRole('button', {name:'创建合集'}).click()
      await admin.getByLabel('合集名称').fill('扫描期间的合集草稿')
      await admin.getByLabel('搜索系列').fill('新增测试系列')
      await admin.getByText('没有匹配的系列').waitFor()
      const before = path.join(temp, '.local/library', 'Fern Valley.cbz')
      fs.copyFileSync(before, path.join(path.dirname(before), '新增测试系列.cbz'))
      const response = await admin.request.post(base + '/api/library/scan')
      assert(response.ok())
      const {id} = await response.json()
      await admin.waitForFunction(async id => {
        const tasks = await (await fetch('/api/tasks')).json()
        return tasks.some(task => task.id === id && task.state === 'done')
      }, id)
      assert((await (await admin.request.get(base + '/api/series?q=新增测试系列')).json()).total > 0)
      await admin.getByRole('checkbox', {name:/新增测试系列/}).check({timeout:6000})
      assert.equal(await admin.getByLabel('合集名称').inputValue(), '扫描期间的合集草稿')
      await admin.getByRole('button', {name:'保存合集'}).click()
      await admin.getByRole('heading', {name:'扫描期间的合集草稿'}).waitFor()
      await admin.getByRole('link', {name:/新增测试系列/}).waitFor()
      return
    }
    if (process.argv.includes('--external-scan-readlist-refresh')) {
      const books = await fixtureBooks(admin, base)
      const book = books.find(book => book.title === 'Fern Valley')
      const created = await admin.request.post(base + '/api/readlists', {data:{name:'扫描书单', books:[book.id]}})
      assert(created.ok(), await created.text())
      const list = await created.json()
      await admin.goto(base + '/#/readlists/' + list.id)
      await admin.locator('.shelf-ready').getByText(book.title, {exact:true}).waitFor()
      const renamed = '书单改名样书'
      const folder = path.join(temp, '.local/library')
      fs.renameSync(path.join(folder, book.source), path.join(folder, renamed + '.cbz'))
      const scan = await admin.request.post(base + '/api/library/scan')
      assert(scan.ok())
      const {id} = await scan.json()
      await admin.waitForFunction(async id => (await (await fetch('/api/tasks')).json()).some(task => task.id === id && task.state === 'done'), id)
      const result = await (await admin.request.get(base + `/api/readlists/${list.id}/members?page=1`)).json()
      assert.equal(result.cards[0].id, book.id)
      assert.equal(result.cards[0].title, renamed)
      await admin.locator('.shelf-ready').getByText(renamed, {exact:true}).waitFor({timeout:6000})
      return
    }
    const checkExternalSeries = process.argv.includes('--external-scan-series-refresh')
    const checkExternalSearch = process.argv.includes('--external-scan-search-refresh')
    const checkExternalDashboard = process.argv.includes('--external-scan-dashboard-refresh')
    if (checkExternalSeries || checkExternalDashboard || checkExternalSearch || process.argv.includes('--external-scan-refresh')) {
      const reader = await browser.newPage()
      const credentials = {email:'external-scan@example.test', password:'test-reader'}
      assert((await admin.request.post(base + '/api/users', {data:credentials})).ok())
      assert((await reader.request.post(base + '/api/login', {data:credentials})).ok())
      await skipGuide(reader,base)
      const restricted = path.join(temp, 'restricted-scan-library')
      fs.mkdirSync(restricted)
      const created = await admin.request.post(base + '/api/libraries', {data:{name:'受限书库', path:restricted}})
      const {source:{id:libraryID}, jobId} = await createdLibrary(created)
      await waitForScan(admin, jobId)
      const {user: readerUser} = await (await reader.request.get(base + '/api/session')).json()
      assert((await admin.request.patch(base + `/api/readers/${readerUser.id}/libraries`, {data:{[libraryID]:false}})).ok())
      const view = checkExternalSeries ? 'browse-series' : checkExternalDashboard ? '' : checkExternalSearch ? 'search' : 'library'
      await reader.goto(base + '/#/' + view + '?q=外部扫描样书')
      await reader.locator('.shelf-ready').waitFor({state:'attached'})
      if (checkExternalSeries) await reader.getByLabel('搜索书库', {exact:true}).fill('未提交的搜索')
      const folder = path.join(temp, '.local/library')
      fs.copyFileSync(path.join(folder, 'Fern Valley.cbz'), path.join(folder, '外部扫描样书.cbz'))
      const restrictedTitle = '外部扫描样书受限卷'
      fs.copyFileSync(path.join(folder, 'Fern Valley.cbz'), path.join(restricted, restrictedTitle + '.cbz'))
      async function scanExternally() {
        const response = await admin.request.post(base + '/api/library/scan')
        assert(response.ok())
        const {id} = await response.json()
        await waitForScan(admin, id)
        return id
      }
      assert.equal((await fetch(base + '/api/library/version')).status, 401)
      const scanID = await scanExternally()
      assert.equal((await reader.request.get(base + '/api/tasks')).status(), 403)
      const readerBooks = await fixtureBooks(reader, base)
      const adminBooks = await fixtureBooks(admin, base)
      if (!readerBooks.some(book => book.title === '外部扫描样书')) {
        const tasks = await (await admin.request.get(base + '/api/tasks')).json()
        const summarize = books => books.map(({title, source, libraryId}) => ({title, source, libraryId}))
        assert.fail(`扫描完成后读者书目缺少新增卷：${JSON.stringify({
          task: tasks.find(task => task.id === scanID),
          reader: summarize(readerBooks),
          admin: summarize(adminBooks),
          files: fs.readdirSync(folder),
        })}`)
      }
      const restrictedBook = adminBooks.find(book => book.title === restrictedTitle)
      assert(restrictedBook && restrictedBook.libraryId === libraryID)
      assert.equal((await reader.request.get(base + '/api/books/' + restrictedBook.id)).status(), 404)
      const cards = checkExternalDashboard ? '[data-home-row="recent-books"] .card' : checkExternalSearch ? '[data-results="/api/books"] .card' : '.card'
      const card = reader.locator(cards).filter({has:reader.getByText('外部扫描样书', {exact:true})})
      try {
        await card.waitFor({timeout:4000})
      } catch (error) {
        await reader.reload()
        await card.waitFor({timeout:4000})
        const label = checkExternalSeries ? '系列列表' : checkExternalDashboard ? '主页' : checkExternalSearch ? '搜索结果' : '书架'
        throw new Error(`读者手动刷新后可见新增卷，但${label}未自动更新`, {cause:error})
      }
      assert.equal(await reader.locator(cards).filter({hasText:restrictedTitle}).count(), 0)
      if (checkExternalSeries) {
        let releaseRefresh
        const held = new Promise(resolve => { releaseRefresh = resolve })
        const started = new Promise(resolve => {
          reader.route('**/api/series?*', async route => {
            resolve()
            await held
            await route.continue()
          }, {times:1})
        })
        const additional = '外部扫描样书新增系列'
        fs.copyFileSync(path.join(folder, 'Fern Valley.cbz'), path.join(folder, additional + '.cbz'))
        try {
          await scanExternally()
          await Promise.race([started, delay(6000).then(() => { throw Error('未检测到系列后台刷新') })])
          assert(await card.isVisible(), '后台刷新期间应保留原系列卡片')
        } finally {
          releaseRefresh()
        }
        await reader.locator(cards).getByText(additional, {exact:true}).waitFor()
        assert.equal(await reader.getByLabel('搜索书库', {exact:true}).inputValue(), '未提交的搜索')
        const visible = adminBooks.find(book => book.title === '外部扫描样书')
        const visibleKey = visible.libraryId
        assert((await admin.request.patch(base + '/api/books/' + visible.id + '/tags', {data:{add:['series-filter-check']}})).ok())
        const volumeTitle = '仅卷册匹配样本'
        assert((await admin.request.patch(base + '/api/books/' + visible.id + '/metadata', {data:{title:volumeTitle,writer:'验收作者'}})).ok())
        await reader.goto(base + '/#/library?q=仅卷册匹配样本&tag=series-filter-check&filters=open&tagSearch=series-filter')
        await reader.getByRole('link', {name:'按系列浏览'}).click()
        await reader.locator('.shelf-ready .card').getByText(visible.series, {exact:true}).waitFor()
        await reader.locator('.shelf-ready .card').getByText(visible.series, {exact:true}).click()
        await reader.locator('.shelf-ready .card').getByText(volumeTitle, {exact:true}).waitFor()
        await reopenFilters(reader)
        assert.equal(await reader.getByRole('searchbox', {name:'搜索标签'}).inputValue({timeout:3000}), 'series-filter')
        visible.title = volumeTitle
        await reader.goto(base + '/#/library?tag=series-filter-check&excludeTag=unused&state=unread&sort=oldest')
        await reader.getByRole('link', {name:'按系列浏览'}).click()
        await reader.locator('.shelf-ready .card').getByText(visible.series, {exact:true}).waitFor()
        assert.equal(await reader.locator('.shelf-ready .card').count(), 1)
        const seriesSort = reader.getByRole('button', {name:'系列排序', exact:true})
        await chooseSort(seriesSort, 'name-desc')
        await reader.waitForURL(url => url.hash.includes('sort=name-desc'))
        await reader.locator('.shelf-ready .card').getByText(visible.series, {exact:true}).click()
        await reader.locator('.shelf-ready .card').getByText(volumeTitle, {exact:true}).waitFor()
        await reader.goBack()
        assert.equal(await seriesSort.getAttribute('value'), 'name-desc')
        await reader.locator('.shelf-ready .card').getByText(visible.series, {exact:true}).waitFor()
        const invalidFormat = await reader.request.get(base + '/api/series?format=invalid')
        assert.equal(invalidFormat.status(), 400)
        const validSeriesURL = reader.url()
        const invalidSeriesURL = validSeriesURL + '&format=invalid'
        await reader.goto(invalidSeriesURL)
        await reader.getByRole('alert').filter({hasText:(await invalidFormat.text()).trim()}).waitFor({timeout:3000})
        await reader.goBack()
        await reader.locator('.shelf-ready .card').getByText(visible.series, {exact:true}).waitFor()
        await reader.getByRole('link', {name:'按卷册浏览'}).click()
        await reader.locator('.shelf-ready .card').getByText(visible.title, {exact:true}).waitFor()
        const filters = new URLSearchParams(new URL(reader.url()).hash.split('?')[1])
        assert.equal(filters.get('tag'), 'series-filter-check')
        assert.equal(filters.get('excludeTag'), 'unused')
        assert.equal(filters.get('state'), 'unread')
        assert.equal(await reader.getByLabel('排序', {exact:true}).getAttribute('value'), 'oldest')
        const activeFilters = reader.getByRole('group', {name:'当前筛选'})
        await reader.locator('.topbar-search').getByRole('button', {name:'移除排除标签 unused'}).press('Enter')
        await reader.waitForURL(url => !url.hash.includes('excludeTag='))
        assert(await reader.getByLabel('搜索书库').evaluate(element => element === document.activeElement))
        await reader.locator('.topbar-search').getByRole('button', {name:'移除标签 series-filter-check'}).waitFor()
        await activeFilters.getByRole('button', {name:'移除阅读状态 未读'}).waitFor()
        await reader.goBack()
        await reader.locator('.topbar-search').getByRole('button', {name:'移除排除标签 unused'}).waitFor()

        await reader.getByRole('link', {name:'按系列浏览'}).click()
        assert.equal(await seriesSort.getAttribute('value'), 'name-desc')
        await reader.getByRole('button', {name:'筛选 · 3', exact:true}).click({timeout:3000})
        await reader.getByRole('searchbox', {name:'搜索标签'}).fill('series-filter')
        await reader.getByRole('link', {name:'按卷册浏览'}).click()
        await reopenFilters(reader)
        assert.equal(await reader.getByRole('searchbox', {name:'搜索标签'}).inputValue({timeout:3000}), 'series-filter')
        await reader.getByRole('link', {name:'按系列浏览'}).click()
        await reopenFilters(reader)
        assert.equal(await reader.getByRole('searchbox', {name:'搜索标签'}).inputValue({timeout:3000}), 'series-filter')
        await reader.getByRole('checkbox', {name:'未读', exact:true}).uncheck()
        await reader.getByRole('button', {name:'筛选 · 2', exact:true}).waitFor()
        await reader.getByRole('button', {name:'清除筛选', exact:true}).click()
        await reader.locator('.shelf-ready .card').nth(1).waitFor()
        const format = reader.getByLabel('文件格式', {exact:true})
        await reopenFilters(reader)
        await format.selectOption('zip')
        await reader.waitForURL(url => url.hash.includes('format=zip'))
        await reader.getByRole('link', {name:'按卷册浏览'}).click()
        await reopenFilters(reader)
        assert.equal(await format.inputValue(), 'zip')
        const zipPage = await reader.request.get(base + '/api/books?format=zip')
        assert(zipPage.ok())
        const zipItems = (await zipPage.json()).items
        assert(zipItems.length > 0 && zipItems.every(book => /\.(cbz|zip)$/i.test(book.source)))
        assert.equal((await reader.request.get(base + '/api/series?format=invalid')).status(), 400)
        const invalidVolumeURL = reader.url() + (reader.url().includes('?') ? '&' : '?') + 'releaseYear=invalid'
        await reader.goto(invalidVolumeURL)
        const volumeFilterError = reader.getByRole('alert').filter({hasText:'发行年份'})
        await volumeFilterError.waitFor({timeout:3000})
        assert.equal(await volumeFilterError.getByRole('button', {name:'重试', exact:true}).count(), 0)
        await reader.getByRole('button', {name:'清除筛选', exact:true}).click()
        await reader.locator('.shelf-ready .card').first().waitFor()
        await reopenFilters(reader)
        assert.equal(await format.inputValue(), '')
        await reader.route(url => url.pathname === '/api/books' && url.searchParams.get('sort') === 'title',
          route => route.fulfill({status:503}), {times:1})
        const volumeRetrySort = reader.getByRole('button', {name:'排序', exact:true})
        await chooseSort(volumeRetrySort, 'title')
        const volumeLoadError = reader.getByRole('alert').filter({hasText:'无法加载书架'})
        await volumeLoadError.waitFor({timeout:5000})
        const failedVolumeURL = reader.url()
        await volumeLoadError.getByRole('button', {name:'重试', exact:true}).press('Enter')
        await reader.locator('.shelf-ready .card').first().waitFor()
        assert(await volumeRetrySort.evaluate(select => document.activeElement === select), '重试后键盘焦点应回到卷册排序')
        assert.equal(reader.url(), failedVolumeURL)
        await reader.goto(base + '/#/book/' + visible.id)
        await reader.getByRole('link', {name:'验收作者', exact:true}).click()
        await reader.getByRole('link', {name:'按卷册浏览'}).click()
        await reader.locator('.shelf-ready .volume-card').getByText(volumeTitle, {exact:true}).waitFor()
        assert.deepEqual(await reader.locator('.shelf-ready .volume-card strong').allTextContents(), [volumeTitle])
        await reader.getByRole('button', {name:'移除作者 验收作者'}).press('Enter')
        await reader.waitForFunction(() => document.activeElement?.textContent?.trim() === '筛选', null, {timeout:3000})
        await reader.waitForURL(url => !url.hash.includes('writer='))
        await reader.getByRole('button', {name:'筛选', exact:true}).click()
        const authorInput = reader.getByRole('searchbox', {name:'作者全名'})
        await authorInput.fill('未提交作者')
        await reader.evaluate(() => { location.hash = '/library?filters=open' })
        await reader.waitForURL(url => url.hash === '#/library?filters=open')
        assert.equal(await authorInput.inputValue(), '')
        await reader.goBack()
        await reader.route(url => url.pathname === '/api/shelf/writers' && url.searchParams.get('q') === '验收作', route => route.fulfill({status:503}), {times:1})
        await authorInput.fill('验收作')
        await reader.getByRole('button', {name:'重试作者建议', exact:true}).click({timeout:5000})
        assert.equal(await authorInput.inputValue(), '验收作')
        assert((await admin.request.patch(base + '/api/books/' + restrictedBook.id + '/metadata', {data:{writer:'验收作者受限'}})).ok())
        const suggested = await reader.request.get(base + '/api/shelf/writers?q=验收作')
        assert(suggested.ok())
        assert.deepEqual(await suggested.json(), ['验收作者'])
        const unrelatedSeries = new URLSearchParams({q:'验收作', series:'星图选集'})
        const scopedWriters = await reader.request.get(base + '/api/shelf/writers?' + unrelatedSeries)
        assert(scopedWriters.ok())
        assert.deepEqual(await scopedWriters.json(), [])
        await reader.getByRole('group', {name:'作者建议'}).getByRole('button', {name:'验收作者', exact:true}).click()
        await reader.getByRole('link', {name:'按系列浏览'}).click()
        await reader.getByRole('button', {name:'移除作者 验收作者'}).waitFor()
        await reader.locator('.shelf-ready .card').getByText(volumeTitle, {exact:true}).waitFor()
        assert.equal(await reader.locator('.shelf-ready .card').count(), 1)

        const longWriter = 'longunbrokenauthorname'.repeat(5)
        assert((await admin.request.patch(base + `/api/books/${visible.id}/metadata`, {data:{writer:longWriter}})).ok())
        await reader.setViewportSize({width:320,height:640})
        await reader.goto(base + '/#/library?filters=open')
        await authorInput.fill('longunbrokenauthor')
        const longSuggestion = reader.getByRole('button', {name:longWriter, exact:true})
        await longSuggestion.waitFor({timeout:5000})
        assert(await longSuggestion.evaluate(el => el.getBoundingClientRect().right <= innerWidth), '长作者建议超出屏宽')
        await longSuggestion.click()
        await reader.waitForURL(url => new URLSearchParams(url.hash.split('?')[1]).get('writer') === longWriter)
        await authorInput.press('Escape')
        const collapsedFilters = reader.getByRole('button', {name:'筛选 · 1', exact:true, expanded:false})
        await collapsedFilters.waitFor({timeout:3000})
        assert(await collapsedFilters.evaluate(button => button === document.activeElement))
        assert.equal(new URLSearchParams(new URL(reader.url()).hash.split('?')[1]).get('writer'), longWriter)
        assert((await admin.request.patch(base + `/api/books/${visible.id}/metadata`, {data:{writer:'验收作者'}})).ok())

        await reader.goto(base + '/#/book/' + visible.id)
        await reader.locator('.book-submeta').waitFor()
        assert.doesNotMatch(await reader.locator('.book-hero').innerText(), /来源|\.cbz|CBZ/i)
        await reader.goto(base + '/#/library/' + visibleKey + '/volumes?format=zip')
        await reader.locator('.shelf-ready .volume-card').getByText(volumeTitle, {exact:true}).waitFor()
        for (let i = 1; i <= 26; i++) {
          const directory = path.join(folder, '翻页系列' + String(i).padStart(2, '0'))
          fs.mkdirSync(directory)
          const volume = path.join(directory, '01.cbz')
          fs.copyFileSync(path.join(folder, 'Fern Valley.cbz'), volume)
          const modified = new Date(Date.UTC(2025, 0, 27 - i))
          fs.utimesSync(volume, modified, modified)
          if (i === 1) await scanExternally()
        }
        const newestVolume = path.join(folder, '翻页系列26', '搜索唯一卷.cbz')
        fs.copyFileSync(path.join(folder, 'Fern Valley.cbz'), newestVolume)
        const newestTime = new Date(Date.UTC(2025, 1, 1))
        fs.utimesSync(newestVolume, newestTime, newestTime)
        await scanExternally()
        let readOrderBooks
        const deadline = Date.now() + 10000
        while (Date.now() < deadline) {
          const books = await fixtureBooks(reader, base)
          if (['翻页系列25', '翻页系列26'].every(series => books.some(book => book.series === series && book.title === '01'))) {
            readOrderBooks = books
            break
          }
          await new Promise(resolve => setTimeout(resolve, 100))
        }
        assert(readOrderBooks, 'Both scanned volumes must be visible to the reader')
        const saveSeriesPage = async number => {
          const book = readOrderBooks.find(book => book.series === '翻页系列' + number && book.title === '01')
          assert(book)
          assert((await reader.request.put(base + `/api/books/${book.id}/progress`, {data:2})).ok())
        }
        await saveSeriesPage('26')
        await saveSeriesPage('25')
        await reader.goto(base + '/#/library?q=翻页系列')
        const volumeSort = reader.getByLabel('排序', {exact:true})
        const firstVolume = reader.locator('.shelf-ready .volume-card a.card').first()
        const newestRead = readOrderBooks.find(book => book.series === '翻页系列25' && book.title === '01')
        const oldestRead = readOrderBooks.find(book => book.series === '翻页系列26' && book.title === '01')
        for (const [book, releaseDate] of [[newestRead, '2025-08-01'], [oldestRead, '2024-02-29']]) {
          assert((await admin.request.patch(base + `/api/books/${book.id}/metadata`, {data:{releaseDate}})).ok())
        }
        await reader.goto(base + '/#/book/' + newestRead.id)
        await reader.getByRole('link', {name:'按发行年份浏览 2025'}).click({timeout:3000})
        await reader.waitForURL(url => url.hash.includes('/library/' + visibleKey + '/volumes?releaseYear=2025'))
        await firstVolume.and(reader.locator(`a[href^="#/book/${newestRead.id}?"]`)).waitFor()
        await reader.waitForFunction(() => document.querySelectorAll('.shelf-ready .volume-card').length === 1)
        const yearShelf = '/library/' + visibleKey + '/volumes?releaseYear=2025'
        await admin.goto(base + '/#' + yearShelf + '&filters=open')
        await admin.locator('.shelf-ready .volume-card a.card').click()
        await admin.getByRole('button', {name:'编辑元数据与封面'}).click()
        await admin.getByRole('button', {name:'编辑元数据', exact:true}).click()
        const yearInput = admin.getByLabel('发行日期', {exact:true})
        await yearInput.fill('2026-08-01')
        let releaseYearSave
        const yearSaveGate = new Promise(resolve => { releaseYearSave = resolve })
        const metadataEndpoint = base + `/api/books/${newestRead.id}/metadata`
        await admin.route(metadataEndpoint, async route => {
          await yearSaveGate
          await route.continue()
        }, {times:1})
        const yearSaveStarted = admin.waitForRequest(request => request.url() === metadataEndpoint && request.method() === 'PATCH')
        try {
          await admin.getByRole('button', {name:'保存元数据'}).click()
          await yearSaveStarted
          await admin.getByRole('dialog', {name:'编辑卷册'}).getByRole('button', {name:'关闭', exact:true}).click()
          await admin.getByRole('link', {name:'返回', exact:true}).click()
          assert.equal(new URL(admin.url()).hash, '#' + yearShelf)
        } finally {
          releaseYearSave()
        }
        await admin.getByText('没有找到书籍', {exact:true}).waitFor()
        await reopenFilters(admin)
        await admin.getByRole('checkbox', {name:'2026', exact:true}).waitFor()
        assert((await admin.request.patch(base + `/api/books/${newestRead.id}/metadata`, {data:{releaseDate:'2025-08-01'}})).ok())
        await reader.goto(base + '/#/library?q=翻页系列')
        await reader.getByRole('button', {name:'筛选', exact:true}).click()
        await reader.getByRole('checkbox', {name:'2025', exact:true}).check()
        await firstVolume.and(reader.locator(`a[href^="#/book/${newestRead.id}?"]`)).waitFor()
        await reader.waitForFunction(() => document.querySelectorAll('.shelf-ready .volume-card').length === 1)
        await reader.getByRole('link', {name:'按系列浏览'}).click()
        await reader.locator('.shelf-ready .card-title').getByText('翻页系列25', {exact:true}).waitFor()
        assert.equal(await reader.locator('.shelf-ready .card-title').count(), 1)
        await reopenFilters(reader)
        await reader.getByRole('checkbox', {name:'2024', exact:true}).check()
        await reader.locator('.shelf-ready .card-title').getByText('翻页系列26', {exact:true}).waitFor()
        assert.equal(await reader.locator('.shelf-ready .card-title').count(), 2)
        await reader.goto(base + '/#/library?q=翻页系列')
        for (const [sort, id] of [
          ['release-desc', newestRead.id],
          ['release-asc', oldestRead.id],
          ['file-name-desc', readOrderBooks.find(book => book.title === '搜索唯一卷').id],
          ['updated-desc', readOrderBooks.find(book => book.title === '搜索唯一卷').id],
          ['updated-asc', oldestRead.id],
          ['read-desc', newestRead.id],
          ['read-asc', oldestRead.id],
        ]) {
          await chooseSort(volumeSort, sort)
          await firstVolume.and(reader.locator(`a[href^="#/book/${id}?"]`)).waitFor()
        }
        await reader.goto(base + '/#/library')
        const bytesByBook = Object.fromEntries(readOrderBooks.map(book => [book.id, book.bytes]))
        for (const [sort, direction] of [['file-size-asc', 1], ['file-size-desc', -1]]) {
          const response = reader.waitForResponse(r => {
            const url = new URL(r.url())
            return url.pathname === '/api/books' && url.searchParams.get('sort') === sort && r.ok()
          })
          await chooseSort(volumeSort, sort)
          await response
          await reader.waitForFunction(({bytesByBook, direction}) => {
            const sizes = [...document.querySelectorAll('.shelf-ready .volume-card a.card')]
              .map(link => bytesByBook[link.hash.split('?')[0].split('/').pop()])
            return sizes.length === 25 && sizes.every((n, index) => !index || direction * (n - sizes[index - 1]) >= 0)
          }, {bytesByBook, direction})
        }
        for (const [sort, direction] of [['pages-asc', 1], ['pages-desc', -1]]) {
          const response = reader.waitForResponse(r => {
            const url = new URL(r.url())
            return url.pathname === '/api/books' && url.searchParams.get('sort') === sort && r.ok()
          })
          await chooseSort(volumeSort, sort)
          await response
          await reader.waitForFunction(direction => {
            const pages = [...document.querySelectorAll('.shelf-ready .volume-card .card-meta span:last-child')]
              .map(element => Number(element.textContent.match(/\d+/)?.[0]))
            return new Set(pages).size > 1 && pages.every((n, index) => !index || direction * (n - pages[index - 1]) >= 0)
          }, direction)
        }
        await reader.goto(base + '/#/browse-series?q=翻页系列&filters=open')
        await reader.locator('.shelf-ready .card').nth(24).waitFor()
        const tagSearch = reader.getByRole('searchbox', {name:'搜索标签'})
        const seriesScroll = await reader.evaluate(() => {
          window.scrollTo(0, 140)
          return window.scrollY
        })
        assert(seriesScroll > 0)
        await tagSearch.evaluate(input => {
          input.value = 'series'
          input.dispatchEvent(new Event('input', {bubbles:true}))
        })
        await reader.waitForURL(url => url.hash.includes('tagSearch=series'))
        const afterTagSearch = await reader.evaluate(() => new Promise(resolve =>
          requestAnimationFrame(() => requestAnimationFrame(() => resolve(window.scrollY)))))
        assert.equal(afterTagSearch, seriesScroll)
        const seriesCard = reader.locator('.shelf-ready .card').nth(8)
        await seriesCard.press('Enter')
        await reader.waitForURL(url => url.hash.includes('/series/'))
        await reader.goBack()
        await seriesCard.waitFor()
        await reader.waitForFunction(() => document.activeElement === document.querySelectorAll('.shelf-ready .card')[8], null, {timeout:3000})
        await reader.goto(base + '/#/browse-series?q=翻页系列')
        const firstSeriesTitle = reader.locator('.shelf-ready .card-title').first()
        for (const [sort, expected] of [
          ['release-desc', '翻页系列25'], ['release-asc', '翻页系列26'],
          ['read-desc', '翻页系列25'], ['read-asc', '翻页系列26'],
          ['added-desc', '翻页系列02'], ['added-asc', '翻页系列01'],
          ['updated-desc', '翻页系列26'], ['updated-asc', '翻页系列25'],
          ['volumes-desc', '翻页系列26'], ['volumes-asc', '翻页系列01'],
        ]) {
          await chooseSort(seriesSort, sort)
          await reader.waitForURL(url => url.hash.includes('sort=' + sort))
          await firstSeriesTitle.and(reader.getByText(expected, {exact:true})).waitFor()
        }
        await saveSeriesPage('26')
        await chooseSort(seriesSort, 'read-desc')
        await firstSeriesTitle.and(reader.getByText('翻页系列26', {exact:true})).waitFor()
        await chooseSort(seriesSort, 'random')
        await reader.waitForURL(url => /sort=random-[0-9a-f]{8}/.test(url.hash))
        const randomURL = reader.url()
        const seriesTitles = reader.locator('.shelf-ready .card-title')
        await seriesTitles.nth(24).waitFor()
        const firstPage = await seriesTitles.allTextContents()
        await reader.getByRole('navigation', {name:'系列分页', exact:true}).getByRole('link', {name:'下一页', exact:true}).click()
        await seriesTitles.first().waitFor()
        const secondPage = await seriesTitles.allTextContents()
        assert.equal(secondPage.length, 1)
        assert.equal(new Set([...firstPage, ...secondPage]).size, 26)
        await reader.goBack()
        await reader.waitForURL(randomURL)
        await reader.waitForFunction(expected => {
          const titles = Array.from(document.querySelectorAll('.shelf-ready .card-title'), el => el.textContent)
          return titles.length === expected.length && titles.every((title, index) => title === expected[index])
        }, firstPage)
        await reader.getByRole('button', {name:'重新打乱'}).click()
        await reader.waitForURL(url => url.href !== randomURL && /sort=random-[0-9a-f]{8}/.test(url.hash))
        await reader.goto(base + '/#/search?q=搜索唯一卷')
        await reader.getByRole('region', {name:'系列', exact:true}).getByRole('link', {name:/翻页系列26/}).click()
        const seriesVolumes = reader.locator('.shelf-ready .volume-card strong')
        await seriesVolumes.getByText('搜索唯一卷', {exact:true}).waitFor()
        assert.deepEqual(await seriesVolumes.allTextContents(), ['搜索唯一卷'])
        await reader.getByRole('button', {name:'清除搜索词 搜索唯一卷'}).click()
        await seriesVolumes.getByText('01', {exact:true}).waitFor()
        assert.equal(await seriesVolumes.count(), 2)
        await reader.goBack()
        await reader.getByRole('button', {name:'清除搜索词 搜索唯一卷'}).waitFor()
        await reader.setViewportSize({width:320, height:720})
        await reader.goto(base + '/#/browse-series?q=翻页系列&sort=name-desc')
        const pagination = reader.getByRole('navigation', {name:'系列分页', exact:true})
        await pagination.getByRole('button', {name:/跳转到指定页/}).click()
        const jump = pagination.getByRole('spinbutton', {name:'跳转页码', exact:true})
        await jump.waitFor()
        assert(await pagination.evaluate(nav => {
          const bounds = nav.getBoundingClientRect()
          return [...nav.querySelectorAll('a, input, button')].every(control => {
            const rect = control.getBoundingClientRect()
            return rect.bottom <= bounds.bottom && rect.right <= bounds.right
          })
        }), '320px 下分页控件应位于导航栏内')
        const paginationResponses = []
        const recordPaginationResponse = response => {
          const {pathname, search} = new URL(response.url())
          if (['/api/series', '/api/library/version'].includes(pathname)) {
            paginationResponses.push(`${response.status()} ${pathname}${search}`)
          }
        }
        // A catalog version change can recover the page automatically.
        // Hold that background check while exercising explicit keyboard retry.
        const versionRoute = '**/api/library/version'
        const deferVersionCheck = route => route.fulfill({status:503})
        await reader.route(versionRoute, deferVersionCheck)
        reader.on('response', recordPaginationResponse)
        try {
          await reader.route(url => url.pathname === '/api/series' && url.searchParams.get('page') === '2',
            route => route.fulfill({status:503}), {times:1})
          await jump.fill('2')
          await jump.press('Enter')
          const seriesError = reader.getByRole('alert').filter({hasText:'无法加载系列'})
          await seriesError.waitFor({timeout:5000})
          const failedSeriesURL = reader.url()
          const failedSeriesQuery = new URLSearchParams(new URL(failedSeriesURL).hash.split('?')[1])
          assert.equal(failedSeriesQuery.get('q'), '翻页系列')
          assert.equal(failedSeriesQuery.get('sort'), 'name-desc')
          assert.equal(failedSeriesQuery.get('page'), '2')
          await seriesError.getByRole('button', {name:'重试', exact:true}).press('Enter', {timeout:5000})
          await seriesError.waitFor({state:'hidden'})
          assert(await seriesSort.evaluate(select => document.activeElement === select))
          assert.equal(reader.url(), failedSeriesURL)
        } catch (error) {
          console.error('系列分页重试诊断', {
            route: new URL(reader.url()).hash,
            alerts: await reader.getByRole('alert').allTextContents(),
            responses: paginationResponses,
          })
          throw error
        } finally {
          reader.off('response', recordPaginationResponse)
          await reader.unroute(versionRoute, deferVersionCheck)
        }
        await reader.locator('.shelf-ready .card').getByText('翻页系列01', {exact:true}).waitFor()
        await reader.waitForFunction(() => {
          const cards = [...document.querySelectorAll('.shelf-ready .card strong')]
          return cards.map(card => card.textContent).join(',') === '翻页系列01'
        })
        await reader.getByRole('link', {name:'按卷册浏览'}).click()
        await reader.getByRole('link', {name:'按系列浏览'}).click()
        assert.equal(new URLSearchParams(new URL(reader.url()).hash.split('?')[1]).get('page'), '2')
        await reader.locator('.shelf-ready .card').getByText('翻页系列01', {exact:true}).waitFor()
        let releaseYearRefresh
        const yearRefreshGate = new Promise(resolve => { releaseYearRefresh = resolve })
        let holdYearRefresh = false
        let yearFailurePending = false
        let useRealYears = false
        await reader.route('**/api/shelf/release-years?*', async route => {
          if (useRealYears) {
            if (!yearFailurePending) return route.continue()
            yearFailurePending = false
            return route.fulfill({status:503})
          }
          if (holdYearRefresh) await yearRefreshGate
          await route.fulfill({json: Array.from({length: 48}, (_, index) => String(2025 - index))})
        })
        await reader.getByRole('button', {name:'筛选', exact:true}).click()
        const yearGroup = reader.getByRole('group', {name:'发行年份', exact:true})
        const oldestYear = yearGroup.getByRole('checkbox', {name:'1978', exact:true})
        await oldestYear.waitFor()
        assert((await yearGroup.boundingBox()).height < 220, '窄屏年份列表应有固定的最大高度')
        await oldestYear.check()
        await reader.waitForURL(url => url.hash.includes('releaseYear=1978') && !url.hash.includes('page='))
        assert(await oldestYear.isChecked())
        const yearList = yearGroup.locator('.year-options')
        const scrollTop = await yearList.evaluate(list => list.scrollTop)
        assert(scrollTop > 0)
        try {
          const refresh = reader.waitForRequest('**/api/shelf/release-years?*')
          holdYearRefresh = true
          fs.copyFileSync(path.join(folder, 'Fern Valley.cbz'), path.join(folder, '年份选项刷新.cbz'))
          await scanExternally()
          await refresh
          assert.equal(await yearList.evaluate(list => list.scrollTop), scrollTop)
        } finally {
          releaseYearRefresh()
        }
        useRealYears = true
        yearFailurePending = true
        await reader.reload()
        const retryYears = yearGroup.getByRole('button', {name:'重试发行年份', exact:true})
        await retryYears.waitFor({timeout:5000})
        assert(await oldestYear.isChecked())
        const recoveredYears = reader.waitForResponse(response => new URL(response.url()).pathname === '/api/shelf/release-years' && response.ok())
        const shelfBeforeRetry = reader.url()
        await retryYears.click()
        await recoveredYears
        await yearGroup.getByRole('checkbox', {name:'2025', exact:true}).waitFor()
        await retryYears.waitFor({state:'hidden'})
        assert(await oldestYear.isChecked())
        assert.equal(reader.url(), shelfBeforeRetry)
        for (const [book, language, ageRating] of [[newestRead, 'zh', 12], [oldestRead, 'ja', 16]]) {
          const updated = await admin.request.put(base + '/api/series/metadata', {
            params:{library:visibleKey, series:book.series}, data:{language, ageRating},
          })
          assert(updated.ok(), await updated.text())
        }
        for (const endpoint of ['languages', 'age-ratings']) {
          await reader.route(`**/api/shelf/${endpoint}?*`, route => route.fulfill({status:503}), {times:1})
        }
        await reader.goto(base + '/#/library?filters=open&language=zh&ageRating=12')
        const metadataShelf = reader.url()
        const metadataFilters = [
          ['语言', 'zh', 'ja'],
          ['年龄分级', '12', '16'],
        ]
        for (const [label] of metadataFilters) {
          await reader.getByRole('button', {name:`重试${label}`, exact:true}).waitFor({timeout:5000})
        }
        for (const [label, selected, recovered] of metadataFilters) {
          const select = reader.getByLabel(`${label}筛选`, {exact:true})
          assert.equal(await select.inputValue(), selected)
          await reader.getByRole('button', {name:`重试${label}`, exact:true}).click()
          await select.locator(`option[value="${recovered}"]`).waitFor({state:'attached'})
          assert.equal(await select.inputValue(), selected)
          assert.equal(reader.url(), metadataShelf)
        }
        const savedCollection = await admin.request.post(base + '/api/collections', {data:{name:'书架合集验收', series:[
          {libraryId:visible.libraryId, series:'翻页系列25'},
          {libraryId:restrictedBook.libraryId, series:restrictedBook.series},
        ]}})
        assert(savedCollection.ok())
        const collection = await savedCollection.json()
        const summariesEndpoint = base + '/api/collections/summaries'
        const visibleSummaries = await reader.request.get(summariesEndpoint, {params:{library:visibleKey, series:'翻页系列25'}})
        assert(visibleSummaries.ok())
        assert.deepEqual(await visibleSummaries.json(), [{id:collection.id, name:collection.name}])
        const restrictedSummaries = await reader.request.get(summariesEndpoint, {params:{library:libraryID, series:restrictedBook.series}})
        assert(restrictedSummaries.ok())
        assert.deepEqual(await restrictedSummaries.json(), [])
        await reader.goto('about:blank')
        await reader.route('**/api/collections/summaries?*', route => route.fulfill({status:503}), {times:1})
        await reader.goto(base + '/#/library?filters=open')
        await reader.getByRole('button', {name:'重试合集', exact:true}).click({timeout:5000})
        await reader.getByLabel('合集筛选', {exact:true}).locator(`option[value="${collection.id}"]`).waitFor({state:'attached'})
        await reader.goto(base + '/#/collections/' + collection.id)
        await reader.getByRole('link', {name:'在书架浏览'}).click({timeout:3000})
        const collectionCards = reader.locator('.shelf-ready .card-title')
        await collectionCards.getByText('翻页系列25', {exact:true}).waitFor()
        assert.deepEqual(await collectionCards.allTextContents(), ['翻页系列25'])
        const collectionShelf = reader.url()
        await reader.getByRole('link', {name:'按卷册浏览'}).click()
        const collectionVolumes = reader.locator('.shelf-ready .volume-card a.card')
        await collectionVolumes.and(reader.locator(`a[href^="#/book/${newestRead.id}?"]`)).waitFor()
        assert.equal(await collectionVolumes.count(), 1)
        const updatedCollection = await admin.request.post(base + '/api/collections', {data:{
          ...collection, series:[{libraryId:visible.libraryId, series:'翻页系列26'}],
        }})
        assert(updatedCollection.ok())
        await reader.goto(collectionShelf)
        await collectionCards.getByText('翻页系列26', {exact:true}).waitFor()
        assert.deepEqual(await collectionCards.allTextContents(), ['翻页系列26'])
        const secondCollection = await admin.request.post(base + '/api/collections', {data:{name:'第二个书架合集', series:[
          {libraryId:visible.libraryId, series:'翻页系列25'},
        ]}})
        assert(secondCollection.ok())
        const second = await secondCollection.json()
        await reader.getByRole('button', {name:'筛选 · 1', exact:true}).click()
        await reader.getByLabel('合集筛选', {exact:true}).selectOption(String(second.id), {timeout:3000})
        await collectionCards.getByText('翻页系列25', {exact:true}).waitFor()
        assert.deepEqual(await collectionCards.allTextContents(), ['翻页系列25'])
        await reader.getByLabel('合集筛选', {exact:true}).selectOption('')
        await collectionCards.nth(1).waitFor()
        assert((await admin.request.patch(base + `/api/books/${newestRead.id}/metadata`, {data:{title:'00'}})).ok())
        const otherListedVolumes = readOrderBooks.filter(book => book.series.startsWith('翻页系列') && book.id !== newestRead.id && book.id !== oldestRead.id)
        const listResponse = await admin.request.post(base + '/api/readlists', {data:{
          public:true,name:'书架书单验收', books:[newestRead.id, oldestRead.id, ...otherListedVolumes.map(book => book.id), restrictedBook.id],
        }})
        assert(listResponse.ok())
        const list = await listResponse.json()
        await reader.goto(base + '/#/readlists/' + list.id)
        await reader.getByRole('link', {name:'在书架浏览', exact:true}).click({timeout:3000})
        await reader.goto('about:blank')
        await reader.route('**/api/readlists/summaries?*', route => route.fulfill({status:503}), {times:1})
        await reader.goto(base + '/#/library?readList=' + list.id + '&sort=title-desc&filters=open')
        const listShelfBeforeRetry = reader.url()
        const retryLists = reader.getByRole('button', {name:'重试书单', exact:true})
        await retryLists.waitFor({timeout:5000})
        const listSelect = reader.getByLabel('书单筛选', {exact:true})
        assert.equal(await listSelect.inputValue(), String(list.id))
        await retryLists.click()
        await listSelect.locator(`option[value="${list.id}"]`).filter({hasText:list.name}).waitFor({state:'attached'})
        assert.equal(await listSelect.inputValue(), String(list.id))
        assert.equal(reader.url(), listShelfBeforeRetry)
        const filteredShelfPagination = reader.getByRole('navigation', {name:'书架分页', exact:true})
        await reader.getByText('27 本书', {exact:true}).waitFor()
        await filteredShelfPagination.getByRole('link', {name:'下一页', exact:true}).click()
        await filteredShelfPagination.getByTitle('第 2 / 2 页', {exact:true}).waitFor()
        const returnShelf = reader.url()
        const firstListedVolume = collectionVolumes.and(reader.locator(`a[href^="#/book/${newestRead.id}"]`))
        await firstListedVolume.waitFor()
        assert.equal(await collectionVolumes.count(), 2)
        // On a short screen the two cards on the final page still require scrolling.
        await reader.setViewportSize({width:390, height:350})
        for (const incognito of [false, true]) {
          await firstListedVolume.focus()
          await firstListedVolume.evaluate(card => card.scrollIntoView({block:'center'}))
          const shelfTop = await reader.evaluate(() => window.scrollY)
          assert(shelfTop > 0)
          await firstListedVolume.press('Enter')
          await reader.getByRole('link', {name: incognito ? '无痕阅读' : /^(阅读|继续阅读)$/, exact: true}).click()
          const showToolbar = reader.getByRole('button', {name:'显示工具栏'})
          await showToolbar.press("m")
          await reader.getByRole('link', {name:'阅读下一本', exact:true}).click()
          await reader.waitForURL(url => url.hash.startsWith(`#/book/${oldestRead.id}/read?`))
          const nextHash = new URL(reader.url()).hash
          const nextQuery = new URLSearchParams(nextHash.slice(nextHash.indexOf('?') + 1))
          assert.equal(nextQuery.get('list'), String(list.id))
          assert.equal(nextQuery.get('incognito'), incognito ? 'true' : null)
          const returnLink = reader.getByRole('link', {name:'返回书架', exact:true})
          await returnLink.or(showToolbar).first().waitFor()
          if (await showToolbar.isVisible()) await showToolbar.press("m")
          await returnLink.click({timeout:3000})
          assert.equal(reader.url(), returnShelf)
          await filteredShelfPagination.getByTitle('第 2 / 2 页', {exact:true}).waitFor()
          await firstListedVolume.waitFor()
          await reader.waitForFunction(top => Math.abs(window.scrollY - top) <= 1, shelfTop, {timeout:3000})
        }
        await reader.goto(base + '/#/library?q=翻页系列&sort=title-desc&filters=open&page=2')
        await firstListedVolume.evaluate(card => card.scrollIntoView({block:'center'}))
        // Browser history can still restore an expanded panel when no control was activated.
        const openShelf = reader.url()
        const openTop = await reader.evaluate(() => window.scrollY)
        assert(openTop > 0)
        await reader.goto(base + '/#/book/' + newestRead.id)
        await reader.getByRole('link', {name:'返回', exact:true}).waitFor()
        let releaseLists
        const listsHeld = new Promise(resolve => { releaseLists = resolve })
        await reader.route('**/api/readlists/summaries?*', async route => {
          await listsHeld
          await route.continue()
        }, {times:1})
        try {
          await reader.goBack()
          await reader.locator('.tag-options[aria-busy="false"]').waitFor()
          assert.equal(await reader.evaluate(() => window.scrollY), openTop)
        } finally {
          releaseLists()
        }
        assert.equal(reader.url(), openShelf)
        await firstListedVolume.waitFor()
        await reader.waitForFunction(top => Math.abs(window.scrollY - top) <= 1, openTop, {timeout:3000})
        await firstListedVolume.focus()
        await reader.locator('.filter-grid').waitFor({state:'hidden'})
        await firstListedVolume.evaluate(card => card.scrollIntoView({block:'center'}))
        const ordinaryShelf = reader.url()
        const ordinaryShelfTop = await reader.evaluate(() => window.scrollY)
        assert(ordinaryShelfTop > 0)
        await firstListedVolume.press('Enter')
        await reader.getByRole('link', {name:/^(阅读|继续阅读)$/}).click()
        await reader.getByRole('button', {name:'显示工具栏'}).press('m')
        await reader.getByRole('link', {name:'返回书架', exact:true}).click({timeout:3000})
        assert.equal(reader.url(), ordinaryShelf)
        await firstListedVolume.waitFor()
        await reader.waitForFunction(top => Math.abs(window.scrollY - top) <= 1, ordinaryShelfTop, {timeout:3000})
        assert(await firstListedVolume.evaluate(card => card === document.activeElement))
        await reader.setViewportSize({width:390,height:600})
        const seriesShelf = '#/library/' + visibleKey + '/series/' + encodeURIComponent(oldestRead.series) + '?sort=title-desc'
        await reader.goto(base + '/' + seriesShelf)
        await collectionVolumes.filter({hasText:'01'}).click()
        await reader.getByRole('link', {name:'下一卷', exact:true}).click()
        await reader.getByRole('heading', {name:'搜索唯一卷', exact:true}).waitFor()
        await reader.getByRole('link', {name:'上一卷', exact:true}).click()
        await reader.getByRole('heading', {name:'01', exact:true}).waitFor()
        await reader.getByRole('link', {name:'返回', exact:true}).click({timeout:3000})
        assert.equal(new URL(reader.url()).hash, seriesShelf)
        await reader.goto(base + '/#/library?readList=' + list.id)
        const alternateList = await admin.request.post(base + '/api/readlists', {data:{public:true,name:'第二个书架书单'.repeat(8), books:[oldestRead.id]}})
        assert(alternateList.ok())
        const alternate = await alternateList.json()
        await reader.getByRole('button', {name:'筛选 · 1', exact:true}).click()
        const listFilter = reader.getByLabel('书单筛选', {exact:true})
        await listFilter.locator('option').filter({hasText:'第二个书架书单'}).waitFor({state:'attached'})
        assert(await listFilter.evaluate(el => el.getBoundingClientRect().right <= innerWidth))
        await listFilter.selectOption(String(alternate.id), {timeout:3000})
        await reader.waitForFunction(id => {
          const links = document.querySelectorAll('.shelf-ready .volume-card a.card')
          return links.length === 1 && links[0].hash.split('?')[0] === '#/book/' + id
        }, oldestRead.id)
        await listFilter.press('Escape')
        const namedFilter = reader.getByRole('button', {name:'移除书单筛选 ' + alternate.name, exact:true})
        await namedFilter.waitFor({timeout:5000})
        await reader.reload()
        await namedFilter.waitFor({timeout:5000})
        const alternateShelf = reader.url()
        await collectionVolumes.first().click()
        await reader.getByRole('link', {name:'下一卷', exact:true}).click()
        await reader.getByRole('heading', {name:'搜索唯一卷', exact:true}).waitFor()
        await reader.getByRole('link', {name:/^(阅读|继续阅读)$/}).click()
        const showAlternateToolbar = reader.getByRole('button', {name:'显示工具栏'})
        await showAlternateToolbar.press('m')
        await reader.getByRole('link', {name:'阅读上一本', exact:true}).click({timeout:3000})
        await reader.waitForURL(url => url.hash.startsWith(`#/book/${oldestRead.id}/read?`))
        const alternateReturn = reader.getByRole('link', {name:'返回书架', exact:true})
        await alternateReturn.or(showAlternateToolbar).first().waitFor()
        if (await showAlternateToolbar.isVisible()) await showAlternateToolbar.press('m')
        await alternateReturn.click()
        assert.equal(reader.url(), alternateShelf)
        assert(await namedFilter.evaluate(button => button.getBoundingClientRect().right <= innerWidth))
        await namedFilter.press('Enter')
        const filterToggle = reader.getByRole('button', {name:'筛选', exact:true})
        await filterToggle.waitFor()
        assert(await filterToggle.evaluate(button => button === document.activeElement))
        await collectionVolumes.nth(2).waitFor()
        await reader.goto(base + '/#/library/' + visibleKey + '/series/' + encodeURIComponent(newestRead.series) + '?filters=open')
        await listFilter.locator('option').filter({hasText:'书架书单验收'}).first().waitFor({state:'attached'})
        assert.deepEqual(await listFilter.locator('option').allTextContents(), ['全部书单', '书架书单验收'])
        await reader.goto(returnShelf)
        await firstListedVolume.click()
        const shortenedList = await admin.request.post(base + '/api/readlists', {data:{
          ...list, books:[oldestRead.id, ...otherListedVolumes.slice(0, 23).map(book => book.id)],
        }})
        assert(shortenedList.ok(), await shortenedList.text())
        await reader.getByRole('link', {name:'返回', exact:true}).click()
        const expectedShelf = new URL(returnShelf)
        expectedShelf.hash = expectedShelf.hash.replace(/([?&]page=)2(?:&|$)/, (_, prefix) => prefix + '1')
        await reader.waitForURL(expectedShelf.href, {timeout:5000})
        await reader.getByText('24 本书', {exact:true}).waitFor()
        assert.equal(await collectionVolumes.count(), 24)



        await reader.close()
        return
      }
      if (checkExternalDashboard) {
        const book = adminBooks.find(book => book.title === '外部扫描样书')
        assert((await reader.request.put(base + `/api/books/${book.id}/progress?location=true`, {data:{page:2, block:0}})).ok())
        await reader.goto(base + '/#/history')
        const historyLink = reader.locator(`.history-grid a[href="#/book/${book.id}/read?from=history"]`).locator('..')
        await historyLink.getByText('外部扫描样书', {exact:true}).waitFor()
        // Replace the archive at the same path so the scan updates the page count.
        const replacement = adminBooks.find(candidate => candidate.source.endsWith('.cbz') && candidate.pages !== book.pages && candidate.libraryId === book.libraryId)
        assert(replacement, '需要同库中页数不同的模拟卷')
        fs.copyFileSync(path.join(folder, replacement.source), path.join(folder, book.source))
        const historyAPI = '**/api/me/history?page=1&pageSize=25'
        let releaseHistory
        const held = new Promise(resolve => {releaseHistory = resolve})
        await reader.route(historyAPI, async route => { await held; await route.continue() }, {times:1})
        try {
          await Promise.all([reader.waitForRequest(historyAPI, {timeout:6000}), scanExternally()])
          assert(await historyLink.isVisible(), '后台刷新期间应保留历史书卡')
        } finally { releaseHistory() }
        await historyLink.getByText(`2/${replacement.pages} 页`, {exact:true}).waitFor({timeout:5000})
        await reader.close()
        return
      }
      const versionURL = base + '/api/library/version'
      const previousVersion = await (await reader.request.get(versionURL)).json()
      let shelfRequests = 0
      reader.on('request', request => {
        if (new URL(request.url()).pathname === '/api/books') shelfRequests++
      })
      await scanExternally()
      assert.deepEqual(await (await reader.request.get(versionURL)).json(), previousVersion)
      const poll = reader.waitForResponse(versionURL)
      assert((await poll).ok())
      assert.equal(shelfRequests, 0, '无变化扫描不应重新请求书架')
      if (!checkExternalSearch) {
        const restartTitle = '外部扫描样书重启卷'
        await stop()
        fs.copyFileSync(path.join(folder, 'Fern Valley.cbz'), path.join(folder, restartTitle + '.cbz'))
        let releaseRefresh
        const refreshHeld = new Promise(resolve => { releaseRefresh = resolve })
        let refreshStarted
        const refreshing = new Promise(resolve => { refreshStarted = resolve })
        await reader.route('**/api/books?*', async route => {
          refreshStarted()
          await refreshHeld
          await route.continue()
        }, {times:1})
        await start()
        assert.notDeepEqual(await (await reader.request.get(versionURL)).json(), previousVersion)
        try {
          await Promise.race([refreshing, delay(6000).then(() => { throw Error('未检测到书架后台刷新') })])
          assert(await card.isVisible(), '后台刷新期间应保留原书卡')
        } finally {
          releaseRefresh()
        }
        await reader.locator(cards).getByText(restartTitle, {exact:true}).waitFor({timeout:6000})
        assert.equal(await reader.locator(cards).filter({hasText:restrictedTitle}).count(), 0)
        let releaseSearch
        const searchHeld = new Promise(resolve => { releaseSearch = resolve })
        await reader.route(/\/api\/books\?.*q=Fern\+Valley/, async route => {
          await searchHeld
          await route.continue()
        }, {times:1})
        try {
          await reader.evaluate(() => { location.hash = '/library?q=Fern+Valley' })
          await reader.getByRole('status', {name:'正在加载书架'}).waitFor({timeout:3000})
          assert.equal(await card.count(), 0, '切换搜索时应隐藏旧结果')
        } finally {
          releaseSearch()
        }
        await reader.locator(cards).getByText('Fern Valley', {exact:true}).waitFor({timeout:3000})
      }
      await reader.evaluate(() => {
        const originalFetch = window.fetch.bind(window)
        window.fetch = (input, options) => {
          if (input !== '/api/library/version') return originalFetch(input, options)
          document.documentElement.dataset.versionRequest = 'pending'
          return new Promise((_, reject) => {
            options.signal.addEventListener('abort', () => {
              document.documentElement.dataset.versionRequest = 'aborted'
              reject(options.signal.reason)
            }, {once:true})
          })
        }
        window.dispatchEvent(new Event('focus'))
      })
      await reader.waitForFunction(() => document.documentElement.dataset.versionRequest === 'pending')
      await reader.evaluate(() => { location.hash = '/account/api-keys' })
      await reader.waitForFunction(() => document.documentElement.dataset.versionRequest === 'aborted')
      if (!checkExternalSearch) {
        await admin.goto(base + '/#/library?q=本窗口扫描样书')
        await admin.locator('.shelf-ready').waitFor({state:'attached'})
        let reloads = 0
        admin.on('request', request => {
          if (new URL(request.url()).pathname === '/api/books') reloads++
        })
        fs.copyFileSync(path.join(folder, 'Fern Valley.cbz'), path.join(folder, '本窗口扫描样书.cbz'))
        await scanFromShelf(admin)
        await admin.locator('.card').getByText('本窗口扫描样书', {exact:true}).waitFor()
        assert((await admin.waitForResponse(versionURL)).ok())
        assert.equal(reloads, 1, '同一窗口发起扫描后应只刷新一次书架')
      }
      await reader.close()
      return
    }
    if (process.argv.includes('--directory-scan')) {
      admin.setDefaultTimeout(6500)
      await admin.locator('main .card').first().waitFor()
      const library = await primaryLibraryID(admin, base)
      const directory = '作者 A + B'
      const res = await admin.request.post(base+'/api/library/scan',{params:{library,directory}})
      assert.equal(res.status(),202)
      await admin.goto(base+'/#/tasks')
      const row = admin.locator('.task-row').filter({hasText:'扫描目录 '+directory})
      const retry = row.getByRole('button',{name:'重试'})
      await retry.waitFor()
      fs.mkdirSync(path.join(libraryPath,directory))
      for(const file of [directory+'/new.cbz','outside.cbz']) {
        fs.copyFileSync(path.join(libraryPath,'Fern Valley.cbz'),path.join(libraryPath,file))
      }
      await retry.click()
      await row.filter({hasText:'已完成'}).waitFor()
      await admin.getByRole('status').filter({hasText:'扫描完成，目录 '+directory+' 中有 1 本书'}).waitFor()
      const items = await fixtureBooks(admin,base)
      assert(items.some(book=>book.source===directory+'/new.cbz'))
      assert(!items.some(book=>book.source==='outside.cbz'))
      return
    }
    const checkOfflineScanScope = process.argv.includes('--library-scan-scope-offline')
    if (checkOfflineScanScope || process.argv.includes('--library-scan-scope')) {
      const primary = path.join(temp, '.local/library')
      const secondary = path.join(temp, 'scan-scope-library')
      fs.mkdirSync(secondary)
      const sample = path.join(primary, 'Fern Valley.cbz')
      fs.copyFileSync(sample, path.join(secondary, '已有卷.cbz'))
      await admin.goto(base + '/#/manage/libraries')
      await admin.locator('main').getByRole('button', {name:'添加书库'}).click()
      await admin.getByLabel('书库名称', {exact:true}).fill('扫描范围验收')
      await admin.getByLabel('服务器上的绝对目录').fill(secondary)
      const {jobId} = await addLibraryFromForm(admin, base)
      await admin.getByRole('heading', {name:'扫描范围验收', exact:true}).waitFor()
      await waitForScan(admin, jobId)
      const titles = async () => (await fixtureBooks(admin, base)).map(book => book.title)
      if (checkOfflineScanScope) {
        const heldPrimary = path.join(temp, 'held-primary')
        fs.renameSync(primary, heldPrimary)
        try {
          fs.copyFileSync(path.join(heldPrimary, 'Fern Valley.cbz'), path.join(secondary, '离线验收.cbz'))
          const report = await scanFromShelf(admin, /^扫描.*书库$/)
          assert.deepEqual(report.report.errors ?? [], [])
          assert.equal(report.report.opened, 1)
          assert.equal(report.report.directories, 1)
          assert((await titles()).includes('离线验收'))
          return
        } finally {
          fs.renameSync(heldPrimary, primary)
        }
      }
      fs.copyFileSync(sample, path.join(primary, '主库新增.cbz'))
      fs.copyFileSync(sample, path.join(secondary, '次库新增.cbz'))
      const report = await scanFromShelf(admin, /^扫描.*书库$/)
      const afterScopedScan = await titles()
      assert.deepEqual({opened:report.report.opened, secondary:afterScopedScan.includes('次库新增'),
        primary:afterScopedScan.includes('主库新增')}, {opened:1, secondary:true, primary:false})
      await admin.goto(base + '/#/library')
      await scanFromShelf(admin)
      assert((await titles()).includes('主库新增'))
      return
    }
    if (process.argv.includes('--series-volume-order')) {
      const library = path.join(temp, '.local/library')
      const series = '卷序验收'
      const directory = path.join(library, series)
      fs.mkdirSync(directory)
      for (const title of ['1', '2', '10']) {
        fs.copyFileSync(path.join(library, 'Fern Valley.cbz'), path.join(directory, title + '.cbz'))
      }
      await scanFromShelf(admin)
      const books = (await fixtureBooks(admin, base))
        .filter(book => book.series === series)
      const key = books[0].libraryId
      const updated = await admin.request.put(base + '/api/series/metadata', {
        params:{library:key, series}, data:{totalBookCount:3},
      })
      assert(updated.ok(), await updated.text())
      for (const endpoint of ['/api/books', '/api/series']) {
        assert.equal((await admin.request.get(base + endpoint + '?complete=invalid')).status(), 400)
      }
      await admin.goto(base + '/#/library/' + key + '?filters=open')
      assert.equal((await admin.request.get(base + '/api/series?initial=AB')).status(), 400)
      const initial = admin.getByRole('combobox', {name:'首字母'})
      await initial.selectOption('Z')
      await admin.getByText('没有找到系列', {exact:true}).waitFor()
      await initial.selectOption('#')
      await admin.locator('.shelf-ready .card').getByText(series, {exact:true}).waitFor()
      await admin.goBack()
      await admin.getByText('没有找到系列', {exact:true}).waitFor()
      assert.equal(await initial.inputValue(), 'Z')
      await initial.selectOption('#')
      await admin.getByRole('link', {name:'按卷册浏览', exact:true}).click()
      await admin.getByRole('link', {name:'按系列浏览', exact:true}).click()
      await reopenFilters(admin)
      assert.equal(await initial.inputValue(), '#')
      await admin.reload()
      assert.equal(await initial.inputValue(), '#')
      await admin.locator('.shelf-ready .card').getByText(series, {exact:true}).waitFor()
      const selectedSeries = admin.locator('.shelf-ready .card').filter({hasText:series})
      await selectedSeries.press('Enter')
      await admin.waitForURL(url => url.hash.includes('/series/'))
      await admin.goBack()
      await selectedSeries.waitFor()
      await admin.waitForFunction(() => document.activeElement?.matches('.shelf-ready .card'))
      assert(await selectedSeries.evaluate(card => card === document.activeElement))
      await reopenFilters(admin)
      assert.equal(await initial.inputValue(), '#')
      const seriesSearch = admin.getByLabel('搜索书库', {exact:true})
      await seriesSearch.fill(series)
      await seriesSearch.press('Enter')
      await admin.waitForURL(url => new URLSearchParams(url.hash.split('?')[1]).get('q') === series)
      await admin.locator('.shelf-ready .card').getByText(series, {exact:true}).waitFor()
      await reopenFilters(admin)
      assert.equal(await initial.inputValue(), '#')
      await seriesSearch.fill('Amber')
      await seriesSearch.press('Enter')
      await admin.getByText('没有找到系列', {exact:true}).waitFor()
      await seriesSearch.fill('')
      await seriesSearch.press('Enter')
      await reopenFilters(admin)
      await initial.selectOption('')
      await admin.goto(base + '/#/library/' + key + '?filters=open&initial=AB')
      await admin.getByRole('alert').getByText('无效首字母', {exact:true}).waitFor()
      assert.equal(await initial.inputValue(), 'AB')
      await initial.selectOption('')
      await admin.locator('.shelf-ready .card').getByText(series, {exact:true}).waitFor()
      const completion = admin.getByRole('combobox', {name:'收齐状态'})
      await completion.selectOption('true')
      await admin.locator('.shelf-ready .card').getByText(series, {exact:true}).waitFor()
      assert.equal(await admin.locator('.shelf-ready .card').count(), 1)
      await admin.getByRole('link', {name:'按卷册浏览', exact:true}).click()
      await reopenFilters(admin)
      assert.equal(await completion.inputValue(), 'true')
      await admin.locator('.shelf-ready .volume-card').nth(2).waitFor()
      assert.equal(await admin.locator('.shelf-ready .volume-card').count(), 3)
      await admin.setViewportSize({width:320, height:640})
      assert(await completion.evaluate(select => select.getBoundingClientRect().right <= innerWidth))
      await completion.selectOption('')
      await admin.waitForURL(url => !url.hash.includes('complete='))
      await admin.goBack()
      await admin.waitForURL(url => url.hash.includes('complete=true'))
      assert.equal(await completion.inputValue(), 'true')
      await admin.setViewportSize({width:1280, height:800})
      const filteredShelf = admin.url()
      await admin.goto(base + '/#/library/' + key + '/series/' + encodeURIComponent(series))
      await admin.getByRole('button', {name:'编辑系列资料'}).click()
      await admin.getByLabel('预计总卷数').fill('4')
      await admin.getByRole('button', {name:'保存系列资料'}).click()
      await admin.getByRole('button', {name:'编辑系列资料'}).waitFor()
      await admin.goBack()
      await admin.waitForURL(filteredShelf)
      await admin.getByText('没有找到书籍', {exact:true}).waitFor()
      await admin.getByRole('button', {name:'清除筛选', exact:true}).press('Enter')
      await admin.waitForURL(url => !url.hash.includes('complete='))
      await admin.locator('.shelf-ready .volume-card').nth(2).waitFor()
      await reopenFilters(admin)
      await completion.selectOption('false')
      await admin.locator('.shelf-ready .volume-card').nth(2).waitFor()
      assert.equal(await admin.locator('.shelf-ready .volume-card').count(), 3)
      const ids = new Map(books.map(book => [book.title, book.id]))
      assert.equal(ids.size, 3)
      const edited = ids.get('10')
      assert(edited)
      const detailURL = base + '/api/books/' + edited
      assert((await admin.request.patch(detailURL + '/metadata', {data:{number:'0'}})).ok())
      const detail = await (await admin.request.get(detailURL)).json()
      assert.equal(detail.book.number, '0')
      await admin.goto(base + '/#/book/' + edited)
      await admin.getByRole('button', {name:'编辑元数据与封面'}).click()
      await admin.getByRole('button', {name:'编辑元数据',exact:true}).click()
      await admin.getByLabel('手工设置作者', {exact:true}).check()
      await admin.getByLabel('作者', {exact:true}).fill('Writer A, Writer B')
      await admin.getByLabel('手工设置上色', {exact:true}).check()
      await admin.getByLabel('上色', {exact:true}).fill('Ada, Jo')
      const manualDate = admin.getByLabel('手工设置发行日期')
      await manualDate.check()
      await admin.getByLabel('发行日期', {exact:true}).fill('2024-02-29')
      await admin.getByRole('button', {name:'保存元数据'}).click()
      const releaseDate = admin.locator('time[datetime="2024-02-29"]')
      await releaseDate.waitFor()
      await admin.reload()
      await releaseDate.waitFor()
      await admin.getByRole('link', {name:'Writer A', exact:true}).waitFor()
      await admin.getByRole('link', {name:'Writer B', exact:true}).click()
      await admin.waitForURL(url => new URLSearchParams(url.hash.split('?')[1]).get('writer') === 'Writer B')
      await admin.getByRole('link',{name:'按卷册浏览',exact:true}).click()
      await admin.locator('.shelf-ready .volume-card').getByText('10', {exact:true}).waitFor({timeout:3000})
      await admin.goBack()
      await admin.goto(base + '/#/library/' + key + '?filters=open')
      await admin.getByRole('searchbox', {name:'作者全名'}).fill('Writer')
      const writerSuggestions = admin.getByRole('group', {name:'作者建议'})
      await writerSuggestions.getByRole('button', {name:'writer a', exact:true}).waitFor()
      await writerSuggestions.getByRole('button', {name:'writer b', exact:true}).click()
      await admin.waitForURL(url => new URLSearchParams(url.hash.split('?')[1]).get('writer') === 'writer b')
      await admin.getByRole('link',{name:'按卷册浏览',exact:true}).click()
      await admin.locator('.shelf-ready .volume-card').getByText('10', {exact:true}).waitFor({timeout:3000})
      await admin.goto(base + '/#/book/' + edited)
      await admin.getByRole('link', {name:'Ada', exact:true}).click()
      await admin.waitForURL(url => new URLSearchParams(url.hash.split('?')[1]).get('creator') === 'colorist:Ada')
      await admin.getByRole('checkbox', {name:'Ada · 上色', exact:true, checked:true}).waitFor()
      await admin.getByRole('link',{name:'按卷册浏览',exact:true}).click()
      await admin.locator('.shelf-ready .volume-card').getByText('10', {exact:true}).waitFor({timeout:3000})
      await reopenFilters(admin)
      await admin.getByRole('checkbox', {name:'Ada · 上色', exact:true, checked:true}).waitFor()
      await admin.goBack()
      await admin.waitForURL(url => url.hash.startsWith('#/library/'))
      await admin.goBack()
      await admin.getByRole('button', {name:'编辑元数据与封面'}).click()
      await admin.getByRole('button', {name:'编辑元数据',exact:true}).click()
      await manualDate.uncheck()
      await admin.getByRole('button', {name:'保存元数据'}).click()
      await releaseDate.waitFor({state:'detached'})
      await admin.goto(base + '/#/library/' + key + '/series/' + encodeURIComponent(series))
      const firstRead = admin.getByRole('link', {name:'开始阅读', exact:true})
      await firstRead.waitFor()
      const cards = admin.locator('.volume-card .card')
      await cards.nth(2).waitFor()
      const shelf = await cards.evaluateAll(elements => elements.map(el => el.hash.split('?')[0].split('/').pop()))
      await firstRead.click()
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      const titles = new Map(books.map(book => [book.id, book.title]))
      assert.deepEqual({
        shelf:shelf.map(id => titles.get(id)),
        opens:titles.get(new URL(admin.url()).hash.split('/')[2]),
        position:detail.position,
        next:titles.get(detail.next)
      }, {shelf:['10','1','2'], opens:'10', position:1, next:'1'})
      await stop()
      execFileSync('python3', ['-c', `
import sqlite3, sys
with sqlite3.connect(sys.argv[1]) as db:
    db.execute('DROP TRIGGER tag_filter_move')
    db.execute('DROP INDEX shelf_by_effective_volume')
    db.execute('ALTER TABLE shelf DROP COLUMN volume_key')
    db.execute('CREATE INDEX shelf_by_volume_number ON shelf(library_id,series,title,id)')
`, path.join(temp, 'reader.sqlite')])
      await start()
      const restored = await (await admin.request.get(detailURL)).json()
      assert.equal(restored.position, 1)
      assert.equal(restored.next, ids.get('1'))
      assert((await admin.request.patch(detailURL + '/metadata', {data:{number:null}})).ok())
      const unlocked = await (await admin.request.get(detailURL)).json()
      assert.equal(unlocked.position, 3)
      return
    }
    const checkCopy = process.argv.includes('--volume-copy')
    const ambiguousMove = process.argv.includes('--volume-ambiguous-move')
    const checkSwap = process.argv.includes('--volume-swap')
    const reusePath = process.argv.includes('--volume-move-reuse')
    const missingReuse = process.argv.includes('--volume-missing-reuse')
    const crossLibrary = process.argv.includes('--volume-cross-library')
    if (ambiguousMove || crossLibrary || missingReuse || checkCopy || checkSwap || reusePath || process.argv.includes('--volume-move')) {
      const list = await fixtureBooks(admin, base)
      const book = list.find(item => item.title === 'Moon Atlas')
      assert(book)
      const detail = base + '/api/books/' + book.id
      const progress = detail + '/progress?location=true'
      assert((await admin.request.patch(detail + '/tags', {data:{add:['favorite']}})).ok())
      assert((await admin.request.put(progress, {data:{page:2,block:0}})).ok())
      const reader = await browser.newPage()
      const credentials = {email:'reader@example.test', password:'test-reader'}
      assert((await admin.request.post(base + '/api/users', {data:credentials})).ok())
      assert((await reader.request.post(base + '/api/login', {data:credentials})).ok())
      await skipGuide(reader,base)
      assert((await reader.request.put(progress, {data:{page:5,block:0}})).ok())
      const library = path.join(temp, '.local/library')
      const other = list.find(item => item.title === 'Fern Valley')
      const order = [other.id, book.id]
      const createdList = await admin.request.post(base + '/api/readlists', {data:{public:true,name:'移动前的书单', books:order}})
      assert(createdList.ok())
      const membersURL = base + '/api/readlists/' + (await createdList.json()).id + '/members?page=1'
      async function coverBytes(bookURL) {
        const response = await admin.request.get(bookURL + '/cover')
        assert(response.ok())
        return response.body()
      }
      const defaultCover = await coverBytes(detail)
      assert((await admin.request.put(detail + '/cover', {data:3})).ok())
      const selectedCover = await coverBytes(detail)
      assert(!defaultCover.equals(selectedCover))
      const swapPages = []
      if (checkSwap) {
        for (const volume of [book, other]) {
          const url = base + '/api/books/' + volume.id + '/pages/2'
          const response = await reader.request.get(url)
          assert.equal(response.status(), 200)
          swapPages.push({url, bytes:await response.body(), etag:response.headers().etag})
        }
        assert(!swapPages[0].bytes.equals(swapPages[1].bytes))
      }
      if (ambiguousMove) {
        const copySource = 'Duplicate.cbz'
        fs.copyFileSync(path.join(library, book.source), path.join(library, copySource))
        await scanFromShelf(admin)
        const before = await fixtureBooks(admin, base)
        const copy = before.find(item => item.source === copySource)
        assert(copy && copy.id !== book.id)
        const copyURL = base + '/api/books/' + copy.id
        assert((await admin.request.patch(copyURL + '/tags', {data:{add:['duplicate']}})).ok())
        assert((await reader.request.put(copyURL + '/progress?location=true', {data:{page:3,block:0}})).ok())
        const moves = [[book.source, 'Moved-A.cbz'], [copySource, 'Moved-B.cbz']]
        for (const [from,to] of moves) fs.renameSync(path.join(library, from), path.join(library, to))
        await scanFromShelf(admin)
        const after = await fixtureBooks(admin, base)
        const newIDs = new Set()
        for (const [,to] of moves) {
          const moved = after.find(item => item.source === to)
          assert(moved && ![book.id, copy.id].includes(moved.id))
          newIDs.add(moved.id)
          assert(!moved.tags.some(tag => ['favorite','duplicate'].includes(tag)))
          const url = base + '/api/books/' + moved.id
          assert(defaultCover.equals(await coverBytes(url)))
          for (const account of [admin,reader]) {
            assert.equal(await (await account.request.get(url + '/progress?recorded=true')).json(), 0)
          }
        }
        assert.equal(newIDs.size, 2)
        assert.deepEqual((await (await reader.request.get(membersURL)).json()).ids, [other.id])
        await reader.goto(base + '/#/book/' + [...newIDs][0] + '/read')
        await reader.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
        return
      }
      if (crossLibrary) {
        const directory = path.join(temp, 'destination-library')
        const seriesDirectory = path.join(directory, 'Target Series')
        fs.mkdirSync(seriesDirectory, {recursive:true})
        fs.copyFileSync(path.join(library, other.source), path.join(seriesDirectory, '01.cbz'))
        const created = await admin.request.post(base + '/api/libraries', {data:{name:'目标书库', path:directory}})
        const {source:target, jobId} = await createdLibrary(created)
        await waitForScan(admin, jobId)
        const {user} = await (await reader.request.get(base + '/api/session')).json()
        const permission = base + '/api/readers/' + user.id + '/libraries'
        assert((await admin.request.patch(permission, {data:{[target.id]:false}})).ok())
        const source = path.join(library, book.source)
        const response = await admin.request.post(base + `/api/libraries/${target.id}/import?series=Target%20Series`, {data:{source, mode:'move'}})
        assert.equal(response.status(), 201, await response.text())
        const moved = await response.json()
        assert.equal(moved.libraryId, target.id)
        assert.equal(moved.series, 'Target Series')
        assert(!fs.existsSync(source))
        assert(fs.existsSync(path.join(seriesDirectory, path.basename(source))))
        assert(moved && moved.id !== book.id)
        assert(!(moved.tags ?? []).includes('favorite'))
        const movedURL = base + '/api/books/' + moved.id
        assert.equal((await reader.request.get(detail)).status(), 404)
        assert.equal((await reader.request.get(movedURL)).status(), 404)
        assert((await admin.request.patch(permission, {data:{[target.id]:true}})).ok())
        const recorded = movedURL + '/progress?recorded=true'
        for (const account of [reader,admin]) {
          assert.equal(await (await account.request.get(recorded)).json(), 0)
        }
        const members = await reader.request.get(membersURL)
        assert.deepEqual((await members.json()).ids, [other.id])
        await reader.goto(base + '/#/book/' + moved.id + '/read')
        await reader.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
        return
      }
      if (missingReuse) {
        const source = path.join(library, book.source)
        const held = path.join(temp, 'original.cbz')
        fs.renameSync(source, held)
        await scanFromShelf(admin)
        assert.equal((await admin.request.get(detail)).status(), 404)
        fs.copyFileSync(path.join(library, other.source), source)
        await scanFromShelf(admin)
        const books = await fixtureBooks(admin, base)
        const copy = books.find(item => item.source === book.source)
        assert(copy)
        const copyURL = base + '/api/books/' + copy.id
        const recorded = copyURL + '/progress?recorded=true'
        const observed = {
          independentID: ![book.id, other.id].includes(copy.id),
          favorite: copy.tags.includes('favorite'),
          inList: (await (await reader.request.get(membersURL)).json()).ids.includes(copy.id),
          adminPage: await (await admin.request.get(recorded)).json(),
          readerPage: await (await reader.request.get(recorded)).json()
        }
        await reader.goto(base + '/#/book/' + copy.id + '/read')
        await reader.locator('img[alt^="第 "]').first().waitFor()
        await reader.keyboard.press('Home')
        await reader.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
        await reader.keyboard.press('ArrowRight')
        await reader.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
        const saved = reader.waitForResponse(r => r.url() === copyURL + '/progress?location=true' &&
          r.request().method() === 'PUT' && r.request().postDataJSON().page === 3)
        await reader.keyboard.press('ArrowRight')
        assert((await saved).ok())
        fs.unlinkSync(source)
        fs.renameSync(held, source)
        await scanFromShelf(admin)
        observed.restoredReader = (await (await reader.request.get(progress)).json()).page
        observed.restoredAdmin = (await (await admin.request.get(progress)).json()).page
        assert.deepEqual(observed, {independentID:true, favorite:false, inList:false, adminPage:0,
          readerPage:0, restoredReader:5, restoredAdmin:2})
        return
      }
      const moved = checkSwap ? other.source : checkCopy ? path.join(path.dirname(book.source), 'Duplicate.cbz') : 'Series B/Renamed.cbz'
      if (checkSwap) {
        const staged = path.join(library, 'swap.tmp')
        fs.renameSync(path.join(library, moved), staged)
        fs.renameSync(path.join(library, book.source), path.join(library, moved))
        fs.renameSync(staged, path.join(library, book.source))
      } else {
        fs.mkdirSync(path.join(library, 'Series B'))
        const transfer = checkCopy ? fs.copyFileSync : fs.renameSync
        transfer(path.join(library, book.source), path.join(library, moved))
        if (reusePath) fs.copyFileSync(path.join(library, other.source), path.join(library, book.source))
      }
      await scanFromShelf(admin)
      const current = await fixtureBooks(admin, base)
      const destination = current.find(item => item.source === moved)
      assert(destination, '新路径应已入库')
      if (reusePath) {
        const replacement = current.find(item => item.source === book.source)
        assert(replacement, '原路径的新作品应已入库')
        const replacementURL = base + '/api/books/' + replacement.id
        const observed = {
          independentID: ![book.id, other.id].includes(replacement.id),
          favorite: replacement.tags.includes('favorite'),
          adminPage: await (await admin.request.get(replacementURL + '/progress?recorded=true')).json(),
          readerPage: await (await reader.request.get(replacementURL + '/progress?recorded=true')).json(),
          inList: (await (await reader.request.get(membersURL)).json()).ids.includes(replacement.id)
        }
        assert.deepEqual(observed, {independentID:true, favorite:false, adminPage:0, readerPage:0, inList:false},
          '占用旧路径的新作品应有独立的进度、标签和书单归属')
      }
      if (checkSwap) {
        const counterpart = current.find(item => item.source === book.source)
        assert.deepEqual([destination.id, counterpart?.id], [book.id, other.id], '互换文件名后两个原 ID 应随各自内容移动')
      }
      if (checkCopy) {
        assert.notEqual(destination.id, book.id)
        await admin.setViewportSize({width:320, height:640})
        for (const [route, cards] of [['library', '.volume-card a'], ['search', '.search-card a']]) {
          await admin.goto(base + '/#/' + route + '?q=' + encodeURIComponent(book.title))
          const duplicate = admin.locator(cards).filter({hasText:'Duplicate.cbz'})
          await duplicate.waitFor({timeout:2500})
          assert(await duplicate.getByText('Duplicate.cbz', {exact:true}).isVisible(), '同目录副本只需显示文件名')
          const detailURL = await duplicate.getAttribute('href')
          const queryStart = detailURL.indexOf('?')
          const detailPath = queryStart === -1 ? detailURL : detailURL.slice(0, queryStart)
          assert.equal(detailPath, '#/book/' + destination.id)
          if (route === 'library') {
            const origin = new URLSearchParams(detailURL.slice(queryStart + 1)).get('shelf')
            assert.equal(origin, '/library?q=' + encodeURIComponent(book.title))
          }
        }
        await admin.locator('.search-card a').filter({hasText:'Duplicate.cbz'}).click()
        await admin.waitForURL(url=>url.hash.split('?')[0]==='#/book/'+destination.id)
        const pickerList = await admin.request.post(base + '/api/readlists', {data:{name:'副本选择验收', books:[]}})
        assert(pickerList.ok())
        const pickerListID = (await pickerList.json()).id
        await admin.goto(base + '/#/readlists/' + pickerListID)
        await admin.getByRole('button',{name:'添加漫画'}).click()
        const picker = admin.getByRole('dialog')
        await picker.locator('.choice').filter({hasText:'Duplicate.cbz'}).getByRole('checkbox').check()
        await picker.locator('.choice').filter({hasText:book.title}).filter({hasNotText:'Duplicate.cbz'}).first().getByRole('checkbox').check()
        await picker.getByRole('button',{name:'加入书单'}).click()
        const copyMember = admin.locator('ol.lists a[href^="#/book/' + destination.id + '/read?"]')
        await copyMember.filter({hasText:'Duplicate.cbz'}).waitFor({timeout:2500})
        const copyDetail = base + '/api/books/' + destination.id
        assert(defaultCover.equals(await coverBytes(copyDetail)), '副本应使用默认封面')
        const copy = await (await admin.request.get(copyDetail)).json()
        assert(!copy.book.tags.includes('favorite'))
        const recorded = await admin.request.get(copyDetail + '/progress?recorded=true')
        assert.equal(await recorded.json(), 0)
        await admin.goto(base + '/#/book/' + destination.id + '/read')
        await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
        const saved = admin.waitForResponse(response => response.url() === copyDetail + '/progress?location=true' &&
          response.request().method() === 'PUT' && response.request().postDataJSON().page === 10)
        await admin.keyboard.press('End')
        await admin.getByAltText('第 10 页', {exact:true}).evaluate(img => img.decode())
        assert((await saved).ok())
      } else {
        assert.equal(destination.id, book.id, '移动后的卷册应保留原 ID')
      }
      await stop()
      await start()
      for (const {url, bytes, etag} of swapPages) {
        const response = await reader.request.get(url)
        assert.equal(response.status(), 200)
        assert(bytes.equals(await response.body()), '重启后原链接应返回同一卷的原始图片')
        assert(etag)
        const cached = await reader.request.get(url, {headers:{'If-None-Match':etag}})
        if (cached.status() === 200) assert(bytes.equals(await cached.body()))
        else assert.equal(cached.status(), 304)
      }
      assert(selectedCover.equals(await coverBytes(detail)), '重启后原卷应保留指定封面')
      const members = await reader.request.get(membersURL)
      assert(members.ok())
      assert.deepEqual((await members.json()).cards.map(card => card.id), order)
      const response = await admin.request.get(detail)
      assert.equal(response.status(), 200)
      assert((await response.json()).book.tags.includes('favorite'))
      assert.equal((await (await admin.request.get(progress)).json()).page, 2)
      await admin.goto(base + '/#/book/' + book.id + '/read')
      await admin.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
      const readerProgress = await reader.request.get(progress)
      assert.equal((await readerProgress.json()).page, 5)
      await reader.goto(base + '/#/book/' + book.id + '/read')
      await reader.getByAltText('第 5 页', {exact:true}).evaluate(img => img.decode())
      return
    }
    await admin.goto(base + '/#/')
    const search = admin.getByLabel('搜索书库')
    let releaseSearch
    const slowSearch = new Promise(resolve => { releaseSearch = resolve })
    const oldQuery = '**/api/books?q=Moon*&page=1'
    await admin.route(oldQuery, async route => {
      await slowSearch
      await route.continue()
    })
    const oldRequest = admin.waitForRequest(oldQuery)
    await search.fill('Moon')
    await search.press('Enter')
    await oldRequest
    try {
      await search.fill('Fern')
      await search.press('Enter')
      await admin.getByRole('region', {name:'卷册', exact:true}).getByRole('link', {name:/Fern Valley/}).waitFor()
    } finally {
      releaseSearch()
      await admin.unrouteAll({behavior:'wait'})
    }
    await admin.locator('.shelf-ready').waitFor()
    assert.deepEqual(await admin.locator('[data-results="/api/books"] strong').allTextContents(), ['Fern Valley'])
    await search.fill('   ')
    await search.press('Enter')
    await admin.getByText('请输入搜索词', {exact:true}).waitFor({timeout:1500})
    assert.equal(await admin.locator('.search-card').count(), 0)
    await admin.goBack()
    await admin.getByRole('region', {name:'卷册', exact:true}).getByRole('link', {name:/Fern Valley/}).waitFor()
    assert.equal(await search.inputValue(), 'Fern')
    const bookmarked = admin.waitForResponse(response => new URL(response.url()).pathname === '/api/series')
    await admin.goto(base + '/#/browse-series?q=星图&page=1.5')
    assert.equal((await bookmarked).status(), 200, '带小数页码的系列书签应显示第一页')
    await admin.getByText('1 个系列', {exact:true}).waitFor()
    await admin.goto(base + '/#/library')
    await admin.getByRole('link', {name:'按系列浏览'}).click()
    await admin.getByRole('button',{name:'筛选',exact:true}).click()
    await search.fill('星图')
    await search.press('Enter')
    await admin.getByText('1 个系列', {exact:true}).waitFor()
    await admin.getByRole('link', {name:'按卷册浏览'}).click()
    await admin.locator('.shelf-ready .volume-card strong').first().waitFor({timeout:5000})
    assert.deepEqual(await admin.locator('.volume-card strong').allTextContents(), ['Moon Atlas'])
    await admin.getByRole('link', {name:'按系列浏览'}).click()
    assert.equal(await search.inputValue(), '星图')
    await admin.goto(base + '/#/library')
    const desktopViewport = admin.viewportSize()
    await admin.setViewportSize({width:375, height:640})
    const longTag = 'CollectedEdition'.repeat(8)
    const tagged = admin.locator('.volume-card .card').filter({hasText:'Moon Atlas'})
    const taggedId = (await tagged.getAttribute('href')).split('?')[0].split('/').pop()
    await tagged.getByText('· 10 页', {exact:true}).waitFor()
    for (let pageNumber = 1; pageNumber <= 10; pageNumber++) {
      const response = await admin.request.get(base + '/api/books/' + taggedId + '/pages/' + pageNumber)
      assert(response.ok())
      const expected = fs.readFileSync(path.join(temp, 'expected-' + pageNumber + '.png'))
      assert((await response.body()).equals(expected), '页码与归档原图不符：' + pageNumber)
    }
    const tagApi = base + '/api/books/' + taggedId + '/tags'
    assert((await admin.request.patch(tagApi, {data:{add:[longTag]}})).ok())
    await admin.getByRole('button', {name:'筛选', exact:true}).click()
    const excludeTag = admin.getByRole('button', {name:'排除 ' + longTag})
    await excludeTag.waitFor()
    assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth), '长标签超出手机书架宽度')
    const includeRequest = url => url.pathname === '/api/books' && url.searchParams.get('tag') === longTag
    let releaseInclude, markIncluded
    const holdInclude = new Promise(resolve => { releaseInclude = resolve })
    const included = new Promise(resolve => { markIncluded = resolve })
    await admin.route(includeRequest, async route => {
      const response = await route.fetch()
      markIncluded(await response.json())
      await holdInclude
      await route.fulfill({response})
    }, {times:1})
    try {
      await admin.getByRole('checkbox', {name:longTag, exact:true}).check()
      const initial = await included
      assert.deepEqual(initial.items.map(book => book.title), ['Moon Atlas'])
      await excludeTag.click()
      await admin.getByText('4 本书', {exact:true}).waitFor()
    } finally {
      releaseInclude()
      await admin.unrouteAll({behavior:'wait'})
    }
    assert.equal(await excludeTag.getAttribute('aria-pressed'), 'true')
    assert(!(await admin.getByRole('checkbox', {name:longTag, exact:true}).isChecked()))
    assert.equal(await admin.locator('.volume-card').count(), 4)
    assert.equal(await tagged.count(), 0)
    await admin.getByRole('button', {name:'筛选 · 1', exact:true}).click()
    await admin.getByRole('button', {name:'清除筛选', exact:true}).press('Enter')
    await admin.getByText('5 本书', {exact:true}).waitFor()
    assert(await admin.getByRole('button', {name:'筛选', exact:true}).evaluate(button => button === document.activeElement))
    await admin.goto(base + '/#/library?q=Moon&state=read&sort=title-desc')
    await admin.getByText('没有找到书籍', {exact:true}).waitFor()
    assert.equal(await admin.locator('.shelf-count').innerText(), '0 本书')
    await admin.getByRole('button', {name:'清除筛选', exact:true}).click()
    await admin.getByText('1 本书', {exact:true}).waitFor()
    assert(await tagged.isVisible())
    assert.equal(await admin.getByLabel('排序', {exact:true}).getAttribute('value'), 'title-desc')
    assert((await admin.request.patch(tagApi, {data:{remove:[longTag]}})).ok())
    await admin.goto(base + '/#/manage/libraries')
    const managed = admin.locator('.lib-card').first()
    const originalName = await managed.locator('.lib-name').innerText()
    const longName = 'CollectedVolumes'.repeat(8)
    const rename = managed.getByRole('button',{name:'重命名书库'})
    const nameInput = managed.getByLabel('书库名称', {exact:true})
    await rename.press('Enter')
    await nameInput.press('Escape')
    await nameInput.waitFor({state:'detached'})
    assert(await rename.evaluate(button => button === document.activeElement), '取消重命名后焦点丢失')
    for (const name of [longName, originalName]) {
      await rename.click()
      await nameInput.fill(name)
      await managed.getByRole('button', {name:'保存', exact:true}).click()
      const libraryLink = managed.getByRole('link', {name, exact:true})
      await libraryLink.waitFor()
      assert(await rename.evaluate(button => button === document.activeElement), '保存书库名称后焦点丢失')
      assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth), '手机书库管理页超宽')
      if (name === longName) {
        await libraryLink.click()
        await admin.locator('.shelf-ready .card').first().waitFor()
        assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth), '手机书架超宽')
        await admin.goto(base + '/#/manage/libraries')
      }
    }
    await admin.setViewportSize(desktopViewport)
    await checkCatalogRetry(admin, base)
    await admin.locator('.volume-card .card').filter({hasText: 'Moon Atlas'}).click()
    await admin.getByRole('heading', {name:'Moon Atlas', exact:true}).waitFor()
    await admin.locator('.book-submeta').filter({hasText:/第 7.5 卷.*10 页/}).waitFor()
    await admin.getByRole('link', {name:'星图选集', exact:true}).waitFor()
    await admin.getByRole('link', {name:'林星', exact:true}).click()
    await admin.getByRole('button', {name:'移除作者 林星'}).waitFor()
    await admin.getByRole('link', {name:'按卷册浏览'}).click()
    await admin.locator('.volume-card').getByRole('link', {name:/Moon Atlas/}).waitFor()
    await admin.goto(base + '/#/search?q=' + encodeURIComponent('林星'))
    const authored = admin.getByRole('region', {name:'卷册'}).locator('.search-card')
    await authored.getByRole('link', {name:/Moon Atlas/}).click()
    const repeatedPages = []
    const countListRequests = req => {
      const url = new URL(req.url())
      if (['/api/books','/api/series'].includes(url.pathname) && url.searchParams.get('q') === '林星' && !req.headers()['if-none-match']) repeatedPages.push(url.pathname)
    }
    await admin.getByLabel('搜索书库').fill('尚未提交')
    admin.on('request', countListRequests)
    await admin.goBack()
    await admin.locator('.shelf-ready').waitFor({state:'attached'})
    assert.equal(await admin.getByLabel('搜索书库').inputValue(), '林星')
    await authored.getByRole('link', {name:/Moon Atlas/}).click()
    admin.off('request', countListRequests)
    assert.deepEqual(repeatedPages, [], '返回搜索时应复用已验证的书目页')
    const editBook = admin.getByRole('button', {name:'编辑元数据与封面'})
    const bookDialog = admin.getByRole('dialog', {name:'编辑卷册'})
    const editMetadata = bookDialog.getByRole('button', {name:'编辑元数据', exact:true})
    const tagDraft = bookDialog.getByLabel('标签', {exact:true})
    const saveTags = bookDialog.getByRole('button', {name:'保存标签'})
    const closeEditor = bookDialog.getByRole('button', {name:'关闭',exact:true})
    await editBook.click()
    await tagDraft.waitFor()
    const unchangedWrites = []
    const countPatch = req => { if (req.method() === 'PATCH') unchangedWrites.push(req.url()) }
    admin.on('request', countPatch)
    assert.equal(await saveTags.count(),0)
    await closeEditor.click()
    admin.off('request', countPatch)
    assert.deepEqual(unchangedWrites, [], '未改动标签时不应提交写请求')
    const runVolumeScan = await startDelayedScan(admin)
    await editBook.click()
    await tagDraft.fill('我添加的')
    assert((await admin.request.patch(tagApi, {data:{add:['另一人添加的']}})).ok())
    const extraVolume = path.join(temp, '.local/library/星图选集/New Arrival.cbz')
    fs.copyFileSync(path.join(temp, '.local/library/Fern Valley.cbz'), extraVolume)
    await runVolumeScan()
    await admin.locator('.hero-toolbar-right a').first().waitFor()
    assert.equal(await tagDraft.inputValue(),'我添加的')
    let releaseTags
    const tagGate = new Promise(resolve => { releaseTags = resolve })
    await admin.route(tagApi, async route => {
      const response = await route.fetch()
      await tagGate
      await route.fulfill({response})
    }, {times:1})
    const tagsSent = admin.waitForRequest(r => r.url() === tagApi && r.method() === 'PATCH')
    await saveTags.click()
    await tagsSent
    try {
      assert(await tagDraft.isDisabled(), '保存标签时应阻止重复提交')
    } finally {
      releaseTags()
    }
    const displayedTags = admin.locator('.inline-tags')
    await displayedTags.getByText('我添加的', {exact:true}).waitFor()
    await editBook.click()
    await bookDialog.getByRole('button',{name:'移除 我添加的'}).click()
    await tagDraft.fill('补充的标签')
    await saveTags.click()
    await displayedTags.getByText('补充的标签', {exact:true}).waitFor()
    assert.equal(await displayedTags.getByText('我添加的', {exact:true}).count(), 0)
    assert(await displayedTags.getByText('另一人添加的', {exact:true}).isVisible(), '保存草稿应保留同期新增的标签')
    fs.unlinkSync(extraVolume)
    const rescan = await startDelayedScan(admin)
    await editBook.click()
    await editMetadata.click()
    await admin.getByLabel('手工设置简介').check()
    const summary = admin.getByRole('textbox', {name:'简介', exact:true})
    await summary.fill('扫描期间填写的简介')
    const detailEndpoint = base + '/api/books/' + new URL(admin.url()).hash.split('?')[0].split('/').pop()
    assert((await admin.request.put(detailEndpoint + '/metadata', {data:{writer:'同期编辑的作者'}})).ok())
    // Keep intermediate checkpoint refreshes from consuming the injected failure.
    const versionEndpoint = base + '/api/library/version'
    const versionBeforeScan = await (await admin.request.get(versionEndpoint)).json()
    const holdVersion = route => route.fulfill({json:versionBeforeScan})
    await admin.route(versionEndpoint, holdVersion)
    await admin.route(detailEndpoint+'?overview=1&reader=1', route => route.fulfill({status:503}), {times:1})
    await rescan()
    await admin.getByRole('status').filter({hasText:'扫描完成'}).waitFor()
    const refreshError = admin.getByRole('alert').filter({hasText:'无法加载卷册'})
    await refreshError.waitFor({timeout:2000})
    assert.equal(await summary.inputValue({timeout:2000}), '扫描期间填写的简介')
    await refreshError.getByRole('button', {name:'重试'}).press('Enter')
    await refreshError.waitFor({state:'hidden'})
    await admin.unroute(versionEndpoint, holdVersion)
    assert.equal(await summary.inputValue({timeout:2000}), '扫描期间填写的简介')
    const manualNumber = admin.getByLabel('手工设置卷号')
    await manualNumber.check()
    await admin.getByRole('textbox', {name:'卷号', exact:true}).fill('99')
    let releaseMetadata
    const holdMetadata = new Promise(resolve => { releaseMetadata = resolve })
    await admin.route(detailEndpoint + '/metadata', async route => {
      const response = await route.fetch()
      await holdMetadata
      await route.fulfill({response})
    }, {times:1})
    const saveMetadata = admin.getByRole('button', {name:'保存元数据'})
    const sentMetadata = admin.waitForRequest(r => r.url() === detailEndpoint + '/metadata' && r.method() === 'PATCH')
    await saveMetadata.click()
    await sentMetadata
    await manualNumber.uncheck()
    releaseMetadata()
    await admin.locator('.book-summary').filter({hasText:'扫描期间填写的简介'}).waitFor()
    assert(await manualNumber.isVisible(), '保存期间恢复归档卷号后应保留编辑框')
    await saveMetadata.click()
    await bookDialog.waitFor({state:'hidden'})
    assert.equal((await (await admin.request.get(detailEndpoint)).json()).book.edits.number, undefined)
    assert.equal((await (await admin.request.get(detailEndpoint)).json()).book.writer, '同期编辑的作者')
    await editBook.click()
    await editMetadata.click()
    const authorOverride = admin.getByLabel('手工设置作者')
    assert(await authorOverride.isChecked())
    await authorOverride.uncheck()
    await admin.getByRole('button', {name:'保存元数据'}).click()
    await bookDialog.waitFor({state:'hidden'})
    const restoredBook = (await (await admin.request.get(detailEndpoint)).json()).book
    assert.equal(restoredBook.writer, '林星')
    assert.equal(restoredBook.summary, '扫描期间填写的简介')
    for (const [writer, expected] of [['同期编辑的作者', false], ['林星', true]]) {
      const response = await admin.request.get(base + '/api/books', {params:{q:writer}})
      assert(response.ok())
      const shelf = await response.json()
      assert.equal(shelf.items.some(item => item.id === restoredBook.id), expected)
    }
    const removeScan = await startDelayedScan(admin)
    await editBook.click()
    await editMetadata.click()
    assert.equal(await authorOverride.isChecked(), false)
    await summary.fill('即将移出书库的卷册')
    const moonFile = path.join(temp, '.local/library/星图选集/007.cbz')
    const outsideLibrary = path.join(temp, 'removed.cbz')
    fs.renameSync(moonFile, outsideLibrary)
    const removedResponse = admin.waitForResponse(r => r.url() === detailEndpoint+'?overview=1&reader=1' && r.status() === 404)
    await removeScan()
    await removedResponse
    await admin.getByRole('alert').filter({hasText:'书籍不存在'}).waitFor()
    assert.equal(await summary.count(), 0)
    assert.equal(await admin.getByRole('link', {name:/^(继续)?阅读$/}).count(), 0)
    fs.renameSync(outsideLibrary, moonFile)
    await scanAll(admin)
    const read = admin.getByRole('link', {name:/^(继续)?阅读$/})
    await read.waitFor()
    const regularPosition = detailEndpoint + '/progress?location=true'
    assert((await admin.request.put(regularPosition, {data:{page:5, block:0}})).ok())
    const privateWrites = []
    const watchPrivateWrites = request => {
      if (request.url() === regularPosition && request.method() === 'PUT') privateWrites.push(request.postData())
    }
    admin.on('request', watchPrivateWrites)
    // Refresh a different volume while this one is being read privately.
    const changedFile = path.join(temp, '.local/library/Colors.pdf')
    const changedTime = new Date(fs.statSync(changedFile).mtimeMs + 2000)
    fs.utimesSync(changedFile, changedTime, changedTime)
    let releaseStatus
    const holdStatus = new Promise(resolve => { releaseStatus = resolve })
    await admin.route('**/api/tasks/status?jobId=*', async route => {
      await holdStatus
      await route.continue()
    }, {times:1})
    await scanAll(admin)
    await admin.getByRole('link', {name:'无痕阅读'}).click()
    await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
    await admin.keyboard.press('ArrowRight')
    const privatePage = admin.getByAltText('第 2 页', {exact:true})
    await privatePage.evaluate(img => img.decode())
    const readerEndpoint = detailEndpoint+'?reader=1'
    await admin.route(readerEndpoint, route => route.fulfill({status:503}), {times:1})
    releaseStatus()
    const readerRefreshError = admin.getByRole('alert').filter({hasText:'无法加载卷册'})
    await readerRefreshError.waitFor({timeout:3000})
    assert(await privatePage.isVisible())
    const refreshed = admin.waitForResponse(response => response.url() === readerEndpoint && response.ok())
    await readerRefreshError.getByRole('button', {name:'重试'}).click()
    await refreshed
    await readerRefreshError.waitFor({state:'hidden'})
    assert(await privatePage.isVisible())
    const privateProgress = await admin.request.get(detailEndpoint + '/progress?recorded=true')
    assert.equal(await privateProgress.json(), 5)
    await admin.keyboard.press('Escape')
    await admin.goBack()
    admin.off('request', watchPrivateWrites)
    assert.deepEqual(privateWrites, [])
    await read.click()
    await admin.getByAltText('第 5 页', {exact:true}).evaluate(img => img.decode())
    await admin.keyboard.press('Escape')
    await admin.goBack()
    assert((await admin.request.delete(detailEndpoint + '/progress')).ok())
    let releaseScan
    const pendingScan = new Promise(resolve => { releaseScan = resolve })
    await admin.route('**/api/library/scan?kind=full', async route => {
      await pendingScan
      await route.continue()
    }, {times:1})
    await scanAll(admin)
    await admin.getByRole('link', {name:'无痕阅读'}).click()
    await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
    fs.renameSync(moonFile, outsideLibrary)
    releaseScan()
    await admin.getByRole('alert').filter({hasText:'书籍不存在'}).waitFor({timeout:4000})
    assert.equal(await admin.locator('.reader-view').count(), 0)
    fs.renameSync(outsideLibrary, moonFile)
    // The immersive reader has no sidebar. Simulate a scan in another session.
    assert((await admin.request.post(base + '/api/library/scan')).ok())
    await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
    await admin.keyboard.press('Escape')
    await admin.goBack()
    await read.click()
    const decode = (page, n) => page.getByAltText('第 ' + n + ' 页', {exact:true}).evaluate(img => img.decode())
    async function turn(page, n) {
      const saved = page.waitForResponse(r => r.request().method() === 'PUT' &&
        r.url().includes('/progress') && r.request().postDataJSON()?.page === n)
      await page.keyboard.press('ArrowRight')
      await decode(page, n)
      assert((await saved).ok())
    }
    await decode(admin, 1)
    await admin.getByRole('button', {name:'显示工具栏'}).focus()
    await admin.keyboard.press('Enter')
    const hideTools = admin.getByRole('button', {name:'隐藏工具栏'})
    assert(await hideTools.evaluate(button => document.activeElement === button), '展开工具栏后应能就地收起')
    await admin.keyboard.press('Enter')
    const showTools = admin.getByRole('button', {name:'显示工具栏'})
    assert(await showTools.evaluate(button => document.activeElement === button), '收起后应能就地展开')
    await admin.keyboard.press('Shift+Tab')
    assert.equal(await admin.evaluate(() => !!document.activeElement.closest('header, #site-menu, .notice')), false,
      '阅读时键盘焦点进入被遮住的书库导航')
    await turn(admin, 2)
    const storedPosition = detailEndpoint + '/progress?location=true'
    let failPrevious
    const previousGate = new Promise(resolve => { failPrevious = resolve })
    const firstSave = admin.waitForRequest(r => r.url() === storedPosition && r.method() === 'PUT')
    await admin.route(storedPosition, async route => {
      await previousGate
      await route.fulfill({status:503})
    }, {times:1})
    await admin.keyboard.press('ArrowLeft')
    await firstSave
    const nextSave = admin.waitForResponse(r => r.url() === storedPosition &&
      r.request().method() === 'PUT' && r.request().postDataJSON().page === 2)
    try {
      await admin.keyboard.press('ArrowRight')
      await decode(admin, 2)
    } finally { failPrevious() }
    assert((await nextSave).ok())
    assert.equal(await admin.getByRole('status').filter({hasText:'第 1 页的阅读进度保存失败'}).count(), 0,
      '当前页进度已保存后不应提示前一页保存失败')
    await admin.route(storedPosition, route => route.fulfill({status:503}), {times:1})
    await admin.keyboard.press('ArrowRight')
    await decode(admin, 3)
    const retrySave = admin.getByRole('button', {name:'重试保存进度'})
    await retrySave.waitFor({timeout:2000})
    assert.equal((await (await admin.request.get(storedPosition)).json()).page, 2)
    const savedThird = admin.waitForResponse(r => r.url() === storedPosition && r.request().method() === 'PUT')
    await retrySave.click()
    assert((await savedThird).ok())
    await retrySave.waitFor({state:'hidden'})
    await admin.keyboard.press('Escape')
    await admin.goBack()
    await read.waitFor()
    await stop()
    // Reproduce the durable row left when a scan process exits before recording its result.
    execFileSync('python3', ['-c', `
import sqlite3, sys, time
with sqlite3.connect(sys.argv[1]) as db:
    db.execute("INSERT INTO scan_jobs(state,started) VALUES('running',?)", (int(time.time()*1000)-86400000,))
`, path.join(temp, 'reader.sqlite')])
    await start()
    const taskTab = await browser.newPage()
    await taskTab.context().addCookies(await admin.context().cookies())
    await taskTab.goto(base + '/#/tasks')
    const interrupted = taskTab.locator('.task-row.state-interrupted')
    await interrupted.waitFor()
    const taskURL = base + '/api/tasks'
    const beforeRetry = await (await taskTab.request.get(taskURL)).json()
    const stoppedJob = beforeRetry.find(task => task.state === 'interrupted')
    assert(stoppedJob?.finished >= stoppedJob?.started)
    assert.equal(await interrupted.locator('.duration-badge').count(),0, '中断任务不能把停机时间计入扫描耗时')
    await interrupted.getByRole('button', {name:'重试'}).click()
    await taskTab.getByRole('status').filter({hasText:'扫描完成'}).waitFor()
    const afterRetry = await (await taskTab.request.get(taskURL)).json()
    assert.deepEqual(afterRetry.find(task => task.id === stoppedJob.id), stoppedJob)
    assert(afterRetry.some(task => task.id > beforeRetry[0].id && task.state === 'done'))
    const scanReader = await browser.newPage()
    const scanReaderCredentials = {email: 'scan-reader@example.test', password: 'test-reader'}
    assert((await admin.request.post(base + '/api/users', {data: scanReaderCredentials})).ok())
    assert((await scanReader.request.post(base + '/api/login', {data: scanReaderCredentials})).ok())
    await skipGuide(scanReader,base)
    assert.equal((await scanReader.request.post(base + '/api/library/scan?retryFailed=true')).status(), 403)
    assert.equal((await scanReader.request.get(taskURL)).status(), 403)
    assert.deepEqual(await (await taskTab.request.get(taskURL)).json(), afterRetry)
    await scanReader.close()
    await taskTab.addInitScript(() => {
      const fetchRequest = window.fetch.bind(window)
      window.fetch = (input, options) => {
        if (input !== '/api/tasks') return fetchRequest(input, options)
        document.documentElement.dataset.taskRequest = 'pending'
        return new Promise((_, reject) => {
          options?.signal?.addEventListener('abort', () => {
            document.documentElement.dataset.taskRequest = 'aborted'
            reject(options.signal.reason)
          }, {once: true})
        })
      }
    })
    await taskTab.reload()
    await taskTab.waitForFunction(() => document.documentElement.dataset.taskRequest === 'pending')
    await taskTab.evaluate(() => { location.hash = '/library' })
    await taskTab.waitForFunction(() => document.documentElement.dataset.taskRequest === 'aborted',
      null, {timeout: 3000})
    await taskTab.close()
    await admin.reload()
    await read.click()
    await decode(admin, 3)
    const reader = await browser.newPage()
    const credentials = {email: 'reader@example.test', password: 'test-reader'}
    assert((await admin.request.post(base + '/api/users', {data: credentials})).ok())
    assert((await reader.request.post(base + '/api/login', {data: credentials})).ok())
    await skipGuide(reader,base)
    const accountShelfRoutes = [['/library', '/api/books'], ['/browse-series', '/api/series']]
    async function visitAccountShelves() {
      for (const [route, endpoint] of accountShelfRoutes) {
        const loaded = reader.waitForResponse(response => new URL(response.url()).pathname === endpoint && (response.ok() || response.status() === 304))
        await reader.goto(base + '/#' + route + '?state=unread')
        await loaded
        await reader.locator('.shelf-ready .card').first().waitFor()
      }
    }
    await visitAccountShelves()
    await reader.goto(admin.url())
    await decode(reader, 1)
    await turn(reader, 2)
    await admin.reload()
    await decode(admin, 3)
    console.log('通过：重启后从第 3 页续读，另一账号独立读至第 2 页。')
    await admin.setViewportSize({width:375, height:640})
    await admin.goto(base + '/#/')
    const recent = admin.locator('section').filter({has:admin.getByRole('heading', {name:'新增卷册'})})
    const card = recent.locator('.card').last()
    await card.scrollIntoViewIfNeeded()
    const previousTop = await admin.evaluate(() => window.scrollY)
    const previousLeft = await recent.locator('.carousel').evaluate(el => el.scrollLeft)
    assert(previousLeft > 0)
    assert(previousTop > 0)
    await card.click()
    await admin.locator('#volume-title').waitFor()
    let resumeDashboard
    const dashboardGate = new Promise(resolve => {resumeDashboard = resolve})
    await admin.route('**/api/dashboard', async route => {
      await dashboardGate
      await route.continue()
    }, {times:1})
    await admin.goBack()
    await admin.getByRole('status', {name:'正在加载书库'}).waitFor()
    resumeDashboard()
    await card.waitFor()
    assert.equal(await admin.evaluate(() => window.scrollY), previousTop)
    assert.equal(await recent.locator('.carousel').evaluate(el => el.scrollLeft), previousLeft)
    await admin.setViewportSize({width:1280, height:720})
    await verifyListNavigation(admin, base)
    if (process.argv.includes('--reader-controls')) return
    await verifyPdf(admin, base, env, temp)
    await verifyEpubImage(admin, base, temp)
    await verifySeriesMark(admin, base)
    await verifyBatchFilters(reader, base)
    await verifySkippedPage(reader, base)
    await verifyFinishFromDashboard(reader, base)
    // Exercise the connection URLs shown when Vue and Go run on different ports.
    const {createServer} = await import(require.resolve('vite', {paths:[path.join(root, 'web')]}))
    const previousBackend = process.env.HAMANGO_BACKEND
    process.env.HAMANGO_BACKEND = base
    let frontend
    try {
      frontend = await createServer({root:path.join(root, 'web'), server:{port:0}, logLevel:'error'})
      await frontend.listen()
      await verifyReaderConnection(reader, frontend.resolvedUrls.local[0].replace(/\/$/, ''), credentials.email, temp)
    } finally {
      await frontend?.close()
      if (previousBackend === undefined) delete process.env.HAMANGO_BACKEND
      else process.env.HAMANGO_BACKEND = previousBackend
    }
    await verifyDashboardRename(admin, base)
    await verifyScanWarning(admin, base, temp)
    await verifyPagedShelfReturn(admin, base, temp)
    if (process.argv.includes('--paged-shelf')) return
    const books = await fixtureBooks(admin, base)
    const sample = books.find(b => b.title === '分页样书01')
    const coverURL = base + '/api/books/' + sample.id + '/cover'
    const cover = await admin.request.get(coverURL)
    assert(cover.ok() && cover.headers().etag, '封面应提供缓存验证信息')
    const coverHeaders = {'If-None-Match':cover.headers().etag}
    assert.equal((await admin.request.get(coverURL, {headers:coverHeaders})).status(), 304)
    assert((await admin.request.put(coverURL, {data:2})).ok())
    const replacement = await admin.request.get(coverURL, {headers:coverHeaders})
    assert.equal(replacement.status(), 200)
    assert(!(await cover.body()).equals(await replacement.body()))
    assert.equal((await fetch(coverURL, {headers:coverHeaders})).status, 401)
    const pageURL = base + '/api/books/' + sample.id + '/pages/1'
    const first = await admin.request.get(pageURL)
    const validator = first.headers().etag
    assert(first.ok() && validator)
    const headers = {'If-None-Match':validator}
    assert.equal((await admin.request.get(pageURL, {headers})).status(), 304)
    assert.equal((await fetch(pageURL, {headers})).status, 401)
    await reader.goto(base + '/#/book/' + sample.id + '/read')
    async function firstPagePixels() {
      return reader.getByAltText('第 1 页', {exact:true}).evaluate(async img => {
        await img.decode()
        const canvas = document.createElement('canvas')
        canvas.width = canvas.height = 64
        canvas.getContext('2d').drawImage(img, 0, 0, 64, 64)
        return canvas.toDataURL()
      })
    }
    const originalPixels = await firstPagePixels()
    const file = path.join(temp, '.local/library/分页验收/分页样书01.cbz')
    execFileSync('python3', ['-c', `
import os, shutil, sys
old = os.stat(sys.argv[1])
shutil.copyfile(sys.argv[2], sys.argv[1])
os.utime(sys.argv[1], ns=(old.st_atime_ns, old.st_mtime_ns))
assert os.stat(sys.argv[1]).st_mtime_ns == old.st_mtime_ns
assert os.stat(sys.argv[1]).st_size != old.st_size
`, file, path.join(temp, '.local/library/Amber Coast.cbz')])
    const changed = await admin.request.get(pageURL, {headers})
    assert.equal(changed.status(), 200)
    assert.notEqual(changed.headers().etag, validator)
    assert(!(await first.body()).equals(await changed.body()))
    await admin.goto(base + '/#/library?q=分页样书01')
    const replacedCard = admin.locator('.volume-card .card').filter({hasText:sample.title})
    await replacedCard.locator('.card-meta').filter({hasText:/\b4 页$/}).waitFor()
    await scanAll(admin)
    await replacedCard.locator('.card-meta').filter({hasText:/\b6 页$/}).waitFor()
    await replacedCard.scrollIntoViewIfNeeded()
    await replacedCard.locator('img[src]').evaluate(image => image.decode())
    const freshCover = await admin.request.get(coverURL, {headers:{'If-None-Match':replacement.headers().etag}})
    assert.equal(freshCover.status(), 200)
    const preview = await admin.request.get(coverURL + '?page=2')
    assert(preview.ok() && (await freshCover.body()).equals(await preview.body()))
    const positionURL = base + '/api/books/' + sample.id + '/progress?location=true'
    await reader.reload()
    assert.notEqual(await firstPagePixels(), originalPixels, '同一页续读应显示替换后的漫画')
    let finishSaving
    const delayed = new Promise(resolve => { finishSaving = resolve })
    await reader.route(positionURL, async route => {
      if (route.request().method() === 'PUT' && route.request().postDataJSON().page === 2) await delayed
      await route.continue()
    })
    const saving = reader.waitForRequest(r => r.url() === positionURL && r.method() === 'PUT' && r.postDataJSON().page === 2)
    await reader.keyboard.press('ArrowRight')
    await saving
    await reader.keyboard.press('Escape')
    await reader.getByRole('link', {name:'← 分页样书01'}).click()
    await openSidebar(reader)
    await reader.getByLabel('搜索书库').fill('上一位读者的搜索')
    const logout = reader.getByRole('button', {name:'退出登录'})
    await reader.route('**/api/logout', route => route.abort('internetdisconnected'), {times:1})
    const order = []
    reader.on('request', r => { if (r.url() === base + '/api/logout') order.push('logout') })
    reader.on('response', r => { if (r.url() === positionURL && r.request().method() === 'PUT') order.push('saved') })
    try {
      await logout.click()
      await reader.getByRole('button',{name:'确认退出'}).click()
    } finally {
      finishSaving()
    }
    await reader.getByRole('status').filter({hasText:'退出失败'}).waitFor({timeout:2000})
    assert.deepEqual(order, ['saved', 'logout'])
    assert.equal((await (await reader.request.get(positionURL)).json()).page, 2)
    await logout.click()
    await reader.getByRole('button',{name:'确认退出'}).click()
    await reader.getByRole('button', {name:'登录',exact:true}).waitFor()
    assert.equal((await reader.request.get(base + '/api/books')).status(), 401)
    await reader.getByLabel('邮箱').fill('admin@example.test')
    await reader.getByLabel('密码', {exact:true}).fill('test-reader')
    await reader.getByRole('button', {name:'登录', exact:true}).click()
    assert.equal(await reader.getByLabel('搜索书库').inputValue(), '')
    await visitAccountShelves()
    // A previous session's delayed rename must not overwrite the fresh library list.
    await reader.goto(base + '/#/manage/libraries')
    const libraryRow = reader.locator('.lib-card').first()
    const libraryURL = base + '/api/libraries/' + (await primaryLibraryID(reader, base))
    let releaseTask, taskFetched
    const holdTask = new Promise(resolve => { releaseTask = resolve })
    const fetchedTask = new Promise(resolve => { taskFetched = resolve })
    await reader.route('**/api/tasks/status?jobId=*', async route => {
      assert((await route.fetch()).ok())
      taskFetched()
      await holdTask
      await route.fulfill({status:503, body:''})
    }, {times:1})
    await scanAll(reader)
    await fetchedTask
    let releaseRename, savedRename
    const delayedRename = new Promise(resolve => { releaseRename = resolve })
    const serverSaved = new Promise(resolve => { savedRename = resolve })
    await reader.route(libraryURL, async route => {
      const response = await route.fetch()
      assert(response.ok())
      savedRename()
      await delayedRename
      await route.fulfill({response})
    }, {times:1})
    await libraryRow.getByRole('button', {name:'重命名书库'}).click()
    await libraryRow.getByLabel('书库名称').fill('首次改名')
    await reader.getByRole('button', {name:'保存', exact:true}).click()
    await serverSaved
    try {
      await openSidebar(reader)
      await logout.click()
      await reader.getByRole('button',{name:'确认退出'}).click()
      await reader.getByRole('button', {name:'登录',exact:true}).waitFor()
      assert((await admin.request.patch(libraryURL, {data:{name:'当前库名'}})).ok())
      await reader.getByLabel('邮箱').fill(credentials.email)
      await reader.getByLabel('密码', {exact:true}).fill(credentials.password)
      await reader.getByRole('button', {name:'登录', exact:true}).click()
      await openSidebar(reader)
      await reader.getByRole('link', {name:'当前库名', exact:true}).waitFor()
    } finally {
      const finished = reader.waitForEvent('requestfinished', {predicate:r => r.url() === libraryURL && r.method() === 'PATCH'})
      releaseRename()
      await finished
    }
    await reader.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
    assert(await reader.getByRole('link', {name:'当前库名', exact:true}).isVisible(), '上一账号的改名响应覆盖了当前书库')
    let pollingRequests = 0
    reader.on('request', req => { if (req.url().startsWith(base + '/api/tasks/status?jobId=')) pollingRequests++ })
    const taskDelivered = reader.waitForResponse(r => r.url().startsWith(base + '/api/tasks/status?jobId='))
    releaseTask()
    await taskDelivered
    // Cover the one-second backoff after a failed scan poll.
    await delay(1250)
    assert.equal(pollingRequests, 0, '管理员扫描不应在读者账号中重试')
    assert.equal(await reader.getByRole('status').filter({hasText:/扫描/}).count(), 0, '旧会话的扫描提示出现在读者页面')
    await verifyAddedLibrary(admin, reader, base, temp, async () => { await stop(); await start() })

  } finally {
    await browser?.close()
    try {
      await stop()
    } finally {
      fs.rmSync(temp, {recursive: true, force: true})
    }
  }
}

verify().catch(error => { console.error(error); process.exitCode = 1 })
