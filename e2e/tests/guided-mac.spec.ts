import { spawnSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import { expect, test, type Page } from '@playwright/test'
import { collectErrors, downConfig, standInBrew, startVisor, stopSupervisord, WORDS } from './helpers'

// Doctor does the fix itself on a Mac, without a password. Homebrew is a
// stand-in (e2e/scripts/brew); the supervisord it starts is a real one, in
// the sandbox.

const mac = WORDS.darwin
const shots = process.env.VISOR_SHOTS // a folder to keep pictures in, for the design canvas

async function shot(page: Page, name: string) {
  if (!shots) return
  fs.mkdirSync(shots, { recursive: true })
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' })
    await page.screenshot({ path: path.join(shots, `${name}-${scheme}.png`) })
  }
  await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' })
}

/** A process that runs a configured program without a supervisord, as a killed one leaves it. */
function leaveRunning(conf: string, program: string): number {
  const dir = path.dirname(conf)
  const work = path.join(dir, `${program}.sh`)
  fs.writeFileSync(work, 'while :; do sleep 0.2; done\n')
  fs.writeFileSync(path.join(dir, 'conf.d', `${program}.ini`), `[program:${program}]\ncommand=/bin/sh ${work}\n`)
  const r = spawnSync('/bin/sh', ['-c', '/bin/sh "$0" >/dev/null 2>&1 & echo $!', work], { encoding: 'utf8' })
  return Number(r.stdout.trim())
}

const alive = (pid: number) => {
  try {
    process.kill(pid, 0)
    return true
  } catch {
    return false
  }
}

test.describe('Guided fixes on a Mac', () => {
  test.use({ viewport: { width: 1000, height: 640 } }) // the window's default size
  test.setTimeout(90_000)

  test('nothing installed: one button sets it up, and the first program is next', async ({ page }) => {
    const brew = standInBrew('guided-setup')
    const visor = await startVisor('guided-setup', 8790, brew.conf, false, 'darwin', false, { ...brew.env, VISOR_TEST_BREW_SECONDS: '3' })
    try {
      const errors = collectErrors(page)
      await page.goto(visor.url + '/#/')
      await expect(page.getByRole('heading', { name: 'supervisord isn’t installed yet' })).toBeVisible({ timeout: 15_000 })
      const offer = page.getByRole('region', { name: 'Set up supervisord' })
      for (const t of ['Install it with Homebrew', 'Create the folder your programs go in', 'Start it, now and every time you log in']) await expect(offer.getByText(t)).toBeVisible()
      await expect(offer.getByText('No password needed. Homebrew downloads supervisord and the Python it runs on.')).toBeVisible()
      const go = offer.getByRole('button', { name: 'Set up supervisord' })
      await expect(go).toBeInViewport({ ratio: 1 })
      await shot(page, 'A1-offer')
      await go.click()

      await expect(page.getByRole('heading', { name: 'Setting up supervisord' })).toBeVisible()
      await expect(page.getByLabel('Output')).toContainText('==> Pouring supervisor, part 1')
      await expect(page.getByRole('button', { name: 'Cancel' })).toBeInViewport({ ratio: 1 })
      await shot(page, 'A2-working')
      await expect(page.getByRole('heading', { name: mac.ready })).toBeVisible({ timeout: 30_000 })
      await expect(page.getByText('It has no programs yet, so add your first one.')).toBeVisible()
      await shot(page, 'A3-done')
      expect(fs.readFileSync(`${brew.prefix}/calls`, 'utf8')).toBe('install supervisor\nservices start supervisor\n')
      expect(fs.existsSync(`${brew.prefix}/etc/supervisor.d`)).toBe(true)
      await page.getByRole('button', { name: 'Add a program' }).click()
      await expect(page).toHaveURL(/#\/new$/)
      expect(errors).toEqual([])
    } finally {
      await visor.stop()
      await stopSupervisord(brew.conf)
    }
  })

  test('Cancel stops the install, and a page that opens halfway shows it', async ({ page }) => {
    const brew = standInBrew('guided-cancel')
    const visor = await startVisor('guided-cancel', 8791, brew.conf, true, 'darwin', false, { ...brew.env, VISOR_TEST_BREW_SECONDS: '60' })
    try {
      await page.goto(visor.url + '/#/doctor')
      await page.getByRole('button', { name: 'Set up supervisord' }).click({ timeout: 15_000 })
      await expect(page.getByLabel('Output')).toContainText('part 1')
      await page.reload()
      await expect(page.getByRole('heading', { name: 'Setting up supervisord' })).toBeVisible()
      await expect(page.getByLabel('Output')).toContainText('part 2')
      await page.getByRole('button', { name: 'Cancel' }).click()
      await expect(page.getByRole('button', { name: 'Set up supervisord' })).toBeVisible({ timeout: 15_000 })
      await expect(page.getByRole('alert')).toHaveCount(0)
      expect(fs.existsSync(brew.conf)).toBe(false)
    } finally {
      await visor.stop()
    }
  })

  test('the download fails: why, what to do, and Try again', async ({ page }) => {
    const brew = standInBrew('guided-network')
    fs.writeFileSync(`${brew.prefix}/no-network`, '')
    const visor = await startVisor('guided-network', 8792, brew.conf, true, 'darwin', false, { ...brew.env, VISOR_TEST_BREW_SECONDS: '0' })
    try {
      await page.goto(visor.url + '/#/doctor')
      await page.getByRole('button', { name: 'Set up supervisord' }).click({ timeout: 15_000 })
      const failure = page.getByRole('alert', { name: 'Homebrew couldn’t download it' })
      await expect(failure).toContainText('Check your internet connection or VPN, then try again.', { timeout: 15_000 })
      await expect(page.getByText('The install stopped before it finished. Nothing else was changed.')).toBeVisible()
      await shot(page, 'A7-download')
      // The result waits while another page is open.
      fs.rmSync(`${brew.prefix}/no-network`)
      await failure.getByRole('button', { name: 'Try again' }).click()
      await expect(page.getByRole('heading', { name: mac.ready })).toBeVisible({ timeout: 30_000 })
    } finally {
      await visor.stop()
      await stopSupervisord(brew.conf)
    }
  })

  test('no Homebrew: where to get it, and an Intel Mac is told what it costs', async ({ page }) => {
    const brew = standInBrew('guided-none')
    fs.rmSync(`${brew.prefix}/bin/brew`)
    let visor = await startVisor('guided-none', 8793, brew.conf, false, 'darwin', false, brew.env)
    try {
      await page.goto(visor.url + '/#/')
      await expect(page.getByRole('heading', { name: 'First, Homebrew' })).toBeVisible({ timeout: 15_000 })
      await expect(page.getByRole('button', { name: 'Open Homebrew’s page' })).toBeInViewport({ ratio: 1 })
      await shot(page, 'A4-homebrew')
      // Back in the window with Homebrew installed: Visor carries on.
      fs.writeFileSync(`${brew.prefix}/bin/brew`, '#!/bin/sh\n', { mode: 0o755 })
      await page.evaluate(() => window.dispatchEvent(new Event('focus')))
      await expect(page.getByRole('button', { name: 'Set up supervisord' })).toBeVisible()
    } finally {
      await visor.stop()
    }
    visor = await startVisor('guided-intel', 8794, brew.conf, false, 'darwin', false, { ...brew.env, VISOR_TEST_ARCH: 'amd64' })
    try {
      await page.goto(visor.url + '/#/')
      const offer = page.getByRole('region', { name: /Set up supervisord/ })
      await expect(offer.getByText('Intel Mac', { exact: true })).toBeVisible({ timeout: 15_000 })
      await expect(offer).toContainText('this can take an hour or more, and it can fail')
      await expect(offer.getByRole('button', { name: 'Set up anyway' })).toBeInViewport({ ratio: 1 })
      await shot(page, 'A5-intel')
    } finally {
      await visor.stop()
    }
  })

  test('a config with a mistake: open the file, mend it, start', async ({ page }) => {
    const conf = downConfig('guided-mistake')
    const ini = conf.replace('supervisord.conf', 'conf.d/queue-worker.ini')
    fs.writeFileSync(ini, '[program:queue-worker]\nautostart=true\n')
    const visor = await startVisor('guided-mistake', 8795, conf, true, 'darwin')
    try {
      await page.goto(visor.url + '/#/doctor')
      const failure = page.getByRole('alert', { name: 'Fix the config, then start again' })
      await expect(failure).toContainText('Add a command line to queue-worker.ini.', { timeout: 15_000 })
      await expect(failure.getByRole('button', { name: 'Open queue-worker.ini' })).toBeInViewport({ ratio: 1 })
      await shot(page, 'A6-mistake')
      await failure.getByRole('button', { name: 'Open queue-worker.ini' }).click()
      await expect(page).toHaveURL(/#\/config\/.*queue-worker\.ini/)
      await expect(page.getByRole('heading', { name: 'queue-worker.ini' })).toBeVisible()
      fs.writeFileSync(ini, '[program:queue-worker]\ncommand=sleep 600\n')
      await page.getByRole('link', { name: 'Doctor' }).click()
      await page.getByRole('button', { name: 'Start supervisord' }).click()
      await expect(page.getByRole('heading', { name: mac.ready })).toBeVisible({ timeout: 20_000 })
    } finally {
      await visor.stop()
      await stopSupervisord(conf)
    }
  })

  test('programs left running: stopped before a start, and shown when all else is fine', async ({ page }) => {
    const conf = downConfig('guided-left')
    const first = leaveRunning(conf, 'web')
    let second = 0
    const visor = await startVisor('guided-left', 8796, conf, true, 'darwin')
    try {
      await page.goto(visor.url + '/#/doctor')
      const offer = page.getByRole('region', { name: 'Start supervisord' })
      await expect(offer.getByText('Still running from before')).toBeVisible({ timeout: 15_000 })
      await expect(offer).toContainText(`web process ${first}`)
      await expect(offer.getByRole('button', { name: 'Start anyway' })).toBeVisible()
      await expect(offer.getByRole('button', { name: 'Stop them first' })).toBeInViewport({ ratio: 1 })
      await shot(page, 'A8-left-before-start')
      await offer.getByRole('button', { name: 'Stop them first' }).click()
      await expect(offer.getByRole('button', { name: 'Start supervisord' })).toBeVisible({ timeout: 15_000 })
      expect(alive(first)).toBe(false)
      await offer.getByRole('button', { name: 'Start supervisord' }).click()
      await expect(page.getByRole('heading', { name: mac.ready })).toBeVisible({ timeout: 20_000 })
      await expect(page.getByText('Still running from before')).toHaveCount(0)

      second = leaveRunning(conf, 'cron')
      await page.reload()
      const card = page.getByRole('region', { name: 'Still running from before' })
      await expect(card).toContainText(`cron process ${second}`, { timeout: 15_000 })
      await expect(page.getByRole('heading', { name: mac.ready })).toBeVisible()
      await expect(card.getByRole('button', { name: 'Stop them' })).toBeInViewport({ ratio: 1 })
      await shot(page, 'A9-left-while-ready')
      await card.getByRole('button', { name: 'Stop them' }).click()
      await expect(card).toHaveCount(0, { timeout: 15_000 })
      expect(alive(second)).toBe(false)
    } finally {
      await visor.stop()
      await stopSupervisord(conf)
      for (const p of [first, second]) if (p && alive(p)) process.kill(p, 'SIGKILL')
    }
  })
})
