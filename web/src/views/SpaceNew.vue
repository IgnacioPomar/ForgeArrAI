<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { spacesApi } from '../api'
import SpaceBreadcrumb from '../components/SpaceBreadcrumb.vue'
import { useSpaces } from '../stores/spaces'
import type { SpaceRef } from '../types'

const route = useRoute()
const router = useRouter()
const spaces = useSpaces()

const parentId = ref<string | null>((route.query.parent as string) || null)
const parentPath = ref<SpaceRef[]>([])
const type = ref('project')
const name = ref('')
const description = ref('')
const busy = ref(false)
const error = ref('')

const parentType = computed(() => parentPath.value[parentPath.value.length - 1]?.type ?? null)
const warning = computed(() =>
  spaces.fits(type.value, parentType.value)
    ? ''
    : `Un cuaderno de tipo ${spaces.typeLabel(type.value)} no suele ir ${parentType.value ? `en un cuaderno de tipo ${spaces.typeLabel(parentType.value)}` : 'en la raíz'}. Se puede crear igualmente.`,
)

onMounted(async () => {
  await spaces.loadMeta()
  if (parentId.value) parentPath.value = await spacesApi.ancestors(parentId.value)
  // Suggest the first type that fits under the parent.
  const fit = spaces.types.find((t) => !t.any_parent && spaces.fits(t.value, parentType.value))
  if (fit && parentId.value) type.value = fit.value
  if (!parentId.value) type.value = 'company'
})

async function submit() {
  busy.value = true
  error.value = ''
  try {
    const d = await spacesApi.create({ parent_id: parentId.value, type: type.value, name: name.value, description: description.value || undefined })
    spaces.warnings = d.warnings ?? []
    if (parentId.value) {
      spaces.expanded[parentId.value] = true
      await spaces.loadChildren(parentId.value)
    }
    await spaces.refresh()
    await spaces.setActive(d.id)
    router.push(`/spaces/${d.id}`)
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <h1>Nuevo cuaderno</h1>
  <form class="card stack" @submit.prevent="submit">
    <div class="small muted">
      Dentro de:
      <SpaceBreadcrumb v-if="parentPath.length" :path="parentPath" />
      <span v-else>la raíz</span>
    </div>
    <label class="field">Nombre
      <input v-model="name" maxlength="200" required placeholder="p. ej. Empresa X" />
    </label>
    <label class="field">Tipo
      <select v-model="type">
        <option v-for="t in spaces.types" :key="t.value" :value="t.value">{{ t.label }} — {{ t.description }}</option>
      </select>
    </label>
    <div v-if="warning" class="alert warn small">{{ warning }}</div>
    <label class="field">Descripción (opcional)
      <textarea v-model="description" rows="3" />
    </label>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <div class="row">
      <button class="primary" :disabled="busy || !name.trim()">Crear cuaderno</button>
      <router-link :to="parentId ? `/spaces/${parentId}` : '/spaces'" class="muted">Cancelar</router-link>
    </div>
  </form>
</template>
