<script setup lang="ts">
import { useRouter } from 'vue-router'
import { dateTime, duration, money, runTitle } from '../format'
import type { IdeaView } from '../types'
import StatusBadge from './StatusBadge.vue'

defineProps<{ idea: IdeaView }>()
const router = useRouter()
</script>

<template>
  <p v-if="!idea.runs.length" class="muted">Sin ejecuciones.</p>
  <template v-else>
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
