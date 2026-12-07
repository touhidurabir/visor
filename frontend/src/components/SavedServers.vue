<script setup lang="ts">
// The saved servers, each with Connect (Doctor, and the popover when nothing
// is connected). It only says which one: connecting happens on the Remote
// servers page (/servers?connect=<id>), which asks about host keys and shows
// why a connection failed. Nothing here reads a saved password.
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { Events } from '@wailsio/runtime'
import { VisorTabs } from '../../bindings/events'
import { RemoteService } from '../../bindings/github.com/touhidurabir/visor/internal/app'
import type { Server } from '../../bindings/github.com/touhidurabir/visor/internal/settings/models'
import { errorMessage } from '../lib/overview'
import { serverAddress, tagOf } from '../lib/servers'
import { isServerOpen } from '../lib/tabs'

// address: also show who Visor connects as, and where.
defineProps<{ address?: boolean }>()
const emit = defineEmits<{ connect: [id: string]; loaded: [count: number] }>()

const list = ref<Server[]>([])
const failed = ref('')

async function load() {
  try {
    list.value = (await RemoteService.Saved()) ?? []
    failed.value = ''
  } catch (e) {
    failed.value = errorMessage(e)
  }
  emit('loaded', list.value.length)
}
onMounted(load)
// Sent when a server is saved or deleted, too.
const off = Events.On(VisorTabs, () => void load())
onBeforeUnmount(off)
</script>

<template>
  <p v-if="failed" class="err" role="alert">{{ failed }}</p>
  <ul v-else-if="list.length" class="saved">
    <li v-for="s in list" :key="s.id">
      <span class="dot" :style="{ background: s.color || 'var(--idle-dot)' }" aria-hidden="true" />
      <strong class="name">{{ s.name }}</strong>
      <span :class="['chip', tagOf(s.tag).cls]">{{ tagOf(s.tag).chip }}</span>
      <span class="addr">{{ address ? serverAddress(s) : '' }}</span>
      <button type="button" class="btn sm" :aria-label="isServerOpen(s.id) ? `Show ${s.name}` : `Connect to ${s.name}`" @click="emit('connect', s.id)">
        {{ isServerOpen(s.id) ? 'Show' : 'Connect' }}
      </button>
    </li>
  </ul>
</template>

<style scoped>
.saved { margin: 0; padding: 0; list-style: none; }
li { display: flex; align-items: center; gap: 10px; padding: 8px 0; border-top: 1px solid var(--line); }
.name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.chip { display: inline-flex; flex: none; align-items: center; height: 18px; padding: 0 6px; border-radius: 5px; font-size: 11px; font-weight: 700; letter-spacing: .02em; }
.addr { flex: 1; min-width: 0; overflow: hidden; color: var(--ink3); font-family: var(--mono); font-size: 12px; text-overflow: ellipsis; white-space: nowrap; }
.err { margin: 0; color: var(--bad); }
</style>
