<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, spacesApi } from '../api'
import MarkdownEditor from '../components/MarkdownEditor.vue'
import { modelLabel } from '../format'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import { isLocked, runNewStory, type CreateAction, type NewStoryState } from '../newStory'
import { useSession } from '../stores/session'
import { typeIcons, useSpaces } from '../stores/spaces'
import type { RoundMode, SpaceView } from '../types'

const session = useSession()
const router = useRouter()
const route = useRoute()
const spaces = useSpaces()
const roundKey = useIdempotencyKey()
const cfg = session.config!

const title = ref('')
const body = ref('')
const spaceId = ref((route.query.space as string) || spaces.activeId)
const allSpaces = ref<SpaceView[]>([])
const selected = computed(() => allSpaces.value.find((s) => s.id === spaceId.value))
onMounted(async () => {
  allSpaces.value = await spacesApi.list({ include_descendants: true, status: 'active' }).catch(() => [])
  if (spaceId.value && !allSpaces.value.some((s) => s.id === spaceId.value)) {
    const d = await spacesApi.get(spaceId.value).catch(() => null)
    if (d) allSpaces.value.unshift(d)
  }
})
const repoPath = ref('')
const branch = ref('')
// Default to a model a runner can run now; fall back to the configured one.
const model = ref(cfg.plan_models_available.includes(cfg.default_model) ? cfg.default_model : (cfg.plan_models_available[0] ?? cfg.default_model))
const reviewModel = ref(cfg.review_models_available.includes(cfg.default_review_model) ? cfg.default_review_model : (cfg.review_models_available[0] ?? cfg.default_review_model))
const roundMode = ref<RoundMode>(cfg.default_round_mode)
const maxRounds = ref(cfg.default_max_rounds)
const busy = ref(false)
const error = ref('')

// The story this form has created, if any: a retry after a failed follow-up
// call reuses it instead of creating a second story.
const created = reactive<NewStoryState>({})
// Once the story exists its content is fixed: a retry only repeats the pending call.
const locked = computed(() => isLocked(created))
const retryLabel: Record<CreateAction, string> = { draft: 'Guardar borrador', elaborate: 'Desarrollar con IA', plan: 'Planificar ahora' }

async function create(action: CreateAction) {
  busy.value = true
  error.value = ''
  try {
    const id = await runNewStory(
      created,
      {
        createStory: (req) => api.createStory(req),
        startChat: (storyId) => api.startChat(storyId),
        startRound: async (storyId) => api.startRound(storyId, await roundKey.ensure()),
      },
      {
        title: title.value,
        body_md: body.value,
        space_id: spaceId.value || undefined,
        repo_path: repoPath.value || undefined,
        branch: branch.value || undefined,
        model: model.value,
        review_model: reviewModel.value,
        round_mode: roundMode.value,
        max_rounds: maxRounds.value,
      },
      action,
    )
    router.push(`/stories/${id}`)
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

</script>

<template>
  <h1>Nueva historia</h1>
  <form class="stack" @submit.prevent="create('draft')">
    <div v-if="locked" class="alert warn small">Historia creada: ya no se puede cambiar el texto. Solo queda pendiente «{{ retryLabel[created.action!] }}»: reinténtala con el botón de abajo.</div>
    <fieldset class="stack" :disabled="locked">
    <div class="card stack">
      <label class="field">Título (opcional: si falta, la primera línea)
        <input v-model="title" maxlength="200" placeholder="p. ej. Exportar informes a CSV" />
      </label>
      <MarkdownEditor v-model="body" :rows="18" placeholder="# Historia&#10;&#10;Qué quieres conseguir, contexto, restricciones, lo que ya sabes…" />
    </div>
    <div class="card stack">
      <h2>Cuaderno</h2>
      <label class="field">La historia pertenece a
        <select v-model="spaceId">
          <option v-for="s in allSpaces" :key="s.id" :value="s.id">{{ '\u00a0\u00a0'.repeat(s.depth ?? 0) }}{{ typeIcons[s.type] }} {{ s.name }}</option>
        </select>
      </label>
      <div v-if="selected && !selected.has_primary_source && !repoPath" class="alert warn small">
        El cuaderno {{ selected.name }} no tiene repositorio source principal: el planificador trabajará sin código y el plan se ejecutará
        sobre el repositorio del runner, salvo que lo añadas en el <router-link :to="`/spaces/`">cuaderno</router-link> o indiques una ruta abajo.
      </div>
    </div>
    <div class="card">
      <h2>Código</h2>
      <p class="small muted">Por defecto, el repositorio source principal del cuaderno y su rama por defecto, que el runner clona. Opcional: una ruta en el runner que lo sustituye. El planificador lee una copia de solo lectura fijada al commit de la rama al empezar.</p>
      <div class="grid">
        <label class="field">Repositorio (ruta absoluta en el runner)
          <input v-model="repoPath" placeholder="/workspaces/proyecto" />
        </label>
        <label class="field">Rama
          <input v-model="branch" placeholder="por defecto la del cuaderno (o HEAD)" />
        </label>
      </div>
    </div>
    <div class="card">
      <h2>Planificación</h2>
      <div class="grid">
        <label class="field">Modelo del planificador
          <select v-model="model"><option v-for="m in cfg.plan_models" :key="m" :value="m" :disabled="!cfg.plan_models_available.includes(m)">{{ m }}{{ cfg.plan_models_available.includes(m) ? '' : ' (sin runner)' }}</option></select>
        </label>
        <label class="field">Modo de ronda
          <select v-model="roundMode">
            <option value="resume">resume — continúa la sesión del proveedor</option>
            <option value="stateless">stateless — sesión nueva con todo el contexto</option>
          </select>
        </label>
        <label class="field">Límite de rondas
          <input v-model.number="maxRounds" type="number" min="1" max="50" />
        </label>
        <label class="field">Modelo del revisor (Codex)
          <select v-model="reviewModel"><option v-for="m in cfg.review_models" :key="m" :value="m" :disabled="!cfg.review_models_available.includes(m)">{{ modelLabel(m) }}{{ cfg.review_models_available.includes(m) ? '' : ' (sin runner)' }}</option></select>
        </label>
      </div>
    </div>
    </fieldset>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <div class="row">
      <button v-if="!locked" class="primary" :disabled="busy || !body.trim()">Guardar borrador</button>
      <button v-if="locked" type="button" class="primary" :disabled="busy" @click="create(created.action!)">Reintentar «{{ retryLabel[created.action!] }}»</button>
      <button v-if="!locked" type="button" :disabled="busy || !body.trim()" @click="create('elaborate')">Desarrollar con IA</button>
      <button v-if="!locked" type="button" :disabled="busy || !body.trim()" @click="create('plan')">Planificar ahora</button>
      <router-link to="/" class="muted">Cancelar</router-link>
    </div>
  </form>
</template>

<style scoped>
.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(240px, 1fr)); gap: 12px; }
</style>
