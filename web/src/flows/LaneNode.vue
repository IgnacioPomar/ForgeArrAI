<script setup lang="ts">
import type { LaneNodeData } from './graph'

// Background of a lane (Unidad / Final); it is neither selectable nor draggable.
defineOptions({ inheritAttrs: false })
defineProps<{ data: LaneNodeData }>()
</script>

<template>
  <div class="lane" :class="data.stage">
    <span class="label">{{ data.label }}</span>
  </div>
</template>

<style scoped>
.lane {
  width: 100%;
  height: 100%;
  border: 1px dashed var(--border);
  border-radius: 12px;
  background: color-mix(in srgb, var(--surface-2) 60%, transparent);
  pointer-events: none;
  position: relative;
}
.lane.final { background: color-mix(in srgb, var(--accent-soft) 45%, transparent); }
.label { position: absolute; top: 6px; left: 12px; font-size: 11px; font-weight: 600; color: var(--muted); text-transform: uppercase; letter-spacing: .04em; }
</style>
