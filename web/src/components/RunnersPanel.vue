<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { runnersApi } from '../api'
import { shortSha, since } from '../format'
import type { ProjectRunners, RunnerProcessStatus } from '../types'

// Runners of a notebook: devcontainer → working copy → instance (role) →
// its latest runner process, with its state and last heartbeat.
const props = defineProps<{ spaceId: string }>()

const tree = ref<ProjectRunners | null>(null)
const error = ref('')
let timer: number | undefined

async function load() {
  try {
    tree.value = await runnersApi.ofSpace(props.spaceId)
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
watch(() => props.spaceId, load, { immediate: true })
onMounted(() => (timer = window.setInterval(load, 15000)))
onUnmounted(() => window.clearInterval(timer))

const statusLabel: Record<RunnerProcessStatus, string> = { idle: 'libre', busy: 'ocupado', offline: 'offline' }
const statusTone: Record<RunnerProcessStatus, string> = { idle: 'ok', busy: 'accent', offline: '' }
const short = (id: string) => id.slice(0, 8) + '…' + id.slice(-4)
</script>

<template>
  <div class="stack">
    <div v-if="error" class="alert bad">{{ error }}</div>
    <p v-if="tree && !tree.devcontainers.length" class="muted">
      Ningún runner trabaja para este cuaderno. Un runner se asigna solo si su remote coincide con el repositorio
      <b>source</b> principal; si no, aparece en <router-link to="/runners">Runners sin asignar</router-link>.
    </p>
    <div v-for="dc in tree?.devcontainers ?? []" :key="dc.id" class="card stack">
      <div class="small muted">Devcontainer <span class="mono" :title="dc.id">{{ short(dc.id) }}</span></div>
      <div v-for="wc in dc.working_copies" :key="wc.id">
        <div class="small">
          <span class="mono">{{ wc.root_path }}</span>
          <span v-if="wc.hostname" class="muted"> · {{ wc.hostname }}</span>
          <span class="muted mono" :title="wc.id"> · copia {{ wc.id.slice(0, 10) }}</span>
        </div>
        <div class="table-wrap">
          <table>
            <thead><tr><th>Instancia</th><th>Función</th><th>Runner</th><th>Estado</th><th class="hide-sm">Rama</th><th>Último latido</th></tr></thead>
            <tbody>
              <tr v-for="i in wc.instances" :key="i.id">
                <td class="mono small" :title="i.id">{{ short(i.id) }}</td>
                <td>{{ i.role || '—' }}</td>
                <td class="mono small" :title="i.runner.id">{{ short(i.runner.id) }}</td>
                <td>
                  <span class="badge" :class="statusTone[i.runner.status]">{{ statusLabel[i.runner.status] }}</span>
                  <span v-if="i.runner.task" class="small muted"> {{ i.runner.task }}</span>
                </td>
                <td class="small hide-sm">{{ i.runner.branch }} <span class="muted mono">{{ shortSha(i.runner.commit) }}</span></td>
                <td class="small muted nowrap">{{ since(i.runner.last_heartbeat_at) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </div>
</template>
