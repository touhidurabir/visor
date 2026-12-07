import fs from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { collectErrors, fillServerForm, SANDBOX, startVisor, type Visor } from './helpers'

// Visor used with remote servers only: no supervisord answers on this
// computer (its config doesn't exist), and the servers are reached anyway.
// The steps share one state dir, so they run in order.
test.describe.configure({ mode: 'serial' })

const PORT = 8783
const NO_CONFIG = `${SANDBOX}/remote-only-conf/supervisord.conf`
const NAME = 'only box'

let visor: Visor
const launch = (keep: boolean) => startVisor('remote-only', PORT, NO_CONFIG, false, 'linux', keep)
const tabs = (page: Page) => page.getByRole('tablist', { name: 'Servers' }).getByRole('tab')
const savedId = () => (JSON.parse(fs.readFileSync(`${SANDBOX}/doctor-remote-only/state/servers.json`, 'utf8')).servers as { id: string }[])[0].id

test.describe('remote servers only', () => {
  test.beforeAll(async () => {
    fs.rmSync(`${SANDBOX}/remote-only-conf`, { recursive: true, force: true })
    visor = await launch(false)
  })
  test.afterAll(() => visor.stop())

  test('first launch: going to Remote servers finishes setup', async ({ page }) => {
    const errors = collectErrors(page)
    await page.goto(visor.url + '/#/servers')
    await expect(page.getByRole('heading', { level: 1, name: 'Remote servers' })).toBeVisible({ timeout: 15_000 })
    await expect(page.getByRole('heading', { name: 'Add your first server' })).toBeVisible()
    await expect(page.getByRole('heading', { name: 'This computer isn’t set up' })).toBeVisible()
    await expect(tabs(page)).toHaveCount(1)
    await expect(tabs(page).first()).toContainText('Not set up')
    // Its dashboard says the same, and nothing on it looks broken.
    await page.getByRole('link', { name: 'Dashboard' }).click()
    await expect(page.getByRole('heading', { name: 'This computer isn’t set up' })).toBeVisible()
    await expect(page.getByRole('alert')).toHaveCount(0)
    await expect(page.getByText('Configs and processes')).toHaveCount(0)
    await page.getByRole('link', { name: /^Settings/ }).click()
    const connection = page.getByRole('group', { name: 'Connection (This computer)' })
    await expect(connection).toContainText('Not set up')
    await expect(connection).not.toContainText('Connecting…')
    expect(errors).toEqual([])
  })

  test('adds a server and connects to it', async ({ page }) => {
    const errors = collectErrors(page)
    await page.goto(visor.url + '/#/servers')
    await page.getByRole('button', { name: 'Add a server…' }).click()
    const form = await fillServerForm(page, NAME)
    await form.getByRole('button', { name: 'Connect', exact: true }).click()
    await page.getByRole('button', { name: 'Trust and connect' }).click()
    await expect(tabs(page).filter({ hasText: NAME })).toHaveAttribute('aria-selected', 'true', { timeout: 20_000 })
    await expect(page.getByRole('link', { name: 'reports.ini', exact: true })).toBeVisible({ timeout: 20_000 })
    // Settings' connection and Set up are about this computer, from a
    // server's tab too.
    await page.getByRole('link', { name: /^Settings/ }).click()
    await expect(page.getByRole('group', { name: 'Connection (This computer)' })).toContainText('Not set up')
    // Doctor lists the server as open.
    await page.getByRole('navigation').getByRole('link', { name: 'Remote servers' }).click()
    await page.getByRole('link', { name: 'Set up this computer' }).click()
    await expect(page).toHaveURL(/#\/doctor$/)
    await expect(page.getByRole('heading', { name: 'Where is your config?' })).toBeVisible({ timeout: 15_000 })
    await page.getByRole('button', { name: `Show ${NAME}` }).click()
    await expect(tabs(page).filter({ hasText: NAME })).toHaveAttribute('aria-selected', 'true')
    expect(errors).toEqual([])
  })

  test('a relaunch opens on Remote servers and connects to nothing by itself', async ({ page }) => {
    await visor.stop()
    const file = `${SANDBOX}/doctor-remote-only/state/servers.json`
    const saved = JSON.parse(fs.readFileSync(file, 'utf8'))
    saved.servers[0].tag = 'production' // the widest tag
    fs.writeFileSync(file, JSON.stringify(saved))
    visor = await launch(true)
    await page.goto(visor.url + '/#/')
    await expect(page).toHaveURL(/#\/servers$/, { timeout: 15_000 })
    await expect(page.locator(`[data-server="${NAME}"]`).getByTestId('server-status')).toHaveText('Not open')
    await expect(tabs(page)).toHaveCount(1)
    // In the window's default size its name is whole (the tag goes under it).
    await page.setViewportSize({ width: 1000, height: 640 })
    const cut = await page.locator(`[data-server="${NAME}"] strong`).evaluate((e) => e.scrollWidth > e.clientWidth)
    expect(cut).toBe(false)
  })

  test('an unknown server in the address connects nothing', async ({ page }) => {
    await page.goto(visor.url + '/#/servers?connect=s0123456789')
    await expect(page).toHaveURL(/#\/servers$/)
    await expect(page.locator(`[data-server="${NAME}"]`)).toBeVisible()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(page.getByRole('alert')).toHaveCount(0)
    await expect(tabs(page)).toHaveCount(1)
  })

  test('a server in the address is connected to once, not again after a reload', async ({ page }) => {
    await page.goto(visor.url + `/#/servers?connect=${savedId()}`)
    // The relaunch forgot the password (the e2e keychain is in memory), so
    // the connection fails, and its form says why.
    const form = page.getByRole('dialog', { name: `Edit ${NAME}` })
    await expect(form.getByRole('heading', { name: 'Visor couldn’t connect' })).toBeVisible({ timeout: 20_000 })
    await expect(page).toHaveURL(/#\/servers$/)
    await page.reload()
    await expect(page.locator(`[data-server="${NAME}"]`).getByTestId('server-status')).toHaveText('Not open')
    await expect(form).toHaveCount(0)
  })

  test('Doctor lists the saved servers; Connect goes through Remote servers', async ({ page }) => {
    await page.goto(visor.url + '/#/servers')
    await page.getByRole('link', { name: 'Set up this computer' }).click()
    await expect(page.getByRole('heading', { name: 'Where is your config?' })).toBeVisible({ timeout: 15_000 })
    const servers = page.getByRole('region', { name: 'Your servers' })
    await expect(servers).toContainText('e2e@127.0.0.1:8767')
    await expect(servers.getByRole('link', { name: 'All remote servers' })).toBeVisible()
    await servers.getByRole('button', { name: `Connect to ${NAME}` }).click()
    await expect(page).toHaveURL(/#\/servers$/)
    await expect(page.getByRole('dialog', { name: `Edit ${NAME}` })).toBeVisible({ timeout: 20_000 })
  })

  test('once supervisord answers here, a relaunch opens on the dashboard', async ({ page }) => {
    await visor.stop()
    fs.mkdirSync(`${SANDBOX}/remote-only-conf`, { recursive: true })
    fs.copyFileSync(`${SANDBOX}/supervisord.conf`, NO_CONFIG)
    visor = await launch(true)
    await page.goto(visor.url + '/#/')
    await expect(page.getByText(/supervisord 4\.\d+/).first()).toBeVisible({ timeout: 15_000 })
    await expect(page).toHaveURL(/#\/$/)
    await expect(tabs(page).first()).not.toContainText('Not set up')
  })
})
