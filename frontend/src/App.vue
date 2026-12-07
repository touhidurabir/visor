<script setup lang="ts">
import { computed, effectScope, ref, watch } from 'vue'
import { RouterView, useRoute, useRouter } from 'vue-router'
import AppShell from './components/AppShell.vue'
import Doctor from './views/Doctor.vue'
import { DoctorService } from '../bindings/github.com/touhidurabir/visor/internal/app'
import { landing } from './lib/connection'
import { errorMessage, useOverview } from './lib/overview'
import { showToast } from './lib/toast'
import { loadSettings } from './lib/settings'
import { currentTab, LOCAL } from './lib/tabs'

const route = useRoute()
const router = useRouter()
// The tab the page on screen belongs to (from its route, not currentTab,
// which changes a moment before the new tab's route is in place).
const routeTab = computed(() => (typeof route.params.server === 'string' ? route.params.server : LOCAL))

// First run (spec §5.1): Doctor fills the main window until setup is
// finished. null while the settings load; a failed load opens the app.
const firstRun = ref<boolean | null>(null)
// "Open Settings" from first-run Doctor leaves it for this launch only.
const leftSetup = ref(false)

let started = false
watch(
  () => route.matched.length,
  (n) => {
    if (!n || started || route.meta.bare) return // the tray popover never gates
    started = true
    loadSettings()
      .then((v) => (firstRun.value = !v.Settings.onboarded))
      .catch(() => (firstRun.value = false))
    openWhereNeeded()
  },
  { immediate: true },
)

/**
 * An onboarded Visor opens on Remote servers when this computer isn't set
 * up, and on Doctor when its first connection fails, instead of an empty
 * dashboard (lib/connection.ts landing). Only from the dashboard, and once.
 */
function openWhereNeeded() {
  const scope = effectScope()
  scope.run(() => {
    const { overview } = useOverview()
    watch([overview, firstRun], ([v, first]) => {
      const to = landing(v?.Server)
      if (first === null || to === undefined) return
      queueMicrotask(() => scope.stop()) // decided once: stop listening
      if (to && first === false && route.name === 'dashboard' && currentTab.value === LOCAL) void router.replace(to)
    })
  })
}

// Going to Remote servers from first-run Doctor (its button, or Connect to a
// Server… in a menu) finishes setup without this computer's supervisord. If
// that can't be saved, the app still opens for this launch. Past "Open
// Settings" the sidebar leads there too, and only those (?connect) finish it.
watch([firstRun, () => route.name, () => route.query.connect], async ([first, name, connect]) => {
  if (!first || name !== 'servers' || (leftSetup.value && connect === undefined)) return
  try {
    await DoctorService.FinishRemote()
    firstRun.value = false
  } catch (e) {
    leftSetup.value = true
    showToast(errorMessage(e), 'error')
  }
})

function finishSetup(to = '/') {
  firstRun.value = false
  void router.replace(to)
}

function leaveSetup(to: string) {
  leftSetup.value = true
  void router.push(to)
}
</script>

<template>
  <!-- The tray popover (#/tray) is a bare route: no sidebar. -->
  <!-- Render nothing until the first navigation resolves, so #/tray never
       mounts AppShell (and its overview feed) for a frame. -->
  <template v-if="route.matched.length === 0" />
  <RouterView v-else-if="route.meta.bare" />
  <template v-else-if="firstRun === null" />
  <Doctor v-else-if="firstRun && !leftSetup" first-run @done="finishSetup" @leave="leaveSetup" />
  <AppShell v-else>
    <!-- Keyed by tab, so a page shared by two tabs reloads for the new one. -->
    <RouterView :key="routeTab" />
  </AppShell>
</template>
