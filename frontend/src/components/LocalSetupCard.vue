<script setup lang="ts">
// Shown for this computer while Visor is used with remote servers only (its
// dashboard, and the end of Remote servers): what supervisord here is for,
// and the way to Doctor.
import { RouterLink } from 'vue-router'
import { hereName, platform } from '../lib/platform'
</script>

<template>
  <section class="card local" aria-labelledby="local-setup">
    <span class="dot d-idle" aria-hidden="true" />
    <div class="words">
      <h2 id="local-setup">{{ platform().local }} isn’t set up</h2>
      <span class="meta">You only need supervisord here to manage {{ hereName() }}’s own processes.</span>
    </div>
    <RouterLink class="btn" to="/doctor?local=1">Set up {{ hereName() }}</RouterLink>
  </section>
</template>

<style scoped>
.local { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; padding: 14px 18px; border: 1px solid var(--line); border-radius: 10px; background: var(--raised); }
.meta { color: var(--ink3); font-size: 12.5px; }
.words { display: flex; flex: 1 1 260px; flex-direction: column; gap: 1px; }
h2 { margin: 0; font-size: 14px; font-weight: 600; }
</style>
