<script setup lang="ts">
import { computed } from 'vue'
import { checkStatusLabel, dateTime, eventKindLabel, integrationPhaseLabel, policyLabel, shortSha } from '../format'
import type { CheckEvidence, ExecutionView } from '../types'

const props = defineProps<{ task: ExecutionView }>()

// Evidence is current only when it passed on the delivered commit.
const head = computed(() => props.task.last_commit)
function cls(c: CheckEvidence): string {
  if (c.status === 'passed') return c.commit === head.value ? 'ok' : 'warn'
  if (c.status === 'failed') return 'bad'
  if (c.status === 'stale') return 'warn'
  return ''
}
function scopeTitle(c: CheckEvidence): string {
  if (c.scope === 'final') return 'Etapa final'
  if (c.scope === 'integration') return 'Integración'
  return props.task.tasks?.find((u) => u.id === c.task)?.title ?? c.task ?? 'Task'
}
const groups = computed(() => {
  const out = new Map<string, CheckEvidence[]>()
  for (const c of props.task.checks ?? []) {
    const k = scopeTitle(c)
    out.set(k, [...(out.get(k) ?? []), c])
  }
  return [...out.entries()]
})
const events = computed(() => [...(props.task.events ?? [])].reverse().slice(0, 30))
const stale = computed(() => (props.task.check_attempts ?? []).filter((a) => a.superseded || a.status === 'stale').length)
const integration = computed(() => props.task.integration_state)
</script>

<template>
  <div v-if="task.policy || groups.length || events.length || integration">
    <h2>Comprobaciones</h2>
    <p v-if="task.policy" class="small">
      Perfil: <b>{{ policyLabel[task.policy] ?? task.policy }}</b>
      <span v-if="task.policy === 'untested'" class="badge bad" style="margin-left: 6px">entrega sin pruebas</span>
    </p>
    <p v-if="!groups.length" class="muted small">Sin evidencia registrada todavía.</p>
    <div v-for="[title, list] in groups" :key="title" class="card stack" style="padding: 0; margin-bottom: 12px">
      <div class="steps-head"><strong>{{ title }}</strong></div>
      <div class="table-wrap">
        <table>
          <thead><tr><th>Comprobación</th><th>Tipo</th><th>Estado</th><th>Commit</th><th class="hide-sm">Actualizada</th></tr></thead>
          <tbody>
            <tr v-for="c in list" :key="c.scope + c.task + c.check_id">
              <td>{{ c.check_id }}<span v-if="!c.required" class="small muted"> · opcional</span></td>
              <td class="small">{{ c.type }}</td>
              <td>
                <span class="badge" :class="cls(c)">{{ checkStatusLabel[c.status] ?? c.status }}</span>
                <div v-if="c.diagnostics && c.status !== 'passed'" class="small muted">{{ c.diagnostics }}</div>
              </td>
              <td class="mono small">{{ shortSha(c.commit) }}</td>
              <td class="hide-sm small">{{ dateTime(c.updated_at) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
    <p v-if="stale" class="small muted">{{ stale }} intento{{ stale === 1 ? '' : 's' }} obsoleto{{ stale === 1 ? '' : 's' }} o superado{{ stale === 1 ? '' : 's' }} conservado{{ stale === 1 ? '' : 's' }} en el histórico.</p>

    <template v-if="integration">
      <h3>Integración</h3>
      <dl class="kv">
        <dt>Fase</dt><dd>{{ integrationPhaseLabel[integration.phase] ?? integration.phase }}</dd>
        <dt>Entrega</dt><dd class="mono">{{ shortSha(integration.commit) }}</dd>
        <template v-if="integration.candidate">
          <dt>Candidato</dt>
          <dd class="mono">
            {{ shortSha(integration.candidate) }} sobre {{ shortSha(integration.base_tip) }}
            <span v-if="integration.candidate === integration.commit" class="muted">(avance rápido: se conserva la evidencia)</span>
            <span v-else-if="integration.patch_id && integration.patch_id === integration.commit_patch_id" class="muted">(mismo patch-id: se conserva la revisión)</span>
            <span v-else class="muted">(rebasado: se comprueba de nuevo)</span>
          </dd>
        </template>
        <dt>Preparaciones · base movida</dt><dd>{{ integration.preparations }} · {{ integration.moves ?? 0 }}</dd>
        <template v-if="integration.reason"><dt>Motivo</dt><dd>{{ integration.reason }}</dd></template>
      </dl>
    </template>

    <template v-if="events.length">
      <h3>Eventos de evidencia</h3>
      <div class="card table-wrap">
        <table>
          <thead><tr><th>Cuándo</th><th>Tipo</th><th>Detalle</th><th>Commits</th></tr></thead>
          <tbody>
            <tr v-for="(e, n) in events" :key="n">
              <td class="small nowrap">{{ dateTime(e.at) }}</td>
              <td><span class="badge" :class="e.kind === 'invalidation' || e.kind === 'result_rejected' ? 'warn' : ''">{{ eventKindLabel[e.kind] ?? e.kind }}</span></td>
              <td class="small">
                <template v-if="e.task">{{ e.task }} · </template><template v-if="e.step_id">{{ e.step_id }} · </template><template v-if="e.check_id">{{ e.check_id }} · </template>{{ e.reason || '' }}
              </td>
              <td class="mono small">{{ shortSha(e.old_commit) }}<template v-if="e.new_commit"> → {{ shortSha(e.new_commit) }}</template></td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </div>
</template>
