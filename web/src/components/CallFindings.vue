<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { api } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import { triageLabel } from '../format'
import type { Finding, StoryView, Review, Triage } from '../types'

// The findings of a review: triage them while the call waits for it (fixed
// afterwards) and send the ones for the planner in a new round.
const props = defineProps<{ story: StoryView; review: Review; busy: boolean; editable: boolean }>()
const roundKey = useIdempotencyKey()
const emit = defineEmits<{ changed: [] }>()
const notes = reactive<Record<string, string>>({})
const error = ref('')

const severityTone: Record<string, string> = { critical: 'bad', major: 'warn', minor: '', info: '' }
const latest = computed(() => props.story.plans.at(-1)?.version ?? 0)
const toSend = computed(() => props.review.findings.filter((f) => f.triage === 'sent_to_planner' && f.sent_in_round == null))
const locked = computed(() => props.story.status === 'APPROVED')
const canTriage = computed(() => props.editable && !locked.value)
// The round with the findings takes them all, so it is offered on the review of the latest plan.
const canSend = computed(() => toSend.value.length > 0 && props.review.plan_version === latest.value)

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
    await api.startRound(props.story.id, await roundKey.ensure())
    await roundKey.refresh()
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  }
}
</script>

<template>
  <div class="stack">
    <p v-if="review.summary">{{ review.summary }}</p>
    <p v-if="review.run_status === 'succeeded' && !review.findings.length" class="muted">Sin hallazgos.</p>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <div v-if="canSend" class="alert warn row spread">
      <span>{{ toSend.length }} hallazgo{{ toSend.length === 1 ? '' : 's' }} para devolver al planificador.</span>
      <button class="primary small" :disabled="busy" @click="roundWithFindings">Nueva ronda con los hallazgos</button>
    </div>
    <div v-for="f in review.findings" :key="f.id" class="finding" :class="f.triage">
      <div class="row">
        <span class="badge" :class="severityTone[f.severity]">{{ f.severity }}</span>
        <strong class="grow">{{ f.title }}</strong>
        <span class="badge" :class="f.triage === 'pending' ? 'warn' : f.triage === 'rejected' ? '' : 'ok'">{{ triageLabel[f.triage] }}<template v-if="f.sent_in_round"> (ronda {{ f.sent_in_round }})</template></span>
      </div>
      <p class="small muted">Sección: {{ f.plan_section || '—' }}</p>
      <p>{{ f.detail }}</p>
      <p><strong>Sugerencia:</strong> {{ f.suggestion }}</p>
      <p v-if="f.triage_note" class="small"><strong>Nota:</strong> {{ f.triage_note }}</p>
      <div v-if="f.sent_in_round == null && canTriage" class="row">
        <input v-model="notes[f.id]" class="grow" placeholder="Nota para el planificador o el registro (opcional)" />
        <button class="small" @click="triage(f, 'accepted')">Aceptar</button>
        <button class="small" @click="triage(f, 'rejected')">Rechazar</button>
        <button class="small primary" @click="triage(f, 'sent_to_planner')">Devolver al planificador</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.finding { border-top: 1px solid var(--border); padding-top: 12px; }
.finding p { margin: 6px 0; }
.finding.rejected { opacity: .65; }
</style>
