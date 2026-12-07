import fs from 'node:fs'
import path from 'node:path'
import { expect, test } from '@playwright/test'
import { collectErrors, downConfig, shot, startClosed, startVisor, stopSupervisord, words } from './helpers'

// Doctor on a Linux desktop, where a package runs supervisord as root. A
// sandbox folder stands for the system (VISOR_TEST_PREFIX), and the
// administrator is a stand-in (VISOR_TEST_ADMIN).

/** A folder that stands for the system, with what the package brings. */
function system(name: string, program = ''): { conf: string; dir: string; env: Record<string, string> } {
  const conf = downConfig(name)
  const prefix = path.dirname(conf)
  const dir = path.join(prefix, 'conf.d')
  fs.renameSync(conf, path.join(prefix, 'packaged.conf'))
  if (program) fs.writeFileSync(path.join(dir, 'web.ini'), program)
  fs.chmodSync(dir, 0o555) // the administrator's
  return { conf, dir, env: { VISOR_TEST_PREFIX: prefix, VISOR_TEST_ADMIN: 'allow' } }
}

/** The same, installed already. */
function installed(name: string, program = '') {
  const s = system(name, program)
  fs.renameSync(path.join(path.dirname(s.conf), 'packaged.conf'), s.conf)
  return { ...s, env: { ...s.env, VISOR_TEST_INSTALLED: '1' } }
}

const open = (dir: string) => fs.chmodSync(dir, 0o755)

test.describe('Guided fixes on Linux', () => {
  test.use({ viewport: { width: 1000, height: 640 } })
  test.setTimeout(90_000)

  test('nothing installed: one password, and the first program asks for one more', async ({ page }) => {
    const s = system('linux-setup')
    const visor = await startVisor('linux-setup', 8803, s.conf, false, 'linux', false, s.env)
    try {
      const errors = collectErrors(page)
      await page.goto(visor.url + '/#/')
      const offer = page.getByRole('region', { name: /Set up supervisord/ })
      await expect(offer.getByText('Install it from Ubuntu’s software')).toBeVisible({ timeout: 15_000 })
      await expect(offer).toContainText('Your system asks for your password to run /bin/sh. That’s Visor, and it never sees the password.')
      await expect(offer).toContainText('supervisord runs as the administrator here')
      await expect(offer.getByRole('button', { name: 'Set up supervisord' })).toBeInViewport({ ratio: 1 })
      await shot(page, 'C1-offer')
      await offer.getByRole('button', { name: 'Set up supervisord' }).click()
      await expect(page.getByText('An install can’t be cancelled halfway')).toBeVisible()
      await expect(page.getByRole('button', { name: 'Cancel' })).toHaveCount(0)
      await expect(page.getByLabel('Output')).toContainText('Setting up supervisor')
      await shot(page, 'C3-working')
      await expect(page.getByRole('heading', { name: words.ready })).toBeVisible({ timeout: 30_000 })
      await expect(page.getByText('so your system asks for your password when you save one')).toBeVisible()
      await expect(page.getByText(`${s.dir}. Visor asks for an administrator when you save`)).toBeVisible()
      await page.getByText('See what changed in supervisord.conf').click()
      await expect(page.getByRole('group', { name: 'What Visor changed' })).toContainText(/chown=/)
      await shot(page, 'C4-done')

      await page.getByRole('button', { name: 'Add a program' }).click()
      await expect(page.getByTestId('asks-note')).toContainText('asks for a password each time you save')
      expect(errors).toEqual([])
    } finally {
      await visor.stop()
      await stopSupervisord(s.conf)
      open(s.dir)
    }
  })

  test('something else is installing: who, and Try again', async ({ page }) => {
    const s = system('linux-locked')
    const visor = await startVisor('linux-locked', 8804, s.conf, true, 'linux', false, { ...s.env, VISOR_TEST_ADMIN: 'locked' })
    try {
      await page.goto(visor.url + '/#/doctor')
      await page.getByRole('button', { name: 'Set up supervisord' }).click({ timeout: 15_000 })
      const card = page.getByRole('alert', { name: 'Another program is installing software' })
      await expect(card).toContainText('the system’s own updater is busy')
      await expect(card.getByRole('button', { name: 'Try again' })).toBeVisible()
      await shot(page, 'C6-locked')
    } finally {
      await visor.stop()
      open(s.dir)
    }
  })

  test('no password window: the commands, and a terminal', async ({ page }) => {
    const s = system('linux-nowindow')
    const visor = await startVisor('linux-nowindow', 8805, s.conf, true, 'linux', false, { ...s.env, VISOR_TEST_ADMIN: 'nowindow' })
    try {
      await page.goto(visor.url + '/#/doctor')
      await page.getByRole('button', { name: 'Set up supervisord' }).click({ timeout: 15_000 })
      const card = page.getByRole('alert', { name: 'There is no password window here' })
      await expect(card.getByRole('button', { name: 'Open a terminal' })).toBeVisible()
      await expect(card.locator('code')).toContainText('sudo apt-get install -y supervisor')
      await shot(page, 'C5-no-window')
      await card.getByRole('button', { name: 'Check again' }).click()
      await expect(page.getByRole('button', { name: 'Set up supervisord' })).toBeVisible()
    } finally {
      await visor.stop()
      open(s.dir)
    }
  })

  test('the system’s supervisord is stopped, or closed to you: started, and opened with one line', async ({ page }) => {
    const s = installed('linux-open', '[program:web]\ncommand=sleep 600\n')
    const visor = await startVisor('linux-open', 8806, s.conf, true, 'linux', false, s.env)
    try {
      await page.goto(visor.url + '/#/doctor')
      const start = page.getByRole('region', { name: 'Start supervisord' })
      await expect(start).toContainText('Ubuntu’s own service, supervisor', { timeout: 15_000 })
      await start.getByRole('button', { name: 'Start supervisord' }).click()
      await expect(page.getByRole('heading', { name: words.ready })).toBeVisible({ timeout: 20_000 })
      await stopSupervisord(s.conf)

      await startClosed(s.conf)
      const before = fs.readFileSync(s.conf, 'utf8')
      await page.reload()
      const offer = page.getByRole('region', { name: 'Let Visor in' })
      await expect(offer.getByRole('group', { name: 'The change' })).toContainText(/chown=\S+/, { timeout: 15_000 })
      await shot(page, 'C7-let-visor-in')
      await offer.getByRole('button', { name: 'Change it and restart' }).click()
      await expect(page.getByRole('heading', { name: words.ready })).toBeVisible({ timeout: 40_000 })
      expect(fs.readFileSync(s.conf, 'utf8')).not.toBe(before)
      await page.getByText('See what changed in supervisord.conf').click()
      await page.getByRole('button', { name: 'Put it back' }).click()
      await expect.poll(() => fs.readFileSync(s.conf, 'utf8'), { timeout: 20_000 }).toBe(before)
    } finally {
      await visor.stop()
      await stopSupervisord(s.conf)
      open(s.dir)
    }
  })

  test('configs only the administrator can write: save, add and remove, each with a password', async ({ page }) => {
    const s = installed('linux-save', '[program:web]\ncommand=sleep 600\n')
    await startClosed(s.conf)
    fs.chmodSync(path.join(path.dirname(s.conf), 's.sock'), 0o700)
    const ini = path.join(s.dir, 'web.ini')
    fs.chmodSync(ini, 0o444)
    const visor = await startVisor('linux-save', 8807, s.conf, true, 'linux', false, s.env)
    try {
      await page.goto(visor.url + '/#/')
      await expect(page.getByTestId('asks-note')).toContainText('The folder stays protected.', { timeout: 15_000 })
      await expect(page.getByTestId('read-only-banner')).toHaveCount(0)

      await page.goto(visor.url + `/#/config/${encodeURIComponent(ini)}?tab=config`)
      const editor = page.locator('.cm-content')
      await editor.click()
      await page.keyboard.press('ControlOrMeta+End')
      await page.keyboard.insertText('numprocs=1\n')
      await page.getByRole('button', { name: /^Save/ }).first().click()
      const dialog = page.getByRole('dialog').or(page.getByRole('alertdialog'))
      await expect(dialog).toContainText('your system asks for your password')
      await shot(page, 'C8-save')
      await dialog.getByRole('button', { name: /^Save/ }).click()
      await expect.poll(() => fs.readFileSync(ini, 'utf8'), { timeout: 20_000 }).toContain('numprocs=1')

      await page.goto(visor.url + '/#/')
      await page.getByRole('button', { name: 'Actions for web.ini' }).click()
      await page.getByRole('menuitem', { name: /^Remove from supervisor/ }).click()
      await page.getByRole('alertdialog').getByRole('button', { name: 'Remove from supervisor' }).click()
      await expect.poll(() => fs.existsSync(ini), { timeout: 20_000 }).toBe(false)
    } finally {
      await visor.stop()
      await stopSupervisord(s.conf)
      open(s.dir)
    }
  })

  test('the password window is closed on a save: nothing is written and the edits stay', async ({ page }) => {
    const s = installed('linux-dismiss', '[program:web]\ncommand=sleep 600\n')
    await startClosed(s.conf)
    fs.chmodSync(path.join(path.dirname(s.conf), 's.sock'), 0o700)
    const ini = path.join(s.dir, 'web.ini')
    fs.chmodSync(ini, 0o444)
    const before = fs.readFileSync(ini, 'utf8')
    const visor = await startVisor('linux-dismiss', 8808, s.conf, true, 'linux', false, { ...s.env, VISOR_TEST_ADMIN: 'dismiss' })
    try {
      await page.goto(visor.url + `/#/config/${encodeURIComponent(ini)}?tab=config`)
      await page.locator('.cm-content').click({ timeout: 15_000 })
      await page.keyboard.press('ControlOrMeta+End')
      await page.keyboard.insertText('numprocs=1\n')
      await page.getByRole('button', { name: /^Save/ }).first().click()
      await page.getByRole('dialog').or(page.getByRole('alertdialog')).getByRole('button', { name: /^Save/ }).click()
      await expect(page.getByText(/nothing was changed: the password window was closed/i).first()).toBeVisible()
      await expect(page.locator('.cm-content')).toContainText('numprocs=1')
      expect(fs.readFileSync(ini, 'utf8')).toBe(before)
    } finally {
      await visor.stop()
      await stopSupervisord(s.conf)
      open(s.dir)
    }
  })
})
