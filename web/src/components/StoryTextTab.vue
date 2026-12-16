<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { dateTime } from '../format'
import { canRestoreVersion, proposedVersions } from '../storyWrite'
import type { StoryChatView, StoryView } from '../types'
import DiffView from './DiffView.vue'
import Markdown from './Markdown.vue'

const props = defineProps<{ story: StoryView; chat?: StoryChatView | null }>()
const emit = defineEmits<{ changed: [] }>()
const selected = ref(props.story.current_version)
const compare = ref(false)

watch(() => props.story.current_version, (v) => (selected.value = v))
const version = computed(() => props.story.versions.find((v) => v.version === selected.value))
const previous = computed(() => props.story.versions.find((v) => v.version === selected.value - 1))
// Versions saved from an AI proposal.
const proposed = computed(() => proposedVersions(props.chat))
const restoring = ref(false)
const error = ref('')
const canRestore = computed(() =>
  !!version.value &&
  canRestoreVersion({
    status: props.story.status,
    version: version.value.version,
    current: props.story.current_version,
    readOnly: props.chat?.read_only,
    busy: props.chat?.busy,
    activeElaboration: props.story.active_run?.kind === 'elaborate',
  }),
)

// Restoring saves the chosen text as a new version; nothing is deleted or moved.
async function restore() {
  if (!version.value) return
  restoring.value = true
  error.value = ''
  try {
    await api.addVersion(props.story.id, version.value.body_md)
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    restoring.value = false
  }
}
</script>

<template>
  <div class="stack">
    <div class="row spread">
      <div class="row" style="gap: 4px">
        <span class="small muted">Versión</span>
        <button v-for="v in story.versions" :key="v.version" class="small" :class="{ primary: v.version === selected }" @click="selected = v.version">v{{ v.version }}<template v-if="proposed.has(v.version)"> ✦</template></button>
      </div>
      <label v-if="previous" class="row small"><input v-model="compare" type="checkbox" /> comparar con v{{ previous.version }}</label>
    </div>
    <div v-if="version" class="card">
      <p class="small muted">v{{ version.version }} · {{ dateTime(version.created_at) }}<template v-if="proposed.has(version.version)"> · <span class="badge">propuesta por la IA</span></template></p>
      <DiffView v-if="compare && previous" :before="previous.body_md" :after="version.body_md" />
      <Markdown v-else :source="version.body_md" />
      <div v-if="canRestore" class="row" style="margin-top: 8px">
        <button class="small" :disabled="restoring" @click="restore">Restaurar</button>
      </div>
      <div v-if="error" class="alert bad">{{ error }}</div>
    </div>
  </div>
</template>
