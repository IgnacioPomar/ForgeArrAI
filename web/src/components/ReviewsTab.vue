<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { api } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import { dateTime, modelLabel, triageLabel } from '../format'
import type { Finding, IdeaView, Triage } from '../types'
import StatusBadge from './StatusBadge.vue'

const props = defineProps<{ idea: IdeaView; busy: boolean }>()
const roundKey = useIdempotencyKey()
const emit = defineEmits<{ changed: [] }>()
const notes = reactive<Record<string, string>>({})
const error = ref('')

const severityTone: Record<string, string> = { critical: 'bad', major: 'warn', minor: '', info: '' }
const toSend = computed(() => props.idea.reviews.flatMap((r) => r.findings).filter((f) => f.triage === 'sent_to_planner' && f.sent_in_round == null))
const locked = computed(() => props.idea.status === 'APPROVED')

async function triage(f: Finding, decision: Exclude<Triage, 'pending'>) {
  error.value = ''
  try {
    await api.triage(f.id, decision, notes[f.id] ?? f.triage_note)
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  }
}

async function roundWithFindings() {
  error.value = ''
  try {
    await api.startRound(props.idea.id, await roundKey.ensure())
    await roundKey.refresh()
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  }
}
</script>

<template>
  <div class="stack">
    <p v-if="!idea.reviews.length" class="muted">
      No hay revisiones. La revisión adversaria (Codex) recibe la historia, tus respuestas y una versión concreta del plan — no el razonamiento del planificador.
    </p>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <div v-if="toSend.length" class="alert warn row spread">
      <span>{{ toSend.length }} hallazgo{{ toSend.length === 1 ? '' : 's' }} para devolver al planificador.</span>
      <button class="primary small" :disabled="busy" @click="roundWithFindings">Nueva ronda con los hallazgos</button>
    </div>

    <div v-for="r in [...idea.reviews].reverse()" :key="r.run_id" class="card stack">
      <div class="row">
        <h3 class="grow">{{ r.source === 'policy' ? 'Política de selección del plan' : 'Revisión del plan' }} v{{ r.plan_version }}</h3>
        <StatusBadge :status="r.run_status" kind="run" />
        <span class="small muted">{{ modelLabel(r.model) }} · {{ dateTime(r.created_at) }} · <router-link :to="`/runs/${r.run_id}`">ejecución</router-link></span>
      </div>
      <p v-if="r.summary">{{ r.summary }}</p>
      <p v-if="r.run_status === 'succeeded' && !r.findings.length" class="muted">Sin hallazgos.</p>
      <div v-for="f in r.findings" :key="f.id" class="finding" :class="f.triage">
        <div class="row">
          <span class="badge" :class="severityTone[f.severity]">{{ f.severity }}</span>
          <strong class="grow">{{ f.title }}</strong>
          <span class="badge" :class="f.triage === 'pending' ? 'warn' : f.triage === 'rejected' ? '' : 'ok'">{{ triageLabel[f.triage] }}<template v-if="f.sent_in_round"> (ronda {{ f.sent_in_round }})</template></span>
        </div>
        <p class="small muted">Sección: {{ f.plan_section || '—' }}</p>
        <p>{{ f.detail }}</p>
        <p><strong>Sugerencia:</strong> {{ f.suggestion }}</p>
        <p v-if="f.triage_note" class="small"><strong>Nota:</strong> {{ f.triage_note }}</p>
        <div v-if="f.sent_in_round == null && !locked" class="row">
          <input v-model="notes[f.id]" class="grow" placeholder="Nota para el planificador o el registro (opcional)" />
          <button class="small" @click="triage(f, 'accepted')">Aceptar</button>
          <button class="small" @click="triage(f, 'rejected')">Rechazar</button>
          <button class="small primary" @click="triage(f, 'sent_to_planner')">Devolver al planificador</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.finding { border-top: 1px solid var(--border); padding-top: 12px; }
.finding p { margin: 6px 0; }
.finding.rejected { opacity: .65; }
</style>
