<script setup lang="ts">
// A fix at work: each step's state, the output as it comes, and Cancel
// (not while something runs as the administrator).
import { computed, nextTick, ref, watch } from 'vue'
import { askingNote, type RunningFix } from '../lib/fix'
import { isMac } from '../lib/platform'

const props = defineProps<{ fix: RunningFix }>()
const emit = defineEmits<{ cancel: [] }>()
const steps = computed(() => props.fix.plan.Steps ?? [])
const at = computed(() => props.fix.states.indexOf('run'))
const asAdmin = computed(() => !!steps.value[at.value]?.Admin)
const cancelling = ref(false)
const word: Record<string, string> = { run: 'Working', done: 'Done', failed: 'Stopped' }
// Read out: the step, never every line of output.
const said = computed(() => (at.value < 0 ? '' : `Step ${at.value + 1} of ${steps.value.length}: ${steps.value[at.value]?.Title}`))

const out = ref<HTMLElement | null>(null)
watch(
  () => props.fix.lines.length && props.fix.lines.at(-1),
  async () => {
    const el = out.value
    const atEnd = !el || el.scrollHeight - el.scrollTop - el.clientHeight < 40
    await nextTick()
    if (atEnd && out.value) out.value.scrollTop = out.value.scrollHeight
  },
)
function cancel() {
  cancelling.value = true
  emit('cancel')
}
</script>

<template>
  <section class="card fix" aria-labelledby="fix-progress">
    <h2 id="fix-progress" class="sec">{{ fix.plan.Title }}</h2>
    <ol class="steps">
      <li v-for="(s, i) in steps" :key="i" :data-state="fix.states[i] || 'wait'">
        <span :class="['num', `n-${fix.states[i] || 'wait'}`]" aria-hidden="true">{{ fix.states[i] === 'done' ? '✓' : fix.states[i] === 'failed' ? '!' : i + 1 }}</span>
        <span class="text"><span class="title">{{ s.Title }}</span><span v-if="s.Detail && fix.states[i] === 'run'" class="meta">{{ s.Detail }}</span></span>
        <span class="state">{{ word[fix.states[i]] ?? 'Waiting' }}</span>
      </li>
    </ol>
    <span class="sr-only" role="status" aria-live="polite">{{ said }}</span>
    <pre v-if="fix.lines.length" ref="out" class="out" tabindex="0" aria-label="Output">{{ fix.lines.join('\n') }}</pre>
    <p v-if="asAdmin" class="text-p">{{ askingNote(isMac(), fix.plan.ID) }}</p>
    <div v-else class="actions">
      <button type="button" class="btn" :disabled="cancelling" @click="cancel">{{ cancelling ? 'Stopping…' : 'Cancel' }}</button>
    </div>
  </section>
</template>

<style scoped src="./fix-card.css"></style>
