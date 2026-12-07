<script setup lang="ts">
// Doctor (spec §5.1, board 1 · First launch / setup): the five setup checks
// beside the lens, each with its status in words, and under them one card
// with the fix for the first one that fails (what's wrong → what to do →
// Check again). On first launch
// (firstRun) it fills the window until setup is finished; it is also the
// Doctor page in the sidebar. What Visor can fix itself is a card above the
// checks (FixOffer), and runs only when it is clicked; everything else is a
// command to copy or a file to choose.
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { DoctorService, SettingsService, type DoctorView } from '../../bindings/github.com/touhidurabir/visor/internal/app'
import CommandBlock from '../components/CommandBlock.vue'
import DiffView from '../components/DiffView.vue'
import DoctorServers from '../components/DoctorServers.vue'
import FixFailure from '../components/FixFailure.vue'
import FixOffer from '../components/FixOffer.vue'
import FixProgress from '../components/FixProgress.vue'
import LeftCard from '../components/LeftCard.vue'
import Lens from '../components/Lens.vue'
import { copyText } from '../lib/clipboard'
import { installCommandsFor, lensText, mkdirCommand, offersServers, rootFixes, situationCopy, startCommand, stepLook } from '../lib/doctor'
import { describeError } from '../lib/faults'
import { failureIntro, runningCopy, useFix } from '../lib/fix'
import { configRoute } from '../lib/links'
import { loginLocked, useLaunchAtLogin } from '../lib/login-item'
import { showToast } from '../lib/toast'
import { isMac, trayName } from '../lib/platform'

const props = defineProps<{ firstRun?: boolean }>()
const emit = defineEmits<{
  /** First-run setup is finished: show the app, on this page. */
  done: [route?: string]
  /** Leave first-run Doctor for a page (setup isn't finished). */
  leave: [route: string]
}>()

const router = useRouter()
const view = ref<DoctorView | null>(null)
const loadError = ref('')
const checking = ref(false)
const runs = ref(0) // re-keys the lens so it plays again after Check again

// The config chooser (No config, and "It's installed somewhere else…").
const pathDraft = ref('')
const pathError = ref('')
const saving = ref(false)
const chooserOpen = ref(false)
const rootHelpOpen = ref(false)

// First-run toggles; both on by default (spec §5.1).
const login = useLaunchAtLogin()
const loginOn = ref(true)
const notifyOn = ref(true)
const finishing = ref(false)

const copied = ref('')

// What Visor can do itself, and how it goes.
const fixer = useFix((v) => adopt(v))
const { running, notice } = fixer
// The second way, when there is one: "Keep it as the administrator…".
const other = ref(false)
const ways = computed(() => (view.value?.Fixes ?? []).filter((p) => p.ID !== 'undo-conf'))
const offer = computed(() => (other.value && ways.value[1]) || ways.value[0] || null)
const putBack = computed(() => (view.value?.Fixes ?? []).find((p) => p.ID === 'undo-conf') ?? null)
const guide = computed(() => view.value?.Guide ?? null)
const failure = computed(() => view.value?.Failure ?? null)
const stopping = ref(false)
// A start would run what is left running twice; the other fixes don't.
const startsIt = (id: string) => id === 'setup' || id === 'start'
// A card above the checks says what to do, so the one below them doesn't.
const answered = computed(() => !!(offer.value || guide.value || failure.value))

const situation = computed(() => view.value?.Situation ?? 'ready')
const words = computed(() => {
  if (running.value) return runningCopy(running.value.plan.ID, isMac())
  const failed = failureIntro(view.value)
  if (failed) return failed
  if (view.value?.Guide?.ID === 'homebrew' || view.value?.Guide?.ID === 'homebrew-intel')
    return { headline: 'First, Homebrew', lede: 'Visor installs supervisord with Homebrew, a free tool that installs software on a Mac. It isn’t on this Mac yet.' }
  const w = situationCopy(situation.value, isMac())
  if (view.value?.Note) return { ...w, lede: view.value.Note }
  if (offer.value?.ID === 'open-socket') return { headline: 'Let Visor in', lede: 'supervisord keeps running as the administrator, and only you get access to it.' }
  if (situation.value === 'ready' && view.value?.Configs === 0) return { ...w, lede: 'supervisord is installed and running. It has no programs yet, so add your first one.' }
  if (offer.value?.ID === 'setup' && !isMac()) return { ...w, lede: 'To manage this computer, Visor needs supervisord on it. Visor can set it up for you.' }
  if (offer.value?.Badge === 'Intel Mac') return { ...w, lede: 'Visor can set it up, but on this Mac it takes much longer.' }
  return w
})
// Linux: the distro's commands, the group fix, and warnings (nil on macOS).
const linux = computed(() => view.value?.Linux ?? null)
const installCommands = computed(() => installCommandsFor(view.value))
const terminal = computed(() => (isMac() ? 'Terminal' : 'a terminal'))
const lens = computed(() => lensText(view.value ?? { Steps: [] }))
const steps = computed(() => view.value?.Steps ?? [])
const segments = computed(() => steps.value.map((s) => s.Status))
const notMoved = computed(() => !!view.value && !view.value.Moved)
const loginLockedNow = computed(() => notMoved.value || loginLocked(login.view.value?.Status ?? ''))
const loginLabel = computed(() => {
  if (notMoved.value) return 'Open Visor when I log in (after you move it)'
  if (login.view.value?.Status === 'unsupported') return isMac() ? 'Open Visor when I log in (in the installed Visor.app)' : 'Open Visor when I log in (in the installed Visor)'
  return 'Open Visor when I log in'
})
const fixes = computed(() => rootFixes(view.value?.User ?? ''))
// The folder fix: create it when it's missing, else make it yours.
const folderFix = computed(() => {
  const dir = view.value?.IncludeDir ?? ''
  if (view.value?.IncludeMissing) return { label: 'Create the folder your programs go in', command: mkdirCommand(dir) }
  return { label: 'To add and edit configs, make the folder yours', command: view.value?.FolderCommand ?? '' }
})
const showChooser = computed(() => situation.value === 'noconf' || (situation.value === 'nosup' && chooserOpen.value))


function adopt(v: DoctorView) {
  view.value = v
  other.value = false
  runs.value++
  if (!pathDraft.value || v.Overridden) pathDraft.value = v.Overridden ? v.ConfigPath : (v.Looked?.length === 1 ? v.Looked[0] : '')
}

async function run() {
  checking.value = true
  try {
    adopt(await DoctorService.Run())
    loadError.value = ''
  } catch (e) {
    loadError.value = describeError(e)
  } finally {
    checking.value = false
  }
}

onMounted(async () => {
  window.addEventListener('focus', backFromGuide)
  if (props.firstRun) void login.load()
  if (!(await fixer.resume().catch(() => false)) || !view.value) void run()
})
onUnmounted(() => {
  window.removeEventListener('focus', backFromGuide)
  fixer.leave()
})

// Back from Homebrew's page or Apple's installer: look again by itself.
function backFromGuide() {
  if (/^(homebrew|homebrew-intel|devtools)$/.test(guide.value?.ID ?? '') && !checking.value && !running.value) void run()
}

// The words above change when a fix starts and when it ends: read them.
const title = ref<HTMLElement | null>(null)
watch(
  () => !!running.value,
  async () => {
    await nextTick()
    title.value?.focus()
  },
)

async function runFix(plan = offer.value) {
  if (plan) await fixer.run(plan).catch((e) => showToast(describeError(e), 'error'))
}
async function retry() {
  if (failure.value?.Action === 'terminal') return run() // look at what they did by hand
  checking.value = true
  try {
    await fixer.again()
  } catch (e) {
    showToast(describeError(e), 'error')
  } finally {
    checking.value = false
  }
}
async function stopLeft() {
  stopping.value = true
  try {
    await fixer.stopLeft(view.value?.LeftKey ?? '')
  } catch (e) {
    showToast(describeError(e), 'error')
  } finally {
    stopping.value = false
  }
}
async function openTerminal() {
  try {
    await DoctorService.OpenTerminal(offer.value?.Key ?? '')
  } catch (e) {
    showToast(describeError(e), 'error')
  }
}
async function openGuide(name: string) {
  try {
    await DoctorService.OpenGuide(name)
  } catch (e) {
    showToast(describeError(e), 'error')
  }
}
function openConfig(path: string) {
  const to = router.resolve(configRoute(path, { tab: 'config' })).fullPath
  if (props.firstRun) emit('leave', to)
  else void router.push(to)
}

async function choose() {
  try {
    const path = await SettingsService.ChooseConfig()
    if (path) {
      pathDraft.value = path
      pathError.value = ''
    }
  } catch (e) {
    pathError.value = describeError(e)
  }
}

async function useConfig() {
  saving.value = true
  pathError.value = ''
  try {
    adopt(await DoctorService.UseConfig(pathDraft.value))
    chooserOpen.value = false
  } catch (e) {
    pathError.value = describeError(e)
  } finally {
    saving.value = false
  }
}

// The command to copy when Visor doesn't start it: this config's, else
// Homebrew's on macOS, the system service's or supervisord -c on Linux.
const manualStart = computed(() => {
  if (view.value?.StartCommand) return view.value.StartCommand
  const l = linux.value
  if (!l) return startCommand
  return l.SystemService ? `sudo systemctl enable --now ${l.Service}` : `supervisord -c ${view.value?.ConfigPath || '/path/to/supervisord.conf'}`
})
async function copy(text: string) {
  try {
    await copyText(text)
    copied.value = text
  } catch (e) {
    showToast(describeError(e), 'error')
  }
}

/** Open the app: on first run this finishes setup with the toggles as left. */
async function openDashboard(withToggles: boolean, to = '/') {
  if (!props.firstRun) {
    void router.push(to)
    return
  }
  finishing.value = true
  try {
    const warning = await DoctorService.Finish(withToggles && loginOn.value && !loginLockedNow.value, withToggles ? notifyOn.value : (view.value?.Notify ?? true))
    if (warning) showToast(warning, 'error')
    emit('done', to)
  } catch (e) {
    showToast(describeError(e), 'error')
  } finally {
    finishing.value = false
  }
}

function openSettings() {
  if (props.firstRun) emit('leave', '/settings')
  else void router.push('/settings')
}
</script>

<template>
  <div :class="['doctor', { embedded: !firstRun }]">
    <!-- First launch fills the window: a title bar strip under the traffic
         lights (hidden-inset title bar), so it reads as the app, not a page. -->
    <!-- The macOS window has no title bar of its own (hidden inset); Linux's does. -->
    <div v-if="firstRun && isMac()" class="titlebar"><span>Visor</span></div>

    <div class="body">
      <div v-if="loadError && !view" class="load-error" role="alert">
        <strong>Couldn’t run the checks</strong>
        <p>{{ loadError }}</p>
        <button type="button" class="btn" @click="run">Try again</button>
        <DoctorServers class="after-error" :first-run="firstRun" />
      </div>

      <div v-else-if="view" class="layout">
        <div class="lens-col">
          <Lens :key="runs" :segments="segments" :big="lens.big" :small="lens.small" :pulse="lens.big === '✓'" />
        </div>

        <div class="text-col" :aria-busy="checking">
          <div v-for="w in linux?.Warnings ?? []" :key="w.ID" class="moved" role="status" :data-testid="`warning-${w.ID}`">
            <span class="bang" aria-hidden="true">!</span>
            <div>
              <strong>{{ w.Title }}</strong>
              <span>{{ w.Detail }}</span>
              <div v-if="w.Command" class="cmd">
                <code>{{ w.Command }}</code>
                <button type="button" class="btn copy" @click="copy(w.Command)">{{ copied === w.Command ? 'Copied' : 'Copy' }}</button>
              </div>
            </div>
          </div>

          <div v-if="notMoved && isMac()" class="moved" role="status">
            <span class="bang" aria-hidden="true">!</span>
            <div>
              <strong>Move Visor to Applications first</strong>
              <span>It’s running from the disk image or Downloads, so it can’t open when you log in and macOS may forget your settings for it. Quit Visor, drag it into Applications, and open it from there.</span>
            </div>
          </div>

          <div class="intro">
            <h1 ref="title" class="display" tabindex="-1">{{ words.headline }}</h1>
            <p class="lede">{{ words.lede }}</p>
          </div>

          <p v-if="notice && !running" class="notice" role="status">{{ notice }}</p>

          <FixProgress v-if="running" :fix="running" @cancel="fixer.cancel()" />
          <FixFailure
            v-else-if="failure"
            :failure="failure"
            :busy="checking"
            :retry="failure.Action === 'terminal' ? 'Check again' : situation === 'down' ? 'Start again' : 'Try again'"
            @retry="retry"
            @open="openConfig"
            @terminal="openTerminal"
          />
          <section v-else-if="guide && /^homebrew(-intel)?$/.test(guide.ID)" class="card fix" aria-labelledby="homebrew-guide">
            <h2 id="homebrew-guide" class="sec">Get Homebrew</h2>
            <ol v-if="guide.ID === 'homebrew'" class="guide-steps">
              <li>Download its installer<span class="meta">The .pkg file on Homebrew’s own page</span></li>
              <li>Open it and follow the steps<span class="meta">macOS asks for your password there, not Visor</span></li>
              <li>Come back here<span class="meta">Visor notices and carries on</span></li>
            </ol>
            <p v-else class="note">Homebrew’s one-step installer is for Apple Silicon only. This Mac has an Intel chip, so follow the steps on Homebrew’s page, which use Terminal, and come back here. Homebrew plans to stop working on Intel Macs in or after September 2027.</p>
            <div class="actions">
              <button type="button" class="btn primary lg" @click="openGuide('homebrew')">Open Homebrew’s page</button>
              <button type="button" class="btn" :disabled="checking" @click="run">{{ checking ? 'Checking…' : 'Check again' }}</button>
              <button v-if="!chooserOpen" type="button" class="btn" @click="chooserOpen = true">It’s installed somewhere else…</button>
            </div>
          </section>
          <section v-else-if="guide" class="card fix" aria-labelledby="guide-title" :data-guide="guide.ID">
            <h2 id="guide-title" class="sec">{{ guide.Title }}</h2>
            <p class="note">{{ guide.Text }}</p>
            <CommandBlock v-if="guide.Commands && guide.ID !== 'devtools'" :text="guide.Commands" />
            <div v-if="guide.ID !== 'root'" class="actions">
              <button v-if="guide.ID === 'devtools'" type="button" class="btn primary lg" @click="openGuide('devtools')">Get Apple’s tools</button>
              <button type="button" :class="['btn', { 'primary lg': guide.ID !== 'devtools' }]" :disabled="checking" @click="run">{{ checking ? 'Checking…' : 'Check again' }}</button>
            </div>
          </section>
          <FixOffer v-else-if="offer" :plan="offer" :left="startsIt(offer.ID) ? view.Left : []" :busy="checking" :stopping="stopping" @run="runFix()" @stop="stopLeft">
            <template v-if="ways.length > 1">
              <button v-if="!other" type="button" class="btn" @click="other = true">Keep it as the administrator…</button>
              <button v-else type="button" class="btn" @click="other = false">Back</button>
            </template>
            <button v-if="situation === 'nosup' && !chooserOpen" type="button" class="btn" @click="chooserOpen = true">It’s installed somewhere else…</button>
            <button v-else-if="situation === 'down'" type="button" class="btn" :disabled="checking" @click="run">{{ checking ? 'Checking…' : 'Check again' }}</button>
          </FixOffer>

          <LeftCard
            v-if="!running && ((view.Left?.length && !(offer && startsIt(offer.ID)) && !guide) || view.Doubled?.length)"
            :left="offer && startsIt(offer.ID) ? [] : (view.Left ?? [])"
            :doubled="view.Doubled ?? []"
            :command="view.LeftCommand"
            :stopping="stopping"
            @stop="stopLeft"
          />

          <!-- First launch: before the checks, so the default window shows it without scrolling. -->
          <DoctorServers v-if="firstRun && !running && offersServers(situation)" first-run />

          <ol v-if="!running" class="card checks" aria-label="What Visor checked">
            <li v-for="(st, i) in steps" :key="st.ID" class="step" :data-status="st.Status">
              <span :class="['mark', `m-${stepLook(st.Status).tone}`, `d-${i}`]" aria-hidden="true">{{ stepLook(st.Status).glyph }}</span>
              <span class="step-text">
                <span :class="['step-title', { 't-wait': st.Status === 'wait' }]">{{ st.Title }}</span>
                <span v-if="st.Detail" class="path">{{ st.Detail }}</span>
              </span>
              <span :class="['badge', 'word', `b-${stepLook(st.Status).tone}`]" data-testid="step-word">{{ stepLook(st.Status).word }}</span>
            </li>
          </ol>

          <!-- What to do: one card under the checks, for every situation. -->
          <section v-if="!running && (!answered || showChooser || situation === 'notwritable' || /^(root|unchecked)$/.test(guide?.ID ?? ''))" class="card fix" aria-label="What to do">
            <!-- All found -->
            <template v-if="situation === 'ready'">
              <div v-if="firstRun" class="toggles">
                <label :class="['toggle', { off: loginLockedNow }]">
                  <input
                    type="checkbox"
                    :checked="loginOn && !loginLockedNow"
                    :disabled="loginLockedNow"
                    @change="loginOn = ($event.target as HTMLInputElement).checked"
                  />{{ loginLabel }}
                </label>
                <label class="toggle"><input v-model="notifyOn" type="checkbox" />Notify me when a watched process fails</label>
              </div>
              <div class="actions">
                <button type="button" class="btn primary lg" :disabled="finishing" @click="openDashboard(true)">Open dashboard</button>
                <button v-if="view.Configs === 0" type="button" class="btn" :disabled="finishing" @click="openDashboard(true, '/new')">Add a program</button>
                <span class="meta">Visor also lives in your {{ trayName() }}.</span>
              </div>
            </template>
            <details v-if="putBack" class="option">
              <summary>See what changed in supervisord.conf</summary>
              <p>Visor added this so it can reach supervisord. Put it back, and supervisord is the administrator’s alone again: your programs restart and Visor can’t reach them.</p>
              <DiffView :from="putBack.After" :to="putBack.Before" :context="1" label="What Visor changed" />
              <div class="actions">
                <button type="button" class="btn" :disabled="checking" @click="runFix(putBack)">Put it back</button>
              </div>
            </details>

            <!-- Not installed -->
            <template v-if="situation === 'nosup' && !answered">
              <h2 class="sec">Run {{ installCommands.length === 1 ? 'this' : 'these' }} in {{ terminal }}, then check again</h2>
              <div v-for="c in installCommands" :key="c" class="cmd">
                <code>{{ c }}</code>
                <button type="button" class="btn copy" @click="copy(c)">{{ copied === c ? 'Copied' : 'Copy' }}</button>
              </div>
                            <div class="actions">
                <button type="button" class="btn primary lg" :disabled="checking" @click="run">{{ checking ? 'Checking…' : 'Check again' }}</button>
                <button v-if="!chooserOpen" type="button" class="btn" @click="chooserOpen = true">It’s installed somewhere else…</button>
              </div>
            </template>

            <!-- No config / installed somewhere else -->
            <div v-if="showChooser" :class="['part', { split: situation === 'nosup' && !answered }]">
              <label for="doctor-conf" class="sec">Your supervisord.conf</label>
              <div class="pick">
                <input
                  id="doctor-conf"
                  v-model.trim="pathDraft"
                  class="input path-input"
                  type="text"
                  spellcheck="false"
                  autocomplete="off"
                  placeholder="/path/to/supervisord.conf"
                  :disabled="view.Overridden"
                  @keydown.enter="useConfig"
                />
                <button type="button" class="btn" :disabled="view.Overridden" @click="choose">Choose…</button>
              </div>
              <p v-if="view.Overridden" class="meta note">Set by VISOR_CONFIG. Unset it to choose a file here.</p>
              <p v-if="pathError" class="field-error" role="alert">{{ pathError }}</p>
              <details v-if="view.Looked?.length" class="looked">
                <summary>Where Visor looked</summary>
                <div class="path">
                  <div v-for="p in view.Looked" :key="p">{{ p }}</div>
                </div>
              </details>
              <div class="actions">
                <button type="button" class="btn primary lg" :disabled="saving || view.Overridden || !pathDraft" @click="useConfig">
                  {{ saving ? 'Checking…' : 'Use this config' }}
                </button>
              </div>
            </div>

            <!-- Not running -->
            <template v-if="situation === 'down' && !answered">
              <h2 class="sec">{{ linux?.SystemService ? 'Start the system service' : 'Start it as your user' }}</h2>
              <p v-if="linux?.SystemService" class="meta note">
                This is the system’s supervisord (its config is under <code class="inline">/etc</code>), so systemd runs it as root and starting it
                needs sudo. Run this in a terminal; <code class="inline">enable --now</code> also starts it at every boot:
              </p>
              <p v-else-if="view.Foreground" class="meta note">
                This config keeps supervisord in the foreground (<code class="inline">nodaemon=true</code>), the way launchd runs it, so Visor
                doesn’t start it. Start it the way you set it up, or run this in {{ terminal }}:
              </p>
              <div class="cmd">
                <code>{{ manualStart }}</code>
                <button type="button" class="btn copy" @click="copy(manualStart)">{{ copied === manualStart ? 'Copied' : 'Copy' }}</button>
              </div>
              <div class="actions">
                <button type="button" class="btn primary lg" :disabled="checking" @click="run">{{ checking ? 'Checking…' : 'Check again' }}</button>
                <button v-if="!linux" type="button" class="link" :aria-expanded="rootHelpOpen" @click="rootHelpOpen = !rootHelpOpen">supervisord runs as root?</button>
              </div>
            </template>

            <!-- Linux: a root socket opens to a group, step by step. -->
            <div v-if="situation === 'denied' && linux?.RootFix && (!answered || guide?.ID === 'unchecked')" class="part" data-testid="group-fix">
              <h2 class="sec">{{ linux.RootFix.Variant === 'relogin' ? 'Log in again' : `Let the ${linux.RootFix.Group} group in` }}</h2>
              <ol class="fix-steps">
                <li v-for="(st, i) in linux.RootFix.Steps" :key="i">
                  <p>{{ st.Text }}</p>
                  <div v-if="st.Command" class="cmd">
                    <code class="pre">{{ st.Command }}</code>
                    <button type="button" class="btn copy" @click="copy(st.Command)">{{ copied === st.Command ? 'Copied' : 'Copy' }}</button>
                  </div>
                </li>
              </ol>
              <div class="actions">
                <button type="button" class="btn primary lg" :disabled="checking" @click="run">{{ checking ? 'Checking…' : 'Check again' }}</button>
              </div>
            </div>

            <!-- Root-only socket (and "supervisord runs as root?") -->
            <div v-else-if="(situation === 'denied' && (!answered || /^(root|unchecked)$/.test(guide?.ID ?? ''))) || (situation === 'down' && rootHelpOpen && !answered)" :class="['part', { split: situation === 'down' }]">
              <component :is="situation === 'denied' ? 'h2' : 'h3'" class="sec">Pick one, then check again</component>
              <details v-for="(f, i) in fixes" :key="f.title" class="option" :open="i === 0">
                <summary>{{ f.title }}</summary>
                <p>{{ f.why }}</p>
                <div v-for="c in f.commands" :key="c" class="cmd">
                  <code class="pre">{{ c }}</code>
                  <button type="button" class="btn copy" @click="copy(c)">{{ copied === c ? 'Copied' : 'Copy' }}</button>
                </div>
              </details>
              <div v-if="situation === 'denied'" class="actions">
                <button type="button" class="btn primary lg" :disabled="checking" @click="run">{{ checking ? 'Checking…' : 'Check again' }}</button>
              </div>
            </div>

            <!-- Wrong username or password -->
            <div v-if="situation === 'auth'" class="actions">
              <button type="button" class="btn primary lg" @click="openSettings">Open Settings</button>
              <button type="button" class="btn" :disabled="checking" @click="run">{{ checking ? 'Checking…' : 'Check again' }}</button>
            </div>

            <!-- Can't edit configs -->
            <template v-if="situation === 'notwritable'">
              <!-- Linux: a group you're in writes the folder root owns, step by step. -->
              <template v-if="linux?.WritableFix?.length && !offer">
                <h2 class="sec">To add and edit configs, let a group you’re in write the folder</h2>
                <ol class="fix-steps" data-testid="folder-fix">
                  <li v-for="(st, i) in linux.WritableFix" :key="i">
                    <p>{{ st.Text }}</p>
                    <div v-if="st.Command" class="cmd">
                      <code class="pre">{{ st.Command }}</code>
                      <button type="button" class="btn copy" @click="copy(st.Command)">{{ copied === st.Command ? 'Copied' : 'Copy' }}</button>
                    </div>
                  </li>
                </ol>
              </template>
              <template v-else-if="!offer && folderFix.command">
                <h2 class="sec">{{ folderFix.label }}</h2>
                <div class="cmd">
                  <code>{{ folderFix.command }}</code>
                  <button type="button" class="btn copy" @click="copy(folderFix.command)">{{ copied === folderFix.command ? 'Copied' : 'Copy' }}</button>
                </div>
              </template>
              <p v-else-if="!offer && view.IncludeDir" class="note">
                The configs are in the same folder as other system files, so Visor has no safe command for it. Give them a folder of their own in
                <code class="inline">[include] files=</code>.
              </p>
              <span class="meta">Everything else works: watching, starting, stopping and logs.</span>
              <div class="actions">
                <button type="button" :class="['btn', { 'primary lg': !offer }]" :disabled="finishing" @click="openDashboard(false)">Open dashboard anyway</button>
                <button type="button" class="btn" :disabled="checking" @click="run">{{ checking ? 'Checking…' : 'Check again' }}</button>
              </div>
            </template>
          </section>

          <DoctorServers v-if="!firstRun && !running && offersServers(situation)" />
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* Board 1 (DoctorNew), on the shared tokens and .btn / .badge / .input. */
.doctor {
  /* The lens ring in the app's state colours. */
  --lens-ok: var(--ok-dot);
  --lens-bad: var(--bad-dot);
  --lens-wait: var(--line2);
  min-height: 100vh;
  box-sizing: border-box;
  display: flex;
  flex-direction: column;
  background: var(--side);
  color: var(--ink);
}
.fix-steps { margin: 0; padding-left: 20px; display: flex; flex-direction: column; gap: 10px; }
.fix-steps p { margin: 0 0 6px; }
.titlebar {
  flex: none;
  height: 44px;
  display: flex;
  align-items: center;
  justify-content: center;
  border-bottom: 1px solid var(--line);
  background: var(--side);
  color: var(--ink3);
  font-size: 12.5px;
  font-weight: 600;
}
.body { flex: 1; display: flex; align-items: center; justify-content: center; padding: 40px 48px; }
/* As a page beside the sidebar: the content area's own surface and padding. */
.doctor.embedded { min-height: 100%; background: transparent; --lens-size: 260px; }
.embedded .body { padding: 0; }
.layout {
  width: 100%;
  max-width: 1120px;
  margin: 0 auto;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 56px;
}
.embedded .layout { gap: 40px; }
/* At the top, and in sight while the text beside it scrolls. */
.lens-col { position: sticky; top: 40px; align-self: flex-start; flex: 0 1 var(--lens-size, 320px); display: flex; justify-content: center; --lens-size: 320px; }
.embedded .lens-col { --lens-size: 260px; top: 0; }
/* The window's default size: still beside the text, so the fix's button shows. */
@media (max-width: 1140px) {
  .embedded .layout { gap: 28px; }
  .embedded .lens-col { --lens-size: 180px; }
  .embedded .text-col { flex-basis: 380px; }
  .embedded .display { font-size: 28px; }
}
.text-col { flex: 1 1 420px; max-width: 540px; display: flex; flex-direction: column; gap: 20px; }
.intro { display: flex; flex-direction: column; gap: 8px; }
.display { margin: 0; font-family: var(--display); font-optical-sizing: auto; font-size: 40px; font-weight: 650; line-height: 1.05; letter-spacing: -0.015em; }
.embedded .display { font-size: 34px; }
.lede { margin: 0; max-width: 46ch; font-size: 15px; line-height: 1.5; color: var(--ink2); }
.meta { color: var(--ink3); font-size: 12.5px; }
.sec { margin: 0; font-size: 15px; font-weight: 600; }
.path { font-family: var(--mono); font-size: 12px; color: var(--ink3); overflow-wrap: anywhere; user-select: text; }
.card { border: 1px solid var(--line); border-radius: 10px; background: var(--raised); }

/* The checks: mark, title and detail, status word. */
.checks { list-style: none; margin: 0; padding: 4px 0; }
.step { display: grid; grid-template-columns: 26px minmax(0, 1fr) auto; column-gap: 12px; align-items: start; padding: 10px 16px; border-top: 1px solid var(--line); }
.step:first-child { border-top: 0; }
.step-text { display: flex; flex-direction: column; gap: 1px; min-width: 0; }
.step-title { font-weight: 600; }
.t-wait { color: var(--ink2); }
.word { height: 20px; font-size: 11.5px; }
.mark { width: 24px; height: 24px; border-radius: 50%; display: flex; align-items: center; justify-content: center; font-size: 13px; font-weight: 700; animation: pop 0.35s ease-out both; }
.m-ok { background: var(--ok-soft); color: var(--ok); }
.m-bad { background: var(--bad-soft); color: var(--bad); }
.m-idle { background: var(--idle-soft); color: var(--idle); }
.d-0 { animation-delay: 0.15s; }
.d-1 { animation-delay: 0.5s; }
.d-2 { animation-delay: 0.85s; }
.d-3 { animation-delay: 1.2s; }
.d-4 { animation-delay: 1.55s; }
@keyframes pop { 0% { transform: scale(0.6); opacity: 0; } 70% { transform: scale(1.08); } 100% { transform: scale(1); opacity: 1; } }

/* What to do. */
.fix { display: flex; flex-direction: column; gap: 12px; padding: 16px 18px; }
.part { display: flex; flex-direction: column; gap: 12px; }
.part.split { padding-top: 14px; border-top: 1px solid var(--line); }
.label { font-weight: 600; }
.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px 14px; padding-top: 4px; }
.toggles { display: flex; flex-direction: column; gap: 10px; }
.toggle { display: flex; align-items: center; gap: 10px; cursor: pointer; }
.toggle.off { color: var(--ink3); cursor: default; }
.toggle input { width: 16px; height: 16px; margin: 0; accent-color: var(--accent); }
.link { padding: 0; border: 0; background: none; color: var(--accent-text); font: inherit; text-decoration: underline; text-underline-offset: 2px; cursor: pointer; }

/* Command blocks stay dark, like a terminal, with a 30 px Copy. */
.cmd { display: flex; align-items: center; gap: 8px; padding: 5px 5px 5px 14px; border-radius: 8px; background: var(--log-bg); color: var(--log-ink); }
.cmd code { flex: 1; min-width: 0; font-family: var(--mono); font-size: 13px; overflow-wrap: anywhere; user-select: text; }
.cmd code.pre { white-space: pre-wrap; }
.btn.copy { flex: none; border-color: transparent; background: color-mix(in srgb, var(--log-ink) 12%, transparent); color: var(--log-ink); }
.btn.copy:hover:not(:disabled) { background: color-mix(in srgb, var(--log-ink) 20%, transparent); }

.pick { display: flex; flex-wrap: wrap; gap: 8px; }
.path-input { flex: 1 1 260px; font-family: var(--mono); font-size: 12.5px; }
.path-input:disabled { background: var(--sunken); color: var(--ink3); }
.note, .field-error { margin: 0; }
p.note { line-height: 1.45; }
.notice { margin: 0; padding: 10px 12px; border-radius: 8px; background: var(--warn-soft); color: var(--warn); }
.display:focus { outline: none; }
.guide-steps { margin: 0; padding-left: 20px; display: flex; flex-direction: column; gap: 8px; }
.guide-steps .meta { display: block; }
.field-error { color: var(--bad); user-select: text; }
.looked { color: var(--ink2); }
.looked summary { cursor: pointer; }
.looked .path { padding-top: 6px; line-height: 1.8; }

code.inline { font-family: var(--mono); font-size: 12.5px; user-select: text; }
.option { padding: 10px 12px; border: 1px solid var(--line); border-radius: 8px; background: var(--sunken); }
.option summary { font-weight: 600; cursor: pointer; }
.option p { margin: 8px 0 10px; line-height: 1.45; color: var(--ink2); }
.option .cmd { margin-top: 6px; }

.moved { display: flex; align-items: flex-start; gap: 12px; padding: 12px 14px; border: 1px solid var(--warn-dot); border-radius: 10px; background: var(--warn-soft); color: var(--warn); line-height: 1.45; }
.moved > div { display: flex; flex-direction: column; gap: 4px; }
.bang { font-size: 16px; font-weight: 800; line-height: 1.2; }

.load-error { max-width: 520px; }
.after-error { margin-top: 20px; }
.load-error p { color: var(--ink2); user-select: text; }

@media (prefers-reduced-motion: reduce) {
  .mark { animation: none; }
}
</style>
