<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api'
import MarkdownEditor from '../components/MarkdownEditor.vue'
import { blockedReason, saveStory, stateOf, type StoryWriteState } from '../storyWrite'
import { useSpaces } from '../stores/spaces'

const props = defineProps<{ id?: string }>()
const router = useRouter()
const route = useRoute()
const spaces = useSpaces()

const title = ref('')
const body = ref('')
const loading = ref(!!props.id)
const busy = ref(false)
const error = ref('')
const blocked = ref('')
// What the server has: kept across attempts so a retry reuses the same story.
const state = reactive<StoryWriteState>({ storyId: props.id })

// The notebook comes from ?space= or, failing that, the active one.
const spaceId = computed(() => (typeof route.query.space === 'string' && route.query.space) || spaces.activeId || undefined)

// The component is reused when the route changes between stories or between
// new and edit: everything is reset and reloaded for the current id.
let gen = 0
async function load() {
  const my = ++gen
  const id = props.id
  title.value = ''
  body.value = ''
  error.value = ''
  blocked.value = ''
  busy.value = false
  Object.assign(state, { storyId: id, title: undefined, body: undefined })
  loading.value = !!id
  if (!id) return
  try {
    const s = await api.story(id)
    const chat = await api.chat(id).catch(() => null)
    if (my !== gen) return
    const current = s.versions.find((v) => v.version === s.current_version) ?? s.versions.at(-1)
    title.value = s.title
    body.value = current?.body_md ?? ''
    Object.assign(state, stateOf({ id: s.id, title: s.title, body: body.value }))
    blocked.value = blockedReason({ status: s.status, readOnly: chat?.read_only, busy: chat?.busy, activeElaboration: s.active_run?.kind === 'elaborate' })
  } catch (e) {
    if (my !== gen) return
    error.value = (e as Error).message
    blocked.value = 'No se pudo cargar la historia.'
  } finally {
    if (my === gen) loading.value = false
  }
}
watch(() => props.id, load, { immediate: true })

const canSave = computed(() => !busy.value && !loading.value && !blocked.value && !!body.value.trim())

async function save(next: 'story' | 'elaborate') {
  busy.value = true
  error.value = ''
  try {
    const id = await saveStory(
      state,
      {
        createStory: (req) => api.createStory(req),
        updateStory: (sid, req) => api.updateStory(sid, req),
        addVersion: (sid, text) => api.addVersion(sid, text),
      },
      { title: title.value, body: body.value, spaceId: spaceId.value },
    )
    router.push(next === 'story' ? `/stories/${id}` : { path: `/stories/${id}/elaborate`, query: { setup: '1' } })
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <h1>{{ props.id ? 'Editar historia' : 'Nueva historia' }}</h1>
  <p v-if="loading" class="muted">Cargando…</p>
  <form v-else class="stack" @submit.prevent="save('story')">
    <div v-if="blocked" class="alert warn small">
      {{ blocked }}
      <router-link v-if="props.id" :to="`/stories/${props.id}/elaborate`">Abrir la elaboración</router-link>
    </div>
    <fieldset class="card stack" :disabled="!!blocked">
      <label class="field">Título (opcional: si falta, la primera línea)
        <input v-model="title" maxlength="200" placeholder="p. ej. Exportar informes a CSV" />
      </label>
      <MarkdownEditor v-model="body" :rows="18" placeholder="# Historia&#10;&#10;Qué quieres conseguir, contexto, restricciones, lo que ya sabes…" />
    </fieldset>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <div class="row">
      <button class="primary" :disabled="!canSave">Guardar</button>
      <button type="button" :disabled="!canSave" @click="save('elaborate')">Elaborar con IA</button>
      <router-link :to="props.id ? `/stories/${props.id}` : '/'" class="muted">Cancelar</router-link>
    </div>
  </form>
</template>
