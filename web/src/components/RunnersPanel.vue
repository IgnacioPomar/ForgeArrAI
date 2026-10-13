<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { runnersApi } from '../api'
import { shortSha, since } from '../format'
import { roleLabels } from '../stores/spaces'
import type { ProjectRunners, RunnerProcessStatus, RunnerProcessView } from '../types'

// Runners of a notebook: the ones working for it (devcontainer → working copy
// → instance → latest process), the ones without a project (adoptable: their
// git remote becomes a repository of the notebook) and, on demand, the ones
// working for other projects (read only).
const props = defineProps<{
  spaceId: string
  // Roles that already have a primary repository in the notebook: a
  // notebook holds one repository per role.
  usedRoles: string[]
  roles: string[]
}>()
const emit = defineEmits<{ adopted: [] }>()

const tree = ref<ProjectRunners | null>(null)
const all = ref<RunnerProcessView[]>([])
const error = ref('')
const actionError = ref('')
const showOthers = ref(false)
const busy = ref('')
const role = reactive<Record<string, string>>({})
let timer: number | undefined

async function load() {
  try {
    const [t, a] = await Promise.all([runnersApi.ofSpace(props.spaceId), runnersApi.all()])
    tree.value = t
    all.value = a.runners
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
watch(() => props.spaceId, load, { immediate: true })
onMounted(() => (timer = window.setInterval(load, 15000)))
onUnmounted(() => window.clearInterval(timer))

const free = computed(() => all.value.filter((r) => !r.project))
const others = computed(() => all.value.filter((r) => r.project && r.project.id !== props.spaceId))
const freeRoles = computed(() => props.roles.filter((r) => !props.usedRoles.includes(r)))
const pick = (r: RunnerProcessView) => role[r.id] ?? freeRoles.value[0] ?? ''

async function adopt(r: RunnerProcessView) {
  const chosen = r.repo?.remotes.length ? pick(r) : undefined
  actionError.value = ''
  busy.value = r.id
  try {
    await runnersApi.absorb(props.spaceId, r.id, chosen)
    emit('adopted')
    await load()
  } catch (e) {
    actionError.value = (e as Error).message
  } finally {
    busy.value = ''
  }
}

const statusLabel: Record<RunnerProcessStatus, string> = { idle: 'libre', busy: 'ocupado', offline: 'offline' }
const statusTone: Record<RunnerProcessStatus, string> = { idle: 'ok', busy: 'accent', offline: '' }
const short = (id: string) => id.slice(0, 8) + '…' + id.slice(-4)
const remote = (r: RunnerProcessView) => r.repo?.remotes.find((x) => x.name === 'origin')?.url ?? r.repo?.remotes[0]?.url
</script>

<template>
  <div class="stack">
    <div v-if="error" class="alert bad">{{ error }}</div>
    <div v-if="actionError" class="alert bad">{{ actionError }}</div>

    <h3>En este proyecto</h3>
    <p v-if="tree && !tree.devcontainers.length" class="muted">
      Ningún runner trabaja para este cuaderno. Adopta uno de los runners sin proyecto de abajo; su repositorio git
      pasará a ser un repositorio del cuaderno.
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

    <h3>Sin proyecto</h3>
    <p v-if="!free.length" class="muted">No hay runners conectados sin proyecto.</p>
    <div v-else class="card table-wrap" style="padding: 0">
      <table>
        <thead><tr><th>Runner</th><th>Repositorio</th><th class="hide-sm">Copia de trabajo</th><th>Último latido</th><th>Adoptar</th></tr></thead>
        <tbody>
          <tr v-for="r in free" :key="r.id">
            <td>
              <div class="mono small" :title="r.id">{{ short(r.id) }}</div>
              <div class="small muted">instancia <span class="mono" :title="r.instance_id">{{ short(r.instance_id) }}</span><span v-if="r.role"> · {{ r.role }}</span></div>
            </td>
            <td class="small">
              <template v-if="remote(r)"><div class="mono">{{ remote(r) }}</div></template>
              <span v-else class="muted">sin remote (solo se vincula la instancia)</span>
              <div v-if="r.branch" class="muted">{{ r.branch }} <span class="mono">{{ shortSha(r.commit) }}</span></div>
            </td>
            <td class="small hide-sm"><span class="mono">{{ r.root_path }}</span><div class="muted">{{ r.hostname }}</div></td>
            <td class="small muted nowrap">{{ since(r.last_heartbeat_at) }}</td>
            <td>
              <form class="row" @submit.prevent="adopt(r)">
                <select v-if="remote(r)" :value="pick(r)" @change="role[r.id] = ($event.target as HTMLSelectElement).value" :title="'Rol del repositorio del runner en el cuaderno'">
                  <option v-for="x in freeRoles" :key="x" :value="x">{{ roleLabels[x] ?? x }}</option>
                </select>
                <button class="primary small" :disabled="busy === r.id || (!!remote(r) && !freeRoles.length)">Adoptar</button>
              </form>
              <div v-if="remote(r) && !freeRoles.length" class="small muted">Todos los roles tienen ya repositorio.</div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div>
      <button type="button" @click="showOthers = !showOthers">
        {{ showOthers ? 'Ocultar' : 'Ver' }} runners de otros proyectos ({{ others.length }})
      </button>
    </div>
    <template v-if="showOthers">
      <p v-if="!others.length" class="muted">Ningún runner conectado trabaja para otros proyectos.</p>
      <div v-else class="card table-wrap" style="padding: 0">
        <table>
          <thead><tr><th>Runner</th><th>Proyecto</th><th>Estado</th><th class="hide-sm">Repositorio</th><th>Último latido</th></tr></thead>
          <tbody>
            <tr v-for="r in others" :key="r.id">
              <td class="mono small" :title="r.id">{{ short(r.id) }}</td>
              <td><router-link :to="`/spaces/${r.project!.id}`">{{ r.project!.name }}</router-link></td>
              <td><span class="badge" :class="statusTone[r.status]">{{ statusLabel[r.status] }}</span></td>
              <td class="small hide-sm mono">{{ remote(r) ?? '—' }}</td>
              <td class="small muted nowrap">{{ since(r.last_heartbeat_at) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </div>
</template>
