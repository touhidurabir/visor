<script setup lang="ts">
// Turning on Use sudo from a server's report: where the password comes
// from, and what it means. The password is tried once and leaves this
// dialog only to Go.
import { computed, onBeforeUnmount, ref } from 'vue'
import { secretStore } from '../lib/platform'
import DialogShell from './DialogShell.vue'

const props = defineProps<{ server: string; hasPassword: boolean; unsaved: boolean; busy?: boolean; error?: string }>()
const emit = defineEmits<{ submit: [kind: string, password: string]; cancel: [] }>()
const kind = ref(props.hasPassword ? 'same' : 'own')
const password = ref('')
const kept = computed(() => (props.unsaved ? 'kept until you quit Visor' : `kept in your ${secretStore()}`))
const ready = computed(() => !props.busy && (kind.value !== 'own' || password.value !== ''))
onBeforeUnmount(() => (password.value = ''))

function submit() {
  if (ready.value) emit('submit', kind.value, kind.value === 'own' ? password.value : '')
}
</script>

<template>
  <DialogShell :title="`Use sudo on ${server}?`" @close="emit('cancel')">
    <form class="sudo" @submit.prevent="submit">
      <p>Visor then works as root on this server: it reaches supervisord and can change its configs.</p>
      <fieldset>
        <legend>The sudo password</legend>
        <label v-if="hasPassword"><input v-model="kind" type="radio" value="same" /> The same as the SSH password</label>
        <label><input v-model="kind" type="radio" value="own" /> {{ hasPassword ? 'Another one' : 'This one' }}</label>
        <input
          v-if="kind === 'own'"
          v-model="password"
          class="input"
          type="password"
          autocomplete="off"
          aria-label="Sudo password"
          :disabled="busy"
        />
        <label><input v-model="kind" type="radio" value="none" /> sudo needs none here (NOPASSWD)</label>
      </fieldset>
      <p class="meta">The password is {{ kept }} and tried once. A wrong one isn’t tried again, so it can’t lock the account.</p>
      <p v-if="error" class="err" role="alert">{{ error }}</p>
      <div class="actions">
        <button type="button" class="btn" :disabled="busy" @click="emit('cancel')">Cancel</button>
        <button type="submit" class="btn primary" :disabled="!ready">{{ busy ? 'Checking…' : 'Turn on and check' }}</button>
      </div>
    </form>
  </DialogShell>
</template>

<style scoped>
.sudo { display: flex; flex-direction: column; gap: 12px; }
p { margin: 0; line-height: 1.45; }
fieldset { display: flex; flex-direction: column; gap: 8px; margin: 0; padding: 0; border: 0; }
legend { padding: 0 0 6px; font-weight: 600; }
.input { margin-left: 24px; max-width: 280px; }
.meta { color: var(--ink3); font-size: 12.5px; }
.err { color: var(--bad); }
.actions { display: flex; justify-content: flex-end; gap: 8px; }
</style>
