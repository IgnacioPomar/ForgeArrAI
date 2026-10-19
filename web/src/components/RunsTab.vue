<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api'
import { dateTime, duration, money, runTitle, shortSha } from '../format'
import type { IdeaView, TaskView } from '../types'
import { STATUS_LABEL, isLegacyUnit } from '../unitSelection'
import BudgetBar from './BudgetBar.vue'
import StatusBadge from './StatusBadge.vue'

const props = defineProps<{ idea: IdeaView }>()
const router = useRouter()

// Progress per unit of development of the latest implementation, read from
// its task (and refreshed with the idea).
const lastImpl = computed(() => [...props.idea.runs].reverse().find((r) => r.kind === 'implementation' && r.task_id))
const task = ref<TaskView | null>(null)
watch(
  () => [lastImpl.value?.task_id, props.idea.updated_at, lastImpl.value?.status],
  async () => {
    const id = lastImpl.value?.task_id
    task.value = id ? await api.task(id).catch(() => null) : null
  },
  { immediate: true },
)
const units = computed(() => task.value?.units ?? [])
const unitCost = computed(() => {
  const costs: Record<string, number> = {}
  for (const ex of task.value?.executions ?? []) {
    const c = ex.output?.cost_usd
    if (ex.kind === 'agent' && ex.unit && c != null) costs[ex.unit] = (costs[ex.unit] ?? 0) + c
  }
  return costs
})
const unitStatus: Record<string, string> = {
  pending: 'pendiente', implementing: 'implementando', testing: 'tests', correcting: 'corrigiendo', publishing: 'publicando', waiting: 'en pausa', done: 'hecha', failed: 'fallida',
}
const unitClass: Record<string, string> = { done: 'ok', failed: 'bad', implementing: 'accent', testing: 'accent', correcting: 'warn', publishing: 'accent', waiting: 'warn' }
const done = computed(() => units.value.filter((u) => u.status === 'done').length)
</script>

<template>
  <p v-if="!idea.runs.length" class="muted">Sin ejecuciones.</p>
  <template v-else>
    <div v-if="units.length" class="card stack" style="padding: 0; margin-bottom: 16px">
      <div class="row spread units-head">
        <strong>Tasks · {{ done }}/{{ units.length }} hechas</strong>
        <router-link v-if="task" :to="`/tasks/${task.id}`" class="small">Ejecución de la historia {{ task.id }}</router-link>
      </div>
      <details :open="units.length <= 10">
        <summary class="small units-head">Progreso por task</summary>
        <div class="table-wrap">
          <table>
            <thead>
              <tr><th>N.º</th><th>Task</th><th>Estado</th><th>Modelo</th><th>Esfuerzo</th><th>Commit</th><th class="hide-sm">Coste</th></tr>
            </thead>
            <tbody>
              <tr v-for="(u, i) in units" :key="u.id">
                <td class="small muted">{{ i + 1 }}</td>
                <td>
                  {{ u.title }}
                  <span v-if="isLegacyUnit(u)" class="badge accent">{{ STATUS_LABEL.legacy }}</span>
                  <div v-if="u.selection && !isLegacyUnit(u)" class="small muted">política v{{ u.selection.policy_version }} · total {{ u.selection.total }}</div>
                  <BudgetBar v-if="u.budget" :budget="u.budget" />
                </td>
                <td>
                  <span class="badge" :class="unitClass[u.status]">{{ unitStatus[u.status] ?? u.status }}</span>
                  <span v-if="u.round" class="small muted"> · {{ u.round }} corr.</span>
                </td>
                <td class="small mono">{{ u.model || task?.model || 'predeterminado' }}</td>
                <td class="small">{{ u.effort || 'por defecto' }}</td>
                <td class="small mono">
                  {{ u.squash_commit ? shortSha(u.squash_commit) : u.commit ? shortSha(u.commit) : '—' }}
                  <div v-if="u.squash_commit" class="muted">squash en la historia</div>
                  <div v-else-if="u.unit_branch" class="muted">{{ u.unit_branch }}</div>
                </td>
                <td class="hide-sm">{{ money(unitCost[u.id]) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </details>
    </div>
    <div class="card table-wrap" style="padding: 0">
    <table>
      <thead>
        <tr>
          <th>Ejecución</th><th>Estado</th><th>Modelo</th><th class="hide-sm">Modo</th>
          <th class="hide-sm">Coste</th><th class="hide-sm">Duración</th><th class="hide-sm">Turnos</th><th>Inicio</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="r in [...idea.runs].reverse()" :key="r.id" class="clickable" @click="router.push(`/runs/${r.id}`)">
          <td>
            <router-link :to="`/runs/${r.id}`" @click.stop>{{ runTitle(r) }}</router-link>
            <div class="small muted mono">{{ r.id }} · intento {{ r.attempt }}</div>
          </td>
          <td>
            <StatusBadge :status="r.status" kind="run" />
            <div v-if="r.error_kind" class="small" style="color: var(--bad)">{{ r.error_kind }}</div>
          </td>
          <td class="small mono">{{ r.model || (r.kind === 'review' ? 'codex' : 'predeterminado') }}<div v-if="r.models_used?.length" class="muted">{{ r.models_used.join(', ') }}</div></td>
          <td class="hide-sm small">
            {{ r.mode_used || r.mode || '—' }}
            <div v-if="r.fallback" class="badge warn" :title="r.fallback">fallback</div>
          </td>
          <td class="hide-sm">{{ money(r.cost_usd) }}</td>
          <td class="hide-sm">{{ duration(r.duration_ms) }}</td>
          <td class="hide-sm">{{ r.num_turns ?? '—' }}</td>
          <td class="small muted nowrap">{{ dateTime(r.started_at ?? r.created_at) }}</td>
        </tr>
      </tbody>
    </table>
  </div>
  </template>
</template>

<style scoped>
.units-head { padding: 10px 14px; }
</style>
