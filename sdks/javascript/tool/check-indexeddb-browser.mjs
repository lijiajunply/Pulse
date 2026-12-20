#!/usr/bin/env node
// 使用本机 Chrome/Chromium（CDP）对真实 IndexedDB 队列与 BroadcastChannel 做回归。
import { createServer } from 'node:http'
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { spawn } from 'node:child_process'
import { createServer as createNetServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve, extname, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
const requireBrowser = process.argv.includes('--require-browser')
const candidates = [
  process.env.CHROME_BIN,
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/usr/bin/google-chrome',
  '/usr/bin/chromium',
  '/usr/bin/chromium-browser',
].filter(Boolean)
const chrome = candidates.find((p) => existsSync(p))
if (!chrome) {
  console.log('browser_indexeddb_check=skipped reason=no_chrome')
  process.exit(requireBrowser ? 1 : 0)
}

const mime = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
}
const server = createServer((req, res) => {
  try {
    const urlPath = decodeURIComponent(new URL(req.url, 'http://localhost').pathname)
    const filePath = resolve(ROOT, `.${urlPath}`)
    if (!filePath.startsWith(ROOT) || !existsSync(filePath)) {
      res.writeHead(404)
      res.end('not found')
      return
    }
    res.writeHead(200, { 'Content-Type': mime[extname(filePath)] ?? 'application/octet-stream' })
    res.end(readFileSync(filePath))
  } catch (error) {
    res.writeHead(500)
    res.end(String(error))
  }
})
await new Promise((resolveListen) => server.listen(0, '127.0.0.1', resolveListen))
const appPort = server.address().port

const debugPort = await new Promise((resolvePort) => {
  const srv = createNetServer()
  srv.listen(0, '127.0.0.1', () => {
    const p = srv.address().port
    srv.close(() => resolvePort(p))
  })
})
const profile = mkdtempSync(join(tmpdir(), 'pulse-chrome-'))
const url = `http://127.0.0.1:${appPort}/sdks/javascript/test/browser-indexeddb.html`
const child = spawn(
  chrome,
  [
    '--headless=new',
    '--disable-gpu',
    '--no-sandbox',
    '--disable-dev-shm-usage',
    `--user-data-dir=${profile}`,
    `--remote-debugging-port=${debugPort}`,
    url,
  ],
  { stdio: ['ignore', 'ignore', 'pipe'] },
)
let stderr = ''
child.stderr.on('data', (chunk) => {
  if (stderr.length < 4000) stderr += String(chunk)
})

async function sleep(ms) {
  await new Promise((r) => setTimeout(r, ms))
}
async function findTarget() {
  for (let i = 0; i < 80; i++) {
    try {
      const res = await fetch(`http://127.0.0.1:${debugPort}/json/list`)
      const list = await res.json()
      const page = list.find(
        (t) =>
          t.type === 'page' &&
          t.webSocketDebuggerUrl &&
          String(t.url || '').includes('/sdks/javascript/test/browser-indexeddb.html'),
      )
      if (page) return page
    } catch {
      /* chrome starting */
    }
    await sleep(100)
  }
  return null
}

let okMarker = null
let failMarker = null
try {
  const target = await findTarget()
  if (!target) throw new Error('Chrome DevTools target unavailable')
  const ws = new WebSocket(target.webSocketDebuggerUrl)
  await new Promise((resolveOpen, rejectOpen) => {
    ws.addEventListener('open', resolveOpen, { once: true })
    ws.addEventListener('error', () => rejectOpen(new Error('WebSocket error')), { once: true })
  })
  let nextId = 1
  const call = (method, params = {}) =>
    new Promise((resolveCall, rejectCall) => {
      const id = nextId++
      const handler = (event) => {
        const msg = JSON.parse(event.data)
        if (msg.id !== id) return
        ws.removeEventListener('message', handler)
        if (msg.error) rejectCall(new Error(msg.error.message))
        else resolveCall(msg.result)
      }
      ws.addEventListener('message', handler)
      ws.send(JSON.stringify({ id, method, params }))
    })
  let text = ''
  for (let attempt = 0; attempt < 5; attempt++) {
    try {
      const evalResult = await call('Runtime.evaluate', {
        expression: `(async () => {
          for (let i = 0; i < 120; i++) {
            const text = document.getElementById('result')?.textContent || ''
            if (text.includes('INDEXEDDB_TESTS_OK') || text.includes('INDEXEDDB_TESTS_FAIL')) return text
            await new Promise((r) => setTimeout(r, 100))
          }
          return document.getElementById('result')?.textContent || 'TIMEOUT'
        })()`,
        awaitPromise: true,
        returnByValue: true,
      })
      text = String(evalResult?.result?.value ?? '')
      break
    } catch (error) {
      if (String(error).includes('Execution context was destroyed')) {
        await sleep(300)
        continue
      }
      throw error
    }
  }
  okMarker = text.match(/INDEXEDDB_TESTS_OK tests=(\d+)/)
  failMarker = text.match(/INDEXEDDB_TESTS_FAIL[^\n]*/)
  if (!okMarker && !failMarker) console.error('browser output:', text.slice(0, 500))
  ws.close()
} catch (error) {
  console.error('browser_indexeddb_check=failed', String(error))
  console.error(stderr.slice(-500))
} finally {
  child.kill('SIGKILL')
  server.close()
  try {
    rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 })
  } catch {
    /* temp profile cleanup best-effort */
  }
}
if (okMarker) {
  console.log(`browser_indexeddb_check=ok tests=${okMarker[1]} chrome=${chrome}`)
  process.exit(0)
}
if (failMarker) console.error(failMarker[0].slice(0, 1200))
console.error('browser_indexeddb_check=failed')
process.exit(1)
