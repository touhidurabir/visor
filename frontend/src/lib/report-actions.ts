// What a server's report can do: its buttons' words, and the questions
// before anything on the server changes.
import type { ReportRow } from '../../bindings/github.com/touhidurabir/visor/internal/doctor/models'

/** The words of a row's button; "" when the row has none. */
export function actionLabel(r: Pick<ReportRow, 'ID' | 'Action'>): string {
  switch (r.Action) {
    case 'use-sudo':
      return r.ID === 'sudo' ? 'Enter it again…' : 'Turn on Use sudo…'
    case 'start':
      return 'Start it…'
    case 'create-folder':
      return 'Create it…'
  }
  return ''
}

/** The question before Visor starts supervisord or creates the folder. */
export function actionQuestion(action: string, server: string, production: boolean, dir: string): { title: string; message: string; confirmLabel: string } | null {
  const tag = production ? `${server} is tagged Production. ` : ''
  if (action === 'start')
    return { title: `Start supervisord on ${server}?`, message: `${tag}Every program set to start on its own starts too. Visor starts the server’s own service through systemd.`, confirmLabel: `Start on ${server}` }
  if (action === 'create-folder')
    return { title: `Create the folder on ${server}?`, message: `${tag}This is where its programs’ configs go: ${dir}. Nothing stops or restarts.`, confirmLabel: `Create on ${server}` }
  return null
}
