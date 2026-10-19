<script setup lang="ts">
import { computed } from 'vue'
import { defaultModel, modelOptions, toolAvailable, toolLabel, type ElaborationConfig } from '../elaboration'

// Family (tool) and model of the elaboration turns. A tool or model without an
// online runner is shown but cannot be chosen.
const props = defineProps<{ config: ElaborationConfig; disabled?: boolean }>()
const tool = defineModel<string>('tool', { required: true })
const model = defineModel<string>('model', { required: true })

const tools = computed(() => Object.keys(props.config.elaborate_models ?? {}).sort((a, b) => (a === 'claude' ? -1 : b === 'claude' ? 1 : a.localeCompare(b))))
const options = computed(() => modelOptions(props.config, tool.value))

function changeTool(t: string) {
  tool.value = t
  model.value = defaultModel(props.config, t)
}
</script>

<template>
  <span class="row picker">
    <select :value="tool" :disabled="disabled" title="Familia" @change="changeTool(($event.target as HTMLSelectElement).value)">
      <option v-for="t in tools" :key="t" :value="t" :disabled="!toolAvailable(config, t)">{{ toolLabel[t] ?? t }}{{ toolAvailable(config, t) ? '' : ' (sin runner)' }}</option>
    </select>
    <select v-model="model" :disabled="disabled" title="Modelo">
      <option v-for="o in options" :key="o.model" :value="o.model" :disabled="!o.available">{{ o.label }}</option>
    </select>
  </span>
</template>

<style scoped>
.picker { gap: 4px; display: inline-flex; }
</style>
