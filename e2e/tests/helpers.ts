import { spawn, spawnSync, type ChildProcess } from 'node:child_process'
import fs from 'node:fs'
import http from 'node:http'
import path from 'node:path'
import { expect, type Locator, type Page } from '@playwright/test'

/** Fails the test on console errors and uncaught page errors. Call before goto. */
export function collectErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(`console: ${m.text()}`)
  })
  page.on('pageerror', (e) => errors.push(`pageerror: ${e.message}`))
  return errors
}

/** Opens a hash route and waits until the dashboard has live data. */
export async function openApp(page: Page, route = '/') {
  await page.goto(`/#${route}`)
}

/** The dashboard is loaded and connected to a supervisord 4.x. */
export async function waitForDashboard(page: Page) {
  await openApp(page, '/')
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  await expect(page.getByText(/supervisord 4\.\d+/).first()).toBeVisible()
  await expect(page.getByRole('link', { name: 'reports.ini', exact: true })).toBeVisible()
}

/** The row of a process on the dashboard (by its menu button's label). */
export function processRow(page: Page, fullName: string): Locator {
  return page.locator('.row.proc').filter({ has: page.getByRole('button', { name: `Actions for ${fullName}` }) })
}

/** Waits until a process shows the given state on the dashboard, as its word reads there ("Running"). */
export async function expectState(page: Page, fullName: string, state: string | RegExp, timeout = 15_000) {
  await expect(processRow(page, fullName)).toContainText(state, { timeout })
}

/**
 * Opens a process's ⋯ menu and clicks an item. A menu closes when its button
 * moves, which happens while a dashboard that just opened is still filling
 * in: then it is opened again, as a person would.
 */
export async function processAction(page: Page, fullName: string, item: string) {
  const choice = page.getByRole('menuitem', { name: new RegExp(`^${item}`) })
  await expect(async () => {
    if (!(await choice.isVisible())) await page.getByRole('button', { name: `Actions for ${fullName}` }).click({ timeout: 5_000 })
    await choice.click({ timeout: 2_000 })
  }).toPass({ timeout: 20_000 })
}

/** Calls the sandbox supervisord directly (XML-RPC over its unix socket), as supervisorctl would: outside Visor. */
export async function supervisorCall(method: string, ...params: string[]): Promise<string> {
  const args = params.map((p) => `<param><value><string>${p}</string></value></param>`).join('')
  const body = `<?xml version="1.0"?><methodCall><methodName>${method}</methodName><params>${args}</params></methodCall>`
  return new Promise<string>((resolve, reject) => {
    const req = http.request(
      { socketPath: '/tmp/visor-e2e/s.sock', path: '/RPC2', method: 'POST', headers: { 'Content-Type': 'text/xml', 'Content-Length': Buffer.byteLength(body) } },
      (res) => {
        let data = ''
        res.setEncoding('utf8')
        res.on('data', (c) => (data += c))
        res.on('end', () => resolve(data))
      },
    )
    req.on('error', reject)
    req.end(body)
  })
}

/** Every process's info from the sandbox supervisord (XML-RPC over its unix socket), as raw <struct> bodies. */
async function allProcessInfo(): Promise<string[]> {
  const body = '<?xml version="1.0"?><methodCall><methodName>supervisor.getAllProcessInfo</methodName></methodCall>'
  const xml = await new Promise<string>((resolve, reject) => {
    const req = http.request(
      { socketPath: '/tmp/visor-e2e/s.sock', path: '/RPC2', method: 'POST', headers: { 'Content-Type': 'text/xml', 'Content-Length': Buffer.byteLength(body) } },
      (res) => {
        let data = ''
        res.setEncoding('utf8')
        res.on('data', (c) => (data += c))
        res.on('end', () => resolve(data))
      },
    )
    req.on('error', reject)
    req.end(body)
  })
  return xml.split('<struct>').slice(1)
}

const field = (s: string, name: string, type = 'string') => s.match(new RegExp(`<name>${name}</name>\\s*<value><${type}>([^<]*)</${type}>`))?.[1]

/** Each process's "group:name", from a struct. */
const fullName = (s: string) => {
  const group = field(s, 'group')
  const name = field(s, 'name')
  return group && name ? `${group}:${name}` : ''
}

/**
 * Asks the sandbox supervisord directly (XML-RPC over its unix socket) for
 * every process's state, so a test can check what really happened, not just
 * what the dashboard shows.
 */
export async function supervisorStates(): Promise<Record<string, string>> {
  const states: Record<string, string> = {}
  for (const s of await allProcessInfo()) {
    const state = field(s, 'statename')
    if (fullName(s) && state) states[fullName(s)] = state
  }
  return states
}

/** Every process's PID from the sandbox supervisord (0 when not running), to tell a restart happened. */
export async function supervisorPids(): Promise<Record<string, number>> {
  const pids: Record<string, number> = {}
  for (const s of await allProcessInfo()) if (fullName(s)) pids[fullName(s)] = Number(field(s, 'pid', 'int') ?? 0)
  return pids
}

/** The config row of a file on the dashboard. */
export function configRow(page: Page, fileName: string): Locator {
  return page.locator('.cfg-row').filter({ has: page.getByRole('link', { name: fileName, exact: true }) })
}

/**
 * Takes a config file out of supervisor through the dashboard's menu
 * ("Remove from supervisor": stops its programs, moves the file into Visor's
 * backups, removes its groups). Specs that create a config call this to leave
 * the sandbox as they found it. Does nothing when the file is already gone.
 */
export async function removeConfig(page: Page, path: string) {
  const { existsSync } = await import('node:fs')
  if (!existsSync(path)) return
  const fileName = path.split('/').pop()!
  await openApp(page, '/')
  await expect(configRow(page, fileName)).toBeVisible()
  await configRow(page, fileName).getByRole('button', { name: `Actions for ${fileName}` }).click()
  await page.getByRole('menuitem', { name: /^Remove from supervisor/ }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Remove from supervisor' }).click()
  await expect.poll(() => existsSync(path), { timeout: 20_000 }).toBe(false)
}

/**
 * Writes a sandbox config back to its original content and, when that
 * leaves supervisord running something else (a test that failed after
 * applying an edit), applies it from the dashboard's banner, so later specs
 * see no "changed on disk" banner. With `always`, it looks for the banner
 * even when the file already had its original content.
 */
export async function restoreConfig(page: Page, path: string, original: string, always = false) {
  const { readFileSync, writeFileSync } = await import('node:fs')
  const changed = readFileSync(path, 'utf8') !== original
  if (changed) writeFileSync(path, original)
  if (!changed && !always) return
  await waitForDashboard(page)
  const banner = page.getByRole('status').filter({ hasText: 'changed on disk' })
  try {
    await banner.waitFor({ timeout: 3_000 })
  } catch {
    return
  }
  await banner.getByRole('button', { name: 'Apply changes' }).click()
  // A comment-only difference (or a banner from just before the write) has
  // nothing supervisord would apply: no confirmation then.
  const confirm = page.getByRole('alertdialog').getByRole('button', { name: 'Apply changes' })
  const nothing = page.getByRole('status').filter({ hasText: 'Nothing to apply' })
  await expect(confirm.or(nothing)).toBeVisible()
  if (await confirm.isVisible()) await confirm.click()
  await expect(banner).toBeHidden()
}

/**
 * The words that depend on the OS (frontend/src/lib/platform.ts). The shared
 * Visor runs with VISOR_PLATFORM=linux (playwright.config.ts), so specs use
 * WORDS.linux; platform.spec.ts starts a macOS one to check WORDS.darwin.
 */
export const WORDS = {
  linux: {
    mod: 'Control',
    newConfigHint: 'Ctrl+N',
    findHint: 'Ctrl+F',
    reveal: 'Show in file manager',
    savedPassword: 'Saved in your keyring',
    keptPassword: /Kept in your keyring/,
    countSwitch: 'Show the unread count on the tray icon',
    loginUnsupported: /the package or the AppImage/,
    noBanners: 'This build can’t show desktop banners',
    ready: 'Your computer is ready',
    local: 'This computer',
  },
  darwin: {
    mod: 'Meta',
    newConfigHint: '⌘N',
    findHint: '⌘F',
    reveal: 'Reveal in Finder',
    savedPassword: 'Saved in your Keychain',
    keptPassword: /Kept in your Keychain/,
    countSwitch: 'Show the unread count in the menu bar',
    loginUnsupported: /installed Visor\.app/,
    noBanners: 'This build can’t show macOS banners',
    ready: 'Your Mac is ready',
    local: 'This Mac',
  },
} as const
export type Platform = keyof typeof WORDS
export const words = WORDS.linux

const ROOT = path.resolve(import.meta.dirname, '../..')
const BIN = path.join(ROOT, 'bin/visor-e2e')
export const SANDBOX = '/tmp/visor-e2e'

export interface Visor {
  url: string
  stop: () => Promise<void>
}

/**
 * Starts a server-mode Visor of its own beside the shared one, on a fresh
 * state folder under the e2e sandbox (which serve.sh removes); stop() ends
 * it by its own process handle.
 */
export async function startVisor(name: string, port: number, config: string, onboarded = false, platform: Platform = 'linux', keep = false, env: Record<string, string> = {}): Promise<Visor> {
  const dir = path.join(SANDBOX, `doctor-${name}`)
  if (!keep) fs.rmSync(dir, { recursive: true, force: true }) // keep: a relaunch, on the state the last run left
  fs.mkdirSync(path.join(dir, 'state'), { recursive: true })
  if (onboarded) fs.writeFileSync(path.join(dir, 'state', 'settings.json'), '{"onboarded":true}\n')
  const child: ChildProcess = spawn(BIN, [], {
    env: {
      ...process.env,
      VISOR_CONFIG: config,
      VISOR_STATE_DIR: path.join(dir, 'state'),
      WAILS_SERVER_HOST: '127.0.0.1',
      WAILS_SERVER_PORT: String(port),
      VISOR_PLATFORM: platform,
      ...env,
    },
    stdio: 'ignore',
  })
  const exited = new Promise<void>((resolve) => child.once('exit', () => resolve()))
  const url = `http://127.0.0.1:${port}`
  await expect(async () => {
    const res = await fetch(url)
    expect(res.ok).toBe(true)
  }).toPass({ timeout: 20_000 })
  return {
    url,
    stop: async () => {
      child.kill('SIGTERM')
      await exited
    },
  }
}

/**
 * A config whose supervisord isn't running (nothing listens on its socket).
 * Start supervisord in Doctor really starts it, as a daemon in this folder;
 * stopSupervisord stops it by the PID in its pid file. `extra` is added to
 * the config (e.g. a broken program, so it fails to start).
 */
export function downConfig(name = 'doctor-down-conf', extra = ''): string {
  const dir = path.join(SANDBOX, name)
  fs.rmSync(dir, { recursive: true, force: true })
  fs.mkdirSync(path.join(dir, 'conf.d'), { recursive: true })
  const conf = path.join(dir, 'supervisord.conf')
  fs.writeFileSync(
    conf,
    [
      '[unix_http_server]',
      `file=${dir}/s.sock`,
      '',
      '[supervisord]',
      `pidfile=${dir}/supervisord.pid`,
      `logfile=${dir}/supervisord.log`,
      `childlogdir=${dir}`,
      '',
      '[rpcinterface:supervisor]',
      'supervisor.rpcinterface_factory = supervisor.rpcinterface:make_main_rpcinterface',
      '',
      '[include]',
      `files=${dir}/conf.d/*.ini`,
      extra,
    ].join('\n'),
  )
  return conf
}

/** Stops a supervisord Doctor started, by its own PID, and waits for it to go. */
export async function stopSupervisord(conf: string) {
  const pidFile = path.join(path.dirname(conf), 'supervisord.pid')
  if (!fs.existsSync(pidFile)) return
  const pid = Number(fs.readFileSync(pidFile, 'utf8').trim())
  if (!pid) return
  try {
    process.kill(pid, 'SIGTERM')
  } catch {
    return // already gone
  }
  await expect(() => {
    let alive = true
    try {
      process.kill(pid, 0)
    } catch {
      alive = false
    }
    expect(alive).toBe(false)
  }).toPass({ timeout: 15_000 })
}

/**
 * A stand-in Homebrew in a folder of its own (VISOR_TEST_BREW), which only
 * the server build looks at. `brew install supervisor` takes a moment and
 * adds a supervisord and its config; `brew services start` starts it there.
 */
export function standInBrew(name: string): { prefix: string; conf: string; env: Record<string, string> } {
  const prefix = path.join(SANDBOX, name)
  fs.rmSync(prefix, { recursive: true, force: true })
  fs.mkdirSync(path.join(prefix, 'bin'), { recursive: true })
  fs.copyFileSync(path.join(ROOT, 'e2e/scripts/brew'), path.join(prefix, 'bin/brew'))
  fs.chmodSync(path.join(prefix, 'bin/brew'), 0o755)
  return { prefix, conf: path.join(prefix, 'etc/supervisord.conf'), env: { VISOR_TEST_BREW: prefix } }
}

/** Keeps pictures of a page, light and dark, in VISOR_SHOTS (for the design canvas); without it, nothing. */
export async function shot(page: Page, name: string) {
  const dir = process.env.VISOR_SHOTS
  if (!dir) return
  fs.mkdirSync(dir, { recursive: true })
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' })
    await page.screenshot({ path: path.join(dir, `${name}-${scheme}.png`) })
  }
  await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' })
}

/**
 * Starts a supervisord on conf and shuts its socket, as the one of root's is
 * shut: Visor is told "permission denied". The stand-in administrator
 * (VISOR_TEST_ADMIN) treats it as root's.
 */
export async function startClosed(conf: string) {
  const r = spawnSync('supervisord', ['-c', conf], { encoding: 'utf8' })
  expect(r.status, r.stdout + r.stderr).toBe(0)
  const sock = path.join(path.dirname(conf), 's.sock')
  await expect.poll(() => fs.existsSync(sock)).toBe(true)
  await expect.poll(() => fs.existsSync(path.join(path.dirname(conf), 'supervisord.pid'))).toBe(true)
  fs.chmodSync(sock, 0)
}

// --- MCP (M9) ---------------------------------------------------------------

/** The e2e Visor's MCP endpoint (serve.sh sets VISOR_MCP_PORT=8768). */
export const MCP_URL = 'http://127.0.0.1:8768/mcp'

export class McpHttpError extends Error {
  constructor(public status: number, body: string) {
    super(`MCP HTTP ${status}: ${body}`)
  }
}

/** One JSON-RPC response from a Streamable HTTP reply (JSON or an SSE stream). */
function rpcResult(contentType: string, body: string): { result?: Record<string, unknown>; error?: { message: string } } {
  if (contentType.includes('text/event-stream')) {
    const data = body.split('\n').filter((l) => l.startsWith('data:')).map((l) => l.slice(5).trim()).filter(Boolean)
    return JSON.parse(data[data.length - 1])
  }
  return JSON.parse(body)
}

/**
 * mcpCall calls one MCP tool the way an AI tool does: initialize, initialized,
 * then tools/call, with the bearer token. It returns the tool's text and
 * whether it was an error; a refused request throws McpHttpError.
 */
export async function mcpCall(token: string, tool: string, args: Record<string, unknown> = {}, client = 'e2e-test'): Promise<{ text: string; isError: boolean }> {
  const base: Record<string, string> = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json', Accept: 'application/json, text/event-stream' }
  const post = async (headers: Record<string, string>, body: unknown) => {
    const res = await fetch(MCP_URL, { method: 'POST', headers: { ...base, ...headers }, body: JSON.stringify(body) })
    const text = await res.text()
    if (!res.ok) throw new McpHttpError(res.status, text)
    return { res, text }
  }
  const init = await post({}, {
    jsonrpc: '2.0', id: 1, method: 'initialize',
    params: { protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: client, version: '1' } },
  })
  const session = init.res.headers.get('mcp-session-id') ?? ''
  const version = String(rpcResult(init.res.headers.get('content-type') ?? '', init.text).result?.protocolVersion ?? '2025-06-18')
  const h = { 'Mcp-Session-Id': session, 'Mcp-Protocol-Version': version }
  await post(h, { jsonrpc: '2.0', method: 'notifications/initialized' })
  const call = await post(h, { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: tool, arguments: args } })
  const msg = rpcResult(call.res.headers.get('content-type') ?? '', call.text)
  if (msg.error) return { text: msg.error.message, isError: true }
  const content = (msg.result?.content as { type: string; text?: string }[] | undefined) ?? []
  return { text: content.map((c) => c.text ?? '').join(''), isError: !!msg.result?.isError }
}

/** The MCP page's token (the page must be open). */
export async function mcpToken(page: Page): Promise<string> {
  return page.getByLabel('Access token').inputValue()
}

/** Fills Add a server for the e2e SSH server (bin/visor-e2e-ssh) in front of the sandbox supervisord. */
export async function fillServerForm(page: Page, name: string): Promise<Locator> {
  const form = page.getByRole('dialog', { name: 'Add a server' })
  await form.getByLabel('Name', { exact: true }).fill(name)
  await form.getByLabel('Host', { exact: true }).fill('127.0.0.1')
  await form.getByLabel('Port', { exact: true }).fill('8767')
  await form.getByLabel('User', { exact: true }).fill('e2e')
  await form.getByLabel('Password', { exact: true }).fill('e2e')
  await form.getByText('Advanced: config path, jump host, notifications').click()
  await form.getByLabel('Config path').fill('/tmp/visor-e2e/supervisord.conf')
  return form
}
