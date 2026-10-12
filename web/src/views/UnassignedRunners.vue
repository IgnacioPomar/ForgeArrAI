<script setup lang="ts">
import { onMounted, onUnmounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { runnersApi } from '../api'
import { shortSha, since } from '../format'
import type { RunnerList, RunnerProcessView } from '../types'

// Runners connected to the server that no notebook claims. "Absorber" makes
// the runner's remote the source repository of an empty notebook.
const router = useRouter()
const list = ref<RunnerList | null>(null)
const error = ref('')
const actionError = ref('')
const target = reactive<Record<string, string>>({})
const busy = ref('')
let timer: number | undefined

async function load() {
  try {
    list.value = await runnersApi.unassigned()
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
onMounted(() => {
  load()
  timer = window.setInterval(load, 15000)
})
onUnmounted(() => window.clearInterval(timer))

async function absorb(r: RunnerProcessView) {
  const spaceId = target[r.id]
  if (!spaceId) return
  actionError.value = ''
  busy.value = r.id
  try {
    await runnersApi.absorb(spaceId, r.id)
    await router.push(`/spaces/${spaceId}`)
  } catch (e) {
    actionError.value = (e as Error).message
    await load()
  } finally {
    busy.value = ''
  }
}

const short = (id: string) => id.slice(0, 8) + '…' + id.slice(-4)
const remote = (r: RunnerProcessView) => r.repo?.remotes.find((x) => x.name === 'origin')?.url ?? r.repo?.remotes[0]?.url
</script>

<template>
  <h1>Runners sin asignar</h1>
  <p class="muted">
    Runners conectados cuyo repositorio no es el <b>source</b> de ningún cuaderno. Siguen visibles pero no cogen trabajo
    hasta que se absorben en un cuaderno sin fuentes: su remote pasa a ser el repositorio <b>source</b> del cuaderno y,
    desde entonces, cualquier runner de ese repositorio se asigna solo. También: <code>runner attach &lt;cuaderno&gt;</code>.
  </p>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <div v-if="actionError" class="alert bad">{{ actionError }}</div>
  <p v-if="list && !list.runners.length" class="muted">No hay runners sin asignar.</p>
  <div v-if="list && list.runners.length" class="card table-wrap" style="padding: 0">
    <table>
      <thead>
        <tr><th>Runner</th><th>Repositorio</th><th class="hide-sm">Copia de trabajo</th><th>Último latido</th><th>Absorber en</th></tr>
      </thead>
      <tbody>
        <tr v-for="r in list.runners" :key="r.id">
          <td>
            <div class="mono small" :title="r.id">{{ short(r.id) }}</div>
            <div class="small muted">instancia <span class="mono" :title="r.instance_id">{{ short(r.instance_id) }}</span><span v-if="r.role"> · {{ r.role }}</span></div>
          </td>
          <td class="small">
            <template v-if="r.repo?.key"><b>{{ r.repo.key }}</b><div class="mono muted">{{ remote(r) }}</div></template>
            <span v-else class="muted">sin remote (solo se vincula la instancia)</span>
            <div v-if="r.branch" class="muted">{{ r.branch }} <span class="mono">{{ shortSha(r.commit) }}</span></div>
          </td>
          <td class="small hide-sm"><span class="mono">{{ r.root_path }}</span><div class="muted">{{ r.hostname }}</div></td>
          <td class="small muted nowrap">{{ since(r.last_heartbeat_at) }}</td>
          <td>
            <form class="row" @submit.prevent="absorb(r)">
              <select v-model="target[r.id]" required>
                <option value="" disabled>Cuaderno sin fuentes…</option>
                <option v-for="p in list.absorbable_projects ?? []" :key="p.id" :value="p.id">{{ p.name }}</option>
              </select>
              <button class="primary small" :disabled="!target[r.id] || busy === r.id">Absorber</button>
            </form>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
  <p v-if="list && list.runners.length && !(list.absorbable_projects ?? []).length" class="muted small">
    No hay cuadernos sin repositorio <b>source</b>: <router-link to="/spaces/new">crea uno</router-link> para absorber un runner.
  </p>
</template>
