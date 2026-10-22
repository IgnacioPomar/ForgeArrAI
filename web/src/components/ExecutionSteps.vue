<script setup lang="ts">
import { computed } from 'vue'
import { dateTime, shortSha } from '../format'
import type { ExecutionExecution, ExecutionPause, ExecutionView } from '../types'
import { stepGroups } from '../executionsView'
import { STATUS_LABEL, isLegacyTask, snapshotSummary, violationEvents } from '../taskSelection'
import BudgetBar from './BudgetBar.vue'

const props = defineProps<{ task: ExecutionView }>()

// Steps of the flow grouped by unit (final stage and unit-less steps last),
// with the attempts each step took and the latest outcome.
const groups = computed(() => stepGroups(props.task))

const history = computed<ExecutionPause[]>(() => (props.task.pause_history ?? []).filter((p) => p.responded_at))
const violations = computed(() => violationEvents(props.task.budget_events))
function respText(p: ExecutionPause): string {
  const r = p.response
  if (!r) return '—'
  if (r.answers?.length) return r.answers.join(' / ')
  return [r.decision, r.note].filter(Boolean).join(': ')
}
function stepClass(s: ExecutionExecution): string {
  if (s.error_kind || s.outcome === 'failed') return 'bad'
  if (s.status === 'done' || s.status === 'succeeded') return 'ok'
  return 'accent'
}
</script>

<template>
  <p v-if="task.story_id" class="small">El seguimiento de las tasks y de sus pasos está en la pestaña Tasks de la <router-link :to="`/stories/${task.story_id}`">historia</router-link>.</p>
  <p v-if="!groups.length" class="muted">Ningún paso todavía.</p>
  <div v-for="g in groups" :key="g.key" class="card stack" style="padding: 0; margin-bottom: 12px">
    <div class="steps-head">
      <strong>{{ g.title }}</strong>
      <span v-if="g.unit?.task_branch" class="small muted mono"> · rama {{ g.unit.task_branch }}</span>
      <span v-if="g.unit?.squash_commit" class="small muted mono"> · squash {{ shortSha(g.unit.squash_commit) }}</span>
      <span v-if="g.unit?.merge_report_id" class="small muted mono"> · informe {{ g.unit.merge_report_id }}</span>
      <span v-if="isLegacyTask(g.unit)" class="badge accent" title="Se ejecuta fuera de la política: solo se registra el consumo">{{ STATUS_LABEL.legacy }}</span>
      <div v-if="snapshotSummary(g.unit)" class="small snapshot">
        {{ snapshotSummary(g.unit) }}
        <div v-for="o in g.unit?.selection?.step_overrides ?? []" :key="o.step" class="muted">el paso {{ o.step }} sobrescribe el modelo con {{ o.model }} (workflow publicado)</div>
      </div>
      <BudgetBar v-if="g.unit?.budget" :budget="g.unit.budget" />
    </div>
    <div class="table-wrap">
      <table>
        <thead><tr><th>Paso</th><th>Estado</th><th>Resultado</th><th>Intentos</th><th>Commit</th><th class="hide-sm">Fin</th></tr></thead>
        <tbody>
          <tr v-for="s in g.steps" :key="s.id">
            <td>{{ s.id }}<span v-if="s.last.kind" class="small muted"> · {{ s.last.kind }}</span></td>
            <td><span class="badge" :class="stepClass(s.last)">{{ s.last.status }}</span></td>
            <td class="small">{{ s.last.outcome || s.last.error_kind || '—' }}<div v-if="s.last.message" class="muted">{{ s.last.message }}</div></td>
            <td>{{ s.attempts }}</td>
            <td class="mono small">{{ shortSha(s.last.target_commit) }}</td>
            <td class="hide-sm small">{{ s.last.ended_at ? dateTime(s.last.ended_at) : '—' }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
  <template v-if="violations.length">
    <h3>Violaciones detectadas</h3>
    <ul class="small">
      <li v-for="v in violations" :key="v.seq">
        {{ dateTime(v.at) }} · task {{ v.task }}<template v-if="v.step_id"> · paso {{ v.step_id }}</template>:
        modelos no permitidos {{ (v.models ?? []).join(', ') || '—' }} (permitidos: {{ (v.allowed ?? []).join(', ') || 'ninguno' }}).
        Detectado después de la ejecución.
      </li>
    </ul>
  </template>
  <template v-if="history.length">
    <h3>Pausas anteriores</h3>
    <ul class="small">
      <li v-for="p in history" :key="p.created_at">{{ p.reason }} · {{ p.step_id }} → {{ respText(p) }}</li>
    </ul>
  </template>
  <template v-if="task.replans?.length || task.superseded_by || task.redesign_mode">
    <h3>Rediseño</h3>
    <p v-if="task.redesign_mode" class="small">Modo elegido: {{ task.redesign_mode === 'restart' ? 'reiniciar' : 'continuar desde la task' }}</p>
    <p v-if="task.superseded_by" class="small">Sustituida por <router-link :to="`/executions/${task.superseded_by}`">{{ task.superseded_by }}</router-link></p>
    <ul class="small">
      <li v-for="r in task.replans ?? []" :key="r.at">
        {{ dateTime(r.at) }} · desde {{ r.from_task || 'inicio' }}: {{ r.kept }} conservadas, {{ r.tasks }} tasks en el plan nuevo
        <span v-for="w in r.warnings ?? []" :key="w" class="badge warn">{{ w }}</span>
      </li>
    </ul>
  </template>
</template>

<style scoped>
.steps-head { padding: 10px 14px; }
.snapshot { margin-top: 4px; }
</style>
