<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { api } from '../api'
import { integrationHasActions } from '../callList'
import { isStaleLoad, seedIntegration, showLegacyTranscript, type IntegrationSeed } from '../executionsView'
import type { StoryProgressView, StoryView, ExecutionView } from '../types'
import IntegrationPanel from './IntegrationPanel.vue'
import MergeReports from './MergeReports.vue'
import StepList from './StepList.vue'
import Transcript from './Transcript.vue'

// Report of the integration of a story: status and result (the panel), the
// steps of the operation with their attempts, and the merge reports. Its
// actions are in the call of the integration, in Llamadas. Integration is not
// a task: its steps come apart from the tasks.
const props = defineProps<{ story: StoryView; task: ExecutionView | null }>()
defineEmits<{ 'go-actions': [] }>()
const hasActions = computed(() => integrationHasActions(props.task, props.story.status))

const progress = ref<StoryProgressView | null>(null)
// Choices live in openSteps (StepList writes them); seen only drives the defaults.
const openSteps = reactive<Record<string, Record<string, boolean>>>({})
const openAttempts = reactive<Record<number, boolean>>({})
const seed: IntegrationSeed = { key: '', seen: {} }
let timer: number | undefined
let disposed = false
let generation = 0

async function load() {
  const mine = ++generation
  const storyId = props.story.id
  let loaded: StoryProgressView | null
  try {
    loaded = await api.storyProgress(storyId)
  } catch {
    // The panel still works without the steps; the previous ones stay.
    loaded = null
  }
  // Unmounted, or a newer load / another story took over: drop the answer.
  if (isStaleLoad(disposed, mine, generation, storyId, props.story.id)) return
  // A failed poll keeps what is shown; only another story clears it.
  if (loaded) progress.value = loaded
  else if (progress.value?.idea_id !== storyId) progress.value = null
  if (loaded?.integration) seedIntegration(seed, loaded.idea_id, loaded.integration.operation_id, loaded.integration.steps, openSteps, openAttempts)
  window.clearTimeout(timer)
  if (props.story.status === 'INTEGRATING') timer = window.setTimeout(load, 3000)
}
onMounted(load)
onUnmounted(() => {
  disposed = true
  window.clearTimeout(timer)
})
watch(() => [props.story.id, props.story.status, props.story.updated_at, props.task?.story_integration?.status], load)

const integration = computed(() => progress.value?.integration)
const steps = computed(() => integration.value?.steps ?? [])
const legacy = computed(() => showLegacyTranscript(!!props.task?.story_integration, steps.value))

</script>

<template>
  <div v-if="task && hasActions" class="row" style="margin-top: 12px"><button @click="$emit('go-actions')">Ir a las acciones de la integración</button><span class="small muted">Están en la llamada de integración, en Llamadas.</span></div>
  <IntegrationPanel v-if="task" :story="story" :task="task" />
  <p v-else class="muted">Todavía no hay integración.</p>
  <section v-if="integration" class="card stack" style="margin-top: 12px">
    <h3>Pasos de la integración</h3>
    <p v-if="!steps.length" class="small muted">Esta operación no tiene pasos registrados.</p>
    <StepList v-else :steps="steps" scope="" :following="false" :open-steps="openSteps" :open-attempts="openAttempts" @manual="() => {}" />
  </section>
  <!-- Operations from before the attempts were recorded only have the legacy transcript. -->
  <details v-if="task?.story_integration && legacy" class="card" style="margin-top: 12px" :open="task.story_integration.status === 'failed'">
    <summary class="small">Transcripción de la integración</summary>
    <Transcript :key="task.story_integration.operation_id" :integration="{ storyId: story.id, operationId: task.story_integration.operation_id }" />
  </details>
  <MergeReports v-if="task?.lifecycle === 'story_branch_v1'" :story="story" :reload-key="`${story.status}:${story.updated_at}:${story.cleanup?.state ?? ''}`" />
</template>
