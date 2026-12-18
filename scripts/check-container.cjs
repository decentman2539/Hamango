const assert = require('node:assert/strict')
const {execFileSync} = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const {chromium} = require('playwright')

const [image, revision, sshHost] = process.argv.slice(2)
const quote = value => "'" + value.replaceAll("'", "'\\''") + "'"
const remote = (args, input) => execFileSync('ssh', ['-o', 'BatchMode=yes', sshHost, args.map(quote).join(' ')], {input, encoding: 'utf8'}).trim()
const docker = (...args) => sshHost ? remote(['docker', ...args]) : execFileSync('docker', args, {encoding: 'utf8'}).trim()
const credentials = {email: 'container-check@example.test', password: 'container-check-local'}

async function check() {
  assert(image && revision, 'Usage: node scripts/check-container.cjs IMAGE REVISION [SSH_HOST]')
  const sampleDirectory = fs.mkdtempSync(path.join(os.tmpdir(), 'hamango-container-'))
  let remoteDirectory
  try {
    fs.chmodSync(sampleDirectory, 0o755)
    fs.copyFileSync(path.join(__dirname, '../internal/archive/testdata/colors.pdf'), path.join(sampleDirectory, 'Color Study.pdf'))
    fs.copyFileSync(path.join(sampleDirectory, 'Color Study.pdf'), path.join(sampleDirectory, 'Color Study Copy.pdf'))
    if (sshHost) {
      remoteDirectory = remote(['mktemp', '-d'])
      remote(['chmod', '755', remoteDirectory])
      for (const file of ['Color Study.pdf', 'Color Study Copy.pdf']) {
        remote(['tee', `${remoteDirectory}/${file}`], fs.readFileSync(path.join(sampleDirectory, file)))
      }
    }
    await checkImage(remoteDirectory || sampleDirectory, sampleDirectory)
  } finally {
    fs.rmSync(sampleDirectory, {recursive: true})
    if (remoteDirectory) remote(['find', remoteDirectory, '-depth', '-delete'])
  }
}

async function checkImage(sampleDirectory, localDirectory) {
  const container = docker('run', '-d', '--rm', '-p', '127.0.0.1::8080',
    '--label', 'com.centurylinklabs.watchtower.enable=false',
    '-v', `${path.resolve(sampleDirectory)}:/books:ro`, '-v', '/data', image)
  try {
    const browser = await chromium.launch({executablePath: process.env.CHROME_BIN})
    try {
      let originalBookID
      for (const phase of ['claim', 'login']) {
        if (phase === 'login') docker('restart', container)
        const address = docker('port', container, '8080/tcp')
        const socket = path.join(localDirectory, 'ssh-control')
        const base = 'http://' + address
        const page = await browser.newPage()
        let tunnelStarted = false
        try {
          if (sshHost) {
            execFileSync('ssh', ['-o', 'BatchMode=yes', '-o', 'ExitOnForwardFailure=yes',
              '-M', '-S', socket, '-fNL', `${address}:${address}`, sshHost])
            tunnelStarted = true
          }
          const api = page.context().request
          await expectHealthy(api, base)
          const version = await api.get(base + '/version')
          assert(version.ok())
          assert.equal((await version.json()).revision, revision)
          assert((await api.post(base + '/api/' + phase, {data: credentials})).ok())
          const tasks = await api.get(base + '/api/tasks')
          assert(tasks.ok())
          const startup = (await tasks.json())[0]
          assert(startup, 'Startup must record a scan task')
          await expectScanDone(api, base, startup.id)
          const response = await api.get(base + '/api/books')
          assert(response.ok())
          const source = phase === 'claim' ? 'Color Study.pdf' : 'Moved/Color Study Renamed.pdf'
          const book = (await response.json()).items.find(book => book.source === source)
          assert(book, 'Sample directory must contain the Color Study PDF')
          if (phase === 'claim') originalBookID = book.id
          else assert.equal(book.id, originalBookID, 'Volume ID changed after restart')
          const progress = `${base}/api/books/${originalBookID}/progress?location=true`
          const location = await api.get(progress)
          assert(location.ok())
          assert.equal((await location.json()).page, phase === 'claim' ? 1 : 2)
          const duplicates = await api.get(base + '/api/duplicates?page=1')
          assert(duplicates.ok())
          const {groups, pages} = await duplicates.json()
          assert.equal(pages, 1)
          assert.deepEqual(groups.map(group => group.map(member => member.source).sort()),
            [['Color Study Copy.pdf', source].sort()])
          assert.equal(new Set(groups[0].map(member => member.id)).size, 2)
          if (phase === 'claim') await checkLibraryMaintenance(page, base, groups[0].length)
          await page.goto(base + '/#/manage/duplicates')
          await page.getByText(/Color Study Copy\.pdf/).waitFor()
          await page.locator(`.duplicate-groups a[href^="#/book/${originalBookID}?"]`).click()
          await page.getByRole('link', {name: '← 重复卷册', exact: true}).click()
          await page.getByText(/Color Study Copy\.pdf/).waitFor()
          assert.equal(new URL(page.url()).hash, '#/manage/duplicates')
          await page.goto(`${base}/#/book/${originalBookID}/read`)
          if (phase === 'claim') {
            await page.getByAltText('第 1 页', {exact: true}).evaluate(img => img.decode())
            const saved = page.waitForResponse(response => response.url() === progress &&
              response.request().method() === 'PUT' && response.request().postDataJSON().page === 2)
            await page.keyboard.press('ArrowRight')
            assert((await saved).ok())
          }
          const size = await page.getByAltText('第 2 页', {exact: true}).evaluate(async img => {
            await img.decode()
            return [img.naturalWidth, img.naturalHeight]
          })
          assert.deepEqual(size, [2048, 1536])
          const copy = groups[0].find(member => member.source === 'Color Study Copy.pdf')
          const copyProgress = await api.get(`${base}/api/books/${copy.id}/progress?location=true`)
          assert(copyProgress.ok())
          assert.equal((await copyProgress.json()).page, 1)
          if (phase === 'claim') {
            if (sshHost) {
              remote(['mkdir', `${sampleDirectory}/Moved`])
              remote(['mv', `${sampleDirectory}/${source}`, `${sampleDirectory}/Moved/Color Study Renamed.pdf`])
            } else {
              fs.mkdirSync(path.join(localDirectory, 'Moved'), {mode: 0o755})
              fs.renameSync(path.join(localDirectory, source), path.join(localDirectory, 'Moved/Color Study Renamed.pdf'))
            }
            const scan = await api.post(base + '/api/library/scan')
            assert(scan.ok())
            const job = await scan.json()
            await expectScanDone(api, base, job.id)
            const updated = await api.get(`${base}/api/books/${originalBookID}`)
            assert(updated.ok())
            assert.equal((await updated.json()).book.source, 'Moved/Color Study Renamed.pdf')
          }
          console.log(`${phase}: ${book.title}, page 2, ${size.join(' × ')}`)
        } finally {
          try {
            if (tunnelStarted) execFileSync('ssh', ['-S', socket, '-O', 'exit', sshHost], {stdio: 'pipe'})
          } finally {
            await page.context().close()
          }
        }
      }
    } finally {
      await browser.close()
    }
  } finally {
    docker('stop', container)
  }
}

async function checkLibraryMaintenance(page, base, volumeCount) {
  await page.goto(base + '/#/manage/libraries')
  for (const [name, kind, reason] of [
    ['深度扫描', 'deep', 'forced'],
    ['刷新元数据', 'metadata', 'metadata'],
    ['分析书库', 'analysis', 'analysis'],
  ]) {
    await page.getByRole('button', {name: /操作$/}).click()
    const pending = page.waitForResponse(response =>
      new URL(response.url()).pathname === '/api/library/scan' && response.request().method() === 'POST')
    await page.getByRole('button', {name, exact: true}).click()
    const response = await pending
    assert.equal(response.status(), 202)
    const {id} = await response.json()
    const task = await expectScanDone(page.request, base, id)
    assert.equal(task.kind, kind)
    assert.equal(task.report.books, volumeCount)
    assert.equal(task.report.openReasons[reason], volumeCount)
    console.log(`${name}: ${volumeCount} volumes`)
  }
}

async function expectScanDone(api, base, id) {
  for (let attempt = 0; attempt < 40; attempt++) {
    const response = await api.get(base + '/api/tasks', {timeout: 1000})
    assert(response.ok())
    const task = (await response.json()).find(task => task.id === id)
    if (task?.state === 'done') return task
    if (task && ['failed', 'warning'].includes(task.state)) throw Error(JSON.stringify(task))
    await new Promise(resolve => setTimeout(resolve, 250))
  }
  throw Error(`Scan ${id} did not finish`)
}

async function expectHealthy(api, base) {
  for (let attempt = 0; attempt < 30; attempt++) {
    const response = await api.get(base + '/healthz', {timeout: 1000}).catch(() => null)
    if (response?.ok()) return
    await new Promise(resolve => setTimeout(resolve, 250))
  }
  throw Error('Container failed health check')
}

check().catch(error => {
  console.error(error)
  process.exitCode = 1
})
