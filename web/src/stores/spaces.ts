import { defineStore } from 'pinia'
import { computed, reactive, ref } from 'vue'
import { spacesApi } from '../api'
import type { SpaceRef, SpaceTypeInfo, SpaceTypesMeta, SpaceView } from '../types'

const ACTIVE_KEY = 'forgearrai.activeSpace'
// Root notebook created by the migration (space.PersonalID).
export const PERSONAL_ID = '01900000-0000-7000-8000-000000000001'

export const typeIcons: Record<string, string> = {
  personal: '🏠',
  company: '🏢',
  client: '🤝',
  department: '🗂️',
  team: '👥',
  portfolio: '🧺',
  product: '📦',
  project: '🎯',
  service: '⚙️',
  library: '📚',
  documentation: '📖',
  research: '🔬',
  operations: '🛠️',
  sandbox: '🧪',
  other: '📁',
}

export const roleLabels: Record<string, string> = {
  source: 'Código (source)',
  docs: 'Documentación (docs)',
  specs: 'Especificaciones (specs)',
  infra: 'Infraestructura (infra)',
  design: 'Diseño (design)',
  other: 'Otro',
}

export const statusLabels: Record<string, string> = { active: 'Activo', paused: 'En pausa', archived: 'Archivado' }

function readActive(): string {
  try {
    return localStorage.getItem(ACTIVE_KEY) ?? ''
  } catch {
    return ''
  }
}

// The notebook tree, loaded one level at a time, and the active notebook,
// kept in this browser (there is a single user).
export const useSpaces = defineStore('spaces', () => {
  const meta = ref<SpaceTypesMeta | null>(null)
  const roots = ref<SpaceView[] | null>(null)
  const children = reactive<Record<string, SpaceView[]>>({})
  const expanded = reactive<Record<string, boolean>>({})
  const activeId = ref(readActive() || PERSONAL_ID)
  const activePath = ref<SpaceRef[]>([])
  const showArchived = ref(false)
  // Last nesting warnings, shown without blocking.
  const warnings = ref<string[]>([])

  const types = computed<SpaceTypeInfo[]>(() => meta.value?.types ?? [])
  const active = computed(() => activePath.value[activePath.value.length - 1] ?? null)

  function typeLabel(t: string) {
    return types.value.find((x) => x.value === t)?.label ?? t
  }

  // fits mirrors space.NestingWarning: whether child is a suggested type
  // under parentType (null: the top level).
  function fits(child: string, parentType: string | null) {
    const info = types.value.find((x) => x.value === child)
    if (!info) return true
    if (info.any_parent) return true
    return parentType === null ? info.root : info.suggested_parents.includes(parentType)
  }

  async function loadMeta() {
    if (!meta.value) meta.value = await spacesApi.meta()
  }

  const visible = (list: SpaceView[]) => (showArchived.value ? list : list.filter((s) => s.status !== 'archived'))

  async function loadRoots() {
    roots.value = visible(await spacesApi.list())
  }

  async function loadChildren(id: string) {
    children[id] = visible(await spacesApi.list({ parent_id: id }))
  }

  async function toggle(id: string) {
    expanded[id] = !expanded[id]
    if (expanded[id]) await loadChildren(id)
  }

  // refresh reloads the roots and every expanded level.
  async function refresh() {
    await loadRoots()
    await Promise.all(Object.keys(expanded).filter((id) => expanded[id]).map((id) => loadChildren(id).catch(() => delete expanded[id])))
  }

  async function setActive(id: string) {
    activeId.value = id
    try {
      localStorage.setItem(ACTIVE_KEY, id)
    } catch {
      // storage unavailable: active only for this page
    }
    await loadActivePath()
  }

  async function loadActivePath() {
    try {
      activePath.value = await spacesApi.ancestors(activeId.value)
    } catch {
      // The active notebook is gone: fall back to Personal.
      if (activeId.value !== PERSONAL_ID) await setActive(PERSONAL_ID)
    }
  }

  // reveal expands the ancestors of a notebook so it shows in the tree.
  async function reveal(id: string) {
    const path = await spacesApi.ancestors(id)
    for (const a of path.slice(0, -1)) {
      if (!expanded[a.id]) {
        expanded[a.id] = true
        await loadChildren(a.id)
      }
    }
  }

  async function move(id: string, parentId: string | null) {
    const d = await spacesApi.move(id, parentId)
    warnings.value = d.warnings ?? []
    await refresh()
    if (parentId) {
      expanded[parentId] = true
      await loadChildren(parentId)
    }
    if (id === activeId.value || activePath.value.some((a) => a.id === id)) await loadActivePath()
    return d
  }

  return {
    meta, roots, children, expanded, activeId, activePath, active, showArchived, warnings, types,
    typeLabel, fits, loadMeta, loadRoots, loadChildren, toggle, refresh, setActive, loadActivePath, reveal, move,
  }
})
