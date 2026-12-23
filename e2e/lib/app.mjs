// Drives the real Lumen app (production build, native WebView2) over the
// WebView's DevTools port, with a scratch library. Never touches the user's
// own library: LUMEN_DATA_DIR is always set.
import { execFileSync, spawn } from 'node:child_process'
import { existsSync, mkdirSync } from 'node:fs'
import { delimiter, join } from 'node:path'
import puppeteer, { ElementHandle } from 'puppeteer-core'
import { waitForAppPage } from './webview.mjs'

export { usableGrid } from './webview.mjs'

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

/** Starts exe on dataDir and connects to its WebView. */
export async function launch({ exe, dataDir, port, env = {}, args = [], emulateFocus = true }) {
  if (!dataDir) throw new Error('launch needs a scratch dataDir: the real library is never used')
  mkdirSync(dataDir, { recursive: true })
  const started = Date.now()
  const inherited = { ...process.env }
  if (process.env.LUMEN_E2E_SYSTEM_PATH_ONLY === '1') {
    // A developer's compiler or Git installation must not supply a missing
    // runtime DLL during packaged acceptance. The harness keeps its own PATH.
    for (const key of Object.keys(inherited)) if (key.toLowerCase() === 'path') delete inherited[key]
    const windows = process.env.SystemRoot ?? 'C:\\Windows'
    inherited.PATH = [join(windows, 'System32'), windows].join(delimiter)
  }
  const proc = spawn(exe, args, {
    // Keep the launch flag for older builds. Current indexing probes also
    // set the scratch preference through the library service.
    env: {
      ...inherited,
      LUMEN_AI_ON_BATTERY: '1',
      ...env,
      LUMEN_DATA_DIR: dataDir,
      LUMEN_DEVTOOLS_PORT: String(port),
    },
    stdio: 'ignore',
    detached: false,
  })
  // A suite that throws must not leave its Lumen running.
  const reap = () => kill(proc)
  process.once('exit', reap)
  proc.once('exit', () => process.off('exit', reap))
  let browser
  try {
    await waitForAppPage(proc, port)
    browser = await puppeteer.connect({ browserURL: `http://127.0.0.1:${port}`, defaultViewport: null })
  } catch (e) {
    kill(proc)
    throw e
  }
  let page
  for (let i = 0; i < 100 && !page; i++) {
    page = (await browser.pages()).find((p) => p.url().startsWith('http'))
    if (!page) await sleep(100)
  }
  if (!page) {
    kill(proc)
    throw new Error('no app page')
  }
  // The user may be working in another application while a run goes on,
  // and a window Windows does not put in front receives no focus events: a
  // control that opens on focus, such as the search history, stays shut.
  // Focus emulation makes the page behave as the focused window does for as
  // long as the session stays attached. Fullscreen also needs the native
  // window in front, which only foreground() can give it.
  if (emulateFocus) {
    const focus = await page.createCDPSession()
    await focus.send('Emulation.setFocusEmulationEnabled', { enabled: true })
  }
  // A control can be drawn again between being found and being clicked (a
  // notice updating its actions). A locator finds it again; a handle fails.
  page.click = (selector, options) => page.locator(selector).click(options)
  return { proc, browser, page, started }
}

/**
 * Puppeteer clicks where an element is drawn, whether or not that point
 * takes input or the element is still moving. While a menu or dialog
 * closes, the page beneath it takes none, and a dock re-centres as its text
 * changes: a click made at once is lost or lands beside its control without
 * an error, and how long that lasts depends on the PC. Every element click
 * therefore first waits, as a person would, until the element rests and its
 * centre is its own. One that stays covered (a styled checkbox under its
 * label) is clicked after the wait, as before.
 */
const elementClick = ElementHandle.prototype.click
ElementHandle.prototype.click = async function (options) {
  await this.evaluate(async (element) => {
    const frame = () => new Promise((resolve) => requestAnimationFrame(resolve))
    const place = () => {
      const r = element.getBoundingClientRect()
      return [r.x, r.y, r.width, r.height]
    }
    const end = performance.now() + 1500
    for (let before = place(); performance.now() < end; ) {
      await frame()
      const now = place()
      const hit = document.elementFromPoint(now[0] + now[2] / 2, now[1] + now[3] / 2)
      if (now.every((value, i) => value === before[i]) && hit && (element.contains(hit) || hit.contains(element)) && hit !== document.documentElement) return
      before = now
    }
  }).catch(() => undefined) // detached or navigating: the click reports it
  return elementClick.call(this, options)
}

// Only this run's own process tree: never another Lumen on the PC.
function kill(proc) {
  try {
    execFileSync('taskkill', ['/PID', String(proc.pid), '/T', '/F'], { stdio: 'ignore' })
  } catch {
    /* gone */
  }
}

/** Closes the app gracefully (no /F), then waits for it to exit. */
export async function close(app) {
  try {
    await app.browser.disconnect()
  } catch {
    /* already gone */
  }
  try {
    execFileSync('taskkill', ['/PID', String(app.proc.pid)], { stdio: 'ignore' })
  } catch {
    /* already gone */
  }
  for (let i = 0; i < 100 && app.proc.exitCode === null; i++) await sleep(100)
  if (app.proc.exitCode === null) kill(app.proc)
  await sleep(500)
}

/**
 * Reloads a page that has nothing left to load. A reload abandons the
 * requests still in flight: the app reports each as a failed fetch, and Chrome
 * may never say how they ended, so Puppeteer counts them for good and no later
 * waitForNetworkIdle can finish.
 */
export async function reload(page) {
  await page.waitForNetworkIdle()
  return page.reload()
}

/** Calls a bound service method by name from the page, as the bridge does. */
export function call(page, method, ...args) {
  return page.evaluate(
    async (method, args) => {
      const id = `${Date.now()}-${Math.random().toString(36).slice(2)}`
      const r = await fetch('/wails/runtime', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'x-wails-client-id': `e2e-${id}` },
        body: JSON.stringify({ object: 0, method: 0, args: { 'call-id': id, methodName: method, args } }),
      })
      const text = await r.text()
      if (!r.ok) throw new Error(`${method}: ${text}`)
      try {
        return JSON.parse(text)
      } catch {
        return text
      }
    },
    method,
    args,
  )
}

const service =
  (name) =>
  (page, method, ...args) =>
    call(page, `lumen/services.${name}.${method}`, ...args)
export const compression = service('CompressionService')
export const lib = service('LibraryService')
export const media = service('MediaService')
export const search = service('SearchService')
export const people = service('PeopleService')
export const system = service('SystemService')
export const updates = service('UpdateService')

/** Lets indexing run whatever else the PC is doing, as a test needs. */
export async function unthrottle(page) {
  await lib(page, 'SetPauseBusy', false)
  await lib(page, 'SetIdleOnly', false)
}

/** Waits until indexing has nothing left: metadata and thumbnails, and with ai the embeddings and faces too. */
export async function waitIndexed(page, { timeout = 1_800_000, ai = false, atLeast = 1, log } = {}) {
  const start = Date.now()
  let last = ''
  for (;;) {
    const p = await lib(page, 'Progress')
    const left = (p.metadata ?? 0) + (p.thumbnail ?? 0) + (ai ? (p.embedding ?? 0) + (p.faces ?? 0) : 0)
    if (log) {
      const line = `scan=${p.scanning} total=${p.total} meta=${p.metadata} thumb=${p.thumbnail} embed=${p.embedding} faces=${p.faces} errors=${p.errors}`
      if (line !== last) log(`${((Date.now() - start) / 1000).toFixed(0)}s ${line}`)
      last = line
    }
    if (!p.scanning && left === 0 && p.total >= atLeast) return p
    if (Date.now() - start > timeout) throw new Error(`indexing did not finish: ${JSON.stringify(p)}`)
    await sleep(1000)
  }
}

export function ensureDir(dir) {
  if (!existsSync(dir)) mkdirSync(dir, { recursive: true })
  return dir
}

/** Sets the window's inner size through the DevTools protocol. */
export async function resize(page, width, height) {
  const session = await page.createCDPSession()
  const { windowId } = await session.send('Browser.getWindowForTarget')
  await session.send('Browser.setWindowBounds', { windowId, bounds: { windowState: 'normal' } })
  // A window that is still opening can drop the request without an error and
  // go on reporting the bounds it was asked for, so the suite would run at
  // the wrong width. Ask until the page itself has the size.
  let size = []
  for (let i = 0; i < 30; i++) {
    await session.send('Browser.setWindowBounds', { windowId, bounds: { width, height } })
    await sleep(100)
    size = await page.evaluate(() => [window.outerWidth, window.outerHeight])
    if (Math.abs(size[0] - width) <= 2 && Math.abs(size[1] - height) <= 2) break
  }
  await session.detach()
  if (Math.abs(size[0] - width) > 2 || Math.abs(size[1] - height) > 2)
    console.warn(`resize: asked for ${width}x${height}, the window stayed ${size.join('x')}`)
  await sleep(300)
}

/**
 * Brings the app's own window to the front. WebView2 refuses fullscreen to a
 * window that is not in the foreground, and the user may be working in
 * another application while a run goes on, so a step that enters fullscreen
 * calls this first. Windows lets only the foreground thread hand the
 * foreground on: the script joins that thread's input queue for the call
 * instead of sending keystrokes another window would receive.
 */
export function foreground(app) {
  const script = `
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class LumenForeground {
  [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr window, IntPtr process);
  [DllImport("kernel32.dll")] public static extern uint GetCurrentThreadId();
  [DllImport("user32.dll")] public static extern bool AttachThreadInput(uint from, uint to, bool attach);
  [DllImport("user32.dll")] public static extern bool IsIconic(IntPtr window);
  [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr window, int command);
  [DllImport("user32.dll")] public static extern bool BringWindowToTop(IntPtr window);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr window);
}
'@
$window = (Get-Process -Id ${app.proc.pid}).MainWindowHandle
if ($window -eq [IntPtr]::Zero) { 'no-window'; exit }
if ([LumenForeground]::GetForegroundWindow() -ne $window) {
  $self = [LumenForeground]::GetCurrentThreadId()
  $front = [LumenForeground]::GetWindowThreadProcessId([LumenForeground]::GetForegroundWindow(), [IntPtr]::Zero)
  $joined = $front -ne 0 -and $front -ne $self -and [LumenForeground]::AttachThreadInput($self, $front, $true)
  if ([LumenForeground]::IsIconic($window)) { [void][LumenForeground]::ShowWindow($window, 9) }
  [void][LumenForeground]::BringWindowToTop($window)
  [void][LumenForeground]::SetForegroundWindow($window)
  if ($joined) { [void][LumenForeground]::AttachThreadInput($self, $front, $false) }
}
if ([LumenForeground]::GetForegroundWindow() -eq $window) { 'front' } else { 'behind' }`
  const state = execFileSync('powershell', ['-NoProfile', '-Command', script]).toString().trim()
  if (state !== 'front') throw new Error(`the Lumen window could not be brought to the front (${state})`)
}

/** Moves the app's router to path, as a link would, without reloading the page. */
export async function go(page, path, wait = 1000) {
  await page.evaluate((path) => {
    history.pushState({}, '', path)
    window.dispatchEvent(new PopStateEvent('popstate'))
  }, path)
  await sleep(wait)
}

/** Memory of the app and its WebView2 processes (the app's process tree). */
export function memoryMB(pid) {
  const script = `
${processTree(pid)}
$sum = 0; $priv = 0
foreach ($id in $ids) { $p = Get-Process -Id $id -ErrorAction SilentlyContinue; if ($p) { $sum += $p.WorkingSet64; $priv += $p.PrivateMemorySize64 } }
"$([math]::Round($sum/1MB)) $([math]::Round($priv/1MB)) $($ids.Count)"`
  const [ws, priv, n] = execFileSync('powershell', ['-NoProfile', '-Command', script])
    .toString()
    .trim()
    .split(' ')
    .map(Number)
  return { workingSetMB: ws, privateMB: priv, processes: n }
}

/** PowerShell shared by point samples and continuous performance counters. */
export function processTree(pid) {
  if (!Number.isSafeInteger(pid) || pid <= 0) throw new Error('invalid scratch process id')
  return `
$all = Get-CimInstance Win32_Process | Select-Object ProcessId, ParentProcessId
$ids = New-Object System.Collections.Generic.List[int]
$ids.Add(${pid})
for ($i = 0; $i -lt $ids.Count; $i++) { foreach ($p in $all) { if ($p.ParentProcessId -eq $ids[$i] -and -not $ids.Contains([int]$p.ProcessId)) { $ids.Add([int]$p.ProcessId) } } }`
}
