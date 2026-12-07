import { spawn, spawnSync, type ChildProcess } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import { expect, test, type Locator, type Page } from '@playwright/test'
import { collectErrors, downConfig, fillServerForm, SANDBOX, shot, startClosed, startVisor, stopSupervisord, type Visor } from './helpers'

// A server's report fixes what it finds, after asking. The server is a
// second visor-e2e-ssh with a stand-in sudo (password "sudopw") and a
// stand-in systemd whose supervisor service runs a sandbox config.

const PORT = 8811
const SSH = path.resolve(import.meta.dirname, '../../bin/visor-e2e-ssh')

test.describe.configure({ mode: 'serial' })
test.describe('a server’s report fixes it', () => {
  test.setTimeout(90_000)
  let conf = ''
  let dir = ''
  let bin = ''
  let ssh: ChildProcess | undefined
  let visor: Visor | undefined

  test.beforeAll(async () => {
    conf = downConfig('server-conf')
    dir = fs.realpathSync(path.dirname(conf)) // the helper refuses a path with a link in it, and /tmp is one on a Mac
    fs.writeFileSync(conf, fs.readFileSync(conf, 'utf8').replace(/files=.*/, `files=${dir}/programs/*.ini`))
    bin = path.join(SANDBOX, 'server-bin')
    fs.mkdirSync(path.join(bin, 'proc'), { recursive: true })
    const sock = `${path.dirname(conf)}/s.sock`
    const sup = spawnSync('/bin/sh', ['-c', 'command -v supervisord'], { encoding: 'utf8' }).stdout.trim()
    const script = (name: string, body: string) => fs.writeFileSync(path.join(bin, name), `#!/bin/sh\n${body}\n`, { mode: 0o755 })
    script(
      'sudo',
      `echo run >> ${bin}/sudo.log
printf '[visor-sudo]' >&2
read -r pw
if [ "$pw" != sudopw ]; then echo 'Sorry, try again.' >&2; printf '[visor-sudo]' >&2; read -r pw; exit 1; fi
chmod 700 ${sock} 2>/dev/null
while [ $# -gt 0 ]; do case $1 in --) shift; break ;; -p|-u) shift 2 ;; -*) shift ;; *) break ;; esac; done
exec "$@"`,
    )
    script('systemctl', `echo "$*" >> ${bin}/calls\ncase $1 in\ncat) [ "$3" = supervisor ] ;;\nis-active) if [ -S ${sock} ]; then echo active; else echo failed; exit 3; fi ;;\n--no-ask-password) ${sup} -c ${conf} > ${bin}/journal 2>&1 ;;\nesac`)
    script('journalctl', `cat ${bin}/journal 2>/dev/null`)
    ssh = spawn(SSH, ['-addr', `127.0.0.1:${PORT}`], {
      env: { ...process.env, PATH: `${bin}:${process.env.PATH}`, VISOR_BRIDGE_BIN: bin, VISOR_BRIDGE_PROC: path.join(bin, 'proc') },
      stdio: 'ignore',
    })
    visor = await startVisor('guided-servers', 8810, `${SANDBOX}/supervisord.conf`, true, 'linux', false, { VISOR_TEST_SYSTEMD: bin })
  })

  test.afterAll(async () => {
    await visor?.stop()
    ssh?.kill('SIGTERM')
    if (conf) await stopSupervisord(conf)
  })

  const tries = () => (fs.existsSync(`${bin}/sudo.log`) ? fs.readFileSync(`${bin}/sudo.log`, 'utf8').split('run').length - 1 : 0)
  const row = (at: Page | Locator, id: string) => at.locator(`[data-row="${id}"]`)

  test('closed to this user: Use sudo is asked for once, and a wrong password isn’t kept', async ({ page }) => {
    const errors = collectErrors(page)
    await startClosed(conf)
    await page.goto(visor!.url + '/#/servers')
    await page.getByRole('button', { name: 'Add a server…' }).click()
    const form = await fillServerForm(page, 'web-1')
    await form.getByLabel('Port', { exact: true }).fill(String(PORT))
    await form.getByLabel('Config path').fill(conf)
    await form.getByLabel('Tag').selectOption('production')
    await form.getByRole('button', { name: 'Connect', exact: true }).click()
    await page.getByRole('dialog', { name: /host key|Trust/i }).getByRole('button', { name: /Trust/ }).click({ timeout: 20_000 })

    const edit = page.getByRole('dialog', { name: 'Edit web-1' })
    await expect(edit.getByRole('heading', { name: 'Visor couldn’t connect' })).toBeVisible({ timeout: 20_000 })
    const button = row(edit, 'socket').getByRole('button', { name: 'Turn on Use sudo…' })
    await expect(row(edit, 'socket').getByText('Do it yourself')).toBeVisible()
    await button.scrollIntoViewIfNeeded()
    await shot(page, 'D1-report')
    await button.click()

    const ask = page.getByRole('dialog', { name: 'Use sudo on web-1?' })
    await expect(ask).toContainText('kept in your keyring and tried once')
    await ask.getByLabel('Another one').check()
    await ask.getByLabel('Sudo password').fill('wrong')
    await shot(page, 'D2-use-sudo')
    await ask.getByRole('button', { name: 'Turn on and check' }).click()
    await expect(row(edit, 'sudo')).toContainText('sudo didn\'t accept the password', { timeout: 20_000 })
    expect(tries()).toBe(1)
    await expect(edit.getByLabel('Use sudo')).not.toBeChecked()
    await row(edit, 'sudo').scrollIntoViewIfNeeded()
    await shot(page, 'D6-refused')

    await row(edit, 'sudo').getByRole('button', { name: 'Enter it again…' }).click()
    await ask.getByLabel('Another one').check()
    await ask.getByLabel('Sudo password').fill('sudopw')
    await page.keyboard.press('Enter')
    await expect(edit.getByRole('heading', { name: 'web-1 is ready' })).toBeVisible({ timeout: 20_000 })
    expect(tries()).toBe(2)
    await expect(edit.getByLabel('Use sudo')).toBeChecked()
    await edit.getByRole('button', { name: 'Connect', exact: true }).click()
    await expect(page.getByRole('tab', { name: /web-1/ })).toBeVisible({ timeout: 20_000 })
    expect(errors).toEqual([])
  })

  test('the folder is missing: created after asking', async ({ page }) => {
    await page.goto(visor!.url + '/#/')
    await page.getByRole('tab', { name: /web-1/ }).click({ timeout: 15_000 })
    await page.getByRole('navigation', { name: 'web-1' }).getByRole('link', { name: 'Server report' }).click()
    await row(page, 'write').getByRole('button', { name: 'Create it…' }).click({ timeout: 20_000 })
    const ask = page.getByRole('alertdialog', { name: 'Create the folder on web-1?' })
    await expect(ask).toContainText(`web-1 is tagged Production. This is where its programs’ configs go: ${dir}/programs.`)
    await shot(page, 'D7-create')
    await ask.getByRole('button', { name: 'Create on web-1' }).click()
    await expect(row(page, 'write')).toHaveAttribute('data-status', 'ok', { timeout: 20_000 })
    expect(fs.statSync(`${dir}/programs`).mode & 0o777).toBe(0o755)
    await shot(page, 'D3-ready')
  })

  test('supervisord is stopped: a mistake is explained, then it starts', async ({ page }) => {
    await stopSupervisord(conf)
    await expect.poll(() => fs.existsSync(`${path.dirname(conf)}/s.sock`)).toBe(false)
    fs.writeFileSync(`${dir}/programs/queue.ini`, '[program:queue]\nautostart=true\n')
    await page.goto(visor!.url + '/#/')
    await page.getByRole('tab', { name: /web-1/ }).click({ timeout: 15_000 })
    await page.getByRole('navigation', { name: 'web-1' }).getByRole('link', { name: 'Server report' }).click()
    await page.getByRole('button', { name: 'Check again' }).click()
    const start = row(page, 'socket').getByRole('button', { name: 'Start it…' })
    await expect(start).toBeVisible({ timeout: 20_000 })
    await shot(page, 'D4-stopped')
    await start.click()
    const ask = page.getByRole('alertdialog', { name: 'Start supervisord on web-1?' })
    await expect(ask).toContainText('web-1 is tagged Production. Every program set to start on its own starts too.')
    await shot(page, 'D5-start')
    await ask.getByRole('button', { name: 'Start on web-1' }).click()
    await expect(row(page, 'socket').getByRole('alert')).toContainText('The program “queue” has no command', { timeout: 30_000 })
    await shot(page, 'D8-why')

    fs.writeFileSync(`${dir}/programs/queue.ini`, '[program:queue]\ncommand=sleep 600\n')
    await start.click()
    await ask.getByRole('button', { name: 'Start on web-1' }).click()
    await expect(row(page, 'socket')).toHaveAttribute('data-status', 'ok', { timeout: 30_000 })
    expect(fs.readFileSync(`${bin}/calls`, 'utf8')).toContain('--no-ask-password start supervisor')
  })
})
