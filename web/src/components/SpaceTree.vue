<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api'
import { useSpaces } from '../stores/spaces'
import type { SpaceView } from '../types'
import SpaceNode from './SpaceNode.vue'

const spaces = useSpaces()
const router = useRouter()
const error = ref('')
const rootOver = ref(false)

onMounted(async () => {
  try {
    await spaces.loadMeta()
    await spaces.loadRoots()
    await spaces.loadActivePath()
    await spaces.reveal(spaces.activeId)
  } catch (e) {
    error.value = (e as Error).message
  }
})

async function move(id: string, parent: SpaceView | null) {
  error.value = ''
  try {
    await spaces.move(id, parent?.id ?? null)
  } catch (e) {
    error.value = (e as Error).message
  }
}

async function moveStory(id: string, space: SpaceView) {
  error.value = ''
  try {
    await api.updateStory(id, { space_id: space.id })
    window.dispatchEvent(new CustomEvent('forgearr:story-moved'))
  } catch (e) {
    error.value = (e as Error).message
  }
}

function onRootDrop(e: DragEvent) {
  rootOver.value = false
  const id = e.dataTransfer?.getData('application/x-forgearr-space')
  if (id) move(id, null)
}

async function toggleArchived() {
  spaces.showArchived = !spaces.showArchived
  await spaces.refresh()
}
</script>

<template>
  <nav class="tree">
    <div class="row spread head">
      <router-link to="/spaces" class="title">Cuadernos</router-link>
      <button class="link small" title="Nuevo cuaderno en la raíz" @click="router.push('/spaces/new')">+ nuevo</button>
    </div>
    <div v-if="error" class="alert bad small">{{ error }}</div>
    <div v-for="(w, i) in spaces.warnings" :key="i" class="alert warn small">
      {{ w }} <button class="link small" @click="spaces.warnings = []">Entendido</button>
    </div>
    <ul v-if="spaces.roots">
      <SpaceNode v-for="s in spaces.roots" :key="s.id" :space="s" :depth="0" @drop="move" @drop-story="moveStory" />
    </ul>
    <p v-else class="muted small">Cargando…</p>
    <div
      class="rootzone small muted"
      :class="{ over: rootOver }"
      @dragover.prevent="rootOver = true"
      @dragleave="rootOver = false"
      @drop.prevent="onRootDrop"
    >
      Suelta aquí para mover a la raíz
    </div>
    <label class="small muted"><input type="checkbox" :checked="spaces.showArchived" @change="toggleArchived" /> Mostrar archivados</label>
  </nav>
</template>

<style scoped>
.tree { font-size: 13.5px; }
.tree ul { list-style: none; margin: 0; padding: 0; }
.head { margin-bottom: 6px; }
.title { font-weight: 700; color: var(--text); }
.alert { margin-bottom: 6px; }
.rootzone { border: 1px dashed var(--border); border-radius: 6px; padding: 6px; margin: 10px 0 6px; text-align: center; }
.rootzone.over { border-color: var(--accent); color: var(--accent); }
</style>
