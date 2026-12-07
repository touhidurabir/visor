import { describe, expect, it } from 'vitest'
import { actionLabel, actionQuestion } from './report-actions'

describe('report actions', () => {
  it('names each button', () => {
    expect(actionLabel({ ID: 'socket', Action: 'use-sudo' })).toBe('Turn on Use sudo…')
    expect(actionLabel({ ID: 'sudo', Action: 'use-sudo' })).toBe('Enter it again…')
    expect(actionLabel({ ID: 'socket', Action: 'start' })).toBe('Start it…')
    expect(actionLabel({ ID: 'write', Action: 'create-folder' })).toBe('Create it…')
    expect(actionLabel({ ID: 'socket', Action: '' })).toBe('')
  })
  it('asks first, naming the server, and says Production when it is tagged so', () => {
    const start = actionQuestion('start', 'web-1', true, '')
    expect(start?.title).toBe('Start supervisord on web-1?')
    expect(start?.message).toMatch(/^web-1 is tagged Production\. Every program/)
    expect(start?.confirmLabel).toBe('Start on web-1')
    const create = actionQuestion('create-folder', 'web-1', false, '/etc/supervisor/conf.d')
    expect(create?.message).toBe('This is where its programs’ configs go: /etc/supervisor/conf.d. Nothing stops or restarts.')
    expect(actionQuestion('use-sudo', 'web-1', false, '')).toBeNull()
  })
})
