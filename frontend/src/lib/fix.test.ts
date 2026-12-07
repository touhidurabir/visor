import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { DoctorView } from '../../bindings/github.com/touhidurabir/visor/internal/app'
import type { Explanation, Plan } from '../../bindings/github.com/touhidurabir/visor/internal/fix'

const go = vi.hoisted(() => ({ Fix: vi.fn(), Run: vi.fn(), Running: vi.fn(), StopLeft: vi.fn(), CancelFix: vi.fn() }))
const events = vi.hoisted(() => ({ on: undefined as undefined | ((ev: { data: unknown }) => void) }))
vi.mock('../../bindings/github.com/touhidurabir/visor/internal/app', () => ({ DoctorService: go }))
vi.mock('../../bindings/events', () => ({ VisorFix: 'visor:fix' }))
vi.mock('@wailsio/runtime', () => ({ Events: { On: (_: string, f: (ev: { data: unknown }) => void) => ((events.on = f), () => {}) } }))

import { advance, askingNote, failureIntro, failureRows, runningCopy, useFix } from './fix'

const plan = (id: string, key = 'k', steps = 2) => ({ ID: id, Key: key, Title: 'T', Steps: Array.from({ length: steps }, (_, i) => ({ Title: `s${i}`, Detail: '', Admin: false })) }) as unknown as Plan
const view = (v: Partial<DoctorView> = {}) => ({ Situation: 'down', Fixes: [], ...v }) as DoctorView

describe('advance', () => {
  it('keeps each step’s state and the last 200 lines', () => {
    let s = { states: ['', ''], lines: [] as string[] }
    s = advance(s, { Step: 0, State: 'run', Output: '' })
    s = advance(s, { Step: 0, State: 'run', Output: Array.from({ length: 250 }, (_, i) => `l${i}`).join('\n') })
    expect(s.states).toEqual(['run', ''])
    expect(s.lines).toHaveLength(200)
    expect(s.lines.at(-1)).toBe('l249')
    s = advance(s, { Step: 0, State: 'done', Output: '' })
    expect(s.states).toEqual(['done', ''])
  })
})

describe('words', () => {
  const e = { Title: 'Fix the config, then start again', What: 'a', Why: 'b', Do: 'c', Action: 'open-config', Arg: '/x/q.ini', Details: 'd' } as Explanation
  it('fills the three rows', () => {
    expect(failureRows(e)).toEqual([['What happened', 'a'], ['Why', 'b'], ['What to do', 'c']])
  })
  it('introduces a failure by what it left behind', () => {
    expect(failureIntro(view({ Situation: 'down', Failure: e }))).toEqual({ headline: 'supervisord didn’t start', lede: 'One of your programs has a mistake in its config.' })
    expect(failureIntro(view({ Situation: 'nosup', Failure: { ...e, Action: 'retry' } as Explanation }))?.lede).toBe('The install stopped before it finished. Nothing else was changed.')
    expect(failureIntro(view({ Situation: 'ready', Failure: null }))).toBeNull()
  })
  it('says what it works on', () => {
    expect(runningCopy('setup', true)).toEqual({ headline: 'Setting up supervisord', lede: 'You can keep using your Mac. This finishes even if you close the window.' })
    expect(runningCopy('setup', false).lede).toBe('Don’t turn the computer off while it installs.')
    expect(askingNote(false, 'setup')).toMatch(/can’t be cancelled halfway/)
    expect(runningCopy('start', true).headline).toBe('Starting supervisord')
    expect(runningCopy('takeover', true).headline).toBe('Running supervisord as you')
    expect(askingNote(true)).toMatch(/^macOS asks for an administrator’s password/)
    expect(askingNote(false)).toMatch(/^Your system asks/)
    expect(failureIntro(view({ Situation: 'denied', Failure: { ...e, Action: 'retry' } as Explanation }))?.headline).toBe('supervisord won’t let Visor in')
  })
})

describe('useFix', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    go.Running.mockResolvedValue({ Plan: null, States: [], Output: '' })
  })

  it('shows progress while it runs, and hands over the checks after it', async () => {
    let finish!: (v: DoctorView) => void
    go.Fix.mockReturnValue(new Promise((r) => (finish = r)))
    const adopted: DoctorView[] = []
    const f = useFix((v) => adopted.push(v))
    const done = f.run(plan('start'))
    expect(f.running.value?.plan.ID).toBe('start')
    expect(go.Fix).toHaveBeenCalledWith('start', 'k')
    events.on!({ data: { Fix: 'start', Step: 0, State: 'run', Output: 'hello' } })
    expect(f.running.value?.lines).toEqual(['hello'])
    finish(view({ Situation: 'ready' }))
    await done
    expect(f.running.value).toBeNull()
    expect(adopted.at(-1)?.Situation).toBe('ready')
  })

  it('looks again when something changed, and says so', async () => {
    go.Fix.mockRejectedValue(new Error('something changed. Look again before you start'))
    go.Run.mockResolvedValue(view({ Fixes: [plan('start', 'new')] }))
    const adopted: DoctorView[] = []
    const f = useFix((v) => adopted.push(v))
    await f.run(plan('start'))
    expect(f.notice.value).toBe('Something changed. Look again before you start.')
    expect(adopted.at(-1)?.Fixes?.[0].Key).toBe('new')
  })

  it('picks up a fix that runs already', async () => {
    go.Running.mockResolvedValue({ Plan: plan('setup'), States: ['done', 'run'], Output: 'a\nb' })
    const f = useFix(() => {})
    await f.resume()
    expect(f.running.value).toMatchObject({ states: ['done', 'run'], lines: ['a', 'b'] })
    go.Run.mockResolvedValue(view({ Situation: 'ready' }))
    events.on!({ data: { Fix: 'setup', Step: 0, State: 'end', Output: '' } })
    await vi.waitFor(() => expect(f.running.value).toBeNull())
    expect(go.Run).toHaveBeenCalled()
  })

  it('a fix that ends while a window picks it up doesn’t stay on screen', async () => {
    go.Running.mockResolvedValueOnce({ Plan: plan('setup'), States: ['run'], Output: '' })
    go.Run.mockResolvedValue(view({ Situation: 'ready' }))
    const seen: DoctorView[] = []
    const f = useFix((v) => seen.push(v))
    await f.resume()
    expect(f.running.value).toBeNull()
    expect(seen.at(-1)?.Situation).toBe('ready')
  })

  it('says so when another window is busy and has nothing to show yet', async () => {
    go.Fix.mockRejectedValue(new Error('Visor is already working on this'))
    const f = useFix(() => {})
    await f.run(plan('start'))
    expect(f.notice.value).toMatch(/already working on this/)
    expect(f.running.value).toBeNull()
  })

  it('a result nobody saw comes with fresh checks', async () => {
    let finish!: (v: DoctorView) => void
    go.Fix.mockReturnValue(new Promise((r) => (finish = r)))
    const first = useFix(() => {})
    const done = first.run(plan('start'))
    first.leave()
    finish(view({ Situation: 'down', Failure: { Title: 'why' } as Explanation }))
    await done
    const seen: DoctorView[] = []
    const next = useFix((v) => seen.push(v))
    go.Run.mockResolvedValue(view({ Situation: 'down', Version: 'now' }))
    await next.resume()
    expect(seen.at(-1)).toMatchObject({ Version: 'now', Failure: { Title: 'why' } })
  })

  it('runs the same plan again, but never one nobody saw', async () => {
    go.Fix.mockResolvedValue(view({ Failure: { Title: 'x' } as Explanation }))
    const f = useFix(() => {})
    await f.run(plan('start', 'same'))
    go.Run.mockResolvedValue(view({ Fixes: [plan('start', 'same')] }))
    await f.again()
    expect(go.Fix).toHaveBeenCalledTimes(2)
    go.Run.mockResolvedValue(view({ Fixes: [plan('start', 'other')] }))
    await f.again()
    expect(go.Fix).toHaveBeenCalledTimes(2)
  })
})
