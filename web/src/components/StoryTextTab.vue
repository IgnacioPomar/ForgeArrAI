<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { dateTime } from '../format'
import type { StoryView } from '../types'
import DiffView from './DiffView.vue'
import Markdown from './Markdown.vue'
import MarkdownEditor from './MarkdownEditor.vue'

const props = defineProps<{ story: StoryView }>()
const emit = defineEmits<{ changed: [] }>()
const selected = ref(props.story.current_version)
const editing = ref(false)
const draft = ref('')
const error = ref('')
const compare = ref(false)

watch(() => props.story.current_version, (v) => (selected.value = v))
const version = computed(() => props.story.versions.find((v) => v.version === selected.value))
const previous = computed(() => props.story.versions.find((v) => v.version === selected.value - 1))

function edit() {
  draft.value = props.story.versions.at(-1)?.body_md ?? ''
  editing.value = true
}

async function save() {
  error.value = ''
  try {
    await api.addVersion(props.story.id, draft.value)
    editing.value = false
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  }
}
</script>

<template>
  <div class="stack">
    <template v-if="editing">
      <p class="small muted">Guardar crea la versión {{ story.current_version + 1 }}; las versiones anteriores no cambian. La siguiente ronda planifica desde la nueva.</p>
      <MarkdownEditor v-model="draft" :rows="20" />
      <div v-if="error" class="alert bad">{{ error }}</div>
      <div class="row">
        <button class="primary" :disabled="!draft.trim()" @click="save">Guardar versión</button>
        <button @click="editing = false">Cancelar</button>
      </div>
    </template>
    <template v-else>
      <div class="row spread">
        <div class="row" style="gap: 4px">
          <span class="small muted">Versión</span>
          <button v-for="v in story.versions" :key="v.version" class="small" :class="{ primary: v.version === selected }" @click="selected = v.version">v{{ v.version }}</button>
        </div>
        <div class="row">
          <label v-if="previous" class="row small"><input v-model="compare" type="checkbox" /> comparar con v{{ previous.version }}</label>
          <button v-if="story.status !== 'APPROVED'" class="small" @click="edit">Editar (nueva versión)</button>
        </div>
      </div>
      <div v-if="version" class="card">
        <p class="small muted">v{{ version.version }} · {{ dateTime(version.created_at) }}</p>
        <DiffView v-if="compare && previous" :before="previous.body_md" :after="version.body_md" />
        <Markdown v-else :source="version.body_md" />
      </div>
    </template>
  </div>
</template>
