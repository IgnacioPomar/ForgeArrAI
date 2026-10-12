<script setup lang="ts">
import { computed, ref } from 'vue'
import { typeIcons } from '../stores/spaces'
import type { SpaceRef } from '../types'

// Long paths collapse to the root, "…" and the last levels; "…" expands them.
const props = withDefaults(defineProps<{ path: SpaceRef[]; max?: number }>(), { max: 4 })
const expanded = ref(false)

const items = computed<(SpaceRef | null)[]>(() => {
  if (expanded.value || props.path.length <= props.max) return props.path
  return [props.path[0], null, ...props.path.slice(props.path.length - (props.max - 1))]
})
</script>

<template>
  <nav class="crumbs small" aria-label="Ruta del cuaderno">
    <template v-for="(p, i) in items" :key="p?.id ?? 'more'">
      <span v-if="i > 0" class="sep">›</span>
      <button v-if="!p" class="link small" :title="`${path.length - max + 1} niveles más`" @click="expanded = true">…</button>
      <router-link v-else :to="`/spaces/${p.id}`">{{ typeIcons[p.type] }} {{ p.name }}</router-link>
    </template>
  </nav>
</template>

<style scoped>
.crumbs { display: flex; flex-wrap: wrap; gap: 4px; align-items: center; color: var(--muted); }
.sep { color: var(--muted); }
</style>
