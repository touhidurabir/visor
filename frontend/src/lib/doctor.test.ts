import { describe, expect, it } from 'vitest'
import type { Status, Step } from '../../bindings/github.com/touhidurabir/visor/internal/doctor'
import { groupLeft, installCommandsFor, lensText, mkdirCommand, offersServers, reportLens, reportLook, rootFixes, situationCopy, stepLook } from './doctor'

const step = (s: string): Step => ({ ID: '', Title: '', Detail: '', Status: s as Status })

describe('situationCopy', () => {
  it('has the board’s words for each situation', () => {
    expect(situationCopy('ready').headline).toBe('Your Mac is ready')
    expect(situationCopy('noconf').headline).toBe('Where is your config?')
    expect(situationCopy('nosup').headline).toBe('supervisord isn’t installed yet')
    expect(situationCopy('down').headline).toBe('supervisord isn’t running')
    expect(situationCopy('denied').headline).toBe('supervisord won’t let Visor in')
    expect(situationCopy('notwritable').headline).toBe('Visor can watch, but not edit')
    expect(situationCopy('auth').headline).toBe('supervisord wants a password')
  })
  it('reads an unknown situation as ready', () => {
    expect(situationCopy('???')).toEqual(situationCopy('ready'))
  })
})

describe('not installed', () => {
  it('needs supervisord to manage this computer, not to use Visor', () => {
    expect(situationCopy('nosup', true).lede).toBe('To manage this Mac, Visor needs supervisord on it. Visor can set it up for you.')
    expect(situationCopy('nosup', false).lede).toBe('To manage this computer, Visor needs supervisord on it. Your package manager installs it in about a minute.')
  })
})

describe('offersServers', () => {
  it('is for every situation where supervisord doesn’t answer', () => {
    for (const s of ['nosup', 'noconf', 'down', 'denied', 'auth']) expect(offersServers(s), s).toBe(true)
    for (const s of ['ready', 'notwritable']) expect(offersServers(s), s).toBe(false)
  })
})

describe('lensText', () => {
  it('counts what passed, or what to fix', () => {
    expect(lensText({ Steps: ['ok', 'ok', 'ok', 'ok', 'ok'].map(step) })).toEqual({ big: '✓', small: '5 of 5 checks passed' })
    expect(lensText({ Steps: ['ok', 'ok', 'bad', 'ok', 'wait'].map(step) })).toEqual({ big: '!', small: '1 thing to fix' })
    expect(lensText({ Steps: ['ok', 'ok', 'bad', 'bad', 'wait'].map(step) })).toEqual({ big: '!', small: '2 things to fix' })
  })
})

describe('commands', () => {
  it('quotes a folder with spaces', () => {
    expect(mkdirCommand('/Users/me/My Configs')).toBe("mkdir -p '/Users/me/My Configs'")
  })
  it('names the user in the socket fix', () => {
    const fixes = rootFixes('abir')
    expect(fixes).toHaveLength(3)
    expect(fixes[1].commands).toEqual(['chown=abir', 'chmod=0700'])
    expect(rootFixes('')[1].commands[0]).toBe('chown=you')
  })
})

describe('groupLeft', () => {
  const l = (Program: string, PID: number, Owner = 'penny', Mine = true) => ({ Program, PID, Owner, Mine, Command: '' })
  it('names each program once, with its copies and whose they are', () => {
    expect(groupLeft([l('web', 5), l('web', 7), l('cron', 8), l('web', 9, 'root', false)])).toEqual([
      { name: 'web', detail: '2 copies, process 5, 7' },
      { name: 'cron', detail: 'process 8' },
      { name: 'web', detail: 'process 9, of root' },
    ])
  })
})

describe('stepLook', () => {
  it('says each status in words beside the mark', () => {
    expect(stepLook('ok')).toEqual({ glyph: '✓', word: 'Done', tone: 'ok' })
    expect(stepLook('bad')).toEqual({ glyph: '!', word: 'Needs attention', tone: 'bad' })
    expect(stepLook('wait')).toEqual({ glyph: '', word: 'Waiting', tone: 'idle' })
  })
  it('reads an unknown status as waiting', () => {
    expect(stepLook('later')).toEqual({ glyph: '', word: 'Waiting', tone: 'idle' })
  })
})

describe('Doctor on Linux', () => {
  const linux = (install: string, service: string) => ({ Linux: { Install: install, Service: service } as never })
  it('says computer, package manager and system service', () => {
    expect(situationCopy('ready', false).headline).toBe('Your computer is ready')
    expect(situationCopy('nosup', false).lede).toMatch(/package manager/)
    expect(situationCopy('denied', false).lede).toMatch(/system service/)
    expect(situationCopy('down', false)).toEqual(situationCopy('down'))
    expect(situationCopy('ready').headline).toBe('Your Mac is ready')
  })
  it('installs and starts with the distro’s commands', () => {
    expect(installCommandsFor(null)).toEqual(['brew install supervisor', 'brew services start supervisor'])
    expect(installCommandsFor(linux('sudo apt install supervisor', 'supervisor'))).toEqual(['sudo apt install supervisor', 'sudo systemctl enable --now supervisor'])
    expect(installCommandsFor(linux('pip install supervisor (or your package manager’s supervisor package)', 'supervisord'))).toHaveLength(1)
  })
})

describe('reportLook and reportLens', () => {
  it('words every row status, and only errors count as things to fix', () => {
    expect(reportLook('error')).toMatchObject({ word: 'Needs attention', segment: 'bad' })
    expect(reportLook('warning')).toMatchObject({ word: 'Worth a look', segment: 'wait' })
    expect(reportLook('skipped').word).toBe('Skipped')
    expect(reportLens([{ Status: 'ok' }, { Status: 'info' }])).toEqual({ big: '✓', small: '1 check passed' })
    expect(reportLens([{ Status: 'error' }, { Status: 'skipped' }]).small).toBe('1 thing to fix')
  })
})
