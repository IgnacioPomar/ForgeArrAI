<script setup lang="ts">
import { computed } from 'vue'
import { checkTypeLabel, gateLabel } from '../format'
import type { WorkflowGates, GateDef } from './graph'

// Checkpoints of the story-branch lifecycle: which types of check run again
// when a unit is published, when the story is finalized and when it is
// integrated. An omitted gate takes its default (the server's), shown here
// as a hint; the editor writes a gate only once it is touched.
const props = defineProps<{
  gates?: WorkflowGates
  // Types of the checks the definition declares: a type with no check of the flow is a validation error.
  available: string[]
  readonly: boolean
}>()
const emit = defineEmits<{ update: [gates: WorkflowGates | undefined] }>()

type GateName = keyof WorkflowGates
const NAMES: GateName[] = ['publish_unit', 'finalize_idea', 'integration']

const hints: Record<GateName, string> = {
  publish_unit: 'Por defecto solo las pruebas unitarias; nunca revisión ni mutación en el squash.',
  finalize_idea: 'Por defecto, los checks finales obligatorios del perfil.',
  integration: 'Por defecto, todos los checks obligatorios del perfil; se omiten si el árbol del merge ya estaba comprobado.',
}

const types = computed(() => {
  const set = new Set(props.available)
  for (const n of NAMES) for (const t of props.gates?.[n]?.check_types ?? []) set.add(t)
  return [...set].sort()
})

function current(n: GateName): GateDef | undefined {
  return props.gates?.[n]
}

function write(n: GateName, g: GateDef) {
  emit('update', { ...props.gates, [n]: g })
}

function toggleType(n: GateName, t: string, on: boolean) {
  const g = current(n) ?? { check_types: [] }
  const set = new Set(g.check_types)
  if (on) set.add(t)
  else set.delete(t)
  write(n, { ...g, check_types: [...set].sort() })
}

function setFlag(n: GateName, key: 'skip_if_tree_tested' | 'allow_urgent_skip', on: boolean) {
  const g = current(n) ?? { check_types: [] }
  write(n, { ...g, [key]: on || undefined })
}

function reset(n: GateName) {
  const rest = { ...props.gates }
  delete rest[n]
  emit('update', Object.keys(rest).length ? rest : undefined)
}
</script>

<template>
  <div class="stack">
    <p class="small muted">
      Puntos de control: qué tipos de prueba se repiten sobre el candidato en cada etapa. El merge con el destino es una
      operación explícita; el workflow ya no la integra solo.
    </p>
    <div v-for="n in NAMES" :key="n" class="card stack gate">
      <div class="row spread">
        <strong>{{ gateLabel[n] }} <span class="mono small muted">{{ n }}</span></strong>
        <span v-if="!current(n)" class="badge">por defecto</span>
        <button v-else-if="!readonly" class="small link" @click="reset(n)">Volver al valor por defecto</button>
      </div>
      <p class="small muted">{{ hints[n] }}</p>
      <div class="row small">
        <span class="muted">Tipos de prueba</span>
        <label v-for="t in types" :key="t" class="row" style="gap: 4px">
          <input
            type="checkbox"
            :checked="current(n)?.check_types.includes(t) ?? false"
            :disabled="readonly"
            @change="toggleType(n, t, ($event.target as HTMLInputElement).checked)"
          />
          {{ checkTypeLabel[t] ?? t }}
        </label>
        <span v-if="!types.length" class="muted">El workflow no declara checks.</span>
      </div>
      <div class="row small">
        <label class="row" style="gap: 4px">
          <input
            type="checkbox"
            :checked="current(n)?.skip_if_tree_tested ?? false"
            :disabled="readonly"
            @change="setFlag(n, 'skip_if_tree_tested', ($event.target as HTMLInputElement).checked)"
          />
          Reutilizar si el árbol ya está comprobado
        </label>
        <label v-if="n === 'publish_unit'" class="row" style="gap: 4px">
          <input
            type="checkbox"
            :checked="current(n)?.allow_urgent_skip ?? false"
            :disabled="readonly"
            @change="setFlag(n, 'allow_urgent_skip', ($event.target as HTMLInputElement).checked)"
          />
          Permitir omitir por urgencia
        </label>
      </div>
    </div>
  </div>
</template>
