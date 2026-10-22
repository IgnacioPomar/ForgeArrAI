<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { workflowsApi } from '../api'
import { policyLabel } from '../format'
import type { WorkflowView, ResolvedWorkflow } from '../types'

// Flow of a notebook (its default, inherited by the children) or of a story
// (an override). Empty means: inherit.
const props = defineProps<{ scope: 'space' | 'idea'; id: string }>()
const resolved = ref<ResolvedWorkflow | null>(null)
const options = ref<WorkflowView[]>([])
const choice = ref('')
const error = ref('')

const sourceLabel: Record<string, string> = { story: 'la historia', space: 'un cuaderno', global: 'el global por defecto' }

async function load() {
  try {
    const r = props.scope === 'space' ? await workflowsApi.spaceWorkflow(props.id) : await workflowsApi.storyWorkflow(props.id)
    resolved.value = r
    options.value = (await workflowsApi.list()).filter((f) => f.published_version)
    // The select shows an explicit choice only when it is made here.
    const own = props.scope === 'idea' ? r.source === 'idea' : r.source === 'space' && r.source_space_id === props.id
    choice.value = own ? r.flow_id : ''
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
onMounted(load)
watch(() => props.id, load)

async function change() {
  try {
    const v = choice.value || null
    resolved.value = props.scope === 'space' ? await workflowsApi.setSpaceWorkflow(props.id, v) : await workflowsApi.setStoryWorkflow(props.id, v)
    await load()
  } catch (e) {
    error.value = (e as Error).message
  }
}
</script>

<template>
  <div class="row small">
    <label class="row">
      <span class="muted">Workflow{{ scope === 'space' ? ' por defecto' : '' }}</span>
      <select v-model="choice" @change="change">
        <option value="">{{ scope === 'space' ? 'Heredar' : 'El del cuaderno' }}</option>
        <option v-for="f in options" :key="f.id" :value="f.id">{{ f.name }}</option>
      </select>
    </label>
    <span v-if="resolved" class="muted">
      → <router-link :to="`/workflows/${resolved.flow_id}`">{{ resolved.name }}</router-link> v{{ resolved.version }}
      (de {{ sourceLabel[resolved.source] ?? resolved.source }})
    </span>
    <span v-if="resolved && resolved.policy" class="badge">{{ policyLabel[resolved.policy] ?? resolved.policy }}</span>
    <span v-if="resolved && resolved.runnable === false" class="badge bad" :title="resolved.not_runnable_reason">no ejecutable (v2): publique una v3</span>
    <span v-else-if="resolved && resolved.policy === 'untested'" class="badge bad">entrega sin pruebas</span>
    <span v-if="error" class="alert bad">{{ error }}</span>
  </div>
</template>
