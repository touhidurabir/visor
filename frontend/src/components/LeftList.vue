<script setup lang="ts">
// Programs that run on without a supervisord, one line per program.
import { computed } from 'vue'
import type { LeftView } from '../../bindings/github.com/touhidurabir/visor/internal/app'
import { groupLeft } from '../lib/doctor'

const props = defineProps<{ left: LeftView[] }>()
const rows = computed(() => groupLeft(props.left))
</script>

<template>
  <ul class="left">
    <li v-for="r in rows" :key="r.name"><strong>{{ r.name }}</strong> <span>{{ r.detail }}</span></li>
  </ul>
</template>

<style scoped>
.left { margin: 4px 0 0; padding-left: 18px; line-height: 1.5; }
.left strong { font-weight: 600; }
.left span { font-size: 12.5px; }
</style>
