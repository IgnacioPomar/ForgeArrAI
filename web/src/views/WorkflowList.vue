<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { workflowsApi } from '../api'
import { policyLabel, since } from '../format'
import { layoutOf, definitionToGraph, SEED_DEFINITION } from '../workflows/graph'
import { useSpaces } from '../stores/spaces'
import type { WorkflowView } from '../types'

// Flows: the global ones and those of the notebooks. A notebook (and its
// children) run their default flow unless a story picks another one.
const router = useRouter()
const spaces = useSpaces()
const list = ref<WorkflowView[] | null>(null)
const scope = ref<'all' | 'active'>('all')
const error = ref('')
const name = ref('')
const createIn = ref<'global' | 'active'>('global')
const busy = ref(false)

async function load() {
  try {
    list.value = await workflowsApi.list(scope.value === 'active' ? spaces.activeId : '')
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
onMounted(load)
watch([scope, () => spaces.activeId], load)

const sorted = computed(() =>
  [...(list.value ?? [])].sort((a, b) => Number(b.global_default) - Number(a.global_default) || a.name.localeCompare(b.name)),
)

// A new flow starts from the seed: implement, unit tests that send their
// failures back to the same session, and integration.
async function create() {
  busy.value = true
  try {
    const graph = definitionToGraph(SEED_DEFINITION)
    const d = await workflowsApi.create({
      name: name.value.trim(),
      space_id: createIn.value === 'active' ? spaces.activeId : null,
      definition: SEED_DEFINITION,
      layout: layoutOf(graph.nodes),
    })
    await router.push(`/workflows/${d.id}`)
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

async function makeDefault(f: WorkflowView) {
  try {
    await workflowsApi.makeDefault(f.id)
    await load()
  } catch (e) {
    error.value = (e as Error).message
  }
}
</script>

<template>
  <div class="row spread" style="margin-bottom: 16px">
    <h1>Workflows</h1>
    <label class="field">Mostrar
      <select v-model="scope">
        <option value="all">Todos</option>
        <option value="active">Los que puede usar {{ spaces.active?.name ?? 'el cuaderno activo' }}</option>
      </select>
    </label>
  </div>
  <p class="muted">
    Un workflow define, sin LLM orquestador, qué pasos se ejecutan por cada task (agentes con prompt versionado,
    herramientas deterministas, puertas humanas) y en la fase final. Cada historia usa el suyo, el de su cuaderno más cercano
    o el global por defecto.
  </p>
  <div v-if="error" class="alert bad">{{ error }}</div>

  <div class="card table-wrap" style="margin-bottom: 16px">
    <p v-if="!list" class="muted">Cargando…</p>
    <p v-else-if="!list.length" class="muted">No hay workflows.</p>
    <table v-else>
      <thead>
        <tr><th>Nombre</th><th>Ámbito</th><th>Publicada</th><th>Perfil</th><th>Actualizado</th><th></th></tr>
      </thead>
      <tbody>
        <tr v-for="f in sorted" :key="f.id" class="clickable" @click="router.push(`/workflows/${f.id}`)">
          <td>
            <b>{{ f.name }}</b>
            <span v-if="f.global_default" class="badge accent" style="margin-left: 6px">por defecto</span>
          </td>
          <td>
            <router-link v-if="f.space_id" :to="`/spaces/${f.space_id}`" @click.stop>cuaderno</router-link>
            <span v-else class="muted">global</span>
          </td>
          <td>
            <span v-if="f.published_version">v{{ f.published_version }}</span>
            <span v-else class="muted">—</span>
            <span v-if="f.has_draft" class="badge warn" style="margin-left: 6px">borrador</span>
          </td>
          <td>
            <span v-if="!f.published_version" class="muted">—</span>
            <span v-else-if="f.policy === 'legacy'" class="badge bad" title="Workflow v2: las ejecuciones de la historia nuevas no pueden usarlo. Duplíquelo como borrador y publique una v3.">v2 no ejecutable</span>
            <span v-else-if="f.policy === 'untested' || !f.has_tests" class="badge bad">entrega sin pruebas</span>
            <span v-else class="badge ok">{{ policyLabel[f.policy ?? ''] ?? f.policy ?? 'con pruebas' }}</span>
          </td>
          <td class="small muted nowrap">{{ since(f.updated_at) }}</td>
          <td>
            <button
              v-if="!f.space_id && !f.global_default && f.published_version"
              class="small"
              @click.stop="makeDefault(f)"
            >Hacer global por defecto</button>
          </td>
        </tr>
      </tbody>
    </table>
  </div>

  <form class="card row" @submit.prevent="create">
    <label class="field grow">Nuevo workflow
      <input v-model="name" placeholder="Nombre (p. ej. Go con adversario)" />
    </label>
    <label class="field">Ámbito
      <select v-model="createIn">
        <option value="global">Global</option>
        <option value="active">{{ spaces.active?.name ?? 'Cuaderno activo' }}</option>
      </select>
    </label>
    <button class="primary" :disabled="!name.trim() || busy">Crear</button>
  </form>
</template>
