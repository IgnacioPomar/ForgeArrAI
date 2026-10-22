<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { workflowsApi } from '../api'
import DiffView from '../components/DiffView.vue'
import { since } from '../format'
import type { SkillDetail, SkillVersionView } from '../types'

const props = defineProps<{ skillKey: string }>()
const detail = ref<SkillDetail | null>(null)
const error = ref('')
const busy = ref(false)
const content = ref('')
const schema = ref('')
// Version shown read-only (published) or null for the editable draft.
const viewing = ref<number | null>(null)
const diffFrom = ref(0)
const diffTo = ref(0)
const preview = ref('')

const draft = computed(() => detail.value?.versions.find((v) => v.status === 'draft') ?? null)
const published = computed(() => (detail.value?.versions ?? []).filter((v) => v.status === 'published').sort((a, b) => b.version - a.version))
const shown = computed<SkillVersionView | null>(() =>
  viewing.value == null ? draft.value : (detail.value?.versions.find((v) => v.version === viewing.value) ?? null))
const readOnly = computed(() => viewing.value != null || !draft.value)

async function load() {
  try {
    detail.value = await workflowsApi.prompt(props.skillKey)
    const d = draft.value
    content.value = d?.content ?? published.value[0]?.content ?? ''
    schema.value = d?.output_schema ?? published.value[0]?.output_schema ?? ''
    diffTo.value = d?.version ?? published.value[0]?.version ?? 0
    diffFrom.value = published.value.find((v) => v.version !== diffTo.value)?.version ?? 0
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
onMounted(load)
watch(() => props.skillKey, load)

async function run(fn: () => Promise<unknown>) {
  busy.value = true
  try {
    await fn()
    await load()
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
const save = () => run(() => workflowsApi.saveSkillDraft(props.skillKey, content.value, schema.value || undefined))
const publish = () => run(async () => {
  await workflowsApi.saveSkillDraft(props.skillKey, content.value, schema.value || undefined)
  await workflowsApi.publishSkill(props.skillKey)
  viewing.value = null
})
const duplicate = (v: number) => run(async () => {
  await workflowsApi.duplicateSkill(props.skillKey, v)
  viewing.value = null
})
async function render() {
  const v = shown.value
  if (!v) return
  try {
    const r = await workflowsApi.renderSkill(props.skillKey, v.version, {})
    preview.value = r.text + (r.missing.length ? `\n\n— sin valor: ${r.missing.join(', ')}` : '')
  } catch (e) {
    error.value = (e as Error).message
  }
}
const varLabel = (x: string) => `{{${x}}}`
const textOf = (n: number) => detail.value?.versions.find((v) => v.version === n)?.content ?? ''
</script>

<template>
  <div class="row small"><router-link to="/skills">← Prompts</router-link></div>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <p v-if="!detail" class="muted">Cargando…</p>
  <template v-else>
    <h1>{{ detail.name }} <code class="small">{{ detail.key }}</code></h1>
    <p class="small muted">Rol: {{ detail.role }}</p>

    <div class="tabs">
      <button :class="{ active: viewing == null }" @click="viewing = null">Borrador{{ draft ? '' : ' (nuevo)' }}</button>
      <button v-for="v in published" :key="v.version" :class="{ active: viewing === v.version }" @click="viewing = v.version">
        v{{ v.version }}
      </button>
    </div>

    <div class="card stack">
      <template v-if="readOnly && shown">
        <p class="small muted">
          v{{ shown.version }} publicada {{ shown.published_at ? since(shown.published_at) : '' }} · <code>{{ shown.sha256.slice(0, 12) }}</code>
          — inmutable
        </p>
        <pre style="white-space: pre-wrap">{{ shown.content }}</pre>
        <div class="row">
          <button :disabled="busy" @click="duplicate(shown.version)">Duplicar como borrador</button>
          <button @click="render">Vista previa</button>
        </div>
      </template>
      <template v-else-if="viewing == null && !draft">
        <p class="muted">No hay borrador.</p>
        <button v-if="published[0]" :disabled="busy" @click="duplicate(published[0].version)">Crear borrador desde v{{ published[0].version }}</button>
      </template>
      <template v-else>
        <label class="field">Contenido
          <textarea v-model="content" rows="18" style="font-family: monospace" />
        </label>
        <label class="field">Esquema de salida (opcional)
          <textarea v-model="schema" rows="4" style="font-family: monospace" />
        </label>
        <p v-if="shown?.variables?.length" class="small muted">Variables: <code v-for="x in shown.variables" :key="x" style="margin-right: 6px" v-text="varLabel(x)" /></p>
        <div class="row">
          <button :disabled="busy" @click="save">Guardar borrador</button>
          <button class="primary" :disabled="busy || !content.trim()" @click="publish">Publicar</button>
          <button @click="render">Vista previa</button>
        </div>
      </template>
      <pre v-if="preview" class="small" style="white-space: pre-wrap">{{ preview }}</pre>
    </div>

    <div v-if="detail.versions.length > 1" class="card stack" style="margin-top: 16px">
      <h2>Diferencias</h2>
      <div class="row">
        <select v-model="diffFrom"><option v-for="v in detail.versions" :key="v.version" :value="v.version">v{{ v.version }}{{ v.status === 'draft' ? ' (borrador)' : '' }}</option></select>
        →
        <select v-model="diffTo"><option v-for="v in detail.versions" :key="v.version" :value="v.version">v{{ v.version }}{{ v.status === 'draft' ? ' (borrador)' : '' }}</option></select>
      </div>
      <DiffView :before="textOf(diffFrom)" :after="textOf(diffTo)" />
    </div>
  </template>
</template>
