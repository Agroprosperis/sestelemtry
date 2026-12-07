#!/usr/bin/env node
// Shots of the block's stand (docs ems_offgrid_block_ui.md §12.1): every
// state at 1352, 940 and 358 px, both themes, 2 inputs and 1 where the
// state has it, plus the extra widths of its states; named like
// 03-940-light-2.png. Builds web/stand on its own, serves it locally and
// drives headless Chrome over the DevTools protocol. --motion records the
// motion instead: states 1, 14, 18, 20, 25 and the panels of 24 at 1352 px,
// dark, 2 inputs, 6 s each, as MP4 (needs ffmpeg).
//
//   node scripts/block_stand/shoot.mjs [--out DIR] [--only 01,25] [--no-build] [--motion]

import { execFileSync, spawn } from 'node:child_process'
import { createServer } from 'node:http'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, extname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const WEB = join(ROOT, 'web')
const args = process.argv.slice(2)
const arg = (name, def) => {
  const i = args.indexOf(name)
  return i >= 0 ? args[i + 1] : def
}
const OUT = resolve(arg('--out', join(tmpdir(), 'block-stand-shots')))
const ONLY = arg('--only', '')
  .split(',')
  .filter(Boolean)
const DIST = join(tmpdir(), 'block-stand-dist')
const MOTION = args.includes('--motion')
const MOTION_STATES = ['01', '14', '18', '20', '25', '24-1', '24-2', '24-3', '24-4']
const CHROME = process.env.CHROME ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'

function shots(states) {
  if (MOTION) return states.s.filter((s) => MOTION_STATES.includes(s.n) && (!ONLY.length || ONLY.includes(s.n))).map((s) => ({ n: s.n, w: 1352, theme: 'dark', i: 2 }))
  const list = []
  for (const s of states.s) {
    if (ONLY.length && !ONLY.includes(s.n)) continue
    const inputs = s.one ? [2, 1] : [2]
    for (const w of states.w) for (const theme of ['dark', 'light']) for (const i of inputs) list.push({ n: s.n, w, theme, i })
    for (const [w, ns] of Object.entries(states.x)) {
      if (!ns.includes(s.n)) continue
      const themes = Number(w) === 300 ? ['dark'] : ['dark', 'light']
      for (const theme of themes) list.push({ n: s.n, w: Number(w), theme, i: 2 })
    }
  }
  return list
}

if (!args.includes('--no-build') || !existsSync(join(DIST, 'index.html'))) {
  execFileSync('npx', ['vite', 'build', 'stand', '--config', 'vite.config.ts', '--outDir', DIST, '--emptyOutDir', '--base', './', '--logLevel', 'warn'], {
    cwd: WEB,
    stdio: 'inherit',
  })
}

const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.woff2': 'font/woff2', '.woff': 'font/woff', '.svg': 'image/svg+xml', '.png': 'image/png' }
const server = createServer((req, res) => {
  const path = decodeURIComponent(new URL(req.url, 'http://x').pathname)
  const file = join(DIST, path === '/' ? 'index.html' : path)
  if (!file.startsWith(DIST) || !existsSync(file)) {
    res.writeHead(404).end()
    return
  }
  res.writeHead(200, { 'content-type': TYPES[extname(file)] ?? 'application/octet-stream' }).end(readFileSync(file))
})
await new Promise((r) => server.listen(0, '127.0.0.1', r))
const base = `http://127.0.0.1:${server.address().port}/`

const profile = mkdtempSync(join(tmpdir(), 'block-stand-chrome-'))
const chrome = spawn(CHROME, ['--headless=new', '--remote-debugging-port=0', '--user-data-dir=' + profile, '--hide-scrollbars', '--force-color-profile=srgb', 'about:blank'], {
  stdio: ['ignore', 'ignore', 'pipe'],
})
const wsUrl = await new Promise((ok, fail) => {
  let buf = ''
  chrome.stderr.on('data', (d) => {
    buf += d
    const m = buf.match(/DevTools listening on (ws:\/\/\S+)/)
    if (m) ok(m[1])
  })
  chrome.on('exit', () => fail(new Error('chrome exited')))
})

const ws = new WebSocket(wsUrl)
await new Promise((r) => ws.addEventListener('open', r))
let seq = 0
const pending = new Map()
const waiters = []
const frames = []
ws.addEventListener('message', (e) => {
  const m = JSON.parse(e.data)
  if (m.id && pending.has(m.id)) {
    const { ok, fail } = pending.get(m.id)
    pending.delete(m.id)
    if (m.error) fail(new Error(m.error.message))
    else ok(m.result)
  } else if (m.method === 'Page.screencastFrame') {
    frames.push({ data: m.params.data, t: m.params.metadata.timestamp })
    ws.send(JSON.stringify({ id: ++seq, method: 'Page.screencastFrameAck', params: { sessionId: m.params.sessionId }, sessionId: m.sessionId }))
  } else if (m.method) {
    for (const w of [...waiters]) if (w.method === m.method && w.session === m.sessionId) waiters.splice(waiters.indexOf(w), 1) && w.ok(m.params)
  }
})
const send = (method, params = {}, sessionId) =>
  new Promise((ok, fail) => {
    const id = ++seq
    pending.set(id, { ok, fail })
    ws.send(JSON.stringify({ id, method, params, sessionId }))
  })
const once = (method, session) => new Promise((ok) => waiters.push({ method, session, ok }))

const { targetId } = await send('Target.createTarget', { url: 'about:blank' })
const { sessionId: S } = await send('Target.attachToTarget', { targetId, flatten: true })
await send('Page.enable', {}, S)

mkdirSync(OUT, { recursive: true })
const first = once('Page.loadEventFired', S)
await send('Page.navigate', { url: base + '?bare=1' }, S)
await first
const { result: meta } = await send('Runtime.evaluate', { expression: 'JSON.stringify(window.STAND)', returnByValue: true }, S)
const list = shots(JSON.parse(meta.value))
let done = 0
for (const s of list) {
  await send('Emulation.setDeviceMetricsOverride', { width: s.w + 32, height: 900, deviceScaleFactor: 1, mobile: false }, S)
  const loaded = once('Page.loadEventFired', S)
  await send('Page.navigate', { url: `${base}?state=${s.n}&w=${s.w}&theme=${s.theme}&inputs=${s.i}&bare=1${MOTION ? '&motion=1' : ''}` }, S)
  await loaded
  const { result } = await send(
    'Runtime.evaluate',
    {
      expression:
        "document.fonts.ready.then(()=>new Promise(r=>setTimeout(r,400))).then(()=>{const b=document.querySelector('.stand-block').getBoundingClientRect();return JSON.stringify([b.x,b.y,b.width,b.height,document.fonts.check('14px Inter')])})",
      awaitPromise: true,
      returnByValue: true,
    },
    S,
  )
  const [x, y, width, height, inter] = JSON.parse(result.value)
  if (!inter) throw new Error('Inter is not loaded')
  if (MOTION) {
    await record(s, { x, y, width, height })
    done++
    continue
  }
  const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: true, clip: { x, y, width, height, scale: 1 } }, S)
  writeFileSync(join(OUT, `${s.n}-${s.w}-${s.theme}-${s.i}.png`), Buffer.from(shot.data, 'base64'))
  done++
}

// record takes the screencast of the block for 6 s and makes an MP4 with
// each frame held as long as Chrome held it.
async function record(s, box) {
  await send('Emulation.setDeviceMetricsOverride', { width: Math.ceil(box.x + box.width), height: Math.ceil(box.y + box.height), deviceScaleFactor: 1, mobile: false }, S)
  await new Promise((r) => setTimeout(r, 500))
  frames.length = 0
  await send('Page.startScreencast', { format: 'png', everyNthFrame: 1, maxWidth: Math.ceil(box.x + box.width), maxHeight: Math.ceil(box.y + box.height) }, S)
  await new Promise((r) => setTimeout(r, 6000))
  await send('Page.stopScreencast', {}, S)
  // The frames of the page as it was before the resize are dropped.
  const size = (f) => Buffer.from(f.data, 'base64').readUInt32BE(16)
  const last = size(frames[frames.length - 1])
  const kept = frames.filter((f) => size(f) === last)
  frames.splice(0, frames.length, ...kept)
  const dir = mkdtempSync(join(tmpdir(), 'block-stand-frames-'))
  const list = frames.map((f, i) => {
    writeFileSync(join(dir, `f${String(i).padStart(4, '0')}.png`), Buffer.from(f.data, 'base64'))
    const next = frames[i + 1]?.t ?? f.t + 1 / 30
    return `file 'f${String(i).padStart(4, '0')}.png'\nduration ${(next - f.t).toFixed(4)}`
  })
  writeFileSync(join(dir, 'list.txt'), list.join('\n') + '\n')
  // A frame may come smaller than the page: crop in the frame's pixels.
  const k = last / Math.ceil(box.x + box.width)
  const even = (v) => Math.floor((v * k) / 2) * 2
  const crop = `crop=${even(box.width)}:${even(box.height)}:${Math.round(box.x * k)}:${Math.round(box.y * k)}`
  execFileSync('ffmpeg', ['-loglevel', 'error', '-y', '-f', 'concat', '-safe', '0', '-i', join(dir, 'list.txt'), '-vf', crop + ',fps=30', '-pix_fmt', 'yuv420p', join(OUT, `${s.n}-${s.w}-${s.theme}-${s.i}.mp4`)])
  rmSync(dir, { recursive: true, force: true })
}

ws.close()
const exited = new Promise((r) => chrome.once('exit', r))
chrome.kill()
await exited
server.close()
rmSync(profile, { recursive: true, force: true })
console.log(`${done} ${MOTION ? 'recordings' : 'shots'} in ${OUT}`)
