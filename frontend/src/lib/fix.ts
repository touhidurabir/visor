// Doctor's fixes on the page: run one by its id and key (never a command),
// follow its progress, and word how it ended. The state outlives the page,
// so a fix that ends while another page is open still shows its result.
import { Events } from '@wailsio/runtime'
import { ref } from 'vue'
import { VisorFix } from '../../bindings/events'
import { DoctorService, type DoctorView } from '../../bindings/github.com/touhidurabir/visor/internal/app'
import type { Explanation, Plan } from '../../bindings/github.com/touhidurabir/visor/internal/fix'
import { describeError } from './faults'

const KEEP = 200

export interface RunState {
  states: string[]
  lines: string[]
}
export interface RunningFix extends RunState {
  plan: Plan
}
interface Progress {
  Step: number
  State: string
  Output: string
}

/** The state after one progress event. */
export function advance(s: RunState, p: Progress): RunState {
  const states = s.states.slice()
  states[p.Step] = p.State
  const lines = p.Output ? [...s.lines, ...p.Output.split('\n')].slice(-KEEP) : s.lines
  return { states, lines }
}

/** The headline and lede while a fix runs. */
export function runningCopy(id: string, mac: boolean): { headline: string; lede: string } {
  switch (id) {
    case 'setup':
      if (!mac) return { headline: 'Setting up supervisord', lede: 'Don’t turn the computer off while it installs.' }
      return { headline: 'Setting up supervisord', lede: 'You can keep using your Mac. This finishes even if you close the window.' }
    case 'folder':
      return { headline: 'Creating the folder', lede: 'This takes a moment.' }
    case 'own-folder':
      return { headline: 'Making the folder yours', lede: 'This takes a moment.' }
    case 'takeover':
      return { headline: 'Running supervisord as you', lede: 'This takes a few seconds, or longer when programs need time to stop.' }
    case 'open-socket':
      return { headline: 'Letting Visor in', lede: 'This takes a few seconds, or longer when programs need time to stop.' }
    case 'undo-conf':
      return { headline: 'Putting it back', lede: 'This takes a few seconds, or longer when programs need time to stop.' }
  }
  return { headline: 'Starting supervisord', lede: 'This takes a few seconds, or longer when programs have to stop first.' }
}

/** The headline and lede above a failure; null when there is none. */
export function failureIntro(v: DoctorView | null): { headline: string; lede: string } | null {
  if (!v?.Failure) return null
  if (v.Situation === 'nosup') return { headline: 'supervisord isn’t installed yet', lede: 'The install stopped before it finished. Nothing else was changed.' }
  if (v.Failure.Action === 'open-config') return { headline: 'supervisord didn’t start', lede: 'One of your programs has a mistake in its config.' }
  if (v.Situation === 'denied') return { headline: 'supervisord won’t let Visor in', lede: 'It belongs to the administrator and not to you.' }
  if (v.Situation === 'down') return { headline: 'supervisord didn’t start', lede: 'Visor tried, and it isn’t running yet.' }
  return { headline: 'That didn’t work', lede: 'Visor stopped, and nothing more was changed.' }
}

/** What a step that runs as the administrator is waiting for. */
export function askingNote(mac: boolean, id = ''): string {
  if (id === 'setup') return 'Your system asks for your password. An install can’t be cancelled halfway: that could break other software.'
  return `${mac ? 'macOS' : 'Your system'} asks for an administrator’s password. After that Visor can’t stop this step, and it may take a while: your programs get time to stop.`
}

/** What happened, why, and what to do. */
export function failureRows(e: Explanation): [label: string, text: string][] {
  return [
    ['What happened', e.What],
    ['Why', e.Why],
    ['What to do', e.Do],
  ]
}

const running = ref<RunningFix | null>(null)
const notice = ref('')
let mine = false // this window started the running fix, so its answer comes back here
let last: Plan | null = null
let adopt: ((v: DoctorView) => void) | null = null
let missed: DoctorView | null = null // a result nobody was there to see
let listening = false

function deliver(v: DoctorView) {
  if (adopt) adopt(v)
  else missed = v
}

function listen() {
  if (listening) return
  listening = true
  Events.On(VisorFix, (ev: { data: unknown }) => {
    const p = ev.data as Progress
    if (!running.value) return
    if (p.State !== 'end') {
      running.value = { ...running.value, ...advance(running.value, p) }
    } else if (!mine) {
      void look()
    }
  })
}

async function look() {
  try {
    deliver(await DoctorService.Run())
  } finally {
    running.value = null
  }
}

async function run(plan: Plan): Promise<void> {
  listen()
  notice.value = ''
  last = plan
  mine = true
  running.value = { plan, states: (plan.Steps ?? []).map(() => ''), lines: [] }
  try {
    deliver(await DoctorService.Fix(plan.ID, plan.Key))
  } catch (e) {
    const text = describeError(e)
    if (/already working/.test(text)) {
      mine = false
      if (!(await resume())) notice.value = 'Visor is already working on this. Try again in a moment.'
      return
    }
    notice.value = /something changed/i.test(text) ? 'Something changed. Look again before you start.' : text
    deliver(await DoctorService.Run())
  } finally {
    if (mine) running.value = null
    mine = false
  }
}

/** Runs the last plan again when it is still the one that was shown; else the new one waits for a click. */
async function again(): Promise<void> {
  const v = await DoctorService.Run()
  deliver(v)
  const same = (v.Fixes ?? []).find((p) => last && p.ID === last.ID && p.Key === last.Key)
  if (same) await run(same)
}

/** Picks up a fix that runs already, or a result nobody saw. False when there is neither. */
async function resume(): Promise<boolean> {
  listen()
  if (running.value && mine) return true
  if (missed && adopt) {
    // It may have ended a while ago: what it said, on how things are now.
    const old = missed
    missed = null
    adopt(old)
    const now = await DoctorService.Run()
    deliver({ ...now, Failure: now.Failure ?? (now.Situation === old.Situation ? old.Failure : null), Note: now.Situation === old.Situation ? old.Note : '' })
    return true
  }
  const r = await DoctorService.Running()
  if (!r.Plan) {
    running.value = null
    return false
  }
  running.value = { plan: r.Plan, states: r.States ?? [], lines: r.Output ? r.Output.split('\n') : [] }
  // Its end may have been told before there was anything here to end.
  if (!(await DoctorService.Running()).Plan && running.value && !mine) await look()
  return true
}

async function stopLeft(key: string): Promise<void> {
  notice.value = ''
  try {
    deliver(await DoctorService.StopLeft(key))
  } catch (e) {
    const text = describeError(e)
    notice.value = /something changed/i.test(text) ? 'Something changed. Look again before you stop them.' : text
    deliver(await DoctorService.Run())
  }
}

/** The fix that runs, and what starts one. view takes the checks after it. */
export function useFix(view: (v: DoctorView) => void) {
  adopt = view
  return {
    running,
    notice,
    run,
    again,
    resume,
    stopLeft,
    cancel: () => DoctorService.CancelFix(),
    /** The page is gone: a result waits for the next one. */
    leave: () => {
      if (adopt === view) adopt = null
    },
  }
}
