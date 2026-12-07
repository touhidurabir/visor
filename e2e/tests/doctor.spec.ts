import fs from 'node:fs'
import http from 'node:http'
import { expect, test, type Page } from '@playwright/test'
import { collectErrors, downConfig, SANDBOX, startVisor, stopSupervisord, words } from './helpers'

// First-run Doctor needs a Visor that hasn't finished setup, so these tests
// start their own server-mode Visors (helpers.ts startVisor) beside the
// shared one.

async function stepStatuses(page: Page): Promise<string[]> {
  return page.getByRole('list', { name: 'What Visor checked' }).getByRole('listitem').evaluateAll((els) => els.map((e) => e.getAttribute('data-status') ?? ''))
}

// Each check says its status in words beside the mark (board 1).
async function stepWords(page: Page): Promise<string[]> {
  return page.getByRole('list', { name: 'What Visor checked' }).getByTestId('step-word').allInnerTexts()
}

test.describe('Doctor', () => {
  test('first launch: all found, then Open dashboard finishes setup', async ({ page }) => {
    const visor = await startVisor('fresh', 8771, `${SANDBOX}/supervisord.conf`)
    try {
      const errors = collectErrors(page)
      await page.goto(visor.url + '/#/')
      await expect(page.getByRole('heading', { name: words.ready })).toBeVisible({ timeout: 15_000 })
      expect(await stepStatuses(page)).toEqual(['ok', 'ok', 'ok', 'ok', 'ok'])
      expect(await stepWords(page)).toEqual(['Done', 'Done', 'Done', 'Done', 'Done'])
      await expect(page.getByText('5 of 5 checks passed')).toBeVisible()
      await expect(page.getByText(/\d+ processes in \d+ configs/)).toBeVisible()
      // No sidebar on first launch.
      await expect(page.getByRole('link', { name: 'Issues' })).toHaveCount(0)
      // The server build can't open at login: that toggle is off and locked.
      await expect(page.getByRole('checkbox', { name: /Open Visor when I log in/ })).toBeDisabled()
      await expect(page.getByRole('checkbox', { name: 'Notify me when a watched process fails' })).toBeChecked()
      await expect(page.getByText('Only using remote servers?')).toHaveCount(0)

      await page.getByRole('button', { name: 'Open dashboard' }).click()
      await expect(page.getByText(/supervisord 4\.\d+/).first()).toBeVisible()
      await page.reload()
      await expect(page.getByText(/supervisord 4\.\d+/).first()).toBeVisible()
      await expect(page.getByRole('heading', { name: words.ready })).toHaveCount(0)
      expect(errors).toEqual([])
    } finally {
      await visor.stop()
    }
  })

  test('supervisord not running: Start supervisord starts it as you', async ({ page }) => {
    test.setTimeout(60_000)
    const conf = downConfig()
    const visor = await startVisor('down', 8772, conf)
    try {
      const errors = collectErrors(page)
      await page.goto(visor.url + '/#/')
      await expect(page.getByRole('heading', { name: 'supervisord isn’t running' })).toBeVisible({ timeout: 15_000 })
      expect(await stepStatuses(page)).toEqual(['ok', 'ok', 'bad', 'ok', 'wait'])
      expect(await stepWords(page)).toEqual(['Done', 'Done', 'Needs attention', 'Done', 'Waiting'])
      await expect(page.getByText('Nothing is listening on s.sock')).toBeVisible()
      await expect(page.getByText('1 thing to fix')).toBeVisible()
      // What it will do, above the checks, with the command for who wants it.
      const offer = page.getByRole('region', { name: 'Start supervisord' })
      await expect(offer.getByText('Start it as you')).toBeVisible()
      await offer.getByText('Show the commands').click()
      await expect(offer.locator('code')).toHaveText(`supervisord -c ${conf}`)

      await page.getByRole('button', { name: 'Start supervisord' }).click()
      await expect(page.getByRole('heading', { name: words.ready })).toBeVisible({ timeout: 20_000 })
      expect(await stepStatuses(page)).toEqual(['ok', 'ok', 'ok', 'ok', 'ok'])
      expect(await stepWords(page)).toEqual(['Done', 'Done', 'Done', 'Done', 'Done'])
      expect(errors).toEqual([])
    } finally {
      await visor.stop()
      await stopSupervisord(conf)
    }
  })

  test('first launch without supervisord: Connect to a server… goes on with remote servers only', async ({ page }) => {
    const visor = await startVisor('no-local', 8785, downConfig('doctor-no-local-conf'))
    try {
      const errors = collectErrors(page)
      await page.goto(visor.url + '/#/')
      await expect(page.getByRole('heading', { name: 'Only using remote servers?' })).toBeVisible({ timeout: 15_000 })
      // In the window's default size the way out shows without scrolling.
      await page.setViewportSize({ width: 1000, height: 640 })
      await expect(page.getByRole('button', { name: 'Connect to a server…' })).toBeInViewport({ ratio: 1 })
      await page.waitForTimeout(8_000) // long enough for the stopped supervisord to have opened an issue
      await page.getByRole('button', { name: 'Connect to a server…' }).click()
      await expect(page.getByRole('heading', { level: 1, name: 'Remote servers' })).toBeVisible({ timeout: 15_000 })
      await expect(page.getByRole('button', { name: 'Notifications', exact: true })).toBeVisible() // none unread
      await page.getByRole('link', { name: 'Issues' }).click()
      await expect(page.getByText('Showing 0 open issues')).toBeVisible()
      expect(errors).toEqual([])
    } finally {
      await visor.stop()
    }
  })

  test('first launch, past Open Settings: Connect to a server… still finishes setup; the sidebar doesn’t', async ({ page }) => {
    // A supervisord that turns every password down.
    const refuses = http.createServer((_, res) => res.writeHead(401).end())
    await new Promise<void>((done) => refuses.listen(8788, '127.0.0.1', done))
    const dir = `${SANDBOX}/doctor-auth-conf`
    fs.mkdirSync(dir, { recursive: true })
    fs.writeFileSync(`${dir}/supervisord.conf`, '[inet_http_server]\nport=127.0.0.1:8788\n')
    const visor = await startVisor('auth', 8787, `${dir}/supervisord.conf`)
    const onboarded = () => fs.existsSync(`${SANDBOX}/doctor-auth/state/settings.json`)
    try {
      await page.goto(visor.url + '/#/')
      await page.getByRole('button', { name: 'Open Settings' }).click({ timeout: 15_000 })
      await page.getByRole('navigation').getByRole('link', { name: 'Remote servers' }).click()
      await expect(page.getByRole('heading', { level: 1, name: 'Remote servers' })).toBeVisible()
      expect(onboarded()).toBe(false)
      await page.getByRole('link', { name: 'Doctor' }).click()
      await page.getByRole('button', { name: 'Connect to a server…' }).click()
      await expect(page.getByRole('heading', { name: 'This computer isn’t set up' })).toBeVisible({ timeout: 15_000 })
      await expect(page).toHaveURL(/#\/servers$/)
      await page.goto(visor.url + '/#/')
      await page.reload()
      await expect(page).toHaveURL(/#\/servers$/, { timeout: 15_000 })
    } finally {
      await visor.stop()
      refuses.close()
    }
  })

  test('a config mistake stops it before anything runs: Doctor says which and opens the file', async ({ page }) => {
    test.setTimeout(60_000)
    const conf = downConfig('doctor-broken-conf')
    const ini = conf.replace('supervisord.conf', 'conf.d/queue-worker.ini')
    fs.writeFileSync(ini, '[program:queue-worker]\nautostart=true\n')
    const visor = await startVisor('broken', 8775, conf)
    try {
      await page.goto(visor.url + '/#/')
      await expect(page.getByRole('heading', { name: 'supervisord didn’t start' })).toBeVisible({ timeout: 15_000 })
      const failure = page.getByRole('alert', { name: 'Fix the config, then start again' })
      await expect(failure).toContainText('The program “queue-worker” has no command')
      await failure.getByText('Show details').click()
      await expect(failure).toContainText('does not specify a command')
      await expect(page.getByRole('button', { name: 'Start supervisord' })).toHaveCount(0)
      // Mended in another program: the offer is back, and it starts.
      fs.writeFileSync(ini, '[program:queue-worker]\ncommand=sleep 600\n')
      await failure.getByRole('button', { name: 'Start again' }).click()
      await page.getByRole('button', { name: 'Start supervisord' }).click()
      await expect(page.getByRole('heading', { name: words.ready })).toBeVisible({ timeout: 20_000 })
    } finally {
      await visor.stop()
      await stopSupervisord(conf)
    }
  })

  test('no config: shows where it looked, and VISOR_CONFIG locks the choice', async ({ page }) => {
    const missing = `${SANDBOX}/doctor-missing/supervisord.conf`
    const visor = await startVisor('noconf', 8773, missing)
    try {
      await page.goto(visor.url + '/#/')
      await expect(page.getByRole('heading', { name: 'Where is your config?' })).toBeVisible({ timeout: 15_000 })
      expect(await stepStatuses(page)).toEqual(['ok', 'bad', 'wait', 'wait', 'wait'])
      expect(await stepWords(page)).toEqual(['Done', 'Needs attention', 'Waiting', 'Waiting', 'Waiting'])
      await expect(page.getByLabel('Your supervisord.conf')).toHaveValue(missing)
      await expect(page.getByLabel('Your supervisord.conf')).toBeDisabled()
      await expect(page.getByRole('button', { name: 'Choose…' })).toBeDisabled()
      await expect(page.getByText('Set by VISOR_CONFIG. Unset it to choose a file here.')).toBeVisible()
      await page.getByText('Where Visor looked').click()
      await expect(page.locator('.looked').getByText(missing)).toBeVisible()
    } finally {
      await visor.stop()
    }
  })

  test('after setup, a failed first connection opens Doctor beside the app', async ({ page }) => {
    const visor = await startVisor('down-onboarded', 8774, downConfig(), true)
    try {
      await page.goto(visor.url + '/#/')
      await expect(page).toHaveURL(/#\/doctor$/, { timeout: 15_000 })
      await expect(page.getByRole('heading', { name: 'supervisord isn’t running' })).toBeVisible()
      await expect(page.getByRole('link', { name: 'Issues' }).first()).toBeVisible()
      await expect(page.getByRole('tab', { name: /This computer/ })).toContainText('Not running')
      await expect(page.getByRole('region', { name: 'Your servers' }).getByRole('button', { name: 'Connect to a server…' })).toBeVisible()
      // The dashboard is still one click away.
      await page.getByRole('link', { name: 'Dashboard' }).first().click()
      await expect(page).toHaveURL(/#\/$/)
    } finally {
      await visor.stop()
    }
  })

  test('the Doctor page in the sidebar shows the checks beside the app', async ({ page }) => {
    const errors = collectErrors(page)
    await page.goto('/#/doctor')
    await expect(page.getByRole('heading', { name: words.ready })).toBeVisible()
    expect(await stepWords(page)).toEqual(['Done', 'Done', 'Done', 'Done', 'Done'])
    await expect(page.getByRole('link', { name: 'Issues' }).first()).toBeVisible()
    // Setup is done, so no first-run toggles.
    await expect(page.getByRole('checkbox')).toHaveCount(0)
    await page.getByRole('button', { name: 'Open dashboard' }).click()
    await expect(page).toHaveURL(/#\/$/)
    expect(errors).toEqual([])
  })
})
