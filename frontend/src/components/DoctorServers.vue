<script setup lang="ts">
// Doctor's way to remote servers while supervisord doesn't answer here. On
// first launch, going on without it: opening Remote servers finishes setup
// (App.vue). Later, the saved servers.
import { ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { hereName } from '../lib/platform'
import SavedServers from './SavedServers.vue'

defineProps<{ firstRun?: boolean }>()
const router = useRouter()
const going = ref(false)
const saved = ref<number | null>(null)

function toServers() {
  going.value = true // first launch: until setup is saved
  void router.push('/servers?connect=')
}
</script>

<template>
  <section class="card servers" aria-labelledby="doctor-servers">
    <div class="head">
      <div class="words">
        <h2 id="doctor-servers">{{ firstRun ? 'Only using remote servers?' : 'Your servers' }}</h2>
        <span v-if="firstRun" class="meta">You don’t need supervisord on {{ hereName() }}. Visor connects to your servers over SSH.</span>
        <span v-else-if="saved === 0" class="meta">Visor can connect to your servers over SSH meanwhile.</span>
      </div>
      <button v-if="firstRun || saved === 0" type="button" :class="['btn', { lg: firstRun }]" :disabled="going" @click="toServers">Connect to a server…</button>
      <RouterLink v-else class="all" to="/servers">All remote servers</RouterLink>
    </div>
    <SavedServers v-if="!firstRun" address @loaded="saved = $event" @connect="router.push(`/servers?connect=${$event}`)" />
  </section>
</template>

<style scoped>
.servers { display: flex; flex-direction: column; gap: 10px; padding: 16px 18px; border: 1px solid var(--line); border-radius: 10px; background: var(--raised); }
.head { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; }
.words { display: flex; flex: 1 1 260px; flex-direction: column; gap: 2px; }
h2 { margin: 0; font-size: 15px; font-weight: 600; }
.meta { color: var(--ink3); font-size: 12.5px; }
.all { color: var(--accent-text); font-size: 12.5px; }
</style>
