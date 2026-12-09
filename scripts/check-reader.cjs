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

// Delay one real render long enough to observe whether leaving the view stops it.
function preparePdf(temp) {
  const real = execFileSync('which', ['pdftoppm'], {encoding: 'utf8'}).trim()
  const bin = path.join(temp, 'bin')
  fs.mkdirSync(bin)
  fs.copyFileSync(path.join(root, 'internal/archive/testdata/colors.pdf'),
    path.join(temp, '.local/library/Colors.pdf'))
  fs.writeFileSync(path.join(bin, 'pdftoppm'), `#!/bin/sh
if [ "$2" = 2 ] && [ -f "$MG_DELAY_RENDER" ]; then
  echo $$ > "$MG_RENDER_PID"
  exec sleep 30
fi
exec "$MG_PDFTOPPM" "$@"
`, {mode: 0o755})
  return {...process.env, PATH: bin + path.delimiter + process.env.PATH,
    MG_PDFTOPPM: real, MG_DELAY_RENDER: path.join(temp, 'delay'), MG_RENDER_PID: path.join(temp, 'pid')}
}

async function checkCancellation(env, start, leave) {
  fs.rmSync(env.MG_RENDER_PID, {force: true})
  fs.writeFileSync(env.MG_DELAY_RENDER, '')
  await start()
  let pid
  for (let attempt = 0; attempt < 200 && !pid; attempt++) {
    await delay(25)
    if (fs.existsSync(env.MG_RENDER_PID)) pid = Number(fs.readFileSync(env.MG_RENDER_PID, 'utf8'))
  }
  assert(pid > 0, 'PDF 第 2 页未开始渲染')
  fs.unlinkSync(env.MG_DELAY_RENDER)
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

async function verifySkippedPage(page, base) {
  await page.goto(base + '/#/library')
  await page.locator('.volume-card .card').filter({hasText:'Moon Atlas'}).click()
  const detail = page.url()
  const progress = base + '/api/books/' + new URL(detail).hash.split('/').pop() + '/progress'
  assert((await page.request.delete(progress)).ok())
  await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
  await page.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
  let release
  const gate = new Promise(resolve => { release = resolve })
  const pattern = '**/pages/2?*'
  await page.route(pattern, async route => {
    await gate
    await route.continue()
  })
  try {
    const requested = page.waitForRequest(r => new URL(r.url()).pathname.endsWith('/pages/2'))
    await page.keyboard.press('ArrowRight')
    await requested
    await page.getByRole('status').filter({hasText:'正在加载第 2 页'}).waitFor({timeout:2000})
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
    if (request.url().startsWith(progress.replace(/progress$/, 'pages/')) ||
        (request.url() === resumeURL && request.method() === 'PUT')) {
      prematureRequests.push(request.url())
    }
  }
  page.on('request', observeResume)
  await page.getByRole('link', {name:'继续阅读', exact:true}).click()
  try {
    await page.getByRole('status').filter({hasText:'正在读取阅读进度'}).waitFor({timeout:2000})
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
  await page.getByRole('button', {name:'重新加载本页'}).click()
  await page.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
  assert((await restored).ok())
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

async function verifyBatchFilters(page, base) {
  await page.goto(base + '/#/library?filters=open&state=unread')
  const cards = page.locator('.volume-card')
  await cards.first().waitFor()
  const chosen = []
  for (const card of (await cards.all()).slice(0, 2)) {
    chosen.push(await card.locator('.card').getAttribute('href'))
    await card.getByRole('checkbox').check()
  }
  assert.equal(chosen.length, 2)
  const failedId = chosen[1].split('/').pop()
  await page.route('**/api/books/' + failedId + '/progress', route => route.fulfill({status:503}), {times:1})
  const mark = page.getByRole('button', {name:'标记已读', exact:true})
  await mark.click()
  await page.getByText('已保存 1 卷，剩余 1 卷可重试', {exact:true}).waitFor()
  const remaining = cards.filter({has:page.locator('a[href="' + chosen[1] + '"]')})
  await remaining.waitFor()
  assert(await remaining.getByRole('checkbox').isChecked())
  await cards.locator('a[href="' + chosen[0] + '"]').waitFor({state:'detached'})
  await mark.click()
  await page.getByText('已将 1 卷标记为已读', {exact:true}).waitFor()
  await remaining.waitFor({state:'detached'})
  await page.getByRole('checkbox', {name:'已读', exact:true}).check()
  await page.getByRole('checkbox', {name:'未读', exact:true}).uncheck()
  await page.waitForURL(url => url.hash.includes('state=read') && !url.hash.includes('state=unread'))
  await page.locator('.grid.shelf-ready').waitFor()
  for (const href of chosen) await cards.locator('a[href="' + href + '"]').waitFor()
  console.log('通过：未读书架批量保存部分失败后保留失败卷，重试后两卷均出现在已读筛选。')
}

async function verifySeriesMark(page, base) {
  await page.goto(base + '/#/library')
  await page.locator('.volume-card .card').filter({hasText:'Moon Atlas'}).click()
  await page.getByRole('link', {name:'← 系列'}).click()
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
    const started = page.waitForRequest(r => r.method() === 'PUT' && r.url().includes('/api/series/reading?'))
    await page.getByRole('button', {name:'全系列标记已读'}).click()
    await started
    await page.locator('.volume-card .card').first().click()
    await page.locator('.book-detail h1').waitFor()
    const stale = page.getByRole('button', {name:'标记已读', exact:true})
    assert.equal(await stale.waitFor({timeout:300}).then(() => true, () => false), false)
    release()
    await page.getByRole('button', {name:'标记未读', exact:true}).waitFor()
  } finally {
    release()
    await page.unroute(pattern)
  }
  await page.getByRole('link', {name:'← 系列'}).click()
  await page.getByText('全系列已读完', {exact:true}).waitFor()
  await page.route(pattern, route => route.request().method() === 'GET'
    ? route.fulfill({status:503}) : route.continue())
  await page.getByRole('button', {name:'全系列标记未读'}).click()
  const error = page.getByRole('alert').filter({hasText:'无法加载系列进度'})
  await error.waitFor()
  assert.equal(await page.getByText('全系列已读完', {exact:true}).count(), 0)
  await page.unroute(pattern)
  await error.getByRole('button', {name:'重试'}).click()
  await page.getByRole('link', {name:'开始阅读', exact:true}).waitFor()
}

async function startDelayedScan(page) {
  await page.evaluate(() => {
    const fetch = window.fetch.bind(window)
    const gate = new Promise(resolve => { window.releaseBookScan = resolve })
    window.fetch = async (...args) => {
      if (args[0] === '/api/library/scan') await gate
      return fetch(...args)
    }
  })
  await page.getByRole('button', {name:'导航菜单'}).click()
  await page.getByLabel('主导航').getByRole('button', {name:'扫描全部书库'}).click()
  return () => page.evaluate(() => window.releaseBookScan())
}

async function verifyPdf(page, base, env, temp) {
  await page.goto(base + '/#/library')
  await page.locator('.volume-card .card').filter({hasText: 'Colors'}).click()
  const detail = page.url()
  const bookID = new URL(detail).hash.split('/').pop()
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
    const loading = page.getByRole('status').filter({hasText: '正在加载第 2 页'})
    await loading.waitFor({timeout: 2000})
    assert.equal(await savedPage(), 1)
    await page.keyboard.press('ArrowLeft')
    await first.evaluate(img => img.decode())
    assert.equal(await loading.count(), 0)
  })
  await page.route(url => url.pathname === '/api/books/' + bookID + '/pages/2',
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
  await page.getByText('管理卷册', {exact: true}).click()
  const choose = page.getByRole('button', {name: '选择封面'})
  const preview = page.getByAltText('所选页面预览')
  const number = page.getByLabel('封面页码')
  const save = page.getByRole('button', {name: '保存封面'})
  await choose.press('Enter')
  assert(await number.evaluate(input => input === document.activeElement), '打开封面编辑器后焦点应在页码输入框')
  await preview.evaluate(img => img.decode())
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
    const status = page.getByRole('status').filter({hasText:'正在加载第 2 页'})
    await status.waitFor({timeout:2000})
    const colors = await status.evaluate(el => [getComputedStyle(el).color,
      getComputedStyle(el.closest('.reader-stage')).backgroundColor])
    assert.deepEqual(colors, ['rgb(33, 33, 33)', 'rgb(255, 255, 255)'])
  } finally {
    releaseChapter()
  }
  await page.getByText('The end.', {exact: true}).waitFor()
  const retry = page.getByRole('button', {name: /重新加载插图/})
  await retry.click({timeout: 2500})
  await page.getByAltText('Blue panel', {exact: true}).evaluate(img => img.decode())
  assert(await page.getByText('The end.', {exact: true}).isVisible())
  await page.keyboard.press('Escape')
  await page.getByRole('button', {name:'目录', exact:true}).click()
  await page.getByRole('button', {name:'Crossing at night'}).waitFor()
  const contents = page.getByRole('region', {name:'章节目录'})
  await contents.getByRole('button').last().focus()
  await page.keyboard.press('Tab')
  assert(await contents.isVisible())
  assert(await contents.evaluate(panel => !panel.contains(document.activeElement)))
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
            data = data.replace(b"<p>The end.</p>", b"<p>Night</p>" * 40 + b'<p id="dawn">A new ending.</p>' + b"<p>Morning</p>" * 40)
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
  await page.goto(base + '/#/readlists')
  await page.getByLabel('列表名称').fill('稍后查看')
  let resume, markStored
  const hold = new Promise(resolve => { resume = resolve })
  const stored = new Promise(resolve => { markStored = resolve })
  await page.route('**/api/readlists', async route => {
    const response = await route.fetch()
    markStored(response.ok())
    await hold
    await route.fulfill({response})
  }, {times:1})
  await page.getByRole('button', {name:'创建列表'}).click()
  assert(await stored)
  const finished = page.waitForResponse(r => r.request().method()==='POST' && r.url().endsWith('/api/readlists'))
  try {
    await page.evaluate(() => { location.hash = '/library' })
    await page.locator('.volume-card').first().waitFor()
  } finally { resume() }
  await finished
  await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
  assert.equal(new URL(page.url()).hash, '#/library', '书单保存完成后应保留当前页面')
  await page.goto(base + '/#/readlists')
  await page.getByRole('link', {name:'稍后查看 · 0 本书'}).waitFor()
  const listName = '周末阅读'.repeat(12)
  const response = await page.request.post(base + '/api/readlists', {
    data: {name: '待改名书单', books: []}
  })
  assert(response.ok())
  const list = await response.json()
  await page.goto(base + '/#/readlists/' + list.id)
  await page.getByRole('button', {name:'重命名'}).click()
  const renameField = page.getByLabel('新书单名称')
  await renameField.fill(listName)
  const saveName = page.getByRole('button', {name:'保存名称'})
  await page.route('**/api/readlists/' + list.id + '?revision=*',
    route => route.fulfill({status:503, body:'书单保存暂时不可用'}), {times:1})
  await saveName.click()
  await page.getByRole('status').filter({hasText:'书单保存暂时不可用'}).waitFor()
  await page.waitForLoadState('networkidle')
  assert(await renameField.isVisible(), '改名失败后应保留输入框')
  assert.equal(await renameField.inputValue(), listName)
  await saveName.click()
  await page.getByRole('heading', {name:listName, exact:true}).waitFor()
  const picker = page.getByLabel('卷册', {exact:true})
  const ids = []
  for (const [title, label] of [['Moon Atlas', '星图选集 · Moon Atlas'], ['Fern Valley', 'Fern Valley']]) {
    const [id] = await picker.selectOption({label}, {timeout:3000})
    ids.push(id)
    await page.getByRole('button', {name:'添加卷册'}).click()
    await picker.getByRole('option', {name:label, exact:true}).waitFor({state:'detached'})
    await page.locator('ol.lists').getByRole('link', {name:title, exact:true}).waitFor()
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
  const settings = page.getByRole('button', {name:'阅读设置'})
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
  await page.keyboard.press('f')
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
    ['c','scale','width'], ['c','scale','original']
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
  await page.reload()
  const resumed = page.getByAltText('第 2 页', {exact:true})
  await resumed.evaluate(image => image.decode())
  try {
    await page.keyboard.press('ArrowRight')
    assert(await resumed.isVisible(), '读取方向设置期间页码发生变化')
  } finally {
    const preferences = page.waitForResponse(r => r.url().endsWith('/api/me/reader-preferences'))
    releasePreferences()
    await preferences
  }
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
    await touch.send('Emulation.setPageScaleFactor', {pageScaleFactor:1})
    await dispatch('touchStart', [{x:240,y:240}])
    await dispatch('touchMove', [{x:180,y:240}])
    await dispatch('touchMove', [{x:80,y:240}])
    await dispatch('touchEnd', [])
    await page.getByAltText('第 2 页', {exact:true}).evaluate(image => image.decode(), null, {timeout:2000})
  } finally {
    await touch.send('Emulation.setTouchEmulationEnabled', {enabled:false})
    await touch.detach()
  }
  await back.click()
  await page.setViewportSize({width:1280, height:720})
  assert(page.url().endsWith('/readlists/' + list.id))
  console.log('通过：书单导航失败后可原位重试，按书单顺序跨卷并返回。')
}

async function verifyDashboardRename(page, base) {
  await page.goto(base + '/#/')
  const recent = page.locator('[data-home-row="最近添加的书籍"]')
  await recent.getByRole('link', {name:'Fern Valley', exact:true}).click()
  await saveTitleWhileLeaving(page, '林谷手记', async () => {
    await page.goBack()
    await page.getByRole('heading', {name:'主页', exact:true}).waitFor()
  })
  await recent.getByRole('link', {name:/林谷手记/}).waitFor({timeout:2500})

  const books = await (await page.request.get(base + '/api/books')).json()
  const ids = ['Moon Atlas', '林谷手记'].map(title => books.find(book => book.title === title).id)
  const list = await page.request.post(base + '/api/readlists', {data:{name:'改名验收', books:ids}})
  assert(list.ok())
  const path = '/readlists/' + (await list.json()).id
  await recent.getByRole('link', {name:/林谷手记/}).click()
  await saveTitleWhileLeaving(page, '林谷新版', async () => {
    await page.evaluate(path => { location.hash = path }, path)
    await page.getByRole('heading', {name:'改名验收'}).waitFor()
  })
  const members = page.locator('ol.lists a')
  await members.filter({hasText:'林谷新版'}).waitFor({timeout:2500})
  assert.deepEqual(await members.allTextContents(), ['Moon Atlas', '林谷新版'])
}

async function saveTitleWhileLeaving(page, newTitle, leave) {
  await page.getByText('管理卷册', {exact:true}).click()
  const editor = page.getByRole('button', {name:'编辑元数据'})
  const titleOverride = page.getByLabel('手工设置书名')
  await editor.press('Enter')
  assert(await titleOverride.evaluate(input => input === document.activeElement), '打开元数据编辑器后应聚焦首个字段')
  await page.locator('.metadata-form').getByRole('button', {name:'取消', exact:true}).click()
  assert(await editor.evaluate(button => button === document.activeElement), '取消元数据编辑后应恢复焦点')
  await editor.press('Enter')
  await titleOverride.check()
  await page.getByRole('textbox', {name:'书名', exact:true}).fill(newTitle)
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
  const books = await (await page.request.get(base + '/api/books')).json()
  const book = books.find(item => item.title === 'Moon Atlas')
  assert((await page.request.put(base + '/api/books/' + book.id + '/progress?location=true',
    {data:{page:2, block:0}})).ok())
  await page.goto(base + '/#/')
  const ongoing = page.locator('[data-home-row="继续阅读"]').getByRole('link', {name:/Moon Atlas/})
  await ongoing.click()
  await page.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
  const saved = page.waitForResponse(r => r.request().method() === 'PUT' &&
    r.url().includes('/progress') && r.request().postDataJSON().page === 10)
  await page.keyboard.press('End')
  await page.getByAltText('第 10 页', {exact:true}).evaluate(img => img.decode())
  assert((await saved).ok())
  await page.goBack()
  const recent = page.locator('[data-home-row="最近阅读的书籍"]').getByRole('link', {name:/Moon Atlas/})
  await recent.getByText('已读完', {exact:true}).waitFor()
  assert.equal(await ongoing.count(), 0)
}

async function verifyReaderConnection(page, base, email, temp) {
  await page.setViewportSize({width:320, height:568})
  await page.goto(base + '/#/library')
  const menuButton = page.getByRole('button', {name:'导航菜单'})
  const menu = page.getByRole('navigation', {name:'主导航'})
  await menuButton.click()
  await page.route('**/api/me/api-keys', route => route.fulfill({status:503}), {times:1})
  await menu.getByRole('link', {name:'API 密钥'}).click()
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
  await page.getByText('连接阅读器', {exact:true}).click()
  const feed = await page.locator('.connection a').getAttribute('href')
  assert.equal(feed, base + '/opds/v2/catalog')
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
  const catalog = await fetch(feed, {headers})
  assert.equal(catalog.status, 200)
  const library = (await catalog.json()).navigation.find(link => /^\/opds\/v2\/libraries\/\d+$/.test(link.href))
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
    const resume = webReader.locator('[data-home-row="继续阅读"]').getByRole('link', {name:/Amber Coast/})
    assert.match(await resume.innerText(), /第 2 页/)
    await resume.click()
    await webReader.getByAltText('第 2 页', {exact:true}).evaluate(img => img.decode())
    const saved = webReader.waitForResponse(response => response.url().includes('/progress?location=true') &&
      response.request().method() === 'PUT' && response.request().postDataJSON().page === 1)
    await webReader.keyboard.press('Home')
    await webReader.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
    assert((await saved).ok())
    const pulled = await (await fetch(sync + '/' + document, {headers:deviceHeaders})).json()
    assert.equal(pulled.progress, '1')
    assert.equal(pulled.device, 'MangaGopher')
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
  const warning = page.locator('.scan-job').filter({hasText:name}).first()
  await warning.getByText('部分文件失败', {exact:true}).waitFor()
  await warning.getByText(/检查 2 个目录/).waitFor({timeout:2000})
  await warning.getByText('（尚无索引 1）', {exact:true}).waitFor()
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  const latest = page.locator('.scan-job').first()
  await latest.getByText(/打开 0 个归档/).waitFor()
  await latest.getByText('部分文件失败', {exact:true}).waitFor()
  assert((await latest.innerText()).includes(name))
  await warning.getByRole('button', {name:'重新扫描全部书库'}).click()
  await page.locator('.scan-job').first().getByText('（重试解析 1）', {exact:true}).waitFor()
  fs.copyFileSync(path.join(temp, '.local/library/Fern Valley.cbz'), file)
  await warning.getByRole('button', {name:'重新扫描全部书库'}).click()
  await page.locator('.scan-job').first().getByText('已完成', {exact:true}).waitFor()
  const books = await (await page.request.get(base + '/api/books')).json()
  const repaired = books.find(book => book.source === name)
  assert.equal(repaired?.pages, 4)
  await page.goto(base + '/#/book/' + repaired.id + '/read')
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  await page.goto(base + '/#/tasks')
  fs.copyFileSync(path.join(temp, '.local/library/Amber Coast.cbz'), file)
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await page.locator('.scan-job').first().getByText('（文件变化 1）', {exact:true}).waitFor()
  const updated = await (await page.request.get(base + '/api/books')).json()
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
    const visible = [...range.getClientRects()].filter(r => r.top >= bounds.top - 1 && r.top < bounds.bottom)
    return new Set(visible.map(rect => rect.top)).size
  })
  assert.equal(lines, 2, '手机书卡长标题占用 ' + lines + ' 行')
  const search = page.getByLabel('搜索书库')
  await search.fill(replacement.title)
  await search.press('Enter')
  const resultTitle = page.locator('[data-results="/api/shelf"] strong').filter({hasText:replacement.title})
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
    response.url().endsWith('/api/library/scan'))
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  const job = await (await nextJob).json()
  const finished = page.locator('.scan-job').filter({has:page.getByRole('heading', {name:'书库扫描 #' + job.id, exact:true})})
  await finished.getByText('已完成', {exact:true}).waitFor()
  await page.goto(base + '/#/history')
  const historyEntry = page.getByRole('link').filter({hasText:replacement.title})
  await historyEntry.getByText('已读完 · 4 页', {exact:true}).waitFor()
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

async function verifyOPDSCollectionPages(admin, reader, base, temp, primary, secondLibrary) {
  const libraryRoot = path.join(temp, '.local/library')
  const before = await (await admin.request.get(base + '/api/books')).json()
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
    if (request.method() === 'POST' && request.url() === base + '/api/library/scan') starts++
  }
  admin.on('request', countStarts)
  await admin.route('**/api/tasks', route => route.fulfill({status:503}), {times:1})
  await admin.getByRole('button', {name:'扫描全部书库', exact:true}).click()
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
  for (const path of ['/opds/v2/libraries/' + primary.libraryId, '/opds/v2/search/groups', '/opds/v2/collections/' + collection.id]) {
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
  assert.deepEqual(volumes.publications.map(book => book.metadata.title), ordered)
  const seriesPath = '/library/' + primary.libraryId + '/series/' + encodeURIComponent(second.navigation[0].title)
  await reader.goto(base + '/#' + seriesPath)
  const cards = reader.locator('.volume-card .card')
  await cards.nth(2).waitFor()
  assert.deepEqual(await cards.locator('strong').allTextContents(), ordered)
  await cards.first().click()
  for (const title of ordered.slice(1)) {
    await reader.getByRole('link', {name:/下一卷/}).click()
    await reader.getByRole('heading', {name:title, exact:true}).waitFor()
  }
  await admin.goto(base + '/#/collections')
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
  const primary = (await (await page.request.get(base + '/api/books')).json())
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
    ['/#/search?q=' + keyword, '[data-results="/api/shelf"] .card']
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
  await page.getByLabel('书库名称', {exact:true}).fill('第二书库')
  await page.getByLabel('服务器上的绝对目录').fill(directory)
  await page.route('**/api/libraries', route => route.fulfill({status:503, body:''}), {times:1})
  await page.getByRole('button', {name:'添加并扫描'}).click()
  await page.getByRole('alert').filter({hasText:'无法添加书库'}).waitFor({timeout:2000})
  assert.equal(await page.getByLabel('书库名称', {exact:true}).inputValue(), '第二书库')
  assert.equal(await page.getByLabel('服务器上的绝对目录').inputValue(), directory)
  await page.getByRole('button', {name:'添加并扫描'}).click()
  await page.getByRole('heading', {name:'第二书库', exact:true}).waitFor()
  const card = page.locator('.volume-card .card')
  await card.first().waitFor()
  assert.equal(await card.count(), 1)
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
  await page.goto(base + '/#/collections')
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
  const links = page.getByRole('link', {name:new RegExp(primary.series)})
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
  const readerLinks = reader.getByRole('link', {name:new RegExp(primary.series)})
  await readerLinks.first().waitFor()
  assert.equal(await readerLinks.count(), 1)
  const {user} = await (await reader.request.get(base + '/api/session')).json()
  const sources = await (await page.request.get(base + '/api/libraries')).json()
  const secondLibrary = sources.find(source => source.name === '第二书库')
  await verifyOPDSCollectionPages(page, reader, base, temp, primary, secondLibrary)
  const grant = await page.request.put(base + '/api/readers/' + user.id + '/libraries/' + secondLibrary.id, {data:true})
  assert(grant.ok())
  await reader.goto(base + '/' + collectionPath)
  await readerLinks.nth(1).waitFor()
  const countBefore = (await (await page.request.get(base + '/api/books')).json()).length
  const secondBooks = await (await reader.request.get(base + '/api/books')).json()
  const offlineBook = secondBooks.find(book => book.libraryId === secondLibrary.id)
  const orderedBooks = [offlineBook.id, primary.id]
  const listResponse = await page.request.post(base + '/api/readlists', {data:{name:'跨库续读', books:orderedBooks}})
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
    const warning = page.locator('.scan-job').filter({hasText:'第二书库：扫描失败，保留 1 卷已有书目'})
    await warning.getByText('部分文件失败', {exact:true}).waitFor()
    await restart()
    const restoredBooks = await reader.request.get(base + '/api/books')
    assert(restoredBooks.ok())
    assert((await restoredBooks.json()).some(book => book.id === offlineBook.id), '离线重启应保留读者可见的原卷')
    await checkListOrder()
    await page.goto(base + '/#/tasks')
    await reader.goto(base + '/#/book/' + offlineBook.id + '/read')
    await reader.getByRole('alert').filter({hasText:'无法读取第 2 页'}).waitFor()
    assert.equal((await (await reader.request.get(savedPosition)).json()).page, 2)
  } finally {
    fs.renameSync(offlineDirectory, directory)
  }
  const retry = page.locator('.scan-job').filter({hasText:'第二书库：扫描失败'}).first().getByRole('button', {name:'重新扫描全部书库'})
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
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await page.getByRole('status').filter({hasText:'扫描完成，书库中有 ' + (countBefore - 1) + ' 本书'}).waitFor()
  await reader.reload()
  await readerLinks.first().waitFor()
  assert.equal(await readerLinks.count(), 1)
  assert((await readerLinks.first().getAttribute('href')).includes('/library/' + primary.libraryId + '/series/'))
  await page.goto(base + '/' + collectionPath)
  await page.getByRole('button', {name:'编辑合集'}).click()
  await page.getByText('已选系列', {exact:true}).click()
  const removedMember = page.locator('details p').filter({hasText:'第二书库'})
  await removedMember.getByRole('button', {name:'移出'}).click()
  await page.getByRole('button', {name:'保存合集'}).click()
  await page.getByRole('heading', {name:'跨库新版'}).waitFor()
  assert.equal(await links.count(), 1)
  await links.first().click()
  await page.getByRole('heading', {name:primary.series, exact:true}).waitFor()

  fs.rmdirSync(directory)
  fs.renameSync(offlineDirectory, directory)
  await page.goto(base + '/#/library')
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await page.getByRole('status').filter({hasText:'扫描完成，书库中有 ' + countBefore + ' 本书'}).waitFor()
  await checkListOrder()
  await reader.goto(listURL)
  await reader.locator('ol.lists a').first().click()
  await reader.getByAltText('第 4 页', {exact:true}).evaluate(image => image.decode())

}

async function verifyPagedShelfReturn(page, base, temp) {
  const folder = path.join(temp, '.local/library/分页验收')
  fs.mkdirSync(folder)
  for (let i = 1; i <= 80; i++) {
    fs.copyFileSync(path.join(temp, '.local/library/Fern Valley.cbz'),
      path.join(folder, '分页样书' + String(i).padStart(2, '0') + '.cbz'))
  }
  const previousBooks = await (await page.request.get(base + '/api/books')).json()
  await page.goto(base + '/#/library')
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await page.getByRole('status').filter({hasText:'扫描完成，书库中有 ' + (previousBooks.length + 80) + ' 本书'}).waitFor()
  await page.setViewportSize({width:375, height:640})
  const books = await (await page.request.get(base + '/api/books')).json()
  const sample = books.find(book => book.title === '分页样书01')
  const orderedVolumes = books.filter(book => book.series === sample.series && book.libraryId === sample.libraryId)
    .sort((a, b) => a.title.localeCompare(b.title))
  assert.equal(orderedVolumes.length, 80)
  let feedURL = '/opds/v2/libraries/' + sample.libraryId + '/series/' + encodeURIComponent(sample.series)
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
    await page.goto(base + '/#/library/1?q=分页样书')
    const images = page.locator('.volume-card img')
    await page.locator('.volume-card:first-child img[src]').evaluate(image => image.decode())
    await page.waitForLoadState('networkidle')
    assert.equal(await images.count(), 24)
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
  await page.goto(base + '/#/library/1?q=分页样书&sort=title-desc&page=99')
  await page.getByText('第 4 / 4 页', {exact:true}).waitFor()
  const lastPageTitles = page.locator('.volume-card strong')
  assert.deepEqual(await lastPageTitles.allTextContents(),
    Array.from({length:8}, (_, i) => '分页样书0' + (8-i)))
  assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('page'), '4')
  await page.goto(base + '/#/browse-series/1?q=分页验收&page=99')
  await page.locator('.shelf-ready .card').getByText('80 卷', {exact:true}).waitFor()
  assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('page'), '1')
  const tags = Array.from({length:32}, (_, i) => '分页标签' + String(i + 1).padStart(2, '0'))
  assert((await page.request.patch(base + '/api/books/' + sample.id + '/tags', {data:{add:tags}})).ok())
  await page.goto(base + '/#/library?q=分页样书&filters=open&state=unread&sort=title-desc&excludeTag=已整理')
  await page.getByRole('button', {name:'更多标签'}).click()
  const expandedTag = page.getByLabel('分页标签32', {exact:true})
  await expandedTag.waitFor()
  for (let number = 2; number <= 4; number++) {
    await page.getByRole('link', {name:'下一页', exact:true}).click()
    await page.getByText('第 ' + number + ' / 4 页', {exact:true}).waitFor()
  }
  const last = page.locator('.card').filter({hasText:'分页样书01'})
  await last.scrollIntoViewIfNeeded()
  const position = await last.boundingBox()
  const scroll = await page.evaluate(() => window.scrollY)
  assert(scroll > 640)
  await last.focus()
  await last.press('Enter')
  await page.getByRole('heading', {name:'分页样书01', exact:true}).waitFor()
  const detailURL = page.url()
  const pageRequests = []
  const observe = request => {
    if (new URL(request.url()).pathname === '/api/shelf') pageRequests.push(request.url())
  }
  page.on('request', observe)
  await page.goBack()
  await page.locator('.shelf-ready').waitFor({state:'attached'})
  assert(await expandedTag.isVisible(), '分页后返回书架应恢复展开的标签')
  await page.waitForFunction(y => Math.abs(window.scrollY - y) <= 1, scroll, {timeout:3000})
  assert(Math.abs((await last.boundingBox()).y - position.y) <= 1)
  assert(await last.evaluate(link => link === document.activeElement), '返回后应从刚打开的书卡继续键盘浏览')
  assert(await page.getByLabel('未读', {exact:true}).isChecked())
  assert.equal(await page.getByLabel('排序', {exact:true}).inputValue(), 'title-desc')
  page.off('request', observe)
  assert.deepEqual(pageRequests, [])
  await page.goForward()
  await page.getByRole('heading', {name:'分页样书01', exact:true}).waitFor()
  assert.equal(page.url(), detailURL)
  await page.route('**/api/books/' + sample.id + '/progress', route => route.fulfill({status:503}), {times:1})
  await page.getByRole('button', {name:'标记已读', exact:true}).click()
  await page.getByRole('alert').getByRole('button', {name:'重试保存'}).click({timeout:2500})
  await page.getByRole('button', {name:'标记未读', exact:true}).waitFor()
  await page.goBack()
  await page.getByText('79 本书', {exact:true}).waitFor()
  assert.equal(await last.count(), 0)
  await page.goForward()
  await page.getByRole('button', {name:'标记未读', exact:true}).click()
  await page.getByRole('button', {name:'标记已读', exact:true}).waitFor()
  await page.goBack()
  await page.getByText('80 本书', {exact:true}).waitFor()
  await last.click()
  assert((await page.request.patch(base + '/api/books/' + sample.id + '/tags', {data:{add:['已整理']}})).ok())
  await page.goBack()
  await page.getByText('79 本书', {exact:true}).waitFor()
  assert.equal(await last.count(), 0)
  const longTag = 'UnbrokenTag'.repeat(9)
  assert((await page.request.patch(base + '/api/books/' + sample.id + '/tags', {data:{add:[longTag]}})).ok())
  await page.getByLabel('搜索标签').fill(longTag)
  const exclude = page.getByRole('button', {name:'排除 ' + longTag, exact:true})
  await exclude.waitFor()
  assert(await exclude.evaluate(button => button.getBoundingClientRect().right <= innerWidth),
    '长标签把排除按钮推到手机视口之外')
  await page.getByRole('button', {name:'清除筛选'}).click()
  await page.getByLabel('搜索标签').fill(longTag)
  await page.getByLabel(longTag, {exact:true}).check()
  await page.getByText('1 本书', {exact:true}).waitFor({timeout:3000})
  assert(await last.isVisible())
  await exclude.click()
  await page.getByText('79 本书', {exact:true}).waitFor({timeout:3000})
  assert.equal(await last.count(), 0)
  const historyBooks = books.filter(book => book.title.startsWith('分页样书')).slice(0, 24)
  for (const book of historyBooks) {
    assert((await page.request.put(base + '/api/books/' + book.id + '/progress', {data:2})).ok())
  }
  let coverRequests = 0
  await page.route('**/cover?*', route => {
    coverRequests++
    return route.continue()
  })
  await page.goto(base + '/#/history')
  const covers = page.locator('.history img')
  await page.locator('.history li:first-child img[src]').evaluate(image => image.decode())
  await page.waitForLoadState('networkidle')
  assert.equal(await covers.count(), 24)
  console.log('阅读历史首屏封面请求数：' + coverRequests)
  assert(coverRequests > 0 && coverRequests <= 12, '阅读历史首屏请求了整页的 ' + coverRequests + ' 张封面')
  await covers.last().scrollIntoViewIfNeeded()
  await page.locator('.history li:last-child img[src]').evaluate(image => image.decode())
  const lastMember = books.find(book => book.title.startsWith('分页样书') && !historyBooks.includes(book))
  const response = await page.request.post(base + '/api/readlists', {
    data:{name:'手机封面验收', books:[...historyBooks, lastMember].map(book => book.id)}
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
  const candidatePicker = page.getByLabel('卷册', {exact:true})
  await page.getByRole('button', {name:'下一页候选'}).click()
  await candidateSearch.fill('不存在的候选卷')
  await candidatePicker.getByRole('option', {name:'未找到卷册'}).waitFor({state:'attached', timeout:2500})
  assert(await candidatePicker.isDisabled())
  assert(await page.getByRole('button', {name:'添加卷册'}).isDisabled())
  await candidateSearch.fill('分页样书')
  await page.waitForFunction(() => document.querySelector('#readlist-volume')?.options.length > 1)
  await candidatePicker.selectOption({index:1})
  assert(await page.getByRole('button', {name:'添加卷册'}).isEnabled())
  await finalEntry.scrollIntoViewIfNeeded()
  await finalEntry.locator('img[src]').evaluate(image => image.decode())
  await finalEntry.getByRole('link').click()
  await page.getByAltText('第 2 页', {exact:true}).evaluate(image => image.decode())
  assert(page.url().includes('/book/' + historyBooks.at(-1).id + '/read'))
  await page.keyboard.press('Escape')
  const returnToList = page.getByRole('link', {name:'← 手机封面验收'})
  await returnToList.click()
  await page.waitForFunction(() => document.querySelector('#readlist-volume')?.options.length > 1)
  const [chosenCandidate] = await candidatePicker.selectOption({index:1})
  await page.route('**/members?page=2', route => route.fulfill({status:503}), {times:1})
  await page.getByRole('button', {name:'下一页成员'}).click()
  const memberError = page.locator('p').filter({hasText:'无法读取书单成员'})
  await memberError.waitFor()
  assert.equal(await page.locator('ol.lists li').count(), 0)
  await memberError.getByRole('button', {name:'重试'}).click()
  await page.locator('ol.lists li').first().waitFor()
  assert.equal(await candidatePicker.inputValue(), chosenCandidate, '重试成员分页后应保留待添加的卷册')
  const lastMemberLink = page.locator('ol.lists').getByRole('link', {name:lastMember.title, exact:true})
  await lastMemberLink.click()
  await page.getByAltText('第 1 页', {exact:true}).evaluate(image => image.decode())
  await page.keyboard.press('Escape')
  await returnToList.click()
  await lastMemberLink.waitFor()
  assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('page'), '2')
  assert.equal(await page.locator('ol.lists li').count(), 1)

  await page.goto(detailURL)
  await page.getByRole('button', {name:'选择卷册'}).click()
  const picker = page.getByRole('region', {name:'系列卷册'})
  const range = picker.getByLabel('卷册范围')
  await range.focus()
  await page.keyboard.press('ArrowDown')
  const volume25 = picker.getByRole('link', {name:'分页样书25', exact:true})
  await volume25.waitFor()
  assert(await range.evaluate(select => document.activeElement === select), '切换卷册范围后应保留键盘焦点')
  const previousRange = picker.getByRole('button', {name:'上一页', exact:true})
  await previousRange.focus()
  await page.keyboard.press('Enter')
  await picker.getByRole('link', {name:'分页样书01', exact:true}).waitFor()
  assert(await range.evaluate(select => document.activeElement === select), '到达首个卷册范围后应能继续用键盘翻页')
  await page.keyboard.press('ArrowDown')
  await volume25.waitFor()
  await volume25.click()
  await page.getByRole('link', {name:/^(继续)?阅读$/}).click()
  await page.keyboard.press('Escape')
  await page.getByRole('link', {name:'阅读上一本'}).click()
  const previousBook = books.find(book => book.title === '分页样书24')
  await page.waitForURL(url => url.hash.endsWith('/book/' + previousBook.id + '/read'))
  await page.goto(base + '/#/search?q=分页样书')
  const matches = page.getByRole('region', {name:'卷册', exact:true})
  const cards = matches.locator('.search-card')
  const next = matches.getByRole('button', {name:'加载更多卷册'})
  await next.waitFor()
  assert.equal(await cards.count(), 24)
  const selected = cards.first().getByRole('checkbox')
  await selected.check()
  await page.route(url => url.pathname === '/api/shelf' && url.searchParams.get('page') === '2',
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
  await page.getByRole('button', {name:'导航菜单'}).click()
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await matches.getByRole('link', {name:/分页样书00/}).waitFor({timeout:5000})
  await cards.nth(47).waitFor({timeout:3000})
  assert(await matches.getByLabel('选择 分页样书01', {exact:true}).isChecked())
  const lastResult = cards.nth(47).getByRole('link')
  await lastResult.focus()
  const resultHref = await lastResult.getAttribute('href')
  await lastResult.press('Enter')
  await page.waitForURL(url => url.hash === resultHref)
  await page.goBack()
  await matches.locator('.search-card').nth(47).waitFor()
  await page.locator('.shelf-ready').waitFor()
  assert(await lastResult.evaluate(link => link === document.activeElement), '后退应恢复第二批搜索结果的键盘焦点')
  await page.goto(base + '/#/library?q=分页样书')
  const retained = page.getByLabel('选择 分页样书01', {exact:true})
  await retained.check()
  await page.getByLabel('选择 分页样书00', {exact:true}).check()
  fs.unlinkSync(path.join(folder,'分页样书00.cbz'))
  await page.getByRole('button', {name:'扫描全部书库', exact:true}).click()
  await page.getByText('80 本书', {exact:true}).waitFor({timeout:5000})
  assert(await retained.isChecked(), '扫描后应保留当前页仍存在卷册的勾选')
  assert(await page.getByText('已选择 1 卷', {exact:true}).isVisible())
  await page.unroute('**/cover?*')
}

async function scanFromShelf(page, label = '扫描全部书库') {
  const started = page.waitForResponse(response => response.request().method() === 'POST' &&
    new URL(response.url()).pathname === '/api/library/scan')
  await page.getByRole('button', {name:label, exact:typeof label === 'string'}).click()
  const response = await started
  assert(response.ok(), '书架应成功启动扫描')
  const job = await response.json()
  assert(Number.isSafeInteger(job.id) && job.id > 0)
  const result = await page.waitForFunction(async id => {
    const tasks = await (await fetch('/api/tasks')).json()
    return tasks.find(task => task.id === id && task.state !== 'running')
  }, job.id, {timeout:10000, polling:100})
  const report = await result.jsonValue()
  await result.dispose()
  assert.equal(report.state, 'done')
  await page.getByRole('status').filter({hasText:'扫描完成'}).waitFor()
  return report
}

async function verify() {
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'mg-reader-'))
  const executable = process.env.MG_CHECK_SERVER ? path.resolve(process.env.MG_CHECK_SERVER) : path.join(temp, 'mangagopher')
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
    fs.copyFileSync(path.join(root, 'internal/archive/testdata/chapters.epub'),
      path.join(temp, '.local/library/Chapter Study.epub'))
    execFileSync('python3', ['-c', `
from zipfile import ZipFile
with ZipFile(".local/library/Chapter Study.epub", "a") as book:
    book.comment = bytes(8192)
`], {cwd:temp})
    const env = preparePdf(temp)
    if (!process.env.MG_CHECK_SERVER) execFileSync('go', ['build', '-o', executable, './cmd/mangagopher'], {cwd: root})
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
    await start()
    browser = await chromium.launch({executablePath: process.env.CHROME_BIN})
    const admin = await browser.newPage()
    await admin.goto(base + '/#/library')
    await admin.getByLabel('邮箱').fill('admin@example.test')
    await admin.getByLabel('密码', {exact: true}).fill('test-reader')
    await admin.getByText('创建并登录').click()
    await admin.locator('.volume-card .card').first().waitFor()
    if (process.argv.includes('--reader-password-reset')) {
      const email = 'reader' + 'a'.repeat(56) + '@example.test'
      const credentials = {email,password:'original-pass'}
      assert((await admin.request.post(base + '/api/users', {data:credentials})).ok())
      await admin.setViewportSize({width:320,height:568})
      await admin.goto(base + '/#/manage/libraries')
      const group = admin.getByRole('group', {name:email, exact:true})
      await group.getByRole('button', {name:'重置读者密码'}).click()
      assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth), '密码表单超出屏幕')
      await group.getByLabel('新密码', {exact:true}).fill('updated-password')
      await group.getByLabel('确认新密码').fill('updated-password')
      await group.getByRole('button', {name:'保存新密码'}).click()
      await admin.getByRole('status').filter({hasText:'读者密码已重置'}).waitFor()
      const device = await browser.newPage()
      assert((await device.request.post(base + '/api/login', {data:{email,password:'updated-password'}})).ok())
      return
    }
    if (process.argv.includes('--reader-switch-pending-resume')) {
      const books = await (await admin.request.get(base + '/api/books')).json()
      const first = books.find(book => book.title === 'Moon Atlas')
      const next = books.find(book => book.title === 'Amber Coast')
      const resumeURL = base + '/api/books/' + first.id + '/progress?location=true'
      let release
      const gate = new Promise(resolve => { release = resolve })
      await admin.route(resumeURL, async route => {
        await gate
        await route.fulfill({json:{page:3, block:0}})
      }, {times:1})
      try {
        const requested = admin.waitForRequest(request => request.url() === resumeURL)
        await admin.evaluate(id => { location.hash = '/book/' + id + '/read' }, first.id)
        await requested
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
    if (process.argv.includes('--reader-spreads')) {
      const books = await (await admin.request.get(base + '/api/books')).json()
      const book = books.find(item => item.title === 'Amber Coast')
      const readerURL = base + '/#/book/' + book.id + '/read'
      await admin.goto(readerURL)
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      await admin.keyboard.press('s')
      const layout = admin.getByRole('combobox', {name:'页面布局'})
      await layout.waitFor({timeout:2500})
      await layout.selectOption({label:'双页（封面单独显示）'})
      await admin.keyboard.press('Escape')
      const saved = admin.waitForResponse(response =>
        response.url().includes('/progress?location=true') &&
        response.request().method() === 'PUT' && response.request().postDataJSON().page === 3)
      await admin.keyboard.press('ArrowRight')
      for (const page of [2,3]) {
        await admin.getByAltText('第 ' + page + ' 页', {exact:true}).evaluate(img => img.decode())
      }
      assert((await saved).ok())
      await admin.reload()
      for (const page of [2,3]) {
        await admin.getByAltText('第 ' + page + ' 页', {exact:true}).evaluate(img => img.decode())
      }
      return
    }
    if (process.argv.includes('--reader-landscape')) {
      const books = await (await admin.request.get(base + '/api/books')).json()
      const book = books.find(item => item.title === 'Moon Atlas')
      const title = '横屏阅读时显示的长书名'.repeat(8)
      assert((await admin.request.patch(base + '/api/books/' + book.id + '/metadata', {data:{title}})).ok())
      await admin.setViewportSize({width:568,height:320})
      await admin.goto(base + '/#/book/' + book.id + '/read')
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      await admin.keyboard.press('Escape')
      await admin.getByRole('button', {name:'阅读设置'}).click()
      const swipe = admin.getByLabel('滑动翻页')
      await swipe.scrollIntoViewIfNeeded()
      const box = await swipe.boundingBox()
      const toolbar = await admin.getByRole('navigation', {name:'阅读工具栏'}).boundingBox()
      assert(toolbar && toolbar.height <= 60, '横屏工具栏应占一行')
      assert(box && box.y >= 0 && box.y + box.height <= 320)
      await swipe.click({timeout:2000})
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
      await login.getByRole('heading', {name:'登录 MangaGopher'}).waitFor()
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
      const books = await (await admin.request.get(base + '/api/books')).json()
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
      await admin.getByText('第 7.5 卷 · 10 页', {exact:true}).waitFor()
      await admin.getByText('已读至第 7 页', {exact:true}).waitFor({timeout:2500})
      await admin.getByRole('link', {name:'继续阅读', exact:true}).click()
      await admin.getByAltText('第 7 页', {exact:true}).evaluate(image => image.decode())
      return
    }
    if (process.argv.includes('--scan-list-navigation')) {
      const books = await (await admin.request.get(base + '/api/books')).json()
      const [current, removed, remaining] = ['Moon Atlas','Fern Valley','Chapter Study']
        .map(title => books.find(book => book.title === title))
      const created = await admin.request.post(base + '/api/readlists', {data:{
        name:'扫描时阅读', books:[current.id,removed.id]
      }})
      assert(created.ok())
      const list = await created.json()
      for (const expected of ['已向书单添加 1 卷', '所选卷册已在书单中']) {
        for (const book of [current, remaining]) {
          await admin.getByRole('checkbox', {name:'选择 ' + book.title, exact:true}).check()
        }
        await admin.getByRole('button', {name:'加入阅读列表'}).click()
        const dialog = admin.getByRole('dialog', {name:'加入阅读列表'})
        await dialog.getByLabel('目标书单').selectOption(String(list.id))
        await dialog.getByRole('button', {name:'确认添加'}).click()
        await admin.getByText(expected, {exact:true}).waitFor({timeout:2500})
      }
      const members = await admin.request.get(base + '/api/readlists/' + list.id + '/members?page=1')
      assert.deepEqual((await members.json()).ids, [current.id,removed.id,remaining.id])
      const summary = await admin.request.get(base + '/api/readlists/summaries?id=' + list.id)
      const [savedList] = await summary.json()
      assert.equal(savedList.count, 3)
      assert.equal(savedList.revision, list.revision + 1)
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
    const checkOfflineScanScope = process.argv.includes('--library-scan-scope-offline')
    if (checkOfflineScanScope || process.argv.includes('--library-scan-scope')) {
      const primary = path.join(temp, '.local/library')
      const secondary = path.join(temp, 'scan-scope-library')
      fs.mkdirSync(secondary)
      const sample = path.join(primary, 'Fern Valley.cbz')
      fs.copyFileSync(sample, path.join(secondary, '已有卷.cbz'))
      await admin.goto(base + '/#/manage/libraries')
      await admin.getByLabel('书库名称', {exact:true}).fill('扫描范围验收')
      await admin.getByLabel('服务器上的绝对目录').fill(secondary)
      await admin.getByRole('button', {name:'添加并扫描'}).click()
      await admin.getByRole('heading', {name:'扫描范围验收', exact:true}).waitFor()
      const titles = async () => (await (await admin.request.get(base + '/api/books')).json()).map(book => book.title)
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
      const books = (await (await admin.request.get(base + '/api/books')).json())
        .filter(book => book.series === series)
      const ids = new Map(books.map(book => [book.title, book.id]))
      assert.equal(ids.size, 3)
      const edited = ids.get('10')
      assert(edited)
      const detailURL = base + '/api/books/' + edited
      assert((await admin.request.patch(detailURL + '/metadata', {data:{number:'0'}})).ok())
      const detail = await (await admin.request.get(detailURL)).json()
      assert.equal(detail.book.number, '0')
      await admin.goto(base + '/#/library/' + detail.book.libraryId + '/series/' + encodeURIComponent(series))
      const firstRead = admin.getByRole('link', {name:'开始阅读', exact:true})
      await firstRead.waitFor()
      const cards = admin.locator('.volume-card .card')
      await cards.nth(2).waitFor()
      const shelf = await cards.evaluateAll(elements => elements.map(el => el.hash.split('/').pop()))
      await firstRead.click()
      await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
      const titles = new Map(books.map(book => [book.id, book.title]))
      assert.deepEqual({
        shelf:shelf.map(id => titles.get(id)),
        opens:titles.get(new URL(admin.url()).hash.split('/')[2]),
        position:detail.position,
        next:titles.get(detail.next)
      }, {shelf:['10','1','2'], opens:'10', position:1, next:'1'})
      return
    }
    const checkCopy = process.argv.includes('--volume-copy')
    const ambiguousMove = process.argv.includes('--volume-ambiguous-move')
    const checkSwap = process.argv.includes('--volume-swap')
    const reusePath = process.argv.includes('--volume-move-reuse')
    const missingReuse = process.argv.includes('--volume-missing-reuse')
    const crossLibrary = process.argv.includes('--volume-cross-library')
    if (ambiguousMove || crossLibrary || missingReuse || checkCopy || checkSwap || reusePath || process.argv.includes('--volume-move')) {
      const list = await (await admin.request.get(base + '/api/books')).json()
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
      assert((await reader.request.put(progress, {data:{page:5,block:0}})).ok())
      const library = path.join(temp, '.local/library')
      const other = list.find(item => item.title === 'Fern Valley')
      const order = [other.id, book.id]
      const createdList = await admin.request.post(base + '/api/readlists', {data:{name:'移动前的书单', books:order}})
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
        const before = await (await admin.request.get(base + '/api/books')).json()
        const copy = before.find(item => item.source === copySource)
        assert(copy && copy.id !== book.id)
        const copyURL = base + '/api/books/' + copy.id
        assert((await admin.request.patch(copyURL + '/tags', {data:{add:['duplicate']}})).ok())
        assert((await reader.request.put(copyURL + '/progress?location=true', {data:{page:3,block:0}})).ok())
        const moves = [[book.source, 'Moved-A.cbz'], [copySource, 'Moved-B.cbz']]
        for (const [from,to] of moves) fs.renameSync(path.join(library, from), path.join(library, to))
        await scanFromShelf(admin)
        const after = await (await admin.request.get(base + '/api/books')).json()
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
        fs.mkdirSync(directory)
        const created = await admin.request.post(base + '/api/libraries', {data:{name:'目标书库', path:directory}})
        assert(created.ok())
        const target = await created.json()
        const {user} = await (await reader.request.get(base + '/api/session')).json()
        const permission = base + '/api/readers/' + user.id + '/libraries/' + target.id
        assert((await admin.request.put(permission, {data:false})).ok())
        fs.renameSync(path.join(library, book.source), path.join(directory, 'Moved.cbz'))
        await scanFromShelf(admin)
        const books = await (await admin.request.get(base + '/api/books')).json()
        const moved = books.find(candidate => candidate.libraryId === target.id)
        assert(moved && moved.id !== book.id)
        assert(!moved.tags.includes('favorite'))
        const movedURL = base + '/api/books/' + moved.id
        assert.equal((await reader.request.get(detail)).status(), 404)
        assert.equal((await reader.request.get(movedURL)).status(), 404)
        assert((await admin.request.put(permission, {data:true})).ok())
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
        const books = await (await admin.request.get(base + '/api/books')).json()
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
      const current = await (await admin.request.get(base + '/api/books')).json()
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
          assert.equal(await duplicate.getAttribute('href'), '#/book/' + destination.id)
        }
        await admin.goto(base + '/#/book/' + book.id)
        await admin.getByRole('button', {name:'选择卷册'}).click()
        const copyLink = admin.getByRole('region', {name:'系列卷册'}).getByRole('link', {name:/Duplicate\.cbz/})
        await copyLink.click({timeout:2500})
        assert.equal(new URL(admin.url()).hash, '#/book/' + destination.id)
        const pickerList = await admin.request.post(base + '/api/readlists', {data:{name:'副本选择验收', books:[]}})
        assert(pickerList.ok())
        const pickerListID = (await pickerList.json()).id
        await admin.goto(base + '/#/readlists/' + pickerListID)
        const picker = admin.getByLabel('卷册', {exact:true})
        await picker.selectOption({label:'Duplicate.cbz · ' + book.title}, {timeout:2500})
        await admin.getByRole('button', {name:'添加卷册'}).click()
        await admin.locator('ol.lists a[href^="#/book/' + destination.id + '/read?"]').waitFor()
        await picker.selectOption(book.id)
        await admin.getByRole('button', {name:'添加卷册'}).click()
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
    const search = admin.getByLabel('搜索书库')
    let releaseSearch
    const slowSearch = new Promise(resolve => { releaseSearch = resolve })
    const oldQuery = '**/api/shelf?q=Moon*&page=1'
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
    assert.deepEqual(await admin.locator('[data-results="/api/shelf"] strong').allTextContents(), ['Fern Valley'])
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
    await admin.getByLabel('系列名称').fill('星图')
    await admin.getByRole('button', {name:'搜索系列'}).click()
    await admin.getByText('1 个系列', {exact:true}).waitFor()
    await admin.getByRole('link', {name:'按卷册浏览'}).click()
    await admin.locator('.shelf-ready').waitFor()
    assert.deepEqual(await admin.locator('.volume-card strong').allTextContents(), ['Moon Atlas'])
    await admin.getByRole('link', {name:'按系列浏览'}).click()
    assert.equal(await admin.getByLabel('系列名称').inputValue(), '星图')
    await admin.goto(base + '/#/library')
    const desktopViewport = admin.viewportSize()
    await admin.setViewportSize({width:375, height:640})
    const longTag = 'CollectedEdition'.repeat(8)
    const tagged = admin.locator('.volume-card .card').filter({hasText:'Moon Atlas'})
    const taggedId = (await tagged.getAttribute('href')).split('/').pop()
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
    const includeRequest = url => url.pathname === '/api/shelf' && url.searchParams.get('tag') === longTag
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
    await admin.goto(base + '/#/library?q=Moon&state=read&sort=title-desc')
    await admin.getByText('没有找到书籍', {exact:true}).waitFor()
    assert.equal(await admin.getByText('0 本书', {exact:true}).count(), 0)
    await admin.getByRole('button', {name:'清除筛选', exact:true}).click()
    await admin.getByText('1 本书', {exact:true}).waitFor()
    assert(await tagged.isVisible())
    assert.equal(await admin.getByLabel('排序', {exact:true}).inputValue(), 'title-desc')
    assert((await admin.request.patch(tagApi, {data:{remove:[longTag]}})).ok())
    await admin.goto(base + '/#/manage/libraries')
    const originalName = await admin.locator('.lists li a').first().innerText()
    const longName = 'CollectedVolumes'.repeat(8)
    const rename = admin.getByRole('button', {name:'重命名', exact:true})
    await rename.focus()
    await admin.keyboard.press('Enter')
    await admin.getByLabel('新书库名称').press('Escape')
    assert(await rename.evaluate(button => button === document.activeElement), '取消重命名后焦点丢失')
    for (const name of [longName, originalName]) {
      await admin.getByRole('button', {name:'重命名', exact:true}).click()
      await admin.getByLabel('新书库名称').fill(name)
      await admin.getByRole('button', {name:'保存', exact:true}).click()
      const libraryLink = admin.locator('.lists').getByRole('link', {name, exact:true})
      await libraryLink.waitFor()
      assert(await rename.evaluate(button => button === document.activeElement), '保存书库名称后焦点丢失')
      assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth), '手机书库管理页超宽')
      if (name === longName) {
        await libraryLink.click()
        await admin.locator('.volume-card .card').first().waitFor()
        assert(await admin.evaluate(() => document.documentElement.scrollWidth <= innerWidth), '手机书架超宽')
        await admin.goto(base + '/#/manage/libraries')
      }
    }
    await admin.setViewportSize(desktopViewport)
    await admin.goto(base + '/#/library')
    await admin.route('**/api/session', route => route.fulfill({status:503}), {times:1})
    await admin.reload()
    const retrySession = admin.getByRole('button', {name:'重试', exact:true})
    await retrySession.waitFor({timeout:2000})
    await admin.route('**/api/libraries', route => route.fulfill({status:503}), {times:1})
    await retrySession.click()
    const libraryError = admin.getByRole('alert').filter({hasText:'无法加载书库'})
    await libraryError.waitFor({timeout:2000})
    const chosen = admin.locator('.volume-card input[type=checkbox]').first()
    await chosen.check()
    await libraryError.getByRole('button', {name:'重试'}).click()
    await admin.locator('#site-menu a[href="#/library/1"]').waitFor({state:'attached'})
    assert.equal(await libraryError.count(), 0)
    assert(await chosen.isChecked(), '重试加载书库后应保留书架勾选')
    await chosen.uncheck()
    assert.equal(new URL(admin.url()).hash, '#/library')
    await admin.locator('.volume-card .card').filter({hasText: 'Moon Atlas'}).click()
    await admin.getByRole('heading', {name:'Moon Atlas', exact:true}).waitFor()
    await admin.getByText('第 7.5 卷 · 10 页', {exact:true}).waitFor()
    await admin.getByRole('link', {name:'星图选集', exact:true}).waitFor()
    await admin.getByRole('link', {name:'林星', exact:true}).click()
    assert.equal(await admin.getByLabel('搜索书库').inputValue(), '林星')
    const authored = admin.getByRole('region', {name:'卷册'}).locator('.search-card')
    await authored.getByRole('link', {name:/Moon Atlas/}).click()
    const repeatedPages = []
    const countListRequests = req => {
      const url = new URL(req.url())
      if (['/api/shelf','/api/series'].includes(url.pathname) && url.searchParams.get('q') === '林星') repeatedPages.push(url.pathname)
    }
    await admin.getByLabel('搜索书库').fill('尚未提交')
    admin.on('request', countListRequests)
    await admin.goBack()
    await admin.locator('.shelf-ready').waitFor({state:'attached'})
    await authored.getByRole('link', {name:/Moon Atlas/}).click()
    assert.equal(await admin.getByLabel('搜索书库').inputValue(), '林星')
    admin.off('request', countListRequests)
    assert.deepEqual(repeatedPages, [], '返回搜索时应复用已验证的书目页')
    await admin.getByRole('button', {name:'编辑标签'}).click()
    assert(await admin.getByLabel('每行一个标签').evaluate(el => el === document.activeElement), '打开标签编辑器后应可直接输入')
    const unchangedWrites = []
    const countPatch = req => { if (req.method() === 'PATCH') unchangedWrites.push(req.url()) }
    admin.on('request', countPatch)
    await admin.getByRole('button', {name:'保存', exact:true}).click()
    await admin.getByRole('button', {name:'编辑标签'}).waitFor()
    assert(await admin.getByRole('button', {name:'编辑标签'}).evaluate(el => el === document.activeElement), '保存后焦点应回到编辑标签')
    admin.off('request', countPatch)
    assert.deepEqual(unchangedWrites, [], '未改动标签时不应提交写请求')
    await admin.getByRole('button', {name:'编辑标签'}).click()
    await admin.getByLabel('每行一个标签').fill('我添加的')
    assert((await admin.request.patch(tagApi, {data:{add:['另一人添加的']}})).ok())
    const runVolumeScan = await startDelayedScan(admin)
    await admin.getByRole('button', {name:'选择卷册'}).click()
    const picker = admin.getByRole('region', {name:'系列卷册'})
    await picker.getByRole('link', {name:'Moon Atlas'}).waitFor()
    const extraVolume = path.join(temp, '.local/library/星图选集/New Arrival.cbz')
    fs.copyFileSync(path.join(temp, '.local/library/Fern Valley.cbz'), extraVolume)
    await runVolumeScan()
    await picker.getByRole('link', {name:'New Arrival'}).waitFor({timeout:3000})
    await admin.keyboard.press('Escape')
    const saveTags = admin.locator('.metadata form').getByRole('button', {name:'保存', exact:true})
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
    const tagDraft = admin.getByLabel('每行一个标签')
    try {
      assert(await tagDraft.isEditable(), '标签保存期间应可继续编辑草稿')
      await tagDraft.fill('补充的标签')
    } finally {
      releaseTags()
    }
    await saveTags.click()
    await admin.getByText('补充的标签', {exact:true}).waitFor()
    assert.equal(await admin.getByText('我添加的', {exact:true}).count(), 0)
    assert(await admin.getByText('另一人添加的', {exact:true}).isVisible(), '保存草稿应保留同期新增的标签')
    fs.unlinkSync(extraVolume)
    await admin.getByText('管理卷册', {exact:true}).click()
    await admin.getByRole('button', {name:'编辑元数据'}).click()
    await admin.getByLabel('手工设置简介').check()
    const summary = admin.getByRole('textbox', {name:'简介', exact:true})
    await summary.fill('扫描期间填写的简介')
    const detailEndpoint = base + '/api/books/' + new URL(admin.url()).hash.split('/').pop()
    assert((await admin.request.put(detailEndpoint + '/metadata', {data:{writer:'同期编辑的作者'}})).ok())
    await admin.route(detailEndpoint, route => route.fulfill({status:503}), {times:1})
    await admin.getByRole('button', {name:'导航菜单'}).click()
    await admin.getByRole('button', {name:'扫描全部书库'}).click()
    await admin.getByRole('status').filter({hasText:'扫描完成'}).waitFor()
    const refreshError = admin.getByRole('alert').filter({hasText:'无法加载卷册'})
    await refreshError.waitFor({timeout:2000})
    assert.equal(await summary.inputValue({timeout:2000}), '扫描期间填写的简介')
    await refreshError.getByRole('button', {name:'重试'}).click()
    await refreshError.waitFor({state:'hidden'})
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
    await admin.locator('.summary').filter({hasText:'扫描期间填写的简介'}).waitFor()
    assert(await manualNumber.isVisible(), '保存期间恢复归档卷号后应保留编辑框')
    await saveMetadata.click()
    await admin.getByRole('button', {name:'编辑元数据'}).waitFor()
    assert.equal((await (await admin.request.get(detailEndpoint)).json()).book.edits.number, undefined)
    assert.equal((await (await admin.request.get(detailEndpoint)).json()).book.writer, '同期编辑的作者')
    await admin.getByRole('button', {name:'编辑元数据'}).click()
    const authorOverride = admin.getByLabel('手工设置作者')
    assert(await authorOverride.isChecked())
    await authorOverride.uncheck()
    await admin.getByRole('button', {name:'保存元数据'}).click()
    await admin.getByRole('button', {name:'编辑元数据'}).waitFor()
    const restoredBook = (await (await admin.request.get(detailEndpoint)).json()).book
    assert.equal(restoredBook.writer, '林星')
    assert.equal(restoredBook.summary, '扫描期间填写的简介')
    for (const [writer, expected] of [['同期编辑的作者', false], ['林星', true]]) {
      const response = await admin.request.get(base + '/api/shelf', {params:{q:writer}})
      assert(response.ok())
      const shelf = await response.json()
      assert.equal(shelf.items.some(item => item.id === restoredBook.id), expected)
    }
    await admin.getByRole('button', {name:'编辑元数据'}).click()
    assert.equal(await authorOverride.isChecked(), false)
    await summary.fill('即将移出书库的卷册')
    const moonFile = path.join(temp, '.local/library/星图选集/007.cbz')
    const outsideLibrary = path.join(temp, 'removed.cbz')
    fs.renameSync(moonFile, outsideLibrary)
    const removedResponse = admin.waitForResponse(r => r.url() === detailEndpoint && r.status() === 404)
    await admin.getByRole('button', {name:'导航菜单'}).click()
    await admin.getByRole('button', {name:'扫描全部书库'}).click()
    await removedResponse
    await admin.getByRole('alert').filter({hasText:'书籍不存在'}).waitFor()
    assert.equal(await summary.count(), 0)
    assert.equal(await admin.getByRole('link', {name:/^(继续)?阅读$/}).count(), 0)
    fs.renameSync(outsideLibrary, moonFile)
    await admin.getByRole('button', {name:'导航菜单'}).click()
    await admin.getByRole('button', {name:'扫描全部书库'}).click()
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
    await admin.route('**/api/tasks', async route => {
      await holdStatus
      await route.continue()
    }, {times:1})
    await admin.getByRole('button', {name:'导航菜单'}).click()
    await admin.getByRole('button', {name:'扫描全部书库'}).click()
    await admin.getByRole('link', {name:'无痕阅读'}).click()
    await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
    await admin.keyboard.press('ArrowRight')
    const privatePage = admin.getByAltText('第 2 页', {exact:true})
    await privatePage.evaluate(img => img.decode())
    await admin.route(detailEndpoint, route => route.fulfill({status:503}), {times:1})
    releaseStatus()
    const readerRefreshError = admin.getByRole('alert').filter({hasText:'无法加载卷册'})
    await readerRefreshError.waitFor({timeout:3000})
    assert(await privatePage.isVisible())
    const refreshed = admin.waitForResponse(response => response.url() === detailEndpoint && response.ok())
    await readerRefreshError.getByRole('button', {name:'重试'}).click()
    await refreshed
    await readerRefreshError.waitFor({state:'hidden'})
    assert(await privatePage.isVisible())
    const privateProgress = await admin.request.get(detailEndpoint + '/progress?recorded=true')
    assert.equal(await privateProgress.json(), 5)
    await admin.keyboard.press('Escape')
    await admin.locator('.reader-top a').first().click()
    admin.off('request', watchPrivateWrites)
    assert.deepEqual(privateWrites, [])
    await read.click()
    await admin.getByAltText('第 5 页', {exact:true}).evaluate(img => img.decode())
    await admin.keyboard.press('Escape')
    await admin.locator('.reader-top a').first().click()
    assert((await admin.request.delete(detailEndpoint + '/progress')).ok())
    let releaseScan
    const pendingScan = new Promise(resolve => { releaseScan = resolve })
    await admin.route('**/api/library/scan', async route => {
      await pendingScan
      await route.continue()
    }, {times:1})
    await admin.getByRole('button', {name:'导航菜单'}).click()
    await admin.getByRole('button', {name:'扫描全部书库'}).click()
    await admin.getByRole('link', {name:'无痕阅读'}).click()
    await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
    fs.renameSync(moonFile, outsideLibrary)
    releaseScan()
    await admin.getByRole('alert').filter({hasText:'书籍不存在'}).waitFor({timeout:4000})
    assert.equal(await admin.locator('.reader-view').count(), 0)
    fs.renameSync(outsideLibrary, moonFile)
    await admin.getByRole('button', {name:'导航菜单'}).click()
    await admin.getByRole('button', {name:'扫描全部书库'}).click()
    await admin.getByAltText('第 1 页', {exact:true}).evaluate(img => img.decode())
    await admin.keyboard.press('Escape')
    await admin.locator('.reader-top a').first().click()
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
    await admin.locator('.reader-top a').first().click()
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
    const interrupted = taskTab.locator('.scan-job').filter({hasText:'服务重启时中断'})
    await interrupted.waitFor()
    const taskURL = base + '/api/tasks'
    const beforeRetry = await (await taskTab.request.get(taskURL)).json()
    const stoppedJob = beforeRetry.find(task => task.state === 'interrupted')
    assert(stoppedJob?.finished >= stoppedJob?.started)
    assert(!((await interrupted.innerText()).includes('耗时')), '中断任务不能把停机时间计入扫描耗时')
    await interrupted.getByRole('button', {name:'重新扫描全部书库'}).click()
    await taskTab.getByRole('status').filter({hasText:'扫描完成'}).waitFor()
    const afterRetry = await (await taskTab.request.get(taskURL)).json()
    assert.deepEqual(afterRetry.find(task => task.id === stoppedJob.id), stoppedJob)
    assert(afterRetry.some(task => task.id > beforeRetry[0].id && task.state === 'done'))
    const scanReader = await browser.newPage()
    const scanReaderCredentials = {email: 'scan-reader@example.test', password: 'test-reader'}
    assert((await admin.request.post(base + '/api/users', {data: scanReaderCredentials})).ok())
    assert((await scanReader.request.post(base + '/api/login', {data: scanReaderCredentials})).ok())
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
    await reader.goto(admin.url())
    await decode(reader, 1)
    await turn(reader, 2)
    await admin.reload()
    await decode(admin, 3)
    console.log('通过：重启后从第 3 页续读，另一账号独立读至第 2 页。')
    await admin.setViewportSize({width:375, height:640})
    await admin.goto(base + '/#/')
    const recent = admin.locator('section').filter({has:admin.getByRole('heading', {name:'最近添加的书籍'})})
    const card = recent.locator('.card').last()
    await card.scrollIntoViewIfNeeded()
    const previousTop = await admin.evaluate(() => window.scrollY)
    const previousLeft = await recent.locator('.carousel').evaluate(el => el.scrollLeft)
    assert(previousLeft > 0)
    assert(previousTop > 0)
    await card.click()
    await admin.locator('.book-detail h1').waitFor()
    let resumeDashboard
    const dashboardGate = new Promise(resolve => {resumeDashboard = resolve})
    await admin.route('**/api/dashboard', async route => {
      await dashboardGate
      await route.continue()
    }, {times:1})
    await admin.goBack()
    await admin.getByText('正在加载书库…', {exact:true}).waitFor()
    resumeDashboard()
    await card.waitFor()
    assert.equal(await admin.evaluate(() => window.scrollY), previousTop)
    assert.equal(await recent.locator('.carousel').evaluate(el => el.scrollLeft), previousLeft)
    await admin.setViewportSize({width:1280, height:720})
    await verifyListNavigation(admin, base)
    await verifyPdf(admin, base, env, temp)
    await verifyEpubImage(admin, base, temp)
    await verifySeriesMark(admin, base)
    await verifyBatchFilters(reader, base)
    await verifySkippedPage(reader, base)
    await verifyFinishFromDashboard(reader, base)
    // Exercise the connection URLs shown when Vue and Go run on different ports.
    const {createServer} = await import(require.resolve('vite', {paths:[path.join(root, 'web')]}))
    const previousBackend = process.env.MANGAGOPHER_BACKEND
    process.env.MANGAGOPHER_BACKEND = base
    let frontend
    try {
      frontend = await createServer({root:path.join(root, 'web'), server:{port:0}, logLevel:'error'})
      await frontend.listen()
      await verifyReaderConnection(reader, frontend.resolvedUrls.local[0].replace(/\/$/, ''), credentials.email, temp)
    } finally {
      await frontend?.close()
      if (previousBackend === undefined) delete process.env.MANGAGOPHER_BACKEND
      else process.env.MANGAGOPHER_BACKEND = previousBackend
    }
    await verifyDashboardRename(admin, base)
    await verifyScanWarning(admin, base, temp)
    await verifyPagedShelfReturn(admin, base, temp)
    const books = await (await admin.request.get(base + '/api/books')).json()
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
    await replacedCard.getByText('· 4 页', {exact:true}).waitFor()
    await admin.getByRole('button', {name:'扫描全部书库', exact:true}).click()
    await replacedCard.getByText('· 6 页', {exact:true}).waitFor()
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
    await reader.getByRole('button', {name:'导航菜单'}).click()
    await reader.getByLabel('搜索书库').fill('上一位读者的搜索')
    const logout = reader.getByRole('button', {name:'退出登录'})
    await reader.route('**/api/logout', route => route.abort('internetdisconnected'), {times:1})
    const order = []
    reader.on('request', r => { if (r.url() === base + '/api/logout') order.push('logout') })
    reader.on('response', r => { if (r.url() === positionURL && r.request().method() === 'PUT') order.push('saved') })
    try {
      await logout.click()
    } finally {
      finishSaving()
    }
    await reader.getByRole('status').filter({hasText:'退出失败'}).waitFor({timeout:2000})
    assert.deepEqual(order, ['saved', 'logout'])
    assert.equal((await (await reader.request.get(positionURL)).json()).page, 2)
    await logout.click()
    await reader.getByRole('heading', {name:'登录 MangaGopher'}).waitFor()
    assert.equal((await reader.request.get(base + '/api/books')).status(), 401)
    await reader.getByLabel('邮箱').fill('admin@example.test')
    await reader.getByLabel('密码', {exact:true}).fill('test-reader')
    await reader.getByRole('button', {name:'登录', exact:true}).click()
    assert.equal(await reader.getByLabel('搜索书库').inputValue(), '')
    // A previous session's delayed rename must not overwrite the fresh library list.
    await reader.goto(base + '/#/manage/libraries')
    const libraryRow = reader.locator('.lists li').first()
    const libraryURL = base + '/api/libraries/1'
    let releaseTask, taskFetched
    const holdTask = new Promise(resolve => { releaseTask = resolve })
    const fetchedTask = new Promise(resolve => { taskFetched = resolve })
    await reader.route('**/api/tasks', async route => {
      assert((await route.fetch()).ok())
      taskFetched()
      await holdTask
      await route.fulfill({status:503, body:''})
    }, {times:1})
    await reader.getByRole('button', {name:'导航菜单'}).click()
    await reader.getByRole('button', {name:'扫描全部书库', exact:true}).click()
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
    await libraryRow.getByRole('button', {name:'重命名'}).click()
    await reader.getByLabel('新书库名称').fill('首次改名')
    await reader.getByRole('button', {name:'保存', exact:true}).click()
    await serverSaved
    try {
      await reader.getByRole('button', {name:'导航菜单'}).click()
      await logout.click()
      await reader.getByRole('heading', {name:'登录 MangaGopher'}).waitFor()
      assert((await admin.request.patch(libraryURL, {data:{name:'当前库名'}})).ok())
      await reader.getByLabel('邮箱').fill(credentials.email)
      await reader.getByLabel('密码', {exact:true}).fill(credentials.password)
      await reader.getByRole('button', {name:'登录', exact:true}).click()
      await reader.getByRole('button', {name:'导航菜单'}).click()
      await reader.getByRole('link', {name:'当前库名', exact:true}).waitFor()
    } finally {
      const finished = reader.waitForEvent('requestfinished', {predicate:r => r.url() === libraryURL && r.method() === 'PATCH'})
      releaseRename()
      await finished
    }
    await reader.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
    assert(await reader.getByRole('link', {name:'当前库名', exact:true}).isVisible(), '上一账号的改名响应覆盖了当前书库')
    let pollingRequests = 0
    reader.on('request', req => { if (req.url() === base + '/api/tasks') pollingRequests++ })
    const taskDelivered = reader.waitForResponse(r => r.url() === base + '/api/tasks')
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
