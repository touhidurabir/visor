<script setup lang="ts">
// What Visor can do about the situation: the steps in words, the commands
// for whoever wants to see them, and the button that does it.
import { computed } from 'vue'
import type { LeftView } from '../../bindings/github.com/touhidurabir/visor/internal/app'
import type { Plan } from '../../bindings/github.com/touhidurabir/visor/internal/fix'
import CommandBlock from './CommandBlock.vue'
import DiffView from './DiffView.vue'
import LeftList from './LeftList.vue'

const props = defineProps<{ plan: Plan; left?: LeftView[] | null; busy?: boolean; stopping?: boolean }>()
const emit = defineEmits<{ run: []; stop: [] }>()
const left = computed(() => props.left ?? [])
</script>

<template>
  <section class="card fix" aria-labelledby="fix-offer">
    <h2 id="fix-offer" class="sec">{{ plan.Title }} <span v-if="plan.Badge" :class="['badge', plan.Badge === 'Recommended' ? 'b-ok' : 'b-warn']">{{ plan.Badge }}</span></h2>
    <ol class="steps">
      <li v-for="(s, i) in plan.Steps ?? []" :key="i">
        <span class="num" aria-hidden="true">{{ i + 1 }}</span>
        <span class="text"><span class="title">{{ s.Title }}</span><span v-if="s.Detail" class="meta">{{ s.Detail }}</span></span>
      </li>
    </ol>
    <div v-if="plan.File" class="change">
      <span class="meta">{{ plan.File }}</span>
      <DiffView :from="plan.Before" :to="plan.After" :context="1" label="The change" />
    </div>
    <p v-for="w in plan.Warnings ?? []" :key="w" class="warn">{{ w }}</p>
    <div v-if="left.length" class="warn" data-testid="left-in-offer">
      <strong>Still running from before</strong>
      <span>supervisord was stopped, but these weren’t. Starting it now would run them twice.</span>
      <LeftList :left="left" />
    </div>
    <div class="actions">
      <template v-if="left.length">
        <button type="button" class="btn primary lg" :disabled="busy || stopping" @click="emit('stop')">{{ stopping ? 'Stopping…' : 'Stop them first' }}</button>
        <button type="button" class="btn" :disabled="busy || stopping" @click="emit('run')">Start anyway</button>
      </template>
      <button v-else type="button" class="btn primary lg" :disabled="busy" @click="emit('run')">{{ plan.Button }}</button>
      <slot />
    </div>
    <span v-if="plan.Meta" class="meta">{{ plan.Meta }}</span>
    <details class="more">
      <summary>Show the commands</summary>
      <CommandBlock :text="plan.Commands" />
    </details>
  </section>
</template>

<style scoped src="./fix-card.css"></style>
