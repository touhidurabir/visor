<script setup lang="ts">
// Programs that still run from an earlier supervisord while everything else
// is fine, and two supervisords on one config: both run programs twice.
import type { LeftView } from '../../bindings/github.com/touhidurabir/visor/internal/app'
import CommandBlock from './CommandBlock.vue'
import LeftList from './LeftList.vue'

const props = defineProps<{ left: LeftView[]; doubled: string[]; command: string; stopping?: boolean }>()
const emit = defineEmits<{ stop: [] }>()
const mine = () => props.left.some((l) => l.Mine)
</script>

<template>
  <section class="card fix" aria-labelledby="left-card">
    <template v-if="left.length">
      <h2 id="left-card" class="sec">Still running from before</h2>
      <p class="text-p">These belong to an earlier supervisord, so your programs run more than once.</p>
      <LeftList :left="left" />
      <div v-if="mine()" class="actions">
        <button type="button" class="btn" :disabled="stopping" @click="emit('stop')">{{ stopping ? 'Stopping…' : 'Stop them' }}</button>
        <span class="meta">They get their normal stop signal and time to finish.</span>
      </div>
      <template v-if="command">
        <p class="text-p">Those of another user need the administrator:</p>
        <CommandBlock :text="command" />
      </template>
    </template>
    <template v-if="doubled.length">
      <h2 :id="left.length ? undefined : 'left-card'" class="sec">{{ doubled.length }} supervisords run this config</h2>
      <p class="text-p">Each one runs all your programs. Visor talks to only one of them: {{ doubled.join('; ') }}. Stop the one you don’t need.</p>
    </template>
  </section>
</template>

<style scoped src="./fix-card.css"></style>
