<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api, spacesApi } from '../api'
import SpaceBreadcrumb from '../components/SpaceBreadcrumb.vue'
import RunnersPanel from '../components/RunnersPanel.vue'
import StatusBadge from '../components/StatusBadge.vue'
import { since } from '../format'
import { PERSONAL_ID, roleLabels, statusLabels, typeIcons, useSpaces } from '../stores/spaces'
import type { IdeaSummary, SpaceDetail, SpaceRepositoryView, TagView } from '../types'

const props = defineProps<{ id: string }>()
const router = useRouter()
const spaces = useSpaces()

const space = ref<SpaceDetail | null>(null)
const error = ref('')
const actionError = ref('')
const notice = ref<string[]>([])
const tab = ref<'work' | 'children' | 'repos' | 'runners' | 'data'>('work')

async function load() {
  try {
    await spaces.loadMeta()
    space.value = await spacesApi.get(props.id)
    error.value = ''
    resetForm()
    await loadIdeas()
  } catch (e) {
    error.value = (e as Error).message
  }
}
watch(() => props.id, () => {
  notice.value = []
  actionError.value = ''
  load()
}, { immediate: true })

async function act(fn: () => Promise<unknown>) {
  actionError.value = ''
  try {
    await fn()
  } catch (e) {
    actionError.value = (e as Error).message
  }
}

// --- work ---------------------------------------------------------------
const ideas = ref<IdeaSummary[] | null>(null)
const includeDescendants = ref(false)
const showArchived = ref(false)
async function loadIdeas() {
  ideas.value = await api.ideas(false, props.id, includeDescendants.value, showArchived.value)
}
watch([includeDescendants, showArchived],() => act(loadIdeas))

function onIdeaDragStart(e: DragEvent, i: IdeaSummary) {
  e.dataTransfer?.setData('application/x-forgearr-idea', i.id)
  e.dataTransfer?.setData('text/plain', i.title)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}
// The sidebar fires this once an idea has been dropped on a notebook.
const reloadIdeas = () => loadIdeas().catch(() => {})
onMounted(() => window.addEventListener('forgearr:idea-moved', reloadIdeas))
onUnmounted(() => window.removeEventListener('forgearr:idea-moved', reloadIdeas))

// --- tags ---------------------------------------------------------------
const tagInput = ref('')
const tagOptions = ref<TagView[]>([])
watch(tagInput, async (q) => {
  tagOptions.value = await spacesApi.tags(q.trim()).catch(() => [])
})
async function addTag() {
  const name = tagInput.value.trim()
  if (!name || !space.value) return
  await act(async () => {
    const existing = (await spacesApi.tags(name)).find((t) => t.name.toLowerCase() === name.toLowerCase())
    const tag = existing ?? (await spacesApi.createTag(name))
    await spacesApi.assignTag(props.id, tag.id)
    tagInput.value = ''
    await load()
  })
}
const removeTag = (t: TagView) => act(async () => {
  await spacesApi.unassignTag(props.id, t.id)
  await load()
})

// --- repositories -------------------------------------------------------
const roles = computed(() => spaces.meta?.repository_roles ?? [])
const byRole = computed(() => {
  const out: Record<string, SpaceRepositoryView[]> = {}
  for (const r of space.value?.repositories ?? []) (out[r.role] ??= []).push(r)
  return out
})
const usedRoles = computed(() => (space.value?.repositories ?? []).filter((r) => r.is_primary).map((r) => r.role))
const repo = ref({ role: 'source', url: '', default_branch: '', label: '' })
const addRepo = () => act(async () => {
  await spacesApi.addRepository(props.id, {
    role: repo.value.role, url: repo.value.url.trim(), default_branch: repo.value.default_branch.trim() || undefined, label: repo.value.label.trim() || undefined,
  })
  repo.value = { role: repo.value.role, url: '', default_branch: '', label: '' }
  await load()
  await spaces.refresh()
})
const makePrimary = (r: SpaceRepositoryView) => act(async () => {
  await spacesApi.updateRepository(props.id, r.id, { is_primary: true })
  await load()
})
const removeRepo = (r: SpaceRepositoryView) => act(async () => {
  if (!confirm(`¿Quitar ${r.url} del cuaderno?`)) return
  await spacesApi.removeRepository(props.id, r.id)
  await load()
  await spaces.refresh()
})
const copyFromParent = () => act(async () => {
  await spacesApi.copyParentRepositories(props.id)
  await load()
  await spaces.refresh()
})

// --- data ---------------------------------------------------------------
const form = ref({ name: '', slug: '', type: '', status: '', description: '', color: '', icon: '' })
function resetForm() {
  const s = space.value
  if (!s) return
  form.value = { name: s.name, slug: s.slug, type: s.type, status: s.status, description: s.description ?? '', color: s.color ?? '', icon: s.icon ?? '' }
}
const save = () => act(async () => {
  const d = await spacesApi.update(props.id, { ...form.value })
  notice.value = d.warnings ?? []
  await load()
  await spaces.refresh()
  await spaces.loadActivePath()
})
const cascade = ref(false)
const archive = () => act(async () => {
  await spacesApi.archive(props.id, cascade.value)
  await load()
  await spaces.refresh()
})
const unarchive = () => act(async () => {
  await spacesApi.unarchive(props.id)
  await load()
  await spaces.refresh()
})
const remove = () => act(async () => {
  if (!confirm(`¿Borrar el cuaderno ${space.value?.name}? Solo se puede si no tiene hijos ni trabajo.`)) return
  const parent = space.value?.parent_id
  await spacesApi.remove(props.id)
  if (spaces.activeId === props.id) await spaces.setActive(parent ?? PERSONAL_ID)
  await spaces.refresh()
  router.push(parent ? `/spaces/${parent}` : '/spaces')
})

const path = computed(() => (space.value ? [...space.value.ancestors, { id: space.value.id, type: space.value.type, name: space.value.name, slug: space.value.slug }] : []))
const isActive = computed(() => spaces.activeId === props.id)
</script>

<template>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <template v-if="space">
    <SpaceBreadcrumb :path="path" />
    <div class="row spread" style="margin: 6px 0 12px">
      <h1 style="margin: 0">{{ space.icon || typeIcons[space.type] }} {{ space.name }}</h1>
      <div class="row">
        <span class="badge accent">{{ spaces.typeLabel(space.type) }}</span>
        <span class="badge" :class="{ warn: space.status === 'paused', bad: space.status === 'archived', ok: space.status === 'active' }">{{ statusLabels[space.status] }}</span>
        <button v-if="!isActive" class="small" @click="spaces.setActive(space.id)">Usar como cuaderno activo</button>
        <span v-else class="badge ok">Cuaderno activo</span>
      </div>
    </div>
    <p v-if="space.description" class="muted">{{ space.description }}</p>

    <div class="row small" style="margin-bottom: 12px">
      <span class="muted">Etiquetas:</span>
      <span v-for="t in space.tags" :key="t.id" class="badge tag" :style="t.color ? { background: t.color, color: '#fff' } : {}">
        {{ t.name }} <button class="link small" :aria-label="`Quitar ${t.name}`" @click="removeTag(t)">×</button>
      </span>
      <form class="row" @submit.prevent="addTag">
        <input v-model="tagInput" list="tag-options" placeholder="añadir etiqueta" class="small" style="width: 160px" />
        <datalist id="tag-options"><option v-for="t in tagOptions" :key="t.id" :value="t.name" /></datalist>
      </form>
    </div>

    <div v-if="!space.has_primary_source" class="alert warn" style="margin-bottom: 12px">
      Este cuaderno no tiene repositorio <b>source</b> principal: las tareas que necesitan código fallarán.
      Los repositorios no se heredan del cuaderno padre.
      <button v-if="space.parent_id" class="small" @click="copyFromParent">Copiar repositorios del padre</button>
      <button class="small" @click="tab = 'repos'">Añadir repositorio</button>
    </div>
    <div v-for="(w, i) in notice" :key="i" class="alert warn small" style="margin-bottom: 8px">{{ w }}</div>
    <div v-if="actionError" class="alert bad" style="margin-bottom: 8px">{{ actionError }}</div>

    <div class="tabs">
      <button :class="{ active: tab === 'work' }" @click="tab = 'work'">Trabajo</button>
      <button :class="{ active: tab === 'children' }" @click="tab = 'children'">Subcuadernos ({{ space.child_count }})</button>
      <button :class="{ active: tab === 'repos' }" @click="tab = 'repos'">Repositorios ({{ space.repositories.length }})</button>
      <button :class="{ active: tab === 'runners' }" @click="tab = 'runners'">Runners</button>
      <button :class="{ active: tab === 'data' }" @click="tab = 'data'">Datos</button>
    </div>

    <section v-if="tab === 'work'">
      <div class="row spread" style="margin-bottom: 8px">
        <label class="small muted"><input v-model="includeDescendants" type="checkbox" /> Incluir subcuadernos</label>
        <label class="small muted"><input v-model="showArchived" type="checkbox" /> Mostrar archivadas</label>
        <router-link :to="`/ideas/new?space=${space.id}`" class="button primary">Nueva idea aquí</router-link>
      </div>
      <div v-if="ideas && ideas.length" class="card table-wrap" style="padding: 0">
        <table>
          <thead><tr><th>Idea</th><th>Estado</th><th>Actualizada</th></tr></thead>
          <tbody>
            <tr v-for="i in ideas" :key="i.id" class="clickable" draggable="true" title="Arrastra a un cuaderno para moverla" @dragstart="onIdeaDragStart($event, i)" @click="router.push(`/ideas/${i.id}`)">
              <td><router-link :to="`/ideas/${i.id}`" draggable="false" @click.stop>{{ i.title }}</router-link></td>
              <td><StatusBadge :status="i.status" /> <span v-if="i.archived" class="badge">Archivada</span></td>
              <td class="small muted nowrap">{{ since(i.updated_at) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else-if="ideas" class="muted">No hay ideas en este cuaderno{{ includeDescendants ? ' ni en sus subcuadernos' : '' }}.</p>
    </section>

    <section v-if="tab === 'children'">
      <div class="row spread" style="margin-bottom: 8px">
        <span class="small muted">Arrastra cuadernos en el árbol lateral para moverlos.</span>
        <router-link :to="`/spaces/new?parent=${space.id}`" class="button primary">Nuevo subcuaderno</router-link>
      </div>
      <div v-if="space.children.length" class="card table-wrap" style="padding: 0">
        <table>
          <thead><tr><th>Cuaderno</th><th>Tipo</th><th>Estado</th><th class="hide-sm">Subcuadernos</th></tr></thead>
          <tbody>
            <tr v-for="c in space.children" :key="c.id" class="clickable" @click="router.push(`/spaces/${c.id}`)">
              <td>{{ c.icon || typeIcons[c.type] }} <router-link :to="`/spaces/${c.id}`" @click.stop>{{ c.name }}</router-link>
                <span v-if="!c.has_primary_source" class="small muted"> · sin source</span></td>
              <td>{{ spaces.typeLabel(c.type) }}</td>
              <td>{{ statusLabels[c.status] }}</td>
              <td class="hide-sm">{{ c.child_count }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="muted">Sin subcuadernos.</p>
    </section>

    <section v-if="tab === 'repos'" class="stack">
      <div v-for="role in roles" :key="role">
        <template v-if="byRole[role]">
          <h3>{{ roleLabels[role] ?? role }}</h3>
          <div class="card" style="padding: 0">
            <table>
              <tbody>
                <tr v-for="r in byRole[role]" :key="r.id">
                  <td class="mono small">{{ r.url }}<div v-if="r.label" class="muted">{{ r.label }}</div></td>
                  <td class="small nowrap">rama {{ r.default_branch }}</td>
                  <td class="nowrap">
                    <span v-if="r.is_primary" class="badge ok">principal</span>
                    <button v-else class="small" @click="makePrimary(r)">Hacer principal</button>
                    <button class="small danger" @click="removeRepo(r)">Quitar</button>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
      </div>
      <form class="card stack" @submit.prevent="addRepo">
        <h3>Añadir repositorio</h3>
        <p class="small muted">URL git por https o ssh (también <code>usuario@host:ruta</code> y <code>file://</code>). Sin credenciales en la URL: van en el almacén de secretos. El primero de cada rol queda como principal.</p>
        <div class="grid">
          <label class="field">Rol
            <select v-model="repo.role"><option v-for="r in roles" :key="r" :value="r">{{ roleLabels[r] ?? r }}</option></select>
          </label>
          <label class="field">URL
            <input v-model="repo.url" required placeholder="https://git.example.com/org/repo.git" />
          </label>
          <label class="field">Rama por defecto
            <input v-model="repo.default_branch" placeholder="main" />
          </label>
          <label class="field">Etiqueta (opcional)
            <input v-model="repo.label" placeholder="p. ej. legacy" />
          </label>
        </div>
        <div class="row">
          <button class="primary" :disabled="!repo.url.trim()">Añadir</button>
          <button v-if="space.parent_id" type="button" @click="copyFromParent">Copiar repositorios del padre</button>
        </div>
      </form>
    </section>

    <section v-if="tab === 'runners'">
      <RunnersPanel :space-id="space.id" :roles="roles" :used-roles="usedRoles" @adopted="load" />
    </section>

    <section v-if="tab === 'data'" class="stack">
      <form class="card stack" @submit.prevent="save">
        <div class="grid">
          <label class="field">Nombre <input v-model="form.name" required maxlength="200" /></label>
          <label class="field">Slug <input v-model="form.slug" /></label>
          <label class="field">Tipo
            <select v-model="form.type"><option v-for="t in spaces.types" :key="t.value" :value="t.value">{{ t.label }}</option></select>
          </label>
          <label class="field">Estado
            <select v-model="form.status"><option v-for="(l, s) in statusLabels" :key="s" :value="s">{{ l }}</option></select>
          </label>
          <label class="field">Color <input v-model="form.color" placeholder="#2f5bd3" /></label>
          <label class="field">Icono <input v-model="form.icon" placeholder="emoji" /></label>
        </div>
        <label class="field">Descripción <textarea v-model="form.description" rows="3" /></label>
        <div class="row"><button class="primary">Guardar</button><button type="button" @click="resetForm">Descartar cambios</button></div>
      </form>
      <div class="card stack">
        <h3>Archivar o borrar</h3>
        <div v-if="space.status !== 'archived'" class="row">
          <button @click="archive">Archivar</button>
          <label class="small"><input v-model="cascade" type="checkbox" /> también todos los subcuadernos</label>
        </div>
        <div v-else class="row"><button @click="unarchive">Desarchivar</button></div>
        <div class="row">
          <button class="danger" @click="remove">Borrar</button>
          <span class="small muted">Solo cuadernos sin subcuadernos ni trabajo; si no, archívalo.</span>
        </div>
      </div>
    </section>
  </template>
  <p v-else-if="!error" class="muted">Cargando…</p>
</template>

<style scoped>
.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; }
.tag { display: inline-flex; align-items: center; gap: 4px; }
</style>
