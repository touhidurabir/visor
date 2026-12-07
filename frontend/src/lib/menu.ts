// Choices from Visor's menu bar that the page carries out (visor:menu):
// "find", "reload" (check supervisord's config for changes) and
// "restart-all". The page that is showing handles them; Reload Config and
// Restart All go to the dashboard first when nothing on screen can.
// "doctor" goes to Doctor: Go's ShellService.OpenDoctor sends it in the
// server build, which has no main window to show at Doctor.
import { Events } from '@wailsio/runtime'
import { VisorMenu } from '../../bindings/events'

type Router = { push: (to: string) => unknown }

const handlers = new Map<string, () => void>()
const toDashboard = new Set(['reload', 'restart-all'])
/** The menu choice that goes to Doctor (internal/app menuDoctor). */
export const DOCTOR_MENU = 'doctor'
const toRoute = new Map([[DOCTOR_MENU, '/doctor']])
let pending: string | null = null
let off: (() => void) | null = null
let current: Router | null = null

/** Starts listening for menu choices (once, from the app shell). */
export function followMenu(router: Router) {
  off?.()
  current = router
  off = Events.On(VisorMenu, (ev: { data: unknown }) => runMenu(String(ev.data)))
}

/**
 * Carries out a menu choice as if it came from the menu bar. Linux has no
 * menu bar, so its keyboard shortcuts (lib/shortcuts.ts) come here.
 */
export function runMenu(name: string) {
  const run = handlers.get(name)
  if (run) return run()
  // ShellService.ConnectServer, in the server build: its own path and no other.
  const route = name === '/servers' || name.startsWith('/servers?connect=') ? name : toRoute.get(name)
  if (route) return void current?.push(route)
  if (toDashboard.has(name)) {
    pending = name
    void current?.push('/')
  }
}

/** Handles name while the calling page is showing; returns the undo. */
export function onMenu(name: string, run: () => void): () => void {
  handlers.set(name, run)
  return () => {
    if (handlers.get(name) === run) handlers.delete(name)
  }
}

/** Whether name was chosen before this page showed (then forgets it). */
export function takePendingMenu(name: string): boolean {
  if (pending !== name) return false
  pending = null
  return true
}

/** For tests. */
export function resetMenu() {
  off?.()
  off = null
  current = null
  handlers.clear()
  pending = null
}
