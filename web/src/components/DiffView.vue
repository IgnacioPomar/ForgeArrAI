<script setup lang="ts">
import { diffLines } from 'diff'
import { computed } from 'vue'

const props = defineProps<{ before: string; after: string }>()

interface Line {
  kind: 'add' | 'del' | 'same'
  text: string
}

const lines = computed<Line[]>(() => {
  const out: Line[] = []
  for (const part of diffLines(props.before ?? '', props.after ?? '')) {
    const kind = part.added ? 'add' : part.removed ? 'del' : 'same'
    const text = part.value.endsWith('\n') ? part.value.slice(0, -1) : part.value
    for (const l of text.split('\n')) out.push({ kind, text: l })
  }
  return out
})
const added = computed(() => lines.value.filter((l) => l.kind === 'add').length)
const removed = computed(() => lines.value.filter((l) => l.kind === 'del').length)
</script>

<template>
  <div>
    <p class="small muted">+{{ added }} / −{{ removed }} líneas</p>
    <pre class="diff"><div v-for="(l, i) in lines" :key="i" :class="l.kind">{{ l.kind === 'add' ? '+ ' : l.kind === 'del' ? '- ' : '  ' }}{{ l.text }}</div></pre>
  </div>
</template>

<style scoped>
.diff { background: var(--surface-2); padding: 10px; border-radius: 6px; overflow-x: auto; white-space: pre-wrap; margin: 0; }
.add { background: var(--add); }
.del { background: var(--del); }
</style>
