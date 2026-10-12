<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { spacesApi } from '../api'
import { statusLabels, typeIcons, useSpaces } from '../stores/spaces'
import type { SpaceView, TagView } from '../types'

// Notebooks filtered by type, status and tag, under the active notebook or
// across all of them.
const router = useRouter()
const spaces = useSpaces()
const type = ref('')
const status = ref('')
const tag = ref('')
const scope = ref<'active' | 'all'>('active')
const includeDescendants = ref(true)
const list = ref<SpaceView[] | null>(null)
const tags = ref<TagView[]>([])
const error = ref('')

async function load() {
  try {
    await spaces.loadMeta()
    list.value = await spacesApi.list({
      parent_id: scope.value === 'active' ? spaces.activeId : undefined,
      type: type.value || undefined,
      status: status.value || undefined,
      tag: tag.value || undefined,
      include_descendants: includeDescendants.value,
    })
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
onMounted(async () => {
  tags.value = await spacesApi.tags('', 500).catch(() => [])
  await load()
})
watch([type, status, tag, scope, includeDescendants, () => spaces.activeId], load)
</script>

<template>
  <div class="row spread" style="margin-bottom: 16px">
    <h1>Cuadernos</h1>
    <router-link to="/spaces/new" class="button primary">Nuevo cuaderno en la raíz</router-link>
  </div>
  <div class="card row" style="margin-bottom: 16px">
    <label class="field">Dónde
      <select v-model="scope">
        <option value="active">Dentro de {{ spaces.active?.name ?? 'el cuaderno activo' }}</option>
        <option value="all">En todos (desde la raíz)</option>
      </select>
    </label>
    <label class="field">Tipo
      <select v-model="type"><option value="">Todos</option><option v-for="t in spaces.types" :key="t.value" :value="t.value">{{ t.label }}</option></select>
    </label>
    <label class="field">Estado
      <select v-model="status"><option value="">Todos</option><option v-for="(l, s) in statusLabels" :key="s" :value="s">{{ l }}</option></select>
    </label>
    <label class="field">Etiqueta
      <select v-model="tag"><option value="">Todas</option><option v-for="t in tags" :key="t.id" :value="t.id">{{ t.name }}</option></select>
    </label>
    <label class="small muted"><input v-model="includeDescendants" type="checkbox" /> Incluir subcuadernos</label>
  </div>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <div v-if="list && list.length" class="card table-wrap" style="padding: 0">
    <table>
      <thead><tr><th>Cuaderno</th><th>Tipo</th><th>Estado</th><th class="hide-sm">Etiquetas</th><th class="hide-sm">Source</th></tr></thead>
      <tbody>
        <tr v-for="s in list" :key="s.id" class="clickable" @click="router.push(`/spaces/${s.id}`)">
          <td :style="{ paddingLeft: `${10 + (s.depth ?? 0) * 14}px` }">{{ s.icon || typeIcons[s.type] }} <router-link :to="`/spaces/${s.id}`" @click.stop>{{ s.name }}</router-link></td>
          <td>{{ spaces.typeLabel(s.type) }}</td>
          <td>{{ statusLabels[s.status] }}</td>
          <td class="hide-sm"><span v-for="t in s.tags" :key="t.id" class="badge" style="margin-right: 4px">{{ t.name }}</span></td>
          <td class="hide-sm">{{ s.has_primary_source ? '✓' : '—' }}</td>
        </tr>
      </tbody>
    </table>
  </div>
  <p v-else-if="list" class="muted">Ningún cuaderno cumple los filtros.</p>
</template>
