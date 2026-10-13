<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { dateTime } from '../format'
import type { IdeaView } from '../types'
import DiffView from './DiffView.vue'
import Markdown from './Markdown.vue'

const props = defineProps<{ idea: IdeaView }>()
const emit = defineEmits<{ changed: [] }>()
const selected = ref(0)
const compare = ref(false)

const latest = computed(() => props.idea.plans.at(-1)?.version ?? 0)
watch(latest, (v, old) => {
  // Follow the newest version unless the user is looking at an older one.
  if (selected.value === 0 || selected.value === old) selected.value = v
}, { immediate: true })
const plan = computed(() => props.idea.plans.find((p) => p.version === selected.value))
const previous = computed(() => props.idea.plans.find((p) => p.version === selected.value - 1))

// NOTE: the title/branch proposal piggybacks on the planner round for now.
// If ideas are restructured (e.g. an idea tree), move it to wherever ideas
// are created or reorganized.
const canAdoptTitle = computed(() =>
  !!plan.value?.proposed_title && plan.value.proposed_title !== props.idea.title && props.idea.status !== 'CANCELLED')
const adopting = ref(false)
const error = ref('')

async function adoptTitle() {
  adopting.value = true
  error.value = ''
  try {
    await api.updateIdea(props.idea.id, { title: plan.value!.proposed_title })
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    adopting.value = false
  }
}
</script>

<template>
  <div v-if="!idea.plans.length" class="muted">Todavía no hay plan. Lanza la primera ronda del planificador.</div>
  <div v-else class="stack">
    <div class="row spread">
      <div class="row versions">
        <span class="small muted">Versión</span>
        <button
          v-for="p in idea.plans"
          :key="p.version"
          class="small"
          :class="{ primary: p.version === selected }"
          @click="selected = p.version"
        >v{{ p.version }}</button>
      </div>
      <label v-if="previous" class="row small"><input v-model="compare" type="checkbox" /> comparar con v{{ previous.version }}</label>
    </div>
    <div v-if="plan" class="card stack">
      <div class="row">
        <span class="badge" :class="plan.status === 'plan_ready' ? 'ok' : 'warn'">{{ plan.status === 'plan_ready' ? 'plan listo' : 'necesita respuestas' }}</span>
        <span v-if="plan.forced_ready" class="badge accent">dado por bueno por el usuario</span>
        <span v-if="idea.approved_plan_version === plan.version" class="badge ok">aprobado</span>
        <span class="small muted">ronda {{ plan.version }} · idea v{{ plan.idea_version }} · {{ dateTime(plan.created_at) }} ·
          <router-link :to="`/runs/${plan.run_id}`">ejecución</router-link></span>
      </div>
      <p v-if="plan.summary"><strong>Resumen:</strong> {{ plan.summary }}</p>
      <div v-if="plan.proposed_title" class="row">
        <span><strong>Título propuesto:</strong> {{ plan.proposed_title }}</span>
        <button v-if="canAdoptTitle" class="small" :disabled="adopting" @click="adoptTitle">Usar este título</button>
      </div>
      <p v-if="plan.proposed_branch" class="small muted">Rama prevista: <code>forge/{{ plan.proposed_branch }}</code></p>
      <div v-if="error" class="alert bad">{{ error }}</div>
      <details v-if="plan.assumptions.length">
        <summary>Supuestos ({{ plan.assumptions.length }})</summary>
        <ul><li v-for="(a, i) in plan.assumptions" :key="i">{{ a }}</li></ul>
      </details>
    </div>
    <div v-if="plan" class="card">
      <DiffView v-if="compare && previous" :before="previous.plan_md" :after="plan.plan_md" />
      <Markdown v-else :source="plan.plan_md" />
    </div>
  </div>
</template>

<style scoped>
.versions { gap: 4px; }
</style>
