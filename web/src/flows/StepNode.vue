<script setup lang="ts">
import { Handle, Position } from '@vue-flow/core'
import { computed } from 'vue'
import { canGiveFeedback, KIND_ICONS, KIND_LABELS, type StepNodeView } from './view'

// A step of the flow: icon and colour by kind, the essentials of its
// settings, and the validation problems the server reported for it.
defineOptions({ inheritAttrs: false })
const props = defineProps<{ id: string; data: StepNodeView; selected?: boolean }>()

const step = computed(() => props.data.step)
const detail = computed(() => {
  const s = step.value
  switch (s.kind) {
    case 'agent':
      return [s.prompt || 'sin prompt', s.session === 'unit' ? 'sesión de task' : 'sesión nueva', s.output === 'findings' ? 'hallazgos' : '']
        .filter(Boolean)
        .join(' · ')
    case 'tool':
      return props.data.tool?.command || s.tool || 'sin herramienta'
    case 'human':
      return 'puerta humana'
    case 'publish_unit':
      return 'un commit en la rama de la historia'
    case 'finalize_idea':
      return 'lista para integrar'
    default:
      return 'integra los commits'
  }
})
</script>

<template>
  <div
    class="step"
    :class="[data.step.kind, { selected, invalid: data.issues.length, optional: data.step.optional }]"
    :title="data.issues.join('\n')"
  >
    <Handle id="in" type="target" :position="Position.Left" :connectable="!data.readonly" />
    <Handle v-if="data.step.kind === 'agent'" id="feedback-in" class="fb" type="target" :position="Position.Top" :connectable="!data.readonly" />
    <div class="head">
      <span class="icon">{{ KIND_ICONS[data.step.kind] }}</span>
      <b class="id">{{ data.step.id }}</b>
      <span v-if="data.issues.length" class="err">⚠ {{ data.issues.length }}</span>
    </div>
    <div class="detail" :title="detail">{{ detail }}</div>
    <div class="tags">
      <span>{{ KIND_LABELS[data.step.kind] }}</span>
      <span v-if="data.step.when" class="when">si {{ data.step.when }}</span>
      <span v-if="data.step.optional">opcional</span>
      <span v-if="data.tool?.commit">commit</span>
    </div>
    <Handle id="out" type="source" :position="Position.Right" :connectable="!data.readonly" />
    <Handle v-if="canGiveFeedback(data.step)" id="feedback" class="fb" type="source" :position="Position.Bottom" :connectable="!data.readonly" />
  </div>
</template>

<style scoped>
.step {
  width: 180px;
  min-height: 64px;
  padding: 6px 9px;
  border-radius: 8px;
  border: 1.5px solid var(--kind);
  border-left-width: 5px;
  background: var(--surface);
  color: var(--text);
  font-size: 11.5px;
  box-shadow: 0 1px 2px rgb(0 0 0 / 8%);
}
.step.agent { --kind: var(--accent); }
.step.tool { --kind: var(--ok); }
.step.human { --kind: var(--warn); }
.step.integrate, .step.publish_unit, .step.finalize_idea { --kind: #8a4fd1; }
.step.optional { border-style: dashed; }
.step.selected { box-shadow: 0 0 0 3px var(--accent-soft); }
.step.invalid { background: var(--bad-soft); border-color: var(--bad); }
.head { display: flex; gap: 5px; align-items: center; }
.id { font-family: var(--mono); font-size: 12px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; flex: 1; }
.err { color: var(--bad); font-weight: 600; }
.detail { color: var(--muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tags { display: flex; gap: 4px; flex-wrap: wrap; margin-top: 2px; }
.tags span { background: var(--surface-2); border-radius: 4px; padding: 0 4px; font-size: 10.5px; }
.tags .when { font-family: var(--mono); }
.fb { background: var(--warn); }
</style>
