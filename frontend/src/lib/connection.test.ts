import { describe, expect, it } from 'vitest'
import type { ServerView } from '../../bindings/github.com/touhidurabir/visor/internal/app'
import { connectionBadge, connectionProblem, isDown, landing } from './connection'

const server = (s: Partial<ServerView>) => ({ Reachable: false, Health: 'error', Error: '', ...s }) as ServerView
const line = (s: Partial<ServerView>) => connectionProblem(server(s))!.line.map((x) => x.text).join('')

const NOT_RUNNING =
  'cannot reach supervisord: supervisord: unreachable: Post "http://localhost/RPC2": dial unix /tmp/visor-e2e/s.sock: connect: no such file or directory'
const REFUSED = 'cannot reach supervisord: supervisord: unreachable: Post "http://127.0.0.1:9001/RPC2": dial tcp 127.0.0.1:9001: connect: connection refused'
const DENIED = 'cannot reach supervisord: supervisord: unreachable: Post "http://localhost/RPC2": dial unix /opt/homebrew/var/run/supervisor.sock: connect: permission denied'
const AUTH = 'cannot reach supervisord: supervisord: unauthorized'
// A poll that connected but got no usable answer (internal/supervisor's do):
// a hung supervisord's timeout, an HTTP error, a connection dropped mid-call.
const TIMEOUT = 'cannot reach supervisord: supervisor.getState: context deadline exceeded'
const HTTP_ERROR = 'cannot reach supervisord: supervisor.getState: HTTP 500 Internal Server Error'
const EOF = 'cannot reach supervisord: supervisor.getAllProcessInfo: Post "http://localhost/RPC2": EOF'

describe('isDown', () => {
  it('is the sidebar’s test: unreachable once the first poll has said so', () => {
    expect(isDown(null)).toBe(false)
    expect(isDown(server({ Reachable: true, Health: 'ok' }))).toBe(false)
    expect(isDown(server({ Health: 'unknown' }))).toBe(false) // no poll yet
    expect(isDown(server({ Health: 'warning', Error: NOT_RUNNING }))).toBe(true) // the first failed poll
    expect(isDown(server({ Health: 'error', Error: NOT_RUNNING }))).toBe(true)
  })
})

describe('connectionProblem', () => {
  it('is null while connected or not yet known', () => {
    expect(connectionProblem(undefined)).toBeNull()
    expect(connectionProblem(server({ Reachable: true, Health: 'ok' }))).toBeNull()
    expect(connectionProblem(server({ Health: 'unknown' }))).toBeNull()
  })

  it('says supervisord isn’t running when nothing answers, naming the socket, and keeps the raw error', () => {
    const p = connectionProblem(server({ Error: NOT_RUNNING }))!
    expect(p).toMatchObject({ kind: 'down', title: 'supervisord isn’t running', address: '/tmp/visor-e2e/s.sock', retrying: true, raw: NOT_RUNNING })
    expect(p.reason).toBe('supervisord isn’t running')
    expect(p.line).toEqual([
      { text: 'Nothing answers at ' },
      { text: '/tmp/visor-e2e/s.sock', mono: true },
      { text: ', so Visor can’t show or control processes. Your config files are fine.' },
    ])
  })

  it('names a TCP address too, and copes with an error that names none', () => {
    expect(connectionProblem(server({ Error: REFUSED }))).toMatchObject({ kind: 'down', address: '127.0.0.1:9001' })
    // net.Dial("unix", "") says no address.
    const bare = 'cannot reach supervisord: supervisord: unreachable: Post "http://localhost/RPC2": dial unix: missing address'
    expect(connectionProblem(server({ Error: bare }))).toMatchObject({ kind: 'down', address: '' })
    expect(line({ Error: bare })).toBe('Nothing answers on its socket, so Visor can’t show or control processes. Your config files are fine.')
  })

  it('says supervisord isn’t answering when a check timed out or got no usable answer, and keeps checking', () => {
    for (const e of [TIMEOUT, HTTP_ERROR, EOF]) {
      const p = connectionProblem(server({ Error: e }))!
      expect(p).toMatchObject({ kind: 'silent', title: 'supervisord isn’t answering', reason: 'supervisord isn’t answering', retrying: true, raw: e })
      expect(p.title).not.toMatch(/isn’t running/)
    }
    expect(line({ Error: TIMEOUT })).toBe('supervisord didn’t answer Visor’s last check in time, or answered with an error, so Visor can’t show or control processes. Your config files are fine.')
  })

  it('never says “isn’t running” for a socket it may not open or a turned-down password', () => {
    expect(connectionProblem(server({ Error: DENIED }))).toMatchObject({ kind: 'denied', title: 'supervisord won’t let Visor in', retrying: true })
    expect(connectionProblem(server({ Error: AUTH }))).toMatchObject({ kind: 'auth', title: 'supervisord wants a password', retrying: true })
    expect(line({ Error: AUTH })).toContain('turned down the username and password')
    for (const e of [DENIED, AUTH]) expect(connectionProblem(server({ Error: e }))!.title).not.toMatch(/isn’t running/)
  })

  it('reads a setup error (no polling) as such', () => {
    const pw = 'cannot read the supervisord password: access denied'
    expect(connectionProblem(server({ Error: pw }))).toMatchObject({ kind: 'password', title: 'Visor can’t read the saved password', retrying: false })
    const noSocket = '/etc/supervisord.conf defines no socket or port: add an [unix_http_server] section with file= set'
    expect(connectionProblem(server({ Error: noSocket }))).toMatchObject({ kind: 'setup', title: 'Visor can’t connect to supervisord', retrying: false, raw: noSocket })
    expect(connectionProblem(server({ Error: '' }))).toMatchObject({ kind: 'setup', raw: '' })
  })
})

describe('connectionBadge', () => {
  it('says Not running only when supervisord isn’t running', () => {
    expect(connectionBadge(connectionProblem(server({ Error: NOT_RUNNING })))).toBe('Not running')
    expect(connectionBadge(connectionProblem(server({ Error: REFUSED })))).toBe('Not running')
  })
  it('says Not answering when a check got no answer', () => {
    for (const e of [TIMEOUT, HTTP_ERROR, EOF]) expect(connectionBadge(connectionProblem(server({ Error: e })))).toBe('Not answering')
  })
  it('says Not connected for a password, a closed socket or the setup', () => {
    expect(connectionBadge(connectionProblem(server({ Error: AUTH })))).toBe('Not connected')
    expect(connectionBadge(connectionProblem(server({ Error: DENIED })))).toBe('Not connected')
    expect(connectionBadge(connectionProblem(server({ Error: 'no socket in /x/supervisord.conf' })))).toBe('Not connected')
  })
  it('is empty while connected or not yet known', () => {
    expect(connectionBadge(connectionProblem(server({ Reachable: true, Health: 'ok' })))).toBeNull()
    expect(connectionBadge(connectionProblem(server({ Health: 'unknown' })))).toBeNull()
    expect(connectionBadge(null)).toBeNull()
  })
})

describe('landing', () => {
  it('waits until this computer’s first answer is known', () => {
    expect(landing(null)).toBeUndefined()
    expect(landing(server({ Health: 'unknown' }))).toBeUndefined()
  })
  it('is Remote servers when this computer isn’t set up, Doctor when it broke, else the dashboard', () => {
    expect(landing(server({ Health: 'unknown', NotSetUp: true }))).toBe('/servers')
    expect(landing(server({ Health: 'error', Error: NOT_RUNNING }))).toBe('/doctor')
    expect(landing(server({ Reachable: true, Health: 'ok' }))).toBeNull()
  })
})
