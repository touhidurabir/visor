<script setup lang="ts">
// A server report's checks, as Doctor shows its own: a mark, the title and
// detail, the status in words, and under a failing row the steps that fix
// it. Used by the server form (Test, a failed Connect) and Server report.
// With `actions`, a row Visor can fix has a button, and its commands wait
// under "Do it yourself".
import type { ReportRow } from '../../bindings/github.com/touhidurabir/visor/internal/doctor/models'
import type { Explanation } from '../../bindings/github.com/touhidurabir/visor/internal/fix'
import { reportLook } from '../lib/doctor'
import { failureRows } from '../lib/fix'
import { actionLabel } from '../lib/report-actions'
import CommandBlock from './CommandBlock.vue'

const props = defineProps<{ rows: ReportRow[]; actions?: boolean; busy?: boolean; failures?: { [row: string]: Explanation | undefined } | null }>()
const emit = defineEmits<{ act: [row: ReportRow] }>()
const label = (r: ReportRow) => (props.actions ? actionLabel(r) : '')
</script>

<template>
  <ol class="checks" aria-label="What Visor checked">
    <li v-for="r in rows" :key="r.ID" class="step" :data-row="r.ID" :data-status="r.Status">
      <span :class="['mark', `m-${reportLook(r.Status).tone}`]" aria-hidden="true">{{ reportLook(r.Status).glyph }}</span>
      <span class="step-text">
        <span :class="['step-title', { 't-wait': r.Status === 'skipped' }]">{{ r.Title }}</span>
        <span v-if="r.Detail" class="detail">{{ r.Detail }}</span>
        <span v-if="label(r)" class="act"><button type="button" class="btn" :disabled="busy" @click="emit('act', r)">{{ busy ? 'Working…' : label(r) }}</button></span>
        <div v-if="failures?.[r.ID]" class="failed" role="alert">
          <strong>{{ failures[r.ID]!.Title }}</strong>
          <p v-for="[name, text] in failureRows(failures[r.ID]!)" :key="name"><span class="name">{{ name }}:</span> {{ text }}</p>
          <details><summary>Show details</summary><pre>{{ failures[r.ID]!.Details }}</pre></details>
        </div>
        <component :is="label(r) ? 'details' : 'div'" v-if="r.Fix?.length" class="by-hand">
          <summary v-if="label(r)">Do it yourself</summary>
          <ol class="fix">
            <li v-for="(f, i) in r.Fix" :key="i">
              <p>{{ f.Text }}</p>
              <CommandBlock v-if="f.Command" :text="f.Command" />
            </li>
          </ol>
        </component>
      </span>
      <span :class="['badge', 'word', `b-${reportLook(r.Status).tone}`]">{{ reportLook(r.Status).word }}</span>
    </li>
  </ol>
</template>

<style scoped>
.checks { list-style: none; margin: 0; padding: 4px 0; }
.step { display: grid; grid-template-columns: 26px minmax(0, 1fr) auto; column-gap: 12px; align-items: start; padding: 10px 16px; border-top: 1px solid var(--line); }
.step:first-child { border-top: 0; }
.step-text { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.step-title { font-weight: 600; }
.t-wait { color: var(--ink3); }
.detail { color: var(--ink2); font-size: 12.5px; overflow-wrap: anywhere; user-select: text; }
.word { height: 20px; font-size: 11.5px; white-space: nowrap; }
.mark { width: 24px; height: 24px; border-radius: 50%; display: flex; align-items: center; justify-content: center; font-size: 13px; font-weight: 700; }
.m-ok { background: var(--ok-soft); color: var(--ok); }
.m-bad { background: var(--bad-soft); color: var(--bad); }
.m-warn { background: var(--warn-soft); color: var(--warn); }
.m-idle { background: var(--idle-soft); color: var(--idle); }
.act { padding: 6px 0 2px; }
.by-hand summary { padding-top: 4px; color: var(--ink2); font-size: 12.5px; cursor: pointer; }
.failed { display: flex; flex-direction: column; gap: 4px; margin: 6px 0; padding: 10px 12px; border-radius: 8px; background: var(--bad-soft); user-select: text; }
.failed strong { color: var(--bad); }
.failed p { margin: 0; line-height: 1.45; }
.failed .name { color: var(--ink2); }
.failed summary { color: var(--ink2); font-size: 12.5px; cursor: pointer; }
.failed pre { margin: 6px 0 0; padding: 8px 10px; max-height: 160px; overflow: auto; border-radius: 6px; background: var(--log-bg); color: var(--log-ink); font-family: var(--mono); font-size: 12px; white-space: pre-wrap; overflow-wrap: anywhere; }
.fix { margin: 8px 0 2px; padding-left: 18px; display: flex; flex-direction: column; gap: 8px; }
.fix p { margin: 0 0 6px; color: var(--ink2); }
</style>
