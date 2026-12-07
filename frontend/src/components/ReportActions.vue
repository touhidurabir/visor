<script setup lang="ts">
// The dialogs behind a report row's button, and the call each one makes:
// turn on Use sudo, start supervisord, create the folder. Open with run().
import { computed, ref } from 'vue'
import { RemoteService, type ReportView } from '../../bindings/github.com/touhidurabir/visor/internal/app'
import type { ReportRow } from '../../bindings/github.com/touhidurabir/visor/internal/doctor/models'
import { errorMessage } from '../lib/overview'
import { actionQuestion } from '../lib/report-actions'
import ConfirmDialog from './ConfirmDialog.vue'
import SudoDialog from './SudoDialog.vue'

const props = defineProps<{ id: string; server: string; production: boolean; hasPassword: boolean; unsaved: boolean; dir: string }>()
const emit = defineEmits<{ report: [r: ReportView]; busy: [on: boolean]; error: [text: string] }>()

const asking = ref('')
const busy = ref(false)
const sudoError = ref('')
const question = computed(() => actionQuestion(asking.value, props.server, props.production, props.dir))

function run(row: ReportRow) {
  sudoError.value = ''
  asking.value = row.Action
}
defineExpose({ run })

async function call(fn: () => Promise<ReportView>) {
  busy.value = true
  emit('busy', true)
  try {
    emit('report', await fn())
    asking.value = ''
  } catch (e) {
    if (asking.value === 'use-sudo') sudoError.value = errorMessage(e)
    else {
      asking.value = ''
      emit('error', errorMessage(e))
    }
  } finally {
    busy.value = false
    emit('busy', false)
  }
}

const enableSudo = (kind: string, password: string) => void call(() => RemoteService.EnableSudo(props.id, kind, password))

function confirmed() {
  const start = asking.value === 'start'
  asking.value = ''
  void call(() => (start ? RemoteService.StartSupervisord(props.id) : RemoteService.CreateFolder(props.id)))
}
</script>

<template>
  <SudoDialog
    v-if="asking === 'use-sudo'"
    :server="server"
    :has-password="hasPassword"
    :unsaved="unsaved"
    :busy="busy"
    :error="sudoError"
    @submit="enableSudo"
    @cancel="asking = ''"
  />
  <ConfirmDialog v-else-if="question" v-bind="question" :danger="false" @confirm="confirmed" @cancel="asking = ''" />
</template>
