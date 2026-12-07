<script setup lang="ts">
// The Remote servers page's list: the saved servers, and any connected
// without saving (name, tag, who Visor connects as, options, connection)
// with Connect/Show, Edit and Delete, Add a server, and how many may be
// connected at once (this computer doesn't count).
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Events } from '@wailsio/runtime'
import { VisorOverview } from '../../bindings/events'
import { useRoute, useRouter } from 'vue-router'
import { RemoteService, type SavedServerView } from '../../bindings/github.com/touhidurabir/visor/internal/app'
import { errorMessage } from '../lib/overview'
import { platform, secretStore } from '../lib/platform'
import { closeServer, openSaved, opening, serverAddress, serverForm, switchTab, tagOf } from '../lib/servers'
import { serverTabs } from '../lib/tabs'
import { showToast } from '../lib/toast'
import ConfirmDialog from './ConfirmDialog.vue'

// localInUse: this computer's supervisord is set up too.
const props = defineProps<{ maxServers: number; localInUse: boolean }>()
const emit = defineEmits<{ limit: [n: number] }>()
const router = useRouter()

const route = useRoute()
const list = ref<SavedServerView[]>([])
const loaded = ref(false)
const failed = ref('')
const deleting = ref<SavedServerView | null>(null)
const limit = ref(String(props.maxServers))
watch(() => props.maxServers, (n) => (limit.value = String(n)))

async function load() {
  try {
    list.value = (await RemoteService.List()) ?? []
    conn.value = Object.fromEntries(list.value.map((s) => [s.Server.id, s.Conn]))
    failed.value = ''
  } catch (e) {
    failed.value = errorMessage(e)
  }
  loaded.value = true
}

// Connect from the popover or Doctor arrives as /servers?connect=<id>. The
// address loses it first, so a reload never connects again; an id that is
// no saved server does nothing.
async function connectAsked() {
  const id = route.query.connect
  if (id === undefined) return
  await router.replace('/servers')
  await load()
  const s = list.value.find((x) => x.Server.id === id)
  if (s) open(s)
}
onMounted(() => (route.query.connect === undefined ? load() : connectAsked()))
watch(() => route.query.connect, connectAsked)
// The form saves elsewhere; reload when it closes, and when tabs open or close.
watch(serverForm, (f) => (f ? undefined : void load()))
watch(() => serverTabs.value.length, () => void load())
// A tab's connection changes on its own (drops, reconnects): its overview
// events say so, without reading the list (and the Keychain) again.
const conn = ref<Record<string, string>>({})
const off = Events.On(VisorOverview, (ev) => {
  const h = ev.data?.Host
  if (h?.Remote && conn.value[h.ID] !== h.Conn) conn.value = { ...conn.value, [h.ID]: h.Conn }
})
onBeforeUnmount(off)

function open(s: SavedServerView) {
  if (serverTabs.value.some((t) => t.id === s.Server.id)) return switchTab(router, s.Server.id)
  void openSaved(router, s)
}

async function remove() {
  const s = deleting.value
  deleting.value = null
  if (!s) return
  try {
    if (serverTabs.value.some((t) => t.id === s.Server.id)) await closeServer(router, s.Server.id)
    await RemoteService.Delete(s.Server.id)
    showToast(`${s.Server.name} deleted`)
  } catch (e) {
    showToast(errorMessage(e), 'error')
  }
  void load()
}

function setLimit() {
  const n = Math.round(Number(limit.value))
  if (!Number.isFinite(n) || n < 1) {
    limit.value = String(props.maxServers)
    return
  }
  const clamped = Math.min(10, Math.max(1, n))
  limit.value = String(clamped)
  if (clamped !== props.maxServers) emit('limit', clamped)
}

const options = (s: SavedServerView) => [s.Server.useSudo ? 'Use sudo' : '', s.Server.readOnly ? 'Read only' : '', s.Server.keyPath ? 'Key' : ''].filter(Boolean)
const isOpen = (s: SavedServerView) => serverTabs.value.some((t) => t.id === s.Server.id)
const STATUS: Record<string, [string, string]> = {
  connected: ['Connected', 't-ok'],
  reconnecting: ['Disconnected', 't-warn'],
  failed: ['Can’t connect', 't-bad'],
}
const reconnecting = (s: SavedServerView) => isOpen(s) && conn.value[s.Server.id] === 'reconnecting'

// Visor retries on its own (every minute at most); Retry tries now.
async function retry(s: SavedServerView) {
  try {
    await RemoteService.Retry(s.Server.id)
    showToast(`Trying to reconnect to ${s.Server.name}…`)
  } catch (e) {
    showToast(errorMessage(e), 'error')
  }
}
const status = (s: SavedServerView): [string, string] => (isOpen(s) ? (STATUS[conn.value[s.Server.id]] ?? ['Connecting…', 't-idle']) : ['Not open', 't-idle'])
</script>

<template>
  <section v-if="loaded && !failed && !list.length" class="card servers first" aria-labelledby="first-title">
    <svg width="34" height="34" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <rect x="3" y="4" width="18" height="7" rx="1.5" /><rect x="3" y="13" width="18" height="7" rx="1.5" /><path d="M7 7.5h.01M7 16.5h.01" />
    </svg>
    <h2 id="first-title" class="card-title">Add your first server</h2>
    <p class="muted">You need its address and an SSH user. Keys, your SSH config and passwords all work.</p>
    <button class="btn primary lg" type="button" @click="serverForm = { server: null }">Add a server…</button>
  </section>
  <section v-else class="card servers" aria-labelledby="servers-title">
    <div class="head">
      <h2 id="servers-title" class="card-title">Saved servers</h2>
      <label class="limit muted">
        Connected at once, at most
        <input v-model="limit" class="input num" inputmode="numeric" aria-label="Servers connected at once" @change="setLimit" @keydown.enter="setLimit" />
        <span v-if="localInUse" class="meta">({{ platform().local }} doesn’t count)</span>
      </label>
      <button class="btn sm" type="button" @click="serverForm = { server: null }">Add a server…</button>
    </div>
    <p v-if="failed" class="err">{{ failed }}</p>
    <template v-else>
      <div class="srv th-row" aria-hidden="true"><span class="th">Name</span><span class="th">Connects as</span><span class="th">Options</span><span class="th end">Status</span></div>
      <div v-for="s in list" :key="s.Server.id" class="srv" :data-server="s.Server.name">
        <span class="nm">
          <span class="dot" :style="{ background: s.Server.color || 'var(--idle-dot)' }" aria-hidden="true" />
          <strong>{{ s.Server.name }}</strong>
          <span :class="['chip', tagOf(s.Server.tag).cls]">{{ tagOf(s.Server.tag).chip }}</span>
          <span v-if="s.Unsaved" class="badge b-idle" title="Connected without saving: it is forgotten when its tab closes">Not saved</span>
        </span>
        <span class="mono addr" :title="serverAddress(s.Server)">{{ serverAddress(s.Server) }}</span>
        <span class="opts"><span v-for="o in options(s)" :key="o" class="badge b-idle">{{ o }}</span></span>
        <span class="act">
          <span :class="status(s)[1]" data-testid="server-status" :title="reconnecting(s) ? 'The connection dropped. Visor keeps trying to reconnect.' : undefined">{{ status(s)[0] }}</span>
          <button v-if="reconnecting(s)" class="btn sm" type="button" :aria-label="`Retry connecting to ${s.Server.name}`" @click="retry(s)">Retry</button>
          <button :class="['btn sm', { primary: !isOpen(s) }]" type="button" :disabled="opening.includes(s.Server.id)" @click="open(s)">{{ opening.includes(s.Server.id) ? 'Connecting…' : isOpen(s) ? 'Show' : 'Connect' }}</button>
          <button class="btn sm" type="button" :aria-label="`${s.Unsaved ? 'Save' : 'Edit'} ${s.Server.name}`" @click="serverForm = { server: s }">{{ s.Unsaved ? 'Save…' : 'Edit' }}</button>
          <button v-if="s.Unsaved" class="btn sm quiet" type="button" :aria-label="`Close ${s.Server.name}`" @click="closeServer(router, s.Server.id)">Close</button>
          <button v-else class="btn sm quiet danger" type="button" :aria-label="`Delete ${s.Server.name}`" @click="deleting = s">Delete</button>
        </span>
      </div>
    </template>
    <p class="meta foot">Passwords, key passphrases and sudo passwords are kept in your {{ secretStore() }}. Deleting a server also deletes them and its history.</p>
    <ConfirmDialog
      v-if="deleting"
      :title="`Delete ${deleting.Server.name}?`"
      :message="`Its tab closes, and its saved passwords and its Issues history on this computer are deleted. Nothing changes on the server.`"
      confirm-label="Delete"
      @confirm="remove"
      @cancel="deleting = null"
    />
  </section>
</template>

<style scoped>
.servers { max-width: 860px; border: 1px solid var(--line); border-radius: 10px; background: var(--raised); }
.muted { color: var(--ink2); }
.meta { color: var(--ink3); font-size: 12.5px; }
@container (min-width: 1000px) { .servers { max-width: none; } }
.head { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; padding: 14px 18px 8px; }
.head .card-title { margin: 0; }
.limit { display: inline-flex; align-items: center; gap: 6px; margin-left: auto; }
.num { width: 48px; text-align: center; }
.srv { display: grid; grid-template-columns: minmax(0, 1.3fr) minmax(0, 1.4fr) minmax(0, 1fr) auto; align-items: center; column-gap: 16px; padding: 12px 18px; border-top: 1px solid var(--line); }
.th-row { padding-top: 8px; padding-bottom: 8px; }
.th { font-size: 12px; font-weight: 600; color: var(--ink3); }
.end { text-align: right; }
/* The tag goes under a name it would cut short. */
.nm { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; min-width: 0; }
.nm strong { max-width: calc(100% - 16px); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.chip { display: inline-flex; align-items: center; height: 18px; padding: 0 6px; border-radius: 5px; font-size: 11px; font-weight: 700; letter-spacing: .02em; flex: none; }
.addr { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 12.5px; }
.opts { display: flex; flex-wrap: wrap; gap: 4px; }
.act { display: flex; align-items: center; gap: 6px; justify-content: flex-end; }
.act > span { font-size: 12.5px; font-weight: 600; margin-right: 4px; }
.first { display: flex; flex-direction: column; align-items: center; gap: 10px; padding: 56px 24px; text-align: center; color: var(--ink); }
.first svg { color: var(--ink3); }
.first h2, .first p { margin: 0; }
.first p { max-width: 46ch; }
.err, .foot { margin: 0; padding: 10px 18px 14px; }
.err { color: var(--bad); }
.foot { border-top: 1px solid var(--line); }
@container (max-width: 700px) {
  .srv { grid-template-columns: minmax(0, 1fr); row-gap: 6px; }
  .th-row { display: none; }
  .act { justify-content: flex-start; }
}
</style>
