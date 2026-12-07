import fs from 'node:fs'
import { expect, test } from '@playwright/test'
import { collectErrors, downConfig, shot, startClosed, startVisor, stopSupervisord, WORDS } from './helpers'

// A supervisord that was started with sudo. The administrator is a stand-in
// (VISOR_TEST_ADMIN): the server build can't raise the real window.

const mac = WORDS.darwin
const JOB = { VISOR_TEST_JOB: 'homebrew.mxcl.supervisor' }
const programs = (conf: string) => {
  fs.writeFileSync(conf.replace('supervisord.conf', 'conf.d/web.ini'), '[program:web]\ncommand=sleep 600\nnumprocs=2\nprocess_name=%(program_name)s_%(process_num)d\n')
  fs.writeFileSync(conf.replace('supervisord.conf', 'conf.d/web-proxy.ini'), '[program:web-proxy]\ncommand=sleep 601\nuser=nobody\nautostart=false\n')
}

test.describe('Fixes that need an administrator of the Mac', () => {
  test.use({ viewport: { width: 1000, height: 640 } })
  test.setTimeout(90_000)

  test('Run it as me: what it costs first, then supervisord is yours', async ({ page }) => {
    const conf = downConfig('admin-takeover')
    programs(conf)
    await startClosed(conf)
    const visor = await startVisor('admin-takeover', 8797, conf, true, 'darwin', false, { ...JOB, VISOR_TEST_ADMIN: 'allow' })
    try {
      const errors = collectErrors(page)
      await page.goto(visor.url + '/#/doctor')
      await expect(page.getByRole('heading', { name: 'supervisord won’t let Visor in' })).toBeVisible({ timeout: 15_000 })
      const offer = page.getByRole('region', { name: /Run supervisord as yourself/ })
      await expect(offer.getByText('Recommended')).toBeVisible()
      await expect(offer).toContainText('Your 3 programs stop for a moment. “web-proxy” runs as another user, so it won’t start afterwards.')
      await expect(offer.getByRole('button', { name: 'Run it as me' })).toBeInViewport({ ratio: 1 })
      await shot(page, 'B1-offer')
      await offer.getByText('Show the commands').click()
      await expect(offer.locator('code')).toContainText('launchctl bootout system/homebrew.mxcl.supervisor')
      await offer.getByRole('button', { name: 'Run it as me' }).click()
      await expect(page.getByRole('heading', { name: 'Running supervisord as you' })).toBeVisible()
      await expect(page.getByText(/^macOS asks for an administrator’s password/)).toBeVisible()
      await expect(page.getByRole('button', { name: 'Cancel' })).toHaveCount(0)
      await shot(page, 'B3-working')
      await expect(page.getByRole('heading', { name: mac.ready })).toBeVisible({ timeout: 30_000 })
      await expect(page.getByText('supervisord now runs as you, and Visor can manage it.')).toBeVisible()
      await expect(page.getByText('“web-proxy” runs as another user, which only')).toBeVisible()
      await shot(page, 'B4-done')
      expect(errors).toEqual([])
    } finally {
      await visor.stop()
      await stopSupervisord(conf)
    }
  })

  test('the window is closed, or the password refused: nothing changed, and the commands', async ({ page }) => {
    const conf = downConfig('admin-dismiss')
    await startClosed(conf)
    for (const [mode, says, port] of [['dismiss', 'The password window was closed', 8798], ['deny', 'The password wasn’t accepted', 8799]] as const) {
      const visor = await startVisor(`admin-${mode}`, port, conf, true, 'darwin', false, { ...JOB, VISOR_TEST_ADMIN: mode })
      try {
        await page.goto(visor.url + '/#/doctor')
        await page.getByRole('button', { name: 'Run it as me' }).click({ timeout: 15_000 })
        const card = page.getByRole('alert', { name: 'Nothing was changed' })
        await expect(card).toContainText(says)
        await card.getByText('Do it yourself in Terminal').click()
        await expect(card.locator('code')).toContainText('stop all')
        if (mode === 'dismiss') await shot(page, 'B5-closed')
        await card.getByRole('button', { name: 'Try again' }).click() // asks again, the same way
        await expect(card).toContainText(says)
      } finally {
        await visor.stop()
      }
    }
    await stopSupervisord(conf)
  })

  test('Keep it as the administrator: the change first, then Visor is in, and Put it back', async ({ page }) => {
    const conf = downConfig('admin-open')
    programs(conf)
    await startClosed(conf)
    const before = fs.readFileSync(conf, 'utf8')
    const visor = await startVisor('admin-open', 8800, conf, true, 'darwin', false, { ...JOB, VISOR_TEST_ADMIN: 'allow' })
    try {
      await page.goto(visor.url + '/#/doctor')
      await page.getByRole('button', { name: 'Keep it as the administrator…' }).click({ timeout: 15_000 })
      await expect(page.getByRole('heading', { name: 'Let Visor in' })).toBeVisible()
      const offer = page.getByRole('region', { name: 'Change supervisord.conf' })
      await expect(offer.getByRole('group', { name: 'The change' })).toContainText(/chown=\S+/)
      await expect(offer).toContainText('Any program you run could then use it to act as the administrator.')
      await shot(page, 'B6-keep')
      await offer.getByRole('button', { name: 'Back' }).click()
      await expect(page.getByRole('button', { name: 'Run it as me' })).toBeVisible()
      await page.getByRole('button', { name: 'Keep it as the administrator…' }).click()
      await offer.getByRole('button', { name: 'Change it and restart' }).click()
      await expect(page.getByRole('heading', { name: mac.ready })).toBeVisible({ timeout: 40_000 })
      await expect(page.getByText('only you get access to it')).toBeVisible()
      expect(fs.readFileSync(conf, 'utf8')).toMatch(/^\[unix_http_server\]\nchown=\S+\n/m)
      await page.getByText('See what changed in supervisord.conf').click()
      await shot(page, 'B6b-put-it-back')
      await page.getByRole('button', { name: 'Put it back' }).click()
      await expect.poll(() => fs.readFileSync(conf, 'utf8'), { timeout: 20_000 }).toBe(before)
    } finally {
      await visor.stop()
      await stopSupervisord(conf)
    }
  })

  test('somebody else’s service: why Visor leaves it alone, and what to do by hand', async ({ page }) => {
    const conf = downConfig('admin-refused')
    fs.writeFileSync(conf, fs.readFileSync(conf, 'utf8').replace('[unix_http_server]', '[unix_http_server]\nchmod=0770'))
    await startClosed(conf)
    const visor = await startVisor('admin-refused', 8801, conf, true, 'darwin', false, { VISOR_TEST_JOB: 'com.example.supervisor', VISOR_TEST_ADMIN: 'allow' })
    try {
      await page.goto(visor.url + '/#/doctor')
      const card = page.getByRole('region', { name: 'Visor can’t do this one for you' })
      await expect(card).toContainText('“com.example.supervisor”, which somebody set up on this Mac on purpose', { timeout: 15_000 })
      await expect(page.getByText('Run supervisord as yourself (recommended)')).toBeVisible()
      await expect(page.getByRole('button', { name: 'Run it as me' })).toHaveCount(0)
      await shot(page, 'B9-refused')
    } finally {
      await visor.stop()
      await stopSupervisord(conf)
    }
  })

  test('a config folder that isn’t yours: a copy takes its place, without a password', async ({ page }) => {
    const conf = downConfig('admin-folder')
    const dir = conf.replace('supervisord.conf', 'conf.d')
    fs.writeFileSync(`${dir}/web.ini`, '[program:web]\ncommand=sleep 600\n')
    await startClosed(conf)
    fs.chmodSync(conf.replace('supervisord.conf', 's.sock'), 0o700)
    fs.chmodSync(dir, 0o500)
    const visor = await startVisor('admin-folder', 8802, conf, true, 'darwin')
    try {
      await page.goto(visor.url + '/#/doctor')
      const offer = page.getByRole('region', { name: 'Make the folder yours' })
      await expect(offer).toContainText('No password needed.', { timeout: 15_000 })
      await shot(page, 'B8-folder')
      await offer.getByRole('button', { name: 'Make it mine' }).click()
      await expect(page.getByRole('heading', { name: mac.ready })).toBeVisible({ timeout: 20_000 })
      fs.writeFileSync(`${dir}/new.ini`, '')
      const old = fs.readdirSync(conf.replace('/supervisord.conf', '')).filter((n) => n.startsWith('conf.d.root-'))
      expect(old).toHaveLength(1)
      fs.chmodSync(conf.replace('supervisord.conf', old[0]), 0o700)
    } finally {
      await visor.stop()
      await stopSupervisord(conf)
      fs.chmodSync(dir, 0o700)
    }
  })
})
