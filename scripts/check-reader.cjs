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

async function verify() {
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'mg-reader-'))
  const executable = path.join(temp, 'mangagopher')
  let server, browser
  async function stop() {
    if (!server || server.exitCode !== null || server.signalCode) return
    const exited = once(server, 'exit')
    server.kill('SIGTERM')
    await exited
  }
  try {
    execFileSync('python3', [path.join(__dirname, 'samples.py')], {cwd: temp})
    execFileSync('go', ['build', '-o', executable, './cmd/mangagopher'], {cwd: root})
    const probe = net.createServer()
    probe.listen(0, '127.0.0.1')
    await once(probe, 'listening')
    const address = '127.0.0.1:' + probe.address().port
    await new Promise(resolve => probe.close(resolve))
    const base = 'http://' + address
    async function start() {
      server = spawn(executable, ['-library', path.join(temp, '.local/library'),
        '-database', path.join(temp, 'reader.sqlite'), '-listen', address], {cwd: root, stdio: 'inherit'})
      for (let attempt = 0; attempt < 100; attempt++) {
        if (server.exitCode !== null) throw Error('Go 服务启动失败')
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
    await admin.locator('.volume-card .card').filter({hasText: 'Moon Atlas'}).click()
    const read = admin.getByRole('link', {name: '阅读', exact: true})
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
    await turn(admin, 2)
    await turn(admin, 3)
    await admin.keyboard.press('Escape')
    await admin.locator('.reader-top a').first().click()
    await read.waitFor()
    await stop()
    await start()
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
  } finally {
    await browser?.close()
    await stop()
    fs.rmSync(temp, {recursive: true, force: true})
  }
}

verify().catch(error => { console.error(error); process.exitCode = 1 })
