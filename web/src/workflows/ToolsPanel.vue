<script setup lang="ts">
import { ref } from 'vue'
import type { WorkflowIssue } from '../types'
import { EVALUATORS, type ToolDef } from './graph'

// The "tools" of the flow: commands the runner runs without AI. Commands
// are split into arguments (never a shell); "commit" marks tools that modify
// the tree. Renames go through the editor because steps reference them.
const props = defineProps<{ tools: Record<string, ToolDef>; issues: WorkflowIssue[]; readonly: boolean; usedBy: Record<string, string[]> }>()
const emit = defineEmits<{ change: []; rename: [from: string, to: string]; add: [name: string]; remove: [name: string] }>()

const newName = ref('')
function add() {
  const name = newName.value.trim()
  if (!name || props.tools[name]) return
  emit('add', name)
  newName.value = ''
}
function rename(from: string, e: Event) {
  const input = e.target as HTMLInputElement
  const to = input.value.trim()
  if (to && to !== from && !props.tools[to]) emit('rename', from, to)
  else input.value = from
}
function setToolTimeout(t: ToolDef, e: Event) {
  const n = Number((e.target as HTMLInputElement).value)
  t.timeout_seconds = Number.isFinite(n) && n > 0 ? n : undefined
  emit('change')
}
const issuesOf = (name: string) => props.issues.filter((i) => i.tool === name)
</script>

<template>
  <fieldset class="tools stack" :disabled="readonly">
    <p class="small muted">
      Comandos deterministas del workflow. Se ejecutan sin shell, en el worktree de la ejecución de la historia. Un evaluador
      <code>go-test-json</code> cuenta como «entrega con tests».
    </p>
    <div v-for="name in Object.keys(tools).sort()" :key="name" class="card tool" :class="{ invalid: issuesOf(name).length }">
      <div class="row">
        <label class="field grow">
          <span>Nombre</span>
          <input class="mono" :value="name" @change="rename(name, $event)" />
        </label>
        <button v-if="!readonly" type="button" class="small danger" :disabled="!!usedBy[name]?.length" :title="usedBy[name]?.length ? 'En uso por: ' + usedBy[name].join(', ') : ''" @click="emit('remove', name)">
          Quitar
        </button>
      </div>
      <label class="field">
        <span>Comando</span>
        <input v-model="tools[name].command" class="mono" placeholder="go test -json ./..." @input="emit('change')" />
      </label>
      <div class="row">
        <label class="field">
          <span>Evaluador</span>
          <select :value="tools[name].evaluator ?? 'exit-code'" @change="tools[name].evaluator = ($event.target as HTMLSelectElement).value; emit('change')">
            <option v-for="e in EVALUATORS" :key="e" :value="e">{{ e }}</option>
          </select>
        </label>
        <label class="field">
          <span>Timeout (s)</span>
          <input type="number" min="0" :value="tools[name].timeout_seconds ?? ''" placeholder="por defecto" @change="setToolTimeout(tools[name], $event)" />
        </label>
        <label class="check">
          <input v-model="tools[name].commit" type="checkbox" @change="emit('change')" /> Hace commit de lo que cambia
        </label>
      </div>
      <p v-if="usedBy[name]?.length" class="small muted">Usada por: {{ usedBy[name].join(', ') }}</p>
      <ul v-if="issuesOf(name).length" class="issues small">
        <li v-for="(i, n) in issuesOf(name)" :key="n"><code>{{ i.code }}</code> {{ i.detail }}</li>
      </ul>
    </div>
    <form v-if="!readonly" class="row" @submit.prevent="add">
      <input v-model="newName" class="mono" placeholder="nombre (p. ej. format)" />
      <button class="small" :disabled="!newName.trim() || !!tools[newName.trim()]">Añadir herramienta</button>
    </form>
  </fieldset>
</template>

<style scoped>
.tools { border: 0; padding: 0; margin: 0; min-width: 0; }
.tool.invalid { border-color: var(--bad); }
.check { display: flex; gap: 6px; align-items: center; font-size: 12.5px; }
.issues { margin: 6px 0 0; padding: 8px 8px 8px 22px; background: var(--bad-soft); color: var(--bad); border-radius: 6px; }
</style>
