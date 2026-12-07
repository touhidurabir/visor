<script setup lang="ts">
// Why a fix didn't work: what happened, why, what to do, and the full
// output for whoever wants it.
import { computed, ref } from 'vue'
import type { Explanation } from '../../bindings/github.com/touhidurabir/visor/internal/fix'
import { copyText } from '../lib/clipboard'
import { describeError } from '../lib/faults'
import { failureRows } from '../lib/fix'
import { isMac } from '../lib/platform'
import { showToast } from '../lib/toast'
import CommandBlock from './CommandBlock.vue'

const props = defineProps<{ failure: Explanation; busy?: boolean; retry?: string }>()
const emit = defineEmits<{ retry: []; open: [path: string]; terminal: [] }>()
const file = computed(() => (props.failure.Action === 'open-config' ? props.failure.Arg : ''))
const copied = ref(false)

async function copy() {
  const f = props.failure
  try {
    await copyText([f.Title, ...failureRows(f).map(([l, t]) => `${l}: ${t}`), '', f.Details].join('\n'))
    copied.value = true
  } catch (e) {
    showToast(describeError(e), 'error')
  }
}
</script>

<template>
  <section class="card fix" role="alert" aria-labelledby="fix-failure">
    <h2 id="fix-failure" class="sec">{{ failure.Title }}</h2>
    <dl class="why">
      <template v-for="[label, text] in failureRows(failure)" :key="label">
        <dt>{{ label }}</dt>
        <dd>{{ text }}</dd>
      </template>
    </dl>
    <div class="actions">
      <button v-if="file" type="button" class="btn primary lg" @click="emit('open', file)">Open {{ file.split('/').pop() }}</button>
      <button v-if="failure.Action === 'terminal'" type="button" class="btn primary lg" @click="emit('terminal')">Open a terminal</button>
      <button type="button" :class="['btn', { 'primary lg': !file && failure.Action !== 'terminal' }]" :disabled="busy" @click="emit('retry')">{{ busy ? 'Checking…' : (retry ?? 'Try again') }}</button>
      <button type="button" class="btn" @click="copy">{{ copied ? 'Copied' : 'Copy details' }}</button>
    </div>
    <details v-if="failure.Commands" class="more" :open="failure.Action === 'terminal' || !!failure.Commands.match(/universe/)">
      <summary>Do it yourself in {{ isMac() ? 'Terminal' : 'a terminal' }}</summary>
      <CommandBlock :text="failure.Commands" />
    </details>
    <details class="more">
      <summary>Show details</summary>
      <pre class="out">{{ failure.Details }}</pre>
    </details>
  </section>
</template>

<style scoped src="./fix-card.css"></style>
